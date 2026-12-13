package ims

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// changedFiles renders a and b and lists the paths whose content differs.
func changedFiles(t *testing.T, a, b Site) []string {
	t.Helper()
	fa, err := Render(a)
	if err != nil {
		t.Fatal(err)
	}
	fb, err := Render(b)
	if err != nil {
		t.Fatal(err)
	}
	byPath := map[string]string{}
	for _, f := range fa {
		byPath[f.Path] = f.Content
	}
	var out []string
	for _, f := range fb {
		if byPath[f.Path] != f.Content {
			out = append(out, f.Path)
		}
		delete(byPath, f.Path)
	}
	for p := range byPath {
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}

func TestWiFiProbeSettingsRestartNothing(t *testing.T) {
	a := planSite()
	b := a
	b.WiFi.Probe = EPDGProbe{Enabled: true, Address: "epdg.example.net", Resolver: "192.0.2.53"}
	if ch := changedFiles(t, a, b); len(ch) != 0 {
		t.Fatalf("the ePDG check changed files: %v", ch)
	}
	plan := planFor(t, b)
	if r := actionsOf(plan, actRestart); len(r) != 0 {
		t.Fatalf("restarts %v", r)
	}
}

func TestWiFiQoSRestartsOnlyThePCSCF(t *testing.T) {
	a := planSite()
	b := a
	b.WiFi.QoS = WiFiQoSCellular
	ch := changedFiles(t, a, b)
	if !slices.Equal(ch, []string{"/etc/kamailio_pcscf/pcscf.cfg"}) {
		t.Fatalf("changed %v", ch)
	}
	plan := planFor(t, b, ch...)
	if r := actionsOf(plan, actRestart); !slices.Equal(r, []string{"kamailio-pcscf.service"}) {
		t.Fatalf("restarts %v", r)
	}
}

func TestWiFiPoolCheckRendering(t *testing.T) {
	pcscfCfg := func(s Site) string {
		files, err := Render(s)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			if f.Path == "/etc/kamailio_pcscf/pcscf.cfg" {
				return f.Content
			}
		}
		t.Fatal("no pcscf.cfg")
		return ""
	}
	s := testSite()
	c := pcscfCfg(s)
	if !strings.Contains(c, "##!define WITH_WIFI_POOL_CHECK") || strings.Contains(c, "UE_POOLS") || !strings.Contains(c, "##!define WITH_WIFI_QOS") {
		t.Fatalf("without pools / QoS off:\n%s", c)
	}
	s = s.WithUEPools([]string{"10.62.0.0/16", "10.45.0.0/16"})
	s.WiFi.QoS = WiFiQoSCellular
	c = pcscfCfg(s)
	if !strings.Contains(c, "\n#!define WITH_WIFI_POOL_CHECK\n#!define UE_POOLS \"10.62.0.0/16,10.45.0.0/16\"") || !strings.Contains(c, "\n#!define WITH_WIFI_QOS") {
		t.Fatalf("with pools / QoS cellular:\n%s", c)
	}
	// A pool that isn't a prefix never reaches the configuration.
	if _, err := Render(testSite().WithUEPools([]string{"10.62.0.1/16"})); err == nil {
		t.Fatal("a host address accepted as a pool")
	}
	// The pools are not saved with the site.
	b, _ := json.Marshal(s)
	if strings.Contains(string(b), "10.62.0.0") {
		t.Fatal("pools saved with the site")
	}
}

