// Package backupsched is the arithmetic of backup schedules (ADR-0034):
// when a schedule's slots fall, which slot is due, and whether the last
// good backup is too old. It holds no state: easyims-api keeps the last
// slot it started, so a restart neither misses nor repeats a run.
package backupsched

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Frequencies.
const (
	Daily  = "daily"
	Weekly = "weekly"
)

// Schedule says when a backup is made, in the host's local time.
type Schedule struct {
	Enabled   bool   `json:"enabled" doc:"Make this backup on schedule"`
	Frequency string `json:"frequency" enum:"daily,weekly"`
	// Weekday is the day of a weekly schedule (0 Sunday ... 6 Saturday).
	Weekday int `json:"weekday" minimum:"0" maximum:"6" doc:"For a weekly schedule: 0 is Sunday, 6 Saturday"`
	// Time is the local time of day, "HH:MM".
	Time string `json:"time" pattern:"^([01][0-9]|2[0-3]):[0-5][0-9]$" doc:"Local time on this host, 24-hour HH:MM"`
}

// Validate checks a schedule.
func (s Schedule) Validate() error {
	if _, _, err := parseClock(s.Time); err != nil {
		return err
	}
	switch s.Frequency {
	case Daily:
	case Weekly:
		if s.Weekday < 0 || s.Weekday > 6 {
			return fmt.Errorf("the weekday must be 0 (Sunday) to 6 (Saturday)")
		}
	default:
		return fmt.Errorf("the frequency must be daily or weekly")
	}
	return nil
}

func parseClock(s string) (h, m int, err error) {
	a, b, ok := strings.Cut(s, ":")
	if ok {
		h, err = strconv.Atoi(a)
		if err == nil {
			m, err = strconv.Atoi(b)
		}
	}
	if !ok || err != nil || len(a) != 2 || len(b) != 2 || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, 0, fmt.Errorf("the time must be HH:MM (24-hour), for example 02:30")
	}
	return h, m, nil
}

// Interval is the time between two slots.
func (s Schedule) Interval() time.Duration {
	if s.Frequency == Weekly {
		return 7 * 24 * time.Hour
	}
	return 24 * time.Hour
}

// slotOn is the slot on the calendar day of d, in d's location.
func (s Schedule) slotOn(d time.Time) time.Time {
	h, m, _ := parseClock(s.Time)
	return time.Date(d.Year(), d.Month(), d.Day(), h, m, 0, 0, d.Location())
}

func (s Schedule) matches(d time.Time) bool {
	return s.Frequency != Weekly || int(d.Weekday()) == s.Weekday
}

// Latest returns the most recent slot at or before now (zero for an
// invalid schedule).
func (s Schedule) Latest(now time.Time) time.Time {
	if s.Validate() != nil {
		return time.Time{}
	}
	for i := 0; i <= 8; i++ {
		d := now.AddDate(0, 0, -i)
		if !s.matches(d) {
			continue
		}
		if slot := s.slotOn(d); !slot.After(now) {
			return slot
		}
	}
	return time.Time{}
}

// Next returns the first slot after now (zero for an invalid schedule).
func (s Schedule) Next(now time.Time) time.Time {
	if s.Validate() != nil {
		return time.Time{}
	}
	for i := 0; i <= 8; i++ {
		d := now.AddDate(0, 0, i)
		if !s.matches(d) {
			continue
		}
		if slot := s.slotOn(d); slot.After(now) {
			return slot
		}
	}
	return time.Time{}
}

// Due returns the slot to run now: the latest slot, when it is later than
// lastSlot (the slot a run was last started for). A slot missed while the
// host was down runs at the next start, once, however many were missed.
func (s Schedule) Due(now, lastSlot time.Time) (time.Time, bool) {
	if !s.Enabled {
		return time.Time{}, false
	}
	slot := s.Latest(now)
	if slot.IsZero() || !slot.After(lastSlot) {
		return time.Time{}, false
	}
	return slot, true
}

// Stale reports whether the last good backup is older than twice the
// schedule's interval. With no good backup yet, the schedule's age counts
// from since (when it was enabled).
func (s Schedule) Stale(now, lastGood, since time.Time) bool {
	ref := lastGood
	if ref.IsZero() {
		ref = since
	}
	if ref.IsZero() {
		return false
	}
	return now.Sub(ref) > 2*s.Interval()
}
