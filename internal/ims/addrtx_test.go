package ims

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/network"
)

// fakeAddrBackend stands in for deployments and jobs: it keeps the
// change in memory (as the database would) and lets the test finish jobs.
type fakeAddrBackend struct {
	saved      []byte
	netPending string
	applyErr   error
	jobs       uint64
	applyDone  func(bool, string)
	recorded   func(uint64)
	rollbacks  []string // the reason of each rollback started
	rbDone     func(bool, string)
	rbErr      error
	held       bool
	audits     []string
}

func (f *fakeAddrBackend) load(context.Context) (*AddressTx, error) {
	if f.saved == nil {
		return nil, nil
	}
	tx := &AddressTx{}
	return tx, jsonUnmarshal(f.saved, tx)
}
func (f *fakeAddrBackend) store(_ context.Context, tx *AddressTx) error {
	b, err := jsonMarshal(tx)
	f.saved = b
	return err
}
func (f *fakeAddrBackend) networkPending(context.Context) (string, error) { return f.netPending, nil }
func (f *fakeAddrBackend) startApply(_ context.Context, _ *AddressTx, _ AddressApplyRequest, rec func(uint64), done func(bool, string)) (uint64, error) {
	if f.applyErr != nil {
		return 0, f.applyErr
	}
	f.held = true
	f.jobs++
	f.recorded, f.applyDone = rec, done
	return f.jobs, nil
}
func (f *fakeAddrBackend) startRollback(_ context.Context, tx *AddressTx, done func(bool, string)) (uint64, error) {
	if f.rbErr != nil {
		return 0, f.rbErr
	}
	f.held = true
	f.jobs++
	f.rollbacks = append(f.rollbacks, tx.Reason)
	f.rbDone = done
	return f.jobs, nil
}
func (f *fakeAddrBackend) resume(context.Context, *AddressTx) { f.held = true }
func (f *fakeAddrBackend) finish(context.Context, *AddressTx) { f.held = false }
func (f *fakeAddrBackend) audit(_ context.Context, _ audit.Actor, action string, _ *AddressTx, err error) {
	if err != nil {
		action += " (failed)"
	}
	f.audits = append(f.audits, action)
}

// fakeClock fires timers when the test moves time on.
type fakeClock struct {
	now    time.Time
	timers []*fakeTimer
}
type fakeTimer struct {
	at      time.Time
	f       func()
	stopped bool
}

func (c *fakeClock) Now() time.Time { return c.now }
func (c *fakeClock) After(d time.Duration, f func()) func() bool {
	t := &fakeTimer{at: c.now.Add(d), f: f}
	c.timers = append(c.timers, t)
	return func() bool { was := !t.stopped; t.stopped = true; return was }
}
func (c *fakeClock) Advance(d time.Duration) {
	c.now = c.now.Add(d)
	for _, t := range c.timers {
		if !t.stopped && !t.at.After(c.now) {
			t.stopped = true
			t.f()
		}
	}
}

func newTestTxs() (*AddressTxs, *fakeAddrBackend, *fakeClock) {
	b := &fakeAddrBackend{}
	c := &fakeClock{now: time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)}
	return newAddressTxs(b, c.Now, c.After), b, c
}

var admin = audit.Actor{Type: "user", ID: 1, Name: "paul"}

// applied runs a change to the point where it waits for confirmation.
func applied(t *testing.T, m *AddressTxs, b *fakeAddrBackend) *AddressTx {
	t.Helper()
	ctx := context.Background()
	tx, err := m.Apply(ctx, AddressApplyRequest{Actor: admin, Summary: "media: 192.0.2.10 → 198.51.100.10"})
	if err != nil {
		t.Fatal(err)
	}
	if tx.Status != TxApplying || tx.TimeoutSec != DefaultAddressTimeout {
		t.Fatalf("after apply: %+v", tx)
	}
	b.recorded(41)
	b.applyDone(true, "")
	cur, _ := m.Current(ctx)
	if cur.Status != TxPending || cur.RollbackTo != 41 || cur.Deadline == nil {
		t.Fatalf("after the deployment: %+v", cur)
	}
	return cur
}

func TestAddressTxConfirm(t *testing.T) {
	m, b, c := newTestTxs()
	ctx := context.Background()
	tx := applied(t, m, b)
	if got := tx.Deadline.Sub(c.now); got != 180*time.Second {
		t.Errorf("window %s, want 3 minutes", got)
	}
	c.Advance(170 * time.Second)
	kept, err := m.Confirm(ctx, tx.ID, admin)
	if err != nil {
		t.Fatal(err)
	}
	if kept.Status != TxCommitted || b.held {
		t.Errorf("after confirm: %+v (held %v)", kept, b.held)
	}
	// The timer is off: nothing is rolled back later.
	c.Advance(time.Hour)
	if len(b.rollbacks) != 0 {
		t.Errorf("rolled back after confirm: %v", b.rollbacks)
	}
	if _, err := m.Confirm(ctx, tx.ID, admin); !errors.Is(err, ErrTxNotPending) {
		t.Errorf("second confirm: %v", err)
	}
	if strings.Join(b.audits, ",") != "apply,confirm" {
		t.Errorf("audits: %v", b.audits)
	}
}

