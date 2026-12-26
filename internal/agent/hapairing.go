package agent

// The web UI's pairing and HA operations (the High availability page). The
// agent runs them as root through internal/hapair, exactly the steps of
// `easyims-agent ha adopt|join|replace|dissolve|...`, and keeps their
// state under haPairDir (root only), so a pairing survives the restarts of
// the API that adopt and join cause and can be resumed after a failure.
//
// Joining side (node b, a fresh install): an offer (internal/hajoin) with a
// one-time code; node a's hello and sealed bundle arrive through this
// node's API (public, code-authenticated endpoints), the bundle is opened
// here, written 0600 and `ha join` runs on it.
//
// Making side (node a, or the active node replacing a failed peer): a
// session greets the joining node over HTTPS pinned to its confirmed
// fingerprint, runs the pre-checks and the dry run, and on the operator's
// confirmation runs adopt (or replace), makes the bundle in memory, sends it
// sealed with the code's key and follows the join on the other node.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/hactl"
	"github.com/Easy5GCore/EasyCore-HA/hanode"
	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/appconfig"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/hajoin"
	"github.com/paulmataruso/easyims/internal/hapair"
	"github.com/paulmataruso/easyims/internal/version"
)

// HAProduct names the product in the pairing protocol.
const HAProduct = "easyims"

// haPairDir keeps the pairing state: offer.json (holds the join code),
// bundle.yaml (the opened bundle until the join is done), join.json,
// session.json (holds the code until the session ends) and operation.json.
const haPairDir = "/var/lib/easyims/ha/pairing"

// HAPairEnv makes the pairing commands' environment (set by
// easyims-agent with the host's database and key-encryption key).
var HAPairEnv func(out io.Writer, dryRun bool) *hapair.Env

// The steps the agent runs, replaced in tests.
var (
	haKeygen  = func(ctx context.Context, e *hapair.Env) (string, error) { return e.Keygen(ctx) }
	haAdopt   = func(ctx context.Context, e *hapair.Env, in hapair.AdoptInput) error { return e.Adopt(ctx, in) }
	haReplace = func(ctx context.Context, e *hapair.Env, in hapair.ReplaceInput) error { return e.ReplacePeer(ctx, in) }
	haBundle  = func(ctx context.Context, e *hapair.Env, out string) error { return e.MakeBundle(ctx, out) }
	haJoin    = func(ctx context.Context, e *hapair.Env, b hapair.Bundle) error {
		return e.Join(ctx, hapair.JoinInput{Bundle: b})
	}
	haDissolve = func(ctx context.Context, e *hapair.Env) error { return e.Dissolve(ctx) }
	haLeave    = func(ctx context.Context, e *hapair.Env, in hapair.LeaveInput) error { return e.Leave(ctx, in) }
	haRekey    = func(ctx context.Context, e *hapair.Env, in hapair.RekeyInput) error { return e.Rekey(ctx, in) }
	haUpstream = func(ctx context.Context, e *hapair.Env, rid netip.Addr) error { return e.SetUpstream(ctx, rid) }
	haBFD      = func(ctx context.Context, e *hapair.Env, on bool) error { return e.SetTransitBFD(ctx, on) }
	haForce    = func(ctx context.Context, kind string, override bool, confirm string) (hactl.SwitchoverResult, error) {
		return hactl.Control{}.Force(ctx, kind, override, confirm)
	}
	haPeerClient = func(base, fingerprint, code string) (*hajoin.Client, error) {
		hc, err := hajoin.PinnedClient(fingerprint, 20*time.Second)
		if err != nil {
			return nil, err
		}
		s, err := hajoin.NewSender(HAProduct, code, fingerprint)
		if err != nil {
			return nil, err
		}
		return &hajoin.Client{Base: base, HTTP: hc, Sender: s}, nil
	}
	haLinks = hostLinks
	// The certificate probe and the target check (tests reach a local
	// server, which the real check refuses).
	haProbe         = hajoin.ProbeCertificate
	haCheckTarget   = checkTarget
	haLocalPrefixes = localPrefixes
	haFloating      = floatingAddrs
	// haJoinPoll is how often node a reads the joining node's progress;
	// haJoinWait how long it follows the join at most.
	haJoinPoll = 2 * time.Second
	haJoinWait = time.Hour
)

// haPairing is the agent's pairing state in memory: which jobs run.
type haPairing struct {
	mu      sync.Mutex
	root    string // prefixes haPairDir and the archives (tests)
	session bool   // a session goroutine runs
	join    bool   // a join runs
	op      bool   // an operation runs (dissolve)
	now     func() time.Time
	// spool is the audit spool a background operation's outcome goes to
	// (the API imports it); "" is the installed default.
	spool string
}

// spoolPath is the audit spool under the state directory.
func (p *haPairing) spoolPath() string {
	if p.spool != "" {
		return p.spool
	}
	return audit.SpoolPath(appconfig.Defaults().StateDir)
}

var hap = &haPairing{now: time.Now}

func (p *haPairing) path(name string) string { return filepath.Join(p.root, haPairDir, name) }

func (p *haPairing) load(name string, v any) (bool, error) {
	b, err := os.ReadFile(p.path(name))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal(b, v)
}

func (p *haPairing) save(name string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p.path(name)), 0o700); err != nil {
		return err
	}
	return atomicWrite(p.path(name), append(b, '\n'), 0o600)
}

func (p *haPairing) remove(name string) {
	if err := os.Remove(p.path(name)); err != nil && !errors.Is(err, os.ErrNotExist) {
		hapLog("removing "+name, err)
	}
}

// hapLog logs through the package's default logger (set by the server).
var hapLogger func(msg string, kv ...any)

func hapLog(msg string, err error) {
	if hapLogger != nil {
		hapLogger("ha pairing: "+msg, "err", err)
	}
}

