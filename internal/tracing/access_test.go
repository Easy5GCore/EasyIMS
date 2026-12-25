package tracing

import (
	"compress/gzip"
	"encoding/json"
	"log/slog"
	"net/netip"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/paulmataruso/easyims/internal/ims"
)

// The fixture is real SIP from the the reference lab lab (testdata/access_dialogs.json.gz):
// ue1 and ue2 on NR (3GPP-NR-FDD) and on Wi-Fi through the lab's ePDGs
// (IEEE-802.11), with secrets replaced and bodies dropped. Two dialogs
// were rewritten to LTE (3GPP-E-UTRAN-FDD): the lab has no LTE UE.
//
// Dialogs, by their lab id:
//
//	48793, 51187, 57132, 57238, 57672  ue1 registers on NR (10.62.0.3)
//	48817                              ue2 registers on Wi-Fi (10.62.0.5)
//	51213                              ue2 registers on Wi-Fi (10.62.0.6)
//	57036, 57208                       ue2 registers on NR (10.62.0.4)
//	57644                              ue2 registers on LTE (10.62.0.4, rewritten)
//	48849  call ue2 (Wi-Fi) → ue1 (NR; it answers without P-Access-Network-Info)
//	51316  call ue1 (NR) → ue2 (Wi-Fi; the same)
//	57779  call ue2 (LTE, rewritten) → ue1 (NR)
//	57064  call from the PSTN gateway → ue2 (NR)
//	57154  call ue1 (NR) → 999 at the PSTN gateway
//	57258  SMS from ue1 (NR) to the SMSC
//	57269  SMS from the SMSC to ue2 (NR)
//	59747  ue1 subscribes to its registration state (NR), NOTIFYs back
//	55613  the PSTN gateway's carrier leg: no UE
type fixtureMsg struct {
	Dialog    int       `json:"dialog"`
	TS        time.Time `json:"ts"`
	Source    string    `json:"source"`
	Node      string    `json:"node"`
	Transport string    `json:"transport"`
	Src       string    `json:"src"`
	Dst       string    `json:"dst"`
	SIP       string    `json:"sip"`
}

// labSite is the lab's IMS: the P-CSCF on the host address, the other
// functions on their default loopback addresses.
func labSite() ims.Site {
	s := ims.Defaults()
	s.PCSCF.IP = "198.51.100.220"
	s.N5.Enabled, s.N5.SCPIP = true, "198.51.100.45"
	s.MMTel.Enabled = true
	s.PSTN.IP, s.PSTN.Port = "127.0.1.4", 5060
	s.SMSC.IP, s.SMSC.Port = "127.0.1.5", 5060
	return s
}

// accessFixture reads the fixture's messages, in time order, and which
// the reference lab dialog each Call-ID is.
func accessFixture(t *testing.T) ([]*msgRow, map[string]int) {
	t.Helper()
	f, err := os.Open("testdata/access_dialogs.json.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Messages []fixtureMsg `json:"messages"`
	}
	if err := json.NewDecoder(z).Decode(&doc); err != nil {
		t.Fatal(err)
	}
	ids := map[string]int{}
	var rows []*msgRow
	for _, m := range doc.Messages {
		r, _, err := decodeSIP([]byte(m.SIP))
		if err != nil {
			t.Fatalf("dialog %d: %v", m.Dialog, err)
		}
		r.Payload = []byte(m.SIP)
		r.TS, r.Source, r.Node, r.Transport = m.TS, m.Source, m.Node, m.Transport
		r.Src, r.Dst = netip.MustParseAddrPort(m.Src), netip.MustParseAddrPort(m.Dst)
		ids[r.dkey] = m.Dialog
		rows = append(rows, r)
	}
	return rows, ids
}

// dialogsByID applies the messages as the ingest does (each dialog's state
// and access, and what UEs say of theirs), by the reference lab dialog id.
func dialogsByID(s *Service, rows []*msgRow, ids map[string]int, t *topology) map[int]*dialogRow {
	byKey := map[string]*dialogRow{}
	for _, m := range rows {
		d := byKey[m.dkey]
		if d == nil {
			d = &dialogRow{DKey: m.dkey, accessKnown: true}
			byKey[m.dkey] = d
		}
		d.apply(m)
		d.applyAccess(m, t, s.ueAcc.at)
		s.noteUE(m, t)
	}
	out := map[int]*dialogRow{}
	for k, d := range byKey {
		out[ids[k]] = d
	}
	return out
}

