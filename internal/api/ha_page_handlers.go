package api

// The High availability page: settings, actions, pairing and history. The
// pairing and the per-node operations run in the agent (as root, through
// internal/hapair); the API checks permissions, audits each step and
// relays. The joining node's peer endpoints are public: they are
// authenticated by the one-time join code (internal/hajoin) and rate
// limited per source address.

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"golang.org/x/time/rate"

	"github.com/Easy5GCore/EasyCore-HA/ha"
	"github.com/Easy5GCore/EasyCore-HA/hanode"
	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/hafiles"
	"github.com/paulmataruso/easyims/internal/hajoin"
	"github.com/paulmataruso/easyims/internal/hanet"
	_ "github.com/paulmataruso/easyims/internal/haprod" // the HA module's EasyIMS names
)

// HATimer is one of the controller's fixed timers.
type HATimer struct {
	Key     string  `json:"key" doc:"The timer's name in the controller"`
	Label   string  `json:"label"`
	Seconds float64 `json:"seconds"`
	Meaning string  `json:"meaning" doc:"What the timer does"`
	Why     string  `json:"why" doc:"Why it is fixed (the safety argument it is part of)"`
}

// HAFile is a file the pairing or the controller writes, and who owns it.
type HAFile struct {
	Path  string `json:"path"`
	Owner string `json:"owner" enum:"controller,pairing,shared,filesync" doc:"filesync: copied from the active node to the standby by the file sync; controller: only the HA controller writes it (hand edits are put back); pairing: written by adopt/join, change it with the page or the CLI; shared: hand edits win as for every file, except the lines named in note"`
	Note  string `json:"note"`
}

// HAHeartbeatPath is one heartbeat path.
type HAHeartbeatPath struct {
	ID        string `json:"id" enum:"link,management"`
	Label     string `json:"label"`
	Interface string `json:"interface"`
	Local     string `json:"local"`
	Peer      string `json:"peer"`
	Port      int    `json:"port"`
	Note      string `json:"note"`
}

// HASettingsBody is GET /ha/settings.
type HASettingsBody struct {
	Paired bool                `json:"paired"`
	Node   agentapi.HANode     `json:"node" doc:"This node's identity file (node.yaml) and the host's interfaces"`
	Peer   HAPeerSettings      `json:"peer_reported" doc:"The peer's settings as its heartbeats report them"`
	Model  HAModelBFD          `json:"routing_bfd" doc:"The routing settings' BFD for the transit interface (Network > Routing)"`
	Paths  []HAHeartbeatPath   `json:"heartbeat_paths"`
	Pair   HAPairLink          `json:"pair_link"`
	Timers []HATimer           `json:"timers"`
	Files  []HAFile            `json:"files"`
	Alerts HAAlertDelivery     `json:"alert_delivery"`
	Notes  map[string][]string `json:"notes,omitempty" doc:"Remarks per field (why a value is read-only)"`
}

// HAPeerSettings are the peer's reported settings.
type HAPeerSettings struct {
	Known       bool   `json:"known" doc:"False when the peer is not heard or runs a version that does not report them"`
	UpstreamRID string `json:"upstream_rid"`
	TransitBFD  bool   `json:"transit_bfd"`
}

// HAModelBFD is the routing settings' BFD on the transit interface.
type HAModelBFD struct {
	Interface  string `json:"interface"`
	OSPF       bool   `json:"ospf" doc:"OSPF runs on the transit interface"`
	Enabled    bool   `json:"enabled" doc:"BFD is on for OSPF on the transit interface in the routing settings"`
	RxMs       int    `json:"rx_ms"`
	TxMs       int    `json:"tx_ms"`
	Multiplier int    `json:"multiplier"`
	Effective  bool   `json:"effective" doc:"BFD runs on this node: the routing setting and transit_bfd are both on"`
}

// HAPairLink is the encrypted pair link.
type HAPairLink struct {
	Interface string `json:"interface"`
	Port      int    `json:"port" doc:"WireGuard's UDP port, on the transit network"`
	Local     string `json:"local"`
	Peer      string `json:"peer"`
	Carries   string `json:"carries"`
}

// HAAlertDelivery says where the controller's alerts go.
type HAAlertDelivery struct {
	Channels []string `json:"channels" doc:"Notification channels of this product that carry HA alerts"`
	Where    []string `json:"where" doc:"Where the alerts can be read"`
}

// haTimers are the controller's production timers with their reasons.
func haTimers() []HATimer {
	t := ha.DefaultTimers()
	row := func(key, label string, d time.Duration, meaning, why string) HATimer {
		return HATimer{Key: key, Label: label, Seconds: d.Seconds(), Meaning: meaning, Why: why}
	}
	return []HATimer{
		row("heartbeat", "Heartbeat interval", t.Heartbeat, "Each node sends a heartbeat on both paths this often.", "A trigger only: safety comes from the OSPF walk, so the interval is tuned for detection, not for the decision."),
		row("peer_lost", "Peer lost", t.PeerLost, "No valid heartbeat on either path for this long: the peer counts as lost (one trigger of a takeover).", "Ten heartbeats: a lost datagram or a short stall never looks like a dead peer."),
		row("confirm", "Confirmation", t.Confirm, "Eligibility, exclusivity and a trigger must hold together this long before a node promotes.", "Spans one FRR re-origination (5 s) plus the upstream router's minimum LSA arrival (1 s): a stale reading cannot confirm."),
		row("peer_detached", "Peer not routed", t.PeerDetached, "The peer not a routed holder this long, while this node is attached: the peer is gone.", "Longer than an OSPF re-adjacency after an ospfd restart (10-20 s)."),
		row("iso_demote", "Isolated active", t.IsoDemote, "An active node not attached this long, while the peer is attached: it stops its services.", "The same re-adjacency margin: a router hiccup never stops the IMS."),
		row("startup_grace_a", "Start-up wait, node a", t.StartupGraceA, "After a start, node a waits this long from its own attach for a peer it has not heard.", "Lets the node that was active come back first after both start together."),
		row("startup_grace_b", "Start-up wait, node b", t.StartupGraceB, "The same for node b.", "Staggered after node a's, so the two never promote at once after a joint start."),
		row("data_grace", "Data grace", t.DataGrace, "A standby waits this long for replication to catch up with a peer that no longer holds before it promotes anyway (with an alert).", "Availability over the last seconds of data once the old active has stopped serving."),
		row("unit_fail", "Unit failure", t.UnitFail, "A critical check (unit, write probe) failing this long counts as unhealthy.", "Longer than a unit's normal restart, so a restart never moves the IMS."),
		row("flap_hold", "Flap hold", t.FlapHold, "A node that gave the IMS up for its health does not get it back within this time.", "Stops a sick pair from bouncing the IMS between the nodes."),
		row("liveness", "Liveness", t.Liveness, "Both nodes alive and neither holding this long: the first-ranked node promotes.", "Ends a state with no active node without racing the other node."),
		row("own_cost", "Own cost critical", t.OwnCostCritical, "The active node's router-LSA not carrying every service address at 60000 - term this long is critical.", "FRR re-originates within 5 s; the margin covers a slow reload."),
		row("degraded", "Pair degraded", t.Degraded, "No standby that could take over for this long raises the pair degraded alert.", "Long enough to ignore a switchover or a restart of the standby."),
		row("maint_long", "Maintenance alert", t.MaintLong, "Maintenance on this long raises an alert.", "Maintenance turns automatic failover off: it should not be forgotten."),
		row("reconcile", "Reconcile", t.Reconcile, "The controller re-applies the role (addresses, cost, databases) this often.", "Puts back what a hand edit or a restart changed."),
		row("promotion", "Promotion deadline", t.Promotion, "A promotion past this is abandoned for a kill.", "The watchdogs catch a controller that cannot enforce it."),
		row("release", "Release deadline", t.Release, "A release past this is abandoned for a kill.", "As for the promotion."),
		row("kill", "Kill deadline", t.Kill, "A kill past this reboots the host (sysrq).", "A node that cannot drop the service addresses must not keep them."),
		row("unit_watchdog", "Unit watchdog", 10*time.Second, "systemd restarts a controller that stops feeding it (WatchdogSec).", "A hung controller is replaced in about 15 s and resumes its role."),
		row("softdog", "Softdog margin", 45*time.Second, "The host reboots when no controller feeds the softdog for this long.", "The last resort when the controller cannot even be restarted."),
	}
}

