package diameter

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func sampleCCR() *Message {
	m := NewRequest(CmdCreditControl, AppCreditControl, true,
		UTF8String(CodeSessionID, "scscf.ims.test;1;2"),
		UTF8String(CodeOriginHost, "scscf.ims.test"),
		UTF8String(CodeOriginRealm, "ims.test"),
		UTF8String(CodeDestinationRealm, "ocs.test"),
		Unsigned32(CodeAuthApplicationID, 4),
		UTF8String(CodeServiceContextID, "ext.01.001.8.32260@3gpp.org"),
		Unsigned32(CodeCCRequestType, CCInitial),
		Unsigned32(CodeCCRequestNumber, 0),
		Time(CodeEventTimestamp, time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)),
		Group(CodeSubscriptionID,
			Unsigned32(CodeSubscriptionIDType, SubscriptionE164),
			UTF8String(CodeSubscriptionIDData, "15551230001")),
		Group(CodeMultipleServicesCreditCtrl,
			Group(CodeRequestedServiceUnit, Unsigned32(CodeCCTime, 30)),
			Unsigned32(CodeServiceIdentifier, 1000),
			Unsigned32(CodeRatingGroup, 100)),
		Group(CodeServiceInformation,
			Group(CodeIMSInformation,
				Unsigned32(CodeRoleOfNode, 0).V(Vendor3GPP),
				UTF8String(CodeCalledPartyAddress, "tel:+15551230002").V(Vendor3GPP),
			).V(Vendor3GPP),
		).V(Vendor3GPP),
	)
	m.HopByHop, m.EndToEnd = 0x01020304, 0x0a0b0c0d
	return m
}

func TestMessageRoundTrip(t *testing.T) {
	m := sampleCCR()
	b, err := m.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if len(b)%4 != 0 {
		t.Fatalf("length %d not a multiple of 4", len(b))
	}
	got, err := Decode(b)
	if err != nil {
		t.Fatal(err)
	}
	if got.Code != CmdCreditControl || got.AppID != 4 || !got.IsRequest() || got.Flags&FlagProxiable == 0 {
		t.Fatalf("header: %+v", got)
	}
	if got.HopByHop != 0x01020304 || got.EndToEnd != 0x0a0b0c0d {
		t.Fatalf("ids: %#x %#x", got.HopByHop, got.EndToEnd)
	}
	if got.SessionID() != "scscf.ims.test;1;2" {
		t.Fatalf("session id %q", got.SessionID())
	}
	mscc, ok := got.Find(CodeMultipleServicesCreditCtrl, 0)
	if !ok {
		t.Fatal("no MSCC")
	}
	kids, err := mscc.Grouped()
	if err != nil {
		t.Fatal(err)
	}
	rsu, _ := Find(kids, CodeRequestedServiceUnit, 0)
	inner, _ := rsu.Grouped()
	ct, _ := Find(inner, CodeCCTime, 0)
	if v, _ := ct.Unsigned32(); v != 30 {
		t.Fatalf("CC-Time %d", v)
	}
	si, _ := got.Find(CodeServiceInformation, Vendor3GPP)
	if si.Flags&FlagVendor == 0 || si.VendorID != Vendor3GPP {
		t.Fatalf("vendor flag lost: %+v", si)
	}
	ims, _ := si.Grouped()
	info, _ := Find(ims, CodeIMSInformation, Vendor3GPP)
	ik, _ := info.Grouped()
	called, ok := Find(ik, CodeCalledPartyAddress, Vendor3GPP)
	if !ok || called.String() != "tel:+15551230002" {
		t.Fatalf("called party %q", called.String())
	}
	ts, _ := got.Find(CodeEventTimestamp, 0)
	if tv, err := ts.Time(); err != nil || !tv.Equal(time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("time %v %v", tv, err)
	}
	// Re-encoding the decoded message gives the same bytes.
	b2, _ := got.Encode()
	if !bytes.Equal(b, b2) {
		t.Fatal("re-encoding differs")
	}
}

