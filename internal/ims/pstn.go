package ims

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/configengine"
	"github.com/paulmataruso/easyims/internal/tones"
)

// PSTN is the PSTN gateway: one Asterisk 22 from the Ubuntu archive that
// is the IBCF/MGCF and TrGW towards SIP trunk carriers and also answers the
// test short codes (research note 14). The S-CSCF acts as BGCF: numbers the
// HSS doesn't know, and short codes, go to the gateway (dispatcher set 1).
type PSTN struct {
	Enabled bool `json:"enabled" doc:"Run the PSTN gateway; it also answers the test short codes, so it is useful without carriers"`
	// IP and Port are the gateway's IMS-side SIP address (a loopback address
	// beside the CSCFs).
	IP   string `json:"ip" doc:"Gateway SIP address on the IMS side (loopback)"`
	Port int    `json:"port"`
	// MediaIP is the address the gateway puts in its SDP towards the IMS;
	// blank uses the media (rtpengine) address. Never a loopback address:
	// UEs would get no audio.
	MediaIP string `json:"media_ip" required:"false" doc:"Address the gateway advertises for media towards the IMS; blank uses the media address"`
	RTPMin  int    `json:"rtp_port_min" doc:"Gateway RTP ports; must not overlap the rtpengine range"`
	RTPMax  int    `json:"rtp_port_max"`
	// Transcoding offers AMR and AMR-WB on the IMS side, so calls between
	// AMR handsets and G.711/G.722 carriers work.
	Transcoding bool   `json:"transcoding" doc:"Transcode AMR/AMR-WB to and from G.711/G.722. AMR is patent-encumbered: check licensing before commercial use"`
	ToneZone    string `json:"tone_zone" doc:"Country tone set (ringback, busy) as in Asterisk indications.conf, such as us, uk, de"`
	// Ringback says who makes the ringing tone a caller hears on a call
	// between two of our phones: the network (rtpengine plays the tone set
	// of ToneZone) or each phone itself (it picks a tone set from the
	// network's country code, and the lab PLMN 001/01 maps to none).
	Ringback string `json:"ringback" required:"false" enum:"network,phone" doc:"Who plays the ringing tone on calls between our phones: network (the country tone set above) or phone (each phone's own tone)"`
	// RingbackTone picks the tone the network plays when Ringback is
	// "network": a tones profile id (us, uk, eu...). Empty means the tone
	// set of ToneZone, which is what sites had before the choice existed.
	// Only the WAV the agent writes depends on it, never a service's file.
	RingbackTone string `json:"ringback_tone,omitempty" required:"false" doc:"The tone the network plays as ringback: us, uk, eu (CEPT 425 Hz), au, nz, jp, in, cn, br, mx and others. Empty: the tone set of the tone zone"`
	// Language is the prompt language; the installer ships English.
	Language  string        `json:"language" enum:"en"`
	Numbering NumberingPlan `json:"numbering"`
	Emergency Emergency     `json:"emergency"`
	// CDR writes a CSV call record per call (/var/log/asterisk/cdr-csv).
	CDR        bool        `json:"cdr" doc:"Write a call detail record per call"`
	Carriers   []Carrier   `json:"carriers"`
	Routes     []PSTNRoute `json:"routes"`
	DIDs       []DID       `json:"dids"`
	ShortCodes []ShortCode `json:"short_codes"`
	// Rules are tried before Routes (ADR-0035). CallerGroups name subscribers
	// rules can be limited to, Extensions are the short extensions a PBX uses
	// for subscribers, and Currency labels the carriers' rates.
	Rules        []PSTNRule            `json:"rules" required:"false" doc:"Ordered routing rules, tried before the prefix routes"`
	CallerGroups []CallerGroup         `json:"caller_groups" required:"false"`
	Extensions   []SubscriberExtension `json:"extensions" required:"false" doc:"Short extensions PBX users dial and see for subscribers"`
	Currency     string                `json:"currency" required:"false" doc:"Label for the carriers' rates, such as USD"`
}

// RingbackFile is where the agent writes the ringback tone rtpengine plays.
func (Site) RingbackFile() string { return agentapi.RingbackFile }

// RingbackZone is the tone set (a key of tones.Ring) the network ringback
// plays: the chosen ringback tone's, else the PSTN tone zone's.
func (p PSTN) RingbackZone() string {
	if z, ok := tones.ProfileZone(p.RingbackTone); ok {
		return z
	}
	return p.ToneZone
}

// Who plays the ringback tone on calls between our phones.
const (
	RingbackNetwork = "network"
	RingbackPhone   = "phone"
)