func TestWiFiValidate(t *testing.T) {
	for _, c := range []struct {
		w  WiFi
		ok bool
	}{
		{WiFi{QoS: "off"}, true},
		{WiFi{QoS: "cellular", Probe: EPDGProbe{Enabled: true, Address: "epdg.epc.mnc001.mcc001.pub.3gppnetwork.org", Resolver: "192.0.2.53"}}, true},
		{WiFi{QoS: "on"}, false},
		{WiFi{QoS: "off", Probe: EPDGProbe{Address: "not a name"}}, false},
		{WiFi{QoS: "off", Probe: EPDGProbe{Address: "127.0.0.1"}}, false},
		{WiFi{QoS: "off", Probe: EPDGProbe{Resolver: "dns.example"}}, false},
	} {
		s := testSite()
		s.WiFi = c.w
		s.Normalize()
		if err := s.Validate(); (err == nil) != c.ok {
			t.Errorf("%+v: %v", c.w, err)
		}
		// The Wi-Fi Calling page shows only its own section's problems.
		for _, p := range s.Problems() {
			if !strings.HasPrefix(p, WiFiProblem) {
				t.Errorf("%+v: problem %q lacks the %q prefix", c.w, p, WiFiProblem)
			}
		}
	}
	s := testSite()
	s.MNC = "1"
	if s.EPDGName() != "epdg.epc.mnc1.mcc001.pub.3gppnetwork.org" && testSite().EPDGName() != "epdg.epc.mnc001.mcc001.pub.3gppnetwork.org" {
		t.Fatal(testSite().EPDGName())
	}
}

func TestParsePANIAndCNI(t *testing.T) {
	for _, c := range []struct{ in, acc, mac, cell string }{
		{"IEEE-802.11;i-wlan-node-id=a0b1c2d3e4f5", AccessWiFi, "a0:b1:c2:d3:e4:f5", ""},
		{"IEEE-802.11ac; i-wlan-node-id=\"A0:B1:C2:D3:E4:F5\"", AccessWiFi, "a0:b1:c2:d3:e4:f5", ""},
		{"3GPP-WLAN", AccessWiFi, "", ""},
		{"untrusted-non-3GPP-VIRTUAL-EPC;network-provided", AccessWiFi, "", ""},
		{"3GPP-E-UTRAN-FDD; utran-cell-id-3gpp=0010100010019B01", AccessLTE, "", "0010100010019B01"},
		{"3GPP-NR-FDD;nrcgi=001010000000001", AccessNR, "", "001010000000001"},
		// The other 3GPP-NR values (TS 24.229 7.2A.4).
		{"3GPP-NR-TDD", AccessNR, "", ""},
		{"3gpp-nr-u-fdd", AccessNR, "", ""},
		{"3GPP-NR-SAT", AccessNR, "", ""},
		{"3GPP-NR-REDCAP", AccessNR, "", ""},
		// LTE, and the other 3GPP accesses the P-CSCF counts with it.
		{"3GPP-E-UTRAN-TDD;utran-cell-id-3gpp=0010100010019B01", AccessLTE, "", "0010100010019B01"},
		{"3GPP-WB-E-UTRAN-LEO", AccessLTE, "", ""},
		{"3GPP-UTRAN-FDD", AccessLTE, "", ""},
		{"3GPP-GERAN", AccessLTE, "", ""},
		// Every non-3GPP access is Wi-Fi.
		{"IEEE-802.11ax", AccessWiFi, "", ""},
		{"IEEE-802.3ab", AccessWiFi, "", ""},
		{"3GPP-GAN", AccessWiFi, "", ""},
		{"untrusted-non-3GPP;network-provided", AccessWiFi, "", ""},
		{"trusted-non-3GPP-VIRTUAL-EPC", AccessWiFi, "", ""},
		{"VIRTUAL-no-PS", AccessWiFi, "", ""},
		{"WLAN-no-PS", AccessWiFi, "", ""},
		{"xDSL", AccessWiFi, "", ""},
		{"ADSL2+", AccessWiFi, "", ""},
		{"G.SHDSL", AccessWiFi, "", ""},
		{"VDSL", AccessWiFi, "", ""},
		{"DOCSIS", AccessWiFi, "", ""},
		{"XGPON1", AccessWiFi, "", ""},
		{"DVB-RCS2", AccessWiFi, "", ""},
		{"3GPP2-1X-HRPD", AccessWiFi, "", ""},
		// No UE access: nothing, or the telephone network.
		{"", "", "", ""},
		{"  ", "", "", ""},
		{"GSTN; gstn-location=\"1234\";network-provided", "", "", ""},
		// Only the first entry counts: the UE's, before a network-provided one.
		{"IEEE-802.11, 3GPP-E-UTRAN-FDD;utran-cell-id-3gpp=0010100010019B01;network-provided", AccessWiFi, "", ""},
	} {
		acc, mac, cell := ParsePANI(c.in)
		if acc != c.acc || mac != c.mac || cell != c.cell {
			t.Errorf("%q: %q %q %q", c.in, acc, mac, cell)
		}
	}
	acc, cell, age := ParseCellularNetworkInfo("3GPP-E-UTRAN-FDD;utran-cell-id-3gpp=0010100010019B01;cell-info-age=1200")
	if acc != "3GPP-E-UTRAN-FDD" || cell != "0010100010019B01" || age != 1200 {
		t.Fatal(acc, cell, age)
	}
}

