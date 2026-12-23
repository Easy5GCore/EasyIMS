package easydns

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/paulmataruso/easyims/internal/cluster"
	"github.com/paulmataruso/easyims/internal/corelink"
	"github.com/paulmataruso/easyims/internal/ims"
	"github.com/paulmataruso/easyims/internal/jobs"
)

// Check ids: what the handover looks at before it starts and after it
// switched. web/src/lib/easydns.ts explains every one (a test keeps the two
// lists equal).
const (
	CheckLink       = "link"
	CheckOwned      = "easydns_owned"
	CheckCoreMode   = "core_mode"
	CheckStored     = "pushed"
	CheckIMSZones   = "ims_zones"
	CheckCoreLookup = "core_lookup"
	CheckDirect     = "direct_lookup"
	CheckDeployed   = "deployed"
	CheckResolve    = "resolve"
	CheckLocalBIND  = "local_bind"
)

// Phases of the last handover (or revert).
const (
	PhaseIdle       = "idle"
	PhaseRunning    = "running"
	PhaseDone       = "done"
	PhaseFailed     = "failed"
	PhaseRolledBack = "rolled_back"
)

// Actions a handover record can be of.
const (
	ActionHandover = "handover"
	ActionRevert   = "revert"
)

// HandoverChange ids of the preview.
const (
	ChangeResolver = "resolver"
	ChangeHosts    = "hosts"
	ChangeBIND     = "bind"
	ChangeHA       = "ha"
	ChangePublish  = "publish"
	ChangeRevert   = "revert"
)

// The names of the steps the handover adds to the deployment job.
const (
	StepPreflight = "Check that EasyDNS answers EasyIMS's names"
	StepResolve   = "Check that this host's names resolve through EasyDNS"
	StepLocal     = "Check that the local BIND answers"
	StepTell      = "Tell the core which DNS EasyIMS uses now"
	StepRecord    = "Record the DNS mode in the saved settings"
)

// StepNames lists the step names the UI explains.
func StepNames() []string {
	return []string{StepPreflight, StepResolve, StepLocal, StepTell, StepRecord}
}

// CoreCodes are the core's problem codes (and statuses) the UI explains.
func CoreCodes() []string {
	return []string{"link.dns_zone_foreign", "easydns.not_adopted", "link.scope_missing", "link.token_revoked", "rate_limited", "no_route"}
}

// Codes lists every id the backend emits that the UI explains.
func Codes() []string {
	return []string{
		CheckLink, CheckOwned, CheckCoreMode, CheckStored, CheckIMSZones, CheckCoreLookup, CheckDirect, CheckDeployed, CheckResolve, CheckLocalBIND,
		PhaseIdle, PhaseRunning, PhaseDone, PhaseFailed, PhaseRolledBack,
		ActionHandover, ActionRevert,
		ChangeResolver, ChangeHosts, ChangeBIND, ChangeHA, ChangePublish, ChangeRevert,
	}
}

// HandoverCheck is one condition and whether it holds.
type HandoverCheck struct {
	ID     string `json:"id" doc:"Which check: see the Handover tab for what each one means"`
	OK     bool   `json:"ok"`
	Server string `json:"server,omitempty" required:"false" doc:"The name server the check asked (ns1, ns2), when it is per server"`
	Detail string `json:"detail" doc:"What was found, in words"`
}

// HandoverChange is one thing the handover does.
type HandoverChange struct {
	ID   string `json:"id"`
	Text string `json:"text" doc:"What changes, with the values"`
}

// HandoverRollback is the check after an automatic rollback.
type HandoverRollback struct {
	OK        bool      `json:"ok"`
	Detail    string    `json:"detail"`
	CheckedAt time.Time `json:"checked_at"`
}

// HandoverRecord is the last handover or revert.
type HandoverRecord struct {
	Phase      string            `json:"phase" enum:"idle,running,done,failed,rolled_back" doc:"idle: none yet; running: a job is switching; done: it finished; failed: it failed; rolled_back: it failed and the previous state was put back"`
	Action     string            `json:"action,omitempty" required:"false" enum:",handover,revert"`
	JobID      uint64            `json:"job_id,omitempty" required:"false" doc:"The deployment job that carried it out: its steps are the progress"`
	StartedAt  *time.Time        `json:"started_at,omitempty" required:"false"`
	FinishedAt *time.Time        `json:"finished_at,omitempty" required:"false"`
	Error      string            `json:"error,omitempty" required:"false"`
	Rollback   *HandoverRollback `json:"rollback,omitempty" required:"false" doc:"After a failed attempt: whether the previous DNS answered again"`
}