// NumberingPlan turns what subscribers and carriers send into one form:
// international digits without "+" (the form MSISDNs are stored in).
type NumberingPlan struct {
	CountryCode    string `json:"country_code" doc:"Country calling code, such as 1 (NANP) or 44"`
	NationalLength int    `json:"national_length" doc:"Digits in a national number without the trunk prefix (10 in NANP)"`
	TrunkPrefix    string `json:"trunk_prefix" required:"false" doc:"Prefix dialled before a national number, such as 1 (NANP) or 0; may be blank"`
	IntlPrefix     string `json:"intl_prefix" doc:"Prefix dialled before an international number, such as 011 (NANP) or 00"`
}

// Emergency is how emergency calls are refused (ADR-0020: not supported).
type Emergency struct {
	Numbers        []string `json:"numbers" doc:"Emergency numbers; calls to them and to urn:service:sos are refused and never routed to a carrier"`
	ResponseCode   int      `json:"response_code" enum:"380,403,404,488,500,503" doc:"SIP response for emergency calls. 380 (Alternative Service) tells the UE to try another domain"`
	ResponseReason string   `json:"response_reason"`
}

// Carrier is a SIP trunk.
type Carrier struct {
	// ID names the trunk in the generated configuration (endpoint
	// carrier-<id>); it can't change once created.
	ID      string `json:"id" doc:"Short name: lower-case letters, digits and '-'"`
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
	// Auth is "registration" (the gateway registers with a username and
	// password) or "ip" (the carrier recognises the gateway's address).
	Auth      string `json:"auth" enum:"registration,ip"`
	Transport string `json:"transport" enum:"udp,tcp,tls"`
	// BindIP and BindPort are the local address the trunk uses. The same
	// address as the P-CSCF works on another port.
	BindIP   string `json:"bind_ip" doc:"Local address for this trunk (from the host's addresses)"`
	BindPort int    `json:"bind_port"`
	// ExternalIP is the public address behind NAT; blank when there is none.
	ExternalIP string   `json:"external_ip" required:"false" doc:"Public address when the trunk address is behind NAT"`
	LocalNets  []string `json:"local_nets" required:"false" doc:"Networks reached without NAT (CIDR), used with the public address"`
	// Hosts are the carrier's SIP servers, host or host:port; the first is
	// the registrar unless Registrar is set.
	Hosts     []string `json:"hosts" doc:"Carrier SIP servers, host or host:port"`
	Registrar string   `json:"registrar" required:"false" doc:"Registrar URI when it differs from the first host, such as sip:reg.example.com"`
	Username  string   `json:"username" required:"false"`
	// AuthUsername defaults to Username.
	AuthUsername string `json:"auth_username" required:"false"`
	Realm        string `json:"realm" required:"false"`
	// Password is write-only: the API stores it in the secret store and
	// never returns it. HasPassword says whether one is stored.
	Password    string `json:"password,omitempty" required:"false" doc:"Write-only; stored encrypted"`
	HasPassword bool   `json:"has_password" required:"false"`
	// ContactUser is the user part of the registered Contact (some carriers
	// require the account number).
	ContactUser string `json:"contact_user" required:"false"`
	Expiry      int    `json:"expiry" doc:"Registration expiry in seconds"`
	// Match lists extra source addresses (CIDR) calls from this carrier may
	// come from, besides its hosts.
	Match  []string `json:"match" required:"false" doc:"Extra carrier source addresses (CIDR) besides its hosts"`
	Codecs []string `json:"codecs" doc:"Codecs in preference order: ulaw, alaw, g722"`
	DTMF   string   `json:"dtmf" enum:"rfc4733,inband,info"`
	SRTP   bool     `json:"srtp" doc:"Encrypt media (SDES); needs TLS"`
	// Egress is the number format the carrier wants: e164 (+15125550100),
	// international (15125550100) or national (5125550100).
	Egress     string `json:"egress" enum:"e164,international,national"`
	TechPrefix string `json:"tech_prefix" required:"false" doc:"Digits put in front of every number sent to this carrier"`
	// TrustedIdentity sends the caller's identity with Privacy: id on calls
	// that hide it; only for carriers that honour privacy.
	TrustedIdentity bool `json:"trusted_identity" doc:"Send the caller's identity, marked private, on calls that withhold it"`
	MaxChannels     int  `json:"max_channels" doc:"Simultaneous calls; 0 means no limit"`
	Qualify         int  `json:"qualify" doc:"Seconds between OPTIONS keepalives; 0 turns them off"`
	// Role is carrier (a PSTN trunk) or pbx (a customer's PBX: phones dial
	// its Extensions, and it reaches phones by MSISDN or short extension).
	Role       string   `json:"role" required:"false" enum:"carrier,pbx" doc:"carrier is a PSTN trunk; pbx links a PBX with an extension range"`
	Extensions []string `json:"extensions" required:"false" doc:"PBX only: the extension ranges phones may dial, such as 2xxx (x is any digit)"`
	// Rates are what the carrier charges, for least-cost routing.
	Rates []Rate `json:"rates" required:"false" doc:"Prices by number prefix; rules ordered by cost use them"`
}

