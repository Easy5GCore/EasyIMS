package jobs

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

// AgentClient is the agent surface jobs use for privileged work.
type AgentClient interface {
	ReadFile(ctx context.Context, path string) (*agentapi.FileInfo, error)
	StatFiles(ctx context.Context, paths []string) ([]agentapi.FileInfo, error)
	ListFiles(ctx context.Context, dir string) ([]agentapi.FileInfo, error)
	WriteFiles(ctx context.Context, req agentapi.FileWriteBatchRequest) ([]agentapi.FileInfo, error)
	Validate(ctx context.Context, req agentapi.ValidateRequest) (*agentapi.ValidateResponse, error)
	Units(ctx context.Context, names []string) ([]agentapi.UnitStatus, error)
	UnitAction(ctx context.Context, unit, action string) (*agentapi.UnitActionResponse, error)
	ProvisionDB(ctx context.Context, req agentapi.DBProvisionRequest) (*agentapi.DBProvisionResponse, error)
	Prerequisites(ctx context.Context) ([]agentapi.Prerequisite, error)
	// Ringback writes the ringback tone file of a tone zone.
	Ringback(ctx context.Context, zone string) (*agentapi.RingbackResponse, error)
}

// TracedAgent records every agent call made inside a job (found through
// the job log in the call's context) in that job's detailed log: commands
// and validators with their output, unit actions and states, database
// provisioning, and file writes with hashes, size, mode and owner. Secret
// values sent to the agent are registered with the log first, so they are
// scrubbed from everything recorded. Outside jobs it adds nothing.
type TracedAgent struct {
	AgentClient
}

// Trace wraps an agent client.
func Trace(a AgentClient) *TracedAgent { return &TracedAgent{AgentClient: a} }

func failLevel(ctx context.Context) string {
	if isTolerant(ctx) {
		return LevelWarn
	}
	return LevelError
}

func failSuffix(ctx context.Context) string {
	if isTolerant(ctx) {
		return " (ignored)"
	}
	return ""
}

// ReadFile reads a file; jobs record the read (path, size, hash), never the content.
func (t *TracedAgent) ReadFile(ctx context.Context, path string) (*agentapi.FileInfo, error) {
	l := From(ctx)
	if l == nil {
		return t.AgentClient.ReadFile(ctx, path)
	}
	start := time.Now()
	fi, err := t.AgentClient.ReadFile(ctx, path)
	e := Event{Kind: KindRead, Level: LevelDebug, Path: path, DurationMS: time.Since(start).Milliseconds()}
	switch {
	case err != nil && agentapi.IsCode(err, "not_found"):
		e.Message = "Read " + path + ": does not exist"
	case err != nil:
		e.Level, e.Message = LevelWarn, "Read "+path+" failed: "+err.Error()
	case !fi.Exists:
		e.Message = "Read " + path + ": does not exist"
	default:
		size := fi.Size
		if size == 0 {
			size = int64(len(fi.Content))
		}
		e.Message = fmt.Sprintf("Read %s (%s, sha256 %s)", path, fmtSize(size), short(fi.SHA256))
		e.SHAAfter, e.Size = fi.SHA256, &size
	}
	l.Record(e)
	return fi, err
}

// StatFiles checks files; jobs record their hashes.
func (t *TracedAgent) StatFiles(ctx context.Context, paths []string) ([]agentapi.FileInfo, error) {
	l := From(ctx)
	if l == nil {
		return t.AgentClient.StatFiles(ctx, paths)
	}
	start := time.Now()
	fis, err := t.AgentClient.StatFiles(ctx, paths)
	e := Event{Kind: KindRead, Level: LevelDebug, DurationMS: time.Since(start).Milliseconds()}
	if err != nil {
		e.Level, e.Message = LevelWarn, fmt.Sprintf("Checking %d files failed: %s", len(paths), err)
	} else {
		e.Message = fmt.Sprintf("Checked %d files on disk", len(paths))
		var b strings.Builder
		for _, f := range fis {
			if f.Exists {
				fmt.Fprintf(&b, "%s  %s  %s %s  %s\n", short(f.SHA256), fmtMode(f.Mode), fmtOwner(f.Owner, f.Group), fmtSize(f.Size), f.Path)
			} else {
				fmt.Fprintf(&b, "%-12s  %s\n", "(absent)", f.Path)
			}
		}
		e.Output = b.String()
	}
	l.Record(e)
	return fis, err
}

