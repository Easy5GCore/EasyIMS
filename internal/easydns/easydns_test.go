package easydns

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/paulmataruso/easyims/internal/cluster"
	"github.com/paulmataruso/easyims/internal/corelink"
	"github.com/paulmataruso/easyims/internal/ims"
	"github.com/paulmataruso/easyims/internal/jobs"
)

type memKV struct {
	mu sync.Mutex
	m  map[string]string
}

func (k *memKV) Get(_ context.Context, n string) (string, bool, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	v, ok := k.m[n]
	return v, ok, nil
}

func (k *memKV) Put(_ context.Context, n, v string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.m == nil {
		k.m = map[string]string{}
	}
	k.m[n] = v
	return nil
}

// fakeCore is a core that stores pushes and answers lookups.
type fakeCore struct {
	mu        sync.Mutex
	puts      []corelink.DNSPush
	mode      string // core DNS mode
	servers   []string
	failPut   int
	lookupBad bool
	pcscf     string
}

func (f *fakeCore) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("PUT /api/v1/link/ims/dns", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.failPut != 0 {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(f.failPut)
			_, _ = w.Write([]byte(`{"code":"link.dns_zone_foreign","detail":"a zone is not under the core's PLMN"}`))
			return
		}
		var d corelink.DNSPush
		_ = json.NewDecoder(r.Body).Decode(&d)
		f.puts = append(f.puts, d)
		n := 0
		for _, z := range d.Zones {
			n += len(z.Records)
		}
		_ = json.NewEncoder(w).Encode(corelink.DNSPushResult{Stored: true, ETag: `"e1"`, CoreMode: f.mode, Published: f.mode == "easydns", Records: n, Notes: []string{}})
	})
	mux.HandleFunc("GET /api/v1/link/manifest", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		m := map[string]any{"dns": map[string]any{"mode": f.mode, "servers": f.servers,
			"easydns": map[string]any{"owned": true, "servers": f.servers, "names": []string{"ns1.example.net.", "ns2.example.net."},
				"auth": "192.0.2.50", "recursive": "192.0.2.51", "ims_zones": len(f.puts) > 0 && f.mode == "easydns"}}}
		_ = json.NewEncoder(w).Encode(m)
	})
	mux.HandleFunc("POST /api/v1/link/dns/lookup", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		var q corelink.DNSLookupRequest
		_ = json.NewDecoder(r.Body).Decode(&q)
		data := f.pcscf
		if f.lookupBad {
			data = "192.0.2.99"
		}
		_ = json.NewEncoder(w).Encode(corelink.DNSLookupResult{Server: q.Server, Address: "192.0.2.53", Status: "NOERROR",
			Answer: []corelink.DNSRR{{Name: q.Name, Type: "A", TTL: 300, Data: data}}, Flags: []string{"qr", "aa"}})
	})
	return mux
}

type fakeLink struct{ base string }

func (l fakeLink) Client(context.Context) (*corelink.Client, *corelink.Link, error) {
	return &corelink.Client{Base: l.base, Token: "t", HTTP: http.DefaultClient}, &corelink.Link{}, nil
}
func (fakeLink) Done(*corelink.Client)                {}
func (fakeLink) DNS() (*corelink.CoreDNS, time.Time)  { return nil, time.Time{} }
func (fakeLink) Cluster() (*cluster.Model, time.Time) { return nil, time.Time{} }

type fakeSites struct {
	mu sync.Mutex
	st ims.State
}

func (f *fakeSites) Load(context.Context) (ims.State, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.st, nil
}

func (f *fakeSites) set(mode string, servers []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.st.Site.DNS.Mode, f.st.Site.DNS.Servers = mode, servers
	f.st.Applied = nil
}

func testSite() ims.Site {
	s := ims.Defaults()
	s.Domain = "ims.mnc001.mcc001.3gppnetwork.org"
	s.PCSCF.IP = "192.0.2.70"
	s.ICSCF.IP, s.SCSCF.IP, s.HSS.IP = "127.0.0.1", "127.0.0.1", "127.0.0.1"
	s.Normalize()
	return s
}

// fakeDeployer runs the request's steps in order and compensates in reverse
// when one fails, as the job runner does.
type fakeDeployer struct {
	sites *fakeSites
	fail  string // step name to fail
	done  chan struct{}
}

func (d *fakeDeployer) DeployDNSMode(ctx context.Context, mode string, servers []string, req ims.DeployRequest) (uint64, error) {
	old, oldSrv := d.sites.st.Site.DNS.Mode, d.sites.st.Site.DNS.Servers
	steps := append([]jobs.Step{}, req.Before...)
	steps = append(steps, jobs.Step{Name: "switch", Do: func(*jobs.StepContext) error { d.sites.set(mode, servers); return nil },
		Undo: func(*jobs.StepContext) error { d.sites.set(old, oldSrv); return nil }})
	steps = append(steps, req.After...)
	sc := &jobs.StepContext{Context: ctx, Detail: func(string) {}, Values: map[string]any{}}
	var err error
	ran := 0
	for _, s := range steps {
		if s.Name == d.fail {
			err = errors.New("forced failure")
			break
		}
		if err = s.Do(sc); err != nil {
			break
		}
		ran++
	}
	status := jobs.StatusSucceeded
	if err != nil {
		status = jobs.StatusRolledBack
		for i := ran - 1; i >= 0; i-- {
			if steps[i].Undo != nil {
				_ = steps[i].Undo(sc)
			}
		}
	}
	j := &jobs.Job{ID: 7, Status: status}
	if err != nil {
		j.Error = err.Error()
	}
	go func() { req.Done(context.Background(), j); close(d.done) }()
	return 7, nil
}

