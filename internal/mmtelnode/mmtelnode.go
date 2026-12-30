// Package mmtelnode is this node's half of the MMTel Server component: the
// easyims-mmtel daemon is built from the module EasyCore-MMTel at a tag
// (ADR-0047), and EasyManager can upgrade it to another tag of the same
// configuration schema, or roll it back, on one node without an EasyIMS
// release.
//
// The root side is two host jobs (mmtel.upgrade, mmtel.rollback) that run
// packaging/mmtel/install-mmtel.sh; the API side reads what is installed from
// the build directories, lists the repository's tags, and queues the jobs.
// Like the release jobs, the jobs are files, so a standby (read-only
// database) serves and follows them too.
package mmtelnode

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/hostjob"
	"github.com/Easy5GCore/EasyCore-MMTel/daemon"

	_ "github.com/paulmataruso/easyims/internal/haprod" // the HA module's EasyIMS names
)

// Job kinds.
const (
	KindUpgrade  = "mmtel.upgrade"
	KindRollback = "mmtel.rollback"
	// lock keeps the two kinds from running together.
	lock = "mmtel.component"
)

// IsKind reports whether kind is one of this package's.
func IsKind(kind string) bool { return kind == KindUpgrade || kind == KindRollback }

// Stable error codes (the text of a failed job starts with one).
const (
	CodeSchema      = "mmtel.schema"
	CodeBusy        = "mmtel.busy"
	CodeNoPrevious  = "mmtel.no_previous"
	CodeUnreachable = "mmtel.repo_unreachable"
	CodeMismatch    = "mmtel.commit_mismatch"
	CodeBuild       = "mmtel.build_failed"
	CodeRestart     = "mmtel.restart_failed"
	CodeFailed      = "mmtel.failed"
)

var (
	// TagRe is a release tag: v<major>.<minor>.<patch>, nothing after it.
	TagRe = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)
	// CommitRe is a full commit id.
	CommitRe  = regexp.MustCompile(`^[0-9a-f]{40}$`)
	progressR = regexp.MustCompile(`^mmtel: \[([0-9]{1,3})%\] (.*)$`)
)

// Env is where things are on a node (the zero value of each field is the
// product's default).
type Env struct {
	// StateDir is /var/lib/easyims (the host jobs live in <StateDir>/hostjobs).
	StateDir string
	// InstallerDir holds install-mmtel.sh, source.env and the bundled build.
	InstallerDir string
	// BuildsDir holds the builds and the current and previous links.
	BuildsDir string
	// BinLink is /usr/bin/easyims-mmtel.
	BinLink string
	// Product names the hostjob audit and units (easyims).
	Product string
	// Ctl is the product's ctl binary (the detached units run "hostjob run ID" with it).
	Ctl string
	// Exec runs the installer; nil runs it with os/exec. It calls onLine for every output line.
	Exec func(ctx context.Context, argv []string, onLine func(string)) error
	// LsRemote lists the remote's tags ("git ls-remote --tags"); nil runs git.
	LsRemote func(ctx context.Context, repo string) ([]byte, error)
	// Unit is the systemd unit of the daemon.
	Unit string
}

func (e Env) stateDir() string { return orDefault(e.StateDir, "/var/lib/easyims") }
func (e Env) installerDir() string {
	return orDefault(e.InstallerDir, "/usr/lib/easyims/mmtel-installer")
}
func (e Env) buildsDir() string { return orDefault(e.BuildsDir, "/usr/lib/easyims/mmtel") }
func (e Env) binLink() string   { return orDefault(e.BinLink, "/usr/bin/easyims-mmtel") }
func (e Env) UnitName() string  { return orDefault(e.Unit, "easyims-mmtel.service") }
func (e Env) script() string    { return filepath.Join(e.installerDir(), "install-mmtel.sh") }
func (e Env) sourceEnv() string { return filepath.Join(e.installerDir(), "source.env") }
func (e Env) jobsDir() string   { return filepath.Join(e.stateDir(), "hostjobs") }
func (e Env) auditPath() string { return filepath.Join(e.stateDir(), "hostjobs.jsonl") }
func orDefault(s, d string) string {
	if s != "" {
		return s
	}
	return d
}

// Build is one installed build (build.json).
type Build struct {
	Tag     string    `json:"tag"`
	Commit  string    `json:"commit"`
	Schema  int       `json:"schema"`
	BuiltAt time.Time `json:"built_at"`
}

// Pin is what this EasyIMS release pins (source.env) and renders.
type Pin struct {
	Repo   string `json:"repo"`
	Tag    string `json:"tag"`
	Commit string `json:"commit"`
	Schema int    `json:"schema" doc:"The mmtel.yaml schema this EasyIMS renders (the minor version of the tag)."`
}

