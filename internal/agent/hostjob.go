package agent

import (
	"context"
	"net/http"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/hostjob"

	"github.com/paulmataruso/easyims/internal/osnode"
)

// SetHostjobs gives the agent the hostjob executor (release.stage and the
// other kinds in internal/relnode). Without it the endpoints answer 503.
func (s *Server) SetHostjobs(ex *hostjob.Executor) { s.hostjobs = ex }

// SetOSNode gives the agent the OS settings' side, to remove the break-glass
// SSH keys whose time has passed.
func (s *Server) SetOSNode(env osnode.Env) { s.osnode = &env }

// keyPruneEvery is how often expired break-glass keys are looked for.
const keyPruneEvery = 30 * time.Second

// hostJobSweepEvery is how often the agent starts queued jobs by itself: the
// backstop when the API's dispatch call did not arrive.
const hostJobSweepEvery = 5 * time.Second

type hostJobDispatch struct {
	ID string `json:"id"`
}

func (s *Server) hostjobRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/hostjobs/dispatch", s.handleHostjobDispatch)
}

// handleHostjobDispatch starts a queued job now. It answers 202 at once: a
// stage takes minutes, an install outlives this process (its own unit).
func (s *Server) handleHostjobDispatch(w http.ResponseWriter, r *http.Request) {
	if s.hostjobs == nil {
		writeErr(w, http.StatusServiceUnavailable, "unavailable", errHostjobs)
		return
	}
	var req hostJobDispatch
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid", err)
		return
	}
	if !hostjob.ValidID(req.ID) {
		writeErr(w, http.StatusBadRequest, "invalid", errInvalid)
		return
	}
	go func() {
		if err := s.hostjobs.Dispatch(context.Background(), req.ID); err != nil {
			s.log.Warn("agent: hostjob dispatch", "id", req.ID, "err", err)
		}
	}()
	w.WriteHeader(http.StatusAccepted)
}

// hostjobLoop settles the jobs a crash left behind, then sweeps (actions,
// queued jobs) until ctx is done.
func (s *Server) hostjobLoop(ctx context.Context) {
	ex := s.hostjobs
	if ex == nil {
		return
	}
	if oc, err := ex.Reconcile(ctx); err != nil {
		s.log.Warn("agent: hostjob reconcile", "err", err)
	} else {
		for _, o := range oc {
			s.log.Info("agent: hostjob reconciled", "id", o.ID, "kind", o.Kind, "action", o.Action)
		}
	}
	t := time.NewTicker(hostJobSweepEvery)
	defer t.Stop()
	var lastPrune time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if s.osnode != nil && time.Since(lastPrune) >= keyPruneEvery {
				lastPrune = time.Now()
				if ch, err := s.osnode.PruneExpiredKeys(ctx); err != nil {
					s.log.Warn("agent: expired SSH keys", "err", err)
				} else if ch {
					s.log.Info("agent: expired break-glass SSH keys removed")
				}
			}
			if err := ex.Sweep(ctx); err != nil {
				s.log.Debug("agent: hostjob sweep", "err", err)
			}
		}
	}
}
