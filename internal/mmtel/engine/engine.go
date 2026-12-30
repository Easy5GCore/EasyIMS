// Package engine decides what the TAS does with a call: the MMTel service
// logic of TS 24.604 (diversion), TS 24.607/24.608 (identity
// presentation and restriction), TS 24.611 (barring, anonymous call
// rejection), the conference factory of TS 24.147 and dialled feature
// codes (features.go). kamailio-tas asks
// for a Decision on every initial INVITE it gets over ISC and carries it
// out; the SIP mechanics (timers, failure routes, headers) stay in the
// Kamailio script. Decisions are pure functions of the request and the
// subscriber's simservs document, so every rule here is unit-tested.
package engine

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/paulmataruso/easyims/internal/mmtel/simservs"
)

// Config is the network-wide service configuration.
type Config struct {
	Domain string
	// Numbering classifies dialled numbers for barring.
	CountryCode string // home country calling code, e.g. "1"
	IntlPrefix  string // e.g. "011" or "00"
	TrunkPrefix string // national trunk prefix, e.g. "0"; may be blank
	// MaxDiversions stops forwarding loops (TS 24.604 §4.5.2.6.1).
	MaxDiversions int
	// UnregisteredIsUnreachable lets a not-reachable rule cover users
	// who are not registered when no not-registered rule matches.
	UnregisteredIsUnreachable bool
	// DefaultNoReplyTimer applies when the document sets none.
	DefaultNoReplyTimer int
	// Notify181 sends "181 Call Is Being Forwarded" to the caller.
	Notify181 bool
	// DiversionHeader also adds an RFC 5806 Diversion header (for
	// carriers that ignore History-Info).
	DiversionHeader bool
	// Conference: the factory URIs UEs dial (TS 24.147, TS 23.003
	// §13.10) and where the focus listens.
	ConferenceEnabled bool
	FactoryURIs       []string
	FocusHost         string // host[:port] of the conference focus
	// DNDCode is the response for Do Not Disturb.
	DNDCode int
	// EnforceOCB, EnforceICB, EnforceCDIV, EnforceOIR switch service
	// families off network-wide (the document is kept).
	DisableCDIV, DisableICB, DisableOCB, DisableOIR, DisableOIP, DisableTIR bool
	// Emergency numbers are never barred or made anonymous here: the
	// S-CSCF's emergency handling answers them (TS 22.088 §1.4).
	Emergency []string
	// FeatureCodes maps features (Features) to the codes phones dial;
	// empty switches dialled codes off.
	FeatureCodes map[string]string
	// FeatureAnswer is the response that ends a change code's call.
	FeatureAnswer int
	// Voicemail: deposits and the pilot number (voicemail.go).
	Voicemail Voicemail
	// Location reads validity times that carry no zone and is the zone
	// they are meant in; nil is UTC.
	Location *time.Location
	// Now is the clock for validity conditions; nil is time.Now.
	Now func() time.Time
	// UnknownBarringMatches makes a barring rule with a condition the
	// engine cannot evaluate count as matching (see condsHold).
	UnknownBarringMatches bool
}

func (c Config) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// Request is what kamailio-tas tells the engine about an initial request.
type Request struct {
	Case     string // "orig" or "term" (P-Served-User sescase)
	RegState string // "reg" or "unreg"
	Served   string // P-Served-User URI
	RURI     string
	From     string // From URI
	PAI      string // P-Asserted-Identity URI (first), "" when absent
	Privacy  string // Privacy header value of the request
	History  string // History-Info header values, comma-joined
	Video    bool   // the offer has a video m-line
	CallID   string
}

// Subscriber is the served user's service data.
type Subscriber struct {
	IMSI   string
	MSISDN string
	Doc    simservs.Services
	DND    bool
	// Mailbox is the subscriber's voicemail box (ADR-0033).
	Mailbox Mailbox
}