func haFiles() []HAFile {
	files := []HAFile{
		{Path: "/etc/easyims/node.yaml", Owner: "pairing", Note: "This node's identity. Change the upstream router and transit BFD here on this page (or ha set-upstream / ha transit-bfd); the addresses are fixed once paired."},
		{Path: "/etc/easyims/ha/", Owner: "pairing", Note: "The pair key and the replication passwords (root only, never shown)."},
		{Path: "/var/lib/easyims/ha/rekey/state.json", Owner: "pairing", Note: "Only while a pair link key rotation runs (root only, never shown): the staged and the old keys, kept until the other node confirmed the new link, then shredded."},
		{Path: "/etc/frr/frr.conf", Owner: "shared", Note: "Hand edits win, except the `ip ospf cost` lines of the service addresses: the controller puts 60000 - term back and logs it."},
		{Path: "/run/easyims/ha/", Owner: "controller", Note: "The active marker, the applied role, the published status and the file sync's last pass (gone at reboot: a node always boots as standby)."},
		{Path: "/run/systemd/network/*.network.d/ha.conf", Owner: "controller", Note: "The service addresses on the active node only."},
		{Path: "nftables table inet easyims-ha-guard", Owner: "controller", Note: "The egress guard on every node that is not active; the product's firewall never touches it."},
		{Path: "/etc/systemd/system/*.service.d/" + hanet.DropInName, Owner: "pairing", Note: "Ties the IMS services to " + hanode.ActiveTarget + "; rewritten by every deployment."},
		{Path: "/etc/modules-load.d, /etc/modprobe.d easyims-ha-softdog.conf", Owner: "pairing", Note: "The softdog and its 45 s margin."},
		{Path: "/etc/apt/apt.conf.d/51easyims-ha-no-auto-upgrade", Owner: "pairing", Note: "Keeps unattended-upgrades away from the packages the pair upgrades itself."},
	}
	// What the standby copies from the active every pass (hafiles).
	for _, p := range hafiles.Paths {
		files = append(files, HAFile{Path: p, Owner: "filesync", Note: "Copied from the active node to the standby every pass (a file missing on the active is left alone)."})
	}
	for _, p := range hafiles.Trees {
		files = append(files, HAFile{Path: p + "/", Owner: "filesync", Note: "A directory tree the standby mirrors; what vanished on the active goes to " + hafiles.TrashDir + " for 30 days."})
	}
	return files
}

// HAEvent is one entry of the HA history.
type HAEvent struct {
	At     time.Time       `json:"at"`
	Kind   string          `json:"kind" enum:"role,alert,alert_cleared,action" doc:"role: a role change of this node; alert / alert_cleared: a controller alert raised or cleared; action: an HA action from the audit log"`
	Level  string          `json:"level" enum:"info,warning,critical"`
	Title  string          `json:"title"`
	Detail string          `json:"detail,omitempty"`
	Key    string          `json:"key,omitempty" doc:"The alert's key"`
	Actor  string          `json:"actor,omitempty"`
	Result string          `json:"result,omitempty"`
	Data   json.RawMessage `json:"data,omitempty" doc:"The audit record's details"`
}

// HAEventsBody is GET /ha/events.
type HAEventsBody struct {
	Events []HAEvent `json:"events"`
	// Journal is false when the controller's journal could not be read
	// (only the audit log's actions are listed).
	Journal bool   `json:"journal"`
	Detail  string `json:"detail,omitempty"`
}

// HALocal is this node, for the pairing wizard.
type HALocal struct {
	Paired       bool                  `json:"paired"`
	Node         string                `json:"node,omitempty"`
	Hostname     string                `json:"hostname"`
	Management   string                `json:"management" doc:"The address this page was opened at (the wizard's default for this node's management address)"`
	Fingerprint  string                `json:"fingerprint" doc:"SHA-256 fingerprint of this node's HTTPS certificate"`
	WireGuardKey string                `json:"wireguard_public_key,omitempty"`
	Interfaces   []agentapi.HAHostLink `json:"interfaces"`
	Identity     agentapi.HANode       `json:"identity"`
}

// HAPairingBody is GET /ha/pairing.
type HAPairingBody struct {
	Local   HALocal                 `json:"local"`
	Offer   *agentapi.HAOffer       `json:"offer,omitempty"`
	Join    *hajoin.Progress        `json:"join,omitempty"`
	Session *agentapi.HAPairSession `json:"session,omitempty"`
}

// HAPairStartInput starts a pairing session.
type HAPairStartInput struct {
	Mode        string              `json:"mode" enum:"pair,replace" doc:"pair: make a pair from this single node (it becomes node a); replace: this active node pairs with the replacement of its failed peer"`
	PeerAddress string              `json:"peer_address" maxLength:"64" example:"198.51.100.11" doc:"The joining node's management IPv4 address as its page shows it (no port: the agent uses this product's web UI port; the certificate probe's refusals apply)"`
	Fingerprint string              `json:"fingerprint" maxLength:"128" doc:"The SHA-256 fingerprint the joining node's page shows, as confirmed by the operator"`
	Code        string              `json:"code" maxLength:"40" doc:"The joining node's one-time join code"`
	UpstreamRID string              `json:"upstream_rid" required:"false" doc:"pair: the upstream router's OSPF router ID"`
	Own         agentapi.HAIdentity `json:"own" required:"false" doc:"pair: this node's management, transit, loopback and link addresses"`
	Peer        agentapi.HAIdentity `json:"peer" required:"false" doc:"pair: the joining node's management, transit, loopback and link addresses"`
}

