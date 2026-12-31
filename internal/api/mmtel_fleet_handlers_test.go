package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/humatest"

	"github.com/Easy5GCore/EasyCore-MMTel/admin"
	"github.com/Easy5GCore/EasyCore-MMTel/engine"
	"github.com/Easy5GCore/EasyCore-MMTel/simservs"
	"github.com/Easy5GCore/EasyCore-MMTel/store"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/ims"
)

// bareStore is a store with no compiled view (ErrNoFleet).
type bareStore struct{ admin.Store }

// fleetStore is a store with the compiled view, over fixed rows.
type fleetStore struct {
	bareStore
	rows     []store.FleetRow
	filter   store.FleetFilter
	after    string
	limit    int
	counts   store.CompiledCounts
	forced   []bool
	rebuild  store.CompileStats
	findErr  error
	findRecs map[string]store.Record
}

func (f *fleetStore) Fleet(_ context.Context, fl store.FleetFilter, after string, limit int) ([]store.FleetRow, string, error) {
	f.filter, f.after, f.limit = fl, after, limit
	next := ""
	if len(f.rows) > 1 {
		next = f.rows[len(f.rows)-1].IMSI
	}
	return f.rows, next, nil
}
func (f *fleetStore) CompileAll(_ context.Context, force bool, _ func(store.CompileStats)) (store.CompileStats, error) {
	f.forced = append(f.forced, force)
	f.counts = store.CompiledCounts{Documents: f.counts.Documents, Current: f.counts.Documents}
	return f.rebuild, nil
}
func (f *fleetStore) CompiledCounts(context.Context) (store.CompiledCounts, error) {
	return f.counts, nil
}
func (f *fleetStore) Find(_ context.Context, id string) (store.Record, error) {
	if r, ok := f.findRecs[id]; ok {
		return r, nil
	}
	return store.Record{}, store.ErrNotFound
}

func fleetAPI(t *testing.T, st admin.Store, audits *[]audit.Entry, perms ...auth.Permission) humatest.TestAPI {
	t.Helper()
	_, api := humatest.New(t)
	p := &auth.Principal{UserID: 1, Username: "pat", Permissions: map[auth.Permission]bool{}}
	for _, x := range perms {
		p.Permissions[x] = true
	}
	api.UseMiddleware(func(ctx huma.Context, next func(huma.Context)) { next(huma.WithValue(ctx, principalKey, p)) })
	s := &Server{d: Deps{Log: slog.New(slog.DiscardHandler), MMTel: admin.NewWith(st)}}
	s.api = api
	s.onAudit = func(e audit.Entry) { *audits = append(*audits, e) }
	s.registerMMTelFleet()
	return api
}

func TestFleetViews(t *testing.T) {
	fs := &fleetStore{rows: []store.FleetRow{
		{IMSI: "001010000000001", MSISDN: "15125550001", CFU: simservs.Divert{On: true, Target: "tel:+15125550100"}},
		{IMSI: "001010000000002", MSISDN: "15125550002"},
	}}
	var au []audit.Entry
	api := fleetAPI(t, fs, &au, auth.PermSubscribersRead)

	resp := api.Get("/mmtel/services/fleet?view=cfu&limit=2")
	if resp.Code != http.StatusOK {
		t.Fatalf("%d %s", resp.Code, resp.Body)
	}
	if !fs.filter.CFUOn || fs.limit != 2 {
		t.Errorf("filter %+v limit %d", fs.filter, fs.limit)
	}
	var got FleetRows
	if err := json.Unmarshal(resp.Body.Bytes(), &got); err != nil || len(got.Rows) != 2 || got.Next != "001010000000002" {
		t.Fatalf("%v %+v", err, got)
	}

	resp = api.Get("/mmtel/services/fleet?view=forwarding&target=%2B15125550100&after=001010000000002")
	if resp.Code != http.StatusOK || fs.filter.ForwardsTo != "+15125550100" || fs.after != "001010000000002" || fs.limit != 50 {
		t.Fatalf("%d %s %+v after=%q limit=%d", resp.Code, resp.Body, fs.filter, fs.after, fs.limit)
	}
	if resp = api.Get("/mmtel/services/fleet?view=unsupported"); resp.Code != http.StatusOK || !fs.filter.Unsupported {
		t.Fatalf("%d %s", resp.Code, resp.Body)
	}
	// A forward needs a number; a view, an enum value; the cursor, an IMSI.
	for _, q := range []string{"view=forwarding", "view=other", "", "view=cfu&after=12", "view=cfu&limit=501"} {
		if resp = api.Get("/mmtel/services/fleet?" + q); resp.Code != http.StatusUnprocessableEntity {
			t.Errorf("%q: %d %s", q, resp.Code, resp.Body)
		}
	}
}

func TestFleetNeedsReadPermission(t *testing.T) {
	var au []audit.Entry
	api := fleetAPI(t, &fleetStore{}, &au)
	if resp := api.Get("/mmtel/services/fleet?view=cfu"); resp.Code != http.StatusForbidden {
		t.Errorf("fleet: %d", resp.Code)
	}
	if resp := api.Get("/mmtel/services/compiled"); resp.Code != http.StatusForbidden {
		t.Errorf("compiled: %d", resp.Code)
	}
	if resp := api.Post("/mmtel/services/compiled/rebuild", map[string]any{"force": false}); resp.Code != http.StatusForbidden {
		t.Errorf("rebuild: %d", resp.Code)
	}
	// Reading is not enough to rebuild.
	api = fleetAPI(t, &fleetStore{}, &au, auth.PermConfigRead, auth.PermSubscribersRead)
	if resp := api.Post("/mmtel/services/compiled/rebuild", map[string]any{"force": true}); resp.Code != http.StatusForbidden {
		t.Errorf("rebuild with read: %d", resp.Code)
	}
}

