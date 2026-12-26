package audit

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// The spool keeps audit entries written where the audit table cannot be:
// an HA standby, whose MariaDB is a read-only replica (the Leave the pair
// dialog on its standby page), and the root CLI. The next API start that
// can write the table imports them (with the time they happened) and
// removes the file. Every spooled entry also goes to the journal at once.

// SpoolName is the spool's file name in the API's state directory.
const SpoolName = "audit-spool.jsonl"

// SpoolPath is the spool in stateDir.
func SpoolPath(stateDir string) string { return filepath.Join(stateDir, SpoolName) }

// spooled is one line of the spool.
type spooled struct {
	At    time.Time `json:"at"`
	Entry Entry     `json:"entry"`
}

// AppendSpool appends e (details redacted) to the spool at path, created
// 0640 and owned like its directory (the API's), so the API can import it
// when root wrote it.
func AppendSpool(path string, at time.Time, e Entry) error {
	if e.Details != nil {
		d, _ := Redact(e.Details).(map[string]any)
		e.Details = d
	}
	b, err := json.Marshal(spooled{At: at.UTC(), Entry: e})
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o640)
	if err != nil {
		return err
	}
	if fi, err := os.Stat(filepath.Dir(path)); err == nil {
		if st, ok := fi.Sys().(*syscall.Stat_t); ok && os.Geteuid() == 0 {
			_ = f.Chown(int(st.Uid), int(st.Gid))
		}
	}
	// The importer holds the lock while it reads and empties the spool.
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()
		return err
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// ImportSpool writes the spooled entries into the audit log, each with
// details.at (when it happened) and details.spooled, then empties the spool.
// A line that does not parse is skipped. Entries written before a failure
// stay written; the rest stays for the next import. The spool is locked
// throughout and emptied, never removed, so an entry the root CLI appends
// meanwhile waits for the lock and is kept.
func (l *Logger) ImportSpool(ctx context.Context, path string) (int, error) {
	return ImportSpool(ctx, path, l.Write)
}

// ImportSpool is Logger.ImportSpool with the writer given.
func ImportSpool(ctx context.Context, path string, write func(context.Context, Entry) error) (int, error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return 0, err
	}
	b, err := io.ReadAll(f)
	if err != nil {
		return 0, err
	}
	keep := func(rest []byte) error {
		if err := f.Truncate(0); err != nil {
			return err
		}
		_, err := f.WriteAt(rest, 0)
		return err
	}
	n := 0
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	var rest [][]byte
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var s spooled
		if json.Unmarshal(line, &s) != nil || s.Entry.Action == "" {
			continue
		}
		if s.Entry.Details == nil {
			s.Entry.Details = map[string]any{}
		}
		s.Entry.Details["at"] = s.At.Format(time.RFC3339)
		s.Entry.Details["spooled"] = true
		if err := write(ctx, s.Entry); err != nil {
			rest = append(rest, append([]byte(nil), line...))
			for sc.Scan() {
				rest = append(rest, append([]byte(nil), sc.Bytes()...))
			}
			_ = keep(append(bytes.Join(rest, []byte("\n")), '\n'))
			return n, fmt.Errorf("audit spool: %w", err)
		}
		n++
	}
	return n, f.Truncate(0)
}

// WatchSpool imports the spool now and then every interval until ctx ends:
// the root CLI (easyims-agent ha leave) spools its entry on a node whose
// API already runs in normal mode, and the audit log must show it without
// waiting for the API's next start. report gets each import that did
// something or failed.
func WatchSpool(ctx context.Context, path string, every time.Duration, write func(context.Context, Entry) error, report func(n int, err error)) {
	for {
		if n, err := ImportSpool(ctx, path, write); n > 0 || err != nil {
			report(n, err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}

// QueueName is the standby audit queue in the API's state directory: the
// entries a standby node's owner-token scope writes (the standby has no
// writable database). They go to the active node over the pair link
// (POST /ha/peer/audit); what could not be sent stays here, and the API of a
// node that can write its database imports the rest (WatchSpool).
const QueueName = "standby-audit.jsonl"

// QueuePath is the standby audit queue in stateDir.
func QueuePath(stateDir string) string { return filepath.Join(stateDir, QueueName) }

// Queued is one entry of the queue, as it goes to the active node.
type Queued struct {
	// ID identifies the entry (a hash of its line), so a retry after a lost
	// answer is not written twice.
	ID    string    `json:"id"`
	At    time.Time `json:"at"`
	Entry Entry     `json:"entry"`
}

// PeekQueue reads up to max entries from the front of the queue at path
// (no lock is held afterwards; DropQueue removes what was sent).
func PeekQueue(path string, max int) ([]Queued, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_SH); err != nil {
		return nil, err
	}
	var out []Queued
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() && len(out) < max {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var s spooled
		if json.Unmarshal(line, &s) != nil || s.Entry.Action == "" {
			continue
		}
		sum := sha256.Sum256(line)
		out = append(out, Queued{ID: hex.EncodeToString(sum[:12]), At: s.At, Entry: s.Entry})
	}
	return out, sc.Err()
}

// DropQueue removes the entries with the given ids from the queue (the ones
// PeekQueue returned and the active node took); entries appended meanwhile
// stay.
func DropQueue(path string, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	drop := make(map[string]bool, len(ids))
	for _, id := range ids {
		drop[id] = true
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	b, err := io.ReadAll(f)
	if err != nil {
		return err
	}
	var keep []byte
	for _, line := range bytes.Split(b, []byte("\n")) {
		t := bytes.TrimSpace(line)
		if len(t) == 0 {
			continue
		}
		sum := sha256.Sum256(t)
		if drop[hex.EncodeToString(sum[:12])] {
			continue
		}
		keep = append(keep, line...)
		keep = append(keep, '\n')
	}
	if err := f.Truncate(0); err != nil {
		return err
	}
	_, err = f.WriteAt(keep, 0)
	return err
}
