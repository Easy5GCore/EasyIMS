package jobs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

// fakeAgent is an in-memory agent: files are a map, every unit action succeeds
// unless listed in fail.
type fakeAgent struct {
	files map[string]agentapi.FileInfo
	fail  map[string]bool
	// noop lists units whose actions find them already in the wanted state.
	noop  map[string]bool
	calls []string
}

func (f *fakeAgent) ReadFile(_ context.Context, p string) (*agentapi.FileInfo, error) {
	f.calls = append(f.calls, "read "+p)
	fi, ok := f.files[p]
	if !ok {
		return &agentapi.FileInfo{Path: p}, nil
	}
	return &fi, nil
}

func (f *fakeAgent) StatFiles(_ context.Context, paths []string) ([]agentapi.FileInfo, error) {
	f.calls = append(f.calls, "stat")
	var out []agentapi.FileInfo
	for _, p := range paths {
		fi, ok := f.files[p]
		if !ok {
			fi = agentapi.FileInfo{Path: p}
		}
		fi.Content = ""
		out = append(out, fi)
	}
	return out, nil
}

func (f *fakeAgent) ListFiles(context.Context, string) ([]agentapi.FileInfo, error) { return nil, nil }

func (f *fakeAgent) WriteFiles(_ context.Context, req agentapi.FileWriteBatchRequest) ([]agentapi.FileInfo, error) {
	f.calls = append(f.calls, "write")
	var out []agentapi.FileInfo
	for _, w := range req.Files {
		if w.Delete {
			delete(f.files, w.Path)
			out = append(out, agentapi.FileInfo{Path: w.Path})
			continue
		}
		content := w.Content
		for n, v := range req.Secrets {
			content = strings.ReplaceAll(content, "«secret:"+n+"»", v)
		}
		fi := agentapi.FileInfo{Path: w.Path, Exists: true, Content: content, SHA256: fakeSHA(content), Mode: 0o640, Owner: "root", Group: "kamailio", Size: int64(len(content))}
		f.files[w.Path] = fi
		fi.Content = ""
		out = append(out, fi)
	}
	return out, nil
}

