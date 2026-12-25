package ims

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/chfgw"
)

// ocsSite is planSite with online charging on against two Diameter OCSs
// and the built-in SMSC.
func ocsSite() Site {
	s := planSite()
	s.SMSC.Enabled = true
	s.Charging.Enabled = true
	s.Charging.Mode = ChargingModeOCS
	s.Charging.OCS.Peers = []OCSPeer{
		{Host: "ocs1.epc.example.net", IP: "192.0.2.51", Port: 3868},
		{Host: "ocs2.epc.example.net", IP: "192.0.2.52", Port: 3878},
	}
	s.Charging.OCS.Realm = "epc.example.net"
	s.Charging.OCS.SourceIP = "192.0.2.10"
	s.Normalize()
	return s
}

// chfSite is ocsSite charging through a CHF.
func chfSite() Site {
	s := ocsSite()
	s.Charging.Mode = ChargingModeCHF
	s.Charging.CHF.APIRoots = []string{"https://chf1.5gc.example.net", "https://chf2.5gc.example.net:8443"}
	s.Normalize()
	return s
}

func mustContain(t *testing.T, what, content string, subs ...string) {
	t.Helper()
	for _, sub := range subs {
		if !strings.Contains(content, sub) {
			t.Errorf("%s: missing %q", what, sub)
		}
	}
}

func mustNotContain(t *testing.T, what, content string, subs ...string) {
	t.Helper()
	for _, sub := range subs {
		if strings.Contains(content, sub) {
			t.Errorf("%s: unexpected %q", what, sub)
		}
	}
}

const (
	scscfCfg = "/etc/kamailio_scscf/scscf.cfg"
	scscfXML = "/etc/kamailio_scscf/scscf.xml"
)

func TestChargingOffByDefault(t *testing.T) {
	s := planSite()
	s.SMSC.Enabled = true
	s.Normalize()
	if s.Charging.Enabled {
		t.Fatal("charging is on by default")
	}
	fs := renderMap(t, s)
	mustContain(t, "scscf.cfg", fs[scscfCfg].Content, "##!define WITH_RO\n")
	mustNotContain(t, "scscf.cfg", fs[scscfCfg].Content, "#!define RO_DEST_REALM")
	mustNotContain(t, "scscf.xml", fs[scscfXML].Content, "<Realm", "TransactionTimeout")
	mustNotContain(t, "smsc.yaml", fs[SMSCConfig].Content, "\nro:")
	if _, ok := fs[chfgwConfig]; ok {
		t.Error("the CHF gateway is rendered while charging is off")
	}
}

func TestChargingDefaults(t *testing.T) {
	c := DefaultCharging()
	if c.Mode != ChargingModeOCS || !c.Scope.Originating || c.Scope.Terminating || !c.Scope.Forwarding || !c.Scope.Conference || !c.Scope.SMS {
		t.Errorf("scope defaults: %+v", c.Scope)
	}
	if c.Failure.Setup != ChargingContinue || c.Failure.MidCall != ChargingContinue || c.Failure.CapMinutes != 60 {
		t.Errorf("failure policy defaults (ADR-0031 C3): %+v", c.Failure)
	}
	if c.Identity != "msisdn" || !c.OutOfCredit.Announce || !c.OutOfCredit.Warning || c.OutOfCredit.ResponseCode != 402 {
		t.Errorf("identity/out-of-credit defaults: %q %+v", c.Identity, c.OutOfCredit)
	}
	if c.CHF.GatewayIP != "127.0.1.8" || c.CHF.StatusPort != 9167 || c.Timers.TxSecs != 5 {
		t.Errorf("gateway/timer defaults: %+v %+v", c.CHF, c.Timers)
	}
	// 503 reached phones as 500 (proxies remap it, RFC 3261 §16.7): no
	// longer offered, and a saved 503 becomes the default.
	if c.Failure.RejectCode != 500 {
		t.Errorf("reject code default %d", c.Failure.RejectCode)
	}
	s := Defaults()
	s.Charging.Failure.RejectCode, s.Charging.OutOfCredit.ResponseCode = 503, 503
	s.Normalize()
	if s.Charging.Failure.RejectCode != 500 || s.Charging.OutOfCredit.ResponseCode != 402 {
		t.Errorf("a saved 503 normalises to %d / %d", s.Charging.Failure.RejectCode, s.Charging.OutOfCredit.ResponseCode)
	}
}

