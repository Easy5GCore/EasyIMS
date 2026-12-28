package backup

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

// sqlDB serves real mariadb-dump text.
type sqlDB struct {
	dbs   map[string]string
	loads int
}

func (f *sqlDB) Databases(context.Context) ([]string, error) {
	var out []string
	for d := range f.dbs {
		out = append(out, d)
	}
	return out, nil
}
func (f *sqlDB) Size(context.Context, string) (int64, error) { return 1000, nil }
func (f *sqlDB) Dump(_ context.Context, db string, _ []string, w io.Writer) error {
	_, err := io.WriteString(w, f.dbs[db])
	return err
}
func (f *sqlDB) Load(context.Context, io.Reader) error {
	f.loads++
	return fmt.Errorf("a mock restore must never load a dump")
}
func (f *sqlDB) Query(context.Context, string) (string, error) { return "3\n", nil }

// The secrets of the fixtures. None may appear in any output.
var fixtureSecrets = []string{
	"HASHSECRET-aaaa", "KI-0123456789abcdef0123456789abcdef", "OPC-fedcba9876543210fedcba9876543210", "TRUNKPW-1234", "KAMPW-5678",
	"DBPW-xyz", "FILESECRET-9999", "PJSIPPW-4242", "TOKENHASH-77", "SEALED-CIPHER-55", "NEWKI-abcdefabcdefabcdefabcdefabcdef00", "PSKVALUE-31",
	"OSPFKEY-88",
}

func easyimsDump(extraUser, trunkPW string) string {
	return "CREATE TABLE `users` (\n  `id` bigint unsigned NOT NULL AUTO_INCREMENT,\n  `username` varchar(64) NOT NULL,\n  `password_hash` varchar(255) NOT NULL,\n  `totp_secret_enc` varbinary(512) DEFAULT NULL,\n  PRIMARY KEY (`id`)\n) ENGINE=InnoDB;\n" +
		"INSERT INTO `users` VALUES (1,'admin','HASHSECRET-aaaa',NULL)" + extraUser + ";\n" +
		"CREATE TABLE `api_tokens` (\n  `id` bigint unsigned NOT NULL,\n  `name` varchar(128) NOT NULL,\n  `token_hash` binary(32) NOT NULL,\n  `permissions` json DEFAULT NULL,\n  PRIMARY KEY (`id`)\n);\n" +
		"INSERT INTO `api_tokens` VALUES (1,'ci',0x" + fmt.Sprintf("%x", "TOKENHASH-77") + ",'[\"backup.full\"]');\n" +
		"CREATE TABLE `app_settings` (\n  `name` varchar(128) NOT NULL,\n  `value` json NOT NULL,\n  `updated_at` datetime(6) NOT NULL,\n  PRIMARY KEY (`name`)\n);\n" +
		"INSERT INTO `app_settings` VALUES ('trunks','{\"trunks\":[{\"host\":\"sip.example.net\",\"password\":\"" + trunkPW + "\",\"user\":\"u\"}]}','2026-01-01 00:00:00.000000'),('network.model','{\"x\":1}','2026-01-01 00:00:00.000000');\n" +
		"CREATE TABLE `secrets` (\n  `name` varchar(128) NOT NULL,\n  `ciphertext` varbinary(8192) NOT NULL,\n  PRIMARY KEY (`name`)\n);\n" +
		"INSERT INTO `secrets` VALUES ('pyhss.config.password',0x" + fmt.Sprintf("%x", "SEALED-CIPHER-55") + ");\n" +
		"CREATE TABLE `config_revisions` (\n  `id` bigint unsigned NOT NULL,\n  `component` varchar(64) NOT NULL,\n  `path` varchar(512) NOT NULL,\n  `content` mediumtext NOT NULL,\n  `deleted` tinyint(1) NOT NULL DEFAULT 0,\n  PRIMARY KEY (`id`)\n);\n" +
		"INSERT INTO `config_revisions` VALUES (1,'pcscf','/etc/kamailio_pcscf/old.cfg','old\\n',0),(2,'pcscf','/etc/kamailio_pcscf/kamailio.cfg','modparam(\"auth_db\", \"db_url\", \"mysql://kam:DBPW-xyz@127.0.0.1/pcscf\")\\nmodparam(\"x\", \"password\", \"" + trunkPW + "\")\\nlisten=udp:192.0.2.1:5060\\n',0),(3,'pcscf','/etc/kamailio_pcscf/old.cfg','',1);\n"
}