func TestAddressTxRevert(t *testing.T) {
	m, b, c := newTestTxs()
	ctx := context.Background()
	tx := applied(t, m, b)
	got, err := m.Revert(ctx, tx.ID, admin)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != TxRollingBack || got.AutoReverted || len(b.rollbacks) != 1 || !strings.Contains(b.rollbacks[0], "reverted by paul") {
		t.Fatalf("revert: %+v %v", got, b.rollbacks)
	}
	// Still one change in progress until the rollback job ends.
	if err := m.Busy(ctx); !errors.Is(err, network.ErrOtherChangePending) {
		t.Errorf("busy while rolling back: %v", err)
	}
	b.rbDone(true, "")
	cur, _ := m.Current(ctx)
	if cur.Status != TxRolledBack || cur.Finished == nil || b.held {
		t.Errorf("after the rollback: %+v", cur)
	}
	if err := m.Busy(ctx); err != nil {
		t.Errorf("busy after the rollback: %v", err)
	}
	c.Advance(time.Hour)
	if len(b.rollbacks) != 1 {
		t.Errorf("the deadline fired after a revert: %v", b.rollbacks)
	}
	if strings.Join(b.audits, ",") != "apply,revert" {
		t.Errorf("audits: %v", b.audits)
	}
}

func TestAddressTxExpiry(t *testing.T) {
	m, b, c := newTestTxs()
	ctx := context.Background()
	tx := applied(t, m, b)
	c.Advance(179 * time.Second)
	if len(b.rollbacks) != 0 {
		t.Fatal("rolled back before the deadline")
	}
	c.Advance(time.Second)
	cur, _ := m.Current(ctx)
	if cur.Status != TxRollingBack || !cur.AutoReverted || len(b.rollbacks) != 1 || !strings.Contains(b.rollbacks[0], "not confirmed") {
		t.Fatalf("at the deadline: %+v %v", cur, b.rollbacks)
	}
	if _, err := m.Confirm(ctx, tx.ID, admin); !errors.Is(err, ErrTxNotPending) {
		t.Errorf("confirm after the deadline: %v", err)
	}
	b.rbDone(false, "kamailio-pcscf.service failed")
	cur, _ = m.Current(ctx)
	if cur.Status != TxRollbackFailed || !strings.Contains(cur.Reason, "kamailio-pcscf") {
		t.Errorf("failed rollback: %+v", cur)
	}
	if strings.Join(b.audits, ",") != "apply,auto_revert" {
		t.Errorf("audits: %v", b.audits)
	}
}

func TestAddressTxConfirmAtDeadline(t *testing.T) {
	m, b, c := newTestTxs()
	tx := applied(t, m, b)
	// The clock passed the deadline but the timer hasn't run yet.
	c.now = c.now.Add(181 * time.Second)
	if _, err := m.Confirm(context.Background(), tx.ID, admin); err == nil || !strings.Contains(err.Error(), "deadline") {
		t.Errorf("late confirm accepted: %v", err)
	}
}

func TestAddressTxRestart(t *testing.T) {
	ctx := context.Background()
	m, b, c := newTestTxs()
	applied(t, m, b)
	saved := b.saved

	// easyims-api restarts after the deadline: the change is rolled back
	// at start-up.
	m2, b2, c2 := newTestTxs()
	b2.saved, c2.now = saved, c.now.Add(10*time.Minute)
	if err := m2.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	cur, _ := m2.Current(ctx)
	if cur.Status != TxRollingBack || !cur.AutoReverted || len(b2.rollbacks) != 1 {
		t.Fatalf("expired at start-up: %+v %v", cur, b2.rollbacks)
	}
	b2.rbDone(true, "")
	if cur, _ = m2.Current(ctx); cur.Status != TxRolledBack {
		t.Errorf("after the rollback: %+v", cur)
	}

	// Restarted inside the window: the change waits again, with the time
	// it has left, and the components are reserved again.
	m3, b3, c3 := newTestTxs()
	b3.saved, c3.now = saved, c.now.Add(60*time.Second)
	if err := m3.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if cur, _ = m3.Current(ctx); cur.Status != TxPending || !b3.held {
		t.Fatalf("resumed: %+v held %v", cur, b3.held)
	}
	c3.Advance(119 * time.Second)
	if len(b3.rollbacks) != 0 {
		t.Fatal("rolled back early after a restart")
	}
	c3.Advance(time.Second)
	if len(b3.rollbacks) != 1 {
		t.Fatal("not rolled back at the original deadline")
	}

	// Restarted while the change was being deployed: rolled back to the
	// version recorded first; before that version existed nothing changed.
	m4, b4, _ := newTestTxs()
	tx := &AddressTx{ID: "20261212t100000-abcdef", Status: TxApplying, RollbackTo: 41, TimeoutSec: 180}
	_ = b4.store(ctx, tx)
	if err := m4.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if cur, _ = m4.Current(ctx); cur.Status != TxRollingBack || !strings.Contains(cur.Reason, "restarted while") {
		t.Errorf("interrupted apply: %+v", cur)
	}
	m5, b5, _ := newTestTxs()
	tx.RollbackTo, tx.Status = 0, TxApplying
	_ = b5.store(ctx, tx)
	if err := m5.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if cur, _ = m5.Current(ctx); cur.Status != TxFailed || len(b5.rollbacks) != 0 {
		t.Errorf("interrupted before anything changed: %+v", cur)
	}
}