func fakeSHA(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func (f *fakeAgent) Validate(_ context.Context, req agentapi.ValidateRequest) (*agentapi.ValidateResponse, error) {
	// A validator that echoes a staged line, secrets in place.
	out := "0(123) ERROR: bad modparam: db_url=mysql://pcscf:" + req.Secrets["pcscf.pcscf.url_pcscf"] + "@localhost/pcscf\n"
	return &agentapi.ValidateResponse{OK: false, Command: "kamailio -c -f /etc/kamailio_pcscf/kamailio_pcscf.cfg", Output: out, ExitCode: 255,
		Duration: 120 * time.Millisecond, Issues: []agentapi.Issue{{File: "pcscf.cfg", Line: 12, Severity: "error", Message: "bad modparam"}}}, nil
}

func (f *fakeAgent) Units(_ context.Context, names []string) ([]agentapi.UnitStatus, error) {
	var out []agentapi.UnitStatus
	for _, n := range names {
		out = append(out, agentapi.UnitStatus{Name: n, ActiveState: "active", SubState: "running", MainPID: 4242})
	}
	return out, nil
}

func (f *fakeAgent) UnitAction(_ context.Context, unit, action string) (*agentapi.UnitActionResponse, error) {
	if f.fail[unit] {
		return nil, errors.New("unit " + unit + " not found")
	}
	return &agentapi.UnitActionResponse{Unit: unit, Action: action, Result: "done", NoOp: f.noop[unit],
		Status: agentapi.UnitStatus{Name: unit, ActiveState: "active", SubState: "running", MainPID: 4242, UnitFileState: "enabled"}}, nil
}

func (f *fakeAgent) Ringback(_ context.Context, zone string) (*agentapi.RingbackResponse, error) {
	return &agentapi.RingbackResponse{Path: agentapi.RingbackFile}, nil
}

func (f *fakeAgent) ProvisionDB(_ context.Context, req agentapi.DBProvisionRequest) (*agentapi.DBProvisionResponse, error) {
	if req.Password == "" {
		return nil, errors.New("no password")
	}
	return &agentapi.DBProvisionResponse{Created: true, LoadedSchemas: req.Schemas, SeededTables: []string{"s_cscf"}}, nil
}

func (f *fakeAgent) Prerequisites(context.Context) ([]agentapi.Prerequisite, error) {
	return []agentapi.Prerequisite{{Name: "kamailio", Installed: true, Detail: "5.8.4"}, {Name: "grafana", Installed: false, Group: "monitoring"}}, nil
}

func TestTracedAgentRecordsWhatItDid(t *testing.T) {
	fa := &fakeAgent{files: map[string]agentapi.FileInfo{
		"/etc/kamailio_pcscf/pcscf.cfg": {Path: "/etc/kamailio_pcscf/pcscf.cfg", Exists: true, Content: "old", SHA256: "before-sha", Mode: 0o644, Owner: "root", Group: "root", Size: 3},
		"/etc/kamailio_pcscf/old.cfg":   {Path: "/etc/kamailio_pcscf/old.cfg", Exists: true, Content: "gone", SHA256: "old-sha", Size: 4},
	}, fail: map[string]bool{"grafana-server.service": true}}
	a := Trace(fa)
	l, m, _ := testLog()
	ctx := WithLog(context.Background(), l)
	l.at(2, "")

	secrets := map[string]string{"pcscf.pcscf.url_pcscf": secretVal}
	_, err := a.WriteFiles(ctx, agentapi.FileWriteBatchRequest{Secrets: secrets, Files: []agentapi.FileWrite{
		{Path: "/etc/kamailio_pcscf/pcscf.cfg", Content: "db_url=mysql://pcscf:«secret:pcscf.pcscf.url_pcscf»@localhost/pcscf\n"},
		{Path: "/etc/kamailio_pcscf/new.cfg", Content: "x\n"},
		{Path: "/etc/kamailio_pcscf/old.cfg", Delete: true},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Validate(ctx, agentapi.ValidateRequest{Validator: "kamailio", Root: "/etc/kamailio_pcscf", Entry: "kamailio_pcscf.cfg", Secrets: secrets}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.ProvisionDB(ctx, agentapi.DBProvisionRequest{Database: "icscf", User: "icscf", Password: "hunter22-db-pass", Schemas: []string{"standard"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.UnitAction(ctx, "kamailio-pcscf.service", "restart"); err != nil {
		t.Fatal(err)
	}
	_, _ = a.UnitAction(Tolerant(ctx), "grafana-server.service", "stop")
	_, _ = a.UnitAction(ctx, "grafana-server.service", "start")
	// The state right after the restart is known: polling it again records nothing.
	if _, err := a.Units(ctx, []string{"kamailio-pcscf.service"}); err != nil {
		t.Fatal(err)
	}

	noSecret(t, "events", m.events)
	byPath := map[string]Event{}
	for _, e := range m.events {
		if e.Seq != 2 {
			t.Errorf("event recorded under step %d: %s", e.Seq, e.Message)
		}
		if e.Kind == KindFile && e.Path != "" {
			byPath[e.Path] = e
		}
	}
	mod := byPath["/etc/kamailio_pcscf/pcscf.cfg"]
	if mod.Action != "modified" || mod.SHABefore != "before-sha" || mod.SHAAfter == "" || mod.Mode != "0640" || mod.Owner != "root:kamailio" ||
		mod.Size == nil || !strings.Contains(mod.Message, "mode was 0644") || !strings.Contains(mod.Message, "owner was root:root") {
		t.Errorf("modified file event = %+v", mod)
	}
	if mod.Fields["secrets substituted"] != "«secret:pcscf.pcscf.url_pcscf»" {
		t.Errorf("secret names = %q", mod.Fields["secrets substituted"])
	}
	if byPath["/etc/kamailio_pcscf/new.cfg"].Action != "created" || byPath["/etc/kamailio_pcscf/old.cfg"].Action != "removed" {
		t.Errorf("create/remove events = %+v", byPath)
	}
	st := l.Stats()
	if st.FilesCreated != 1 || st.FilesModified != 1 || st.FilesRemoved != 1 {
		t.Errorf("file stats = %+v", st)
	}
	if st.Commands != 1 || st.CommandsFailed != 1 || st.Databases != 1 || st.ServiceActions["restart"] != 1 {
		t.Errorf("stats = %+v", st)
	}

	var validation, db, tolerant, failed *Event
	for i := range m.events {
		e := &m.events[i]
		switch {
		case e.Kind == KindCommand:
			validation = e
		case e.Kind == KindDatabase:
			db = e
		case e.Kind == KindService && e.Unit == "grafana-server.service" && e.Action == "stop":
			tolerant = e
		case e.Kind == KindService && e.Unit == "grafana-server.service" && e.Action == "start":
			failed = e
		}
	}
	if validation == nil || validation.ExitCode == nil || *validation.ExitCode != 255 || validation.DurationMS != 120 ||
		!strings.Contains(validation.Output, "«secret:pcscf.pcscf.url_pcscf»") || validation.Fields["issues"] == "" {
		t.Errorf("validation event = %+v", validation)
	}
	if db == nil || db.Database != "icscf" || db.Action != "created" || db.Fields["tables seeded"] != "s_cscf" {
		t.Errorf("database event = %+v", db)
	}
	if tolerant == nil || tolerant.Level != LevelWarn || !strings.Contains(tolerant.Message, "(ignored)") {
		t.Errorf("tolerated failure = %+v", tolerant)
	}
	if failed == nil || failed.Level != LevelError {
		t.Errorf("failure = %+v", failed)
	}
	for _, e := range m.events {
		if e.Kind == KindService && e.Unit == "kamailio-pcscf.service" && e.Action == "" {
			t.Errorf("an unchanged state was recorded again: %s", e.Message)
		}
	}
}

// A rollback that starts every unit it wants running counts only the ones
// that weren't running (it used to say "14 services started" when one was).
func TestTracedAgentCountsOnlyRealStarts(t *testing.T) {
	units := []string{"kamailio-pcscf.service", "kamailio-icscf.service", "kamailio-scscf.service", "pyhss.service", "rtpengine.service"}
	fa := &fakeAgent{files: map[string]agentapi.FileInfo{}, noop: map[string]bool{}}
	for _, u := range units[1:] {
		fa.noop[u] = true
	}
	a := Trace(fa)
	l, m, _ := testLog()
	ctx := WithLog(context.Background(), l)
	l.at(0, PhaseUndo)
	for _, u := range units {
		if _, err := a.UnitAction(ctx, u, "start"); err != nil {
			t.Fatal(err)
		}
	}
	fa.noop["rtpengine.service"] = false
	if _, err := a.UnitAction(ctx, "rtpengine.service", "restart"); err != nil {
		t.Fatal(err)
	}
	st := l.Stats()
	if st.ServiceActions["start"] != 1 || st.ServiceNoOps["start"] != 4 || st.ServiceActions["restart"] != 1 {
		t.Errorf("stats = %+v", st)
	}
	if got, want := st.Summary(), "1 service restarted, 1 service started (4 already running)"; got != want {
		t.Errorf("summary = %q, want %q", got, want)
	}
	n := 0
	for _, e := range m.events {
		if e.Kind != KindService || !e.NoOp {
			continue
		}
		n++
		if e.Action != "start" || e.Unit == units[0] || !strings.Contains(e.Message, "nothing to do, it was already running") {
			t.Errorf("no-op event = %s %s: %q", e.Action, e.Unit, e.Message)
		}
	}
	if n != 4 {
		t.Errorf("%d no-op events, want 4", n)
	}
}

func TestTracedAgentOutsideJobsRecordsNothing(t *testing.T) {
	fa := &fakeAgent{files: map[string]agentapi.FileInfo{}}
	a := Trace(fa)
	if _, err := a.WriteFiles(context.Background(), agentapi.FileWriteBatchRequest{Files: []agentapi.FileWrite{{Path: "/etc/x", Content: "y"}}}); err != nil {
		t.Fatal(err)
	}
	// No extra stat before the write when nothing records it.
	if strings.Join(fa.calls, ",") != "write" {
		t.Errorf("calls = %v", fa.calls)
	}
}

func TestRollbackWriteMarksFilesReverted(t *testing.T) {
	fa := &fakeAgent{files: map[string]agentapi.FileInfo{
		"/etc/a.cfg": {Path: "/etc/a.cfg", Exists: true, Content: "one", SHA256: "sha-one", Size: 3},
	}}
	a := Trace(fa)
	l, m, _ := testLog()
	ctx := WithLog(context.Background(), l)
	l.at(1, "")
	if _, err := a.WriteFiles(ctx, agentapi.FileWriteBatchRequest{Files: []agentapi.FileWrite{{Path: "/etc/a.cfg", Content: "two"}}}); err != nil {
		t.Fatal(err)
	}
	l.File(FileDiff{Path: "/etc/a.cfg", Before: "one", After: "two", Existed: true})
	l.at(1, PhaseUndo)
	if _, err := a.WriteFiles(ctx, agentapi.FileWriteBatchRequest{Files: []agentapi.FileWrite{{Path: "/etc/a.cfg", Content: "one"}}}); err != nil {
		t.Fatal(err)
	}
	if !m.files[0].Reverted {
		t.Error("file change not marked reverted by the rollback")
	}
	if m.files[0].SHABefore != "sha-one" {
		t.Errorf("sha before = %q", m.files[0].SHABefore)
	}
	st := l.Stats()
	if st.FilesModified != 1 || st.FilesRestored != 1 {
		t.Errorf("stats = %+v", st)
	}
	var restored bool
	for _, e := range m.events {
		if e.Phase == PhaseUndo && strings.HasPrefix(e.Message, "Restored 1 files") {
			restored = true
		}
	}
	if !restored {
		t.Error("no restore event in the undo phase")
	}
}
