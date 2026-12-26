package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Easy5GCore/EasyCore-HA/ownerclaim"
	"github.com/paulmataruso/easyims/internal/appconfig"
	"github.com/paulmataruso/easyims/internal/db"
	"github.com/paulmataruso/easyims/internal/secrets"
	"github.com/paulmataruso/easyims/internal/tlsutil"
)

// testDB opens a fresh, migrated database on the MariaDB named by
// EASYIMS_TEST_DB (user:password@host:port/anything) and drops it afterwards.
func testDB(t *testing.T) *sql.DB {
	t.Helper()
	spec := os.Getenv("EASYIMS_TEST_DB")
	if spec == "" {
		t.Skip("EASYIMS_TEST_DB not set (user:password@host:port/database)")
	}
	cred, rest, _ := strings.Cut(spec, "@")
	user, pass, _ := strings.Cut(cred, ":")
	addr, _, _ := strings.Cut(rest, "/")
	ctx := context.Background()
	admin, err := db.Open(ctx, appconfig.Database{User: user, Password: pass, Address: addr})
	if err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	name := "eims_ctl_" + hex.EncodeToString(b)
	if _, err := admin.ExecContext(ctx, "CREATE DATABASE "+name+" CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci"); err != nil {
		t.Fatal(err)
	}
	d, err := db.Open(ctx, appconfig.Database{User: user, Password: pass, Address: addr, Name: name})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		d.Close()
		_, _ = admin.Exec("DROP DATABASE " + name)
		admin.Close()
	})
	if err := db.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestOwnerCodeJSON(t *testing.T) {
	d := testDB(t)
	dir := t.TempDir()
	cert, key := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	if _, err := tlsutil.EnsureSelfSigned(cert, key, []net.IP{net.IPv4(192, 0, 2, 10)}); err != nil {
		t.Fatal(err)
	}
	kek, err := secrets.GenerateKEK()
	if err != nil {
		t.Fatal(err)
	}
	kekFile := filepath.Join(dir, "kek")
	if err := os.WriteFile(kekFile, []byte(kek), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := appconfig.Defaults()
	cfg.HTTP.Listen = "192.0.2.10:8443"
	cfg.HTTP.TLSCert, cfg.HTTP.TLSKey = cert, key
	cfg.Secrets.KEKFile = kekFile

	var out bytes.Buffer
	if err := ownerCodeCmd(context.Background(), cfg, d, []string{"code", "--json"}, &out); err != nil {
		t.Fatal(err)
	}
	var got codeJSON
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("not JSON: %q", out.String())
	}
	c, err := ownerclaim.EasyIMS.ParseCode(got.Code)
	if err != nil {
		t.Fatal(err)
	}
	if c.Address.String() != "192.0.2.10:8443" || c.Fingerprint != got.Fingerprint || got.Address != "192.0.2.10:8443" || got.Expires.IsZero() {
		t.Fatalf("code %+v, reply %+v", c, got)
	}
	// --address names another address; the plain form prints the code.
	out.Reset()
	if err := ownerCodeCmd(context.Background(), cfg, d, []string{"code", "--address", "192.0.2.77"}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "eims-owner1:") {
		t.Fatalf("plain output: %q", out.String())
	}
	for _, bad := range [][]string{nil, {"nope"}, {"code", "--x"}, {"code", "--address", "no"}} {
		if err := ownerCodeCmd(context.Background(), cfg, d, bad, &out); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
}
