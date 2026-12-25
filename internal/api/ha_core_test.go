package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/humatest"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/Easy5GCore/EasyCore-HA/hactl"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/corelink"
	"github.com/paulmataruso/easyims/internal/haendpoint"
	"github.com/paulmataruso/easyims/internal/hafiles"
	"github.com/paulmataruso/easyims/internal/network"
)

var testPairKey = []byte("0123456789abcdef0123456789abcdef")

// coreRig is an IMS node with fake FRR, file sync status and peer.
func coreRig(t *testing.T, paired bool) (*Server, *coreReporter) {
	t.Helper()
	var c hactl.Control
	if paired {
		var calls []string
		c = haFixture(t, ha.RoleActive, &calls)
	} else {
		c = hactl.Control{NodePath: filepath.Join(t.TempDir(), "node.yaml")}
	}
	d := Deps{Log: slog.New(slog.DiscardHandler), HA: c}
	d.Config.HTTP.Listen = "192.0.2.10:8443"
	r := newCoreReporter(d)
	r.key = func(context.Context) ([]byte, error) { return testPairKey, nil }
	r.bgp = func(context.Context) ([]network.BGPNeighbor, error) {
		return []network.BGPNeighbor{
			{Address: "203.0.113.5", RemoteAS: 65010, State: "Established", UpMs: 125_000, Sent: 3, Received: 1},
			{Address: "203.0.113.6", RemoteAS: 65010, State: "Active", LastReset: "Hold timer expired"},
		}, nil
	}
	r.files = func() (hafiles.Status, bool) { return hafiles.Status{}, false }
	return &Server{d: d, haCore: r}, r
}

func TestCoreLocalReport(t *testing.T) {
	_, r := coreRig(t, true)
	rep := r.local(context.Background())
	if rep.Node != "a" || len(rep.Neighbors) != 2 || rep.Error != "" {
		t.Fatalf("report %+v", rep)
	}
	n := rep.Neighbors[0]
	if n.State != "Established" || n.UpSeconds != 125 || n.Sent != 3 || n.Received != 1 || rep.Neighbors[1].ResetCause != "Hold timer expired" {
		t.Errorf("neighbors %+v", rep.Neighbors)
	}
	// FRR unreadable: the report says why, never an empty "all fine".
	r.bgp = func(context.Context) ([]network.BGPNeighbor, error) { return nil, errors.New("bgpd is not running") }
	rep = r.local(context.Background())
	if rep.Error != "bgpd is not running" || len(rep.Neighbors) != 0 {
		t.Errorf("unreadable: %+v", rep)
	}
	if v := coreNodeView("a", true, &rep, nil, nil); v.Reported || len(v.Sessions) != 0 || v.Detail == "" {
		t.Errorf("view of an unreadable node %+v", v)
	}
}