func TestDialogAccessFromRealTraces(t *testing.T) {
	rows, ids := accessFixture(t)
	s := New(nil, nil, nil, nil, slog.New(slog.DiscardHandler))
	got := dialogsByID(s, rows, ids, newTopology(labSite()))
	for _, c := range []struct {
		id     int
		kind   string
		mo, mt string
	}{
		{48793, "registration", "nr", ""},
		{48817, "registration", "wifi", ""},
		{51213, "registration", "wifi", ""},
		{57644, "registration", "lte", ""},
		// Mixed calls: the callee says nothing itself; what it registered
		// with says.
		{48849, "call", "wifi", "nr"},
		{51316, "call", "nr", "wifi"},
		{57779, "call", "lte", "nr"},
		// The PSTN gateway is no UE: only the UE's side.
		{57064, "call", "", "nr"},
		{57154, "call", "nr", ""},
		{57258, "message", "nr", ""},
		{57269, "message", "", "nr"},
		{59747, "subscription", "nr", ""},
		{55613, "call", "", ""},
	} {
		d := got[c.id]
		if d == nil {
			t.Errorf("%d: not in the fixture", c.id)
			continue
		}
		if d.Kind != c.kind || d.AccessMO != c.mo || d.AccessMT != c.mt {
			t.Errorf("%d: %s MO %q MT %q, want %s MO %q MT %q", c.id, d.Kind, d.AccessMO, d.AccessMT, c.kind, c.mo, c.mt)
		}
	}
}

// Without the UE-facing leg (an S-CSCF-only trace), the copies of the
// caller's P-Access-Network-Info still tell its side; nothing tells the
// callee's.
func TestDialogAccessCoreOnly(t *testing.T) {
	rows, ids := accessFixture(t)
	var core []*msgRow
	for _, m := range rows {
		if m.Node == "scscf" {
			core = append(core, m)
		}
	}
	s := New(nil, nil, nil, nil, slog.New(slog.DiscardHandler))
	got := dialogsByID(s, core, ids, newTopology(labSite()))
	if d := got[48849]; d == nil || d.AccessMO != "wifi" || d.AccessMT != "" {
		t.Fatalf("48849 from the S-CSCF only: %+v", d)
	}
}

// A UE that answers with its own P-Access-Network-Info names its side
// itself, over what it registered with; the tags tell the sides apart in
// both directions (the callee's BYE, the caller's 200 to it).
func TestDialogAccessSidesByTag(t *testing.T) {
	topo := newTopology(labSite())
	ue1 := netip.MustParseAddrPort("10.62.0.3:5060")
	ue2 := netip.MustParseAddrPort("10.62.0.9:5060")
	p := netip.MustParseAddrPort("198.51.100.220:5060")
	at := time.Date(2026, 12, 12, 20, 0, 0, 0, time.UTC)
	msg := func(src, dst netip.AddrPort, start, from, to, pani string) *msgRow {
		b := start + "\r\nVia: SIP/2.0/UDP x;branch=z9hG4bK1\r\nFrom: <sip:15550009901@ims>;tag=" + from + "\r\nTo: <sip:15550009902@ims>" +
			map[bool]string{true: ";tag=" + to, false: ""}[to != ""] + "\r\nCall-ID: c1\r\nCSeq: 1 INVITE\r\n"
		if pani != "" {
			b += "P-Access-Network-Info: " + pani + "\r\n"
		}
		r, _, err := decodeSIP([]byte(b + "Content-Length: 0\r\n\r\n"))
		if err != nil {
			t.Fatal(err)
		}
		at = at.Add(time.Second)
		r.TS, r.Src, r.Dst = at, src, dst
		return r
	}
	s := New(nil, nil, nil, nil, slog.New(slog.DiscardHandler))
	// ue2 registered on NR before.
	s.ueAcc.note(ue2.Addr(), at, ims.AccessNR)
	d := &dialogRow{DKey: "c1", accessKnown: true}
	for _, m := range []*msgRow{
		msg(ue1, p, "INVITE sip:15550009902@ims SIP/2.0", "a", "", "3GPP-NR-FDD"),
		msg(p, ue2, "INVITE sip:15550009902@ims SIP/2.0", "a", "", "3GPP-NR-FDD"),
	} {
		d.apply(m)
		d.applyAccess(m, topo, s.ueAcc.at)
	}
	if d.AccessMO != "nr" || d.AccessMT != "nr" {
		t.Fatalf("before the callee speaks: MO %q MT %q", d.AccessMO, d.AccessMT)
	}
	// The callee answers from Wi-Fi: its own header wins over its REGISTER.
	ok := msg(ue2, p, "SIP/2.0 200 OK", "a", "b", "IEEE-802.11;i-wlan-node-id=a0b1c2d3e4f5")
	ok.CSeq, ok.Method = 1, "INVITE"
	d.apply(ok)
	d.applyAccess(ok, topo, s.ueAcc.at)
	if d.AccessMO != "nr" || d.AccessMT != "wifi" {
		t.Fatalf("after the callee's 200: MO %q MT %q", d.AccessMO, d.AccessMT)
	}
	// The callee hangs up from LTE (From is its tag): its side, not the
	// caller's.
	bye := msg(ue2, p, "BYE sip:15550009901@ims SIP/2.0", "b", "a", "3GPP-E-UTRAN-FDD")
	bye.Method = "BYE"
	d.apply(bye)
	d.applyAccess(bye, topo, s.ueAcc.at)
	if d.AccessMO != "nr" || d.AccessMT != "wifi,lte" {
		t.Fatalf("after the callee's BYE: MO %q MT %q", d.AccessMO, d.AccessMT)
	}
	mo, mt := d.acc.sides()
	if got := unionAccess(mo, mt); !slices.Equal(got, []string{"nr", "wifi", "lte"}) {
		t.Fatal(got)
	}
}