func TestTypedValues(t *testing.T) {
	for _, tc := range []struct {
		a    AVP
		want string
	}{
		{Address(CodeHostIPAddress, netip.MustParseAddr("192.0.2.7")), "192.0.2.7"},
		{Address(CodeHostIPAddress, netip.MustParseAddr("2001:db8::1")), "2001:db8::1"},
		{AddressE164Value(CodeSMSCAddress, "15550000000"), "15550000000"},
	} {
		if got := tc.a.AddressString(); got != tc.want {
			t.Errorf("address %q, want %q", got, tc.want)
		}
	}
	if v, err := Unsigned64(CodeCCTotalOctets, 1<<40).Unsigned64(); err != nil || v != 1<<40 {
		t.Errorf("u64 %d %v", v, err)
	}
	if v, err := Integer32(CodeCauseCode, -3).Integer32(); err != nil || v != -3 {
		t.Errorf("i32 %d %v", v, err)
	}
	if _, err := (AVP{Data: []byte{1, 2}}).Unsigned32(); !errors.Is(err, ErrAVPValueSize) {
		t.Errorf("short u32: %v", err)
	}
	// Times after the 2036 NTP rollover survive a round trip.
	late := time.Date(2040, 1, 2, 3, 4, 5, 0, time.UTC)
	if got, _ := Time(CodeEventTimestamp, late).Time(); !got.Equal(late) {
		t.Errorf("2040 time came back as %v", got)
	}
	if !strings.Contains(AVPName(CodeMultipleServicesCreditCtrl, 0), "Multiple-Services") || AVPName(9999, 7) != "AVP(9999/7)" {
		t.Error("names")
	}
	if ResultName(4012) != "DIAMETER_CREDIT_LIMIT_REACHED" || ResultName(1) != "1" {
		t.Error("result names")
	}
}

func TestPaddingAndOddLengths(t *testing.T) {
	// A 5-byte string AVP pads to 16 bytes and decodes back to 5 bytes.
	a := UTF8String(CodeOriginHost, "abcde")
	b := EncodeAVPs([]AVP{a, Unsigned32(CodeResultCode, 2001)})
	if len(b) != 16+12 {
		t.Fatalf("encoded %d bytes", len(b))
	}
	got, err := DecodeAVPs(b)
	if err != nil || len(got) != 2 || got[0].String() != "abcde" {
		t.Fatalf("%v %v", got, err)
	}
}

func TestMalformed(t *testing.T) {
	good, _ := sampleCCR().Encode()
	// Every truncation of a valid message fails cleanly (no panic).
	for i := 0; i < len(good); i++ {
		if _, err := Decode(good[:i]); err == nil {
			t.Fatalf("truncated to %d bytes decoded without error", i)
		}
		if _, err := ReadMessage(bytes.NewReader(good[:i]), 0); err == nil {
			t.Fatalf("ReadMessage of %d bytes succeeded", i)
		}
	}
	// Corrupt every byte in turn: decoding may fail but never panics.
	for i := range good {
		bad := append([]byte(nil), good...)
		bad[i] ^= 0xff
		_, _ = Decode(bad)
		_, _ = ReadMessage(bytes.NewReader(bad), 0)
	}
	cases := map[string][]byte{
		"version":     func() []byte { b := append([]byte(nil), good...); b[0] = 2; return b }(),
		"length<20":   {1, 0, 0, 8, 0x80, 0, 1, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0},
		"length%4":    {1, 0, 0, 21, 0x80, 0, 1, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0},
		"avp too big": append([]byte{1, 0, 0, 28, 0x80, 0, 1, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}, 0, 0, 1, 8, 0x40, 0, 0, 99),
		"avp<8":       append([]byte{1, 0, 0, 28, 0x80, 0, 1, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}, 0, 0, 1, 8, 0x40, 0, 0, 4),
	}
	for name, b := range cases {
		if _, err := Decode(b); err == nil {
			t.Errorf("%s: decoded", name)
		}
	}
	// An AVP error keeps the header so a server can answer.
	m, err := Decode(cases["avp too big"])
	var ae *AVPError
	if !errors.As(err, &ae) || m == nil || m.Code != 257 {
		t.Errorf("AVP error: %v %v", m, err)
	}
	// Size limit.
	if _, err := ReadMessage(bytes.NewReader(good), 32); !errors.Is(err, ErrMessageTooLong) {
		t.Errorf("limit: %v", err)
	}
	// Grouped AVP with a broken child.
	g := AVP{Code: CodeMultipleServicesCreditCtrl, Flags: FlagMandatory, Data: []byte{0, 0, 1, 0xa4, 0x40, 0, 0, 30}}
	if _, err := g.Grouped(); err == nil {
		t.Error("broken group decoded")
	}
}

