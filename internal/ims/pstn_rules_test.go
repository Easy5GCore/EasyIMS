package ims

import (
	"strings"
	"testing"
	"time"
)

func rulesSite() Site {
	s := pstnSite()
	s.PSTN.Carriers[0].Rates = []Rate{{Prefix: "", PerMinute: 0.02}, {Prefix: "44", PerMinute: 0.05, Connection: 0.01}}
	s.PSTN.Carriers[1].Rates = []Rate{{Prefix: "1", PerMinute: 0.01}, {Prefix: "44", PerMinute: 0.03}}
	s.PSTN.Carriers = append(s.PSTN.Carriers, Carrier{ID: "pbx1", Name: "Office PBX", Enabled: true, Role: rolePBX, Auth: "ip",
		BindIP: "192.0.2.10", BindPort: 5082, Hosts: []string{"198.51.100.20"}, Extensions: []string{"2xxx", "30xx"}})
	s.PSTN.Extensions = []SubscriberExtension{{Extension: "4001", MSISDN: "15550001234"}}
	s.PSTN.CallerGroups = []CallerGroup{{Name: "Sales", Members: []string{"15550001234"}, Prefixes: []string{"1555999"}}}
	s.PSTN.Rules = []PSTNRule{
		{Name: "No premium", Enabled: true, Prefix: "1900", MinLen: 11, MaxLen: 11, Action: "block"},
		{Name: "UK cheapest", Enabled: true, Prefix: "44", MinLen: 8, MaxLen: 14, Action: "route", Order: "cost", Carriers: []string{"acme", "backup"}},
		{Name: "Sales to 800", Enabled: true, Prefix: "1800", MinLen: 11, MaxLen: 11, Action: "route", CallerGroups: []string{"Sales"},
			StripDigits: 1, Prepend: "1", SetCLI: "15125550199", Carriers: []string{"backup"}},
		{Name: "Office hours", Enabled: true, Pattern: "1512NXXXXXX", Action: "route", Carriers: []string{"acme"},
			Time: TimeWindow{Days: []string{"mon", "tue", "wed", "thu", "fri"}, From: "08:00", To: "17:59", Timezone: "UTC"}},
	}
	s.Normalize()
	return s
}

func TestRulesValidate(t *testing.T) {
	s := rulesSite()
	if err := s.Validate(); err != nil {
		t.Fatalf("valid rules rejected: %v", err)
	}
	bad := func(name string, mut func(*Site), want string) {
		t.Helper()
		s := rulesSite()
		mut(&s)
		s.Normalize()
		err := s.Validate()
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %q", name, err, want)
		}
	}
	bad("catch-all rule", func(s *Site) { s.PSTN.Rules[1].Prefix, s.PSTN.Rules[1].MinLen = "", 1 }, "at least 7 digits")
	bad("emergency pattern", func(s *Site) { s.PSTN.Rules[3].Pattern = "9XX" }, "emergency number 911")
	bad("short code prefix", func(s *Site) { s.PSTN.Rules[1].Prefix, s.PSTN.Rules[1].MinLen, s.PSTN.Rules[1].MaxLen = "99", 3, 3 }, "short code 999")
	bad("prefix and pattern", func(s *Site) { s.PSTN.Rules[3].Prefix = "1" }, "a prefix or a pattern")
	bad("bad pattern", func(s *Site) { s.PSTN.Rules[3].Pattern = "1(5)" }, "may use only")
	bad("unknown carrier", func(s *Site) { s.PSTN.Rules[1].Carriers = []string{"nope"} }, `carrier "nope"`)
	bad("unknown group", func(s *Site) { s.PSTN.Rules[2].CallerGroups = []string{"Nope"} }, `caller group "Nope"`)
	bad("bad time", func(s *Site) { s.PSTN.Rules[3].Time.From = "8am" }, "HH:MM")
	bad("bad zone", func(s *Site) { s.PSTN.Rules[3].Time.Timezone = "Mars/Base" }, "unknown on this host")
	bad("bad failover code", func(s *Site) { s.PSTN.Rules[1].Failover.SIPCodes = []int{200} }, "failover code 200")
	bad("duplicate rate", func(s *Site) { s.PSTN.Carriers[0].Rates = append(s.PSTN.Carriers[0].Rates, Rate{Prefix: "44"}) }, "two rates")
	bad("negative rate", func(s *Site) { s.PSTN.Carriers[0].Rates[0].PerMinute = -1 }, "between 0 and 1000")
	bad("pbx without range", func(s *Site) { s.PSTN.Carriers[2].Extensions = nil }, "needs at least one extension range")
	bad("range on a carrier", func(s *Site) { s.PSTN.Carriers[0].Extensions = []string{"2xxx"} }, "belong to a PBX trunk")
	bad("overlapping ranges", func(s *Site) { s.PSTN.Carriers[2].Extensions = []string{"2xxx", "20xx"} }, "overlap")
	bad("range covers short code", func(s *Site) { s.PSTN.Carriers[2].Extensions = []string{"999"} }, "short code 999")
	bad("range covers emergency", func(s *Site) { s.PSTN.Carriers[2].Extensions = []string{"9xx"} }, "emergency number 911")
	bad("extension inside range", func(s *Site) { s.PSTN.Extensions[0].Extension = "2001" }, "inside the PBX range")
	bad("two extensions", func(s *Site) {
		s.PSTN.Extensions = append(s.PSTN.Extensions, SubscriberExtension{Extension: "4002", MSISDN: "15550001234"})
	}, "more than one extension")
	bad("block cause", func(s *Site) { s.PSTN.Rules[0].BlockCause = 200 }, "Q.850")
}

