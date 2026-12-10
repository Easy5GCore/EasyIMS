package logs

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/ws"
)

// TopicPrefix starts the WebSocket topics of the central log; the rest of
// the topic is the filter as a query string (Filter.Values().Encode()).
// Subscribers with the same filter share one journal follow.
const TopicPrefix = "logs:?"

// LiveBatch is the payload of a "log_batch" event.
type LiveBatch struct {
	Entries []Line `json:"entries"`
	// Dropped counts entries left out because the stream was faster than
	// the browser can take; they can be read by scrolling back.
	Dropped int `json:"dropped,omitempty"`
}

// Live stream tuning.
const (
	liveFlushEvery = 250 * time.Millisecond
	liveMaxBatch   = 1000
	liveTail       = 100
)

// IsStreamTopic reports whether a topic is a central log stream.
func IsStreamTopic(topic string) bool { return strings.HasPrefix(topic, TopicPrefix) }

// StartStream starts following the journal for a central log topic and
// emits batched "log_batch" events (and "log_error" when the agent is
// unreachable; the stream resumes after the last entry it delivered).
func (s *Service) StartStream(ctx context.Context, topic string, emit func(ws.Event)) (func(), error) {
	v, err := url.ParseQuery(strings.TrimPrefix(topic, TopicPrefix))
	if err != nil {
		return nil, err
	}
	f, err := ParseFilter(v)
	if err != nil {
		return nil, err
	}
	if !f.Until.IsZero() {
		return nil, errors.New("a live stream can't have an end time")
	}
	c := s.Catalog()
	q, err := s.agentQuery(c, f)
	if err != nil {
		return nil, err
	}
	q.Since = time.Time{}
	q.Follow = true
	q.Tail = liveTail
	ctx, cancel := context.WithCancel(ctx)

	var mu sync.Mutex
	var batch []Line
	dropped := 0
	flush := func() {
		mu.Lock()
		b, d := batch, dropped
		batch, dropped = nil, 0
		mu.Unlock()
		if len(b) > 0 || d > 0 {
			if b == nil {
				b = []Line{}
			}
			emit(ws.Event{Topic: topic, Type: "log_batch", Data: LiveBatch{Entries: b, Dropped: d}})
		}
	}
	go func() {
		t := time.NewTicker(liveFlushEvery)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				flush()
			}
		}
	}()
	go func() {
		backoff := time.Second
		for ctx.Err() == nil {
			last := ""
			_, err := s.src.Logs(ctx, q, func(e agentapi.LogEntry) error {
				mu.Lock()
				if len(batch) < liveMaxBatch {
					batch = append(batch, Line{LogEntry: e, Function: c.FunctionOf(e)})
				} else {
					dropped++
				}
				mu.Unlock()
				last = e.Cursor
				return nil
			})
			if ctx.Err() != nil {
				return
			}
			if err == nil {
				err = errors.New("the journal stream ended")
			}
			emit(ws.Event{Topic: topic, Type: "log_error", Data: err.Error()})
			if last != "" {
				// Resume right after the last delivered entry.
				q.After, q.Tail = last, 0
				backoff = time.Second
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			backoff = min(backoff*2, 30*time.Second)
		}
	}()
	return cancel, nil
}
