package ims

import (
	"strings"
	"testing"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

func TestAddCrashes(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	scscf := &NFHealth{Key: "scscf", Metrics: []Metric{}, Problems: []string{}}
	pcscf := &NFHealth{Key: "pcscf", Metrics: []Metric{}, Problems: []string{}}
	hss := &NFHealth{Key: "hss", Metrics: []Metric{}, Problems: []string{}}
	unitsOf := map[string][]string{
		"scscf": {"kamailio-scscf.service"}, "pcscf": {"kamailio-pcscf.service"},
		"hss": {"pyhss-hss.service", "pyhss-diameter.service"},
	}
	crashes := []agentapi.Crash{
		{Unit: "kamailio-scscf.service", At: now.Add(-3 * 24 * time.Hour), Signal: "SIGSEGV"},
		{Unit: "kamailio-scscf.service", At: now.Add(-2 * time.Hour), Signal: "SIGABRT"},
		{Unit: "kamailio-pcscf.service", At: now.Add(-5 * 24 * time.Hour), Signal: "SIGSEGV"},
	}
	addCrashes([]*NFHealth{scscf, pcscf, hss}, unitsOf, crashes, nil, now)
	if len(scscf.Metrics) != 1 || scscf.Metrics[0].Value != "2" || scscf.Metrics[0].Tone != "warn" {
		t.Fatalf("S-CSCF metrics: %+v", scscf.Metrics)
	}
	if len(scscf.Problems) != 1 || !strings.Contains(scscf.Problems[0], "crashed once in the last 24 hours") || !strings.Contains(scscf.Problems[0], "SIGABRT") {
		t.Fatalf("S-CSCF problems: %v", scscf.Problems)
	}
	// An older crash counts, but doesn't make the status a warning.
	if len(pcscf.Metrics) != 1 || pcscf.Metrics[0].Value != "1" || len(pcscf.Problems) != 0 {
		t.Fatalf("P-CSCF: %+v %v", pcscf.Metrics, pcscf.Problems)
	}
	if len(hss.Metrics) != 0 || len(hss.Problems) != 0 {
		t.Fatalf("HSS: %+v %v", hss.Metrics, hss.Problems)
	}
}
