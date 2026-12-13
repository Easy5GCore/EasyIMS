package ims

import (
	"fmt"
	"net/netip"
	"regexp"
	"strconv"
	"strings"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

// SMS over IMS (ADR-0027). The S-CSCF relays every SIP MESSAGE carrying
// application/vnd.3gpp.sms to the SMSC. EasyIMS's own SMSC is VectorCore
// SMSC, built and installed with EasyIMS (packaging/vectorcore-smsc) and
// configured from the site; an SMSC elsewhere can be used instead.

const (
	smscComponent = "smsc"
	smscDir       = "/etc/vectorcore-smsc/"
	// SMSCConfig is the built-in SMSC's configuration file.
	SMSCConfig = smscDir + "smsc.yaml"
	// SMSCUnit is the built-in SMSC's systemd unit.
	SMSCUnit     = "vectorcore-smsc.service"
	smscUnitFile = "/etc/systemd/system/" + SMSCUnit
	// SMSCBinary is where the installer puts the SMSC.
	SMSCBinary = "/usr/lib/easyims/bin/vectorcore-smsc"
	// SMSCDatabase is the SMSC's SQLite database (StateDirectory).
	SMSCDatabase = "/var/lib/vectorcore-smsc/smsc.db"
	// SMSCAPIAddr is where the SMSC's REST API and metrics listen. The API
	// has no authentication: it never leaves loopback, and only EasyIMS
	// uses it.
	SMSCAPIAddr = "127.0.0.1"

	SMSCModeBuiltin  = "builtin"
	SMSCModeExternal = "external"
)

// SMSC is SMS over IMS: the SMSC the S-CSCF relays SMS to, and the
// built-in SMSC's settings.
type SMSC struct {
	Enabled bool `json:"enabled" doc:"SMS over IMS: the S-CSCF relays SMS (SIP MESSAGE with application/vnd.3gpp.sms) to the SMSC"`
	// Mode is "builtin" (EasyIMS's SMSC on this host) or "external".
	Mode string `json:"mode" required:"false" enum:"builtin,external" doc:"builtin runs EasyIMS's SMSC on this host; external relays SMS to an SMSC elsewhere"`
	IP   string `json:"ip" doc:"SMSC SIP address (smsc.<domain>); a loopback address such as 127.0.1.5 for the built-in SMSC"`
	Port int    `json:"port"`

	// The rest applies to the built-in SMSC only.
	Transport string `json:"transport" required:"false" enum:"udp,tcp" doc:"SIP transport the SMSC listens on"`
	// SCAddress is the service centre's own number (E.164 with "+"): RP-OA
	// of the messages it delivers, and the number to put in SIMs' SMSP.
	SCAddress string `json:"sc_address" required:"false" doc:"Service centre address, E.164 with +; blank: +<country code>5550000000"`
	// QueueHours is how long an undelivered message waits before it expires.
	QueueHours int `json:"queue_hours" required:"false" doc:"Hours an undelivered message waits before it expires (1–8760)"`
	// RetentionDays is how long finished messages (text included) are kept;
	// 0 keeps them.
	RetentionDays int `json:"retention_days" required:"false" doc:"Days finished messages, text included, are kept; 0 keeps them"`
	APIPort       int `json:"api_port" required:"false" doc:"Port of the SMSC's API and metrics on 127.0.0.1"`
	SMPPPort      int `json:"smpp_port" required:"false" doc:"SMPP server port on 127.0.0.1 (EasyIMS's test messages use it)"`
	// SMPPMaxConnections, SMPPEnquireLink and SMPPResponseTimeout tune
	// the SMPP server.
	SMPPMaxConnections  int    `json:"smpp_max_connections" required:"false" doc:"Most SMPP sessions at once"`
	SMPPEnquireLink     int    `json:"smpp_enquire_link" required:"false" doc:"Seconds between SMPP enquire_link keep-alives"`
	SMPPResponseTimeout int    `json:"smpp_response_timeout" required:"false" doc:"Seconds to wait for an SMPP response"`
	DiameterPort        int    `json:"diameter_port" required:"false" doc:"Diameter listener on the SMSC address (no peers are configured)"`
	LogLevel            string `json:"log_level" required:"false" enum:"debug,info,warn,error"`
	// AcceptContact and the two Request-Disposition values go on the
	// MESSAGEs the SMSC sends towards UEs (TS 24.341).
	AcceptContact            string `json:"accept_contact" required:"false" doc:"Accept-Contact of MT MESSAGEs and submit reports; blank sends none"`
	MTRequestDisposition     string `json:"mt_request_disposition" required:"false" enum:"no-fork,fork" doc:"Request-Disposition of MT MESSAGEs"`
	ReportRequestDisposition string `json:"report_request_disposition" required:"false" enum:"no-fork,fork" doc:"Request-Disposition of submit reports (RP-ACK/RP-ERROR)"`
}

// defaultSMSRetentionDays is how long finished messages are kept unless
// the operator chooses otherwise (ADR-0027 decision 3).
const defaultSMSRetentionDays = 30

// smsAcceptContact is the Accept-Contact TS 24.341 §5.3.3.4.2 and
// §5.3.3.4.3 require on MESSAGEs to a UE: +g.3gpp.smsip, explicit and
// require (RFC 3841).
const smsAcceptContact = "*;+g.3gpp.smsip;require;explicit"

// DefaultSMSC is SMS over IMS as installed: on, with the built-in SMSC.
// A blank Accept-Contact is the operator's choice to send none, so the
// default is set here rather than in normalize.
func DefaultSMSC() SMSC {
	c := SMSC{Enabled: true, Mode: SMSCModeBuiltin, RetentionDays: defaultSMSRetentionDays, AcceptContact: smsAcceptContact}
	c.normalize("1")
	return c
}

// Builtin says whether the built-in SMSC runs.
func (c SMSC) Builtin() bool { return c.Enabled && c.Mode == SMSCModeBuiltin }

func (c *SMSC) normalize(countryCode string) {
	c.Mode = strings.TrimSpace(c.Mode)
	if c.Mode == "" {
		c.Mode = SMSCModeBuiltin
	}
	if c.IP == "" {
		c.IP = "127.0.1.5"
	}
	if c.Port == 0 {
		c.Port = 5060
	}
	if c.Transport == "" {
		c.Transport = "udp"
	}
	c.SCAddress = strings.ReplaceAll(strings.TrimSpace(c.SCAddress), " ", "")
	if c.SCAddress == "" {
		cc := strings.TrimPrefix(strings.TrimSpace(countryCode), "+")
		if cc == "" {
			cc = "1"
		}
		c.SCAddress = "+" + cc + "5550000000"
	}
	if c.QueueHours == 0 {
		c.QueueHours = 168
	}
	def := func(p *int, v int) {
		if *p == 0 {
			*p = v
		}
	}
	def(&c.APIPort, 8092)
	def(&c.SMPPPort, 2775)
	def(&c.SMPPMaxConnections, 50)
	def(&c.SMPPEnquireLink, 30)
	def(&c.SMPPResponseTimeout, 10)
	def(&c.DiameterPort, 3868)
	if c.LogLevel == "" {
		c.LogLevel = "info"
	}
	if c.MTRequestDisposition == "" {
		c.MTRequestDisposition = "no-fork"
	}
	// TS 24.341: no-fork for a short message (§5.3.3.4.2), fork for a
	// submit report (§5.3.3.4.3).
	if c.ReportRequestDisposition == "" {
		c.ReportRequestDisposition = "fork"
	}
}

var (
	e164Re = regexp.MustCompile(`^\+[1-9][0-9]{4,14}$`)
	// acceptContactRe keeps the value to one header line of feature tags.
	acceptContactRe = regexp.MustCompile(`^[A-Za-z0-9*;+.=" _<>:/-]{0,200}$`)
)

func (c SMSC) validate(s Site) []error {
	var errs []error
	bad := func(f string, a ...any) { errs = append(errs, fmt.Errorf("SMS: "+f, a...)) }
	if !c.Enabled {
		return nil
	}
	a, err := netip.ParseAddr(c.IP)
	switch {
	case err != nil:
		bad("SMSC address %q is not an IP address", c.IP)
	case a.IsUnspecified():
		bad("SMSC address can't be %s", c.IP)
	case c.Mode == SMSCModeBuiltin && !a.IsLoopback():
		bad("the built-in SMSC's address %q must be a loopback address such as 127.0.1.5", c.IP)
	}
	if c.Port < 1 || c.Port > 65535 {
		bad("SMSC port %d is out of range", c.Port)
	}
	switch c.Mode {
	case SMSCModeBuiltin, SMSCModeExternal:
	default:
		bad("mode %q must be builtin or external", c.Mode)
	}
	if c.Mode != SMSCModeBuiltin {
		return errs
	}
	if c.Transport != "udp" && c.Transport != "tcp" {
		bad("transport %q must be udp or tcp", c.Transport)
	}
	if !e164Re.MatchString(c.SCAddress) {
		bad("service centre address %q must be an E.164 number with +, such as +15550000000", c.SCAddress)
	}
	if c.QueueHours < 1 || c.QueueHours > 8760 {
		bad("queue lifetime must be 1–8760 hours")
	}
	if c.RetentionDays < 0 || c.RetentionDays > 3650 {
		bad("retention must be 0–3650 days")
	}
	ports := map[string]int{"API": c.APIPort, "SMPP": c.SMPPPort, "Diameter": c.DiameterPort}
	for _, n := range []string{"API", "SMPP", "Diameter"} {
		if p := ports[n]; p < 1024 || p > 65535 {
			bad("%s port %d must be 1024–65535", n, p)
		}
	}
	if c.APIPort == c.SMPPPort {
		bad("the API and SMPP ports must differ")
	}
	for _, p := range reservedLoopbackTCP {
		if c.APIPort == p || c.SMPPPort == p {
			bad("port %d on 127.0.0.1 is used by another service", p)
		}
	}
	if s.Metrics.Enabled {
		for _, ep := range s.Metrics.endpoints() {
			if c.APIPort == ep.port || c.SMPPPort == ep.port {
				bad("port %d on 127.0.0.1 is used by %s", ep.port, ep.name)
			}
		}
	}
	if c.SMPPMaxConnections < 1 || c.SMPPMaxConnections > 10000 {
		bad("SMPP connections must be 1–10000")
	}
	if c.SMPPEnquireLink < 5 || c.SMPPEnquireLink > 3600 {
		bad("SMPP enquire_link interval must be 5–3600 seconds")
	}
	if c.SMPPResponseTimeout < 1 || c.SMPPResponseTimeout > 300 {
		bad("SMPP response timeout must be 1–300 seconds")
	}
	switch c.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		bad("log level %q must be debug, info, warn or error", c.LogLevel)
	}
	if !acceptContactRe.MatchString(c.AcceptContact) {
		bad("Accept-Contact %q has characters a header value can't have", c.AcceptContact)
	}
	for n, v := range map[string]string{"MT": c.MTRequestDisposition, "submit report": c.ReportRequestDisposition} {
		if v != "no-fork" && v != "fork" {
			bad("%s Request-Disposition %q must be no-fork or fork", n, v)
		}
	}
	return errs
}