func FuzzDecode(f *testing.F) {
	good, _ := sampleCCR().Encode()
	f.Add(good)
	f.Add(good[:24])
	f.Fuzz(func(t *testing.T, b []byte) {
		m, err := Decode(b)
		if err != nil {
			return
		}
		out, err := m.Encode()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Decode(out); err != nil {
			t.Fatalf("re-decode: %v", err)
		}
		for _, a := range m.AVPs {
			_, _ = a.Grouped()
			_, _ = a.Time()
			_ = a.AddressString()
		}
	})
}

func TestNewAnswer(t *testing.T) {
	req := sampleCCR()
	a := NewAnswer(req, ResultUnableToDeliver)
	if a.IsRequest() || a.Flags&FlagError == 0 || a.Flags&FlagProxiable == 0 {
		t.Fatalf("flags %#x", a.Flags)
	}
	if a.AVPs[0].Code != CodeSessionID || a.HopByHop != req.HopByHop || a.EndToEnd != req.EndToEnd {
		t.Fatal("answer does not mirror the request")
	}
	if rc, _ := a.ResultCode(); rc != 3002 {
		t.Fatal(rc)
	}
	if NewAnswer(req, ResultCreditLimitReached).Flags&FlagError != 0 {
		t.Fatal("E bit on a 4xxx answer")
	}
}

var serverID = Identity{
	OriginHost: "chfgw.ims.test", OriginRealm: "ims.test", VendorID: Vendor3GPP,
	ProductName: "test", AuthAppIDs: []uint32{AppCreditControl},
	VendorApps: []VendorApp{{VendorID: Vendor3GPP, AuthAppID: AppCreditControl}},
}

var clientID = Identity{
	OriginHost: "scscf.ims.test", OriginRealm: "ims.test", VendorID: Vendor3GPP,
	ProductName: "client", AuthAppIDs: []uint32{AppCreditControl},
}

