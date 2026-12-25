// Package ims renders and provisions the IMS core: Kamailio P-, I- and
// S-CSCF, pyHSS and rtpengine, following the layout of the reference
// deployment (ADR-0022): one Kamailio instance per role under
// /etc/kamailio_<role>, a static routing script per role plus a generated
// site-parameter include, the HSS and internal roles on 127.0.1.x, and the
// P-CSCF and media on the UE-facing address.
package ims

import (
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strings"
)

// Site is everything the setup wizard asks for.
type Site struct {
	MCC string `json:"mcc" doc:"Mobile country code (3 digits)"`
	MNC string `json:"mnc" doc:"Mobile network code (2 or 3 digits)"`
	// Domain is the IMS home domain; defaults to ims.mnc<MNC>.mcc<MCC>.3gppnetwork.org.
	Domain string `json:"domain" required:"false"`
	// EPCRealm is the packet core's Diameter realm; defaults to epc.mnc<MNC>.mcc<MCC>.3gppnetwork.org.
	EPCRealm string `json:"epc_realm" required:"false"`
	// Domain5GC is the 5G core's domain (TS 23.003 §28); defaults to 5gc.mnc<MNC>.mcc<MCC>.3gppnetwork.org.
	Domain5GC string `json:"domain_5gc" required:"false"`
	// ExtraDomains are additional IMS home domains (homedomains.go): the
	// home domains of the SIMs of other PLMNs this IMS serves. Omitted, the
	// IMS serves the primary domain only.
	ExtraDomains []ExtraDomain `json:"extra_domains,omitempty" required:"false" nullable:"true" maxItems:"3" doc:"Additional home domains: one per further PLMN whose SIMs register here (a SIM without an ISIM domain derives ims.mnc<MNC>.mcc<MCC>.3gppnetwork.org from its IMSI). The same CSCFs, HSS and services serve them; each subscriber's identities are in the home domain of its IMSI's PLMN. Empty: the primary domain only"`

	PCSCF PCSCF   `json:"pcscf"`
	ICSCF SIPRole `json:"icscf"`
	SCSCF SCSCF   `json:"scscf"`
	HSS   HSS     `json:"hss"`
	Media Media   `json:"media"`
	Rx    Rx      `json:"rx"`
	N5    N5      `json:"n5"`
	SMSC  SMSC    `json:"smsc"`
	OCS   OCS     `json:"ocs" required:"false"`
	// Charging is online charging (ADR-0031); omitted, it is off.
	Charging Charging `json:"charging" required:"false"`
	DNS      DNS      `json:"dns" required:"false"`
	// Metrics is the monitoring stack; omitted, the defaults apply.
	Metrics Metrics `json:"metrics" required:"false"`
	// Database tunes the local MariaDB for the IMS; omitted, the defaults apply.
	Database Database `json:"database" required:"false"`
	// PSTN is the PSTN gateway: SIP trunks, DIDs and the test short codes.
	PSTN PSTN `json:"pstn" required:"false"`
	// MMTel is the multimedia telephony application server (TAS, Ut,
	// conference); omitted, it is off.
	MMTel MMTel `json:"mmtel" required:"false"`
	// WiFi is how UEs on Wi-Fi calling are treated; omitted, the defaults
	// apply (no per-call QoS on Wi-Fi, no ePDG check).
	WiFi WiFi `json:"wifi" required:"false"`
	// Video is how video calls are treated (ADR-0038); omitted, video calls
	// pass as the phones negotiate them.
	Video Video `json:"video" required:"false"`
	// MMS is multimedia messaging (ADR-0030); omitted, it is off.
	MMS MMS `json:"mms" required:"false"`

	// uePools are the UE pools declared under Network, set for rendering
	// only (WithUEPools); never saved with the site.
	uePools []string
}

// Database is the MariaDB tuning the IMS needs.
type Database struct {
	// MaxConnections is MariaDB's connection limit. Each Kamailio process
	// keeps its own connection (the P-CSCF alone uses about 110 with ten
	// IPsec port pairs), so MariaDB's default of 151 is too low.
	MaxConnections int `json:"max_connections" doc:"MariaDB connection limit; each Kamailio process holds one connection"`
}

// DefaultMaxConnections is the default MariaDB connection limit.
const DefaultMaxConnections = 1000

