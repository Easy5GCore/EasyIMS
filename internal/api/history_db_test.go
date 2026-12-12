package api

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/paulmataruso/easyims/internal/appconfig"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/db"
	"github.com/paulmataruso/easyims/internal/packetcore"
	"github.com/paulmataruso/easyims/internal/settingsver"
)

// The packet-core profile's history end to end: saves are recorded, a
// rollback is checked against what was previewed and against today's
// validation, and is recorded as a new version.
func TestPacketCoreHistoryRollback(t *testing.T) {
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
	for _, q := range []string{`DELETE FROM settings_versions WHERE kind = 'packetcore'`, `DELETE FROM app_settings WHERE name = 'packetcore.profile'`} {
		if _, err := d.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	pc := packetcore.NewService(d, nil, nil, nil)
	s := &Server{d: Deps{DB: d, PacketCore: pc, Audit: audit.New(d), Log: slog.New(slog.DiscardHandler)}}
	alice := audit.Actor{Type: "user", ID: 1, Name: "alice"}
	save := func(p packetcore.Profile) {
		t.Helper()
		old, err := pc.Profile(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := pc.SaveProfile(ctx, p); err != nil {
			t.Fatal(err)
		}
		saved, _ := pc.Profile(ctx)
		s.recordSetting(ctx, histPacketCore, old, saved, settingsver.SourceSave, alice, "")
	}
	save(packetcore.Profile{Core: "open5gs", Version: "2.7", VoLTE: true, Acks: map[string]packetcore.Ack{}})
	save(packetcore.Profile{Core: "open5gs", Version: "2.8", VoLTE: true, VoNR: true, Acks: map[string]packetcore.Ack{}})

	vs, err := s.historyList(ctx, histPacketCore)
	if err != nil {
		t.Fatal(err)
	}
	if len(vs) != 3 || !vs[0].Current || vs[1].Current || vs[2].Source != settingsver.SourceInitial || !strings.Contains(vs[0].Summary, "version") {
		t.Fatalf("versions: %+v", vs)
	}
	target := vs[1]

	pv, err := s.historyPreview(ctx, histPacketCore, target.ID)
	if err != nil {
		t.Fatal(err)
	}
	if pv.Unchanged || len(pv.Problems) != 0 || len(pv.Changes) != 2 || pv.Confirm {
		t.Fatalf("preview: %+v", pv)
	}

	// Something changed since the preview: refused.
	save(packetcore.Profile{Core: "generic", VoLTE: true, Acks: map[string]packetcore.Ack{}})
	if _, err := s.historyRollback(ctx, histPacketCore, target.ID, HistoryRollbackRequest{Expect: pv.Expect}, nil); !errors.Is(err, errHistoryStale) {
		t.Fatalf("stale rollback: %v", err)
	}
	pv, _ = s.historyPreview(ctx, histPacketCore, target.ID)
	res, err := s.historyRollback(ctx, histPacketCore, target.ID, HistoryRollbackRequest{Expect: pv.Expect, Reason: "VoNR broke"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "done" || res.VersionID == 0 {
		t.Fatalf("result: %+v", res)
	}
	p, _ := pc.Profile(ctx)
	if p.Core != "open5gs" || p.Version != "2.7" || p.VoNR {
		t.Fatalf("profile after rollback: %+v", p)
	}
	vs, _ = s.historyList(ctx, histPacketCore)
	if vs[0].ID != res.VersionID || vs[0].Source != settingsver.SourceRollback || !vs[0].Current || !strings.Contains(vs[0].Summary, "VoNR broke") {
		t.Fatalf("versions after rollback: %+v", vs[0])
	}

	// Rolling back to what is in force does nothing.
	pv, _ = s.historyPreview(ctx, histPacketCore, vs[0].ID)
	if !pv.Unchanged {
		t.Fatalf("current version preview: %+v", pv)
	}

	// A version that doesn't pass today's checks is never applied.
	bad, err := s.settingsHistory().Record(ctx, histPacketCore, nil, packetcore.Profile{Core: "open5gs", Version: "9.9", VoLTE: true}, settingsver.SourceSave, alice, "")
	if err != nil {
		t.Fatal(err)
	}
	pv, _ = s.historyPreview(ctx, histPacketCore, bad)
	if len(pv.Problems) == 0 {
		t.Fatalf("invalid version passes: %+v", pv)
	}
	_, err = s.historyRollback(ctx, histPacketCore, bad, HistoryRollbackRequest{Expect: pv.Expect}, nil)
	var se huma.StatusError
	if !errors.As(err, &se) || se.GetStatus() != 422 {
		t.Fatalf("invalid rollback: %v", err)
	}
	if p2, _ := pc.Profile(ctx); p2.Version != "2.7" {
		t.Fatalf("the invalid version was applied: %+v", p2)
	}
}
