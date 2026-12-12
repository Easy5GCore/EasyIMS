package tracing

import (
	"bytes"
	"context"
	"encoding/binary"
	"log/slog"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/paulmataruso/easyims/internal/ims"
	"github.com/paulmataruso/easyims/internal/tracing/wire"
)

func n5Site() ims.Site {
	s := fixtureSite()
	s.N5.Enabled, s.N5.SCPIP = true, "192.0.2.40"
	return s
}

// hlogPacket is a HEP3 log record laid out as siptrace's hlog() sends it:
// the P-CSCF's socket to the collector, protocol type 100, correlation id.
func hlogPacket(captureID uint32, cid, text string) []byte {
	var b bytes.Buffer
	b.WriteString("HEP3")
	b.Write([]byte{0, 0})
	chunk := func(typ uint16, v []byte) {
		var h [6]byte
		binary.BigEndian.PutUint16(h[2:4], typ)
		binary.BigEndian.PutUint16(h[4:6], uint16(6+len(v)))
		b.Write(h[:])
		b.Write(v)
	}
	u32 := func(v uint32) []byte { return binary.BigEndian.AppendUint32(nil, v) }
	chunk(0x0001, []byte{2})
	chunk(0x0002, []byte{0x11})
	chunk(0x0003, []byte{203, 0, 113, 20})
	chunk(0x0004, []byte{127, 0, 10, 80})
	chunk(0x0007, []byte{0x13, 0xc4})
	chunk(0x0008, []byte{0x23, 0x84})
	chunk(0x0009, u32(uint32(time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC).Unix())))
	chunk(0x000a, u32(250000))
	chunk(0x000b, []byte{wire.HEPProtoLog})
	chunk(0x000c, u32(captureID))
	chunk(0x0011, []byte(cid))
	chunk(0x000f, []byte(text))
	raw := b.Bytes()
	binary.BigEndian.PutUint16(raw[4:6], uint16(len(raw)))
	return raw
}

const (
	n5ReqText = "POST http://scp.5gc.mnc001.mcc001.3gppnetwork.org:7777/npcf-policyauthorization/v1/app-sessions HTTP/2\r\n" +
		"Content-Type: application/json\r\n3gpp-sbi-discovery-target-nf-type: PCF\r\nx-easyims-n5: call\r\n\r\n" +
		`{"ascReqData":{"gpsi":"msisdn-0123456789","ueIpv4":"10.45.0.7","medComponents":{}}}`
	n5AnsText = "HTTP/2 403\r\nx-easyims-n5: call\r\n" +
		"x-easyims-request: POST http://scp.5gc.mnc001.mcc001.3gppnetwork.org:7777/npcf-policyauthorization/v1/app-sessions\r\n\r\n" +
		`{"title":"[imsi-001010000000007:1] Unknown qosReference - check PCF qos_profiles config","status":403}`
)

func n5Service(t *testing.T, sess Session) *Service {
	t.Helper()
	s := New(nil, nil, nil, nil, slog.New(slog.DiscardHandler))
	s.sess = sess
	s.topo, s.topoAt = newTopology(n5Site()), time.Now().Add(time.Hour)
	return s
}

// collectOne runs a datagram through the collector and the decoder.
func collectOne(t *testing.T, s *Service, pkt []byte) *msgRow {
	t.Helper()
	h, err := wire.ParseHEP(pkt)
	if err != nil {
		t.Fatal(err)
	}
	s.collectLog(context.Background(), h)
	select {
	case m := <-s.in:
		return s.prepare(m)
	default:
		return nil
	}
}

