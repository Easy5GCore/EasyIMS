package api

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
)

type fakeRebootAgent struct {
	calls int
	res   agentapi.RebootResponse
	err   error
}

func (f *fakeRebootAgent) Reboot(context.Context) (*agentapi.RebootResponse, error) {
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	r := f.res
	return &r, nil
}

func statusOf(err error) int {
	var se huma.StatusError
	if errors.As(err, &se) {
		return se.GetStatus()
	}
	return 0
}

func TestRebootRequiresAcknowledge(t *testing.T) {
	ag := &fakeRebootAgent{}
	var entries []audit.Entry
	_, err := runReboot(context.Background(), ag, func(e audit.Entry) { entries = append(entries, e) }, false, "", time.Now())
	if statusOf(err) != http.StatusUnprocessableEntity {
		t.Fatalf("want 422, got %v", err)
	}
	if ag.calls != 0 || len(entries) != 0 {
		t.Fatalf("nothing may happen without acknowledge: calls=%d audit=%d", ag.calls, len(entries))
	}
}

func TestRebootSchedulesAndAudits(t *testing.T) {
	ag := &fakeRebootAgent{res: agentapi.RebootResponse{Scheduled: true, InSeconds: 5, RebootRequired: true}}
	var entries []audit.Entry
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	out, err := runReboot(context.Background(), ag, func(e audit.Entry) { entries = append(entries, e) }, true, "new kernel", now)
	if err != nil {
		t.Fatal(err)
	}
	if ag.calls != 1 {
		t.Fatalf("agent called %d times", ag.calls)
	}
	if out.RebootInSeconds != 5 || !out.ScheduledAt.Equal(now) {
		t.Fatalf("result %+v", out)
	}
	if len(entries) != 1 {
		t.Fatalf("audit entries: %d", len(entries))
	}
	e := entries[0]
	if e.Action != "os.reboot" || e.Result != audit.ResultSuccess || e.Details["reason"] != "new kernel" || e.Details["reboot_required"] != true {
		t.Fatalf("entry %+v", e)
	}
}

func TestRebootAgentFailureIsAudited(t *testing.T) {
	ag := &fakeRebootAgent{err: errors.New("no bus")}
	var entries []audit.Entry
	_, err := runReboot(context.Background(), ag, func(e audit.Entry) { entries = append(entries, e) }, true, "", time.Now())
	if err == nil || len(entries) != 1 || entries[0].Result != audit.ResultFailure {
		t.Fatalf("err=%v entries=%+v", err, entries)
	}
}

func TestRebootNeedsSystemPower(t *testing.T) {
	ctx := context.WithValue(context.Background(), principalKey, &auth.Principal{Username: "op", Permissions: map[auth.Permission]bool{auth.PermServicesControl: true, auth.PermSystemWrite: true}})
	if _, err := require(ctx, auth.PermSystemPower); statusOf(err) != http.StatusForbidden {
		t.Fatalf("want 403, got %v", err)
	}
	ctx = context.WithValue(context.Background(), principalKey, &auth.Principal{Username: "adm", Permissions: map[auth.Permission]bool{auth.PermSystemPower: true}})
	if _, err := require(ctx, auth.PermSystemPower); err != nil {
		t.Fatal(err)
	}
}

func TestSystemPowerAdminOnly(t *testing.T) {
	for _, r := range auth.BuiltinRoles {
		has := false
		for _, p := range r.Permissions {
			if p == auth.PermSystemPower {
				has = true
			}
		}
		if has != (r.Name == "admin") {
			t.Errorf("role %s: system.power=%v", r.Name, has)
		}
	}
}
