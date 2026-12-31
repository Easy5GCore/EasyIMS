package ims

import (
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/goccy/go-yaml"

	mmadmin "github.com/Easy5GCore/EasyCore-MMTel/admin"
	"github.com/Easy5GCore/EasyCore-MMTel/daemon"
	"github.com/Easy5GCore/EasyCore-MMTel/engine"
	"github.com/Easy5GCore/EasyCore-MMTel/simservs"
	"github.com/paulmataruso/easyims/internal/configengine"
	"github.com/paulmataruso/easyims/internal/network"
)

// MMTel is the multimedia telephony application server (ADR-0029):
// kamailio-tas, a proxy-mode AS on ISC, asks easyims-mmtel what to do with
// each call (forwarding, barring, caller-ID rules); easyims-mmtel also
// serves Ut, where phones read and change their settings over XCAP.
type MMTel struct {
	Enabled bool `json:"enabled" doc:"Run the MMTel application server: call forwarding, barring, caller ID and the other supplementary services"`
	// IP and Port are kamailio-tas's SIP address (loopback, beside the CSCFs).
	IP   string `json:"ip" doc:"TAS SIP address (loopback, beside the CSCFs)"`
	Port int    `json:"port"`
	// ControlPort is easyims-mmtel's loopback HTTP port: the TAS asks it
	// for decisions and Prometheus reads its metrics there.
	ControlPort int           `json:"control_port" doc:"easyims-mmtel's loopback HTTP port (TAS decisions, metrics)"`
	Services    MMTelServices `json:"services"`
	Defaults    MMTelDefaults `json:"defaults"`
	Ut          Ut            `json:"ut"`
	Conference  Conference    `json:"conference"`
	// Voicemail is built-in voicemail with message waiting (ADR-0033).
	Voicemail Voicemail `json:"voicemail"`
	// FeatureCodes are the codes phones without Ut dial (ADR-0029 Q5).
	FeatureCodes FeatureCodes `json:"feature_codes"`
}

// FeatureCodes are star codes subscribers dial to change their services
// from a phone without Ut, and to hide or show their number on one call
// (North American vertical service codes by default). A blank code turns
// that one off.
type FeatureCodes struct {
	Enabled  bool   `json:"enabled" doc:"Let subscribers change forwarding, Do Not Disturb and anonymous call rejection, and hide or show their number on one call, by dialling codes"`
	CFUOn    string `json:"cfu_on" doc:"Forward all calls: the code, then the number (the code alone forwards to the last number again)"`
	CFUOff   string `json:"cfu_off" doc:"Stop forwarding all calls"`
	CFBOn    string `json:"cfb_on" doc:"Forward calls when busy: the code, then the number"`
	CFBOff   string `json:"cfb_off" doc:"Stop forwarding when busy"`
	CFNROn   string `json:"cfnr_on" doc:"Forward calls not answered: the code, then the number"`
	CFNROff  string `json:"cfnr_off" doc:"Stop forwarding calls not answered"`
	DNDOn    string `json:"dnd_on" doc:"Do Not Disturb on"`
	DNDOff   string `json:"dnd_off" doc:"Do Not Disturb off"`
	ACROn    string `json:"acr_on" doc:"Reject calls from hidden numbers"`
	ACROff   string `json:"acr_off" doc:"Accept calls from hidden numbers again"`
	HideOnce string `json:"hide_once" doc:"Hide my number on this call: the code, then the number to call"`
	ShowOnce string `json:"show_once" doc:"Show my number on this call (when it is hidden by default): the code, then the number to call"`
	// Answer ends the call after a change when there is no spoken
	// confirmation.
	Answer int `json:"answer" enum:"403,404,480,486,487,603" doc:"SIP response that ends the call after a change code when there is no spoken confirmation"`
	// Announce answers a change code's call, says what changed (or why
	// nothing did) and hangs up. The conference focus's Asterisk plays the
	// recordings; it runs while this is on, conferences or not.
	Announce bool `json:"announce" doc:"Answer the call of a change code, say what changed (or why it was refused) and hang up"`
	// ReadBack says the number calls are now forwarded to.
	ReadBack bool `json:"read_back" doc:"After a forwarding code, also say the number calls are forwarded to"`
	// Prompts are what each confirmation plays.
	Prompts FeaturePrompts `json:"prompts"`
}

// FeaturePrompts are the recordings of the spoken confirmations: Asterisk
// sound names (relative to its sounds directory, without the extension),
// several joined with &. The stock ones are Asterisk's own English prompts
// (asterisk-core-sounds-en-wav); your own recordings go beside them under
// your own names.
type FeaturePrompts struct {
	CFUOn   string `json:"cfu_on" doc:"Played after forward all calls is turned on"`
	CFUOff  string `json:"cfu_off" doc:"Played after forward all calls is turned off"`
	CFBOn   string `json:"cfb_on" doc:"Played after forward when busy is turned on"`
	CFBOff  string `json:"cfb_off" doc:"Played after forward when busy is turned off"`
	CFNROn  string `json:"cfnr_on" doc:"Played after forward calls not answered is turned on"`
	CFNROff string `json:"cfnr_off" doc:"Played after forward calls not answered is turned off"`
	DNDOn   string `json:"dnd_on" doc:"Played after Do Not Disturb is turned on"`
	DNDOff  string `json:"dnd_off" doc:"Played after Do Not Disturb is turned off"`
	ACROn   string `json:"acr_on" doc:"Played after calls from hidden numbers are rejected"`
	ACROff  string `json:"acr_off" doc:"Played after calls from hidden numbers are accepted again"`
	// Number comes before the forwarding number read back digit by digit.
	Number string `json:"number" doc:"Played before the forwarding number, which is then read digit by digit"`
	// The refusals.
	NotAvailable  string `json:"not_available" doc:"Played when the service is off network-wide or not provided to the subscriber"`
	NotAllowed    string `json:"not_allowed" doc:"Played when the forwarding number is not allowed (an emergency or forbidden number, or not a number when only numbers are allowed)"`
	BadNumber     string `json:"bad_number" doc:"Played when what follows the code is not a telephone number"`
	DialNumber    string `json:"dial_number" doc:"Played when the code needs a number after it and none was dialled"`
	DialCodeAlone string `json:"dial_code_alone" doc:"Played when a code that takes no number was dialled with one"`
	TryLater      string `json:"try_later" doc:"Played when the change could not be made (the database didn't answer)"`
}