func TestN5Collector(t *testing.T) {
	s := n5Service(t, Session{Active: true, Scope: "all", Roles: []string{"pcscf", "icscf"}})
	req := collectOne(t, s, hlogPacket(101, "call-1@ue", n5ReqText))
	if req == nil {
		t.Fatal("request not collected")
	}
	pcscf, scp := netip.MustParseAddrPort("203.0.113.20:7777"), netip.MustParseAddrPort("192.0.2.40:7777")
	if req.Proto != "n5" || !req.IsRequest || req.CallID != "call-1@ue" || req.dkey != "call-1@ue" || req.Method != "Create" ||
		req.Src != pcscf || req.Dst != scp || req.UEIP != "10.45.0.7" || req.Node != "pcscf" || req.Transport != "http2" {
		t.Errorf("request row %+v", req)
	}
	if !strings.Contains(" "+strings.Join(req.Idents, " ")+" ", " 0123456789 ") {
		t.Errorf("identities %v", req.Idents)
	}
	if flowLabel(req) != "POST app-sessions" || isError(req) {
		t.Errorf("request label %q", flowLabel(req))
	}
	ans := collectOne(t, s, hlogPacket(101, "call-1@ue", n5AnsText))
	if ans == nil {
		t.Fatal("answer not collected")
	}
	if ans.IsRequest || ans.Status != 403 || ans.Method != "Create" || ans.Src != scp || ans.Dst != pcscf ||
		flowLabel(ans) != "403 Forbidden" || !isError(ans) {
		t.Errorf("answer row %+v label %q", ans, flowLabel(ans))
	}
	if p := n5Problem(ans.Payload); !strings.Contains(p, "Unknown qosReference") {
		t.Errorf("problem %q", p)
	}
	// The same answer for another call is not a copy.
	if collectOne(t, s, hlogPacket(101, "call-2@ue", n5AnsText)) == nil || s.duplicates.Load() != 0 {
		t.Error("another call's identical answer was dropped")
	}

	for name, c := range map[string]struct {
		sess Session
		pkt  []byte
	}{
		"no session":       {Session{}, hlogPacket(101, "c", n5ReqText)},
		"pcscf not traced": {Session{Active: true, Scope: "all", Roles: []string{"scscf"}}, hlogPacket(101, "c", n5ReqText)},
		"other CSCF":       {Session{Active: true, Scope: "all", Roles: allRoles}, hlogPacket(103, "c", n5ReqText)},
		"other log":        {Session{Active: true, Scope: "all", Roles: allRoles}, hlogPacket(101, "c", "[cfg:42] hello")},
	} {
		s := n5Service(t, c.sess)
		if r := collectOne(t, s, c.pkt); r != nil {
			t.Errorf("%s: collected %+v", name, r)
		}
	}
}

func TestN5DialogAndLadder(t *testing.T) {
	s := n5Service(t, Session{Active: true, Scope: "all", Roles: allRoles})
	req := collectOne(t, s, hlogPacket(101, "reg-1", strings.Replace(n5ReqText, "x-easyims-n5: call", "x-easyims-n5: registration", 1)))
	ok := collectOne(t, s, hlogPacket(101, "reg-1", strings.Replace(n5AnsText, "HTTP/2 403", "HTTP/2 201", 1)))

	// A dialog with nothing but N5 so far, then its SIP.
	var d dialogRow
	d.apply(req)
	d.apply(ok)
	if d.Kind != "other" || d.Method != n5DialogMethod || d.State != "ok" || d.Failed || d.MsgCount != 2 {
		t.Errorf("N5-only dialog %+v", d)
	}
	reg := &msgRow{Proto: "sip", IsRequest: true, Method: "REGISTER", CSeq: 1, CallID: "reg-1", from: "sip:001010000000007@ims", to: "sip:001010000000007@ims",
		Src: netip.MustParseAddrPort("10.45.0.7:5060"), Dst: netip.MustParseAddrPort("203.0.113.20:5060"), expires: 600, TS: time.Now()}
	d.apply(reg)
	if d.Kind != "registration" || d.Method != "REGISTER" || d.From != "sip:001010000000007@ims" || d.State != "trying" {
		t.Errorf("after the REGISTER %+v", d)
	}
	// N5 never changes a SIP dialog's state.
	bad := *ok
	bad.Status = 500
	d.apply(&bad)
	if d.State != "trying" || d.Failed {
		t.Errorf("N5 answer changed the dialog: %+v", d)
	}

	// Ladder: P-CSCF and PCF columns, PCF after the PCRF.
	l := newLabeller(s.topo)
	l.learn([]*msgRow{req, ok})
	from := l.parts[l.column(req.Src, RolePCF, "n5")]
	to := l.parts[l.column(req.Dst, RolePCSCF, "n5")]
	if from.Role != RolePCSCF || to.Role != RolePCF || to.Addrs[0] != "192.0.2.40:7777" {
		t.Errorf("columns %+v → %+v", from, to)
	}
	if i, j := indexOf(columnOrder, RolePCRF), indexOf(columnOrder, RolePCF); j != i+1 {
		t.Error("the PCF column does not follow the PCRF's")
	}
	// SIP to the SCP's host is not the PCF; N5 to any other address is.
	if r := s.topo.roleProto(netip.MustParseAddrPort("192.0.2.40:5060"), "sip"); r != "" {
		t.Errorf("SIP to the SCP host = %q", r)
	}
	if r := s.topo.roleProto(netip.MustParseAddrPort("198.51.100.1:7777"), "n5"); r != RolePCF {
		t.Errorf("N5 peer = %q", r)
	}
	// Without the site's SCP, the peer comes from the URL.
	var none *topology
	if p := none.n5Peer("192.0.2.9:7777"); p != netip.MustParseAddrPort("192.0.2.9:7777") {
		t.Errorf("peer %s", p)
	}
	if p := none.n5Peer("scp.example:7777"); p != netip.MustParseAddrPort("0.0.0.0:7777") {
		t.Errorf("peer %s", p)
	}
}