// HAForceInput is POST /ha/force.
type HAForceInput struct {
	Action          string `json:"action" enum:"release" doc:"release: this active node gives the IMS up now, with no successor needed (a forced promotion runs on the node to promote, as root: it has no web UI while it is not active)"`
	Confirm         string `json:"confirm" maxLength:"64" doc:"The typed confirmation: \"release node <this node's id>\""`
	OverrideRouting bool   `json:"override_routing,omitempty" required:"false" doc:"Never for a release"`
}

// HADissolveInput is POST /ha/dissolve.
type HADissolveInput struct {
	DryRun  bool   `json:"dry_run" doc:"List the steps only"`
	Confirm string `json:"confirm,omitempty" required:"false" maxLength:"64" doc:"Without dry_run: the typed confirmation \"dissolve the pair\""`
}

// HARekeyInput is POST /ha/rekey.
type HARekeyInput struct {
	Node   string `json:"node,omitempty" required:"false" enum:"both,this,peer" default:"both" doc:"Whose WireGuard key is replaced: both nodes (default), this node only, or the other node only"`
	DryRun bool   `json:"dry_run" required:"false" doc:"List the steps only: nothing is changed and the other node is not contacted"`
}

// HAUpstreamInput is PUT /ha/settings/upstream.
type HAUpstreamInput struct {
	UpstreamRID string `json:"upstream_rid" maxLength:"15" example:"198.51.100.1" doc:"The upstream router's OSPF router ID (IPv4); the walk from this node must reach it"`
	DryRun      bool   `json:"dry_run" required:"false"`
}

// HATransitBFDInput is PUT /ha/settings/transit-bfd.
type HATransitBFDInput struct {
	Enabled bool `json:"enabled" doc:"OSPF BFD on this node's transit interface (the routing settings' BFD must be on too)"`
	DryRun  bool `json:"dry_run" required:"false"`
}

// HAArchivesBody is GET /ha/archives.
type HAArchivesBody struct {
	Archives []agentapi.HAArchive `json:"archives"`
}

// haAgentErr maps an agent error to the API's.
func haAgentErr(err error) error {
	var re *agentapi.RemoteError
	if errors.As(err, &re) && re.Status >= 400 && re.Status < 600 {
		return huma.NewError(re.Status, re.Msg)
	}
	if err != nil {
		return huma.Error503ServiceUnavailable(err.Error())
	}
	return nil
}

// limiterSet rate-limits by key: a burst of 10, then one every 6 s (10 a
// minute). Above 1000 keys it starts over.
type limiterSet struct {
	sync.Mutex
	m map[string]*rate.Limiter
}

func (ls *limiterSet) allow(key string) bool {
	ls.Lock()
	defer ls.Unlock()
	l, ok := ls.m[key]
	if !ok {
		if len(ls.m) > 1000 {
			ls.m = map[string]*rate.Limiter{}
		}
		l = rate.NewLimiter(rate.Every(6*time.Second), 10)
		ls.m[key] = l
	}
	return l.Allow()
}

// peerLimiter rate-limits the public peer endpoints per source address.
var peerLimiter = &limiterSet{m: map[string]*rate.Limiter{}}

func peerAllowed(src string) bool { return peerLimiter.allow(src) }

// probeLimiter rate-limits the certificate probe per sign-in session (or
// API token).
var probeLimiter = &limiterSet{m: map[string]*rate.Limiter{}}

// probeKey is the caller's session: the session hash, or the API token.
func probeKey(p *auth.Principal) string {
	if p.Via == "token" {
		return fmt.Sprintf("token:%d:%s", p.UserID, p.Username)
	}
	if len(p.SessionHash) > 0 {
		return "session:" + hex.EncodeToString(p.SessionHash)
	}
	return fmt.Sprintf("user:%d", p.UserID)
}

func splitHostPort(hp string) (string, string) {
	h, p, err := net.SplitHostPort(hp)
	if err != nil {
		return hp, "443"
	}
	return h, p
}

func (s *Server) haNodeID() string {
	return s.d.HA.Role().Node
}