// Running is what the daemon's binary reports about itself.
type Running struct {
	Version string `json:"version"`
	Commit  string `json:"commit"`
}

// ReadBuild reads a build directory's build.json (nil when it has none).
func ReadBuild(dir string) *Build {
	b, err := os.ReadFile(filepath.Join(dir, "build.json"))
	if err != nil {
		return nil
	}
	var out Build
	if json.Unmarshal(b, &out) != nil || out.Tag == "" {
		return nil
	}
	return &out
}

// Installed is the current build, nil when the installer has not run here.
func (e Env) Installed() *Build { return ReadBuild(filepath.Join(e.buildsDir(), "current")) }

// Previous is the build kept for a rollback.
func (e Env) Previous() *Build { return ReadBuild(filepath.Join(e.buildsDir(), "previous")) }

// Pinned reads source.env. The schema is the one this API renders.
func (e Env) Pinned() Pin {
	p := Pin{Schema: daemon.Schema}
	f, err := os.Open(e.sourceEnv())
	if err != nil {
		return p
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		k, v, ok := strings.Cut(strings.TrimSpace(sc.Text()), "=")
		if !ok {
			continue
		}
		switch k {
		case "SOURCE_REPO":
			p.Repo = v
		case "SOURCE_TAG":
			p.Tag = v
		case "SOURCE_REF":
			p.Commit = v
		}
	}
	return p
}

// ParseVersionLine parses "easyims-mmtel <tag> <commit> schema <N>".
func ParseVersionLine(s string) (Running, int, bool) {
	f := strings.Fields(s)
	if len(f) != 5 || f[0] != "easyims-mmtel" || f[3] != "schema" {
		return Running{}, 0, false
	}
	n, err := strconv.Atoi(f[4])
	if err != nil {
		return Running{}, 0, false
	}
	return Running{Version: f[1], Commit: f[2]}, n, true
}

// RunningBuild asks the installed binary what it is (nil when it cannot answer).
// The service restarts on a binary change, so the binary the unit runs is the
// one /usr/bin/easyims-mmtel names.
func (e Env) RunningBuild(ctx context.Context) *Running {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, e.binLink(), "-version").Output()
	if err != nil {
		return nil
	}
	r, _, ok := ParseVersionLine(strings.TrimSpace(string(out)))
	if !ok {
		return nil
	}
	return &r
}

// ----------------------------------------------------------------------- tags

// Tag is one release tag of the repository.
type Tag struct {
	Tag        string `json:"tag"`
	Commit     string `json:"commit" doc:"The commit the tag names (an annotated tag is peeled)."`
	Schema     int    `json:"schema" doc:"The configuration schema the tag reads: its minor version."`
	Compatible bool   `json:"compatible" doc:"The schema is the one this EasyIMS renders."`
}

// ParseTags reads "git ls-remote --tags" output: only vX.Y.Z tags, an
// annotated tag's peeled (^{}) line giving the commit, newest first.
func ParseTags(out []byte, pinSchema int) []Tag {
	direct := map[string]string{}
	peeled := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		sha, ref, ok := strings.Cut(sc.Text(), "\t")
		if !ok || !strings.HasPrefix(ref, "refs/tags/") || !CommitRe.MatchString(sha) {
			continue
		}
		name := strings.TrimPrefix(ref, "refs/tags/")
		if p, isPeeled := strings.CutSuffix(name, "^{}"); isPeeled {
			peeled[p] = sha
		} else {
			direct[name] = sha
		}
	}
	var tags []Tag
	for name, sha := range direct {
		m := TagRe.FindStringSubmatch(name)
		if m == nil {
			continue
		}
		if p, ok := peeled[name]; ok {
			sha = p
		}
		minor, _ := strconv.Atoi(m[2])
		tags = append(tags, Tag{Tag: name, Commit: sha, Schema: minor, Compatible: minor == pinSchema})
	}
	sort.Slice(tags, func(i, j int) bool { return TagLess(tags[j].Tag, tags[i].Tag) })
	return tags
}

// TagSchema is the configuration schema a vX.Y.Z tag reads: its minor version (0 for a malformed tag).
func TagSchema(tag string) int { return tagNums(tag)[1] }

// TagLess orders two vX.Y.Z tags.
func TagLess(a, b string) bool {
	x, y := tagNums(a), tagNums(b)
	for i := range x {
		if x[i] != y[i] {
			return x[i] < y[i]
		}
	}
	return false
}

func tagNums(t string) [3]int {
	var n [3]int
	m := TagRe.FindStringSubmatch(t)
	if m == nil {
		return n
	}
	for i := range n {
		n[i], _ = strconv.Atoi(m[i+1])
	}
	return n
}