// Decision is the flat JSON the Kamailio script reads with jansson.
type Decision struct {
	V      int    `json:"v"`
	Known  bool   `json:"known"`  // the served user has service data
	Action string `json:"action"` // continue, reject, divert, conference, feature, voicemail
	Code   int    `json:"code,omitempty"`
	Reason string `json:"reason,omitempty"`
	// Service names the service behind the action, for logs and metrics.
	Service string `json:"service,omitempty"`

	// Divert (now, or on an event below): new Request-URI and the
	// History-Info / Diversion headers to put in place of the old ones.
	Target    string `json:"target,omitempty"`
	History   string `json:"hi,omitempty"`
	Diversion string `json:"div,omitempty"`
	Notify    int    `json:"notify,omitempty"` // send 181 first

	// Event diversions for the terminating leg (CFB, CFNR, CFNRc).
	Busy        string `json:"busy,omitempty"`
	BusyHI      string `json:"busy_hi,omitempty"`
	BusyDiv     string `json:"busy_div,omitempty"`
	NoAnswer    string `json:"noans,omitempty"`
	NoAnswerHI  string `json:"noans_hi,omitempty"`
	NoAnswerDiv string `json:"noans_div,omitempty"`
	Timer       int    `json:"timer,omitempty"` // no-reply timer, seconds
	Unreach     string `json:"unreach,omitempty"`
	UnreachHI   string `json:"unreach_hi,omitempty"`
	UnreachDiv  string `json:"unreach_div,omitempty"`
	EventNotify int    `json:"ev_notify,omitempty"`

	// Identity: Privacy to add (orig, OIR), hide the caller (term, OIP
	// off), hide the answering party (TIR) or strip the connected
	// identity (TIP off).
	Privacy    string `json:"privacy,omitempty"`
	Anonymize  int    `json:"anon,omitempty"`
	HideCaller int    `json:"hide_caller,omitempty"`
	TIR        int    `json:"tir,omitempty"`
	StripCOLP  int    `json:"strip_colp,omitempty"`

	// Conference: where the factory request goes.
	Focus string `json:"focus,omitempty"`
	Room  string `json:"room,omitempty"`

	// Feature codes: a change code ("feature": easyims-mmtel makes the
	// change and fills in Code and Reason, which end the call), or the
	// Request-URI without a per-call code.
	Feature string `json:"feature,omitempty"`
	Number  string `json:"number,omitempty"`
	RURI    string `json:"ruri,omitempty"`
	// Prompt: a change code's spoken confirmation is on; the TAS sends the
	// call to the conference focus, which plays these Asterisk sounds
	// (joined with &) instead of ending the call with Code.
	Prompt string `json:"prompt,omitempty"`

	// Voicemail retrieval (action "voicemail"): main plays the mailbox
	// VMBox without a PIN (the caller's own); login asks for a mailbox
	// number and PIN.
	VMBox  string `json:"vm_box,omitempty"`
	VMMode string `json:"vm_mode,omitempty"`
}

// Lookup finds a subscriber by an identity (IMPU, MSISDN or IMSI form).
type Lookup func(identity string) (Subscriber, bool, error)

// Decide runs the service logic for one request.
func Decide(cfg Config, req Request, lookup Lookup) (Decision, error) {
	d := Decision{V: 1, Action: "continue"}
	if req.Case != "orig" && req.Case != "term" {
		return d, fmt.Errorf("case %q is neither orig nor term", req.Case)
	}
	if req.Case == "orig" && cfg.ConferenceEnabled && isFactory(cfg, req.RURI) {
		room := "conf-" + roomID(req.CallID)
		d.Action, d.Service = "conference", "CONF"
		d.Room = room
		d.Focus = "sip:" + room + "@" + cfg.FocusHost
		return d, nil
	}
	sub, ok, err := lookup(req.Served)
	if err != nil {
		return d, err
	}
	d.Known = ok
	if req.Case == "orig" {
		once := ""
		// A diverted leg (below) was not dialled by this caller.
		if h, hit := matchFeature(cfg, req.RURI); hit && !strings.Contains(req.History, "cause=") {
			if off, why := featureDisabled(cfg, h.Feature); off && h.Refuse == 0 {
				h.Refuse, h.Why = 403, why
			}
			if !PerCall(h.Feature) || h.Refuse != 0 {
				d.Action, d.Service, d.Feature, d.Number = "feature", featureService(h.Feature), h.Feature, h.Number
				d.Code, d.Reason = h.Refuse, h.Why
				return d, nil
			}
			req.RURI, d.RURI, once = h.URI, h.URI, h.Feature
		}
		if once == "" && !isEmergency(cfg, req.RURI) {
			if v, hit := voicemailAccess(cfg, req, sub, ok, d); hit {
				return v, nil
			}
		}
		if !ok {
			return callerID(cfg, req, simservs.Services{}, d, once), nil
		}
		return decideOrig(cfg, req, sub, d, once), nil
	}
	if !ok {
		return d, nil
	}
	return decideTerm(cfg, req, sub, d), nil
}