// HandoverPreview is the Handover tab: what is true now and what applying does.
type HandoverPreview struct {
	Mode      string           `json:"mode" enum:"local,easydns" doc:"EasyIMS's DNS mode now: local (its own BIND, or /etc/hosts) or easydns (handed over)"`
	Linked    bool             `json:"linked" doc:"EasyIMS is paired with a core"`
	CanApply  bool             `json:"can_apply" doc:"Mode is local and every check holds"`
	CanRevert bool             `json:"can_revert" doc:"Mode is easydns: it can go back to the local BIND"`
	Busy      bool             `json:"busy" doc:"A handover or revert is running"`
	Servers   []string         `json:"servers" doc:"The EasyDNS name servers the resolver would use (ns1, ns2)"`
	Checks    []HandoverCheck  `json:"checks"`
	Changes   []HandoverChange `json:"changes" doc:"What applying does, in order"`
	Last      HandoverRecord   `json:"last"`
}

// LinkSource is the core link as the handover uses it.
type LinkSource interface {
	Client(ctx context.Context) (*corelink.Client, *corelink.Link, error)
	Done(c *corelink.Client)
	DNS() (*corelink.CoreDNS, time.Time)
	Cluster() (*cluster.Model, time.Time)
}

// SiteSource reads the IMS site state.
type SiteSource interface {
	Load(ctx context.Context) (ims.State, error)
}

// Deployer deploys the site with another DNS mode.
type Deployer interface {
	DeployDNSMode(ctx context.Context, mode string, servers []string, req ims.DeployRequest) (uint64, error)
}

// Manager runs the handover.
type Manager struct {
	Link   LinkSource
	Sites  SiteSource
	Deploy Deployer
	Pub    *Publisher
	KV     KV
	// Direct asks a name server on UDP 53 from this host; System uses the
	// host's resolver; Local asks the local BIND. Nil: the real ones.
	Direct, System, Local Lookup
	// Sleep waits between tries of a check (tests replace it).
	Sleep func(time.Duration)
	Now   func() time.Time

	mu   sync.Mutex
	busy bool
}

// ErrBusy means a handover or revert is already running.
var ErrBusy = errors.New("a DNS handover or revert is already running")

// ErrNotReady means a precondition does not hold.
var ErrNotReady = errors.New("the handover's checks do not all hold yet")

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

func (m *Manager) sleep(d time.Duration) {
	if m.Sleep != nil {
		m.Sleep(d)
		return
	}
	time.Sleep(d)
}

func pick(l, def Lookup) Lookup {
	if l != nil {
		return l
	}
	return def
}

// Last is the last handover or revert.
func (m *Manager) Last(ctx context.Context) HandoverRecord {
	r := HandoverRecord{Phase: PhaseIdle}
	if m.KV != nil {
		if raw, ok, err := m.KV.Get(ctx, handoverSetting); err == nil && ok {
			_ = json.Unmarshal([]byte(raw), &r)
		}
	}
	return r
}

func (m *Manager) setLast(ctx context.Context, r HandoverRecord) {
	if m.KV == nil {
		return
	}
	if b, err := json.Marshal(r); err == nil {
		_ = m.KV.Put(ctx, handoverSetting, string(b))
	}
}

// serverLabel names the i-th EasyDNS name server.
func serverLabel(i int) string { return fmt.Sprintf("ns%d", i+1) }

// probe is the name and answer the lookups check: the P-CSCF's address.
type probe struct {
	Name, Type, Want string
}

func probeOf(s ims.Site) (probe, bool) {
	doc, _ := ims.Publication(s)
	var first *probe
	for _, z := range doc.Zones {
		for _, r := range z.Records {
			if r.Type != "A" && r.Type != "AAAA" {
				continue
			}
			p := probe{Name: strings.TrimSuffix(r.Name, "."), Type: r.Type, Want: r.Rdata}
			if strings.HasPrefix(r.Name, "pcscf.") {
				return p, true
			}
			if first == nil {
				first = &p
			}
		}
	}
	if first != nil {
		return *first, true
	}
	return probe{}, false
}

