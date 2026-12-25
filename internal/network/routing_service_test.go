package network

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/appconfig"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/db"
	"github.com/paulmataruso/easyims/internal/secrets"
	"github.com/paulmataruso/easyims/internal/secretstore"
)

// txAgent is a stand-in for easyims-agent in the service's unit tests: it
// keeps the transaction state and records what it was sent. The agent's
// real behaviour is covered by its own tests and the VM tests.
type txAgent struct {
	st      agentapi.NetState
	applied []agentapi.NetApplyRequest
	checked []string
	txs     []agentapi.NetTx
}

func (a *txAgent) NetState(context.Context) (*agentapi.NetState, error) {
	st := a.st
	return &st, nil
}

func (a *txAgent) NetApply(_ context.Context, req agentapi.NetApplyRequest) (*agentapi.NetTx, error) {
	a.applied = append(a.applied, req)
	t := agentapi.NetTx{ID: "20261212t120000-abcdef", Status: "pending", Summary: req.Summary, Meta: req.Meta,
		Created: time.Now(), Deadline: time.Now().Add(3 * time.Minute), Routing: "started"}
	a.st.Pending = &t
	a.txs = append(a.txs, t)
	return &t, nil
}

func (a *txAgent) finish(status string) (*agentapi.NetTx, error) {
	if a.st.Pending == nil {
		return nil, errors.New("nothing pending")
	}
	t := *a.st.Pending
	t.Status = status
	a.st.Pending = nil
	a.txs[len(a.txs)-1] = t
	return &t, nil
}

func (a *txAgent) NetCommit(context.Context, string) (*agentapi.NetTx, error) {
	return a.finish("committed")
}
func (a *txAgent) NetRollback(context.Context, string) (*agentapi.NetTx, error) {
	return a.finish("rolled_back")
}
func (a *txAgent) NetTransactions(context.Context) ([]agentapi.NetTx, error) { return a.txs, nil }
func (a *txAgent) RoutingCheck(_ context.Context, req agentapi.RoutingCheckRequest) (*agentapi.RoutingCheckResponse, error) {
	a.checked = append(a.checked, req.FRRConf)
	return &agentapi.RoutingCheckResponse{Checked: true, SyntaxOK: true, Issues: []agentapi.RoutingIssue{}}, nil
}
func (a *txAgent) RoutingQuery(context.Context, agentapi.RoutingQueryRequest) (*agentapi.RoutingQueryResponse, error) {
	return &agentapi.RoutingQueryResponse{JSON: json.RawMessage("{}")}, nil
}
func (a *txAgent) RoutingDisable(context.Context) (*agentapi.NetRoutingState, error) {
	return &a.st.Routing, nil
}

func testService(t *testing.T) (*Service, *txAgent, *secretstore.Store) {
	spec := os.Getenv("EASYIMS_TEST_DB")
	if spec == "" {
		t.Skip("EASYIMS_TEST_DB not set (user:password@host:port/database)")
	}
	cred, rest, _ := strings.Cut(spec, "@")
	user, pass, _ := strings.Cut(cred, ":")
	addr, name, _ := strings.Cut(rest, "/")
	ctx := context.Background()
	d, err := db.Open(ctx, appconfig.Database{User: user, Password: pass, Address: addr, Name: name})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if err := db.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`DELETE FROM app_settings WHERE name LIKE 'network.%'`, `DELETE FROM secrets WHERE name LIKE 'network.routing.%'`} {
		if _, err := d.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	kek := make([]byte, 32)
	_, _ = rand.Read(kek)
	box, _ := secrets.New(kek)
	store := secretstore.New(d, box)
	ag := &txAgent{st: agentapi.NetState{Owned: true, Routing: agentapi.NetRoutingState{Installed: true, Daemons: []string{}}}}
	s := NewService(d, ag, audit.New(d), func(context.Context) Services { return Services{} })
	s.SetSecrets(store)
	return s, ag, store
}

