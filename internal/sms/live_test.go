package sms

import (
	"context"
	"fmt"
	"net"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

// TestLiveSMSC drives a running built-in SMSC as the S-CSCF and a UE
// would (test plan T1). It runs only with EASYIMS_SMSC_LIVE set:
//
//	EASYIMS_SMSC_LIVE="sip=127.0.1.5:5060 api=8092 smpp=127.0.0.1:2775 scscf=127.0.1.2:16060 domain=ims.mnc001.mcc001.3gppnetwork.org msisdn=15551112222"
//
// The SMSC must not have SMS registrations for msisdn or 15553334444, and
// the fake S-CSCF address must be free.
func TestLiveSMSC(t *testing.T) {
	env := os.Getenv("EASYIMS_SMSC_LIVE")
	if env == "" {
		t.Skip("EASYIMS_SMSC_LIVE is not set")
	}
	cfg := map[string]string{}
	for _, kv := range strings.Fields(env) {
		k, v, _ := strings.Cut(kv, "=")
		cfg[k] = v
	}
	var apiPort int
	fmt.Sscan(cfg["api"], &apiPort)
	c := NewClient(apiPort)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	smsc, err := net.ResolveUDPAddr("udp", cfg["sip"])
	if err != nil {
		t.Fatal(err)
	}
	scscfAddr, _ := net.ResolveUDPAddr("udp", cfg["scscf"])
	sock, err := net.ListenUDP("udp", scscfAddr)
	if err != nil {
		t.Fatal(err)
	}
	defer sock.Close()
	domain, msisdn := cfg["domain"], cfg["msisdn"]

	// 1. A test message for a subscriber who isn't registered waits.
	parts, err := c.SendTest(ctx, cfg["smpp"], "easyims-live", "live-test-pw", Submission{From: "+15550000000", To: msisdn[1:], Text: "Live test é€"})
	if err != nil {
		t.Fatal(err)
	}
	var m *SMSMessage
	for i := 0; i < 20; i++ {
		time.Sleep(250 * time.Millisecond)
		if m, err = c.BySMPPID(ctx, parts[0].MessageID); err == nil && m.Status != "DISPATCHED" {
			break
		}
	}
	if m == nil || !m.Waiting() {
		t.Fatalf("message for an unregistered subscriber: %+v %v", m, err)
	}
	t.Logf("waiting: %s %s (%s)", m.ID, m.Status, m.Reason)

	// 2. Third-party REGISTER: the message is delivered at once (patch
	// 0008), through the S-CSCF's Via port (patch 0001), from the SMSC's
	// SIP address (the S-CSCF tells SMSC traffic by source address).
	reg := sipReq("REGISTER", "sip:smsc."+domain, cfg["scscf"], "reg-1",
		"From: <sip:scscf."+domain+">;tag=s1", "To: <sip:"+msisdn+"@"+domain+">", "Contact: <sip:"+cfg["scscf"]+">", "Expires: 600")
	sendTo(t, sock, smsc, reg)
	if r, _ := recvSIP(t, sock, 3*time.Second); !strings.HasPrefix(r, "SIP/2.0 200") {
		t.Fatalf("REGISTER answer: %q", firstLine(r))
	}
	start := time.Now()
	mt, from := recvSIP(t, sock, 10*time.Second)
	for strings.HasPrefix(mt, "SIP/2.0") {
		mt, from = recvSIP(t, sock, 10*time.Second)
	}
	if !strings.HasPrefix(mt, "MESSAGE sip:"+msisdn+"@"+domain) {
		t.Fatalf("expected the MT MESSAGE, got %q", firstLine(mt))
	}
	t.Logf("MT after %s from %s", time.Since(start).Round(time.Millisecond), from)
	if time.Since(start) > 5*time.Second {
		t.Errorf("MT took %s: registration did not wake the queue", time.Since(start))
	}
	if from.String() != smsc.String() {
		t.Errorf("MT came from %s, not the SMSC's SIP address %s", from, smsc)
	}
	for _, h := range []string{"Content-Type: application/vnd.3gpp.sms", "Accept-Contact: *;+g.3gpp.smsip", "Request-Disposition: no-fork", "smsc@smsc." + domain} {
		if !strings.Contains(mt, h) {
			t.Errorf("MT lacks %q:\n%s", h, mt)
		}
	}
	body := mt[strings.Index(mt, "\r\n\r\n")+4:]
	d := Decode([]byte(body), true)
	if d.RP != "RP-DATA" || d.TP != "SMS-DELIVER" || d.Text != "Live test é€" {
		t.Errorf("MT body: %+v", d)
	}
	sendTo(t, sock, from, sipResp(mt, "200 OK"))
	for i := 0; i < 20; i++ {
		time.Sleep(250 * time.Millisecond)
		if m, err = c.Message(ctx, m.ID, false); err == nil && m.Status == "DELIVERED" {
			break
		}
	}
	if m.Status != "DELIVERED" {
		t.Errorf("after 200 OK: %+v", m)
	}

	// 3. MO from the UE: 202 Accepted (TS 24.341 5.3.3.4.1, patch 0012),
	// then a submit report (RP-ACK) in its own MESSAGE with In-Reply-To.
	mo := sipReq("MESSAGE", "sip:smsc@smsc."+domain, cfg["scscf"], "mo-1",
		"From: <sip:"+msisdn+"@"+domain+">;tag=u1", "To: <sip:smsc@smsc."+domain+">", "P-Asserted-Identity: <sip:"+msisdn+"@"+domain+">",
		"Content-Type: application/vnd.3gpp.sms")
	rp := unhexLive("00 2a 00 07 91 51 55 00 00 00 f0 12 01 0b 0b 91 51 55 33 43 44 f4 00 00 05 c8 32 9b fd 06")
	sendTo(t, sock, smsc, withBody(mo, rp))
	gotOK, gotReport := false, false
	for i := 0; i < 4 && !(gotOK && gotReport); i++ {
		r, _ := recvSIP(t, sock, 5*time.Second)
		switch {
		case strings.HasPrefix(r, "SIP/2.0 202") && strings.Contains(r, "mo-1"):
			gotOK = true
		case strings.HasPrefix(r, "MESSAGE "):
			if !regexp.MustCompile(`(?i)In-Reply-To: *mo-1`).MatchString(r) {
				t.Errorf("submit report without In-Reply-To: mo-1:\n%s", r)
			}
			if rd := Decode([]byte(r[strings.Index(r, "\r\n\r\n")+4:]), true); rd.RP != "RP-ACK" || field(rd, "RP-MR") != "42" {
				t.Errorf("submit report body: %+v", rd)
			}
			gotReport = true
			sendTo(t, sock, smsc, sipResp(r, "200 OK"))
		}
	}
	if !gotOK || !gotReport {
		t.Fatalf("MO: 202 %v, submit report %v", gotOK, gotReport)
	}

	// 4. RP-SMMA: answered with RP-ACK (patch 0008).
	smma := sipReq("MESSAGE", "sip:smsc@smsc."+domain, cfg["scscf"], "smma-1",
		"From: <sip:"+msisdn+"@"+domain+">;tag=u2", "To: <sip:smsc@smsc."+domain+">", "P-Asserted-Identity: <sip:"+msisdn+"@"+domain+">",
		"Content-Type: application/vnd.3gpp.sms")
	sendTo(t, sock, smsc, withBody(smma, []byte{0x06, 0x09}))
	gotAck := false
	for i := 0; i < 4 && !gotAck; i++ {
		r, _ := recvSIP(t, sock, 5*time.Second)
		if strings.HasPrefix(r, "MESSAGE ") {
			rd := Decode([]byte(r[strings.Index(r, "\r\n\r\n")+4:]), true)
			gotAck = rd.RP == "RP-ACK" && field(rd, "RP-MR") == "9"
			sendTo(t, sock, smsc, sipResp(r, "200 OK"))
		}
	}
	if !gotAck {
		t.Error("RP-SMMA was not answered with RP-ACK")
	}

	// 5. De-register: the registration goes.
	dereg := sipReq("REGISTER", "sip:smsc."+domain, cfg["scscf"], "reg-2",
		"From: <sip:scscf."+domain+">;tag=s2", "To: <sip:"+msisdn+"@"+domain+">", "Contact: <sip:"+cfg["scscf"]+">", "Expires: 0")
	sendTo(t, sock, smsc, dereg)
	recvSIP(t, sock, 3*time.Second)
	regs, _ := c.Registrations(ctx)
	for _, g := range regs {
		if g.MSISDN == msisdn {
			t.Errorf("still registered after de-REGISTER: %+v", g)
		}
	}
}

var liveSeq int

func sipReq(method, ruri, via, callID string, hdrs ...string) string {
	liveSeq++
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s SIP/2.0\r\nVia: SIP/2.0/UDP %s;branch=z9hG4bK-%s-%d\r\nMax-Forwards: 70\r\nCall-ID: %s\r\nCSeq: %d %s\r\n",
		method, ruri, via, callID, liveSeq, callID, liveSeq, method)
	for _, h := range hdrs {
		b.WriteString(h + "\r\n")
	}
	return b.String()
}

