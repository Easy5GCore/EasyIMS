package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	sd "github.com/coreos/go-systemd/v22/dbus"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

type unitManager struct {
	log  *slog.Logger
	mu   sync.Mutex
	conn *sd.Conn
}

func newUnitManager(log *slog.Logger) *unitManager { return &unitManager{log: log} }

// get returns the shared systemd D-Bus connection, connecting if needed.
// The connection outlives requests: go-systemd ties a connection to the
// context it was opened with, so it is opened with a background context
// (a request's context would close it when that request ends).
func (m *unitManager) get(ctx context.Context) (*sd.Conn, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.conn != nil && m.conn.Connected() {
		return m.conn, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c, err := sd.NewSystemConnectionContext(context.Background())
	if err != nil {
		return nil, fmt.Errorf("systemd D-Bus: %w", err)
	}
	m.conn = c
	return c, nil
}

// drop forgets c if it is still the shared connection, so the next get
// reconnects.
func (m *unitManager) drop(c *sd.Conn) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.conn == c {
		m.conn.Close()
		m.conn = nil
	}
}

// connClosed reports errors from a D-Bus connection that has gone away.
func connClosed(err error) bool {
	return err != nil && (errors.Is(err, net.ErrClosed) || strings.Contains(err.Error(), "use of closed network connection") ||
		strings.Contains(err.Error(), "dbus: connection closed"))
}

// with runs fn on the shared connection, reconnecting once if the
// connection turns out to be closed.
func (m *unitManager) with(ctx context.Context, fn func(*sd.Conn) error) error {
	for attempt := 0; ; attempt++ {
		c, err := m.get(ctx)
		if err != nil {
			return err
		}
		err = fn(c)
		if attempt == 0 && connClosed(err) {
			m.log.Warn("agent: systemd D-Bus connection closed; reconnecting", "err", err)
			m.drop(c)
			continue
		}
		return err
	}
}

func (m *unitManager) close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.conn != nil {
		m.conn.Close()
		m.conn = nil
	}
}

func propString(p map[string]any, k string) string {
	if v, ok := p[k].(string); ok {
		return v
	}
	return ""
}

func propUint32(p map[string]any, k string) uint32 {
	switch v := p[k].(type) {
	case uint32:
		return v
	case int32:
		return uint32(v)
	}
	return 0
}

func propUint64(p map[string]any, k string) uint64 {
	if v, ok := p[k].(uint64); ok && v != ^uint64(0) {
		return v
	}
	return 0
}

func (m *unitManager) status(ctx context.Context, name string) (agentapi.UnitStatus, error) {
	var c *sd.Conn
	var p map[string]any
	err := m.with(ctx, func(conn *sd.Conn) (err error) {
		c = conn
		p, err = conn.GetUnitPropertiesContext(ctx, name)
		return err
	})
	if err != nil {
		return agentapi.UnitStatus{}, err
	}
	st := agentapi.UnitStatus{
		Name:          name,
		Description:   propString(p, "Description"),
		LoadState:     propString(p, "LoadState"),
		ActiveState:   propString(p, "ActiveState"),
		SubState:      propString(p, "SubState"),
		UnitFileState: propString(p, "UnitFileState"),
		FragmentPath:  propString(p, "FragmentPath"),
	}
	if v, ok := p["CanReload"].(bool); ok {
		st.CanReload = v
	}
	if ts, ok := p["ActiveEnterTimestamp"].(uint64); ok && ts > 0 && st.ActiveState == "active" {
		st.ActiveSince = time.UnixMicro(int64(ts)).UTC()
	}
	if strings.HasSuffix(name, ".service") {
		if sp, err := c.GetUnitTypePropertiesContext(ctx, name, "Service"); err == nil {
			st.MainPID = propUint32(sp, "MainPID")
			st.NRestarts = propUint32(sp, "NRestarts")
			st.MemoryCurrent = propUint64(sp, "MemoryCurrent")
			st.CPUUsageNSec = propUint64(sp, "CPUUsageNSec")
		}
	}
	if st.MainPID > 0 {
		if b, err := os.ReadFile(fmt.Sprintf("/proc/%d/maps", st.MainPID)); err == nil {
			st.ReplacedModules = replacedModules(string(b), ownModule)
		}
	}
	return st, nil
}

