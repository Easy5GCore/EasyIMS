// Package chfgw is easyims-chfgw, the IMS charging gateway (the IMS-GWF
// role of TS 32.260 §4.4): a Diameter Ro server (RFC 4006, TS 32.299) for
// the S-CSCF's ims_charging and the SMSC, that charges each credit-control
// request against a 5G CHF over Nchf_ConvergedCharging (TS 32.290,
// TS 32.291). Session requests (CCR Initial/Update/Termination) become
// Create/Update/Release on a charging data resource; event requests (IEC)
// become a one-time Create. The CHF's answer is mapped back to a CCA that
// ims_charging and the SMSC read exactly as they would read a Diameter
// OCS's.
//
// EasyIMS renders the configuration into /etc/easyims-chfgw/chfgw.yaml.
package chfgw

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/goccy/go-yaml"
)

// DefaultPath is where EasyIMS writes the configuration.
const DefaultPath = "/etc/easyims-chfgw/chfgw.yaml"

// Config is the gateway's configuration file. Parse fills defaults
// (Defaults) and checks it (Validate).
type Config struct {
	Diameter Diameter `yaml:"diameter"`
	CHF      CHF      `yaml:"chf"`
	NF       NF       `yaml:"nf"`
	Sessions Sessions `yaml:"sessions"`
	State    State    `yaml:"state"`
	Notify   Notify   `yaml:"notify"`
	HTTP     HTTP     `yaml:"http"`
	Log      Log      `yaml:"log"`
}

// Diameter is the Ro server the S-CSCF and the SMSC connect to.
type Diameter struct {
	// Listen is the TCP host:port to listen on. It must be a loopback
	// address (the S-CSCF and the SMSC run on the same host), for example
	// "127.0.0.1:3874". Required.
	Listen string `yaml:"listen"`
	// OriginHost is the gateway's DiameterIdentity, sent in every CEA and
	// CCA; the S-CSCF's cdp peer entry uses it as the peer FQDN. Required.
	OriginHost string `yaml:"origin_host"`
	// OriginRealm is the gateway's realm; the S-CSCF's Destination-Realm
	// for Ro (ims_charging destination_realm) should be this. Required.
	OriginRealm string `yaml:"origin_realm"`
	// AllowedPeers are the Origin-Host values accepted in a CER (the
	// S-CSCF's and the SMSC's identities, compared case-insensitively).
	// Any other peer gets DIAMETER_UNKNOWN_PEER (3010) and is disconnected.
	// At least one is required.
	AllowedPeers []string `yaml:"allowed_peers"`
	// Watchdog is the device-watchdog interval Tw (RFC 3539): after this
	// long without traffic the gateway sends a DWR, and drops a peer that
	// stays silent for another Tw. Default 30s, at least 6s.
	Watchdog Duration `yaml:"watchdog"`
	// MaxMessageSize bounds a received Diameter message in bytes.
	// Default 65536.
	MaxMessageSize int `yaml:"max_message_size"`
	// ProductName is announced in the CEA. Default "EasyIMS CHF gateway".
	ProductName string `yaml:"product_name"`
}