func sameAddr(a, b string) bool {
	x, e1 := netip.ParseAddr(a)
	y, e2 := netip.ParseAddr(b)
	return e1 == nil && e2 == nil && x == y
}

// Checks runs the conditions of the handover against the core and the
// EasyDNS name servers. It reads; it changes nothing.
func (m *Manager) Checks(ctx context.Context) ([]HandoverCheck, []string, error) {
	var out []HandoverCheck
	add := func(id string, ok bool, server, format string, a ...any) {
		out = append(out, HandoverCheck{ID: id, OK: ok, Server: server, Detail: fmt.Sprintf(format, a...)})
	}
	st, err := m.Sites.Load(ctx)
	if err != nil {
		return nil, nil, err
	}
	site := st.Live()
	site.Normalize()
	add(CheckDeployed, st.Deployed, "", "%s", map[bool]string{true: "The IMS core is deployed.", false: "Deploy the IMS core first: there are no zones to hand over."}[st.Deployed])

	c, _, err := m.Link.Client(ctx)
	if err != nil {
		add(CheckLink, false, "", "EasyIMS is not linked to a core: %v", err)
		return out, nil, nil
	}
	defer m.Link.Done(c)
	man, err := c.Manifest(ctx)
	if err != nil {
		add(CheckLink, false, "", "The core's manifest could not be read: %v", err)
		return out, nil, nil
	}
	add(CheckLink, true, "", "The core answered.")
	return m.coreChecks(ctx, c, man, site, out)
}

func (m *Manager) coreChecks(ctx context.Context, c CoreAPI, man *corelink.CoreInfo, site ims.Site, out []HandoverCheck) ([]HandoverCheck, []string, error) {
	add := func(id string, ok bool, server, format string, a ...any) {
		out = append(out, HandoverCheck{ID: id, OK: ok, Server: server, Detail: fmt.Sprintf(format, a...)})
	}
	d := man.DNS
	if d == nil || d.EasyDNS == nil || !d.EasyDNS.Owned || len(d.EasyDNS.Servers) == 0 {
		add(CheckOwned, false, "", "The core owns no EasyDNS (or an older core that does not say): there is nothing to hand over to.")
		return out, nil, nil
	}
	servers := slices.Clone(d.EasyDNS.Servers)
	add(CheckOwned, true, "", "The core owns an EasyDNS with %d name server(s): %s.", len(servers), strings.Join(servers, ", "))
	add(CheckCoreMode, d.Mode == "easydns", "", "The core's own DNS mode is %q; it must be easydns (its BIND handed over first).", d.Mode)

	// What EasyIMS sent last, against what it would send now.
	doc, _, _, err := m.Pub.Doc(ctx)
	if err != nil {
		return out, servers, err
	}
	last := m.Pub.Last(ctx)
	fresh := last.Stored && last.Hash == doc.Hash() && last.Error == ""
	switch {
	case last.Error != "":
		add(CheckStored, false, "", "The last push failed: %s", last.Error)
	case !last.Stored:
		add(CheckStored, false, "", "Nothing has been stored on the core yet.")
	case !fresh:
		add(CheckStored, false, "", "The core holds an older publication than the records now in force.")
	default:
		add(CheckStored, true, "", "The core stored all %d records.", last.Records)
	}
	add(CheckIMSZones, d.EasyDNS.IMSZones, "", "The core %s the zones EasyIMS pushed through EasyDNS.", map[bool]string{true: "publishes", false: "does not publish"}[d.EasyDNS.IMSZones])

	p, ok := probeOf(site)
	if !ok {
		add(CheckCoreLookup, false, "", "There is no address record to look up.")
		return out, servers, nil
	}
	direct := pick(m.Direct, DirectLookup)
	for i, addr := range servers {
		label := serverLabel(i)
		if i > 1 {
			break
		}
		res, err := c.DNSLookup(ctx, corelink.DNSLookupRequest{Name: p.Name, Type: p.Type, Server: label, NoRec: true})
		switch {
		case err != nil:
			add(CheckCoreLookup, false, label, "The core could not ask %s: %v", label, err)
		case res.Error != "":
			add(CheckCoreLookup, false, label, "%s answered with an error: %s", label, res.Error)
		default:
			got := ""
			good := false
			for _, a := range res.Answer {
				got += a.Data + " "
				if a.Type == p.Type && sameAddr(a.Data, p.Want) {
					good = true
				}
			}
			add(CheckCoreLookup, res.Status == "NOERROR" && good, label, "%s (%s) answered %s for %s: %s(wanted %s).", label, addr, res.Status, p.Name, got, p.Want)
		}
		ans, derr := direct(ctx, addr, p.Name, p.Type)
		switch {
		case derr != nil:
			add(CheckDirect, false, label, "This host could not ask %s on UDP 53: %v", addr, derr)
		case slices.ContainsFunc(ans, func(a string) bool { return sameAddr(a, p.Want) }):
			add(CheckDirect, true, label, "This host asked %s on UDP 53 and got %s.", addr, strings.Join(ans, ", "))
		default:
			add(CheckDirect, false, label, "%s answered %s for %s; wanted %s.", addr, strings.Join(ans, ", "), p.Name, p.Want)
		}
	}
	return out, servers, nil
}

