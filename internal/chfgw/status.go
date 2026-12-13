package chfgw

import (
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"time"
)

// Status is the GET /v1/status document EasyIMS's API reads. Times are
// RFC 3339 (UTC) or null when they have not happened.
type Status struct {
	Version  string         `json:"version"`
	Started  jsonTime       `json:"started"`
	Diameter DiameterStatus `json:"diameter"`
	CHF      CHFStatus      `json:"chf"`
	Sessions SessionsStatus `json:"sessions"`
	Counters Counters       `json:"counters"`
}

// DiameterStatus is the Ro listener and its connected peers.
type DiameterStatus struct {
	Listen string       `json:"listen"`
	Peers  []PeerStatus `json:"peers"`
}

// PeerStatus is one connected peer (S-CSCF or SMSC).
type PeerStatus struct {
	OriginHost     string   `json:"origin_host"`
	Address        string   `json:"address"`
	ConnectedSince jsonTime `json:"connected_since"`
	LastWatchdog   jsonTime `json:"last_watchdog"`
}

// CHFStatus is the charging function side.
type CHFStatus struct {
	APIRoots []APIRootStatus `json:"api_roots"`
	NRF      NRFStatus       `json:"nrf"`
	OAuth2   OAuth2Status    `json:"oauth2"`
}

// APIRootStatus is one CHF as last seen (by a request or a probe).
type APIRootStatus struct {
	URI         string   `json:"uri"`
	Source      string   `json:"source"` // static or nrf
	Up          bool     `json:"up"`
	LastOK      jsonTime `json:"last_ok"`
	LastError   *string  `json:"last_error"`
	LastErrorAt jsonTime `json:"last_error_at"`
	LatencyMS   float64  `json:"latency_ms"`
}

// NRFStatus is CHF discovery.
type NRFStatus struct {
	Enabled       bool     `json:"enabled"`
	LastDiscovery jsonTime `json:"last_discovery"`
	LastError     *string  `json:"last_error"`
}

// OAuth2Status is the access token (never the token itself).
type OAuth2Status struct {
	Enabled         bool     `json:"enabled"`
	TokenValidUntil jsonTime `json:"token_valid_until"`
	LastError       *string  `json:"last_error"`
}

// SessionsStatus counts open charging sessions, and what the state
// directory did for them.
type SessionsStatus struct {
	Active int `json:"active"`
	// Persistent says sessions are saved to disk (state.dir) and survive a
	// restart.
	Persistent bool `json:"persistent"`
	// Restored is how many saved sessions carried on after the last
	// start; Released how many were found idle beyond their limit and
	// released on their CHF.
	Restored int   `json:"restored"`
	Released int64 `json:"released"`
	// Saves and SaveErrors count session-file writes; LastSaveError is the
	// last failure (a session not saved is lost on a restart).
	Saves           uint64   `json:"saves"`
	SaveErrors      uint64   `json:"save_errors"`
	LastSaveError   *string  `json:"last_save_error"`
	LastSaveErrorAt jsonTime `json:"last_save_error_at"`
	// Records says charging records are written (state.records).
	Records bool `json:"records"`
}

// Counters are totals since start. Granted counts answers with
// DIAMETER_SUCCESS (of any request type); Refused counts every other
// answer by Result-Code, except those in Unreachable (3002/3004 because no
// CHF answered in time).
type Counters struct {
	CCRInitial     uint64            `json:"ccr_initial"`
	CCRUpdate      uint64            `json:"ccr_update"`
	CCRTermination uint64            `json:"ccr_termination"`
	CCREvent       uint64            `json:"ccr_event"`
	Granted        uint64            `json:"granted"`
	Refused        map[string]uint64 `json:"refused"`
	Unreachable    uint64            `json:"unreachable"`
}

// jsonTime marshals as RFC 3339 in UTC, or null when zero.
type jsonTime time.Time

func (t jsonTime) MarshalJSON() ([]byte, error) {
	if time.Time(t).IsZero() {
		return []byte("null"), nil
	}
	return []byte(strconv.Quote(time.Time(t).UTC().Format(time.RFC3339))), nil
}