func (s *Server) haPairRoutes(mux *http.ServeMux) {
	hapLogger = func(msg string, kv ...any) { s.log.Warn(msg, kv...) }
	mux.HandleFunc("GET /v1/ha/node", s.handleHANode)
	mux.HandleFunc("GET /v1/ha/endpoint-key", s.handleHAEndpointKey)
	mux.HandleFunc("GET /v1/ha/pair", s.handleHAPairing)
	mux.HandleFunc("DELETE /v1/ha/maintenance/marker", s.handleHAMaintenanceMarkerClear)
	mux.HandleFunc("POST /v1/ha/pair/offer", s.handleHAOfferCreate)
	mux.HandleFunc("DELETE /v1/ha/pair/offer", s.handleHAOfferCancel)
	mux.HandleFunc("POST /v1/ha/pair/peer/hello", s.handleHAPeerHello)
	mux.HandleFunc("POST /v1/ha/pair/peer/bundle", s.handleHAPeerBundle)
	mux.HandleFunc("POST /v1/ha/pair/peer/retry", s.handleHAPeerRetry)
	mux.HandleFunc("GET /v1/ha/pair/progress", s.handleHAJoinProgress)
	mux.HandleFunc("GET /v1/ha/pair/peer-certificate", s.handleHAPeerCert)
	mux.HandleFunc("POST /v1/ha/pair/session", s.handleHASessionStart)
	mux.HandleFunc("POST /v1/ha/pair/session/confirm", s.handleHASessionConfirm)
	mux.HandleFunc("POST /v1/ha/pair/session/retry", s.handleHASessionRetry)
	mux.HandleFunc("DELETE /v1/ha/pair/session", s.handleHASessionCancel)
	mux.HandleFunc("POST /v1/ha/upstream", s.handleHAUpstream)
	mux.HandleFunc("POST /v1/ha/transit-bfd", s.handleHATransitBFD)
	mux.HandleFunc("POST /v1/ha/force", s.handleHAForce)
	mux.HandleFunc("GET /v1/ha/archives", s.handleHAArchives)
	mux.HandleFunc("POST /v1/ha/dissolve", s.handleHADissolve)
	mux.HandleFunc("POST /v1/ha/leave", s.handleHALeave)
	mux.HandleFunc("POST /v1/ha/rekey", s.handleHARekey)
	mux.HandleFunc("POST /v1/ha/pair/peer/rekey", s.handleHAPeerRekey)
	mux.HandleFunc("GET /v1/ha/operation", s.handleHAOperation)
}

func haEnv(out io.Writer, dry bool) (*hapair.Env, error) {
	if HAPairEnv == nil {
		return nil, errors.New("the pairing commands are not available in this agent")
	}
	return HAPairEnv(out, dry), nil
}

// ------------------------------------------------------------------ host

// hostLinks lists the host's interfaces with their IPv4 addresses (lo out).
func hostLinks() []agentapi.HAHostLink {
	ifs, err := net.Interfaces()
	if err != nil {
		return nil
	}
	out := []agentapi.HAHostLink{}
	for _, i := range ifs {
		if i.Flags&net.FlagLoopback != 0 {
			continue
		}
		l := agentapi.HAHostLink{Name: i.Name, Addresses: []string{}}
		as, _ := i.Addrs()
		for _, a := range as {
			if p, err := netip.ParsePrefix(a.String()); err == nil && p.Addr().Is4() {
				l.Addresses = append(l.Addresses, p.Addr().String())
			}
		}
		out = append(out, l)
	}
	return out
}

func linkNames(ls []agentapi.HAHostLink) []string {
	out := make([]string, 0, len(ls))
	for _, l := range ls {
		out = append(out, l.Name)
	}
	return out
}

// linkOf is the interface that carries a ("" none).
func linkOf(ls []agentapi.HAHostLink, a string) string {
	for _, l := range ls {
		if slices.Contains(l.Addresses, a) {
			return l.Name
		}
	}
	return ""
}

func ownWireGuardPublic() string {
	b, err := os.ReadFile(hanode.WireGuardKeyFile)
	if err != nil {
		return ""
	}
	pub, err := hapair.WireGuardPublic(string(b))
	if err != nil {
		return ""
	}
	return pub
}

func identityOf(id hanode.ID, host string, m, t, l, k netip.Addr, key string) agentapi.HAIdentity {
	s := func(a netip.Addr) string {
		if a.IsValid() {
			return a.String()
		}
		return ""
	}
	return agentapi.HAIdentity{ID: string(id), Hostname: host, Management: s(m), Transit: s(t), Loopback: s(l), Link: s(k), WireGuardKey: key}
}

func (s *Server) handleHANode(w http.ResponseWriter, r *http.Request) {
	links := haLinks()
	host, _ := os.Hostname()
	out := agentapi.HANode{Hostname: host, Interfaces: links, WireGuardKey: ownWireGuardPublic()}
	n, err := haNode()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed", err)
		return
	}
	if n != nil {
		out.Paired = true
		out.Self = identityOf(n.ID, n.Hostname, n.Management, n.Transit, n.Loopback, n.Link, out.WireGuardKey)
		p := n.Peer
		out.Peer = identityOf(p.ID, p.Hostname, p.Management, p.Transit, p.Loopback, p.Link, p.WireGuardKey)
		if n.UpstreamRID.IsValid() {
			out.UpstreamRID = n.UpstreamRID.String()
		}
		out.TransitBFD = n.TransitBFD
		out.TransitInterface = linkOf(links, n.Transit.String())
	}
	writeJSON(w, out)
}

// ------------------------------------------------------------------ offer (joining side)

// offerFile is the offer as kept on disk (0600: it holds the code).
type offerFile struct {
	hajoin.Offer
	Management   string `json:"management"`
	WireGuardKey string `json:"wireguard_public_key"`
	Hostname     string `json:"hostname"`
}

func (o *offerFile) view(now time.Time, withCode bool) *agentapi.HAOffer {
	v := &agentapi.HAOffer{ID: o.ID, State: o.State(now), Fingerprint: o.Fingerprint, WireGuardKey: o.WireGuardKey, Hostname: o.Hostname,
		Management: o.Management, Created: o.Created, Expires: o.Expires, Failures: o.Failures}
	if withCode {
		v.Code = o.Code
	}
	if !o.HelloAt.IsZero() {
		h, at := o.HelloFrom, o.HelloAt
		v.HelloFrom, v.HelloAt = &h, &at
	}
	if !o.Accepted.IsZero() {
		a := o.Accepted
		v.Accepted = &a
	}
	return v
}

func (p *haPairing) offer() (*offerFile, error) {
	var o offerFile
	ok, err := p.load("offer.json", &o)
	if err != nil || !ok {
		return nil, err
	}
	return &o, nil
}

// joinProgress is the join's progress; a "running" join that no goroutine
// runs was interrupted (the agent restarted).
func (p *haPairing) joinProgress() *hajoin.Progress {
	var jp hajoin.Progress
	if ok, err := p.load("join.json", &jp); err != nil || !ok {
		return nil
	}
	if jp.State == hajoin.StateRunning && !p.join {
		jp.State, jp.Error = hajoin.StateFailed, "interrupted: the agent restarted while the join ran; retry it from node a"
	}
	return &jp
}

func (s *Server) handleHAPairing(w http.ResponseWriter, r *http.Request) {
	hap.mu.Lock()
	defer hap.mu.Unlock()
	out := agentapi.HAPairing{Join: hap.joinProgress()}
	if o, err := hap.offer(); err == nil && o != nil {
		out.Offer = o.view(hap.now(), false)
	}
	if sess, err := hap.sessionFile(); err == nil && sess != nil {
		if v := sess.view(hap.session); !hap.endedSince(v) {
			out.Session = &v
		}
	}
	writeJSON(w, out)
}

