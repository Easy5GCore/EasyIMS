package engine

import (
	"strings"
	"testing"

	"github.com/paulmataruso/easyims/internal/mmtel/simservs"
)

var vmCfg = func() Config {
	c := cfg
	c.Voicemail = Voicemail{Enabled: true, Host: "vm." + dom, Pilot: "1234", OwnNumber: true}
	return c
}()

func withBox(s Subscriber, busy, noAns, unreach bool) Subscriber {
	s.Mailbox = Mailbox{Box: s.MSISDN, Enabled: true, Busy: busy, NoAnswer: noAns, Unreach: unreach}
	return s
}

func decideVM(t *testing.T, s Subscriber, r Request) Decision {
	t.Helper()
	d, err := Decide(vmCfg, r, lookupOf(s))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

const vmBob = "sip:15125550100@vm." + dom

func TestVoicemailFillsEventTargets(t *testing.T) {
	s := withBox(subWith(t, func(*simservs.Form) {}), true, true, true)
	d := decideVM(t, s, term(bob))
	if d.Action != "continue" || d.Service != "VM" || d.Busy != vmBob || d.NoAnswer != vmBob || d.Unreach != vmBob {
		t.Fatalf("%+v", d)
	}
	if d.Timer != 20 || !strings.Contains(d.BusyHI, "cause=486") || !strings.Contains(d.NoAnswerHI, "cause=408") ||
		!strings.Contains(d.UnreachHI, "cause=503") || d.EventNotify != 0 {
		t.Fatalf("%+v", d)
	}
	// Off on the site, or the mailbox off: nothing.
	if d := decide(t, s, term(bob)); d.Busy != "" || d.Service != "" {
		t.Fatalf("site off: %+v", d)
	}
	off := s
	off.Mailbox.Enabled = false
	if d := decideVM(t, off, term(bob)); d.Busy != "" || d.Service != "" {
		t.Fatalf("mailbox off: %+v", d)
	}
}

func TestForwardToVoicemailNumber(t *testing.T) {
	for _, target := range []string{"1234", "tel:1234", "sip:1234@" + dom + ";user=phone", "sip:15125550999@vm." + dom} {
		s := withBox(subWith(t, func(f *simservs.Form) { f.CFB = simservs.Forward{Active: true, Target: target} }), false, false, false)
		if d := decideVM(t, s, term(bob)); d.Busy != vmBob {
			t.Errorf("%s: busy target %q", target, d.Busy)
		}
		// Without a mailbox the rule is not used.
		s.Mailbox.Enabled = false
		if d := decideVM(t, s, term(bob)); d.Busy != "" {
			t.Errorf("%s without a mailbox: %q", target, d.Busy)
		}
	}
}

func TestVoicemailLeavesNoAnswerToThePhone(t *testing.T) {
	s := withBox(subWith(t, func(*simservs.Form) {}), true, false, true)
	d := decideVM(t, s, term(bob))
	if d.Busy != vmBob || d.NoAnswer != "" || d.Timer != 0 || d.Unreach != vmBob {
		t.Fatalf("%+v", d)
	}
}

func TestExplicitForwardWinsOverVoicemail(t *testing.T) {
	s := withBox(subWith(t, func(f *simservs.Form) {
		f.CFB = simservs.Forward{Active: true, Target: "+15125550111"}
		f.NoReplyTimer = 30
	}), true, true, true)
	d := decideVM(t, s, term(bob))
	if d.Busy != "sip:+15125550111@"+dom+";user=phone" || d.NoAnswer != vmBob || d.Unreach != vmBob || d.Service != "CDIV" || d.Timer != 30 {
		t.Fatalf("%+v", d)
	}
	// Forward all calls wins over everything.
	s = withBox(subWith(t, func(f *simservs.Form) { f.CFU = simservs.Forward{Active: true, Target: "+15125550111"} }), true, true, true)
	if d := decideVM(t, s, term(bob)); d.Action != "divert" || d.Service != "CFU" {
		t.Fatalf("%+v", d)
	}
}

func TestVoicemailWhenUnregistered(t *testing.T) {
	s := withBox(subWith(t, func(*simservs.Form) {}), true, true, true)
	r := term(bob)
	r.RegState = "unreg"
	d := decideVM(t, s, r)
	if d.Action != "divert" || d.Service != "VM" || d.Target != vmBob || !strings.Contains(d.History, "cause=503") {
		t.Fatalf("%+v", d)
	}
	// Not-reachable off: the call goes on (and fails as before).
	s.Mailbox.Unreach = false
	if d := decideVM(t, s, r); d.Action != "continue" {
		t.Fatalf("%+v", d)
	}
	// An explicit not-logged-in forward wins.
	s = withBox(subWith(t, func(f *simservs.Form) { f.CFNL = simservs.Forward{Active: true, Target: "+15125550111"} }), true, true, true)
	if d := decideVM(t, s, r); d.Action != "divert" || d.Service != "CFNL" {
		t.Fatalf("%+v", d)
	}
}

func TestDNDGoesToVoicemail(t *testing.T) {
	s := withBox(subWith(t, func(*simservs.Form) {}), true, true, true)
	s.DND = true
	d := decideVM(t, s, term(bob))
	if d.Action != "divert" || d.Service != "DND" || d.Target != vmBob || !strings.Contains(d.History, "cause=486") {
		t.Fatalf("%+v", d)
	}
	s.Mailbox.Busy = false
	if d := decideVM(t, s, term(bob)); d.Action != "reject" || d.Code != 486 {
		t.Fatalf("%+v", d)
	}
}

func TestVoicemailStopsAtTheDiversionLimit(t *testing.T) {
	s := withBox(subWith(t, func(*simservs.Form) {}), true, true, true)
	r := term(bob)
	var hi []string
	for i := 1; i <= 5; i++ {
		hi = append(hi, "<sip:x"+string(rune('0'+i))+"@"+dom+";cause=302>;index=1."+strings.Repeat("1.", i-1)+"1")
	}
	r.History = strings.Join(hi, ",")
	if d := decideVM(t, s, r); d.Busy != "" || d.Action != "continue" {
		t.Fatalf("%+v", d)
	}
}

func vmOrig(served, ruri string) Request {
	return Request{Case: "orig", RegState: "reg", Served: served, RURI: ruri, From: served, PAI: served, CallID: "x"}
}

func TestPilotReachesOwnMailbox(t *testing.T) {
	s := withBox(subWith(t, func(*simservs.Form) {}), true, true, true)
	for _, ruri := range []string{"sip:1234@" + dom + ";user=phone", "tel:1234;phone-context=" + dom, "sip:1234%23@" + dom} {
		d := decideVM(t, s, vmOrig(bob, ruri))
		if d.Action != "voicemail" || d.VMMode != VMMain || d.VMBox != "15125550100" || d.Service != "VM" {
			t.Fatalf("%s: %+v", ruri, d)
		}
	}
	// Own number.
	if d := decideVM(t, s, vmOrig(bob, "sip:+15125550100@"+dom)); d.Action != "voicemail" || d.VMMode != VMMain {
		t.Fatalf("%+v", d)
	}
	// Own number access off: a normal call.
	c := vmCfg
	c.Voicemail.OwnNumber = false
	if d, _ := Decide(c, vmOrig(bob, "sip:+15125550100@"+dom), lookupOf(s)); d.Action == "voicemail" {
		t.Fatalf("%+v", d)
	}
	// Another number: a normal call.
	if d := decideVM(t, s, vmOrig(bob, "sip:+15125550111@"+dom)); d.Action != "continue" {
		t.Fatalf("%+v", d)
	}
}

func TestPilotWithoutMailboxAsksForLogin(t *testing.T) {
	s := subWith(t, func(*simservs.Form) {})
	d := decideVM(t, s, vmOrig(bob, "sip:1234@"+dom))
	if d.Action != "voicemail" || d.VMMode != VMLogin || d.VMBox != "" {
		t.Fatalf("%+v", d)
	}
	// Unknown caller too.
	d = decideVM(t, s, vmOrig("sip:+19995550000@"+dom, "sip:1234@"+dom))
	if d.Action != "voicemail" || d.VMMode != VMLogin {
		t.Fatalf("%+v", d)
	}
	// Calling your own number without a mailbox is a normal call.
	if d := decideVM(t, s, vmOrig(bob, "sip:+15125550100@"+dom)); d.Action == "voicemail" {
		t.Fatalf("%+v", d)
	}
}

func TestDivertedLegToPilotIsNotRetrieval(t *testing.T) {
	s := withBox(subWith(t, func(*simservs.Form) {}), true, true, true)
	r := vmOrig(bob, "sip:1234@"+dom)
	r.History = "<sip:x@" + dom + ">;index=1,<sip:1234@" + dom + ";cause=302>;index=1.1"
	if d := decideVM(t, s, r); d.Action == "voicemail" {
		t.Fatalf("%+v", d)
	}
}

func TestIsVoicemailURI(t *testing.T) {
	for u, want := range map[string]bool{
		vmBob: true, "sip:15125550100@VM." + dom + ";user=phone": true, "<" + vmBob + ">": true,
		"sip:15125550100@" + dom: false, "tel:1234": false, "sip:vm." + dom: false,
	} {
		if got := IsVoicemailURI(vmCfg, u); got != want {
			t.Errorf("%s: got %v", u, got)
		}
	}
	if IsVoicemailURI(cfg, vmBob) {
		t.Error("voicemail off")
	}
}
