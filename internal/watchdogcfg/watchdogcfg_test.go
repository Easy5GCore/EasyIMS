package watchdogcfg

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

// A tiny database/sql driver that holds the one watchdog_settings row.
type fakeDB struct {
	mu      sync.Mutex
	has     bool
	enabled bool
	off     string
}

type fakeConn struct{ d *fakeDB }
type fakeStmt struct {
	d *fakeDB
	q string
}
type fakeRows struct {
	cols []string
	vals [][]driver.Value
	i    int
}

func (c fakeConn) Prepare(q string) (driver.Stmt, error) { return fakeStmt{c.d, q}, nil }
func (c fakeConn) Close() error                          { return nil }
func (c fakeConn) Begin() (driver.Tx, error)             { return nil, errors.New("no tx") }
func (s fakeStmt) Close() error                          { return nil }
func (s fakeStmt) NumInput() int                         { return -1 }
func (s fakeStmt) Exec(a []driver.Value) (driver.Result, error) {
	s.d.mu.Lock()
	defer s.d.mu.Unlock()
	if !strings.HasPrefix(s.q, "INSERT INTO watchdog_settings") {
		return nil, errors.New("unexpected " + s.q)
	}
	s.d.has, s.d.enabled, s.d.off = true, a[0].(bool), a[1].(string)
	return driver.RowsAffected(1), nil
}
func (s fakeStmt) Query(a []driver.Value) (driver.Rows, error) {
	s.d.mu.Lock()
	defer s.d.mu.Unlock()
	r := &fakeRows{cols: []string{"enabled", "off_units"}}
	if s.d.has {
		r.vals = [][]driver.Value{{s.d.enabled, s.d.off}}
	}
	return r, nil
}
func (r *fakeRows) Columns() []string { return r.cols }
func (r *fakeRows) Close() error      { return nil }
func (r *fakeRows) Next(dst []driver.Value) error {
	if r.i >= len(r.vals) {
		return io.EOF
	}
	copy(dst, r.vals[r.i])
	r.i++
	return nil
}

type fakeDriver struct{ d *fakeDB }

func (f fakeDriver) Open(string) (driver.Conn, error) { return fakeConn{f.d}, nil }

func openFake(t *testing.T, d *fakeDB) *Store {
	t.Helper()
	db := sql.OpenDB(connector{fakeDriver{d}})
	t.Cleanup(func() { db.Close() })
	return NewStore(db)
}

type connector struct{ d fakeDriver }

func (c connector) Connect(context.Context) (driver.Conn, error) { return c.d.Open("") }
func (c connector) Driver() driver.Driver                        { return c.d }

func TestStoreRoundTrip(t *testing.T) {
	st := openFake(t, &fakeDB{})
	ctx := context.Background()
	if got, err := st.Get(ctx); err != nil || got != nil {
		t.Fatalf("empty store: %v %v", got, err)
	}
	if err := st.Put(ctx, agentapi.WatchdogConfig{Enabled: false, Off: []string{"b.service", "a.service", "b.service"}}, "alice"); err != nil {
		t.Fatal(err)
	}
	got, err := st.Get(ctx)
	if err != nil || got == nil {
		t.Fatalf("get: %v %v", got, err)
	}
	if got.Enabled || !slices.Equal(got.Off, []string{"a.service", "b.service"}) {
		t.Fatalf("got %+v", got)
	}
	if err := st.Put(ctx, agentapi.WatchdogConfig{Enabled: true}, "alice"); err != nil {
		t.Fatal(err)
	}
	got, _ = st.Get(ctx)
	if !got.Enabled || got.Off == nil || len(got.Off) != 0 {
		t.Fatalf("empty list must be a non-nil empty slice: %+v", got)
	}
}

func TestDecide(t *testing.T) {
	known := []string{"a.service", "b.service"}
	agent := agentapi.WatchdogConfig{Enabled: true, Off: []string{}}
	if act, cfg := Decide(nil, agent, known); act != Adopt || !cfg.Enabled {
		t.Fatalf("nothing stored: adopt the agent's: %v %+v", act, cfg)
	}
	same := &agentapi.WatchdogConfig{Enabled: true, Off: []string{}}
	if act, _ := Decide(same, agent, known); act != None {
		t.Fatalf("equal: %v", act)
	}
	stored := &agentapi.WatchdogConfig{Enabled: false, Off: []string{"b.service", "gone.service"}}
	act, cfg := Decide(stored, agent, known)
	if act != Push || cfg.Enabled || !slices.Equal(cfg.Off, []string{"b.service"}) {
		t.Fatalf("restored values must be pushed without unknown units: %v %+v", act, cfg)
	}
	// Once the agent has the pushed values nothing more is sent, although
	// the stored list still names the unit this host does not watch.
	if act, _ := Decide(stored, cfg, known); act != None {
		t.Fatalf("after the push: %v", act)
	}
	// Units not known (empty list): nothing is filtered.
	if _, cfg := Decide(stored, agent, nil); len(cfg.Off) != 2 {
		t.Fatalf("unfiltered: %+v", cfg)
	}
}