// callerID applies OIR: the document's default, or a per-call code (once)
// that overrides it.
func callerID(cfg Config, req Request, s simservs.Services, d Decision, once string) Decision {
	switch {
	case once == FeatureHideOnce:
		d.Privacy, d.Anonymize, d.Service = "id", 1, "OIR"
	case once == FeatureShowOnce:
		// Privacy: none asks for presentation (TS 24.607 §4.5.2.4) and
		// replaces any Privacy the phone set itself.
		d.Privacy, d.Service = "none", "OIR"
	case !cfg.DisableOIR && s.OIR.Present && s.OIR.Active && s.OIR.Restricted:
		// Temporary mode: the UE may ask for presentation per call with
		// Privacy: none (TS 24.607 §4.5.2.4).
		if !privacyHas(req.Privacy, "none") && !privacyHas(req.Privacy, "id") {
			d.Privacy, d.Anonymize, d.Service = "id", 1, "OIR"
		}
	}
	return d
}

func decideOrig(cfg Config, req Request, sub Subscriber, d Decision, once string) Decision {
	s := sub.Doc
	// A request this TAS diverted comes back through the S-CSCF's
	// originating route (Kamailio re-runs the caller's originating iFCs
	// after a retarget). The caller's services already ran on the first
	// pass, and the new target was not dialled by the caller, so barring
	// it would be wrong: pass it through.
	if strings.Contains(req.History, "cause=") {
		d.Reason = "diverted"
		return d
	}
	if isEmergency(cfg, req.RURI) {
		d.Reason = "emergency"
		return d
	}
	if !cfg.DisableOCB && s.OCB.Present && s.OCB.Active {
		called := uriUser(req.RURI)
		class := classify(cfg, called)
		in := evalIn{Called: called, Class: class, Video: req.Video}
		if r, ok := firstBarring(cfg, s.OCB.Rules, in, false); ok && r.Allow != nil && !*r.Allow {
			d.Action, d.Code, d.Reason, d.Service = "reject", 603, "Decline", "OCB"
			d.Privacy = ""
			return d
		}
	}
	d = callerID(cfg, req, s, d, once)
	if !cfg.DisableTIR && s.TIP.Present && !s.TIP.Active {
		d.StripCOLP = 1
	}
	return d
}

