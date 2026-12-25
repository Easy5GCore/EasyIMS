package ims

import (
	"crypto/sha1"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

// Online charging (ADR-0031). The charging system is the operator's and
// stays external, shared with the packet core's Gy: EasyIMS builds the
// IMS half only. The S-CSCF charges calls over Diameter Ro (Kamailio
// ims_charging, rebuilt by EasyIMS) and the built-in SMSC charges SMS with
// Ro immediate event charging (IEC). Two kinds of charging system:
//
//   - ocs: an OCS that speaks Diameter Ro (SigScale OCS is the reference).
//     The S-CSCF and the SMSC are its Diameter clients.
//   - chf: a 5G CHF that speaks only Nchf_ConvergedCharging. The S-CSCF
//     and the SMSC speak Ro to EasyIMS's gateway, easyims-chfgw (loopback
//     only), which speaks Nchf to the CHF (amendment of ADR-0031).
//
// Either way the S-CSCF and the SMSC behave the same: a grant lets the
// call or message through, a refusal stops it, and when the charging
// system can't be reached the operator's failure policy decides.

// Charging modes.
const (
	ChargingModeOCS = "ocs"
	ChargingModeCHF = "chf"
)

// Failure policies.
const (
	ChargingContinue  = "continue"
	ChargingReject    = "reject"
	ChargingTerminate = "terminate"
)

// The CHF gateway (easyims-chfgw).
const (
	chfgwComponent = "chfgw"
	// CHFGWUnit is the gateway's systemd unit.
	CHFGWUnit     = "easyims-chfgw.service"
	chfgwDir      = "/etc/easyims-chfgw/"
	chfgwConfig   = chfgwDir + "chfgw.yaml"
	chfgwCAFile   = chfgwDir + "chf-ca.pem"
	chfgwUnitFile = "/etc/systemd/system/" + CHFGWUnit
	// CHFGWBinary is where the installer puts the gateway.
	CHFGWBinary = "/usr/bin/easyims-chfgw"
	// chfgwRealmLabel is the first label of the gateway's Diameter realm
	// (charging.<IMS domain>): a realm of its own, so the S-CSCF's realm
	// route to it never catches Cx requests, whose realm is the IMS domain.
	chfgwRealmLabel = "charging."
)

// Charging is online charging: off by default.
type Charging struct {
	Enabled bool `json:"enabled" doc:"Online charging: the operator's charging system authorises and charges calls (and SMS) as they happen"`
	// Mode is the kind of charging system: ocs (Diameter Ro) or chf
	// (Nchf, through EasyIMS's gateway).
	Mode string      `json:"mode" enum:"ocs,chf" doc:"ocs: an OCS speaking Diameter Ro (SigScale OCS, CGRateS, commercial OCSs); chf: a 5G CHF speaking only Nchf_ConvergedCharging, reached through EasyIMS's Ro→Nchf gateway"`
	OCS  ChargingOCS `json:"ocs"`
	CHF  ChargingCHF `json:"chf"`
	// Scope is which traffic is charged.
	Scope ChargingScope `json:"scope"`
	// Failure is what happens when the charging system can't be reached.
	Failure ChargingFailure `json:"failure"`
	Timers  ChargingTimers  `json:"timers"`
	// Identity is the subscriber identity sent to the charging system.
	Identity string `json:"identity" enum:"msisdn,sip" doc:"Identity sent as Subscription-Id: msisdn sends the MSISDN as E.164 digits (what the packet core's Gy sends, so one account serves data, voice and SMS); sip sends the SIP URI the call carries"`
	// Service carries the service identifiers the charging system rates on.
	Service     ChargingService `json:"service"`
	OutOfCredit OutOfCredit     `json:"out_of_credit"`
	// SigScale is optional read-only access to a SigScale OCS's REST API,
	// for the requirements checklist.
	SigScale SigScaleAPI `json:"sigscale"`
}

// ChargingOCS is a Diameter Ro OCS (mode ocs).
type ChargingOCS struct {
	// Peers are tried in order: the first is preferred, the second takes
	// over while the first is down (cdp realm routes with metrics). A call
	// stays on the OCS that holds its reservation.
	Peers []OCSPeer `json:"peers" maxItems:"2" doc:"The OCS, and optionally a backup; the first is preferred"`
	// Realm is the OCS's Diameter realm (Destination-Realm); it must differ
	// from the IMS domain, the HSS's realm.
	Realm string `json:"realm" doc:"The OCS's Diameter realm (Destination-Realm of every CCR); default: the EPC realm"`
	// SourceIP is the address the S-CSCF and the SMSC connect from. OCSs
	// such as SigScale admit a Diameter client by this address (the
	// Host-IP-Address of its CER). Blank lets the host's routing choose.
	SourceIP string `json:"source_ip,omitempty" required:"false" doc:"Address the S-CSCF and the SMSC connect to the OCS from, and announce in their CER; the OCS must list it as a Diameter client. Blank: the address the host's routing picks"`
}

// OCSPeer is one OCS.
type OCSPeer struct {
	Host      string `json:"host" doc:"The OCS's Diameter identity (its Origin-Host), a host name; resolved to the address below"`
	IP        string `json:"ip" doc:"The OCS's address"`
	Port      int    `json:"port" doc:"The OCS's Diameter port (3868 by default)"`
	Transport string `json:"transport" enum:"tcp,sctp" doc:"tcp, or sctp (the S-CSCF only; the SMSC always uses TCP)"`
	// Metric orders the peers: the lowest metric among the connected ones
	// is used; equal metrics share the load.
	Metric int `json:"metric" doc:"Preference: the connected OCS with the lowest metric gets new sessions; equal metrics share them"`
}

// ChargingCHF is a 5G CHF (mode chf), reached through easyims-chfgw.
type ChargingCHF struct {
	// APIRoots are the CHF's apiRoot (scheme, host, port, optional
	// prefix): the first is preferred, the second takes over.
	APIRoots []string `json:"api_roots" maxItems:"2" doc:"The CHF's apiRoot, such as https://chf.5gc.mnc001.mcc001.3gppnetwork.org, and optionally a backup's"`
	// NRF discovery finds the CHF through an NRF instead (the list above
	// is then the fallback).
	NRF ChargingNRF `json:"nrf"`
	// CACert pins the CHF's (and the NRF's) TLS certificate authority:
	// when set it is the only one trusted.
	CACert string `json:"ca_cert,omitempty" required:"false" doc:"PEM certificate(s) of the CA that signed the CHF's and NRF's TLS certificates; when set, only this CA is trusted. Blank trusts the host's CA store"`
	// ServerName overrides the TLS name checked in the CHF's certificate.
	ServerName string `json:"server_name,omitempty" required:"false" doc:"Name checked in the CHF's TLS certificate when it isn't the apiRoot's host"`
	// Protocol is the HTTP version: auto is HTTP/2 over TLS for https and
	// HTTP/2 without TLS (prior knowledge) for http.
	Protocol string `json:"protocol" enum:"auto,h2,h2c,http1" doc:"HTTP version towards the CHF: auto (HTTP/2; over TLS for https, prior knowledge for http), h2, h2c or http1 (HTTP/1.1, for CHFs without HTTP/2)"`
	// TimeoutMS is how long one Nchf request may take before the backup
	// is tried.
	TimeoutMS int            `json:"timeout_ms" doc:"Milliseconds one Nchf request may take before the backup CHF is tried"`
	OAuth2    ChargingOAuth2 `json:"oauth2"`
	// NFInstanceID is the gateway's NF instance id (a UUID EasyIMS
	// generates once), sent in nfConsumerIdentification and token requests.
	NFInstanceID string `json:"nf_instance_id" doc:"The gateway's NF instance id (a UUID generated once)"`
	// GatewayIP and GatewayPort are the gateway's Diameter listener, on a
	// loopback address: only the S-CSCF and the SMSC use it.
	GatewayIP   string `json:"gateway_ip" doc:"Loopback address of the gateway's Diameter listener (the S-CSCF and the SMSC connect to it)"`
	GatewayPort int    `json:"gateway_port" doc:"Port of the gateway's Diameter listener"`
	// StatusPort is the gateway's status and metrics port on 127.0.0.1.
	StatusPort int `json:"status_port" doc:"Port of the gateway's status and metrics on 127.0.0.1"`
	// Dialect adapts the requests to a CHF that departs from TS 32.291:
	// sigscale is SigScale CHF 1.0 (singular unit names, SMS units in
	// requestedUnit, no serviceId with used units); free5gc is free5GC's
	// CHF 1.2 (IMSI only, volume only, grants on Update, ...).
	Dialect  string `json:"dialect" enum:"standard,sigscale,free5gc" doc:"standard (TS 32.291); sigscale (SigScale CHF 1.0: singular unit names, SMS units requested instead of used, used units without a serviceId); free5gc (free5GC CHF 1.2: subscribers by IMSI, looked up in the HSS; seconds and messages as volume; the grant from an Update after the Create; an empty grant is no credit; an SMS as a short session; NRF discovery as an AF)"`
	LogLevel string `json:"log_level" enum:"debug,info,warn,error"`
}

// ChargingNRF is CHF discovery through an NRF.
type ChargingNRF struct {
	Enabled bool   `json:"enabled" doc:"Find the CHF through an NRF (Nnrf_NFDiscovery); the apiRoots above are the fallback"`
	URI     string `json:"uri,omitempty" required:"false" doc:"The NRF's apiRoot, such as https://nrf.5gc.mnc001.mcc001.3gppnetwork.org"`
}

// ChargingOAuth2 is OAuth2 client credentials for Nchf (TS 33.501).
type ChargingOAuth2 struct {
	Enabled  bool   `json:"enabled" doc:"Get an OAuth2 access token (client credentials) before calling the CHF"`
	TokenURL string `json:"token_url,omitempty" required:"false" doc:"Token endpoint, such as https://nrf.5gc.mnc001.mcc001.3gppnetwork.org/oauth2/token"`
	ClientID string `json:"client_id,omitempty" required:"false"`
	// ClientSecret is write-only: the API stores it in the secret store and
	// never returns it. HasClientSecret says whether one is stored.
	ClientSecret    string `json:"client_secret,omitempty" required:"false" doc:"Write-only; stored encrypted"`
	HasClientSecret bool   `json:"has_client_secret" required:"false"`
	Scope           string `json:"scope,omitempty" required:"false" doc:"Scope requested; default nchf-convergedcharging"`
}

// ChargingScope is which traffic is charged.
type ChargingScope struct {
	Originating bool `json:"originating" doc:"Charge the caller for calls they make (CCR orig)"`
	Terminating bool `json:"terminating" doc:"Also charge the called subscriber for calls they receive (CCR term)"`
	// Forwarding: a forwarded call's onward leg (B to C) is charged to B,
	// the forwarding user (Role-Of-Node FORWARDING); off leaves it
	// uncharged.
	Forwarding bool `json:"forwarding" doc:"Charge a forwarded call's onward leg to the subscriber who forwarded it; off leaves forwarded legs uncharged"`
	// Conference: the focus's dial-outs are charged to the conference's
	// creator; off leaves them uncharged (and conferences a free path to
	// any number).
	Conference bool `json:"conference" doc:"Charge the conference focus's dial-outs to the conference's creator; off leaves them uncharged"`
	SMS        bool `json:"sms" doc:"Charge SMS the subscribers send (the built-in SMSC sends an IEC for each accepted message)"`
	// ExemptShortCodes: calls to * and # codes and to the PSTN gateway's
	// short codes are never charged.
	ExemptShortCodes bool `json:"exempt_short_codes" doc:"Never charge calls to * and # codes and to the PSTN gateway's short codes"`
	// Exempt are more numbers never charged (voicemail, service numbers).
	// Emergency numbers, urn:service:sos and the emergency routing test
	// number (999) are always exempt.
	Exempt []string `json:"exempt" doc:"More numbers that are never charged, as dialled (digits, optionally with + or a leading * or #)"`
}

// ChargingFailure is what happens when the charging system can't be
// reached: no answer within the timeout, no connected peer, or a Diameter
// protocol error (3xxx).
type ChargingFailure struct {
	Setup      string `json:"setup" enum:"continue,reject" doc:"At call setup: continue the call uncharged (capped and counted), or reject it"`
	MidCall    string `json:"mid_call" enum:"continue,terminate" doc:"During a call (a CCR-Update gets no answer): continue uncharged up to the cap, or end the call when its reservation runs out"`
	CapMinutes int    `json:"cap_minutes" doc:"Longest an uncharged call may last, in minutes; then it is ended"`
	// RejectCode has no 503: every proxy on the way to the phone (the TAS,
	// the S-CSCF, the P-CSCF) turns a 503 into a 500 (RFC 3261 §16.7,
	// Kamailio tm remap_503_500), so the phone could never get it.
	RejectCode int `json:"reject_code" enum:"403,480,500" doc:"SIP response when a call is rejected because the charging system can't be reached"`
}

// ChargingTimers are the Ro timers.
type ChargingTimers struct {
	ReservationSecs int `json:"reservation_secs" doc:"Seconds requested at call setup (CCR-Initial); the charging system may grant more (SigScale grants at least 60)"`
	UpdateSecs      int `json:"update_secs" doc:"Seconds requested in each CCR-Update"`
	EarlySecs       int `json:"early_secs" doc:"Send each CCR-Update this many seconds before the granted time ends"`
	// ValiditySecs is the Ro session's lifetime in cdp (ro_auth_expiry).
	ValiditySecs int `json:"validity_secs" doc:"Lifetime of an Ro session in the S-CSCF's Diameter stack (seconds); a call longer than this is still charged, the session is renewed by its updates"`
	// TxSecs is cdp's TransactionTimeout: how long the S-CSCF waits for an
	// answer. It is shared with Cx (the HSS).
	TxSecs int `json:"tx_secs" doc:"Seconds the S-CSCF waits for a CCA (Tx). Shared with the S-CSCF's Cx requests to the HSS"`
}

// ChargingService is what the charging system rates on.
type ChargingService struct {
	// The Service-Context-Id is <ext>.<mnc>.<mcc>.<release>.32260@3gpp.org.
	ContextExt       string `json:"context_ext" doc:"First part of the voice Service-Context-Id (<ext>.<MNC>.<MCC>.<release>.32260@3gpp.org)"`
	ContextRelease   string `json:"context_release" doc:"3GPP release part of the voice Service-Context-Id"`
	VoiceServiceID   int    `json:"voice_service_id" doc:"Service-Identifier of voice calls"`
	VoiceRatingGroup int    `json:"voice_rating_group" doc:"Rating-Group of voice calls"`
	VideoServiceID   int    `json:"video_service_id" doc:"Service-Identifier of video calls"`
	VideoRatingGroup int    `json:"video_rating_group" doc:"Rating-Group of video calls"`
	SMSContextID     string `json:"sms_context_id" doc:"Service-Context-Id of SMS (TS 32.274)"`
}

// OutOfCredit is what a subscriber out of credit hears.
type OutOfCredit struct {
	// Announce plays an announcement as early media (by the PSTN gateway)
	// before the refusal when the charging system says the credit limit
	// is reached (4012).
	Announce bool `json:"announce" doc:"Play an announcement before refusing a call for lack of credit (needs the PSTN gateway, which plays it)"`
	// Prompt is the Asterisk sound file(s) played, joined with &.
	Prompt string `json:"prompt" doc:"Asterisk sound file(s) to play, without extension, joined with &. Replace the audio: see the Charging (Ro) documentation"`
	// ResponseCode is the SIP refusal for a call refused for lack of
	// credit. No 503: proxies turn it into a 500 (see RejectCode).
	ResponseCode int `json:"response_code" enum:"402,403,480,486" doc:"SIP response for a call refused for lack of credit"`
	// Warning plays a tone to the caller before a call is cut for lack of
	// credit.
	Warning     bool   `json:"warning" doc:"Play a warning tone to the caller before a call is ended for lack of credit (the media relay plays it)"`
	WarningSecs int    `json:"warning_secs" doc:"Seconds before the cut-off the tone plays"`
	ToneFile    string `json:"tone_file" doc:"Sound file the media relay plays (WAV); replaceable, see the Charging (Ro) documentation"`
}

// SigScaleAPI is read-only access to a SigScale OCS's REST API, used only
// to tick off the requirements checklist (client entry, subscribers,
// balances). Optional.
type SigScaleAPI struct {
	URL      string `json:"url,omitempty" required:"false" doc:"SigScale's REST and web address, such as http://192.0.2.10:8080; blank skips the automatic checks"`
	Username string `json:"username,omitempty" required:"false"`
	// Password is write-only: stored in the secret store, never returned.
	Password    string `json:"password,omitempty" required:"false" doc:"Write-only; stored encrypted"`
	HasPassword bool   `json:"has_password" required:"false"`
}

// DefaultCharging is charging as installed: off, with the ADR-0031 picks
// (originating calls, forwarded legs and conference dial-outs charged,
// SMS charged, continue uncharged for at most 60 minutes when the
// charging system can't be reached, announcement and warning tone on).
func DefaultCharging() Charging {
	c := Charging{
		Mode:        ChargingModeOCS,
		Scope:       ChargingScope{Originating: true, Forwarding: true, Conference: true, SMS: true, ExemptShortCodes: true},
		Failure:     ChargingFailure{Setup: ChargingContinue, MidCall: ChargingContinue},
		OutOfCredit: OutOfCredit{Announce: true, Warning: true},
	}
	c.normalize(Site{})
	return c
}

// defaultChargingPrompt is the stock Asterisk prompt chain played to a
// caller out of credit until the operator records their own ("I'm sorry.
// Your call cannot be completed as dialed."): Asterisk has no stock
// prompt about credit.
const defaultChargingPrompt = "im-sorry&cannot-complete-as-dialed"

// defaultChargingTone is Asterisk's stock beep (asterisk-core-sounds-en-wav,
// installed with EasyIMS), played by rtpengine.
const defaultChargingTone = "/usr/share/asterisk/sounds/en/beep.wav"

func (c *Charging) normalize(s Site) {
	c.Mode = strings.ToLower(strings.TrimSpace(c.Mode))
	if c.Mode == "" {
		c.Mode = ChargingModeOCS
	}
	if c.Identity == "" {
		c.Identity = "msisdn"
	}
	c.OCS.Realm = strings.ToLower(strings.TrimSpace(c.OCS.Realm))
	if c.OCS.Realm == "" {
		c.OCS.Realm = s.EPCRealm
	}
	c.OCS.SourceIP = strings.TrimSpace(c.OCS.SourceIP)
	if c.OCS.Peers == nil {
		c.OCS.Peers = []OCSPeer{}
	}
	for i := range c.OCS.Peers {
		p := &c.OCS.Peers[i]
		p.Host = strings.ToLower(strings.TrimSpace(p.Host))
		p.IP = strings.TrimSpace(p.IP)
		if p.Port == 0 {
			p.Port = 3868
		}
		if p.Transport == "" {
			p.Transport = "tcp"
		}
		if p.Metric == 0 {
			p.Metric = 10 * (i + 1)
		}
	}
	h := &c.CHF
	if h.APIRoots == nil {
		h.APIRoots = []string{}
	}
	for i := range h.APIRoots {
		h.APIRoots[i] = strings.TrimRight(strings.TrimSpace(h.APIRoots[i]), "/")
	}
	h.NRF.URI = strings.TrimRight(strings.TrimSpace(h.NRF.URI), "/")
	if h.Protocol == "" {
		h.Protocol = "auto"
	}
	if h.TimeoutMS == 0 {
		h.TimeoutMS = 1500
	}
	if h.OAuth2.Scope == "" {
		h.OAuth2.Scope = "nchf-convergedcharging"
	}
	if h.GatewayIP == "" {
		h.GatewayIP = "127.0.1.8"
	}
	if h.GatewayPort == 0 {
		h.GatewayPort = 3868
	}
	if h.StatusPort == 0 {
		h.StatusPort = 9167
	}
	if h.LogLevel == "" {
		h.LogLevel = "info"
	}
	if h.Dialect == "" {
		h.Dialect = "standard"
	}
	if c.Scope.Exempt == nil {
		c.Scope.Exempt = []string{}
	}
	for i, e := range c.Scope.Exempt {
		c.Scope.Exempt[i] = strings.ReplaceAll(strings.TrimSpace(e), " ", "")
	}
	f := &c.Failure
	if f.Setup == "" {
		f.Setup = ChargingContinue
	}
	if f.MidCall == "" {
		f.MidCall = ChargingContinue
	}
	if f.CapMinutes == 0 {
		f.CapMinutes = 60
	}
	if f.RejectCode == 0 || f.RejectCode == 503 { // 503 was offered once; phones got 500
		f.RejectCode = 500
	}
	t := &c.Timers
	def := func(p *int, v int) {
		if *p == 0 {
			*p = v
		}
	}
	def(&t.ReservationSecs, 30)
	def(&t.UpdateSecs, 30)
	def(&t.EarlySecs, 5)
	def(&t.ValiditySecs, 7200)
	def(&t.TxSecs, 5)
	v := &c.Service
	if v.ContextExt == "" {
		v.ContextExt = "ext"
	}
	if v.ContextRelease == "" {
		v.ContextRelease = "8"
	}
	def(&v.VoiceServiceID, 1000)
	def(&v.VoiceRatingGroup, 100)
	def(&v.VideoServiceID, 1001)
	def(&v.VideoRatingGroup, 200)
	if v.SMSContextID == "" {
		v.SMSContextID = "32274@3gpp.org"
	}
	o := &c.OutOfCredit
	if o.Prompt == "" {
		o.Prompt = defaultChargingPrompt
	}
	if o.ResponseCode == 0 || o.ResponseCode == 503 { // see RejectCode
		o.ResponseCode = 402
	}
	if o.WarningSecs == 0 {
		o.WarningSecs = 15
	}
	if o.ToneFile == "" {
		o.ToneFile = defaultChargingTone
	}
	c.SigScale.URL = strings.TrimRight(strings.TrimSpace(c.SigScale.URL), "/")
}

var (
	// exemptRe is a number as dialled: digits, optionally after + or a
	// leading * or # (the S-CSCF matches it against the dialled user part).
	exemptRe = regexp.MustCompile(`^(\+?[0-9]{1,20}|[*#][0-9*#]{1,20})$`)
	// promptRe is Asterisk sound file names joined with &.
	promptRe   = regexp.MustCompile(`^[A-Za-z0-9_-]+(/[A-Za-z0-9_-]+)*(&[A-Za-z0-9_-]+(/[A-Za-z0-9_-]+)*)*$`)
	toneFileRe = regexp.MustCompile(`^/[A-Za-z0-9_./-]+\.(wav|WAV)$`)
	uuidRe     = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	// contextPartRe is one dot-free part of the Service-Context-Id.
	contextPartRe = regexp.MustCompile(`^[A-Za-z0-9-]{1,16}$`)
	smsContextRe  = regexp.MustCompile(`^[A-Za-z0-9.-]{0,64}32274@3gpp\.org$`)
	clientIDRe    = regexp.MustCompile(`^[\x21-\x7e]{1,200}$`)
)

func (c Charging) validate(s Site) []error {
	var errs []error
	bad := func(f string, a ...any) { errs = append(errs, fmt.Errorf("Charging: "+f, a...)) }
	if !c.Enabled {
		return nil
	}
	switch c.Mode {
	case ChargingModeOCS:
		if len(c.OCS.Peers) == 0 {
			bad("add the OCS (its Diameter identity, address and port)")
		}
		if len(c.OCS.Peers) > 2 {
			bad("at most two OCS peers: the OCS and a backup")
		}
		seen := map[string]bool{}
		for i, p := range c.OCS.Peers {
			who := fmt.Sprintf("OCS %d", i+1)
			if !fqdnRe.MatchString(p.Host) {
				bad("%s: Diameter identity %q is not a host name", who, p.Host)
			}
			if seen[p.Host] {
				bad("%s: %s is listed twice", who, p.Host)
			}
			seen[p.Host] = true
			if p.Host == "scscf."+s.Domain || p.Host == "hss."+s.Domain || p.Host == "smsc."+s.Domain {
				bad("%s: %s is one of EasyIMS's own Diameter identities", who, p.Host)
			}
			if a, err := netip.ParseAddr(p.IP); err != nil || a.IsUnspecified() {
				bad("%s: address %q is not an IP address", who, p.IP)
			}
			if p.Port < 1 || p.Port > 65535 {
				bad("%s: port %d is out of range", who, p.Port)
			}
			if p.Metric < 1 || p.Metric > 1000 {
				bad("%s: metric %d must be 1–1000", who, p.Metric)
			}
			switch p.Transport {
			case "tcp":
			case "sctp":
				if c.Scope.SMS && s.SMSC.Builtin() {
					bad("%s: the SMSC connects over TCP only; use TCP or turn SMS charging off", who)
				}
			default:
				bad("%s: transport %q must be tcp or sctp", who, p.Transport)
			}
		}
		if !realmRe.MatchString(c.OCS.Realm) {
			bad("OCS realm %q is not a valid realm", c.OCS.Realm)
		}
		if c.OCS.Realm == s.Domain {
			bad("the OCS realm can't be the IMS domain %s: that is the HSS's realm, and the S-CSCF's Cx requests would go to the OCS", s.Domain)
		}
		if c.OCS.SourceIP != "" {
			if a, err := netip.ParseAddr(c.OCS.SourceIP); err != nil || a.IsUnspecified() || a.IsLoopback() {
				bad("source address %q must be one of the host's addresses, not loopback", c.OCS.SourceIP)
			}
		}
	case ChargingModeCHF:
		h := c.CHF
		if len(h.APIRoots) == 0 && !h.NRF.Enabled {
			bad("add the CHF's apiRoot, or turn NRF discovery on")
		}
		if len(h.APIRoots) > 2 {
			bad("at most two CHF apiRoots: the CHF and a backup")
		}
		for i, r := range h.APIRoots {
			if err := checkHTTPRoot(r); err != nil {
				bad("CHF %d: %v", i+1, err)
			}
		}
		if h.NRF.Enabled {
			if err := checkHTTPRoot(h.NRF.URI); err != nil {
				bad("NRF: %v", err)
			}
		}
		if h.CACert != "" {
			if err := checkPEMCerts(h.CACert); err != nil {
				bad("CA certificate: %v", err)
			}
		}
		if h.ServerName != "" && !fqdnRe.MatchString(strings.ToLower(h.ServerName)) {
			bad("TLS server name %q is not a host name", h.ServerName)
		}
		switch h.Protocol {
		case "auto", "h2", "h2c", "http1":
		default:
			bad("HTTP version %q must be auto, h2, h2c or http1", h.Protocol)
		}
		if h.TimeoutMS < 200 || h.TimeoutMS > 10000 {
			bad("the CHF request timeout must be 200–10000 ms")
		}
		// The gateway tries both CHFs within its answer budget, which must
		// end before the S-CSCF stops waiting (Tx).
		if 2*h.TimeoutMS >= c.Timers.TxSecs*1000 {
			bad("two CHF attempts (2 × %d ms) must fit in the S-CSCF's wait for an answer (Tx %d s): lower the CHF timeout or raise Tx", h.TimeoutMS, c.Timers.TxSecs)
		}
		if h.OAuth2.Enabled {
			if err := checkHTTPRoot(h.OAuth2.TokenURL); err != nil {
				bad("OAuth2 token endpoint: %v", err)
			}
			if h.OAuth2.ClientID != "" && !clientIDRe.MatchString(h.OAuth2.ClientID) {
				bad("OAuth2 client id has characters it can't have")
			}
			if strings.ContainsAny(h.OAuth2.ClientSecret, "\r\n") {
				bad("the OAuth2 client secret can't contain line breaks")
			}
			if h.OAuth2.ClientSecret == "" && !h.OAuth2.HasClientSecret {
				bad("enter the OAuth2 client secret")
			}
			if !clientIDRe.MatchString(h.OAuth2.Scope) {
				bad("OAuth2 scope %q is not valid", h.OAuth2.Scope)
			}
		}
		if h.NFInstanceID != "" && !uuidRe.MatchString(h.NFInstanceID) {
			bad("NF instance id %q is not a UUID", h.NFInstanceID)
		}
		a, err := netip.ParseAddr(h.GatewayIP)
		if err != nil || !a.IsLoopback() {
			bad("the gateway's address %q must be a loopback address such as 127.0.1.8", h.GatewayIP)
		}
		if h.GatewayPort < 1 || h.GatewayPort > 65535 {
			bad("the gateway's Diameter port %d is out of range", h.GatewayPort)
		}
		if h.StatusPort < 1024 || h.StatusPort > 65535 || slices.Contains(reservedLoopbackTCP, h.StatusPort) {
			bad("the gateway's status port %d must be 1024–65535 and free on 127.0.0.1", h.StatusPort)
		}
		if s.Metrics.Enabled {
			for _, ep := range s.Metrics.endpoints() {
				if h.StatusPort == ep.port {
					bad("port %d on 127.0.0.1 is used by %s", ep.port, ep.name)
				}
			}
		}
		if s.MMTel.Enabled && h.StatusPort == s.MMTel.ControlPort {
			bad("port %d on 127.0.0.1 is easyims-mmtel's", h.StatusPort)
		}
		if s.SMSC.Builtin() && (h.StatusPort == s.SMSC.APIPort || h.StatusPort == s.SMSC.SMPPPort) {
			bad("port %d on 127.0.0.1 is the SMSC's", h.StatusPort)
		}
		switch h.LogLevel {
		case "debug", "info", "warn", "error":
		default:
			bad("gateway log level %q must be debug, info, warn or error", h.LogLevel)
		}
		if h.Dialect != "standard" && h.Dialect != "sigscale" && h.Dialect != "free5gc" {
			bad("CHF dialect %q must be standard, sigscale or free5gc", h.Dialect)
		}
	default:
		bad("mode %q must be ocs or chf", c.Mode)
	}
	if !c.Scope.Originating && !c.Scope.Terminating && !c.Scope.SMS {
		bad("nothing is charged: turn on originating calls, terminating calls or SMS")
	}
	for _, e := range c.Scope.Exempt {
		if !exemptRe.MatchString(e) {
			bad("exempt number %q must be digits, optionally after + or a leading * or #", e)
		}
	}
	f := c.Failure
	if f.Setup != ChargingContinue && f.Setup != ChargingReject {
		bad("the setup failure policy %q must be continue or reject", f.Setup)
	}
	if f.MidCall != ChargingContinue && f.MidCall != ChargingTerminate {
		bad("the mid-call failure policy %q must be continue or terminate", f.MidCall)
	}
	if f.CapMinutes < 1 || f.CapMinutes > 1440 {
		bad("the uncharged-call cap must be 1–1440 minutes")
	}
	switch f.RejectCode {
	case 403, 480, 500:
	default:
		bad("the rejection code %d must be 403, 480 or 500", f.RejectCode)
	}
	t := c.Timers
	if t.ReservationSecs < 1 || t.ReservationSecs > 3600 {
		bad("the initial reservation must be 1–3600 seconds")
	}
	if t.UpdateSecs < 1 || t.UpdateSecs > 3600 {
		bad("the update reservation must be 1–3600 seconds")
	}
	if t.EarlySecs < 1 || t.EarlySecs >= t.UpdateSecs {
		bad("updates must be sent 1 second or more before the grant ends, and less than the update reservation (%d s)", t.UpdateSecs)
	}
	if t.ValiditySecs < 60 || t.ValiditySecs > 86400 {
		bad("the Ro session lifetime must be 60–86400 seconds")
	}
	if t.TxSecs < 1 || t.TxSecs > 30 {
		bad("Tx must be 1–30 seconds")
	}
	switch c.Identity {
	case "msisdn", "sip":
	default:
		bad("identity %q must be msisdn or sip", c.Identity)
	}
	v := c.Service
	if !contextPartRe.MatchString(v.ContextExt) || !contextPartRe.MatchString(v.ContextRelease) {
		bad("the Service-Context-Id parts may only use letters, digits and '-' (16 at most)")
	}
	for _, n := range []struct {
		name string
		v    int
	}{{"voice Service-Identifier", v.VoiceServiceID}, {"voice Rating-Group", v.VoiceRatingGroup}, {"video Service-Identifier", v.VideoServiceID}, {"video Rating-Group", v.VideoRatingGroup}} {
		if n.v < 0 || n.v > 4294967295 {
			bad("%s %d is out of range", n.name, n.v)
		}
	}
	if !smsContextRe.MatchString(v.SMSContextID) {
		bad("the SMS Service-Context-Id %q must end in 32274@3gpp.org", v.SMSContextID)
	}
	o := c.OutOfCredit
	if !promptRe.MatchString(o.Prompt) {
		bad("the announcement %q must be Asterisk sound names (letters, digits, _ - /) joined with &", o.Prompt)
	}
	switch o.ResponseCode {
	case 402, 403, 480, 486:
	default:
		bad("the out-of-credit response %d must be 402, 403, 480 or 486", o.ResponseCode)
	}
	if o.WarningSecs < 1 || o.WarningSecs > 300 {
		bad("the warning must come 1–300 seconds before the cut-off")
	}
	if !toneFileRe.MatchString(o.ToneFile) || strings.Contains(o.ToneFile, "..") {
		bad("the warning tone %q must be an absolute path to a .wav file", o.ToneFile)
	}
	if c.SigScale.URL != "" {
		if err := checkHTTPRoot(c.SigScale.URL); err != nil {
			bad("SigScale API: %v", err)
		}
		if strings.ContainsAny(c.SigScale.Username, ":\r\n") {
			bad("the SigScale user name can't contain ':' or line breaks")
		}
		if strings.ContainsAny(c.SigScale.Password, "\r\n") {
			bad("the SigScale password can't contain line breaks")
		}
	}
	return errs
}

// checkHTTPRoot checks an http(s) apiRoot: scheme, host, no query.
func checkHTTPRoot(v string) error {
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return fmt.Errorf("%q must be an http:// or https:// address", v)
	}
	if u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return fmt.Errorf("%q can't carry a query, fragment or credentials", v)
	}
	if p := u.Port(); p != "" {
		if n, err := strconv.Atoi(p); err != nil || n < 1 || n > 65535 {
			return fmt.Errorf("%q has an invalid port", v)
		}
	}
	return nil
}