// smscSlots are the SMSC's listeners on the Service addresses page. They
// are all on loopback; the addresses and ports are set on the SMS page.
func smscSlots(s Site) []BindingSlot {
	c := s.SMSC
	if !c.Builtin() {
		return nil // an external SMSC listens elsewhere
	}
	const comp = "SMSC (VectorCore SMSC)"
	note := "Loopback only; change it on the SMS page."
	return []BindingSlot{
		{ID: "smsc", Component: comp, Purpose: "SMS and third-party REGISTER from the S-CSCF (smsc." + s.Domain + ")", Face: FaceInternal,
			Address: c.IP, Port: c.Port, Ports: strconv.Itoa(c.Port), Proto: c.Transport, Active: true, Note: note},
		{ID: "smsc.diameter", Component: comp, Purpose: "Diameter (always listens; no peers)", Face: FaceInternal,
			Address: c.IP, Port: c.DiameterPort, Ports: strconv.Itoa(c.DiameterPort), Proto: "tcp", Follows: "smsc", Active: true, Note: note},
		{ID: "smsc.api", Component: comp, Purpose: "API and metrics (EasyIMS, Prometheus); no authentication", Face: FaceInternal,
			Address: SMSCAPIAddr, Port: c.APIPort, Ports: strconv.Itoa(c.APIPort), Proto: "tcp", Active: true, Note: note},
		{ID: "smsc.smpp", Component: comp, Purpose: "SMPP server (EasyIMS's test messages)", Face: FaceInternal,
			Address: SMSCAPIAddr, Port: c.SMPPPort, Ports: strconv.Itoa(c.SMPPPort), Proto: "tcp", Active: true, Note: note},
	}
}