func withBody(req string, body []byte) string {
	return req + fmt.Sprintf("Content-Length: %d\r\n\r\n", len(body)) + string(body)
}

func sendTo(t *testing.T, sock *net.UDPConn, to *net.UDPAddr, msg string) {
	t.Helper()
	if !strings.Contains(msg, "\r\n\r\n") {
		msg += "Content-Length: 0\r\n\r\n"
	}
	if _, err := sock.WriteToUDP([]byte(msg), to); err != nil {
		t.Fatal(err)
	}
}

func recvSIP(t *testing.T, sock *net.UDPConn, wait time.Duration) (string, *net.UDPAddr) {
	t.Helper()
	buf := make([]byte, 65535)
	_ = sock.SetReadDeadline(time.Now().Add(wait))
	n, from, err := sock.ReadFromUDP(buf)
	if err != nil {
		t.Fatalf("no SIP message within %s: %v", wait, err)
	}
	return string(buf[:n]), from
}

// sipResp answers req, copying the headers a response needs.
func sipResp(req, status string) string {
	var b strings.Builder
	b.WriteString("SIP/2.0 " + status + "\r\n")
	for _, l := range strings.Split(req[:strings.Index(req, "\r\n\r\n")], "\r\n")[1:] {
		n := strings.ToLower(strings.TrimSpace(l[:strings.IndexByte(l+":", ':')]))
		switch n {
		case "via", "v", "from", "f", "call-id", "i", "cseq":
			b.WriteString(l + "\r\n")
		case "to", "t":
			if !strings.Contains(l, "tag=") {
				l += ";tag=ue1"
			}
			b.WriteString(l + "\r\n")
		}
	}
	return b.String() + "Content-Length: 0\r\n\r\n"
}

func firstLine(s string) string { l, _, _ := strings.Cut(s, "\r\n"); return l }

func unhexLive(s string) []byte {
	var out []byte
	for _, h := range strings.Fields(s) {
		var b byte
		fmt.Sscanf(h, "%02x", &b)
		out = append(out, b)
	}
	return out
}
