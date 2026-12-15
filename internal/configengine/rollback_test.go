package configengine

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/appconfig"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/db"
	"github.com/paulmataruso/easyims/internal/jobs"
	"github.com/paulmataruso/easyims/internal/secrets"
	"github.com/paulmataruso/easyims/internal/secretstore"
)

// --- grouping (no database) ---

func rev(id uint64, path, source string, change *uint64, author string, at time.Time, live bool) RevisionMeta {
	m := RevisionMeta{ID: id, Component: "pcscf", Path: path, Source: source, ChangeID: change, AuthorName: author, CreatedAt: at, Restorable: live}
	if live {
		m.RawSHA = fmt.Sprintf("sha%d", id)
	}
	return m
}

func u64(v uint64) *uint64 { return &v }

func TestGroupVersions(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	a, b := "/etc/kamailio_pcscf/a.cfg", "/etc/kamailio_pcscf/b.cfg"
	revs := []RevisionMeta{
		// First scan: two files a few seconds apart, no change set.
		rev(1, a, SourceInitial, nil, "", t0, true),
		rev(2, b, SourceInitial, nil, "", t0.Add(3*time.Second), true),
		// An old IMS deployment recorded without a change set.
		rev(3, a, SourceBase, nil, "admin", t0.Add(time.Hour), true),
		rev(4, b, SourceBase, nil, "admin", t0.Add(time.Hour+time.Second), true),
		// A GUI apply (change set 10).
		rev(5, a, SourceEasyIMS, u64(10), "alice", t0.Add(2*time.Hour), true),
		// Two edits outside EasyIMS an hour apart: two versions.
		rev(6, b, SourceExternal, nil, "", t0.Add(3*time.Hour), true),
		rev(7, b, SourceExternal, nil, "", t0.Add(4*time.Hour), true),
		// A deployment that merged the admin's edits (change set 11): the
		// rendering isn't a live state and is left out.
		rev(8, a, SourceBase, u64(11), "admin", t0.Add(5*time.Hour), false),
		rev(9, a, SourceEasyIMS, u64(11), "admin", t0.Add(5*time.Hour), true),
		rev(10, b, SourceBase, u64(11), "admin", t0.Add(5*time.Hour), true),
		// A rollback (change set 12), with its rendering bookkeeping.
		rev(11, a, SourceBase, u64(12), "bob", t0.Add(6*time.Hour), false),
		rev(12, a, SourceRestore, u64(12), "bob", t0.Add(6*time.Hour), true),
		// An IMS deployment's "before IMS setup" record of an unchanged file
		// isn't a version.
		{ID: 13, Component: "pcscf", Path: b, Source: SourceExternal, RawSHA: "sha10", CreatedAt: t0.Add(7 * time.Hour), Restorable: true},
	}
	changes := map[uint64]*changeInfo{
		10: {status: "applied", author: "alice", reason: "tune timers", jobID: u64(100), jobStatus: "succeeded"},
		11: {status: StatusDeployed, author: "admin", reason: "IMS setup", jobID: u64(101), jobStatus: "succeeded"},
		12: {status: "applied", author: "bob", reason: "Rolled back to version #5", jobID: u64(102), jobStatus: "succeeded"},
	}
	vs := groupVersions("pcscf", revs, changes, func(p string) string { return p[strings.LastIndexByte(p, '/')+1:] })

	type want struct {
		id     uint64
		source string
		files  []string
		prev   []uint64
	}
	exp := []want{
		{12, VersionRollback, []string{"a.cfg"}, []uint64{9}},
		{10, VersionIMSDeploy, []string{"a.cfg", "b.cfg"}, []uint64{5, 7}},
		{7, VersionExternal, []string{"b.cfg"}, []uint64{6}},
		{6, VersionExternal, []string{"b.cfg"}, []uint64{4}},
		{5, VersionGUI, []string{"a.cfg"}, []uint64{3}},
		{4, VersionIMSDeploy, []string{"a.cfg", "b.cfg"}, []uint64{1, 2}},
		{2, VersionInitial, []string{"a.cfg", "b.cfg"}, []uint64{0, 0}},
	}
	if len(vs) != len(exp) {
		t.Fatalf("got %d versions, want %d: %+v", len(vs), len(exp), vs)
	}
	for i, w := range exp {
		v := vs[i]
		var files []string
		var prev []uint64
		for _, f := range v.Files {
			files = append(files, f.Rel)
			prev = append(prev, f.PrevRevisionID)
		}
		if v.ID != w.id || v.Source != w.source || !slices.Equal(files, w.files) || !slices.Equal(prev, w.prev) {
			t.Errorf("version %d: got id=%d source=%s files=%v prev=%v; want %+v", i, v.ID, v.Source, files, prev, w)
		}
		if v.Current != (i == 0) {
			t.Errorf("version %d: current=%v", i, v.Current)
		}
	}
	if vs[1].JobID == nil || *vs[1].JobID != 101 || vs[1].Reason != "IMS setup" || vs[4].AuthorName != "alice" {
		t.Errorf("change-set metadata not carried: %+v / %+v", vs[1], vs[4])
	}

	// Deployments are told apart by their job.
	base := rev(1, "/etc/asterisk/pjsip.conf", SourceBase, u64(1), "", t0, true)
	for _, c := range []struct {
		comp string
		ch   *changeInfo
		want string
	}{
		{"asterisk", nil, VersionPSTNDeploy}, // older records without a change set
		{"pcscf", &changeInfo{status: StatusDeployed, jobKind: "ims.deploy", jobSource: "pstn_deploy"}, VersionPSTNDeploy},
		{"pcscf", &changeInfo{status: StatusDeployed, jobKind: "ims.deploy", jobSource: "ims_deploy"}, VersionIMSDeploy},
		{"pcscf", &changeInfo{status: StatusDeployed, jobKind: "ims.deploy", jobSource: "addresses_apply"}, VersionAddresses},
		{"pcscf", &changeInfo{status: StatusDeployed, jobKind: "ims.rollback"}, VersionRollback},
	} {
		if got := versionSource(c.comp, base, c.ch); got != c.want {
			t.Errorf("%s %+v: source %s, want %s", c.comp, c.ch, got, c.want)
		}
	}
}

