// Package listenfollow lets the API's listener follow a change of the
// management address (EasyManager api-coverage-audit 2.3).
//
// The root agent writes a small state file next to its network transaction:
// while the change waits for its confirm the file lists the old and the new
// listen address, after the confirm only the new one, after a revert only the
// old one. The API polls the file and opens or closes listeners to match, with
// IP_FREEBIND so it can bind the new address before networkd has configured it
// and keep the old one while it is being removed. A connection that is already
// open is not cut when its listener closes.
package listenfollow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/oscfg"

	_ "github.com/paulmataruso/easyims/internal/haprod" // the HA module's EasyIMS names
)

// StateFile is the file's name inside the product's state directory.
const StateFile = "listen.json"

// State is the file: the host:port pairs the API must listen on.
type State struct {
	Addresses []string `json:"addresses"`
	// Tx is the network transaction the state belongs to.
	Tx string `json:"tx,omitempty"`
}

// Path is the file's path.
func Path(stateDir string) string { return filepath.Join(stateDir, StateFile) }

// Write replaces the file atomically (mode 0644: the API reads it).
func Write(stateDir string, s State) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(stateDir, ".listen-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), Path(stateDir))
}

// Read returns the file; ok is false when there is none (or it is unusable).
func Read(stateDir string) (s State, ok bool) {
	b, err := os.ReadFile(Path(stateDir))
	if err != nil || json.Unmarshal(b, &s) != nil || len(s.Addresses) == 0 {
		return State{}, false
	}
	for _, a := range s.Addresses {
		if _, _, err := net.SplitHostPort(a); err != nil {
			return State{}, false
		}
	}
	return s, true
}

// Wanted is the set of addresses to listen on: the file's when there is one,
// else the configured listen address.
func Wanted(stateDir, configured string) []string {
	if s, ok := Read(stateDir); ok {
		return s.Addresses
	}
	return []string{configured}
}

var listenLine = regexp.MustCompile(`(?m)^([ \t]*listen:[ \t]*)\S+`)

// SetListen rewrites the first `listen:` line of the configuration file (the
// one under http:) to hostport; the rest of the file is kept as it is.
func SetListen(conf, hostport string) (string, error) {
	if !listenLine.MatchString(conf) {
		return "", errors.New("the configuration has no listen: line")
	}
	done := false
	return listenLine.ReplaceAllStringFunc(conf, func(m string) string {
		if done {
			return m
		}
		done = true
		return listenLine.ReplaceAllString(m, "${1}"+hostport)
	}), nil
}

// ListenOf reads the configured http.listen back out of the file's content.
func ListenOf(conf string) string {
	m := listenLine.FindString(conf)
	return strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(m), "listen:"))
}

// Join makes host:port, with brackets for IPv6.
func Join(host, port string) string { return net.JoinHostPort(host, port) }

// Run serves on the wanted addresses until ctx is done (it then returns
// http.ErrServerClosed, like Server.Serve after Shutdown) or serving fails.
// serve is called once per listener (srv.Serve or srv.ServeTLS). poll is how
// often the state file is read (default one second).
func Run(ctx context.Context, log *slog.Logger, stateDir, configured string, serve func(net.Listener) error, poll time.Duration) error {
	if poll <= 0 {
		poll = time.Second
	}
	var (
		mu     sync.Mutex
		open   = map[string]net.Listener{}
		closed = map[net.Listener]bool{}
		errCh  = make(chan error, 1)
	)
	reconcile := func(first bool) error {
		mu.Lock()
		defer mu.Unlock()
		want := Wanted(stateDir, configured)
		for _, a := range want {
			if _, ok := open[a]; ok {
				continue
			}
			ln, err := oscfg.ListenFreebind(ctx, a)
			if err != nil {
				if first {
					return err
				}
				log.Warn("listen follow: cannot listen yet", "address", a, "err", err)
				continue
			}
			open[a] = ln
			log.Info("listening", "address", a)
			go func() {
				err := serve(ln)
				mu.Lock()
				ours := closed[ln]
				mu.Unlock()
				if !ours {
					select {
					case errCh <- err:
					default:
					}
				}
			}()
		}
		for a, ln := range open {
			if !slices.Contains(want, a) && len(open) > 1 {
				closed[ln] = true
				_ = ln.Close()
				delete(open, a)
				log.Info("stopped listening", "address", a)
			}
		}
		return nil
	}
	if err := reconcile(true); err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	t := time.NewTicker(poll)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return http.ErrServerClosed
		case err := <-errCh:
			return err
		case <-t.C:
			_ = reconcile(false)
		}
	}
}
