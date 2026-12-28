package logs

import (
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/configengine"
)

func TestCatalog(t *testing.T) {
	// The MMTel components (tas, mmtel, conference, voicemail) and the charging gateway appear under their own names.
	c := NewCatalog(configengine.DefaultComponents())
	var ids []string
	for _, f := range c.Functions {
		ids = append(ids, f.ID)
	}
	want := []string{"pcscf", "icscf", "scscf", "hss", "media", "database", "cache", "dns", "time", "monitoring", "pstn", "smsc", "tas", "mmtel", "chfgw", "mms", "mm1", "conference", "voicemail", "grafana", "network", "routing", "firewall", "easyims", "system"}
	if !slices.Equal(ids, want) {
		t.Fatalf("functions %v, want %v", ids, want)
	}
	hss, _ := c.Function("hss")
	if hss.Title != "HSS" || !slices.Equal(hss.Units, []string{"pyhss-hss.service", "pyhss-diameter.service", "pyhss-api.service"}) {
		t.Errorf("hss %+v", hss)
	}
	for unit, fn := range map[string]string{
		"kamailio-pcscf.service": "pcscf", "rtpengine-daemon.service": "media", "named.service": "dns",
		"chrony.service": "time", "systemd-resolved.service": "network", "easyims-net-guard.service": "easyims",
		"kamailio-tas.service": "tas", "easyims-mmtel.service": "mmtel", "easyims-chfgw.service": "chfgw", "frr.service": "routing", "asterisk-conference.service": "conference", "asterisk-voicemail.service": "voicemail", "vectorcore-mmsc.service": "mms", "easyims-mm1.service": "mm1", "sshd.service": "system",
	} {
		if got := c.FunctionOf(agentapi.LogEntry{Unit: unit}); got != fn {
			t.Errorf("FunctionOf(%s) = %q, want %q", unit, got, fn)
		}
	}
	if got := c.FunctionOf(agentapi.LogEntry{Kernel: true}); got != "firewall" {
		t.Errorf("kernel entry -> %q", got)
	}

	units, fw, _, err := c.Resolve([]string{"hss", "firewall"}, []string{"named.service"}, false)
	if err != nil || !fw || len(units) != 4 || !slices.Contains(units, "named.service") {
		t.Errorf("resolve: %v %v %v", units, fw, err)
	}
	all, fw, everything, _ := c.Resolve(nil, nil, true)
	if !fw || !everything || !slices.Contains(all, "easyims-api.service") || !slices.Contains(all, "mariadb.service") {
		t.Errorf("resolve all: %v %v", all, fw)
	}
	if _, fw, all, _ := c.Resolve(nil, nil, false); fw || all {
		t.Error("the default live view includes firewall drops")
	}
	if _, _, _, err := c.Resolve([]string{"nope"}, nil, false); err == nil {
		t.Error("unknown function accepted")
	}
	if _, _, _, err := c.Resolve(nil, []string{"sshd.service"}, false); err == nil {
		t.Error("foreign unit accepted")
	}
	// The system function is the whole journal: it claims what no other
	// function does and makes the query read everything.
	if got := c.FunctionOf(agentapi.LogEntry{Unit: "sshd.service"}); got != "system" {
		t.Errorf("sshd -> %q, want system", got)
	}
	if got := c.FunctionOf(agentapi.LogEntry{}); got != "system" {
		t.Errorf("non-firewall kernel line -> %q, want system", got)
	}
	if _, fw, all, err := c.Resolve([]string{"system"}, nil, false); err != nil || !fw || !all {
		t.Errorf("resolve system: fw=%v all=%v err=%v", fw, all, err)
	}
	if fn, ok := c.Function("system"); !ok || !fn.All || len(fn.Units) != 0 {
		t.Errorf("system function: %+v %v", fn, ok)
	}
}

func TestFilterRoundTrip(t *testing.T) {
	f := Filter{Functions: []string{"pcscf", "hss"}, MaxPriority: 4, Since: time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC),
		Text: "REGISTER", CallID: "abc@1.2.3.4", Subscriber: "001010000000001", IP: "10.45.0.2"}
	g, err := ParseFilter(f.Values())
	if err != nil {
		t.Fatal(err)
	}
	if g.Values().Encode() != f.Values().Encode() {
		t.Errorf("round trip: %s != %s", g.Values().Encode(), f.Values().Encode())
	}
	if _, err := ParseFilter(url.Values{"q": {"(unclosed"}, "re": {"1"}}); err == nil {
		t.Error("bad regex accepted")
	}
	if _, err := ParseFilter(url.Values{"prio": {"9"}}); err == nil {
		t.Error("bad prio accepted")
	}
	if _, err := ParseFilter(url.Values{"ip": {"not-an-ip"}}); err == nil {
		t.Error("bad ip accepted")
	}
	if _, err := ParseFilter(url.Values{"since": {"2026-12-10T10:00:00Z"}, "until": {"2026-12-10T09:00:00Z"}}); err == nil {
		t.Error("until before since accepted")
	}
}

func TestQuickFilterPatterns(t *testing.T) {
	match := func(f Filter, line string) bool {
		pats, err := f.Patterns()
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range pats {
			if !regexp.MustCompile(p).MatchString(line) {
				return false
			}
		}
		return true
	}
	cases := []struct {
		f    Filter
		line string
		want bool
	}{
		{Filter{Text: "register"}, "REGISTER sip:ims", true},
		{Filter{Text: "a.b"}, "axb", false},
		{Filter{Text: "a.b", Regex: true}, "axb", true},
		{Filter{CallID: "1-2345@10.0.0.1"}, "Call-ID: 1-2345@10.0.0.1 ok", true},
		{Filter{CallID: "1-2345@10.0.0.1"}, "Call-ID: 1-2345@10.0.0.10", true}, // literal substring
		{Filter{Subscriber: "001010000000001"}, "sip:001010000000001@ims.mnc001.mcc001.3gppnetwork.org", true},
		{Filter{Subscriber: "001010000000001"}, "imsi 9001010000000001", false},
		{Filter{Subscriber: "+15551234"}, "tel:+15551234;phone-context=x", true},
		{Filter{Subscriber: "tel:+15551234"}, "P-Asserted-Identity: <sip:15551234@ims>", true},
		{Filter{Subscriber: "sip:Alice@IMS.example"}, "From: <sip:alice@ims.example>", true},
		{Filter{IP: "10.45.0.2"}, "from 10.45.0.2:5060", true},
		{Filter{IP: "10.45.0.2"}, "from 10.45.0.25:5060", false},
		{Filter{IP: "10.45.0.2"}, "from 110.45.0.2", false},
		{Filter{IP: "fe80::1"}, "SRC=fe80:0000:0000:0000:0000:0000:0000:0001 DST=x", true},
		{Filter{IP: "fe80::1"}, "via [fe80::1]:5060", true},
		{Filter{IP: "fe80::1"}, "via [fe80::10]:5060", false},
		{Filter{Text: "invite", IP: "10.45.0.2"}, "INVITE from 10.45.0.3", false},
	}
	for _, c := range cases {
		if got := match(c.f, c.line); got != c.want {
			pats, _ := c.f.Patterns()
			t.Errorf("%+v on %q = %v, want %v (patterns %s)", c.f, c.line, got, c.want, strings.Join(pats, " "))
		}
	}
}
