package configengine

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"

	"github.com/paulmataruso/easyims/internal/audit"
)

func testKnown(m map[string]string) *knownSecrets {
	ks := &knownSecrets{names: map[string]string{}, byValue: map[string]string{}}
	for n, v := range m {
		ks.names[n] = v
		ks.addValue(n, v)
	}
	ks.rebuild()
	return ks
}

func TestSearchable(t *testing.T) {
	for v, want := range map[string]bool{"Zq9xKp2LmN4w": true, "password": false, "notmyrealpassword": false,
		"1234567890": false, "abc-def-ghi-jkl": true, "short1A": false, "«secret:a.b»xyz12": false} {
		if searchable(v) != want {
			t.Errorf("searchable(%q) = %v", v, !want)
		}
	}
}

// By value: known values become placeholders anywhere, in text and inside
// JSON strings; placeholders already there are left alone; the copy of a
// secret takes its source's (shorter) name.
func TestReplaceValues(t *testing.T) {
	const a, b = "Zq9-aaaa-1111", `Zq9"bbbb<2222`
	ks := testKnown(map[string]string{"pyhss.config.provisioning_key": a, "mmtel.mmtel.hss_provisioning_key": a, "x.y.pw": b})
	in := `key ` + a + ` and «secret:pyhss.config.provisioning_key» json {"v":"` + strings.Trim(mustJSON(b), `"`) + `"} raw ` + b
	out, n := ks.replaceValues(in)
	if strings.Contains(out, "Zq9") || n != 3 {
		t.Fatalf("got %d replacements: %s", n, out)
	}
	if strings.Contains(out, "mmtel.mmtel.hss_provisioning_key") || strings.Count(out, "«secret:pyhss.config.provisioning_key»") != 2 {
		t.Errorf("the copy should be named after its source: %s", out)
	}
	if ks.count(out) != 0 {
		t.Error("count after replace")
	}
}

func mustJSON(v string) string { b, _ := json.Marshal(v); return string(b) }

// By key, then by value: a value under a key an older rule missed
// (mmtel.yaml's hss_key) gets the name of the secret that holds it; a
// value the store lacks is kept under the placeholder's name; a value
// under a name the store has (an older value of that secret) takes that
// name and is not kept.
func TestScrubContent(t *testing.T) {
	const key, old, unknown = "Zq9-hsskey-0001", "Zq9-oldpw-0002", "Zq9-unknown-0003"
	s := &scrubber{e: &Engine{}, dryRun: true, ks: testKnown(map[string]string{
		"pyhss.config.provisioning_key": key, "mmtel.mmtel.password": "Zq9-newpw-0004"})}
	c := "database:\n  password: " + old + "\nut:\n  hss_key: " + key + "\nlegacy:\n  db_password: " + unknown + "\n# copied " + key + "\n"
	out, n, err := s.content(context.Background(), "mmtel", "/etc/easyims-mmtel/mmtel.yaml", c)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "Zq9") {
		t.Fatalf("values left: %s", out)
	}
	for _, want := range []string{"password: «secret:mmtel.mmtel.password»", "hss_key: «secret:pyhss.config.provisioning_key»",
		"db_password: «secret:mmtel.mmtel.db_password»", "# copied «secret:pyhss.config.provisioning_key»"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	if n != 4 || s.kept != 1 {
		t.Errorf("masked %d, kept %d; want 4, 1", n, s.kept)
	}
	if s.ks.names["mmtel.mmtel.db_password"] != unknown {
		t.Error("the unknown value is kept under its placeholder's name")
	}
	if _, ok := s.ks.byValue[old]; ok {
		t.Error("an older value of a stored secret must not be kept")
	}
}