// ListFiles lists a directory; jobs record the count.
func (t *TracedAgent) ListFiles(ctx context.Context, dir string) ([]agentapi.FileInfo, error) {
	l := From(ctx)
	if l == nil {
		return t.AgentClient.ListFiles(ctx, dir)
	}
	fis, err := t.AgentClient.ListFiles(ctx, dir)
	if err != nil {
		l.Record(Event{Kind: KindRead, Level: LevelWarn, Path: dir, Message: "Listing " + dir + " failed: " + err.Error()})
	} else {
		l.Record(Event{Kind: KindRead, Level: LevelDebug, Path: dir, Message: fmt.Sprintf("Listed %s: %d files", dir, len(fis))})
	}
	return fis, err
}

// WriteFiles writes a batch; jobs record each file's before and after state.
func (t *TracedAgent) WriteFiles(ctx context.Context, req agentapi.FileWriteBatchRequest) ([]agentapi.FileInfo, error) {
	l := From(ctx)
	if l == nil {
		return t.AgentClient.WriteFiles(ctx, req)
	}
	l.Secrets(req.Secrets)
	paths := make([]string, len(req.Files))
	for i, f := range req.Files {
		paths[i] = f.Path
	}
	// The state before the write, for the hashes and attributes (not recorded as an event of its own).
	before := map[string]agentapi.FileInfo{}
	if st, err := t.AgentClient.StatFiles(ctx, paths); err == nil {
		for _, f := range st {
			before[f.Path] = f
		}
	}
	start := time.Now()
	out, err := t.AgentClient.WriteFiles(ctx, req)
	dur := time.Since(start)
	if err != nil {
		l.Record(Event{Kind: KindFile, Level: failLevel(ctx), DurationMS: dur.Milliseconds(),
			Message: fmt.Sprintf("Writing %d files failed; none were changed (the batch is atomic): %s%s", len(req.Files), err, failSuffix(ctx)),
			Output:  strings.Join(paths, "\n")})
		return out, err
	}
	after := map[string]agentapi.FileInfo{}
	for _, f := range out {
		after[f.Path] = f
	}
	verb := "Wrote"
	if l.Phase() == PhaseUndo {
		verb = "Restored"
	}
	l.Record(Event{Kind: KindInfo, Level: LevelInfo, DurationMS: dur.Milliseconds(),
		Message: fmt.Sprintf("%s %d files atomically in %s", verb, len(req.Files), fmtDuration(dur))})
	for _, f := range req.Files {
		b, a := before[f.Path], after[f.Path]
		m := writeMeta{mode: fmtMode(a.Mode), owner: fmtOwner(a.Owner, a.Group)}
		if b.Exists {
			m.shaBefore = b.SHA256
			sz := b.Size
			m.sizeBefore = &sz
		}
		if a.Exists {
			m.shaAfter = a.SHA256
			sz := a.Size
			m.sizeAfter = &sz
		}
		e := Event{Kind: KindFile, Level: LevelInfo, Path: f.Path, SHABefore: m.shaBefore, SHAAfter: m.shaAfter, Size: m.sizeAfter,
			Mode: m.mode, Owner: m.owner}
		switch {
		case f.Delete:
			e.Action = "removed"
			if b.Exists {
				m.mode, m.owner = fmtMode(b.Mode), fmtOwner(b.Owner, b.Group)
				e.Mode, e.Owner = m.mode, m.owner
				e.Message = fmt.Sprintf("Removed %s (was %s, sha256 %s)", f.Path, fmtSize(b.Size), short(b.SHA256))
			} else {
				e.Message = "Removed " + f.Path + " (it was already absent)"
			}
		case !b.Exists:
			e.Action = "created"
			e.Message = fmt.Sprintf("Created %s (%s, %s %s, sha256 %s)", f.Path, fmtSize(a.Size), m.mode, m.owner, short(a.SHA256))
		case b.SHA256 == a.SHA256:
			e.Action = "unchanged"
			e.Message = fmt.Sprintf("Rewrote %s with identical content (%s, %s %s)", f.Path, fmtSize(a.Size), m.mode, m.owner)
		default:
			e.Action = "modified"
			e.Message = fmt.Sprintf("Updated %s (%s → %s, sha256 %s → %s, %s %s)", f.Path, fmtSize(b.Size), fmtSize(a.Size), short(b.SHA256), short(a.SHA256), m.mode, m.owner)
			if bm := fmtMode(b.Mode); bm != m.mode {
				e.Message += ", mode was " + bm
			}
			if bo := fmtOwner(b.Owner, b.Group); bo != m.owner {
				e.Message += ", owner was " + bo
			}
		}
		if names := placeholderNames(f.Content); len(names) > 0 {
			e.Fields = map[string]string{"secrets substituted": strings.Join(names, ", ")}
		}
		l.noteWrite(f.Path, m)
		l.Record(e)
	}
	return out, nil
}