func TestCapabilitiesAndPeer(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	served := make(chan *Peer, 1)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				p, err := Accept(ctx, c, serverID, PeerOptions{
					Watchdog: -1,
					Handler: HandlerFunc(func(ctx context.Context, p *Peer, req *Message) *Message {
						return p.Answer(req, ResultSuccess, Unsigned32(CodeCCRequestType, CCInitial))
					}),
				}, func(remote PeerInfo, _ *Message) (uint32, string) {
					if !EqualIdentity(remote.OriginHost, "SCSCF.ims.test") {
						return ResultUnknownPeer, "not allowed"
					}
					return ResultSuccess, ""
				})
				if err != nil {
					return
				}
				served <- p
				_ = p.Run(ctx)
			}()
		}
	}()

	// A refused peer sees 3010 with the E bit and Error-Message.
	c, _ := net.Dial("tcp", ln.Addr().String())
	bad := clientID
	bad.OriginHost = "intruder.test"
	cea, _, err := ExchangeCapabilities(ctx, c, bad, 0)
	var ce *CapabilitiesError
	if !errors.As(err, &ce) || ce.ResultCode != ResultUnknownPeer || cea.Flags&FlagError == 0 || ce.ErrorMessage != "not allowed" {
		t.Fatalf("refusal: %v", err)
	}
	if _, err := ReadMessage(c, 0); err == nil {
		t.Fatal("refused connection stayed open")
	}
	c.Close()

	// An allowed peer: CEA carries our applications and Host-IP-Address.
	c, _ = net.Dial("tcp", ln.Addr().String())
	p, err := Connect(ctx, c, clientID, PeerOptions{Watchdog: -1})
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = p.Run(ctx) }()
	r := p.Remote()
	if r.OriginHost != "chfgw.ims.test" || !r.Supports(AppCreditControl) || len(r.HostIPAddresses) != 1 || r.HostIPAddresses[0].String() != "127.0.0.1" {
		t.Fatalf("remote %+v", r)
	}
	if len(r.VendorApps) != 1 || r.VendorApps[0] != (VendorApp{VendorID: Vendor3GPP, AuthAppID: 4}) {
		t.Fatalf("vendor apps %+v", r.VendorApps)
	}
	sp := <-served
	// Client request → server handler.
	ans, err := p.Request(ctx, p.NewRequest(CmdCreditControl, AppCreditControl, true, "s;1"))
	if err != nil {
		t.Fatal(err)
	}
	if rc, _ := ans.ResultCode(); rc != 2001 || ans.SessionID() != "s;1" {
		t.Fatalf("answer %v", ans)
	}
	// Server-initiated DWR is answered by the client peer.
	dwa, err := sp.Request(ctx, sp.NewRequest(CmdDeviceWatchdog, AppBase, false, ""))
	if err != nil {
		t.Fatal(err)
	}
	if rc, _ := dwa.ResultCode(); rc != 2001 || sp.LastWatchdog().IsZero() {
		t.Fatalf("DWA %v", dwa)
	}
	// An unsupported application request gets 3001 from the client side.
	ans, err = sp.Request(ctx, sp.NewRequest(CmdAbortSession, AppCreditControl, true, "s;1"))
	if err != nil {
		t.Fatal(err)
	}
	if rc, _ := ans.ResultCode(); rc != ResultCommandUnsupported {
		t.Fatalf("unsupported: %d", rc)
	}
	// DPR from the client closes both sides cleanly.
	if err := p.Disconnect(ctx, DisconnectRebooting); err != nil {
		t.Fatal(err)
	}
	select {
	case <-sp.Done():
		if sp.Err() != nil {
			t.Fatalf("server side closed with %v", sp.Err())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("server side still open after DPR")
	}
}

func TestWatchdogDropsSilentPeer(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	p := NewPeer(a, serverID, PeerInfo{OriginHost: "x"}, PeerOptions{Watchdog: 200 * time.Millisecond})
	// The other end reads (so writes do not block) but never answers.
	go func() { _, _ = io.Copy(io.Discard, b) }()
	done := make(chan error, 1)
	go func() { done <- p.Run(context.Background()) }()
	select {
	case err := <-done:
		if !errors.Is(err, ErrWatchdogTimeout) {
			t.Fatalf("closed with %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("silent peer not dropped")
	}
}

func TestWatchdogKeepsLivePeer(t *testing.T) {
	a, b := net.Pipe()
	p := NewPeer(a, serverID, PeerInfo{OriginHost: "x"}, PeerOptions{Watchdog: 150 * time.Millisecond})
	other := NewPeer(b, clientID, PeerInfo{OriginHost: "chfgw"}, PeerOptions{Watchdog: -1})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = other.Run(ctx) }()
	done := make(chan error, 1)
	go func() { done <- p.Run(ctx) }()
	select {
	case err := <-done:
		t.Fatalf("live peer dropped: %v", err)
	case <-time.After(800 * time.Millisecond):
	}
	if p.LastWatchdog().IsZero() {
		t.Fatal("no DWA seen")
	}
}
