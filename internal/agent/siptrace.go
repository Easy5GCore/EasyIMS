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
// (siptrace.status), or reports its state. This is the only state-changing
// RPC the agent sends to Kamailio; it affects mirroring to the local HEP
// collector only (trace_mode 1), never call handling.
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
		writeJSON(w, agentapi.SiptraceResponse{Role: req.Role, Enabled: true})
	case "disabled":
		writeJSON(w, agentapi.SiptraceResponse{Role: req.Role, Enabled: false})
	default:
		writeErr(w, http.StatusBadGateway, "unavailable", fmt.Errorf("kamailio_%s: unexpected siptrace.status reply %s", req.Role, res))
	}
}
