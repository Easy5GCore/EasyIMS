package ims

import (
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/goccy/go-yaml"

	"github.com/paulmataruso/easyims/internal/configengine"
	"github.com/paulmataruso/easyims/internal/mm1"
	"github.com/paulmataruso/easyims/internal/network"
)

// MMS (ADR-0030): VectorCore MMSC, built and installed with EasyIMS
// (packaging/vectorcore-mmsc), behind easyims-mm1, the MMS phone gateway (MM1) phones
// reach on their data APN/DNN. Notifications (WAP Push) go as binary SMS
// through the built-in SMSC, over SMPP on loopback, and reach phones as
// SMS over IMS. The packet core only routes the UE pool to MM1.

// Components, units and files.
const (
	MMSComponent = "mms"
	MM1Component = "mm1"
	// MMSCUnit is the MMSC's systemd unit.
	MMSCUnit = "vectorcore-mmsc.service"
	// MM1Unit is the MMS phone gateway's unit.
	MM1Unit    = "easyims-mm1.service"
	mmscDir    = "/etc/vectorcore-mmsc/"
	MMSCConfig = mmscDir + "mmsc.yaml"
	// MMSCBinary is where the installer puts the MMSC.
	MMSCBinary = "/usr/lib/easyims/bin/vectorcore-mmsc"
	// MMSCStateDir holds the MMSC's database and its content store.
	MMSCStateDir = "/var/lib/vectorcore-mmsc"
	// MMSCStoreDir is the content store: the messages' media. Backups
	// leave it out unless the MMS settings say otherwise.
	MMSCStoreDir = MMSCStateDir + "/store"
	mmscDatabase = MMSCStateDir + "/mmsc.db"
	mm1Dir       = "/etc/easyims-mm1/"
	mm1Config    = mm1Dir + "mm1.yaml"
	// MMSCAPIAddr is where the MMSC's own API listens: no authentication,
	// loopback only; EasyIMS's API is the way to it.
	MMSCAPIAddr = "127.0.0.1"
	// MMSCSystemID is the MMSC's SMPP account on the built-in SMSC.
	MMSCSystemID = "mmsc"
	// MMSCUpstream names the SMSC in the MMSC's SMPP upstreams.
	MMSCUpstream = "easyims-smsc"
)

// MMS identity modes (ADR-0030 decision 3).
const (
	MMSIdentityToken         = mm1.ModeToken
	MMSIdentityStaticIP      = mm1.ModeStaticIP
	MMSIdentityTrustedHeader = mm1.ModeTrustedHeader
)

// MMSUnits are the services MMS adds, in start order.
var MMSUnits = []string{MMSCUnit, MM1Unit}

