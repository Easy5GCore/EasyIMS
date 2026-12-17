package packetcore

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const mmeText = `# HELP enb Global number of eNodeBs
# TYPE enb gauge
enb 1

# TYPE enb_ue gauge
enb_ue 0
# TYPE mme_session gauge
mme_session 3
`

const amfText = `# TYPE gnb gauge
gnb 2
ran_ue 1
amf_session 5
fivegs_amffunction_rm_registeredsubnbr{plmnid="00101",snssai="1-19cde1"} 3
fivegs_amffunction_rm_registeredsubnbr{plmnid="00101",snssai="2-000001"} 1
fivegs_amffunction_rm_reginitreq 2
`

func TestParseMetrics(t *testing.T) {
	m := parseMetrics(strings.NewReader(amfText + "x_neg{a=\"b\"} -8\nx_neg{a=\"c\"} 5\nbad line\n"))
	if v := m.get("gnb"); v == nil || *v != 2 {
		t.Fatalf("gnb = %v", v)
	}
	if v := m.get("fivegs_amffunction_rm_registeredsubnbr"); v == nil || *v != 4 {
		t.Fatalf("registered = %v, want the sum of both slices", v)
	}
	if v := m.get("x_neg"); v == nil || *v != 5 {
		t.Fatalf("a negative series must count as zero, got %v", v)
	}
	if m.get("missing") != nil {
		t.Fatal("an absent metric must be unknown, not zero")
	}
}

