// Package callrecords is EasyIMS's durable record of calls (ADR-0036): one
// row per call, built from the S-CSCF's accounting (acc and missed_calls),
// the PSTN gateway's CDR and, while retained, the SIP trace; with the
// usage reports (per subscriber, per day, top callers, PSTN minutes per
// carrier) and the CSV export.
package callrecords

import (
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/ims"
)

// Results of a call.
const (
	ResultAnswered    = "answered"
	ResultBusy        = "busy"
	ResultNoAnswer    = "no_answer"
	ResultCancelled   = "cancelled"
	ResultDeclined    = "declined"
	ResultUnreachable = "unreachable"
	ResultFailed      = "failed"
)

// Directions of a call.
const (
	DirOnNet   = "onnet"
	DirPSTNOut = "pstn_out"
	DirPSTNIn  = "pstn_in"
	DirPBXOut  = "pbx_out" // a subscriber called a linked PBX
	DirPBXIn   = "pbx_in"  // a linked PBX called a subscriber
	DirService = "service" // a test or service short code answered by the gateway
)

// States: open is an answered call whose end has not been seen yet.
const (
	StateOpen  = "open"
	StateFinal = "final"
)

// openLimit is how long an answered call without a BYE stays open; after
// it the record is final without an end (a phone that vanished).
const openLimit = 6 * time.Hour

// Lines are the source rows of one call, as received. They are what the
// record's columns are derived from, again on every new row.
type Lines struct {
	Acc    []agentapi.AccountingRow `json:"acc,omitempty"`
	Missed []agentapi.AccountingRow `json:"missed,omitempty"`
	CDR    []GatewayCDR             `json:"cdr,omitempty"`
}

// GatewayCDR is a line of the PSTN gateway's CDR. Times are Unix seconds
// (fractions allowed), zero when absent.
type GatewayCDR struct {
	UniqueID  string  `json:"uniqueid"`
	Start     float64 `json:"start"`
	Answer    float64 `json:"answer"`
	End       float64 `json:"end"`
	BillSec   int     `json:"billsec"`
	Disp      string  `json:"disposition"`
	Src       string  `json:"src"`
	Dst       string  `json:"dst"`
	Carrier   string  `json:"carrier"`
	IMSCallID string  `json:"ims_callid"`
}

// CallRecord is a call record.
type CallRecord struct {
	ID          uint64     `json:"id"`
	CallID      string     `json:"call_id" doc:"The SIP Call-ID of the call's IMS leg"`
	StartedAt   time.Time  `json:"started_at" doc:"When the INVITE reached the S-CSCF"`
	AnsweredAt  *time.Time `json:"answered_at,omitempty" required:"false"`
	EndedAt     *time.Time `json:"ended_at,omitempty" required:"false" doc:"The hang-up, or the failure that ended the setup"`
	SetupMS     *int64     `json:"setup_ms,omitempty" required:"false" doc:"From the INVITE to the answer (or the failure), with the accounting's one-second resolution"`
	DurationS   *int64     `json:"duration_s,omitempty" required:"false" doc:"From the answer to the hang-up"`
	From        string     `json:"from" doc:"Calling number or user part, without +"`
	To          string     `json:"to" doc:"Number or user part as dialled, without +"`
	Direction   string     `json:"direction" enum:"onnet,pstn_out,pstn_in,pbx,service" doc:"onnet: between subscribers; pstn_out and pstn_in: through the PSTN gateway; pbx: to or from a linked PBX; service: a short code the gateway answers"`
	AccessFrom  string     `json:"access_from" doc:"The caller's access: lte, nr or wifi (comma separated when it changed), empty when unknown or not a UE"`
	AccessTo    string     `json:"access_to" doc:"The called party's access"`
	Result      string     `json:"result" enum:"answered,busy,no_answer,cancelled,declined,unreachable,failed"`
	SIPCode     int        `json:"sip_code" doc:"The final SIP response"`
	SIPReason   string     `json:"sip_reason"`
	ForwardedTo string     `json:"forwarded_to" doc:"The number the call was diverted to (call forwarding), empty when it was not"`
	Voicemail   bool       `json:"voicemail" doc:"The call ended in the caller's or callee's voicemail"`
	Video       bool       `json:"video" doc:"The call carried video (offered and answered)"`
	Carrier     string     `json:"carrier" doc:"The PSTN carrier that carried the call, empty for other calls"`
	Synthetic   bool       `json:"synthetic" doc:"A call of the built-in test phone; left out of usage reports"`
	State       string     `json:"state" enum:"open,final"`
	TraceID     *uint64    `json:"trace_id,omitempty" required:"false" doc:"The SIP trace dialog of the call while the trace still holds it"`
	ChargingID  *uint64    `json:"charging_id,omitempty" required:"false" doc:"The charging record of the call, when it was charged"`
}

