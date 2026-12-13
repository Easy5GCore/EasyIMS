package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

// handleSiptrace switches Kamailio's siptrace module on or off at runtime
// (siptrace.status), or reports its state. These and the S-CSCF's
// regscscf.deactivate_impu (scscf.go) are the only state-changing RPCs the
// agent sends to Kamailio; these affect mirroring to the local HEP
// collector only (trace_mode 1), never call handling. On the P-CSCF the
// script's copy of the state, $shv(trace_on), follows (see syncTraceFlag).
func (s *Server) handleSiptrace(w http.ResponseWriter, r *http.Request) {
	var req agentapi.SiptraceRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err)
		return
	}
	if !kamRoles[req.Role] {
		writeErr(w, http.StatusUnprocessableEntity, "bad_request", fmt.Errorf("unknown role %q", req.Role))
		return
	}
	switch req.State {
	case "on", "off", "check":
	default:
		writeErr(w, http.StatusUnprocessableEntity, "bad_request", errors.New("state must be on, off or check"))
		return
	}
	res, err := s.kamCall(r.Context(), req.Role, "siptrace.status", []any{req.State})
	if err != nil {
		writeErr(w, http.StatusBadGateway, "unavailable", err)
		return
	}
	// siptrace answers with a plain string: "Enabled" or "Disabled".
	var st string
	if json.Unmarshal(res, &st) != nil {
		var obj map[string]any
		if json.Unmarshal(res, &obj) == nil {
			for _, v := range obj {
				if s, ok := v.(string); ok {
					st = s
				}
			}
		}
	}
	switch strings.ToLower(strings.TrimSpace(st)) {
	case "enabled":
		s.syncTraceFlag(r, req.Role, true)
		writeJSON(w, agentapi.SiptraceResponse{Role: req.Role, Enabled: true})
	case "disabled":
		s.syncTraceFlag(r, req.Role, false)
		writeJSON(w, agentapi.SiptraceResponse{Role: req.Role, Enabled: false})
	default:
		writeErr(w, http.StatusBadGateway, "unavailable", fmt.Errorf("kamailio_%s: unexpected siptrace.status reply %s", req.Role, res))
	}
}

// traceFlagRoles are the CSCFs whose script reads $shv(trace_on): the
// P-CSCF reports its N5 requests to the trace with siptrace's hlog(), which
// sends whatever siptrace.status says.
var traceFlagRoles = map[string]bool{"pcscf": true}

// traceFlagParams are the pv.shvSet parameters that set $shv(trace_on).
func traceFlagParams(on bool) []any {
	v := 0
	if on {
		v = 1
	}
	return []any{"trace_on", "int", v}
}

// syncTraceFlag sets the script's copy of the siptrace state after every
// switch and check, so it follows a Kamailio restart within one check.
// Best effort: a configuration without the variable answers 404, and the
// SIP trace itself does not depend on it.
func (s *Server) syncTraceFlag(r *http.Request, role string, on bool) {
	if !traceFlagRoles[role] {
		return
	}
	_, _ = s.kamCall(r.Context(), role, "pv.shvSet", traceFlagParams(on))
}