// endedSince: a finished session whose pair a dissolve or a leave on this
// node has ended since. It no longer shows, and the page offers a new
// pairing. On the lab pair, after a dissolve, the replace's finished
// session ("The pair is made: node b is the standby") hid "Make a pair" on
// what was now a single node. The file stays; the next pairing replaces it.
func (p *haPairing) endedSince(v agentapi.HAPairSession) bool {
	if v.Phase != "done" {
		return false
	}
	as, err := hapair.ListArchives(p.root)
	if err != nil {
		return false
	}
	for _, a := range as {
		if (a.Kind == "dissolve" || a.Kind == "leave") && a.At.After(v.Updated) {
			return true
		}
	}
	return false
}

func (s *Server) handleHAOfferCreate(w http.ResponseWriter, r *http.Request) {
	var req agentapi.HAOfferRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid", err)
		return
	}
	hap.mu.Lock()
	defer hap.mu.Unlock()
	if n, err := haNode(); err != nil || n != nil {
		writeErr(w, http.StatusConflict, "conflict", errors.New("this node is already part of a pair: it cannot join another"))
		return
	}
	if hap.join {
		writeErr(w, http.StatusConflict, "conflict", errors.New("a join is running on this node"))
		return
	}
	env, err := haEnv(io.Discard, false)
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "failed", err)
		return
	}
	pub, err := haKeygen(r.Context(), env)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed", fmt.Errorf("this node's WireGuard key: %w", err))
		return
	}
	o, err := hajoin.NewOffer(HAProduct, req.Fingerprint, hap.now())
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid", err)
		return
	}
	host, _ := os.Hostname()
	f := &offerFile{Offer: *o, Management: strings.TrimSpace(req.Management), WireGuardKey: pub, Hostname: host}
	if err := hap.save("offer.json", f); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed", err)
		return
	}
	hap.remove("join.json")
	hap.remove("bundle.yaml")
	s.log.Info("ha pairing: join code made", "offer", f.ID, "expires", f.Expires)
	writeJSON(w, f.view(hap.now(), true))
}

// handleHAMaintenanceMarkerClear removes the installer's maintenance marker
// (POST /ha/maintenance with force): a stuck upgrade left it, and the next
// install would otherwise lift the maintenance mode only at its end.
func (s *Server) handleHAMaintenanceMarkerClear(w http.ResponseWriter, _ *http.Request) {
	err := os.Remove(haMaintenanceMarker)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		writeErr(w, http.StatusInternalServerError, "failed", err)
		return
	}
	removed := err == nil
	if removed {
		s.log.Info("ha maintenance: the installer's marker was cleared")
	}
	writeJSON(w, map[string]bool{"removed": removed})
}

// haMaintenanceMarker is the installer's marker (tests point it elsewhere).
var haMaintenanceMarker = agentapi.HAMaintenanceMarker

func (s *Server) handleHAOfferCancel(w http.ResponseWriter, r *http.Request) {
	hap.mu.Lock()
	defer hap.mu.Unlock()
	if hap.join {
		writeErr(w, http.StatusConflict, "conflict", errors.New("the join is running: it cannot be cancelled here"))
		return
	}
	hap.remove("offer.json")
	hap.remove("bundle.yaml")
	s.log.Info("ha pairing: join code cancelled")
	w.WriteHeader(http.StatusNoContent)
}

// peerErr answers a peer message's error with the protocol's status.
func peerErr(w http.ResponseWriter, err error) {
	code := "invalid"
	switch hajoin.Status(err) {
	case http.StatusForbidden:
		code = "forbidden"
	case http.StatusNotFound:
		code = "not_found"
	case http.StatusConflict:
		code = "conflict"
	case http.StatusGone:
		code = "gone"
	case http.StatusInternalServerError:
		code = "failed"
	}
	writeErr(w, hajoin.Status(err), code, err)
}

func (s *Server) handleHAPeerHello(w http.ResponseWriter, r *http.Request) {
	var h hajoin.Hello
	if err := decode(r, &h); err != nil {
		peerErr(w, hajoin.ErrMalformed)
		return
	}
	hap.mu.Lock()
	defer hap.mu.Unlock()
	o, err := hap.offer()
	if err != nil || o == nil {
		peerErr(w, hajoin.ErrNoOffer)
		return
	}
	self := hajoin.NodeInfo{Product: HAProduct, Version: version.Version, Hostname: o.Hostname, Management: o.Management,
		Interfaces: linkNames(haLinks()), WireGuardKey: o.WireGuardKey}
	rep, err := o.AcceptHello(h, self, hap.now())
	if serr := hap.save("offer.json", o); serr != nil {
		writeErr(w, http.StatusInternalServerError, "failed", serr)
		return
	}
	if err != nil {
		s.log.Warn("ha pairing: hello refused", "from", h.From.Management, "err", err, "failures", o.Failures)
		peerErr(w, err)
		return
	}
	s.log.Info("ha pairing: node a proved the join code", "from", h.From.Management, "host", h.From.Hostname)
	writeJSON(w, rep)
}

func (s *Server) handleHAPeerBundle(w http.ResponseWriter, r *http.Request) {
	var m hajoin.BundleMsg
	if err := decode(r, &m); err != nil {
		peerErr(w, hajoin.ErrMalformed)
		return
	}
	hap.mu.Lock()
	defer hap.mu.Unlock()
	o, err := hap.offer()
	if err != nil || o == nil {
		peerErr(w, hajoin.ErrNoOffer)
		return
	}
	plain, rep, err := o.AcceptBundle(m, hap.now())
	if err == nil {
		err = hap.checkBundle(o, plain)
		if err != nil {
			// The code stays usable: node a can send a good bundle.
			o.Accepted = time.Time{}
		}
	}
	clear(plain)
	if serr := hap.save("offer.json", o); serr != nil {
		writeErr(w, http.StatusInternalServerError, "failed", serr)
		return
	}
	if err != nil {
		s.log.Warn("ha pairing: bundle refused", "err", err, "failures", o.Failures)
		peerErr(w, err)
		return
	}
	s.log.Info("ha pairing: bundle accepted; joining the pair as the standby")
	hap.startJoin(s)
	writeJSON(w, rep)
}

// checkBundle writes the opened bundle (0600) and checks it is for this
// node; on a failure nothing stays.
func (p *haPairing) checkBundle(o *offerFile, plain []byte) error {
	if err := os.MkdirAll(filepath.Dir(p.path("bundle.yaml")), 0o700); err != nil {
		return err
	}
	if err := atomicWrite(p.path("bundle.yaml"), plain, 0o600); err != nil {
		return err
	}
	b, err := hapair.LoadBundle(p.path("bundle.yaml"))
	if err == nil && b.B.WireGuardKey != o.WireGuardKey {
		err = errors.New("the bundle is for another node (WireGuard key): make it again with this node's key")
	}
	if err != nil {
		p.remove("bundle.yaml")
		return fmt.Errorf("%w: %v", hajoin.ErrMalformed, err)
	}
	return nil
}