// Options are what derivation needs from outside the lines.
type Options struct {
	Now       time.Time
	Synthetic func(number string) bool
}

var numRe = regexp.MustCompile(`[0-9]+`)

// Number reduces a user part to the form the records keep: no "+", and
// the user part of a SIP URI.
func Number(v string) string {
	v = strings.TrimSpace(v)
	if i := strings.Index(v, "@"); i >= 0 {
		v = v[:i]
	}
	v = strings.TrimPrefix(v, "sip:")
	v = strings.TrimPrefix(v, "tel:")
	if i := strings.IndexAny(v, ";?"); i >= 0 {
		v = v[:i]
	}
	return strings.TrimPrefix(v, "+")
}

var histURIRe = regexp.MustCompile(`<(?:sips?|tel):([^>;@]+)[@;>]`)

// forwardedTo reads the last History-Info target when it differs from the
// first (the dialled party).
func forwardedTo(hist string) string {
	m := histURIRe.FindAllStringSubmatch(hist, -1)
	var users []string
	for _, x := range m {
		u := Number(x[1])
		if u == "" || (len(users) > 0 && users[len(users)-1] == u) {
			continue
		}
		users = append(users, u)
	}
	if len(users) < 2 || users[len(users)-1] == users[0] {
		return ""
	}
	return users[len(users)-1]
}

func sec(t int64) time.Time { return time.Unix(t, 0).UTC() }

