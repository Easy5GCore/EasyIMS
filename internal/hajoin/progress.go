package hajoin

import (
	"bytes"
	"strings"
	"sync"
	"time"
)

// Progress is a pairing command's progress as the web UI shows it: the
// steps of `easyims-agent ha adopt|join|dissolve|...` with their notes.
// It holds no secret (the commands never print one).
type Progress struct {
	// Kind is the command: adopt, join, bundle, send, dissolve, replace,
	// upstream, transit-bfd.
	Kind string `json:"kind"`
	// State is idle, running, failed or done.
	State string `json:"state"`
	// DryRun: the steps are what the command would do.
	DryRun  bool      `json:"dry_run,omitempty"`
	Title   string    `json:"title,omitempty"`
	Steps   []Step    `json:"steps"`
	Error   string    `json:"error,omitempty"`
	Started time.Time `json:"started,omitzero"`
	Updated time.Time `json:"updated,omitzero"`
}

// Step is one step.
type Step struct {
	Name string `json:"name"`
	// State is pending, running, done or failed.
	State string `json:"state"`
	// Disrupts says what the step interrupts on a live node.
	Disrupts string   `json:"disrupts,omitempty"`
	Notes    []string `json:"notes,omitempty"`
}

// Progress states.
const (
	StateIdle    = "idle"
	StateRunning = "running"
	StateFailed  = "failed"
	StateDone    = "done"
)

// Recorder turns a pairing command's step log (hapair's "Step i/n: name",
// "  disrupts: ...", "  - note", "  FAILED: ...") into Progress. It is the
// command's io.Writer; OnChange (optional) gets a copy after every line.
type Recorder struct {
	mu       sync.Mutex
	p        Progress
	buf      []byte
	now      func() time.Time
	OnChange func(Progress)
}

// NewRecorder starts a progress of kind, pre-filled with the step names
// when known (pending).
func NewRecorder(kind string, steps []string, dryRun bool, now func() time.Time) *Recorder {
	if now == nil {
		now = time.Now
	}
	r := &Recorder{now: now}
	r.p = Progress{Kind: kind, State: StateRunning, DryRun: dryRun, Started: now().UTC(), Updated: now().UTC(), Steps: []Step{}}
	for _, s := range steps {
		r.p.Steps = append(r.p.Steps, Step{Name: s, State: "pending"})
	}
	return r
}

// Write takes log output; complete lines are parsed.
func (r *Recorder) Write(b []byte) (int, error) {
	r.mu.Lock()
	r.buf = append(r.buf, b...)
	changed := false
	for {
		i := bytes.IndexByte(r.buf, '\n')
		if i < 0 {
			break
		}
		line := string(r.buf[:i])
		r.buf = r.buf[i+1:]
		if r.line(line) {
			changed = true
		}
	}
	p := r.snapshotLocked()
	fn := r.OnChange
	r.mu.Unlock()
	if changed && fn != nil {
		fn(p)
	}
	return len(b), nil
}

// line parses one log line; it reports whether the progress changed.
func (r *Recorder) line(l string) bool {
	if strings.TrimSpace(l) == "" {
		return false
	}
	r.p.Updated = r.now().UTC()
	cur := r.current()
	switch {
	case strings.HasPrefix(l, "Step "):
		name := l
		if i := strings.Index(l, ": "); i >= 0 {
			name = l[i+2:]
		}
		if cur >= 0 && r.p.Steps[cur].State == "running" {
			r.p.Steps[cur].State = "done"
		}
		idx := -1
		for i, s := range r.p.Steps {
			if s.Name == name && s.State == "pending" {
				idx = i
				break
			}
		}
		if idx < 0 {
			r.p.Steps = append(r.p.Steps, Step{Name: name})
			idx = len(r.p.Steps) - 1
		}
		r.p.Steps[idx].State = "running"
		r.p.Steps[idx].Notes = nil
	case strings.HasPrefix(l, "  disrupts: ") && cur >= 0:
		r.p.Steps[cur].Disrupts = strings.TrimPrefix(l, "  disrupts: ")
	case strings.HasPrefix(l, "  FAILED: ") && cur >= 0:
		r.p.Steps[cur].State = "failed"
		r.p.Error = strings.TrimPrefix(l, "  FAILED: ")
	case strings.HasPrefix(l, "  - ") && cur >= 0:
		r.p.Steps[cur].Notes = append(r.p.Steps[cur].Notes, strings.TrimPrefix(l, "  - "))
	case cur < 0 && r.p.Title == "":
		r.p.Title = strings.TrimSpace(l)
	case cur >= 0:
		r.p.Steps[cur].Notes = append(r.p.Steps[cur].Notes, strings.TrimSpace(l))
	default:
		return false
	}
	return true
}

// current is the index of the step the log is in (the last that started).
func (r *Recorder) current() int {
	for i := len(r.p.Steps) - 1; i >= 0; i-- {
		if r.p.Steps[i].State != "pending" {
			return i
		}
	}
	return -1
}

// Finish ends the progress with the command's result.
func (r *Recorder) Finish(err error) Progress {
	r.mu.Lock()
	if len(r.buf) > 0 {
		r.line(string(r.buf))
		r.buf = nil
	}
	r.p.Updated = r.now().UTC()
	cur := r.current()
	if err != nil {
		r.p.State = StateFailed
		if r.p.Error == "" {
			r.p.Error = err.Error()
		}
		if cur >= 0 && r.p.Steps[cur].State == "running" {
			r.p.Steps[cur].State = "failed"
		}
	} else {
		r.p.State = StateDone
		if cur >= 0 && r.p.Steps[cur].State == "running" {
			r.p.Steps[cur].State = "done"
		}
	}
	p := r.snapshotLocked()
	fn := r.OnChange
	r.mu.Unlock()
	if fn != nil {
		fn(p)
	}
	return p
}

// Snapshot is the progress now.
func (r *Recorder) Snapshot() Progress {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.snapshotLocked()
}

func (r *Recorder) snapshotLocked() Progress {
	p := r.p
	p.Steps = make([]Step, len(r.p.Steps))
	for i, s := range r.p.Steps {
		s.Notes = append([]string(nil), s.Notes...)
		p.Steps[i] = s
	}
	return p
}