func TestChargingValidate(t *testing.T) {
	if err := ocsSite().Validate(); err != nil {
		t.Fatalf("OCS site: %v", err)
	}
	if err := chfSite().Validate(); err != nil {
		t.Fatalf("CHF site: %v", err)
	}
	cases := []struct {
		name string
		mod  func(s *Site)
		want string
	}{
		{"no OCS", func(s *Site) { s.Charging.OCS.Peers = nil }, "add the OCS"},
		{"three OCSs", func(s *Site) {
			s.Charging.OCS.Peers = append(s.Charging.OCS.Peers, OCSPeer{Host: "ocs3.epc.example.net", IP: "192.0.2.53", Port: 3868, Transport: "tcp", Metric: 30})
		}, "at most two"},
		{"bad identity", func(s *Site) { s.Charging.OCS.Peers[0].Host = "not a host" }, "not a host name"},
		{"duplicate", func(s *Site) { s.Charging.OCS.Peers[1].Host = s.Charging.OCS.Peers[0].Host }, "listed twice"},
		{"own identity", func(s *Site) { s.Charging.OCS.Peers[0].Host = "hss." + s.Domain }, "EasyIMS's own"},
		{"bad address", func(s *Site) { s.Charging.OCS.Peers[0].IP = "ocs" }, "not an IP address"},
		{"sctp with SMS", func(s *Site) { s.Charging.OCS.Peers[0].Transport = "sctp" }, "TCP only"},
		{"realm is the IMS domain", func(s *Site) { s.Charging.OCS.Realm = s.Domain }, "HSS's realm"},
		{"loopback source", func(s *Site) { s.Charging.OCS.SourceIP = "127.0.0.1" }, "not loopback"},
		{"nothing charged", func(s *Site) {
			s.Charging.Scope.Originating, s.Charging.Scope.Terminating, s.Charging.Scope.SMS = false, false, false
		}, "nothing is charged"},
		{"bad exempt number", func(s *Site) { s.Charging.Scope.Exempt = []string{"12a"} }, "exempt number"},
		{"bad policy", func(s *Site) { s.Charging.Failure.Setup = "maybe" }, "setup failure policy"},
		{"cap", func(s *Site) { s.Charging.Failure.CapMinutes = 5000 }, "cap must be"},
		{"early update", func(s *Site) { s.Charging.Timers.EarlySecs = 30 }, "before the grant ends"},
		{"Tx", func(s *Site) { s.Charging.Timers.TxSecs = 60 }, "Tx must be"},
		{"prompt", func(s *Site) { s.Charging.OutOfCredit.Prompt = "../../etc/passwd" }, "announcement"},
		{"tone", func(s *Site) { s.Charging.OutOfCredit.ToneFile = "beep.mp3" }, "warning tone"},
		{"response", func(s *Site) { s.Charging.OutOfCredit.ResponseCode = 200 }, "out-of-credit response"},
		{"SMS context", func(s *Site) { s.Charging.Service.SMSContextID = "32260@3gpp.org" }, "32274@3gpp.org"},
		{"SigScale URL", func(s *Site) { s.Charging.SigScale.URL = "ftp://x" }, "SigScale API"},
	}
	for _, c := range cases {
		s := ocsSite()
		c.mod(&s)
		err := s.Validate()
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want an error with %q", c.name, err, c.want)
		}
	}
	chf := []struct {
		name string
		mod  func(s *Site)
		want string
	}{
		{"no CHF", func(s *Site) { s.Charging.CHF.APIRoots = nil }, "apiRoot"},
		{"bad apiRoot", func(s *Site) { s.Charging.CHF.APIRoots = []string{"chf.example.net"} }, "http:// or https://"},
		{"credentials in URL", func(s *Site) { s.Charging.CHF.APIRoots = []string{"https://u:p@chf.example.net"} }, "credentials"},
		{"NRF without URI", func(s *Site) { s.Charging.CHF.NRF.Enabled = true }, "NRF"},
		{"bad CA", func(s *Site) {
			s.Charging.CHF.CACert = "-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n"
		}, "CA certificate"},
		{"key as CA", func(s *Site) {
			s.Charging.CHF.CACert = "-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----\n"
		}, "only certificates"},
		{"timeout vs Tx", func(s *Site) { s.Charging.CHF.TimeoutMS = 3000 }, "must fit"},
		{"OAuth2 without token URL", func(s *Site) { s.Charging.CHF.OAuth2.Enabled = true }, "token endpoint"},
		{"gateway not loopback", func(s *Site) { s.Charging.CHF.GatewayIP = "192.0.2.10" }, "loopback"},
		{"status port clash", func(s *Site) { s.Charging.CHF.StatusPort = s.MMTel.ControlPort }, "easyims-mmtel"},
		{"bad NF instance", func(s *Site) { s.Charging.CHF.NFInstanceID = "abc" }, "not a UUID"},
		{"bad protocol", func(s *Site) { s.Charging.CHF.Protocol = "h3" }, "HTTP version"},
	}
	for _, c := range chf {
		s := chfSite()
		c.mod(&s)
		err := s.Validate()
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("CHF %s: got %v, want an error with %q", c.name, err, c.want)
		}
	}
	// Off: nothing in the section is checked.
	s := ocsSite()
	s.Charging.Enabled = false
	s.Charging.OCS.Peers = nil
	if err := s.Validate(); err != nil {
		t.Errorf("charging off: %v", err)
	}
}