// Map is the prompts by easyims-mmtel's message names.
func (p FeaturePrompts) Map() map[string]string {
	return map[string]string{
		engine.FeatureCFUOn: p.CFUOn, engine.FeatureCFUOff: p.CFUOff, engine.FeatureCFBOn: p.CFBOn,
		engine.FeatureCFBOff: p.CFBOff, engine.FeatureCFNROn: p.CFNROn, engine.FeatureCFNROff: p.CFNROff,
		engine.FeatureDNDOn: p.DNDOn, engine.FeatureDNDOff: p.DNDOff, engine.FeatureACROn: p.ACROn,
		engine.FeatureACROff: p.ACROff, engine.PromptNumber: p.Number, engine.PromptNotAvailable: p.NotAvailable,
		engine.PromptNotAllowed: p.NotAllowed, engine.PromptBadNumber: p.BadNumber, engine.PromptDialNumber: p.DialNumber,
		engine.PromptDialCodeAlone: p.DialCodeAlone, engine.PromptTryLater: p.TryLater,
	}
}

func (p *FeaturePrompts) fields() []*string {
	return []*string{&p.CFUOn, &p.CFUOff, &p.CFBOn, &p.CFBOff, &p.CFNROn, &p.CFNROff, &p.DNDOn, &p.DNDOff,
		&p.ACROn, &p.ACROff, &p.Number, &p.NotAvailable, &p.NotAllowed, &p.BadNumber, &p.DialNumber,
		&p.DialCodeAlone, &p.TryLater}
}

// DefaultFeaturePrompts are Asterisk's stock English prompts (Allison
// Smith's voice): "Call-Forward Unconditional. Activated.", "That feature
// is not available on this line." and so on. Asterisk has no prompt about
// anonymous calls: those say "Activated." or "De-activated." alone.
func DefaultFeaturePrompts() FeaturePrompts {
	return FeaturePrompts{
		CFUOn: "call-fwd-unconditional&activated", CFUOff: "call-fwd-unconditional&de-activated",
		CFBOn: "call-fwd-on-busy&activated", CFBOff: "call-fwd-on-busy&de-activated",
		CFNROn: "call-fwd-no-ans&activated", CFNROff: "call-fwd-no-ans&de-activated",
		DNDOn: "do-not-disturb&activated", DNDOff: "do-not-disturb&de-activated",
		ACROn: "activated", ACROff: "de-activated",
		Number:        "telephone-number",
		NotAvailable:  "feature-not-avail-line",
		NotAllowed:    "privacy-incorrect",
		BadNumber:     "privacy-incorrect&check-number-dial-again",
		DialNumber:    "check-number-dial-again",
		DialCodeAlone: "cannot-complete-as-dialed&check-number-dial-again",
		TryLater:      "im-sorry&please-try-call-later",
	}
}

// Codes maps engine feature names to the codes set.
func (f FeatureCodes) Codes() map[string]string {
	out := map[string]string{}
	for k, v := range map[string]string{
		engine.FeatureCFUOn: f.CFUOn, engine.FeatureCFUOff: f.CFUOff, engine.FeatureCFBOn: f.CFBOn,
		engine.FeatureCFBOff: f.CFBOff, engine.FeatureCFNROn: f.CFNROn, engine.FeatureCFNROff: f.CFNROff,
		engine.FeatureDNDOn: f.DNDOn, engine.FeatureDNDOff: f.DNDOff, engine.FeatureACROn: f.ACROn,
		engine.FeatureACROff: f.ACROff, engine.FeatureHideOnce: f.HideOnce, engine.FeatureShowOnce: f.ShowOnce,
	} {
		if v != "" {
			out[k] = v
		}
	}
	return out
}

// DefaultFeatureCodes are the North American codes, off.
func DefaultFeatureCodes() FeatureCodes {
	d := engine.DefaultFeatureCodes
	return FeatureCodes{CFUOn: d[engine.FeatureCFUOn], CFUOff: d[engine.FeatureCFUOff], CFBOn: d[engine.FeatureCFBOn],
		CFBOff: d[engine.FeatureCFBOff], CFNROn: d[engine.FeatureCFNROn], CFNROff: d[engine.FeatureCFNROff],
		DNDOn: d[engine.FeatureDNDOn], DNDOff: d[engine.FeatureDNDOff], ACROn: d[engine.FeatureACROn],
		ACROff: d[engine.FeatureACROff], HideOnce: d[engine.FeatureHideOnce], ShowOnce: d[engine.FeatureShowOnce],
		Answer: 603, Announce: true, ReadBack: true, Prompts: DefaultFeaturePrompts()}
}

// MMTelServices are the network-wide service switches and rules.
type MMTelServices struct {
	CDIV bool `json:"cdiv" doc:"Call forwarding: unconditional, busy, no reply, not reachable, not logged in"`
	ICB  bool `json:"icb" doc:"Incoming call barring, including anonymous call rejection"`
	OCB  bool `json:"ocb" doc:"Outgoing call barring: all, international, international except home country"`
	OIR  bool `json:"oir" doc:"Caller ID restriction (OIR/CLIR)"`
	OIP  bool `json:"oip" doc:"Caller ID presentation can be switched off per subscriber (OIP)"`
	TIR  bool `json:"tir" doc:"Connected-number restriction (TIR) and presentation (TIP)"`
	// MaxDiversions stops forwarding loops (TS 24.604 §4.5.2.6.1).
	MaxDiversions int `json:"max_diversions" doc:"Most times one call may be forwarded"`
	// UnregisteredIsUnreachable lets a not-reachable rule forward calls to a
	// phone that is not registered when it has no not-logged-in rule.
	UnregisteredIsUnreachable bool `json:"unregistered_is_unreachable" doc:"Forward calls to an unregistered phone with its not-reachable rule when it has no not-logged-in rule"`
	Notify181                 bool `json:"notify_181" doc:"Tell the caller the call is being forwarded (181) when the rule asks for it"`
	DiversionHeader           bool `json:"diversion_header" doc:"Add a Diversion header (RFC 5806) besides History-Info, for PSTN carriers and voicemail systems that need it"`
	// DNDCode is the reply when Do Not Disturb is on.
	DNDCode int `json:"dnd_code" enum:"480,486,603" doc:"SIP response to callers of a subscriber in Do Not Disturb"`
	// NumbersOnly limits forwarding targets to telephone numbers.
	NumbersOnly bool `json:"numbers_only" doc:"Forwarding targets must be telephone numbers (no SIP URIs)"`
	// ForbiddenTargets are numbers calls may never be forwarded to, besides
	// the emergency numbers.
	ForbiddenTargets []string `json:"forbidden_targets" doc:"Numbers calls may never be forwarded to, besides the emergency numbers"`
	// TimeZone reads the times of validity conditions that carry no zone.
	TimeZone string `json:"time_zone" doc:"Time zone (IANA name, for example Europe/Berlin; UTC by default) in which the times of a forwarding or barring rule's validity are read when they carry no zone of their own"`
	// UnknownBarringMatch: a stored barring rule with a condition the TAS
	// cannot evaluate counts as matching.
	UnknownBarringMatch bool `json:"unknown_barring_match" doc:"Treat a barring rule that has a condition this network cannot evaluate (sphere, presence status, external list) as matching, so it bars; off, such a rule is skipped and the call goes through. Only rules saved before the network began refusing these conditions can have one"`
	// DecisionTimeoutMS is how long the TAS waits for easyims-mmtel before
	// it lets the call continue without services.
	DecisionTimeoutMS int `json:"decision_timeout_ms" doc:"Milliseconds the TAS waits for a decision before letting the call continue untouched"`
}