// TagList is the answer to listing the tags.
type TagList struct {
	Repo      string
	FetchedAt time.Time
	Tags      []Tag
}

// ErrUnreachable is a repository that cannot be listed.
var ErrUnreachable = errors.New("the repository cannot be listed")

// tagTTL is how long a listing is reused (EasyManager polls).
const tagTTL = 30 * time.Second

// Tags lists the repository's tags.
func (e Env) Tags(ctx context.Context) (*TagList, error) {
	pin := e.Pinned()
	if pin.Repo == "" {
		return nil, fmt.Errorf("%w: source.env names no repository", ErrUnreachable)
	}
	ls := e.LsRemote
	if ls == nil {
		ls = gitLsRemote
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := ls(ctx, pin.Repo)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	return &TagList{Repo: pin.Repo, FetchedAt: time.Now().UTC(), Tags: ParseTags(out, pin.Schema)}, nil
}

// Tags lists the repository's tags, reusing an answer of the last 30 seconds.
func (m *Manager) Tags(ctx context.Context) (*TagList, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.tags != nil && time.Since(m.tags.FetchedAt) < tagTTL {
		return m.tags, nil
	}
	l, err := m.Env.Tags(ctx)
	if err != nil {
		return nil, err
	}
	m.tags = l
	return l, nil
}

func gitLsRemote(ctx context.Context, repo string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", "ls-remote", "--tags", repo)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=true")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git ls-remote: %v: %s", err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// ------------------------------------------------------------------ job kinds

// UpgradeArgs are the arguments of mmtel.upgrade.
type UpgradeArgs struct {
	Ref            string `json:"ref"`
	ExpectedCommit string `json:"expected_commit"`
}

// Validate implements hostjob.Validator.
func (a *UpgradeArgs) Validate() error {
	if !TagRe.MatchString(a.Ref) {
		return errors.New("ref must be a tag like v0.1.1")
	}
	if !CommitRe.MatchString(a.ExpectedCommit) {
		return errors.New("expected_commit must be 40 lower-case hex digits")
	}
	return nil
}

// RollbackArgs are the arguments of mmtel.rollback.
type RollbackArgs struct{}

// Validate implements hostjob.Validator.
func (a *RollbackArgs) Validate() error { return nil }

// Result is what a job did.
type Result struct {
	Installed *Build `json:"installed,omitempty"`
	Previous  *Build `json:"previous,omitempty"`
}

// Register adds the kinds to reg.
func (e Env) Register(reg *hostjob.Registry) error {
	for _, k := range []hostjob.Kind{
		// Detached: each runs in its own transient unit, like release.install. The agent's
		// sandbox (RestrictSUIDSGID among others) answers openat2() with ENOSYS, and GNU
		// tar then cannot unpack the Go toolchain; a job outside it builds like an install.
		{Name: KindUpgrade, Validate: hostjob.Typed[UpgradeArgs](), Run: e.runUpgrade, Timeout: 30 * time.Minute, Lock: lock, Detach: true},
		{Name: KindRollback, Validate: hostjob.Typed[RollbackArgs](), Run: e.runRollback, Timeout: 5 * time.Minute, Lock: lock, Detach: true},
	} {
		if err := reg.Register(k); err != nil {
			return err
		}
	}
	return nil
}

// NewRegistry returns a registry holding only these kinds.
func (e Env) NewRegistry() *hostjob.Registry {
	reg := hostjob.NewRegistry()
	if err := e.Register(reg); err != nil {
		panic(err) // a programming error: the kinds are static
	}
	return reg
}

func (e Env) runUpgrade(ctx context.Context, c *hostjob.Call) (json.RawMessage, error) {
	a, err := hostjob.DecodeArgs[UpgradeArgs](c.Args)
	if err != nil {
		return nil, err
	}
	return e.runScript(ctx, c, "--tag", a.Ref, "--commit", a.ExpectedCommit)
}

func (e Env) runRollback(ctx context.Context, c *hostjob.Call) (json.RawMessage, error) {
	return e.runScript(ctx, c, "--rollback")
}

// codeOfExit maps install-mmtel.sh's exit codes to the stable codes.
func codeOfExit(n int) string {
	switch n {
	case 4:
		return CodeBusy
	case 5:
		return CodeMismatch
	case 6:
		return CodeUnreachable
	case 7:
		return CodeBuild
	case 8:
		return CodeRestart
	case 9:
		return CodeNoPrevious
	case 10:
		return CodeSchema
	}
	return CodeFailed
}

// ExitError is a script that ended with a non-zero status.
type ExitError struct{ Code int }

func (e *ExitError) Error() string { return "exit status " + strconv.Itoa(e.Code) }

func (e Env) runScript(ctx context.Context, c *hostjob.Call, args ...string) (json.RawMessage, error) {
	argv := append([]string{e.script()}, args...)
	last := ""
	on := func(line string) {
		line = strings.TrimSpace(line)
		if line == "" {
			return
		}
		if m := progressR.FindStringSubmatch(line); m != nil {
			n, _ := strconv.Atoi(m[1])
			c.Report(m[2], n)
		}
		c.Logf("%s", line)
		last = strings.TrimPrefix(line, "mmtel: ")
	}
	c.Report("Starting the installer", 1)
	run := e.Exec
	if run == nil {
		run = execScript
	}
	if err := run(ctx, argv, on); err != nil {
		var ee *ExitError
		if errors.As(err, &ee) {
			return nil, fmt.Errorf("%s: %s", codeOfExit(ee.Code), orStr(last, err.Error()))
		}
		return nil, fmt.Errorf("%s: %v", CodeFailed, err)
	}
	c.Report("Done", 100)
	b, _ := json.Marshal(Result{Installed: e.Installed(), Previous: e.Previous()})
	return b, nil
}

func orStr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func execScript(ctx context.Context, argv []string, on func(string)) error {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	done := make(chan struct{})
	go func() {
		defer close(done)
		sc := bufio.NewScanner(pr)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		for sc.Scan() {
			on(sc.Text())
		}
	}()
	err := cmd.Run()
	_ = pw.Close()
	<-done
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return &ExitError{Code: ee.ExitCode()}
	}
	return err
}