func (s *Server) registerHAPage() {
	tags := []string{"high-availability"}
	type progressOut struct{ Body hajoin.Progress }
	type resultOut struct{ Body HASwitchoverResult }
	agent := func() (*agentapi.Client, error) {
		if s.d.Agent == nil {
			return nil, huma.Error503ServiceUnavailable("the agent is not available")
		}
		return s.d.Agent, nil
	}
	audited := func(ctx context.Context, action string, err error, d map[string]any) {
		s.auditWrite(ctx, audit.Entry{Action: action, TargetType: "ha", Result: resultOf(err), Error: errText(err), Details: d})
	}

	// ---------------------------------------------------------------- settings
	type settingsOut struct{ Body HASettingsBody }
	huma.Register(s.api, huma.Operation{OperationID: "getHASettings", Method: http.MethodGet, Path: "/ha/settings", Tags: tags,
		Summary: "This node's HA settings, the peer's reported ones and the fixed timers",
		Description: "The node identity (node.yaml: the four addresses of each node, the upstream router, transit BFD), the peer's upstream router and transit BFD from its heartbeats, " +
			"the routing settings' BFD on the transit interface, the heartbeat paths and the pair link, the controller's fixed timers with why they are fixed, and the files HA owns. Needs ha.read."},
		func(ctx context.Context, _ *struct{}) (*settingsOut, error) {
			if _, err := require(ctx, auth.PermHARead); err != nil {
				return nil, err
			}
			a, err := agent()
			if err != nil {
				return nil, err
			}
			n, err := a.HANode(ctx)
			if err != nil {
				return nil, haAgentErr(err)
			}
			b := HASettingsBody{Paired: n.Paired, Node: *n, Timers: haTimers(), Files: haFiles(),
				Alerts: HAAlertDelivery{Channels: []string{}, Where: []string{
					"this page (Overview and History) and the standby page",
					"the controller's journal: journalctl -u easyims-ha (each alert is logged when it is raised and cleared)",
					"easyims-agent ha status on either node",
				}},
				Notes: map[string][]string{
					"identity":    {"The addresses are fixed once the pair is made: changing one would change the identity hash, and neither node would take over from the other. To change them, dissolve the pair and make it again."},
					"upstream":    {"Both nodes must carry the same upstream router: until they do, neither takes over from the other. Set it on the standby first (easyims-agent ha set-upstream as root there: it has no web UI while it is standby), then here, with maintenance on."},
					"transit_bfd": {"Per node: set it here for this node, and on the other node once it is active (or with easyims-agent ha transit-bfd there). Turn it on only after measuring that the hosts never stall longer than BFD's detection time."},
				}}
			b.Pair = HAPairLink{Interface: "ha0", Port: 51844, Local: n.Self.Link, Peer: n.Peer.Link,
				Carries: "heartbeats (path 1), MariaDB replication, the standby's file sync; WireGuard over the transit network, authenticated with each node's key"}
			b.Paths = []HAHeartbeatPath{
				{ID: "link", Label: "Pair link", Interface: "ha0", Local: n.Self.Link, Peer: n.Peer.Link, Port: ha.HeartbeatPort, Note: "Inside the encrypted pair link, over the transit network."},
				{ID: "management", Label: "Management", Interface: "management", Local: n.Self.Management, Peer: n.Peer.Management, Port: ha.HeartbeatPort, Note: "Between the management addresses: a second path that does not share the transit network."},
			}
			if st, _, err := s.d.HA.Status(ctx); err == nil && st.Peer.Upstream != "" {
				b.Peer = HAPeerSettings{Known: true, UpstreamRID: st.Peer.Upstream, TransitBFD: st.Peer.TransitBFD}
			}
			b.Model.Interface = n.TransitInterface
			if s.d.Network != nil && n.TransitInterface != "" {
				if m, err := s.d.Network.Current(ctx); err == nil && m.Routing != nil {
					bp := m.Routing.BFD
					b.Model.RxMs, b.Model.TxMs, b.Model.Multiplier = or0(bp.RxMs, 300), or0(bp.TxMs, 300), or0(bp.Multiplier, 3)
					for _, t := range m.Routing.Transits {
						if t.Interface == n.TransitInterface && t.OSPF != nil {
							b.Model.OSPF, b.Model.Enabled = true, t.OSPF.BFD
						}
					}
				}
			}
			b.Model.Effective = b.Model.Enabled && n.TransitBFD
			return &settingsOut{Body: b}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "setHAUpstream", Method: http.MethodPut, Path: "/ha/settings/upstream", Tags: tags,
		Summary: "Set this node's upstream router",
		Description: "Runs easyims-agent ha set-upstream on this node: refuses a router the walk from this node's router-LSA does not reach, writes node.yaml and restarts the controller (it resumes its role). " +
			"Both nodes must carry the same value. dry_run lists the steps only. Audited as ha.settings.upstream. Needs ha.write."},
		func(ctx context.Context, in *struct{ Body HAUpstreamInput }) (*progressOut, error) {
			if _, err := require(ctx, auth.PermHAWrite); err != nil {
				return nil, err
			}
			a, err := agent()
			if err != nil {
				return nil, err
			}
			p, err := a.HASetUpstream(ctx, agentapi.HAUpstreamRequest{UpstreamRID: in.Body.UpstreamRID, DryRun: in.Body.DryRun})
			if !in.Body.DryRun {
				d := map[string]any{"upstream_rid": in.Body.UpstreamRID}
				if p != nil && err == nil && p.State == hajoin.StateFailed {
					err = errors.New(p.Error)
				}
				audited(ctx, "ha.settings.upstream", err, d)
			}
			if err != nil && (p == nil || p.State == "") {
				return nil, haAgentErr(err)
			}
			return &progressOut{Body: *p}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "setHATransitBFD", Method: http.MethodPut, Path: "/ha/settings/transit-bfd", Tags: tags,
		Summary: "Turn OSPF BFD on the transit interface on or off for this node",
		Description: "Writes transit_bfd in node.yaml and restarts the controller, which renders frr.conf again. BFD runs only when the routing settings' BFD is on as well. " +
			"Set it on both nodes. Audited as ha.settings.transit_bfd. Needs ha.write."},
		func(ctx context.Context, in *struct{ Body HATransitBFDInput }) (*progressOut, error) {
			if _, err := require(ctx, auth.PermHAWrite); err != nil {
				return nil, err
			}
			a, err := agent()
			if err != nil {
				return nil, err
			}
			p, err := a.HASetTransitBFD(ctx, agentapi.HATransitBFDRequest{Enabled: in.Body.Enabled, DryRun: in.Body.DryRun})
			if !in.Body.DryRun {
				if p != nil && err == nil && p.State == hajoin.StateFailed {
					err = errors.New(p.Error)
				}
				audited(ctx, "ha.settings.transit_bfd", err, map[string]any{"enabled": in.Body.Enabled})
			}
			if err != nil && (p == nil || p.State == "") {
				return nil, haAgentErr(err)
			}
			return &progressOut{Body: *p}, nil
		})

	// ---------------------------------------------------------------- actions
	huma.Register(s.api, huma.Operation{OperationID: "reseedHAStandby", Method: http.MethodPost, Path: "/ha/reseed", Tags: tags,
		Summary: "Re-seed the standby's data",
		Description: "Asks the controller to rebuild the standby's databases from the active node: the standby archives its data first (newest three kept, GET /ha/archives), " +
			"then the active node re-seeds it. The standby cannot take over until it is seeded again. Audited as ha.reseed. Needs ha.write."},
		func(ctx context.Context, _ *struct{}) (*resultOut, error) {
			if _, err := require(ctx, auth.PermHAWrite); err != nil {
				return nil, err
			}
			res, err := s.d.HA.Reseed(ctx)
			audited(ctx, "ha.reseed", err, map[string]any{"accepted": res.Accepted, "reason": res.Reason})
			if err != nil {
				return nil, haErr(err)
			}
			return &resultOut{Body: HASwitchoverResult{Accepted: res.Accepted, Reason: res.Reason}}, nil
		})

	type archivesOut struct{ Body HAArchivesBody }
	huma.Register(s.api, huma.Operation{OperationID: "listHAArchives", Method: http.MethodGet, Path: "/ha/archives", Tags: tags,
		Summary:     "The data archives this node took before re-seeds",
		Description: "Each archive (" + "/var/lib/easyims/ha/archive/<UTC time>/" + ") holds a dump of each MariaDB database with the reason; the newest three are kept. Needs ha.read."},
		func(ctx context.Context, _ *struct{}) (*archivesOut, error) {
			if _, err := require(ctx, auth.PermHARead); err != nil {
				return nil, err
			}
			a, err := agent()
			if err != nil {
				return nil, err
			}
			as, err := a.HAArchives(ctx)
			if err != nil {
				return nil, haAgentErr(err)
			}
			if as == nil {
				as = []agentapi.HAArchive{}
			}
			return &archivesOut{Body: HAArchivesBody{Archives: as}}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "forceHARelease", Method: http.MethodPost, Path: "/ha/force", Tags: tags,
		Summary: "Force this active node to release the IMS now",
		Description: "The controller gives the IMS up now, even with no standby able to take over: the service stops if none does. Needs the typed confirmation " +
			"\"release node <id>\". A forced promotion is not offered here: the node to promote has no web UI while it is not active (run easyims-agent ha promote --force there). " +
			"Audited as ha.force_release; the controller logs it with the caller. Needs ha.write (admin role only)."},
		func(ctx context.Context, in *struct{ Body HAForceInput }) (*resultOut, error) {
			if _, err := require(ctx, auth.PermHAWrite); err != nil {
				return nil, err
			}
			want := "release node " + s.haNodeID()
			if in.Body.Action != "release" || in.Body.OverrideRouting {
				return nil, huma.Error422UnprocessableEntity("only a forced release is offered through the API")
			}
			if strings.TrimSpace(strings.ToLower(in.Body.Confirm)) != want {
				return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("type %q to confirm", want))
			}
			a, err := agent()
			if err != nil {
				return nil, err
			}
			res, err := a.HAForce(ctx, agentapi.HAForceRequest{Kind: "release"})
			d := map[string]any{}
			if res != nil {
				d["accepted"], d["reason"] = res.Accepted, res.Reason
			}
			audited(ctx, "ha.force_release", err, d)
			if err != nil {
				return nil, haAgentErr(err)
			}
			return &resultOut{Body: HASwitchoverResult{Accepted: res.Accepted, Reason: res.Reason}}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "dissolveHAPair", Method: http.MethodPost, Path: "/ha/dissolve", Tags: tags,
		Summary: "Dissolve the pair: this active node stays as a single node",
		Description: "Runs easyims-agent ha dissolve: only on the active node while the peer is silent and announces nothing (power it off first). The controller stops, the identity and keys move aside, " +
			"the HA units and the pair link go, and the plan in force is redeployed as a single node (the web UI restarts). dry_run lists the steps; a real run needs the confirmation \"dissolve the pair\" and runs in the background (GET /ha/operation). " +
			"Audited as ha.dissolve. Needs ha.write."},
		func(ctx context.Context, in *struct{ Body HADissolveInput }) (*progressOut, error) {
			if _, err := require(ctx, auth.PermHAWrite); err != nil {
				return nil, err
			}
			if !in.Body.DryRun && strings.TrimSpace(strings.ToLower(in.Body.Confirm)) != "dissolve the pair" {
				return nil, huma.Error422UnprocessableEntity(`type "dissolve the pair" to confirm`)
			}
			a, err := agent()
			if err != nil {
				return nil, err
			}
			p, err := a.HADissolve(ctx, agentapi.HADryRun{DryRun: in.Body.DryRun})
			if !in.Body.DryRun {
				audited(ctx, "ha.dissolve", err, nil)
			}
			if err != nil {
				return nil, haAgentErr(err)
			}
			return &progressOut{Body: *p}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "rekeyHAPairLink", Method: http.MethodPost, Path: "/ha/rekey", Tags: tags,
		Summary: "Rotate the pair link's WireGuard keys",
		Description: "Runs easyims-agent ha rekey on this node, either role: new keys are made and staged on both nodes, the public keys are exchanged over the management network " +
			"(each message carries a proof made with the pair key), then both nodes switch together and the pair link ha0 is made again. ha0 is down for about 2 to 5 seconds; the management heartbeat keeps the pair up " +
			"(the controller counts the peer lost only when neither heartbeat path hears it for 3 s). The old keys stay on each node until the other confirmed the new link and are put back if it does not. " +
			"Runs in the background (GET /ha/operation); dry_run lists the steps. Audited as ha.rekey (and ha.rekey.finished with the outcome). Needs ha.write."},
		func(ctx context.Context, in *struct{ Body HARekeyInput }) (*progressOut, error) {
			if _, err := require(ctx, auth.PermHAWrite); err != nil {
				return nil, err
			}
			a, err := agent()
			if err != nil {
				return nil, err
			}
			p, err := a.HARekey(ctx, agentapi.HARekeyRequest{Scope: in.Body.Node, DryRun: in.Body.DryRun})
			if !in.Body.DryRun {
				audited(ctx, "ha.rekey", err, map[string]any{"node": in.Body.Node})
			}
			if err != nil {
				return nil, haAgentErr(err)
			}
			return &progressOut{Body: *p}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "finishHALeave", Method: http.MethodPost, Path: "/ha/leave/finish", Tags: tags,
		Summary: "Finish a leave that stopped half-way",
		Description: "Runs easyims-agent ha leave again on a node whose leave stopped after its identity moved aside (the node then serves this API as a single node). " +
			"It goes on from where it stopped and does not ask the other node again; on a node of a pair it is refused (leave from the standby page). Audited as ha.leave. Needs ha.write."},
		func(ctx context.Context, _ *struct{}) (*progressOut, error) {
			if _, err := require(ctx, auth.PermHAWrite); err != nil {
				return nil, err
			}
			if s.d.HA.Role().Paired {
				return nil, huma.Error409Conflict("this node is in a pair: a node that is not active leaves from its standby page")
			}
			a, err := agent()
			if err != nil {
				return nil, err
			}
			p, err := a.HALeave(context.WithoutCancel(ctx), agentapi.HALeaveRequest{})
			if err == nil && p.State != "done" {
				err = errors.New("the leave did not finish: " + p.Error)
			}
			audited(ctx, "ha.leave", err, map[string]any{"finish": true})
			if p == nil {
				return nil, haAgentErr(err)
			}
			return &progressOut{Body: *p}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getHAOperation", Method: http.MethodGet, Path: "/ha/operation", Tags: tags,
		Summary:     "The last HA operation's progress (dissolve, upstream router, transit BFD)",
		Description: "Steps, notes and the result of the last operation the agent ran for this page. Needs ha.read."},
		func(ctx context.Context, _ *struct{}) (*progressOut, error) {
			if _, err := require(ctx, auth.PermHARead); err != nil {
				return nil, err
			}
			a, err := agent()
			if err != nil {
				return nil, err
			}
			p, err := a.HAOperation(ctx)
			if err != nil {
				return nil, haAgentErr(err)
			}
			return &progressOut{Body: *p}, nil
		})

	// ---------------------------------------------------------------- history
	type eventsOut struct{ Body HAEventsBody }
	huma.Register(s.api, huma.Operation{OperationID: "listHAEvents", Method: http.MethodGet, Path: "/ha/events", Tags: tags,
		Summary:     "HA history: role changes, alerts and actions",
		Description: "This node's role changes with their reasons and the controller's alerts raised and cleared (from its journal), and the HA actions of the audit log (ha.*), newest first. Needs ha.read."},
		func(ctx context.Context, in *struct {
			Kind  string `query:"kind" enum:"all,role,alert,action" default:"all" doc:"Only one kind of event"`
			Limit int    `query:"limit" minimum:"1" maximum:"1000" default:"200"`
			Days  int    `query:"days" minimum:"1" maximum:"90" default:"14" doc:"How far back"`
		}) (*eventsOut, error) {
			if _, err := require(ctx, auth.PermHARead); err != nil {
				return nil, err
			}
			return &eventsOut{Body: s.haEvents(ctx, in.Kind, in.Limit, in.Days)}, nil
		})

	// ---------------------------------------------------------------- pairing
	type pairingOut struct{ Body HAPairingBody }
	huma.Register(s.api, huma.Operation{OperationID: "getHAPairing", Method: http.MethodGet, Path: "/ha/pairing", Tags: tags,
		Summary: "The pairing wizard's state on this node",
		Description: "This node (its certificate fingerprint, WireGuard public key, interfaces and identity), the open join code's state on a joining node (never the code), the join's progress, " +
			"and the pairing session on the node the pair is made from (never the code). Needs ha.read."},
		func(ctx context.Context, _ *struct{}) (*pairingOut, error) {
			if _, err := require(ctx, auth.PermHARead); err != nil {
				return nil, err
			}
			a, err := agent()
			if err != nil {
				return nil, err
			}
			n, err := a.HANode(ctx)
			if err != nil {
				return nil, haAgentErr(err)
			}
			pr, err := a.HAPairing(ctx)
			if err != nil {
				return nil, haAgentErr(err)
			}
			host, _ := splitHostPort(requestHost(ctx))
			loc := HALocal{Paired: n.Paired, Node: n.Self.ID, Hostname: n.Hostname, Management: host, WireGuardKey: n.WireGuardKey,
				Interfaces: n.Interfaces, Identity: *n}
			if s.d.TLS != nil {
				if ci, err := s.d.TLS.Info(); err == nil {
					loc.Fingerprint = ci.Fingerprint
				}
			}
			return &pairingOut{Body: HAPairingBody{Local: loc, Offer: pr.Offer, Join: pr.Join, Session: pr.Session}}, nil
		})

	type offerOut struct{ Body agentapi.HAOffer }
	huma.Register(s.api, huma.Operation{OperationID: "createHAJoinCode", Method: http.MethodPost, Path: "/ha/pairing/offer", Tags: tags,
		Summary: "Make a one-time join code on the node that joins (node b)",
		Description: "Makes this node's WireGuard key and a join code valid 15 minutes, used once and burnt after five wrong attempts. The answer shows the code once, with this node's " +
			"certificate fingerprint and WireGuard public key: enter the code on the node the pair is made from and confirm the fingerprint there. A new code replaces an open one. " +
			"Refused on a node that is already paired. Audited as ha.pairing.offer. Needs ha.write."},
		func(ctx context.Context, _ *struct{}) (*offerOut, error) {
			if _, err := require(ctx, auth.PermHAWrite); err != nil {
				return nil, err
			}
			if s.d.TLS == nil {
				return nil, huma.Error409Conflict("this node serves no HTTPS certificate: pairing from the web UI needs one (use the CLI)")
			}
			ci, err := s.d.TLS.Info()
			if err != nil {
				return nil, huma.Error409Conflict("this node's certificate: " + err.Error())
			}
			a, err := agent()
			if err != nil {
				return nil, err
			}
			host, _ := splitHostPort(requestHost(ctx))
			o, err := a.HAOfferCreate(ctx, agentapi.HAOfferRequest{Fingerprint: ci.Fingerprint, Management: host})
			d := map[string]any{}
			if o != nil && err == nil {
				d["expires"], d["fingerprint"] = o.Expires, o.Fingerprint
			}
			audited(ctx, "ha.pairing.offer", err, d)
			if err != nil {
				return nil, haAgentErr(err)
			}
			return &offerOut{Body: *o}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "cancelHAJoinCode", Method: http.MethodDelete, Path: "/ha/pairing/offer", Tags: tags,
		Summary:     "Cancel the open join code",
		Description: "The code stops working at once. Refused while the join runs. Audited as ha.pairing.offer_cancel. Needs ha.write."},
		func(ctx context.Context, _ *struct{}) (*struct{}, error) {
			if _, err := require(ctx, auth.PermHAWrite); err != nil {
				return nil, err
			}
			a, err := agent()
			if err != nil {
				return nil, err
			}
			err = a.HAOfferCancel(ctx)
			audited(ctx, "ha.pairing.offer_cancel", err, nil)
			return nil, haAgentErr(err)
		})

	type certOut struct{ Body hajoin.CertSummary }
	huma.Register(s.api, huma.Operation{OperationID: "getHAPeerCertificate", Method: http.MethodGet, Path: "/ha/pairing/peer-certificate", Tags: tags,
		Summary: "Read the joining node's HTTPS certificate fingerprint",
		Description: "The agent connects to the address on this product's web UI port (the caller cannot choose another), runs the TLS handshake only, without trusting the certificate, " +
			"sends nothing after it and returns the leaf certificate's SHA-256 fingerprint and subject, for the operator to compare with the joining node's page before anything is sent. " +
			"5 s timeout. Refused (400): anything but an IPv4 address; loopback, link-local, multicast, unspecified and broadcast addresses; this node's own addresses and the IMS's service addresses. " +
			"10 probes a minute per session (429). Every probe is audited as ha.pairing.peer_certificate with its target. Needs ha.write."},
		func(ctx context.Context, in *struct {
			Address string `query:"address" maxLength:"64" required:"true" doc:"The joining node's management IPv4 address (no port: the port is this product's web UI port)"`
		}) (*certOut, error) {
			p, err := require(ctx, auth.PermHAWrite)
			if err != nil {
				return nil, err
			}
			details := map[string]any{"target": in.Address}
			if !probeLimiter.allow(probeKey(p)) {
				err := huma.Error429TooManyRequests("too many certificate probes from this session; wait a minute")
				audited(ctx, "ha.pairing.peer_certificate", err, details)
				return nil, err
			}
			a, err := agent()
			if err != nil {
				audited(ctx, "ha.pairing.peer_certificate", err, details)
				return nil, err
			}
			c, err := a.HAPeerCertificate(ctx, in.Address)
			if c != nil && c.Target != "" {
				details["target"] = c.Target
			}
			if err == nil {
				details["fingerprint"] = c.Fingerprint
			}
			audited(ctx, "ha.pairing.peer_certificate", err, details)
			if err != nil {
				return nil, haAgentErr(err)
			}
			return &certOut{Body: c.CertSummary}, nil
		})

	type sessionOut struct{ Body agentapi.HAPairSession }
	huma.Register(s.api, huma.Operation{OperationID: "startHAPairing", Method: http.MethodPost, Path: "/ha/pairing/session", Tags: tags,
		Summary: "Check a pairing: greet the joining node, run the pre-checks and the dry run",
		Description: "Connects to the joining node over HTTPS pinned to the confirmed fingerprint and proves the join code (the code itself is never sent), then runs the pre-checks and " +
			"ha adopt --dry-run (or, mode replace, ha replace --dry-run) and returns the step list. Nothing changes until POST /ha/pairing/session/confirm. Audited as ha.pairing.check. Needs ha.write."},
		func(ctx context.Context, in *struct{ Body HAPairStartInput }) (*sessionOut, error) {
			p, err := require(ctx, auth.PermHAWrite)
			if err != nil {
				return nil, err
			}
			a, err := agent()
			if err != nil {
				return nil, err
			}
			b := in.Body
			sess, err := a.HASessionStart(ctx, agentapi.HAPairRequest{Mode: b.Mode, PeerAddress: b.PeerAddress, Fingerprint: b.Fingerprint, Code: b.Code,
				UpstreamRID: b.UpstreamRID, Own: b.Own, Peer: b.Peer, Actor: p.Username})
			audited(ctx, "ha.pairing.check", err, map[string]any{"mode": b.Mode, "peer": b.PeerAddress, "fingerprint": b.Fingerprint})
			if err != nil {
				return nil, haAgentErr(err)
			}
			return &sessionOut{Body: *sess}, nil
		})

	runSession := func(ctx context.Context, action string, call func(*agentapi.Client, context.Context) (*agentapi.HAPairSession, error)) (*sessionOut, error) {
		if _, err := require(ctx, auth.PermHAWrite); err != nil {
			return nil, err
		}
		a, err := agent()
		if err != nil {
			return nil, err
		}
		sess, err := call(a, ctx)
		audited(ctx, action, err, nil)
		if err != nil {
			return nil, haAgentErr(err)
		}
		return &sessionOut{Body: *sess}, nil
	}
	huma.Register(s.api, huma.Operation{OperationID: "confirmHAPairing", Method: http.MethodPost, Path: "/ha/pairing/session/confirm", Tags: tags,
		Summary: "Run the checked pairing",
		Description: "Runs adopt (or replace) for real, makes the bundle in memory, sends it sealed to the joining node and follows its join. " +
			"This node keeps serving: registrations and calls stay up. Audited as ha.pairing.start. Needs ha.write."},
		func(ctx context.Context, _ *struct{}) (*sessionOut, error) {
			return runSession(ctx, "ha.pairing.start", (*agentapi.Client).HASessionConfirm)
		})
	huma.Register(s.api, huma.Operation{OperationID: "retryHAPairing", Method: http.MethodPost, Path: "/ha/pairing/session/retry", Tags: tags,
		Summary:     "Resume a failed pairing",
		Description: "Goes on from the stage that failed (each step is idempotent); a failed join on the other node is run again there. Audited as ha.pairing.retry. Needs ha.write."},
		func(ctx context.Context, _ *struct{}) (*sessionOut, error) {
			return runSession(ctx, "ha.pairing.retry", (*agentapi.Client).HASessionRetry)
		})

	huma.Register(s.api, huma.Operation{OperationID: "cancelHAPairing", Method: http.MethodDelete, Path: "/ha/pairing/session", Tags: tags,
		Summary:     "Forget a pairing session that is not running",
		Description: "Removes the session and the join code it held. Refused while it runs. Audited as ha.pairing.cancel. Needs ha.write."},
		func(ctx context.Context, _ *struct{}) (*struct{}, error) {
			if _, err := require(ctx, auth.PermHAWrite); err != nil {
				return nil, err
			}
			a, err := agent()
			if err != nil {
				return nil, err
			}
			err = a.HASessionCancel(ctx)
			audited(ctx, "ha.pairing.cancel", err, nil)
			return nil, haAgentErr(err)
		})

	// The joining node's peer endpoints: public, authenticated by the join
	// code, rate limited per source address.
	peer := func(ctx context.Context) error {
		if !peerAllowed(clientIP(ctx)) {
			return huma.Error429TooManyRequests("too many pairing attempts from this address; wait a minute")
		}
		if s.d.Agent == nil {
			return huma.Error503ServiceUnavailable("the agent is not available")
		}
		return nil
	}
	type helloOut struct{ Body hajoin.HelloReply }
	huma.Register(s.api, huma.Operation{OperationID: "haPeerHello", Method: http.MethodPost, Path: "/ha/pairing/peer/hello", Tags: tags,
		Summary: "Pairing, joining node: node a proves the join code (public)",
		Description: "No sign-in: the message carries an HMAC made with a key derived from the join code and this node's certificate fingerprint. Wrong proofs count against the code (burnt at five); " +
			"replays and messages more than two minutes from this node's clock are refused. Rate limited per source address. Audited as ha.pairing.peer_hello."},
		func(ctx context.Context, in *struct{ Body hajoin.Hello }) (*helloOut, error) {
			if err := peer(ctx); err != nil {
				return nil, err
			}
			r, err := s.d.Agent.HAPeerHello(ctx, in.Body)
			audited(ctx, "ha.pairing.peer_hello", err, map[string]any{"from": in.Body.From.Management, "host": in.Body.From.Hostname})
			if err != nil {
				return nil, haAgentErr(err)
			}
			return &helloOut{Body: *r}, nil
		})
	type bundleOut struct{ Body hajoin.BundleReply }
	huma.Register(s.api, huma.Operation{OperationID: "haPeerBundle", Method: http.MethodPost, Path: "/ha/pairing/peer/bundle", Tags: tags,
		Summary: "Pairing, joining node: receive the sealed pair bundle (public)",
		Description: "No sign-in: the bundle is sealed (AES-256-GCM) with a key derived from the join code and must carry a one-time nonce of a hello this node answered. " +
			"Once it opens, the code is used and this node joins the pair as the standby (its API then serves the standby page). Rate limited. Audited as ha.pairing.peer_bundle."},
		func(ctx context.Context, in *struct{ Body hajoin.BundleMsg }) (*bundleOut, error) {
			if err := peer(ctx); err != nil {
				return nil, err
			}
			r, err := s.d.Agent.HAPeerBundle(ctx, in.Body)
			audited(ctx, "ha.pairing.peer_bundle", err, nil)
			if err != nil {
				return nil, haAgentErr(err)
			}
			return &bundleOut{Body: *r}, nil
		})
	huma.Register(s.api, huma.Operation{OperationID: "haPeerRetry", Method: http.MethodPost, Path: "/ha/pairing/peer/retry", Tags: tags,
		Summary:     "Pairing, joining node: run the join again (public)",
		Description: "No sign-in: authenticated with the join code's key, within 24 hours of the bundle. Runs ha join again on the bundle this node holds. Also served by a standby. Rate limited. Audited as ha.pairing.peer_retry."},
		func(ctx context.Context, in *struct{ Body hajoin.Retry }) (*struct{}, error) {
			if err := peer(ctx); err != nil {
				return nil, err
			}
			err := s.d.Agent.HAPeerRetry(ctx, in.Body)
			audited(ctx, "ha.pairing.peer_retry", err, nil)
			return nil, haAgentErr(err)
		})
	type rekeyOut struct{ Body hajoin.RekeyReply }
	huma.Register(s.api, huma.Operation{OperationID: "haPeerRekey", Method: http.MethodPost, Path: "/ha/pairing/peer/rekey", Tags: tags,
		Summary: "Pair link key rotation, other node's message (public)",
		Description: "No sign-in: the other node of the pair sends the steps of a key rotation (prepare, commit, confirm, abort). Each message carries an HMAC made with a key derived from the pair key, " +
			"a time within two minutes of this node's clock and a one-time nonce; a message without a valid proof is refused without a reason, and the reply carries a proof of its own. " +
			"The messages hold public keys only. Rate limited per source address. Audited as ha.pairing.peer_rekey."},
		func(ctx context.Context, in *struct{ Body hajoin.RekeyMsg }) (*rekeyOut, error) {
			if err := peer(ctx); err != nil {
				return nil, err
			}
			r, err := s.d.Agent.HAPeerRekey(ctx, in.Body)
			audited(ctx, "ha.pairing.peer_rekey", err, map[string]any{"op": in.Body.Op})
			if err != nil {
				return nil, haAgentErr(err)
			}
			return &rekeyOut{Body: *r}, nil
		})
	huma.Register(s.api, huma.Operation{OperationID: "haJoinProgress", Method: http.MethodGet, Path: "/ha/pairing/progress", Tags: tags,
		Summary:     "Pairing, joining node: the join's progress (public)",
		Description: "No sign-in: the steps of ha join with their notes (no secret: the commands never print one). Also served by a standby, so node a and the standby page follow the join through the restart into the standby page."},
		func(ctx context.Context, _ *struct{}) (*progressOut, error) {
			if s.d.Agent == nil {
				return nil, huma.Error503ServiceUnavailable("the agent is not available")
			}
			p, err := s.d.Agent.HAJoinProgress(ctx)
			if err != nil {
				return nil, haAgentErr(err)
			}
			return &progressOut{Body: *p}, nil
		})
}

