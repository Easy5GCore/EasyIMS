package ims

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/audit"
)

// An acknowledged crash still counts, but no longer warns; a later one
// warns again, and the problem says what sent the signal.
func TestAddCrashesAcknowledged(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	unitsOf := map[string][]string{"icscf": {"kamailio-icscf.service"}}
	first := agentapi.Crash{Unit: "kamailio-icscf.service", At: now.Add(-10 * time.Hour), Signal: "SIGSEGV", Cause: agentapi.CrashSignal, SenderPID: 651959, SenderUser: "root"}
	acks := map[string]CrashAck{"kamailio-icscf.service": {Unit: "kamailio-icscf.service", Through: first.At, By: "admin", At: now.Add(-time.Hour)}}

	f := &NFHealth{Key: "icscf", Metrics: []Metric{}, Problems: []string{}}
	addCrashes([]*NFHealth{f}, unitsOf, []agentapi.Crash{first}, acks, now)
	if len(f.Problems) != 0 || f.Metrics[0].Value != "1, acknowledged" || f.Metrics[0].Tone != "" {
		t.Fatalf("acknowledged: %+v %v", f.Metrics, f.Problems)
	}
	if c := f.Crashes; c == nil || c.Total != 1 || c.Acknowledged != 1 || len(c.Units) != 0 || c.Latest != nil || !c.Items[0].Acknowledged || len(c.Acks) != 1 {
		t.Fatalf("state: %+v", f.Crashes)
	}

	second := agentapi.Crash{Unit: "kamailio-icscf.service", At: now.Add(-time.Minute), Signal: "SIGSEGV", Cause: agentapi.CrashSignal, SenderPID: 700001, SenderUser: "root"}
	f = &NFHealth{Key: "icscf", Metrics: []Metric{}, Problems: []string{}}
	addCrashes([]*NFHealth{f}, unitsOf, []agentapi.Crash{first, second}, acks, now)
	if len(f.Problems) != 1 || !strings.Contains(f.Problems[0], "crashed once in the last 24 hours") ||
		!strings.Contains(f.Problems[0], "sent by another process: PID 700001, user root") {
		t.Fatalf("new crash: %v", f.Problems)
	}
	if f.Metrics[0].Value != "2 (1 acknowledged)" || f.Metrics[0].Tone != "warn" {
		t.Fatalf("metric: %+v", f.Metrics)
	}
	if c := f.Crashes; len(c.Units) != 1 || c.Latest == nil || !c.Latest.Equal(second.At) || c.Items[0].At != second.At || c.Items[0].Acknowledged {
		t.Fatalf("state: %+v", f.Crashes)
	}
	if got := crashWhy(agentapi.Crash{Signal: "SIGSEGV", Cause: agentapi.CrashFault}); got != ", SIGSEGV, a fault in the process" {
		t.Fatalf("fault: %q", got)
	}
}

func TestNewCrashAcks(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	admin := audit.Actor{Type: "user", ID: 1, Name: "admin"}
	seen := now.Add(-time.Hour)
	got, err := newCrashAcks(nil, CrashAckInput{Units: []string{"kamailio-icscf.service", "kamailio-icscf.service"}, Through: &seen, Note: "  test kill  "}, admin, now)
	if err != nil || len(got) != 1 || !got[0].Through.Equal(seen) || got[0].Note != "test kill" || got[0].By != "admin" || !got[0].At.Equal(now) {
		t.Fatalf("ack: %+v %v", got, err)
	}
	// No time, or one in the future: now.
	future := now.Add(time.Hour)
	for _, th := range []*time.Time{nil, &future} {
		if got, _ := newCrashAcks(nil, CrashAckInput{Units: []string{"kamailio-scscf.service"}, Through: th}, admin, now); !got[0].Through.Equal(now) {
			t.Fatalf("through %v: %+v", th, got)
		}
	}
	// A later acknowledgement already stored is kept.
	cur := map[string]CrashAck{"kamailio-icscf.service": {Unit: "kamailio-icscf.service", Through: now, By: "other"}}
	if got, _ := newCrashAcks(cur, CrashAckInput{Units: []string{"kamailio-icscf.service"}, Through: &seen}, admin, now); got[0].By != "other" {
		t.Fatalf("kept: %+v", got)
	}
	for name, in := range map[string]CrashAckInput{
		"no units":     {},
		"unknown unit": {Units: []string{"sshd.service"}},
		"long note":    {Units: []string{"kamailio-icscf.service"}, Note: strings.Repeat("x", 501)},
	} {
		if _, err := newCrashAcks(nil, in, admin, now); !errors.Is(err, ErrCrashAckInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := newCrashAcks(nil, CrashAckInput{Units: []string{"kamailio-icscf.service"}}, audit.Actor{}, now); !errors.Is(err, ErrCrashAckInvalid) {
		t.Errorf("anonymous: %v", err)
	}
}