// MMS is multimedia messaging: the MMSC and the MMS phone gateway (MM1).
type MMS struct {
	Enabled bool `json:"enabled" doc:"Picture and group messages (MMS): the MMSC and its MMS phone gateway (MM1) for phones"`
	// IP is the UE-facing MM1 address; blank uses the P-CSCF's.
	IP   string `json:"ip" required:"false" doc:"Address phones reach MM1 on; blank uses the P-CSCF address. Change it on Service addresses"`
	Port int    `json:"port" doc:"MM1 HTTP port phones use (in the MMSC URL)"`
	// URLHost is what the MMSC URL given to phones names: the address
	// (ip) or mms.<domain> (fqdn, only when the data DNN's DNS resolves
	// the IMS zone).
	URLHost string `json:"url_host" enum:"ip,fqdn" doc:"The MMSC URL names the MM1 address (ip) or mms.<domain> (fqdn; the data DNN's DNS server must resolve the IMS zone)"`
	// Identity is how the MMS phone gateway (MM1) learns who sends a message.
	Identity string `json:"identity" enum:"token,static_ip,trusted_header" doc:"How the sender is known: token (a personal MMSC URL per subscriber), static_ip (each subscriber's fixed UE address), trusted_header (a header set by a listed proxy or UPF)"`
	// TrustedProxies are the addresses whose TrustedHeader is believed.
	TrustedProxies []string `json:"trusted_proxies" doc:"Addresses or prefixes of the proxies or UPFs that set the sender header (trusted_header mode)"`
	TrustedHeader  string   `json:"trusted_header" doc:"Header that carries the sender's number (trusted_header mode)"`
	// Limits.
	MaxMessageKB    int `json:"max_message_kb" doc:"Largest message a phone may send, in KB (16–10240)"`
	MessagesPerHour int `json:"messages_per_hour" doc:"Messages one subscriber may send per hour (1–10000)"`
	MaxRecipients   int `json:"max_recipients" doc:"Most recipients of one message (1–100)"`
	// Retention (ADR-0030 decision 7).
	ExpiryHours    int `json:"expiry_hours" doc:"Hours a message waits to be fetched when the phone set no expiry (1–720)"`
	RetentionHours int `json:"retention_hours" doc:"Hours after which a message is deleted whatever its expiry (1–720; at least the expiry)"`
	// DeliveryReports is when the sender gets a delivery report.
	DeliveryReports string `json:"delivery_reports" enum:"requested_only,always_on_failure,disabled" doc:"Delivery reports to the sender: when the phone asked, also on every failure, or never"`
	// BackupContent includes the messages' media in full backups.
	BackupContent bool `json:"backup_content" doc:"Include stored messages (subscribers' pictures and videos) in full backups"`
	// DNN is the data network that carries MMS, for the requirements sheet.
	DNN      string `json:"dnn" doc:"The APN/DNN phones send MMS on (the requirements sheet asks the packet core to route its pool to MM1)"`
	LogLevel string `json:"log_level" enum:"debug,info,warn,error"`
	// Loopback ports.
	InternalPort int `json:"internal_port" doc:"The MMSC's own MM1 port on 127.0.0.1 (behind easyims-mm1)"`
	APIPort      int `json:"api_port" doc:"The MMSC's API and metrics port on 127.0.0.1 (no authentication; EasyIMS uses it)"`
	MM3Port      int `json:"mm3_port" doc:"MM3 (e-mail) port on 127.0.0.1; not used yet"`
	MM4Port      int `json:"mm4_port" doc:"MM4 (MMSC to MMSC) port on 127.0.0.1; not used yet"`
	MM7Port      int `json:"mm7_port" doc:"MM7 (applications) port on 127.0.0.1; not used yet"`
	ControlPort  int `json:"control_port" doc:"easyims-mm1's status and metrics port on 127.0.0.1"`
}

// DefaultMMS returns MMS as installed: off.
func DefaultMMS() MMS {
	m := MMS{TrustedProxies: []string{}}
	m.normalize()
	return m
}

func (m *MMS) normalize() {
	m.IP = strings.TrimSpace(m.IP)
	if m.TrustedProxies == nil {
		m.TrustedProxies = []string{}
	}
	def := func(p *int, v int) {
		if *p == 0 {
			*p = v
		}
	}
	defS := func(p *string, v string) {
		if *p = strings.TrimSpace(*p); *p == "" {
			*p = v
		}
	}
	def(&m.Port, 8002)
	defS(&m.URLHost, "ip")
	defS(&m.Identity, MMSIdentityToken)
	defS(&m.TrustedHeader, "X-MSISDN")
	def(&m.MaxMessageKB, 1024)
	def(&m.MessagesPerHour, 60)
	def(&m.MaxRecipients, 20)
	// TS 23.140 §7.1.2.1: the reference stays valid for the expiry; a
	// week, and deleted after a week whatever the phone asked (M6).
	def(&m.ExpiryHours, 168)
	def(&m.RetentionHours, 168)
	defS(&m.DeliveryReports, "requested_only")
	defS(&m.DNN, "internet")
	defS(&m.LogLevel, "info")
	def(&m.InternalPort, 18002)
	def(&m.APIPort, 8093)
	def(&m.MM3Port, 2026)
	def(&m.MM4Port, 2025)
	def(&m.MM7Port, 8007)
	def(&m.ControlPort, 9168)
}

