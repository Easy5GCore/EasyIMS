package chfgw

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	dia "github.com/paulmataruso/easyims/internal/diameter"
)

// notifyHandler receives Nchf_ConvergedCharging_Notify (TS 32.291
// §6.1.3.4, TS 32.290 §5.2.2.4): POST {notifyUri} with a
// ChargingNotifyRequest. The notifyUri the gateway gives the CHF ends in
// /nchf-notify/{token}, the token naming the session.
//
//	REAUTHORIZATION  -> Re-Auth-Request to the S-CSCF; ims_charging then
//	                    sends a CCR-Update at once, which the gateway sends
//	                    as Update with trigger FORCED_REAUTHORISATION
//	                    (TS 32.290 §5.4.1).
//	ABORT_CHARGING   -> Abort-Session-Request; ims_charging ends the call and
//	                    sends a CCR-Termination, which becomes the Release
//	                    TS 32.290 §5.4.4 asks for.
//
// The CHF gets 204 when the S-CSCF answered DIAMETER_SUCCESS, 404 when the
// session is unknown (here or at the S-CSCF), and 503 when the S-CSCF
// cannot be reached.
func (s *server) notifyHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, token, ok := strings.Cut(r.URL.Path, "/nchf-notify/")
		if r.Method != http.MethodPost || !ok || token == "" || strings.Contains(token, "/") {
			problem(w, http.StatusNotFound, "RESOURCE_URI_STRUCTURE_NOT_FOUND", "not a notification URI")
			return
		}
		var n ChargingNotifyRequest
		if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&n); err != nil {
			problem(w, http.StatusBadRequest, "INVALID_MSG_FORMAT", "unreadable ChargingNotifyRequest")
			return
		}
		typ := n.NotificationType
		count := func(result string) {
			s.m.inc("easyims_chfgw_notifications_total", "type", strings.ToLower(typ), "result", result)
		}
		sess := s.store.byNotifyToken(token)
		if sess == nil {
			count("unknown_session")
			problem(w, http.StatusNotFound, "CONTEXT_NOT_FOUND", "no such charging session")
			return
		}
		var cmd uint32
		var extra []dia.AVP
		switch typ {
		case "REAUTHORIZATION":
			cmd = dia.CmdReAuth
			// Re-Auth-Request-Type AUTHORIZE_ONLY (0) (RFC 4006 §5.5).
			extra = append(extra, dia.Enumerated(dia.CodeReAuthRequestType, 0))
			if len(n.ReauthorizationDetails) == 1 {
				d := n.ReauthorizationDetails[0]
				if d.ServiceID != nil {
					extra = append(extra, dia.Unsigned32(dia.CodeServiceIdentifier, *d.ServiceID))
				}
				if d.RatingGroup != nil {
					extra = append(extra, dia.Unsigned32(dia.CodeRatingGroup, *d.RatingGroup))
				}
			}
			sess.reauth.Store(true)
			// Saved, so a restart doesn't forget the re-authorisation owed;
			// a CCR under way saves it when it ends.
			go func() {
				sess.mu.Lock()
				defer sess.mu.Unlock()
				if err := s.store.save(sess); err != nil {
					s.m.inc("easyims_chfgw_state_errors_total")
				}
			}()
		case "ABORT_CHARGING":
			cmd = dia.CmdAbortSession
		default:
			typ = "other"
			count("unsupported")
			problem(w, http.StatusBadRequest, "MANDATORY_IE_INCORRECT", "notificationType must be REAUTHORIZATION or ABORT_CHARGING")
			return
		}
		sess.touch(time.Now())
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		rc, err := s.sendToPeer(ctx, sess, cmd, extra...)
		switch {
		case err != nil:
			count("peer_unreachable")
			s.log.Warn("CHF notification not delivered", "type", typ, "session", sess.id, "err", err)
			problem(w, http.StatusServiceUnavailable, "", "the S-CSCF could not be reached")
		case rc == dia.ResultSuccess || rc == dia.ResultLimitedSuccess:
			count("ok")
			s.log.Info("CHF notification delivered", "type", typ, "session", sess.id)
			w.WriteHeader(http.StatusNoContent)
		case rc == dia.ResultUnknownSessionID:
			count("unknown_session")
			s.log.Info("CHF notification for a session the S-CSCF no longer has; dropping it", "type", typ, "session", sess.id)
			sess.mu.Lock()
			s.store.remove(sess)
			sess.mu.Unlock()
			problem(w, http.StatusNotFound, "CONTEXT_NOT_FOUND", "the S-CSCF has no such session")
		default:
			count("refused")
			s.log.Warn("CHF notification refused by the S-CSCF", "type", typ, "session", sess.id, "result", rc)
			problem(w, http.StatusInternalServerError, "", dia.ResultName(rc))
		}
	})
}

// problem writes an RFC 7807 ProblemDetails answer.
func problem(w http.ResponseWriter, status int, cause, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(ProblemDetails{Status: status, Cause: cause, Detail: detail})
}
