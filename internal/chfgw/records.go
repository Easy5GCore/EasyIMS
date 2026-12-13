package chfgw

import (
	"strings"
	"time"

	"github.com/paulmataruso/easyims/internal/chargingrec"
	dia "github.com/paulmataruso/easyims/internal/diameter"
)

// Charging records (state.records): one line per closed session and per
// event in {state.dir}/records.jsonl, the gateway's view of each call leg
// and SMS it carried to a CHF. EasyIMS's API merges it with the S-CSCF's
// (or the SMSC's) line for the same Ro session; the gateway adds what only
// it knows, the CHF and the charging data resource.

// usage is what a session's record needs, gathered request by request
// and saved with the session.
type usage struct {
	Kind        string `json:"kind"`
	Context     string `json:"context"` // Service-Context-Id, for a Release the gateway sends itself
	Setup       int64  `json:"setup"`
	CallID      string `json:"call_id,omitempty"`
	Dir         string `json:"dir,omitempty"`
	Sub         string `json:"sub,omitempty"`
	Other       string `json:"other,omitempty"`
	Requested   int64  `json:"requested,omitempty"`
	Granted     int64  `json:"granted,omitempty"`
	Used        int64  `json:"used,omitempty"`
	RCInitial   int    `json:"rc_i,omitempty"`
	RCUpdate    int    `json:"rc_u,omitempty"`
	CCRs        int    `json:"ccrs,omitempty"`
	OutOfCredit bool   `json:"out_of_credit,omitempty"`
	LostMidCall bool   `json:"lost_midcall,omitempty"`
}

// amount is the units a Requested- or Used-Service-Unit carries: CC-Time
// for calls, CC-Service-Specific-Units for SMS.
func (u units) amount() int64 {
	switch {
	case u.Time != nil:
		return int64(*u.Time)
	case u.Service != nil:
		return int64(*u.Service)
	}
	return 0
}

// requestedOf and usedOf add up a request's units.
func requestedOf(cr *creditRequest) int64 {
	var n int64
	for _, m := range cr.MSCC {
		if m.RSU != nil {
			n += m.RSU.amount()
		}
	}
	return n
}

func usedOf(cr *creditRequest) int64 {
	var n int64
	for _, m := range cr.MSCC {
		for _, u := range m.USU {
			n += u.amount()
		}
	}
	return n
}

// grantedOf adds up the Granted-Service-Units of an answer's MSCCs.
func grantedOf(mscc []dia.AVP) int64 {
	var n int64
	for _, m := range mscc {
		kids, _ := m.Grouped()
		for _, k := range kids {
			if !k.Is(dia.CodeGrantedServiceUnit, 0) {
				continue
			}
			g, _ := k.Grouped()
			if t, ok := dia.Find(g, dia.CodeCCTime, 0); ok {
				if v, err := t.Unsigned32(); err == nil {
					n += int64(v)
				}
			} else if t, ok := dia.Find(g, dia.CodeCCServiceSpecificUnits, 0); ok {
				if v, err := t.Unsigned64(); err == nil {
					n += int64(v)
				}
			}
		}
	}
	return n
}

// startUsage is a new session's or event's record, from its first
// request.
func startUsage(cr *creditRequest, now time.Time) usage {
	u := usage{Kind: chargingrec.KindCall, Context: cr.ServiceContextID, Setup: chargingrec.Millis(now), Sub: chargedIdentity(cr.Subscriptions),
		Requested: requestedOf(cr), Used: usedOf(cr), CCRs: 1}
	if isSMSContext(cr.ServiceContextID) || cr.SMS != nil {
		u.Kind, u.Dir = chargingrec.KindSMS, "mo"
		if cr.RequestType == dia.CCEvent && u.Requested == 0 {
			u.Requested = u.Used // an IEC may carry its units as used
		}
		if s := cr.SMS; s != nil {
			for _, r := range s.Recipients {
				for _, a := range r.Addresses {
					if u.Other == "" && a.SMAddressData != "" {
						u.Other = a.SMAddressData
					}
				}
			}
		}
		return u
	}
	u.Dir = "orig"
	if in := cr.IMS; in != nil {
		u.CallID = in.UserSessionID
		if in.RoleOfNode != nil {
			switch *in.RoleOfNode {
			case 1:
				u.Dir = "term"
			case 2:
				u.Dir = "fwd"
			}
		}
		if u.Dir == "term" {
			if len(in.Calling) > 0 {
				u.Other = in.Calling[0]
			}
		} else {
			switch {
			case len(in.AppProvided) > 0:
				u.Other = in.AppProvided[0]
			case in.Called != "":
				u.Other = in.Called
			case len(in.Requested) > 0:
				u.Other = in.Requested[0]
			}
		}
	}
	return u
}

