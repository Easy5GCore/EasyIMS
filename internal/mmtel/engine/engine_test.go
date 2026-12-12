package engine

import (
	"strings"
	"testing"

	"github.com/paulmataruso/easyims/internal/mmtel/simservs"
	"github.com/paulmataruso/easyims/internal/mmtel/xcap"
)

const dom = "ims.mnc001.mcc001.3gppnetwork.org"

var cfg = Config{Domain: dom, CountryCode: "1", IntlPrefix: "011", MaxDiversions: 5, UnregisteredIsUnreachable: true,
	DefaultNoReplyTimer: 20, Notify181: true, DiversionHeader: true, ConferenceEnabled: true,
	FactoryURIs: []string{"sip:mmtel@conf-factory." + dom}, FocusHost: "127.0.1.7:5070", DNDCode: 486}

// subWith builds a subscriber whose document has the form applied.
func subWith(t *testing.T, edit func(f *simservs.Form)) Subscriber {
	t.Helper()
	d := simservs.NewDocument(simservs.DefaultProvision())
	f := simservs.FormOf(d)
	edit(&f)
	out, err := simservs.ApplyForm(d, f)
	if err != nil {
		t.Fatal(err)
	}
	return Subscriber{IMSI: "001010000000001", MSISDN: "15125550100", Doc: simservs.Read(out)}
}

func lookupOf(s Subscriber) Lookup {
	return func(id string) (Subscriber, bool, error) {
		if strings.Contains(id, s.MSISDN) {
			return s, true, nil
		}
		return Subscriber{}, false, nil
	}
}

func term(served string) Request {
	return Request{Case: "term", RegState: "reg", Served: served, RURI: served, From: "sip:+15125550200@" + dom,
		PAI: "sip:+15125550200@" + dom, CallID: "abc"}
}

const bob = "sip:+15125550100@" + dom

