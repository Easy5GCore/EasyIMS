package ims

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/network"
)

// Service-address changes are confirm-or-rollback transactions, like host
// network changes (ADR-0010): the change is deployed, then waits for the
// administrator to keep it. Without an answer by the deadline it is rolled
// back to the version recorded just before it, server-side, so it happens
// even when the browser lost the page or easyims-api restarted (pending
// changes are persisted, and expired ones are rolled back at start-up).
// Only one change waits at a time, across network and IMS changes.

// Address change states.
const (
	TxApplying       = "applying"
	TxPending        = "pending"
	TxCommitted      = "committed"
	TxRollingBack    = "rolling_back"
	TxRolledBack     = "rolled_back"
	TxFailed         = "failed"
	TxRollbackFailed = "rollback_failed"
)

// DefaultAddressTimeout is the confirmation window in seconds.
const DefaultAddressTimeout = 180

// AddressTx is a service-address change and its confirmation state.
type AddressTx struct {
	ID         string        `json:"id"`
	Status     string        `json:"status" enum:"applying,pending,committed,rolling_back,rolled_back,failed,rollback_failed"`
	Reason     string        `json:"reason,omitempty" required:"false"`
	Summary    string        `json:"summary"`
	Changes    []BindingDiff `json:"changes"`
	Created    time.Time     `json:"created"`
	TimeoutSec int           `json:"timeout_sec"`
	// Deadline is set once the change is in force.
	Deadline *time.Time `json:"deadline,omitempty" required:"false"`
	Finished *time.Time `json:"finished,omitempty" required:"false"`
	ApplyJob uint64     `json:"apply_job,omitempty" required:"false"`
	// RollbackJob is the job that rolled the change back.
	RollbackJob uint64 `json:"rollback_job,omitempty" required:"false"`
	// RollbackTo is the configuration version a rollback restores.
	RollbackTo   uint64 `json:"rollback_to,omitempty" required:"false"`
	AutoReverted bool   `json:"auto_reverted"`
	// Restores is the version the change rolls back to, for a rollback
	// from the history (0 for a service-address change).
	Restores  uint64 `json:"restores,omitempty" required:"false"`
	ActorID   uint64 `json:"actor_id,omitempty" required:"false"`
	ActorName string `json:"actor_name"`
}

func (t *AddressTx) active() bool {
	return t.Status == TxApplying || t.Status == TxPending || t.Status == TxRollingBack
}

// AddressApplyRequest applies the saved site's service addresses.
type AddressApplyRequest struct {
	Overwrite  []string
	TimeoutSec int
	Actor      audit.Actor
	Summary    string
	Changes    []BindingDiff
	// Restore rolls the deployed configuration back to a recorded version
	// instead of deploying the saved service addresses.
	Restore *SiteRestore
}

// SiteRestore is a rollback to a deployed-configuration version.
type SiteRestore struct {
	Version uint64
	// ReplaceDraft puts the version's settings in the IMS setup draft as
	// well; otherwise the draft keeps what it holds.
	ReplaceDraft bool
}

// addressBackend does the work; AddressTxs keeps the state machine. done
// callbacks run after start returns (from the job watcher).
type addressBackend interface {
	load(ctx context.Context) (*AddressTx, error)
	store(ctx context.Context, tx *AddressTx) error
	networkPending(ctx context.Context) (string, error)
	startApply(ctx context.Context, tx *AddressTx, req AddressApplyRequest, recorded func(version uint64), done func(ok bool, reason string)) (uint64, error)
	startRollback(ctx context.Context, tx *AddressTx, done func(ok bool, reason string)) (uint64, error)
	// resume takes up a pending change after a restart.
	resume(ctx context.Context, tx *AddressTx)
	// finish releases what the change held.
	finish(ctx context.Context, tx *AddressTx)
	audit(ctx context.Context, actor audit.Actor, action string, tx *AddressTx, err error)
}

// AddressTxs runs service-address changes.
type AddressTxs struct {
	mu    sync.Mutex
	b     addressBackend
	now   func() time.Time
	after func(time.Duration, func()) func() bool
	stop  func() bool
	newID func() string
}

func afterFunc(d time.Duration, f func()) func() bool { return time.AfterFunc(d, f).Stop }

func newAddressTxs(b addressBackend, now func() time.Time, after func(time.Duration, func()) func() bool) *AddressTxs {
	return &AddressTxs{b: b, now: now, after: after, newID: func() string {
		rnd := make([]byte, 3)
		_, _ = rand.Read(rnd)
		return strings.ToLower(now().UTC().Format("20060102T150405")) + "-" + hex.EncodeToString(rnd)
	}}
}

var systemActor = audit.Actor{Type: "system", Name: "EasyIMS"}

func statusText(s string) string {
	switch s {
	case TxApplying:
		return "being applied"
	case TxPending:
		return "waiting for confirmation"
	case TxRollingBack:
		return "being rolled back"
	}
	return strings.ReplaceAll(s, "_", " ")
}

