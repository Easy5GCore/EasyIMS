package mms

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/paulmataruso/easyims/internal/mms/pdu"
)

func TestClient(t *testing.T) {
	var put SMPPUpstream
	var deleted, requeued string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/messages":
			if r.URL.Query().Get("limit") != "50" {
				t.Errorf("limit %q", r.URL.Query().Get("limit"))
			}
			io.WriteString(w, `{"messages":[{"ID":"m1","TransactionID":"t1","Status":1,"Direction":0,"From":"+15551230001/TYPE=PLMN","To":["+15551230002/TYPE=PLMN"],"CC":["+15551230003"],"BCC":["+15551230004"],"Subject":"hello","MessageSize":2048,"ReceivedAt":"2026-12-14T10:00:00Z"}]}`)
		case "GET /api/v1/messages/m1/smpp-submissions":
			io.WriteString(w, `{"submissions":[{"SMPPMessageID":"s1","Recipient":"+15551230002","SegmentIndex":0,"SegmentCount":2,"State":1}]}`)
		case "GET /api/v1/messages/m1/events":
			io.WriteString(w, `{"events":[{"Source":"mm1","Type":"received","Summary":"Received","CreatedAt":"2026-12-14T10:00:00Z"}]}`)
		case "GET /api/v1/messages/gone":
			w.WriteHeader(404)
		case "DELETE /api/v1/messages/m1":
			deleted = "m1"
			w.WriteHeader(204)
		case "DELETE /api/v1/messages/m2":
			w.WriteHeader(409)
			io.WriteString(w, `{"title":"Conflict","detail":"only queued or delivering messages can be deleted"}`)
		case "POST /api/v1/messages/m1/actions":
			b, _ := io.ReadAll(r.Body)
			if strings.Contains(string(b), `"requeue"`) {
				requeued = "m1"
			}
			io.WriteString(w, `{}`)
		case "GET /api/v1/smpp/upstreams":
			io.WriteString(w, `{"upstreams":[{"Name":"old","Host":"192.0.2.1","Port":2775},{"Name":"easyims-smsc","Host":"127.0.0.1","Port":2775,"SystemID":"mmsc","Password":"stale","BindMode":"transceiver","Active":true}]}`)
		case "DELETE /api/v1/smpp/upstreams/old":
			w.WriteHeader(204)
		case "PUT /api/v1/smpp/upstreams/easyims-smsc":
			_ = json.NewDecoder(r.Body).Decode(&put)
			io.WriteString(w, `{}`)
		case "GET /api/v1/smpp/status":
			io.WriteString(w, `{"upstreams":[{"name":"easyims-smsc","host":"127.0.0.1","port":2775,"state":2,"system_id":"mmsc"}]}`)
		case "GET /api/v1/system/status":
			io.WriteString(w, `{"version":"d3a95651e263-easyims","uptime":"1m","message_counts":{"queued":2,"delivered":5}}`)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(500)
		}
	}))
	defer srv.Close()
	c := NewClientURL(srv.URL)
	ctx := context.Background()

	ms, err := c.Messages(ctx, 50, "", false)
	if err != nil || len(ms) != 1 {
		t.Fatalf("%v %v", ms, err)
	}
	m := ms[0]
	if m.State != "delivering" || m.From != "+15551230001" || m.To[0] != "+15551230002" || m.Bcc != 1 || m.Subject != "" || !m.SubjectHidden || !m.Waiting() {
		t.Errorf("message without content %+v", m)
	}
	if ms, _ := c.Messages(ctx, 50, "", true); ms[0].Subject != "hello" || ms[0].SubjectHidden {
		t.Errorf("message with content %+v", ms[0])
	}
	ns, err := c.Notifications(ctx, "m1")
	if err != nil || len(ns) != 1 || ns[0].State != "delivered" || ns[0].Segments != 2 {
		t.Errorf("notifications %+v %v", ns, err)
	}
	ev, err := c.Events(ctx, "m1")
	if err != nil || len(ev) != 1 || ev[0].Time == nil {
		t.Errorf("events %+v %v", ev, err)
	}
	if _, err := c.Message(ctx, "gone", false); err != ErrNotFound {
		t.Errorf("gone: %v", err)
	}
	if err := c.Delete(ctx, "m1"); err != nil || deleted != "m1" {
		t.Errorf("delete: %v", err)
	}
	if err := c.Delete(ctx, "m2"); err == nil || !strings.Contains(err.Error(), "only queued") {
		t.Errorf("delete conflict: %v", err)
	}
	if err := c.Requeue(ctx, "m1"); err != nil || requeued != "m1" {
		t.Errorf("requeue: %v", err)
	}

	want := SMPPUpstream{Name: "easyims-smsc", Host: "127.0.0.1", Port: 2775, SystemID: "mmsc", Password: "new", BindMode: "transceiver", RegisteredDelivery: 1, Active: true}
	changed, err := c.EnsureUpstream(ctx, want)
	if err != nil || !changed || put.Password != "new" || put.RegisteredDelivery != 1 {
		t.Errorf("ensure upstream: %v %v %+v", changed, err, put)
	}
	us, err := c.Upstreams(ctx)
	if err != nil || len(us) != 1 || us[0].State != "bound" {
		t.Errorf("upstreams %+v %v", us, err)
	}
	st, err := c.Status(ctx)
	if err != nil || st.Counts["queued"] != 2 {
		t.Errorf("status %+v %v", st, err)
	}
}