func decide(t *testing.T, s Subscriber, r Request) Decision {
	t.Helper()
	d, err := Decide(cfg, r, lookupOf(s))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestUnknownSubscriberContinues(t *testing.T) {
	d := decide(t, subWith(t, func(*simservs.Form) {}), term("sip:+19995550000@"+dom))
	if d.Known || d.Action != "continue" {
		t.Fatalf("%+v", d)
	}
}

func TestCFU(t *testing.T) {
	s := subWith(t, func(f *simservs.Form) { f.CFU = simservs.Forward{Active: true, Target: "+15125550111"} })
	d := decide(t, s, term(bob))
	if d.Action != "divert" || d.Service != "CFU" || d.Target != "sip:+15125550111@"+dom+";user=phone" || d.Notify != 1 {
		t.Fatalf("%+v", d)
	}
	want := "<" + bob + "?Reason=SIP%3Bcause%3D302%3Btext%3D%22Moved%20Temporarily%22>;index=1,<sip:+15125550111@" + dom + ";user=phone;cause=302>;index=1.1;mp=1"
	if d.History != want {
		t.Fatalf("History-Info\n got %s\nwant %s", d.History, want)
	}
	if d.Diversion != "<"+bob+">;reason=unconditional;counter=1" {
		t.Fatalf("Diversion %s", d.Diversion)
	}
	// Deactivated: no diversion.
	s = subWith(t, func(f *simservs.Form) { f.CFU = simservs.Forward{Active: false, Target: "+15125550111"} })
	if d := decide(t, s, term(bob)); d.Action != "continue" {
		t.Fatalf("%+v", d)
	}
	// Service inactive: no diversion.
	s = subWith(t, func(f *simservs.Form) {
		f.CFU = simservs.Forward{Active: true, Target: "+15125550111"}
		f.CDIVActive = false
	})
	if d := decide(t, s, term(bob)); d.Action != "continue" {
		t.Fatalf("%+v", d)
	}
}

func TestEventDiversions(t *testing.T) {
	s := subWith(t, func(f *simservs.Form) {
		f.CFB = simservs.Forward{Active: true, Target: "+15125550112"}
		f.CFNR = simservs.Forward{Active: true, Target: "tel:+15125550113"}
		f.CFNRc = simservs.Forward{Active: true, Target: "sip:voicemail@" + dom}
		f.NoReplyTimer = 15
	})
	d := decide(t, s, term(bob))
	if d.Action != "continue" || d.Service != "CDIV" || d.Timer != 15 || d.EventNotify != 1 {
		t.Fatalf("%+v", d)
	}
	if !strings.HasPrefix(d.Busy, "sip:+15125550112@") || !strings.Contains(d.BusyHI, "cause=486") || !strings.Contains(d.BusyDiv, "user-busy") {
		t.Fatalf("busy %+v", d)
	}
	if !strings.HasPrefix(d.NoAnswer, "sip:+15125550113@") || !strings.Contains(d.NoAnswerHI, "cause=408") {
		t.Fatalf("no answer %+v", d)
	}
	if d.Unreach != "sip:voicemail@"+dom || !strings.Contains(d.UnreachHI, "cause=503") {
		t.Fatalf("unreachable %+v", d)
	}
}

func TestNotRegistered(t *testing.T) {
	req := term(bob)
	req.RegState = "unreg"
	s := subWith(t, func(f *simservs.Form) {
		f.CFNL = simservs.Forward{Active: true, Target: "+15125550114"}
		f.CFNRc = simservs.Forward{Active: true, Target: "+15125550115"}
	})
	if d := decide(t, s, req); d.Action != "divert" || d.Service != "CFNL" || !strings.Contains(d.Target, "550114") || !strings.Contains(d.History, "cause=404") {
		t.Fatalf("CFNL preferred: %+v", d)
	}
	s = subWith(t, func(f *simservs.Form) { f.CFNRc = simservs.Forward{Active: true, Target: "+15125550115"} })
	if d := decide(t, s, req); d.Action != "divert" || d.Service != "CFNRc" || !strings.Contains(d.Target, "550115") {
		t.Fatalf("CFNRc covers unregistered: %+v", d)
	}
	c := cfg
	c.UnregisteredIsUnreachable = false
	if d, _ := Decide(c, req, lookupOf(s)); d.Action != "continue" {
		t.Fatalf("CFNRc should not cover unregistered when off: %+v", d)
	}
	// Registered users ignore CFNL at setup.
	s = subWith(t, func(f *simservs.Form) { f.CFNL = simservs.Forward{Active: true, Target: "+15125550114"} })
	if d := decide(t, s, term(bob)); d.Action != "continue" || d.Busy != "" {
		t.Fatalf("%+v", d)
	}
}

func TestDiversionLimitAndSelf(t *testing.T) {
	s := subWith(t, func(f *simservs.Form) { f.CFU = simservs.Forward{Active: true, Target: "+15125550111"} })
	req := term(bob)
	var hi []string
	for i := 0; i < 5; i++ {
		hi = append(hi, "<sip:+1512555030"+string(rune('0'+i))+"@"+dom+";cause=302>;index=1."+string(rune('1'+i)))
	}
	req.History = strings.Join(hi, ", ")
	if d := decide(t, s, req); d.Action != "continue" {
		t.Fatalf("limit not applied: %+v", d)
	}
	// A rule pointing back at the served user (written another way) is ignored.
	s = subWith(t, func(f *simservs.Form) { f.CFU = simservs.Forward{Active: true, Target: "tel:+15125550100"} })
	s.Doc.CDIV.Rules[0].Target = "tel:+15125550100"
	if d := decide(t, s, term(bob)); d.Action != "continue" {
		t.Fatalf("self-forward: %+v", d)
	}
}

func TestEmptyTargetStops(t *testing.T) {
	src := `<simservs xmlns="` + simservs.NS + `" xmlns:cp="` + simservs.NSCP + `"><communication-diversion active="true"><cp:ruleset>
<cp:rule id="a"><cp:conditions><media>audio</media></cp:conditions><cp:actions><forward-to><target/></forward-to></cp:actions></cp:rule>
<cp:rule id="b"><cp:actions><forward-to><target>+15125550111</target></forward-to></cp:actions></cp:rule>
</cp:ruleset></communication-diversion></simservs>`
	doc, err := xcap.Parse([]byte(src), nil)
	if err != nil {
		t.Fatal(err)
	}
	s := Subscriber{MSISDN: "15125550100", Doc: simservs.Read(doc)}
	if d := decide(t, s, term(bob)); d.Action != "continue" {
		t.Fatalf("empty target should end evaluation: %+v", d)
	}
}

func TestIncomingBarring(t *testing.T) {
	s := subWith(t, func(f *simservs.Form) { f.ACR = true })
	anon := term(bob)
	anon.PAI = ""
	anon.From = "sip:anonymous@anonymous.invalid"
	if d := decide(t, s, anon); d.Action != "reject" || d.Code != 433 || d.Service != "ACR" {
		t.Fatalf("ACR: %+v", d)
	}
	priv := term(bob)
	priv.Privacy = "id"
	if d := decide(t, s, priv); d.Code != 433 {
		t.Fatalf("Privacy id is anonymous: %+v", d)
	}
	if d := decide(t, s, term(bob)); d.Action != "continue" {
		t.Fatalf("identified caller rejected: %+v", d)
	}
	s = subWith(t, func(f *simservs.Form) { f.BAIC = true; f.CFU = simservs.Forward{Active: true, Target: "+15125550111"} })
	if d := decide(t, s, term(bob)); d.Action != "reject" || d.Code != 603 || d.Service != "ICB" {
		t.Fatalf("BAIC before CFU: %+v", d)
	}
	c := cfg
	c.DisableICB = true
	if d, _ := Decide(c, term(bob), lookupOf(s)); d.Action != "divert" {
		t.Fatalf("network-disabled ICB still applied: %+v", d)
	}
}

func TestDND(t *testing.T) {
	s := subWith(t, func(*simservs.Form) {})
	s.DND = true
	if d := decide(t, s, term(bob)); d.Action != "reject" || d.Code != 486 || d.Service != "DND" {
		t.Fatalf("%+v", d)
	}
}

func orig(ruri string) Request {
	return Request{Case: "orig", RegState: "reg", Served: bob, RURI: ruri, From: bob, PAI: bob, CallID: "c1"}
}

func TestOutgoingBarring(t *testing.T) {
	s := subWith(t, func(f *simservs.Form) { f.BOIC = true })
	if d := decide(t, s, orig("sip:+4930123456@"+dom+";user=phone")); d.Action != "reject" || d.Code != 603 || d.Service != "OCB" {
		t.Fatalf("BOIC +49: %+v", d)
	}
	if d := decide(t, s, orig("sip:01144123456@"+dom+";user=phone")); d.Action != "reject" {
		t.Fatalf("BOIC 011 prefix: %+v", d)
	}
	if d := decide(t, s, orig("sip:+15125550111@"+dom)); d.Action != "reject" {
		t.Fatalf("BOIC bars international format even to the home country: %+v", d)
	}
	if d := decide(t, s, orig("sip:5125550111@"+dom)); d.Action != "continue" {
		t.Fatalf("national number barred: %+v", d)
	}
	s = subWith(t, func(f *simservs.Form) { f.BOICExHC = true })
	if d := decide(t, s, orig("sip:+15125550111@"+dom)); d.Action != "continue" {
		t.Fatalf("BOIC-exHC barred the home country: %+v", d)
	}
	if d := decide(t, s, orig("tel:+4930123456")); d.Action != "reject" {
		t.Fatalf("BOIC-exHC let +49 through: %+v", d)
	}
	s = subWith(t, func(f *simservs.Form) { f.BAOC = true })
	if d := decide(t, s, orig("sip:5125550111@"+dom)); d.Action != "reject" {
		t.Fatalf("BAOC: %+v", d)
	}
}

func TestEmergencyNeverBarred(t *testing.T) {
	c := cfg
	c.Emergency = []string{"911", "999"}
	s := subWith(t, func(f *simservs.Form) { f.BAOC = true; f.OIR = "restricted" })
	for _, ruri := range []string{"sip:911@" + dom + ";user=phone", "tel:999;phone-context=" + dom, "urn:service:sos.police"} {
		d, err := Decide(c, orig(ruri), lookupOf(s))
		if err != nil {
			t.Fatal(err)
		}
		if d.Action != "continue" || d.Privacy != "" || d.Anonymize != 0 {
			t.Fatalf("%s: %+v", ruri, d)
		}
	}
	if d, _ := Decide(c, orig("sip:9110@"+dom), lookupOf(s)); d.Action != "reject" {
		t.Fatalf("a longer number is not an emergency number: %+v", d)
	}
}

func TestIdentity(t *testing.T) {
	s := subWith(t, func(f *simservs.Form) { f.OIR = "restricted" })
	if d := decide(t, s, orig("sip:5125550111@"+dom)); d.Privacy != "id" || d.Anonymize != 1 || d.Service != "OIR" {
		t.Fatalf("OIR: %+v", d)
	}
	r := orig("sip:5125550111@" + dom)
	r.Privacy = "none"
	if d := decide(t, s, r); d.Privacy != "" {
		t.Fatalf("temporary override ignored: %+v", d)
	}
	s = subWith(t, func(f *simservs.Form) { f.OIR = "not-restricted" })
	if d := decide(t, s, orig("sip:5125550111@"+dom)); d.Privacy != "" {
		t.Fatalf("not-restricted added privacy: %+v", d)
	}
	s = subWith(t, func(f *simservs.Form) { f.OIP = false; f.TIR = true })
	if d := decide(t, s, term(bob)); d.HideCaller != 1 || d.TIR != 1 {
		t.Fatalf("OIP/TIR: %+v", d)
	}
	s = subWith(t, func(f *simservs.Form) { f.TIP = false })
	if d := decide(t, s, orig("sip:5125550111@"+dom)); d.StripCOLP != 1 {
		t.Fatalf("TIP: %+v", d)
	}
}

func TestConferenceFactory(t *testing.T) {
	s := subWith(t, func(*simservs.Form) {})
	d := decide(t, s, orig("sip:mmtel@conf-factory."+dom+";transport=tcp"))
	if d.Action != "conference" || d.Focus != "sip:"+d.Room+"@127.0.1.7:5070" || !strings.HasPrefix(d.Room, "conf-") {
		t.Fatalf("%+v", d)
	}
	r2 := orig("sip:mmtel@conf-factory." + dom)
	r2.CallID = "other"
	if d2 := decide(t, s, r2); d2.Room == d.Room {
		t.Fatal("two factory calls share a room")
	}
	c := cfg
	c.ConferenceEnabled = false
	if d, _ := Decide(c, orig("sip:mmtel@conf-factory."+dom), lookupOf(s)); d.Action != "continue" {
		t.Fatalf("conference off: %+v", d)
	}
}

func TestHistoryChains(t *testing.T) {
	// A second diversion extends the chain from the served user's entry.
	first := historyWith(nil, bob, "sip:+15125550111@"+dom+";user=phone", 302)
	h := parseHistory(first)
	if len(h) != 2 || diversions(h) != 1 {
		t.Fatalf("%+v", h)
	}
	second := historyWith(h, "sip:+15125550111@"+dom, "sip:+15125550122@"+dom+";user=phone", 486)
	h2 := parseHistory(second)
	if len(h2) != 3 || h2[2].Index != "1.1.1" || h2[2].Params[0] != "mp=1.1" || diversions(h2) != 2 {
		t.Fatalf("second diversion: %s", second)
	}
	if !strings.Contains(h2[1].URI, "?Reason=SIP%3Bcause%3D486") {
		t.Fatalf("served entry lacks Reason: %s", second)
	}
	if clean("a\r\nb") != "ab" {
		t.Fatal("clean")
	}
}

func TestClassify(t *testing.T) {
	for in, want := range map[string]numberClass{
		"+4930": classIntl, "+1512": classIntlHome, "01144": classIntl, "0111512": classIntlHome, "5125550100": classLocal,
		"+abc": classLocal, "*21": classLocal, "+44;phone-context=x": classIntl,
	} {
		if got := classify(cfg, in); got != want {
			t.Errorf("classify(%q) = %d, want %d", in, got, want)
		}
	}
	if uriUser("sip:%2B4930@x") != "+4930" || uriUser("tel:+44;x=y") != "+44" || uriUser("<sip:a;b@h>") != "a" {
		t.Error("uriUser")
	}
}