// CHF is the charging function the gateway calls.
type CHF struct {
	// APIRoots are the CHF's Nchf apiRoots (TS 29.501 §4.4.1), primary
	// first, at most two: "https://chf.example.org:8443" or
	// "http://192.0.2.10:8080" (an apiPrefix path is allowed). A new
	// charging session or event tries the primary, then the backup, within
	// TotalBudget; an existing session stays on the CHF that created it.
	// Required unless NRF discovery is on, where they become the fallback
	// used while the NRF has given no CHF.
	APIRoots []string `yaml:"api_roots"`
	// APIVersion is the {apiVersion} path segment of
	// nchf-convergedcharging. Default "v3" (TS 32.291 §6.1.1).
	APIVersion string `yaml:"api_version"`
	// Protocol is the HTTP version: "h2" (HTTP/2 over TLS, negotiated with
	// ALPN; https:// roots), "h2c" (HTTP/2 with prior knowledge over
	// cleartext; http:// roots) or "http1" (HTTP/1.1 for either scheme).
	// Empty (the default) picks h2 for https:// and h2c for http://
	// (TS 29.500 §5.2: SBI is HTTP/2). The same choice applies to the NRF
	// and the token endpoint.
	Protocol string `yaml:"protocol"`
	// TLS applies to https:// roots, the NRF and the token endpoint.
	TLS TLS `yaml:"tls"`
	// Timeout bounds one HTTP request to one CHF. Default 2s.
	Timeout Duration `yaml:"timeout"`
	// TotalBudget bounds the whole attempt for one Diameter request
	// (primary, backup, token fetch included). When it runs out the CCR is
	// answered DIAMETER_UNABLE_TO_DELIVER (3002), so it must stay below the
	// S-CSCF's cdp TransactionTimeout (5 s by default). Default 4s.
	TotalBudget Duration `yaml:"total_budget"`
	// DefaultRatingGroup is used for a Multiple-Services-Credit-Control
	// without a Rating-Group (Nchf's MultipleUnitUsage requires one).
	// Default 0.
	DefaultRatingGroup uint32 `yaml:"default_rating_group"`
	// LegacyUnitNames also sends service-specific units as
	// "serviceSpecificUnit" next to the standard "serviceSpecificUnits".
	// SigScale CHF and OCS read only the singular name, so SMS (IEC)
	// charging through them needs this on. Default off.
	LegacyUnitNames bool `yaml:"legacy_unit_names"`
	// EventUnits is where a one-time event (IEC, an SMS) puts its units:
	// "used" (the default) reports them in usedUnitContainer as TS 32.274
	// Table 6.5.3.1 has it; "requested" sends them as requestedUnit, which
	// SigScale CHF needs (it answers 400 to the standard placement).
	// Session charging is not affected.
	EventUnits string `yaml:"event_units"`
	// OmitUsedServiceID leaves serviceId out of usedUnitContainer. SigScale
	// CHF passes it on to the OCS, which then debits the used units apart
	// from the reservation (made without a serviceId: requestedUnit has
	// none) and charges that reservation again at the release: a call
	// that ran out of credit was charged its last grant twice (lab,
	// 2026-12-13). Default off.
	OmitUsedServiceID bool `yaml:"omit_used_service_id"`
	// SubscriberID is the identity the CHF is given as subscriberIdentifier:
	// "msisdn" (the default: msisdn-<digits>, the IMSI only when the CCR
	// has no number) or "imsi" (imsi-<digits>; a CCR with only a number is
	// looked up with imsi_lookup). free5GC's CHF knows subscribers only by
	// IMSI (it answers 400 to any other identifier).
	SubscriberID string `yaml:"subscriber_id"`
	// IMSILookup is the root of the HSS's REST API (pyHSS) that turns an
	// MSISDN into the IMSI for subscriber_id imsi:
	// GET {imsi_lookup}/ims_subscriber/ims_subscriber_msisdn/{digits}.
	// Answers are kept for 10 minutes (an unknown number for one). A
	// number the HSS doesn't know is answered DIAMETER_USER_UNKNOWN (5030);
	// an HSS that can't be reached DIAMETER_UNABLE_TO_DELIVER (3002, so the
	// failure policy decides). Empty: such a CCR is charged by its number.
	IMSILookup string `yaml:"imsi_lookup"`
	// UnitsAsVolume sends the time and service-specific units the S-CSCF
	// and the SMSC ask for and report as totalVolume, one unit per second
	// or message, and reads a granted totalVolume back as the unit asked
	// for. free5GC's CHF rates volume only (a time request gets no grant).
	UnitsAsVolume bool `yaml:"units_as_volume"`
	// GrantByUpdate asks again with an Update carrying the same requested
	// units when a Create's answer grants nothing, and answers the
	// CCR-Initial with that grant. free5GC's CHF grants only on Update.
	GrantByUpdate bool `yaml:"grant_by_update"`
	// RequestedUnitAlways adds an empty requestedUnit to every usage
	// report that asks for nothing more (a CCR-Update without a
	// Requested-Service-Unit, the Release). free5GC's CHF refuses a
	// usedUnitContainer without one (400) and then never debits it.
	RequestedUnitAlways bool `yaml:"requested_unit_always"`
	// EmptyGrant is what a grantedUnit with no amount in it means:
	// "requested" (the default: granted as asked, a CHF that skipped quota
	// management) or "refused" (no credit left: DIAMETER_CREDIT_LIMIT_REACHED,
	// 4012). free5GC's CHF never refuses for quota: once a subscriber's
	// quota is used up it answers every request with an empty grant.
	EmptyGrant string `yaml:"empty_grant"`
	// EventAsSession charges a one-time event (an SMS) as a short session
	// instead: a Create (and with grant_by_update an Update) asking for its
	// units, then a Release reporting them used. free5GC's CHF rates no
	// one-time events (it accepts them and debits nothing).
	EventAsSession bool `yaml:"event_as_session"`
	// EventExtraUnits are asked for, with event_as_session, beyond the
	// event's own units and released unused. free5GC's CHF stops granting
	// to a subscriber's rating group after a session whose last report uses
	// all it reserved, until the quota is recharged: one spare unit keeps
	// an SMS from doing that.
	EventExtraUnits uint32 `yaml:"event_extra_units"`
	// NRF discovers the CHF instead of (or before) the static APIRoots.
	NRF NRF `yaml:"nrf"`
	// OAuth2 adds a Bearer access token to every Nchf request.
	OAuth2 OAuth2 `yaml:"oauth2"`
}