func indexOf(list []string, v string) int {
	for i, x := range list {
		if x == v {
			return i
		}
	}
	return -1
}

func TestN5Errors(t *testing.T) {
	for _, c := range []struct {
		method string
		status int
		want   bool
	}{
		{"Create", 201, false},
		{"Update", 200, false},
		{"Delete", 204, false},
		{"Delete", 404, false}, // already gone with the PDU session
		{"Update", 404, true},
		{"Create", 403, true},
		{"Create", 7, true}, // no answer
	} {
		m := &msgRow{Proto: "n5", Method: c.method, Status: c.status}
		if got := isError(m); got != c.want {
			t.Errorf("%s %d: error %v, want %v", c.method, c.status, got, c.want)
		}
	}
}

func TestN5MessageDetail(t *testing.T) {
	md := &MessageDetail{Fields: []Field{}}
	n5Detail(md, []byte(n5ReqText))
	fields := map[string]string{}
	for _, f := range md.Fields {
		fields[f.Name] = f.Value
	}
	if fields["Request"] != "POST /npcf-policyauthorization/v1/app-sessions" || fields["Operation"] != "Npcf_PolicyAuthorization_Create" ||
		fields["UE address"] != "10.45.0.7" || fields["For"] != "call" {
		t.Errorf("fields %v", fields)
	}
	if !strings.Contains(md.Raw, "\n  \"ascReqData\": {") {
		t.Errorf("body not indented: %q", md.Raw)
	}
}