// MMTelDefaults is the document a new subscriber starts with.
type MMTelDefaults struct {
	NoReplyTimer int    `json:"no_reply_timer" doc:"Seconds of ringing before forwarding on no reply (5–180)"`
	OIR          string `json:"oir" enum:"restricted,not-restricted" doc:"Caller ID shown or hidden by default"`
	OIP          bool   `json:"oip" doc:"Callers' numbers shown"`
	TIP          bool   `json:"tip" doc:"The answering party's number shown"`
	CW           bool   `json:"cw" doc:"Call waiting on (the phone enforces it)"`
}

// Ut is the XCAP server phones use to manage their services (TS 24.623).
type Ut struct {
	Enabled bool `json:"enabled" doc:"Let phones read and change their supplementary services over Ut (XCAP)"`
	// IP is a UE-facing address of this host; blank uses the P-CSCF's.
	IP      string `json:"ip" required:"false" doc:"Address phones reach Ut on; blank uses the P-CSCF address"`
	Port    int    `json:"port" doc:"HTTP port (phones default to 80)"`
	TLS     bool   `json:"tls" doc:"Also serve HTTPS (self-signed certificate; phones rarely check it)"`
	TLSPort int    `json:"tls_port"`
	// Auth lists the accepted authentication methods, tried in order.
	Auth []string `json:"auth" enum:"ims,digest,subnet" doc:"How a phone proves who it is: ims (it registered from the same address), digest (a Ut password per subscriber), subnet (any address in the trusted pools; labs only)"`
	// TrustedSubnets are UE pools whose phones may manage any subscriber's
	// services when "subnet" is on.
	TrustedSubnets []string `json:"trusted_subnets" doc:"UE address pools trusted without proof (subnet authentication)"`
	// Lenient accepts selectors without namespace prefixes or without the
	// simservs step (some phones send them).
	Lenient bool `json:"lenient" doc:"Accept the non-standard request forms some phones send"`
	// AutoCreate gives a subscriber the default document on its phone's
	// first Ut request.
	AutoCreate bool `json:"auto_create" doc:"Create the default service settings on a phone's first Ut request"`
	RateLimit  int  `json:"rate_limit" doc:"Requests per minute per phone address"`
	// StoreUnsupported keeps rules with conditions the TAS cannot evaluate.
	StoreUnsupported bool `json:"store_unsupported" doc:"Save rules a phone sends with a condition this network cannot evaluate (sphere, presence status, external list) instead of refusing them with 409; they are stored but never forward, and bar only when the barring option below is on"`
}

// Conference is the ad-hoc conference focus (TS 24.147): a second
// Asterisk instance driven over ARI by easyims-mmtel.
type Conference struct {
	Enabled bool `json:"enabled" doc:"Three-way calling and conferences through the conference focus"`
	// IP and Port are the focus's SIP address (loopback).
	IP   string `json:"ip" doc:"Conference focus SIP address (loopback)"`
	Port int    `json:"port"`
	// ARIPort is the focus's loopback ARI (HTTP) port.
	ARIPort int `json:"ari_port" doc:"Conference focus ARI port (loopback)"`
	RTPMin  int `json:"rtp_port_min" doc:"Conference RTP ports; must not overlap other media ports"`
	RTPMax  int `json:"rtp_port_max"`
	// FactoryURIs are extra conference factory URIs besides the 3GPP
	// default sip:mmtel@conf-factory.<domain>.
	FactoryURIs     []string `json:"factory_uris" doc:"Extra conference factory URIs; sip:mmtel@conf-factory.<domain> always works"`
	MaxParticipants int      `json:"max_participants" doc:"Most participants in one conference"`
	// EventsPort is easyims-mmtel's SIP port on the focus address: the
	// conference event package (who is in the call) and REFERs phones send
	// outside the conference call.
	EventsPort int `json:"events_port" doc:"SIP port on the focus address where easyims-mmtel answers conference subscriptions and REFERs sent outside the call"`
	// KeepWithoutCreator keeps a conference going after its creator hangs
	// up, while two others remain; by default it ends for everyone.
	KeepWithoutCreator bool `json:"keep_without_creator" doc:"Keep the conference going after the person who started it hangs up, while two others remain"`
	// JoinTones plays a short tone to everyone when someone joins or leaves.
	JoinTones bool `json:"join_tones" doc:"Play a short tone when someone joins or leaves"`
}

// Component and unit names.
const (
	TASComponent   = "tas"
	MMTelComponent = "mmtel"
	TASUnit        = "kamailio-tas.service"
	MMTelUnit      = "easyims-mmtel.service"
	mmtelDir       = "/etc/easyims-mmtel/"
	mmtelConfig    = mmtelDir + "mmtel.yaml"
	// HEPCaptureIDTAS is the TAS's HEP capture id in the SIP trace.
	HEPCaptureIDTAS = 105
)

// MMTelUnits are the services MMTel adds.
var MMTelUnits = []string{MMTelUnit, TASUnit}

// MMTelDBSecret is the secret-store name of the mmtel database password
// (database.password in mmtel.yaml).
func MMTelDBSecret() string {
	return configengine.SecretName(MMTelComponent, mmtelConfig, "password")
}

// mmtelARISecret and mmtelHSSKeySecret name the focus's ARI password and
// pyHSS's provisioning key in mmtel.yaml. A placeholder is named after the
// file and key it is in (what the config engine finds when it reads the
// file back); these two are copies of the focus's and pyHSS's secrets
// (secretCopies).
func mmtelARISecret() string {
	return configengine.SecretName(MMTelComponent, mmtelConfig, "ari_password")
}