func placeholderNames(content string) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range placeholderRe.FindAllString(content, -1) {
		if !seen[m] {
			seen[m] = true
			out = append(out, m)
		}
	}
	sort.Strings(out)
	return out
}

// Validate runs a native validator; jobs record the command, exit code,
// duration and output.
func (t *TracedAgent) Validate(ctx context.Context, req agentapi.ValidateRequest) (*agentapi.ValidateResponse, error) {
	l := From(ctx)
	if l == nil {
		return t.AgentClient.Validate(ctx, req)
	}
	l.Secrets(req.Secrets)
	start := time.Now()
	res, err := t.AgentClient.Validate(ctx, req)
	dur := time.Since(start)
	what := req.Validator + " on " + req.Root + "/" + req.Entry
	if len(req.Overlay) > 0 {
		what += fmt.Sprintf(" (with %d new files staged)", len(req.Overlay))
	}
	if err != nil {
		l.Record(Event{Kind: KindCommand, Level: failLevel(ctx), DurationMS: dur.Milliseconds(),
			Message: "Validation " + what + " could not run: " + err.Error() + failSuffix(ctx)})
		return res, err
	}
	code := res.ExitCode
	e := Event{Kind: KindCommand, Level: LevelInfo, Command: res.Command, ExitCode: &code, Output: res.Output,
		DurationMS: res.Duration.Milliseconds()}
	if res.OK {
		e.Message = fmt.Sprintf("Validation passed: %s (exit %d, %s)", what, code, fmtDuration(res.Duration))
	} else {
		e.Level = failLevel(ctx)
		e.Message = fmt.Sprintf("Validation failed: %s (exit %d, %s)%s", what, code, fmtDuration(res.Duration), failSuffix(ctx))
		if len(res.Issues) > 0 {
			var b []string
			for _, is := range res.Issues {
				loc := is.File
				if is.Line > 0 {
					loc += fmt.Sprintf(":%d", is.Line)
				}
				b = append(b, strings.TrimSpace(loc+" "+is.Severity+": "+is.Message))
			}
			e.Fields = map[string]string{"issues": strings.Join(b, "\n")}
		}
	}
	l.Record(e)
	return res, nil
}

// Units returns unit states; jobs record state changes.
func (t *TracedAgent) Units(ctx context.Context, names []string) ([]agentapi.UnitStatus, error) {
	us, err := t.AgentClient.Units(ctx, names)
	l := From(ctx)
	if l == nil {
		return us, err
	}
	if err != nil {
		l.Record(Event{Kind: KindService, Level: LevelWarn, Message: "Reading the state of " + strings.Join(names, ", ") + " failed: " + err.Error()})
		return us, err
	}
	for _, u := range us {
		l.UnitState(u.Name, u.ActiveState, u.SubState, u.MainPID, u.NRestarts)
	}
	return us, nil
}

// UnitAction controls a unit; jobs record the action, result and state.
func (t *TracedAgent) UnitAction(ctx context.Context, unit, action string) (*agentapi.UnitActionResponse, error) {
	l := From(ctx)
	if l == nil {
		return t.AgentClient.UnitAction(ctx, unit, action)
	}
	start := time.Now()
	res, err := t.AgentClient.UnitAction(ctx, unit, action)
	dur := time.Since(start)
	label := "systemctl " + action + " " + unit
	if action == "daemon-reload" {
		label = "systemctl daemon-reload"
	}
	e := Event{Kind: KindService, Level: LevelInfo, Unit: unit, Action: action, DurationMS: dur.Milliseconds(), Command: label}
	if action == "daemon-reload" {
		e.Unit = ""
	}
	switch {
	case err != nil:
		e.Level, e.Result = failLevel(ctx), "error"
		e.Message = fmt.Sprintf("%s failed after %s: %s%s", label, fmtDuration(dur), err, failSuffix(ctx))
	default:
		e.Result = res.Result
		st := res.Status
		if st.ActiveState != "" {
			e.State = st.ActiveState + " (" + st.SubState + ")"
		}
		e.Message = fmt.Sprintf("%s: %s in %s", label, res.Result, fmtDuration(dur))
		if res.NoOp && res.Result == "done" {
			e.NoOp = true
			e.Message = fmt.Sprintf("%s: nothing to do, %s", label, noOpReason(action))
		}
		if e.State != "" && action != "daemon-reload" {
			e.Message += " — now " + e.State
			if st.MainPID != 0 {
				e.Message += fmt.Sprintf(", PID %d", st.MainPID)
			}
		}
		if res.Result != "done" && res.Result != "" {
			e.Level = failLevel(ctx)
			e.Message += failSuffix(ctx)
		}
		if st.Name != "" && action != "daemon-reload" {
			e.Fields = map[string]string{"unit file": st.UnitFileState, "restarts": fmt.Sprint(st.NRestarts)}
			if st.MainPID != 0 {
				e.Fields["pid"] = fmt.Sprint(st.MainPID)
			}
		}
	}
	l.Record(e)
	if err == nil && res.Status.Name != "" && action != "daemon-reload" {
		// Remember the state so the next poll records only changes.
		l.mu.Lock()
		l.units[unit] = fmt.Sprintf("%s/%s/%d/%d", res.Status.ActiveState, res.Status.SubState, res.Status.MainPID, res.Status.NRestarts)
		l.mu.Unlock()
	}
	return res, err
}