func TestUEAccessMemory(t *testing.T) {
	var u ueAccessMemory
	ip := netip.MustParseAddr("10.62.0.4")
	t0 := time.Date(2026, 12, 12, 22, 0, 0, 0, time.UTC)
	u.note(ip, t0, "nr")
	u.note(ip, t0.Add(time.Minute), "nr") // no change
	u.note(ip, t0.Add(10*time.Minute), "wifi")
	u.note(ip, t0.Add(5*time.Minute), "lte") // learnt out of order
	for _, c := range []struct {
		at   time.Duration
		want string
	}{{-time.Second, ""}, {0, "nr"}, {4 * time.Minute, "nr"}, {5 * time.Minute, "lte"}, {9 * time.Minute, "lte"}, {time.Hour, "wifi"}} {
		if got := u.at(ip, t0.Add(c.at)); got != c.want {
			t.Errorf("at %v: %q, want %q", c.at, got, c.want)
		}
	}
	if n := len(u.byIP[ip]); n != 3 {
		t.Fatalf("%d changes kept, want 3", n)
	}
	if u.at(netip.MustParseAddr("10.62.0.5"), t0) != "" {
		t.Fatal("an unknown UE has an access")
	}
	u.reset()
	if u.at(ip, t0.Add(time.Hour)) != "" {
		t.Fatal("reset kept an access")
	}
}

// The ladder names each UE column's access, and where it comes from.
func TestAnnotateAccessColumns(t *testing.T) {
	rows, ids := accessFixture(t)
	topo := newTopology(labSite())
	s := New(nil, nil, nil, nil, slog.New(slog.DiscardHandler))
	var call []*msgRow
	for _, m := range rows {
		if ids[m.dkey] == 48849 {
			call = append(call, m)
		} else {
			s.noteUE(m, topo) // the registrations before it
		}
	}
	d := &Dialog{Kind: "call", Method: "INVITE", From: call[0].from, To: call[0].to}
	parts := []Participant{
		{Key: "UE 10.62.0.5", Role: RoleUE, Addrs: []string{"10.62.0.5:43124"}},
		{Key: RolePCSCF, Role: RolePCSCF, Addrs: []string{"198.51.100.220:6100"}},
		{Key: "UE 10.62.0.3", Role: RoleUE, Addrs: []string{"10.62.0.3:34351"}},
	}
	// The stored rows have no facts yet, as from the database.
	for _, m := range call {
		m.sipFacts, m.access, m.fromTag, m.toTag = false, "", "", ""
	}
	s.annotateAccess(d, parts, call, topo)
	if !slices.Equal(parts[0].Access, []string{"wifi"}) || parts[0].AccessFrom != AccessFromDialog {
		t.Errorf("caller: %v %q", parts[0].Access, parts[0].AccessFrom)
	}
	if !slices.Equal(parts[2].Access, []string{"nr"}) || parts[2].AccessFrom != AccessFromEarlier {
		t.Errorf("callee: %v %q", parts[2].Access, parts[2].AccessFrom)
	}
	if parts[1].Access != nil {
		t.Errorf("the P-CSCF has an access: %v", parts[1].Access)
	}
}