// busyErr says why no other change may start.
func busyErr(tx *AddressTx) error {
	return fmt.Errorf("%w (service-address change %s is %s)", network.ErrOtherChangePending, tx.ID, statusText(tx.Status))
}

// Busy refuses a deployment or network change while a service-address
// change is in progress or waiting for confirmation.
func (m *AddressTxs) Busy(ctx context.Context) error {
	tx, err := m.b.load(ctx)
	if err != nil {
		return err
	}
	if tx != nil && tx.active() {
		return busyErr(tx)
	}
	return nil
}

// Current returns the last change (nil when there was none).
func (m *AddressTxs) Current(ctx context.Context) (*AddressTx, error) {
	return m.b.load(ctx)
}

// ErrTxNotPending means the change isn't waiting for confirmation.
var ErrTxNotPending = errors.New("not waiting for confirmation")

// Apply deploys the saved site's service addresses as a change that waits
// for confirmation.
func (m *AddressTxs) Apply(ctx context.Context, req AddressApplyRequest) (*AddressTx, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, err := m.b.load(ctx)
	if err != nil {
		return nil, err
	}
	if cur != nil && cur.active() {
		return nil, busyErr(cur)
	}
	if id, err := m.b.networkPending(ctx); err != nil {
		return nil, err
	} else if id != "" {
		return nil, fmt.Errorf("%w (network change %s is waiting for confirmation)", network.ErrOtherChangePending, id)
	}
	if req.TimeoutSec == 0 {
		req.TimeoutSec = DefaultAddressTimeout
	}
	if req.TimeoutSec < 30 || req.TimeoutSec > 900 {
		return nil, errors.New("the confirmation window must be 30-900 seconds")
	}
	if req.Changes == nil {
		req.Changes = []BindingDiff{}
	}
	tx := &AddressTx{ID: m.newID(), Status: TxApplying, Summary: req.Summary, Changes: req.Changes, Created: m.now().UTC(),
		TimeoutSec: req.TimeoutSec, ActorID: req.Actor.ID, ActorName: req.Actor.Name}
	if req.Restore != nil {
		tx.Restores = req.Restore.Version
	}
	if err := m.b.store(ctx, tx); err != nil {
		return nil, err
	}
	id := tx.ID
	job, err := m.b.startApply(ctx, tx, req, func(v uint64) { m.recorded(id, v) }, func(ok bool, reason string) { m.applied(id, ok, reason) })
	if err != nil {
		now := m.now().UTC()
		tx.Status, tx.Reason, tx.Finished = TxFailed, err.Error(), &now
		_ = m.b.store(ctx, tx)
		m.b.finish(ctx, tx)
		m.b.audit(ctx, req.Actor, "apply", tx, err)
		return nil, err
	}
	tx.ApplyJob = job
	if err := m.b.store(ctx, tx); err != nil {
		return nil, err
	}
	m.b.audit(ctx, req.Actor, "apply", tx, nil)
	return tx, nil
}

// recorded notes the version a rollback restores.
func (m *AddressTxs) recorded(id string, version uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ctx := context.Background()
	tx, err := m.b.load(ctx)
	if err != nil || tx == nil || tx.ID != id {
		return
	}
	tx.RollbackTo = version
	_ = m.b.store(ctx, tx)
}

// applied starts the confirmation window, or records the failure (the
// deployment put the previous configuration back itself).
func (m *AddressTxs) applied(id string, ok bool, reason string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ctx := context.Background()
	tx, err := m.b.load(ctx)
	if err != nil || tx == nil || tx.ID != id || tx.Status != TxApplying {
		return
	}
	now := m.now().UTC()
	if !ok {
		tx.Status, tx.Finished = TxFailed, &now
		tx.Reason = "the change could not be applied and the previous configuration was put back"
		if reason != "" {
			tx.Reason += ": " + reason
		}
		_ = m.b.store(ctx, tx)
		m.b.finish(ctx, tx)
		return
	}
	deadline := now.Add(time.Duration(tx.TimeoutSec) * time.Second)
	tx.Status, tx.Deadline = TxPending, &deadline
	_ = m.b.store(ctx, tx)
	m.arm(id, deadline.Sub(now))
}

func (m *AddressTxs) arm(id string, d time.Duration) {
	if m.stop != nil {
		m.stop()
	}
	m.stop = m.after(d, func() { m.expire(id) })
}

func (m *AddressTxs) disarm() {
	if m.stop != nil {
		m.stop()
		m.stop = nil
	}
}

// expire rolls back a change nobody confirmed.
func (m *AddressTxs) expire(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ctx := context.Background()
	tx, err := m.b.load(ctx)
	if err != nil || tx == nil || tx.ID != id || tx.Status != TxPending {
		return
	}
	_ = m.rollbackLocked(ctx, tx, true, "not confirmed before the deadline", systemActor)
}