func mmtelHSSKeySecret() string {
	return configengine.SecretName(MMTelComponent, mmtelConfig, "hss_provisioning_key")
}

// secretCopies maps secrets a file holds under its own name to the secret
// whose value they carry; each deployment sets the copy to the source's
// value.
func secretCopies() map[string]string {
	return map[string]string{
		mmtelARISecret():    ConferenceARISecret(),
		mmtelHSSKeySecret(): configengine.SecretName("pyhss", "/etc/pyhss/config.yaml", "provisioning_key"),
		MMTelHookSecret():   VoicemailHookSecret(),
	}
}

// DefaultMMTel returns the MMTel defaults (off).
func DefaultMMTel() MMTel {
	return MMTel{
		IP: "127.0.1.6", Port: 5060, ControlPort: 9166,
		Services: MMTelServices{CDIV: true, ICB: true, OCB: true, OIR: true, OIP: true, TIR: true, MaxDiversions: 5,
			UnregisteredIsUnreachable: true, Notify181: true, DNDCode: 486, ForbiddenTargets: []string{}, DecisionTimeoutMS: 800,
			TimeZone: "UTC"},
		Defaults: MMTelDefaults{NoReplyTimer: 20, OIR: "not-restricted", OIP: true, TIP: true, CW: true},
		Ut: Ut{Port: 80, TLSPort: 443, Auth: []string{"ims", "digest"}, TrustedSubnets: []string{}, Lenient: true,
			AutoCreate: true, RateLimit: 120},
		Conference: Conference{IP: "127.0.1.7", Port: 5060, ARIPort: 8089, RTPMin: 31000, RTPMax: 31999,
			FactoryURIs: []string{}, MaxParticipants: 6, EventsPort: 5062},
		Voicemail:    DefaultVoicemail(),
		FeatureCodes: DefaultFeatureCodes(),
	}
}

func (m *MMTel) normalize(s *Site) {
	d := DefaultMMTel()
	fillS := func(p *string, v string) {
		*p = strings.TrimSpace(*p)
		if *p == "" {
			*p = v
		}
	}
	fillI := func(p *int, v int) {
		if *p == 0 {
			*p = v
		}
	}
	fillS(&m.IP, d.IP)
	fillI(&m.Port, d.Port)
	fillI(&m.ControlPort, d.ControlPort)
	fillI(&m.Services.MaxDiversions, d.Services.MaxDiversions)
	fillI(&m.Services.DNDCode, d.Services.DNDCode)
	fillI(&m.Services.DecisionTimeoutMS, d.Services.DecisionTimeoutMS)
	fillS(&m.Services.TimeZone, d.Services.TimeZone)
	fillI(&m.Defaults.NoReplyTimer, d.Defaults.NoReplyTimer)
	fillS(&m.Defaults.OIR, d.Defaults.OIR)
	fillI(&m.Ut.Port, d.Ut.Port)
	fillI(&m.Ut.TLSPort, d.Ut.TLSPort)
	fillI(&m.Ut.RateLimit, d.Ut.RateLimit)
	if len(m.Ut.Auth) == 0 {
		m.Ut.Auth = append([]string{}, d.Ut.Auth...)
	}
	m.Ut.IP = strings.TrimSpace(m.Ut.IP)
	fillS(&m.Conference.IP, d.Conference.IP)
	fillI(&m.Conference.Port, d.Conference.Port)
	fillI(&m.Conference.ARIPort, d.Conference.ARIPort)
	fillI(&m.Conference.RTPMin, d.Conference.RTPMin)
	fillI(&m.Conference.RTPMax, d.Conference.RTPMax)
	fillI(&m.Conference.MaxParticipants, d.Conference.MaxParticipants)
	fillI(&m.Conference.EventsPort, d.Conference.EventsPort)
	m.Voicemail.normalize()
	if m.Services.ForbiddenTargets == nil {
		m.Services.ForbiddenTargets = []string{}
	}
	if m.Ut.TrustedSubnets == nil {
		m.Ut.TrustedSubnets = []string{}
	}
	if m.Conference.FactoryURIs == nil {
		m.Conference.FactoryURIs = []string{}
	}
	for i, n := range m.Services.ForbiddenTargets {
		m.Services.ForbiddenTargets[i] = digitsOnly(n)
	}
	fc := &m.FeatureCodes
	for _, p := range []*string{&fc.CFUOn, &fc.CFUOff, &fc.CFBOn, &fc.CFBOff, &fc.CFNROn, &fc.CFNROff,
		&fc.DNDOn, &fc.DNDOff, &fc.ACROn, &fc.ACROff, &fc.HideOnce, &fc.ShowOnce} {
		*p = strings.ReplaceAll(strings.TrimSpace(*p), " ", "")
	}
	// Never configured (a site from before feature codes): the defaults.
	if len(fc.Codes()) == 0 {
		on := fc.Enabled
		*fc = d.FeatureCodes
		fc.Enabled = on
	}
	fillI(&fc.Answer, d.FeatureCodes.Answer)
	dp := d.FeatureCodes.Prompts
	for i, p := range fc.Prompts.fields() {
		fillS(p, *dp.fields()[i])
	}
}

// announceOn says whether change codes get a spoken confirmation.
func announceOn(s Site) bool {
	return s.MMTel.Enabled && s.MMTel.FeatureCodes.Enabled && s.MMTel.FeatureCodes.Announce
}

// utIP is the address Ut listens on.
func utIP(s Site) string { return firstNonEmpty(s.MMTel.Ut.IP, s.PCSCF.IP) }