// smscEndpoints are the SMSC's SIP and Diameter listeners, for the clash
// check; none while SMS is off (the S-CSCF only sends to an external SMSC).
func smscEndpoints(s Site) []string {
	if !s.SMSC.Builtin() {
		return nil
	}
	return []string{
		fmt.Sprintf("%s:%d", s.SMSC.IP, s.SMSC.Port),
		fmt.Sprintf("%s:%d/d", s.SMSC.IP, s.SMSC.DiameterPort),
	}
}

// smscFiles renders the built-in SMSC's configuration and unit; none
// while it does not run (the unit is then stopped and disabled).
func smscFiles(s Site) []File {
	if !s.SMSC.Builtin() {
		return nil
	}
	return []File{
		{Path: SMSCConfig, Component: smscComponent, Content: smscYAML(s), Mode: 0o640, Owner: "root", Group: "vectorcore-smsc"},
		{Path: smscUnitFile, Component: smscComponent, Content: smscUnit, Mode: 0o644, Owner: "root", Group: "root", Unit: true},
	}
}

// yq quotes a YAML scalar.
func yq(v string) string { return strconv.Quote(v) }

func smscYAML(s Site) string {
	c := s.SMSC
	n := s.PSTN.Numbering
	fqdn := "smsc." + s.Domain
	var b strings.Builder
	w := func(f string, a ...any) { fmt.Fprintf(&b, f+"\n", a...) }
	w("# Generated by EasyIMS (SMS). Edit in SMS → Settings, or here in Advanced mode:")
	w("# EasyIMS keeps your edits when it can merge them. Keys: VectorCore SMSC's")
	w("# config/smsc.yaml; EasyIMS's build adds smsc.retention.")
	w("smsc:")
	w("  address: %s", yq(c.SCAddress))
	w("  max_queue_lifetime: %dh", c.QueueHours)
	w("  retention: %dh", c.RetentionDays*24)
	w("  sgd_sc_address_encoding: tbcd")
	w("  sgd_msisdn_encoding: tbcd")
	w("  sh_msisdn_encoding: tbcd")
	w("")
	w("# The PSTN numbering plan: national numbers become international.")
	w("numbering:")
	w("  default_country_code: %s", yq(n.CountryCode))
	w("  local_national_length: %d", n.NationalLength)
	w("")
	w("smpp:")
	w("  server:")
	w("    address: %s", yq(SMSCAPIAddr))
	w("    port: %d", c.SMPPPort)
	w("    max_connections: %d", c.SMPPMaxConnections)
	w("    enquire_link_interval: %ds", c.SMPPEnquireLink)
	w("    response_timeout: %ds", c.SMPPResponseTimeout)
	w("")
	w("# ISC towards the S-CSCF: third-party REGISTER in, SMS both ways.")
	w("sip:")
	w("  address: %s", yq(c.IP))
	w("  port: %d", c.Port)
	w("  fqdn: %s", yq(fqdn))
	w("  transport: %s", c.Transport)
	w("  isc:")
	w("    accept_contact: %s", yq(c.AcceptContact))
	w("    mt_request_disposition: %s", yq(c.MTRequestDisposition))
	w("    submit_report_request_disposition: %s", yq(c.ReportRequestDisposition))
	w("")
	w("# Always listens; no peers are configured (no Sh, S6c or SGd).")
	w("diameter:")
	w("  address: %s", yq(c.IP))
	w("  port: %d", c.DiameterPort)
	w("  transport: tcp")
	w("  local_fqdn: %s", yq(fqdn))
	w("  local_realm: %s", yq(s.Domain))
	w("  s6c_cache_ttl: 300s")
	w("")
	if s.ChargingSMS() {
		cg := s.Charging
		w("# Online charging of the SMS subscribers send (ADR-0031, Charging page):")
		w("# an IEC (Ro, TS 32.274) for each accepted submission. EasyIMS's build.")
		w("ro:")
		w("  enabled: true")
		w("  peers:")
		for _, p := range s.ChargingPeers() {
			w("    - host: %s", yq(p.Host))
			w("      address: %s", yq(p.IP))
			w("      port: %d", p.Port)
		}
		w("  destination_realm: %s", yq(s.ChargingRealm()))
		w("  origin_host: %s", yq(fqdn))
		w("  origin_realm: %s", yq(s.Domain))
		w("  source_address: %s", yq(s.ChargingSourceIP()))
		w("  service_context_id: %s", yq(cg.Service.SMSContextID))
		w("  timeout: %ds", cg.Timers.TxSecs)
		policy := "continue"
		if cg.Failure.Setup == ChargingReject {
			policy = "reject"
		}
		w("  failure_policy: %s", policy)
		w("  watchdog: 30s")
		w("  # One charging record per IEC, collected for the Charging page's list.")
		w("  records_file: %s", yq(agentapi.SMSCRecordSpool))
		w("")
	}
	w("database:")
	w("  driver: sqlite")
	w("  dsn: %s", yq(SMSCDatabase))
	w("  poll_interval: 2s")
	w("")
	w("# No authentication: loopback only. EasyIMS and Prometheus use it.")
	w("api:")
	w("  address: %s", yq(SMSCAPIAddr))
	w("  port: %d", c.APIPort)
	w("")
	w("# Logs go to the journal.")
	w("log:")
	w("  level: %s", yq(c.LogLevel))
	return b.String()
}

