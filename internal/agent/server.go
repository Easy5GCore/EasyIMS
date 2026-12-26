// Package agent implements easyims-agent: a small root service that performs
// allow-listed privileged operations for easyims-api (ADR-0012).
//
// Every connection's peer credentials are checked; only configured UIDs may
// talk to the agent. Every operation is constrained by compiled-in
// allow-lists of paths, units and validator commands.
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"slices"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/Easy5GCore/EasyCore-HA/hostjob"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/backup"
	"github.com/paulmataruso/easyims/internal/osnode"
)

// Server is the agent.
type Server struct {
	log         *slog.Logger
	allowedUIDs []uint32
	units       *unitManager
	captures    *captureMgr
	backup      *backup.Engine
	wd          *watchdog
	guard       *hostGuard
	// hostjobs is the root executor of the typed host jobs (hostjob.go).
	hostjobs *hostjob.Executor
	// osnode is the OS settings' side (the expiry of SSH keys).
	osnode *osnode.Env
}

// New returns an agent server.
func New(log *slog.Logger, allowedUIDs []uint32) *Server {
	return &Server{log: log, allowedUIDs: allowedUIDs, units: newUnitManager(log), captures: &captureMgr{log: log}}
}

type ctxKey struct{}

type peer struct {
	uid uint32
	pid int32
}

// Serve listens on the Unix socket at path until ctx is done.
func (s *Server) Serve(ctx context.Context, socketPath string, socketGID int) error {
	_ = os.Remove(socketPath)
	if err := os.MkdirAll(dirOf(socketPath), 0o750); err != nil {
		return err
	}
	l, err := net.Listen("unix", socketPath)
	if err != nil {
		return err
	}
	if err := os.Chmod(socketPath, 0o660); err != nil {
		return err
	}
	if socketGID >= 0 {
		if err := os.Chown(socketPath, 0, socketGID); err != nil {
			return err
		}
		// The service user must be able to reach the socket.
		if err := os.Chown(dirOf(socketPath), 0, socketGID); err != nil {
			return err
		}
		if err := os.Chmod(dirOf(socketPath), 0o750); err != nil {
			return err
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/host", s.handleHost)
	mux.HandleFunc("POST /v1/files/read", s.handleRead)
	mux.HandleFunc("POST /v1/files/stat", s.handleStat)
	mux.HandleFunc("POST /v1/files/list", s.handleList)
	mux.HandleFunc("POST /v1/files/write", s.handleWrite)
	mux.HandleFunc("POST /v1/validate", s.handleValidate)
	mux.HandleFunc("POST /v1/units/status", s.handleUnits)
	mux.HandleFunc("POST /v1/units/action", s.handleUnitAction)
	mux.HandleFunc("GET /v1/journal", s.handleJournal)
	mux.HandleFunc("GET /v1/crashes", s.handleCrashes)
	mux.HandleFunc("POST /v1/listeners", s.handleListeners)
	mux.HandleFunc("GET /v1/logs", s.handleLogs)
	mux.HandleFunc("GET /v1/net/state", s.handleNetState)
	mux.HandleFunc("GET /v1/net/tx", s.handleNetTx)
	mux.HandleFunc("POST /v1/net/probe", s.handleNetProbe)
	mux.HandleFunc("POST /v1/net/apply", s.handleNetApply)
	mux.HandleFunc("POST /v1/net/commit", s.handleNetCommit)
	mux.HandleFunc("POST /v1/net/rollback", s.handleNetRollback)
	mux.HandleFunc("POST /v1/routing/check", s.handleRoutingCheck)
	mux.HandleFunc("POST /v1/routing/query", s.handleRoutingQuery)
	mux.HandleFunc("POST /v1/routing/disable", s.handleRoutingDisable)
	mux.HandleFunc("POST /v1/diag/peers", s.handleDiagPeers)
	mux.HandleFunc("POST /v1/diag/pmtu", s.handlePMTU)
	mux.HandleFunc("POST /v1/db/provision", s.handleDBProvision)
	mux.HandleFunc("POST /v1/db/max-connections", s.handleDBMaxConnections)
	mux.HandleFunc("POST /v1/ims/kamailio-rpc", s.handleKamRPC)
	mux.HandleFunc("POST /v1/ims/rtpengine", s.handleRtpNG)
	mux.HandleFunc("POST /v1/ims/ipsec", s.handleIPsec)
	mux.HandleFunc("POST /v1/ims/asterisk", s.handleAsterisk)
	mux.HandleFunc("POST /v1/ims/ringback", s.handleRingback)
	mux.HandleFunc("GET /v1/host/time", s.handleTimeState)
	mux.HandleFunc("POST /v1/host/time", s.handleTimeApply)
	mux.HandleFunc("POST /v1/host/time/sync", s.handleTimeSync)
	mux.HandleFunc("POST /v1/host/time/set", s.handleTimeSet)
	mux.HandleFunc("POST /v1/host/time/core", s.handleTimeCore)
	mux.HandleFunc("GET /v1/host/timezones", s.handleTimezones)
	mux.HandleFunc("POST /v1/host/settings", s.handleHostSettings)
	mux.HandleFunc("GET /v1/host/os-updates", s.handleOSUpdates)
	mux.HandleFunc("POST /v1/host/reboot", s.handleReboot)
	mux.HandleFunc("GET /v1/host/prerequisites", s.handlePrereqs)
	mux.HandleFunc("POST /v1/ims/siptrace", s.handleSiptrace)
	mux.HandleFunc("POST /v1/ims/scscf-deactivate", s.handleSCSCFDeactivate)
	mux.HandleFunc("POST /v1/capture/start", s.handleCaptureStart)
	mux.HandleFunc("POST /v1/capture/stop", s.handleCaptureStop)
	mux.HandleFunc("POST /v1/capture/delete", s.handleCaptureDelete)
	mux.HandleFunc("GET /v1/capture/list", s.handleCaptureList)
	mux.HandleFunc("GET /v1/capture/pcap", s.handleCapturePcap)
	mux.HandleFunc("POST /v1/charging/records", s.handleChargingRecords)
	mux.HandleFunc("POST /v1/calls/accounting", s.handleCallAccounting)
	mux.HandleFunc("GET /v1/watchdog", s.handleWatchdog)
	mux.HandleFunc("POST /v1/watchdog/config", s.handleWatchdogConfig)
	mux.HandleFunc("GET /v1/host/guard", s.handleHostGuard)
	mux.HandleFunc("POST /v1/host/guard/accept", s.handleHostGuardAccept)
	s.haPairRoutes(mux)
	s.backupRoutes(mux)
	s.hostjobRoutes(mux)
	go s.hostjobLoop(ctx)
	s.voicemailRoutes(mux)
	go s.rekeyWatchdog(ctx)

	srv := &http.Server{
		Handler:           s.authorize(mux),
		ReadHeaderTimeout: 10 * time.Second,
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			if p, ok := peerOf(c); ok {
				return context.WithValue(ctx, ctxKey{}, p)
			}
			return ctx
		},
	}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
		s.units.close()
	}()
	s.startSelfCare(ctx)
	s.log.Info("agent listening", "socket", socketPath)
	if err := srv.Serve(l); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func dirOf(p string) string {
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] == '/' {
			return p[:i]
		}
	}
	return "."
}

