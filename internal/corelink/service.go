package corelink

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/paulmataruso/easyims/internal/cluster"
	"github.com/paulmataruso/easyims/internal/secretstore"
	"github.com/paulmataruso/easyims/internal/version"
)

const (
	linkSetting     = "corelink.link"
	instanceSetting = "corelink.instance_id"
	tokenSecret     = "corelink.token"
)

// Scopes the import cares about.
const (
	ScopeRead   = "subscribers.read"
	ScopeKeys   = "subscribers.keys"
	ScopeAccess = "subscribers.ims_access"
)

// Errors of the service.
var (
	ErrNotLinked = errors.New("EasyIMS is not linked to a core")
	ErrPin       = errors.New("the core's certificate authority does not match the pin in the pairing link: this is not the core the link was made for")
)

// Link is the stored link (no token).
type Link struct {
	LinkID      string    `json:"link_id"`
	Base        string    `json:"base_url" doc:"https://host:port of the core's API"`
	CAPEM       string    `json:"-"`
	Pin         string    `json:"pin"`
	CoreID      string    `json:"core_instance_id"`
	CoreVersion string    `json:"core_version,omitempty"`
	CoreUI      string    `json:"core_ui_url,omitempty"`
	Scopes      []string  `json:"scopes"`
	PairedAt    time.Time `json:"paired_at"`
	PairedBy    string    `json:"paired_by"`
	LastContact time.Time `json:"last_contact,omitempty"`
	LastError   string    `json:"last_error,omitempty"`
	// CoreMode and ManifestRevision are from the last manifest refresh.
	CoreMode         string `json:"core_mode,omitempty"`
	ManifestRevision int64  `json:"manifest_revision,omitempty"`
	// Nodes are the core's nodes when it is a high-availability pair (from
	// its manifest's api_nodes); empty: Base is the only address.
	Nodes []LinkNode `json:"nodes,omitempty"`
	// ActiveNode is the node that answered last: tried first.
	ActiveNode string `json:"active_node,omitempty"`
	// CoreNTP is the core's NTP service addresses from the last manifest
	// (this host's preferred time sources unless turned off).
	CoreNTP []string `json:"core_ntp,omitempty"`
}

// Has reports whether the link was granted a scope.
func (l *Link) Has(scope string) bool {
	for _, s := range l.Scopes {
		if s == scope {
			return true
		}
	}
	return false
}

// LinkNode is one node of a high-availability core.
type LinkNode struct {
	Node     string `json:"node"`
	Hostname string `json:"hostname,omitempty"`
	Base     string `json:"base_url"`
	CAPEM    string `json:"ca_pem"`
	Pin      string `json:"pin"`
	// Role is the node's role in the last manifest read.
	Role string `json:"role,omitempty"`
}

// linkNodes turns a manifest's api_nodes into link nodes; nodes that don't
// check are left out (logged by the caller).
func linkNodes(in []CoreAPINode) ([]LinkNode, []error) {
	var out []LinkNode
	var errs []error
	seen := map[string]bool{}
	for _, n := range in {
		if err := CheckAPINode(n); err != nil {
			errs = append(errs, err)
			continue
		}
		if seen[n.Node] {
			errs = append(errs, fmt.Errorf("node %s is listed twice", n.Node))
			continue
		}
		seen[n.Node] = true
		pin, err := Pin([]byte(n.CAPEM))
		if err != nil {
			errs = append(errs, err)
			continue
		}
		out = append(out, LinkNode{Node: n.Node, Hostname: n.Hostname, Base: strings.TrimSuffix(n.URL, "/"), CAPEM: n.CAPEM, Pin: pin, Role: n.Role})
	}
	return out, errs
}

// mergeNodes updates the known nodes from a manifest's. A node the manifest
// leaves out is kept (a newly active node lists its peer only once it has
// read the peer's record); a manifest with none (a single core, or an
// older one) clears them: the paired address alone, as before.
func mergeNodes(old, fresh []LinkNode) []LinkNode {
	if len(fresh) == 0 {
		return nil
	}
	out := slices.Clone(fresh)
	for _, o := range old {
		if !slices.ContainsFunc(fresh, func(n LinkNode) bool { return n.Node == o.Node }) {
			o.Role = ""
			out = append(out, o)
		}
	}
	slices.SortFunc(out, func(a, b LinkNode) int { return strings.Compare(a.Node, b.Node) })
	return out
}