// mm1IP is the MM1 address in force.
func mm1IP(s Site) string { return firstNonEmpty(s.MMS.IP, s.PCSCF.IP) }

// MM1Address is the address phones reach MM1 on.
func MM1Address(s Site) string { return mm1IP(s) }

// MMSHost is the host the MMSC URL names.
func MMSHost(s Site) string {
	if s.MMS.URLHost == "fqdn" {
		return "mms." + s.Domain
	}
	if isIPv6(mm1IP(s)) {
		return "[" + mm1IP(s) + "]"
	}
	return mm1IP(s)
}

// MMSBaseURL is the MMSC URL without a token: http://<host>:<port>/mms.
func MMSBaseURL(s Site) string {
	return "http://" + MMSHost(s) + portSuffix(s.MMS.Port) + "/mms"
}

// MMSCURL is the MMSC URL a phone is given: with its token in token mode.
func MMSCURL(s Site, token string) string {
	if s.MMS.Identity == MMSIdentityToken && token != "" {
		return MMSBaseURL(s) + "/" + token
	}
	return MMSBaseURL(s)
}

func portSuffix(p int) string {
	if p == 80 {
		return ""
	}
	return ":" + strconv.Itoa(p)
}

var mmsHeaderRe = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)

func (m MMS) validate(s Site) []error {
	if !m.Enabled {
		return nil
	}
	var errs []error
	bad := func(f string, a ...any) { errs = append(errs, fmt.Errorf("MMS: "+f, a...)) }
	if !s.SMSC.Builtin() {
		bad("notifications go through the built-in SMSC: turn SMS over IMS on with the built-in SMSC")
	}
	ip := mm1IP(s)
	a, err := netip.ParseAddr(ip)
	switch {
	case ip == "":
		bad("set the P-CSCF address or an MM1 address")
	case err != nil:
		bad("MM1 address %q is not an IP address", ip)
	case a.IsLoopback() || a.IsUnspecified() || a.IsMulticast():
		bad("MM1 address %s can't be reached by phones", ip)
	}
	if m.Port < 1 || m.Port > 65535 {
		bad("MM1 port %d is out of range", m.Port)
	}
	if ip == s.PCSCF.IP && m.Port == s.PCSCF.Port {
		bad("MM1 port %d is the P-CSCF's", m.Port)
	}
	if s.MMTel.Enabled && s.MMTel.Ut.Enabled && ip == utIP(s) && (m.Port == s.MMTel.Ut.Port || s.MMTel.Ut.TLS && m.Port == s.MMTel.Ut.TLSPort) {
		bad("MM1 port %d is used by Ut on the same address", m.Port)
	}
	switch m.URLHost {
	case "ip", "fqdn":
	default:
		bad("the MMSC URL host %q must be ip or fqdn", m.URLHost)
	}
	switch m.Identity {
	case MMSIdentityToken, MMSIdentityStaticIP:
	case MMSIdentityTrustedHeader:
		if len(m.TrustedProxies) == 0 {
			bad("list the proxies or UPFs whose header is trusted")
		}
	default:
		bad("identity %q must be token, static_ip or trusted_header", m.Identity)
	}
	for _, p := range m.TrustedProxies {
		if _, err := mm1.ParsePrefix(p); err != nil {
			bad("trusted proxy: %v", err)
		}
	}
	if !mmsHeaderRe.MatchString(m.TrustedHeader) {
		bad("%q is not a header name", m.TrustedHeader)
	}
	if m.MaxMessageKB < 16 || m.MaxMessageKB > 10240 {
		bad("the message size limit must be 16–10240 KB")
	}
	if m.MessagesPerHour < 1 || m.MessagesPerHour > 10000 {
		bad("messages per hour must be 1–10000")
	}
	if m.MaxRecipients < 1 || m.MaxRecipients > 100 {
		bad("recipients per message must be 1–100")
	}
	if m.ExpiryHours < 1 || m.ExpiryHours > 720 {
		bad("the expiry must be 1–720 hours")
	}
	if m.RetentionHours < m.ExpiryHours || m.RetentionHours > 720 {
		bad("messages must be kept at least as long as the expiry, and at most 720 hours")
	}
	switch m.DeliveryReports {
	case "requested_only", "always_on_failure", "disabled":
	default:
		bad("delivery reports %q must be requested_only, always_on_failure or disabled", m.DeliveryReports)
	}
	if !dnnRe.MatchString(m.DNN) {
		bad("%q is not an APN/DNN name", m.DNN)
	}
	switch m.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		bad("log level %q must be debug, info, warn or error", m.LogLevel)
	}
	// The loopback listeners.
	ports := []struct {
		name string
		p    int
	}{{"MMSC MM1", m.InternalPort}, {"MMSC API", m.APIPort}, {"MM3", m.MM3Port}, {"MM4", m.MM4Port}, {"MM7", m.MM7Port}, {"easyims-mm1 control", m.ControlPort}}
	seen := map[int]string{}
	for _, x := range ports {
		if x.p < 1024 || x.p > 65535 {
			bad("%s port %d must be 1024–65535", x.name, x.p)
			continue
		}
		if o, ok := seen[x.p]; ok {
			bad("%s and %s both use port %d", o, x.name, x.p)
		}
		seen[x.p] = x.name
		if slices.Contains(reservedLoopbackTCP, x.p) {
			bad("%s port %d is used by another service on 127.0.0.1", x.name, x.p)
		}
		for _, o := range loopbackPorts(s) {
			if o.port == x.p {
				bad("%s port %d on 127.0.0.1 is used by %s", x.name, x.p, o.name)
			}
		}
	}
	return errs
}

var dnnRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]{0,62}$`)

type loopbackPort struct {
	name string
	port int
}

// loopbackPorts are other services' TCP ports on 127.0.0.1.
func loopbackPorts(s Site) []loopbackPort {
	var out []loopbackPort
	if s.Metrics.Enabled {
		for _, ep := range s.Metrics.endpoints() {
			out = append(out, loopbackPort(ep))
		}
	}
	if s.SMSC.Builtin() {
		out = append(out, loopbackPort{"the SMSC API", s.SMSC.APIPort}, loopbackPort{"the SMSC's SMPP", s.SMSC.SMPPPort})
	}
	if s.MMTel.Enabled {
		out = append(out, loopbackPort{"easyims-mmtel", s.MMTel.ControlPort})
		if s.MMTel.Conference.Enabled {
			out = append(out, loopbackPort{"the conference focus ARI", s.MMTel.Conference.ARIPort})
		}
	}
	if s.CHFGateway() {
		out = append(out, loopbackPort{"the charging gateway", s.Charging.CHF.StatusPort})
	}
	return out
}

// mmsSlots are MMS's listeners on the Service addresses page.
func mmsSlots(s Site) []BindingSlot {
	m := s.MMS
	if !m.Enabled {
		return nil
	}
	const comp = "MMS (VectorCore MMSC)"
	note := "Loopback only; change the port on the MMS page."
	return []BindingSlot{
		{ID: "mms", Component: "MMS (easyims-mm1)", Purpose: "MM1: phones send and fetch picture and group messages (HTTP)", Face: FaceUE,
			Address: mm1IP(s), Inherited: m.IP == "", Inherit: "pcscf", Port: m.Port, Ports: strconv.Itoa(m.Port), Proto: "tcp",
			Editable: true, PortEditable: true, Active: true,
			Note: "Phones reach this on the APN/DNN that carries MMS (" + m.DNN + "); the packet core must route that UE pool here without NAT. " +
				"Each phone's MMSC URL names this address and port: change them on the phones too."},
		{ID: "mms.mmsc", Component: comp, Purpose: "MMSC MM1, behind easyims-mm1", Face: FaceInternal,
			Address: MMSCAPIAddr, Port: m.InternalPort, Ports: strconv.Itoa(m.InternalPort), Proto: "tcp", Active: true, Note: note},
		{ID: "mms.api", Component: comp, Purpose: "API and metrics (EasyIMS, Prometheus); no authentication", Face: FaceInternal,
			Address: MMSCAPIAddr, Port: m.APIPort, Ports: strconv.Itoa(m.APIPort), Proto: "tcp", Active: true, Note: note},
		{ID: "mms.mm3", Component: comp, Purpose: "MM3 (e-mail); always listens, not used", Face: FaceInternal,
			Address: MMSCAPIAddr, Port: m.MM3Port, Ports: strconv.Itoa(m.MM3Port), Proto: "tcp", Active: true, Note: note},
		{ID: "mms.mm4", Component: comp, Purpose: "MM4 (other MMSCs); always listens, not used", Face: FaceInternal,
			Address: MMSCAPIAddr, Port: m.MM4Port, Ports: strconv.Itoa(m.MM4Port), Proto: "tcp", Active: true, Note: note},
		{ID: "mms.mm7", Component: comp, Purpose: "MM7 (applications); always listens, not used", Face: FaceInternal,
			Address: MMSCAPIAddr, Port: m.MM7Port, Ports: strconv.Itoa(m.MM7Port), Proto: "tcp", Active: true, Note: note},
		{ID: "mms.control", Component: "MMS (easyims-mm1)", Purpose: "Status and metrics (EasyIMS, Prometheus)", Face: FaceInternal,
			Address: MMSCAPIAddr, Port: m.ControlPort, Ports: strconv.Itoa(m.ControlPort), Proto: "tcp", Active: true, Note: note},
	}
}

// applyMMSBinding handles the "mms" slot in ApplyBindings.
func applyMMSBinding(s *Site, ch BindingChange) error {
	if ch.Public != nil {
		return fmt.Errorf("%s: %w (MM1 has no NAT address)", ch.ID, ErrBindingNotEditable)
	}
	if ch.Address != nil {
		a := strings.TrimSpace(*ch.Address)
		if a == s.PCSCF.IP {
			a = "" // follows the P-CSCF
		}
		s.MMS.IP = a
	}
	if ch.Port != nil {
		s.MMS.Port = *ch.Port
	}
	return nil
}

// mmsFirewall are the openings MMS needs: MM1 for the UE pools only.
func mmsFirewall(s Site) []network.Binding {
	m := s.MMS
	if !m.Enabled {
		return nil
	}
	out := []network.Binding{{Address: mm1IP(s), UsedBy: "MMS (MM1 for phones)", Proto: "tcp", Ports: strconv.Itoa(m.Port), From: network.FromUE}}
	for _, x := range []struct {
		what string
		p    int
	}{{"The MMSC (MM1 behind easyims-mm1)", m.InternalPort}, {"The MMSC (API and metrics)", m.APIPort}, {"The MMSC (MM3)", m.MM3Port},
		{"The MMSC (MM4)", m.MM4Port}, {"The MMSC (MM7)", m.MM7Port}, {"easyims-mm1 (status and metrics)", m.ControlPort}} {
		out = append(out, network.Binding{Address: MMSCAPIAddr, UsedBy: x.what, Proto: "tcp", Ports: strconv.Itoa(x.p), From: network.FromLocal})
	}
	return out
}

// mmsHostNames is mms.<domain>, the MM1 address.
func mmsHostNames(s Site) []hostName {
	if !s.MMS.Enabled {
		return nil
	}
	return []hostName{{"mms." + s.Domain, mm1IP(s)}}
}

// MM1DBSecret is the secret-store name of the mms database password
// (database.password in mm1.yaml).
func MM1DBSecret() string {
	return configengine.SecretName(MM1Component, mm1Config, "password")
}

// mm1DaemonConfig is easyims-mm1's configuration for the site.
func mm1DaemonConfig(s Site) mm1.Config {
	m := s.MMS
	n := s.PSTN.Numbering
	c := mm1.Config{
		Listen:   []string{netJoin(mm1IP(s), m.Port)},
		Upstream: fmt.Sprintf("http://%s:%d", MMSCAPIAddr, m.InternalPort),
		Control:  fmt.Sprintf("%s:%d", MMSCAPIAddr, m.ControlPort),
		Identity: mm1.Identity{Mode: m.Identity, TrustedProxies: append([]string{}, m.TrustedProxies...), Header: m.TrustedHeader},
		Database: mm1.Database{Address: "127.0.0.1:3306", Password: "«secret:" + MM1DBSecret() + "»"},
		Numbering: mm1.Numbering{CountryCode: n.CountryCode, NationalLength: n.NationalLength, TrunkPrefix: n.TrunkPrefix,
			IntlPrefix: n.IntlPrefix},
		Limits: mm1.Limits{MaxMessageBytes: int64(m.MaxMessageKB) * 1024, MessagesPerHour: m.MessagesPerHour, MaxRecipients: m.MaxRecipients},
		Log:    mm1.Log{Level: m.LogLevel},
	}
	return c
}

// mmsFiles renders the MMSC's and the MMS phone gateway's files while MMS is on.
func mmsFiles(s Site) ([]File, error) {
	if !s.MMS.Enabled {
		return nil, nil
	}
	cfg := mm1DaemonConfig(s)
	check := cfg
	check.Database.Password = "x"
	if err := check.Validate(); err != nil {
		return nil, fmt.Errorf("MMS: the MMS phone gateway's configuration is not valid: %w", err)
	}
	y, err := yaml.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	return []File{
		{Path: MMSCConfig, Component: MMSComponent, Content: mmscYAML(s), Mode: 0o640, Owner: "root", Group: "vectorcore-mmsc"},
		{Path: "/etc/systemd/system/" + MMSCUnit, Component: MMSComponent, Content: mmscUnit, Mode: 0o644, Owner: "root", Group: "root", Unit: true},
		{Path: mm1Config, Component: MM1Component, Mode: 0o600, Owner: "root", Group: "root",
			Content: "# Generated by EasyIMS (MMS). Edit on the MMS page, or here in Advanced mode.\n" + string(y)},
		{Path: "/etc/systemd/system/" + MM1Unit, Component: MM1Component, Content: mm1Unit, Mode: 0o644, Owner: "root", Group: "root", Unit: true},
	}, nil
}

func mmscYAML(s Site) string {
	m := s.MMS
	lo := func(p int) string { return yq(fmt.Sprintf("%s:%d", MMSCAPIAddr, p)) }
	var b strings.Builder
	w := func(f string, a ...any) { fmt.Fprintf(&b, f+"\n", a...) }
	w("# Generated by EasyIMS (MMS). Edit on the MMS page, or here in Advanced mode:")
	w("# EasyIMS keeps your edits when it can merge them. Keys: VectorCore MMSC's")
	w("# config.yaml; EasyIMS's build adds mm1.trust_msisdn_header and log to the journal.")
	w("database:")
	w("  driver: sqlite")
	w("  dsn: %s", yq(mmscDatabase))
	w("  max_open_conns: 4")
	w("  max_idle_conns: 2")
	w("  runtime_reload_interval: 5s")
	w("")
	w("# Phones reach MM1 through easyims-mm1, which sets X-MSISDN; the MMSC")
	w("# listens on loopback only and believes that header over the PDU's From.")
	w("mm1:")
	w("  listen: %s", lo(m.InternalPort))
	w("  retrieve_base_url: %s", yq(MMSBaseURL(s)+"/retrieve"))
	w("  max_body_size_bytes: %d", m.MaxMessageKB*1024)
	w("  delivery_report_policy: %s", m.DeliveryReports)
	w("  trust_msisdn_header: true")
	w("")
	w("# MM3, MM4 and MM7 always listen; on loopback they reach nobody.")
	w("mm3:")
	w("  inbound_listen: %s", lo(m.MM3Port))
	w("  max_message_size_bytes: %d", m.MaxMessageKB*1024)
	w("mm4:")
	w("  inbound_listen: %s", lo(m.MM4Port))
	w("  hostname: %s", yq("mms."+s.Domain))
	w("  max_message_size_bytes: %d", m.MaxMessageKB*1024)
	w("mm7:")
	w("  listen: %s", lo(m.MM7Port))
	w("  path: /mm7")
	w("  eaif_path: /eaif")
	w("  version: \"5.3.0\"")
	w("  eaif_version: \"3.0\"")
	w("  namespace: \"http://www.3gpp.org/ftp/Specs/archive/23_series/23.140/schema/REL-5-MM7-1-0\"")
	w("")
	w("# No authentication: loopback only. EasyIMS and Prometheus use it.")
	w("api:")
	w("  listen: %s", lo(m.APIPort))
	w("")
	w("# The messages' media; left out of backups unless the MMS page says otherwise.")
	w("store:")
	w("  backend: filesystem")
	w("  filesystem:")
	w("    root: %s", yq(MMSCStoreDir))
	w("")
	w("adapt:")
	w("  enabled: false")
	w("")
	w("limits:")
	w("  max_message_size_bytes: %d", m.MaxMessageKB*1024)
	w("  default_message_expiry: %dh", m.ExpiryHours)
	w("  max_message_retention: %dh", m.RetentionHours)
	w("")
	w("billing:")
	w("  enabled: false")
	w("")
	w("# Logs go to the journal.")
	w("log:")
	w("  level: %s", yq(m.LogLevel))
	w("  format: json")
	w("  file: \"\"")
	return b.String()
}

const mmscUnit = `# Generated by EasyIMS (MMS): the MMSC, VectorCore MMSC (ADR-0030).
[Unit]
Description=EasyIMS MMSC (VectorCore MMSC)
Documentation=https://github.com/vectorcore-mobile/vectorcore-mmsc
After=network-online.target vectorcore-smsc.service
Wants=network-online.target