// startJoin runs `ha join` on the stored bundle in the background (p.mu
// held).
func (p *haPairing) startJoin(s *Server) {
	if p.join {
		return
	}
	p.join = true
	rec := hajoin.NewRecorder("join", hapair.JoinSteps, false, p.now)
	rec.OnChange = func(pr hajoin.Progress) {
		p.mu.Lock()
		defer p.mu.Unlock()
		if err := p.save("join.json", pr); err != nil {
			hapLog("saving the join progress", err)
		}
	}
	_ = p.save("join.json", rec.Snapshot())
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Minute)
		defer cancel()
		err := func() error {
			b, err := hapair.LoadBundle(p.path("bundle.yaml"))
			if err != nil {
				return err
			}
			env, err := haEnv(rec, false)
			if err != nil {
				return err
			}
			return haJoin(ctx, env, b)
		}()
		pr := rec.Finish(err)
		p.mu.Lock()
		defer p.mu.Unlock()
		p.join = false
		_ = p.save("join.json", pr)
		if err != nil {
			s.log.Error("ha pairing: the join failed; node a can retry it", "err", err)
			return
		}
		// Done: the bundle and the code go.
		p.remove("bundle.yaml")
		p.remove("offer.json")
		s.log.Info("ha pairing: joined the pair as the standby")
	}()
}

func (s *Server) handleHAPeerRetry(w http.ResponseWriter, r *http.Request) {
	var rt hajoin.Retry
	if err := decode(r, &rt); err != nil {
		peerErr(w, hajoin.ErrMalformed)
		return
	}
	hap.mu.Lock()
	defer hap.mu.Unlock()
	o, err := hap.offer()
	if err != nil || o == nil {
		peerErr(w, hajoin.ErrNoOffer)
		return
	}
	err = o.AcceptRetry(rt, hap.now())
	if serr := hap.save("offer.json", o); serr != nil {
		writeErr(w, http.StatusInternalServerError, "failed", serr)
		return
	}
	if err != nil {
		peerErr(w, err)
		return
	}
	if hap.join {
		writeJSON(w, struct{}{})
		return
	}
	if _, err := os.Stat(hap.path("bundle.yaml")); err != nil {
		peerErr(w, fmt.Errorf("%w: this node holds no bundle (the join finished)", hajoin.ErrUsed))
		return
	}
	s.log.Info("ha pairing: node a asked to retry the join")
	hap.startJoin(s)
	writeJSON(w, struct{}{})
}

func (s *Server) handleHAJoinProgress(w http.ResponseWriter, r *http.Request) {
	hap.mu.Lock()
	defer hap.mu.Unlock()
	jp := hap.joinProgress()
	if jp == nil {
		jp = &hajoin.Progress{Kind: "join", State: hajoin.StateIdle, Steps: []hajoin.Step{}}
	}
	writeJSON(w, jp)
}

// HAGUIPort is the product's web UI port (http.listen), set by
// easyims-agent from its configuration: the only port a pairing probe or
// session connects to. The caller never chooses it.
var HAGUIPort uint16 = 443

// peerTarget reads and checks the joining node's address: an IP address
// that is not refused (hajoin.CheckTarget), on the web UI port.
func peerTarget(address string) (netip.AddrPort, error) {
	a, err := hajoin.ParseTarget(address)
	if err != nil {
		return netip.AddrPort{}, err
	}
	if err := haCheckTarget(a); err != nil {
		return netip.AddrPort{}, err
	}
	return netip.AddrPortFrom(a, HAGUIPort), nil
}

// checkTarget refuses loopback, link-local, multicast, unspecified and
// broadcast addresses, this host's own addresses and the IMS service
// addresses (the pair's floating set when the controller publishes it; on
// a single node they are on this host's interfaces).
func checkTarget(a netip.Addr) error {
	return hajoin.CheckTarget(a, haLocalPrefixes(), haFloating())
}

// floatingAddrs is the pair's floating set as the controller last
// published it (none on a single node).
func floatingAddrs() []netip.Addr {
	var out []netip.Addr
	if st, _, err := (hactl.Control{}).ReadStatus(); err == nil {
		for _, f := range st.Routing.Floating {
			if p, err := netip.ParsePrefix(f); err == nil {
				out = append(out, p.Addr())
			} else if x, err := netip.ParseAddr(f); err == nil {
				out = append(out, x)
			}
		}
	}
	return out
}

// localPrefixes are the host's interface addresses with their prefixes.
func localPrefixes() []netip.Prefix {
	var out []netip.Prefix
	ifs, err := net.Interfaces()
	if err != nil {
		return nil
	}
	for _, i := range ifs {
		as, _ := i.Addrs()
		for _, a := range as {
			if p, err := netip.ParsePrefix(a.String()); err == nil {
				out = append(out, p)
			}
		}
	}
	return out
}

// handleHAPeerCert is the bounded certificate probe: a checked IP address,
// the web UI port, a TLS handshake only (nothing sent after it), 5 s.
func (s *Server) handleHAPeerCert(w http.ResponseWriter, r *http.Request) {
	t, err := peerTarget(r.URL.Query().Get("address"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "refused", err)
		return
	}
	cs, err := haProbe(r.Context(), t, hajoin.ProbeTimeout)
	if err != nil {
		s.log.Info("ha pairing: certificate probe failed", "target", t.String(), "err", err)
		writeErr(w, http.StatusBadGateway, "failed", fmt.Errorf("%s: %w", t, err))
		return
	}
	s.log.Info("ha pairing: certificate probe", "target", t.String(), "fingerprint", cs.Fingerprint)
	writeJSON(w, agentapi.HACertProbe{Target: t.String(), CertSummary: cs})
}

// ------------------------------------------------------------------ session (making side)

// sessionFile is the session as kept on disk (0600: it holds the code
// until the session ends).
type sessionFile struct {
	View agentapi.HAPairSession `json:"view"`
	Code string                 `json:"code,omitempty"`
	Base string                 `json:"base"`
}

func (f *sessionFile) view(running bool) agentapi.HAPairSession {
	v := f.View
	if v.Phase == "running" && !running {
		v.Phase, v.Error = "failed", "interrupted: the agent restarted while the pairing ran; retry it"
	}
	return v
}

func (p *haPairing) sessionFile() (*sessionFile, error) {
	var f sessionFile
	ok, err := p.load("session.json", &f)
	if err != nil || !ok {
		return nil, err
	}
	return &f, nil
}

// Extra steps of the making side after adopt (or replace).
const (
	stepBundle = "Make the pair bundle (in memory)"
	stepSend   = "Send the bundle to the joining node (sealed with the join code, pinned to its certificate)"
	stepJoin   = "The joining node joins as the standby"
)

func sessionSteps(mode string) []string {
	steps := hapair.AdoptSteps
	if mode == "replace" {
		steps = hapair.ReplaceSteps
	}
	return append(slices.Clone(steps), stepBundle, stepSend, stepJoin)
}

func parseAddr(what, s string, errs *[]string) netip.Addr {
	a, err := netip.ParseAddr(strings.TrimSpace(s))
	if err != nil || !a.Is4() {
		*errs = append(*errs, what+": an IPv4 address is required")
	}
	return a
}