// OCS gives an OCS the DNS name ocs.<EPC realm>, for other nodes (such as
// the packet core's SMF) that look it up there. Online charging itself is
// Charging.
type OCS struct {
	IP string `json:"ip"`
}

// DNS is how the IMS names (pcscf.<domain>, hss.<domain>, ...) resolve.
// The configuration refers to names, not addresses, wherever the software
// allows it.
type DNS struct {
	// Mode "bind" (default) serves the IMS and EPC zones from a local BIND
	// server with A, SRV and NAPTR records, the 3GPP way; "hosts" writes the
	// names into a managed block of /etc/hosts instead; "easydns" is the
	// handover: BIND stops, the zones are served by the EasyDNS pair the
	// core owns (Servers), and the resolver points at it.
	Mode string `json:"mode" enum:"bind,hosts,easydns"`
	// Servers are the EasyDNS name servers (ns1, ns2) the resolver asks in
	// mode "easydns"; empty in the other modes.
	Servers []string `json:"servers" required:"false"`
	// ServeIPs are addresses, besides 127.0.0.1, on which BIND answers for
	// the zones (for example so the packet core can use them).
	ServeIPs []string `json:"serve_ips" required:"false"`
	TTL      int      `json:"ttl" doc:"Record TTL in seconds"`
}

// SIPRole is an internal SIP role's address.
type SIPRole struct {
	IP           string `json:"ip"`
	Port         int    `json:"port"`
	DiameterPort int    `json:"diameter_port"`
}

// PCSCF is the UE-facing proxy.
type PCSCF struct {
	IP              string `json:"ip" doc:"Address UEs reach the P-CSCF on (the address the core hands out as P-CSCF)"`
	Port            int    `json:"port"`
	DiameterPort    int    `json:"diameter_port"`
	IPsec           bool   `json:"ipsec"`
	IPsecClientPort int    `json:"ipsec_client_port"`
	IPsecServerPort int    `json:"ipsec_server_port"`
	IPsecMaxConn    int    `json:"ipsec_max_conn"`
	// NATPing is the older on/off form of NATPingMode, kept in step with
	// it (true unless the mode is off). A site saved before the mode
	// existed has only this: on becomes "all", off stays "off".
	NATPing bool `json:"nat_ping" doc:"Older on/off form of nat_ping_mode, kept in step with it (true unless the mode is off)"`
	// NATPingMode: which registered phones the P-CSCF pings with OPTIONS
	// every 30 s (WITH_NATPING): off, auto (only phones registered without
	// IPsec, such as softphones behind NAT) or all.
	NATPingMode         string `json:"nat_ping_mode" required:"false" enum:"off,auto,all" doc:"P-CSCF keepalive OPTIONS to registered phones: off; auto = only phones registered without IPsec (softphones behind NAT); all = every phone (wakes idle phones, costs battery)"`
	TCPProcesses        int    `json:"tcp_processes"`
	RegistrationExpires int    `json:"registration_expires"`
	// CoreIP is the P-CSCF's address towards the packet core for Rx and
	// N5, when that is not the UE-facing IP: the Diameter acceptor and
	// the source of its connection to the PCRF, the N5 notification
	// listener, and the source of its N5 requests to the SCP. Blank uses IP.
	CoreIP string `json:"core_ip,omitempty" required:"false" doc:"Address the P-CSCF uses towards the packet core for Rx (Diameter to the PCRF) and N5 (requests to the SCP, the PCF's notifications); blank uses the P-CSCF address"`
}

// P-CSCF keepalive modes (PCSCF.NATPingMode).
const (
	NATPingOff  = "off"
	NATPingAuto = "auto"
	NATPingAll  = "all"
)

// CoreAddr is the P-CSCF's address towards the packet core (Rx, N5).
func (p PCSCF) CoreAddr() string {
	if p.CoreIP != "" {
		return p.CoreIP
	}
	return p.IP
}