func decideTerm(cfg Config, req Request, sub Subscriber, d Decision) Decision {
	s := sub.Doc
	caller := req.PAI
	if caller == "" {
		caller = req.From
	}
	anonymous := req.PAI == "" || privacyHas(req.Privacy, "id") || isAnonymousURI(req.From) && req.PAI == ""
	diverted := strings.Contains(req.History, "cause=")
	in := evalIn{Caller: caller, Anonymous: anonymous, Diverted: diverted, Video: req.Video}

	if !cfg.DisableICB && s.ICB.Present && s.ICB.Active {
		if r, ok := firstBarring(cfg, s.ICB.Rules, in, true); ok && r.Allow != nil && !*r.Allow {
			d.Action, d.Service = "reject", "ICB"
			if r.Cond.Anonymous {
				d.Code, d.Reason, d.Service = 433, "Anonymity Disallowed", "ACR"
			} else {
				d.Code, d.Reason = 603, "Decline"
			}
			return d
		}
	}
	if sub.DND && cfg.Voicemail.Enabled && sub.Mailbox.on() && sub.Mailbox.Busy {
		// Do Not Disturb sends callers to voicemail when the mailbox takes
		// busy calls.
		if hist := parseHistory(req.History); diversions(hist) < maxDiv(cfg) {
			d = voicemailNow(cfg, sub.Mailbox.Box, d, hist, servedURI(req.Served, req.RURI), 486)
			d.Service = "DND"
			return d
		}
	}
	if sub.DND {
		code := cfg.DNDCode
		if code == 0 {
			code = 486
		}
		d.Action, d.Code, d.Reason, d.Service = "reject", code, reasonFor(code), "DND"
		return d
	}
	if !cfg.DisableOIP && s.OIP.Present && !s.OIP.Active {
		d.HideCaller = 1
	}
	if !cfg.DisableTIR && s.TIR.Present && s.TIR.Active {
		d.TIR = 1
	}
	cdivOn := !cfg.DisableCDIV && s.CDIV.Present && s.CDIV.Active
	if !cdivOn && !(cfg.Voicemail.Enabled && sub.Mailbox.on()) {
		return d
	}
	hist := parseHistory(req.History)
	if diversions(hist) >= maxDiv(cfg) {
		return d // TS 24.604 §4.5.2.6.1: no further diversion
	}
	served := servedURI(req.Served, req.RURI)
	unreg := req.RegState == "unreg"
	if !cdivOn {
		// Voicemail only.
		if unreg {
			return voicemailDivert(cfg, sub, d, hist, served)
		}
		return voicemailEvents(cfg, sub, d, hist, served)
	}
	// Setup-time rules: unconditional ones, and not-registered ones when
	// the user is not registered. A not-reachable rule then covers an
	// unregistered user when the network says so and nothing else
	// matched (IR.92 phones set CFNL and CFNRc together, others only
	// CFNRc).
	r, ok := firstForward(cfg, s.CDIV.Rules, in, func(c simservs.Conditions) bool {
		return !c.HasEvent() && (!c.NotRegistered || unreg)
	})
	if !ok && unreg && cfg.UnregisteredIsUnreachable {
		r, ok = firstForward(cfg, s.CDIV.Rules, in, func(c simservs.Conditions) bool {
			return c.NotReachable && !c.Busy && !c.NoAnswer
		})
	}
	if ok {
		if r.Target == "" {
			return d // an empty target ends the rule set (TS 24.604 §4.9.1.4)
		}
		if target, okT := targetURI(cfg, r.Target, sub, served); okT {
			cause, svc := 302, "CFU"
			switch {
			case r.Cond.NotRegistered:
				cause, svc = 404, "CFNL"
			case r.Cond.NotReachable:
				cause, svc = 503, "CFNRc"
			}
			d.Action, d.Service = "divert", svc
			d.Target = target
			d.History = historyWith(hist, served, target, cause)
			if cfg.DiversionHeader {
				d.Diversion = diversionHeader(served, cause, diversions(hist)+1)
			}
			if cfg.Notify181 && r.NotifyCaller {
				d.Notify = 1
			}
			return d
		}
	}
	if unreg {
		return voicemailDivert(cfg, sub, d, hist, served)
	}
	event := func(pick func(simservs.Conditions) bool, cause int) (string, string, string, bool) {
		r, ok := firstForward(cfg, s.CDIV.Rules, in, func(c simservs.Conditions) bool {
			return pick(c) && !c.NotRegistered
		})
		if !ok || r.Target == "" {
			return "", "", "", false
		}
		t, okT := targetURI(cfg, r.Target, sub, served)
		if !okT {
			return "", "", "", false
		}
		div := ""
		if cfg.DiversionHeader {
			div = diversionHeader(served, cause, diversions(hist)+1)
		}
		return t, historyWith(hist, served, t, cause), div, r.NotifyCaller
	}
	var notify bool
	var n bool
	d.Busy, d.BusyHI, d.BusyDiv, n = event(func(c simservs.Conditions) bool { return c.Busy }, 486)
	notify = notify || n
	d.NoAnswer, d.NoAnswerHI, d.NoAnswerDiv, n = event(func(c simservs.Conditions) bool { return c.NoAnswer }, 408)
	notify = notify || n
	d.Unreach, d.UnreachHI, d.UnreachDiv, n = event(func(c simservs.Conditions) bool { return c.NotReachable }, 503)
	notify = notify || n
	if d.NoAnswer != "" {
		d.Timer = s.CDIV.NoReplyTimer
		if d.Timer == 0 {
			d.Timer = cfg.DefaultNoReplyTimer
		}
		if d.Timer < 5 || d.Timer > 180 {
			d.Timer = 20
		}
	}
	if notify && cfg.Notify181 {
		d.EventNotify = 1
	}
	if d.Busy != "" || d.NoAnswer != "" || d.Unreach != "" {
		d.Service = "CDIV"
	}
	return voicemailEvents(cfg, sub, d, hist, served)
}

