package ims

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/paulmataruso/easyims/internal/appconfig"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/db"
)

func TestEmergencyAckStatementSaysWhatADR0020Requires(t *testing.T) {
	s := strings.ToLower(EmergencyAckStatement)
	for _, want := range []string{"does not support emergency calling", "urn:service:sos", "never routed", "999", "not suitable where emergency calling is a regulatory requirement"} {
		if !strings.Contains(s, want) {
			t.Errorf("statement lacks %q", want)
		}
	}
}

func TestEmergencyAckFromStoredRow(t *testing.T) {
	none, err := emergencyAckFrom(nil)
	if err != nil || none.Acknowledged || none.By != "" || none.At != nil || none.Statement != EmergencyAckStatement || none.Version != EmergencyAckVersion {
		t.Errorf("no row = %+v, %v", none, err)
	}
	at := time.Date(2026, 12, 12, 9, 30, 0, 0, time.UTC)
	raw, _ := json.Marshal(emergencyAckRecord{Version: EmergencyAckVersion, By: "alice", ByID: 7, At: at})
	got, err := emergencyAckFrom(raw)
	if err != nil || !got.Acknowledged || got.By != "alice" || got.ByID != 7 || got.At == nil || !got.At.Equal(at) || got.AckedVersion != EmergencyAckVersion {
		t.Errorf("stored = %+v, %v", got, err)
	}
	// Once the statement changes, the acknowledgement of the older one is
	// shown but doesn't count.
	ackVersion = EmergencyAckVersion + 1
	t.Cleanup(func() { ackVersion = EmergencyAckVersion })
	if old, _ := emergencyAckFrom(raw); old.Acknowledged || old.By != "alice" || old.AckedVersion != EmergencyAckVersion || old.Version != EmergencyAckVersion+1 {
		t.Errorf("older version = %+v", old)
	}
	ackVersion = EmergencyAckVersion
	// A record without who or when is no acknowledgement.
	for _, r := range []string{`{"version":1,"at":"2026-12-12T09:30:00Z"}`, `{"version":1,"by":"alice"}`, `{}`} {
		if a, _ := emergencyAckFrom([]byte(r)); a.Acknowledged {
			t.Errorf("%s counts as acknowledged", r)
		}
	}
	if _, err := emergencyAckFrom([]byte("{")); err == nil {
		t.Error("a broken row must be an error")
	}
}

func TestNewEmergencyAck(t *testing.T) {
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.FixedZone("x", 3600))
	alice := audit.Actor{Type: "user", ID: 7, Name: "alice"}
	rec, changed, err := newEmergencyAck(EmergencyAck{}, EmergencyAckVersion, alice, now)
	if err != nil || !changed || rec.By != "alice" || rec.ByID != 7 || rec.Version != EmergencyAckVersion || !rec.At.Equal(now) || rec.At.Location() != time.UTC {
		t.Errorf("first = %+v, %v, %v", rec, changed, err)
	}
	// Acknowledging again keeps who acknowledged first, and when.
	first := now.Add(-time.Hour).UTC()
	cur := EmergencyAck{Acknowledged: true, By: "bob", ByID: 3, At: &first, AckedVersion: EmergencyAckVersion}
	rec, changed, err = newEmergencyAck(cur, EmergencyAckVersion, alice, now)
	if err != nil || changed || rec.By != "bob" || !rec.At.Equal(first) {
		t.Errorf("again = %+v, %v, %v", rec, changed, err)
	}
	// A statement the admin read before it changed is refused.
	if _, _, err := newEmergencyAck(EmergencyAck{}, EmergencyAckVersion+1, alice, now); !errors.Is(err, ErrEmergencyAckInvalid) {
		t.Errorf("other version: %v", err)
	}
	if _, _, err := newEmergencyAck(EmergencyAck{}, 0, alice, now); !errors.Is(err, ErrEmergencyAckInvalid) {
		t.Errorf("version 0: %v", err)
	}
	if _, _, err := newEmergencyAck(EmergencyAck{}, EmergencyAckVersion, audit.Actor{Type: "anonymous"}, now); !errors.Is(err, ErrEmergencyAckInvalid) {
		t.Errorf("anonymous: %v", err)
	}
}