// SCSCF is the serving CSCF.
type SCSCF struct {
	SIPRole
	TCPProcesses int `json:"tcp_processes"`
	// AuthAlgorithm is what the S-CSCF asks the HSS for in the MAR of a
	// REGISTER challenge: HSS-Selected (scheme "Unknown", the HSS picks;
	// pyHSS picks IMS AKA) or AKAv1-MD5. MD5 is not offered: pyHSS answers
	// a Digest-MD5 MAR with the subscriber's K, and the UEs authenticate
	// with IMS AKA anyway.
	AuthAlgorithm string `json:"auth_algorithm" enum:"HSS-Selected,AKAv1-MD5" doc:"Authentication scheme the S-CSCF requests from the HSS for REGISTER challenges: HSS-Selected lets the HSS choose (pyHSS: IMS AKA), AKAv1-MD5 asks for IMS AKA. MD5 is not offered: pyHSS would answer it with the subscriber's secret key K."`
	// AllowAKAv2 lets a phone whose REGISTER asks for Digest AKAv2-MD5
	// (RFC 4169) be challenged with it: the S-CSCF asks pyHSS for a
	// Digest-AKAv2-MD5 vector (EasyIMS pyHSS patch 0007) instead of
	// refusing the REGISTER with 403. Some Samsung phones register this
	// way when they don't set up IPsec. Every other phone keeps
	// AuthAlgorithm. On by default.
	AllowAKAv2 bool   `json:"allow_akav2" doc:"Accept phones that ask for Digest AKAv2-MD5 (RFC 4169): the S-CSCF challenges them with AKAv2-MD5 instead of refusing the REGISTER with 403. Same SIM keys as IMS AKA; the password also covers the session keys. Some Samsung phones use it when they don't set up IPsec. Phones that ask for AKAv1-MD5 or name no algorithm are not affected"`
	ASIP       string `json:"as_ip" doc:"Telephony application server (TAS) address: published as tas.<domain> (A and SIP SRV records) for the iFCs that name it, and labelled in the SIP trace. Nothing is sent there unless a subscriber's iFC names it. Empty when there is none"`
	ASPort     int    `json:"as_port"`
}

// HSS is pyHSS.
type HSS struct {
	IP           string `json:"ip"`
	DiameterPort int    `json:"diameter_port"`
}

// Media is rtpengine.
type Media struct {
	IP string `json:"ip" doc:"Media address used towards UEs"`
	// AdvertisedIP is the address put in SDP when the media address is
	// behind NAT (rtpengine's "interface = local!advertised").
	AdvertisedIP string `json:"advertised_ip,omitempty" required:"false" doc:"Public address advertised in SDP when the media address is behind NAT; blank advertises the media address"`
	PortMin      int    `json:"port_min"`
	PortMax      int    `json:"port_max"`
	TOS          int    `json:"tos"`
}

// Rx is the Diameter Rx interface to the PCRF (4G QoS for voice bearers).
type Rx struct {
	Enabled bool `json:"enabled"`
	// PeerFQDN is the PCRF (or DRA) the P-CSCF connects to.
	PeerFQDN string `json:"peer_fqdn"`
	PeerIP   string `json:"peer_ip" doc:"Address of the PCRF/DRA (written to /etc/hosts)"`
	Port     int    `json:"port"`
	// Realm is the PCRF's Diameter realm (Destination-Realm of Rx requests);
	// defaults to the EPC realm. Open5GS's sample configuration uses "localdomain".
	Realm string `json:"realm" required:"false"`
}

// N5 is the HTTP/2 N5 interface to the PCF (5G QoS), via an SCP.
type N5 struct {
	Enabled bool   `json:"enabled"`
	SCPIP   string `json:"scp_ip"`
	// PCFIP is optional: it gives the PCF a DNS name and lets the PCF's
	// own address through the firewall. The PCF sends its notifications
	// straight to BindPort, not through the SCP, so set it when the PCF is
	// not on the SCP's address.
	PCFIP   string `json:"pcf_ip" required:"false" doc:"The PCF's address, when not the SCP's: publishes pcf.<5GC domain> and lets its notifications through the firewall"`
	SCPPort int    `json:"scp_port"`
	// BindPort is where the P-CSCF listens (HTTP/2 without TLS, on its SIP
	// address) for the PCF's notifications: {notifUri}/terminate and
	// {notifUri}/notify (TS 29.514 5.5.1).
	BindPort int `json:"bind_port" doc:"TCP port on the P-CSCF's address for the PCF's notifications (HTTP/2, no TLS)"`
	// QoSRefAudio and QoSRefVideo are the qosReference sent per media
	// component. Blank leaves it out, so the PCF maps by media type; a
	// value must exist in the PCF's qos_profiles or it answers 403.
	QoSRefAudio string `json:"qos_reference_audio" required:"false"`
	QoSRefVideo string `json:"qos_reference_video" required:"false"`
	// RegistrationSession makes the P-CSCF create an application session
	// for the IMS signalling of each UE that registers (TS 29.514 4.2.6.7
	// and B.4, B.12): it subscribes to the loss of the signalling path and
	// access type changes, and the PCF tells it when the PDU session ends.
	// It carries no media, so the PCF installs no PCC rule and the RAN sees
	// no PDU session modification (Open5GS 2.8: the ims DNN's default
	// 5QI 5, ARP 1 already serves signalling). Kept over re-registrations,
	// deleted at de-registration or when the registration expires. With Rx
	// on as well, only UEs on NR use it (Rx covers LTE).
	RegistrationSession bool `json:"registration_session" required:"false" doc:"Create an N5 application session for each registered UE's IMS signalling (no media, no QoS flow change); default on"`
}