func (m MMTel) validate(s Site) []error {
	if !m.Enabled {
		return nil
	}
	var errs []error
	bad := func(f string, a ...any) { errs = append(errs, fmt.Errorf("MMTel: "+f, a...)) }
	loop := func(what, ip string) {
		if a, err := netip.ParseAddr(ip); err != nil || !a.IsLoopback() {
			bad("the %s address %q must be a loopback address", what, ip)
		}
	}
	port := func(what string, p int) {
		if p < 1 || p > 65535 {
			bad("%s port %d is out of range", what, p)
		}
	}
	loop("TAS", m.IP)
	port("TAS", m.Port)
	if m.ControlPort < 1024 || m.ControlPort > 65535 || slices.Contains(reservedLoopbackTCP, m.ControlPort) {
		bad("control port %d must be 1024–65535 and free on 127.0.0.1", m.ControlPort)
	}
	if s.Metrics.Enabled {
		for _, ep := range s.Metrics.endpoints() {
			if ep.port == m.ControlPort {
				bad("control port %d is also the %s port", m.ControlPort, ep.name)
			}
		}
	}
	sv := m.Services
	if _, err := time.LoadLocation(sv.TimeZone); err != nil {
		bad("the time zone %q is not a time zone name (for example Europe/Berlin or UTC)", sv.TimeZone)
	}
	if sv.MaxDiversions < 1 || sv.MaxDiversions > 10 {
		bad("the forwarding limit must be 1–10")
	}
	switch sv.DNDCode {
	case 480, 486, 603:
	default:
		bad("the Do Not Disturb response must be 480, 486 or 603")
	}
	if sv.DecisionTimeoutMS < 100 || sv.DecisionTimeoutMS > 5000 {
		bad("the decision timeout must be 100–5000 ms")
	}
	for _, n := range sv.ForbiddenTargets {
		if n == "" || len(n) > 20 {
			bad("forbidden forwarding target %q is not a number", n)
		}
	}
	df := m.Defaults
	if df.NoReplyTimer < 5 || df.NoReplyTimer > 180 {
		bad("the default no-reply time must be 5–180 seconds")
	}
	if df.OIR != "restricted" && df.OIR != "not-restricted" {
		bad("the default caller ID setting must be restricted or not-restricted")
	}
	if m.Ut.Enabled {
		u := m.Ut
		if a, err := netip.ParseAddr(utIP(s)); err != nil || a.IsUnspecified() {
			bad("the Ut address %q must be an address of this host", utIP(s))
		}
		port("Ut HTTP", u.Port)
		if u.TLS {
			port("Ut HTTPS", u.TLSPort)
			if u.TLSPort == u.Port {
				bad("Ut HTTP and HTTPS need different ports")
			}
		}
		if utIP(s) == s.PCSCF.IP && (u.Port == s.PCSCF.Port || (u.TLS && u.TLSPort == s.PCSCF.Port)) {
			bad("Ut cannot use the P-CSCF's port %d", s.PCSCF.Port)
		}
		if len(u.Auth) == 0 {
			bad("choose at least one Ut authentication method")
		}
		for _, a := range u.Auth {
			if a != "ims" && a != "digest" && a != "subnet" {
				bad("unknown Ut authentication method %q", a)
			}
		}
		if slices.Contains(u.Auth, "subnet") && len(u.TrustedSubnets) == 0 {
			bad("subnet authentication needs at least one trusted subnet")
		}
		for _, p := range u.TrustedSubnets {
			if _, err := netip.ParsePrefix(p); err != nil {
				bad("trusted subnet %q is not an address/prefix", p)
			}
		}
		if u.RateLimit < 10 || u.RateLimit > 10000 {
			bad("the Ut rate limit must be 10–10000 requests a minute")
		}
	}
	// The focus's addresses and ports, whenever it runs (conferences, or
	// the spoken confirmations of feature codes).
	if c := m.Conference; focusOn(s) {
		loop("conference focus", c.IP)
		port("conference focus", c.Port)
		port("conference events", c.EventsPort)
		if c.EventsPort == c.Port {
			bad("the conference events port must differ from the focus's SIP port %d", c.Port)
		}
		if c.IP == m.IP && (c.Port == m.Port || c.EventsPort == m.Port) {
			bad("the conference focus and the TAS share %s: give them different ports or addresses", c.IP)
		}
		if c.ARIPort < 1024 || c.ARIPort > 65535 || slices.Contains(reservedLoopbackTCP, c.ARIPort) || c.ARIPort == m.ControlPort {
			bad("conference ARI port %d must be 1024–65535 and free on 127.0.0.1", c.ARIPort)
		}
		if s.Metrics.Enabled {
			for _, ep := range s.Metrics.endpoints() {
				if ep.port == c.ARIPort {
					bad("conference ARI port %d is also the %s port", c.ARIPort, ep.name)
				}
			}
		}
		if c.MaxParticipants < 3 || c.MaxParticipants > 32 {
			bad("conference size must be 3–32")
		}
		if c.RTPMin < 1024 || c.RTPMax > 65535 || c.RTPMin >= c.RTPMax {
			bad("conference RTP ports %d–%d are invalid", c.RTPMin, c.RTPMax)
		} else {
			if c.RTPMin <= s.Media.PortMax && s.Media.PortMin <= c.RTPMax {
				bad("conference RTP ports overlap the media ports %d–%d", s.Media.PortMin, s.Media.PortMax)
			}
			if s.PSTN.Enabled && c.RTPMin <= s.PSTN.RTPMax && s.PSTN.RTPMin <= c.RTPMax {
				bad("conference RTP ports overlap the PSTN gateway's %d–%d", s.PSTN.RTPMin, s.PSTN.RTPMax)
			}
			// An RTP and an RTCP port per participant, for a few conferences.
			if c.RTPMax-c.RTPMin+1 < 4*c.MaxParticipants {
				bad("conference RTP ports %d–%d are too few for conferences of %d", c.RTPMin, c.RTPMax, c.MaxParticipants)
			}
		}
		for _, u := range c.FactoryURIs {
			if !strings.HasPrefix(strings.ToLower(u), "sip:") || !strings.Contains(u, "@") {
				bad("factory URI %q must be a sip: URI with a user part", u)
			}
		}
	}
	if m.Voicemail.Enabled {
		m.Voicemail.validate(s, bad)
	}
	if fc := m.FeatureCodes; fc.Enabled {
		codes := fc.Codes()
		for _, err := range engine.CheckFeatureCodes(codes) {
			bad("feature codes: %v", err)
		}
		if !slices.Contains(engine.FeatureAnswers, fc.Answer) {
			bad("the answer after a feature code must be one of %v", engine.FeatureAnswers)
		}
		names := fc.Prompts.Map()
		for _, k := range slices.Sorted(maps.Keys(names)) {
			if !promptRe.MatchString(names[k]) {
				bad("feature codes: the %s recording %q must be Asterisk sound names (letters, digits, _ - /) joined with &", k, names[k])
			}
		}
		if s.PSTN.Enabled {
			for _, f := range engine.Features {
				c := codes[f]
				if c == "" {
					continue
				}
				for _, sc := range s.PSTN.ShortCodes {
					if sc.Enabled && (strings.HasPrefix(sc.Code, c) || strings.HasPrefix(c, sc.Code)) {
						bad("feature code %s clashes with the PSTN gateway's short code %s (%s)", c, sc.Code, sc.Name)
					}
				}
			}
		}
	}
	return errs
}