func TestValidateMetrics(t *testing.T) {
	ok := []MetricsTarget{{NF: "mme", Address: "10.100.0.30:9090"}, {NF: "amf", Address: "amf.core.example:9090"}, {NF: "smf", Address: "[2001:db8::4]:9090"}}
	if err := validateMetrics(ok); err != nil {
		t.Fatal(err)
	}
	bad := map[string][]MetricsTarget{
		"unknown nf":    {{NF: "hss", Address: "10.0.0.1:9090"}},
		"duplicate":     {{NF: "mme", Address: "10.0.0.1:9090"}, {NF: "mme", Address: "10.0.0.2:9090"}},
		"no port":       {{NF: "mme", Address: "10.0.0.1"}},
		"port range":    {{NF: "mme", Address: "10.0.0.1:70000"}},
		"unspecified":   {{NF: "mme", Address: "0.0.0.0:9090"}},
		"link local":    {{NF: "mme", Address: "169.254.169.254:80"}},
		"url":           {{NF: "mme", Address: "http://10.0.0.1:9090"}},
		"spaces":        {{NF: "mme", Address: " 10.0.0.1:9090"}},
		"bad host name": {{NF: "mme", Address: "bad_host!:9090"}},
		"empty":         {{NF: "mme", Address: ""}},
	}
	for name, ts := range bad {
		if validateMetrics(ts) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func serve(t *testing.T, body string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/metrics" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)
	return strings.TrimPrefix(srv.URL, "http://")
}

func TestStatusScrapesAndSignals(t *testing.T) {
	mme, amf := serve(t, mmeText), serve(t, amfText)
	s := &Service{}
	ts := []MetricsTarget{{NF: "mme", Address: mme}, {NF: "amf", Address: amf}, {NF: "smf", Address: "127.0.0.1:1"}}
	st := s.status(context.Background(), ts, 0)
	if st.Radios4G == nil || *st.Radios4G != 1 || *st.UEs4G != 0 || *st.Sessions4G != 3 {
		t.Fatalf("4G figures wrong: %+v", st)
	}
	if st.Radios5G == nil || *st.Radios5G != 2 || *st.Registered5 != 4 {
		t.Fatalf("5G figures wrong: %+v", st)
	}
	if st.PDN != nil {
		t.Fatal("an unreachable SMF must leave its figures unknown")
	}
	var down bool
	for _, g := range st.Signals {
		if g.Level == "warn" && strings.Contains(g.Text, "SMF") {
			down = true
		}
	}
	if !down {
		t.Fatalf("no warning for the unreachable SMF: %+v", st.Signals)
	}
}

func TestQuietRadioSignal(t *testing.T) {
	one, zero := 1, 0
	tr := tracker{}
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	obs := func(at time.Time) *CoreStatus {
		o := &CoreStatus{Radios4G: &one, UEs4G: &zero, Sessions4G: &zero, Targets: []TargetStatus{{NF: "mme", Reachable: true}}}
		tr.observe(o, nil, at)
		o.Signals = signals(o, []MetricsTarget{{NF: "mme"}})
		return o
	}
	if o := obs(t0); o.Signals[0].Level != "ok" {
		t.Fatalf("first sight must be ok: %+v", o.Signals)
	}
	if o := obs(t0.Add(14 * time.Minute)); o.Signals[0].Level != "ok" {
		t.Fatalf("14 quiet minutes must be ok: %+v", o.Signals)
	}
	o := obs(t0.Add(16 * time.Minute))
	if o.Signals[0].Level != "warn" || !strings.Contains(o.Signals[0].Text, "on air") {
		t.Fatalf("16 quiet minutes must warn about the cell: %+v", o.Signals)
	}
	// A phone connecting resets the clock.
	two := 2
	o2 := &CoreStatus{Radios4G: &one, UEs4G: &two, Sessions4G: &zero}
	tr.observe(o2, nil, t0.Add(17*time.Minute))
	if *o2.Quiet4GMin != 0 {
		t.Fatalf("quiet = %d after a phone connected", *o2.Quiet4GMin)
	}
	// The radio dropping forgets the stretch.
	gone := &CoreStatus{Radios4G: &zero}
	tr.observe(gone, nil, t0.Add(18*time.Minute))
	if gone.Quiet4GMin != nil {
		t.Fatal("no quiet figure without a radio")
	}
	if s := signals(gone, []MetricsTarget{{NF: "mme"}}); s[0].Level != "warn" {
		t.Fatalf("no radio must warn: %+v", s)
	}
}

func TestRoutingNotesAndSnippet(t *testing.T) {
	r := UERouting{ASN: 64512, BGP: true,
		Pools:     []PoolRoute{{Pool: "10.46.0.0/16", Source: "learned-with-fallback", Static: "192.0.2.1", Live: "bgp", Via: "192.0.2.1"}},
		Neighbors: []BGPPeer{{Address: "192.0.2.1", RemoteASN: 64513, State: "Established", Received: 2, Accepted: 1}}}
	got := strings.Join(routingNotes(r), "\n")
	for _, want := range []string{"10.46.0.0/16", "static fallback", "learned over BGP", "192.0.2.1 (AS 64513, local AS 64512) is established, 2 routes received, 1 accepted"} {
		if !strings.Contains(got, want) {
			t.Errorf("notes lack %q:\n%s", want, got)
		}
	}
	snip := bgpSnippet(Inputs{Routing: r}, []string{"10.46.0.0/16"})
	for _, want := range []string{"router bgp 64513", "remote-as 64512", "network 10.46.0.0/16"} {
		if !strings.Contains(snip, want) {
			t.Errorf("snippet lacks %q:\n%s", want, snip)
		}
	}
}

func TestBGPSnippetLocalAddress(t *testing.T) {
	r := UERouting{ASN: 64512, Neighbors: []BGPPeer{{Address: "192.0.2.1", RemoteASN: 64513}}}
	got := bgpSnippet(Inputs{Routing: r, HostAddrs: []string{"198.51.100.5/24", "192.0.2.9/24"}}, []string{"10.200.0.0/16"})
	if !strings.Contains(got, "neighbor 192.0.2.9 remote-as 64512") || strings.Contains(got, "<EasyIMS address") {
		t.Errorf("want the host address in the neighbor's subnet:\n%s", got)
	}
	got = bgpSnippet(Inputs{Routing: r, HostAddrs: []string{"198.51.100.5/24"}}, []string{"10.200.0.0/16"})
	if !strings.Contains(got, "neighbor <EasyIMS address on the transit> remote-as") {
		t.Errorf("want the placeholder when no address faces the neighbor:\n%s", got)
	}
}
