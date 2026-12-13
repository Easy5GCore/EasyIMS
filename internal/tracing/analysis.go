package tracing

import (
	"context"
	"fmt"
	"iter"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Hop is one step of the path a request (or its final answer) took.
type Hop struct {
	TS     time.Time `json:"ts"`
	From   string    `json:"from"`
	To     string    `json:"to"`
	Label  string    `json:"label"`
	Error  bool      `json:"error"`
	Proto  string    `json:"proto"`
	ID     uint64    `json:"id" doc:"Message id"`
	Status int       `json:"status"`
}

// LogLine is a journald line from a unit involved in the dialog.
type LogLine struct {
	TS       time.Time `json:"ts"`
	Unit     string    `json:"unit"`
	Priority int       `json:"priority"`
	Message  string    `json:"message"`
	Match    bool      `json:"match" doc:"Mentions the Call-ID, a Diameter Session-Id or the user"`
}

// Analysis explains what happened to a call or registration.
type Analysis struct {
	Verdict   string    `json:"verdict" enum:"ok,failed,incomplete,in_progress"`
	Headline  string    `json:"headline"`
	Details   []string  `json:"details"`
	FailedAt  string    `json:"failed_at,omitempty" required:"false" doc:"The function that rejected the request or stopped answering"`
	Path      []Hop     `json:"path"`
	Units     []string  `json:"units"`
	Logs      []LogLine `json:"logs"`
	LogsError string    `json:"logs_error,omitempty" required:"false"`
	From      time.Time `json:"from" doc:"Start of the log window"`
	Until     time.Time `json:"until"`
}

var sipExplain = map[int]string{
	400: "the request was malformed or lacked a header this function needs",
	402: "payment required: the charging system refused the session",
	403: "forbidden: the function refused the request — typically an unknown or barred user, a UE that is not registered, or a policy check",
	404: "not found: the called user or number does not exist here",
	405: "this function does not accept the method",
	406: "not acceptable: the I-CSCF only accepts REGISTER and dialog-initiating requests from outside",
	408: "request timeout: a function further on did not answer in time",
	420: "bad extension: an option the UE required is not supported",
	421: "extension required: the UE did not offer an extension this function needs (for example sec-agree for IPsec)",
	423: "interval too brief: the requested registration time is shorter than allowed",
	480: "temporarily unavailable: the called user is not registered or cannot be reached",
	481: "the dialog or transaction does not exist (any more)",
	482: "loop detected",
	483: "too many hops: the request is looping between functions",
	484: "address incomplete",
	486: "busy here",
	487: "the request was cancelled",
	488: "not acceptable here: the media offer (codecs, ports, preconditions) was refused",
	489: "bad event: the subscription package is not supported",
	494: "security agreement required (IPsec negotiation)",
	500: "server internal error: the function failed while handling the request — its log below usually says why",
	501: "not implemented",
	502: "bad gateway: a function further on returned an invalid answer",
	503: "service unavailable: this function, or one it depends on (HSS, PCRF, application server), is down, overloaded or has no route",
	504: "server time-out: a function further on (or the HSS) did not answer in time",
	580: "precondition failure: the QoS resources (dedicated bearer via Rx/PCRF) could not be reserved",
	600: "busy everywhere",
	603: "declined",
	604: "does not exist anywhere",
}

var diameterExplain = map[int]string{
	3002: "unable to deliver: no Diameter route or peer for the destination — the peer is down or not configured",
	3003: "realm not served",
	3004: "the peer is too busy",
	3005: "loop detected",
	4001: "authentication rejected",
	5001: "the HSS does not know this user: the IMSI/IMPI or IMPU is not provisioned (add the subscriber in the HSS)",
	5002: "the private and public identities do not belong to the same subscription",
	5003: "the identity is not registered",
	5004: "roaming not allowed: the HSS refused the visited network (P-Visited-Network-ID)",
	5005: "the identity is already registered at another S-CSCF",
	5006: "the requested authentication scheme is not allowed for this subscriber (for example AKA vs. MD5)",
	5007: "identities in an assignment type the HSS does not accept",
	5008: "too much data for the request",
	5011: "this request type is not supported for the user data",
	5012: "unable to comply: the peer failed to process the request — its log usually says why",
	5030: "user unknown",
	5061: "invalid service information in the Rx request",
	5062: "the requested flows are not authorised",
	5063: "the requested service is not authorised by the policy",
	5065: "no IP-CAN session: the PCRF has no session for the UE address (Framed-IP-Address) — the UE's IMS PDN is not known to the PCRF",
	4010: "credit limit reached",
	4012: "end user service denied by charging",
}

func explainSIP(code int) string {
	if e, ok := sipExplain[code]; ok {
		return e
	}
	switch {
	case code >= 600:
		return "a global failure"
	case code >= 500:
		return "a server failure"
	case code >= 400:
		return "the request was refused"
	case code >= 300:
		return "the request was redirected"
	}
	return ""
}

var roleHints = map[string]string{
	RolePCSCF: "Check that kamailio-pcscf is running and that the UE reaches the P-CSCF address (and IPsec ports).",
	RoleICSCF: "Check that kamailio-icscf is running and its Diameter connection to the HSS is up.",
	RoleSCSCF: "Check that kamailio-scscf is running and its Diameter connection to the HSS is up.",
	RoleHSS:   "Check that pyhss-diameter is running and the CSCFs are connected to it.",
	RoleTAS:   "Check that the application server (TAS) is running and reachable from the S-CSCF.",
	RolePCRF:  "Check the Rx connection from the P-CSCF to the PCRF (Open5GS) and that the PCRF is running.",
	RoleOCS:   "Check the Charging page's Status: the S-CSCF's and the SMSC's connections to the OCS (or the CHF gateway and its CHFs), and the subscriber's account and balance on the charging system.",
}

// requestPath writes the hops of a request in time order: "UE → P-CSCF →
// S-CSCF", and ", then S-CSCF → PSTN GW" for a hop that does not continue
// from the last one (a proxy trying elsewhere after a failure). A hop seen
// again (a retransmission, or a second capture point) is left out.
func requestPath(hops iter.Seq2[string, string]) string {
	var b strings.Builder
	last := ""
	seen := map[[2]string]bool{}
	for from, to := range hops {
		if from == to || seen[[2]string{from, to}] {
			continue
		}
		seen[[2]string{from, to}] = true
		switch {
		case last == "":
			b.WriteString(from + " → " + to)
		case from == last:
			b.WriteString(" → " + to)
		default:
			b.WriteString(", then " + from + " → " + to)
		}
		last = to
	}
	return b.String()
}

// settledBy is the index of the final response that settled a transaction
// for its originator: the last one sent to it, else the last one seen.
func settledBy(statuses []int, to []string, origin string) int {
	for i := len(statuses) - 1; i >= 0; i-- {
		if origin != "" && to[i] == origin {
			return i
		}
	}
	return len(statuses) - 1
}

// Analysis explains a dialog's outcome with the logs of the units involved.
func (s *Service) Analysis(ctx context.Context, id uint64) (*Analysis, error) {
	d, msgs, _, err := s.flowData(ctx, id)
	if err != nil {
		return nil, err
	}
	l := newLabeller(s.cachedTopology(ctx))
	l.learn(msgs)
	name := func(i int) string { return l.parts[i].Label }
	type lab struct {
		m        *msgRow
		from, to string
	}
	var all []lab
	for _, m := range msgs {
		sr, dr := l.roleOf(m.Src, m.Proto), l.roleOf(m.Dst, m.Proto)
		all = append(all, lab{m, name(l.column(m.Src, dr, m.Proto)), name(l.column(m.Dst, sr, m.Proto))})
	}
	a := &Analysis{Details: []string{}, Path: []Hop{}, Units: []string{}, Logs: []LogLine{}}
	hop := func(x lab) Hop {
		return Hop{TS: x.m.TS, From: x.from, To: x.to, Label: flowLabel(x.m), Error: isError(x.m), Proto: x.m.Proto, ID: x.m.ID, Status: x.m.Status}
	}
	method := d.Method
	what := strings.ToUpper(method)
	if d.Kind == "registration" {
		what = "registration"
	} else if d.Kind == "call" {
		what = "call"
	}

	// Diameter errors and unanswered Diameter requests, in time order.
	var diaErrs []string
	answered := map[string]bool{}
	for _, x := range all {
		if x.m.Proto == "diameter" && !x.m.IsRequest {
			answered[x.m.SessionID+"|"+strings.TrimSuffix(x.m.Method, "A")] = true
			if isError(x.m) {
				e := fmt.Sprintf("%s answered the %s with %d %s", x.from, strings.TrimSuffix(x.m.Method, "A")+"R", x.m.Status, diaResultName(x.m))
				if ex := diameterExplain[x.m.Status]; ex != "" {
					e += ": " + ex
				}
				diaErrs = append(diaErrs, e)
			}
		}
	}
	for _, x := range all {
		if x.m.Proto == "diameter" && x.m.IsRequest && !answered[x.m.SessionID+"|"+strings.TrimSuffix(x.m.Method, "R")] {
			diaErrs = append(diaErrs, fmt.Sprintf("%s sent %s to %s and got no answer", x.from, x.m.Method, x.to))
		}
		// N5 failures: the P-CSCF carries on without them (no QoS flow for
		// a call, no N5 session for a registration).
		if x.m.Proto == "n5" && isError(x.m) {
			var e string
			if x.m.Status < 100 {
				e = fmt.Sprintf("The N5 %s from %s to %s got %s", x.m.Method, x.to, x.from, x.m.Summary)
			} else {
				e = fmt.Sprintf("%s answered the N5 %s from %s with %s", x.from, x.m.Method, x.to, x.m.Summary)
			}
			if p := n5Problem(x.m.Payload); p != "" {
				e += " (" + p + ")"
			}
			diaErrs = append(diaErrs, e+"; "+x.to+" went on without it.")
		}
	}

	if d.Kind == "diameter" {
		for _, x := range all {
			a.Path = append(a.Path, hop(x))
		}
		switch d.State {
		case "ok":
			a.Verdict, a.Headline = "ok", fmt.Sprintf("%s succeeded (%d %s)", d.Method, d.FinalStatus, d.FinalReason)
		case "failed":
			a.Verdict, a.Headline = "failed", fmt.Sprintf("%s failed: %d %s", d.Method, d.FinalStatus, d.FinalReason)
			if len(all) > 0 {
				a.FailedAt = all[len(all)-1].from
			}
		default:
			a.Verdict, a.Headline = "incomplete", fmt.Sprintf("%s got no answer", d.Method)
		}
		a.Details = append(a.Details, diaErrs...)
	} else {
		// The last transaction of the initial method.
		last := 0
		for _, x := range all {
			if x.m.Proto == "sip" && x.m.IsRequest && x.m.Method == method && x.m.CSeq > last {
				last = x.m.CSeq
			}
		}
		var reqs, finals []lab
		var provisional []lab
		for _, x := range all {
			if x.m.Proto != "sip" || x.m.Method != method || x.m.CSeq != last {
				if x.m.Proto == "diameter" || x.m.Proto == "n5" {
					a.Path = append(a.Path, hop(x))
				}
				continue
			}
			switch {
			case x.m.IsRequest:
				reqs = append(reqs, x)
			case x.m.Status >= 200:
				finals = append(finals, x)
			default:
				provisional = append(provisional, x)
			}
			a.Path = append(a.Path, hop(x))
		}
		slices.SortStableFunc(a.Path, func(p, q Hop) int { return p.TS.Compare(q.TS) })
		if p := requestPath(func(yield func(from, to string) bool) {
			for _, r := range reqs {
				if !yield(r.from, r.to) {
					return
				}
			}
		}); p != "" {
			a.Details = append(a.Details, "The "+strings.ToUpper(method)+" went "+p+".")
		}
		switch {
		case len(finals) == 0:
			recent := time.Since(d.LastTS) < 32*time.Second
			a.Verdict = "incomplete"
			if recent {
				a.Verdict = "in_progress"
			}
			if len(reqs) == 0 {
				a.Headline = "Only responses of this " + what + " were seen: tracing started after the request was sent"
				break
			}
			lastReq := reqs[len(reqs)-1]
			reached := lastReq.to
			answeredBy := false
			for _, p := range provisional {
				if p.from == reached {
					answeredBy = true
				}
			}
			forwarded := false
			for _, r := range reqs {
				if r.from == reached && r.m.TS.After(lastReq.m.TS) {
					forwarded = true
				}
			}
			a.FailedAt = reached
			switch {
			case answeredBy && !forwarded:
				a.Headline = fmt.Sprintf("%s received the %s and answered 100 Trying, but never forwarded it or sent a final response", reached, strings.ToUpper(method))
			default:
				a.Headline = fmt.Sprintf("%s sent the %s to %s, which never answered", lastReq.from, strings.ToUpper(method), reached)
			}
			if recent {
				a.Headline += " (yet — the last message is under 32 s old)"
			}
			if h := roleHints[reached]; h != "" {
				a.Details = append(a.Details, h)
			}
		default:
			// The first failure response is where the request was rejected;
			// later ones are the same answer relayed back. A failure the
			// originator never got is a detour, not the outcome: the S-CSCF
			// tries the I-CSCF first for a number outside the IMS and, on
			// its 604, breaks out to the PSTN gateway.
			statuses, tos := make([]int, len(finals)), make([]string, len(finals))
			for i, f := range finals {
				statuses[i], tos[i] = f.m.Status, f.to
			}
			origin := ""
			if len(reqs) > 0 {
				origin = reqs[0].from
			}
			final := finals[settledBy(statuses, tos, origin)]
			var fail *lab
			for i := range finals {
				if finals[i].m.Status >= 300 {
					if final.m.Status < 300 {
						if finals[i].m.Status != 401 && finals[i].m.Status != 407 {
							a.Details = append(a.Details, fmt.Sprintf("%s answered %d %s to %s, which then routed the %s elsewhere.",
								finals[i].from, finals[i].m.Status, finals[i].m.reasonText(), finals[i].to, what))
						}
						continue
					}
					fail = &finals[i]
					break
				}
			}
			switch {
			case fail == nil:
				a.Verdict = "ok"
				switch d.Kind {
				case "registration":
					if d.State == "deregistered" {
						a.Headline = "Deregistered (" + strconv.Itoa(final.m.Status) + " " + final.m.reasonText() + ")"
					} else {
						a.Headline = "Registered (" + strconv.Itoa(final.m.Status) + " " + final.m.reasonText() + ")"
					}
				case "call":
					a.Headline = "Call answered (" + strconv.Itoa(final.m.Status) + " " + final.m.reasonText() + ")"
					if d.State == "ended" {
						a.Headline += " and ended normally"
					}
				default:
					a.Headline = strings.ToUpper(method) + " succeeded (" + strconv.Itoa(final.m.Status) + " " + final.m.reasonText() + ")"
				}
			case fail.m.Status == 401 || fail.m.Status == 407:
				a.Verdict, a.FailedAt = "failed", "UE"
				a.Headline = fmt.Sprintf("%s challenged the %s (%d) and no authenticated request followed", fail.from, what, fail.m.Status)
				a.Details = append(a.Details, "The UE did not answer the challenge: it could not compute the AKA response (the SIM's K/OPc or SQN differ from the HSS, or the UE rejected the network's AUTN), or the second request never reached the IMS.")
			case fail.m.Status == 487:
				a.Verdict = "ok"
				a.Headline = "The " + what + " was cancelled by the caller (487)"
			default:
				a.Verdict, a.FailedAt = "failed", fail.from
				a.Headline = fmt.Sprintf("%s rejected the %s: %d %s", fail.from, what, fail.m.Status, fail.m.reasonText())
				if ex := explainSIP(fail.m.Status); ex != "" {
					a.Details = append(a.Details, strconv.Itoa(fail.m.Status)+" means "+ex+".")
				}
				if h := roleHints[fail.from]; h != "" && fail.m.Status >= 500 {
					a.Details = append(a.Details, h)
				}
			}
		}
		a.Details = append(a.Details, diaErrs...)
	}

	// Logs of the units involved, around the dialog.
	a.From, a.Until = d.FirstTS.Add(-5*time.Second), d.LastTS.Add(5*time.Second)
	for _, p := range l.parts {
		for _, u := range roleUnits[p.Role] {
			if !slices.Contains(a.Units, u) {
				a.Units = append(a.Units, u)
			}
		}
	}
	if d.Kind == "call" && slices.ContainsFunc(l.parts, func(p Participant) bool { return p.Role == RolePCSCF }) {
		a.Units = append(a.Units, "rtpengine-daemon.service")
	}
	needles := []string{}
	if d.Kind != "diameter" {
		needles = append(needles, d.Key)
	}
	for _, m := range msgs {
		if m.SessionID != "" && !slices.Contains(needles, m.SessionID) {
			needles = append(needles, m.SessionID)
		}
		for _, i := range m.Idents {
			if len(i) >= 5 && !slices.Contains(needles, i) {
				needles = append(needles, i)
			}
		}
	}
	var errs []string
	for _, u := range a.Units {
		lines, err := s.agent.JournalRange(ctx, u, a.From, a.Until, 500)
		if err != nil {
			errs = append(errs, u+": "+err.Error())
			continue
		}
		for _, ln := range lines {
			if ln.TS.Before(a.From) || ln.TS.After(a.Until) {
				continue
			}
			match := false
			for _, n := range needles {
				if n != "" && strings.Contains(ln.Message, n) {
					match = true
					break
				}
			}
			a.Logs = append(a.Logs, LogLine{TS: ln.TS, Unit: u, Priority: ln.Priority, Message: ln.Message, Match: match})
		}
	}
	slices.SortStableFunc(a.Logs, func(p, q LogLine) int { return p.TS.Compare(q.TS) })
	if len(errs) > 0 {
		a.LogsError = strings.Join(errs, "; ")
	}
	return a, nil
}

// diaResultName is the result name kept in a Diameter answer's summary
// ("UAA Cx 5001 DIAMETER_ERROR_USER_UNKNOWN").
func diaResultName(m *msgRow) string {
	f := strings.Fields(m.Summary)
	if i := slices.Index(f, strconv.Itoa(m.Status)); i >= 0 {
		return strings.Join(f[i+1:], " ")
	}
	return ""
}

func (m *msgRow) reasonText() string {
	_, r, _ := strings.Cut(m.Summary, " ")
	return r
}