func TestSend(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/mms" || r.Header.Get("X-MSISDN") != "+15551230001" {
			t.Errorf("request %s %v", r.URL.Path, r.Header)
		}
		b, _ := io.ReadAll(r.Body)
		p, err := pdu.Decode(b)
		if err != nil || p.Type != pdu.TypeSendReq {
			t.Errorf("not an m-send-req: %v", err)
		}
		w.Header().Set("Content-Type", "application/vnd.wap.mms-message")
		_, _ = w.Write(pdu.EncodeSendConf(p.TransactionID, pdu.StatusOK, ""))
	}))
	defer srv.Close()
	n := srv.Listener.Addr().(*net.TCPAddr).Port
	conf, err := Send(context.Background(), n, "+15551230001", pdu.SendReq{TransactionID: "t1", From: "+15551230001", To: []string{"+15551230002"},
		Parts: []pdu.Part{{ContentType: "text/plain", Data: []byte("hi")}}})
	if err != nil || conf.ResponseStatus != pdu.StatusOK || conf.TransactionID != "t1" {
		t.Fatalf("%+v %v", conf, err)
	}
}

func TestPhoneSettings(t *testing.T) {
	in := PhoneInput{MSISDN: "15551230001", URL: "http://192.0.2.10:8002/mms/tok<&>", APN: "internet", MCC: "001", MNC: "01", Domain: "ims.example.org", Complete: true, MaxBytes: 1 << 20}
	ps := Settings(in)
	if ps.APNType != "default,supl,mms" || ps.MobileConfig == "" || !ps.URLComplete {
		t.Fatalf("%+v", ps)
	}
	// The profile is well-formed XML and carries the escaped URL.
	d := xml.NewDecoder(strings.NewReader(ps.MobileConfig))
	for {
		_, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("profile is not XML: %v", err)
		}
	}
	for _, want := range []string{"com.apple.cellular", "<key>MMSCURL</key>", "tok&lt;&amp;&gt;", "<integer>1048576</integer>"} {
		if !strings.Contains(ps.MobileConfig, want) {
			t.Errorf("profile lacks %s", want)
		}
	}
	// The same phone gets the same identifiers: a new profile replaces the old.
	if MobileConfig(in) != ps.MobileConfig {
		t.Errorf("profile is not stable")
	}
	in.Complete = false
	if ps := Settings(in); ps.MobileConfig != "" {
		t.Errorf("profile without a complete URL")
	}
}