// Defaults returns a site with the reference layout. The UE-facing
// address is left empty: it must be chosen (no hardcoded addresses).
func Defaults() Site {
	return Site{
		MCC: "001", MNC: "01",
		PCSCF: PCSCF{Port: 5060, DiameterPort: 3871, IPsec: true, IPsecClientPort: 5100, IPsecServerPort: 6100, IPsecMaxConn: 10,
			NATPing: true, NATPingMode: NATPingAuto, TCPProcesses: 8, RegistrationExpires: 7200},
		ICSCF: SIPRole{IP: "127.0.1.1", Port: 4060, DiameterPort: 3869},
		SCSCF: SCSCF{SIPRole: SIPRole{IP: "127.0.1.2", Port: 6060, DiameterPort: 3870}, TCPProcesses: 3, AuthAlgorithm: "HSS-Selected", AllowAKAv2: true,
			ASPort: 5060},
		HSS:      HSS{IP: "127.0.1.3", DiameterPort: 3868},
		Media:    Media{PortMin: 20000, PortMax: 30000, TOS: 184},
		Rx:       Rx{Enabled: true, Port: 3868},
		N5:       N5{Enabled: false, SCPPort: 7777, BindPort: 7777, RegistrationSession: true},
		SMSC:     DefaultSMSC(),
		DNS:      DNS{Mode: "bind", ServeIPs: []string{}, TTL: 3600},
		Database: Database{MaxConnections: DefaultMaxConnections},
		Metrics:  DefaultMetrics(),
		PSTN:     DefaultPSTN(),
		MMTel:    DefaultMMTel(),
		WiFi:     DefaultWiFi(),
		Charging: DefaultCharging(),
		MMS:      DefaultMMS(),
	}
}

// Normalize fills derived values.
func (s *Site) Normalize() {
	s.MCC = strings.TrimSpace(s.MCC)
	s.MNC = strings.TrimSpace(s.MNC)
	mnc3 := s.MNC
	if len(mnc3) == 2 {
		mnc3 = "0" + mnc3
	}
	if s.Domain == "" && s.MCC != "" && s.MNC != "" {
		s.Domain = fmt.Sprintf("ims.mnc%s.mcc%s.3gppnetwork.org", mnc3, s.MCC)
	}
	if s.EPCRealm == "" && s.MCC != "" && s.MNC != "" {
		s.EPCRealm = fmt.Sprintf("epc.mnc%s.mcc%s.3gppnetwork.org", mnc3, s.MCC)
	}
	if s.Domain5GC == "" && s.MCC != "" && s.MNC != "" {
		s.Domain5GC = fmt.Sprintf("5gc.mnc%s.mcc%s.3gppnetwork.org", mnc3, s.MCC)
	}
	s.Domain5GC = strings.ToLower(strings.TrimSpace(s.Domain5GC))
	s.Domain = strings.ToLower(strings.TrimSpace(s.Domain))
	s.EPCRealm = strings.ToLower(strings.TrimSpace(s.EPCRealm))
	s.normalizeExtraDomains()
	if s.Rx.PeerFQDN == "" && s.EPCRealm != "" {
		s.Rx.PeerFQDN = "pcrf." + s.EPCRealm
	}
	if s.DNS.Mode == "" {
		s.DNS.Mode = "bind"
	}
	s.PCSCF.NATPingMode = strings.ToLower(strings.TrimSpace(s.PCSCF.NATPingMode))
	if s.PCSCF.NATPingMode == "" {
		s.PCSCF.NATPingMode = NATPingOff
		if s.PCSCF.NATPing {
			s.PCSCF.NATPingMode = NATPingAll
		}
	}
	s.PCSCF.NATPing = s.PCSCF.NATPingMode != NATPingOff
	if s.DNS.ServeIPs == nil {
		s.DNS.ServeIPs = []string{}
	}
	if s.DNS.Servers == nil {
		s.DNS.Servers = []string{}
	}
	if s.Database.MaxConnections == 0 {
		s.Database.MaxConnections = DefaultMaxConnections
	}
	if s.DNS.TTL == 0 {
		s.DNS.TTL = 3600
	}
	s.Rx.Realm = strings.ToLower(strings.TrimSpace(s.Rx.Realm))
	if s.Rx.Realm == "" {
		s.Rx.Realm = s.EPCRealm
	}
	s.Rx.PeerFQDN = strings.ToLower(strings.TrimSpace(s.Rx.PeerFQDN))
	if s.Media.IP == "" {
		s.Media.IP = s.PCSCF.IP
	}
	s.Metrics.normalize()
	s.PSTN.normalize()
	s.SMSC.normalize(s.PSTN.Numbering.CountryCode)
	s.MMTel.normalize(s)
	s.MMS.normalize()
	s.WiFi.normalize()
	s.Video.normalize()
	s.Charging.normalize(*s)
}