// isEmergency: the Request-URI is an emergency service URN or one of the
// emergency numbers (as dialled, any phone-context ignored).
func isEmergency(cfg Config, ruri string) bool {
	low := strings.ToLower(strings.TrimSpace(strings.Trim(strings.TrimSpace(ruri), "<>")))
	if strings.HasPrefix(low, "urn:service:sos") {
		return true
	}
	n := uriUser(ruri)
	if i := strings.IndexByte(n, ';'); i >= 0 {
		n = n[:i]
	}
	for _, e := range cfg.Emergency {
		if e != "" && n == e {
			return true
		}
	}
	return false
}

func maxDiv(cfg Config) int {
	if cfg.MaxDiversions <= 0 {
		return 5
	}
	return cfg.MaxDiversions
}

func reasonFor(code int) string {
	switch code {
	case 480:
		return "Temporarily Unavailable"
	case 486:
		return "Busy Here"
	case 603:
		return "Decline"
	}
	return "Rejected"
}

// evalIn is what conditions are evaluated against.
type evalIn struct {
	Caller, Called string
	Anonymous      bool
	Diverted       bool
	Video          bool
	Class          numberClass
}

// condsHold evaluates the conditions that are known at setup.
//
// A condition the engine cannot evaluate makes a forwarding rule never
// match (the safe reading). For a barring rule the same reading would let
// the call through, so it is the site's choice (UnknownBarringMatches):
// off, the rule is skipped; on, the unknown condition counts as met and
// the rule's other conditions decide.
func condsHold(cfg Config, c simservs.Conditions, in evalIn, incoming, barring bool) bool {
	if c.Deactivated {
		return false
	}
	if len(c.Unsupported) > 0 && !(barring && cfg.UnknownBarringMatches) {
		return false
	}
	if c.HasValidity && !simservs.Holds(c.Validity, cfg.now(), cfg.Location) {
		return false
	}
	if c.Anonymous && !in.Anonymous {
		return false
	}
	if c.Diverted && !in.Diverted {
		return false
	}
	if c.Roaming {
		return false // EasyIMS serves one home network: nobody roams
	}
	if c.International && !(in.Class == classIntl || in.Class == classIntlHome) {
		return false
	}
	if c.InternationalExHC && in.Class != classIntl {
		return false
	}
	if len(c.Media) > 0 {
		match := false
		for _, m := range c.Media {
			if m == "audio" || m == "video" && in.Video {
				match = true
			}
		}
		if !match {
			return false
		}
	}
	if c.HasIdentity {
		other := in.Caller
		if !incoming {
			other = in.Called
		}
		if !identityHolds(c, other) {
			return false
		}
	}
	return true
}

// identityHolds evaluates a cp:identity condition (RFC 4745 §6.2) against
// the other party: it holds when the party is one of the listed ids or
// is covered by a cp:many (its domain, subdomains included, or any
// domain) and not excepted. A list of any length is evaluated.
func identityHolds(c simservs.Conditions, party string) bool {
	for _, id := range c.Identities {
		if sameIdentity(id, party) {
			return true
		}
	}
	host := uriHost(party)
	for _, m := range c.Many {
		if m.Domain != "" && !domainWithin(host, m.Domain) {
			continue
		}
		excepted := false
		for _, id := range m.ExceptIDs {
			if sameIdentity(id, party) {
				excepted = true
			}
		}
		for _, d := range m.ExceptDomains {
			if domainWithin(host, d) {
				excepted = true
			}
		}
		if !excepted {
			return true
		}
	}
	return false
}