// noOpReason says why a unit action changed nothing.
func noOpReason(action string) string {
	switch action {
	case "start":
		return "it was already running"
	case "stop":
		return "it wasn't running"
	case "enable":
		return "it was already enabled"
	case "disable":
		return "it was already disabled"
	}
	return "it was already in that state"
}

// ProvisionDB creates a database and account; jobs record what was done
// (never the password).
func (t *TracedAgent) ProvisionDB(ctx context.Context, req agentapi.DBProvisionRequest) (*agentapi.DBProvisionResponse, error) {
	l := From(ctx)
	if l == nil {
		return t.AgentClient.ProvisionDB(ctx, req)
	}
	l.Secret("db."+req.User+".password", req.Password)
	start := time.Now()
	res, err := t.AgentClient.ProvisionDB(ctx, req)
	dur := time.Since(start)
	e := Event{Kind: KindDatabase, Level: LevelInfo, Database: req.Database, DurationMS: dur.Milliseconds(),
		Fields: map[string]string{"account": req.User + "@localhost"}}
	if len(req.Schemas) > 0 {
		e.Fields["schemas requested"] = strings.Join(req.Schemas, ", ")
	}
	var seeds []string
	for _, s := range req.Seed {
		seeds = append(seeds, fmt.Sprintf("%s (%d rows)", s.Table, len(s.Rows)))
	}
	if len(seeds) > 0 {
		e.Fields["seed data"] = strings.Join(seeds, ", ")
	}
	if err != nil {
		e.Level = failLevel(ctx)
		e.Message = fmt.Sprintf("Provisioning database %s (account %s) failed after %s: %s%s", req.Database, req.User, fmtDuration(dur), err, failSuffix(ctx))
		l.Record(e)
		return res, err
	}
	state := "already existed"
	if res.Created {
		state = "created"
	}
	e.Action = state
	e.Message = fmt.Sprintf("Database %s and account %s: %s; password set from the secret store", req.Database, req.User, state)
	if len(res.LoadedSchemas) > 0 {
		e.Message += "; loaded schemas " + strings.Join(res.LoadedSchemas, ", ")
		e.Fields["schemas loaded"] = strings.Join(res.LoadedSchemas, ", ")
	} else if len(req.Schemas) > 0 {
		e.Message += "; schemas already loaded"
	}
	if len(res.SeededTables) > 0 {
		e.Message += "; seeded " + strings.Join(res.SeededTables, ", ")
		e.Fields["tables seeded"] = strings.Join(res.SeededTables, ", ")
	}
	e.Message += " (" + fmtDuration(dur) + ")"
	l.Record(e)
	return res, nil
}

// Prerequisites checks installed software; jobs record the result.
func (t *TracedAgent) Prerequisites(ctx context.Context) ([]agentapi.Prerequisite, error) {
	pre, err := t.AgentClient.Prerequisites(ctx)
	l := From(ctx)
	if l == nil {
		return pre, err
	}
	if err != nil {
		l.Record(Event{Kind: KindCommand, Level: failLevel(ctx), Message: "Checking installed software failed: " + err.Error()})
		return pre, err
	}
	var b strings.Builder
	missing := 0
	for _, p := range pre {
		mark := "installed"
		if !p.Installed {
			mark = "MISSING"
			missing++
		}
		fmt.Fprintf(&b, "%-10s %-24s %s", mark, p.Name, p.Detail)
		if p.Group != "" {
			fmt.Fprintf(&b, " [%s]", p.Group)
		}
		b.WriteString("\n")
	}
	// Debug level: the caller decides which of them it needs.
	e := Event{Kind: KindInfo, Level: LevelDebug, Output: b.String(), Message: fmt.Sprintf("Checked %d software prerequisites", len(pre))}
	if missing > 0 {
		e.Message += fmt.Sprintf(" (%d not installed)", missing)
	}
	l.Record(e)
	return pre, nil
}
