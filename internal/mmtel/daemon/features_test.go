package daemon

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"github.com/paulmataruso/easyims/internal/mmtel/engine"
	"github.com/paulmataruso/easyims/internal/mmtel/simservs"
	"github.com/paulmataruso/easyims/internal/mmtel/store"
)

func TestFeatureCodes(t *testing.T) {
	cfg := testConfig()
	cfg.Engine.FeatureCodes = engine.DefaultFeatureCodes
	cfg.Engine.Forbidden = []string{"911"}
	s, be := newTestServer(t, cfg)
	me := "sip:+" + msisdn + "@" + domain
	dial := func(served, user string) engine.Decision {
		t.Helper()
		q := url.Values{"case": {"orig"}, "reg": {"reg"}, "served": {served}, "ruri": {"sip:" + user + "@" + domain + ";user=phone"},
			"from": {served}, "pai": {"<" + served + ">"}, "cid": {"fc-" + user}}
		r := do(t, s.Control(), "GET", "/v1/decide?"+q.Encode(), "127.0.0.1", "")
		var d engine.Decision
		if err := json.Unmarshal(r.Body.Bytes(), &d); r.Code != 200 || err != nil {
			t.Fatalf("decide %s: %d %s", user, r.Code, r.Body)
		}
		return d
	}
	form := func() simservs.Form {
		rec, _ := be.Get(t.Context(), imsi)
		doc, err := simservs.ParseDocument(rec.Doc)
		if err != nil {
			t.Fatal(err)
		}
		return simservs.FormOf(doc)
	}
	last := func() store.Change { return be.puts[len(be.puts)-1] }

	// *72 alone with no target yet: the number is needed.
	if d := dial(me, "*72"); d.Action != "feature" || d.Code != 484 {
		t.Fatalf("*72 alone: %+v", d)
	}
	n := len(be.puts)
	d := dial(me, "*7215557654321")
	if d.Code != 603 || d.Reason != "Call forwarding on" {
		t.Fatalf("*72: %+v", d)
	}
	if f := form(); !f.CDIVActive || !f.CFU.Active || f.CFU.Target != "15557654321" {
		t.Fatalf("form after *72: %+v", f)
	}
	if len(be.puts) != n+1 || last().Source != store.SourceCode || last().Actor != "+"+msisdn ||
		last().Summary != "CFU on to 15557654321 (dialled *72)" {
		t.Fatalf("history: %+v", last())
	}
	// The TAS now forwards calls to this subscriber.
	q := url.Values{"case": {"term"}, "reg": {"reg"}, "served": {me}, "ruri": {me}, "pai": {"<sip:+15550000001@" + domain + ">"}, "cid": {"t"}}
	var dec engine.Decision
	_ = json.Unmarshal(do(t, s.Control(), "GET", "/v1/decide?"+q.Encode(), "127.0.0.1", "").Body.Bytes(), &dec)
	if dec.Action != "divert" || !strings.Contains(dec.Target, "15557654321") {
		t.Fatalf("divert after *72: %+v", dec)
	}
	// The same again changes nothing and stores nothing.
	n = len(be.puts)
	if d := dial(me, "*7215557654321"); d.Code != 603 || len(be.puts) != n {
		t.Fatalf("repeat *72: %+v, %d puts", d, len(be.puts)-n)
	}
	// *73 off keeps the target; *72 alone turns it on again.
	if d := dial(me, "*73"); d.Code != 603 || d.Reason != "Call forwarding off" || form().CFU.Active || form().CFU.Target != "15557654321" {
		t.Fatalf("*73: %+v %+v", d, form().CFU)
	}
	if d := dial(me, "*72"); d.Code != 603 || !form().CFU.Active {
		t.Fatalf("*72 again: %+v", d)
	}
	// Forwarding to oneself or to an emergency number is refused.
	if d := dial(me, "*90"+msisdn); d.Code != 403 || !strings.Contains(d.Reason, "own number") {
		t.Fatalf("*90 self: %+v", d)
	}
	if d := dial(me, "*92911"); d.Code != 403 || form().CFNR.Active {
		t.Fatalf("*92 911: %+v", d)
	}
	if d := dial(me, "*925550001"); d.Code != 603 || !form().CFNR.Active {
		t.Fatalf("*92: %+v", d)
	}
	// DND and anonymous call rejection.
	if d := dial(me, "*78"); d.Code != 603 || d.Reason != "Do not disturb on" || last().Summary != "Do Not Disturb on (dialled *78)" || !last().DND {
		t.Fatalf("*78: %+v %+v", d, last())
	}
	if d := dial(me, "*79"); d.Code != 603 || last().DND {
		t.Fatalf("*79: %+v", d)
	}
	if d := dial(me, "*77"); d.Code != 603 || !form().ACR || !form().ICBActive {
		t.Fatalf("*77: %+v", d)
	}
	// A subscriber the HSS knows but without a document gets one.
	other := "sip:+15551230002@" + domain
	if d := dial(other, "*78"); d.Code != 603 {
		t.Fatalf("*78 new subscriber: %+v", d)
	}
	if r, err := be.Get(t.Context(), "001010000000002"); err != nil || !r.DND {
		t.Fatalf("new subscriber: %+v %v", r, err)
	}
	// Nobody the HSS knows: refused.
	if d := dial("sip:+15559999999@"+domain, "*78"); d.Code != 404 {
		t.Fatalf("unknown: %+v", d)
	}
	// A service the subscriber does not have is refused.
	rec, _ := be.Get(t.Context(), imsi)
	p := cfg.ProvisionOf()
	p.CDIV = false
	rec.Doc = ProvisionedDocument(p)
	be.recs[imsi] = rec
	if d := dial(me, "*7215557654321"); d.Code != 403 || d.Reason != "Call forwarding is not provided" {
		t.Fatalf("*72 without CDIV: %+v", d)
	}
	if got := s.m.total("easyims_mmtel_feature_codes_total", ""); got < 10 {
		t.Fatalf("feature code metric: %v", got)
	}
}