func TestDeploymentNeedsEmergencyAck(t *testing.T) {
	yes := EmergencyAck{Acknowledged: true}
	no := EmergencyAck{}
	cases := []struct {
		name            string
		setup, deployed bool
		ack             EmergencyAck
		refused         bool
	}{
		{"setup wizard, not acknowledged", true, true, no, true},
		{"setup wizard, first deployment, not acknowledged", true, false, no, true},
		{"setup wizard, acknowledged", true, true, yes, false},
		{"first deployment from elsewhere, not acknowledged", false, false, no, true},
		{"first deployment from elsewhere, acknowledged", false, false, yes, false},
		// A deployed site keeps working (PSTN, SMS, MMTel pages, secret
		// rotation, address changes) until the wizard deploys again.
		{"later deployment from elsewhere", false, true, no, false},
	}
	for _, c := range cases {
		err := needsEmergencyAck(c.setup, c.deployed, c.ack)
		if (err != nil) != c.refused || (err != nil && !errors.Is(err, ErrEmergencyAckRequired)) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

// With a database (EASYIMS_TEST_DB): the acknowledgement is stored with
// who and when, audited once, kept on a second acknowledgement, and
// gates the wizard's deployment.
func TestEmergencyAckDB(t *testing.T) {
	spec := os.Getenv("EASYIMS_TEST_DB")
	if spec == "" {
		t.Skip("EASYIMS_TEST_DB not set (user:password@host:port/database)")
	}
	cred, rest, _ := strings.Cut(spec, "@")
	user, pass, _ := strings.Cut(cred, ":")
	addr, name, _ := strings.Cut(rest, "/")
	ctx := context.Background()
	d, err := db.Open(ctx, appconfig.Database{User: user, Password: pass, Address: addr, Name: name})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if err := db.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	if _, err := d.ExecContext(ctx, `DELETE FROM app_settings WHERE name = ?`, emergencyAckSetting); err != nil {
		t.Fatal(err)
	}
	al := audit.New(d)
	p := &Provisioner{db: d, audit: al, log: slog.New(slog.DiscardHandler)}
	if err := p.checkEmergencyAck(ctx, true); !errors.Is(err, ErrEmergencyAckRequired) {
		t.Fatalf("wizard deployment before the acknowledgement: %v", err)
	}
	start := time.Now().Add(-time.Second)
	a, err := p.AcknowledgeEmergency(ctx, EmergencyAckVersion, audit.Actor{Type: "user", ID: 42, Name: "acktest", IP: "192.0.2.1"})
	if err != nil || !a.Acknowledged || a.By != "acktest" || a.ByID != 42 || a.At == nil || a.At.Before(start) {
		t.Fatalf("acknowledge = %+v, %v", a, err)
	}
	again, err := p.AcknowledgeEmergency(ctx, EmergencyAckVersion, audit.Actor{Type: "user", ID: 43, Name: "other"})
	if err != nil || again.By != "acktest" || !again.At.Equal(*a.At) {
		t.Errorf("second acknowledgement = %+v, %v", again, err)
	}
	if got, err := p.EmergencyAck(ctx); err != nil || !got.Acknowledged || got.By != "acktest" {
		t.Errorf("stored = %+v, %v", got, err)
	}
	if err := p.checkEmergencyAck(ctx, true); err != nil {
		t.Errorf("wizard deployment after the acknowledgement: %v", err)
	}
	recs, err := al.List(ctx, audit.Query{Action: "ims.emergency_ack", ActorName: "acktest", Since: &start})
	if err != nil || len(recs) != 1 || recs[0].Result != audit.ResultSuccess || !strings.Contains(string(recs[0].Details), `"statement_version":1`) {
		t.Errorf("audit = %+v, %v", recs, err)
	}
	if recs, _ := al.List(ctx, audit.Query{Action: "ims.emergency_ack", ActorName: "other", Since: &start}); len(recs) != 0 {
		t.Errorf("a repeated acknowledgement was audited: %+v", recs)
	}
}