// tasEndpoint is the TAS's SIP listener, when it runs.
func tasEndpoint(s Site) string {
	if !s.MMTel.Enabled {
		return ""
	}
	return fmt.Sprintf("%s:%d", s.MMTel.IP, s.MMTel.Port)
}

// confEndpoint is the conference focus's SIP listener, when it runs.
func confEndpoint(s Site) string {
	if !focusOn(s) {
		return ""
	}
	return fmt.Sprintf("%s:%d", s.MMTel.Conference.IP, s.MMTel.Conference.Port)
}

// tasIP is the address tas.<domain> resolves to: the built-in TAS, else
// an external application server ("" when there is none).
func tasIP(s Site) string {
	if s.MMTel.Enabled {
		return s.MMTel.IP
	}
	return s.SCSCF.ASIP
}

// tasPort is the TAS's SIP port (the SRV record).
func tasPort(s Site) int {
	if s.MMTel.Enabled {
		return s.MMTel.Port
	}
	return s.SCSCF.ASPort
}

// mnc3 is the MNC padded to three digits (TS 23.003).
func mnc3(s Site) string {
	if len(s.MNC) == 2 {
		return "0" + s.MNC
	}
	return s.MNC
}

// utPubZone is the zone the 3GPP XCAP root name lives in
// (xcap.ims.mncXXX.mccYYY.pub.3gppnetwork.org, TS 23.003 §13.9), served
// while Ut is on.
func utPubZone(s Site) string {
	if !s.MMTel.Enabled || !s.MMTel.Ut.Enabled || s.MCC == "" || s.MNC == "" {
		return ""
	}
	return fmt.Sprintf("ims.mnc%s.mcc%s.pub.3gppnetwork.org", mnc3(s), s.MCC)
}

// XCAPNames are the host names phones may use as the XCAP root.
func XCAPNames(s Site) []string {
	var out []string
	if z := utPubZone(s); z != "" {
		out = append(out, "xcap."+z)
	}
	if s.MMTel.Enabled && s.MMTel.Ut.Enabled {
		out = append(out, "xcap."+s.Domain)
		// The additional home domains' SIMs derive their XCAP root from
		// their own PLMN (TS 23.003 13.9).
		for _, h := range s.ExtraHomeDomains() {
			if h.PubZone != "" {
				out = append(out, "xcap."+h.PubZone)
			}
			if h.Domain != "" {
				out = append(out, "xcap."+h.Domain)
			}
		}
	}
	return out
}

// mmtelHostNames are the DNS names MMTel adds.
func mmtelHostNames(s Site) []hostName {
	if !s.MMTel.Enabled {
		return nil
	}
	var n []hostName
	for _, x := range XCAPNames(s) {
		n = append(n, hostName{x, utIP(s)})
	}
	if s.MMTel.Conference.Enabled {
		// The conference URIs (sip:conf-…@conf.<domain>): out-of-dialog
		// requests to them reach the TAS, which knows the focus.
		n = append(n, hostName{"conf." + s.Domain, s.MMTel.IP})
	}
	return n
}

// FactoryURIs are the conference factory URIs the TAS recognises.
func FactoryURIs(s Site) []string {
	out := []string{"sip:mmtel@conf-factory." + s.Domain}
	if s.MCC != "" && s.MNC != "" {
		def := fmt.Sprintf("sip:mmtel@conf-factory.ims.mnc%s.mcc%s.3gppnetwork.org", mnc3(s), s.MCC)
		if def != out[0] {
			out = append(out, def)
		}
	}
	// A phone of an additional home domain uses its own domain's factory.
	for _, h := range s.ExtraHomeDomains() {
		if u := "sip:mmtel@conf-factory." + h.Domain; h.Domain != "" && !slices.Contains(out, u) {
			out = append(out, u)
		}
	}
	for _, u := range s.MMTel.Conference.FactoryURIs {
		if !slices.Contains(out, u) {
			out = append(out, u)
		}
	}
	return out
}

// mmtelSlots are MMTel's service-address slots.
func mmtelSlots(s Site) []BindingSlot {
	m := s.MMTel
	if !m.Enabled {
		return nil
	}
	out := []BindingSlot{{ID: "tas", Component: "TAS (MMTel)", Purpose: "SIP from the S-CSCF (ISC, tas." + s.Domain + ")", Face: FaceInternal,
		Address: m.IP, Port: m.Port, Ports: strconv.Itoa(m.Port), Proto: "udp+tcp", Active: true}}
	if m.Ut.Enabled {
		ports := strconv.Itoa(m.Ut.Port)
		if m.Ut.TLS {
			ports += "," + strconv.Itoa(m.Ut.TLSPort)
		}
		out = append(out, BindingSlot{ID: "ut", Component: "Ut (XCAP)", Purpose: "Supplementary-service settings from phones", Face: FaceUE,
			Address: utIP(s), Inherited: m.Ut.IP == "", Inherit: "pcscf", Port: m.Ut.Port, Ports: ports, Proto: "tcp", Editable: true, PortEditable: true, Active: true,
			Note: "Phones reach this over their IMS, internet or xcap APN; the packet core must route that APN's UE pool here. " +
				"Names: " + strings.Join(XCAPNames(s), ", ") + "."})
	}
	if focusOn(s) {
		out = append(out, BindingSlot{ID: "conf", Component: "Conference focus (Asterisk)", Purpose: "SIP from the TAS", Face: FaceInternal,
			Address: m.Conference.IP, Port: m.Conference.Port, Ports: strconv.Itoa(m.Conference.Port), Proto: "udp+tcp", Active: true},
			BindingSlot{ID: "conf.media", Component: "Conference focus (Asterisk)", Purpose: "Media towards rtpengine", Face: FaceInternal,
				Address: s.Media.IP, Inherited: true, Inherit: "media", Ports: portRange(m.Conference.RTPMin, m.Conference.RTPMax), Proto: "udp", Active: true})
	}
	if m.Conference.Enabled {
		out = append(out, BindingSlot{ID: "conf.events", Component: "Conference events (easyims-mmtel)", Purpose: "Conference subscriptions and REFERs from the TAS", Face: FaceInternal,
			Address: m.Conference.IP, Port: m.Conference.EventsPort, Ports: strconv.Itoa(m.Conference.EventsPort), Proto: "udp", Active: true},
			BindingSlot{ID: "conf.ari", Component: "Conference focus (Asterisk)", Purpose: "ARI for easyims-mmtel (loopback)", Face: FaceInternal,
				Address: "127.0.0.1", Port: m.Conference.ARIPort, Ports: strconv.Itoa(m.Conference.ARIPort), Proto: "tcp", Active: true})
	}
	return append(out, voicemailSlots(s)...)
}

