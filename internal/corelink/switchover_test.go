package corelink

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeCore answers the pair-state post with the queued command (nil: 204,
// as an older core does) and records the switchover results.
type fakeCore struct {
	mu       sync.Mutex
	features []string
	command  *SwitchCommand
	older    bool
	results  []SwitchOutcome
	// failResults is how many result posts answer 502 before one is taken.
	failResults int
}

func (f *fakeCore) handler(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer eo5g_secrettoken" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/v1/link/pair-state":
			f.features = append(f.features, r.Header.Get("X-EasyCore-Features"))
			if f.older || f.command == nil {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"switchover": f.command})
		case "/api/v1/link/switchover-result":
			if f.failResults > 0 {
				f.failResults--
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			var o SwitchOutcome
			b, _ := io.ReadAll(r.Body)
			if err := json.Unmarshal(b, &o); err != nil {
				t.Errorf("result body %s: %v", b, err)
			}
			f.results = append(f.results, o)
			w.WriteHeader(http.StatusNoContent)
		case "/api/v1/link/cluster-switchover":
			var in ClusterSwitchRequest
			_ = json.NewDecoder(r.Body).Decode(&in)
			if in.Pair == "epdg" {
				w.Header().Set("Content-Type", "application/problem+json")
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"status":409,"code":"ha.cluster_switchover","detail":"Node B is not eligible to take over"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(ClusterSwitchResult{Accepted: true, Reason: "releasing " + in.Pair + " " + in.Node + " for " + in.User})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}
}

func goodCommand(id string) SwitchCommand {
	return SwitchCommand{ID: id, Pair: "ims", Node: "b", User: "pat", Origin: "EasyOpen5GS core-a", ExpiresIn: 10}
}

func TestPostPairTakesTheSwitchoverCommand(t *testing.T) {
	f := &fakeCore{}
	c, _ := testServer(t, f.handler(t))
	ctx := context.Background()
	// An older core answers 204: no command, no error.
	f.older = true
	if cmd, err := c.PostPair(ctx, &Pair{}, true); err != nil || cmd != nil {
		t.Fatalf("older core: %+v %v", cmd, err)
	}
	f.older = false
	if cmd, err := c.PostPair(ctx, &Pair{}, true); err != nil || cmd != nil {
		t.Fatalf("no command: %+v %v", cmd, err)
	}
	want := goodCommand(strings.Repeat("0f", 16))
	f.command = &want
	cmd, err := c.PostPair(ctx, &Pair{}, true)
	if err != nil || cmd == nil || *cmd != want {
		t.Fatalf("command: %+v %v", cmd, err)
	}
	// Without an executor the feature is not named.
	if _, err := c.PostPair(ctx, &Pair{}, false); err != nil {
		t.Fatal(err)
	}
	if strings.Join(f.features, ",") != "switchover,switchover,switchover," {
		t.Fatalf("features sent: %q", f.features)
	}
}

func TestRunSwitchRunsOnceAndPostsTheResult(t *testing.T) {
	f := &fakeCore{}
	c, _ := testServer(t, f.handler(t))
	var ran []SwitchCommand
	s := &Service{log: slog.New(slog.DiscardHandler), Switchover: func(ctx context.Context, cmd SwitchCommand) SwitchOutcome {
		if _, ok := ctx.Deadline(); !ok {
			t.Error("the switchover runs without a deadline")
		}
		ran = append(ran, cmd)
		return SwitchOutcome{Accepted: true, Code: "started", Reason: "releasing"}
	}}
	ctx := context.Background()
	id := strings.Repeat("ab", 16)
	s.runSwitch(ctx, c, goodCommand(id))
	s.runSwitch(ctx, c, goodCommand(id)) // the same command again: dropped
	if len(ran) != 1 || ran[0].User != "pat" || ran[0].Origin != "EasyOpen5GS core-a" {
		t.Fatalf("ran %+v", ran)
	}
	if len(f.results) != 1 || f.results[0] != (SwitchOutcome{ID: id, Accepted: true, Code: "started", Reason: "releasing"}) {
		t.Fatalf("results %+v", f.results)
	}

	// Bad commands are refused without running, and answered.
	for i, bad := range []SwitchCommand{
		{Pair: "core", Node: "b", ExpiresIn: 10},
		{Pair: "ims", Node: "c", ExpiresIn: 10},
		{Pair: "ims", Node: "a", ExpiresIn: 0},
	} {
		bad.ID = strings.Repeat("c", 31) + string(rune('0'+i))
		s.runSwitch(ctx, c, bad)
	}
	if len(ran) != 1 || len(f.results) != 4 {
		t.Fatalf("ran %d, results %+v", len(ran), f.results)
	}
	for _, r := range f.results[1:] {
		if r.Code != "refused" || r.Accepted || r.Reason == "" {
			t.Errorf("bad command answered %+v", r)
		}
	}
	// An ID that is not the core's shape has nothing to answer to.
	s.runSwitch(ctx, c, goodCommand("not-hex"))
	s.runSwitch(ctx, c, goodCommand(strings.Repeat("AB", 16)))
	if len(ran) != 1 || len(f.results) != 4 {
		t.Fatalf("malformed id: ran %d, results %d", len(ran), len(f.results))
	}
	// An executor that gives no code is an error.
	s.Switchover = func(context.Context, SwitchCommand) SwitchOutcome { return SwitchOutcome{Reason: "?"} }
	s.runSwitch(ctx, c, goodCommand(strings.Repeat("de", 16)))
	if r := f.results[len(f.results)-1]; r.Code != "error" {
		t.Fatalf("no code: %+v", r)
	}
	// No executor: nothing is taken.
	s.Switchover = nil
	s.runSwitch(ctx, c, goodCommand(strings.Repeat("ef", 16)))
	if len(f.results) != 5 {
		t.Fatalf("without an executor: %d results", len(f.results))
	}
}

func TestRunSwitchForgetsOldIDs(t *testing.T) {
	s := &Service{}
	first := strings.Repeat("01", 16)
	if !s.takeID(first) || s.takeID(first) {
		t.Fatal("first id")
	}
	for i := range ranKeep {
		s.takeID(strings.Repeat("0", 30) + string("0123456789abcdef"[i%16]) + string("0123456789abcdef"[i/16]))
	}
	if len(s.ran) != ranKeep {
		t.Fatalf("kept %d", len(s.ran))
	}
}

func TestClusterSwitchoverToTheCore(t *testing.T) {
	f := &fakeCore{}
	c, _ := testServer(t, f.handler(t))
	ctx := context.Background()
	res, err := c.ClusterSwitchover(ctx, ClusterSwitchRequest{Pair: "dns", Node: "a", User: "pat", Host: "ims-a", Nonce: strings.Repeat("9", 32), IssuedAt: time.Now()})
	if err != nil || !res.Accepted || res.Reason != "releasing dns a for pat" {
		t.Fatalf("%+v %v", res, err)
	}
	_, err = c.ClusterSwitchover(ctx, ClusterSwitchRequest{Pair: "epdg", Node: "b", User: "pat", Host: "ims-a", Nonce: strings.Repeat("9", 32), IssuedAt: time.Now()})
	e, ok := err.(*Error)
	if !ok || e.Status != http.StatusConflict || e.Code != "ha.cluster_switchover" || !strings.Contains(e.Detail, "not eligible") {
		t.Fatalf("refusal: %#v", err)
	}
}

// The result is posted again when the first post fails (the release can drop
// the node's routes mid-post), the command still runs once, and the posts are
// bounded.
func TestRunSwitchRetriesTheResultPost(t *testing.T) {
	resultPause = 5 * time.Millisecond
	defer func() { resultPause = time.Second }()
	f := &fakeCore{failResults: 1}
	c, _ := testServer(t, f.handler(t))
	runs := 0
	s := &Service{log: slog.New(slog.DiscardHandler), Switchover: func(context.Context, SwitchCommand) SwitchOutcome {
		runs++
		return SwitchOutcome{Accepted: true, Code: "started", Reason: "releasing; the peer promotes when it sees the release"}
	}}
	id := strings.Repeat("9a", 16)
	s.runSwitch(context.Background(), c, goodCommand(id))
	s.runSwitch(context.Background(), c, goodCommand(id)) // redelivered: not run again
	if runs != 1 || len(f.results) != 1 || f.results[0].Code != "started" {
		t.Fatalf("runs %d, results %+v", runs, f.results)
	}
	// Never taken: gives up after resultTries.
	f.failResults = 100
	s.runSwitch(context.Background(), c, goodCommand(strings.Repeat("9b", 16)))
	if left := 100 - f.failResults; left != resultTries {
		t.Fatalf("%d posts, want %d", left, resultTries)
	}
}