func TestFeatureConfig(t *testing.T) {
	c := testConfig()
	if c.Engine.FeatureAnswer != 603 {
		t.Fatalf("default answer %d", c.Engine.FeatureAnswer)
	}
	c.Engine.FeatureCodes = map[string]string{engine.FeatureCFUOn: "*7", engine.FeatureCFUOff: "*73"}
	c.Engine.FeatureAnswer = 200
	err := c.Validate()
	if err == nil || !strings.Contains(err.Error(), "one code starts the other") || !strings.Contains(err.Error(), "feature_answer") {
		t.Fatalf("validate: %v", err)
	}
	if e := testConfig().EngineConfig(); e.FeatureCodes != nil || e.FeatureAnswer != 603 {
		t.Fatalf("engine config: %+v", e)
	}
}

// Spoken confirmations: every change code's decision carries what the
// conference focus says (the feature's message, the forwarding number read
// back digit by digit), every refusal why; per-call codes say nothing.
func TestFeatureAnnouncements(t *testing.T) {
	cfg := testConfig()
	cfg.Engine.FeatureCodes = engine.DefaultFeatureCodes
	cfg.Engine.Forbidden = []string{"911"}
	prompts := map[string]string{
		engine.FeatureCFUOn: "call-fwd-unconditional&activated", engine.FeatureCFUOff: "call-fwd-unconditional&de-activated",
		engine.FeatureCFBOn: "call-fwd-on-busy&activated", engine.FeatureCFNROn: "call-fwd-no-ans&activated",
		engine.FeatureDNDOn: "do-not-disturb&activated", engine.FeatureDNDOff: "do-not-disturb&de-activated",
		engine.FeatureACROn: "activated", engine.PromptNumber: "telephone-number",
		engine.PromptNotAvailable: "feature-not-avail-line", engine.PromptNotAllowed: "privacy-incorrect",
		engine.PromptBadNumber: "privacy-incorrect&check-number-dial-again", engine.PromptDialNumber: "check-number-dial-again",
		engine.PromptDialCodeAlone: "cannot-complete-as-dialed", engine.PromptTryLater: "im-sorry&please-try-call-later",
	}
	cfg.Announce = Announce{Enabled: true, ReadBack: true, Prompts: prompts}
	s, be := newTestServer(t, cfg)
	me := "sip:+" + msisdn + "@" + domain
	dial := func(user string) engine.Decision {
		t.Helper()
		q := url.Values{"case": {"orig"}, "reg": {"reg"}, "served": {me}, "ruri": {"sip:" + user + "@" + domain + ";user=phone"},
			"from": {me}, "pai": {"<" + me + ">"}, "cid": {"an-" + user}}
		r := do(t, s.Control(), "GET", "/v1/decide?"+q.Encode(), "127.0.0.1", "")
		var d engine.Decision
		if err := json.Unmarshal(r.Body.Bytes(), &d); r.Code != 200 || err != nil {
			t.Fatalf("decide %s: %d %s", user, r.Code, r.Body)
		}
		return d
	}
	digits := "&digits/1&digits/5&digits/5&digits/5&digits/7&digits/6&digits/5&digits/4&digits/3&digits/2&digits/1"
	for _, c := range []struct{ dial, prompt string }{
		{"*72", "check-number-dial-again"}, // no target yet
		{"*7215557654321", "call-fwd-unconditional&activated&telephone-number" + digits},
		{"*7215557654321", "call-fwd-unconditional&activated&telephone-number" + digits}, // already so
		{"*73", "call-fwd-unconditional&de-activated"},
		{"*72", "call-fwd-unconditional&activated&telephone-number" + digits}, // the last target again
		{"*92911", "privacy-incorrect"},
		{"*92abc", "privacy-incorrect&check-number-dial-again"},
		{"*7815551234", "cannot-complete-as-dialed"},
		{"*67", "check-number-dial-again"},
		{"*78", "do-not-disturb&activated"},
		{"*77", "activated"},
	} {
		d := dial(c.dial)
		if d.Action != "feature" || d.Prompt != c.prompt {
			t.Errorf("%s: %q (code %d %q), want %q", c.dial, d.Prompt, d.Code, d.Reason, c.prompt)
		}
	}
	// A per-call code just places the call.
	if d := dial("*6715550001"); d.Action == "feature" || d.Prompt != "" {
		t.Errorf("*67 and a number: %+v", d)
	}
	// Read-back off: the message alone.
	s.cfg.Announce.ReadBack = false
	if d := dial("*72"); d.Prompt != "call-fwd-unconditional&activated" {
		t.Errorf("read-back off: %q", d.Prompt)
	}
	// A message left blank: the call ends with its SIP answer.
	s.cfg.Announce.Prompts = map[string]string{}
	if d := dial("*73"); d.Prompt != "" || d.Code != 603 {
		t.Errorf("blank message: %+v", d)
	}
	// A service the subscriber does not have.
	s.cfg.Announce.Prompts = prompts
	rec, _ := be.Get(t.Context(), imsi)
	p := cfg.ProvisionOf()
	p.CDIV = false
	rec.Doc = ProvisionedDocument(p)
	be.recs[imsi] = rec
	if d := dial("*90"); d.Prompt != "feature-not-avail-line" {
		t.Errorf("*90 without CDIV: %+v", d)
	}
	// Off: no prompt at all.
	s.cfg.Announce.Enabled = false
	if d := dial("*78"); d.Prompt != "" || d.Code != 603 {
		t.Errorf("announcements off: %+v", d)
	}
}

func TestRefusalPrompt(t *testing.T) {
	for _, c := range []struct {
		code int
		why  string
		want string
	}{
		{484, engine.WhyDialNumber, engine.PromptDialNumber},
		{484, whyDialTarget, engine.PromptDialNumber},
		{484, engine.WhyDialCodeAlone, engine.PromptDialCodeAlone},
		{484, engine.WhyNotANumber, engine.PromptBadNumber},
		{403, "Call forwarding is not available", engine.PromptNotAvailable},
		{403, "Anonymous call rejection is not provided", engine.PromptNotAvailable},
		{404, "No service settings for this subscriber", engine.PromptNotAvailable},
		{480, "Try again later", engine.PromptTryLater},
		{403, "Calls cannot be forwarded to an emergency number", engine.PromptNotAllowed},
	} {
		if got := refusalPrompt(c.code, c.why); got != c.want {
			t.Errorf("%d %q: %s, want %s", c.code, c.why, got, c.want)
		}
	}
}