func (s *Server) handleHASessionStart(w http.ResponseWriter, r *http.Request) {
	var req agentapi.HAPairRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid", err)
		return
	}
	hap.mu.Lock()
	if hap.session {
		hap.mu.Unlock()
		writeErr(w, http.StatusConflict, "conflict", errors.New("a pairing is running"))
		return
	}
	hap.mu.Unlock()
	f, status, err := s.newSession(r.Context(), req)
	if err != nil {
		writeErr(w, status, "invalid", err)
		return
	}
	hap.mu.Lock()
	defer hap.mu.Unlock()
	if err := hap.save("session.json", f); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed", err)
		return
	}
	s.log.Info("ha pairing: session checked", "mode", f.View.Mode, "peer", f.View.PeerAddress, "by", req.Actor)
	writeJSON(w, f.view(false))
}

// newSession greets the joining node, runs the pre-checks and the dry run.
func (s *Server) newSession(ctx context.Context, req agentapi.HAPairRequest) (*sessionFile, int, error) {
	if req.Mode != "pair" && req.Mode != "replace" {
		return nil, http.StatusBadRequest, errors.New("mode: pair or replace")
	}
	if _, err := hajoin.NormCode(req.Code); err != nil {
		return nil, http.StatusBadRequest, fmt.Errorf("join code: %w", err)
	}
	fp, err := hajoin.NormFingerprint(req.Fingerprint)
	if err != nil {
		return nil, http.StatusBadRequest, fmt.Errorf("fingerprint: %w", err)
	}
	target, err := peerTarget(req.PeerAddress)
	if err != nil {
		return nil, http.StatusBadRequest, err
	}
	base := hajoin.TargetBase(target.Addr(), target.Port())
	n, err := haNode()
	if err != nil {
		return nil, http.StatusInternalServerError, err
	}
	links := haLinks()
	host, _ := os.Hostname()
	now := hap.now().UTC()
	f := &sessionFile{Code: req.Code, Base: base}
	v := agentapi.HAPairSession{ID: fmt.Sprintf("%x", now.UnixNano()), Mode: req.Mode, Phase: "checked", PeerAddress: req.PeerAddress, Fingerprint: fp,
		Checks: []agentapi.HACheck{}, Created: now, Updated: now}
	check := func(name string, ok bool, detail string) {
		v.Checks = append(v.Checks, agentapi.HACheck{Name: name, OK: ok, Detail: detail})
	}
	warn := func(name string, ok bool, detail string) {
		v.Checks = append(v.Checks, agentapi.HACheck{Name: name, OK: ok, Warning: !ok, Detail: detail})
	}

	var adopt hapair.AdoptInput
	var repl hapair.ReplaceInput
	switch req.Mode {
	case "pair":
		if n != nil {
			return nil, http.StatusConflict, errors.New("this node is already part of a pair")
		}
		var errs []string
		own := hapair.Identity{ID: hanode.A, Hostname: host, Management: parseAddr("own.management", req.Own.Management, &errs),
			Transit: parseAddr("own.transit", req.Own.Transit, &errs), Loopback: parseAddr("own.loopback", req.Own.Loopback, &errs), Link: parseAddr("own.link", req.Own.Link, &errs)}
		peer := hapair.Identity{ID: hanode.B, Management: parseAddr("peer.management", req.Peer.Management, &errs),
			Transit: parseAddr("peer.transit", req.Peer.Transit, &errs), Loopback: parseAddr("peer.loopback", req.Peer.Loopback, &errs), Link: parseAddr("peer.link", req.Peer.Link, &errs)}
		up := parseAddr("upstream_rid", req.UpstreamRID, &errs)
		if len(errs) > 0 {
			return nil, http.StatusBadRequest, errors.New(strings.Join(errs, "; "))
		}
		adopt = hapair.AdoptInput{Own: own, Peer: peer, Upstream: up}
		v.UpstreamRID = up.String()
		v.Own = identityOf(own.ID, own.Hostname, own.Management, own.Transit, own.Loopback, own.Link, "")
		v.PeerID = identityOf(peer.ID, "", peer.Management, peer.Transit, peer.Loopback, peer.Link, "")
	case "replace":
		if n == nil {
			return nil, http.StatusConflict, errors.New("this node is not part of a pair: make a pair instead")
		}
		if env, err := haEnv(io.Discard, true); err == nil {
			// The model may have changed since the pair was made.
			if _, err := env.CheckModel(ctx, *n); err != nil {
				return nil, http.StatusConflict, err
			}
		}
		v.UpstreamRID = n.UpstreamRID.String()
		v.Own = identityOf(n.ID, n.Hostname, n.Management, n.Transit, n.Loopback, n.Link, "")
		v.PeerID = identityOf(n.Peer.ID, n.Peer.Hostname, n.Peer.Management, n.Peer.Transit, n.Peer.Loopback, n.Peer.Link, "")
	}

	c, err := haPeerClient(base, fp, req.Code)
	if err != nil {
		return nil, http.StatusBadRequest, err
	}
	rep, err := c.Hello(ctx, hajoin.NodeInfo{Product: HAProduct, Version: version.Version, Hostname: host, Management: v.Own.Management})
	if err != nil {
		return nil, http.StatusBadGateway, fmt.Errorf("the joining node %s: %w", base, err)
	}
	v.Peer = rep.Node
	check("The joining node has the confirmed certificate and the join code", true, rep.Node.Hostname+" at "+base)
	check("Same product and version", rep.Node.Product == HAProduct && rep.Node.Version == version.Version,
		fmt.Sprintf("this node %s %s, the joining node %s %s", HAProduct, version.Version, rep.Node.Product, rep.Node.Version))
	if _, err := hapair.ParseWireGuardKey(rep.Node.WireGuardKey); err != nil {
		check("The joining node's WireGuard key", false, err.Error())
	} else {
		check("The joining node's WireGuard key", true, rep.Node.WireGuardKey)
	}
	transitIf := linkOf(links, v.Own.Transit)
	check("This node carries its transit address", transitIf != "", v.Own.Transit+" on "+orDash(transitIf))
	if transitIf != "" {
		check("The joining node has the transit interface", slices.Contains(rep.Node.Interfaces, transitIf),
			fmt.Sprintf("%s (the pair uses the same interface names on both nodes; the joining node has %s)", transitIf, strings.Join(rep.Node.Interfaces, ", ")))
	}
	warn("The joining node's management address", rep.Node.Management == "" || rep.Node.Management == v.PeerID.Management,
		fmt.Sprintf("its page was opened at %q; the pair records %s", rep.Node.Management, v.PeerID.Management))

	adopt.Peer.WireGuardKey, adopt.Peer.Hostname = rep.Node.WireGuardKey, rep.Node.Hostname
	repl = hapair.ReplaceInput{PeerWireGuardKey: rep.Node.WireGuardKey, PeerHostname: rep.Node.Hostname}
	v.PeerID.WireGuardKey, v.PeerID.Hostname = rep.Node.WireGuardKey, rep.Node.Hostname

	// The dry run: exactly the steps the confirmation runs.
	rec := hajoin.NewRecorder(req.Mode, sessionSteps(req.Mode), true, hap.now)
	env, err := haEnv(rec, true)
	if err == nil {
		if req.Mode == "pair" {
			err = haAdopt(ctx, env, adopt)
		} else {
			err = haReplace(ctx, env, repl)
		}
	}
	if err == nil {
		_, _ = fmt.Fprintf(rec, "Step +: %s\n  - would make the bundle for the joining node in memory (the pair key, the replication passwords, the key-encryption key; never written to disk here, never shown)\n", stepBundle)
		_, _ = fmt.Fprintf(rec, "Step +: %s\n  - would send it to %s over HTTPS pinned to %s, sealed with AES-256-GCM under a key derived from the join code\n", stepSend, base, fp)
		_, _ = fmt.Fprintf(rec, "Step +: %s\n  - would follow the joining node's progress until it is the standby (its databases are seeded from this node)\n", stepJoin)
	}
	v.Plan = rec.Finish(err)
	check("Dry run of every step", err == nil, errText(err))
	return f.withView(v), http.StatusOK, nil
}

