package ims

import (
	"strings"
	"testing"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

func TestMaskIdentities(t *testing.T) {
	got := maskIdentities("registrar: 001010123456789 and +15551234567 failed, cseq 42")
	if strings.Contains(got, "0123456") || strings.Contains(got, "5551234") {
		t.Fatalf("numbers not masked: %q", got)
	}
	if !strings.Contains(got, "…6789") || !strings.Contains(got, "…4567") || !strings.Contains(got, "cseq 42") {
		t.Fatalf("unexpected masking: %q", got)
	}
	long := maskIdentities(strings.Repeat("x", 1000))
	if len([]rune(long)) > logLineMax+1 {
		t.Fatalf("not truncated: %d", len(long))
	}
}

func TestBuildChecks(t *testing.T) {
	now := time.Now()
	f := &NFHealth{Name: "S-CSCF", Units: []UnitBrief{{Name: "a.service", Active: "active", Sub: "running"}, {Name: "b.service", Active: "failed", Sub: "failed"}},
		Metrics: []Metric{{Label: "Dialogs", Value: "3"}, {Label: "Crashes", Value: "2", Tone: "warn"}}}
	peers := []DiameterPeer{{From: "S-CSCF", Peer: "hss", State: "I_Open", Up: true, Apps: []string{"Cx"}}, {From: "P-CSCF", Peer: "x"}}
	cs := buildChecks(f, peers, now)
	if len(cs) != 4 {
		t.Fatalf("checks = %+v", cs)
	}
	if cs[0].Result != "ok" || cs[1].Result != "err" || cs[2].Detail != "I_Open, Cx" || cs[3].Result != "warn" {
		t.Fatalf("checks = %+v", cs)
	}
}

func TestHealthGroup(t *testing.T) {
	if HealthGroup("pcscf") != GroupSignalling || HealthGroup("api") != GroupPlatform || HealthGroup("unknown") != GroupPlatform {
		t.Fatal("groups")
	}
	_ = agentapi.Listener{}
}