func or0(v, def int) int {
	if v == 0 {
		return def
	}
	return v
}

// ---------------------------------------------------------------- history

var logfmtRe = regexp.MustCompile(`(\w+)=("(?:[^"\\]|\\.)*"|\S*)`)

// parseLogLine reads a controller log line (slog text or JSON) into fields.
func parseLogLine(msg string) map[string]string {
	out := map[string]string{}
	m := strings.TrimSpace(msg)
	if strings.HasPrefix(m, "{") {
		var raw map[string]any
		if json.Unmarshal([]byte(m), &raw) == nil {
			for k, v := range raw {
				out[k] = fmt.Sprint(v)
			}
			return out
		}
	}
	for _, kv := range logfmtRe.FindAllStringSubmatch(m, -1) {
		v := kv[2]
		if uq, err := strconv.Unquote(v); err == nil {
			v = uq
		}
		out[kv[1]] = v
	}
	return out
}

// eventFromLog turns a controller log line into an event (ok false: not
// one).
func eventFromLog(at time.Time, msg string) (HAEvent, bool) {
	f := parseLogLine(msg)
	switch f["msg"] {
	case "role":
		return HAEvent{At: at, Kind: "role", Level: roleLevel(f["to"]), Title: f["from"] + " → " + f["to"], Detail: f["reason"]}, true
	case "alert":
		lvl := f["level"]
		if lvl != "critical" {
			lvl = "warning"
		}
		return HAEvent{At: at, Kind: "alert", Level: lvl, Title: f["text"], Key: f["key"]}, true
	case "alert cleared":
		return HAEvent{At: at, Kind: "alert_cleared", Level: "info", Title: "cleared: " + f["key"], Key: f["key"]}, true
	}
	return HAEvent{}, false
}

