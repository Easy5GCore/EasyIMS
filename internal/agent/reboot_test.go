package agent

import (
	"context"
	"errors"
	"testing"
)

type call struct {
	name string
	args []string
}

func fakeRunner(active string, runErr error, runOut string, calls *[]call) rebootRunner {
	return func(_ context.Context, name string, args ...string) (string, error) {
		*calls = append(*calls, call{name, args})
		if name == "systemctl" {
			return active, errors.New("exit status 3")
		}
		return runOut, runErr
	}
}

func TestScheduleReboot(t *testing.T) {
	var calls []call
	ok, err := scheduleReboot(context.Background(), fakeRunner("inactive\n", nil, "", &calls))
	if err != nil || !ok {
		t.Fatalf("scheduled=%v err=%v", ok, err)
	}
	if len(calls) != 2 || calls[1].name != "systemd-run" || calls[1].args[0] != "--unit=easyims-reboot" || calls[1].args[2] != "--on-active=5s" {
		t.Fatalf("calls %+v", calls)
	}
}

func TestScheduleRebootAlreadyPending(t *testing.T) {
	var calls []call
	ok, err := scheduleReboot(context.Background(), fakeRunner("active\n", nil, "", &calls))
	if err != nil || ok {
		t.Fatalf("scheduled=%v err=%v", ok, err)
	}
	if len(calls) != 1 {
		t.Fatalf("a second reboot was scheduled: %+v", calls)
	}
	calls = nil
	ok, err = scheduleReboot(context.Background(), fakeRunner("inactive\n", errors.New("exit 1"), "Failed to start transient timer unit: Unit easyims-reboot.timer already exists.", &calls))
	if err != nil || ok {
		t.Fatalf("race: scheduled=%v err=%v", ok, err)
	}
}

func TestScheduleRebootFails(t *testing.T) {
	var calls []call
	if _, err := scheduleReboot(context.Background(), fakeRunner("inactive\n", errors.New("boom"), "no bus", &calls)); err == nil {
		t.Fatal("a failed systemd-run must be an error")
	}
}
