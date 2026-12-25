package tracing

import (
	"io"
	"iter"
	"log/slog"
	"net/netip"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/paulmataruso/easyims/internal/diameter"
	"github.com/paulmataruso/easyims/internal/ims"
	"github.com/paulmataruso/easyims/internal/tracing/wire"
)

// The anonymised development site of the wire fixtures.
func fixtureSite() ims.Site {
	s := ims.Defaults()
	s.PCSCF.IP = "203.0.113.20"
	s.Rx.PeerIP = "192.0.2.30"
	s.SCSCF.ASIP = "127.0.1.6" // a TAS, so its role resolves
	return s
}

// fixtureRows runs a capture fixture through the same path as a live
// capture: reassembly, masking, decoding, de-duplication.
func fixtureRows(t *testing.T, name string) []*msgRow {
	t.Helper()
	f, err := os.Open("wire/testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	r, err := wire.NewPcapReader(f)
	if err != nil {
		t.Fatal(err)
	}
	s := New(nil, nil, nil, nil, slog.New(slog.DiscardHandler))
	s.sess = Session{Active: true, Scope: "all"}
	topo := newTopology(fixtureSite())
	var rows []*msgRow
	a := wire.NewAssembler(topo.classify, false)
	a.OnUnit = func(u *wire.Unit) {
		if u.Partial {
			return
		}
		if row := s.prepare(rawMsg{ts: u.TS, source: "capture", kind: u.Kind, transport: u.Transport, src: u.Src, dst: u.Dst, data: u.Data}); row != nil {
			rows = append(rows, row)
		}
	}
	for i := int64(0); ; i++ {
		fr, err := r.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		a.Add(i, &fr)
	}
	a.Flush()
	return rows
}

func dialogsOf(rows []*msgRow) map[string]*dialogRow {
	out := map[string]*dialogRow{}
	for _, r := range rows {
		d := out[r.dkey]
		if d == nil {
			d = &dialogRow{DKey: r.dkey}
			out[r.dkey] = d
		}
		d.apply(r)
	}
	return out
}

func TestDialogsFromCapture(t *testing.T) {
	rows := fixtureRows(t, "icscf_register_cx.pcap")
	ds := dialogsOf(rows)
	var unknownReg, goodReg, uar *dialogRow
	for _, d := range ds {
		switch {
		case d.Kind == "registration" && strings.Contains(d.From, "001010000009999"):
			unknownReg = d
		case d.Kind == "registration" && strings.Contains(d.From, "001010000000001"):
			goodReg = d
		case d.Kind == "diameter" && d.Method == "UAR" && d.Failed:
			uar = d
		}
		if strings.Contains(d.Search, "\x00") {
			t.Errorf("binary in search text of %s", d.DKey)
		}
	}
	if unknownReg == nil || unknownReg.State != "failed" || unknownReg.FinalStatus != 403 || !unknownReg.Failed {
		t.Fatalf("unknown user's REGISTER: %+v", unknownReg)
	}
	if goodReg == nil || goodReg.State != "challenged" || goodReg.FinalStatus != 401 || goodReg.Failed {
		t.Fatalf("provisioned user's REGISTER: %+v", goodReg)
	}
	if uar == nil || uar.FinalStatus != 5001 || uar.FinalReason != "DIAMETER_ERROR_USER_UNKNOWN" {
		t.Fatalf("failed UAR session: %+v", uar)
	}
	// No key or vector survives into what would be stored.
	ck := regexp.MustCompile(`(ck|ik)="[0-9a-f]{32}"`)
	for _, r := range rows {
		if r.Proto == "sip" && ck.Match(r.Payload) {
			t.Errorf("stored SIP still carries a key: %s", r.Summary)
		}
		if r.Proto == "diameter" && r.Method == "MAA" {
			for _, rg := range wire.DiameterMaskRanges(r.Payload) {
				for _, b := range r.Payload[rg.Off : rg.Off+rg.Len] {
					if b != 0 {
						t.Fatal("stored MAA carries authentication data")
					}
				}
			}
		}
	}
}

func TestDedupeAndScope(t *testing.T) {
	s := New(nil, nil, nil, nil, slog.New(slog.DiscardHandler))
	s.sess = Session{Active: true, Scope: "user", Value: "+15550000005"}
	rows := fixtureRows(t, "pcscf_register_invite.pcap")
	msg := rows[0]
	for _, r := range rows {
		if r.Method == "INVITE" && r.IsRequest {
			msg = r
		}
	}
	raw := rawMsg{ts: msg.TS, source: "siptrace", node: "pcscf", kind: wire.KindSIP, transport: "udp", src: msg.Src, dst: msg.Dst, data: msg.Payload}
	if s.prepare(raw) == nil {
		t.Fatal("the INVITE to the scoped number was not kept")
	}
	if s.prepare(raw) != nil || s.duplicates.Load() != 1 {
		t.Fatal("the same message reported twice was kept twice")
	}
	other := rows[0] // OPTIONS from the UE: out of scope
	if s.prepare(rawMsg{ts: other.TS, kind: wire.KindSIP, src: other.Src, dst: other.Dst, data: other.Payload}) != nil {
		t.Error("an out-of-scope message was kept")
	}
}

func TestLadderLabels(t *testing.T) {
	rows := fixtureRows(t, "icscf_register_cx.pcap")
	l := newLabeller(newTopology(fixtureSite()))
	l.learn(rows)
	seen := map[string]bool{}
	for _, m := range rows {
		sr, dr := l.roleOf(m.Src, m.Proto), l.roleOf(m.Dst, m.Proto)
		from := l.parts[l.column(m.Src, dr, m.Proto)].Label
		to := l.parts[l.column(m.Dst, sr, m.Proto)].Label
		seen[m.Method+" "+from+"→"+to] = true
	}
	for _, want := range []string{"UAR I-CSCF→HSS", "UAA HSS→I-CSCF", "MAR S-CSCF→HSS", "MAA HSS→S-CSCF", "REGISTER I-CSCF→S-CSCF"} {
		if !seen[want] {
			t.Errorf("no %q arrow; have %v", want, seen)
		}
	}
}

func TestTopologyPorts(t *testing.T) {
	tp := newTopology(fixtureSite())
	if tp.role(netip.MustParseAddrPort("127.0.1.3:3868")) != RoleHSS || tp.role(netip.MustParseAddrPort("192.0.2.30:3868")) != RolePCRF ||
		tp.role(netip.MustParseAddrPort("203.0.113.20:5100")) != RolePCSCF || tp.role(netip.MustParseAddrPort("127.0.1.6:5060")) != RoleTAS || tp.role(netip.MustParseAddrPort("127.0.1.4:5060")) != RolePSTN {
		t.Error("site addresses not resolved")
	}
	if tp.classify(netip.MustParseAddrPort("127.0.0.1:40000"), netip.MustParseAddrPort("127.0.1.3:3868"), "tcp") != wire.KindDiameter ||
		tp.classify(netip.MustParseAddrPort("192.0.2.145:5060"), netip.MustParseAddrPort("203.0.113.20:5060"), "udp") != wire.KindSIP {
		t.Error("classification")
	}
}

// With charging on, the Ro peers are capture ports and the OCS column: the
// OCS (by address and port, so a PCRF on the same host stays the PCRF), or
// in CHF mode the gateway on its loopback address.
func TestTopologyCharging(t *testing.T) {
	s := fixtureSite()
	s.Charging.Enabled = true
	s.Charging.Mode = ims.ChargingModeOCS
	s.Charging.OCS.Peers = []ims.OCSPeer{{Host: "ocs.example.net", IP: "192.0.2.30", Port: 3878, Transport: "tcp", Metric: 1}}
	tp := newTopology(s)
	if r := tp.role(netip.MustParseAddrPort("192.0.2.30:3878")); r != RoleOCS {
		t.Errorf("OCS port: role %q", r)
	}
	if r := tp.role(netip.MustParseAddrPort("192.0.2.30:3868")); r != RolePCRF {
		t.Errorf("PCRF on the OCS's host: role %q", r)
	}
	if tp.classify(netip.MustParseAddrPort("203.0.113.20:40000"), netip.MustParseAddrPort("192.0.2.30:3878"), "tcp") != wire.KindDiameter {
		t.Error("Ro to the OCS is not classified as Diameter")
	}
	if r := tp.hostRoleOf("ocs.example.net"); r != RoleOCS {
		t.Errorf("OCS Origin-Host: role %q", r)
	}
	s.Charging.Mode = ims.ChargingModeCHF
	s.Charging.CHF.GatewayIP, s.Charging.CHF.GatewayPort = "127.0.1.8", 3868
	tp = newTopology(s)
	if r := tp.role(netip.MustParseAddrPort("127.0.1.8:3868")); r != RoleOCS {
		t.Errorf("CHF gateway: role %q", r)
	}
	n := s
	n.Normalize() // the domain comes from the MCC and MNC
	if r := tp.hostRoleOf(n.ChargingGatewayHost()); r != RoleOCS {
		t.Errorf("gateway Origin-Host: role %q", r)
	}
}

// The S-CSCF's CCRs leave from the host address, which is also the
// P-CSCF's: the arrow starts at the S-CSCF (its Origin-Host), not the
// P-CSCF, and the CCA goes back to it.
func TestLadderLabelsCCR(t *testing.T) {
	s := fixtureSite()
	s.Charging.Enabled = true
	s.Charging.OCS.Peers = []ims.OCSPeer{{Host: "ocs.example.net", IP: "192.0.2.40", Port: 3878, Transport: "tcp", Metric: 1}}
	n := s
	n.Normalize()
	enc := func(m *diameter.Message) []byte {
		b, err := m.Encode()
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	cl, ocs := netip.MustParseAddrPort("203.0.113.20:41000"), netip.MustParseAddrPort("192.0.2.40:3878")
	ccr := &diameter.Message{Flags: diameter.FlagRequest, Code: diameter.CmdCreditControl, AppID: 4}
	ccr.Add(diameter.UTF8String(diameter.CodeSessionID, "s1"), diameter.UTF8String(diameter.CodeOriginHost, "scscf."+n.Domain),
		diameter.UTF8String(diameter.CodeOriginRealm, n.Domain), diameter.UTF8String(diameter.CodeDestinationRealm, "example.net"))
	cca := &diameter.Message{Code: diameter.CmdCreditControl, AppID: 4}
	cca.Add(diameter.UTF8String(diameter.CodeSessionID, "s1"), diameter.Unsigned32(diameter.CodeResultCode, 2001),
		diameter.UTF8String(diameter.CodeOriginHost, "ocs.example.net"), diameter.UTF8String(diameter.CodeOriginRealm, "example.net"))
	rows := []*msgRow{
		{Proto: "diameter", Src: cl, Dst: ocs, Method: "CCR", IsRequest: true, Payload: enc(ccr)},
		{Proto: "diameter", Src: ocs, Dst: cl, Method: "CCA", Payload: enc(cca)},
	}
	l := newLabeller(newTopology(s))
	l.learn(rows)
	var got []string
	for _, m := range rows {
		sr, dr := l.roleOf(m.Src, m.Proto), l.roleOf(m.Dst, m.Proto)
		got = append(got, m.Method+" "+l.parts[l.column(m.Src, dr, m.Proto)].Label+"→"+l.parts[l.column(m.Dst, sr, m.Proto)].Label)
	}
	if want := []string{"CCR S-CSCF→OCS", "CCA OCS→S-CSCF"}; !slices.Equal(got, want) {
		t.Errorf("arrows %v, want %v", got, want)
	}
}

// The CSCF templates send HEPv3 with per-role capture ids to the collector,
// mirror at the network layer, and keep script tracing compiled out.
func TestTemplatesFeedCollector(t *testing.T) {
	files, err := ims.Render(fixtureSite())
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"pcscf": "101", "icscf": "102", "scscf": "103"}
	found := 0
	for _, f := range files {
		for role, id := range want {
			if !strings.HasSuffix(f.Path, "/kamailio_"+role+"/"+role+".cfg") {
				continue
			}
			found++
			if !strings.Contains(f.Content, `#!define CAPTURE_NODE "sip:`+CollectorAddr.String()+`"`) {
				t.Errorf("%s: CAPTURE_NODE is not the collector", f.Path)
			}
			if !strings.Contains(f.Content, "#!define HEP_CAPTURE_ID "+id+"\n") || captureIDs[uint32(atoi(id))] != role {
				t.Errorf("%s: capture id", f.Path)
			}
		}
		for role := range want {
			if strings.HasSuffix(f.Path, "/kamailio_"+role+".cfg") {
				found++
				for _, p := range []string{`"hep_version", 3`, `"hep_capture_id", HEP_CAPTURE_ID`, `"trace_mode", 1`, `"trace_on", 0`} {
					if !strings.Contains(f.Content, p) {
						t.Errorf("%s: missing %s", f.Path, p)
					}
				}
				if !regexp.MustCompile(`#!ifdef CAPTURE_SCRIPT_MODE\n(?:\s*#[^\n]*\n)*\s*setflag\(FLT_CAPTURE\);`).MatchString(f.Content) {
					t.Errorf("%s: script tracing is not compiled out", f.Path)
				}
			}
		}
	}
	if found != 6 {
		t.Errorf("found %d of 6 CSCF files", found)
	}
}

func atoi(s string) int {
	n := 0
	for _, c := range s {
		n = n*10 + int(c-'0')
	}
	return n
}

func TestLocalAddrs(t *testing.T) {
	calls := 0
	l := localAddrs{bind: func(a netip.Addr) bool {
		calls++
		return a == netip.MustParseAddr("198.51.100.220")
	}}
	for _, c := range []struct {
		addr string
		want bool
	}{
		{"127.0.0.1", true},
		{"127.0.1.2", true},
		{"::ffff:198.51.100.220", true},
		{"198.51.100.220", true},
		{"198.51.100.221", false},
		{"198.51.100.221", false},
	} {
		if got := l.has(netip.MustParseAddr(c.addr)); got != c.want {
			t.Errorf("has(%s) = %v, want %v", c.addr, got, c.want)
		}
	}
	if calls != 2 {
		t.Errorf("bind tried %d times, want 2 (each address once)", calls)
	}
	if !canBind(netip.MustParseAddr("127.0.0.1")) || canBind(netip.MustParseAddr("192.0.2.1")) {
		t.Error("canBind: 127.0.0.1 must bind and 192.0.2.1 (TEST-NET-1) must not")
	}
}

func TestPSTNHEPCollector(t *testing.T) {
	if ims.HEPCollector != CollectorAddr.String() {
		t.Fatalf("hep.conf sends to %s, the collector listens on %s", ims.HEPCollector, CollectorAddr)
	}
	if captureIDs[ims.HEPCaptureIDPSTN] != rolePSTN || nodeRoles[rolePSTN] != RolePSTN {
		t.Fatal("the PSTN gateway's HEP capture id doesn't map to its role")
	}
}

func TestFixPSTN(t *testing.T) {
	s := fixtureSite()
	s.PSTN.Carriers = []ims.Carrier{
		{ID: "a", Enabled: true, BindIP: "203.0.113.20", BindPort: 5080, Hosts: []string{"198.51.100.7:5060"}},
		{ID: "b", Enabled: true, BindIP: "203.0.113.20", BindPort: 5082, Hosts: []string{"sip.carrier.example"}, Match: []string{"192.0.2.128/25"}},
	}
	tp := newTopology(s)
	ap := netip.MustParseAddrPort
	for _, c := range []struct{ src, dst, wantSrc, wantDst string }{
		// to the I-CSCF: Asterisk says 127.0.0.1:5060
		{"127.0.0.1:5060", "127.0.1.1:4060", "127.0.1.4:5060", "127.0.1.1:4060"},
		{"127.0.1.2:6060", "127.0.0.1:5060", "127.0.1.2:6060", "127.0.1.4:5060"},
		// from carrier a: Asterisk says the P-CSCF's address
		{"198.51.100.7:5060", "203.0.113.20:5060", "198.51.100.7:5060", "203.0.113.20:5080"},
		// to carrier b, matched by CIDR
		{"203.0.113.20:5060", "192.0.2.200:5060", "203.0.113.20:5082", "192.0.2.200:5060"},
	} {
		src, dst := tp.fixPSTN(ap(c.src), ap(c.dst))
		if src != ap(c.wantSrc) || dst != ap(c.wantDst) {
			t.Errorf("%s > %s: got %s > %s, want %s > %s", c.src, c.dst, src, dst, c.wantSrc, c.wantDst)
		}
	}
}

// A carrier trunk on the P-CSCF's address must not hide the P-CSCF's
// protected ports, and a carrier sharing the PCRF's host is a carrier.
func TestTrunkOnPCSCFAddress(t *testing.T) {
	s := fixtureSite()
	s.Rx.Enabled = true
	s.PSTN.Carriers = []ims.Carrier{{ID: "lab", Name: "Lab", Enabled: true, BindIP: s.PCSCF.IP, BindPort: 5080, Hosts: []string{s.Rx.PeerIP + ":5062"}}}
	tp := newTopology(s)
	ap := netip.MustParseAddrPort
	if r := tp.roleProto(ap(s.PCSCF.IP+":6104"), "sip"); r != RolePCSCF {
		t.Errorf("protected port 6104: %q", r)
	}
	if r := tp.roleProto(ap(s.PCSCF.IP+":5080"), "sip"); r != RolePSTN {
		t.Errorf("trunk port: %q", r)
	}
	if r := tp.roleProto(ap(s.Rx.PeerIP+":5062"), "sip"); r != "" {
		t.Errorf("SIP from the PCRF's host: %q", r)
	}
	l := newLabeller(tp)
	if p := l.parts[l.column(ap(s.Rx.PeerIP+":5062"), RolePSTN, "sip")]; p.Role != RoleCarrier || p.Label != "Carrier Lab" {
		t.Errorf("carrier column: %+v", p)
	}
}

// A PSTN breakout: the S-CSCF asks the I-CSCF first, gets its 604 and
// routes the call to the PSTN gateway, whose 200 reaches the UE. The
// call is settled by the 200 the UE got, not by the 604.
func TestSettledByTheOriginatorsAnswer(t *testing.T) {
	statuses := []int{604, 200, 200, 200}
	to := []string{RoleSCSCF, RoleSCSCF, RolePCSCF, "UE1"}
	if i := settledBy(statuses, to, "UE1"); i != 3 {
		t.Errorf("settled by %d, want the 200 to UE1", i)
	}
	// The originator's answer is a failure: it settles the call.
	if i := settledBy([]int{486, 486, 486}, []string{RoleSCSCF, RolePCSCF, "UE1"}, "UE1"); i != 2 {
		t.Errorf("settled by %d", i)
	}
	// Nothing reached the originator (traced partway): the last one seen.
	if i := settledBy([]int{604, 200}, []string{RoleSCSCF, RolePCSCF}, "UE1"); i != 1 {
		t.Errorf("settled by %d without an answer to the originator", i)
	}
}

func TestRequestPath(t *testing.T) {
	hops := func(h ...[2]string) iter.Seq2[string, string] {
		return func(yield func(string, string) bool) {
			for _, x := range h {
				if !yield(x[0], x[1]) {
					return
				}
			}
		}
	}
	// PSTN breakout: the S-CSCF tries the I-CSCF, then the gateway; the
	// P-CSCF to S-CSCF hop is also seen by the S-CSCF's capture.
	got := requestPath(hops([2]string{"UE1", "P-CSCF"}, [2]string{"P-CSCF", "S-CSCF"}, [2]string{"P-CSCF", "S-CSCF"},
		[2]string{"S-CSCF", "I-CSCF"}, [2]string{"S-CSCF", "PSTN GW"}))
	if want := "UE1 → P-CSCF → S-CSCF → I-CSCF, then S-CSCF → PSTN GW"; got != want {
		t.Errorf("path %q, want %q", got, want)
	}
	if got := requestPath(hops()); got != "" {
		t.Errorf("no hops: %q", got)
	}
}