// Service holds the link and talks to the core.
type Service struct {
	db      *sql.DB
	secrets *secretstore.Store
	log     *slog.Logger
	// HTTP builds the pinned client (tests replace it); nil: PinnedHTTP.
	HTTP func(caPEM []byte) (*http.Client, error)
	// Hello fetches the public greeting (tests replace it).
	Hello func(ctx context.Context, host string) (*Hello, error)
	// Sleep is passed to the clients.
	Sleep func(time.Duration)
	// Routing receives the core's UE pool routing view from every
	// heartbeat's manifest refresh (the Packet core "Core UE pool routes"
	// card); nil: not wired.
	Routing func(ctx context.Context, r Routing) error
	// Devices lists the device of each subscriber for the core (the
	// Subscribers page's Device column); nil: none are sent.
	Devices func(ctx context.Context) ([]DeviceReport, error)
	// HAPair describes this EasyIMS's high-availability pair for the core
	// (its HA page draws both IMS nodes); nil, or a nil answer: a single
	// node, and the heartbeat carries no pair.
	HAPair func(ctx context.Context) *Pair
	// HASingle describes this EasyIMS for the core when it is in no pair
	// (nil: it is in one, or has nothing to say).
	HASingle func(ctx context.Context) *Single
	// Switchover runs a switchover of this pair the core handed over with
	// its answer to the pair-state post (RunPair), with the same checks as
	// the API's own (and audits it); nil: the feature is not sent and no
	// command is taken.
	Switchover func(ctx context.Context, cmd SwitchCommand) SwitchOutcome
	// TimeFromCore makes the core's NTP servers this host's preferred time
	// sources (empty: none); nil: not wired.
	TimeFromCore func(ctx context.Context, servers []string) error
	// AfterBeat runs after a heartbeat the core accepted, with the manifest
	// just read (the DNS publisher); nil: not wired.
	AfterBeat func(ctx context.Context, c *Client, l *Link, m *CoreInfo)

	mu       sync.Mutex
	devState devicesState

	// pairMu guards corePair and corePairAt: the core's own pair report
	// from its last manifest read.
	pairMu     sync.Mutex
	corePair   *Pair
	corePairAt time.Time

	// clusterMu guards kept and keptAt: the core's cluster model from its
	// last manifest read.
	clusterMu sync.Mutex
	kept      *cluster.Model
	keptAt    time.Time

	// dnsMu guards keptDNS and keptDNSAt: the manifest's dns object.
	dnsMu     sync.Mutex
	keptDNS   *CoreDNS
	keptDNSAt time.Time

	// activeMu guards active: the node that answered last, as the clients
	// report it (persisted by Beat).
	activeMu sync.Mutex
	active   string

	// ranMu guards ran: the IDs of the core's switchover commands taken
	// lately (each is run once).
	ranMu sync.Mutex
	ran   []string
}

// noteActive records the node that answered a call.
func (s *Service) noteActive(node string) {
	if node == "" {
		return
	}
	s.activeMu.Lock()
	s.active = node
	s.activeMu.Unlock()
}

func (s *Service) activeNode(l *Link) string {
	s.activeMu.Lock()
	defer s.activeMu.Unlock()
	if s.active != "" {
		return s.active
	}
	return l.ActiveNode
}

// New returns the service.
func New(db *sql.DB, secrets *secretstore.Store, log *slog.Logger) *Service {
	return &Service{db: db, secrets: secrets, log: log}
}

func (s *Service) setting(ctx context.Context, name string) (string, bool, error) {
	var v string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE name = ?`, name).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return v, err == nil, err
}

func (s *Service) put(ctx context.Context, name, v string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO app_settings (name, value) VALUES (?, ?) ON DUPLICATE KEY UPDATE value = VALUES(value)`, name, v)
	return err
}