// applyMMTelBinding handles the "ut" slot in ApplyBindings.
func applyMMTelBinding(s *Site, ch BindingChange) error {
	if ch.Public != nil {
		return fmt.Errorf("%s: %w (Ut has no NAT address)", ch.ID, ErrBindingNotEditable)
	}
	if ch.Address != nil {
		a := strings.TrimSpace(*ch.Address)
		if a == s.PCSCF.IP {
			a = "" // follows the P-CSCF
		}
		s.MMTel.Ut.IP = a
	}
	if ch.Port != nil {
		s.MMTel.Ut.Port = *ch.Port
	}
	return nil
}

// mmtelFirewall are the openings MMTel needs.
func mmtelFirewall(s Site) []network.Binding {
	m := s.MMTel
	if !m.Enabled {
		return nil
	}
	out := []network.Binding{{Address: m.IP, UsedBy: "The TAS", Proto: "tcp+udp", Ports: strconv.Itoa(m.Port), From: network.FromLocal}}
	if m.Ut.Enabled {
		ports := strconv.Itoa(m.Ut.Port)
		if m.Ut.TLS {
			ports += "," + strconv.Itoa(m.Ut.TLSPort)
		}
		out = append(out, network.Binding{Address: utIP(s), UsedBy: "Ut (XCAP) for phones", Proto: "tcp", Ports: ports, From: network.FromUE})
	}
	if focusOn(s) {
		out = append(out,
			network.Binding{Address: m.Conference.IP, UsedBy: "The conference focus", Proto: "tcp+udp", Ports: strconv.Itoa(m.Conference.Port), From: network.FromLocal},
			network.Binding{Address: s.Media.IP, UsedBy: "The conference focus (media)", Proto: "udp", Ports: portRange(m.Conference.RTPMin, m.Conference.RTPMax), From: network.FromLocal})
	}
	if m.Conference.Enabled {
		out = append(out,
			network.Binding{Address: m.Conference.IP, UsedBy: "Conference events (easyims-mmtel)", Proto: "udp", Ports: strconv.Itoa(m.Conference.EventsPort), From: network.FromLocal})
	}
	return append(out, voicemailFirewall(s)...)
}

// mmtelDaemonConfig is easyims-mmtel's configuration for the site.
func mmtelDaemonConfig(s Site) daemon.Config {
	m := s.MMTel
	var c daemon.Config
	c.Domain = s.Domain
	c.Database.Address = "127.0.0.1:3306"
	c.Database.Password = "«secret:" + MMTelDBSecret() + "»"
	c.Control = fmt.Sprintf("127.0.0.1:%d", m.ControlPort)
	c.Ut.Enabled = m.Ut.Enabled
	if m.Ut.Enabled {
		c.Ut.Listen = []string{netJoin(utIP(s), m.Ut.Port)}
		if m.Ut.TLS {
			c.Ut.TLSListen = []string{netJoin(utIP(s), m.Ut.TLSPort)}
			c.Ut.Cert = "/var/lib/easyims-mmtel/ut-cert.pem"
			c.Ut.Key = "/var/lib/easyims-mmtel/ut-key.pem"
			c.Ut.Names = XCAPNames(s)
		}
	}
	c.Ut.Root = "/"
	c.Ut.Auth = append([]string{}, m.Ut.Auth...)
	c.Ut.Realm = s.Domain
	c.Ut.TrustedSubnets = append([]string{}, m.Ut.TrustedSubnets...)
	c.Ut.Lenient = m.Ut.Lenient
	c.Ut.AutoCreate = m.Ut.AutoCreate
	c.Ut.HSS = "http://127.0.0.1:8080"
	c.Ut.HSSKey = "«secret:" + mmtelHSSKeySecret() + "»"
	c.Ut.RateLimit = m.Ut.RateLimit
	c.Ut.StoreUnsupported = m.Ut.StoreUnsupported
	sv := m.Services
	e := &c.Engine
	e.CountryCode = s.PSTN.Numbering.CountryCode
	e.IntlPrefix = s.PSTN.Numbering.IntlPrefix
	e.TrunkPrefix = s.PSTN.Numbering.TrunkPrefix
	e.MaxDiversions = sv.MaxDiversions
	e.UnregisteredIsUnreachable = sv.UnregisteredIsUnreachable
	e.DefaultNoReplyTimer = m.Defaults.NoReplyTimer
	e.Notify181 = sv.Notify181
	e.DiversionHeader = sv.DiversionHeader
	e.Conference = m.Conference.Enabled
	if m.Conference.Enabled {
		e.FactoryURIs = FactoryURIs(s)
		e.FocusHost = "conf." + s.Domain
		cf := m.Conference
		c.Conference = daemon.Conference{Enabled: true,
			ARI: fmt.Sprintf("http://127.0.0.1:%d", cf.ARIPort), ARIUser: conferenceARIUser,
			ARIPassword: "«secret:" + mmtelARISecret() + "»", App: conferenceApp,
			Events: netJoin(cf.IP, cf.EventsPort), Endpoint: conferenceEndpoint,
			MaxParticipants: cf.MaxParticipants, KeepWithoutCreator: cf.KeepWithoutCreator, JoinTones: cf.JoinTones}
	}
	e.DNDCode = sv.DNDCode
	e.NumbersOnly = sv.NumbersOnly
	// UTC is the default: left out of the file, which keeps it as it was.
	if !strings.EqualFold(sv.TimeZone, "UTC") {
		e.TimeZone = sv.TimeZone
	}
	e.UnknownBarringMatch = sv.UnknownBarringMatch
	e.Forbidden = append(append([]string{}, s.PSTN.Emergency.Numbers...), sv.ForbiddenTargets...)
	e.Emergency = append([]string{}, s.PSTN.Emergency.Numbers...)
	if m.FeatureCodes.Enabled {
		e.FeatureCodes = m.FeatureCodes.Codes()
		e.FeatureAnswer = m.FeatureCodes.Answer
		if announceOn(s) {
			c.Announce = daemon.Announce{Enabled: true, ReadBack: m.FeatureCodes.ReadBack, Prompts: m.FeatureCodes.Prompts.Map()}
		}
	}
	for svc, on := range map[string]bool{"cdiv": sv.CDIV, "icb": sv.ICB, "ocb": sv.OCB, "oir": sv.OIR, "oip": sv.OIP, "tir": sv.TIR} {
		if !on {
			e.Disable = append(e.Disable, svc)
		}
	}
	slices.Sort(e.Disable)
	c.Provision.Services = append([]string{}, simservs.ServiceNames...)
	c.Provision.CW = m.Defaults.CW
	c.Provision.OIP = m.Defaults.OIP
	c.Provision.TIP = m.Defaults.TIP
	c.Provision.OIRRestricted = m.Defaults.OIR == "restricted"
	c.Provision.NoReplyTimer = m.Defaults.NoReplyTimer
	c.Voicemail = voicemailDaemon(s)
	c.Log.Level = "info"
	return c
}