// Confirm keeps a pending change.
func (m *AddressTxs) Confirm(ctx context.Context, id string, actor audit.Actor) (*AddressTx, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	tx, err := m.b.load(ctx)
	if err != nil {
		return nil, err
	}
	if tx == nil || tx.ID != id || tx.Status != TxPending {
		return nil, fmt.Errorf("service-address change %s is %w (it may have been reverted)", id, ErrTxNotPending)
	}
	if tx.Deadline != nil && !m.now().Before(*tx.Deadline) {
		return nil, fmt.Errorf("service-address change %s missed its confirmation deadline", id)
	}
	m.disarm()
	now := m.now().UTC()
	tx.Status, tx.Finished = TxCommitted, &now
	if err := m.b.store(ctx, tx); err != nil {
		return nil, err
	}
	m.b.finish(ctx, tx)
	m.b.audit(ctx, actor, "confirm", tx, nil)
	return tx, nil
}

// Revert rolls a pending change back now.
func (m *AddressTxs) Revert(ctx context.Context, id string, actor audit.Actor) (*AddressTx, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	tx, err := m.b.load(ctx)
	if err != nil {
		return nil, err
	}
	if tx == nil || tx.ID != id || tx.Status != TxPending {
		return nil, fmt.Errorf("service-address change %s is %w", id, ErrTxNotPending)
	}
	m.disarm()
	who := actor.Name
	if who == "" {
		who = "an administrator"
	}
	if err := m.rollbackLocked(ctx, tx, false, "reverted by "+who, actor); err != nil {
		return nil, err
	}
	return tx, nil
}

// rollbackLocked starts the rollback job; a rollback that can't start is
// retried.
func (m *AddressTxs) rollbackLocked(ctx context.Context, tx *AddressTx, auto bool, reason string, actor audit.Actor) error {
	tx.Status, tx.Reason, tx.AutoReverted = TxRollingBack, reason, auto
	if err := m.b.store(ctx, tx); err != nil {
		return err
	}
	id := tx.ID
	job, err := m.b.startRollback(ctx, tx, func(ok bool, why string) { m.rolledBack(id, ok, why) })
	action := "revert"
	if auto {
		action = "auto_revert"
	}
	if err != nil {
		tx.Reason = reason + "; the rollback could not start (retrying): " + err.Error()
		_ = m.b.store(ctx, tx)
		m.b.audit(ctx, actor, action, tx, err)
		m.disarm()
		m.stop = m.after(15*time.Second, func() { m.retry(id) })
		return err
	}
	tx.RollbackJob = job
	if err := m.b.store(ctx, tx); err != nil {
		return err
	}
	m.b.audit(ctx, actor, action, tx, nil)
	return nil
}

func (m *AddressTxs) retry(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ctx := context.Background()
	tx, err := m.b.load(ctx)
	if err != nil || tx == nil || tx.ID != id || tx.Status != TxRollingBack {
		return
	}
	reason, _, _ := strings.Cut(tx.Reason, "; the rollback could not start")
	_ = m.rollbackLocked(ctx, tx, tx.AutoReverted, reason, systemActor)
}

func (m *AddressTxs) rolledBack(id string, ok bool, why string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ctx := context.Background()
	tx, err := m.b.load(ctx)
	if err != nil || tx == nil || tx.ID != id || tx.Status != TxRollingBack {
		return
	}
	now := m.now().UTC()
	tx.Status, tx.Finished = TxRolledBack, &now
	if !ok {
		tx.Status = TxRollbackFailed
		tx.Reason += "; the rollback failed: " + why
	}
	_ = m.b.store(ctx, tx)
	m.b.finish(ctx, tx)
}

// Recover takes up a change after easyims-api started: one that was being
// applied or rolled back, or whose deadline passed, is rolled back; a
// pending one gets its timer again.
func (m *AddressTxs) Recover(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	tx, err := m.b.load(ctx)
	if err != nil || tx == nil {
		return err
	}
	switch tx.Status {
	case TxApplying:
		if tx.RollbackTo == 0 {
			// Interrupted before anything was written: the configuration
			// in force was recorded first.
			now := m.now().UTC()
			tx.Status, tx.Finished, tx.Reason = TxFailed, &now, "easyims-api restarted before the change was applied; nothing was changed"
			if err := m.b.store(ctx, tx); err != nil {
				return err
			}
			m.b.finish(ctx, tx)
			return nil
		}
		return m.rollbackLocked(ctx, tx, true, "easyims-api restarted while the change was being applied", systemActor)
	case TxRollingBack:
		reason, _, _ := strings.Cut(tx.Reason, "; the rollback could not start")
		return m.rollbackLocked(ctx, tx, tx.AutoReverted, reason+" (resumed after easyims-api restarted)", systemActor)
	case TxPending:
		if tx.Deadline == nil || !m.now().Before(*tx.Deadline) {
			return m.rollbackLocked(ctx, tx, true, "not confirmed before the deadline (easyims-api was restarting)", systemActor)
		}
		m.b.resume(ctx, tx)
		m.arm(tx.ID, tx.Deadline.Sub(m.now()))
	}
	return nil
}

// Addresses runs service-address changes.
func (p *Provisioner) Addresses() *AddressTxs { return p.addr }
