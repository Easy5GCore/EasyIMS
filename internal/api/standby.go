package api

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/haendpoint"
	"github.com/paulmataruso/easyims/internal/hafiles"
	"github.com/paulmataruso/easyims/internal/hajoin"
)

// StandbyHandler is the whole API of a standby node: the database is a
// read-only replica, so there are no sessions and nothing may write. It
// serves the web UI (whose standby page is shown when GET /api/v1/ha/role says
// this node is not active), /healthz, GET /api/v1/ha/role and the read-only
// GET /api/v1/ha/status, GET /api/v1/ha/files (its file sync) and
// GET /api/v1/ha/core-report (its own BGP sessions, signed for its peer), all without a sign-in (none holds a secret;
// POST /api/v1/ha/cluster/switchover answers 503 ha.cluster_switchover),
// the end of a pairing from the web UI: the join's progress and node a's
// retry of a failed join (see standbyPairing), and Leave the pair (see
// standbyLeave).
// The owner token's node scope (standby_scope.go): status, services and
// logs, time, host name, reboot and TLS.
// Every other /api/ path answers 503 with the code ha.standby.
func (s *Server) StandbyHandler() http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.Recoverer)
	r.Use(s.securityHeaders)
	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("ok\n"))
	})
	writeJSON := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(v)
	}
	r.Get("/api/v1/ha/role", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, haRoleInfo(s.d.HA)) })
	r.Get("/api/v1/ha/status", func(w http.ResponseWriter, req *http.Request) {
		writeJSON(w, haStatusBody(req.Context(), s.d.HA))
	})
	r.Get("/api/v1/ha/core-report", func(w http.ResponseWriter, req *http.Request) { s.standbyCoreReport(w, req, writeJSON) })
	r.Get("/api/v1/ha/core-diagram", func(w http.ResponseWriter, req *http.Request) { s.standbyCoreDiagram(w, req, writeJSON) })
	r.Get("/api/v1/ha/cluster", func(w http.ResponseWriter, req *http.Request) { s.standbyCluster(w, req, writeJSON) })
	// No sign-in here, so no switchover: its diagram says so (switch.available false).
	r.Post("/api/v1/ha/cluster/switchover", func(w http.ResponseWriter, _ *http.Request) {
		writeProblem(w, problem(http.StatusServiceUnavailable, switchoverCode,
			"this EasyIMS node is the standby of its pair: sign in on the active node to switch a pair over"))
	})
	r.Get(haendpoint.Path, s.serveEndpoint)
	// haendpoint.FetchReport reads this path.
	r.Get(haendpoint.ReportPath, func(w http.ResponseWriter, req *http.Request) { s.standbyCoreReport(w, req, writeJSON) })
	r.Get("/api/v1/ha/files", func(w http.ResponseWriter, _ *http.Request) {
		st, ok := hafiles.ReadStatus()
		writeJSON(w, HAFilesBody{Paired: s.d.HA.Paired(), Files: fileSyncOf(st, ok)})
	})
	s.standbyPairing(r, writeJSON)
	s.standbyLeave(r, writeJSON)
	// The node scope (standby_scope.go): the owner token's operations; the
	// rest of /api/ answers 503 ha.standby from there.
	static := s.staticHandler()
	if s.auditKick == nil {
		s.auditKick = make(chan struct{}, 1)
	}
	scope := s.standbyScopeHandler()
	fall := func(w http.ResponseWriter, req *http.Request) {
		if strings.HasPrefix(req.URL.Path, "/api/") {
			scope.ServeHTTP(w, req)
			return
		}
		static.ServeHTTP(w, req)
	}
	r.NotFound(fall)
	r.MethodNotAllowed(fall)
	return r
}

// standbyPairing serves the joining node's pairing endpoints that node a
// still needs once this node is the standby: the join's progress and the
// retry of a failed join (authenticated by the join code, rate limited).
func (s *Server) standbyPairing(r chi.Router, writeJSON func(http.ResponseWriter, any)) {
	if s.d.Agent == nil {
		return
	}
	r.Get(hajoin.PathProgress, func(w http.ResponseWriter, req *http.Request) {
		p, err := s.d.Agent.HAJoinProgress(req.Context())
		if err != nil {
			writeProblem(w, problem(http.StatusServiceUnavailable, "ha.agent", err.Error()))
			return
		}
		writeJSON(w, p)
	})
	r.Post(hajoin.PathRetry, func(w http.ResponseWriter, req *http.Request) {
		host, _, err := net.SplitHostPort(req.RemoteAddr)
		if err != nil {
			host = req.RemoteAddr
		}
		if !peerAllowed(host) {
			writeProblem(w, problem(http.StatusTooManyRequests, "ha.rate_limited", "too many pairing attempts from this address; wait a minute"))
			return
		}
		var rt hajoin.Retry
		dec := json.NewDecoder(http.MaxBytesReader(w, req.Body, 64<<10))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&rt); err != nil {
			writeProblem(w, problem(http.StatusBadRequest, "ha.invalid", "a pairing retry message is required"))
			return
		}
		if err := s.d.Agent.HAPeerRetry(req.Context(), rt); err != nil {
			var re *agentapi.RemoteError
			if errors.As(err, &re) {
				writeProblem(w, problem(re.Status, "ha.pairing", re.Msg))
				return
			}
			writeProblem(w, problem(http.StatusServiceUnavailable, "ha.agent", err.Error()))
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	// The other node's pair link key rotation messages: the standby takes
	// part in a rotation as much as the active node (authenticated by a
	// proof made with the pair key, rate limited).
	r.Post(hajoin.PathRekey, func(w http.ResponseWriter, req *http.Request) {
		host, _, err := net.SplitHostPort(req.RemoteAddr)
		if err != nil {
			host = req.RemoteAddr
		}
		if !peerAllowed(host) {
			writeProblem(w, problem(http.StatusTooManyRequests, "ha.rate_limited", "too many messages from this address; wait a minute"))
			return
		}
		var m hajoin.RekeyMsg
		dec := json.NewDecoder(http.MaxBytesReader(w, req.Body, 16<<10))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&m); err != nil {
			writeProblem(w, problem(http.StatusBadRequest, "ha.invalid", "a pair link key rotation message is required"))
			return
		}
		rep, err := s.d.Agent.HAPeerRekey(req.Context(), m)
		if err != nil {
			var re *agentapi.RemoteError
			if errors.As(err, &re) {
				writeProblem(w, problem(re.Status, "ha.pairing", re.Msg))
				return
			}
			writeProblem(w, problem(http.StatusServiceUnavailable, "ha.agent", err.Error()))
			return
		}
		writeJSON(w, rep)
	})
}