func TestCoreSignedReportRoundTrip(t *testing.T) {
	_, r := coreRig(t, true)
	sg, err := r.signed(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := haendpoint.VerifyReport(testPairKey, sg); err != nil {
		t.Fatal(err)
	}
	if err := haendpoint.VerifyReport([]byte("another key another key another!"), sg); err == nil {
		t.Error("a report verified under another key")
	}
	var got HACoreReport
	if err := json.Unmarshal(sg.Report, &got); err != nil || got.Node != "a" {
		t.Fatalf("%+v %v", got, err)
	}
	// A single node has no signed report.
	_, single := coreRig(t, false)
	if _, err := single.signed(context.Background()); !errors.Is(err, errCoreNotPaired) {
		t.Errorf("single node: %v", err)
	}
}

func TestCorePeerReport(t *testing.T) {
	_, r := coreRig(t, true)
	calls := 0
	reply := HACoreReport{Node: "b", At: time.Now().UTC(), Neighbors: []HACoreNeighbor{{Address: "203.0.113.5", State: "Established", Received: 2}}}
	r.fetch = func(_ context.Context, base string, key []byte, out any) error {
		calls++
		if base != "https://192.0.2.11:8443" || string(key) != string(testPairKey) {
			t.Errorf("fetch %s", base)
		}
		b, _ := json.Marshal(reply)
		return json.Unmarshal(b, out)
	}
	rep, err := r.peerReport(context.Background())
	if err != nil || rep.Node != "b" || len(rep.Neighbors) != 1 {
		t.Fatalf("%+v %v", rep, err)
	}
	// Kept for 5 s.
	if _, err := r.peerReport(context.Background()); err != nil || calls != 1 {
		t.Errorf("not cached: %d %v", calls, err)
	}
	// The wrong node, a stale report and a failed fetch are errors.
	for name, mod := range map[string]func(){
		"wrong node": func() { reply.Node = "a" },
		"stale":      func() { reply.Node = "b"; reply.At = time.Now().Add(-time.Hour) },
	} {
		r.pat = time.Time{}
		mod()
		if _, err := r.peerReport(context.Background()); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	r.pat = time.Time{}
	r.fetch = func(context.Context, string, []byte, any) error { return errors.New("connection refused") }
	if _, err := r.peerReport(context.Background()); err == nil {
		t.Error("a failed fetch is no error")
	}
}

func TestCoreBodyPairedAndSingle(t *testing.T) {
	s, r := coreRig(t, true)
	reply := HACoreReport{Node: "b", At: time.Now().UTC(), Neighbors: []HACoreNeighbor{}, Error: "bgpd is not running"}
	r.fetch = func(_ context.Context, _ string, _ []byte, out any) error {
		b, _ := json.Marshal(reply)
		return json.Unmarshal(b, out)
	}
	b := s.coreBody(context.Background())
	if !b.Paired || b.Linked || len(b.Nodes) != 2 || b.Nodes[0].Node != "a" || !b.Nodes[0].Local || b.Nodes[1].Node != "b" {
		t.Fatalf("%+v", b)
	}
	if len(b.Nodes[0].Sessions) != 2 || !b.Nodes[0].Reported || b.Nodes[1].Reported || b.Nodes[1].Detail != "bgpd is not running" {
		t.Errorf("sessions %+v", b.Nodes)
	}
	// The peer unreachable: node b is listed with the reason.
	r.pat = time.Time{}
	r.fetch = func(context.Context, string, []byte, any) error { return errors.New("connection refused") }
	b = s.coreBody(context.Background())
	if len(b.Nodes) != 2 || b.Nodes[1].Reported || !strings.Contains(b.Nodes[1].Detail, "connection refused") {
		t.Errorf("peer down: %+v", b.Nodes)
	}
	// A single node answers with its own sessions.
	s1, _ := coreRig(t, false)
	b = s1.coreBody(context.Background())
	if b.Paired || len(b.Nodes) != 1 || b.Nodes[0].Node != "local" || len(b.Nodes[0].Sessions) != 2 {
		t.Errorf("single: %+v", b)
	}
}

func TestCorePermissionsAndStandby(t *testing.T) {
	s, _ := coreRig(t, true)
	_, api := humatest.New(t)
	p := &auth.Principal{UserID: 1, Username: "pat", Permissions: map[auth.Permission]bool{}}
	api.UseMiddleware(func(ctx huma.Context, next func(huma.Context)) {
		if ctx.Header("X-Test-Perm") != "" {
			p.Permissions[auth.PermHARead] = true
		}
		next(huma.WithValue(ctx, principalKey, p))
	})
	s.api = api
	s.registerHACore()
	if r := api.Get("/ha/core"); r.Code != http.StatusForbidden {
		t.Errorf("without ha.read: %d", r.Code)
	}
	if r := api.Get("/ha/files"); r.Code != http.StatusForbidden {
		t.Errorf("files without ha.read: %d", r.Code)
	}
	if r := api.Get("/ha/core", "X-Test-Perm: 1"); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"paired":true`) {
		t.Errorf("with ha.read: %d %s", r.Code, r.Body)
	}
	// The signed report needs no sign-in.
	p.Permissions = map[auth.Permission]bool{}
	if r := api.Get("/ha/core-report"); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"mac"`) {
		t.Errorf("report: %d %s", r.Code, r.Body)
	}

	// The standby serves the report and its file sync too, without a sign-in.
	var calls []string
	c := haFixture(t, ha.RoleStandby, &calls)
	s.d.HA = c
	s.haCore.d.HA = c
	h := s.StandbyHandler()
	for _, path := range []string{"/api/v1/ha/core-report", haendpoint.ReportPath} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		var sg haendpoint.Signed
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &sg) != nil || haendpoint.VerifyReport(testPairKey, sg) != nil {
			t.Errorf("standby %s: %d %s", path, w.Code, w.Body)
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/ha/files", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"known":false`) {
		t.Errorf("standby files: %d %s", w.Code, w.Body)
	}
}

func TestFileSyncOf(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	v := fileSyncOf(hafiles.Status{At: at, OK: false, Error: "peer refused", Checked: 9, Written: 2, Refused: []string{"/var/lib/vectorcore-mmsc/store"}, LastOK: at.Add(-time.Hour)}, true)
	if !v.Known || v.OK || v.Error != "peer refused" || v.Checked != 9 || len(v.Refused) != 1 || v.LastOK == nil || !v.At.Equal(at) {
		t.Errorf("%+v", v)
	}
	if v := fileSyncOf(hafiles.Status{}, false); v.Known || v.Refused == nil {
		t.Errorf("unknown: %+v", v)
	}
}

