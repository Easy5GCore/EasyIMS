package ims

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

type fakeAsterisk map[string]string

func (f fakeAsterisk) Asterisk(_ context.Context, command, _ string) (string, error) {
	if out, ok := f[command]; ok {
		return out, nil
	}
	return "", errors.New("unknown command")
}

func TestParseRTT(t *testing.T) {
	for in, want := range map[string]float64{"24.123": 24.123, " 0.512 ": 0.512, "0": 0} {
		got := parseRTT(in)
		if got == nil || *got != want {
			t.Errorf("parseRTT(%q) = %v, want %v", in, got, want)
		}
	}
	for _, in := range []string{"nan", "-nan", "NaN", "", "inf", "-1", "n/a"} {
		if got := parseRTT(in); got != nil {
			t.Errorf("parseRTT(%q) = %v, want no value", in, *got)
		}
	}
}

func TestPSTNStateRTT(t *testing.T) {
	ag := fakeAsterisk{
		"version": "Asterisk 22.1.0 built by root",
		"contacts": strings.Join([]string{
			"  Contact:  <Aor/ContactUri..............................> <Hash....> <Status> <RTT(ms)..>",
			"==========================================================================================",
			"",
			"  Contact:  carrier-noqual/sip:203.0.113.50:5060            0123456789 NonQual         -nan",
			"  Contact:  carrier-qual/sip:203.0.113.51:5060              abcdef0123 Avail         24.123",
			"",
			"Objects found: 2",
		}, "\n"),
	}
	p := PSTN{Enabled: true, Carriers: []Carrier{
		{ID: "noqual", Name: "No keepalives", Enabled: true, Auth: "ip"},
		{ID: "qual", Name: "Keepalives", Enabled: true, Auth: "ip", Qualify: 60},
	}}
	st := PSTNState(context.Background(), ag, p)
	if len(st.Carriers) != 2 {
		t.Fatalf("carriers = %d", len(st.Carriers))
	}
	nq, q := st.Carriers[0], st.Carriers[1]
	if nq.Reachable != "NonQual" || nq.RTT != nil {
		t.Errorf("no keepalives: reachable %q rtt %v, want NonQual and no RTT", nq.Reachable, nq.RTT)
	}
	if q.Reachable != "Avail" || q.RTT == nil || *q.RTT != 24.123 {
		t.Errorf("keepalives: reachable %q rtt %v, want Avail 24.123", q.Reachable, q.RTT)
	}
	if q.State != "ok" || q.Detail != "reachable (24.123 ms)" {
		t.Errorf("keepalives: state %q detail %q", q.State, q.Detail)
	}

	b, err := json.Marshal(st.Carriers)
	if err != nil {
		t.Fatal(err)
	}
	var raw []map[string]any
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatal(err)
	}
	if _, ok := raw[0]["rtt_ms"]; ok {
		t.Errorf("rtt_ms present without a measurement: %s", b)
	}
	if v, ok := raw[1]["rtt_ms"].(float64); !ok || v != 24.123 {
		t.Errorf("rtt_ms = %#v, want the number 24.123", raw[1]["rtt_ms"])
	}
}