// Link returns the stored link, or nil.
func (s *Service) Link(ctx context.Context) (*Link, error) {
	raw, ok, err := s.setting(ctx, linkSetting)
	if err != nil || !ok || raw == "" {
		return nil, err
	}
	var l struct {
		Link
		CAPEM string `json:"ca_pem"`
	}
	if err := json.Unmarshal([]byte(raw), &l); err != nil {
		return nil, err
	}
	l.Link.CAPEM = l.CAPEM
	return &l.Link, nil
}

func (s *Service) save(ctx context.Context, l *Link) error {
	b, err := json.Marshal(struct {
		Link
		CAPEM string `json:"ca_pem"`
	}{*l, l.CAPEM})
	if err != nil {
		return err
	}
	return s.put(ctx, linkSetting, string(b))
}

// InstanceID is EasyIMS's stable instance ID (towards the core and, as the
// ownership's, towards EasyManager). Both nodes of an HA pair report the
// same one: the setting is in the replicated database.
func (s *Service) InstanceID(ctx context.Context) (string, error) { return s.instanceID(ctx) }

// instanceID is EasyIMS's stable identity towards the core.
func (s *Service) instanceID(ctx context.Context) (string, error) {
	v, ok, err := s.setting(ctx, instanceSetting)
	if err != nil {
		return "", err
	}
	if ok && v != "" {
		// app_settings.value is a JSON column: the id is stored as a JSON
		// string. An unquoted value (never accepted by MariaDB, but possible
		// in other stores) is used as it is.
		var id string
		if json.Unmarshal([]byte(v), &id) == nil && id != "" {
			return id, nil
		}
		return v, nil
	}
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	id := hex.EncodeToString(b)
	enc, err := json.Marshal(id)
	if err != nil {
		return "", err
	}
	return id, s.put(ctx, instanceSetting, string(enc))
}

var badName = regexp.MustCompile(`[^A-Za-z0-9._-]`)

func peerName() string {
	h, _ := os.Hostname()
	h = strings.Trim(badName.ReplaceAllString(h, "-"), "-._")
	if h == "" {
		h = "easyims"
	}
	if len(h) > 59 {
		h = h[:59]
	}
	return h
}

func (s *Service) newClient(l *Link, token string) (*Client, error) {
	mk := s.HTTP
	if mk == nil {
		mk = PinnedHTTP
	}
	hc, err := mk([]byte(l.CAPEM))
	if err != nil {
		return nil, err
	}
	c := &Client{Base: l.Base, Token: token, HTTP: hc, Sleep: s.Sleep}
	if len(l.Nodes) == 0 {
		return c, nil
	}
	// A pair: each node with its own CA, the node last seen active first;
	// the address paired with comes last when it is none of the nodes'.
	active := s.activeNode(l)
	nodes := slices.Clone(l.Nodes)
	slices.SortStableFunc(nodes, func(a, b LinkNode) int {
		switch {
		case a.Node == active && b.Node != active:
			return -1
		case b.Node == active && a.Node != active:
			return 1
		}
		return 0
	})
	paired := false
	for _, n := range nodes {
		nh, err := mk([]byte(n.CAPEM))
		if err != nil {
			continue
		}
		c.Endpoints = append(c.Endpoints, Endpoint{Node: n.Node, Base: n.Base, HTTP: nh})
		paired = paired || strings.EqualFold(strings.TrimSuffix(n.Base, "/"), strings.TrimSuffix(l.Base, "/"))
	}
	if !paired {
		c.Endpoints = append(c.Endpoints, Endpoint{Base: l.Base, HTTP: hc})
	}
	c.Base, c.HTTP = c.Endpoints[0].Base, c.Endpoints[0].HTTP
	return c, nil
}

// Done records which node answered c's calls (the next client tries it
// first); callers that keep a client call it when they are finished.
func (s *Service) Done(c *Client) {
	if c != nil {
		s.noteActive(c.Answered)
	}
}

// Client returns a client with the link token, and the link.
func (s *Service) Client(ctx context.Context) (*Client, *Link, error) {
	l, err := s.Link(ctx)
	if err != nil {
		return nil, nil, err
	}
	if l == nil {
		return nil, nil, ErrNotLinked
	}
	tok, err := s.secrets.Get(ctx, tokenSecret)
	if err != nil {
		return nil, nil, fmt.Errorf("the link token is missing: unlink and pair again (%w)", err)
	}
	c, err := s.newClient(l, tok)
	return c, l, err
}

