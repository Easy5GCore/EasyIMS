package ims

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/paulmataruso/easyims/internal/audit"
)

// ADR-0020 (risk R-27): EasyIMS provides no emergency calling, and the
// admin acknowledges that during setup. The acknowledgement is stored on
// its own (not in the site, so a site rollback can't undo it), names who
// gave it and when, and is audited. A new version of the statement needs
// a new acknowledgement.

// emergencyAckSetting is the app_settings row holding the acknowledgement.
const emergencyAckSetting = "ims.emergency_ack"

// EmergencyAckVersion is the version of EmergencyAckStatement. Raise it
// when the statement changes in substance: admins then acknowledge again.
const EmergencyAckVersion = 1

// ackVersion is the statement version in force (a variable for tests).
var ackVersion = EmergencyAckVersion

// EmergencyAckStatement is what the admin acknowledges.
const EmergencyAckStatement = "EasyIMS does not support emergency calling. " +
	"Calls to the emergency numbers (911 and 933 by default) and to urn:service:sos are refused by the S-CSCF " +
	"and are never routed to a carrier or an emergency service. " +
	"999 is a local test number, not an emergency number. " +
	"EasyIMS is not suitable where emergency calling is a regulatory requirement, " +
	"and the people who use it must be told to reach emergency services another way."

// ErrEmergencyAckRequired refuses a setup deployment before the admin has
// acknowledged that there is no emergency calling.
var ErrEmergencyAckRequired = errors.New("acknowledge that EasyIMS provides no emergency calling before deploying: tick the box in IMS setup, on the Review step")

// ErrEmergencyAckInvalid wraps an acknowledgement that can't be recorded
// (an outdated statement version, no signed-in user).
var ErrEmergencyAckInvalid = errors.New("acknowledgement refused")

// EmergencyAck is the setup-time acknowledgement that EasyIMS provides no
// emergency calling.
type EmergencyAck struct {
	Statement string `json:"statement" doc:"What the admin acknowledges"`
	Version   int    `json:"version" doc:"Version of the statement; a new version needs a new acknowledgement"`
	// Acknowledged is true when the current version was acknowledged.
	Acknowledged bool       `json:"acknowledged" doc:"The current statement has been acknowledged"`
	By           string     `json:"by,omitempty" doc:"Username of the admin who acknowledged it"`
	ByID         uint64     `json:"by_id,omitempty" doc:"User ID of the admin who acknowledged it"`
	At           *time.Time `json:"at,omitempty" doc:"When it was acknowledged"`
	AckedVersion int        `json:"acked_version,omitempty" doc:"Statement version acknowledged; older than version when the statement changed since"`
}

// emergencyAckRecord is the stored acknowledgement.
type emergencyAckRecord struct {
	Version int       `json:"version"`
	By      string    `json:"by"`
	ByID    uint64    `json:"by_id"`
	At      time.Time `json:"at"`
}

// emergencyAckFrom builds the acknowledgement from the stored row (nil
// when there is none).
func emergencyAckFrom(raw []byte) (EmergencyAck, error) {
	out := EmergencyAck{Statement: EmergencyAckStatement, Version: ackVersion}
	if len(raw) == 0 {
		return out, nil
	}
	var r emergencyAckRecord
	if err := json.Unmarshal(raw, &r); err != nil {
		return out, fmt.Errorf("emergency acknowledgement: %w", err)
	}
	if r.Version <= 0 || r.By == "" || r.At.IsZero() {
		return out, nil
	}
	at := r.At.UTC()
	out.By, out.ByID, out.At, out.AckedVersion = r.By, r.ByID, &at, r.Version
	out.Acknowledged = r.Version >= ackVersion
	return out, nil
}

// newEmergencyAck is the record of actor acknowledging version at now.
// changed is false when the current statement was already acknowledged:
// the first acknowledgement is kept, not overwritten.
func newEmergencyAck(cur EmergencyAck, version int, actor audit.Actor, now time.Time) (rec emergencyAckRecord, changed bool, err error) {
	if version != ackVersion {
		return rec, false, fmt.Errorf("%w: the statement you acknowledged (version %d) is not the current one (version %d): reload the page and read it again", ErrEmergencyAckInvalid, version, ackVersion)
	}
	if strings.TrimSpace(actor.Name) == "" {
		return rec, false, fmt.Errorf("%w: an acknowledgement needs a signed-in user", ErrEmergencyAckInvalid)
	}
	if cur.Acknowledged {
		return emergencyAckRecord{Version: cur.AckedVersion, By: cur.By, ByID: cur.ByID, At: *cur.At}, false, nil
	}
	return emergencyAckRecord{Version: version, By: actor.Name, ByID: actor.ID, At: now.UTC()}, true, nil
}

// needsEmergencyAck reports whether a deployment needs the acknowledgement
// first: every deployment from the setup wizard, and the first deployment
// of a site whatever starts it.
func needsEmergencyAck(setup, deployed bool, ack EmergencyAck) error {
	if (setup || !deployed) && !ack.Acknowledged {
		return ErrEmergencyAckRequired
	}
	return nil
}

// EmergencyAck returns the stored acknowledgement.
func (p *Provisioner) EmergencyAck(ctx context.Context) (EmergencyAck, error) {
	var raw string
	err := p.db.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE name = ?`, emergencyAckSetting).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return emergencyAckFrom(nil)
	}
	if err != nil {
		return EmergencyAck{}, err
	}
	return emergencyAckFrom([]byte(raw))
}

// AcknowledgeEmergency records that actor acknowledged version of the
// statement, and audits it. Acknowledging again keeps the first record.
func (p *Provisioner) AcknowledgeEmergency(ctx context.Context, version int, actor audit.Actor) (EmergencyAck, error) {
	cur, err := p.EmergencyAck(ctx)
	if err != nil {
		return EmergencyAck{}, err
	}
	rec, changed, err := newEmergencyAck(cur, version, actor, time.Now())
	if err != nil {
		return EmergencyAck{}, err
	}
	if !changed {
		return cur, nil
	}
	b, err := json.Marshal(rec)
	if err != nil {
		return EmergencyAck{}, err
	}
	if _, err := p.db.ExecContext(ctx, `INSERT INTO app_settings (name, value) VALUES (?, ?) ON DUPLICATE KEY UPDATE value = VALUES(value)`, emergencyAckSetting, string(b)); err != nil {
		return EmergencyAck{}, err
	}
	if p.audit != nil {
		if err := p.audit.Write(context.WithoutCancel(ctx), audit.Entry{Actor: actor, Action: "ims.emergency_ack", TargetType: "ims", TargetID: "emergency-calling",
			Result: audit.ResultSuccess, Details: map[string]any{"statement_version": rec.Version, "statement": EmergencyAckStatement}}); err != nil {
			p.log.Error("audit write failed", "action", "ims.emergency_ack", "err", err)
		}
	}
	return emergencyAckFrom(b)
}

// checkEmergencyAck refuses a deployment that needs the acknowledgement
// before it was given (see needsEmergencyAck).
func (p *Provisioner) checkEmergencyAck(ctx context.Context, setup bool) error {
	st, err := p.Load(ctx)
	if err != nil {
		return err
	}
	if setup || !st.Deployed {
		ack, err := p.EmergencyAck(ctx)
		if err != nil {
			return err
		}
		return needsEmergencyAck(setup, st.Deployed, ack)
	}
	return nil
}