func TestAddressTxRefusals(t *testing.T) {
	ctx := context.Background()
	m, b, _ := newTestTxs()
	applied(t, m, b)
	// A second change, a deployment or a network change waits.
	if _, err := m.Apply(ctx, AddressApplyRequest{Actor: admin}); !errors.Is(err, network.ErrOtherChangePending) {
		t.Errorf("second apply: %v", err)
	}
	if err := m.Busy(ctx); !errors.Is(err, network.ErrOtherChangePending) {
		t.Errorf("busy: %v", err)
	}
	// A pending network change blocks a service-address change.
	m2, b2, _ := newTestTxs()
	b2.netPending = "20261212t095900-012345"
	if _, err := m2.Apply(ctx, AddressApplyRequest{Actor: admin}); !errors.Is(err, network.ErrOtherChangePending) || !strings.Contains(err.Error(), "network change") {
		t.Errorf("apply during a network change: %v", err)
	}
	// Bad window.
	m3, _, _ := newTestTxs()
	if _, err := m3.Apply(ctx, AddressApplyRequest{TimeoutSec: 10}); err == nil {
		t.Error("10 s window accepted")
	}
	// A deployment that can't start fails the change and frees the lock.
	m4, b4, _ := newTestTxs()
	b4.applyErr = errors.New("validation failed")
	if _, err := m4.Apply(ctx, AddressApplyRequest{Actor: admin}); err == nil {
		t.Fatal("apply error swallowed")
	}
	if cur, _ := m4.Current(ctx); cur.Status != TxFailed || m4.Busy(ctx) != nil {
		t.Errorf("failed apply: %+v", cur)
	}
	// A deployment that fails (its own compensation restored the files)
	// ends the change without a rollback.
	m5, b5, _ := newTestTxs()
	if _, err := m5.Apply(ctx, AddressApplyRequest{Actor: admin}); err != nil {
		t.Fatal(err)
	}
	b5.applyDone(false, "kamailio -c failed")
	if cur, _ := m5.Current(ctx); cur.Status != TxFailed || !strings.Contains(cur.Reason, "kamailio -c failed") || len(b5.rollbacks) != 0 || b5.held {
		t.Errorf("failed deployment: %+v", cur)
	}
	// Reverting what isn't pending is refused.
	if _, err := m5.Revert(ctx, "20261212t100000-abcdef", admin); !errors.Is(err, ErrTxNotPending) {
		t.Errorf("revert of a failed change: %v", err)
	}
}

func TestAddressTxRollbackRetry(t *testing.T) {
	m, b, c := newTestTxs()
	ctx := context.Background()
	tx := applied(t, m, b)
	b.rbErr = errors.New("a configuration change is already running")
	if _, err := m.Revert(ctx, tx.ID, admin); err == nil {
		t.Fatal("rollback start error swallowed")
	}
	if cur, _ := m.Current(ctx); cur.Status != TxRollingBack {
		t.Fatalf("after a failed start: %+v", cur)
	}
	b.rbErr = nil
	c.Advance(15 * time.Second)
	if len(b.rollbacks) != 1 || strings.Contains(b.rollbacks[0], "could not start") {
		t.Fatalf("retry: %v", b.rollbacks)
	}
}

func jsonMarshal(v any) ([]byte, error)   { return json.Marshal(v) }
func jsonUnmarshal(b []byte, v any) error { return json.Unmarshal(b, v) }

// A rollback from the history is a transaction like a service-address
// change: the configuration in force is recorded first, and it is reverted
// unless confirmed in time.
func TestAddressTxRestoreExpires(t *testing.T) {
	m, b, c := newTestTxs()
	ctx := context.Background()
	tx, err := m.Apply(ctx, AddressApplyRequest{Actor: admin, Summary: "roll back to version 7", Restore: &SiteRestore{Version: 7}})
	if err != nil {
		t.Fatal(err)
	}
	if tx.Restores != 7 || tx.Status != TxApplying {
		t.Fatalf("after apply: %+v", tx)
	}
	b.recorded(52)
	b.applyDone(true, "")
	c.Advance(181 * time.Second)
	cur, _ := m.Current(ctx)
	if cur.Status != TxRollingBack || !cur.AutoReverted || cur.RollbackTo != 52 || cur.Restores != 7 || len(b.rollbacks) != 1 {
		t.Fatalf("after the deadline: %+v", cur)
	}
}