// Pair connects to the core with a pairing link: it checks the CA against
// the link's pin, then exchanges the code for the link token (subscribers
// only: no IMS manifest is sent, so the core's IMS settings stay its own).
func (s *Service) Pair(ctx context.Context, pairing, by string) (*Link, error) {
	pl, err := ParsePairingLink(pairing)
	if err != nil {
		return nil, err
	}
	if !pl.Exp.IsZero() && time.Now().After(pl.Exp) {
		return nil, fmt.Errorf("%w: it expired at %s; make a new one on EasyOpen5GS", ErrPairingLink, pl.Exp.UTC().Format(time.RFC3339))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if cur, err := s.Link(ctx); err != nil {
		return nil, err
	} else if cur != nil {
		return nil, errors.New("EasyIMS is already linked to a core: unlink it first")
	}
	hello := s.Hello
	if hello == nil {
		hello = HelloUnverified
	}
	h, err := hello(ctx, pl.Host)
	if err != nil {
		return nil, fmt.Errorf("reach the core at %s: %w", pl.Host, err)
	}
	if h.Product != "EasyOpen5GS" {
		return nil, fmt.Errorf("%s is not an EasyOpen5GS core", pl.Host)
	}
	pin, err := Pin([]byte(h.TLS.CAPEM))
	if err != nil || pin != pl.Pin || h.TLS.Pin != pl.Pin {
		return nil, ErrPin
	}
	id, err := s.instanceID(ctx)
	if err != nil {
		return nil, err
	}
	l := &Link{Base: "https://" + pl.Host, CAPEM: h.TLS.CAPEM, Pin: pl.Pin, CoreID: h.InstanceID, PairedBy: by, PairedAt: time.Now().UTC()}
	c, err := s.newClient(l, "")
	if err != nil {
		return nil, err
	}
	res, err := c.Pair(ctx, pl.Code, Peer{Kind: "easyims", InstanceID: id, Name: peerName(), Version: version.Version, LinkAPI: []int{1}})
	if err != nil {
		return nil, err
	}
	l.LinkID, l.Scopes = res.LinkID, res.Scopes
	l.CoreVersion, l.CoreUI = res.CoreManifest.Product.Version, res.CoreManifest.UIURL
	l.LastContact = time.Now().UTC()
	if _, err := s.secrets.Put(ctx, tokenSecret, res.Token, "EasyOpen5GS link token"); err != nil {
		return nil, err
	}
	res.Token = ""
	if err := s.save(ctx, l); err != nil {
		_ = s.secrets.Delete(ctx, tokenSecret)
		return nil, err
	}
	return l, nil
}

// Unlink tells the core (best effort), then forgets the link and the token.
// The returned note says what the core answered when it could not be told.
func (s *Service) Unlink(ctx context.Context) (note string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, l, err := s.Client(ctx)
	if errors.Is(err, ErrNotLinked) {
		return "", err
	}
	if err == nil {
		if uerr := c.Unpair(ctx); uerr != nil && Code(uerr) != "link.token_revoked" {
			note = "the core could not be told (" + uerr.Error() + "): remove the link on EasyOpen5GS too"
		}
	}
	if l == nil {
		l, _ = s.Link(ctx)
	}
	if err := s.secrets.Delete(ctx, tokenSecret); err != nil && !errors.Is(err, secretstore.ErrNotFound) {
		return note, err
	}
	if _, derr := s.db.ExecContext(ctx, `DELETE FROM app_settings WHERE name = ?`, linkSetting); derr != nil {
		return note, derr
	}
	if l != nil {
		_, _ = s.db.ExecContext(ctx, `DELETE FROM core_subscriber_sync WHERE link_id = ?`, l.LinkID)
	}
	return note, nil
}

// Routing is the core's UE routing as its manifest states it.
type Routing struct {
	Mode         string
	AnnouncesBGP bool
	NextHop      string
	Pools        []string
	Revision     int64
	// NextHopFloating, ASN and Peers: the core's HA pair, as newer cores
	// describe it (Peers from peering_addresses on older ones).
	NextHopFloating bool
	ASN             uint32
	Peers           []CoreBGPNode
}

// Refresh reads the core manifest and hands its UE routing on (Routing).
func (s *Service) Refresh(ctx context.Context, c *Client) (*CoreInfo, error) {
	m, err := c.Manifest(ctx)
	if err != nil {
		return nil, err
	}
	s.setCorePair(SanitisePair(m.Pair))
	s.KeepCluster(m.Cluster)
	s.keepDNS(m.DNS)
	if s.Routing != nil {
		pools := m.UERouting.Pools
		if pools == nil {
			pools = []string{}
		}
		r := Routing{Mode: m.Mode, AnnouncesBGP: m.UERouting.AnnouncesBGP, NextHop: m.UERouting.NextHop, Pools: pools, Revision: m.Revision,
			NextHopFloating: m.UERouting.NextHopFloating, ASN: m.BGP.LocalASN, Peers: m.BGP.Speakers()}
		if err := s.Routing(ctx, r); err != nil && s.log != nil {
			s.log.Warn("core link: UE pool routing view not recorded", "err", err)
		}
	}
	return m, nil
}

// keepDNS keeps the manifest's dns object (nil: an older core) with the
// time it was read.
func (s *Service) keepDNS(d *CoreDNS) {
	s.dnsMu.Lock()
	s.keptDNS, s.keptDNSAt = d, time.Now()
	s.dnsMu.Unlock()
}

// DNS is the core's dns object from the last manifest read and when it was
// read; nil when none was read or the core sends none.
func (s *Service) DNS() (*CoreDNS, time.Time) {
	s.dnsMu.Lock()
	defer s.dnsMu.Unlock()
	return s.keptDNS, s.keptDNSAt
}

// KeepCluster keeps the cluster model of a manifest just read (nil, from an
// older core, clears it) with the time it was read.
func (s *Service) KeepCluster(m *cluster.Model) {
	s.clusterMu.Lock()
	s.kept, s.keptAt = m, time.Now()
	s.clusterMu.Unlock()
}

// Cluster is the core's cluster model from the last manifest read and when
// it was read; nil when none was read or the core sends none.
func (s *Service) Cluster() (*cluster.Model, time.Time) {
	s.clusterMu.Lock()
	defer s.clusterMu.Unlock()
	return s.kept, s.keptAt
}

// followCore keeps the core's build on the link current: it was captured at
// pairing and went stale on every core upgrade. The version comes from the
// manifest of the node that answered (an HA pair may run two builds for a
// while); an empty one (an older core) leaves what is known.
func (l *Link) followCore(version string) {
	if version != "" {
		l.CoreVersion = version
	}
}

// heartbeatStatus is the status map of every heartbeat. The version rides
// inside it (not as a new top-level field) so a newer EasyIMS still works
// against an older core, which keeps the value on its link row when it
// reads one.
func heartbeatStatus() map[string]any {
	return map[string]any{"mode": "subscribers_only", "version": version.Version}
}

// Pair is this EasyIMS's high-availability pair as the heartbeat reports it
// (status.pair): the node sending the heartbeat and both nodes.
type Pair struct {
	Node  string     `json:"node"`
	Nodes []PairNode `json:"nodes"`
	// Health is the pair's links as the sending node's controller sees
	// them; a field it cannot tell is left out.
	Health *PairHealth `json:"health,omitempty"`
	// Service is the pair's floating service /32s, as plain addresses
	// (sorted, at most MaxPairService).
	Service []string `json:"service,omitempty"`
}

// PairHealth is the state of the pair's links: the pair link (WireGuard),
// the management heartbeat and the database replication.
type PairHealth struct {
	LinkUp         *bool    `json:"link_up,omitempty"`
	HeartbeatUp    *bool    `json:"heartbeat_up,omitempty"`
	ReplicationOK  *bool    `json:"replication_ok,omitempty"`
	ReplicationLag *float64 `json:"replication_lag_seconds,omitempty"`
	// ReplicationFrom is the node the data flows from (the active one).
	ReplicationFrom string `json:"replication_from,omitempty"`
}

// PairNode is one IMS node of the pair.
type PairNode struct {
	ID         string `json:"id"`
	Hostname   string `json:"hostname"`
	Role       string `json:"role"`
	Management string `json:"management"`
	BGPAddress string `json:"bgp_address"`
	// Transit and Link are the node's own L3 transit address (its OSPF
	// interface) and its pair link (ha0) address, from the node identity;
	// empty when not set. The core's cluster view shows them.
	Transit string `json:"transit,omitempty"`
	Link    string `json:"link,omitempty"`
	// Version is the node's EasyIMS version, as last heard for the peer
	// (empty when unknown).
	Version string `json:"version"`
	// Holds is whether the node announces the service /32s now; nil when
	// the sender cannot tell.
	Holds *bool `json:"holds,omitempty"`
}

// Single is a single EasyIMS node's identity as the heartbeat reports it
// (status.single): the addresses the cluster diagram draws it with. It is
// sent only by a node that is in no pair.
type Single struct {
	Hostname   string `json:"hostname,omitempty"`
	Management string `json:"management,omitempty"`
	BGPAddress string `json:"bgp_address,omitempty"`
	Transit    string `json:"transit,omitempty"`
	// Service is the node's service /32s, as plain addresses.
	Service []string `json:"service,omitempty"`
}

// status is heartbeatStatus with the pair when this node is in one, else
// with the single node's identity.
func (s *Service) status(ctx context.Context) map[string]any {
	st := heartbeatStatus()
	if s.HAPair != nil {
		if p := s.HAPair(ctx); p != nil {
			st["pair"] = p
			return st
		}
	}
	if s.HASingle != nil {
		if one := s.HASingle(ctx); one != nil {
			st["single"] = one
		}
	}
	return st
}

// Beat sends one heartbeat and records the contact (or the failure).
func (s *Service) Beat(ctx context.Context) error {
	c, l, err := s.Client(ctx)
	if err != nil {
		return err
	}
	var mode, version string
	var rev int64
	var nodes []LinkNode
	var ntp []string
	gotManifest := false
	var got *CoreInfo
	err = c.Heartbeat(ctx, s.status(ctx))
	if err == nil {
		// The manifest refresh feeds the pool routes card; its failure is
		// the heartbeat's failure too, so it shows on the link.
		m, rerr := s.Refresh(ctx, c)
		err = rerr
		if m != nil {
			got = m
			mode, rev, gotManifest = m.Mode, m.Revision, true
			version = m.Product.Version
			ntp = NTPServers(m.NTP.Servers)
			var bad []error
			nodes, bad = linkNodes(m.APINodes)
			for _, e := range bad {
				if s.log != nil {
					s.log.Warn("core link: a node in the manifest's api_nodes is left out", "err", e)
				}
			}
		}
	}
	s.Done(c)
	if err == nil {
		s.sendDevices(ctx, c, l.LinkID, time.Now())
		if s.AfterBeat != nil && got != nil {
			s.AfterBeat(ctx, c, l, got)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if cur, gerr := s.Link(ctx); gerr == nil && cur != nil && cur.LinkID == l.LinkID {
		if err != nil {
			cur.LastError = err.Error()
		} else {
			cur.LastError, cur.LastContact, cur.CoreMode, cur.ManifestRevision = "", time.Now().UTC(), mode, rev
		}
		if gotManifest {
			cur.Nodes = mergeNodes(cur.Nodes, nodes)
			cur.followCore(version)
			cur.CoreNTP = ntp
		}
		if a := s.activeNode(cur); a != "" && len(cur.Nodes) > 0 {
			cur.ActiveNode = a
		}
		if len(cur.Nodes) == 0 {
			cur.ActiveNode = ""
		}
		_ = s.save(ctx, cur)
	}
	return err
}

// Run sends a heartbeat every minute while linked, so the core does not
// show the link as unreachable.
func (s *Service) Run(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		if l, err := s.Link(ctx); err == nil && l != nil {
			if err := s.Beat(ctx); err != nil && s.log != nil {
				s.log.Warn("core link: heartbeat", "err", err)
			}
		}
		if err := s.SyncTime(ctx); err != nil && s.log != nil {
			s.log.Warn("core link: time sources", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
