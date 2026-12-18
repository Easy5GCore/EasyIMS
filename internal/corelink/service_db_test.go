package corelink

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/paulmataruso/easyims/internal/appconfig"
	"github.com/paulmataruso/easyims/internal/db"
)

// TestInstanceIDStoredAsJSON runs against a MariaDB named by EASYIMS_TEST_DB
// (user:password@host:port/database): app_settings.value is a JSON column,
// so the instance id must be stored as a JSON string (a raw hex id fails the
// column's CHECK constraint, which broke pairing on a fresh install).
func TestInstanceIDStoredAsJSON(t *testing.T) {
	spec := os.Getenv("EASYIMS_TEST_DB")
	if spec == "" {
		t.Skip("EASYIMS_TEST_DB not set")
	}
	cred, rest, _ := strings.Cut(spec, "@")
	user, pass, _ := strings.Cut(cred, ":")
	addr, name, _ := strings.Cut(rest, "/")
	ctx := context.Background()
	d, err := db.Open(ctx, appconfig.Database{User: user, Password: pass, Address: addr, Name: name})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := db.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	_, _ = d.ExecContext(ctx, `DELETE FROM app_settings WHERE name = ?`, instanceSetting)
	s := &Service{db: d, log: slog.New(slog.DiscardHandler)}
	id, err := s.instanceID(ctx)
	if err != nil || len(id) != 32 {
		t.Fatalf("first id %q: %v", id, err)
	}
	again, err := s.instanceID(ctx)
	if err != nil || again != id {
		t.Fatalf("second id %q, want %q: %v", again, id, err)
	}
	raw, _, _ := s.setting(ctx, instanceSetting)
	var stored string
	if json.Unmarshal([]byte(raw), &stored) != nil || stored != id {
		t.Errorf("stored %q, want the JSON string of %q", raw, id)
	}
}