func TestChargingRenderOCS(t *testing.T) {
	s := ocsSite()
	fs := renderMap(t, s)
	xml := fs[scscfXML].Content
	mustContain(t, "scscf.xml", xml,
		`TransactionTimeout="5"`,
		`<Peer FQDN="ocs1.epc.example.net" port="3868" src_addr="192.0.2.10"/>`,
		`<Peer FQDN="ocs2.epc.example.net" port="3878" src_addr="192.0.2.10"/>`,
		`<Realm name="epc.example.net">`,
		`<Route FQDN="ocs1.epc.example.net" metric="10"/>`,
		`<Route FQDN="ocs2.epc.example.net" metric="20"/>`,
		`<DefaultRoute FQDN="hss.`)
	cfg := fs[scscfCfg].Content
	mustContain(t, "scscf.cfg", cfg,
		"#!define WITH_RO\n",
		"#!define RO_CHARGE_ORIG\n",
		"##!define WITH_RO_TERM\n",
		"#!define RO_CHARGE_FORWARDED\n",
		"#!define RO_CHARGE_CONFERENCE\n",
		"##!define RO_IDENTITY_SIP\n",
		"#!define RO_SETUP_CONTINUE\n",
		"#!define RO_ANNOUNCE\n",
		"#!define RO_WARNING_TONE\n",
		`#!define RO_DEST_REALM "epc.example.net"`,
		"#!define RO_CAP_SECS 3600\n",
		"#!define RO_MIDCALL_CONTINUE 1\n",
		`#!define RO_NOCREDIT_CODE "402"`,
		`#!define RO_NOCREDIT_REASON "Payment Required - Credit limit reached"`,
		`#!define RO_REJECT_CODE "500"`,
		`#!define RO_REJECT_REASON "Server Internal Error - Charging system unreachable"`,
		`#!define RO_PROMPT_HDR "X-EasyIMS-Prompt: im-sorry&cannot-complete-as-dialed\r\n"`,
		`#!define RO_TAS_IP "127.0.1.6"`,
		`#!define RO_CONF_DOMAIN "conf.`+s.Domain+`"`,
		`#!define RO_IMSI_RE "^`+s.MCC+s.MNC+`[0-9]{`)
	if !strings.Contains(cfg, `#!define RO_EXEMPT "^\\+?(911|933|99900000001|99900000002|999|\\*999|`) {
		t.Errorf("scscf.cfg: exempt numbers: %s", grepLine(cfg, "RO_EXEMPT"))
	}
	if strings.Contains(grepLine(cfg, "RO_EXEMPT"), "#1") || strings.Count(grepLine(cfg, "#!define RO_EXEMPT"), "#") != 1 {
		t.Errorf("a # in the exempt pattern could start a comment: %s", grepLine(cfg, "RO_EXEMPT"))
	}
	smsc := fs[SMSCConfig].Content
	mustContain(t, "smsc.yaml", smsc,
		"\nro:\n  enabled: true\n",
		`    - host: "ocs1.epc.example.net"`+"\n"+`      address: "192.0.2.51"`+"\n      port: 3868\n",
		`    - host: "ocs2.epc.example.net"`,
		`  destination_realm: "epc.example.net"`,
		`  origin_host: "smsc.`+s.Domain+`"`,
		`  source_address: "192.0.2.10"`,
		`  service_context_id: "32274@3gpp.org"`,
		"  timeout: 5s\n",
		"  failure_policy: continue\n")
	// The peers' names (outside the managed zones: /etc/hosts), marked for
	// the restart planner.
	mustContain(t, "hosts", HostsBlock(s), "192.0.2.51      ocs1.epc.example.net # charging", "192.0.2.52      ocs2.epc.example.net # charging")
	if _, ok := fs[chfgwConfig]; ok {
		t.Error("the CHF gateway is rendered in OCS mode")
	}
	// The announcement extension keeps the prompt in a channel variable:
	// LOCAL() works only inside a Gosub (Asterisk refused it and played
	// nothing, found on the reference lab).
	var ext string
	for _, f := range fs {
		if f.Component == asteriskComponent && strings.HasSuffix(f.Path, "/extensions.conf") {
			ext = f.Content
		}
	}
	mustContain(t, "extensions.conf", ext, "exten => easyims-outofcredit,1,", "Set(OOC_PROMPT=${PJSIP_HEADER(read,X-EasyIMS-Prompt)})", "Playback(${OOC_PROMPT},noanswer)")
	if i := strings.Index(ext, "exten => easyims-outofcredit,1,"); i >= 0 {
		if j := strings.Index(ext[i:], "\n\n"); j > 0 && strings.Contains(ext[i:i+j], "LOCAL(") {
			t.Error("easyims-outofcredit uses LOCAL() outside a Gosub")
		}
	}
	// The TAS and the PSTN gateway render the same with charging on or off.
	off := s
	off.Charging.Enabled = false
	offFs := renderMap(t, off)
	for p, f := range fs {
		if f.Component == TASComponent || f.Component == asteriskComponent || f.Component == "pcscf" || f.Component == "icscf" {
			if offFs[p].Content != f.Content {
				t.Errorf("%s changes with charging on", p)
			}
		}
	}
}