var (
	digitsRe = regexp.MustCompile(`^[0-9]+$`)
	qosRefRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	fqdnRe   = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]{0,61}[a-z0-9]$`)
	// realmRe also accepts single-label realms such as "localdomain".
	realmRe = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)*[a-z][a-z0-9-]{0,61}[a-z0-9]$`)
)

// Validate checks the site; every problem is reported.
func (s Site) Validate() error {
	var errs []error
	bad := func(f string, a ...any) { errs = append(errs, fmt.Errorf(f, a...)) }
	if len(s.MCC) != 3 || !digitsRe.MatchString(s.MCC) {
		bad("MCC must be 3 digits")
	}
	if (len(s.MNC) != 2 && len(s.MNC) != 3) || !digitsRe.MatchString(s.MNC) {
		bad("MNC must be 2 or 3 digits")
	}
	if !fqdnRe.MatchString(s.Domain) {
		bad("IMS domain %q is not a valid domain name", s.Domain)
	}
	if !fqdnRe.MatchString(s.EPCRealm) {
		bad("EPC realm %q is not a valid domain name", s.EPCRealm)
	}
	if !fqdnRe.MatchString(s.Domain5GC) {
		bad("5GC domain %q is not a valid domain name", s.Domain5GC)
	}
	ip := func(name, v string, required bool) {
		if v == "" {
			if required {
				bad("%s address is required", name)
			}
			return
		}
		a, err := netip.ParseAddr(v)
		if err != nil {
			bad("%s address %q is not an IP address", name, v)
			return
		}
		if a.IsUnspecified() {
			bad("%s address can't be %s (wildcard binds aren't used)", name, v)
		}
	}
	port := func(name string, p int) {
		if p < 1 || p > 65535 {
			bad("%s port %d is out of range", name, p)
		}
	}
	ip("P-CSCF", s.PCSCF.IP, true)
	ip("P-CSCF core-facing", s.PCSCF.CoreIP, false)
	ip("Media", s.Media.IP, true)
	if s.Media.AdvertisedIP != "" {
		if a, err := netip.ParseAddr(s.Media.AdvertisedIP); err != nil || a.IsLoopback() || a.IsUnspecified() {
			bad("media advertised address %q must be a real address, not loopback", s.Media.AdvertisedIP)
		}
	}
	ip("I-CSCF", s.ICSCF.IP, true)
	ip("S-CSCF", s.SCSCF.IP, true)
	ip("HSS", s.HSS.IP, true)
	// The CSCFs run on IPv4 only for now. The listen lines and the TCP
	// source address follow the address family, but the P-CSCF's IPsec
	// listener and its Rx and N5 addresses take IPv4. Refused here rather
	// than rendered into a configuration that doesn't start or half works.
	v4 := func(name, v string) {
		if a, err := netip.ParseAddr(v); err == nil && a.Is6() && !a.Is4In6() {
			bad("%s address %s is IPv6, which EasyIMS doesn't support yet: the CSCFs listen on IPv4 only. Use an IPv4 address (and keep the IMS APN IPv4-only)", name, v)
		}
	}
	v4("P-CSCF", s.PCSCF.IP)
	v4("P-CSCF core-facing", s.PCSCF.CoreIP)
	v4("I-CSCF", s.ICSCF.IP)
	v4("S-CSCF", s.SCSCF.IP)
	port("P-CSCF SIP", s.PCSCF.Port)
	port("P-CSCF Diameter", s.PCSCF.DiameterPort)
	port("I-CSCF SIP", s.ICSCF.Port)
	port("I-CSCF Diameter", s.ICSCF.DiameterPort)
	port("S-CSCF SIP", s.SCSCF.Port)
	port("S-CSCF Diameter", s.SCSCF.DiameterPort)
	port("HSS Diameter", s.HSS.DiameterPort)
	if s.PCSCF.IPsec {
		port("IPsec client", s.PCSCF.IPsecClientPort)
		port("IPsec server", s.PCSCF.IPsecServerPort)
		switch s.PCSCF.NATPingMode {
		case "", NATPingOff, NATPingAuto, NATPingAll:
		default:
			return fmt.Errorf("pcscf.nat_ping_mode must be off, auto or all")
		}
		if s.PCSCF.IPsecMaxConn < 1 || s.PCSCF.IPsecMaxConn > 1000 {
			bad("IPsec connections must be 1–1000")
		}
	}
	if s.PCSCF.TCPProcesses < 1 || s.PCSCF.TCPProcesses > 64 || s.SCSCF.TCPProcesses < 1 || s.SCSCF.TCPProcesses > 64 {
		bad("TCP processes must be 1–64")
	}
	if s.PCSCF.RegistrationExpires < 60 || s.PCSCF.RegistrationExpires > 604800 {
		bad("registration expiry must be 60–604800 seconds")
	}
	if s.Media.PortMin < 1024 || s.Media.PortMax > 65535 || s.Media.PortMin >= s.Media.PortMax {
		bad("media port range %d–%d is invalid", s.Media.PortMin, s.Media.PortMax)
	}
	if s.Media.TOS < 0 || s.Media.TOS > 255 {
		bad("TOS must be 0–255")
	}
	switch s.SCSCF.AuthAlgorithm {
	case "HSS-Selected", "AKAv1-MD5":
	case "MD5":
		bad("authentication algorithm MD5 is not supported: pyHSS would answer it with the subscriber's secret key K; use HSS-Selected or AKAv1-MD5 (IMS AKA)")
	default:
		bad("authentication algorithm %q is not supported", s.SCSCF.AuthAlgorithm)
	}
	if s.Rx.Enabled {
		if !fqdnRe.MatchString(s.Rx.PeerFQDN) {
			bad("Rx peer %q is not a valid host name", s.Rx.PeerFQDN)
		}
		if !realmRe.MatchString(s.Rx.Realm) {
			bad("PCRF realm %q is not a valid realm", s.Rx.Realm)
		}
		ip("PCRF", s.Rx.PeerIP, true)
		port("PCRF Diameter", s.Rx.Port)
	}
	if s.N5.Enabled {
		ip("SCP", s.N5.SCPIP, true)
		ip("PCF", s.N5.PCFIP, false)
		port("SCP", s.N5.SCPPort)
		port("N5 bind", s.N5.BindPort)
		for _, r := range []struct{ name, v string }{{"audio", s.N5.QoSRefAudio}, {"video", s.N5.QoSRefVideo}} {
			if r.v != "" && !qosRefRe.MatchString(r.v) {
				bad("the N5 %s QoS reference may only use letters, digits, '.', '_' and '-' (64 at most)", r.name)
			}
		}
	}
	switch s.DNS.Mode {
	case "bind", "hosts":
	case "easydns":
		if len(s.DNS.Servers) == 0 {
			bad("DNS mode easydns needs the EasyDNS name server addresses")
		}
	default:
		bad("DNS mode %q is not supported", s.DNS.Mode)
	}
	for _, a := range s.DNS.Servers {
		ip("DNS server", a, true)
	}
	for _, a := range s.DNS.ServeIPs {
		ip("DNS", a, true)
		if a == "127.0.0.1" || a == "::1" {
			bad("DNS always answers on %s; list only other addresses", a)
		}
	}
	if s.Database.MaxConnections < 200 || s.Database.MaxConnections > 100000 {
		bad("the database connection limit must be 200–100000")
	}
	if s.DNS.TTL < 60 || s.DNS.TTL > 604800 {
		bad("DNS TTL must be 60–604800 seconds")
	}
	if s.Domain == s.EPCRealm || s.Domain == s.Domain5GC || s.EPCRealm == s.Domain5GC {
		bad("the IMS domain, the EPC realm and the 5GC domain must differ")
	}
	errs = append(errs, s.validateExtraDomains()...)
	ip("Charging (OCS)", s.OCS.IP, false)
	if s.SCSCF.ASIP != "" {
		ip("Application server", s.SCSCF.ASIP, true)
		port("Application server", s.SCSCF.ASPort)
	}
	errs = append(errs, s.Metrics.validate()...)
	errs = append(errs, s.PSTN.validate(s)...)
	errs = append(errs, s.SMSC.validate(s)...)
	errs = append(errs, s.MMTel.validate(s)...)
	errs = append(errs, s.Video.validate()...)
	errs = append(errs, s.MMS.validate(s)...)
	errs = append(errs, s.WiFi.validate()...)
	errs = append(errs, s.Charging.validate(s)...)
	if err := validatePools(s.uePools); err != nil {
		errs = append(errs, err)
	}
	if s.MMTel.Enabled && s.SCSCF.ASIP != "" {
		bad("the built-in MMTel application server replaces the external one: clear the application server address")
	}
	if s.ASPortsClash() {
		bad("two services use the same address and port")
	}
	return errors.Join(errs...)
}

