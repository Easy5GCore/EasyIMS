package conf

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const dom = "ims.mnc001.mcc001.3gppnetwork.org"

// fakeARI records the requests the controller makes.
type fakeARI struct {
	mu   sync.Mutex
	reqs []string
	body map[string]string // path -> JSON body
}

func (f *fakeARI) handler(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	line := r.Method + " " + strings.TrimPrefix(r.URL.Path, "/ari")
	if q := r.URL.Query(); len(q) > 0 {
		line += " " + r.URL.Query().Encode()
	}
	f.reqs = append(f.reqs, line)
	if len(b) > 0 {
		f.body[strings.TrimPrefix(r.URL.Path, "/ari")] = string(b)
	}
	f.mu.Unlock()
	if r.Method == http.MethodGet {
		_, _ = w.Write([]byte("[]"))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// take returns and clears the recorded requests.
func (f *fakeARI) take() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.reqs
	f.reqs = nil
	return out
}

func has(reqs []string, prefix string) bool {
	for _, r := range reqs {
		if strings.HasPrefix(r, prefix) {
			return true
		}
	}
	return false
}

func newTestController(t *testing.T, cfg Config) (*Controller, *fakeARI, *[]string) {
	t.Helper()
	f := &fakeARI{body: map[string]string{}}
	srv := httptest.NewServer(http.HandlerFunc(f.handler))
	t.Cleanup(srv.Close)
	if cfg.Domain == "" {
		cfg.Domain = dom
		cfg.FocusHost = "conf." + dom
		cfg.Endpoint = "tas"
	}
	calls := NewCalls(time.Hour, 100)
	c := NewController(cfg, &ARI{Base: srv.URL, User: "u", Password: "p", App: "easyims-conf"}, calls, nil)
	var changed []string
	var mu sync.Mutex
	c.Changed = func(room string) { mu.Lock(); changed = append(changed, room); mu.Unlock() }
	return c, f, &changed
}

func start(c *Controller, ch, number string, args ...string) {
	c.Handle(context.Background(), Event{Type: "StasisStart", Channel: &Channel{ID: ch, Caller: CallerID{Number: number}}, Args: args})
}

func gone(c *Controller, ch string, cause int) {
	c.Handle(context.Background(), Event{Type: "StasisEnd", Channel: &Channel{ID: ch}, Cause: cause})
}

func TestControllerCreateJoinFull(t *testing.T) {
	c, f, changed := newTestController(t, Config{})
	c.cfg.MaxParticipants = 3
	c.cfg.JoinTones = true

	start(c, "ch-a", "+15550001", "conf-r1", "create")
	reqs := f.take()
	for _, want := range []string{"POST /bridges/conf-r1 name=conf-r1&type=mixing", "POST /channels/ch-a/answer", "POST /bridges/conf-r1/addChannel channel=ch-a"} {
		if !has(reqs, want) {
			t.Errorf("create: no %q in %v", want, reqs)
		}
	}
	if has(reqs, "POST /bridges/conf-r1/play") {
		t.Error("tone played for the creator")
	}
	info, ok := c.Info("conf-r1")
	if !ok || len(info.Users) != 1 || !info.Users[0].Creator || info.Users[0].URI != "sip:+15550001@"+dom+";user=phone" {
		t.Fatalf("info %+v", info)
	}
	if info.URI != "sip:conf-r1@conf."+dom {
		t.Errorf("conference URI %q", info.URI)
	}

	start(c, "ch-b", "+15550002", "conf-r1", "")
	if reqs := f.take(); !has(reqs, "POST /bridges/conf-r1/play media=sound%3Abeep") || !has(reqs, "POST /bridges/conf-r1/addChannel channel=ch-b") {
		t.Errorf("join: %v", reqs)
	}
	start(c, "ch-c", "+15550003", "conf-r1", "")
	f.take()
	start(c, "ch-d", "+15550004", "conf-r1", "")
	if reqs := f.take(); !has(reqs, "DELETE /channels/ch-d reason=busy") {
		t.Errorf("full: %v", reqs)
	}
	start(c, "ch-e", "+15550005", "conf-nope", "")
	if reqs := f.take(); !has(reqs, "DELETE /channels/ch-e reason=unallocated") {
		t.Errorf("unknown conference: %v", reqs)
	}
	start(c, "ch-f", "+15550006", "1234", "create")
	if reqs := f.take(); !has(reqs, "DELETE /channels/ch-f reason=unallocated") {
		t.Errorf("not a conference: %v", reqs)
	}
	if st := c.Stats(); st.Conferences != 1 || st.Participants != 3 {
		t.Errorf("stats %+v", st)
	}
	if len(*changed) != 3 {
		t.Errorf("changed %v", *changed)
	}

	// The creator leaves: the conference ends for everyone.
	gone(c, "ch-a", 16)
	reqs = f.take()
	for _, want := range []string{"DELETE /channels/ch-b reason=normal", "DELETE /channels/ch-c reason=normal", "DELETE /bridges/conf-r1"} {
		if !has(reqs, want) {
			t.Errorf("end: no %q in %v", want, reqs)
		}
	}
	if c.Exists("conf-r1") {
		t.Error("conference still exists")
	}
	if _, ok := c.Info("conf-r1"); ok {
		t.Error("info of an ended conference")
	}
}

func TestControllerKeepWithoutCreator(t *testing.T) {
	c, f, _ := newTestController(t, Config{})
	c.cfg.KeepWithoutCreator = true
	start(c, "a", "+15550001", "conf-k", "create")
	start(c, "b", "+15550002", "conf-k", "")
	start(c, "c", "+15550003", "conf-k", "")
	f.take()
	gone(c, "a", 16)
	if !c.Exists("conf-k") {
		t.Fatal("ended with two people left")
	}
	if reqs := f.take(); has(reqs, "DELETE") {
		t.Errorf("hung up: %v", reqs)
	}
	// One person left without the creator: over.
	gone(c, "b", 16)
	if c.Exists("conf-k") {
		t.Error("kept for one person")
	}
	if reqs := f.take(); !has(reqs, "DELETE /channels/c reason=normal") {
		t.Errorf("end: %v", reqs)
	}
}

func TestControllerTransferWithReplaces(t *testing.T) {
	c, f, _ := newTestController(t, Config{})
	// A called B; the TAS recorded both legs.
	c.calls.Record("call-ab", "orig", "sip:+15550001@"+dom, "sip:+15550002@"+dom+";user=phone", "<sip:+15550001@"+dom+">", "<sip:+15550001@"+dom+">")
	c.calls.Record("call-ab", "term", "sip:+15550002@"+dom, "sip:+15550002@"+dom, "<sip:+15550001@"+dom+">", "<sip:+15550001@"+dom+">")
	start(c, "a", "+15550001", "conf-t", "create")
	f.take()

	// The phone's Refer-To has only the MGCF-style contact; the call it
	// replaces says who that is.
	ev := Event{Type: "ChannelTransfer"}
	ev.ReferredBy = &struct {
		SourceChannel *Channel `json:"source_channel"`
	}{SourceChannel: &Channel{ID: "a"}}
	ev.ReferTo = &struct {
		RequestedDestination struct {
			ProtocolID  string          `json:"protocol_id"`
			Destination string          `json:"destination"`
			Params      []ProtocolParam `json:"additional_protocol_params"`
		} `json:"requested_destination"`
	}{}
	ev.ReferTo.RequestedDestination.ProtocolID = "call-ab"
	ev.ReferTo.RequestedDestination.Destination = "contact-b"
	ev.ReferTo.RequestedDestination.Params = []ProtocolParam{{"from", "tag-a"}, {"to", "tag-b"}}
	c.Handle(context.Background(), ev)

	reqs := f.take()
	var leg string
	for _, r := range reqs {
		if strings.HasPrefix(r, "POST /channels/conf-leg-") {
			leg = strings.Fields(r)[1][len("/channels/"):]
			if !strings.Contains(r, "endpoint=PJSIP%2Ftas%2Fsip%3A%2B15550002%40"+dom+"%3Buser%3Dphone") || !strings.Contains(r, "appArgs=conf-t%2Cparticipant") {
				t.Errorf("originate %q", r)
			}
		}
	}
	if leg == "" {
		t.Fatalf("no originate in %v", reqs)
	}
	var body struct {
		Variables map[string]string `json:"variables"`
	}
	_ = json.Unmarshal([]byte(f.body["/channels/"+leg]), &body)
	if body.Variables["PJSIP_HEADER(add,Replaces)"] != "call-ab;to-tag=tag-b;from-tag=tag-a" ||
		body.Variables["PJSIP_HEADER(add,Referred-By)"] != "<sip:+15550001@"+dom+";user=phone>" ||
		body.Variables["PJSIP_TRANSFER_HANDLING()"] != "ari-only" {
		t.Errorf("variables %v", body.Variables)
	}
	info, _ := c.Info("conf-t")
	if len(info.Users) != 2 || info.Users[1].State != StateDialing {
		t.Errorf("info %+v", info.Users)
	}

	// Asterisk echoes the event with a state for each progress report:
	// no second call.
	ev.State = "channel_answered"
	c.Handle(context.Background(), ev)
	if reqs := f.take(); has(reqs, "POST /channels/conf-leg-") {
		t.Errorf("echo dialled again: %v", reqs)
	}

	// B answers: in the bridge, and A's REFER succeeds.
	start(c, leg, "", "conf-t", "participant")
	reqs = f.take()
	if !has(reqs, "POST /bridges/conf-t/addChannel channel="+leg) || !has(reqs, "POST /channels/a/transfer_progress states=channel_answered") {
		t.Errorf("answered: %v", reqs)
	}
	if st := c.Stats(); st.Participants != 2 {
		t.Errorf("stats %+v", st)
	}

	// The same REFER without Replaces for someone already in: removal.
	ev.State = ""
	ev.ReferTo.RequestedDestination.ProtocolID = ""
	ev.ReferTo.RequestedDestination.Params = nil
	ev.ReferTo.RequestedDestination.Destination = "+15550002"
	c.Handle(context.Background(), ev)
	reqs = f.take()
	if !has(reqs, "DELETE /channels/"+leg+" reason=normal") || !has(reqs, "POST /channels/a/transfer_progress states=channel_answered") {
		t.Errorf("removal: %v", reqs)
	}
}

func TestControllerDialOutFails(t *testing.T) {
	c, f, _ := newTestController(t, Config{})
	start(c, "a", "+15550001", "conf-f", "create")
	f.take()
	var code int
	if err := c.Invite(context.Background(), "conf-f", "a", "sip:+15550001@"+dom, "tel:+1-555-000-3", "", func(n int) { code = n }); err != nil {
		t.Fatal(err)
	}
	var leg string
	for _, r := range f.take() {
		if strings.HasPrefix(r, "POST /channels/conf-leg-") {
			leg = strings.Fields(r)[1][len("/channels/"):]
		}
	}
	gone(c, leg, 17)
	if code != 486 {
		t.Errorf("done(%d), want 486", code)
	}
	if reqs := f.take(); !has(reqs, "POST /channels/a/transfer_progress states=channel_declined") {
		t.Errorf("progress: %v", reqs)
	}
	if !c.Exists("conf-f") {
		t.Error("conference ended when an invitation failed")
	}
	if err := c.Invite(context.Background(), "conf-f", "", "", "<sip:x y>", "", nil); err != ErrBadTarget {
		t.Errorf("bad target: %v", err)
	}
	if err := c.Invite(context.Background(), "conf-none", "", "", "+15550003", "", nil); err != ErrNoConference {
		t.Errorf("no conference: %v", err)
	}
}

func TestDialURI(t *testing.T) {
	c := NewController(Config{Domain: dom}, nil, nil, nil)
	for in, want := range map[string]string{
		"+15550002":        "sip:+15550002@" + dom + ";user=phone",
		"tel:+1-555-000-2": "sip:+15550002@" + dom + ";user=phone",
		"<sip:+15550002@other.example;user=phone?Replaces=x>": "sip:+15550002@" + dom + ";user=phone",
		"sip:alice@example.org;transport=tcp":                 "sip:alice@example.org",
		"sip:bob%40x@example.org":                             "",
		"alice":                                               "sip:alice@" + dom,
		"sip:host-only.example":                               "",
		"":                                                    "",
		"<sip:a b@example.org>":                               "",
	} {
		if got := c.dialURI(in); got != want {
			t.Errorf("dialURI(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCallsPeer(t *testing.T) {
	c := NewCalls(time.Hour, 10)
	c.Record("x", "orig", "sip:+15550001@"+dom, "tel:+15550002", "<sip:+15550001@"+dom+">", "")
	c.Record("y", "term", "sip:+15550001@"+dom, "sip:+15550001@"+dom, "<sip:anon@anonymous.invalid>", "<sip:+15550009@"+dom+">")
	c.Record("z", "orig", "sip:+15550007@"+dom, "sip:+15550001@"+dom, "", "")
	c.Record("w", "bogus", "sip:a@b", "", "", "")
	for _, tc := range []struct{ id, me, want string }{
		{"x", "sip:+15550001@" + dom + ";user=phone", "tel:+15550002"},
		{"x", "tel:15550001", "tel:+15550002"},
		{"y", "sip:+15550001@" + dom, "sip:+15550009@" + dom},
		{"z", "sip:+15550001@" + dom, "sip:+15550007@" + dom},
		{"w", "sip:a@b", ""},
		{"none", "sip:a@b", ""},
		{"x", "", ""},
	} {
		if got := c.Peer(tc.id, tc.me); got != tc.want {
			t.Errorf("Peer(%s, %s) = %q, want %q", tc.id, tc.me, got, tc.want)
		}
	}
	var nilCalls *Calls
	nilCalls.Record("a", "orig", "", "", "", "")
	if nilCalls.Peer("a", "b") != "" {
		t.Error("nil cache")
	}
	// Bounded: no more than max calls.
	small := NewCalls(time.Hour, 2)
	for _, id := range []string{"1", "2", "3"} {
		small.Record(id, "orig", "sip:a@b", "sip:c@d", "", "")
	}
	if small.Peer("3", "sip:a@b") != "" {
		t.Error("over the limit")
	}
}

func TestNumberAndSameParty(t *testing.T) {
	for in, want := range map[string]string{
		"tel:+1-555-000-1":           "+15550001",
		"sip:+15550001@x;user=phone": "+15550001",
		"<sip:15550001@x>":           "15550001",
		"sip:alice@x":                "",
		"+":                          "",
		"sip:host":                   "",
		"(555) 000.1":                "5550001",
	} {
		if got := Number(in); got != want {
			t.Errorf("Number(%q) = %q, want %q", in, got, want)
		}
	}
	if !SameParty("tel:+15550001", "sip:15550001@x;user=phone") || SameParty("sip:a@x", "sip:b@x") ||
		!SameParty("<sip:Alice@X;transport=tcp>", "sip:alice@x") || SameParty("", "") {
		t.Error("SameParty")
	}
}

func TestParseReferTo(t *testing.T) {
	for _, tc := range []struct{ in, target, method, replaces string }{
		{"<sip:+15550002@d;user=phone?Replaces=abc%3Bto-tag%3D1%3Bfrom-tag%3D2>", "sip:+15550002@d;user=phone", "INVITE", "abc;to-tag=1;from-tag=2"},
		{"<sip:+15550003@d;method=BYE>", "sip:+15550003@d", "BYE", ""},
		{"sip:bob@d", "sip:bob@d", "INVITE", ""},
		{`"Bob" <sip:bob@d;transport=udp>;x=y`, "sip:bob@d", "INVITE", ""},
	} {
		target, method, replaces := parseReferTo(tc.in)
		if target != tc.target || method != tc.method || replaces != tc.replaces {
			t.Errorf("parseReferTo(%q) = %q %q %q", tc.in, target, method, replaces)
		}
	}
}

func TestConferenceInfo(t *testing.T) {
	in := Info{URI: "sip:conf-1@conf.d", Max: 6, Active: true, Users: []Leg{
		{URI: "sip:+1@d;user=phone", State: StateConnected, Creator: true, Joined: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)},
		{URI: "sip:a&b@d", State: StateDialing, dialled: true},
		{URI: "sip:+3@d", State: StateOnHold},
	}}
	x := string(conferenceInfo(in, 7, "conf.d"))
	for _, want := range []string{
		`entity="sip:conf-1@conf.d" state="full" version="7"`,
		"<maximum-user-count>6</maximum-user-count>", "<user-count>2</user-count>", "<active>true</active>",
		"<roles><entry>creator</entry></roles>", "<when>2026-01-02T03:04:05Z</when>",
		`entity="sip:a&amp;b@d"`, "<status>dialing-out</status>", "<joining-method>dialed-out</joining-method>",
		"<status>inactive</status>", "<status>sendonly</status>",
	} {
		if !strings.Contains(x, want) {
			t.Errorf("no %q in\n%s", want, x)
		}
	}
	ended := string(conferenceInfo(Info{URI: "sip:conf-1@conf.d", Max: 6}, 8, "conf.d"))
	if !strings.Contains(ended, "<active>false</active>") || !strings.Contains(ended, "<user-count>0</user-count>") {
		t.Errorf("ended conference:\n%s", ended)
	}
}

func TestSIPParse(t *testing.T) {
	raw := "SUBSCRIBE sip:conf-1@conf.d SIP/2.0\r\nv: SIP/2.0/UDP 1.2.3.4;branch=z9hG4bKx\r\nf: <sip:a@d>;tag=t1\r\n" +
		"t: <sip:conf-1@conf.d>\r\ni: cid\r\nCSeq: 4 SUBSCRIBE\r\no: conference\r\nRecord-Route: <sip:p1;lr>, <sip:p2;lr>\r\n" +
		"Record-Route: <sip:p3;lr>\r\nm: <sip:a@1.2.3.4>\r\nl: 0\r\n\r\n"
	m, err := parseSIP([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if m.method != "SUBSCRIBE" || m.ruri != "sip:conf-1@conf.d" || m.get("call-id") != "cid" || m.get("event") != "conference" {
		t.Errorf("parsed %+v", m)
	}
	if rr := m.all("record-route"); len(rr) != 3 || rr[1] != "<sip:p2;lr>" {
		t.Errorf("record-route %v", rr)
	}
	if n, meth := m.cseq(); n != 4 || meth != "SUBSCRIBE" {
		t.Errorf("cseq %d %s", n, meth)
	}
	if headerParam(m.get("from"), "tag") != "t1" || uriUser(m.ruri) != "conf-1" {
		t.Error("helpers")
	}
	resp := string(response(m, 200, "OK", "lt", []sipHeader{{"Expires", "60"}}, "", nil))
	for _, want := range []string{"SIP/2.0 200 OK\r\n", "To: <sip:conf-1@conf.d>;tag=lt\r\n", "Expires: 60\r\n", "CSeq: 4 SUBSCRIBE\r\n", "Content-Length: 0\r\n"} {
		if !strings.Contains(resp, want) {
			t.Errorf("no %q in\n%s", want, resp)
		}
	}
	if _, err := parseSIP([]byte("garbage")); err == nil {
		t.Error("garbage parsed")
	}
}
