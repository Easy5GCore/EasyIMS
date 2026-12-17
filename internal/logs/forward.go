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

// Forwarding limits.
const (
	batchMaxLines   = 2000
	batchMaxBytes   = 2 << 20
	maxBatchesRun   = 50
	backlogCap      = 1_000_000
	batchReadLimit  = 30 * time.Second
	backlogReadTime = 20 * time.Second
)

// Progress is a destination's position after a batch was delivered (or
// after entries were dropped or skipped).
type Progress struct {
	// Cursor is the journald cursor of the last entry examined.
	Cursor string
	// LastEntry is the time of the last sent entry (zero if none).
	LastEntry time.Time
	Lines     int
	// Dropped is the number of entries skipped because the backlog was over its limit.
	Dropped int
}

// ForwardJob describes one run for one destination.
type ForwardJob struct {
	Dest  Destination
	Query agentapi.LogQuery // units, firewall, priority
	Host  string            // this appliance's name
	Opts  MsgOptions
	// Send delivers one batch of encoded messages.
	Send func(ctx context.Context, msgs [][]byte) error
	// Save persists progress; it's called after each batch was delivered
	// and before the next one is read.
	Save func(ctx context.Context, p Progress) error
	// CheckBacklog counts the entries waiting before sending and drops the
	// oldest if there are more than the destination's limit (set after a
	// failure and on the first run).
	CheckBacklog bool
}

// RunResult summarizes a run.
type RunResult struct {
	Lines         int
	Dropped       int
	Backlog       int
	BacklogCapped bool
	// BacklogKnown is false when the backlog couldn't be counted.
	BacklogKnown bool
	// More is true when the run stopped with entries still waiting.
	More bool
}

var errBatchFull = errors.New("batch full")

// Forward sends everything after the destination's cursor, in batches. A
// batch is read, encoded and sent; only then is the cursor saved. A crash
// between the two repeats at most that one batch on the next run (delivery
// is at least once); nothing is skipped. UDP and a stream that the peer
// dropped without reading can still lose messages in the network: that is
// in the nature of the transport, and the destination's status says which.
//
// The journal itself is the buffer: while a destination is down the cursor
// stays put and nothing is held in memory. When more entries wait than the
// destination's limit, the oldest are skipped and counted as dropped.
func Forward(ctx context.Context, src Source, catalog *Catalog, job ForwardJob) (res RunResult, err error) {
	d := job.Dest
	cursor := d.cursor
	position := func(q *agentapi.LogQuery) {
		if cursor != "" {
			q.After = cursor
		} else {
			q.Since = d.startAt
		}
	}
	count := func() (int, bool, bool) {
		q := job.Query
		position(&q)
		q.CountOnly = true
		q.Limit = backlogCap
		q.TimeLimit = backlogReadTime
		end, cerr := src.Logs(ctx, q, func(agentapi.LogEntry) error { return nil })
		if cerr != nil || end == nil || end.Error != "" {
			return 0, false, false
		}
		return end.Matched, !end.Done, true
	}
	// After a failed run the backlog is the figure that matters.
	defer func() {
		if err != nil {
			res.Backlog, res.BacklogCapped, res.BacklogKnown = count()
		}
	}()

	if job.CheckBacklog {
		n, capped, ok := count()
		if ok && n > d.MaxBacklog {
			// The newest MaxBacklog entries stay: the cursor goes to the
			// entry before them.
			q := job.Query
			q.Reverse, q.CountOnly = true, true
			q.Limit = d.MaxBacklog + 1
			q.TimeLimit = backlogReadTime
			end, rerr := src.Logs(ctx, q, func(agentapi.LogEntry) error { return nil })
			if rerr == nil && end != nil && end.Error == "" && end.Cursor != "" {
				dropped := n - d.MaxBacklog
				if capped {
					dropped = backlogCap - d.MaxBacklog
				}
				if err := job.Save(ctx, Progress{Cursor: end.Cursor, Dropped: dropped}); err != nil {
					return res, fmt.Errorf("save position: %w", err)
				}
				cursor = end.Cursor
				res.Dropped = dropped
			}
		}
	}

	for range maxBatchesRun {
		q := job.Query
		position(&q)
		q.Limit = batchMaxLines
		q.TimeLimit = batchReadLimit
		var lines []Line
		size := 0
		end, rerr := src.Logs(ctx, q, func(e agentapi.LogEntry) error {
			lines = append(lines, Line{LogEntry: e, Function: catalog.FunctionOf(e)})
			size += len(e.Message) + 128
			if size >= batchMaxBytes {
				return errBatchFull
			}
			return nil
		})
		done := false
		next := cursor
		switch {
		case errors.Is(rerr, errBatchFull):
			next = lines[len(lines)-1].Cursor
		case rerr != nil:
			return res, fmt.Errorf("read the journal: %w", rerr)
		case end.Error != "":
			return res, fmt.Errorf("read the journal: %s", end.Error)
		default:
			done = end.Done || end.Truncated
			if end.Cursor != "" {
				next = end.Cursor
			}
		}
		if len(lines) == 0 {
			if next != cursor {
				// Only entries the agent filtered out: move past them.
				if err := job.Save(ctx, Progress{Cursor: next}); err != nil {
					return res, fmt.Errorf("save position: %w", err)
				}
				cursor = next
			}
			if done || next == cursor {
				return res, nil
			}
			continue
		}
		msgs := make([][]byte, len(lines))
		for i, l := range lines {
			msgs[i] = job.Opts.Encode(job.Host, l)
		}
		if err := job.Send(ctx, msgs); err != nil {
			return res, err
		}
		p := Progress{Cursor: next, LastEntry: lines[len(lines)-1].TS, Lines: len(lines)}
		if err := job.Save(ctx, p); err != nil {
			return res, fmt.Errorf("save position after sending %d lines: %w", len(lines), err)
		}
		cursor = next
		res.Lines += len(lines)
		if done {
			return res, nil
		}
	}
	res.More = true
	return res, nil
}