func roleLevel(to string) string {
	switch to {
	case string(ha.RoleFault):
		return "critical"
	case string(ha.RolePromoting), string(ha.RoleDemoting):
		return "warning"
	}
	return "info"
}

func (s *Server) haEvents(ctx context.Context, kind string, limit, days int) HAEventsBody {
	if limit <= 0 {
		limit = 200
	}
	if days <= 0 {
		days = 14
	}
	since := time.Now().Add(-time.Duration(days) * 24 * time.Hour)
	out := HAEventsBody{Events: []HAEvent{}}
	if kind != "action" && s.d.Agent != nil {
		q := agentapi.LogQuery{Units: []string{"easyims-ha.service"}, MaxPriority: 7, Since: since, Reverse: true, Limit: limit * 2,
			Match: []string{`(msg=(role|alert|"alert cleared")\b|"msg":"(role|alert|alert cleared)")`}, ScanLimit: 200000, TimeLimit: 5 * time.Second}
		_, err := s.d.Agent.Logs(ctx, q, func(e agentapi.LogEntry) error {
			if ev, ok := eventFromLog(e.TS, e.Message); ok && (kind == "all" || kind == ev.Kind || (kind == "alert" && ev.Kind == "alert_cleared")) {
				out.Events = append(out.Events, ev)
			}
			return nil
		})
		out.Journal = err == nil
		if err != nil {
			out.Detail = "the controller's journal could not be read: " + err.Error()
		}
	}
	if (kind == "all" || kind == "action") && s.d.Audit != nil {
		recs, err := s.d.Audit.List(ctx, audit.Query{Action: "ha.", Since: &since, Limit: limit})
		if err == nil {
			for _, r := range recs {
				lvl := "info"
				if r.Result != "success" && r.Result != "" {
					lvl = "warning"
				}
				out.Events = append(out.Events, HAEvent{At: r.TS, Kind: "action", Level: lvl, Title: r.Action, Detail: r.Error, Actor: r.ActorName, Result: r.Result, Data: r.Details})
			}
		}
	}
	sort.SliceStable(out.Events, func(i, j int) bool { return out.Events[i].At.After(out.Events[j].At) })
	if len(out.Events) > limit {
		out.Events = out.Events[:limit]
	}
	return out
}

// requestHost is the host[:port] the request came to.
func requestHost(ctx context.Context) string {
	ri, _ := ctx.Value(requestInfoKey).(requestInfo)
	return ri.host
}