func at(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

func TestRulesTest(t *testing.T) {
	s := rulesSite()
	p := s.PSTN
	mon := at("2026-12-14T10:00:00Z") // a Monday
	sat := at("2026-12-12T10:00:00Z")

	r := p.TestWith(TestInput{Number: "19005550100", At: mon})
	if r.Result != "blocked" || r.Rule != "No premium" {
		t.Errorf("premium: %+v", r)
	}

	// Least cost: UK via backup (0.03) before acme (0.05 + 0.01).
	r = p.TestWith(TestInput{Number: "+442071234567", At: mon, Minutes: 10})
	if r.Result != "rule" || r.Rule != "UK cheapest" || len(r.Plan) != 2 || r.Plan[0].ID != "backup" || r.Plan[1].ID != "acme" {
		t.Fatalf("UK order: %+v", r)
	}
	if e := *r.Plan[0].Estimate; e < 0.2999 || e > 0.3001 {
		t.Errorf("estimate %v", e)
	}
	if e := *r.Plan[1].Estimate; e < 0.5099 || e > 0.5101 {
		t.Errorf("estimate %v", e)
	}
	if r.Plan[0].Number != "011442071234567" { // backup uses the national format
		t.Errorf("number sent: %s", r.Plan[0].Number)
	}

	// Caller group, strip, prepend, CLI.
	r = p.TestWith(TestInput{Number: "18005550100", Caller: "15550001234", At: mon})
	if r.Rule != "Sales to 800" || r.FinalNumber != "18005550100" || r.CLI != "15125550199" {
		t.Errorf("sales: %+v", r)
	}
	// A caller outside the group, and a prefix-matched group member, fall to
	// the prefix route (not a 1800 rule): NANP route.
	r = p.TestWith(TestInput{Number: "18005550100", Caller: "15550009999", At: mon})
	if r.Result != "route" || r.Route != "NANP" {
		t.Errorf("other caller: %+v", r)
	}
	r = p.TestWith(TestInput{Number: "18005550100", Caller: "15559990001", At: mon})
	if r.Rule != "Sales to 800" {
		t.Errorf("group prefix member: %+v", r)
	}

	// Time window: weekdays 08:00–17:59 UTC.
	r = p.TestWith(TestInput{Number: "15125550100", At: mon})
	if r.Rule != "Office hours" {
		t.Errorf("office hours: %+v", r)
	}
	r = p.TestWith(TestInput{Number: "15125550100", At: sat})
	if r.Result != "route" || r.Route != "NANP" {
		t.Errorf("weekend should fall to the prefix route: %+v", r)
	}
	r = p.TestWith(TestInput{Number: "15125550100", At: at("2026-12-14T18:00:00Z")})
	if r.Route != "NANP" {
		t.Errorf("after hours: %+v", r)
	}

	// PBX: an extension goes to the PBX, with the subscriber's extension as caller ID.
	r = p.TestWith(TestInput{Number: "2045", Caller: "15550001234", At: mon})
	if r.Result != "pbx" || r.Plan[0].ID != "pbx1" || r.Plan[0].Number != "2045" || r.CLI != "4001" {
		t.Errorf("pbx: %+v", r)
	}
	r = p.TestWith(TestInput{Number: "2045", Caller: "15550009999", At: mon})
	if r.CLI != "15550009999" {
		t.Errorf("pbx cli without extension: %+v", r)
	}
	// An extension outside the ranges is refused like any unallocated number.
	r = p.TestWith(TestInput{Number: "4045", At: mon})
	if r.Result != "unrouted" {
		t.Errorf("outside range: %+v", r)
	}
}

func TestTimeWindowOverMidnight(t *testing.T) {
	w := TimeWindow{From: "22:00", To: "06:00", Timezone: "UTC"}
	for in, want := range map[string]bool{"2026-12-14T23:00:00Z": true, "2026-12-14T03:00:00Z": true, "2026-12-14T12:00:00Z": false} {
		if got := w.Contains(at(in)); got != want {
			t.Errorf("%s: %v", in, got)
		}
	}
	if got := (TimeWindow{Days: []string{"mon", "tue", "wed", "fri"}, From: "08:00", To: "17:00", Timezone: "UTC"}).gotoIfTime(); got != "08:00-17:00,mon-wed&fri,*,*,UTC" {
		t.Errorf("gotoIfTime: %s", got)
	}
}

// A prefix route and the rule it converts to behave the same, so the
// GUI's "convert routes to rules" loses nothing.
func TestRouteAsRuleEquivalent(t *testing.T) {
	s := pstnSite()
	s.PSTN.Rules = []PSTNRule{routeAsRule(s.PSTN.Routes[0])}
	s.PSTN.Routes = nil
	s.Normalize()
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	old := pstnSite().PSTN
	for _, n := range []string{"5125550100", "+442071234567", "999", "911", "15125550100"} {
		a, b := old.Test(n), s.PSTN.Test(n)
		if strings.Join(a.Carriers, ",") != strings.Join(b.Carriers, ",") || (a.Result == "route") != (b.Result == "rule") {
			t.Errorf("%s: route %+v, rule %+v", n, a, b)
		}
	}
}

func TestRulesDialplan(t *testing.T) {
	s := rulesSite()
	files, err := Render(s)
	if err != nil {
		t.Fatal(err)
	}
	var dp string
	for _, f := range files {
		if f.Path == "/etc/asterisk/extensions.conf" {
			dp = f.Content
		}
	}
	for _, want := range []string{
		"EXT_4001=15550001234", "PEXT_15550001234=4001", "FOC_2=408|500|502|503|504",
		`GotoIf($[${REGEX("^2[0-9][0-9][0-9]$" ${NUM})}]?pbx-pbx1,1)`,
		"exten => rul1,1,NoOp(Rule No premium)", " same => n,Hangup(21)",
		`GotoIfTime(08:00-17:59,mon-fri,*,*,UTC?tok4:chkend)`,
		`GotoIf($[!${REGEX("^(15550001234|1555999[0-9]*)$" ${MSISDN})}]?chk4)`,
		`GotoIf($[!${REGEX("^1512[2-9][0-9][0-9][0-9][0-9][0-9][0-9]$" ${NUM})}]?chkend)`,
		"Set(NUM=${NUM:1})", "Set(NUM=1${NUM})", "Set(CLI=15125550199)",
		"[easyims-failover]", "Gosub(easyims-failover,s,1(2))",
		// The carrier's answer is the channel's tech cause: "SIP 503 Service Unavailable".
		`REGEX("^SIP (${FOC_${ARG1}})( .*)?$" ${SC})`,
		"[easyims-out-pbx1]", "Set(CDR(carrier)=pbx:pbx1)", "Set(CDR(carrier)=acme)", "Dial(PJSIP/${DN}@carrier-pbx1,180)", "[from-carrier-pbx1]", "Set(T=${EXT_${EXTEN}})",
		// The prefix routes still follow the rules.
		`REGEX("^1[0-9]{10,10}$" ${NUM})`,
	} {
		if !strings.Contains(dp, want) {
			t.Errorf("extensions.conf lacks %q", want)
		}
	}
	// Cost order: backup (rate 0.03 for 44) comes before acme for 44…; the
	// default bucket keeps the rate order by the carriers' default rates.
	i := strings.Index(dp, `carriers by cost for rate prefix "44"`)
	if i < 0 {
		t.Fatal("no 44 bucket")
	}
	blk := dp[i:]
	blk = blk[:strings.Index(blk, "(done)")]
	if strings.Index(blk, "easyims-out-backup") > strings.Index(blk, "easyims-out-acme") {
		t.Error("the cheaper carrier is not tried first")
	}
	// A PBX never reaches a carrier.
	in := dp[strings.Index(dp, "[from-carrier-pbx1]"):]
	if strings.Contains(in[:strings.Index(in, "(loop)")], "easyims-out-") {
		t.Error("a PBX context can reach a carrier")
	}
}