type fakeAgent struct {
	cfg   agentapi.WatchdogConfig
	units []string
	down  bool
	sets  int
}

func (a *fakeAgent) Watchdog(context.Context) (*agentapi.WatchdogState, error) {
	if a.down {
		return nil, errors.New("agent down")
	}
	st := &agentapi.WatchdogState{Config: a.cfg}
	for _, u := range a.units {
		st.Components = append(st.Components, agentapi.WatchdogComponent{Unit: u})
	}
	return st, nil
}

func (a *fakeAgent) SetWatchdog(_ context.Context, c agentapi.WatchdogConfig) (*agentapi.WatchdogState, error) {
	if a.down {
		return nil, errors.New("agent down")
	}
	a.cfg, a.sets = c, a.sets+1
	return a.Watchdog(context.Background())
}

func newSync(t *testing.T, ag *fakeAgent) (*Sync, *Store) {
	st := openFake(t, &fakeDB{})
	return NewSync(st, ag, slog.New(slog.NewTextHandler(io.Discard, nil))), st
}

func TestSyncAdoptsThenPushesAfterRestoreAndRestart(t *testing.T) {
	ctx := context.Background()
	ag := &fakeAgent{cfg: agentapi.WatchdogConfig{Enabled: true, Off: []string{"a.service"}}, units: []string{"a.service", "b.service"}}
	sy, st := newSync(t, ag)

	// Upgrade: nothing stored yet, the agent's switches are kept and stored.
	if _, err := sy.Once(ctx); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.Get(ctx); got == nil || !slices.Equal(got.Off, []string{"a.service"}) || ag.sets != 0 {
		t.Fatalf("adopt: %+v sets=%d", got, ag.sets)
	}

	// A change through the API reaches the agent.
	if _, err := sy.Save(ctx, agentapi.WatchdogConfig{Enabled: true, Off: []string{"b.service"}}, "bob"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ag.cfg.Off, []string{"b.service"}) {
		t.Fatalf("agent: %+v", ag.cfg)
	}

	// The agent restarts with an older file: the stored values win.
	ag.cfg = agentapi.WatchdogConfig{Enabled: true, Off: []string{}}
	if _, err := sy.Once(ctx); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ag.cfg.Off, []string{"b.service"}) {
		t.Fatalf("after agent restart: %+v", ag.cfg)
	}

	// A restore replaces the row; the restored values reach the agent.
	if err := st.Put(ctx, agentapi.WatchdogConfig{Enabled: false, Off: []string{"a.service"}}, "restore"); err != nil {
		t.Fatal(err)
	}
	if _, err := sy.Once(ctx); err != nil {
		t.Fatal(err)
	}
	if ag.cfg.Enabled || !slices.Equal(ag.cfg.Off, []string{"a.service"}) {
		t.Fatalf("after restore: %+v", ag.cfg)
	}
	n := ag.sets
	if _, err := sy.Once(ctx); err != nil || ag.sets != n {
		t.Fatalf("no push when equal: %v sets=%d", err, ag.sets)
	}
}

func TestSaveKeepsValuesWhenAgentIsDown(t *testing.T) {
	ctx := context.Background()
	ag := &fakeAgent{cfg: agentapi.WatchdogConfig{Enabled: true, Off: []string{}}, units: []string{"a.service"}, down: true}
	sy, st := newSync(t, ag)
	if _, err := sy.Save(ctx, agentapi.WatchdogConfig{Enabled: false}, "bob"); err == nil {
		t.Fatal("the push must report the agent as unreachable")
	}
	if got, _ := st.Get(ctx); got == nil || got.Enabled {
		t.Fatalf("stored anyway: %+v", got)
	}
	if reached, err := sy.Once(ctx); reached || err == nil {
		t.Fatal("agent down: not reached")
	}
	ag.down = false
	if _, err := sy.Once(ctx); err != nil || ag.cfg.Enabled {
		t.Fatalf("pushed when the agent returns: %v %+v", err, ag.cfg)
	}
}