// uriHost is the host of a SIP URI ("" for a tel URI or anything else).
func uriHost(u string) string {
	u = strings.TrimSpace(strings.Trim(strings.TrimSpace(u), "<>"))
	low := strings.ToLower(u)
	if !strings.HasPrefix(low, "sip:") && !strings.HasPrefix(low, "sips:") {
		return ""
	}
	rest := u[strings.IndexByte(u, ':')+1:]
	if at := strings.LastIndexByte(rest, '@'); at >= 0 {
		rest = rest[at+1:]
	}
	if i := strings.IndexAny(rest, ";?"); i >= 0 {
		rest = rest[:i]
	}
	if strings.HasPrefix(rest, "[") {
		if i := strings.IndexByte(rest, ']'); i >= 0 {
			return strings.ToLower(rest[:i+1])
		}
	}
	if i := strings.IndexByte(rest, ':'); i >= 0 {
		rest = rest[:i]
	}
	return strings.ToLower(rest)
}

// domainWithin reports whether host is domain or one of its subdomains.
func domainWithin(host, domain string) bool {
	domain = strings.ToLower(strings.TrimSpace(domain))
	return host != "" && domain != "" && (host == domain || strings.HasSuffix(host, "."+domain))
}

func firstBarring(cfg Config, rules []simservs.Rule, in evalIn, incoming bool) (simservs.Rule, bool) {
	for _, r := range rules {
		if condsHold(cfg, r.Cond, in, incoming, true) {
			return r, true
		}
	}
	return simservs.Rule{}, false
}

// firstForward returns the first forwarding rule the filter admits whose
// other conditions hold.
func firstForward(cfg Config, rules []simservs.Rule, in evalIn, filter func(simservs.Conditions) bool) (simservs.Rule, bool) {
	for _, r := range rules {
		if !r.Forward || !filter(r.Cond) {
			continue
		}
		c := r.Cond
		// Event and registration conditions were checked by filter;
		// evaluate the rest.
		c.Busy, c.NoAnswer, c.NotReachable, c.NotRegistered = false, false, false, false
		if condsHold(cfg, c, in, true, false) {
			return r, true
		}
	}
	return simservs.Rule{}, false
}

type numberClass int

const (
	classLocal    numberClass = iota // national or not a number
	classIntlHome                    // international form, home country
	classIntl                        // international, another country
)

// classify sorts a dialled user part for the barring conditions.
func classify(cfg Config, user string) numberClass {
	u := strings.TrimSpace(user)
	if i := strings.IndexByte(u, ';'); i >= 0 {
		u = u[:i]
	}
	var intl string
	switch {
	case strings.HasPrefix(u, "+"):
		intl = u[1:]
	case cfg.IntlPrefix != "" && strings.HasPrefix(u, cfg.IntlPrefix):
		intl = u[len(cfg.IntlPrefix):]
	default:
		return classLocal
	}
	if !allDigits(intl) || intl == "" {
		return classLocal
	}
	if cfg.CountryCode != "" && strings.HasPrefix(intl, cfg.CountryCode) {
		return classIntlHome
	}
	return classIntl
}

func allDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// uriUser is the user part of a SIP URI or the number of a tel URI.
func uriUser(u string) string {
	u = strings.TrimSpace(strings.Trim(strings.TrimSpace(u), "<>"))
	low := strings.ToLower(u)
	switch {
	case strings.HasPrefix(low, "tel:"):
		n := u[4:]
		if i := strings.IndexByte(n, ';'); i >= 0 {
			n = n[:i]
		}
		return n
	case strings.HasPrefix(low, "sip:") || strings.HasPrefix(low, "sips:"):
		rest := u[strings.IndexByte(u, ':')+1:]
		if at := strings.IndexByte(rest, '@'); at >= 0 {
			user := rest[:at]
			if i := strings.IndexByte(user, ';'); i >= 0 {
				user = user[:i]
			}
			if d, err := url.PathUnescape(user); err == nil {
				return d
			}
			return user
		}
	}
	return ""
}