func TestCorePairForTheHeartbeat(t *testing.T) {
	single, _ := coreRig(t, false)
	if p := single.CorePair(context.Background()); p != nil {
		t.Fatalf("a single node reports a pair: %+v", p)
	}
	s, r := coreRig(t, true)
	r.fetch = func(_ context.Context, _ string, _ []byte, out any) error {
		b, _ := json.Marshal(HACoreReport{Node: "b", At: time.Now().UTC(), Version: "9.9.9"})
		return json.Unmarshal(b, out)
	}
	p := s.CorePair(context.Background())
	if p == nil || p.Node != "a" || len(p.Nodes) != 2 {
		t.Fatalf("pair %+v", p)
	}
	a, b := p.Nodes[0], p.Nodes[1]
	if a.ID != "a" || a.Role != "active" || a.Hostname != "core-a" || a.Management != "192.0.2.10" || a.BGPAddress != "198.51.100.110" || a.Version == "" {
		t.Errorf("node a %+v", a)
	}
	// The fixture's status has not heard the peer's role.
	if b.ID != "b" || b.Role != "unknown" || b.Management != "192.0.2.11" || b.BGPAddress != "198.51.100.111" || b.Version != "9.9.9" {
		t.Errorf("node b %+v", b)
	}
	// Each node's transit and pair link (ha0) address, for the core's cluster view.
	if a.Transit != "198.51.100.10" || a.Link != "192.0.2.110" || b.Transit != "198.51.100.11" || b.Link != "192.0.2.111" {
		t.Errorf("transit and ha0 addresses: %+v %+v", a, b)
	}
}

func TestCorePairService(t *testing.T) {
	self := corelink.PairNode{ID: "a"}
	peer := corelink.PairNode{ID: "b"}
	st := ha.Status{Routing: ha.RoutingStatus{Floating: []string{"192.0.2.31", "192.0.2.30", "192.0.2.31", "junk"}, OwnCost: 10, PeerHolds: false}}
	svc := pairService(st, &self, &peer)
	if len(svc) != 2 || svc[0] != "192.0.2.30" || svc[1] != "192.0.2.31" {
		t.Errorf("service %v", svc)
	}
	if self.Holds != nil || peer.Holds != nil {
		t.Error("an unknown routing view leaves holds unset")
	}
	st.Routing.Known = true
	pairService(st, &self, &peer)
	if self.Holds == nil || !*self.Holds || peer.Holds == nil || *peer.Holds {
		t.Errorf("holds self %v peer %v", self.Holds, peer.Holds)
	}
	st.Routing.OwnCost, st.Routing.PeerHolds = 0, true
	pairService(st, &self, &peer)
	if *self.Holds || !*peer.Holds {
		t.Errorf("holds self %v peer %v", *self.Holds, *peer.Holds)
	}
	many := make([]string, 0, 80)
	for i := 0; i < 80; i++ {
		many = append(many, netip.AddrFrom4([4]byte{198, 51, 100, byte(i)}).String())
	}
	st.Routing.Floating = many
	if got := pairService(st, &self, &peer); len(got) != 64 {
		t.Errorf("service capped at 64, got %d", len(got))
	}
}

func TestCoreBodyCorePairReportJSON(t *testing.T) {
	b, _ := json.Marshal(HACoreBody{})
	if strings.Contains(string(b), "core_pair_report") {
		t.Errorf("an absent report is left out: %s", b)
	}
	at := time.Now()
	b, _ = json.Marshal(HACoreBody{CorePairReport: &corelink.Pair{Node: "a", Service: []string{"192.0.2.30"}}, CorePairReportAt: &at})
	if !strings.Contains(string(b), `"core_pair_report":{"node":"a"`) || !strings.Contains(string(b), `"core_pair_report_at"`) {
		t.Errorf("body %s", b)
	}
}

func TestCorePairHealth(t *testing.T) {
	now := time.Now()
	st := ha.Status{Node: "a", Role: ha.RoleActive, Position: ha.Position{MariaDB: "0-1-42"},
		Peer: ha.PeerView{Node: "b", Role: ha.RoleStandby, SeenLink: now.Add(-time.Second), SeenMgmt: now.Add(-time.Minute), Position: ha.Position{MariaDB: "0-1-42"}}}
	h := pairHealth(st, now)
	if !*h.LinkUp || *h.HeartbeatUp || h.ReplicationFrom != "a" || h.ReplicationOK == nil || !*h.ReplicationOK || h.ReplicationLag != nil {
		t.Fatalf("health %+v", h)
	}
	st.Peer.Position.MariaDB = "0-1-40"
	if h := pairHealth(st, now); *h.ReplicationOK {
		t.Error("positions apart and not caught up: not ok")
	}
	st.Peer.CaughtUp = true
	st.Peer.NeedReseed = 3
	if h := pairHealth(st, now); *h.ReplicationOK {
		t.Error("a re-seed pending: not ok")
	}
	// Seen from the standby: the data flows from b, the active.
	st = ha.Status{Node: "a", Role: ha.RoleStandby, Peer: ha.PeerView{Node: "b", Role: ha.RoleActive, SeenLink: now}}
	if h := pairHealth(st, now); h.ReplicationFrom != "b" || !*h.ReplicationOK {
		t.Errorf("standby view %+v", h)
	}
	// The peer lost: replication unknown (left out).
	st.Peer.Lost = true
	if h := pairHealth(st, now); h.ReplicationOK != nil {
		t.Error("a lost peer's replication is unknown")
	}
}