// TestScrubHistoryDB runs the scrub against a database (EASYIMS_TEST_DB):
// every history table loses its secret values, revisions keep a matching
// sha256, the run is audited with counts only, and it runs once per rules
// version.
func TestScrubHistoryDB(t *testing.T) {
	env := newRollbackEnv(t)
	e, ctx := env.e, context.Background()
	db := e.db
	const key, pw, gone = "Zq9-scrubkey-A1", "Zq9-scrubpw-B2", "Zq9-scrubold-C3"
	if _, err := e.secrets.Put(ctx, "pyhss.config.provisioning_key", key, "test"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.secrets.Put(ctx, "mmtel.mmtel.password", pw, "test"); err != nil {
		t.Fatal(err)
	}
	mustExec := func(q string, args ...any) sql.Result {
		t.Helper()
		r, err := db.ExecContext(ctx, q, args...)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	content := "database:\n  password: " + pw + "\nut:\n  hss_key: " + key + "\n  legacy_db_password: " + gone + "\n"
	r := mustExec(`INSERT INTO config_revisions (component, path, content, sha256, raw_sha256, source) VALUES (?,?,?,?,'', 'external')`,
		env.comp, env.main, content, shaOf(content))
	revID, _ := r.LastInsertId()
	r = mustExec(`INSERT INTO jobs (kind, status, input, error) VALUES ('test', 'succeeded', ?, ?)`, `{"note":"`+key+`"}`, "failed with "+pw)
	jobID, _ := r.LastInsertId()
	mustExec(`INSERT INTO job_files (job_id, seq, ts, component, path, action, before_content, after_content) VALUES (?, 0, NOW(6), 'mmtel', '/etc/easyims-mmtel/mmtel.yaml', 'modified', ?, ?)`,
		jobID, content, "x: 1\n")
	mustExec(`INSERT INTO job_events (job_id, seq, ts, kind, level, message, body) VALUES (?, 0, NOW(6), 'info', 'info', ?, ?)`,
		jobID, "output "+key, `{"output":"`+pw+`"}`)
	files, _ := json.Marshal([]map[string]any{{"path": "/etc/easyims-mmtel/mmtel.yaml", "component": "mmtel", "exists": true, "content": content, "mode": 416}})
	r = mustExec(`INSERT INTO site_versions (source, actor_name, summary, site, files, units) VALUES ('ims_deploy', 'test', 'test', '{}', ?, '[]')`, string(files))
	svID, _ := r.LastInsertId()
	_ = audit.New(db).Write(ctx, audit.Entry{Actor: audit.SystemActor, Action: "test.secret", Result: audit.ResultSuccess, Error: "leaked " + key})

	dry, err := e.ScrubHistory(ctx, true, "test", audit.SystemActor)
	if err != nil {
		t.Fatal(err)
	}
	if dry.ValuesMasked < 8 || dry.AuditRecords < 1 {
		t.Errorf("dry run: %+v", dry)
	}
	var still string
	_ = db.QueryRowContext(ctx, `SELECT content FROM config_revisions WHERE id = ?`, revID).Scan(&still)
	if still != content {
		t.Fatal("a dry run changed a revision")
	}

	rep, err := e.ScrubHistory(ctx, false, "test", audit.SystemActor)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Remaining != 0 || rep.Kept < 1 || rep.AuditRecords < 1 {
		t.Errorf("report: %+v", rep)
	}
	var got, sha string
	_ = db.QueryRowContext(ctx, `SELECT content, sha256 FROM config_revisions WHERE id = ?`, revID).Scan(&got, &sha)
	if strings.Contains(got, "Zq9") || sha != shaOf(got) || !strings.Contains(got, "hss_key: «secret:pyhss.config.provisioning_key»") {
		t.Errorf("revision: %s (sha ok %v)", got, sha == shaOf(got))
	}
	for _, q := range []string{
		`SELECT CONCAT_WS(' ', before_content, after_content) FROM job_files WHERE job_id = ?`,
		`SELECT CONCAT_WS(' ', message, CAST(body AS CHAR)) FROM job_events WHERE job_id = ?`,
		`SELECT CONCAT_WS(' ', CAST(input AS CHAR), error) FROM jobs WHERE id = ?`,
	} {
		var v string
		_ = db.QueryRowContext(ctx, q, jobID).Scan(&v)
		if strings.Contains(v, "Zq9") {
			t.Errorf("%s: %s", q, v)
		}
	}
	var sv string
	_ = db.QueryRowContext(ctx, `SELECT files FROM site_versions WHERE id = ?`, svID).Scan(&sv)
	if strings.Contains(sv, "Zq9") {
		t.Errorf("site version: %s", sv)
	}
	// Kept under the name the first revision holding it gives it.
	if v, err := e.secrets.Get(ctx, env.comp+".main.legacy_db_password"); err != nil || v != gone {
		t.Error("the unknown value is kept in the secret store")
	}
	var details string
	_ = db.QueryRowContext(ctx, `SELECT CAST(details AS CHAR) FROM audit_log WHERE action = 'secret.history_scrub' ORDER BY id DESC LIMIT 1`).Scan(&details)
	if details == "" || strings.Contains(details, "Zq9") {
		t.Errorf("audit details: %q", details)
	}
	if ok, err := audit.New(db).Verify(ctx); err != nil || !ok.OK {
		t.Errorf("the audit chain must stay intact: %+v %v", ok, err)
	}
	again, err := e.ScrubHistoryOnce(ctx)
	if err != nil || again != nil {
		t.Errorf("ScrubHistoryOnce after a current scrub: %+v %v", again, err)
	}
}