// TLS is the client TLS for https:// CHF, NRF and token URLs.
type TLS struct {
	// CAFile is a PEM bundle; when set it is the only trust root (the
	// system roots are not used). Empty: the system roots.
	CAFile string `yaml:"ca_file"`
	// ServerName overrides the name checked in the server certificate
	// (and sent as SNI), for CHFs reached by address.
	ServerName string `yaml:"server_name"`
	// CertFile and KeyFile are a PEM client certificate and key for mutual
	// TLS; both or neither.
	CertFile string `yaml:"cert_file"`
	KeyFile  string `yaml:"key_file"`
}

// NRF is CHF discovery (TS 29.510 Nnrf_NFDiscovery).
type NRF struct {
	// Enabled turns discovery on.
	Enabled bool `yaml:"enabled"`
	// URI is the NRF's apiRoot, for example "https://nrf.example.org".
	URI string `yaml:"uri"`
	// RequesterNFType is sent as requester-nf-type (and as nfType in token
	// requests). Default "SCSCF": TS 29.510 has no IMS-GWF type and the
	// gateway acts for the S-CSCF.
	RequesterNFType string `yaml:"requester_nf_type"`
}

// OAuth2 is the client-credentials access token (TS 33.501 §13.4.1,
// TS 29.510 §6.3 AccessTokenReq).
type OAuth2 struct {
	// Enabled turns tokens on.
	Enabled bool `yaml:"enabled"`
	// TokenURL is the token endpoint. Default: the NRF's
	// "{nrf.uri}/oauth2/token".
	TokenURL string `yaml:"token_url"`
	// ClientID and ClientSecret are sent with HTTP Basic authentication
	// when set (generic OAuth 2.0 servers); NRFs identify the client by
	// nfInstanceId instead. ClientSecret is a secret: the file is written
	// mode 0600 and the value is never logged.
	ClientID     string `yaml:"client_id"`
	ClientSecret string `yaml:"client_secret"`
	// Scope is the requested scope. Default "nchf-convergedcharging".
	Scope string `yaml:"scope"`
}

// NF is how the gateway identifies itself to the CHF.
type NF struct {
	// InstanceID is the NF instance UUID, sent as nFName in
	// nfConsumerIdentification and as nfInstanceId in token and discovery
	// requests. Required (EasyIMS generates it once per site).
	InstanceID string `yaml:"instance_id"`
	// Name is sent as nFFqdn. Default: diameter.origin_host.
	Name string `yaml:"name"`
	// NodeFunctionality is nfConsumerIdentification.nodeFunctionality
	// (TS 32.291 §6.1.6.3.4 NodeFunctionality) for every request except
	// SMS. Default "IMS_Node"; SigScale CHF derives the service context
	// (32260@3gpp.org) from it.
	NodeFunctionality string `yaml:"node_functionality"`
	// SMSNodeFunctionality is the nodeFunctionality sent instead when the
	// CCR's Service-Context-Id is SMS charging (it ends in
	// 32274@3gpp.org). Default "SMSF"; SigScale CHF rates SMS only with
	// it (other values are rated as voice).
	SMSNodeFunctionality string `yaml:"sms_node_functionality"`
	// IMSNodeFunctionality is iMSChargingInformation.iMSNodeFunctionality
	// (TS 32.291 IMSNodeFunctionality). Default "IMS_GWF".
	IMSNodeFunctionality string `yaml:"ims_node_functionality"`
	// IPv4Address is sent as nFIPv4Address when set.
	IPv4Address string `yaml:"ipv4_address"`
	// PLMN is sent as nFPLMNID when MCC and MNC are set.
	PLMN PLMN `yaml:"plmn"`
}