// ownModules is where build-pcscf-modules.sh installs the Kamailio modules
// EasyIMS builds; the CSCFs' mpath searches it first.
const ownModules = agentapi.OwnBuildDir + "kamailio/modules/"

// ownModule reports whether EasyIMS builds a module of that name now.
func ownModule(name string) bool {
	_, err := os.Stat(ownModules + name)
	return err == nil
}

// replacedModules returns the modules a process (its /proc/<pid>/maps)
// runs an outdated copy of:
//   - files under EasyIMS's own build directory that were replaced or
//     removed since it loaded them: the kernel marks those "(deleted)" (the
//     module build moves the previous modules aside and removes them);
//   - in a process that loads modules from EasyIMS's build (so its mpath
//     searches that first), a Kamailio module it loaded from elsewhere that
//     EasyIMS builds now (owned): its next start loads EasyIMS's copy.
//
// File names only, sorted.
func replacedModules(maps string, owned func(name string) bool) []string {
	var out, other []string
	usesOwn := false
	for _, line := range strings.Split(maps, "\n") {
		const gone = " (deleted)"
		f := strings.Index(line, "/")
		if f < 0 {
			continue
		}
		file := strings.TrimSuffix(line[f:], gone)
		name := path.Base(file)
		switch {
		case strings.HasPrefix(file, agentapi.OwnBuildDir):
			usesOwn = true
			if strings.HasSuffix(line, gone) && !slices.Contains(out, name) {
				out = append(out, name)
			}
		case strings.Contains(file, "/kamailio/modules") && strings.HasSuffix(name, ".so"):
			if !slices.Contains(other, name) {
				other = append(other, name)
			}
		}
	}
	if usesOwn {
		for _, name := range other {
			if owned(name) && !slices.Contains(out, name) {
				out = append(out, name)
			}
		}
	}
	sort.Strings(out)
	return out
}

func (s *Server) handleUnits(w http.ResponseWriter, r *http.Request) {
	var req agentapi.UnitsRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid", err)
		return
	}
	ctx := r.Context()
	names := req.Units
	if len(names) == 0 {
		c, err := s.units.get(ctx)
		if err != nil {
			writeErr(w, http.StatusServiceUnavailable, "failed", err)
			return
		}
		// A closed connection fails this listing once; the next call reconnects.
		defer func() {
			if !c.Connected() {
				s.units.drop(c)
			}
		}()
		files, err := c.ListUnitFilesByPatternsContext(ctx, nil, allowedUnitPatterns)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "failed", err)
			return
		}
		seen := map[string]bool{}
		for _, f := range files {
			n := f.Path[strings.LastIndex(f.Path, "/")+1:]
			if strings.HasSuffix(n, "@.service") || seen[n] {
				continue
			}
			seen[n] = true
			names = append(names, n)
		}
		loaded, err := c.ListUnitsByPatternsContext(ctx, nil, allowedUnitPatterns)
		if err == nil {
			for _, u := range loaded {
				if !seen[u.Name] {
					seen[u.Name] = true
					names = append(names, u.Name)
				}
			}
		}
		sort.Strings(names)
	}
	out := agentapi.UnitsResponse{Units: []agentapi.UnitStatus{}}
	for _, n := range names {
		if !unitAllowed(n) {
			writeErr(w, http.StatusForbidden, "forbidden", fmt.Errorf("unit %q is not on the allow-list", n))
			return
		}
		st, err := s.units.status(ctx, n)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "failed", err)
			return
		}
		out.Units = append(out.Units, st)
	}
	writeJSON(w, out)
}