func TestRoutingSecretsLifecycle(t *testing.T) {
	s, ag, store := testService(t)
	ctx := context.Background()
	admin := Admin{ServerAddr: "198.51.100.220", ClientAddr: "198.51.100.50"}
	const key, pw = "Hm4c-Key-For-Ospf", "Bgp-Md5-Pw-9x"

	m := routingFixtures()["ospf-and-bgp"]
	p, err := s.Preview(ctx, m, admin)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(p.Problems, "\n"), "enter it") {
		t.Fatalf("missing secrets must block: %v", p.Problems)
	}

	m = routingFixtures()["ospf-and-bgp"]
	m.Routing.Transits[0].OSPF.Key = key
	m.Routing.BGP.Neighbors[0].Password = pw
	tx, p, err := s.Apply(ctx, ApplyRequest{Model: m, Acknowledge: true, Admin: admin, Actor: audit.SystemActor})
	if err != nil {
		t.Fatalf("apply: %v (%v %v)", err, p.Problems, p.Warnings)
	}
	req := ag.applied[0]
	if req.Routing == nil || !req.Routing.Enabled || !strings.Contains(req.Routing.FRRConf, "key-string "+key) || !strings.Contains(req.Routing.FRRConf, "password "+pw) {
		t.Fatalf("the agent must get the secrets substituted: %+v", req.Routing)
	}
	for _, where := range []string{req.Meta, req.Summary, tx.Summary} {
		if strings.Contains(where, key) || strings.Contains(where, pw) {
			t.Fatalf("a secret leaked into the transaction: %s", where)
		}
	}
	for _, f := range p.Files {
		if strings.Contains(f.After, key) || strings.Contains(f.After, pw) {
			t.Fatalf("a secret leaked into the preview file %s", f.Name)
		}
	}
	// Pending until kept.
	if _, err := store.Get(ctx, "network.routing.pending.ospf.vlan100"); err != nil {
		t.Fatalf("pending OSPF key: %v", err)
	}
	if _, err := store.Get(ctx, "network.routing.ospf.vlan100"); !errors.Is(err, secretstore.ErrNotFound) {
		t.Fatal("the key must not be live before Keep")
	}
	if _, err := s.Confirm(ctx, tx.ID, audit.SystemActor); err != nil {
		t.Fatal(err)
	}
	if v, err := store.Get(ctx, "network.routing.ospf.vlan100"); err != nil || v != key {
		t.Fatalf("kept key: %q %v", v, err)
	}
	if v, err := store.Get(ctx, "network.routing.bgp.10.0.100.1"); err != nil || v != pw {
		t.Fatalf("kept password: %q %v", v, err)
	}
	if _, err := store.Get(ctx, "network.routing.pending.ospf.vlan100"); !errors.Is(err, secretstore.ErrNotFound) {
		t.Fatal("pending entries must go after Keep")
	}
	var raw string
	if err := s.db.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE name = 'network.model'`).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(raw, key) || strings.Contains(raw, pw) {
		t.Fatal("a secret leaked into the saved model")
	}
	conf, err := s.RoutingConf(ctx)
	if err != nil || !strings.Contains(conf, "key-string «secret:network.routing.ospf.vlan100»") {
		t.Fatalf("drift baseline: %v\n%s", err, conf)
	}

	// The state marks what is stored.
	ag.st.Routing.Active, ag.st.Routing.Managed = true, true
	st, err := s.State(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Model.Routing.Transits[0].OSPF.KeySet || !st.Model.Routing.BGP.Neighbors[0].PasswordSet {
		t.Error("KeySet/PasswordSet must be true")
	}

	// A change without re-entering uses the stored secrets.
	m = st.Model
	m.Routing.BGP.Neighbors[0].Description = "renamed"
	if _, p, err = s.Apply(ctx, ApplyRequest{Model: m, Acknowledge: true, Admin: admin, Actor: audit.SystemActor}); err != nil {
		t.Fatalf("apply 2: %v %v", err, p.Problems)
	}
	if !strings.Contains(ag.applied[1].Routing.FRRConf, "password "+pw) {
		t.Fatal("the stored password must be used")
	}
	if _, err := s.Confirm(ctx, ag.st.Pending.ID, audit.SystemActor); err != nil {
		t.Fatal(err)
	}

	// Rotate the password, then revert: the old one stays.
	m.Routing.BGP.Neighbors[0].Password = "Rotated-Pw-77"
	tx, p, err = s.Apply(ctx, ApplyRequest{Model: m, Acknowledge: true, Admin: admin, Actor: audit.SystemActor})
	if err != nil {
		t.Fatalf("rotate: %v %v", err, p.Problems)
	}
	if p.Routing == nil || len(p.Routing.Secrets) != 2 {
		t.Fatalf("secret states: %+v", p.Routing)
	}
	if _, err := s.Revert(ctx, tx.ID, audit.SystemActor); err != nil {
		t.Fatal(err)
	}
	if v, _ := store.Get(ctx, "network.routing.bgp.10.0.100.1"); v != pw {
		t.Fatalf("a reverted rotation must keep the old password, got %q", v)
	}
	if _, err := store.Get(ctx, "network.routing.pending.bgp.10.0.100.1"); !errors.Is(err, secretstore.ErrNotFound) {
		t.Fatal("pending entries must go after Revert")
	}

	// Turning routing off stops FRR.
	m.Routing = nil
	m.Normalize()
	if _, p, err = s.Apply(ctx, ApplyRequest{Model: m, Acknowledge: true, Admin: admin, Actor: audit.SystemActor}); err != nil {
		t.Fatalf("off: %v %v", err, p.Problems)
	}
	last := ag.applied[len(ag.applied)-1]
	if last.Routing == nil || last.Routing.Enabled || last.Routing.PromTargets != "[]\n" {
		t.Fatalf("routing off: %+v", last.Routing)
	}
}

func TestTurnRoutingOffInModel(t *testing.T) {
	s, _, _ := testService(t)
	ctx := context.Background()
	if res, err := TurnRoutingOffInModel(ctx, s.db); err != nil || res.Before != nil {
		t.Fatalf("no saved model: %+v %v", res, err)
	}
	m := routingFixtures()["bgp-only"]
	m.Routes[0].Source = SourceLearned
	if err := s.save(ctx, m); err != nil {
		t.Fatal(err)
	}
	if err := s.saveRoutingConf(ctx, "router bgp 65010\n"); err != nil {
		t.Fatal(err)
	}
	res, err := TurnRoutingOffInModel(ctx, s.db)
	if err != nil {
		t.Fatal(err)
	}
	if res.Before.Routing == nil || res.After.Routing != nil || len(res.Pools) != 1 || res.Pools[0] != "10.45.0.0/16" {
		t.Fatalf("result: %+v", res)
	}
	saved, err := s.saved(ctx)
	if err != nil || saved.Routing != nil || saved.Routes[0].Source != "" || saved.Routes[0].Gateway != "198.51.100.168" {
		t.Fatalf("saved: %+v %v", saved, err)
	}
	if errs := saved.Validate(); len(errs) != 0 {
		t.Fatalf("the model after recovery must stay valid: %v", errs)
	}
	if conf, _ := s.RoutingConf(ctx); conf != "" {
		t.Fatal("the drift baseline must go")
	}
	res, err = TurnRoutingOffInModel(ctx, s.db)
	if err != nil || res.Before.Routing != nil || len(res.Pools) != 0 {
		t.Fatalf("second run must change nothing: %+v %v", res, err)
	}
}
