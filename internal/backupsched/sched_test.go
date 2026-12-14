package backupsched

import (
	"testing"
	"time"
)

func at(s string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04", s, time.UTC)
	if err != nil {
		panic(err)
	}
	return t
}

func TestDaily(t *testing.T) {
	s := Schedule{Enabled: true, Frequency: Daily, Time: "02:30"}
	if got := s.Latest(at("2026-12-14 12:00")); !got.Equal(at("2026-12-14 02:30")) {
		t.Fatalf("latest %v", got)
	}
	if got := s.Latest(at("2026-12-14 01:00")); !got.Equal(at("2026-12-13 02:30")) {
		t.Fatalf("latest before today's slot %v", got)
	}
	if got := s.Next(at("2026-12-14 12:00")); !got.Equal(at("2026-12-15 02:30")) {
		t.Fatalf("next %v", got)
	}
	if got := s.Next(at("2026-12-14 02:30")); !got.Equal(at("2026-12-15 02:30")) {
		t.Fatalf("next at the slot %v", got)
	}
}

func TestWeekly(t *testing.T) {
	// 2026-12-14 is a Monday.
	s := Schedule{Enabled: true, Frequency: Weekly, Weekday: 0, Time: "23:00"}
	if got := s.Latest(at("2026-12-14 12:00")); !got.Equal(at("2026-12-13 23:00")) {
		t.Fatalf("latest %v", got)
	}
	if got := s.Next(at("2026-12-14 12:00")); !got.Equal(at("2026-12-20 23:00")) {
		t.Fatalf("next %v", got)
	}
	mon := Schedule{Enabled: true, Frequency: Weekly, Weekday: 1, Time: "02:00"}
	if got := mon.Latest(at("2026-12-14 01:00")); !got.Equal(at("2026-12-07 02:00")) {
		t.Fatalf("monday before its slot %v", got)
	}
}

func TestDueNeverRepeatsAndCatchesUp(t *testing.T) {
	s := Schedule{Enabled: true, Frequency: Daily, Time: "02:30"}
	now := at("2026-12-14 02:31")
	slot, ok := s.Due(now, at("2026-12-13 02:30"))
	if !ok || !slot.Equal(at("2026-12-14 02:30")) {
		t.Fatalf("due %v %v", slot, ok)
	}
	if _, ok := s.Due(now, slot); ok {
		t.Fatal("the same slot is due twice")
	}
	if _, ok := s.Due(at("2026-12-14 02:29"), at("2026-12-13 02:30")); ok {
		t.Fatal("due before its time")
	}
	// The host was down for three days: one catch-up run, not three.
	slot, ok = s.Due(at("2026-12-17 09:00"), at("2026-12-13 02:30"))
	if !ok || !slot.Equal(at("2026-12-17 02:30")) {
		t.Fatalf("catch-up %v %v", slot, ok)
	}
	off := s
	off.Enabled = false
	if _, ok := off.Due(now, time.Time{}); ok {
		t.Fatal("a disabled schedule is due")
	}
}

func TestStale(t *testing.T) {
	s := Schedule{Enabled: true, Frequency: Daily, Time: "02:30"}
	now := at("2026-12-14 12:00")
	if s.Stale(now, at("2026-12-13 02:30"), at("2026-12-01 00:00")) {
		t.Fatal("33 hours is fine for a daily schedule")
	}
	if !s.Stale(now, at("2026-12-11 02:30"), at("2026-12-01 00:00")) {
		t.Fatal("3 days is stale")
	}
	if s.Stale(now, time.Time{}, at("2026-12-14 02:00")) {
		t.Fatal("just enabled, no run yet")
	}
	if !s.Stale(now, time.Time{}, at("2026-12-10 02:00")) {
		t.Fatal("enabled days ago and never succeeded")
	}
	w := Schedule{Enabled: true, Frequency: Weekly, Weekday: 0, Time: "02:00"}
	if w.Stale(now, at("2026-12-01 00:00"), time.Time{}) || !w.Stale(now, at("2026-11-29 00:00"), time.Time{}) {
		t.Fatal("weekly staleness is 14 days")
	}
}

func TestValidate(t *testing.T) {
	for _, bad := range []Schedule{{Frequency: Daily, Time: "2:30"}, {Frequency: Daily, Time: "24:00"}, {Frequency: Daily, Time: "02:60"},
		{Frequency: "hourly", Time: "02:30"}, {Frequency: Weekly, Weekday: 7, Time: "02:30"}, {Frequency: Daily, Time: ""}} {
		if bad.Validate() == nil {
			t.Errorf("%+v accepted", bad)
		}
	}
	if (Schedule{Frequency: Weekly, Weekday: 6, Time: "23:59"}).Validate() != nil {
		t.Fatal("valid schedule refused")
	}
}