func optString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// status builds the document.
func (g *Gateway) status() Status {
	st := Status{
		Version:  g.version,
		Started:  jsonTime(g.started),
		Diameter: DiameterStatus{Listen: g.cfg.Diameter.Listen, Peers: []PeerStatus{}},
		Sessions: SessionsStatus{Active: g.srv.store.count(), Restored: g.restored, Released: g.released.Load(),
			Records: g.srv.records != nil},
	}
	if sd := g.srv.store.state; sd != nil {
		saves, errs, lastErr, lastErrAt := sd.status()
		st.Sessions.Persistent, st.Sessions.Saves, st.Sessions.SaveErrors = true, saves, errs
		st.Sessions.LastSaveError, st.Sessions.LastSaveErrorAt = optString(lastErr), jsonTime(lastErrAt)
	}
	if g.dln != nil {
		st.Diameter.Listen = g.dln.Addr().String()
	}
	for _, p := range g.srv.allPeers() {
		st.Diameter.Peers = append(st.Diameter.Peers, PeerStatus{
			OriginHost:     p.Remote().OriginHost,
			Address:        p.RemoteAddr().String(),
			ConnectedSince: jsonTime(p.ConnectedSince()),
			LastWatchdog:   jsonTime(p.LastWatchdog()),
		})
	}
	sort.Slice(st.Diameter.Peers, func(i, j int) bool {
		return st.Diameter.Peers[i].OriginHost < st.Diameter.Peers[j].OriginHost
	})
	st.CHF.APIRoots = []APIRootStatus{}
	for _, r := range g.chf.rootStates() {
		st.CHF.APIRoots = append(st.CHF.APIRoots, APIRootStatus{
			URI: r.URI, Source: r.Source, Up: r.Up, LastOK: jsonTime(r.LastOK),
			LastError: optString(r.LastErr), LastErrorAt: jsonTime(r.LastErrAt), LatencyMS: r.LatencyMS,
		})
	}
	st.CHF.NRF.Enabled = g.chf.disc != nil
	if g.chf.disc != nil {
		last, lastErr := g.chf.disc.status()
		st.CHF.NRF.LastDiscovery, st.CHF.NRF.LastError = jsonTime(last), optString(lastErr)
	}
	st.CHF.OAuth2.Enabled = g.chf.tokens != nil
	if g.chf.tokens != nil {
		until, lastErr := g.chf.tokens.status()
		st.CHF.OAuth2.TokenValidUntil, st.CHF.OAuth2.LastError = jsonTime(until), optString(lastErr)
	}

	byType := g.m.byLabel("easyims_chfgw_ccr_total", "request_type")
	st.Counters.CCRInitial = uint64(byType["initial"])
	st.Counters.CCRUpdate = uint64(byType["update"])
	st.Counters.CCRTermination = uint64(byType["termination"])
	st.Counters.CCREvent = uint64(byType["event"])
	st.Counters.Granted, st.Counters.Unreachable, st.Counters.Refused = g.srv.outcomes()
	return st
}

// registerGauges adds the scrape-time gauges.
func (g *Gateway) registerGauges() {
	g.m.gauge("easyims_chfgw_build_info", "Build information; the value is always 1.", func() []sample {
		return []sample{{labels: labelSet("version", g.version), value: 1}}
	})
	g.m.gauge("easyims_chfgw_diameter_peers_connected", "Connected Diameter peers (1 per Origin-Host).", func() []sample {
		var out []sample
		for _, p := range g.srv.allPeers() {
			out = append(out, sample{labels: labelSet("origin_host", p.Remote().OriginHost), value: 1})
		}
		return out
	})
	g.m.gauge("easyims_chfgw_chf_up", "Whether the CHF answered its last request or probe (1) or not (0).", func() []sample {
		var out []sample
		for _, r := range g.chf.rootStates() {
			v := 0.0
			if r.Up {
				v = 1
			}
			out = append(out, sample{labels: labelSet("api_root", r.URI), value: v})
		}
		return out
	})
	g.m.gauge("easyims_chfgw_sessions_active", "Open charging sessions.", func() []sample {
		return []sample{{value: float64(g.srv.store.count())}}
	})
	g.m.gauge("easyims_chfgw_diameter_listener_up", "Whether the Diameter listener is accepting connections.", func() []sample {
		v := 0.0
		if g.listening.Load() {
			v = 1
		}
		return []sample{{value: v}}
	})
}

// statusMux serves /metrics, /healthz and /v1/status.
func (g *Gateway) statusMux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		g.m.write(w)
	})
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if !g.listening.Load() {
			http.Error(w, "diameter listener down\n", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("GET /v1/status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(g.status())
	})
	return mux
}