func hssDump(ki, msisdn string) string {
	return "CREATE TABLE `auc` (\n  `auc_id` int NOT NULL AUTO_INCREMENT,\n  `ki` varchar(32) NOT NULL,\n  `opc` varchar(32) NOT NULL,\n  `amf` varchar(4) NOT NULL,\n  `imsi` varchar(18) NOT NULL,\n  PRIMARY KEY (`auc_id`)\n);\n" +
		"INSERT INTO `auc` VALUES (1,'" + ki + "','OPC-fedcba9876543210fedcba9876543210','8000','001010000000001'),(2,'KI-0123456789abcdef0123456789abcdef','OPC-fedcba9876543210fedcba9876543210','8000','001010000000002');\n" +
		"CREATE TABLE `subscriber` (\n  `subscriber_id` int NOT NULL AUTO_INCREMENT,\n  `imsi` varchar(18) NOT NULL,\n  `msisdn` varchar(18) NOT NULL,\n  PRIMARY KEY (`subscriber_id`)\n);\n" +
		"INSERT INTO `subscriber` VALUES (1,'001010000000001','" + msisdn + "'),(10,'001010000000002','15550002'),(2,'001010000000003','15550003');\n" +
		"CREATE TABLE `empty` (\n  `a` int\n);\n"
}

func testPEMs(t *testing.T) (certPEM, keyPEM string) {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{SerialNumber: big.NewInt(7), Subject: pkix.Name{CommonName: "ims.example.net"}, NotBefore: time.Now(), NotAfter: time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC),
		DNSNames: []string{"ims.example.net"}, IPAddresses: []net.IP{net.ParseIP("192.0.2.10")}}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &k.PublicKey, k)
	if err != nil {
		t.Fatal(err)
	}
	kb, _ := x509.MarshalPKCS8PrivateKey(k)
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})), string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kb}))
}

type mockEnv struct {
	e     *Engine
	db    *sqlDB
	root  string
	pass  string
	name  string
	stage string
	kek   *fakeKEK
}

