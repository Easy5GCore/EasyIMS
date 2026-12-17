package ims

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/paulmataruso/easyims/internal/audit"
)

// An operator acknowledges a service's crashes once they have looked at
// them: crashes at or before the acknowledged time no longer make the
// function's status a warning, and still count in the "Crashes" figure,
// marked acknowledged. A later crash warns again. The acknowledgements are
// stored on their own (not in the site: a site rollback must not bring a
// warning back), per unit, and audited.

// crashAckSetting is the app_settings row with the acknowledgements.
const crashAckSetting = "ims.crash_acks"

// crashAckNoteMax is the longest note, in characters.
const crashAckNoteMax = 500

// ErrCrashAckInvalid wraps an acknowledgement that can't be recorded.
var ErrCrashAckInvalid = errors.New("acknowledgement refused")

// CrashAck is an operator's acknowledgement of one service's crashes.
type CrashAck struct {
	Unit    string    `json:"unit" doc:"The systemd service"`
	Through time.Time `json:"through" doc:"Crashes of the service at or before this time are acknowledged"`
	By      string    `json:"by" doc:"Who acknowledged them"`
	ByID    uint64    `json:"by_id,omitempty" required:"false" doc:"User ID of who acknowledged them"`
	At      time.Time `json:"at" doc:"When they were acknowledged"`
	Note    string    `json:"note,omitempty" required:"false" doc:"The operator's note"`
}

// CrashAckInput acknowledges the crashes of some services.
type CrashAckInput struct {
	Units []string `json:"units" minItems:"1" maxItems:"16" doc:"The systemd services whose crashes are acknowledged, as Health lists them (crashes.units)"`
	// Through defaults to now; the GUI sends the latest crash it showed, so
	// a crash that happened while the operator read the card still warns.
	Through *time.Time `json:"through,omitempty" required:"false" doc:"Acknowledge the crashes at or before this time: the latest crash the operator saw (Health's crashes.latest). Default now; a time in the future counts as now"`
	Note    string     `json:"note,omitempty" required:"false" maxLength:"500" doc:"Why the crashes need no more attention (kept with the acknowledgement and in the audit log)"`
}

// crashUnits are the services whose crashes Health shows.
func crashUnits() []string {
	u := append([]string{}, StartOrder...)
	u = append(u, "kamailio-pcscf.service", "kamailio-icscf.service", "kamailio-scscf.service",
		"pyhss-hss.service", "pyhss-diameter.service", "pyhss-api.service", "rtpengine-daemon.service", "named.service",
		AsteriskUnit, SMSCUnit, ConferenceUnit, VoicemailUnit, CHFGWUnit)
	u = append(u, MonitoringUnits...)
	u = append(u, MMSUnits...)
	return append(u, MMTelUnits...)
}

// WatchedUnits are the services the agent's watchdog watches and recovers:
// everything EasyIMS runs on this host except the EasyIMS API and agent
// themselves (systemd restarts those without limit) and the routing daemon
// (never reloaded or restarted behind an operator's back).
func WatchedUnits() []string {
	u := crashUnits()
	for _, p := range platformUnits {
		if !strings.HasPrefix(p.unit, "easyims-") && !slices.Contains(u, p.unit) {
			u = append(u, p.unit)
		}
	}
	var out []string
	for _, n := range u {
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

// newCrashAcks checks an acknowledgement and returns the records to store
// (an existing later acknowledgement of a unit is kept).
func newCrashAcks(cur map[string]CrashAck, in CrashAckInput, actor audit.Actor, now time.Time) ([]CrashAck, error) {
	if actor.Name == "" {
		return nil, fmt.Errorf("%w: no signed-in user", ErrCrashAckInvalid)
	}
	note := strings.TrimSpace(in.Note)
	if utf8.RuneCountInString(note) > crashAckNoteMax {
		return nil, fmt.Errorf("%w: the note is longer than %d characters", ErrCrashAckInvalid, crashAckNoteMax)
	}
	if len(in.Units) == 0 {
		return nil, fmt.Errorf("%w: name the services whose crashes you acknowledge", ErrCrashAckInvalid)
	}
	through := now.UTC()
	if in.Through != nil && !in.Through.IsZero() && in.Through.Before(now) {
		through = in.Through.UTC()
	}
	known := crashUnits()
	var out []CrashAck
	for _, u := range in.Units {
		if !slices.Contains(known, u) {
			return nil, fmt.Errorf("%w: %q is not a service EasyIMS runs", ErrCrashAckInvalid, u)
		}
		if slices.ContainsFunc(out, func(a CrashAck) bool { return a.Unit == u }) {
			continue
		}
		if c, ok := cur[u]; ok && !c.Through.Before(through) {
			out = append(out, c)
			continue
		}
		out = append(out, CrashAck{Unit: u, Through: through, By: actor.Name, ByID: actor.ID, At: now.UTC(), Note: note})
	}
	return out, nil
}

// CrashAcks returns the stored acknowledgements by unit.
func (p *Provisioner) CrashAcks(ctx context.Context) (map[string]CrashAck, error) {
	out := map[string]CrashAck{}
	if p.db == nil {
		return out, nil
	}
	var raw string
	err := p.db.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE name = ?`, crashAckSetting).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, fmt.Errorf("reading the crash acknowledgements: %w", err)
	}
	return out, nil
}

// AcknowledgeCrashes records that actor acknowledged the crashes of
// in.Units through in.Through, and audits each.
func (p *Provisioner) AcknowledgeCrashes(ctx context.Context, in CrashAckInput, actor audit.Actor) ([]CrashAck, error) {
	cur, err := p.CrashAcks(ctx)
	if err != nil {
		return nil, err
	}
	acks, err := newCrashAcks(cur, in, actor, time.Now())
	if err != nil {
		return nil, err
	}
	var changed []CrashAck
	for _, a := range acks {
		if c, ok := cur[a.Unit]; ok && c == a {
			continue
		}
		cur[a.Unit] = a
		changed = append(changed, a)
	}
	if len(changed) > 0 {
		b, err := json.Marshal(cur)
		if err != nil {
			return nil, err
		}
		if _, err := p.db.ExecContext(ctx, `INSERT INTO app_settings (name, value) VALUES (?, ?) ON DUPLICATE KEY UPDATE value = VALUES(value)`, crashAckSetting, string(b)); err != nil {
			return nil, err
		}
	}
	if p.audit != nil {
		for _, a := range changed {
			if err := p.audit.Write(context.WithoutCancel(ctx), audit.Entry{Actor: actor, Action: "ims.crash_ack", TargetType: "unit", TargetID: a.Unit,
				Result: audit.ResultSuccess, Details: map[string]any{"through": a.Through, "note": a.Note}}); err != nil {
				p.log.Error("audit write failed", "action", "ims.crash_ack", "err", err)
			}
		}
	}
	return acks, nil
}