func (s *Server) handleUnitAction(w http.ResponseWriter, r *http.Request) {
	var req agentapi.UnitActionRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid", err)
		return
	}
	if !unitAllowed(req.Unit) {
		writeErr(w, http.StatusForbidden, "forbidden", fmt.Errorf("unit %q is not on the allow-list", req.Unit))
		return
	}
	switch req.Action {
	case "start", "stop", "restart", "reload", "enable", "disable", "daemon-reload":
	default:
		writeErr(w, http.StatusBadRequest, "invalid", fmt.Errorf("unknown action %q", req.Action))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 120*time.Second)
	defer cancel()
	// A deployment or an operator acts on the unit: the watchdog leaves it
	// alone for a while, and a stop holds it down.
	s.wd.touch(req.Unit, req.Action)
	// The state before the action tells a real change from a no-op (a
	// start of a unit that is already running). Unknown when it can't be read.
	before, beforeErr := s.units.status(ctx, req.Unit)
	result := "done"
	// An HA-managed unit is enabled through the active target, not
	// multi-user.target (see enableHA).
	ha := (req.Action == "enable" || req.Action == "disable") && haManagedUnit(req.Unit)
	haChanged := false
	var ch chan string
	err := s.units.with(ctx, func(c *sd.Conn) (err error) {
		ch = make(chan string, 1)
		switch req.Action {
		case "start":
			_, err = c.StartUnitContext(ctx, req.Unit, "replace", ch)
		case "stop":
			_, err = c.StopUnitContext(ctx, req.Unit, "replace", ch)
		case "restart":
			_, err = c.RestartUnitContext(ctx, req.Unit, "replace", ch)
		case "reload":
			_, err = c.ReloadUnitContext(ctx, req.Unit, "replace", ch)
		case "enable", "disable":
			if ha {
				if req.Action == "enable" {
					haChanged, err = enableHA(ctx, c, req.Unit, before.FragmentPath)
				} else {
					haChanged, err = disableHA(ctx, c, req.Unit)
				}
				if err == nil && haChanged {
					err = c.ReloadContext(ctx)
				}
				ch <- "done"
				return err
			}
			if req.Action == "disable" {
				var changes []sd.DisableUnitFileChange
				changes, err = c.DisableUnitFilesContext(ctx, []string{req.Unit}, false)
				if err == nil && len(changes) > 0 {
					err = c.ReloadContext(ctx)
				}
				ch <- "done"
				return err
			}
			// The manager reloads only when a symlink changed: every
			// deployment enables each unit, and a reload per unit made a
			// deployment that changes nothing reload systemd ~20 times.
			var changes []sd.EnableUnitFileChange
			_, changes, err = c.EnableUnitFilesContext(ctx, []string{req.Unit}, false, true)
			if err == nil && len(changes) > 0 {
				err = c.ReloadContext(ctx)
			}
			ch <- "done"
		case "daemon-reload":
			err = c.ReloadContext(ctx)
			ch <- "done"
		}
		return err
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed", err)
		return
	}
	select {
	case result = <-ch:
	case <-ctx.Done():
		result = "timeout"
	}
	st, err := s.units.status(r.Context(), req.Unit)
	if err != nil && !errors.Is(err, context.Canceled) {
		s.log.Warn("agent: unit status after action failed", "unit", req.Unit, "err", err)
	}
	noop := beforeErr == nil && err == nil && result == "done" && unitActionNoOp(req.Action, before, st)
	if ha {
		noop = err == nil && result == "done" && !haChanged
	}
	s.wd.touch(req.Unit, req.Action)
	s.log.Info("agent: unit action", "unit", req.Unit, "action", req.Action, "result", result, "noop", noop)
	writeJSON(w, agentapi.UnitActionResponse{Unit: req.Unit, Action: req.Action, Result: result, Status: st, NoOp: noop})
}

// unitActionNoOp reports whether action left the unit as it was: a start
// of a unit that was already running (same main process), a stop of one
// that wasn't running, an enable of an enabled unit or a disable of a
// disabled one. Restarts, reloads and daemon-reloads always count as
// changes.
func unitActionNoOp(action string, before, after agentapi.UnitStatus) bool {
	if before.LoadState == "not-found" {
		return false
	}
	running := func(s agentapi.UnitStatus) bool {
		return s.ActiveState == "active" || s.ActiveState == "reloading"
	}
	switch action {
	case "start":
		return running(before) && running(after) && before.MainPID == after.MainPID
	case "stop":
		return (before.ActiveState == "inactive" || before.ActiveState == "failed") && !running(after)
	case "enable":
		return before.UnitFileState == "enabled" && after.UnitFileState == "enabled"
	case "disable":
		return before.UnitFileState == "disabled" && after.UnitFileState == "disabled"
	}
	return false
}