func newMockEnv(t *testing.T) *mockEnv {
	t.Helper()
	root := t.TempDir()
	pass := randHex(16)
	cert, key := testPEMs(t)
	write(t, root+"/etc/hostname", "ims-test\n")
	write(t, root+"/etc/machine-id", "0123456789abcdef\n")
	write(t, root+"/etc/easyims/easyims.yaml", "listen: backup-host\n")
	write(t, root+"/etc/easyims/extra.conf", "name=x\nsecret=FILESECRET-9999\nmode=a\n")
	write(t, root+"/etc/easyims/pjsip.conf", "[trunk]\ntype=auth\npassword=PJSIPPW-4242\nusername=u\n")
	write(t, root+"/etc/easyims/frr.conf", "key chain K\n key 1\n  key-string OSPFKEY-88\n")
	write(t, root+"/var/lib/easyims/tls/server.pem", cert+key)
	write(t, root+"/var/lib/easyims/tls/server.key", key)
	write(t, root+"/var/lib/easyims/data.bin", "bin\x00ary\xff")
	write(t, root+"/var/lib/easyims/net/tx.json", "net v1\n")
	write(t, root+"/var/lib/vectorcore-smsc/smsc.db", "smsc v1")
	write(t, root+"/var/lib/asterisk-voicemail/spool/1.wav", "wav1")
	write(t, root+"/var/lib/asterisk-voicemail/spool/2.wav", "wav2")
	db := &sqlDB{dbs: map[string]string{"easyims": easyimsDump("", "TRUNKPW-1234"), "ims_hss_db": hssDump("KI-0123456789abcdef0123456789abcdef", "15550001")}}
	kek := &fakeKEK{b: []byte(randHex(32))}
	e := &Engine{Dir: filepath.Join(root, "backups"), Root: root, DB: db, Units: &fakeUnits{}, KEK: kek, Version: "1.0.0", RAMDir: t.TempDir()}
	if err := e.Init(); err != nil {
		t.Fatal(err)
	}
	info, err := e.Create(context.Background(), CreateOptions{Passphrase: pass, CreatedBy: "admin"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return &mockEnv{e: e, db: db, root: root, pass: pass, name: info.Name, kek: kek}
}

func (m *mockEnv) inspect(t *testing.T) string {
	t.Helper()
	ins, err := m.e.Inspect(context.Background(), "", m.name, m.pass)
	if err != nil {
		t.Fatal(err)
	}
	m.stage = ins.Stage
	return ins.Stage
}

func byID(items *agentapi.MockItems) map[string]agentapi.MockItem {
	out := map[string]agentapi.MockItem{}
	for _, it := range items.Items {
		out[it.ID] = it
	}
	return out
}

func TestItemsStatusesAndRendering(t *testing.T) {
	m := newMockEnv(t)
	ctx := context.Background()
	// Now change the host: a file, a new file, a removed-from-backup table row set, a key.
	write(t, m.root+"/etc/easyims/extra.conf", "name=x\nsecret=NEWSECRET-1\nmode=b\n")
	write(t, m.root+"/etc/easyims/only-here.conf", "here\n")
	_ = os.Remove(m.root + "/var/lib/vectorcore-smsc/smsc.db")
	write(t, m.root+"/etc/easyims/easyims.yaml", "listen: this-host\n")
	if err := os.Remove(m.root + "/etc/easyims/pjsip.conf"); err != nil {
		t.Fatal(err)
	}
	write(t, m.root+"/var/lib/asterisk-voicemail/spool/2.wav", "wav2-changed")
	write(t, m.root+"/var/lib/asterisk-voicemail/spool/3.wav", "host only")
	m.db.dbs["easyims"] = easyimsDump(",(2,'bob','HASHSECRET-aaaa',NULL)", "TRUNKPW-1234")
	m.db.dbs["ims_hss_db"] = hssDump("NEWKI-abcdefabcdefabcdefabcdefabcdef00", "15559999")
	m.db.dbs["scscf"] = "CREATE TABLE `x` (\n `a` int\n);\nINSERT INTO `x` VALUES (1);\n"
	m.kek.b = []byte(randHex(32))
	stage := m.inspect(t)

	items, err := m.e.Items(ctx, stage)
	if err != nil {
		t.Fatal(err)
	}
	if m.db.loads != 0 {
		t.Fatal("a dump was loaded")
	}
	ids := byID(items)
	want := map[string]string{
		"f:/etc/easyims/extra.conf":                  StatusChanged,
		"f:/etc/easyims/pjsip.conf":                  StatusAdded,
		"f:/etc/easyims/only-here.conf":              StatusKept,
		"f:/etc/easyims/easyims.yaml":                StatusKept, // a restore keeps this host's own
		"f:/etc/easyims/frr.conf":                    StatusUnchanged,
		"f:/var/lib/easyims/data.bin":                StatusUnchanged,
		"dir:/var/lib/asterisk-voicemail/spool":      StatusChanged,
		"sq:/var/lib/vectorcore-smsc/smsc.db":        StatusAdded,
		"secret:kek":                                 StatusChanged,
		"db:easyims.users":                           StatusChanged,
		"db:easyims.api_tokens":                      StatusUnchanged,
		"db:easyims.app_settings":                    StatusUnchanged,
		"db:ims_hss_db.auc":                          StatusChanged,
		"db:ims_hss_db.subscriber":                   StatusChanged,
		"db:scscf":                                   StatusKept,
		"cfg:pcscf:/etc/kamailio_pcscf/kamailio.cfg": StatusUnchanged,
	}
	for id, st := range want {
		got, ok := ids[id]
		if !ok || got.Status != st {
			t.Errorf("%s: %+v, want %s", id, got, st)
		}
	}
	if _, ok := ids["db:ims_hss_db.empty"]; ok {
		t.Error("an empty table is listed")
	}
	if _, ok := ids["cfg:pcscf:/etc/kamailio_pcscf/old.cfg"]; ok {
		t.Error("a deleted configuration file is listed")
	}
	if ids["f:/var/lib/easyims/data.bin"].Diffable {
		t.Error("binary file is diffable")
	}
	if g := ids["db:ims_hss_db.subscriber"]; !strings.Contains(g.Summary, "Backup: 3, now: 3") || !strings.Contains(g.Summary, "1 changed") {
		t.Errorf("summary %q", g.Summary)
	}
	if g := ids["db:easyims.users"]; !strings.Contains(g.Summary, "Backup: 1, now: 2") || !strings.Contains(g.Summary, "1 only now") {
		t.Errorf("summary %q", g.Summary)
	}
	// Sorted: changed, added and removed, then kept, then unchanged.
	last := -1
	for _, it := range items.Items {
		r := statusRank(it.Status)
		if r < last {
			t.Fatalf("not sorted at %s", it.ID)
		}
		last = r
	}

	// Rows are sorted by primary key (numeric: 2 before 10) and rendered col=value.
	d, err := m.e.Item(ctx, stage, "db:ims_hss_db.subscriber")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(d.Backup, "subscriber_id=1 imsi=001010000000001 msisdn=15550001\nsubscriber_id=2 imsi=001010000000003 msisdn=15550003\nsubscriber_id=10 ") ||
		!strings.Contains(d.Current, "msisdn=15559999") || d.Language != "text" {
		t.Fatalf("subscriber diff:\n%s\n---\n%s", d.Backup, d.Current)
	}
	// A masked column: changed key shows as a different placeholder, equal one as equal.
	d, _ = m.e.Item(ctx, stage, "db:ims_hss_db.auc")
	lb, lc := strings.Split(d.Backup, "\n"), strings.Split(d.Current, "\n")
	if !d.Masked || !strings.Contains(lb[1], "ki=«secret ") || lb[1] == lc[1] || lb[2] != lc[2] {
		t.Fatalf("auc:\n%s\n---\n%s", d.Backup, d.Current)
	}
	// network.model is left out of the settings.
	d, _ = m.e.Item(ctx, stage, "db:easyims.app_settings")
	if strings.Contains(d.Backup, "network.model") || !strings.Contains(d.Backup, "## trunks") || !d.Masked {
		t.Fatalf("settings:\n%s", d.Backup)
	}
	// File: masked, with the secret equal-or-different.
	d, _ = m.e.Item(ctx, stage, "f:/etc/easyims/extra.conf")
	if !d.Masked || !strings.Contains(d.Backup, "mode=a") || !strings.Contains(d.Current, "mode=b") || !strings.Contains(d.Backup, "secret=«secret ") {
		t.Fatalf("extra.conf:\n%s\n---\n%s", d.Backup, d.Current)
	}
	// Configuration file from the revision history.
	d, _ = m.e.Item(ctx, stage, "cfg:pcscf:/etc/kamailio_pcscf/kamailio.cfg")
	if !strings.Contains(d.Backup, "listen=udp:192.0.2.1:5060") || !d.Masked {
		t.Fatalf("cfg:\n%s", d.Backup)
	}
	// Binary: summary on both sides.
	d, _ = m.e.Item(ctx, stage, "f:/var/lib/easyims/data.bin")
	if !strings.Contains(d.Backup, "sha256: ") || !strings.Contains(d.Current, "sha256: ") || d.Note == "" {
		t.Fatalf("binary: %+v", d)
	}
	// The certificate and key file.
	d, _ = m.e.Item(ctx, stage, "f:/var/lib/easyims/tls/server.pem")
	if !strings.Contains(d.Backup, "subject: CN=ims.example.net") || !strings.Contains(d.Backup, "192.0.2.10, ims.example.net") ||
		!strings.Contains(d.Backup, "not after: 2030-01-02T03:04:05Z") || !strings.Contains(d.Backup, "spki sha256: ") || !strings.Contains(d.Backup, "key file (PRIVATE KEY), public half spki sha256 ") {
		t.Fatalf("pem:\n%s", d.Backup)
	}
	if got := ids["f:/var/lib/easyims/tls/server.key"]; got.Group != GroupSecrets {
		t.Errorf("key file group %q", got.Group)
	}
	if _, err := m.e.Item(ctx, stage, "f:/nope"); err == nil {
		t.Error("unknown item")
	}

	// No secret of the fixtures appears in anything returned.
	var all strings.Builder
	b, _ := json.Marshal(items)
	all.Write(b)
	for id := range ids {
		d, err := m.e.Item(ctx, stage, id)
		if err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		b, _ := json.Marshal(d)
		all.Write(b)
	}
	for _, s := range append(fixtureSecrets, strings.TrimSpace(string(m.kek.b)), "NEWSECRET-1") {
		if strings.Contains(all.String(), s) {
			t.Errorf("secret %q is in the output", s)
		}
	}
	if strings.Contains(all.String(), "PRIVATE KEY-----") || strings.Contains(all.String(), "MIGHAgEA") {
		t.Error("private key material in the output")
	}
	if !strings.Contains(all.String(), "«secret ") {
		t.Error("no placeholders at all")
	}
	// The stage's key is in memory only; a second listing gives the same placeholders.
	items2, _ := m.e.Items(ctx, stage)
	if len(items2.Items) != len(items.Items) {
		t.Error("items differ between listings")
	}
	// Nothing is left on disk from the live dump (it is parsed as it streams).
	filepath.WalkDir(m.e.dir("staging"), func(p string, d os.DirEntry, _ error) error {
		if !d.IsDir() && strings.Contains(p, "current") {
			t.Errorf("temporary file %s", p)
		}
		return nil
	})
}

func TestItemsTruncationAndBudget(t *testing.T) {
	m := newMockEnv(t)
	ctx := context.Background()
	big := strings.Repeat("line of text that repeats\n", 80000) // 2 MB
	write(t, m.root+"/etc/easyims/big.conf", big)
	// A table with many rows.
	var sb strings.Builder
	sb.WriteString("CREATE TABLE `t` (\n `id` int NOT NULL,\n `v` varchar(100),\n PRIMARY KEY (`id`)\n);\n")
	for chunk := 0; chunk < 40; chunk++ {
		sb.WriteString("INSERT INTO `t` VALUES ")
		for i := 0; i < 1000; i++ {
			if i > 0 {
				sb.WriteByte(',')
			}
			fmt.Fprintf(&sb, "(%d,'row %d xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx')", chunk*1000+i, chunk*1000+i)
		}
		sb.WriteString(";\n")
	}
	m.db.dbs["easyims"] += sb.String()
	// Create the backup again so that it holds the big file and table.
	info, err := m.e.Create(ctx, CreateOptions{Passphrase: m.pass}, nil)
	if err != nil {
		t.Fatal(err)
	}
	m.name = info.Name
	write(t, m.root+"/etc/easyims/big.conf", big+"more\n")
	stage := m.inspect(t)
	if _, err := m.e.Items(ctx, stage); err != nil {
		t.Fatal(err)
	}
	d, err := m.e.Item(ctx, stage, "f:/etc/easyims/big.conf")
	if err != nil {
		t.Fatal(err)
	}
	if !d.Truncated || len(d.Backup) > ItemTextCap || len(d.Current) > ItemTextCap || !strings.HasSuffix(d.Backup, "\n") {
		t.Fatalf("file: truncated %v, %d/%d bytes", d.Truncated, len(d.Backup), len(d.Current))
	}
	d, err = m.e.Item(ctx, stage, "db:easyims.t")
	if err != nil {
		t.Fatal(err)
	}
	if !d.Truncated || len(d.Backup) > ItemTextCap || !strings.Contains(d.Backup, "# easyims.t: 40000 rows") {
		t.Fatalf("table: truncated %v, %d bytes", d.Truncated, len(d.Backup))
	}
	// The text of a database item is rendered again when the cache budget is gone.
	st, _ := m.e.getStage(stage)
	st.itemsMu.Lock()
	for _, it := range st.items.items {
		if it.db != "" {
			it.cur, it.bak, it.rendered = "", "", false
		}
	}
	st.itemsMu.Unlock()
	d2, err := m.e.Item(ctx, stage, "db:easyims.t")
	if err != nil || d2.Backup != d.Backup || d2.Current != d.Current {
		t.Fatalf("re-rendered differs: %v", err)
	}
}

func TestItemsExpiredStage(t *testing.T) {
	m := newMockEnv(t)
	if _, err := m.e.Items(context.Background(), "nope"); err == nil {
		t.Fatal("no error")
	}
	if _, err := m.e.Item(context.Background(), "nope", "x"); err == nil {
		t.Fatal("no error")
	}
}