// allOK reports whether every check holds.
func allOK(cs []HandoverCheck) bool {
	for _, c := range cs {
		if !c.OK {
			return false
		}
	}
	return len(cs) > 0
}

// Preview is the Handover tab.
func (m *Manager) Preview(ctx context.Context) (*HandoverPreview, error) {
	st, err := m.Sites.Load(ctx)
	if err != nil {
		return nil, err
	}
	site := st.Live()
	site.Normalize()
	pv := &HandoverPreview{Mode: ims.DNSMode(site), Servers: []string{}, Checks: []HandoverCheck{}, Changes: []HandoverChange{}, Last: m.Last(ctx)}
	m.mu.Lock()
	pv.Busy = m.busy || pv.Last.Phase == PhaseRunning
	m.mu.Unlock()
	if l, _, err := m.Link.Client(ctx); err == nil {
		pv.Linked = true
		m.Link.Done(l)
	}
	if pv.Mode == "easydns" {
		pv.CanRevert = !pv.Busy
		pv.Servers = slices.Clone(site.DNS.Servers)
		pv.Changes = append(pv.Changes, HandoverChange{ID: ChangeRevert, Text: "BIND gets its zones back and answers for them itself again (it never stopped), the resolver keeps asking it on 127.0.0.1, and the loopback names leave /etc/hosts. The zones are published as local."})
		return pv, nil
	}
	checks, servers, err := m.Checks(ctx)
	if err != nil {
		return nil, err
	}
	pv.Checks = checks
	if servers != nil {
		pv.Servers = servers
	}
	pv.CanApply = !pv.Busy && allOK(checks)
	if len(servers) > 0 {
		doc, local, _, _ := m.Pub.Doc(ctx)
		var names []string
		for _, l := range local {
			names = append(names, l.Name)
		}
		pv.Changes = []HandoverChange{
			{ID: ChangeResolver, Text: "The resolver (systemd-resolved) keeps sending the IMS and EPC zones to the local BIND on 127.0.0.1, which now forwards them to " + strings.Join(servers, " and ") + " instead of answering them itself."},
			{ID: ChangeHosts, Text: fmt.Sprintf("%d loopback name(s) stay on this host in /etc/hosts: %s.", len(names), strings.Join(names, ", "))},
			{ID: ChangeBIND, Text: fmt.Sprintf("BIND (named) keeps running as a forward-only cache on 127.0.0.1 for this host only, with no zones, forwarding to %s. EasyDNS is the only authoritative server; the old zone files stay on disk, unused.", strings.Join(servers, " and "))},
			{ID: ChangeHA, Text: "On a high-availability pair BIND stays in the managed set, as before: both nodes render the same cache from the replicated settings."},
			{ID: ChangePublish, Text: fmt.Sprintf("EasyIMS tells the core it is on EasyDNS (%d records published).", doc.Count())},
		}
	}
	return pv, nil
}

// HandoverActor is who asked, for the deployment job.
type HandoverActor struct {
	ID   uint64
	Name string
	IP   string
}

func (m *Manager) begin(ctx context.Context, action string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.busy || m.Last(ctx).Phase == PhaseRunning {
		return ErrBusy
	}
	m.busy = true
	t := m.now()
	m.setLast(ctx, HandoverRecord{Phase: PhaseRunning, Action: action, StartedAt: &t})
	return nil
}

func (m *Manager) release() {
	m.mu.Lock()
	m.busy = false
	m.mu.Unlock()
}