// The record the P-CSCF writes (route UE_ACCESS_REC_JOIN) and reads
// (UE_ACCESS_REC_SPLIT) has the fields ParseUEAccess reads, and the event
// routes it relies on carry the names patches 0029 and 0030 run.
func TestUEAccessRecordMatchesPCSCF(t *testing.T) {
	b, err := templates.ReadFile("templates/kamailio_pcscf/kamailio_pcscf.cfg")
	if err != nil {
		t.Fatal(err)
	}
	cfg := string(b)
	join := regexp.MustCompile(`(?m)^\s*\$var\(ur_new\) = "2\|" \+ (.*);$`).FindStringSubmatch(cfg)
	if join == nil {
		t.Fatal("no record join in the P-CSCF")
	}
	if n := strings.Count(join[1], `+ "|" +`) + 2; n != ueAccessFields {
		t.Fatalf("the P-CSCF writes %d fields, ParseUEAccess reads %d", n, ueAccessFields)
	}
	for i := 1; i < ueAccessFields; i++ {
		if !strings.Contains(cfg, "{s.select,"+strconv.Itoa(i)+",|}") {
			t.Errorf("route UE_ACCESS_REC_SPLIT doesn't read field %d", i)
		}
	}
	if strings.Contains(cfg, "{s.select,"+strconv.Itoa(ueAccessFields)+",|}") {
		t.Errorf("route UE_ACCESS_REC_SPLIT reads a field past %d", ueAccessFields)
	}
	for name, patch := range map[string]string{
		"pcscf:contact-removed": "0029-ims_usrloc_pcscf-contact-removed-event-route.patch",
		"qos:access-change":     "0030-ims_qos-access-change-event-route.patch",
	} {
		if !strings.Contains(cfg, "event_route["+name+"]") {
			t.Errorf("no event_route[%s] in the P-CSCF", name)
		}
		p, err := os.ReadFile("../../packaging/kamailio/patches/" + patch)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(p), `"`+name+`"`) {
			t.Errorf("%s doesn't run %s", patch, name)
		}
	}
}

// With ims_qos recv_mode 1 and delete_contact_on_rx_failure, the end of the
// registration Rx session of a contact the UE replaced (a re-registration
// with new IPsec SAs) would de-register its new contact, and its access
// record with it; and the PCRF's end of the UE's session would miss that new
// contact, which holds no Rx session. Patch 0031 marks a session ims_qos ends
// because its contact went (its end changes no contact) and, when the packet
// core ends one, de-registers every live contact from the UE's address.
func TestRxRegSessionEndContacts(t *testing.T) {
	b, err := templates.ReadFile("templates/kamailio_pcscf/kamailio_pcscf.cfg")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `modparam("ims_qos", "recv_mode", 1)`) {
		t.Skip("the P-CSCF no longer sets ims_qos recv_mode 1")
	}
	p, err := os.ReadFile("../../packaging/kamailio/patches/0031-ims_qos-rx-reg-session-end-contacts.patch")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"+						sd->ended_for_contact = 1;", "+						if(p_session_data->ended_for_contact) {", "+	ul.walk_pcontacts(rx_reg_addr_contact, &a);"} {
		if !strings.Contains(string(p), s) {
			t.Errorf("patch 0031 lacks %q", s)
		}
	}
}