// The P-CSCF writes the records the collector reads: the format strings in
// the templates, the switch for the registration session and the script's
// copy of the trace state.
func TestN5TemplatesFeedCollector(t *testing.T) {
	render := func(site ims.Site) map[string]string {
		files, err := ims.Render(site)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, f := range files {
			if strings.Contains(f.Path, "/kamailio_pcscf/") {
				out[f.Path[strings.LastIndex(f.Path, "/kamailio_pcscf/")+len("/kamailio_pcscf/"):]] = f.Content
			}
		}
		return out
	}
	on := render(n5Site())
	main, reg, mo := on["kamailio_pcscf.cfg"], on["route/register.cfg"], on["route/mo.cfg"]
	for _, want := range []string{
		`" HTTP/2\r\n" + $var(headers) + "\r\n` + wire.N5UseHeader + `: "`,
		`"HTTP/2 " + $var(n5_rc) + "\r\n` + wire.N5UseHeader + `: " + $var(n5_use) + $var(n5_trace_from) + "\r\n` + wire.N5RequestHeader + `: "`,
		`$var(n5_trace_from) = "\r\n` + wire.N5FromHeader + `: " + $var(n5_from);`,
		`event_route[nghttp2:request]`,
		`modparam("nghttp2", "listen_port", "N5_BIND_PORT")`,
		`dbtable=n5_reg;dbmode=1;`,
		`hlog("$var(n5_cid)", "$var(n5_trace)")`,
		`if ($shv(trace_on) != 1) {`,
		`modparam("pv", "shvset", "trace_on=i:0")`,
		`event_route[htable:expired:n5_reg]`,
	} {
		if !strings.Contains(main+reg, want) {
			t.Errorf("P-CSCF: missing %s", want)
		}
	}
	if !strings.Contains(on["pcscf.cfg"], "\n#!define WITH_N5_REG\n") {
		t.Error("N5 on: WITH_N5_REG is not defined")
	}
	if strings.Count(mo, "route(N5_TRACE_REQ);") != 3 || strings.Count(mo, "route(N5_TRACE_RSP);") != 3 {
		t.Error("mo.cfg: each N5 request is not traced")
	}
	off := n5Site()
	off.N5.RegistrationSession = false
	if !strings.Contains(render(off)["pcscf.cfg"], "\n##!define WITH_N5_REG\n") {
		t.Error("registration session off: WITH_N5_REG is defined")
	}
	if !strings.Contains(render(fixtureSite())["pcscf.cfg"], "\n##!define WITH_N5_REG\n") {
		t.Error("N5 off: WITH_N5_REG is defined")
	}
}

