package chargingrec

import (
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"time"
)

// Modes a record was charged in.
const (
	ModeOCS = "ocs"
	ModeCHF = "chf"
)

// Record is one call leg or SMS as stored: the lines of every source that
// saw it, merged.
type ChargingRecord struct {
	ID   uint64 `json:"id"`
	Kind string `json:"kind" enum:"call,sms" doc:"call: one call leg the S-CSCF charged; sms: one MO SMS the SMSC charged (IEC)"`
	Mode string `json:"mode" doc:"ocs: Ro to an OCS; chf: through easyims-chfgw to a CHF; empty when unknown"`
	// Direction is the leg: orig (the subscriber called), term (the
	// subscriber was called), fwd (a forwarded leg), mo (an SMS sent).
	Direction  string     `json:"direction"`
	Subscriber string     `json:"subscriber" doc:"The identity charged: tel:+<MSISDN>, imsi:<IMSI> or a SIP URI"`
	OtherParty string     `json:"other_party" doc:"The called party (orig, fwd), the caller (term), the recipient (SMS)"`
	StartedAt  time.Time  `json:"started_at" doc:"When the credit request was made (call setup, SMS submission)"`
	AnsweredAt *time.Time `json:"answered_at,omitempty" required:"false" doc:"When the call was answered; absent if it was not"`
	EndedAt    *time.Time `json:"ended_at,omitempty" required:"false" doc:"When the charging session ended"`
	DurationS  *int64     `json:"duration_s,omitempty" required:"false" doc:"Seconds from answer to end"`
	Units      string     `json:"units" enum:"seconds,messages" doc:"The unit of requested, granted and used"`
	Requested  int64      `json:"requested" doc:"Units asked for, all requests together"`
	Granted    int64      `json:"granted" doc:"Units granted, all answers together"`
	Used       int64      `json:"used" doc:"Units reported as used (charged)"`
	Result     string     `json:"result" doc:"How the charging ended: charged, unanswered, out_of_credit, refused, uncharged, rejected, not_applicable, lost_midcall, unreachable, expired, released"`
	Policy     string     `json:"policy" doc:"The failure policy applied, if any: setup_continue, setup_reject, midcall_continue, midcall_terminate"`
	RCInitial  int        `json:"rc_initial" doc:"Result-Code of the CCR-Initial (or of the SMS's event request); 0: none sent; -1: no answer"`
	RCUpdate   int        `json:"rc_update" doc:"Result-Code of the last CCR-Update; 0: none sent; -1: no answer"`
	RCFinal    int        `json:"rc_final" doc:"Result-Code of the CCR-Termination; 0: none sent; -1: no answer"`
	CCRs       int        `json:"ccrs" doc:"Credit-control requests sent for it"`
	Peer       string     `json:"peer" doc:"The Diameter peer that answered: the OCS, or easyims-chfgw in CHF mode"`
	CHF        string     `json:"chf" doc:"The CHF's apiRoot (CHF mode)"`
	Resource   string     `json:"resource" doc:"The CHF's charging data reference (CHF mode)"`
	Reason     string     `json:"reason" doc:"Why it ended as it did, when not simply charged"`
	SessionID  string     `json:"session_id" doc:"The Ro Session-Id"`
	CallID     string     `json:"call_id" doc:"The SIP Call-ID (calls), the SMSC's message id (SMS)"`
	Sources    []string   `json:"sources" doc:"Who reported it: scscf, smsc, chfgw"`
}

// Key is the record a line belongs to: its Ro session, else its call and
// direction (a setup that sent no CCR). Hashed: a Session-Id may be long.
func (l Line) Key() string {
	k := "ro:" + l.Session
	if l.Session == "" {
		k = "call:" + l.CallID + ":" + l.Dir
	}
	h := sha256.Sum256([]byte(k))
	return hex.EncodeToString(h[:])
}

// Merge derives a record from the lines of its sources. The S-CSCF's or
// the SMSC's line (the client's) says what happened to the call or SMS;
// easyims-chfgw's adds the CHF and fills what the client's lacks. mode is
// the site's charging mode, for a record whose lines don't show it;
// gateway is easyims-chfgw's Diameter identity.
func Merge(lines map[string]Line, mode, gateway string) ChargingRecord {
	var r ChargingRecord
	client, hasClient := lines[SourceSCSCF]
	if !hasClient {
		client, hasClient = lines[SourceSMSC]
	}
	gw, hasGW := lines[SourceCHFGW]
	for src := range lines {
		r.Sources = append(r.Sources, src)
	}
	sort.Strings(r.Sources)
	pick := func(a, b string) string {
		if a != "" {
			return a
		}
		return b
	}
	pickN := func(a, b int64) int64 {
		if a != 0 {
			return a
		}
		return b
	}
	pickI := func(a, b int) int {
		if a != 0 {
			return a
		}
		return b
	}
	var c, g Line
	if hasClient {
		c = client
	}
	if hasGW {
		g = gw
	}
	r.Kind = pick(c.Kind, g.Kind)
	r.Direction = pick(c.Dir, g.Dir)
	r.Subscriber = pick(c.Sub, g.Sub)
	r.OtherParty = pick(c.Other, g.Other)
	r.SessionID = pick(c.Session, g.Session)
	r.CallID = pick(c.CallID, g.CallID)
	r.Requested = pickN(c.Requested, g.Requested)
	r.Granted = pickN(c.Granted, g.Granted)
	r.Used = pickN(c.Used, g.Used)
	r.RCInitial = pickI(c.RCInitial, g.RCInitial)
	r.RCUpdate = pickI(c.RCUpdate, g.RCUpdate)
	r.RCFinal = pickI(c.RCFinal, g.RCFinal)
	r.CCRs = max(c.CCRs, g.CCRs)
	r.Result = pick(c.Result, g.Result)
	r.Policy = c.Policy
	r.Reason = pick(c.Reason, g.Reason)
	r.Peer = pick(c.Peer, g.Peer)
	r.CHF, r.Resource = g.CHF, g.Resource
	start := pickN(c.Setup, g.Setup)
	if start == 0 {
		start = pickN(c.End, g.End)
	}
	r.StartedAt = time.UnixMilli(start).UTC()
	if c.Answer > 0 {
		t := time.UnixMilli(c.Answer).UTC()
		r.AnsweredAt = &t
	}
	if end := pickN(c.End, g.End); end > 0 {
		t := time.UnixMilli(end).UTC()
		r.EndedAt = &t
		if c.Answer > 0 && end >= c.Answer {
			d := (end - c.Answer + 500) / 1000
			r.DurationS = &d
		}
	}
	r.Units = "seconds"
	if r.Kind == KindSMS {
		r.Units = "messages"
	}
	switch {
	case hasGW, gateway != "" && r.Peer == gateway:
		r.Mode = ModeCHF
	case r.Peer != "":
		r.Mode = ModeOCS
	default:
		r.Mode = mode
	}
	return r
}