// Derive builds the record's columns from its source rows. ok is false
// when the rows cannot make a call (for example a BYE alone).
func Derive(callID string, l Lines, opt Options) (r CallRecord, ok bool) {
	if opt.Now.IsZero() {
		opt.Now = time.Now()
	}
	var invites, byes []agentapi.AccountingRow
	for _, a := range l.Acc {
		switch a.Method {
		case "INVITE":
			if strings.HasPrefix(a.SIPCode, "2") {
				invites = append(invites, a)
			}
		case "BYE":
			byes = append(byes, a)
		}
	}
	var missed []agentapi.AccountingRow
	for _, m := range l.Missed {
		if m.Method == "INVITE" {
			missed = append(missed, m)
		}
	}
	if len(invites) == 0 && len(missed) == 0 {
		return r, false
	}
	r.CallID = callID

	// The INVITE rows in order: the first pass names the parties.
	var inv []agentapi.AccountingRow
	inv = append(inv, invites...)
	inv = append(inv, missed...)
	var start int64
	var hist, paniA, paniB, dir string
	var videoO, videoA bool
	for _, a := range inv {
		if ts, err := strconv.ParseInt(a.StartTS, 10, 64); err == nil && ts > 0 && (start == 0 || ts < start) {
			start = ts
		}
		if r.From == "" {
			r.From = Number(a.SrcUser)
		}
		if r.To == "" {
			r.To = Number(a.DstUser)
		}
		if a.Hist != "" && len(a.Hist) > len(hist) {
			hist = a.Hist
		}
		if paniA == "" {
			paniA = a.PaniA
		}
		if paniB == "" {
			paniB = a.PaniB
		}
		videoO = videoO || a.VideoO == "1"
		videoA = videoA || a.VideoA == "1"
		if a.Dir != "" && dir == "" {
			dir = a.Dir
		}
	}
	var firstRow int64
	for _, a := range inv {
		if firstRow == 0 || a.Time < firstRow {
			firstRow = a.Time
		}
	}
	if start == 0 || start > firstRow {
		start = firstRow
	}
	r.StartedAt = sec(start)

	var answer int64
	for _, a := range invites {
		if answer == 0 || a.Time < answer {
			answer = a.Time
		}
	}
	if answer > 0 {
		t := sec(answer)
		r.AnsweredAt = &t
		r.Result, r.SIPCode, r.SIPReason = ResultAnswered, 200, "OK"
		var end int64
		for _, b := range byes {
			if b.Time >= answer && (end == 0 || b.Time < end) {
				end = b.Time
			}
		}
		if end > 0 {
			t := sec(end)
			r.EndedAt = &t
			d := end - answer
			r.DurationS = &d
			r.State = StateFinal
		} else if opt.Now.Sub(t) < openLimit {
			r.State = StateOpen
		} else {
			r.State = StateFinal
		}
		ms := (answer - start) * 1000
		r.SetupMS = &ms
		r.Video = videoO && videoA
	} else {
		last := missed[0]
		for _, m := range missed {
			if m.ID >= last.ID {
				last = m
			}
		}
		// A CANCEL makes the S-CSCF log a 487 and also 408 rows for the
		// branches it tore down: the 487 says what happened.
		for _, m := range missed {
			if m.SIPCode == "487" {
				last = m
			}
		}
		code, _ := strconv.Atoi(last.SIPCode)
		r.SIPCode, r.SIPReason = code, last.SIPReason
		r.Result = resultOf(code)
		t := sec(last.Time)
		r.EndedAt = &t
		ms := (last.Time - start) * 1000
		r.SetupMS = &ms
		r.State = StateFinal
		r.Video = videoO
	}
	if r.SetupMS != nil && *r.SetupMS < 0 {
		z := int64(0)
		r.SetupMS = &z
	}

	r.AccessFrom, _, _ = ims.ParsePANI(paniA)
	r.AccessTo, _, _ = ims.ParsePANI(paniB)
	r.ForwardedTo = forwardedTo(hist)
	r.Voicemail = dir == "vm" || strings.Contains(hist, "@vm.")
	switch dir {
	case "gw_out":
		r.Direction = DirPSTNOut
		if strings.HasPrefix(r.To, "*") || strings.HasPrefix(r.To, "#") || strings.HasPrefix(r.To, "%23") {
			r.Direction = DirService
		}
	case "gw_in":
		r.Direction = DirPSTNIn
	default:
		r.Direction = DirOnNet
	}
	for _, c := range l.CDR {
		if c.Carrier != "" {
			r.Carrier = c.Carrier
			break
		}
	}
	// A call the S-CSCF logged as on-net but the gateway's CDR claims by
	// Call-ID went out through the gateway (the HSS's 604 sent it there
	// from a failure route, where the accounting's direction is lost).
	if r.Direction == DirOnNet && r.Carrier != "" {
		r.Direction = DirPSTNOut
		if strings.HasPrefix(r.To, "*") || strings.HasPrefix(r.To, "#") || strings.HasPrefix(r.To, "%23") {
			r.Direction = DirService
		}
	}
	// The gateway names a PBX link "pbx:<id>" in its CDR: not a carrier.
	if id, ok := strings.CutPrefix(r.Carrier, "pbx:"); ok {
		r.Carrier = id
		switch r.Direction {
		case DirPSTNOut:
			r.Direction = DirPBXOut
		case DirPSTNIn:
			r.Direction = DirPBXIn
		}
	}
	if opt.Synthetic != nil {
		r.Synthetic = opt.Synthetic(r.From) || opt.Synthetic(r.To)
	}
	return r, true
}

// resultOf maps the final failure response of a call to a result.
func resultOf(code int) string {
	switch code {
	case 486, 600:
		return ResultBusy
	case 603:
		return ResultDeclined
	case 487:
		return ResultCancelled
	case 408:
		return ResultNoAnswer
	case 480:
		return ResultUnreachable
	}
	return ResultFailed
}

// digits keeps a number's digits.
func digits(s string) string { return strings.Join(numRe.FindAllString(s, -1), "") }

// sameNumber says two numbers are the same party: equal digits, or the
// same last seven (national and international forms).
func sameNumber(a, b string) bool {
	a, b = digits(a), digits(b)
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	if len(a) < 7 || len(b) < 7 {
		return false
	}
	return a[len(a)-7:] == b[len(b)-7:]
}