// A PCF notification (and the P-CSCF's 204) as event_route[nghttp2:request]
// reports it: drawn from the PCF's column to the P-CSCF and back.
func TestN5Notification(t *testing.T) {
	const term = "POST http://203.0.113.20:7777/n5/reg/31302e34352e302e32/terminate HTTP/2\r\ncontent-type: application/json\r\n" +
		"x-easyims-n5: registration\r\nx-easyims-from: 192.0.2.41\r\n\r\n" +
		`{"resUri":"http://pcf:7777/npcf-policyauthorization/v1/app-sessions/3","termCause":"PDU_SESSION_TERMINATION"}`
	const ans = "HTTP/2 204\r\nx-easyims-n5: registration\r\nx-easyims-from: 192.0.2.41\r\n" +
		"x-easyims-request: POST http://203.0.113.20:7777/n5/reg/31302e34352e302e32/terminate\r\n\r\n"
	s := n5Service(t, Session{Active: true, Scope: "all", Roles: allRoles})
	pcscf, scp := netip.MustParseAddrPort("203.0.113.20:7777"), netip.MustParseAddrPort("192.0.2.40:7777")
	req := collectOne(t, s, hlogPacket(101, "reg-7", term))
	if req == nil || !req.IsRequest || req.Src != scp || req.Dst != pcscf || req.Method != "Terminate" || flowLabel(req) != "POST terminate" {
		t.Fatalf("notification row %+v", req)
	}
	a := collectOne(t, s, hlogPacket(101, "reg-7", ans))
	if a == nil || a.IsRequest || a.Src != pcscf || a.Dst != scp || a.Method != "Terminate" || isError(a) {
		t.Fatalf("answer row %+v", a)
	}
	md := &MessageDetail{Fields: []Field{}}
	n5Detail(md, []byte(term))
	got := map[string]string{}
	for _, f := range md.Fields {
		got[f.Name] = f.Value
	}
	if got["Operation"] != "Npcf_PolicyAuthorization_Notify (terminate)" || got["PCF address"] != "192.0.2.41" ||
		got["Termination cause"] != "PDU_SESSION_TERMINATION" || got["SCP"] != "" || !strings.HasSuffix(got["Session"], "/app-sessions/3") {
		t.Errorf("fields %v", got)
	}
	// A notification from the SCP's address (the PCF NATed behind its
	// host) is the PCF's, and says so; another sender is left alone.
	s.topo.notePCFAddress(md)
	if md.Fields[slices.IndexFunc(md.Fields, func(f Field) bool { return f.Name == "PCF address" })].Value != "192.0.2.41" {
		t.Error("a PCF address other than the SCP's was annotated")
	}
	natted := &MessageDetail{Fields: []Field{}}
	n5Detail(natted, []byte(strings.ReplaceAll(term, "192.0.2.41", "192.0.2.40")))
	s.topo.notePCFAddress(natted)
	if i := slices.IndexFunc(natted.Fields, func(f Field) bool { return f.Name == "PCF address" }); i < 0 ||
		natted.Fields[i].Value != "192.0.2.40 (the PCF, notifying from the SCP's address)" {
		t.Errorf("NATed notification fields %v", natted.Fields)
	}
	if r := s.topo.roleProto(netip.MustParseAddrPort("192.0.2.40:40123"), "n5"); r != RolePCF {
		t.Errorf("the SCP's address on another port is %q, want the PCF", r)
	}

	// Events, for a session the P-CSCF did not know (its own dialog).
	const ev = "POST http://203.0.113.20:7777/notify HTTP/2\r\ncontent-type: application/json\r\n" +
		"x-easyims-n5: unknown\r\nx-easyims-from: 192.0.2.41\r\n\r\n" +
		`{"evSubsUri":"http://pcf/npcf-policyauthorization/v1/app-sessions/9/events-subscription","evNotifs":[{"event":"ACCESS_TYPE_CHANGE"}],"ratType":"NR"}`
	r := collectOne(t, s, hlogPacket(101, "n5:9", ev))
	if r == nil || r.Method != "Notify" || r.dkey != "n5:9" || flowLabel(r) != "POST notify" {
		t.Fatalf("event row %+v", r)
	}
	md = &MessageDetail{Fields: []Field{}}
	n5Detail(md, []byte(ev))
	got = map[string]string{}
	for _, f := range md.Fields {
		got[f.Name] = f.Value
	}
	if got["Events"] != "ACCESS_TYPE_CHANGE" || got["RAT type"] != "NR" {
		t.Errorf("event fields %v", got)
	}
}

// The P-CSCF's end of an N5 row is its N5 listener (the site's bind
// port), not its SIP port, and it stays in the P-CSCF's column.
func TestN5PCSCFEndIsTheListener(t *testing.T) {
	site := n5Site()
	site.N5.BindPort = 7780
	s := New(nil, nil, nil, nil, slog.New(slog.DiscardHandler))
	s.sess = Session{Active: true, Scope: "all", Roles: allRoles}
	s.topo, s.topoAt = newTopology(site), time.Now().Add(time.Hour)
	req := collectOne(t, s, hlogPacket(101, "call-9@ue", n5ReqText))
	if req == nil {
		t.Fatal("request not collected")
	}
	want := netip.MustParseAddrPort("203.0.113.20:7780")
	if req.Src != want {
		t.Errorf("P-CSCF end %s, want %s (not the SIP port)", req.Src, want)
	}
	if r := s.topo.roleProto(want, "n5"); r != RolePCSCF {
		t.Errorf("the N5 listener is %q, want the P-CSCF", r)
	}
	// Not a capture port: nothing listens for SIP there.
	for _, p := range s.topo.sip {
		if p.From == 7780 {
			t.Error("the N5 listener became a SIP capture port")
		}
	}
	l := newLabeller(s.topo)
	if p := l.parts[l.column(req.Src, RolePCF, "n5")]; p.Role != RolePCSCF {
		t.Errorf("column %+v", p)
	}
	// N5 off: no N5 end, the SIP address is used.
	site.N5.Enabled = false
	if tp := newTopology(site); tp.pcscfN5.IsValid() {
		t.Errorf("N5 end %s with N5 off", tp.pcscfN5)
	}
}
