package tracing

import (
	"io"
	"log/slog"
	"net/netip"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/paulmataruso/easyims/internal/ims"
	"github.com/paulmataruso/easyims/internal/tracing/wire"
)

// The anonymised development site of the wire fixtures.
func fixtureSite() ims.Site {
	s := ims.Defaults()
	s.PCSCF.IP = "203.0.113.20"
	s.Rx.PeerIP = "192.0.2.30"
	s.SCSCF.ASIP = "127.0.1.4" // a TAS, so its role resolves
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
		sr, dr := l.roleOf(m.Src), l.roleOf(m.Dst)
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
		tp.role(netip.MustParseAddrPort("203.0.113.20:5100")) != RolePCSCF || tp.role(netip.MustParseAddrPort("127.0.1.4:5060")) != RoleTAS {
		t.Error("site addresses not resolved")
	}
	if tp.classify(netip.MustParseAddrPort("127.0.0.1:40000"), netip.MustParseAddrPort("127.0.1.3:3868"), "tcp") != wire.KindDiameter ||
		tp.classify(netip.MustParseAddrPort("192.0.2.145:5060"), netip.MustParseAddrPort("203.0.113.20:5060"), "udp") != wire.KindSIP {
		t.Error("classification")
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
		return a == netip.MustParseAddr("172.16.0.220")
	}}
	for _, c := range []struct {
		addr string
		want bool
	}{
		{"127.0.0.1", true},
		{"127.0.1.2", true},
		{"::ffff:172.16.0.220", true},
		{"172.16.0.220", true},
		{"172.16.0.221", false},
		{"172.16.0.221", false},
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