func (f *sessionFile) withView(v agentapi.HAPairSession) *sessionFile { f.View = v; return f }

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// blocking reports the first failed check that is not a warning.
func blocking(cs []agentapi.HACheck) string {
	for _, c := range cs {
		if !c.OK && !c.Warning {
			return c.Name + ": " + c.Detail
		}
	}
	return ""
}

func (s *Server) handleHASessionConfirm(w http.ResponseWriter, r *http.Request) {
	s.resumeSession(w, "checked")
}

func (s *Server) handleHASessionRetry(w http.ResponseWriter, r *http.Request) {
	s.resumeSession(w, "failed")
}

// resumeSession starts the session's goroutine from the phase want.
func (s *Server) resumeSession(w http.ResponseWriter, want string) {
	hap.mu.Lock()
	defer hap.mu.Unlock()
	if hap.session {
		writeErr(w, http.StatusConflict, "conflict", errors.New("the pairing is running"))
		return
	}
	f, err := hap.sessionFile()
	if err != nil || f == nil {
		writeErr(w, http.StatusNotFound, "not_found", errors.New("no pairing session: start one"))
		return
	}
	v := f.view(false)
	if v.Phase != want {
		writeErr(w, http.StatusConflict, "conflict", fmt.Errorf("the session is %s, not %s", v.Phase, want))
		return
	}
	if b := blocking(v.Checks); b != "" {
		writeErr(w, http.StatusConflict, "conflict", errors.New("a pre-check failed: "+b))
		return
	}
	if f.Code == "" {
		writeErr(w, http.StatusConflict, "conflict", errors.New("the session no longer holds the join code: start a new one"))
		return
	}
	if v.Stage == "" {
		v.Stage = "adopt"
		if v.Mode == "replace" {
			v.Stage = "replace"
		}
	}
	v.Phase, v.Error, v.Updated = "running", "", hap.now().UTC()
	f.View = v
	if err := hap.save("session.json", f); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed", err)
		return
	}
	hap.session = true
	go s.runSession(f)
	writeJSON(w, f.View)
}

// runSession runs the session from its stage to the end.
func (s *Server) runSession(f *sessionFile) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
	defer cancel()
	rec := hajoin.NewRecorder(f.View.Mode, sessionSteps(f.View.Mode), false, hap.now)
	allowRetry := f.View.Stage == "join"
	if f.View.Local != nil && f.View.Stage != "adopt" && f.View.Stage != "replace" {
		// Resumed past adopt (or replace): keep the steps that do not run
		// again (bundle and send always run again, with the join).
		again := map[string]bool{stepBundle: true, stepSend: true, stepJoin: true}
		if f.View.Stage == "join" {
			again = map[string]bool{stepJoin: true}
		}
		for _, st := range f.View.Local.Steps {
			if st.State == "done" && !again[st.Name] {
				_, _ = fmt.Fprintf(rec, "Step +: %s\n", st.Name)
				for _, n := range st.Notes {
					_, _ = fmt.Fprintf(rec, "  - %s\n", n)
				}
			}
		}
	}
	update := func(mut func(v *agentapi.HAPairSession)) {
		hap.mu.Lock()
		defer hap.mu.Unlock()
		lp := rec.Snapshot()
		f.View.Local = &lp
		if mut != nil {
			mut(&f.View)
		}
		f.View.Updated = hap.now().UTC()
		if err := hap.save("session.json", f); err != nil {
			hapLog("saving the session", err)
		}
	}
	rec.OnChange = func(hajoin.Progress) { update(nil) }
	fail := func(stage string, err error) {
		p := rec.Finish(err)
		hap.mu.Lock()
		f.View.Local = &p
		f.View.Phase, f.View.Stage, f.View.Error, f.View.Updated = "failed", stage, err.Error(), hap.now().UTC()
		_ = hap.save("session.json", f)
		hap.session = false
		hap.mu.Unlock()
		s.log.Error("ha pairing: failed", "stage", stage, "err", err)
	}
	c, err := haPeerClient(f.Base, f.View.Fingerprint, f.Code)
	if err != nil {
		fail(f.View.Stage, err)
		return
	}
	stage := f.View.Stage
	var bundle []byte
	defer func() { clear(bundle) }()
	for stage != "done" {
		update(func(v *agentapi.HAPairSession) { v.Stage = stage })
		switch stage {
		case "adopt", "replace":
			env, err := haEnv(rec, false)
			if err == nil {
				if stage == "adopt" {
					err = haAdopt(ctx, env, adoptInputOf(f.View))
				} else {
					err = haReplace(ctx, env, hapair.ReplaceInput{PeerWireGuardKey: f.View.Peer.WireGuardKey, PeerHostname: f.View.Peer.Hostname})
				}
			}
			if err != nil {
				fail(stage, err)
				return
			}
			stage = "bundle"
		case "bundle":
			_, _ = fmt.Fprintf(rec, "Step +: %s\n", stepBundle)
			b, err := makeBundle(ctx)
			if err != nil {
				_, _ = fmt.Fprintf(rec, "  FAILED: %v\n", err)
				fail(stage, err)
				return
			}
			bundle = b
			_, _ = fmt.Fprintf(rec, "  - made the bundle for node %s (%d bytes; secrets inside, not shown)\n", f.View.PeerID.ID, len(b))
			stage = "send"
		case "send":
			if bundle == nil {
				stage = "bundle"
				continue
			}
			_, _ = fmt.Fprintf(rec, "Step +: %s\n", stepSend)
			err := sendBundle(ctx, c, f, bundle)
			clear(bundle)
			bundle = nil
			if err != nil {
				_, _ = fmt.Fprintf(rec, "  FAILED: %v\n", err)
				fail(stage, err)
				return
			}
			_, _ = fmt.Fprintf(rec, "  - the joining node accepted the bundle and started its join\n")
			stage = "join"
		case "join":
			_, _ = fmt.Fprintf(rec, "Step +: %s\n", stepJoin)
			if err := s.followJoin(ctx, c, rec, update, allowRetry); err != nil {
				_, _ = fmt.Fprintf(rec, "  FAILED: %v\n", err)
				fail(stage, err)
				return
			}
			stage = "done"
		}
	}
	p := rec.Finish(nil)
	hap.mu.Lock()
	f.View.Local = &p
	f.View.Phase, f.View.Stage, f.View.Updated = "done", "", hap.now().UTC()
	f.Code = "" // the code has served
	_ = hap.save("session.json", f)
	hap.session = false
	hap.mu.Unlock()
	s.log.Info("ha pairing: done", "peer", f.View.PeerAddress)
}