func netJoin(ip string, port int) string {
	if a, err := netip.ParseAddr(ip); err == nil && a.Is6() {
		return fmt.Sprintf("[%s]:%d", ip, port)
	}
	return fmt.Sprintf("%s:%d", ip, port)
}

// MMTelProvision is what a new subscriber's document holds.
func MMTelProvision(s Site) simservs.Provision {
	s.Normalize()
	return mmtelDaemonConfig(s).ProvisionOf()
}

// MMTelSettings are the site's rules for the GUI's service editor: the
// same template and target rules easyims-mmtel applies to phones.
func MMTelSettings(s Site) mmadmin.Settings {
	s.Normalize()
	c := mmtelDaemonConfig(s)
	return mmadmin.Settings{Domain: s.Domain, UserDomain: s.HomeDomainOf, Provision: c.ProvisionOf(), Forbidden: c.Engine.Forbidden, NumbersOnly: c.Engine.NumbersOnly, StoreUnsupported: c.Ut.StoreUnsupported}
}

// MMTelEngineConfig is the decision engine's configuration for the site:
// exactly what easyims-mmtel is given (the same rendering), so a dry run
// agrees with a real call.
func MMTelEngineConfig(s Site) engine.Config {
	s.Normalize()
	return mmtelDaemonConfig(s).EngineConfig()
}

const mmtelUnit = `# Generated by EasyIMS (MMTel). easyims-mmtel: Ut (XCAP) for phones and the
# per-call decisions of kamailio-tas.
[Unit]
Description=EasyIMS MMTel service engine and Ut server
Documentation=https://github.com/Easy5GCore/EasyIMS
After=network-online.target mariadb.service pyhss-api.service
Wants=network-online.target
Requires=mariadb.service

[Service]
Type=simple
DynamicUser=yes
StateDirectory=easyims-mmtel
LoadCredential=mmtel.yaml:/etc/easyims-mmtel/mmtel.yaml
ExecStartPre=/usr/bin/easyims-mmtel -check -config ${CREDENTIALS_DIRECTORY}/mmtel.yaml
ExecStart=/usr/bin/easyims-mmtel -config ${CREDENTIALS_DIRECTORY}/mmtel.yaml
Restart=on-failure
RestartSec=3
AmbientCapabilities=CAP_NET_BIND_SERVICE
CapabilityBoundingSet=CAP_NET_BIND_SERVICE
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
PrivateDevices=yes
ProtectKernelTunables=yes
ProtectKernelModules=yes
ProtectControlGroups=yes
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX
RestrictNamespaces=yes
LockPersonality=yes
MemoryDenyWriteExecute=yes
SystemCallArchitectures=native
LimitNOFILE=65536

[Install]
WantedBy=multi-user.target
`

// mmtelFiles renders MMTel's files while it is on.
func mmtelFiles(s Site) ([]File, error) {
	if !s.MMTel.Enabled {
		return nil, nil
	}
	cfg := mmtelDaemonConfig(s)
	y, err := yaml.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	out := []File{
		{Path: mmtelConfig, Component: MMTelComponent, Mode: 0o600, Owner: "root", Group: "root",
			Content: "# Generated by EasyIMS (MMTel). Edit in Configuration → MMTel services, or here in Advanced mode.\n" + string(y)},
		{Path: "/etc/systemd/system/" + MMTelUnit, Component: MMTelComponent, Content: mmtelUnit, Mode: 0o644, Owner: "root", Group: "root", Unit: true},
	}
	tas, err := renderMappings(tasLayout(), s)
	if err != nil {
		return nil, err
	}
	return append(out, tas...), nil
}

// tasLayout maps the kamailio-tas templates.
func tasLayout() []mapping {
	dir := "/etc/kamailio_tas"
	return []mapping{
		{"kamailio_tas/kamailio_tas.cfg", dir + "/kamailio_tas.cfg", TASComponent, 0o640, "root", "kamailio"},
		{"kamailio_tas/tas.cfg.tmpl", dir + "/tas.cfg", TASComponent, 0o640, "root", "kamailio"},
		{"systemd/kamailio-tas.service", "/etc/systemd/system/kamailio-tas.service", TASComponent, 0o644, "root", "root"},
	}
}

// MMTelEnv is what a check of a subscriber's forwarding needs to know of the
// site: whether the TAS and its forwarding service are on, what the TAS
// tells the caller, and where phones reach Ut.
type MMTelEnv struct {
	Domain string
	// Extra are the additional home domains (HomeDomainOf).
	Extra []HomeDomain
	// Enabled is the MMTel application server; CDIV the communication
	// diversion service network-wide.
	Enabled, CDIV bool
	// Notify181 and DiversionHeader are what the TAS adds to a forwarded call.
	Notify181, DiversionHeader bool
	// UtBase is the base URL of the Ut (XCAP) server ("http://ip:port"),
	// blank when Ut is off.
	UtBase string
}

// HomeDomainOf is the home domain of the subscriber with imsi.
func (e MMTelEnv) HomeDomainOf(imsi string) string { return homeDomainOf(e.Domain, e.Extra, imsi) }

// MMTelEnvOf reads the MMTel environment from a site.
func MMTelEnvOf(s Site) MMTelEnv {
	s.Normalize()
	m := s.MMTel
	e := MMTelEnv{Domain: s.Domain, Extra: s.ExtraHomeDomains(), Enabled: m.Enabled, CDIV: m.Services.CDIV, Notify181: m.Services.Notify181, DiversionHeader: m.Services.DiversionHeader}
	if m.Enabled && m.Ut.Enabled {
		e.UtBase = "http://" + netJoin(utIP(s), m.Ut.Port)
	}
	return e
}
