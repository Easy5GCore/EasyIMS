// Package live carries every status the UI shows over the websocket.
//
// A topic is named "status:<name>". Register gives it a producer (the same
// function the REST endpoint uses) and a period. One shared poller runs for a
// topic only while at least one websocket client is subscribed to it, so the
// cost does not grow with the number of browsers. It publishes
// {topic, type:"update", data} only when the JSON changed, and a new
// subscriber gets the current value at once. Changed(topic) is for event
// sources (the HA role watcher, jobs, deploys, alerts, service restarts): it
// runs the producer now.
package live

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/paulmataruso/easyims/internal/ws"
)

// DefaultPeriod is the poll period when Register is given none.
const DefaultPeriod = 2 * time.Second

// MaxBackoff caps the wait after a failing producer.
const MaxBackoff = 10 * time.Second

// Prefix starts every status topic.
const Prefix = "status:"

// Publisher is the websocket hub.
type Publisher interface{ Publish(ws.Event) }

// Ticker is a time source; tests replace it.
type Ticker interface {
	C() <-chan time.Time
	Stop()
}

// Producer returns the topic's current data (the JSON of the REST reply).
type Producer func(ctx context.Context) (any, error)

type topic struct {
	name   string
	period time.Duration
	prod   Producer
	perm   string

	mu      sync.Mutex
	last    []byte // JSON of the last published value
	lastEv  *ws.Event
	running *poller
}

type poller struct {
	cancel context.CancelFunc
	kick   chan struct{}
	done   chan struct{}
}

// Manager owns the topics.
type Manager struct {
	pub       Publisher
	NewTicker func(d time.Duration) Ticker
	now       func() time.Time

	mu     sync.Mutex
	topics map[string]*topic
}

type realTicker struct{ t *time.Ticker }

func (r realTicker) C() <-chan time.Time { return r.t.C }
func (r realTicker) Stop()               { r.t.Stop() }

// New returns a manager publishing on pub.
func New(pub Publisher) *Manager {
	return &Manager{
		pub:       pub,
		NewTicker: func(d time.Duration) Ticker { return realTicker{time.NewTicker(d)} },
		now:       time.Now,
		topics:    map[string]*topic{},
	}
}

// Option adjusts a registration.
type Option func(*topic)

// WithPerm names the permissions (space separated, all required) a client
// needs to subscribe: the ones its REST endpoint needs.
func WithPerm(p string) Option { return func(t *topic) { t.perm = p } }

// Register adds a topic. A period of 0 means DefaultPeriod.
func (m *Manager) Register(name string, period time.Duration, produce Producer, opts ...Option) {
	if period <= 0 {
		period = DefaultPeriod
	}
	t := &topic{name: name, period: period, prod: produce}
	for _, o := range opts {
		o(t)
	}
	m.mu.Lock()
	m.topics[name] = t
	m.mu.Unlock()
}

// Topics lists the registered topic names.
func (m *Manager) Topics() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, 0, len(m.topics))
	for k := range m.topics {
		out = append(out, k)
	}
	return out
}

// Handles reports whether name is a status topic.
func Handles(name string) bool { return len(name) > len(Prefix) && name[:len(Prefix)] == Prefix }

// Allowed reports whether a client may subscribe: the topic exists and can(perm)
// holds (a topic with no permission needs only a signed-in client).
func (m *Manager) Allowed(name string, can func(perm string) bool) bool {
	m.mu.Lock()
	t := m.topics[name]
	m.mu.Unlock()
	if t == nil {
		return false
	}
	for _, perm := range strings.Fields(t.perm) {
		if !can(perm) {
			return false
		}
	}
	return true
}

// Start is the ws.StreamStarter for status topics: the hub calls it when the
// first client subscribes and calls the returned stop when the last leaves.
func (m *Manager) Start(ctx context.Context, name string, _ func(ws.Event)) (func(), error) {
	m.mu.Lock()
	t := m.topics[name]
	m.mu.Unlock()
	if t == nil {
		return nil, errUnknown(name)
	}
	t.mu.Lock()
	if t.running != nil {
		t.mu.Unlock()
		return func() {}, nil
	}
	pctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	p := &poller{cancel: cancel, kick: make(chan struct{}, 1), done: make(chan struct{})}
	t.running = p
	t.mu.Unlock()
	go m.run(pctx, t, p)
	return func() {
		cancel()
		<-p.done
		t.mu.Lock()
		if t.running == p {
			t.running = nil
		}
		t.mu.Unlock()
	}, nil
}

type errUnknown string

func (e errUnknown) Error() string { return "unknown status topic " + string(e) }

// Changed runs the topic's producer now and publishes if the value changed.
// Nobody listening: nothing to do (a later subscriber reads it fresh).
func (m *Manager) Changed(name string) {
	m.mu.Lock()
	t := m.topics[name]
	m.mu.Unlock()
	if t == nil {
		return
	}
	t.mu.Lock()
	p := t.running
	t.mu.Unlock()
	if p == nil {
		return
	}
	select {
	case p.kick <- struct{}{}:
	default:
	}
}

// ChangedAll kicks every running topic: something was written, and which
// statuses it moves is not worth working out.
func (m *Manager) ChangedAll() {
	for _, n := range m.Topics() {
		m.Changed(n)
	}
}

// Current is the last published event of a topic, for a client that just
// subscribed.
func (m *Manager) Current(name string) (ws.Event, bool) {
	m.mu.Lock()
	t := m.topics[name]
	m.mu.Unlock()
	if t == nil {
		return ws.Event{}, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.lastEv == nil {
		return ws.Event{}, false
	}
	return *t.lastEv, true
}

func (m *Manager) run(ctx context.Context, t *topic, p *poller) {
	defer close(p.done)
	tk := m.NewTicker(t.period)
	defer tk.Stop()
	backoff := time.Duration(0)
	errSent := false
	for {
		wait := tk.C()
		var bt Ticker
		data, err := t.prod(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			if !errSent {
				errSent = true
				m.pub.Publish(ws.Event{Topic: t.name, Type: "error", TS: m.now().UTC(), Data: map[string]string{"message": err.Error()}})
			}
			if backoff == 0 {
				backoff = t.period
			} else {
				backoff *= 2
			}
			if backoff > MaxBackoff {
				backoff = MaxBackoff
			}
			bt = m.NewTicker(backoff)
			wait = bt.C()
		} else {
			errSent, backoff = false, 0
			m.publish(t, data)
		}
		select {
		case <-ctx.Done():
			if bt != nil {
				bt.Stop()
			}
			return
		case <-wait:
		case <-p.kick:
		}
		if bt != nil {
			bt.Stop()
		}
	}
}

func (m *Manager) publish(t *topic, data any) {
	b, err := json.Marshal(data)
	if err != nil {
		return
	}
	t.mu.Lock()
	if t.lastEv != nil && bytes.Equal(b, t.last) {
		t.mu.Unlock()
		return
	}
	ev := ws.Event{Topic: t.name, Type: "update", TS: m.now().UTC(), Data: json.RawMessage(b)}
	t.last, t.lastEv = b, &ev
	t.mu.Unlock()
	m.pub.Publish(ev)
}