// PLMN is a PLMN identity.
type PLMN struct {
	MCC string `yaml:"mcc"`
	MNC string `yaml:"mnc"`
}

// Sessions is the per-Diameter-session state.
type Sessions struct {
	// MaxIdle drops a session that has had no request for this long. A
	// session whose last grant or validity time was longer is kept for
	// twice that plus a minute instead. Default 5m.
	MaxIdle Duration `yaml:"max_idle"`
	// Max bounds the number of open sessions; a CCR-Initial beyond it is
	// answered DIAMETER_TOO_BUSY (3004). Default 100000.
	Max int `yaml:"max"`
}

// State is what the gateway keeps on disk.
type State struct {
	// Dir keeps one file per open charging session (in {dir}/sessions),
	// written before each answer, so a restart or an upgrade carries the
	// calls on: their next CCR-Update and CCR-Termination reach the same
	// CHF resource. At start the gateway restores them; one idle beyond
	// its limit (see sessions.max_idle) is released on its CHF instead.
	// Empty: sessions live in memory only, and a restart loses them.
	// EasyIMS sets the unit's StateDirectory, /var/lib/easyims-chfgw.
	Dir string `yaml:"dir"`
	// Records appends one charging record per closed session and per
	// event (an SMS) to {dir}/records.jsonl, for EasyIMS's list of charged
	// calls (easyims-agent hands the file to the API). Needs dir.
	Records bool `yaml:"records"`
}

// Notify is the optional receiver for CHF notifications
// (Nchf_ConvergedCharging_Notify). With it, session Creates carry a
// notifyUri; a REAUTHORIZATION becomes a Re-Auth-Request to the S-CSCF
// (which then sends a CCR-Update at once) and an ABORT_CHARGING becomes an
// Abort-Session-Request (the S-CSCF ends the call, then sends a
// CCR-Termination). Without it no notifyUri is sent.
type Notify struct {
	// Listen is the host:port of the HTTP listener (HTTP/1.1 and h2c) the
	// CHF can reach, for example the core-facing address. Empty: off.
	Listen string `yaml:"listen"`
	// URI is the base URL given to the CHF, when it differs from
	// "http://{listen}" (NAT, a name).
	URI string `yaml:"uri"`
}

// HTTP is the local listener for /metrics, /healthz and /v1/status.
type HTTP struct {
	// Listen is a loopback host:port, for example "127.0.0.1:9171".
	// Required.
	Listen string `yaml:"listen"`
}

// Log is logging (log/slog text lines on stdout, to the journal).
type Log struct {
	// Level is debug, info, warn or error. Default info.
	Level string `yaml:"level"`
}

// Duration is a time.Duration written as a Go duration string ("4s").
type Duration time.Duration

// D returns the time.Duration.
func (d Duration) D() time.Duration { return time.Duration(d) }

// MarshalText writes the duration as "4s".
func (d Duration) MarshalText() ([]byte, error) { return []byte(time.Duration(d).String()), nil }

// UnmarshalText reads a duration string ("1500ms", "4s").
func (d *Duration) UnmarshalText(b []byte) error {
	v, err := time.ParseDuration(strings.TrimSpace(string(b)))
	if err != nil {
		return fmt.Errorf("%q is not a duration (examples: 4s, 1500ms, 5m)", b)
	}
	*d = Duration(v)
	return nil
}

