package logs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/configengine"
	"github.com/paulmataruso/easyims/internal/ws"
)

// followSource emits a burst of entries per call; the first call then
// fails (an agent restart), the second blocks until the stream stops.
type followSource struct {
	mu      sync.Mutex
	queries []agentapi.LogQuery
}

func (f *followSource) Logs(ctx context.Context, q agentapi.LogQuery, fn func(agentapi.LogEntry) error) (*agentapi.LogEnd, error) {
	f.mu.Lock()
	f.queries = append(f.queries, q)
	call := len(f.queries)
	f.mu.Unlock()
	n := liveMaxBatch + 200
	if call > 1 {
		n = 3
	}
	for i := range n {
		_ = fn(agentapi.LogEntry{Cursor: fmt.Sprintf("c%d-%d", call, i), Unit: "pyhss-hss.service", Priority: 6, Message: "m"})
	}
	if call == 1 {
		return nil, errors.New("agent unavailable: restarting")
	}
	<-ctx.Done()
	return nil, nil
}

func TestStartStream(t *testing.T) {
	src := &followSource{}
	s := &Service{src: src, comps: configengine.DefaultComponents, log: slog.New(slog.DiscardHandler)}
	var mu sync.Mutex
	var events []ws.Event
	emit := func(e ws.Event) {
		mu.Lock()
		events = append(events, e)
		mu.Unlock()
	}
	topic := TopicPrefix + Filter{Functions: []string{"hss"}, MaxPriority: 6, Text: "m"}.Values().Encode()
	stop, err := s.StartStream(context.Background(), topic, emit)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		got := 0
		for _, e := range events {
			if b, ok := e.Data.(LiveBatch); ok {
				got += len(b.Entries)
			}
		}
		mu.Unlock()
		if got >= liveMaxBatch+3 || time.Now().After(deadline) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	stop()

	mu.Lock()
	defer mu.Unlock()
	var entries, dropped, errs int
	for _, e := range events {
		if e.Topic != topic {
			t.Errorf("event on topic %q", e.Topic)
		}
		switch e.Type {
		case "log_batch":
			b := e.Data.(LiveBatch)
			entries += len(b.Entries)
			dropped += b.Dropped
			for _, l := range b.Entries {
				if l.Function != "hss" {
					t.Errorf("function %q", l.Function)
				}
			}
		case "log_error":
			errs++
		}
	}
	if entries != liveMaxBatch+3 || dropped != 200 || errs != 1 {
		t.Errorf("entries %d dropped %d errors %d", entries, dropped, errs)
	}
	src.mu.Lock()
	defer src.mu.Unlock()
	if len(src.queries) < 2 {
		t.Fatalf("no resume after the error")
	}
	first, second := src.queries[0], src.queries[1]
	if !first.Follow || first.Tail != liveTail || first.MaxPriority != 6 || len(first.Match) != 1 || len(first.Units) != 3 {
		t.Errorf("first query %+v", first)
	}
	if second.After != fmt.Sprintf("c1-%d", liveMaxBatch+199) || second.Tail != 0 {
		t.Errorf("resume query after=%q tail=%d", second.After, second.Tail)
	}

	if _, err := s.StartStream(context.Background(), TopicPrefix+"until=2026-01-01T00:00:00Z", emit); err == nil {
		t.Error("a stream with an end time was started")
	}
	if _, err := s.StartStream(context.Background(), TopicPrefix+"fn=nope", emit); err == nil {
		t.Error("a stream for an unknown function was started")
	}
}