// checkPEMCerts checks a PEM bundle holds at least one certificate and
// nothing else.
func checkPEMCerts(v string) error {
	rest := []byte(v)
	n := 0
	for {
		var b *pem.Block
		b, rest = pem.Decode(rest)
		if b == nil {
			break
		}
		if b.Type != "CERTIFICATE" {
			return fmt.Errorf("only certificates belong here, not a %s", strings.ToLower(b.Type))
		}
		if _, err := x509.ParseCertificate(b.Bytes); err != nil {
			return fmt.Errorf("certificate %d can't be read: %v", n+1, err)
		}
		n++
	}
	if n == 0 || strings.TrimSpace(string(rest)) != "" {
		return fmt.Errorf("paste one or more PEM certificates (-----BEGIN CERTIFICATE-----)")
	}
	return nil
}

// ChargingNFInstanceID is the gateway's NF instance id: the one set, else
// a name-based UUID (version 5 layout) derived from the IMS domain, so it
// stays the same from one deployment to the next without being stored.
func (s Site) ChargingNFInstanceID() string {
	if id := s.Charging.CHF.NFInstanceID; id != "" {
		return id
	}
	h := sha1.Sum([]byte("easyims-chfgw:" + s.Domain))
	b := h[:16]
	b[6] = b[6]&0x0f | 0x50
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// ChargingGatewayHost is the gateway's Diameter identity.
func (s Site) ChargingGatewayHost() string { return "chfgw." + s.Domain }

// ChargingGatewayRealm is the gateway's Diameter realm.
func (s Site) ChargingGatewayRealm() string { return chfgwRealmLabel + s.Domain }

// CHFGateway says whether easyims-chfgw runs.
func (s Site) CHFGateway() bool { return s.Charging.Enabled && s.Charging.Mode == ChargingModeCHF }

// ChargingPeer is a Diameter peer the S-CSCF (and the SMSC) charge
// through: an OCS, or the gateway.
type ChargingPeer struct {
	Host, IP  string
	Port      int
	Transport string
	Metric    int
}

// ChargingPeers are the Diameter peers the S-CSCF and the SMSC send CCRs
// to, in order of preference; none while charging is off.
func (s Site) ChargingPeers() []ChargingPeer {
	c := s.Charging
	if !c.Enabled {
		return nil
	}
	if c.Mode == ChargingModeCHF {
		return []ChargingPeer{{Host: s.ChargingGatewayHost(), IP: c.CHF.GatewayIP, Port: c.CHF.GatewayPort, Transport: "tcp", Metric: 10}}
	}
	var out []ChargingPeer
	for _, p := range c.OCS.Peers {
		out = append(out, ChargingPeer(p))
	}
	return out
}

// ChargingRealm is the Destination-Realm of the S-CSCF's and the SMSC's
// CCRs.
func (s Site) ChargingRealm() string {
	if s.Charging.Mode == ChargingModeCHF {
		return s.ChargingGatewayRealm()
	}
	return s.Charging.OCS.Realm
}

// ChargingSourceIP is the address the S-CSCF and the SMSC connect from;
// blank leaves it to the host's routing. Towards the gateway it is the
// caller's own loopback address.
func (s Site) ChargingSourceIP() string {
	if s.Charging.Mode == ChargingModeCHF {
		return ""
	}
	return s.Charging.OCS.SourceIP
}

// The built-in test phone's default numbers (ADR-0037): in country code 999,
// which the ITU keeps unassigned, so no real number can clash with them.
const (
	TestPhoneMSISDNA = "99900000001"
	TestPhoneMSISDNB = "99900000002"
)

// ChargingFixedExempt are the numbers charging never touches whatever the
// settings: the emergency numbers (refused with their own answer, ADR-0020)
// and the PSTN gateway's emergency routing test numbers (999).
func (s Site) ChargingFixedExempt() []string {
	out := append([]string{}, s.PSTN.Emergency.Numbers...)
	// The built-in test phone's calls and SMS are not subscriber traffic
	// (ADR-0037); its default numbers are exempt always. A test phone with
	// other numbers needs them on the operator's exempt list.
	out = append(out, TestPhoneMSISDNA, TestPhoneMSISDNB)
	for _, sc := range s.PSTN.ShortCodes {
		if sc.Action == "emergency_test" && !slices.Contains(out, sc.Code) {
			out = append(out, sc.Code)
		}
	}
	return out
}

// ChargingExempt are all the dialled numbers that are never charged: the
// fixed ones, the PSTN gateway's short codes when they are exempt (except
// aliases, which call a real number), and the operator's list.
func (s Site) ChargingExempt() []string {
	out := s.ChargingFixedExempt()
	add := func(n string) {
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	if s.Charging.Scope.ExemptShortCodes && s.PSTN.Enabled {
		for _, sc := range s.PSTN.ShortCodes {
			if sc.Enabled && sc.Action != "alias" {
				add(sc.Code)
			}
		}
	}
	for _, n := range s.Charging.Scope.Exempt {
		add(n)
	}
	return out
}

// ChargingExemptRe is the S-CSCF's regular expression for the numbers that
// are never charged, matched on the dialled user part (separators removed,
// %23 unescaped) and on the normalised one; "" when there are none. It
// goes into a Kamailio string, where a doubled backslash is one backslash;
// "#" is written as the escape \x23 (a "#" could pass for a comment on a
// #!define line).
func (s Site) ChargingExemptRe() string {
	var alts []string
	for _, n := range s.ChargingExempt() {
		var b strings.Builder
		for _, r := range strings.TrimPrefix(n, "+") {
			switch {
			case r == '*':
				b.WriteString(`\\*`)
			case r == '#':
				b.WriteString(`\x23`)
			case r >= '0' && r <= '9':
				b.WriteRune(r)
			}
		}
		if q := b.String(); q != "" && !slices.Contains(alts, q) {
			alts = append(alts, q)
		}
	}
	if len(alts) == 0 {
		return ""
	}
	return `^\\+?(` + strings.Join(alts, "|") + `)$`
}

// ChargingIMSIRe matches an IMSI of this network (MCC+MNC, 15 digits in
// all): the IMSI-based public identity, charged as END_USER_IMSI. With
// additional home domains, an IMSI of any of their PLMNs too.
func (s Site) ChargingIMSIRe() string {
	one := func(p string) string { return fmt.Sprintf("%s[0-9]{%d}", p, max(15-len(p), 1)) }
	extra := s.ExtraHomeDomains()
	if len(extra) == 0 {
		return "^" + one(s.MCC+s.MNC) + "$"
	}
	alts := []string{one(s.MCC + s.MNC)}
	for _, h := range extra {
		alts = append(alts, one(h.IMSIPrefix))
	}
	return "^(" + strings.Join(alts, "|") + ")$"
}

// ChargingAnnounce says whether a call refused for lack of credit hears
// the announcement: it is played by the PSTN gateway.
func (s Site) ChargingAnnounce() bool { return s.Charging.OutOfCredit.Announce && s.PSTN.Enabled }

// ChargingTASIP is the address requests from EasyIMS's TAS come from: the
// only source whose charge-to header the S-CSCF trusts. Empty without
// MMTel.
func (s Site) ChargingTASIP() string {
	if !s.MMTel.Enabled {
		return ""
	}
	return s.MMTel.IP
}

// ChargingRecordFile is where the S-CSCF writes its charging records
// (ims_charging record_file, EasyIMS's patch 0040), in its
// StateDirectory; easyims-agent hands them to the API.
func (s Site) ChargingRecordFile() string { return agentapi.SCSCFRecordSpool }

// ChargingCapSecs is the uncharged-call cap in seconds.
func (s Site) ChargingCapSecs() int { return s.Charging.Failure.CapMinutes * 60 }

// ChargingSMS says whether the built-in SMSC charges SMS.
func (s Site) ChargingSMS() bool {
	return s.Charging.Enabled && s.Charging.Scope.SMS && s.SMSC.Builtin()
}