// ---------------------------------------------------------------- the manager

// Manager is the API's side: it queues the root jobs and reads their state
// from the job files, so it works on a standby and across a restart of the API.
type Manager struct {
	Env Env
	// Kick asks the agent to start a queued job now (the agent also sweeps by
	// itself every few seconds); nil: wait for the sweep.
	Kick func(ctx context.Context, id string) error

	mu   sync.Mutex
	tags *TagList
}

func (m *Manager) submitter() *hostjob.Submitter {
	return &hostjob.Submitter{
		Store:    &hostjob.Store{FS: hostjob.OSFS{}, Dir: m.Env.jobsDir()},
		Registry: m.Env.NewRegistry(),
		Clock:    hostjob.SystemClock{},
	}
}

// Submit queues a job and asks the agent to start it.
func (m *Manager) Submit(ctx context.Context, kind string, args any, actor hostjob.Actor, idem string) (*hostjob.Job, error) {
	j, created, err := m.submitter().Submit(hostjob.Submission{Kind: kind, Args: args, Actor: actor, IdempotencyKey: idem})
	if err != nil {
		return nil, err
	}
	if created && m.Kick != nil {
		_ = m.Kick(ctx, j.Request.ID) // a failed kick is not an error: the agent's sweep starts the job
	}
	return j, nil
}

// Job returns one job.
func (m *Manager) Job(id string) (*hostjob.Job, error) { return m.submitter().Get(id) }

// Latest is the newest MMTel job (nil when there has been none).
func (m *Manager) Latest() (*hostjob.Job, error) {
	all, err := m.submitter().List()
	if err != nil {
		return nil, err
	}
	var best *hostjob.Job
	for i := range all {
		if !IsKind(all[i].Request.Kind) {
			continue
		}
		if best == nil || all[i].Request.Created.After(best.Request.Created) {
			best = &all[i]
		}
	}
	return best, nil
}

// Busy reports whether an MMTel job is queued or running.
func (m *Manager) Busy() (bool, error) {
	j, err := m.Latest()
	if err != nil || j == nil {
		return false, err
	}
	return !j.State.Status.Terminal(), nil
}

// Executor is the root side for tests and the ctl: the executor of this
// package's kinds alone.
func (e Env) Executor(uids []int) *hostjob.Executor {
	return &hostjob.Executor{
		Product:     orDefault(e.Product, "easyims"),
		Store:       &hostjob.Store{FS: hostjob.OSFS{}, Dir: e.jobsDir()},
		Registry:    e.NewRegistry(),
		Systemd:     hostjob.ExecSystemd{},
		Clock:       hostjob.SystemClock{},
		Command:     []string{orDefault(e.Ctl, "/usr/bin/easyimsctl"), "hostjob"},
		AllowedUIDs: uids,
		AuditPath:   e.auditPath(),
	}
}

// StateOf maps a host job's state to EasyIMS's own job status values
// (internal/jobs): pending, running, succeeded, failed, rolled_back.
func StateOf(s hostjob.Status) string {
	switch s {
	case hostjob.Queued:
		return "pending"
	case hostjob.Running, hostjob.AwaitingConfirm:
		return "running"
	case hostjob.Succeeded:
		return "succeeded"
	case hostjob.Reverted:
		return "rolled_back"
	}
	return "failed" // failed, canceled
}