// ASPortsClash reports duplicate ip:port pairs among the SIP and Diameter
// listeners EasyIMS creates.
func (s Site) ASPortsClash() bool {
	seen := map[string]bool{}
	for _, ep := range append([]string{
		fmt.Sprintf("%s:%d", s.PCSCF.IP, s.PCSCF.Port),
		fmt.Sprintf("%s:%d/d", s.PCSCF.CoreAddr(), s.PCSCF.DiameterPort),
		fmt.Sprintf("%s:%d", s.ICSCF.IP, s.ICSCF.Port),
		fmt.Sprintf("%s:%d/d", s.ICSCF.IP, s.ICSCF.DiameterPort),
		fmt.Sprintf("%s:%d", s.SCSCF.IP, s.SCSCF.Port),
		fmt.Sprintf("%s:%d/d", s.SCSCF.IP, s.SCSCF.DiameterPort),
		fmt.Sprintf("%s:%d/d", s.HSS.IP, s.HSS.DiameterPort),
		pstnEndpoint(s),
		tasEndpoint(s),
		confEndpoint(s),
		voicemailSIP(s),
		asEndpoint(s),
	}, append(smscEndpoints(s), chargingEndpoints(s)...)...) {
		if ep == "" {
			continue
		}
		k := strings.TrimSuffix(ep, "/d")
		if seen[k] {
			return true
		}
		seen[k] = true
	}
	if !s.Metrics.Enabled {
		return false
	}
	// The metrics endpoints are TCP listeners on 127.0.0.1.
	for _, ep := range s.Metrics.endpoints() {
		k := fmt.Sprintf("%s:%d", metricsAddr, ep.port)
		if seen[k] {
			return true
		}
		seen[k] = true
	}
	return false
}

// asEndpoint is the application server's SIP address, when there is one.
func asEndpoint(s Site) string {
	if s.SCSCF.ASIP == "" {
		return ""
	}
	return fmt.Sprintf("%s:%d", s.SCSCF.ASIP, s.SCSCF.ASPort)
}

// pstnEndpoint is the gateway's IMS-side SIP listener, when it runs.
func pstnEndpoint(s Site) string {
	if !s.PSTN.Enabled {
		return ""
	}
	return fmt.Sprintf("%s:%d", s.PSTN.IP, s.PSTN.Port)
}

// Problems lists validation problems, one per entry.
func (s Site) Problems() []string {
	err := s.Validate()
	if err == nil {
		return []string{}
	}
	return strings.Split(err.Error(), "\n")
}