// Kamailio's config parser reads an event_route name as
// [a-zA-Z][0-9a-zA-Z-]*(:[a-zA-Z][0-9a-zA-Z_-]*)+: a '_' before the first ':'
// makes it skip ahead (event_route[ims_qos:x] becomes qos:x), so the module
// never finds the route under its own name. Every name in the templates
// must parse whole.
func TestEventRouteNamesParse(t *testing.T) {
	name := regexp.MustCompile(`^[a-zA-Z][0-9a-zA-Z-]*(:[a-zA-Z][0-9a-zA-Z_-]*)+$`)
	use := regexp.MustCompile(`(?m)^\s*event_route\[([^\]]+)\]`)
	n := 0
	err := fs.WalkDir(templates, "templates", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := templates.ReadFile(p)
		if err != nil {
			return err
		}
		for _, m := range use.FindAllStringSubmatch(string(b), -1) {
			n++
			if !name.MatchString(m[1]) {
				t.Errorf("%s: event_route[%s] does not parse as one name", p, m[1])
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if n == 0 {
		t.Fatal("no event_route in the templates")
	}
}

// The P-CSCF says Wi-Fi for exactly the values ParsePANI does: both of its
// tests (route UE_ON_NR and WIFI_POOL_CHECK) use PANIWiFiKamailioRegex.
func TestPANIWiFiRegexMatchesPCSCF(t *testing.T) {
	b, err := templates.ReadFile("templates/kamailio_pcscf/kamailio_pcscf.cfg")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(b), `=~ "`+PANIWiFiKamailioRegex+`"`); n != 2 {
		t.Fatalf("the P-CSCF matches Wi-Fi with %q %d times, want 2 (UE_ON_NR, WIFI_POOL_CHECK)", PANIWiFiKamailioRegex, n)
	}
	if strings.Contains(string(b), "IEEE-802[.]11|") {
		t.Fatal("an older Wi-Fi regex is left in the P-CSCF")
	}
	// The POSIX form reads the same values as Go's.
	posix := regexp.MustCompile("(?i)" + PANIWiFiKamailioRegex)
	for _, v := range []string{"IEEE-802.11", "IEEE-802.3", "3GPP-WLAN", "untrusted-non-3GPP-VIRTUAL-EPC", "DOCSIS", "G.SHDSL", "3GPP2-1X"} {
		acc, _, _ := ParsePANI(v)
		if !posix.MatchString(v) || acc != AccessWiFi {
			t.Errorf("%s: POSIX %v, ParsePANI %q", v, posix.MatchString(v), acc)
		}
	}
	for _, v := range []string{"3GPP-NR-FDD", "3GPP-E-UTRAN-FDD", "IEEE-802x", "GSHDSL"} {
		if posix.MatchString(v) {
			t.Errorf("%s matches the Wi-Fi regex", v)
		}
	}
}

type fakeKam struct{ tables map[string]string }

func (f fakeKam) KamailioRPC(_ context.Context, role, method string, params ...any) (json.RawMessage, error) {
	if role != "pcscf" || method != "htable.dump" {
		return nil, net.ErrClosed
	}
	return json.RawMessage(f.tables[params[0].(string)]), nil
}

func TestReadAccess(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	until := "1800003600"
	dump := `[{"entry":1,"size":2,"slot":[` +
		`{"name":"10.62.0.5","value":"wifi|1799999000|` + until + `|udp|sip:001010000009903@ims.mnc001.mcc001.3gppnetwork.org|3GPP-E-UTRAN-FDD;utran-cell-id-3gpp=0010100010019B01;cell-info-age=60|IEEE-802.11;i-wlan-node-id=a0b1c2d3e4f5","type":"str"},` +
		`{"name":"10.62.0.6","value":"lte|1799999000|` + until + `|tcp|sip:+15550009901@ims.mnc001.mcc001.3gppnetwork.org||3GPP-E-UTRAN-FDD; utran-cell-id-3gpp=0010100010019B01","type":"str"}]},` +
		`{"entry":3,"size":1,"slot":[{"name":"10.45.0.9","value":"nr|1799999000|1799999500|udp|sip:x@d||3GPP-NR-FDD","type":"str"}]}]`
	bad := `{"entry":0,"size":1,"slot":[{"name":"10.61.0.2","value":"1799999000|1799999900|3|sip:001010000009904@ims.mnc001.mcc001.3gppnetwork.org|IEEE-802.11","type":"str"}]}`
	st := ReadAccess(context.Background(), fakeKam{map[string]string{"ue_acc": dump, "wifi_bad_apn": bad}}, testSite(), []string{"10.62.0.0/16"}, now)
	if !st.Available || st.WiFi != 1 || st.LTE != 1 || st.NR != 0 || len(st.UEs) != 2 {
		t.Fatalf("%+v", st)
	}
	w := st.UEs[1]
	if w.Access != AccessWiFi || w.APMAC != "a0:b1:c2:d3:e4:f5" || w.LastCell != "0010100010019B01" || w.LastCellAgeSeconds != 60 || w.InUEPool == nil || !*w.InUEPool {
		t.Fatalf("%+v", w)
	}
	if len(st.WrongAPN) != 1 || st.WrongAPN[0].Count != 3 || st.WrongAPN[0].UEIP != "10.61.0.2" {
		t.Fatalf("%+v", st.WrongAPN)
	}
	sub := st.ForIdentities([]string{"001010000009903"})
	if len(sub.UEs) != 1 || sub.WiFi != 1 || len(sub.WrongAPN) != 0 {
		t.Fatalf("%+v", sub)
	}
	if sub = st.ForIdentities([]string{"+15550009901"}); len(sub.UEs) != 1 || sub.LTE != 1 {
		t.Fatalf("%+v", sub)
	}
	if sub = st.ForIdentities([]string{"001010000009904"}); len(sub.WrongAPN) != 1 {
		t.Fatalf("%+v", sub)
	}
	// The first layout has no packet core report: SIP only, from the
	// REGISTER's P-Access-Network-Info.
	if st.SIPOnly != 2 || st.PolicyReported != 0 || w.Source != AccessSourceSIP || w.SIPAt == nil || !w.ConfirmedAt.Equal(w.UpdatedAt) {
		t.Fatalf("%+v", st)
	}
	// An empty table and a missing one.
	st = ReadAccess(context.Background(), fakeKam{map[string]string{"ue_acc": "[]"}}, testSite(), nil, now)
	if !st.Available || len(st.UEs) != 0 || len(st.WrongAPN) != 0 {
		t.Fatalf("%+v", st)
	}
}

// ikeResponder answers IKE_SA_INIT requests on a local UDP port with what
// reply() builds, for the probe's classification.
func ikeResponder(t *testing.T, reply func(req []byte) []byte) netip.AddrPort {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	go func() {
		buf := make([]byte, 4096)
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			if r := reply(buf[:n]); r != nil {
				_, _ = pc.WriteTo(r, from)
			}
		}
	}()
	return netip.MustParseAddrPort(pc.LocalAddr().String())
}

func ikeReply(req []byte, payloads ...[]byte) []byte {
	h := make([]byte, 28)
	copy(h, req[:8])
	copy(h[8:], []byte{1, 2, 3, 4, 5, 6, 7, 8})
	h[17], h[18], h[19] = 0x20, ikeSAInit, 0x20
	var body []byte
	for i, p := range payloads {
		next := byte(0)
		if i+1 < len(payloads) {
			next = payloads[i+1][0]
		}
		body = append(body, payload(next, p[1:])...)
	}
	if len(payloads) > 0 {
		h[16] = payloads[0][0]
	}
	binary.BigEndian.PutUint32(h[24:], uint32(28+len(body)))
	return append(h, body...)
}

func TestIKEPingClassifies(t *testing.T) {
	// A chosen proposal: AES-CBC-256, PRF-HMAC-SHA2-256, HMAC-SHA2-256-128, MODP-2048.
	sa := []byte{0, 0, 0, 44, 1, 1, 0, 4,
		3, 0, 0, 12, 1, 0, 0, 12, 0x80, 14, 1, 0,
		3, 0, 0, 8, 2, 0, 0, 5,
		3, 0, 0, 8, 3, 0, 0, 12,
		0, 0, 0, 8, 4, 0, 0, 14}
	ok := ikeResponder(t, func(req []byte) []byte {
		if _, err := parseSAInitReply(append(append([]byte{}, req[:17]...), append([]byte{0x20, ikeSAInit, 0x20}, req[20:]...)...), [8]byte(req[:8])); err != nil {
			t.Errorf("our own request does not parse: %v", err)
		}
		return ikeReply(req, append([]byte{ikeSA}, sa...), append([]byte{ikeKE}, 0, 14, 0, 0, 1, 2), append([]byte{ikeNotify}, notifyBody(notifyNATSrc, make([]byte, 20))...))
	})
	p := ikePing(context.Background(), ok)
	if p.Result != "ok" || !slices.Equal(p.Chosen, []string{"AES-CBC-256", "PRF-HMAC-SHA2-256", "HMAC-SHA2-256-128", "MODP-2048"}) || !p.NATT {
		t.Fatalf("%+v", p)
	}
	np := ikeResponder(t, func(req []byte) []byte {
		return ikeReply(req, append([]byte{ikeNotify}, notifyBody(notifyNoProposal, nil)...))
	})
	if p := ikePing(context.Background(), np); p.Result != "no_proposal_chosen" {
		t.Fatalf("%+v", p)
	}
	// INVALID_KE_PAYLOAD for group 19: the probe asks again with ECP-256.
	groups := []int{}
	ke := ikeResponder(t, func(req []byte) []byte {
		g := keGroup(req)
		groups = append(groups, g)
		if g != 19 {
			return ikeReply(req, append([]byte{ikeNotify}, notifyBody(notifyInvalidKE, []byte{0, 19})...))
		}
		return ikeReply(req, append([]byte{ikeSA}, sa...))
	})
	if p := ikePing(context.Background(), ke); p.Result != "ok" || !slices.Equal(groups, []int{14, 19}) {
		t.Fatalf("%+v %v", p, groups)
	}
	// Nothing listening: ICMP port unreachable.
	pc, _ := net.ListenPacket("udp", "127.0.0.1:0")
	closed := netip.MustParseAddrPort(pc.LocalAddr().String())
	pc.Close()
	if p := ikePing(context.Background(), closed); p.Result != "unreachable" {
		t.Fatalf("%+v", p)
	}
}

// keGroup reads the DH group of a request's KE payload.
func keGroup(req []byte) int {
	next, off := int(req[16]), 28
	for next != 0 && off+4 <= len(req) {
		plen := int(binary.BigEndian.Uint16(req[off+2:]))
		if next == ikeKE {
			return int(binary.BigEndian.Uint16(req[off+4:]))
		}
		next, off = int(req[off]), off+plen
	}
	return 0
}

// A resolver that answers 127.0.0.1 (as public DNS does for the ePDG names
// of test PLMNs) is reported as a sinkhole, and loopback is never probed.
func TestProbeSinkhole(t *testing.T) {
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	go func() {
		buf := make([]byte, 512)
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			q := buf[:n]
			if n < 12 {
				continue
			}
			end := 12
			for end < n && q[end] != 0 {
				end += int(q[end]) + 1
			}
			end += 5 // root label, QTYPE, QCLASS
			resp := append([]byte{}, q[:end]...)
			resp[2], resp[3] = 0x81, 0x80
			binary.BigEndian.PutUint16(resp[4:], 1)
			qtype := binary.BigEndian.Uint16(q[end-4:])
			if qtype == 1 {
				binary.BigEndian.PutUint16(resp[6:], 1)
				resp = append(resp, 0xc0, 0x0c, 0, 1, 0, 1, 0, 0, 0, 60, 0, 4, 127, 0, 0, 1)
			} else {
				binary.BigEndian.PutUint16(resp[6:], 0)
			}
			binary.BigEndian.PutUint16(resp[8:], 0)
			binary.BigEndian.PutUint16(resp[10:], 0)
			_, _ = pc.WriteTo(resp, from)
		}
	}()
	old := dnsPort
	dnsPort = strconv.Itoa(pc.LocalAddr().(*net.UDPAddr).Port)
	defer func() { dnsPort = old }()
	s := testSite()
	s.WiFi.Probe = EPDGProbe{Enabled: true, Resolver: "127.0.0.1"}
	r := ProbeEPDG(context.Background(), s, 5*time.Second)
	if r.Status != "fail" || len(r.IKE) != 0 || r.DNS == nil || !slices.Equal(r.DNS.Addresses, []string{"127.0.0.1"}) || !strings.Contains(r.Summary, "sinkhole") {
		t.Fatalf("%+v %+v", r, r.DNS)
	}
}