// chargedIdentity is the Subscription-Id the S-CSCF charged, written as
// its record writes it: tel:+<digits>, imsi:<digits>, or the SIP URI.
func chargedIdentity(subs []subscription) string {
	for _, want := range []uint32{dia.SubscriptionE164, dia.SubscriptionIMSI, dia.SubscriptionSIPURI} {
		for _, x := range subs {
			if x.Type != want {
				continue
			}
			d := strings.TrimSpace(x.Data)
			switch want {
			case dia.SubscriptionE164:
				if n, ok := e164Digits(d, true); ok {
					return "tel:+" + n
				}
			case dia.SubscriptionIMSI:
				return "imsi:" + d
			default:
				return d
			}
		}
	}
	return ""
}

// rc is a Result-Code for the record; a request no CHF answered (3002,
// 3004 from the gateway itself) stays as the code the S-CSCF got.
func rc(code uint32) int { return int(code) }

// noteUpdate adds a CCR-Update's request and answer.
func (u *usage) noteUpdate(cr *creditRequest, a answer) {
	u.CCRs++
	u.Requested += requestedOf(cr)
	u.Used += usedOf(cr)
	u.RCUpdate = rc(a.ResultCode)
	switch {
	case a.ResultCode == dia.ResultSuccess:
		u.Granted += grantedOf(a.MSCC)
	case a.ResultCode >= 3000 && a.ResultCode < 4000:
		u.LostMidCall = true
	default:
		u.OutOfCredit = true
	}
}

// line is the session's record once it is over.
func (u usage) line(s *server, sess *session, end time.Time, result, reason string, rcFinal int) chargingrec.Line {
	l := chargingrec.Line{
		Src: chargingrec.SourceCHFGW, Kind: u.Kind, Session: sess.id, CallID: u.CallID, Dir: u.Dir, Sub: u.Sub,
		Other: u.Other, Setup: u.Setup, End: chargingrec.Millis(end), Requested: u.Requested, Granted: u.Granted,
		Used: u.Used, Peer: s.cfg.Diameter.OriginHost, CHF: sess.apiRoot, Resource: resourceRef(sess.resourceURI),
		RCInitial: u.RCInitial, RCUpdate: u.RCUpdate, RCFinal: rcFinal, CCRs: u.CCRs, Result: result, Reason: reason,
	}
	if l.Sub == "" {
		l.Sub = sess.sub.ID
	}
	return l
}

// closingResult is how a session the S-CSCF closed went.
func (u usage) closingResult() string {
	switch {
	case u.OutOfCredit:
		return chargingrec.ResultOutOfCredit
	case u.LostMidCall:
		return chargingrec.ResultLostMidCall
	case u.Used == 0:
		return chargingrec.ResultUnanswered
	}
	return chargingrec.ResultCharged
}

// setupResult is the record of a CCR-Initial or event the CHF did not
// grant.
func setupResult(code uint32) string {
	switch {
	case code == dia.ResultSuccess:
		return chargingrec.ResultCharged
	case code == dia.ResultCreditControlNotApplicable:
		return chargingrec.ResultNotApplicable
	case code >= 3000 && code < 4000:
		return chargingrec.ResultUnreachable
	}
	return chargingrec.ResultRefused
}

// resourceRef is the last segment of a charging data resource URI (the
// ChargingDataRef).
func resourceRef(uri string) string {
	if i := strings.LastIndexByte(uri, '/'); i >= 0 {
		return uri[i+1:]
	}
	return uri
}

// writeRecord appends a record line, when records are on.
func (s *server) writeRecord(l chargingrec.Line) {
	if s.records == nil {
		return
	}
	if err := s.records.Append(l); err != nil {
		s.m.inc("easyims_chfgw_record_errors_total")
		s.log.Warn("charging record not written", "session", l.Session, "err", err)
		return
	}
	s.m.inc("easyims_chfgw_records_total", "result", l.Result)
}