// Apply hands the zones over to EasyDNS: one deployment job whose checks
// (before, and after the switch) roll everything back when one fails.
func (m *Manager) Apply(ctx context.Context, a HandoverActor) (uint64, error) {
	st, err := m.Sites.Load(ctx)
	if err != nil {
		return 0, err
	}
	if ims.DNSMode(st.Live()) == "easydns" {
		return 0, errors.New("EasyIMS's DNS is handed over to EasyDNS already")
	}
	c, _, err := m.Link.Client(ctx)
	if err != nil {
		return 0, err
	}
	man, err := c.Manifest(ctx)
	m.Link.Done(c)
	if err != nil {
		return 0, err
	}
	if man.DNS == nil || man.DNS.EasyDNS == nil || len(man.DNS.EasyDNS.Servers) == 0 {
		return 0, ErrNotReady
	}
	servers := slices.Clone(man.DNS.EasyDNS.Servers)
	if err := m.begin(ctx, ActionHandover); err != nil {
		return 0, err
	}
	req := ims.DeployRequest{ActorID: a.ID, ActorName: a.Name, ActorIP: a.IP,
		Title: "Hand over DNS to EasyDNS", Trigger: "DNS, Handover",
		Before: []jobs.Step{m.preflightStep()},
		After:  []jobs.Step{m.resolveStep(), m.publishStep(ims.DNSModeEasy)},
		Done:   m.doneHook(ActionHandover),
	}
	id, err := m.Deploy.DeployDNSMode(ctx, "easydns", servers, req)
	if err != nil {
		m.release()
		m.setLast(ctx, HandoverRecord{Phase: PhaseFailed, Action: ActionHandover, Error: err.Error()})
		return 0, err
	}
	m.recordJob(ctx, ActionHandover, id)
	return id, nil
}

// Revert puts EasyIMS's DNS back on its own BIND.
func (m *Manager) Revert(ctx context.Context, a HandoverActor) (uint64, error) {
	st, err := m.Sites.Load(ctx)
	if err != nil {
		return 0, err
	}
	if ims.DNSMode(st.Live()) != "easydns" {
		return 0, errors.New("EasyIMS's DNS is local already")
	}
	if err := m.begin(ctx, ActionRevert); err != nil {
		return 0, err
	}
	req := ims.DeployRequest{ActorID: a.ID, ActorName: a.Name, ActorIP: a.IP,
		Title: "Take DNS back from EasyDNS", Trigger: "DNS, Handover",
		After: []jobs.Step{m.localStep(), m.publishStep(ims.DNSModeLocal)},
		Done:  m.doneHook(ActionRevert),
	}
	id, err := m.Deploy.DeployDNSMode(ctx, "bind", nil, req)
	if err != nil {
		m.release()
		m.setLast(ctx, HandoverRecord{Phase: PhaseFailed, Action: ActionRevert, Error: err.Error()})
		return 0, err
	}
	m.recordJob(ctx, ActionRevert, id)
	return id, nil
}

func (m *Manager) recordJob(ctx context.Context, action string, id uint64) {
	r := m.Last(ctx)
	if r.Phase == PhaseRunning {
		r.JobID, r.Action = id, action
		m.setLast(ctx, r)
	}
}

// preflightStep is the first step: publish what changed, then every check.
func (m *Manager) preflightStep() jobs.Step {
	return jobs.Step{Name: StepPreflight, Do: func(sc *jobs.StepContext) error {
		if c, _, err := m.Link.Client(sc); err == nil {
			_, _, _ = m.Pub.Sync(sc, c, c.Answered, nil, false)
			m.Link.Done(c)
		}
		checks, _, err := m.Checks(sc)
		if err != nil {
			return err
		}
		var bad []string
		for _, ck := range checks {
			sc.Detail(fmt.Sprintf("%s %s: %s", map[bool]string{true: "ok", false: "FAILED"}[ck.OK], ck.ID, ck.Detail))
			if !ck.OK {
				bad = append(bad, ck.Detail)
			}
		}
		if len(bad) > 0 {
			return fmt.Errorf("%w: %s", ErrNotReady, strings.Join(bad, " "))
		}
		return nil
	}}
}

// resolveStep checks, after the switch, that every IMS name resolves through
// the new path (the host's resolver, then the local BIND cache, which now
// forwards to EasyDNS), to the address EasyIMS defines.
func (m *Manager) resolveStep() jobs.Step {
	return jobs.Step{Name: StepResolve, Do: func(sc *jobs.StepContext) error {
		return m.checkNames(sc, pick(m.System, SystemLookup), sc.Detail)
	}}
}