func TestCompiledCountsAndRebuildIsAudited(t *testing.T) {
	fs := &fleetStore{counts: store.CompiledCounts{Documents: 10, Current: 7, Stale: 2, Missing: 1},
		rebuild: store.CompileStats{Documents: 10, Compiled: 3, Current: 7}}
	var au []audit.Entry
	api := fleetAPI(t, fs, &au, auth.PermConfigRead, auth.PermConfigWrite)

	resp := api.Get("/mmtel/services/compiled")
	var c CompiledStatus
	if resp.Code != http.StatusOK || json.Unmarshal(resp.Body.Bytes(), &c) != nil || c.Documents != 10 || c.Stale != 2 || c.Missing != 1 || c.Complete {
		t.Fatalf("%d %s", resp.Code, resp.Body)
	}
	resp = api.Post("/mmtel/services/compiled/rebuild", map[string]any{"force": true})
	var r RebuildResult
	if resp.Code != http.StatusOK || json.Unmarshal(resp.Body.Bytes(), &r) != nil || r.Compiled != 3 || !r.Counts.Complete {
		t.Fatalf("%d %s", resp.Code, resp.Body)
	}
	if len(fs.forced) != 1 || !fs.forced[0] {
		t.Errorf("force: %v", fs.forced)
	}
	if len(au) != 1 || au[0].Action != "mmtel.compiled_rebuild" || au[0].Details["force"] != true || au[0].Details["compiled"] != 3 {
		t.Errorf("audit: %+v", au)
	}
}

func TestNoFleetIs501WithACode(t *testing.T) {
	var au []audit.Entry
	api := fleetAPI(t, bareStore{}, &au, auth.PermConfigRead, auth.PermConfigWrite, auth.PermSubscribersRead)
	for name, resp := range map[string]*httptest.ResponseRecorder{
		"fleet":    api.Get("/mmtel/services/fleet?view=cfu"),
		"compiled": api.Get("/mmtel/services/compiled"),
		"rebuild":  api.Post("/mmtel/services/compiled/rebuild", map[string]any{"force": false}),
	} {
		if resp.Code != http.StatusNotImplemented || !strings.Contains(resp.Body.String(), "mmtel.no_fleet") {
			t.Errorf("%s: %d %s", name, resp.Code, resp.Body)
		}
	}
	if len(au) != 1 || au[0].Result != audit.ResultFailure {
		t.Errorf("a failed rebuild is audited too: %+v", au)
	}
	if !errors.Is(admin.ErrNoFleet, admin.ErrNoFleet) {
		t.Fatal("unreachable")
	}
}

func TestSimulationScenario(t *testing.T) {
	mk := func(f func(*simulateInput)) *simulateInput {
		in := &simulateInput{}
		f(in)
		return in
	}
	// Terminating by default: the subscriber is the called party.
	sc, err := simulationScenario("15125550001", mk(func(in *simulateInput) { in.Body.Caller = "15125550002"; in.Body.State = "busy" }))
	if err != nil || sc.Called != "15125550001" || sc.Caller != "15125550002" || sc.State != "busy" {
		t.Fatalf("%v %+v", err, sc)
	}
	// Originating: the subscriber is the caller.
	sc, err = simulationScenario("15125550001", mk(func(in *simulateInput) { in.Body.Case = "orig"; in.Body.Called = "+15125550999" }))
	if err != nil || sc.Caller != "15125550001" {
		t.Fatalf("%v %+v", err, sc)
	}
	// No number and nothing typed: refused.
	if _, err = simulationScenario("", mk(func(in *simulateInput) {})); err == nil {
		t.Error("called is required")
	}
	if _, err = simulationScenario("", mk(func(in *simulateInput) { in.Body.Case = "orig"; in.Body.Called = "1" })); err == nil {
		t.Error("caller is required for an originating call")
	}
	if _, err = simulationScenario("1", mk(func(in *simulateInput) { in.Body.At = "yesterday" })); err == nil {
		t.Error("at is RFC 3339")
	}
	sc, err = simulationScenario("1", mk(func(in *simulateInput) {
		in.Body.At = "2026-12-31T10:00:00Z"
		in.Body.Anonymous, in.Body.Video = true, true
	}))
	if err != nil || !sc.At.Equal(time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)) || !sc.Anonymous || !sc.Video {
		t.Fatalf("%v %+v", err, sc)
	}
}

// The dry run goes through the module with the engine configuration the
// daemon is rendered with: an unknown called party continues, and a busy one is refused.
func TestSimulateThroughTheModule(t *testing.T) {
	site := ims.Defaults()
	site.MMTel.Enabled = true
	site.Normalize()
	cfg := ims.MMTelEngineConfig(site)
	if cfg.Domain != site.Domain {
		t.Errorf("domain %q, want %q", cfg.Domain, site.Domain)
	}
	sim, err := admin.NewWith(&fleetStore{}).Simulate(context.Background(), cfg, engine.Scenario{Called: "15125550001", State: "busy"})
	if err != nil || sim.Decision.Action != "continue" || sim.Decision.Known || sim.Outcome.Code != 486 {
		t.Fatalf("%v %+v", err, sim)
	}
	if _, err = admin.NewWith(bareStore{}).Simulate(context.Background(), cfg, engine.Scenario{Called: "1"}); !errors.Is(err, admin.ErrNoFleet) {
		t.Errorf("%v", err)
	}
}