func grepLine(content, sub string) string {
	for _, l := range strings.Split(content, "\n") {
		if strings.Contains(l, sub) {
			return l
		}
	}
	return ""
}

func TestChargingRenderCHF(t *testing.T) {
	s := chfSite()
	s.Charging.CHF.OAuth2 = ChargingOAuth2{Enabled: true, TokenURL: "https://nrf.5gc.example.net/oauth2/token", ClientID: "easyims", HasClientSecret: true}
	s.Charging.CHF.CACert = testCAPEM(t)
	s.Normalize()
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	fs := renderMap(t, s)
	xml := fs[scscfXML].Content
	gw := s.ChargingGatewayHost()
	mustContain(t, "scscf.xml", xml, `<Peer FQDN="`+gw+`" port="3868"/>`, `<Realm name="charging.`+s.Domain+`">`, `<Route FQDN="`+gw+`" metric="10"/>`)
	mustNotContain(t, "scscf.xml", xml, "ocs1.epc.example.net", "src_addr")
	mustContain(t, "scscf.cfg", fs[scscfCfg].Content, `#!define RO_DEST_REALM "charging.`+s.Domain+`"`)
	mustContain(t, "smsc.yaml", fs[SMSCConfig].Content, `    - host: "`+gw+`"`+"\n"+`      address: "127.0.1.8"`, `  source_address: ""`)
	mustContain(t, "zone", fs[zonePath(s.Domain)].Content, "127.0.1.8 ; charging")

	cfg, ok := fs[chfgwConfig]
	if !ok {
		t.Fatal("no chfgw.yaml")
	}
	if cfg.Mode != 0o600 || cfg.Component != chfgwComponent {
		t.Errorf("chfgw.yaml: mode %o component %s", cfg.Mode, cfg.Component)
	}
	if !strings.Contains(cfg.Content, "«secret:"+CHFOAuthSecret()+"»") {
		t.Errorf("chfgw.yaml: no client secret placeholder:\n%s", cfg.Content)
	}
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, []byte(s.Charging.CHF.CACert), 0o600); err != nil {
		t.Fatal(err)
	}
	y := strings.ReplaceAll(cfg.Content, "«secret:"+CHFOAuthSecret()+"»", "s3cret")
	c, err := chfgw.Parse([]byte(strings.ReplaceAll(y, chfgwCAFile, ca)))
	if err != nil {
		t.Fatalf("chfgw.yaml does not parse: %v\n%s", err, cfg.Content)
	}
	if c.Diameter.Listen != "127.0.1.8:3868" || c.Diameter.OriginHost != gw || c.Diameter.OriginRealm != "charging."+s.Domain {
		t.Errorf("diameter: %+v", c.Diameter)
	}
	if !slices.Equal(c.Diameter.AllowedPeers, []string{"scscf." + s.Domain, "smsc." + s.Domain}) {
		t.Errorf("allowed peers: %v", c.Diameter.AllowedPeers)
	}
	if !slices.Equal(c.CHF.APIRoots, s.Charging.CHF.APIRoots) || c.CHF.TLS.CAFile != ca || !c.CHF.OAuth2.Enabled {
		t.Errorf("chf: %+v", c.CHF)
	}
	if c.CHF.TotalBudget.D() >= 5*time.Second || c.CHF.TotalBudget.D() < c.CHF.Timeout.D() {
		t.Errorf("the gateway's budget %v must end before the S-CSCF's Tx (5 s)", c.CHF.TotalBudget.D())
	}
	if c.HTTP.Listen != "127.0.0.1:9167" || c.NF.InstanceID != s.ChargingNFInstanceID() {
		t.Errorf("http/nf: %+v %+v", c.HTTP, c.NF)
	}
	if ca := fs[chfgwCAFile]; ca.Mode != 0o644 || !strings.Contains(ca.Content, "BEGIN CERTIFICATE") {
		t.Errorf("CA file: %+v", ca)
	}
	mustContain(t, "unit", fs[chfgwUnitFile].Content, "LoadCredential=chfgw.yaml:"+chfgwConfig, "-check -config ${CREDENTIALS_DIRECTORY}/chfgw.yaml", "DynamicUser=yes")
	if c.CHF.LegacyUnitNames || c.CHF.EventUnits != "used" || c.CHF.OmitUsedServiceID || c.NF.SMSNodeFunctionality != "SMSF" {
		t.Errorf("standard dialect: legacy %v, event units %q, SMS node %q", c.CHF.LegacyUnitNames, c.CHF.EventUnits, c.NF.SMSNodeFunctionality)
	}
	sig := s
	sig.Charging.CHF.Dialect = "sigscale"
	if d := chfgwDaemonConfig(sig); !d.CHF.LegacyUnitNames || d.CHF.EventUnits != "requested" || !d.CHF.OmitUsedServiceID {
		t.Errorf("sigscale dialect: %+v", d.CHF)
	}
	if c.CHF.SubscriberID != "msisdn" || c.CHF.UnitsAsVolume || c.CHF.GrantByUpdate || c.CHF.EventAsSession || c.CHF.EmptyGrant != "requested" || c.CHF.NRF.RequesterNFType != "SCSCF" {
		t.Errorf("standard dialect has free5GC quirks: %+v", c.CHF)
	}
	f5 := s
	f5.Charging.CHF.Dialect = "free5gc"
	if d := chfgwDaemonConfig(f5); d.CHF.SubscriberID != "imsi" || d.CHF.IMSILookup != "http://127.0.0.1:8080" ||
		!d.CHF.UnitsAsVolume || !d.CHF.GrantByUpdate || !d.CHF.RequestedUnitAlways || d.CHF.EmptyGrant != "refused" ||
		!d.CHF.EventAsSession || d.CHF.EventExtraUnits != 1 || d.CHF.NRF.RequesterNFType != "AF" || d.CHF.LegacyUnitNames {
		t.Errorf("free5gc dialect: %+v", d.CHF)
	}
	if y, err := chfgwYAML(f5); err != nil || !strings.Contains(y, "subscriber_id: imsi") || !strings.Contains(y, "event_as_session: true") {
		t.Errorf("free5gc chfgw.yaml: %v\n%s", err, y)
	}
	if !uuidRe.MatchString(s.ChargingNFInstanceID()) || s.ChargingNFInstanceID() != chfSite().ChargingNFInstanceID() {
		t.Error("the NF instance id must be a stable UUID")
	}
}

