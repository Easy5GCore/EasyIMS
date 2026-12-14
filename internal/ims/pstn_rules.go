package ims

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// PSTN routing rules, least-cost routing and PBX links (ADR-0035). They
// sit beside the prefix routes of ADR-0025, which keep working unchanged:
// rules are tried first, in order, and the routes after them.

// PSTNRule is one ordered routing rule. The first enabled rule whose
// conditions all hold decides the call.
type PSTNRule struct {
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
	// Prefix (with the lengths) or Pattern match the normalised number
	// (international digits without "+"). Use one of them.
	Prefix  string `json:"prefix" required:"false" doc:"International digits the number starts with, such as 1 for NANP; blank matches by length alone"`
	Pattern string `json:"pattern" required:"false" doc:"Instead of a prefix: digits with X (0-9), Z (1-9), N (2-9), [a-b] classes and a trailing . for more digits, such as 1NXXNXXXXXX"`
	MinLen  int    `json:"min_len" doc:"Fewest digits (with a prefix; 0 means 1)"`
	MaxLen  int    `json:"max_len" doc:"Most digits (with a prefix; 0 means 18)"`
	// Callers and CallerGroups restrict the rule to some subscribers; both
	// empty means every caller.
	Callers      []string   `json:"callers" required:"false" doc:"Calling subscribers' MSISDNs"`
	CallerGroups []string   `json:"caller_groups" required:"false" doc:"Names of caller groups (PSTN settings)"`
	Time         TimeWindow `json:"time" doc:"Only at these times; leave empty for always"`
	// Action is route (use Carriers) or block (refuse with BlockCause).
	Action     string `json:"action" enum:"route,block"`
	BlockCause int    `json:"block_cause" doc:"Q.850 cause for a blocked call; 21 (call rejected) by default"`
	// StripDigits and Prepend change the number the carriers are sent (the
	// carrier's own format and tech prefix come after); SetCLI replaces the
	// caller ID.
	StripDigits int      `json:"strip_digits" doc:"Digits removed from the front of the normalised number before sending"`
	Prepend     string   `json:"prepend" required:"false" doc:"Digits put in front of the number after stripping"`
	SetCLI      string   `json:"set_cli" required:"false" doc:"Caller ID to send instead of the subscriber's own, in international digits"`
	Carriers    []string `json:"carriers"`
	// Order is the order carriers are tried: as listed, or cheapest first by
	// their rate tables.
	Order    string   `json:"order" enum:"listed,cost" doc:"listed tries carriers in the order given; cost tries the cheapest first"`
	Failover Failover `json:"failover"`
}

// Failover says when the next carrier of a rule is tried. A rule never
// moves on after busy, no answer or a normal clearing, except for a SIP
// code listed here.
type Failover struct {
	SIPCodes     []int `json:"sip_codes" doc:"Final SIP responses from a carrier that make the next one be tried, such as 503"`
	Unavailable  bool  `json:"unavailable" doc:"A carrier that can't be reached: no answer, failed keepalive (qualify), or congestion"`
	ChannelLimit bool  `json:"channel_limit" doc:"A carrier that is at its channel limit"`
}

// DefaultFailoverCodes are the SIP responses that mean "this carrier has a
// problem" rather than "the call can't be completed".
var DefaultFailoverCodes = []int{408, 500, 502, 503, 504}

// TimeWindow limits a rule to some days and hours; the time is the time
// the call is made, in the zone given (the host's own when blank).
type TimeWindow struct {
	Days     []string `json:"days" required:"false" enum:"mon,tue,wed,thu,fri,sat,sun"`
	From     string   `json:"from" required:"false" doc:"HH:MM; a later From than To runs over midnight"`
	To       string   `json:"to" required:"false" doc:"HH:MM, inclusive"`
	Timezone string   `json:"timezone" required:"false" doc:"IANA zone such as America/Chicago; blank uses the host's"`
}

// CallerGroup names subscribers a rule can be restricted to.
type CallerGroup struct {
	Name     string   `json:"name"`
	Members  []string `json:"members" required:"false" doc:"MSISDNs"`
	Prefixes []string `json:"prefixes" required:"false" doc:"Every MSISDN starting with one of these digits"`
}