// --- rollback (MariaDB) ---

// memAgent keeps files in memory, fills secret placeholders like the real
// agent and validates with a stand-in for the native validator.
type memAgent struct {
	mu        sync.Mutex
	files     map[string]string
	validated []map[string]string // overlays seen
	writes    int
	actions   []string
	// valid reports whether the entry file content is valid.
	valid func(entry string) bool
}

func sha(s string) string { return shaHex(s) }

func (a *memAgent) info(p string) agentapi.FileInfo {
	c, ok := a.files[p]
	if !ok {
		return agentapi.FileInfo{Path: p}
	}
	return agentapi.FileInfo{Path: p, Exists: true, Content: c, SHA256: sha(c), Size: int64(len(c))}
}

func (a *memAgent) ReadFile(_ context.Context, p string) (*agentapi.FileInfo, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	fi := a.info(p)
	return &fi, nil
}

func (a *memAgent) StatFiles(_ context.Context, ps []string) ([]agentapi.FileInfo, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []agentapi.FileInfo
	for _, p := range ps {
		fi := a.info(p)
		fi.Content = ""
		out = append(out, fi)
	}
	return out, nil
}

func (a *memAgent) ListFiles(_ context.Context, dir string) ([]agentapi.FileInfo, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []agentapi.FileInfo
	for p := range a.files {
		if strings.HasPrefix(p, dir+"/") {
			fi := a.info(p)
			fi.Content = ""
			out = append(out, fi)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

func fill(content string, vals map[string]string) (string, error) {
	var missing error
	out := placeholderRe.ReplaceAllStringFunc(content, func(m string) string {
		n := placeholderRe.FindStringSubmatch(m)[1]
		v, ok := vals[n]
		if !ok {
			missing = fmt.Errorf("secret %s not supplied", n)
		}
		return v
	})
	return out, missing
}

func (a *memAgent) WriteFiles(_ context.Context, req agentapi.FileWriteBatchRequest) ([]agentapi.FileInfo, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, f := range req.Files {
		cur, ok := a.files[f.Path]
		if f.ExpectAbsent && ok {
			return nil, fmt.Errorf("%s exists", f.Path)
		}
		if f.ExpectSHA256 != "" && (!ok || sha(cur) != f.ExpectSHA256) {
			return nil, fmt.Errorf("%s changed", f.Path)
		}
	}
	var out []agentapi.FileInfo
	for _, f := range req.Files {
		if f.Delete {
			delete(a.files, f.Path)
			out = append(out, agentapi.FileInfo{Path: f.Path})
			continue
		}
		c, err := fill(f.Content, req.Secrets)
		if err != nil {
			return nil, err
		}
		a.files[f.Path] = c
		a.writes++
		fi := a.info(f.Path)
		fi.Content = ""
		out = append(out, fi)
	}
	return out, nil
}

func (a *memAgent) Validate(_ context.Context, req agentapi.ValidateRequest) (*agentapi.ValidateResponse, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.validated = append(a.validated, req.Overlay)
	entry, ok := req.Overlay[req.Entry]
	if !ok {
		entry = a.files[req.Root+"/"+req.Entry]
	}
	if _, err := fill(entry, req.Secrets); err != nil {
		return nil, err
	}
	if a.valid != nil && !a.valid(entry) {
		return &agentapi.ValidateResponse{OK: false, Command: "fake-check " + req.Entry, ExitCode: 1, Output: "syntax error in " + req.Entry + " line 2"}, nil
	}
	return &agentapi.ValidateResponse{OK: true, Command: "fake-check " + req.Entry}, nil
}

func (a *memAgent) Units(_ context.Context, names []string) ([]agentapi.UnitStatus, error) {
	out := make([]agentapi.UnitStatus, len(names))
	for i, n := range names {
		out[i] = agentapi.UnitStatus{Name: n, ActiveState: "active", SubState: "running"}
	}
	return out, nil
}

func (a *memAgent) UnitAction(_ context.Context, unit, action string) (*agentapi.UnitActionResponse, error) {
	a.mu.Lock()
	a.actions = append(a.actions, action+" "+unit)
	a.mu.Unlock()
	return &agentapi.UnitActionResponse{Unit: unit, Action: action, Result: "done"}, nil
}

func (a *memAgent) set(p, c string) {
	a.mu.Lock()
	a.files[p] = c
	a.mu.Unlock()
}

func (a *memAgent) get(p string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.files[p]
}

type rbEnv struct {
	e     *Engine
	agent *memAgent
	al    *audit.Logger
	comp  string
	main  string
	extra string
}

func newRollbackEnv(t *testing.T) *rbEnv {
	t.Helper()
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
	comp := "rbtest" + strings.ToLower(rand.Text()[:6])
	root := "/etc/" + comp
	for _, q := range []string{`DELETE FROM config_revisions WHERE component = ?`, `DELETE FROM config_changes WHERE component = ?`, `DELETE FROM config_drafts WHERE component = ?`} {
		if _, err := d.ExecContext(ctx, q, comp); err != nil {
			t.Fatal(err)
		}
	}
	kek := make([]byte, 32)
	_, _ = rand.Read(kek)
	box, err := secrets.New(kek)
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.DiscardHandler)
	runner := jobs.NewRunner(d, nil, log)
	al := audit.New(d)
	ag := &memAgent{files: map[string]string{}, valid: func(s string) bool { return !strings.Contains(s, "BROKEN") }}
	c := Component{Name: comp, Title: "Test " + comp, Group: "ims", Root: root, Apply: "none", Validator: "kamailio", Entry: "main.cfg"}
	e := New(d, ag, secretstore.New(d, box), runner, al, nil, log, []Component{c})
	return &rbEnv{e: e, agent: ag, al: al, comp: comp, main: root + "/main.cfg", extra: root + "/extra.cfg"}
}

// apply puts content into the draft and applies it, waiting for the job.
func (r *rbEnv) apply(t *testing.T, files map[string]string, reason string) {
	t.Helper()
	ctx := context.Background()
	for p, c := range files {
		if err := r.e.PutDraftFile(ctx, r.comp, p, c, 0); err != nil {
			t.Fatal(err)
		}
	}
	id, err := r.e.Apply(ctx, ApplyRequest{Component: r.comp, Reason: reason, ActorName: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	if j := r.wait(t, id); j.Status != jobs.StatusSucceeded {
		t.Fatalf("apply %s: %s", j.Status, j.Error)
	}
}

func (r *rbEnv) wait(t *testing.T, id uint64) *jobs.Job {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		j, err := r.e.jobs.Get(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if j.FinishedAt != nil {
			// The audit record and lock release follow the job.
			for r.e.IsBusy(r.comp) && time.Now().Before(deadline) {
				time.Sleep(100 * time.Millisecond)
			}
			return j
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("job did not finish")
	return nil
}

// record makes the live files known to the history (the watcher's job).
func (r *rbEnv) record(t *testing.T) {
	t.Helper()
	r.e.scanOnce(context.Background())
}

func (r *rbEnv) versions(t *testing.T) []ComponentVersion {
	t.Helper()
	vs, err := r.e.Versions(context.Background(), r.comp, 50)
	if err != nil {
		t.Fatal(err)
	}
	return vs
}

func expectOf(pv *RollbackPreview) map[string]string {
	m := map[string]string{}
	for _, f := range pv.Files {
		m[f.Path] = f.LiveSHA
	}
	return m
}

func TestRollbackComponentVersion(t *testing.T) {
	r := newRollbackEnv(t)
	ctx := context.Background()
	r.agent.set(r.main, "listen=udp:1.2.3.4:5060\ndb_url=\"mysql://pcscf:s3cret-one@localhost/pcscf\"\n")
	r.agent.set(r.extra, "children=4\n")
	r.record(t)

	r.apply(t, map[string]string{
		r.main:  "listen=udp:1.2.3.4:5061\ndb_url=\"mysql://pcscf:«secret:" + SecretName(r.comp, r.main, "url_pcscf") + "»@localhost/pcscf\"\n",
		r.extra: "children=8\n",
	}, "move port")
	r.apply(t, map[string]string{r.extra: "children=16\n"}, "more children")

	vs := r.versions(t)
	if len(vs) != 3 || vs[0].Source != VersionGUI || vs[2].Source != VersionInitial || len(vs[1].Files) != 2 || len(vs[0].Files) != 1 {
		t.Fatalf("versions: %+v", vs)
	}
	first := vs[2]

	pv, err := r.e.PreviewRollback(ctx, r.comp, RollbackTarget{Version: first.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(pv.Files) != 2 || len(pv.Blockers) != 0 || pv.External || pv.Validation == nil || !pv.Validation.OK {
		t.Fatalf("preview: %+v", pv)
	}
	for _, f := range pv.Files {
		if strings.Contains(f.Original+f.Modified+f.Diff, "s3cret-one") {
			t.Fatal("the preview shows a secret value")
		}
	}
	if !slices.Contains(pv.Secrets, SecretName(r.comp, r.main, "url_pcscf")) {
		t.Errorf("secrets used: %v", pv.Secrets)
	}

	// Without the files the preview showed, nothing is overwritten.
	if _, err := r.e.Rollback(ctx, RollbackRequest{Component: r.comp, Target: RollbackTarget{Version: first.ID}}); !errors.Is(err, ErrStalePreview) {
		t.Fatalf("rollback without expect: %v", err)
	}

	writes := r.agent.writes
	id, err := r.e.Rollback(ctx, RollbackRequest{Component: r.comp, Target: RollbackTarget{Version: first.ID}, Reason: "port broke calls",
		ActorID: 7, ActorName: "bob", Expect: expectOf(pv)})
	if err != nil {
		t.Fatal(err)
	}
	if j := r.wait(t, id); j.Status != jobs.StatusSucceeded {
		t.Fatalf("rollback %s: %s", j.Status, j.Error)
	}
	if r.agent.writes == writes {
		t.Fatal("nothing was written")
	}
	// The secret placeholder is resolved back to the real value.
	if got := r.agent.get(r.main); got != "listen=udp:1.2.3.4:5060\ndb_url=\"mysql://pcscf:s3cret-one@localhost/pcscf\"\n" {
		t.Fatalf("main after rollback: %q", got)
	}
	if got := r.agent.get(r.extra); got != "children=4\n" {
		t.Fatalf("extra after rollback: %q", got)
	}

	// The rollback is a new version; the earlier ones are untouched.
	after := r.versions(t)
	if len(after) != 4 || after[0].Source != VersionRollback || after[0].AuthorName != "bob" || !strings.Contains(after[0].Reason, "port broke calls") ||
		len(after[0].Files) != 2 || after[1].ID != vs[0].ID {
		t.Fatalf("versions after rollback: %+v", after)
	}
	for _, f := range after[0].Files {
		rv, err := r.e.GetRevision(ctx, f.RevisionID)
		if err != nil {
			t.Fatal(err)
		}
		if rv.Source != SourceRestore || strings.Contains(rv.Content, "s3cret-one") {
			t.Fatalf("rollback revision %d: source %s", rv.ID, rv.Source)
		}
	}
	// No drift: the history knows the live files.
	files, err := r.e.Files(ctx, r.comp)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if f.Drift {
			t.Errorf("%s drifts after the rollback", f.Path)
		}
	}

	// Audited, without secrets.
	recs := waitAudit(t, r, "config.rollback", 1)
	if recs[0].Result != audit.ResultSuccess || recs[0].ActorName != "bob" {
		t.Fatalf("audit: %+v", recs[0])
	}
	if strings.Contains(string(recs[0].Details), "s3cret-one") {
		t.Fatal("the audit record holds a secret")
	}
}

func waitAudit(t *testing.T, r *rbEnv, action string, n int) []audit.Record {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		recs, err := r.al.List(context.Background(), audit.Query{Action: action, TargetID: r.comp, Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		if len(recs) >= n || time.Now().After(deadline) {
			if len(recs) < n {
				t.Fatalf("%d %s audit records, want %d", len(recs), action, n)
			}
			return recs
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func TestRollbackValidationFailureAppliesNothing(t *testing.T) {
	r := newRollbackEnv(t)
	ctx := context.Background()
	// A version that no longer validates (say, a module since removed).
	r.agent.set(r.main, "BROKEN\n")
	r.record(t)
	r.agent.valid = func(s string) bool { return !strings.Contains(s, "BROKEN") }
	r.apply(t, map[string]string{r.main: "fixed\n"}, "fix")
	vs := r.versions(t)
	broken := vs[len(vs)-1]

	pv, err := r.e.PreviewRollback(ctx, r.comp, RollbackTarget{Version: broken.ID})
	if err != nil {
		t.Fatal(err)
	}
	if pv.Validation == nil || pv.Validation.OK || len(pv.Blockers) == 0 {
		t.Fatalf("preview of an invalid version: %+v", pv)
	}
	writes := r.agent.writes
	_, err = r.e.Rollback(ctx, RollbackRequest{Component: r.comp, Target: RollbackTarget{Version: broken.ID}, Expect: expectOf(pv), ActorName: "bob"})
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("rollback to an invalid version: %v", err)
	}
	if r.agent.writes != writes || r.agent.get(r.main) != "fixed\n" {
		t.Fatal("a failed validation wrote files")
	}
	if len(r.versions(t)) != len(vs) {
		t.Fatal("a failed validation recorded a version")
	}
	if r.e.IsBusy(r.comp) {
		t.Fatal("the component stayed locked")
	}
}

func TestRollbackExternalChangeGuard(t *testing.T) {
	r := newRollbackEnv(t)
	ctx := context.Background()
	r.agent.set(r.main, "v1\n")
	r.record(t)
	r.apply(t, map[string]string{r.main: "v2\n"}, "")
	v1 := r.versions(t)[1]

	// Edited by hand, not yet recorded.
	r.agent.set(r.main, "v2 plus a hand edit\n")
	pv, err := r.e.PreviewRollback(ctx, r.comp, RollbackTarget{Version: v1.ID})
	if err != nil {
		t.Fatal(err)
	}
	if !pv.External || !pv.Files[0].External || !pv.Files[0].Unrecorded {
		t.Fatalf("external change not flagged: %+v", pv.Files)
	}
	req := RollbackRequest{Component: r.comp, Target: RollbackTarget{Version: v1.ID}, Expect: expectOf(pv), ActorName: "bob"}
	if _, err := r.e.Rollback(ctx, req); !errors.Is(err, ErrExternalChanges) {
		t.Fatalf("rollback over an external change without confirming: %v", err)
	}
	if r.agent.get(r.main) != "v2 plus a hand edit\n" {
		t.Fatal("the external change was overwritten")
	}

	// Changed again after the preview: the preview is stale.
	r.agent.set(r.main, "v2 plus two hand edits\n")
	req.OverwriteExternal = true
	if _, err := r.e.Rollback(ctx, req); !errors.Is(err, ErrStalePreview) {
		t.Fatalf("rollback after the file changed again: %v", err)
	}

	pv, err = r.e.PreviewRollback(ctx, r.comp, RollbackTarget{Version: v1.ID})
	if err != nil {
		t.Fatal(err)
	}
	req.Expect = expectOf(pv)
	id, err := r.e.Rollback(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if j := r.wait(t, id); j.Status != jobs.StatusSucceeded {
		t.Fatalf("rollback %s: %s", j.Status, j.Error)
	}
	if r.agent.get(r.main) != "v1\n" {
		t.Fatal("not rolled back")
	}
	// The hand edit was saved in the history before it was overwritten.
	revs, err := r.e.Revisions(ctx, r.comp, r.main, 50)
	if err != nil {
		t.Fatal(err)
	}
	kept := false
	for _, m := range revs {
		if m.Source == SourceExternal {
			rv, _ := r.e.GetRevision(ctx, m.ID)
			kept = kept || rv.Content == "v2 plus two hand edits\n"
		}
	}
	if !kept {
		t.Fatal("the external change isn't in the history")
	}
	recs := waitAudit(t, r, "config.rollback", 1)
	if !strings.Contains(string(recs[0].Details), `"overwrite_external":true`) {
		t.Fatalf("audit details: %v", recs[0].Details)
	}
}

func TestRollbackDraftGuard(t *testing.T) {
	r := newRollbackEnv(t)
	ctx := context.Background()
	r.agent.set(r.main, "v1\n")
	r.agent.set(r.extra, "x1\n")
	r.record(t)
	r.apply(t, map[string]string{r.main: "v2\n"}, "")
	revs, err := r.e.Revisions(ctx, r.comp, r.main, 10)
	if err != nil {
		t.Fatal(err)
	}
	first := revs[len(revs)-1]

	// Unapplied edits of the file and of another one.
	if err := r.e.PutDraftFile(ctx, r.comp, r.main, "v3 draft\n", 0); err != nil {
		t.Fatal(err)
	}
	if err := r.e.PutDraftFile(ctx, r.comp, r.extra, "x2 draft\n", 0); err != nil {
		t.Fatal(err)
	}
	pv, err := r.e.PreviewRollback(ctx, r.comp, RollbackTarget{Revision: first.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(pv.Files) != 1 || !pv.Files[0].InDraft || !slices.Equal(pv.DraftFiles, []string{"main.cfg"}) || !slices.Equal(pv.OtherDraftFiles, []string{"extra.cfg"}) {
		t.Fatalf("draft not flagged: %+v", pv)
	}
	req := RollbackRequest{Component: r.comp, Target: RollbackTarget{Revision: first.ID}, Expect: expectOf(pv), ActorName: "bob"}
	if _, err := r.e.Rollback(ctx, req); !errors.Is(err, ErrDraftChoice) {
		t.Fatalf("rollback over draft edits without a choice: %v", err)
	}
	req.Draft = DraftDiscard
	id, err := r.e.Rollback(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if j := r.wait(t, id); j.Status != jobs.StatusSucceeded {
		t.Fatalf("rollback %s: %s", j.Status, j.Error)
	}
	if r.agent.get(r.main) != "v1\n" || r.agent.get(r.extra) != "x1\n" {
		t.Fatal("wrong files written")
	}
	d, err := r.e.GetDraft(ctx, r.comp)
	if err != nil {
		t.Fatal(err)
	}
	if d == nil || len(d.Files) != 1 || d.Files[r.extra].Content != "x2 draft\n" {
		t.Fatalf("draft after discarding the rolled-back file: %+v", d)
	}
}

func TestRollbackKeepsIMSBaseInStep(t *testing.T) {
	r := newRollbackEnv(t)
	ctx := context.Background()
	// Two IMS deployments, recorded as the provisioner does inside a job.
	deploy := func(content string) {
		id, err := r.e.jobs.Start(ctx, jobs.Spec{Kind: "ims.deploy", Title: "deploy", Steps: []jobs.Step{{Name: "write", Do: func(sc *jobs.StepContext) error {
			r.agent.set(r.main, content)
			return r.e.RecordWrite(sc, r.comp, r.main, content, sha(content), SourceBase, "admin", 0, "IMS setup")
		}}}})
		if err != nil {
			t.Fatal(err)
		}
		r.wait(t, id)
	}
	deploy("render v1\n")
	deploy("render v2\n")
	vs := r.versions(t)
	if len(vs) != 2 || vs[0].Source != VersionIMSDeploy || vs[0].JobID == nil || vs[0].ChangeID == nil {
		t.Fatalf("deploy versions: %+v", vs)
	}
	pv, err := r.e.PreviewRollback(ctx, r.comp, RollbackTarget{Version: vs[1].ID})
	if err != nil {
		t.Fatal(err)
	}
	id, err := r.e.Rollback(ctx, RollbackRequest{Component: r.comp, Target: RollbackTarget{Version: vs[1].ID}, Expect: expectOf(pv), ActorName: "bob"})
	if err != nil {
		t.Fatal(err)
	}
	if j := r.wait(t, id); j.Status != jobs.StatusSucceeded {
		t.Fatalf("rollback %s: %s", j.Status, j.Error)
	}
	// The next deployment sees the rolled-back rendering as its base, not as
	// the admin's edits.
	base, ok, err := r.e.LastBase(ctx, r.comp, r.main)
	if err != nil || !ok || base != "render v1\n" {
		t.Fatalf("base after rollback: %q %v %v", base, ok, err)
	}
	files, err := r.e.Files(ctx, r.comp)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].Drift {
		t.Fatalf("drift after rollback: %+v", files)
	}
}

func TestRollbackMissingSecretBlocks(t *testing.T) {
	r := newRollbackEnv(t)
	ctx := context.Background()
	r.agent.set(r.main, "db_url=\"mysql://pcscf:gone-value@localhost/pcscf\"\n")
	r.record(t)
	r.apply(t, map[string]string{r.main: "db_url=\"mysql://pcscf@localhost/pcscf\"\n"}, "no password")
	name := SecretName(r.comp, r.main, "url_pcscf")
	if _, err := r.e.db.ExecContext(ctx, `DELETE FROM secrets WHERE name = ?`, name); err != nil {
		t.Fatal(err)
	}
	first := r.versions(t)[1]
	pv, err := r.e.PreviewRollback(ctx, r.comp, RollbackTarget{Version: first.ID})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(pv.MissingSecrets, []string{name}) || len(pv.Blockers) == 0 {
		t.Fatalf("missing secret not flagged: %+v", pv)
	}
	writes := r.agent.writes
	if _, err := r.e.Rollback(ctx, RollbackRequest{Component: r.comp, Target: RollbackTarget{Version: first.ID}, Expect: expectOf(pv)}); !errors.Is(err, ErrMissingSecrets) {
		t.Fatalf("rollback with a missing secret: %v", err)
	}
	if r.agent.writes != writes {
		t.Fatal("files written")
	}
}

func TestDeletedFileHistory(t *testing.T) {
	r := newRollbackEnv(t)
	ctx := context.Background()
	r.agent.set(r.main, "children=4\n")
	r.agent.set(r.extra, "a=1\n")
	r.record(t)
	r.apply(t, map[string]string{r.extra: "a=2\n"}, "change extra")

	// Removed outside EasyIMS: the watcher records the removal.
	r.agent.mu.Lock()
	delete(r.agent.files, r.extra)
	r.agent.mu.Unlock()
	r.record(t)
	vs := r.versions(t)
	if len(vs) != 3 || vs[0].Source != VersionExternal || len(vs[0].Files) != 1 || !vs[0].Files[0].Deleted {
		t.Fatalf("versions after the removal: %+v", vs)
	}
	removed, applied := vs[0], vs[1]
	// A second scan doesn't record it again.
	r.record(t)
	if n := len(r.versions(t)); n != 3 {
		t.Fatalf("%d versions after a second scan", n)
	}
	// No drift: the history knows the file is gone.
	files, err := r.e.Files(ctx, r.comp)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if f.Drift {
			t.Errorf("%s drifts", f.Path)
		}
	}

	// Rolling back re-creates it, knowingly.
	pv, err := r.e.PreviewRollback(ctx, r.comp, RollbackTarget{Version: applied.ID})
	if err != nil {
		t.Fatal(err)
	}
	// The removal was made outside EasyIMS, so re-creating the file needs
	// the same confirmation as overwriting an external change.
	if len(pv.Files) != 1 || pv.Files[0].Path != r.extra || len(pv.Blockers) != 0 || !pv.External {
		t.Fatalf("preview: %+v", pv)
	}
	if _, err := r.e.Rollback(ctx, RollbackRequest{Component: r.comp, Target: RollbackTarget{Version: applied.ID}, Expect: expectOf(pv)}); !errors.Is(err, ErrExternalChanges) {
		t.Fatalf("rollback without confirming: %v", err)
	}
	id, err := r.e.Rollback(ctx, RollbackRequest{Component: r.comp, Target: RollbackTarget{Version: applied.ID}, ActorName: "bob", Expect: expectOf(pv), OverwriteExternal: true})
	if err != nil {
		t.Fatal(err)
	}
	if j := r.wait(t, id); j.Status != jobs.StatusSucceeded {
		t.Fatalf("rollback %s: %s", j.Status, j.Error)
	}
	if got := r.agent.get(r.extra); got != "a=2\n" {
		t.Fatalf("extra after rollback: %q", got)
	}

	// Rolling back to the removal removes it again, recorded as removed.
	pv, err = r.e.PreviewRollback(ctx, r.comp, RollbackTarget{Version: removed.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(pv.Files) != 1 || !pv.Files[0].Delete {
		t.Fatalf("preview of the removal: %+v", pv.Files)
	}
	id, err = r.e.Rollback(ctx, RollbackRequest{Component: r.comp, Target: RollbackTarget{Version: removed.ID}, ActorName: "bob", Expect: expectOf(pv)})
	if err != nil {
		t.Fatal(err)
	}
	if j := r.wait(t, id); j.Status != jobs.StatusSucceeded {
		t.Fatalf("rollback %s: %s", j.Status, j.Error)
	}
	if _, ok := r.agent.files[r.extra]; ok {
		t.Fatal("extra was not removed")
	}
	vs = r.versions(t)
	if vs[0].Source != VersionRollback || len(vs[0].Files) != 1 || !vs[0].Files[0].Deleted {
		t.Fatalf("versions after rolling back to the removal: %+v", vs[0])
	}
	rv, err := r.e.GetRevision(ctx, vs[0].Files[0].RevisionID)
	if err != nil {
		t.Fatal(err)
	}
	if !rv.Deleted || !rv.Restorable || rv.Source != SourceRestore {
		t.Fatalf("removal revision: %+v", rv.RevisionMeta)
	}
	// A removal can't be loaded into the draft.
	if _, err := r.e.RestoreToDraft(ctx, rv.ID, 0); err == nil {
		t.Fatal("a removal was loaded into the draft")
	}
	// RecordDelete of a file already recorded as removed adds nothing.
	if err := r.e.RecordDelete(ctx, r.comp, r.extra, SourceEasyIMS, "x", 0, "again"); err != nil {
		t.Fatal(err)
	}
	if n := len(r.versions(t)); n != len(vs) {
		t.Fatalf("a duplicate removal was recorded (%d versions, want %d)", n, len(vs))
	}
}

func TestRecordChangeIsOneVersion(t *testing.T) {
	r := newRollbackEnv(t)
	ctx := context.Background()
	r.agent.set(r.main, "children=4\n")
	r.record(t)
	r.agent.set(r.main, "children=8\n")
	r.agent.set(r.extra, "b=1\n")
	err := r.e.RecordChange(ctx, r.comp, []RecordedFile{
		{Path: r.main, Content: "children=8\n", RawSHA: sha("children=8\n")},
		{Path: r.extra, Content: "b=1\n", RawSHA: sha("b=1\n")},
	}, "carol", 3, "Time settings")
	if err != nil {
		t.Fatal(err)
	}
	r.record(t) // the watcher finds nothing new
	vs := r.versions(t)
	if len(vs) != 2 || vs[0].Source != VersionGUI || vs[0].AuthorName != "carol" || len(vs[0].Files) != 2 {
		t.Fatalf("versions: %+v", vs)
	}

	// A file the page removed (the time settings parking Ubuntu's pool
	// file) is part of its version, not a removal "outside EasyIMS".
	r.agent.mu.Lock()
	delete(r.agent.files, r.extra)
	r.agent.mu.Unlock()
	r.agent.set(r.main, "children=2\n")
	err = r.e.RecordChange(ctx, r.comp, []RecordedFile{
		{Path: r.main, Content: "children=2\n", RawSHA: sha("children=2\n")},
		{Path: r.extra, Deleted: true},
	}, "carol", 3, "Time settings")
	if err != nil {
		t.Fatal(err)
	}
	r.record(t)
	vs = r.versions(t)
	if len(vs) != 3 || vs[0].Source != VersionGUI || len(vs[0].Files) != 2 {
		t.Fatalf("versions after the removal: %+v", vs)
	}
	// Recording the same removal again adds nothing.
	if err := r.e.RecordChange(ctx, r.comp, []RecordedFile{{Path: r.extra, Deleted: true}}, "carol", 3, "Time settings"); err != nil {
		t.Fatal(err)
	}
	if n := len(r.versions(t)); n != 3 {
		t.Fatalf("%d versions after recording the removal twice", n)
	}
}
