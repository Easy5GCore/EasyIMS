package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/humatest"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/Easy5GCore/EasyCore-HA/hactl"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/cluster"
	"github.com/paulmataruso/easyims/internal/corelink"
)

// readyStatus is node a, active, with a peer b that can take over.
func readyStatus() ha.Status {
	return ha.Status{Node: "a", Role: ha.RoleActive, Term: 4, Updated: time.Now(),
		Peer: ha.PeerView{Node: "b", Role: ha.RoleStandby, Eligible: true, CaughtUp: true, Management: "192.0.2.11"}}
}

// swControl is node a of a pair with a fake controller: st is its status,
// reply the controller's answer to POST /switchover.
func swControl(t *testing.T, st ha.Status, reply string, calls *[]string) hactl.Control {
	t.Helper()
	dir, err := os.MkdirTemp("", "hasw")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	c := hactl.Control{NodePath: filepath.Join(dir, "node.yaml"), StatusPath: filepath.Join(dir, "status.json"), Socket: filepath.Join(dir, "c.sock")}
	if err := os.WriteFile(c.NodePath, []byte(haNodeYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(st)
	if err := os.WriteFile(c.StatusPath, b, 0o644); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", c.Socket)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		*calls = append(*calls, r.Method+" "+r.URL.Path)
		switch r.URL.Path {
		case "/status":
			_ = json.NewEncoder(w).Encode(st)
		case "/switchover":
			_, _ = w.Write([]byte(reply))
		}
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return c
}

type swRig struct {
	api    humatest.TestAPI
	s      *Server
	audits []audit.Entry
	calls  []string
}

func newSwRig(t *testing.T, st ha.Status, reply string, perms ...auth.Permission) *swRig {
	t.Helper()
	r := &swRig{}
	ctl := swControl(t, st, reply, &r.calls)
	_, api := humatest.New(t)
	p := &auth.Principal{UserID: 1, Username: "pat", Permissions: map[auth.Permission]bool{}}
	for _, x := range perms {
		p.Permissions[x] = true
	}
	api.UseMiddleware(func(ctx huma.Context, next func(huma.Context)) { next(huma.WithValue(ctx, principalKey, p)) })
	r.api = api
	r.s = &Server{api: api, d: Deps{Log: slog.New(slog.DiscardHandler), HA: ctl}, onAudit: func(e audit.Entry) { r.audits = append(r.audits, e) }}
	r.s.registerClusterSwitchover()
	return r
}

func (r *swRig) post(t *testing.T, pair, node string) (int, HASwitchoverResult, map[string]any) {
	t.Helper()
	resp := r.api.Post("/ha/cluster/switchover", map[string]any{"pair": pair, "node": node})
	var res HASwitchoverResult
	var prob map[string]any
	if resp.Code == http.StatusOK {
		_ = json.Unmarshal(resp.Body.Bytes(), &res)
	} else {
		_ = json.Unmarshal(resp.Body.Bytes(), &prob)
	}
	return resp.Code, res, prob
}

func (r *swRig) switched() bool {
	for _, c := range r.calls {
		if c == "POST /switchover" {
			return true
		}
	}
	return false
}

const started = `{"accepted":true,"reason":"releasing; the peer promotes when it sees the release"}`

func TestClusterSwitchoverNeedsHAWrite(t *testing.T) {
	r := newSwRig(t, readyStatus(), started, auth.PermHARead)
	code, _, _ := r.post(t, "ims", "b")
	if code != http.StatusForbidden || r.switched() || len(r.audits) != 0 {
		t.Fatalf("ha.read only: %d, switched %t, audits %d", code, r.switched(), len(r.audits))
	}
	called := false
	r.s.coreSwitch = func(context.Context, corelink.ClusterSwitchRequest) (*corelink.ClusterSwitchResult, error) {
		called = true
		return &corelink.ClusterSwitchResult{}, nil
	}
	if code, _, _ := r.post(t, "core", "b"); code != http.StatusForbidden || called {
		t.Fatalf("forward without ha.write: %d, sent %t", code, called)
	}
}

func TestClusterSwitchoverLocalPair(t *testing.T) {
	r := newSwRig(t, readyStatus(), started, auth.PermHAWrite)
	code, res, prob := r.post(t, "ims", "b")
	if code != http.StatusOK || !res.Accepted || !r.switched() {
		t.Fatalf("%d %+v %v calls %v", code, res, prob, r.calls)
	}
	if len(r.audits) != 1 {
		t.Fatalf("audits %+v", r.audits)
	}
	a := r.audits[0]
	if a.Action != "ha.cluster_switchover" || a.TargetID != "ims/b" || a.Result != audit.ResultSuccess || a.Details["hop"] != "local" ||
		a.Details["user"] != "pat" || !strings.HasPrefix(a.Details["origin"].(string), "EasyIMS ") || a.Details["accepted"] != true {
		t.Fatalf("audit %+v", a)
	}
}

func TestClusterSwitchoverTargetChecks(t *testing.T) {
	for _, c := range []struct {
		name   string
		mod    func(st *ha.Status)
		reply  string
		node   string
		code   int
		reason string
		sw     bool
	}{
		{name: "already active", node: "a", code: 200, reason: "already active"},
		{name: "this node standby", mod: func(st *ha.Status) { st.Role = ha.RoleStandby }, node: "b", code: 503, reason: "not active"},
		{name: "peer lost", mod: func(st *ha.Status) { st.Peer.Lost = true }, node: "b", code: 409, reason: "Node B is not heard"},
		{name: "peer not standby", mod: func(st *ha.Status) { st.Peer.Role = ha.RoleFault }, node: "b", code: 409, reason: "not standby"},
		{name: "peer not eligible", mod: func(st *ha.Status) { st.Peer.Eligible = false }, node: "b", code: 409, reason: "not eligible"},
		{name: "peer behind", mod: func(st *ha.Status) { st.Peer.CaughtUp = false }, node: "b", code: 409, reason: "not caught up"},
		{name: "action", mod: func(st *ha.Status) { st.Action = &ha.ActionStatus{Kind: "release"} }, node: "b", code: 409, reason: "in progress"},
		{name: "controller refuses", reply: `{"accepted":false,"reason":"the peer is not heard"}`, node: "b", code: 409, reason: "the HA controller refused", sw: true},
		{name: "stale status", mod: func(st *ha.Status) { st.Updated = time.Now().Add(-time.Hour) }, node: "b", code: 503, reason: "not publishing"},
	} {
		st := readyStatus()
		if c.mod != nil {
			c.mod(&st)
		}
		reply := started
		if c.reply != "" {
			reply = c.reply
		}
		r := newSwRig(t, st, reply, auth.PermHAWrite)
		code, res, prob := r.post(t, "ims", c.node)
		got := res.Reason
		if code != http.StatusOK {
			got, _ = prob["detail"].(string)
			if prob["code"] != "ha.cluster_switchover" {
				t.Errorf("%s: code %v", c.name, prob["code"])
			}
		}
		if code != c.code || !strings.Contains(got, c.reason) {
			t.Errorf("%s: %d %q", c.name, code, got)
		}
		if r.switched() != c.sw {
			t.Errorf("%s: switched %t", c.name, r.switched())
		}
		if len(r.audits) != 1 || r.audits[0].Action != "ha.cluster_switchover" {
			t.Errorf("%s: audits %+v", c.name, r.audits)
		}
	}
}

func TestClusterSwitchoverSingleNode(t *testing.T) {
	r := newSwRig(t, readyStatus(), started, auth.PermHAWrite)
	r.s.d.HA = hactl.Control{NodePath: filepath.Join(t.TempDir(), "none.yaml"), StatusPath: filepath.Join(t.TempDir(), "none.json")}
	code, _, prob := r.post(t, "ims", "b")
	if code != http.StatusConflict || !strings.Contains(prob["detail"].(string), "single node") {
		t.Fatalf("%d %v", code, prob)
	}
}

var hex32 = regexp.MustCompile(`^[0-9a-f]{32}$`)

func TestClusterSwitchoverForwardsToTheCore(t *testing.T) {
	r := newSwRig(t, readyStatus(), started, auth.PermHAWrite)
	var sent []corelink.ClusterSwitchRequest
	answer := func(res *corelink.ClusterSwitchResult, err error) {
		r.s.coreSwitch = func(_ context.Context, in corelink.ClusterSwitchRequest) (*corelink.ClusterSwitchResult, error) {
			sent = append(sent, in)
			return res, err
		}
	}
	answer(&corelink.ClusterSwitchResult{Accepted: true, Reason: "releasing"}, nil)
	code, res, _ := r.post(t, "epdg", "b")
	if code != http.StatusOK || !res.Accepted || res.Reason != "releasing" || r.switched() {
		t.Fatalf("%d %+v switched %t", code, res, r.switched())
	}
	in := sent[0]
	if in.Pair != "epdg" || in.Node != "b" || in.User != "pat" || in.Host == "" || !hex32.MatchString(in.Nonce) || time.Since(in.IssuedAt) > time.Minute {
		t.Fatalf("sent %+v", in)
	}
	if a := r.audits[0]; a.TargetID != "epdg/b" || a.Details["hop"] != "core link" || a.Result != audit.ResultSuccess {
		t.Fatalf("audit %+v", a)
	}
	// Each request has a nonce of its own.
	r.post(t, "core", "a")
	if sent[1].Nonce == sent[0].Nonce {
		t.Fatal("a nonce was reused")
	}
	for _, c := range []struct {
		name   string
		err    error
		code   int
		reason string
	}{
		{"refused", &corelink.Error{Status: 409, Code: "ha.cluster_switchover", Detail: "Node B is not eligible to take over"}, 409, "packet core: Node B is not eligible"},
		{"absent", &corelink.Error{Status: 404, Code: "ha.cluster_switchover", Detail: "the EasyCore-ePDG pair is not part of this stack"}, 404, "not part of this stack"},
		{"older core", &corelink.Error{Status: 404, Code: "not_found", Detail: "no such operation"}, 409, "older version"},
		{"link refused", &corelink.Error{Status: 401, Code: "link.token_revoked", Detail: "unlinked"}, 502, "refused the link"},
		{"core failed", &corelink.Error{Status: 503, Code: "ha.cluster_switchover", Detail: "controller busy"}, 502, "controller busy"},
		{"no answer", errors.New("dial tcp: connection refused"), 502, "did not answer"},
		{"not linked", errNotLinked, 409, "not linked"},
	} {
		answer(nil, c.err)
		code, _, prob := r.post(t, "dns", "a")
		if code != c.code || prob["code"] != "ha.cluster_switchover" || !strings.Contains(prob["detail"].(string), c.reason) {
			t.Errorf("%s: %d %v", c.name, code, prob)
		}
	}
}

func TestRunCoreSwitchAuditsTheCoresRequest(t *testing.T) {
	r := newSwRig(t, readyStatus(), started, auth.PermHAWrite)
	cmd := corelink.SwitchCommand{ID: strings.Repeat("ab", 16), Pair: "ims", Node: "b", User: "pat", Origin: "EasyDNS dns-a", ExpiresIn: 9}
	out := r.s.RunCoreSwitch(context.Background(), cmd)
	if !out.Accepted || out.Code != "started" || !r.switched() {
		t.Fatalf("%+v", out)
	}
	a := r.audits[0]
	if a.Actor.Type != "system" || a.Actor.Name != "packet core link" || a.Details["user"] != "pat" || a.Details["origin"] != "EasyDNS dns-a" ||
		a.Details["hop"] != "core link" || a.TargetID != "ims/b" || a.Result != audit.ResultSuccess {
		t.Fatalf("audit %+v", a)
	}
	cmd.Node = "a"
	if out := r.s.RunCoreSwitch(context.Background(), cmd); out.Code != "already_active" || out.Accepted {
		t.Fatalf("already active: %+v", out)
	}
	st := readyStatus()
	st.Peer.CaughtUp = false
	r2 := newSwRig(t, st, started, auth.PermHAWrite)
	cmd.Node = "b"
	if out := r2.s.RunCoreSwitch(context.Background(), cmd); out.Code != "refused" || r2.switched() || r2.audits[0].Result != audit.ResultFailure {
		t.Fatalf("refused: %+v", out)
	}
	st.Role = ha.RoleStandby
	r3 := newSwRig(t, st, started, auth.PermHAWrite)
	if out := r3.s.RunCoreSwitch(context.Background(), cmd); out.Code != "not_active" {
		t.Fatalf("not active: %+v", out)
	}
}

func TestSwitchAvailability(t *testing.T) {
	model := func() cluster.Model {
		m := cluster.Model{Pairs: []cluster.Pair{
			{Kind: "core", State: "ok", Switch: cluster.CanSwitch()},
			{Kind: "ims", State: "ok"},
			{Kind: "epdg", State: "ok", Switch: cluster.NoSwitch("ePDG Switchover Key Not Set")},
			{Kind: "dns", State: "absent", Switch: cluster.NoSwitch(cluster.SwitchAbsent)},
		}}
		return m
	}
	reasons := func(m cluster.Model) []string {
		var out []string
		for _, p := range m.Pairs {
			if p.Switch.Available {
				out = append(out, "yes")
			} else {
				out = append(out, p.Switch.Reason)
			}
		}
		return out
	}
	eq := func(name string, got, want []string) {
		t.Helper()
		if strings.Join(got, "|") != strings.Join(want, "|") {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
	m := model()
	annotateSwitch(&m, coreLive, cluster.CanSwitch())
	eq("live", reasons(m), []string{"yes", "yes", "ePDG Switchover Key Not Set", cluster.SwitchAbsent})
	m = model()
	annotateSwitch(&m, coreKept, cluster.NoSwitch(cluster.SwitchSingle))
	eq("kept", reasons(m), []string{"Packet Core Not Answering", cluster.SwitchSingle, "Packet Core Not Answering", cluster.SwitchAbsent})
	m = model()
	annotateSwitch(&m, coreNotLinked, cluster.CanSwitch())
	eq("not linked", reasons(m), []string{"Packet Core Not Linked", "yes", "Packet Core Not Linked", cluster.SwitchAbsent})
	m = model()
	annotateSwitch(&m, coreOld, cluster.CanSwitch())
	eq("no cluster view", reasons(m), []string{"Packet Core Too Old To Switch", "yes", "Packet Core Too Old To Switch", cluster.SwitchAbsent})
	// A core that sends a model without switch (older): its zero verdict.
	m = model()
	m.Pairs[0].Switch = cluster.Switch{}
	annotateSwitch(&m, coreLive, cluster.CanSwitch())
	eq("older core", reasons(m), []string{"Packet Core Too Old To Switch", "yes", "ePDG Switchover Key Not Set", cluster.SwitchAbsent})
	noSwitchHere(&m, cluster.SwitchStandby)
	eq("standby", reasons(m), []string{cluster.SwitchStandby, cluster.SwitchStandby, cluster.SwitchStandby, cluster.SwitchStandby})

	// This node's own pair.
	var calls []string
	s := &Server{d: Deps{HA: swControl(t, readyStatus(), started, &calls)}}
	if sw := s.localSwitch(); !sw.Available || sw.Reason != "" {
		t.Errorf("active: %+v", sw)
	}
	st := readyStatus()
	st.Updated = time.Now().Add(-time.Hour)
	s.d.HA = swControl(t, st, started, &calls)
	if sw := s.localSwitch(); sw.Available || sw.Reason != "HA Controller Not Answering" {
		t.Errorf("stale: %+v", sw)
	}
	st = readyStatus()
	st.Role = ha.RoleStandby
	s.d.HA = swControl(t, st, started, &calls)
	if sw := s.localSwitch(); sw.Available || sw.Reason != cluster.SwitchStandby {
		t.Errorf("standby: %+v", sw)
	}
	s.d.HA = hactl.Control{NodePath: filepath.Join(t.TempDir(), "none.yaml"), StatusPath: filepath.Join(t.TempDir(), "none.json")}
	if sw := s.localSwitch(); sw.Available || sw.Reason != cluster.SwitchSingle {
		t.Errorf("single: %+v", sw)
	}
}

func TestStandbyRefusesClusterSwitchover(t *testing.T) {
	var calls []string
	st := readyStatus()
	st.Role = ha.RoleStandby
	s := &Server{d: Deps{Log: slog.New(slog.DiscardHandler), HA: swControl(t, st, started, &calls)}}
	h := s.StandbyHandler()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/ha/cluster/switchover", strings.NewReader(`{"pair":"ims","node":"a"}`)))
	var prob map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &prob)
	if rec.Code != http.StatusServiceUnavailable || prob["code"] != "ha.cluster_switchover" || !strings.Contains(prob["detail"].(string), "active node") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	for _, c := range calls {
		if c == "POST /switchover" {
			t.Fatal("the standby switched")
		}
	}
	// Its cluster view offers no switch at all.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/ha/cluster", nil))
	var m cluster.Model
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil || len(m.Pairs) != 4 {
		t.Fatalf("%v %s", err, rec.Body)
	}
	for _, p := range m.Pairs {
		if p.Switch.Available || p.Switch.Reason != cluster.SwitchStandby {
			t.Errorf("%s: %+v", p.Kind, p.Switch)
		}
	}
}
