package agent

import (
	"context"
	"net/http"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

// startSelfCare starts what keeps the host's EasyIMS services in shape
// while the agent runs: the restart rules, the watchdog and the host guard.
func (s *Server) startSelfCare(ctx context.Context) {
	if s.wd == nil {
		s.wd = newWatchdog(s.log, s.liveEnv(), watchedUnits(), watchdogPath())
	}
	if s.guard == nil {
		s.guard = newHostGuard(s.log, liveGuardEnv(), guardPath())
	}
	go func() {
		applyRestartPolicy(ctx, s.log)
		s.wd.run(ctx)
	}()
	go s.guard.loop(ctx)
}

func (s *Server) handleWatchdog(w http.ResponseWriter, _ *http.Request) {
	if s.wd == nil {
		writeJSON(w, agentapi.WatchdogState{Components: []agentapi.WatchdogComponent{}, Events: []agentapi.WatchdogEvent{},
			Config: agentapi.WatchdogConfig{Off: []string{}}})
		return
	}
	writeJSON(w, s.wd.state())
}

func (s *Server) handleWatchdogConfig(w http.ResponseWriter, r *http.Request) {
	var req agentapi.WatchdogConfig
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid", err)
		return
	}
	if s.wd == nil {
		writeErr(w, http.StatusServiceUnavailable, "failed", errInvalid)
		return
	}
	if err := s.wd.setConfig(req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid", err)
		return
	}
	writeJSON(w, s.wd.state())
}

func (s *Server) handleHostGuard(w http.ResponseWriter, _ *http.Request) {
	if s.guard == nil {
		writeJSON(w, agentapi.HostGuardState{Findings: []agentapi.HostGuardFinding{}, Packages: []agentapi.HostGuardPackage{}})
		return
	}
	writeJSON(w, s.guard.state())
}

func (s *Server) handleHostGuardAccept(w http.ResponseWriter, _ *http.Request) {
	if s.guard == nil {
		writeErr(w, http.StatusServiceUnavailable, "failed", errInvalid)
		return
	}
	if err := s.guard.accept(); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed", err)
		return
	}
	writeJSON(w, s.guard.state())
}
