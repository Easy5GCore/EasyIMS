package backup

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/backupfmt"
)

// fakeDB keeps each database as one string; the app_settings of the
// easyims database are a map inside it.
type fakeDB struct {
	mu       sync.Mutex
	dbs      map[string]string
	settings map[string]string
	queries  []string
}

func (f *fakeDB) Databases(context.Context) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for d := range f.dbs {
		out = append(out, d)
	}
	return append(out, "mysql"), nil
}

func (f *fakeDB) Size(context.Context, string) (int64, error) { return 1000, nil }

func (f *fakeDB) Dump(_ context.Context, db string, schemaOnly []string, w io.Writer) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	content := f.dbs[db]
	if db == "easyims" {
		content += "|network.model=" + f.settings["network.model"]
	}
	_, err := fmt.Fprintf(w, "DB %s\n%s\nSCHEMA-ONLY %s\n", db, content, strings.Join(schemaOnly, ","))
	return err
}

func (f *fakeDB) Load(_ context.Context, r io.Reader) error {
	b, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	lines := strings.SplitN(string(b), "\n", 3)
	db := strings.TrimPrefix(lines[0], "DB ")
	f.mu.Lock()
	defer f.mu.Unlock()
	content := lines[1]
	if db == "easyims" {
		c, model, _ := strings.Cut(content, "|network.model=")
		content = c
		f.settings["network.model"] = model
	}
	f.dbs[db] = content
	return nil
}

var settingRe = regexp.MustCompile(`WHERE name = '([a-z.]+)'`)

func (f *fakeDB) Query(_ context.Context, sql string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queries = append(f.queries, sql)
	switch {
	case strings.HasPrefix(sql, "SELECT HEX(value)"):
		return hex.EncodeToString([]byte(f.settings[settingRe.FindStringSubmatch(sql)[1]])), nil
	case strings.HasPrefix(sql, "SELECT COUNT(*)"):
		return "3\n", nil
	}
	// The fix-up after a restore: apply it to the settings map.
	for _, stmt := range strings.Split(sql, "\n") {
		if m := regexp.MustCompile(`UNHEX\('([0-9a-f]*)'\).*`).FindStringSubmatch(stmt); m != nil {
			v, _ := hex.DecodeString(m[1])
			switch {
			case strings.Contains(stmt, "'network.restored'"):
				f.settings["network.restored"] = string(v)
			case strings.Contains(stmt, "'network.model'"):
				f.settings["network.model"] = string(v)
			}
		}
	}
	return "", nil
}

type fakeUnits struct {
	mu     sync.Mutex
	active []string
	log    []string
}

func (u *fakeUnits) Active(context.Context, []string) ([]string, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	return slices.Clone(u.active), nil
}

func (u *fakeUnits) Stop(_ context.Context, unit string) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.log = append(u.log, "stop "+unit)
	return nil
}

func (u *fakeUnits) Start(_ context.Context, unit string) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.log = append(u.log, "start "+unit)
	return nil
}

type fakeKEK struct{ b []byte }

