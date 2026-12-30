// Package daemon is easyims-mmtel: the Ut server phones use to read and
// change their supplementary services over XCAP (TS 24.623), the
// decision endpoint kamailio-tas calls for every initial request on ISC,
// and the registration table the TAS feeds from third-party REGISTERs.
// Its configuration is rendered by the IMS deployment into
// /etc/easyims-mmtel/mmtel.yaml.
package daemon

import (
	"errors"
	"fmt"
	"maps"
	"net"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/goccy/go-yaml"

	"github.com/paulmataruso/easyims/internal/mmtel/engine"
	"github.com/paulmataruso/easyims/internal/mmtel/simservs"
)

// DefaultPath is where the deployment writes the configuration.
const DefaultPath = "/etc/easyims-mmtel/mmtel.yaml"

// pilotRe is a voicemail number: digits, optionally after * or #.
var pilotRe = regexp.MustCompile(`^[*#]?[0-9]{2,15}$`)

// contextRe is an Asterisk context name.
var contextRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,40}$`)

// soundsRe is Asterisk sound names joined with & (Playback's argument).
var soundsRe = regexp.MustCompile(`^[A-Za-z0-9_-]+(/[A-Za-z0-9_-]+)*(&[A-Za-z0-9_-]+(/[A-Za-z0-9_-]+)*)*$`)

// Config is the daemon's configuration file.
type Config struct {
	Domain string `yaml:"domain"`
	// Database is the local MariaDB ("mmtel" database).
	Database struct {
		Address  string `yaml:"address"`
		Password string `yaml:"password"`
	} `yaml:"database"`
	// Control is the loopback listener for kamailio-tas (/v1/decide,
	// /v1/register), Prometheus (/metrics) and health (/healthz).
	Control string `yaml:"control"`
	Ut      Ut     `yaml:"ut"`
	Engine  Engine `yaml:"engine"`
	// Conference is the conference focus easyims-mmtel runs over ARI.
	Conference Conference `yaml:"conference"`
	// Announce is the spoken confirmation of dialled change codes.
	Announce Announce `yaml:"announce"`
	// Voicemail is the voicemail side (ADR-0033).
	Voicemail Voicemail `yaml:"voicemail"`
	// Provision is what a new subscriber document carries.
	Provision Provision `yaml:"provision"`
	Log       struct {
		Level string `yaml:"level"`
	} `yaml:"log"`
}

// Ut is the XCAP server phones reach.
type Ut struct {
	Enabled bool `yaml:"enabled"`
	// Listen are host:port pairs for plain HTTP.
	Listen []string `yaml:"listen"`
	// TLSListen are host:port pairs for HTTPS with Cert and Key.
	TLSListen []string `yaml:"tls_listen"`
	Cert      string   `yaml:"cert"`
	Key       string   `yaml:"key"`
	// Names go into the certificate generated when Cert does not exist
	// yet (a self-signed one; replace the files to use a real one).
	Names []string `yaml:"names"`
	// Root is the XCAP root path ("/" by default; TS 23.003 §13.9 puts
	// it at the host root).
	Root string `yaml:"root"`
	// Auth lists the accepted authentication methods in order: "ims"
	// (the source address is a registered contact of the XUI), "digest"
	// (HTTP Digest with a Ut password), "subnet" (any request from
	// TrustedSubnets: lab only).
	Auth           []string `yaml:"auth"`
	Realm          string   `yaml:"realm"`
	TrustedSubnets []string `yaml:"trusted_subnets"`
	// Lenient accepts node selectors that leave out namespace prefixes.
	Lenient bool `yaml:"lenient"`
	// AutoCreate builds the provisioned document the first time a known
	// subscriber's phone asks for it.
	AutoCreate bool `yaml:"auto_create"`
	// HSS is pyHSS's REST API, used to find a subscriber for an XUI
	// that has no document yet.
	HSS string `yaml:"hss"`
	// HSSKey is pyHSS's provisioning key, when it has one. The key name
	// marks it a secret for EasyIMS's config history.
	HSSKey string `yaml:"hss_provisioning_key"`
	// RateLimit is requests per minute per source address (0: 120).
	RateLimit int `yaml:"rate_limit"`
	// StoreUnsupported keeps rules with conditions the engine cannot
	// evaluate (sphere, presence-status, external lists) instead of
	// refusing them with 409 constraint-failure.
	StoreUnsupported bool `yaml:"store_unsupported,omitempty"`
}

// Engine mirrors engine.Config in the file.
type Engine struct {
	CountryCode               string   `yaml:"country_code"`
	IntlPrefix                string   `yaml:"intl_prefix"`
	TrunkPrefix               string   `yaml:"trunk_prefix"`
	MaxDiversions             int      `yaml:"max_diversions"`
	UnregisteredIsUnreachable bool     `yaml:"unregistered_is_unreachable"`
	DefaultNoReplyTimer       int      `yaml:"default_no_reply_timer"`
	Notify181                 bool     `yaml:"notify_181"`
	DiversionHeader           bool     `yaml:"diversion_header"`
	Conference                bool     `yaml:"conference"`
	FactoryURIs               []string `yaml:"factory_uris"`
	FocusHost                 string   `yaml:"focus_host"`
	DNDCode                   int      `yaml:"dnd_code"`
	Disable                   []string `yaml:"disable"`
	// NumbersOnly limits forwarding targets to telephone numbers.
	NumbersOnly bool `yaml:"numbers_only"`
	// Forbidden are numbers calls may not be forwarded to.
	Forbidden []string `yaml:"forbidden"`
	// Emergency numbers pass the TAS untouched.
	Emergency []string `yaml:"emergency"`
	// FeatureCodes are the codes phones dial to change their services
	// (feature name → code, engine.Features); absent or empty: off.
	FeatureCodes map[string]string `yaml:"feature_codes,omitempty"`
	// FeatureAnswer ends the call of a change code (603 by default).
	FeatureAnswer int `yaml:"feature_answer,omitempty"`
	// TimeZone is the site's time zone (an IANA name) for validity
	// conditions whose times carry no zone; empty is UTC.
	TimeZone string `yaml:"time_zone,omitempty"`
	// UnknownBarringMatch makes a barring rule with a condition the engine
	// cannot evaluate count as matching; off, such a rule is skipped.
	UnknownBarringMatch bool `yaml:"unknown_barring_match,omitempty"`
}

// Announce: a change code's call is answered by the conference focus,
// which plays what the change (or the refusal) says and hangs up. The
// decision carries the recordings; the TAS sends the call to the focus.
type Announce struct {
	Enabled bool `yaml:"enabled"`
	// ReadBack says the forwarding number after Prompts["number"].
	ReadBack bool `yaml:"read_back"`
	// Prompts are Asterisk sound names (joined with &) by message: the
	// change code features (engine.Features) and engine.Prompt* names.
	Prompts map[string]string `yaml:"prompts,omitempty"`
}

// Conference is the ad-hoc conference focus (TS 24.147, TS 24.605): a
// second Asterisk the TAS sends conference calls to. easyims-mmtel runs
// every conference over ARI (one mixing bridge each), dials the people a
// phone REFERs to it, and answers the conference event package itself.
type Conference struct {
	Enabled bool `yaml:"enabled"`
	// ARI is the focus's HTTP base URL (loopback); ARIUser and ARIPassword
	// its ARI account.
	ARI         string `yaml:"ari"`
	ARIUser     string `yaml:"ari_user"`
	ARIPassword string `yaml:"ari_password"`
	// App is the Stasis application the focus's dialplan hands calls to.
	App string `yaml:"app"`
	// Events is the UDP address (host:port) where SUBSCRIBEs for the
	// conference event package and out-of-dialog REFERs arrive from the TAS.
	Events string `yaml:"events"`
	// Endpoint is the focus's PJSIP endpoint for calls to participants.
	Endpoint string `yaml:"endpoint"`
	// MaxParticipants caps each conference (its creator included).
	MaxParticipants int `yaml:"max_participants"`
	// KeepWithoutCreator keeps a conference going after its creator hangs
	// up, while two others remain.
	KeepWithoutCreator bool `yaml:"keep_without_creator"`
	// JoinTones plays a tone to everyone when someone joins or leaves.
	JoinTones bool `yaml:"join_tones"`
}

// Voicemail (ADR-0033): mailboxes live in the mmtel database; the voicemail
// Asterisk looks them up over the control port (res_config_curl), its
// dialplan and app_voicemail report counts and check PINs through
// "easyims-mmtel -vm-hook", and easyims-mmtel sends the message-waiting
// indications.
type Voicemail struct {
	Enabled bool `yaml:"enabled"`
	// Host is the voicemail domain (vm.<domain>) the TAS sends deposits to.
	Host string `yaml:"host"`
	// Pilot is the number subscribers dial for their mailbox.
	Pilot string `yaml:"pilot"`
	// OwnNumber: calling your own number reaches your mailbox.
	OwnNumber bool `yaml:"own_number"`
	// Context is app_voicemail's mailbox context.
	Context string `yaml:"context"`
	// HookToken authorises the hooks (the voicemail instance's copy is in
	// its easyims-hook.conf).
	HookToken string `yaml:"hook_token"`
	// PINMin and PINMax bound a PIN's length; LockAfter wrong PINs in a
	// row lock the mailbox's PIN entry for LockMinutes.
	PINMin      int `yaml:"pin_min"`
	PINMax      int `yaml:"pin_max"`
	LockAfter   int `yaml:"lock_after"`
	LockMinutes int `yaml:"lock_minutes"`
	MWI         MWI `yaml:"mwi"`
}

// MWI is how phones learn that messages are waiting.
type MWI struct {
	// SIP: NOTIFY message-summary subscriptions the TAS hands to Listen
	// (UDP host:port on loopback).
	SIP    bool   `yaml:"sip"`
	Listen string `yaml:"listen"`
	// Account is the Message-Account URI in each NOTIFY.
	Account string `yaml:"account"`
	// SMS: the special SMS message indication through the SMSC's SMPP
	// server (SMPP host:port) as SMPPSystemID, whose account easyims-mmtel
	// sets through the SMSC's API (SMSCAPI port) when it is refused.
	SMS                 bool   `yaml:"sms"`
	SMSOnlyUnsubscribed bool   `yaml:"sms_only_unsubscribed"`
	SMPP                string `yaml:"smpp"`
	SMPPSystemID        string `yaml:"smpp_system_id"`
	SMPPPassword        string `yaml:"smpp_password"`
	SMSCAPIPort         int    `yaml:"smsc_api_port"`
}

// Provision mirrors simservs.Provision.
type Provision struct {
	Services      []string `yaml:"services"`
	CW            bool     `yaml:"cw"`
	OIP           bool     `yaml:"oip"`
	TIP           bool     `yaml:"tip"`
	OIRRestricted bool     `yaml:"oir_restricted"`
	NoReplyTimer  int      `yaml:"no_reply_timer"`
}

// Load reads and checks a configuration file.
func Load(path string) (Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	c, err := Parse(b)
	if err != nil {
		return c, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

// Parse reads and checks a configuration (unknown keys are errors).
func Parse(b []byte) (Config, error) {
	var c Config
	if err := yaml.UnmarshalWithOptions(b, &c, yaml.Strict()); err != nil {
		return c, err
	}
	c.defaults()
	return c, c.Validate()
}

func (c *Config) defaults() {
	if c.Database.Address == "" {
		c.Database.Address = "127.0.0.1:3306"
	}
	if c.Control == "" {
		c.Control = "127.0.0.1:8095"
	}
	if c.Ut.Root == "" {
		c.Ut.Root = "/"
	}
	if c.Ut.Realm == "" {
		c.Ut.Realm = c.Domain
	}
	if len(c.Ut.Auth) == 0 {
		c.Ut.Auth = []string{"ims", "digest"}
	}
	if c.Ut.RateLimit == 0 {
		c.Ut.RateLimit = 120
	}
	if c.Engine.MaxDiversions == 0 {
		c.Engine.MaxDiversions = 5
	}
	if c.Engine.DefaultNoReplyTimer == 0 {
		c.Engine.DefaultNoReplyTimer = 20
	}
	if c.Engine.FeatureAnswer == 0 {
		c.Engine.FeatureAnswer = 603
	}
	if c.Provision.NoReplyTimer == 0 {
		c.Provision.NoReplyTimer = 20
	}
	if c.Conference.App == "" {
		c.Conference.App = "easyims-conf"
	}
	if c.Conference.Endpoint == "" {
		c.Conference.Endpoint = "tas"
	}
	if c.Conference.MaxParticipants == 0 {
		c.Conference.MaxParticipants = 6
	}
	v := &c.Voicemail
	if v.Context == "" {
		v.Context = "easyims"
	}
	if v.PINMin == 0 {
		v.PINMin = 4
	}
	if v.PINMax == 0 {
		v.PINMax = 10
	}
	if v.LockAfter == 0 {
		v.LockAfter = 5
	}
	if v.LockMinutes == 0 {
		v.LockMinutes = 15
	}
}

// Validate reports every problem.
func (c Config) Validate() error {
	var errs []error
	bad := func(f string, a ...any) { errs = append(errs, fmt.Errorf(f, a...)) }
	if c.Domain == "" {
		bad("domain is required")
	}
	if c.Database.Password == "" {
		bad("database.password is required")
	}
	if ap, err := netip.ParseAddrPort(c.Control); err != nil || !ap.Addr().IsLoopback() {
		bad("control must be a loopback address:port, got %q", c.Control)
	}
	if c.Ut.Enabled {
		if len(c.Ut.Listen)+len(c.Ut.TLSListen) == 0 {
			bad("ut: no listen address")
		}
		for _, l := range append(append([]string{}, c.Ut.Listen...), c.Ut.TLSListen...) {
			host, _, err := net.SplitHostPort(l)
			if err != nil {
				bad("ut: listen %q is not host:port", l)
				continue
			}
			if a, err := netip.ParseAddr(host); err != nil || a.IsUnspecified() {
				bad("ut: listen %q must be an explicit address", l)
			}
		}
		if len(c.Ut.TLSListen) > 0 && (c.Ut.Cert == "" || c.Ut.Key == "") {
			bad("ut: HTTPS needs cert and key")
		}
		if !strings.HasPrefix(c.Ut.Root, "/") {
			bad("ut: root must start with /")
		}
		for _, a := range c.Ut.Auth {
			switch a {
			case "ims", "digest", "subnet":
			default:
				bad("ut: unknown auth method %q", a)
			}
		}
		for _, s := range c.Ut.TrustedSubnets {
			if _, err := netip.ParsePrefix(s); err != nil {
				bad("ut: trusted subnet %q is not a CIDR", s)
			}
		}
	}
	if _, err := simservs.LoadLocation(c.Engine.TimeZone); err != nil {
		bad("engine: time_zone %q is not a time zone name (for example Europe/Berlin or UTC)", c.Engine.TimeZone)
	}
	if c.Engine.MaxDiversions < 1 || c.Engine.MaxDiversions > 10 {
		bad("engine: max_diversions must be 1–10")
	}
	if c.Engine.Conference && c.Engine.FocusHost == "" {
		bad("engine: the conference needs focus_host")
	}
	if cf := c.Conference; cf.Enabled {
		if !c.Engine.Conference {
			bad("conference: on, but the engine does not route conference factory requests (engine.conference)")
		}
		if u, err := url.Parse(cf.ARI); err != nil || u.Scheme != "http" || u.Host == "" {
			bad("conference: ari must be an http:// URL, got %q", cf.ARI)
		} else if a, err := netip.ParseAddr(u.Hostname()); err != nil || !a.IsLoopback() {
			bad("conference: ari must be on a loopback address, got %q", cf.ARI)
		}
		if cf.ARIUser == "" || cf.ARIPassword == "" {
			bad("conference: ari_user and ari_password are required")
		}
		if ap, err := netip.ParseAddrPort(cf.Events); err != nil || !ap.Addr().IsLoopback() || ap.Port() == 0 {
			bad("conference: events must be a loopback address:port, got %q", cf.Events)
		}
		if strings.ContainsAny(cf.App, ",/ ") || strings.ContainsAny(cf.Endpoint, ",/ ") {
			bad("conference: app and endpoint are names, without commas, slashes or spaces")
		}
		if cf.MaxParticipants < 3 || cf.MaxParticipants > 32 {
			bad("conference: max_participants must be 3–32")
		}
	}
	if v := c.Voicemail; v.Enabled {
		if v.Host == "" || strings.ContainsAny(v.Host, ":;@/ ") {
			bad("voicemail: host must be a domain name, got %q", v.Host)
		}
		if !pilotRe.MatchString(v.Pilot) {
			bad("voicemail: pilot must be 2–15 digits, optionally starting with * or #, got %q", v.Pilot)
		}
		if len(v.HookToken) < 16 {
			bad("voicemail: hook_token must be at least 16 characters")
		}
		if !contextRe.MatchString(v.Context) {
			bad("voicemail: context %q must be letters, digits, _ or -", v.Context)
		}
		if v.PINMin < 4 || v.PINMax > 16 || v.PINMin > v.PINMax {
			bad("voicemail: PIN length must be within 4–16 digits (pin_min ≤ pin_max)")
		}
		if v.LockAfter < 1 || v.LockAfter > 100 || v.LockMinutes < 1 || v.LockMinutes > 1440 {
			bad("voicemail: lock_after must be 1–100 and lock_minutes 1–1440")
		}
		if v.MWI.SIP {
			if ap, err := netip.ParseAddrPort(v.MWI.Listen); err != nil || !ap.Addr().IsLoopback() || ap.Port() == 0 {
				bad("voicemail: mwi.listen must be a loopback address:port, got %q", v.MWI.Listen)
			}
		}
		if v.MWI.SMS {
			if ap, err := netip.ParseAddrPort(v.MWI.SMPP); err != nil || !ap.Addr().IsLoopback() || ap.Port() == 0 {
				bad("voicemail: mwi.smpp must be a loopback address:port, got %q", v.MWI.SMPP)
			}
			if v.MWI.SMPPSystemID == "" || v.MWI.SMPPPassword == "" {
				bad("voicemail: the SMS indication needs smpp_system_id and smpp_password")
			}
			if v.MWI.SMSCAPIPort < 1 || v.MWI.SMSCAPIPort > 65535 {
				bad("voicemail: smsc_api_port is out of range")
			}
		}
	}
	for _, e := range engine.CheckFeatureCodes(c.Engine.FeatureCodes) {
		bad("engine: feature_codes: %v", e)
	}
	if !slices.Contains(engine.FeatureAnswers, c.Engine.FeatureAnswer) {
		bad("engine: feature_answer must be one of %v", engine.FeatureAnswers)
	}
	// The prompts travel in a SIP header to the focus's Playback: sound
	// names only.
	for _, k := range slices.Sorted(maps.Keys(c.Announce.Prompts)) {
		if p := c.Announce.Prompts[k]; p != "" && !soundsRe.MatchString(p) {
			bad("announce: prompts: %s: %q must be Asterisk sound names (letters, digits, _ - /) joined with &", k, p)
		}
	}
	for _, d := range c.Engine.Disable {
		switch d {
		case "cdiv", "icb", "ocb", "oir", "oip", "tir":
		default:
			bad("engine: unknown service %q in disable", d)
		}
	}
	for _, s := range c.Provision.Services {
		if !contains(simservs.ServiceNames, s) {
			bad("provision: unknown service %q", s)
		}
	}
	return errors.Join(errs...)
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// EngineConfig is the engine's view.
func (c Config) EngineConfig() engine.Config {
	e := c.Engine
	loc, _ := simservs.LoadLocation(e.TimeZone)
	return engine.Config{
		Location: loc, UnknownBarringMatches: e.UnknownBarringMatch,
		Domain: c.Domain, CountryCode: e.CountryCode, IntlPrefix: e.IntlPrefix, TrunkPrefix: e.TrunkPrefix,
		MaxDiversions: e.MaxDiversions, UnregisteredIsUnreachable: e.UnregisteredIsUnreachable,
		DefaultNoReplyTimer: e.DefaultNoReplyTimer, Notify181: e.Notify181, DiversionHeader: e.DiversionHeader,
		ConferenceEnabled: e.Conference, FactoryURIs: e.FactoryURIs, FocusHost: e.FocusHost, DNDCode: e.DNDCode,
		DisableCDIV: contains(e.Disable, "cdiv"), DisableICB: contains(e.Disable, "icb"), DisableOCB: contains(e.Disable, "ocb"),
		DisableOIR: contains(e.Disable, "oir"), DisableOIP: contains(e.Disable, "oip"), DisableTIR: contains(e.Disable, "tir"),
		Emergency: e.Emergency, FeatureCodes: e.FeatureCodes, FeatureAnswer: e.FeatureAnswer,
		Voicemail: engine.Voicemail{Enabled: c.Voicemail.Enabled, Host: c.Voicemail.Host, Pilot: c.Voicemail.Pilot,
			OwnNumber: c.Voicemail.OwnNumber},
	}
}

// ProvisionOf is the document template.
func (c Config) ProvisionOf() simservs.Provision {
	p := c.Provision
	svcs := p.Services
	if len(svcs) == 0 {
		svcs = simservs.ServiceNames
	}
	return simservs.Provision{
		CDIV: contains(svcs, simservs.CDIV), OIP: contains(svcs, simservs.OIP), OIR: contains(svcs, simservs.OIR),
		TIP: contains(svcs, simservs.TIP), TIR: contains(svcs, simservs.TIR), CW: contains(svcs, simservs.CW),
		ICB: contains(svcs, simservs.ICB), OCB: contains(svcs, simservs.OCB),
		CWActive: p.CW, OIPActive: p.OIP, TIPActive: p.TIP, OIRRestricted: p.OIRRestricted, NoReplyTimer: p.NoReplyTimer,
	}
}

// PolicyFor is the document policy for one subscriber.
func (c Config) PolicyFor(own ...string) simservs.Policy {
	return simservs.Policy{Own: own, Forbidden: c.Engine.Forbidden, NumbersOnly: c.Engine.NumbersOnly, StoreUnsupported: c.Ut.StoreUnsupported}
}