func adoptInputOf(v agentapi.HAPairSession) hapair.AdoptInput {
	p := func(s string) netip.Addr { a, _ := netip.ParseAddr(s); return a }
	host, _ := os.Hostname()
	return hapair.AdoptInput{
		Own: hapair.Identity{ID: hanode.A, Hostname: host, Management: p(v.Own.Management), Transit: p(v.Own.Transit), Loopback: p(v.Own.Loopback), Link: p(v.Own.Link)},
		Peer: hapair.Identity{ID: hanode.B, Hostname: v.Peer.Hostname, Management: p(v.PeerID.Management), Transit: p(v.PeerID.Transit), Loopback: p(v.PeerID.Loopback),
			Link: p(v.PeerID.Link), WireGuardKey: v.Peer.WireGuardKey},
		Upstream: p(v.UpstreamRID),
	}
}

// makeBundle makes the bundle through a temporary 0600 file under the
// pairing directory and returns its content; the file is removed.
func makeBundle(ctx context.Context) ([]byte, error) {
	env, err := haEnv(io.Discard, false)
	if err != nil {
		return nil, err
	}
	tmp := hap.path("bundle-out.yaml")
	if err := os.MkdirAll(filepath.Dir(tmp), 0o700); err != nil {
		return nil, err
	}
	defer func() { _ = os.Remove(tmp) }()
	if err := haBundle(ctx, env, tmp); err != nil {
		return nil, err
	}
	return os.ReadFile(tmp)
}

// sendBundle greets the joining node for a fresh server nonce and sends
// the sealed bundle. A node that already accepted it (the answer was lost)
// counts as sent.
func sendBundle(ctx context.Context, c *hajoin.Client, f *sessionFile, bundle []byte) error {
	host, _ := os.Hostname()
	rep, err := c.Hello(ctx, hajoin.NodeInfo{Product: HAProduct, Version: version.Version, Hostname: host, Management: f.View.Own.Management})
	var pe *hajoin.PeerError
	if errors.As(err, &pe) && pe.Status == http.StatusConflict {
		return nil // used: the bundle got there
	}
	if err != nil {
		return err
	}
	if rep.Node.WireGuardKey != f.View.Peer.WireGuardKey {
		return errors.New("the joining node's WireGuard key changed since the pre-checks: start again")
	}
	_, err = c.SendBundle(ctx, rep.ServerNonce, bundle)
	return err
}

// followJoin reads the joining node's progress until its join is done. Its
// API restarts during the join (it becomes the standby): read errors are
// tolerated for a while. A failed join is retried once per resume.
func (s *Server) followJoin(ctx context.Context, c *hajoin.Client, rec *hajoin.Recorder, update func(func(*agentapi.HAPairSession)), allowRetry bool) error {
	retried := !allowRetry
	deadline := hap.now().Add(haJoinWait)
	lastOK := hap.now()
	for {
		p, err := c.Progress(ctx)
		if err == nil {
			lastOK = hap.now()
			pc := p
			update(func(v *agentapi.HAPairSession) { v.Remote = &pc })
			switch p.State {
			case hajoin.StateDone:
				_, _ = fmt.Fprintf(rec, "  - the joining node is the standby now\n")
				return nil
			case hajoin.StateFailed:
				if retried {
					return fmt.Errorf("the joining node's join failed: %s", p.Error)
				}
				retried = true
				if err := c.Retry(ctx); err != nil {
					return fmt.Errorf("asking the joining node to retry its join: %w", err)
				}
				_, _ = fmt.Fprintf(rec, "  - asked the joining node to run its join again\n")
			}
		} else if errors.Is(err, hajoin.ErrFingerprint) {
			return err
		} else if hap.now().Sub(lastOK) > 5*time.Minute {
			return fmt.Errorf("the joining node has not answered for 5 minutes: %w", err)
		}
		if hap.now().After(deadline) {
			return errors.New("the join did not finish within an hour")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(haJoinPoll):
		}
	}
}

func (s *Server) handleHASessionCancel(w http.ResponseWriter, r *http.Request) {
	hap.mu.Lock()
	defer hap.mu.Unlock()
	if hap.session {
		writeErr(w, http.StatusConflict, "conflict", errors.New("the pairing is running: wait until it ends or fails"))
		return
	}
	hap.remove("session.json")
	w.WriteHeader(http.StatusNoContent)
}

// ------------------------------------------------------------------ settings and operations

// runOp runs an operation with its progress recorded in operation.json.
func (p *haPairing) runOp(kind string, steps []string, dry bool, fn func(ctx context.Context, env *hapair.Env) error, async bool) (hajoin.Progress, error) {
	p.mu.Lock()
	if p.op {
		p.mu.Unlock()
		return hajoin.Progress{}, errors.New("another HA operation is running")
	}
	p.op = true
	p.mu.Unlock()
	rec := hajoin.NewRecorder(kind, steps, dry, p.now)
	rec.OnChange = func(pr hajoin.Progress) {
		p.mu.Lock()
		defer p.mu.Unlock()
		_ = p.save("operation.json", pr)
	}
	run := func() hajoin.Progress {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		env, err := haEnv(rec, dry)
		if err == nil {
			err = fn(ctx, env)
		}
		pr := rec.Finish(err)
		p.mu.Lock()
		p.op = false
		_ = p.save("operation.json", pr)
		p.mu.Unlock()
		if async && !dry {
			// The API audited the request when it started; the outcome
			// comes only now (the API may have restarted meanwhile).
			e := audit.Entry{Actor: audit.Actor{Type: "system", Name: "high availability"}, Action: "ha." + kind + ".finished", TargetType: "ha",
				Result: audit.ResultSuccess, Details: map[string]any{"steps": len(pr.Steps)}}
			if pr.State != hajoin.StateDone {
				e.Result, e.Error = audit.ResultFailure, pr.Error
			}
			_ = audit.AppendSpool(p.spoolPath(), p.now(), e)
		}
		return pr
	}
	if async && !dry {
		go run()
		return rec.Snapshot(), nil
	}
	return run(), nil
}