// PSTNRoute sends matching numbers to carriers, in order.
type PSTNRoute struct {
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
	// Prefix and the lengths match the normalised number (international
	// digits without "+"). An empty prefix matches by length alone.
	Prefix string `json:"prefix" required:"false" doc:"International digits the number starts with, such as 1 for NANP"`
	MinLen int    `json:"min_len"`
	MaxLen int    `json:"max_len"`
	// Carriers are tried in order; the next one only when a carrier can't
	// take the call (unavailable, congestion), never after busy or no answer.
	Carriers []string `json:"carriers"`
}

// DID is an inbound number mapped to a subscriber. A subscriber whose
// MSISDN isn't mapped uses the MSISDN itself as their DID.
type DID struct {
	Number string `json:"number" doc:"The DID in international digits, such as 15125550100"`
	MSISDN string `json:"msisdn" doc:"The subscriber's MSISDN"`
	// OutboundCLI makes this DID the subscriber's caller ID on PSTN calls.
	OutboundCLI bool   `json:"outbound_cli" doc:"Use as the subscriber's caller ID towards carriers"`
	Note        string `json:"note" required:"false"`
}

// ShortCode is a number the gateway answers itself.
type ShortCode struct {
	Code    string `json:"code" doc:"Digits, optionally starting with * or #"`
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
	Action  string `json:"action" enum:"ani,echo,parrot,dtmf,tone,clock,callback,ringback,quality,emergency_test,alias,reject"`
	// Param: alias → the number dialled; callback → delay in seconds;
	// tone → frequency in Hz; reject → the Q.850 cause.
	Param string `json:"param" required:"false"`
}

// ShortCodeActions describes each action for the GUI.
var ShortCodeActions = map[string]string{
	"ani":            "Reads back the caller's number as the IMS asserted it, then the caller ID carriers would see",
	"echo":           "Echo test: what you say comes straight back",
	"parrot":         "Records 5 seconds, then plays them back (shows one-way audio)",
	"dtmf":           "Reads back the digits you press",
	"tone":           "Plays a test tone (Hz in the parameter; 1004 by default)",
	"clock":          "Speaking clock",
	"callback":       "Hangs up and calls you back after the delay in the parameter (seconds)",
	"ringback":       "Early media test: 15 seconds of ringback before answering",
	"quality":        "15 seconds of echo, then reads the received jitter and packet loss",
	"emergency_test": "Emergency routing test: answers locally and confirms; never reaches a carrier",
	"alias":          "Dials the number in the parameter instead",
	"reject":         "Rejects the call with the Q.850 cause in the parameter",
}

// DefaultPSTN is the gateway as installed: on, no carriers, US numbering,
// the test short codes and 999 as a local stand-in for emergency routing.
func DefaultPSTN() PSTN {
	// AMR transcoding is on by default (owner decision, 2026-12-11), and
	// so are call records.
	p := PSTN{Enabled: true, Transcoding: true, CDR: true}
	p.normalize()
	return p
}

// DefaultShortCodes are the research note's test codes plus 999, which
// stands in for 911 in emergency routing tests and is answered locally.
func DefaultShortCodes() []ShortCode {
	return []ShortCode{
		{Code: "*999", Name: "Read back my number", Enabled: true, Action: "ani"},
		{Code: "*998", Name: "Echo test", Enabled: true, Action: "echo"},
		{Code: "*997", Name: "Parrot (record and play back)", Enabled: true, Action: "parrot"},
		{Code: "*996", Name: "DTMF test", Enabled: true, Action: "dtmf"},
		{Code: "*995", Name: "1004 Hz test tone", Enabled: true, Action: "tone", Param: "1004"},
		{Code: "*994", Name: "Speaking clock", Enabled: true, Action: "clock"},
		{Code: "*993", Name: "Call me back", Enabled: true, Action: "callback", Param: "30"},
		{Code: "*992", Name: "Ringback and early media", Enabled: true, Action: "ringback"},
		{Code: "*991", Name: "Line quality", Enabled: true, Action: "quality"},
		{Code: "999", Name: "Emergency routing test (stands in for 911)", Enabled: true, Action: "emergency_test"},
	}
}