// The record route UE_ACCESS_REC_JOIN writes: a UE that registered on Wi-Fi
// and was then reported on LTE by the PCRF, one the PCF reported on Wi-Fi,
// and one that never sent P-Access-Network-Info.
func TestParseUEAccessRecord(t *testing.T) {
	rx := "2|lte|rx|1800000200|1800000200|1800000000|1800003600|udp|sip:001010000009903@ims.mnc001.mcc001.3gppnetwork.org|1800000000|rx|1800000200|lte|5|1004|192.0.2.50|8200f110|3GPP-E-UTRAN-FDD;utran-cell-id-3gpp=0010100010019B01|IEEE-802.11;i-wlan-node-id=a0b1c2d3e4f5"
	u, ok := ParseUEAccess("10.62.0.5", rx)
	if !ok || u.Access != AccessLTE || u.Source != AccessSourceRx || u.ConfirmedAt.Unix() != 1800000200 || u.ChangedAt.Unix() != 1800000200 ||
		u.UpdatedAt.Unix() != 1800000000 || u.ExpiresAt.Unix() != 1800003600 || u.Transport != "udp" || u.SIPAt == nil || u.SIPAt.Unix() != 1800000000 {
		t.Fatalf("%v %+v", ok, u)
	}
	p := u.Policy
	if p == nil || p.Source != AccessSourceRx || p.At.Unix() != 1800000200 || p.Access != AccessLTE || p.AccessType != "3GPP-EPS (5)" ||
		p.RATType != "EUTRAN (1004)" || p.AccessGateway != "192.0.2.50" || p.UserLocation != "8200f110" {
		t.Fatalf("%+v", p)
	}
	// The P-Access-Network-Info kept is the last SIP fact's, Wi-Fi.
	if u.APMAC != "a0:b1:c2:d3:e4:f5" || u.LastCell != "0010100010019B01" {
		t.Fatalf("%+v", u)
	}
	n5 := "2|wifi|n5|1800000300|1800000300|1800000000|1800003600|tcp|sip:x@d|1800000000|n5|1800000300|wifi|NON_3GPP_ACCESS|WLAN|198.51.100.7|||3GPP-NR-FDD"
	if u, ok = ParseUEAccess("10.45.0.9", n5); !ok || u.Access != AccessWiFi || u.Policy == nil || u.Policy.AccessType != "NON_3GPP_ACCESS" ||
		u.Policy.RATType != "WLAN" || u.Policy.AccessGateway != "198.51.100.7" || u.Transport != "tcp" {
		t.Fatalf("%v %+v %+v", ok, u, u.Policy)
	}
	none := "2|lte|none|1800000000|1800000000|1800000000|1800003600|udp|sip:y@d|0||0|||||||"
	if u, ok = ParseUEAccess("10.45.0.10", none); !ok || u.Source != AccessSourceNone || u.SIPAt != nil || u.Policy != nil || u.PANI != "" {
		t.Fatalf("%v %+v", ok, u)
	}
	// Too few fields, an unknown access.
	if _, ok = ParseUEAccess("10.45.0.10", "2|lte|sip|1"); ok {
		t.Fatal("short record taken")
	}
	if _, ok = ParseUEAccess("10.45.0.10", strings.Replace(none, "|lte|", "|5g|", 1)); ok {
		t.Fatal("unknown access taken")
	}
	// Counts: one reported by the packet core, one SIP only.
	dump := `{"entry":0,"size":2,"slot":[{"name":"10.62.0.5","value":"` + rx + `","type":"str"},{"name":"10.45.0.10","value":"` + none + `","type":"str"}]}`
	st := ReadAccess(context.Background(), fakeKam{map[string]string{"ue_acc": dump}}, testSite(), nil, time.Unix(1_800_000_400, 0))
	if st.LTE != 2 || st.PolicyReported != 1 || st.SIPOnly != 1 {
		t.Fatalf("%+v", st)
	}
	if sub := st.ForIdentities([]string{"001010000009903"}); sub.PolicyReported != 1 || sub.SIPOnly != 0 {
		t.Fatalf("%+v", sub)
	}
}