// Rate is what a carrier charges for numbers starting with Prefix.
type Rate struct {
	Prefix     string  `json:"prefix" required:"false" doc:"International digits; blank is the carrier's default rate"`
	PerMinute  float64 `json:"per_minute" doc:"Price per minute in the site currency"`
	Connection float64 `json:"connection" doc:"Price per call"`
	Note       string  `json:"note" required:"false"`
}

// SubscriberExtension is the short extension a PBX uses for a subscriber.
type SubscriberExtension struct {
	Extension string `json:"extension" doc:"Digits the PBX dials, and the caller ID the PBX sees for the subscriber"`
	MSISDN    string `json:"msisdn"`
}

const (
	roleCarrier = "carrier"
	rolePBX     = "pbx"
)

func (c Carrier) isPBX() bool { return c.Role == rolePBX }

var (
	hhmmRe    = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)
	zoneRe    = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_+-]*(/[A-Za-z0-9_+-]+)*$`)
	extPatRe  = regexp.MustCompile(`^[0-9xX]{1,8}$`)
	patternRe = regexp.MustCompile(`^_?([0-9XZN]|\[[0-9-]+\])+\.?$`)
	dayNames  = []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}
)

// usesRules reports whether the site uses anything ADR-0035 added; a site
// that doesn't renders exactly as before.
func (p PSTN) usesRules() bool {
	if len(p.Rules) > 0 || len(p.Extensions) > 0 {
		return true
	}
	for _, c := range p.Carriers {
		if c.isPBX() || len(c.Rates) > 0 {
			return true
		}
	}
	return false
}

// normalizeRules fills defaults for the ADR-0035 settings.
func (p *PSTN) normalizeRules() {
	if p.Currency == "" {
		p.Currency = "USD"
	}
	if p.Rules == nil {
		p.Rules = []PSTNRule{}
	}
	if p.CallerGroups == nil {
		p.CallerGroups = []CallerGroup{}
	}
	if p.Extensions == nil {
		p.Extensions = []SubscriberExtension{}
	}
	for i := range p.Rules {
		r := &p.Rules[i]
		if r.Action == "" {
			r.Action = "route"
		}
		if r.Order == "" {
			r.Order = "listed"
		}
		if r.Carriers == nil {
			r.Carriers = []string{}
		}
		if r.Callers == nil {
			r.Callers = []string{}
		}
		for j := range r.Callers {
			r.Callers[j] = digitsOnly(r.Callers[j])
		}
		if r.CallerGroups == nil {
			r.CallerGroups = []string{}
		}
		if r.Time.Days == nil {
			r.Time.Days = []string{}
		}
		r.SetCLI = digitsOnly(r.SetCLI)
		r.Prefix = digitsOnly(r.Prefix)
		r.Pattern = strings.TrimSpace(strings.ToUpper(r.Pattern))
		if r.Pattern == "" {
			if r.MinLen == 0 {
				r.MinLen = 1
			}
			if r.MaxLen == 0 {
				r.MaxLen = 18
			}
		}
		if r.BlockCause == 0 {
			r.BlockCause = 21
		}
		if r.Failover.SIPCodes == nil {
			r.Failover = Failover{SIPCodes: slicesClone(DefaultFailoverCodes), Unavailable: true, ChannelLimit: true}
		}
	}
	for i := range p.CallerGroups {
		g := &p.CallerGroups[i]
		for j := range g.Members {
			g.Members[j] = digitsOnly(g.Members[j])
		}
		for j := range g.Prefixes {
			g.Prefixes[j] = digitsOnly(g.Prefixes[j])
		}
		if g.Members == nil {
			g.Members = []string{}
		}
		if g.Prefixes == nil {
			g.Prefixes = []string{}
		}
	}
	for i := range p.Extensions {
		p.Extensions[i].Extension = digitsOnly(p.Extensions[i].Extension)
		p.Extensions[i].MSISDN = digitsOnly(p.Extensions[i].MSISDN)
	}
	for i := range p.Carriers {
		c := &p.Carriers[i]
		if c.Role == "" {
			c.Role = roleCarrier
		}
		if c.Extensions == nil {
			c.Extensions = []string{}
		}
		if c.Rates == nil {
			c.Rates = []Rate{}
		}
		for j := range c.Extensions {
			c.Extensions[j] = strings.ToLower(strings.TrimSpace(c.Extensions[j]))
		}
		for j := range c.Rates {
			c.Rates[j].Prefix = digitsOnly(c.Rates[j].Prefix)
		}
	}
}

func slicesClone[T any](s []T) []T { return append([]T(nil), s...) }

// patternRegex turns an Asterisk-style pattern into an anchored regular
// expression valid for both Go and POSIX (Asterisk's REGEX()).
func patternRegex(pat string) string {
	pat = strings.TrimPrefix(strings.ToUpper(pat), "_")
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(pat); i++ {
		switch c := pat[i]; c {
		case 'X':
			b.WriteString("[0-9]")
		case 'Z':
			b.WriteString("[1-9]")
		case 'N':
			b.WriteString("[2-9]")
		case '.':
			b.WriteString("[0-9]+")
		case '[':
			j := strings.IndexByte(pat[i:], ']')
			b.WriteString(pat[i : i+j+1])
			i += j
		default:
			b.WriteByte(c)
		}
	}
	b.WriteString("$")
	return b.String()
}

// extensionRegex is a PBX extension pattern such as 2xxx as a regular
// expression over the dialled digits.
func extensionRegex(ext string) string {
	var b strings.Builder
	b.WriteString("^")
	for _, c := range strings.ToLower(ext) {
		if c == 'x' {
			b.WriteString("[0-9]")
		} else {
			b.WriteRune(c)
		}
	}
	b.WriteString("$")
	return b.String()
}

// numberRegex is the dialled-number condition of a rule.
func (r PSTNRule) numberRegex() string {
	if r.Pattern != "" {
		return patternRegex(r.Pattern)
	}
	return fmt.Sprintf("^%s[0-9]{%d,%d}$", r.Prefix, max(r.MinLen-len(r.Prefix), 0), max(r.MaxLen-len(r.Prefix), 0))
}

// callerRegex is the caller condition as a regular expression over the
// caller's MSISDN, or "" when every caller matches.
func (p PSTN) callerRegex(r PSTNRule) string {
	var alts []string
	alts = append(alts, r.Callers...)
	for _, name := range r.CallerGroups {
		for _, g := range p.CallerGroups {
			if g.Name == name {
				alts = append(alts, g.Members...)
				for _, pre := range g.Prefixes {
					alts = append(alts, pre+"[0-9]*")
				}
			}
		}
	}
	if len(r.Callers) == 0 && len(r.CallerGroups) == 0 {
		return ""
	}
	if len(alts) == 0 {
		return "^$" // a group with no members matches nobody
	}
	return "^(" + strings.Join(alts, "|") + ")$"
}

// Active says whether the window restricts anything.
func (w TimeWindow) Active() bool { return len(w.Days) > 0 || w.From != "" || w.To != "" }

func (w TimeWindow) location() *time.Location {
	if w.Timezone != "" {
		if l, err := time.LoadLocation(w.Timezone); err == nil {
			return l
		}
	}
	return time.Local
}

// Contains says whether t falls inside the window.
func (w TimeWindow) Contains(t time.Time) bool {
	t = t.In(w.location())
	if len(w.Days) > 0 {
		day := dayNames[(int(t.Weekday())+6)%7]
		ok := false
		for _, d := range w.Days {
			ok = ok || d == day
		}
		if !ok {
			return false
		}
	}
	if w.From == "" && w.To == "" {
		return true
	}
	from, to := minutesOf(w.From, 0), minutesOf(w.To, 24*60-1)
	m := t.Hour()*60 + t.Minute()
	if from <= to {
		return m >= from && m <= to
	}
	return m >= from || m <= to
}

func minutesOf(hhmm string, def int) int {
	if hhmm == "" {
		return def
	}
	h, _ := strconv.Atoi(hhmm[:2])
	m, _ := strconv.Atoi(hhmm[3:])
	return h*60 + m
}

// gotoIfTime is the first four arguments (and the zone) of Asterisk's
// GotoIfTime for the window.
func (w TimeWindow) gotoIfTime() string {
	times := "*"
	if w.From != "" || w.To != "" {
		to := w.To
		if to == "" {
			to = "23:59"
		}
		from := w.From
		if from == "" {
			from = "00:00"
		}
		times = from + "-" + to
	}
	days := "*"
	if len(w.Days) > 0 {
		in := map[string]bool{}
		for _, d := range w.Days {
			in[d] = true
		}
		var parts []string
		for i := 0; i < len(dayNames); {
			if !in[dayNames[i]] {
				i++
				continue
			}
			j := i
			for j+1 < len(dayNames) && in[dayNames[j+1]] {
				j++
			}
			if j > i {
				parts = append(parts, dayNames[i]+"-"+dayNames[j])
			} else {
				parts = append(parts, dayNames[i])
			}
			i = j + 1
		}
		days = strings.Join(parts, "&")
	}
	out := times + "," + days + ",*,*"
	if w.Timezone != "" {
		out += "," + w.Timezone
	}
	return out
}

// Matches reports whether a rule applies to a normalised number from a
// caller (MSISDN, "" when unknown) at a time.
func (p PSTN) ruleMatches(r PSTNRule, num, caller string, at time.Time) bool {
	if !r.Enabled || digitsOnly(num) != num || num == "" {
		return false
	}
	if !regexp.MustCompile(r.numberRegex()).MatchString(num) {
		return false
	}
	if cr := p.callerRegex(r); cr != "" && !regexp.MustCompile(cr).MatchString(caller) {
		return false
	}
	return !r.Time.Active() || r.Time.Contains(at)
}

// routeAsRule is a prefix route written as the rule that does the same;
// the GUI's "convert routes" uses it, and the tests check the two agree.
func routeAsRule(r PSTNRoute) PSTNRule {
	return PSTNRule{Name: r.Name, Enabled: r.Enabled, Prefix: r.Prefix, MinLen: r.MinLen, MaxLen: r.MaxLen, Action: "route",
		Carriers: slicesClone(r.Carriers), Order: "listed", BlockCause: 21,
		// What routes always did: move on when a carrier is unavailable or full.
		Failover: Failover{SIPCodes: []int{}, Unavailable: true, ChannelLimit: true}}
}

// rateFor is the carrier's rate for a number: the longest matching prefix.
func (c Carrier) rateFor(num string) (Rate, bool) {
	var best Rate
	found := false
	for _, r := range c.Rates {
		if strings.HasPrefix(num, r.Prefix) && (!found || len(r.Prefix) > len(best.Prefix)) {
			best, found = r, true
		}
	}
	return best, found
}

// oneMinute is what a one-minute call costs at a rate; it orders carriers.
func (r Rate) oneMinute() float64 { return r.Connection + r.PerMinute }

// orderCarriers returns the rule's enabled carriers in the order they are
// tried for a number. With cost order the cheapest comes first (equal
// prices keep the listed order) and carriers with no rate come last.
func (p PSTN) orderCarriers(r PSTNRule, num string) []Carrier {
	var out []Carrier
	for _, id := range r.Carriers {
		if c, ok := p.carrier(id); ok && c.Enabled {
			out = append(out, c)
		}
	}
	if r.Order == "cost" {
		sort.SliceStable(out, func(i, j int) bool {
			ri, oki := out[i].rateFor(num)
			rj, okj := out[j].rateFor(num)
			if oki != okj {
				return oki
			}
			return oki && ri.oneMinute() < rj.oneMinute()
		})
	}
	return out
}

// CarrierStep is one carrier a call would try.
type CarrierStep struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Role       string   `json:"role"`
	Number     string   `json:"number" doc:"The number the carrier is sent, in its format and with its tech prefix"`
	CLI        string   `json:"cli" required:"false" doc:"The caller ID the carrier is sent"`
	RatePrefix *string  `json:"rate_prefix" required:"false" doc:"The prefix of the rate that applies; blank is the default rate"`
	PerMinute  *float64 `json:"per_minute" required:"false"`
	Connection *float64 `json:"connection" required:"false"`
	Estimate   *float64 `json:"estimate" required:"false" doc:"Estimated price of the call for the minutes asked"`
}

// rateBuckets are the distinct rate prefixes of the rule's carriers, the
// longest first, each with the carrier order that holds for numbers whose
// longest rate prefix is that one. Buckets whose order equals their
// parent's are left out.
func (p PSTN) rateBuckets(r PSTNRule) (prefixes []string, orders [][]Carrier) {
	set := map[string]bool{"": true}
	for _, id := range r.Carriers {
		if c, ok := p.carrier(id); ok && c.Enabled {
			for _, rt := range c.Rates {
				set[rt.Prefix] = true
			}
		}
	}
	for pre := range set {
		prefixes = append(prefixes, pre)
	}
	sort.Slice(prefixes, func(i, j int) bool {
		if len(prefixes[i]) != len(prefixes[j]) {
			return len(prefixes[i]) > len(prefixes[j])
		}
		return prefixes[i] < prefixes[j]
	})
	same := func(a, b []Carrier) bool {
		if len(a) != len(b) {
			return false
		}
		for i := range a {
			if a[i].ID != b[i].ID {
				return false
			}
		}
		return true
	}
	var keep []string
	for _, pre := range prefixes {
		o := p.orderCarriers(r, pre)
		parent := ""
		for _, q := range prefixes {
			if len(q) < len(pre) && strings.HasPrefix(pre, q) && len(q) >= len(parent) {
				parent = q
			}
		}
		if pre != "" && same(o, p.orderCarriers(r, parent)) {
			continue
		}
		keep = append(keep, pre)
		orders = append(orders, o)
	}
	return keep, orders
}

// validateRules checks rules, groups, rates, PBX links and extensions.
func (p PSTN) validateRules(emergency, codes map[string]bool, carrierIDs map[string]bool, dids map[string]bool, bad func(string, ...any)) {
	groups := map[string]bool{}
	for _, g := range p.CallerGroups {
		if !nameRe.MatchString(g.Name) {
			bad("every caller group needs a name (1–64 characters)")
		}
		if groups[g.Name] {
			bad("caller group %q is listed twice", g.Name)
		}
		groups[g.Name] = true
		for _, m := range g.Members {
			if len(m) < 1 || len(m) > 15 {
				bad("caller group %s: member %q must be an MSISDN of 1–15 digits", g.Name, m)
			}
		}
		for _, m := range g.Prefixes {
			if len(m) < 1 || len(m) > 15 {
				bad("caller group %s: prefix %q must be 1–15 digits", g.Name, m)
			}
		}
	}
	names := map[string]bool{}
	for _, r := range p.Rules {
		who := "rule " + r.Name
		if !nameRe.MatchString(r.Name) {
			bad("every rule needs a name (1–64 characters)")
		}
		if names[r.Name] {
			bad("rule %q is listed twice", r.Name)
		}
		names[r.Name] = true
		switch r.Action {
		case "route", "block":
		default:
			bad("%s: action %q is not route or block", who, r.Action)
		}
		if r.Prefix != "" && r.Pattern != "" {
			bad("%s: use a prefix or a pattern, not both", who)
		}
		if r.Pattern != "" {
			if !patternRe.MatchString(r.Pattern) {
				bad("%s: pattern %q may use only digits, X, Z, N, [a-b] classes and a trailing .", who, r.Pattern)
			} else if _, err := regexp.Compile(patternRegex(r.Pattern)); err != nil {
				bad("%s: pattern %q is not valid", who, r.Pattern)
			}
		} else {
			if len(r.Prefix) > 15 {
				bad("%s: prefix %q must be at most 15 digits", who, r.Prefix)
			}
			if r.MinLen < 1 || r.MaxLen > 18 || r.MinLen > r.MaxLen || r.MaxLen < len(r.Prefix) {
				bad("%s: number lengths %d–%d are invalid", who, r.MinLen, r.MaxLen)
			}
		}
		if r.Action == "route" && r.Prefix == "" && r.Pattern == "" && r.MinLen < 7 {
			bad("%s: a rule without a prefix must require at least 7 digits", who)
		}
		// A rule that sends calls out never covers an emergency number or a
		// short code (blocking them is harmless: the guards run first).
		if r.Action == "route" {
			for e := range emergency {
				if p.ruleCovers(r, e) || p.ruleCovers(r, p.Numbering.Normalise(e)) {
					bad("%s would send emergency number %s to a carrier", who, e)
				}
			}
			for _, sc := range p.ShortCodes {
				if p.ruleCovers(r, sc.Code) {
					bad("%s also matches short code %s", who, sc.Code)
				}
			}
		}
		for _, c := range r.Callers {
			if len(c) < 1 || len(c) > 15 {
				bad("%s: caller %q must be an MSISDN of 1–15 digits", who, c)
			}
		}
		for _, g := range r.CallerGroups {
			if !groups[g] {
				bad("%s uses caller group %q, which doesn't exist", who, g)
			}
		}
		w := r.Time
		for _, d := range w.Days {
			if !containsStr(dayNames, d) {
				bad("%s: day %q is not mon–sun", who, d)
			}
		}
		if (w.From != "" && !hhmmRe.MatchString(w.From)) || (w.To != "" && !hhmmRe.MatchString(w.To)) {
			bad("%s: times must be HH:MM", who)
		}
		if w.Timezone != "" {
			if !zoneRe.MatchString(w.Timezone) {
				bad("%s: time zone %q is not valid", who, w.Timezone)
			} else if _, err := time.LoadLocation(w.Timezone); err != nil {
				bad("%s: time zone %q is unknown on this host", who, w.Timezone)
			}
		}
		if r.Action == "block" {
			if r.BlockCause < 1 || r.BlockCause > 127 {
				bad("%s: block cause must be a Q.850 cause, 1–127", who)
			}
			continue
		}
		if r.StripDigits < 0 || r.StripDigits > 15 {
			bad("%s: strip must be 0–15 digits", who)
		}
		if digitsOnly(r.Prepend) != r.Prepend || len(r.Prepend) > 15 {
			bad("%s: prepend %q must be up to 15 digits", who, r.Prepend)
		}
		if r.SetCLI != "" && (len(r.SetCLI) < 3 || len(r.SetCLI) > 15) {
			bad("%s: caller ID %q must be 3–15 digits", who, r.SetCLI)
		}
		if r.Order != "listed" && r.Order != "cost" {
			bad("%s: order %q is not listed or cost", who, r.Order)
		}
		for _, c := range r.Failover.SIPCodes {
			if c < 300 || c > 699 {
				bad("%s: failover code %d is not a SIP final response (300–699)", who, c)
			}
		}
		if len(r.Carriers) == 0 {
			bad("%s needs at least one carrier", who)
		}
		for _, id := range r.Carriers {
			if !carrierIDs[id] {
				bad("%s uses carrier %q, which doesn't exist", who, id)
			}
		}
	}
	// Rates and PBX links.
	var ranges []string
	for _, c := range p.Carriers {
		who := "carrier " + c.ID
		switch c.Role {
		case roleCarrier, rolePBX:
		default:
			bad("%s: role %q is not carrier or pbx", who, c.Role)
		}
		seen := map[string]bool{}
		for _, r := range c.Rates {
			if len(r.Prefix) > 15 {
				bad("%s: rate prefix %q must be at most 15 digits", who, r.Prefix)
			}
			if seen[r.Prefix] {
				bad("%s: two rates for prefix %q", who, r.Prefix)
			}
			seen[r.Prefix] = true
			if r.PerMinute < 0 || r.Connection < 0 || r.PerMinute > 1000 || r.Connection > 1000 {
				bad("%s: rate for %q must be between 0 and 1000", who, r.Prefix)
			}
			if strings.ContainsAny(r.Note, "\r\n") {
				bad("%s: a rate note can't contain line breaks", who)
			}
		}
		if !c.isPBX() {
			if len(c.Extensions) > 0 {
				bad("%s: extension ranges belong to a PBX trunk", who)
			}
			continue
		}
		if len(c.Extensions) == 0 {
			bad("%s is a PBX trunk and needs at least one extension range such as 2xxx", who)
		}
		for _, e := range c.Extensions {
			if !extPatRe.MatchString(e) {
				bad("%s: extension range %q must be 1–8 digits, with x for any digit", who, e)
				continue
			}
			if len(e) >= 7 && !strings.ContainsAny(e, "x") {
				bad("%s: extension %q looks like a phone number; use a short extension", who, e)
			}
			ranges = append(ranges, e)
			re := regexp.MustCompile(extensionRegex(e))
			for em := range emergency {
				if re.MatchString(em) {
					bad("%s: extension range %s would send emergency number %s to the PBX", who, e, em)
				}
			}
			for _, sc := range p.ShortCodes {
				if re.MatchString(sc.Code) {
					bad("%s: extension range %s also matches short code %s", who, e, sc.Code)
				}
			}
			for d := range dids {
				if re.MatchString(d) {
					bad("%s: extension range %s also matches DID %s", who, e, d)
				}
			}
		}
	}
	for i, a := range ranges {
		for _, b := range ranges[i+1:] {
			if extensionsOverlap(a, b) {
				bad("extension ranges %s and %s overlap", a, b)
			}
		}
	}
	exts := map[string]bool{}
	for _, e := range p.Extensions {
		if len(e.Extension) < 2 || len(e.Extension) > 8 {
			bad("subscriber extension %q must be 2–8 digits", e.Extension)
		}
		if exts[e.Extension] {
			bad("subscriber extension %s is listed twice", e.Extension)
		}
		exts[e.Extension] = true
		if len(e.MSISDN) < 1 || len(e.MSISDN) > 15 {
			bad("subscriber extension %s needs the subscriber's MSISDN", e.Extension)
		}
		if emergency[e.Extension] || codes[e.Extension] || dids[e.Extension] {
			bad("subscriber extension %s is also an emergency number, short code or DID", e.Extension)
		}
		for _, rg := range ranges {
			if regexp.MustCompile(extensionRegex(rg)).MatchString(e.Extension) {
				bad("subscriber extension %s is inside the PBX range %s: the PBX would be sent its own call", e.Extension, rg)
			}
		}
	}
	perMSISDN := map[string]bool{}
	for _, e := range p.Extensions {
		if perMSISDN[e.MSISDN] {
			bad("subscriber %s has more than one extension", e.MSISDN)
		}
		perMSISDN[e.MSISDN] = true
	}
}

// ruleCovers says whether a rule's number condition matches s (a raw
// short code or emergency number, which are not normalised).
func (p PSTN) ruleCovers(r PSTNRule, s string) bool {
	return digitsOnly(s) == s && s != "" && regexp.MustCompile(r.numberRegex()).MatchString(s)
}

// extensionsOverlap reports whether two x-patterns can match the same
// digits (patterns of different length never do).
func extensionsOverlap(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] && a[i] != 'x' && b[i] != 'x' {
			return false
		}
	}
	return true
}

func containsStr(l []string, v string) bool {
	for _, x := range l {
		if x == v {
			return true
		}
	}
	return false
}

// pbxFor returns the PBX trunk whose extension range matches a number.
func (p PSTN) pbxFor(num string) (Carrier, bool) {
	for _, c := range p.Carriers {
		if !c.Enabled || !c.isPBX() {
			continue
		}
		for _, e := range c.Extensions {
			if regexp.MustCompile(extensionRegex(e)).MatchString(num) {
				return c, true
			}
		}
	}
	return Carrier{}, false
}

// extensionOf is a subscriber's short extension, "" when it has none.
func (p PSTN) extensionOf(msisdn string) string {
	for _, e := range p.Extensions {
		if e.MSISDN == msisdn {
			return e.Extension
		}
	}
	return ""
}

// cliFor is the caller ID carriers see from a subscriber: the DID marked
// for caller ID, else the MSISDN.
func (p PSTN) cliFor(msisdn string) string {
	for _, d := range p.DIDs {
		if d.OutboundCLI && d.MSISDN == msisdn {
			return d.Number
		}
	}
	return msisdn
}

// strip removes n leading digits and puts prepend in front.
func (r PSTNRule) apply(num string) string {
	if r.StripDigits > 0 {
		if r.StripDigits >= len(num) {
			num = ""
		} else {
			num = num[r.StripDigits:]
		}
	}
	return r.Prepend + num
}

// TestInput is a number to test with the context a rule can depend on.
type TestInput struct {
	Number  string
	Caller  string
	At      time.Time
	Minutes float64
}

// testRules fills out for the first rule or PBX range that handles num.
// It reports whether one did.
func (p PSTN) testRules(out *RouteFor, in TestInput, num string) bool {
	minutes := in.Minutes
	if minutes <= 0 {
		minutes = 1
	}
	step := func(c Carrier, sent, cli string) CarrierStep {
		st := CarrierStep{ID: c.ID, Name: c.Name, Role: c.Role, Number: sent, CLI: cli}
		if rt, ok := c.rateFor(num); ok {
			pre, pm, cn := rt.Prefix, rt.PerMinute, rt.Connection
			est := cn + pm*minutes
			st.RatePrefix, st.PerMinute, st.Connection, st.Estimate = &pre, &pm, &cn, &est
		}
		return st
	}
	cli := p.cliFor(in.Caller)
	if c, ok := p.pbxFor(num); ok {
		out.Result, out.Rule = "pbx", "PBX "+c.Name
		out.FinalNumber = num
		sentCLI := cli
		if ext := p.extensionOf(in.Caller); ext != "" {
			sentCLI = ext
		}
		out.Plan = []CarrierStep{step(c, c.TechPrefix+num, sentCLI)}
		out.Carriers = []string{fmt.Sprintf("%s → %s", c.ID, c.TechPrefix+num)}
		out.CLI = sentCLI
		out.Detail = fmt.Sprintf("Extension %s is in the range of PBX %s: the call goes to the PBX, with caller ID %s", num, c.Name, sentCLI)
		return true
	}
	for _, r := range p.Rules {
		if !p.ruleMatches(r, num, in.Caller, in.At) {
			continue
		}
		out.Rule = r.Name
		if r.Action == "block" {
			out.Result = "blocked"
			out.Detail = fmt.Sprintf("Rule %s blocks the call (Q.850 cause %d)", r.Name, r.BlockCause)
			return true
		}
		out.Result = "rule"
		final := r.apply(num)
		out.FinalNumber = final
		if r.SetCLI != "" {
			cli = r.SetCLI
		}
		out.CLI = cli
		for _, c := range p.orderCarriers(r, num) {
			if c.isPBX() {
				sentCLI := cli
				if ext := p.extensionOf(in.Caller); ext != "" && r.SetCLI == "" {
					sentCLI = ext
				}
				out.Plan = append(out.Plan, step(c, c.TechPrefix+final, sentCLI))
				continue
			}
			sent := c.TechPrefix + p.Numbering.Format(final, c.Egress)
			out.Plan = append(out.Plan, step(c, sent, p.Numbering.Format(cli, c.Egress)))
		}
		for _, st := range out.Plan {
			out.Carriers = append(out.Carriers, fmt.Sprintf("%s → %s", st.ID, st.Number))
		}
		switch {
		case len(out.Plan) == 0:
			out.Detail = "Rule " + r.Name + " matches, but none of its carriers is enabled: the call is refused"
		case r.Order == "cost":
			out.Detail = "Rule " + r.Name + " matches; carriers are tried cheapest first (the next one on the failover conditions)"
		default:
			out.Detail = "Rule " + r.Name + " matches; carriers are tried in order (the next one on the failover conditions)"
		}
		return true
	}
	return false
}