// localStep checks that the local BIND answers (after a revert, with its
// zones; it runs the whole time, as a cache while EasyDNS is in charge).
func (m *Manager) localStep() jobs.Step {
	return jobs.Step{Name: StepLocal, Do: func(sc *jobs.StepContext) error {
		return m.checkNames(sc, pick(m.Local, LocalLookup), sc.Detail)
	}}
}

// checkNames resolves every address name of the site in force with lk,
// retrying a name for about ten seconds (a resolver or BIND that just
// restarted needs a moment).
func (m *Manager) checkNames(ctx context.Context, lk Lookup, detail func(string)) error {
	st, err := m.Sites.Load(ctx)
	if err != nil {
		return err
	}
	site := st.Live()
	var bad []string
	n := 0
	for _, nr := range ims.Names(site) {
		if nr.Address == "" {
			continue
		}
		n++
		typ := "A"
		if a, err := netip.ParseAddr(nr.Address); err == nil && a.Is6() {
			typ = "AAAA"
		}
		var ans []string
		var lerr error
		for try := range 5 {
			ans, lerr = lk(ctx, "", nr.Name, typ)
			if lerr == nil && slices.ContainsFunc(ans, func(a string) bool { return sameAddr(a, nr.Address) }) {
				lerr = nil
				break
			}
			if lerr == nil {
				lerr = fmt.Errorf("answered %s", strings.Join(ans, ", "))
			}
			if try < 4 {
				m.sleep(2 * time.Second)
			}
		}
		if lerr != nil {
			bad = append(bad, fmt.Sprintf("%s (want %s): %v", nr.Name, nr.Address, lerr))
		}
	}
	if len(bad) > 0 {
		return fmt.Errorf("%d of %d names do not resolve as defined: %s", len(bad), n, strings.Join(bad, "; "))
	}
	detail(fmt.Sprintf("all %d names resolve to the addresses EasyIMS defines", n))
	return nil
}

// publishStep tells the core the new mode (a forced push) and, for the
// handover, asks both name servers once more through the core.
func (m *Manager) publishStep(mode string) jobs.Step {
	return jobs.Step{Name: StepTell, Do: func(sc *jobs.StepContext) error {
		c, _, err := m.Link.Client(sc)
		if err != nil {
			return err
		}
		defer m.Link.Done(c)
		last, _, err := m.Pub.Sync(sc, c, c.Answered, nil, true)
		if err != nil {
			return err
		}
		if !last.Stored || last.Mode != mode {
			return fmt.Errorf("the core did not store mode %s", mode)
		}
		sc.Detail(fmt.Sprintf("the core stored %d records with mode %s", last.Records, mode))
		return nil
	}}
}

// doneHook records the end of the job; after a failure it checks that the
// previous DNS answers and tells the core the mode is back.
func (m *Manager) doneHook(action string) func(ctx context.Context, j *jobs.Job) {
	return func(ctx context.Context, j *jobs.Job) {
		defer m.release()
		r := m.Last(ctx)
		r.Action, r.JobID = action, j.ID
		t := m.now()
		r.FinishedAt = &t
		if j.Status == jobs.StatusSucceeded {
			r.Phase, r.Error, r.Rollback = PhaseDone, "", nil
			m.setLast(ctx, r)
			return
		}
		r.Phase, r.Error = PhaseFailed, j.Error
		if j.Status == jobs.StatusRolledBack {
			r.Phase = PhaseRolledBack
		}
		rb := &HandoverRollback{CheckedAt: t}
		lk, label := pick(m.Local, LocalLookup), "the local BIND"
		if action == ActionRevert {
			lk, label = pick(m.System, SystemLookup), "EasyDNS (through the local BIND cache)"
		}
		var msg string
		err := m.checkNames(ctx, lk, func(s string) { msg = s })
		if err != nil {
			rb.Detail = "After the rollback " + label + " does not answer as defined: " + err.Error()
		} else {
			rb.OK, rb.Detail = true, "After the rollback "+label+" answers: "+msg
		}
		r.Rollback = rb
		m.setLast(ctx, r)
		if c, _, err := m.Link.Client(ctx); err == nil {
			_, _, _ = m.Pub.Sync(ctx, c, c.Answered, nil, true)
			m.Link.Done(c)
		}
	}
}