func TestRxTypeNames(t *testing.T) {
	for v, want := range map[string]string{"0": "WLAN (0)", "1006": "NR (1006)", "1039": "NR-REDCAP (1039)", "2003": "EHRPD (2003)", "77": "77", "": ""} {
		if got := RxRATTypeName(v); got != want {
			t.Errorf("RAT %q: %q", v, got)
		}
	}
	for v, want := range map[string]string{"5": "3GPP-EPS (5)", "6": "Non-3GPP-EPS (6)", "8": "3GPP-5GS (8)", "x": "x"} {
		if got := RxIPCANTypeName(v); got != want {
			t.Errorf("IP-CAN %q: %q", v, got)
		}
	}
}

func TestForIdentitiesTakesFullIdentities(t *testing.T) {
	st := &AccessState{Available: true, UEs: []UEAccess{
		{UEIP: "10.62.0.5", Access: AccessWiFi, IMPU: "sip:001010000009903@ims.mnc001.mcc001.3gppnetwork.org"},
		{UEIP: "10.62.0.6", Access: AccessLTE, IMPU: "tel:+15550009901"},
	}}
	for _, id := range []string{"sip:001010000009903@ims.mnc001.mcc001.3gppnetwork.org", "001010000009903@ims.mnc001.mcc001.3gppnetwork.org", "001010000009903"} {
		if sub := st.ForIdentities([]string{id}); len(sub.UEs) != 1 || sub.WiFi != 1 {
			t.Errorf("%s: %+v", id, sub)
		}
	}
	for _, id := range []string{"tel:+15550009901", "sip:+15550009901@ims.mnc001.mcc001.3gppnetwork.org;user=phone", "15550009901"} {
		if sub := st.ForIdentities([]string{id}); len(sub.UEs) != 1 || sub.LTE != 1 {
			t.Errorf("%s: %+v", id, sub)
		}
	}
}
