package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

// impuRe accepts the public identities EasyIMS gives subscribers
// (sip:<user>@<domain>, tel:+<digits>): no spaces, quotes or control
// characters reach the RPC.
var impuRe = regexp.MustCompile(`^(sip:[A-Za-z0-9+._-]{1,64}@[A-Za-z0-9.-]{1,190}|tel:\+?[0-9]{1,20})$`)

// handleSCSCFDeactivate ends one public identity's registration at the
// S-CSCF with regscscf.deactivate_impu (packaging/kamailio patch 0011):
// its contacts end, and the reg-event NOTIFYs say "deactivated", so the
// P-CSCF drops the registration and the phone registers again. Used by the
// GUI's de-registration when the HSS has no S-CSCF recorded for a
// subscriber the S-CSCF still holds (after a database failure or restore),
// so no Cx Registration-Termination-Request can reach it. Like siptrace,
// a fixed RPC with a checked argument: the read-only kamailio-rpc path
// stays read-only.
func (s *Server) handleSCSCFDeactivate(w http.ResponseWriter, r *http.Request) {
	var req agentapi.SCSCFDeactivateRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err)
		return
	}
	res, err := s.scscfDeactivate(r.Context(), req.IMPU)
	if err != nil {
		var be badReq
		if errors.As(err, &be) {
			writeErr(w, http.StatusUnprocessableEntity, "bad_request", err)
			return
		}
		writeErr(w, http.StatusBadGateway, "unavailable", err)
		return
	}
	writeJSON(w, res)
}

func (s *Server) scscfDeactivate(ctx context.Context, impu string) (*agentapi.SCSCFDeactivateResponse, error) {
	if !impuRe.MatchString(impu) {
		return nil, badReq{fmt.Errorf("%q is not a public identity", impu)}
	}
	raw, err := s.kamCall(ctx, "scscf", "regscscf.deactivate_impu", []any{impu})
	return deactivateResult(impu, raw, err)
}

// deactivateResult reads regscscf.deactivate_impu's answer: the number of
// contacts ended, or the fault 404 for an IMPU the S-CSCF does not hold.
func deactivateResult(impu string, raw json.RawMessage, err error) (*agentapi.SCSCFDeactivateResponse, error) {
	out := &agentapi.SCSCFDeactivateResponse{IMPU: impu}
	if err != nil {
		if strings.Contains(err.Error(), "regscscf.deactivate_impu: 404 ") {
			return out, nil
		}
		return nil, err
	}
	var n int
	if json.Unmarshal(raw, &n) != nil {
		var list []int
		if json.Unmarshal(raw, &list) != nil || len(list) == 0 {
			return nil, fmt.Errorf("kamailio_scscf: unexpected regscscf.deactivate_impu reply %s", raw)
		}
		n = list[0]
	}
	out.Registered, out.Contacts = true, n
	return out, nil
}