func peerOf(c net.Conn) (peer, bool) {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return peer{}, false
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return peer{}, false
	}
	var cred *unix.Ucred
	var credErr error
	err = raw.Control(func(fd uintptr) {
		cred, credErr = unix.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	})
	if err != nil || credErr != nil || cred == nil {
		return peer{}, false
	}
	return peer{uid: cred.Uid, pid: cred.Pid}, true
}

func (s *Server) authorize(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, ok := r.Context().Value(ctxKey{}).(peer)
		if !ok || !slices.Contains(s.allowedUIDs, p.uid) {
			s.log.Warn("agent: rejected peer", "uid", p.uid, "pid", p.pid, "path", r.URL.Path)
			writeErr(w, http.StatusForbidden, "forbidden", errors.New("peer not allowed"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, code string, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(agentapi.Error{Error: err.Error(), Code: code})
}

func decode(r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 32<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("bad request: %w", err)
	}
	return nil
}

// statusFor maps an error to an HTTP status and code.
func statusFor(err error) (int, string) {
	switch {
	case errors.Is(err, errForbidden):
		return http.StatusForbidden, "forbidden"
	case errors.Is(err, os.ErrNotExist):
		return http.StatusNotFound, "not_found"
	case errors.Is(err, errConflict):
		return http.StatusConflict, "conflict"
	case errors.Is(err, errInvalid):
		return http.StatusBadRequest, "invalid"
	default:
		return http.StatusInternalServerError, "failed"
	}
}

var (
	errHostjobs = errors.New("host jobs are not configured")
	errConflict = errors.New("conflict")
	errInvalid  = errors.New("invalid request")
)