type rig struct {
	core  *fakeCore
	srv   *httptest.Server
	kv    *memKV
	sites *fakeSites
	pub   *Publisher
	m     *Manager
	dep   *fakeDeployer
}

// settle waits for the fake deploy to finish and then for the run to record
// its outcome: the run writes its last phase just after the deploy returns,
// so reading it straight after the deploy's signal races under load.
func (r *rig) settle(t *testing.T) {
	t.Helper()
	<-r.dep.done
	deadline := time.Now().Add(5 * time.Second)
	for r.m.Last(context.Background()).Phase == PhaseRunning {
		if time.Now().After(deadline) {
			t.Fatal("the run never recorded its outcome")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func newRig(t *testing.T) *rig {
	t.Helper()
	core := &fakeCore{mode: "easydns", servers: []string{"192.0.2.53", "192.0.2.54"}, pcscf: "192.0.2.70"}
	srv := httptest.NewServer(core.handler())
	t.Cleanup(srv.Close)
	kv := &memKV{}
	site := testSite()
	sites := &fakeSites{st: ims.State{Site: site, Deployed: true}}
	pub := &Publisher{KV: kv, Site: func(ctx context.Context) (ims.Site, bool, error) {
		st, _ := sites.Load(ctx)
		return st.Live(), st.Deployed, nil
	}}
	dep := &fakeDeployer{sites: sites, done: make(chan struct{})}
	m := &Manager{Link: fakeLink{srv.URL}, Sites: sites, Deploy: dep, Pub: pub, KV: kv, Sleep: func(time.Duration) {}}
	good := func(_ context.Context, _, name, _ string) ([]string, error) {
		if strings.HasPrefix(name, "pcscf.") {
			return []string{"192.0.2.70"}, nil
		}
		for _, n := range ims.Names(testSite()) {
			if n.Name == name {
				return []string{n.Address}, nil
			}
		}
		return nil, errors.New("no such host")
	}
	m.Direct, m.System, m.Local = good, good, good
	return &rig{core: core, srv: srv, kv: kv, sites: sites, pub: pub, m: m, dep: dep}
}

func (r *rig) client() *corelink.Client {
	return &corelink.Client{Base: r.srv.URL, Token: "t", HTTP: http.DefaultClient}
}

func TestPublisherPushesOnChangeFailoverAndRefresh(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	r.pub.Now = func() time.Time { return now }
	c := r.client()
	st, pushed, err := r.pub.Sync(ctx, c, "a", nil, false)
	if err != nil || !pushed || !st.Stored || st.Records == 0 || st.Mode != "local" {
		t.Fatalf("first: %+v %v %v", st, pushed, err)
	}
	if _, pushed, _ = r.pub.Sync(ctx, c, "a", nil, false); pushed {
		t.Error("unchanged content pushed again")
	}
	now = now.Add(5 * time.Minute)
	if _, pushed, _ = r.pub.Sync(ctx, c, "a", nil, false); pushed {
		t.Error("pushed inside the refresh time")
	}
	if _, pushed, _ = r.pub.Sync(ctx, c, "b", nil, false); !pushed {
		t.Error("a core failover did not push")
	}
	now = now.Add(11 * time.Minute)
	if _, pushed, _ = r.pub.Sync(ctx, c, "b", nil, false); !pushed {
		t.Error("no refresh after 10 minutes")
	}
	r.sites.mu.Lock()
	r.sites.st.Site.PCSCF.IP = "192.0.2.71"
	r.sites.mu.Unlock()
	if _, pushed, _ = r.pub.Sync(ctx, c, "b", nil, false); !pushed {
		t.Error("a changed record did not push")
	}
	if n := len(r.core.puts); n != 4 {
		t.Errorf("%d pushes, want 4", n)
	}
	// the state survives a restart
	p2 := &Publisher{KV: r.kv, Site: r.pub.Site}
	if p2.Last(ctx).Hash == "" {
		t.Error("push state not persisted")
	}
	// the body: absolute names, no loopback
	for _, z := range r.core.puts[0].Zones {
		for _, rec := range z.Records {
			if !strings.HasSuffix(rec.Name, ".") || strings.HasPrefix(rec.Rdata, "127.") {
				t.Errorf("bad record %+v", rec)
			}
		}
	}
}

func TestPublisherRecordsAForeignZoneError(t *testing.T) {
	r := newRig(t)
	r.core.failPut = 422
	st, _, err := r.pub.Sync(context.Background(), r.client(), "a", nil, false)
	if err == nil || st.ErrorCode != "link.dns_zone_foreign" || st.ErrorAt == nil || st.Stored {
		t.Fatalf("%+v %v", st, err)
	}
	r.core.failPut = 0
	if st, pushed, err := r.pub.Sync(context.Background(), r.client(), "a", nil, false); err != nil || !pushed || st.Error != "" {
		t.Fatalf("no retry after the failure: %+v %v %v", st, pushed, err)
	}
}

func TestPreviewChecks(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	pv, err := r.m.Preview(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if pv.CanApply {
		t.Fatal("applicable before anything was pushed")
	}
	if _, _, err := r.pub.Sync(ctx, r.client(), "a", nil, true); err != nil {
		t.Fatal(err)
	}
	pv, _ = r.m.Preview(ctx)
	if !pv.CanApply || len(pv.Servers) != 2 || len(pv.Changes) != 5 {
		t.Fatalf("%+v", pv)
	}
	var core, direct int
	for _, c := range pv.Checks {
		switch c.ID {
		case CheckCoreLookup:
			core++
		case CheckDirect:
			direct++
		}
	}
	if core != 2 || direct != 2 {
		t.Errorf("lookups per server: core %d direct %d", core, direct)
	}
	r.core.lookupBad = true
	pv, _ = r.m.Preview(ctx)
	if pv.CanApply {
		t.Error("applicable although ns1/ns2 answer other data")
	}
	r.core.lookupBad = false
	r.core.mode = "local"
	pv, _ = r.m.Preview(ctx)
	if pv.CanApply {
		t.Error("applicable while the core's own mode is local")
	}
}

func TestApplySucceedsAndRevertGoesBack(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	if _, err := r.m.Apply(ctx, HandoverActor{Name: "admin"}); err != nil {
		t.Fatal(err)
	}
	r.settle(t)
	rec := r.m.Last(ctx)
	if rec.Phase != PhaseDone || rec.Action != ActionHandover || rec.JobID != 7 {
		t.Fatalf("%+v", rec)
	}
	if ims.DNSMode(r.sites.st.Live()) != "easydns" || len(r.sites.st.Site.DNS.Servers) != 2 {
		t.Fatal("site not switched")
	}
	last := r.core.puts[len(r.core.puts)-1]
	if last.Mode != "easydns" {
		t.Errorf("the core was told %q", last.Mode)
	}
	pv, _ := r.m.Preview(ctx)
	if pv.Mode != "easydns" || !pv.CanRevert || pv.CanApply {
		t.Fatalf("%+v", pv)
	}
	r.dep.done = make(chan struct{})
	if _, err := r.m.Revert(ctx, HandoverActor{}); err != nil {
		t.Fatal(err)
	}
	r.settle(t)
	if rec := r.m.Last(ctx); rec.Phase != PhaseDone || rec.Action != ActionRevert {
		t.Fatalf("%+v", rec)
	}
	if ims.DNSMode(r.sites.st.Live()) != "local" || r.core.puts[len(r.core.puts)-1].Mode != "local" {
		t.Fatal("not back to local")
	}
}

func TestApplyRollsBackWhenNamesDoNotResolve(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	local := 0
	r.m.System = func(context.Context, string, string, string) ([]string, error) { return nil, errors.New("SERVFAIL") }
	r.m.Local = func(_ context.Context, _, name, _ string) ([]string, error) {
		local++
		for _, n := range ims.Names(testSite()) {
			if n.Name == name {
				return []string{n.Address}, nil
			}
		}
		return nil, errors.New("no such host")
	}
	if _, err := r.m.Apply(ctx, HandoverActor{}); err != nil {
		t.Fatal(err)
	}
	r.settle(t)
	rec := r.m.Last(ctx)
	if rec.Phase != PhaseRolledBack || !strings.Contains(rec.Error, "do not resolve") {
		t.Fatalf("%+v", rec)
	}
	if rec.Rollback == nil || !rec.Rollback.OK || local == 0 {
		t.Fatalf("rollback not verified: %+v", rec.Rollback)
	}
	if ims.DNSMode(r.sites.st.Live()) != "local" {
		t.Fatal("site stayed handed over")
	}
	// the core hears that EasyIMS is local again
	if got := r.core.puts[len(r.core.puts)-1].Mode; got != "local" {
		t.Errorf("core told %q after the rollback", got)
	}
}

func TestApplyRefusedWhenAChecksFails(t *testing.T) {
	r := newRig(t)
	r.core.lookupBad = true
	if _, err := r.m.Apply(context.Background(), HandoverActor{}); err != nil {
		t.Fatal(err)
	}
	r.settle(t)
	rec := r.m.Last(context.Background())
	if rec.Phase != PhaseRolledBack || !strings.Contains(rec.Error, "checks do not all hold") {
		t.Fatalf("%+v", rec)
	}
}

func TestBusy(t *testing.T) {
	r := newRig(t)
	if err := r.m.begin(context.Background(), ActionHandover); err != nil {
		t.Fatal(err)
	}
	if _, err := r.m.Apply(context.Background(), HandoverActor{}); !errors.Is(err, ErrBusy) {
		t.Fatalf("%v", err)
	}
}