func (p *PSTN) normalize() {
	if p.IP == "" {
		p.IP = "127.0.1.4"
	}
	if p.Port == 0 {
		p.Port = 5060
	}
	if p.RTPMin == 0 && p.RTPMax == 0 {
		p.RTPMin, p.RTPMax = 32000, 35999
	}
	if p.ToneZone == "" {
		p.ToneZone = "us"
	}
	if p.Ringback == "" {
		p.Ringback = RingbackNetwork
	}
	if p.Language == "" {
		p.Language = "en"
	}
	n := &p.Numbering
	if n.CountryCode == "" && n.NationalLength == 0 && n.IntlPrefix == "" {
		*n = NumberingPlan{CountryCode: "1", NationalLength: 10, TrunkPrefix: "1", IntlPrefix: "011"}
	}
	e := &p.Emergency
	if e.Numbers == nil {
		e.Numbers = []string{"911", "933"}
	}
	if e.ResponseCode == 0 {
		e.ResponseCode = 380
	}
	if e.ResponseReason == "" {
		e.ResponseReason = "Emergency calls are not supported"
	}
	if p.ShortCodes == nil {
		p.ShortCodes = DefaultShortCodes()
	}
	if p.Carriers == nil {
		p.Carriers = []Carrier{}
	}
	if p.Routes == nil {
		p.Routes = []PSTNRoute{}
	}
	if p.DIDs == nil {
		p.DIDs = []DID{}
	}
	for i := range p.Carriers {
		c := &p.Carriers[i]
		c.ID = strings.ToLower(strings.TrimSpace(c.ID))
		if c.Auth == "" {
			c.Auth = "registration"
		}
		if c.Transport == "" {
			c.Transport = "udp"
		}
		if c.BindPort == 0 {
			c.BindPort = 5080
			if c.Transport == "tls" {
				c.BindPort = 5081
			}
		}
		if c.Expiry == 0 {
			c.Expiry = 600
		}
		if len(c.Codecs) == 0 {
			c.Codecs = []string{"ulaw", "alaw"}
		}
		if c.DTMF == "" {
			c.DTMF = "rfc4733"
		}
		if c.Egress == "" {
			c.Egress = "e164"
		}
		if c.Hosts == nil {
			c.Hosts = []string{}
		}
		if c.Match == nil {
			c.Match = []string{}
		}
		if c.LocalNets == nil {
			c.LocalNets = []string{}
		}
	}
	for i := range p.DIDs {
		p.DIDs[i].Number = digitsOnly(p.DIDs[i].Number)
		p.DIDs[i].MSISDN = digitsOnly(p.DIDs[i].MSISDN)
	}
	for i := range p.Routes {
		if p.Routes[i].Carriers == nil {
			p.Routes[i].Carriers = []string{}
		}
	}
	p.normalizeRules()
}