func testCAPEM(t *testing.T) string {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test CA"}, NotBefore: time.Now(), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &k.PublicKey, k)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

// kamailioString is what Kamailio's cfg lexer makes of a quoted string:
// "\\" is a backslash, \xNN a byte; other escapes stay as written.
func kamailioString(v string) string {
	v = strings.ReplaceAll(v, `\\`, "\x00")
	v = strings.ReplaceAll(v, `\x23`, "#")
	return strings.ReplaceAll(v, "\x00", `\`)
}

func TestChargingExemptions(t *testing.T) {
	s := ocsSite()
	s.Charging.Scope.Exempt = []string{"+18005551212", "#123", "*86"}
	s.PSTN.ShortCodes = append(s.PSTN.ShortCodes, ShortCode{Code: "411", Name: "info", Enabled: true, Action: "alias", Param: "18005550199"})
	s.Normalize()
	re := regexp.MustCompile(kamailioString(s.ChargingExemptRe()))
	for _, n := range []string{"911", "+911", "999", "*999", "*991", "#123", "*86", "18005551212", "+18005551212"} {
		if !re.MatchString(n) {
			t.Errorf("%s is charged; want exempt (%s)", n, re)
		}
	}
	for _, n := range []string{"15125550100", "9111", "411", "*9999", "1911"} {
		if re.MatchString(n) {
			t.Errorf("%s is exempt; want charged", n)
		}
	}
	// Short codes are exempt only when the setting says so; emergency and
	// the emergency routing test always are.
	s.Charging.Scope.ExemptShortCodes = false
	re = regexp.MustCompile(kamailioString(s.ChargingExemptRe()))
	if re.MatchString("*999") || !re.MatchString("999") || !re.MatchString("911") {
		t.Errorf("without short-code exemption: %s", re)
	}
	imsi := regexp.MustCompile(s.ChargingIMSIRe())
	if !imsi.MatchString(s.MCC+s.MNC+strings.Repeat("1", 15-len(s.MCC+s.MNC))) || imsi.MatchString("15550009901") {
		t.Errorf("IMSI pattern %s", imsi)
	}
}

// chargingPlan plans the deployment from site a to site b: the files whose
// rendering differs change, with a's content as the old one.
func chargingPlan(t *testing.T, a, b Site) map[string]ServiceAction {
	t.Helper()
	oldFs := renderMap(t, a)
	const etcHosts = "127.0.0.1 localhost\n"
	oldFs["/etc/hosts"] = File{Path: "/etc/hosts", Component: "hosts", Content: SpliceHosts(etcHosts, HostsBlock(a))}
	newFiles, err := Render(b)
	if err != nil {
		t.Fatal(err)
	}
	newFiles = append(newFiles, File{Path: "/etc/hosts", Component: "hosts", Content: SpliceHosts(etcHosts, HostsBlock(b))})
	in := planInput{Site: b, Changed: map[string]bool{}, Status: map[string]agentapi.UnitStatus{}, Old: map[string]string{}}
	for _, f := range newFiles {
		in.Files = append(in.Files, planFile{Path: f.Path, Component: f.Component, Content: f.Content})
		if o, ok := oldFs[f.Path]; !ok || o.Content != f.Content {
			in.Changed[f.Path] = true
			if ok {
				in.Old[f.Path] = o.Content
			}
		}
	}
	for _, u := range append(planUnits(a), planUnits(b)...) {
		active := slices.Contains(startOrder(a), u)
		st := "inactive"
		if active {
			st = "active"
		}
		in.Status[u] = agentapi.UnitStatus{Name: u, ActiveState: st, CanReload: u == AsteriskUnit || u == "named.service" || u == "prometheus.service"}
	}
	out := map[string]ServiceAction{}
	for _, x := range planServices(in) {
		out[x.Unit] = x
	}
	return out
}

func TestPlanCharging(t *testing.T) {
	base := ocsSite()
	base.Charging.Enabled = false
	ocs := ocsSite()
	chf := chfSite()
	chfTimeout := chfSite()
	chfTimeout.Charging.CHF.TimeoutMS = 1000
	ocsTimers := ocsSite()
	ocsTimers.Charging.Timers.UpdateSecs = 60
	cases := []struct {
		name          string
		from, to      Site
		restart, stop []string
		start         []string
	}{
		{"charging on (OCS)", base, ocs, []string{"kamailio-scscf.service", SMSCUnit}, nil, nil},
		{"charging off", ocs, base, []string{"kamailio-scscf.service", SMSCUnit}, nil, nil},
		{"OCS timers", ocs, ocsTimers, []string{"kamailio-scscf.service"}, nil, nil},
		{"OCS to CHF", ocs, chf, []string{"kamailio-scscf.service", SMSCUnit}, nil, []string{CHFGWUnit}},
		{"CHF to OCS", chf, ocs, []string{"kamailio-scscf.service", SMSCUnit}, []string{CHFGWUnit}, nil},
		{"CHF timeout", chf, chfTimeout, []string{CHFGWUnit}, nil, nil},
		{"no change", chf, chf, nil, nil, nil},
	}
	for _, c := range cases {
		plan := chargingPlan(t, c.from, c.to)
		if got := actionsOf(plan, actRestart); !slices.Equal(got, sorted(c.restart)) {
			t.Errorf("%s: restarts %v, want %v", c.name, got, sorted(c.restart))
		}
		if got := actionsOf(plan, actStop); !slices.Equal(got, sorted(c.stop)) {
			t.Errorf("%s: stops %v, want %v", c.name, got, sorted(c.stop))
		}
		if got := actionsOf(plan, actStart); !slices.Equal(got, sorted(c.start)) {
			t.Errorf("%s: starts %v, want %v", c.name, got, sorted(c.start))
		}
		if got := actionsOf(plan, actReload); slices.Contains(got, AsteriskUnit) {
			t.Errorf("%s: reloads the PSTN gateway: %v", c.name, got)
		}
	}
	// The gateway starts before the S-CSCF, which connects to it.
	order := startOrder(chf)
	if slices.Index(order, CHFGWUnit) < 0 || slices.Index(order, CHFGWUnit) > slices.Index(order, "kamailio-scscf.service") {
		t.Errorf("start order: %v", order)
	}
	// A name that isn't a charging peer still restarts everything that
	// resolves names.
	moved := ocsSite()
	moved.SMSC.IP = "127.0.1.9"
	plan := chargingPlan(t, ocs, moved)
	if plan["kamailio-pcscf.service"].Action != actRestart {
		t.Errorf("a non-charging name change: P-CSCF %+v", plan["kamailio-pcscf.service"])
	}
}

func TestOnlyChargingNames(t *testing.T) {
	old := "$ORIGIN x.\n\t2026121301 ; serial\nscscf IN A 127.0.1.2\nocs1 IN A 192.0.2.51 ; charging\n"
	cur := "$ORIGIN x.\n\t2026121302 ; serial\nscscf IN A 127.0.1.2\nocs1 IN A 192.0.2.61 ; charging\nocs2 IN A 192.0.2.62 ; charging\n"
	if !onlyChargingNames(old, cur) {
		t.Error("charging records and serial only: should be true")
	}
	if onlyChargingNames(old, strings.Replace(cur, "127.0.1.2", "127.0.1.3", 1)) {
		t.Error("an S-CSCF record changed: should be false")
	}
	if onlyChargingNames("", cur) {
		t.Error("no old content: should be false")
	}
}

// A define is substituted everywhere in the script, route names included:
// a define named like a route breaks the script (RO_ANNOUNCE did).
func TestChargingDefinesDontShadowRoutes(t *testing.T) {
	defRe := regexp.MustCompile(`(?m)^#!(?:define|subst\S*)\s+([A-Za-z_][A-Za-z0-9_]*)`)
	routeRe := regexp.MustCompile(`(?m)^(?:\w+_)?route\[([A-Za-z0-9_:.-]+)\]`)
	for name, s := range map[string]Site{"ocs": ocsSite(), "chf": chfSite()} {
		fs := renderMap(t, s)
		var all strings.Builder
		for p, f := range fs {
			if strings.HasPrefix(p, "/etc/kamailio_scscf/") {
				all.WriteString(f.Content + "\n")
			}
		}
		defs := map[string]bool{}
		for _, m := range defRe.FindAllStringSubmatch(all.String(), -1) {
			defs[m[1]] = true
		}
		routes := 0
		for _, m := range routeRe.FindAllStringSubmatch(all.String(), -1) {
			routes++
			if defs[m[1]] {
				t.Errorf("%s: route %s has the name of a define", name, m[1])
			}
		}
		if len(defs) < 20 || routes < 20 {
			t.Fatalf("%s: only %d defines and %d routes found", name, len(defs), routes)
		}
	}
}