// Load reads, fills and checks a configuration file.
func Load(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	c, err := Parse(b)
	if err != nil {
		return c, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

// Parse reads a configuration (unknown keys are errors), fills defaults
// and checks it.
func Parse(b []byte) (*Config, error) {
	c := &Config{}
	if err := yaml.UnmarshalWithOptions(b, c, yaml.Strict()); err != nil {
		// Position and message only: the parser's own text quotes the
		// surrounding lines, which may hold chf.oauth2.client_secret.
		return c, errors.New(yaml.FormatError(err, false, false))
	}
	c.Defaults()
	return c, c.Validate()
}

// Defaults fills unset fields with their defaults.
func (c *Config) Defaults() {
	if c.Diameter.Watchdog == 0 {
		c.Diameter.Watchdog = Duration(30 * time.Second)
	}
	if c.Diameter.MaxMessageSize == 0 {
		c.Diameter.MaxMessageSize = 65536
	}
	if c.Diameter.ProductName == "" {
		c.Diameter.ProductName = "EasyIMS CHF gateway"
	}
	if c.CHF.APIVersion == "" {
		c.CHF.APIVersion = "v3"
	}
	if c.CHF.Timeout == 0 {
		c.CHF.Timeout = Duration(2 * time.Second)
	}
	if c.CHF.TotalBudget == 0 {
		c.CHF.TotalBudget = Duration(4 * time.Second)
	}
	if c.CHF.NRF.RequesterNFType == "" {
		c.CHF.NRF.RequesterNFType = "SCSCF"
	}
	if c.CHF.OAuth2.Scope == "" {
		c.CHF.OAuth2.Scope = "nchf-convergedcharging"
	}
	if c.CHF.OAuth2.Enabled && c.CHF.OAuth2.TokenURL == "" && c.CHF.NRF.URI != "" {
		c.CHF.OAuth2.TokenURL = strings.TrimRight(c.CHF.NRF.URI, "/") + "/oauth2/token"
	}
	if c.NF.Name == "" {
		c.NF.Name = c.Diameter.OriginHost
	}
	if c.NF.NodeFunctionality == "" {
		c.NF.NodeFunctionality = "IMS_Node"
	}
	if c.NF.SMSNodeFunctionality == "" {
		c.NF.SMSNodeFunctionality = "SMSF"
	}
	if c.CHF.EventUnits == "" {
		c.CHF.EventUnits = "used"
	}
	if c.CHF.SubscriberID == "" {
		c.CHF.SubscriberID = "msisdn"
	}
	if c.CHF.EmptyGrant == "" {
		c.CHF.EmptyGrant = "requested"
	}
	if c.NF.IMSNodeFunctionality == "" {
		c.NF.IMSNodeFunctionality = "IMS_GWF"
	}
	if c.Sessions.MaxIdle == 0 {
		c.Sessions.MaxIdle = Duration(5 * time.Minute)
	}
	if c.Sessions.Max == 0 {
		c.Sessions.Max = 100000
	}
	if c.Notify.Listen != "" && c.Notify.URI == "" {
		c.Notify.URI = "http://" + c.Notify.Listen
	}
	if c.Log.Level == "" {
		c.Log.Level = "info"
	}
}

// nodeFunctionalities are the TS 32.291 §6.1.6.3.4 NodeFunctionality
// values.
var nodeFunctionalities = map[string]bool{
	"SMF": true, "AMF": true, "SMSF": true, "PGW_C_SMF": true, "CCF": true, "NEF": true, "SGW": true,
	"I_SMF": true, "ePDG": true, "CEF": true, "MnS_Producer": true, "SGSN": true, "V_SMF": true,
	"5G_DDNMF": true, "IMS_Node": true, "EES": true, "PCF": true, "UDM": true, "UPF": true, "AIOTF": true,
	"TSN_AF": true, "TSCTSF": true, "MB_SMF": true, "CHF": true, "GMLC": true, "NWDAF": true,
}

var (
	uuidRE   = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	tokenRE  = regexp.MustCompile(`^[A-Za-z0-9_]+$`)
	digitsRE = regexp.MustCompile(`^[0-9]+$`)
)

// Validate reports every problem at once.
func (c *Config) Validate() error {
	var errs []error
	bad := func(f string, a ...any) { errs = append(errs, fmt.Errorf(f, a...)) }

	d := c.Diameter
	if ap, err := netip.ParseAddrPort(d.Listen); err != nil || !ap.Addr().IsLoopback() || ap.Port() == 0 {
		bad("diameter.listen must be a loopback address:port, got %q", d.Listen)
	}
	if !validIdentity(d.OriginHost) {
		bad("diameter.origin_host must be a host name, got %q", d.OriginHost)
	}
	if !validIdentity(d.OriginRealm) {
		bad("diameter.origin_realm must be a realm name, got %q", d.OriginRealm)
	}
	if len(d.AllowedPeers) == 0 {
		bad("diameter.allowed_peers needs at least one Origin-Host (the S-CSCF)")
	}
	for _, p := range d.AllowedPeers {
		if !validIdentity(p) {
			bad("diameter.allowed_peers: %q is not a host name", p)
		}
	}
	if d.Watchdog.D() < 6*time.Second || d.Watchdog.D() > 10*time.Minute {
		bad("diameter.watchdog must be 6s–10m, got %s", d.Watchdog.D())
	}
	if d.MaxMessageSize < 4096 || d.MaxMessageSize > 1<<24-1 {
		bad("diameter.max_message_size must be 4096–16777215, got %d", d.MaxMessageSize)
	}

	h := c.CHF
	if len(h.APIRoots) > 2 {
		bad("chf.api_roots takes at most two (primary and backup), got %d", len(h.APIRoots))
	}
	if len(h.APIRoots) == 0 && !h.NRF.Enabled {
		bad("chf.api_roots is required unless chf.nrf.enabled is on")
	}
	for _, r := range h.APIRoots {
		if err := checkAPIRoot(r); err != nil {
			bad("chf.api_roots: %v", err)
			continue
		}
		u, _ := url.Parse(r)
		switch {
		case h.Protocol == "h2" && u.Scheme == "http":
			bad("chf.protocol h2 is HTTP/2 over TLS; use h2c (or http1) for %q", r)
		case h.Protocol == "h2c" && u.Scheme == "https":
			bad("chf.protocol h2c is cleartext HTTP/2; use h2 (or http1) for %q", r)
		}
	}
	if !regexp.MustCompile(`^v[0-9]+$`).MatchString(h.APIVersion) {
		bad("chf.api_version must look like v3, got %q", h.APIVersion)
	}
	switch h.Protocol {
	case "", "h2", "h2c", "http1":
	default:
		bad("chf.protocol must be h2, h2c or http1, got %q", h.Protocol)
	}
	if h.Timeout.D() < 100*time.Millisecond || h.Timeout.D() > 30*time.Second {
		bad("chf.timeout must be 100ms–30s, got %s", h.Timeout.D())
	}
	if h.EventUnits != "used" && h.EventUnits != "requested" {
		bad("chf.event_units must be used or requested, got %q", h.EventUnits)
	}
	if h.SubscriberID != "msisdn" && h.SubscriberID != "imsi" {
		bad("chf.subscriber_id must be msisdn or imsi, got %q", h.SubscriberID)
	}
	if h.IMSILookup != "" {
		if u, err := url.Parse(h.IMSILookup); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			bad("chf.imsi_lookup must be an http:// or https:// URL, got %q", h.IMSILookup)
		}
	}
	if h.EmptyGrant != "requested" && h.EmptyGrant != "refused" {
		bad("chf.empty_grant must be requested or refused, got %q", h.EmptyGrant)
	}
	if h.TotalBudget.D() < h.Timeout.D() || h.TotalBudget.D() > 30*time.Second {
		bad("chf.total_budget must be at least chf.timeout and at most 30s, got %s", h.TotalBudget.D())
	}
	if _, err := h.TLS.config(); err != nil {
		bad("chf.tls: %v", err)
	}
	if h.NRF.Enabled {
		if err := checkHTTPURL(h.NRF.URI); err != nil {
			bad("chf.nrf.uri: %v", err)
		}
		if !tokenRE.MatchString(h.NRF.RequesterNFType) {
			bad("chf.nrf.requester_nf_type must be a TS 29.510 NFType such as SCSCF, got %q", h.NRF.RequesterNFType)
		}
	}
	if h.OAuth2.Enabled {
		if h.OAuth2.TokenURL == "" {
			bad("chf.oauth2.token_url is required (or set chf.nrf.uri)")
		} else if err := checkHTTPURL(h.OAuth2.TokenURL); err != nil {
			bad("chf.oauth2.token_url: %v", err)
		}
		if strings.TrimSpace(h.OAuth2.Scope) == "" {
			bad("chf.oauth2.scope must not be empty")
		}
	}
	if h.OAuth2.ClientSecret != "" && h.OAuth2.ClientID == "" {
		bad("chf.oauth2.client_secret needs chf.oauth2.client_id")
	}

	n := c.NF
	if !uuidRE.MatchString(n.InstanceID) {
		bad("nf.instance_id must be a UUID, got %q", n.InstanceID)
	}
	if !nodeFunctionalities[n.NodeFunctionality] {
		bad("nf.node_functionality must be a TS 32.291 NodeFunctionality such as IMS_Node, got %q", n.NodeFunctionality)
	}
	if !nodeFunctionalities[n.SMSNodeFunctionality] {
		bad("nf.sms_node_functionality must be a TS 32.291 NodeFunctionality such as SMSF, got %q", n.SMSNodeFunctionality)
	}
	if !tokenRE.MatchString(n.IMSNodeFunctionality) {
		bad("nf.ims_node_functionality must be a TS 32.291 IMSNodeFunctionality such as IMS_GWF, got %q", n.IMSNodeFunctionality)
	}
	if n.IPv4Address != "" {
		if a, err := netip.ParseAddr(n.IPv4Address); err != nil || !a.Is4() {
			bad("nf.ipv4_address must be an IPv4 address, got %q", n.IPv4Address)
		}
	}
	if (n.PLMN.MCC == "") != (n.PLMN.MNC == "") {
		bad("nf.plmn needs both mcc and mnc")
	} else if n.PLMN.MCC != "" && (len(n.PLMN.MCC) != 3 || !digitsRE.MatchString(n.PLMN.MCC) ||
		len(n.PLMN.MNC) < 2 || len(n.PLMN.MNC) > 3 || !digitsRE.MatchString(n.PLMN.MNC)) {
		bad("nf.plmn: mcc must be 3 digits and mnc 2 or 3, got %q/%q", n.PLMN.MCC, n.PLMN.MNC)
	}

	if c.Sessions.MaxIdle.D() < 30*time.Second {
		bad("sessions.max_idle must be at least 30s, got %s", c.Sessions.MaxIdle.D())
	}
	if c.Sessions.Max < 1 {
		bad("sessions.max must be positive, got %d", c.Sessions.Max)
	}
	if c.State.Dir != "" && (!strings.HasPrefix(c.State.Dir, "/") || strings.Contains(c.State.Dir, "..")) {
		bad("state.dir must be an absolute path, got %q", c.State.Dir)
	}
	if c.State.Records && c.State.Dir == "" {
		bad("state.records needs state.dir")
	}

	if c.Notify.Listen != "" {
		host, port, err := net.SplitHostPort(c.Notify.Listen)
		if a, perr := netip.ParseAddr(host); err != nil || perr != nil || a.IsUnspecified() || port == "" || port == "0" {
			bad("notify.listen must be an explicit address:port, got %q", c.Notify.Listen)
		}
		if err := checkHTTPURL(c.Notify.URI); err != nil {
			bad("notify.uri: %v", err)
		}
	} else if c.Notify.URI != "" {
		bad("notify.uri is set but notify.listen is empty")
	}

	if ap, err := netip.ParseAddrPort(c.HTTP.Listen); err != nil || !ap.Addr().IsLoopback() || ap.Port() == 0 {
		bad("http.listen must be a loopback address:port, got %q", c.HTTP.Listen)
	}
	switch c.Log.Level {
	case "debug", "info", "warn", "error":
	default:
		bad("log.level must be debug, info, warn or error, got %q", c.Log.Level)
	}
	return errors.Join(errs...)
}

func validIdentity(s string) bool {
	if s == "" || len(s) > 255 {
		return false
	}
	for _, r := range s {
		if !(r == '.' || r == '-' || r == '_' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
			return false
		}
	}
	return true
}

func checkHTTPURL(s string) error {
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("%q is not an http:// or https:// URL", s)
	}
	if u.User != nil {
		return fmt.Errorf("%q must not carry credentials", s)
	}
	return nil
}

func checkAPIRoot(s string) error {
	if err := checkHTTPURL(s); err != nil {
		return err
	}
	u, _ := url.Parse(s)
	if u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("%q: an apiRoot has no query or fragment", s)
	}
	return nil
}

// config builds the client TLS configuration.
func (t TLS) config() (*tls.Config, error) {
	cfg := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: t.ServerName}
	if t.CAFile != "" {
		pem, err := os.ReadFile(t.CAFile)
		if err != nil {
			return nil, err
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("%s holds no PEM certificate", t.CAFile)
		}
		cfg.RootCAs = pool
	}
	if (t.CertFile == "") != (t.KeyFile == "") {
		return nil, errors.New("cert_file and key_file go together")
	}
	if t.CertFile != "" {
		pair, err := tls.LoadX509KeyPair(t.CertFile, t.KeyFile)
		if err != nil {
			return nil, err
		}
		cfg.Certificates = []tls.Certificate{pair}
	}
	return cfg, nil
}