// digitsOnly drops "+", spaces and visual separators from a number.
func digitsOnly(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

var (
	carrierIDRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,30}$`)
	shortCodeRe = regexp.MustCompile(`^[*#]?[0-9]{1,8}$`)
	// sipUserRe is what may go in a SIP user part or Asterisk option value
	// that comes from the GUI (usernames, contact users, realms).
	sipUserRe  = regexp.MustCompile(`^[A-Za-z0-9._~+!$&'()*,;=@%-]{1,128}$`)
	hostPortRe = regexp.MustCompile(`^([A-Za-z0-9.-]+|\[[0-9A-Fa-f:]+\])(:[0-9]{1,5})?$`)
	nameRe     = regexp.MustCompile(`^[^\r\n\x00;\[\]]{1,64}$`)
	toneZoneRe = regexp.MustCompile(`^[a-z]{2}$`)
)

// EmergencyAlt is the emergency numbers as a regular expression
// alternation (they are digits only).
func (p PSTN) EmergencyAlt() string { return strings.Join(p.Emergency.Numbers, "|") }

// Normalise turns a dialled or received number into international digits
// without "+", the form MSISDNs, DIDs and routes use. Short codes and
// numbers it can't place are returned with only separators removed.
func (n NumberingPlan) Normalise(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || s[0] == '*' || s[0] == '#' {
		return s
	}
	intl := strings.HasPrefix(s, "+")
	d := digitsOnly(s)
	switch {
	case intl:
		return d
	case n.IntlPrefix != "" && strings.HasPrefix(d, n.IntlPrefix) && len(d) > len(n.IntlPrefix)+6:
		return d[len(n.IntlPrefix):]
	case n.NationalLength > 0 && len(d) == n.NationalLength:
		return n.CountryCode + d
	case n.TrunkPrefix != "" && n.TrunkPrefix != n.CountryCode && strings.HasPrefix(d, n.TrunkPrefix) &&
		len(d) == len(n.TrunkPrefix)+n.NationalLength:
		return n.CountryCode + d[len(n.TrunkPrefix):]
	}
	return d
}

// Format renders a normalised number in a carrier's egress format.
func (n NumberingPlan) Format(num, egress string) string {
	switch egress {
	case "international":
		return num
	case "national":
		if strings.HasPrefix(num, n.CountryCode) && len(num)-len(n.CountryCode) == n.NationalLength {
			return num[len(n.CountryCode):]
		}
		return n.IntlPrefix + num
	}
	return "+" + num
}

// Match reports whether a route matches a normalised number.
func (r PSTNRoute) Match(num string) bool {
	return r.Enabled && len(num) >= r.MinLen && len(num) <= r.MaxLen && strings.HasPrefix(num, r.Prefix) && digitsOnly(num) == num
}

// regex is the route as an Asterisk REGEX() expression.
func (r PSTNRoute) regex() string {
	return fmt.Sprintf("^%s[0-9]{%d,%d}$", r.Prefix, max(r.MinLen-len(r.Prefix), 0), r.MaxLen-len(r.Prefix))
}

// RouteFor says which route and carriers a number would use.
type RouteFor struct {
	Input      string   `json:"input"`
	Normalised string   `json:"normalised"`
	Result     string   `json:"result" enum:"short_code,emergency,route,rule,pbx,blocked,unrouted"`
	ShortCode  string   `json:"short_code,omitempty" required:"false"`
	Route      string   `json:"route,omitempty" required:"false"`
	Carriers   []string `json:"carriers" doc:"Carriers in the order they are tried, with the number each one is sent"`
	Detail     string   `json:"detail"`
	// Rule is the rule (or PBX link) that matched; Plan has the carriers in
	// order with their estimated cost; FinalNumber is the number after strip
	// and prepend, before each carrier's format; CLI is the caller ID.
	Rule        string        `json:"rule,omitempty" required:"false"`
	Plan        []CarrierStep `json:"plan" required:"false"`
	FinalNumber string        `json:"final_number,omitempty" required:"false"`
	CLI         string        `json:"cli,omitempty" required:"false"`
	Currency    string        `json:"currency,omitempty" required:"false"`
}

// Test explains what the gateway does with a number a subscriber dials.
func (p PSTN) Test(input string) RouteFor {
	return p.TestWith(TestInput{Number: input, At: time.Now()})
}

// TestWith is Test for a given caller and time: which rule matches, the
// carriers in the order they are tried with their estimated price, and the
// number and caller ID each is sent.
func (p PSTN) TestWith(in TestInput) RouteFor {
	p.normalize()
	input := in.Number
	in.Caller = digitsOnly(in.Caller)
	if in.At.IsZero() {
		in.At = time.Now()
	}
	num := p.Numbering.Normalise(input)
	out := RouteFor{Input: input, Normalised: num, Carriers: []string{}, Plan: []CarrierStep{}, Currency: p.Currency}
	for _, e := range p.Emergency.Numbers {
		if num == e || digitsOnly(input) == e && !strings.HasPrefix(input, "+") {
			out.Result = "emergency"
			out.Detail = fmt.Sprintf("Emergency number: the S-CSCF answers %d %s; it is never routed", p.Emergency.ResponseCode, p.Emergency.ResponseReason)
			return out
		}
	}
	for _, sc := range p.ShortCodes {
		if sc.Enabled && (sc.Code == strings.TrimSpace(input) || sc.Code == num) {
			out.Result, out.ShortCode = "short_code", sc.Code
			out.Detail = fmt.Sprintf("Short code %s (%s): %s", sc.Code, sc.Name, ShortCodeActions[sc.Action])
			return out
		}
	}
	if p.testRules(&out, in, num) {
		return out
	}
	for _, r := range p.Routes {
		if !r.Match(num) {
			continue
		}
		out.Result, out.Route = "route", r.Name
		for _, id := range r.Carriers {
			c, ok := p.carrier(id)
			if !ok || !c.Enabled {
				continue
			}
			out.Carriers = append(out.Carriers, fmt.Sprintf("%s → %s", c.ID, c.TechPrefix+p.Numbering.Format(num, c.Egress)))
		}
		if len(out.Carriers) == 0 {
			out.Detail = "Route " + r.Name + " matches, but none of its carriers is enabled: the call is refused"
		} else {
			out.Detail = "Route " + r.Name + " matches; carriers are tried in order"
		}
		return out
	}
	out.Result = "unrouted"
	out.Detail = "No route matches: the call is refused (unallocated number). There is never a catch-all to a carrier"
	return out
}

func (p PSTN) carrier(id string) (Carrier, bool) {
	for _, c := range p.Carriers {
		if c.ID == id {
			return c, true
		}
	}
	return Carrier{}, false
}

// CarrierSources are the addresses a carrier's calls may come from: its
// hosts (names resolved now) and its extra networks. Names that don't
// resolve are left out, so their calls are dropped by the firewall.
func CarrierSources(ctx context.Context, c Carrier) []string {
	var out []string
	for _, h := range c.Hosts {
		h = hostOnly(h)
		if a, err := netip.ParseAddr(h); err == nil {
			out = append(out, a.String())
			continue
		}
		rctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		addrs, err := net.DefaultResolver.LookupHost(rctx, h)
		cancel()
		if err == nil {
			out = append(out, addrs...)
		}
	}
	return append(out, c.Match...)
}

// CarrierSecretName is the secret-store name of a carrier's password.
func CarrierSecretName(id string) string {
	return configengine.SecretName(asteriskComponent, asteriskDir+"pjsip_wizard.conf", "carrier-"+id+"-password")
}

// userSecret reports whether a secret is one the admin enters (a carrier
// password, the CHF gateway's OAuth2 client secret), which deployment
// must never invent.
func userSecret(name string) bool {
	return strings.HasPrefix(name, configengine.SecretName(asteriskComponent, asteriskDir+"pjsip_wizard.conf", "carrier-")) || chargingUserSecret(name)
}

// validate checks the PSTN section; media is the IMS media range, which
// the gateway's RTP ports must not overlap.
func (p PSTN) validate(s Site) []error {
	var errs []error
	bad := func(f string, a ...any) { errs = append(errs, fmt.Errorf("PSTN: "+f, a...)) }
	// The ringback between phones is the network's whether or not the PSTN
	// gateway runs.
	switch p.Ringback {
	case RingbackPhone:
	case RingbackNetwork:
		if p.RingbackTone != "" {
			if _, ok := tones.ProfileZone(p.RingbackTone); !ok {
				bad("ringback tone %q must be one of %s, or empty for the tone zone's", p.RingbackTone, strings.Join(tones.ProfileIDs(), " "))
			}
		} else if !tones.Has(p.ToneZone) {
			bad("the network ringback has no tone for zone %q; use one of %s, pick a ringback tone, or let each phone play its own tone", p.ToneZone, strings.Join(tones.Zones(), " "))
		}
	default:
		bad("ringback %q must be %q or %q", p.Ringback, RingbackNetwork, RingbackPhone)
	}
	if !p.Enabled {
		return errs
	}
	if a, err := netip.ParseAddr(p.IP); err != nil || !a.IsLoopback() {
		bad("the gateway's IMS address %q must be a loopback address such as 127.0.1.4", p.IP)
	}
	if p.Port < 1 || p.Port > 65535 {
		bad("gateway port %d is out of range", p.Port)
	}
	if p.MediaIP != "" {
		if a, err := netip.ParseAddr(p.MediaIP); err != nil || a.IsLoopback() || a.IsUnspecified() {
			bad("the gateway media address %q must be a real address, not loopback", p.MediaIP)
		}
	}
	if p.RTPMin < 1024 || p.RTPMax > 65535 || p.RTPMin >= p.RTPMax {
		bad("RTP port range %d–%d is invalid", p.RTPMin, p.RTPMax)
	} else if p.RTPMin <= s.Media.PortMax && s.Media.PortMin <= p.RTPMax {
		bad("RTP ports %d–%d overlap the media ports %d–%d", p.RTPMin, p.RTPMax, s.Media.PortMin, s.Media.PortMax)
	}
	if !toneZoneRe.MatchString(p.ToneZone) {
		bad("tone zone %q must be a two-letter country code", p.ToneZone)
	}
	if p.Language != "en" {
		bad("only English prompts are installed")
	}
	n := p.Numbering
	if n.CountryCode == "" || len(n.CountryCode) > 3 || digitsOnly(n.CountryCode) != n.CountryCode || n.CountryCode[0] == '0' {
		bad("country code %q must be 1–3 digits", n.CountryCode)
	}
	if n.NationalLength < 4 || n.NationalLength > 14 {
		bad("national number length must be 4–14")
	}
	if len(n.TrunkPrefix) > 2 || digitsOnly(n.TrunkPrefix) != n.TrunkPrefix {
		bad("trunk prefix %q must be at most 2 digits", n.TrunkPrefix)
	}
	if n.IntlPrefix == "" || len(n.IntlPrefix) > 4 || digitsOnly(n.IntlPrefix) != n.IntlPrefix {
		bad("international prefix %q must be 1–4 digits", n.IntlPrefix)
	}
	switch p.Emergency.ResponseCode {
	case 380, 403, 404, 488, 500, 503:
	default:
		bad("emergency response %d is not one of 380, 403, 404, 488, 500, 503", p.Emergency.ResponseCode)
	}
	if !nameRe.MatchString(p.Emergency.ResponseReason) || strings.ContainsAny(p.Emergency.ResponseReason, `"\<>&$`) {
		bad("emergency response reason must be 1–64 characters without quotes, <, >, & or $")
	}
	emergency := map[string]bool{}
	for _, e := range p.Emergency.Numbers {
		if !shortCodeRe.MatchString(e) || e[0] == '*' || e[0] == '#' {
			bad("emergency number %q must be digits", e)
		}
		emergency[e] = true
	}
	codes := map[string]bool{}
	for _, sc := range p.ShortCodes {
		if !shortCodeRe.MatchString(sc.Code) {
			bad("short code %q must be up to 8 digits, optionally starting with * or #", sc.Code)
		}
		if codes[sc.Code] {
			bad("short code %s is listed twice", sc.Code)
		}
		codes[sc.Code] = true
		if emergency[sc.Code] {
			bad("short code %s is also an emergency number", sc.Code)
		}
		if !nameRe.MatchString(sc.Name) {
			bad("short code %s needs a name (1–64 characters)", sc.Code)
		}
		if _, ok := ShortCodeActions[sc.Action]; !ok {
			bad("short code %s: unknown action %q", sc.Code, sc.Action)
			continue
		}
		param := func(lo, hi int, what string) {
			if sc.Param == "" {
				return
			}
			v, err := strconv.Atoi(sc.Param)
			if err != nil || v < lo || v > hi {
				bad("short code %s: %s must be %d–%d", sc.Code, what, lo, hi)
			}
		}
		switch sc.Action {
		case "tone":
			param(100, 8000, "the tone frequency")
		case "callback":
			param(5, 600, "the callback delay")
		case "reject":
			param(1, 127, "the Q.850 cause")
		case "alias":
			if sc.Param == "" || !shortCodeRe.MatchString(strings.TrimPrefix(sc.Param, "+")) && digitsOnly(sc.Param) != strings.TrimPrefix(sc.Param, "+") {
				bad("short code %s: an alias needs the number to dial", sc.Code)
			}
		default:
			if sc.Param != "" {
				bad("short code %s: the %s action takes no parameter", sc.Code, sc.Action)
			}
		}
	}
	ids := map[string]bool{}
	binds := map[string]string{}
	for _, c := range p.Carriers {
		who := "carrier " + c.ID
		if !carrierIDRe.MatchString(c.ID) {
			bad("carrier name %q must start with a letter and use only a–z, 0–9 and '-' (31 at most)", c.ID)
		}
		if ids[c.ID] {
			bad("carrier %s is listed twice", c.ID)
		}
		ids[c.ID] = true
		if !nameRe.MatchString(c.Name) {
			bad("%s needs a display name (1–64 characters)", who)
		}
		switch c.Auth {
		case "registration", "ip":
		default:
			bad("%s: authentication %q is not registration or ip", who, c.Auth)
		}
		switch c.Transport {
		case "udp", "tcp", "tls":
		default:
			bad("%s: transport %q is not udp, tcp or tls", who, c.Transport)
		}
		a, err := netip.ParseAddr(c.BindIP)
		if err != nil || a.IsUnspecified() || a.IsLoopback() {
			bad("%s: the trunk address %q must be one of the host's addresses", who, c.BindIP)
		}
		if c.BindPort < 1 || c.BindPort > 65535 {
			bad("%s: trunk port %d is out of range", who, c.BindPort)
		}
		// A transport is an address, port and protocol; carriers may share
		// one only with the same NAT settings.
		key := fmt.Sprintf("%s:%d/%s", c.BindIP, c.BindPort, c.Transport)
		nat := c.ExternalIP + "|" + strings.Join(c.LocalNets, ",")
		if prev, ok := binds[key]; ok && prev != nat {
			bad("%s: carriers sharing %s must use the same public address and local networks", who, key)
		}
		binds[key] = nat
		if c.BindIP == s.PCSCF.IP && c.BindPort == s.PCSCF.Port {
			bad("%s: %s:%d is the P-CSCF's SIP port; use another port such as 5080", who, c.BindIP, c.BindPort)
		}
		if c.ExternalIP != "" {
			if a, err := netip.ParseAddr(c.ExternalIP); err != nil || a.IsUnspecified() || a.IsLoopback() {
				bad("%s: public address %q is not valid", who, c.ExternalIP)
			}
		}
		for _, cidr := range append(slices.Clone(c.LocalNets), c.Match...) {
			if _, err := netip.ParsePrefix(cidr); err != nil {
				if _, err2 := netip.ParseAddr(cidr); err2 != nil {
					bad("%s: %q is not an address or CIDR", who, cidr)
				}
			}
		}
		if len(c.Hosts) == 0 {
			bad("%s needs at least one carrier host", who)
		}
		for _, h := range c.Hosts {
			if !hostPortRe.MatchString(h) {
				bad("%s: host %q must be host or host:port", who, h)
			}
		}
		if c.Registrar != "" && !regexp.MustCompile(`^sips?:[A-Za-z0-9.\-\[\]:]+(;transport=(udp|tcp|tls))?$`).MatchString(c.Registrar) {
			bad("%s: registrar %q must look like sip:host[:port]", who, c.Registrar)
		}
		for _, f := range []struct{ name, v string }{{"username", c.Username}, {"auth username", c.AuthUsername}, {"realm", c.Realm}, {"contact user", c.ContactUser}} {
			if f.v != "" && !sipUserRe.MatchString(f.v) {
				bad("%s: %s contains characters that aren't allowed", who, f.name)
			}
		}
		if c.Auth == "registration" {
			if c.Username == "" {
				bad("%s: registration needs a username", who)
			}
			if !c.HasPassword && c.Password == "" {
				bad("%s: registration needs a password", who)
			}
			if c.Expiry < 60 || c.Expiry > 86400 {
				bad("%s: registration expiry must be 60–86400 seconds", who)
			}
		}
		if strings.ContainsAny(c.Password, "\r\n") {
			bad("%s: the password can't contain line breaks", who)
		}
		if len(c.Codecs) == 0 {
			bad("%s needs at least one codec", who)
		}
		for _, cd := range c.Codecs {
			if !slices.Contains([]string{"ulaw", "alaw", "g722", "g729", "opus"}, cd) {
				bad("%s: codec %q is not ulaw, alaw, g722, g729 or opus", who, cd)
			}
		}
		switch c.DTMF {
		case "rfc4733", "inband", "info":
		default:
			bad("%s: DTMF mode %q is not rfc4733, inband or info", who, c.DTMF)
		}
		if c.SRTP && c.Transport != "tls" {
			bad("%s: SRTP needs the TLS transport (the keys travel in the SDP)", who)
		}
		switch c.Egress {
		case "e164", "international", "national":
		default:
			bad("%s: number format %q is not e164, international or national", who, c.Egress)
		}
		if c.TechPrefix != "" && (len(c.TechPrefix) > 8 || !regexp.MustCompile(`^[0-9*#]+$`).MatchString(c.TechPrefix)) {
			bad("%s: tech prefix %q must be up to 8 digits, * or #", who, c.TechPrefix)
		}
		if c.MaxChannels < 0 || c.MaxChannels > 10000 {
			bad("%s: channel limit must be 0–10000", who)
		}
		if c.Qualify < 0 || c.Qualify > 3600 {
			bad("%s: keepalive interval must be 0–3600 seconds", who)
		}
	}
	routeNames := map[string]bool{}
	for _, r := range p.Routes {
		who := "route " + r.Name
		if !nameRe.MatchString(r.Name) {
			bad("every route needs a name (1–64 characters)")
		}
		if routeNames[r.Name] {
			bad("route %q is listed twice", r.Name)
		}
		routeNames[r.Name] = true
		if digitsOnly(r.Prefix) != r.Prefix || len(r.Prefix) > 15 {
			bad("%s: prefix %q must be digits", who, r.Prefix)
		}
		if r.MinLen < 1 || r.MaxLen > 18 || r.MinLen > r.MaxLen || r.MaxLen < len(r.Prefix) {
			bad("%s: number lengths %d–%d are invalid", who, r.MinLen, r.MaxLen)
		}
		// Toll-fraud and safety invariants: a route never covers an
		// emergency number or a short code, and an empty prefix needs at
		// least 7 digits, so it can't catch short numbers.
		if r.Prefix == "" && r.MinLen < 7 {
			bad("%s: a route without a prefix must require at least 7 digits", who)
		}
		for e := range emergency {
			if r.Match(e) || r.Match(p.Numbering.Normalise(e)) {
				bad("%s would send emergency number %s to a carrier", who, e)
			}
		}
		for _, sc := range p.ShortCodes {
			if r.Match(sc.Code) {
				bad("%s also matches short code %s", who, sc.Code)
			}
		}
		if len(r.Carriers) == 0 {
			bad("%s needs at least one carrier", who)
		}
		for _, id := range r.Carriers {
			if !ids[id] {
				bad("%s uses carrier %q, which doesn't exist", who, id)
			}
		}
	}
	dids := map[string]bool{}
	cli := map[string]bool{}
	for _, d := range p.DIDs {
		if len(d.Number) < 4 || len(d.Number) > 15 {
			bad("DID %q must be 4–15 digits", d.Number)
		}
		if dids[d.Number] {
			bad("DID %s is listed twice", d.Number)
		}
		dids[d.Number] = true
		if len(d.MSISDN) < 1 || len(d.MSISDN) > 15 {
			bad("DID %s needs the subscriber's MSISDN", d.Number)
		}
		if d.OutboundCLI {
			if cli[d.MSISDN] {
				bad("subscriber %s has more than one DID marked as caller ID", d.MSISDN)
			}
			cli[d.MSISDN] = true
		}
		if emergency[d.Number] || codes[d.Number] {
			bad("DID %s is also an emergency number or short code", d.Number)
		}
		if strings.ContainsAny(d.Note, "\r\n") {
			bad("DID %s: the note can't contain line breaks", d.Number)
		}
	}
	p.validateRules(emergency, codes, ids, dids, bad)
	return errs
}