func writeProgress(w http.ResponseWriter, p hajoin.Progress, err error) {
	if err != nil {
		writeErr(w, http.StatusConflict, "conflict", err)
		return
	}
	writeJSON(w, p)
}

func (s *Server) handleHAUpstream(w http.ResponseWriter, r *http.Request) {
	var req agentapi.HAUpstreamRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid", err)
		return
	}
	rid, err := netip.ParseAddr(strings.TrimSpace(req.UpstreamRID))
	if err != nil || !rid.Is4() {
		writeErr(w, http.StatusBadRequest, "invalid", errors.New("upstream_rid: the upstream router's IPv4 router ID"))
		return
	}
	p, err := hap.runOp("upstream", nil, req.DryRun, func(ctx context.Context, e *hapair.Env) error { return haUpstream(ctx, e, rid) }, false)
	writeProgress(w, p, err)
}

func (s *Server) handleHATransitBFD(w http.ResponseWriter, r *http.Request) {
	var req agentapi.HATransitBFDRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid", err)
		return
	}
	p, err := hap.runOp("transit-bfd", nil, req.DryRun, func(ctx context.Context, e *hapair.Env) error { return haBFD(ctx, e, req.Enabled) }, false)
	writeProgress(w, p, err)
}

// handleHARekey rotates the pair link's WireGuard keys (in the background:
// it waits for the other node and for the link).
func (s *Server) handleHARekey(w http.ResponseWriter, r *http.Request) {
	var req agentapi.HARekeyRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid", err)
		return
	}
	in := hapair.RekeyInput{Scope: req.Scope}
	p, err := hap.runOp("rekey", hapair.RekeySteps, req.DryRun, func(ctx context.Context, e *hapair.Env) error { return haRekey(ctx, e, in) }, true)
	writeProgress(w, p, err)
}

// handleHAPeerRekey answers the other node's rotation message. Public: the
// message carries a proof made with the pair key, and so does the reply.
func (s *Server) handleHAPeerRekey(w http.ResponseWriter, r *http.Request) {
	var m hajoin.RekeyMsg
	if err := decode(r, &m); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid", err)
		return
	}
	env, err := haEnv(hapLogWriter{}, false)
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "unavailable", err)
		return
	}
	rep, after := env.RekeyRespond(r.Context(), m)
	s.log.Info("ha rekey: message from the other node", "op", m.Op, "id", m.ID, "ok", rep.OK, "error", rep.Error)
	if m.Op == hapair.RekeyCommit && rep.OK {
		e := audit.Entry{Actor: audit.Actor{Type: "system", Name: "high availability"}, Action: "ha.rekey.peer", TargetType: "ha",
			Result: audit.ResultSuccess, Details: map[string]any{"op": m.Op, "id": m.ID}}
		_ = audit.AppendSpool(hap.spoolPath(), hap.now(), e)
	}
	writeJSON(w, rep)
	if after != nil {
		go after()
	}
}

// hapLogWriter sends a step log to the agent's log.
type hapLogWriter struct{}

func (hapLogWriter) Write(b []byte) (int, error) {
	hapLog(strings.TrimSpace(string(b)), nil)
	return len(b), nil
}

// rekeyWatchdog puts the old pair link keys back when a rotation was switched
// and never confirmed (the node that ran it went away), and drops staged
// keys that were never used.
func (s *Server) rekeyWatchdog(ctx context.Context) {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		env, err := haEnv(hapLogWriter{}, false)
		if err != nil {
			continue
		}
		msg, err := env.RekeyExpire(ctx)
		if msg == "" && err == nil {
			continue
		}
		e := audit.Entry{Actor: audit.Actor{Type: "system", Name: "high availability"}, Action: "ha.rekey.watchdog", TargetType: "ha",
			Result: audit.ResultSuccess, Details: map[string]any{"what": msg}}
		if err != nil {
			s.log.Error("ha rekey watchdog", "what", msg, "err", err)
			e.Result, e.Error = audit.ResultFailure, err.Error()
		} else {
			s.log.Warn("ha rekey watchdog", "what", msg)
		}
		_ = audit.AppendSpool(hap.spoolPath(), hap.now(), e)
	}
}

func (s *Server) handleHADissolve(w http.ResponseWriter, r *http.Request) {
	var req agentapi.HADryRun
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid", err)
		return
	}
	p, err := hap.runOp("dissolve", hapair.DissolveSteps, req.DryRun, haDissolve, true)
	writeProgress(w, p, err)
}

// handleHALeave runs the leave to its end (it redeploys nothing: seconds).
func (s *Server) handleHALeave(w http.ResponseWriter, r *http.Request) {
	var req agentapi.HALeaveRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid", err)
		return
	}
	p, err := hap.runOp("leave", hapair.LeaveSteps, req.DryRun, func(ctx context.Context, e *hapair.Env) error {
		return haLeave(ctx, e, hapair.LeaveInput{Force: req.Force})
	}, false)
	writeProgress(w, p, err)
}

func (s *Server) handleHAOperation(w http.ResponseWriter, r *http.Request) {
	hap.mu.Lock()
	defer hap.mu.Unlock()
	var p hajoin.Progress
	if ok, err := hap.load("operation.json", &p); err != nil || !ok {
		p = hajoin.Progress{State: hajoin.StateIdle, Steps: []hajoin.Step{}}
	}
	if p.State == hajoin.StateRunning && !hap.op {
		p.State, p.Error = hajoin.StateFailed, "interrupted: the agent restarted; run it again"
	}
	writeJSON(w, p)
}

func (s *Server) handleHAForce(w http.ResponseWriter, r *http.Request) {
	var req agentapi.HAForceRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid", err)
		return
	}
	// Release only, fail-closed: a forced promotion makes a node active
	// against the controller's checks, so it stays with root on that node
	// (easyims-agent ha promote --force), never with the API's user.
	if req.Kind != "release" || req.OverrideRouting {
		writeErr(w, http.StatusBadRequest, "invalid", errors.New("only a forced release is accepted here; a forced promotion runs as root on the node to promote"))
		return
	}
	res, err := haForce(r.Context(), req.Kind, req.OverrideRouting, req.Confirm)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "failed", err)
		return
	}
	s.log.Warn("ha: forced "+req.Kind+" sent to the controller for the API", "override_routing", req.OverrideRouting, "accepted", res.Accepted, "reason", res.Reason)
	writeJSON(w, agentapi.HAResult{Accepted: res.Accepted, Reason: res.Reason})
}

func (s *Server) handleHAArchives(w http.ResponseWriter, r *http.Request) {
	as, err := hapair.ListArchives(hap.root)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed", err)
		return
	}
	out := make([]agentapi.HAArchive, 0, len(as))
	for _, a := range as {
		out = append(out, agentapi.HAArchive(a))
	}
	writeJSON(w, out)
}
