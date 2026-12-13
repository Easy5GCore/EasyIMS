package chfgw

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	dia "github.com/paulmataruso/easyims/internal/diameter"
)

// Session state on disk (state.dir): one JSON file per open session,
// rewritten (to a temporary file, synced, then renamed over the old one)
// before the CCA that changed it goes out, and removed when the session
// closes. A restart or an upgrade then loses no call: at start the
// gateway reads the files back, and the next CCR-Update or
// CCR-Termination reaches the CHF resource the session had, with the next
// invocation sequence number. The answer to the last request is kept too,
// so a retransmission of it after the restart gets the same answer
// instead of being charged again.

// savedVersion is the session file format.
const savedVersion = 1

// savedSession is a session as written to disk.
type savedSession struct {
	V          int          `json:"v"`
	ID         string       `json:"id"`
	Peer       string       `json:"peer"`
	Sub        savedSub     `json:"sub"`
	Token      string       `json:"token"`
	APIRoot    string       `json:"api_root"`
	RootSource string       `json:"root_source"`
	Resource   string       `json:"resource"`
	Failover   bool         `json:"failover,omitempty"`
	Seq        uint32       `json:"seq"`
	LocalSeq   uint32       `json:"local_seq"`
	Window     uint32       `json:"window"`
	Reauth     bool         `json:"reauth,omitempty"`
	LastSeen   time.Time    `json:"last_seen"`
	LastNumber *uint32      `json:"last_number,omitempty"`
	LastAnswer *savedAnswer `json:"last_answer,omitempty"`
	Usage      usage        `json:"usage"`
}

type savedSub struct {
	ID   string `json:"id"`
	GPSI string `json:"gpsi,omitempty"`
	IMSI string `json:"imsi,omitempty"`
}

type savedAnswer struct {
	ResultCode uint32    `json:"result_code"`
	MSCC       []dia.AVP `json:"mscc,omitempty"`
	CCFH       *uint32   `json:"ccfh,omitempty"`
	Failover   bool      `json:"failover,omitempty"`
	Reason     string    `json:"reason,omitempty"`
}

// stateDir writes and reads the session files.
type stateDir struct {
	dir string // {state.dir}/sessions

	mu        sync.Mutex
	writes    uint64
	errors    uint64
	lastErr   string
	lastErrAt time.Time
}

func newStateDir(root string) (*stateDir, error) {
	d := &stateDir{dir: filepath.Join(root, "sessions")}
	if err := os.MkdirAll(d.dir, 0o700); err != nil {
		return nil, fmt.Errorf("state.dir: %w", err)
	}
	return d, nil
}

// fileName is the session's file: a hash of its Session-Id, which may hold
// any character.
func (d *stateDir) fileName(id string) string {
	h := sha256.Sum256([]byte(id))
	return filepath.Join(d.dir, hex.EncodeToString(h[:16])+".json")
}

// snapshot is the session as saved. The caller holds s.mu.
func (s *session) snapshot() savedSession {
	out := savedSession{
		V: savedVersion, ID: s.id, Peer: s.peer, Sub: savedSub{ID: s.sub.ID, GPSI: s.sub.GPSI, IMSI: s.sub.IMSI},
		Token: s.token, APIRoot: s.apiRoot, RootSource: s.rootSource, Resource: s.resourceURI, Failover: s.failover,
		Seq: s.seq, LocalSeq: s.localSeq, Window: s.window, Reauth: s.reauth.Load(),
		LastSeen: time.Unix(0, s.lastSeen.Load()).UTC(), Usage: s.usage,
	}
	if s.lastAnswer != nil {
		n := s.lastNumber
		out.LastNumber = &n
		a := s.lastAnswer
		out.LastAnswer = &savedAnswer{ResultCode: a.ResultCode, MSCC: a.MSCC, CCFH: a.CCFH, Failover: a.Failover, Reason: a.Reason}
	}
	return out
}

// restore is the session a file describes.
func (v savedSession) restore() *session {
	s := &session{
		id: v.ID, peer: v.Peer, sub: subscriber{ID: v.Sub.ID, GPSI: v.Sub.GPSI, IMSI: v.Sub.IMSI}, token: v.Token,
		apiRoot: v.APIRoot, rootSource: v.RootSource, resourceURI: v.Resource, failover: v.Failover,
		seq: v.Seq, localSeq: v.LocalSeq, window: v.Window, usage: v.Usage, restored: true,
	}
	s.reauth.Store(v.Reauth)
	s.lastSeen.Store(v.LastSeen.UnixNano())
	if v.LastAnswer != nil && v.LastNumber != nil {
		s.lastNumber = *v.LastNumber
		s.lastAnswer = &answer{ResultCode: v.LastAnswer.ResultCode, MSCC: v.LastAnswer.MSCC, CCFH: v.LastAnswer.CCFH,
			Failover: v.LastAnswer.Failover, Reason: v.LastAnswer.Reason}
	}
	return s
}

// save writes the session's file. The caller holds s.mu.
func (d *stateDir) save(s *session) error {
	b, err := json.Marshal(s.snapshot())
	if err != nil {
		return d.fail(err)
	}
	name := d.fileName(s.id)
	tmp := name + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return d.fail(err)
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, name)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return d.fail(err)
	}
	d.mu.Lock()
	d.writes++
	d.mu.Unlock()
	return nil
}

// remove deletes the session's file.
func (d *stateDir) remove(id string) error {
	err := os.Remove(d.fileName(id))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return d.fail(err)
	}
	return nil
}

func (d *stateDir) fail(err error) error {
	d.mu.Lock()
	d.errors++
	d.lastErr, d.lastErrAt = err.Error(), time.Now()
	d.mu.Unlock()
	return err
}

// status is the counters for /v1/status.
func (d *stateDir) status() (writes, errs uint64, lastErr string, lastErrAt time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.writes, d.errors, d.lastErr, d.lastErrAt
}

// load reads every session file. Unreadable files are reported and
// removed: a session the gateway can't read is one it can't carry on.
func (d *stateDir) load() (out []savedSession, bad []error) {
	ents, err := os.ReadDir(d.dir)
	if err != nil {
		return nil, []error{d.fail(err)}
	}
	for _, e := range ents {
		name := filepath.Join(d.dir, e.Name())
		if e.IsDir() {
			continue
		}
		if strings.HasSuffix(e.Name(), ".tmp") {
			_ = os.Remove(name) // a write cut short; the previous file stands
			continue
		}
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		b, err := os.ReadFile(name)
		var v savedSession
		if err == nil {
			err = json.Unmarshal(b, &v)
		}
		if err == nil && (v.V != savedVersion || v.ID == "" || v.Resource == "" || v.Token == "") {
			err = errors.New("not a session file of this version")
		}
		if err != nil {
			bad = append(bad, fmt.Errorf("%s: %w", e.Name(), err))
			_ = os.Remove(name)
			continue
		}
		out = append(out, v)
	}
	return out, bad
}