func isAnonymousURI(u string) bool {
	low := strings.ToLower(u)
	return strings.Contains(low, "anonymous@") || strings.Contains(low, "anonymous.invalid")
}

func privacyHas(v, tok string) bool {
	for _, p := range strings.FieldsFunc(strings.ToLower(v), func(r rune) bool { return r == ';' || r == ',' || r == ' ' }) {
		if p == tok {
			return true
		}
	}
	return false
}

// sameIdentity compares a rule identity with a party URI by number when
// both are numbers, else case-insensitively without parameters.
func sameIdentity(id, party string) bool {
	a, b := simservs.TargetNumber(id), simservs.TargetNumber(party)
	if a != "" && b != "" {
		return strings.TrimPrefix(a, "+") == strings.TrimPrefix(b, "+")
	}
	strip := func(s string) string {
		s = strings.ToLower(strings.Trim(strings.TrimSpace(s), "<>"))
		if i := strings.IndexByte(s, ';'); i >= 0 {
			s = s[:i]
		}
		return s
	}
	return strip(id) == strip(party)
}

// servedURI is the served user's identity for History-Info.
func servedURI(psu, ruri string) string {
	if psu != "" {
		return strings.Trim(psu, "<>")
	}
	return ruri
}

// targetURI turns a forwarding target into a Request-URI the S-CSCF
// routes: numbers become sip:<number>@<domain>;user=phone so the S-CSCF's
// number normalisation and on-net/PSTN routing apply.
func targetURI(cfg Config, t string, sub Subscriber, served string) (string, bool) {
	t = strings.TrimSpace(t)
	if u, ok, hit := vmTarget(cfg, t, sub); hit {
		return u, ok
	}
	if n := simservs.TargetNumber(t); n != "" {
		if sameIdentity(n, sub.MSISDN) || sameIdentity(n, served) {
			return "", false
		}
		// The diverting user's outgoing barring covers the forwarded leg
		// (TS 24.611): a barred target is not used.
		if !cfg.DisableOCB && sub.Doc.OCB.Present && sub.Doc.OCB.Active {
			in := evalIn{Called: n, Class: classify(cfg, n)}
			if r, ok := firstBarring(cfg, sub.Doc.OCB.Rules, in, false); ok && r.Allow != nil && !*r.Allow {
				return "", false
			}
		}
		return "sip:" + n + "@" + cfg.Domain + ";user=phone", true
	}
	low := strings.ToLower(t)
	if strings.HasPrefix(low, "sip:") || strings.HasPrefix(low, "sips:") {
		if sameIdentity(t, served) {
			return "", false
		}
		return t, true
	}
	return "", false
}

// roomID makes a conference room name from the Call-ID: unique per
// factory request, stable for retransmissions.
func roomID(callID string) string {
	h := uint64(1469598103934665603)
	for i := 0; i < len(callID); i++ {
		h ^= uint64(callID[i])
		h *= 1099511628211
	}
	return strconv.FormatUint(h, 36)
}

func isFactory(cfg Config, ruri string) bool {
	norm := func(s string) string {
		s = strings.ToLower(strings.Trim(strings.TrimSpace(s), "<>"))
		if i := strings.IndexByte(s, ';'); i >= 0 {
			s = s[:i]
		}
		if i := strings.IndexByte(s, '?'); i >= 0 {
			s = s[:i]
		}
		// Ignore a port.
		if at := strings.IndexByte(s, '@'); at >= 0 {
			if c := strings.LastIndexByte(s, ':'); c > at {
				s = s[:c]
			}
		}
		return strings.Replace(s, "sips:", "sip:", 1)
	}
	r := norm(ruri)
	for _, f := range cfg.FactoryURIs {
		if r == norm(f) {
			return true
		}
	}
	return false
}