const smscUnit = `# Generated by EasyIMS (SMS): the built-in SMSC, VectorCore SMSC (ADR-0027).
[Unit]
Description=EasyIMS SMSC (VectorCore SMSC)
Documentation=https://github.com/vectorcore-mobile/vectorcore-smsc
After=network-online.target named.service
Wants=network-online.target

[Service]
Type=simple
User=vectorcore-smsc
Group=vectorcore-smsc
ExecStartPre=` + SMSCBinary + ` -check -c ` + SMSCConfig + `
ExecStart=` + SMSCBinary + ` -c ` + SMSCConfig + `
StateDirectory=vectorcore-smsc
StateDirectoryMode=0750
Restart=on-failure
RestartSec=2
LimitNOFILE=65536
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
PrivateDevices=yes
ProtectKernelTunables=yes
ProtectKernelModules=yes
ProtectKernelLogs=yes
ProtectControlGroups=yes
ProtectClock=yes
ProtectHostname=yes
# AF_NETLINK: the SIP stack (sipgo) reads the routing table when it starts.
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX AF_NETLINK
RestrictNamespaces=yes
RestrictRealtime=yes
RestrictSUIDSGID=yes
LockPersonality=yes
MemoryDenyWriteExecute=yes
SystemCallArchitectures=native
CapabilityBoundingSet=
AmbientCapabilities=
UMask=0027

[Install]
WantedBy=multi-user.target
`