[Service]
Type=simple
User=vectorcore-mmsc
Group=vectorcore-mmsc
ExecStartPre=` + MMSCBinary + ` -check -c ` + MMSCConfig + `
ExecStart=` + MMSCBinary + ` -c ` + MMSCConfig + `
StateDirectory=vectorcore-mmsc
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
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX
RestrictNamespaces=yes
RestrictRealtime=yes
RestrictSUIDSGID=yes
LockPersonality=yes
MemoryDenyWriteExecute=yes
SystemCallArchitectures=native
SystemCallFilter=@system-service
CapabilityBoundingSet=
AmbientCapabilities=
UMask=0027

[Install]
WantedBy=multi-user.target
`

const mm1Unit = `# Generated by EasyIMS (MMS). easyims-mm1: the MMS phone gateway (MM1) phones reach;
# it identifies senders and forwards to the MMSC on loopback (ADR-0030).
[Unit]
Description=EasyIMS MMS phone gateway (MM1) (MMS)
Documentation=https://github.com/paulmataruso/EasyIMS
After=network-online.target mariadb.service vectorcore-mmsc.service
Wants=network-online.target
Requires=mariadb.service

[Service]
Type=simple
DynamicUser=yes
LoadCredential=mm1.yaml:/etc/easyims-mm1/mm1.yaml
ExecStartPre=/usr/bin/easyims-mm1 -check -config ${CREDENTIALS_DIRECTORY}/mm1.yaml
ExecStart=/usr/bin/easyims-mm1 -config ${CREDENTIALS_DIRECTORY}/mm1.yaml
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
ProtectKernelLogs=yes
ProtectControlGroups=yes
ProtectClock=yes
ProtectHostname=yes
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX
RestrictNamespaces=yes
RestrictRealtime=yes
RestrictSUIDSGID=yes
LockPersonality=yes
MemoryDenyWriteExecute=yes
SystemCallArchitectures=native
SystemCallFilter=@system-service
LimitNOFILE=65536

[Install]
WantedBy=multi-user.target
`
