package live

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/paulmataruso/easyims/internal/ws"
)

type fakeHub struct {
	mu sync.Mutex
	ev []ws.Event
}

func (h *fakeHub) Publish(e ws.Event) { h.mu.Lock(); h.ev = append(h.ev, e); h.mu.Unlock() }
func (h *fakeHub) n() int             { h.mu.Lock(); defer h.mu.Unlock(); return len(h.ev) }
func (h *fakeHub) first() ws.Event    { h.mu.Lock(); defer h.mu.Unlock(); return h.ev[0] }

type fakeTicker struct{ c chan time.Time }

func (f *fakeTicker) C() <-chan time.Time { return f.c }
func (f *fakeTicker) Stop()               {}

type fakeClock struct {
	mu sync.Mutex
	ts []*fakeTicker
}

func (c *fakeClock) New(time.Duration) Ticker {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &fakeTicker{c: make(chan time.Time, 1)}
	c.ts = append(c.ts, t)
	return t
}
func (c *fakeClock) tick() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, t := range c.ts {
		select {
		case t.c <- time.Now():
		default:
		}
	}
}

func eventually(t *testing.T, f func() bool) {
	t.Helper()
	for i := 0; i < 400; i++ {
		if f() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("condition not met")
}

func setup() (*Manager, *fakeHub, *fakeClock) {
	h, c := &fakeHub{}, &fakeClock{}
	m := New(h)
	m.NewTicker = c.New
	return m, h, c
}

func TestOnePollerPerTopicAndStops(t *testing.T) {
	m, h, clk := setup()
	var calls atomic.Int32
	var val atomic.Int32
	m.Register("status:x", time.Second, func(context.Context) (any, error) { calls.Add(1); return map[string]int32{"v": val.Load()}, nil })
	stop1, _ := m.Start(context.Background(), "status:x", nil)
	stop2, _ := m.Start(context.Background(), "status:x", nil)
	eventually(t, func() bool { return h.n() == 1 })
	if _, ok := m.Current("status:x"); !ok {
		t.Fatal("no current value for a new subscriber")
	}
	clk.tick()
	eventually(t, func() bool { return calls.Load() >= 2 })
	if h.n() != 1 {
		t.Fatalf("published an unchanged value: %d", h.n())
	}
	val.Store(1)
	clk.tick()
	eventually(t, func() bool { return h.n() == 2 })
	stop2()
	stop1()
	c := calls.Load()
	clk.tick()
	time.Sleep(30 * time.Millisecond)
	if calls.Load() != c {
		t.Fatal("poller kept running with no subscriber")
	}
}

func TestChangedPublishesAtOnce(t *testing.T) {
	m, h, _ := setup()
	var val atomic.Int32
	m.Register("status:y", time.Hour, func(context.Context) (any, error) { return val.Load(), nil })
	stop, _ := m.Start(context.Background(), "status:y", nil)
	defer stop()
	eventually(t, func() bool { return h.n() == 1 })
	val.Store(7)
	m.Changed("status:y")
	eventually(t, func() bool { return h.n() == 2 })
}

func TestErrorPublishedOnce(t *testing.T) {
	m, h, clk := setup()
	m.Register("status:z", time.Second, func(context.Context) (any, error) { return nil, context.DeadlineExceeded })
	stop, _ := m.Start(context.Background(), "status:z", nil)
	defer stop()
	eventually(t, func() bool { return h.n() == 1 })
	for i := 0; i < 3; i++ {
		clk.tick()
		time.Sleep(10 * time.Millisecond)
	}
	if h.n() != 1 || h.first().Type != "error" {
		t.Fatalf("want a single error event, got %d", h.n())
	}
}

func TestAllowed(t *testing.T) {
	m, _, _ := setup()
	m.Register("status:p", 0, func(context.Context) (any, error) { return 1, nil }, WithPerm("services.read"))
	if m.Allowed("status:p", func(string) bool { return false }) {
		t.Fatal("allowed without the permission")
	}
	if !m.Allowed("status:p", func(p string) bool { return p == "services.read" }) {
		t.Fatal("denied with the permission")
	}
	if m.Allowed("status:none", func(string) bool { return true }) {
		t.Fatal("unknown topic allowed")
	}
}