func (k *fakeKEK) Read(context.Context) ([]byte, error) { return slices.Clone(k.b), nil }
func (k *fakeKEK) Write(_ context.Context, b []byte) error {
	if err := CheckKEK(b); err != nil {
		return err
	}
	k.b = slices.Clone(b)
	return nil
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func write(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o640); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestCreateInspectRestore(t *testing.T) {
	root := t.TempDir()
	pass := randHex(16)
	kek := randHex(32)
	write(t, root+"/etc/hostname", "ims-test\n")
	write(t, root+"/etc/machine-id", "0123456789abcdef\n")
	write(t, root+"/etc/easyims/easyims.yaml", "listen: backup-host\n")
	write(t, root+"/etc/easyims/firewall.nft", "backup firewall\n")
	write(t, root+"/etc/easyims/credentials/easyims-kek.cred", "sealed")
	write(t, root+"/etc/easyims/extra.conf", "v1\n")
	write(t, root+"/var/lib/easyims/tls/cert.pem", "cert v1\n")
	write(t, root+"/var/lib/easyims/build/big", "build output\n")
	write(t, root+"/var/lib/easyims/net/tx.json", "backup net\n")
	write(t, root+"/var/lib/private/easyims-mmtel/ut.pem", "ut v1\n")
	if err := os.Symlink("private/easyims-mmtel", root+"/var/lib/easyims-mmtel"); err != nil {
		t.Fatal(err)
	}
	write(t, root+"/var/lib/vectorcore-smsc/smsc.db", "smsc v1")
	write(t, root+"/var/lib/vectorcore-smsc/smsc.db-wal", "smsc wal v1")
	write(t, root+"/var/lib/asterisk/astdb.sqlite3", "astdb v1")

	db := &fakeDB{dbs: map[string]string{"easyims": "users v1", "ims_hss_db": "subs v1", "pcscf": "p v1"},
		settings: map[string]string{"network.model": `{"a": 1}`}}
	units := &fakeUnits{active: []string{"kamailio-pcscf.service", "easyims-api.service", "pyhss-api.service"}}
	k := &fakeKEK{b: []byte(kek)}
	e := &Engine{Dir: filepath.Join(root, "backups"), Root: root, DB: db, Units: units, KEK: k, Version: "1.0.0", RAMDir: t.TempDir()}
	if err := e.Init(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	var stages []string
	info, err := e.Create(ctx, CreateOptions{Passphrase: pass, CreatedBy: "admin"}, func(p agentapi.BackupProgress) { stages = append(stages, p.Stage) })
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(info.Name, "easyims-ims-test-") || info.Kind != backupfmt.KindFull || info.Counts["subscribers"] != 3 || info.SHA256 == "" {
		t.Fatalf("info %+v", info)
	}
	if !slices.Contains(stages, "databases") || !slices.Contains(stages, "archive") {
		t.Fatalf("stages %v", stages)
	}
	raw, _ := os.ReadFile(filepath.Join(e.Dir, info.Name))
	if bytes.Contains(raw, []byte(kek)) || bytes.Contains(raw, []byte("subs v1")) {
		t.Fatal("plaintext in the backup file")
	}
	// Nothing in clear is left in the work area.
	if ents, _ := os.ReadDir(e.dir("work")); len(ents) != 0 {
		t.Fatalf("work area not cleaned: %v", ents)
	}
	list, _ := e.List()
	if len(list) != 1 || list[0].Name != info.Name || list[0].CreatedBy != "admin" {
		t.Fatalf("list %+v", list)
	}

	// The archive holds what it should.
	f, _ := os.Open(filepath.Join(e.Dir, info.Name))
	r, err := backupfmt.Open(f, pass)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for {
		en, err := r.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(en.Body)
		got[en.Header.Name] = string(b)
	}
	f.Close()
	if got[kekEntry] != kek || !strings.Contains(got["databases/easyims.sql"], "SCHEMA-ONLY sessions,trace_messages") ||
		got["files/var/lib/easyims-mmtel/ut.pem"] != "ut v1\n" || got["sqlite/var/lib/vectorcore-smsc/smsc.db-wal"] != "smsc wal v1" {
		t.Fatalf("archive %v", keys(got))
	}
	for n := range got {
		if strings.Contains(n, "credentials") || strings.Contains(n, "/build") {
			t.Fatalf("%s should not be backed up", n)
		}
	}

	// Inspect.
	if _, err := e.Inspect(ctx, "", info.Name, "wrong passphrase!"); !errors.Is(err, backupfmt.ErrPassphrase) {
		t.Fatalf("wrong passphrase: %v", err)
	}
	ins, err := e.Inspect(ctx, "", info.Name, pass)
	if err != nil {
		t.Fatal(err)
	}
	if !ins.Host.SameHostname || ins.Manifest.Counts["databases"] != 3 {
		t.Fatalf("inspection %+v", ins)
	}
	// A closed preview drops its staged copy at once.
	if err := e.DiscardStage(ins.Stage); err != nil {
		t.Fatal(err)
	}

	// A backup made to an age public key opens with the identity only.
	identity, pub, err := backupfmt.GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Create(ctx, CreateOptions{Passphrase: pass, Recipient: pub}, nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("both a passphrase and a key: %v", err)
	}
	keyed, err := e.Create(ctx, CreateOptions{Recipient: pub, CreatedBy: "schedule"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Inspect(ctx, "", keyed.Name, pass); !errors.Is(err, backupfmt.ErrPassphrase) {
		t.Fatalf("passphrase on a key backup: %v", err)
	}
	kins, err := e.Inspect(ctx, "", keyed.Name, identity)
	if err != nil {
		t.Fatal(err)
	}
	if kins.Manifest.CreatedBy != "schedule" || kins.Manifest.Counts["databases"] != 3 {
		t.Fatalf("inspection %+v", kins)
	}
	if err := e.DiscardStage(kins.Stage); err != nil {
		t.Fatal(err)
	}
	if err := e.Delete(keyed.Name); err != nil {
		t.Fatal(err)
	}
	if _, err := e.getStage(ins.Stage); !errors.Is(err, ErrNotFound) {
		t.Fatalf("discarded stage still there: %v", err)
	}
	if left, _ := os.ReadDir(e.dir("staging")); len(left) != 0 {
		t.Fatalf("staging not emptied: %d entries", len(left))
	}
	if err := e.DiscardStage(ins.Stage); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second discard: %v", err)
	}
	if ins, err = e.Inspect(ctx, "", info.Name, pass); err != nil {
		t.Fatal(err)
	}

	// The host changes after the backup.
	write(t, root+"/etc/easyims/extra.conf", "v2\n")
	write(t, root+"/etc/easyims/easyims.yaml", "listen: this-host\n")
	write(t, root+"/var/lib/easyims/net/tx.json", "host net\n")
	write(t, root+"/var/lib/private/easyims-mmtel/ut.pem", "ut v2\n")
	write(t, root+"/var/lib/vectorcore-smsc/smsc.db", "smsc v2")
	write(t, root+"/var/lib/vectorcore-smsc/smsc.db-shm", "shm")
	db.dbs["ims_hss_db"] = "subs v2"
	db.settings["network.model"] = `{"a": 2}`
	k.b = []byte(randHex(32))

	if _, err := e.StartRestore(agentapi.RestoreStartRequest{Stage: ins.Stage, Passphrase: pass, ConfirmHostname: "other", Actor: "admin"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("wrong host name: %v", err)
	}
	started, err := e.StartRestore(agentapi.RestoreStartRequest{Stage: ins.Stage, Passphrase: pass, ConfirmHostname: "ims-test", Actor: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	var st *agentapi.RestoreStatus
	for i := 0; i < 600; i++ {
		st, _ = e.Status()
		if st != nil && st.State != agentapi.RestoreRunning {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if st == nil || st.State != agentapi.RestoreAwaitingDeploy {
		t.Fatalf("restore status %+v", st)
	}
	if !CheckToken(st, started.Token) || CheckToken(st, "nope") {
		t.Fatal("token check")
	}
	if !strings.HasSuffix(st.SafetyCopy, "-pre-restore.easyims-backup") || !st.NetworkPending {
		t.Fatalf("status %+v", st)
	}
	// Restored.
	if read(t, root+"/etc/easyims/extra.conf") != "v1\n" || read(t, root+"/var/lib/private/easyims-mmtel/ut.pem") != "ut v1\n" ||
		read(t, root+"/var/lib/vectorcore-smsc/smsc.db") != "smsc v1" || db.dbs["ims_hss_db"] != "subs v1" || string(k.b) != kek {
		t.Fatal("not restored")
	}
	if _, err := os.Stat(root + "/var/lib/vectorcore-smsc/smsc.db-shm"); err == nil {
		t.Fatal("stale shm left")
	}
	// Kept from this host.
	if read(t, root+"/etc/easyims/easyims.yaml") != "listen: this-host\n" || read(t, root+"/var/lib/easyims/net/tx.json") != "host net\n" ||
		read(t, root+"/etc/easyims/credentials/easyims-kek.cred") != "sealed" {
		t.Fatal("host-bound files were replaced")
	}
	if db.settings["network.model"] != `{"a": 2}` || !strings.Contains(db.settings["network.restored"], `"model":{"a":1}`) {
		t.Fatalf("network settings %v", db.settings)
	}
	wantUnits := []string{"stop easyims-api.service", "stop kamailio-pcscf.service", "stop pyhss-api.service",
		"start kamailio-pcscf.service", "start pyhss-api.service", "start easyims-api.service"}
	if !slices.Equal(units.log, wantUnits) {
		t.Fatalf("units %v", units.log)
	}
	if _, err := e.getStage(ins.Stage); err == nil {
		t.Fatal("stage kept after the restore")
	}

	// easyims-api reports the deployment.
	if _, err := e.Report(agentapi.RestoreReport{ID: st.ID, State: agentapi.RestoreDeploying, DeployJobID: 7}); err != nil {
		t.Fatal(err)
	}
	st, err = e.Report(agentapi.RestoreReport{ID: st.ID, State: agentapi.RestoreDone, Detail: "deployed"})
	if err != nil || st.State != agentapi.RestoreDone || st.DeployJobID != 7 || st.Finished == nil {
		t.Fatalf("report %+v %v", st, err)
	}

	// Pruning keeps safety copies apart.
	for i := 0; i < 2; i++ {
		e.Now = func() time.Time { return time.Now().Add(time.Duration(i+1) * time.Hour) }
		if _, err := e.Create(ctx, CreateOptions{Passphrase: pass}, nil); err != nil {
			t.Fatal(err)
		}
	}
	removed, err := e.Prune(backupfmt.KindFull, 1)
	if err != nil || len(removed) != 2 {
		t.Fatalf("pruned %v %v", removed, err)
	}
	list, _ = e.List()
	if len(list) != 2 || list[1].Label != "pre-restore" {
		t.Fatalf("after prune %+v", list)
	}
}

func keys(m map[string]string) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func TestUploadAndStore(t *testing.T) {
	e := &Engine{Dir: t.TempDir()}
	if err := e.Init(); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Upload(strings.NewReader(strings.Repeat("x", 100)), 10); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("limit: %v", err)
	}
	up, err := e.Upload(strings.NewReader("age-encryption.org/v1\nhello"), 1000)
	if err != nil {
		t.Fatal(err)
	}
	f, err := e.Open("", up.ID)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	if _, err := e.Open("", "../../etc/passwd"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad id: %v", err)
	}
	if _, err := e.Open("../x.easyims-backup", ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad name: %v", err)
	}
	name := backupfmt.FileName(backupfmt.KindSubscribers, "h", time.Now())
	if _, err := e.Store(agentapi.BackupInfo{Name: name}, strings.NewReader("plain text"), 1<<20); !errors.Is(err, ErrInvalid) {
		t.Fatalf("plaintext stored: %v", err)
	}
	info, err := e.Store(agentapi.BackupInfo{Name: name, Counts: map[string]int{"subscribers": 2}}, strings.NewReader("age-encryption.org/v1\nxx"), 1<<20)
	if err != nil || info.Kind != backupfmt.KindSubscribers || info.Size != 24 {
		t.Fatalf("store %+v %v", info, err)
	}
	if _, err := e.Store(agentapi.BackupInfo{Name: backupfmt.FileName(backupfmt.KindFull, "h", time.Now())}, strings.NewReader("age-encryption.org/v1\n"), 1<<20); !errors.Is(err, ErrInvalid) {
		t.Fatalf("full backup stored from outside: %v", err)
	}
	if err := e.Delete(name); err != nil {
		t.Fatal(err)
	}
	// The sweeper removes uploads nobody used for uploadTTL.
	old := time.Now().Add(-uploadTTL - time.Minute)
	if err := os.Chtimes(e.dir("uploads")+"/"+up.ID+".upload", old, old); err != nil {
		t.Fatal(err)
	}
	fresh, err := e.Upload(strings.NewReader("age-encryption.org/v1\nfresh"), 1000)
	if err != nil {
		t.Fatal(err)
	}
	e.Sweep()
	if _, err := e.Open("", up.ID); err == nil {
		t.Fatal("old upload survived the sweep")
	}
	if err := e.DeleteUpload(fresh.ID); err != nil {
		t.Fatalf("fresh upload swept: %v", err)
	}
}
