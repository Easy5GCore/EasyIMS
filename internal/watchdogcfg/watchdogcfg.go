// Package watchdogcfg keeps the self-recovery (watchdog) switches in the
// database and pushes them to the agent (ADR-0043).
//
// The database is the source of truth, so a backup and restore brings the
// switches back. The agent keeps its own copy in its state file only as the
// last known values, so the watchdog still works while the API is down. The
// API pushes the switches when they change and whenever the agent's values
// differ from the database's (agent start, agent restart, restore).
package watchdogcfg

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

// Store is the one-row watchdog_settings table.
type Store struct{ db *sql.DB }

// NewStore makes the store.
func NewStore(db *sql.DB) *Store { return &Store{db: db} }

// Get returns the stored switches, or nil when none were ever saved.
func (s *Store) Get(ctx context.Context) (*agentapi.WatchdogConfig, error) {
	var enabled bool
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT enabled, off_units FROM watchdog_settings WHERE id = 1`).Scan(&enabled, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	cfg := agentapi.WatchdogConfig{Enabled: enabled, Off: []string{}}
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &cfg.Off); err != nil {
			return nil, err
		}
	}
	cfg.Off = normalize(cfg.Off)
	return &cfg, nil
}

// Put stores the switches.
func (s *Store) Put(ctx context.Context, cfg agentapi.WatchdogConfig, by string) error {
	b, err := json.Marshal(normalize(cfg.Off))
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO watchdog_settings (id, enabled, off_units, updated_by) VALUES (1, ?, ?, ?)
ON DUPLICATE KEY UPDATE enabled = VALUES(enabled), off_units = VALUES(off_units), updated_by = VALUES(updated_by)`,
		cfg.Enabled, string(b), by)
	return err
}

// normalize sorts and de-duplicates the unit list (never nil).
func normalize(off []string) []string {
	out := []string{}
	for _, u := range off {
		if u != "" && !slices.Contains(out, u) {
			out = append(out, u)
		}
	}
	sort.Strings(out)
	return out
}

// Action is what Decide says to do about the agent's switches.
type Action int

const (
	// None: the agent already has the stored switches.
	None Action = iota
	// Adopt: nothing is stored yet (first start after an upgrade), so the
	// agent's switches are stored.
	Adopt
	// Push: the agent's switches differ from the stored ones; send them.
	Push
)

// Decide merges the stored switches with the agent's. stored is nil when
// nothing was saved. known lists the units the agent watches (empty: not
// known, nothing is filtered). The returned config is what to store (Adopt)
// or push (Push): units the agent does not watch are left out of a push, as
// the agent refuses them (a restore from another host can name such units);
// they stay in the database.
func Decide(stored *agentapi.WatchdogConfig, agent agentapi.WatchdogConfig, known []string) (Action, agentapi.WatchdogConfig) {
	agent.Off = normalize(agent.Off)
	if stored == nil {
		return Adopt, agent
	}
	want := agentapi.WatchdogConfig{Enabled: stored.Enabled, Off: []string{}}
	for _, u := range normalize(stored.Off) {
		if len(known) == 0 || slices.Contains(known, u) {
			want.Off = append(want.Off, u)
		}
	}
	if want.Enabled == agent.Enabled && slices.Equal(want.Off, agent.Off) {
		return None, want
	}
	return Push, want
}

// Agent is what the sync needs from the agent client.
type Agent interface {
	Watchdog(ctx context.Context) (*agentapi.WatchdogState, error)
	SetWatchdog(ctx context.Context, cfg agentapi.WatchdogConfig) (*agentapi.WatchdogState, error)
}

// Sync keeps the agent's switches equal to the database's.
type Sync struct {
	Store *Store
	Agent Agent
	Log   *slog.Logger
	// Interval is the time between checks once the agent was reached.
	Interval time.Duration
	// Retry is the time between checks until the agent was reached.
	Retry time.Duration

	mu sync.Mutex
}

// NewSync makes the sync.
func NewSync(store *Store, agent Agent, log *slog.Logger) *Sync {
	return &Sync{Store: store, Agent: agent, Log: log, Interval: 30 * time.Second, Retry: 5 * time.Second}
}

// Save stores new switches and pushes them to the agent. The switches are
// stored even when the agent cannot be reached; the loop pushes them later
// and the error says so.
func (s *Sync) Save(ctx context.Context, cfg agentapi.WatchdogConfig, by string) (*agentapi.WatchdogState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cfg.Off = normalize(cfg.Off)
	if err := s.Store.Put(ctx, cfg, by); err != nil {
		return nil, err
	}
	return s.Agent.SetWatchdog(ctx, cfg)
}

// Once compares the agent's switches with the stored ones and pushes or
// adopts as Decide says. It reports whether the agent was reached.
func (s *Sync) Once(ctx context.Context) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.Agent.Watchdog(ctx)
	if err != nil {
		return false, err
	}
	stored, err := s.Store.Get(ctx)
	if err != nil {
		return true, err
	}
	known := make([]string, 0, len(st.Components))
	for _, c := range st.Components {
		known = append(known, c.Unit)
	}
	act, cfg := Decide(stored, st.Config, known)
	switch act {
	case Adopt:
		if err := s.Store.Put(ctx, cfg, "agent"); err != nil {
			return true, err
		}
		s.Log.Info("watchdog switches stored from the agent", "enabled", cfg.Enabled, "off", cfg.Off)
	case Push:
		if _, err := s.Agent.SetWatchdog(ctx, cfg); err != nil {
			return true, err
		}
		s.Log.Info("watchdog switches pushed to the agent", "enabled", cfg.Enabled, "off", cfg.Off)
	}
	return true, nil
}

// Run checks until ctx ends: quickly until the agent was reached once, then
// every Interval, so a restored database or a restarted agent is caught up.
func (s *Sync) Run(ctx context.Context) {
	wait := s.Retry
	for {
		reached, err := s.Once(ctx)
		if err != nil {
			s.Log.Debug("watchdog switches not synced", "err", err)
		}
		wait = s.Retry
		if reached {
			wait = s.Interval
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}
