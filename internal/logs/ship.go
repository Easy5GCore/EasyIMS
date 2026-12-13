package logs

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

// Source reads the journal (easyims-agent's /v1/logs).
type Source interface {
	Logs(ctx context.Context, q agentapi.LogQuery, fn func(agentapi.LogEntry) error) (*agentapi.LogEnd, error)
}

// Shipping limits.
const (
	batchMaxLines   = 20_000
	batchMaxBytes   = 16 << 20
	maxBatchesRun   = 25
	backlogCap      = 1_000_000
	batchReadLimit  = 2 * time.Minute
	backlogReadTime = time.Minute
)

// Progress is a destination's position after a batch was stored remotely.
type Progress struct {
	// Cursor is the journald cursor of the last entry examined.
	Cursor string
	// LastEntry is the time of the last shipped entry (zero if none).
	LastEntry time.Time
	Lines     int
	File      string
}

// ShipJob describes one run for one destination.
type ShipJob struct {
	Dest  Destination
	Query agentapi.LogQuery // units, firewall, priority
	Host  string            // this appliance's name, for file names and records
	// Connect opens the SFTP session (called only if there is something to send).
	Connect func(ctx context.Context) (*SFTPSession, error)
	// Save persists progress; it's called after each file is renamed into
	// place and before the next batch is read.
	Save func(ctx context.Context, p Progress) error
}

// RunResult summarizes a run.
type RunResult struct {
	Files         int
	Lines         int
	Backlog       int
	BacklogCapped bool
	// BacklogKnown is false when the backlog couldn't be counted (the
	// journal couldn't be read).
	BacklogKnown bool
	LastFile     string
}

var errBatchFull = errors.New("batch full")

// Ship sends everything after the destination's cursor, in batches. A batch
// is read, uploaded to a temporary name, renamed into place, and only then
// is the cursor saved; a batch that was uploaded but not recorded (a crash
// in between) is re-read from the same first entry on the next run, gets
// the same file name and replaces the earlier copy. So nothing is lost or
// duplicated across restarts.
func Ship(ctx context.Context, src Source, catalog *Catalog, job ShipJob) (res RunResult, err error) {
	d := job.Dest
	cursor := d.cursor
	var sess *SFTPSession
	defer func() {
		if sess != nil {
			sess.Close()
		}
	}()
	position := func(q *agentapi.LogQuery) {
		if cursor != "" {
			q.After = cursor
		} else {
			q.Since = d.startAt
		}
	}
	// The backlog is counted after every run, a failed one too: during an
	// outage of the server it's the figure that matters.
	defer func() {
		q := job.Query
		position(&q)
		q.CountOnly = true
		q.Limit = backlogCap
		q.TimeLimit = backlogReadTime
		end, cerr := src.Logs(ctx, q, func(agentapi.LogEntry) error { return nil })
		if cerr == nil && end != nil && end.Error == "" {
			res.Backlog = end.Matched
			res.BacklogCapped = !end.Done
			res.BacklogKnown = true
		}
	}()
	for range maxBatchesRun {
		q := job.Query
		position(&q)
		q.Limit = batchMaxLines
		q.TimeLimit = batchReadLimit
		var lines []Line
		size := 0
		end, err := src.Logs(ctx, q, func(e agentapi.LogEntry) error {
			lines = append(lines, Line{LogEntry: e, Function: catalog.FunctionOf(e)})
			size += len(e.Message) + 256
			if size >= batchMaxBytes {
				return errBatchFull
			}
			return nil
		})
		done := false
		next := cursor
		switch {
		case errors.Is(err, errBatchFull):
			next = lines[len(lines)-1].Cursor
		case err != nil:
			return res, fmt.Errorf("read the journal: %w", err)
		case end.Error != "":
			return res, fmt.Errorf("read the journal: %s", end.Error)
		default:
			done = end.Done || end.Truncated
			if end.Cursor != "" {
				next = end.Cursor
			}
		}
		if len(lines) == 0 {
			if next == cursor {
				break
			}
			// Only entries the agent filtered out: move past them.
			if err := job.Save(ctx, Progress{Cursor: next}); err != nil {
				return res, fmt.Errorf("save position: %w", err)
			}
			cursor = next
			if done {
				break
			}
			continue
		}
		data, err := EncodeBatch(lines, d.Format, job.Host, d.Gzip)
		if err != nil {
			return res, err
		}
		name := BatchFileName(job.Host, lines[0], d.Format, d.Gzip)
		if sess == nil {
			if sess, err = job.Connect(ctx); err != nil {
				return res, err
			}
		}
		if err := sess.Put(d.RemoteDir, name, data); err != nil {
			return res, err
		}
		p := Progress{Cursor: next, LastEntry: lines[len(lines)-1].TS, Lines: len(lines), File: name}
		if err := job.Save(ctx, p); err != nil {
			return res, fmt.Errorf("save position after %s: %w", name, err)
		}
		cursor = next
		res.Files++
		res.Lines += len(lines)
		res.LastFile = name
		if done {
			break
		}
	}
	return res, nil
}
