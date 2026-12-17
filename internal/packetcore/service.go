package packetcore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/ims"
	"github.com/paulmataruso/easyims/internal/network"
)

const profileSetting = "packetcore.profile"

// Agent is what the checks need from the agent.
type Agent interface {
	KamailioRPC(ctx context.Context, role, method string, params ...any) (json.RawMessage, error)
}

// Service serves the packet core page.
type Service struct {
	db    *sql.DB
	ims   *ims.Provisioner
	net   *network.Service
	agent Agent

	mu   sync.Mutex
	last *Checks
	sc   statusCache
}

// NewService returns the service.
func NewService(db *sql.DB, prov *ims.Provisioner, netSvc *network.Service, agent Agent) *Service {
	return &Service{db: db, ims: prov, net: netSvc, agent: agent}
}

// State is everything the packet core page shows.
type State struct {
	Profile  Profile       `json:"profile"`
	Sheet    []Requirement `json:"sheet"`
	Markdown string        `json:"markdown"`
	Manual   []ManualItem  `json:"manual"`
	UEPools  []string      `json:"ue_pools"`
	Site     SiteSummary   `json:"site"`
	DNS      DNSGuide      `json:"dns" doc:"What the core's own DNS server needs to use this installation's names"`
	Routing  UERouting     `json:"ue_routing" doc:"How the UE IMS pools are reached: declared static routes or learned over BGP, and what is in the routing table now"`
	Checks   *Checks       `json:"checks,omitempty" required:"false" doc:"The last check run, if any"`
}

// SiteSummary is the IMS side of the connection.
type SiteSummary struct {
	Domain      string `json:"domain"`
	PCSCFIP     string `json:"pcscf_ip"`
	MediaIP     string `json:"media_ip"`
	RxEnabled   bool   `json:"rx_enabled"`
	RxPeer      string `json:"rx_peer"`
	RxPeerIP    string `json:"rx_peer_ip"`
	RxPort      int    `json:"rx_port"`
	RxRealm     string `json:"rx_realm"`
	N5Enabled   bool   `json:"n5_enabled"`
	SCP         string `json:"scp"`
	Deployed    bool   `json:"deployed"`
	DiameterID  string `json:"diameter_identity"`
	EPDGName    string `json:"epdg_name" doc:"The ePDG's 3GPP name phones look up for Wi-Fi calling"`
	EPCRealm    string `json:"epc_realm"`
	DiameterPrt int    `json:"diameter_port"`
}

// Profile returns the saved profile.
func (s *Service) Profile(ctx context.Context) (Profile, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE name = ?`, profileSetting).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return DefaultProfile(), nil
	}
	if err != nil {
		return Profile{}, err
	}
	p := DefaultProfile()
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return Profile{}, err
	}
	if p.Acks == nil {
		p.Acks = map[string]Ack{}
	}
	if p.Metrics == nil {
		p.Metrics = []MetricsTarget{}
	}
	return p, nil
}

// SaveProfile stores the profile.
func (s *Service) SaveProfile(ctx context.Context, p Profile) error {
	if err := p.Validate(); err != nil {
		return err
	}
	valid := map[string]bool{}
	for _, m := range manualFor(Profile{VoWiFi: true}) {
		valid[m.ID] = true
	}
	if p.Metrics == nil {
		p.Metrics = []MetricsTarget{}
	}
	for k := range p.Acks {
		if !valid[k] {
			delete(p.Acks, k)
		}
	}
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO app_settings (name, value) VALUES (?, ?) ON DUPLICATE KEY UPDATE value = VALUES(value)`, profileSetting, string(b))
	return err
}

func (s *Service) inputs(ctx context.Context) (Inputs, bool, *network.State, error) {
	st, err := s.ims.Load(ctx)
	if err != nil {
		return Inputs{}, false, nil, err
	}
	site := st.Site
	site.Normalize()
	ns, err := s.net.State(ctx)
	if err != nil {
		return Inputs{}, false, nil, err
	}
	in := Inputs{Site: site, UEPools: ns.Model.UEPools()}
	in.Routing = s.ueRouting(ctx, ns, in.UEPools)
	for _, l := range ns.Links {
		for _, a := range l.Addresses {
			if a.Family == 4 {
				in.HostAddrs = append(in.HostAddrs, a.CIDR)
			}
		}
	}
	return in, st.Deployed, ns, nil
}

// State renders the page.
func (s *Service) State(ctx context.Context) (*State, error) {
	p, err := s.Profile(ctx)
	if err != nil {
		return nil, err
	}
	in, deployed, _, err := s.inputs(ctx)
	if err != nil {
		return nil, err
	}
	sheet := Sheet(p, in)
	site := in.Site
	out := &State{Profile: p, Sheet: sheet, Markdown: Markdown(p, in, sheet), Manual: manualFor(p), UEPools: in.UEPools,
		Site: SiteSummary{Domain: site.Domain, PCSCFIP: site.PCSCF.IP, MediaIP: site.Media.IP,
			RxEnabled: site.Rx.Enabled, RxPeer: site.Rx.PeerFQDN, RxPeerIP: site.Rx.PeerIP, RxPort: site.Rx.Port, RxRealm: rxRealm(site),
			N5Enabled: site.N5.Enabled, SCP: net.JoinHostPort(site.N5.SCPIP, strconv.Itoa(site.N5.SCPPort)), Deployed: deployed,
			DiameterID: "pcscf." + site.Domain, EPDGName: site.EPDGName(), EPCRealm: site.EPCRealm, DiameterPrt: site.PCSCF.DiameterPort},
		DNS: coreDNS(site), Routing: in.Routing}
	s.mu.Lock()
	out.Checks = s.last
	s.mu.Unlock()
	return out, nil
}

// Check is one verification from the IMS side.
type Check struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Result string `json:"result" enum:"pass,warn,fail,skip"`
	Detail string `json:"detail"`
	Fix    string `json:"fix,omitempty" required:"false"`
}

// Checks is a check run.
type Checks struct {
	At     time.Time `json:"at"`
	Status string    `json:"status" enum:"ready,degraded,not_ready"`
	Items  []Check   `json:"items"`
}

// RunChecks verifies what can be verified from the IMS side. It may send
// one Diameter capabilities exchange to the PCRF and one discovery query to
// the SCP; it never changes anything on the core.
func (s *Service) RunChecks(ctx context.Context) (*Checks, error) {
	p, err := s.Profile(ctx)
	if err != nil {
		return nil, err
	}
	in, deployed, ns, err := s.inputs(ctx)
	if err != nil {
		return nil, err
	}
	site := in.Site
	var items []Check
	add := func(c Check) { items = append(items, c) }
	degraded := false

	if !deployed {
		add(Check{ID: "deployed", Title: "The IMS core is deployed", Result: "fail", Detail: "IMS setup hasn't been deployed yet.", Fix: "Run IMS setup."})
	}

	// UE pools and routes.
	if len(in.UEPools) == 0 {
		add(Check{ID: "ue_pools", Title: "UE IMS pools are declared", Result: "fail",
			Detail: "EasyIMS doesn't know the UE IMS pool(s), so it can't check routing or limit SIP access to UEs.",
			Fix:    "Add the core's ims pool(s) in Network → Routes → UE pool routing."})
	} else {
		add(Check{ID: "ue_pools", Title: "UE IMS pools are declared", Result: "pass", Detail: joinComma(in.UEPools)})
		for _, pool := range in.UEPools {
			add(routeCheck(pool, ns.Routes))
		}
	}

	// Addresses UEs must reach.
	add(addressCheck("pcscf_addr", "P-CSCF address", site.PCSCF.IP, ns.Links))
	add(addressCheck("media_addr", "Media address", site.Media.IP, ns.Links))

	// Rx.
	if p.VoLTE {
		if !site.Rx.Enabled {
			degraded = true
			add(Check{ID: "rx", Title: "Rx to the PCRF", Result: "warn", Detail: "Rx is turned off: VoLTE calls get no voice bearer (QoS degraded).", Fix: "Turn Rx on in IMS setup → Packet core."})
		} else {
			c := s.rxCheck(ctx, site)
			if c.Result != "pass" {
				degraded = true
			}
			add(c)
		}
	}
	// N5.
	if p.VoNR {
		if !site.N5.Enabled {
			degraded = true
			add(Check{ID: "n5", Title: "N5 to the PCF", Result: "warn", Detail: "N5 is turned off: VoNR calls get no voice flow (QoS degraded).", Fix: "Turn N5 on in IMS setup → Packet core."})
		} else {
			c := n5Check(ctx, site)
			if c.Result != "pass" {
				degraded = true
			}
			add(c)
		}
	}

	// Wi-Fi calling.
	if p.VoWiFi {
		for _, c := range s.wifiChecks(ctx, p, in) {
			if c.Result == "fail" || c.Result == "warn" {
				degraded = true
			}
			add(c)
		}
	}

	// Manual items.
	for _, m := range manualFor(p) {
		if a, ok := p.Acks[m.ID]; ok {
			add(Check{ID: "ack_" + m.ID, Title: m.Title, Result: "pass", Detail: "Confirmed by " + a.By + "."})
		} else {
			add(Check{ID: "ack_" + m.ID, Title: m.Title, Result: "warn", Detail: m.Detail + " This can't be checked from the IMS side.", Fix: "Confirm it once it's done."})
		}
	}

	out := &Checks{At: time.Now().UTC(), Items: items, Status: "ready"}
	for _, c := range items {
		switch {
		case c.Result == "fail" && c.ID != "rx" && c.ID != "n5" && !strings.HasPrefix(c.ID, "wifi_"):
			out.Status = "not_ready"
		case c.Result == "warn" && len(c.ID) > 4 && c.ID[:4] == "ack_":
			out.Status = "not_ready"
		}
	}
	if out.Status == "ready" && degraded {
		out.Status = "degraded"
	}
	s.mu.Lock()
	s.last = out
	s.mu.Unlock()
	return out, nil
}

func joinComma(xs []string) string {
	b := ""
	for i, x := range xs {
		if i > 0 {
			b += ", "
		}
		b += x
	}
	return b
}

// routeCheck finds the main-table route the host would use for the pool.
func routeCheck(pool string, routes []agentapi.NetRoute) Check {
	c := Check{ID: "route_" + pool, Title: "Route to " + pool}
	pp, err := netip.ParsePrefix(pool)
	if err != nil {
		c.Result, c.Detail = "fail", "not a valid prefix"
		return c
	}
	target := pp.Masked().Addr().Next()
	var best *agentapi.NetRoute
	bestBits := -1
	for i, r := range routes {
		if r.Table != 0 && r.Table != 254 {
			continue
		}
		rp, err := netip.ParsePrefix(r.Destination)
		if err != nil || !rp.Contains(target) {
			continue
		}
		if rp.Bits() > bestBits || rp.Bits() == bestBits && best != nil && r.Metric < best.Metric {
			best, bestBits = &routes[i], rp.Bits()
		}
	}
	switch {
	case best == nil:
		c.Result = "fail"
		c.Detail = "The host has no route to the pool."
		c.Fix = "Add a route to " + pool + " via the UPF's N6/SGi address in Network → Routes."
	case bestBits == 0:
		c.Result = "warn"
		c.Detail = fmt.Sprintf("Only the default route covers it (via %s on %s).", orPlaceholder(best.Gateway, "a direct link"), best.Interface)
		c.Fix = "If the UPF isn't the default gateway, add a route to " + pool + " via the UPF in Network → Routes."
	default:
		c.Result = "pass"
		via := "directly on " + best.Interface
		if best.Gateway != "" {
			via = "via " + best.Gateway + " on " + best.Interface
		}
		c.Detail = fmt.Sprintf("%s %s.", best.Destination, via)
	}
	return c
}

// addressCheck verifies that UEs can reach an address: it's configured on
// an interface and isn't loopback.
func addressCheck(id, title, addr string, links []agentapi.NetLink) Check {
	c := Check{ID: id, Title: title + " is reachable from UEs"}
	ip, err := netip.ParseAddr(addr)
	if err != nil {
		c.Result, c.Detail = "fail", "not set"
		return c
	}
	if ip.IsLoopback() {
		c.Result = "fail"
		c.Detail = addr + " is a loopback address; UEs can't reach it."
		c.Fix = "Choose an address on a real or dummy interface in IMS setup."
		return c
	}
	for _, l := range links {
		for _, a := range l.Addresses {
			if p, err := netip.ParsePrefix(a.CIDR); err == nil && p.Addr() == ip {
				c.Result = "pass"
				c.Detail = fmt.Sprintf("%s is on %s.", addr, l.Name)
				if !l.Up || (l.OperState != "up" && l.OperState != "unknown") {
					c.Result = "fail"
					c.Detail = fmt.Sprintf("%s is on %s, which is down.", addr, l.Name)
				}
				return c
			}
		}
	}
	c.Result = "fail"
	c.Detail = addr + " isn't configured on any interface."
	c.Fix = "Add it to an interface in Network, or choose another address in IMS setup."
	return c
}

func (s *Service) rxCheck(ctx context.Context, site ims.Site) Check {
	c := Check{ID: "rx", Title: "Rx to the PCRF (" + site.Rx.PeerFQDN + ")"}
	raw, err := s.agent.KamailioRPC(ctx, "pcscf", "cdp.list_peers")
	if err == nil {
		for _, p := range ims.ParseCDPPeers(raw, "P-CSCF") {
			if p.Peer == site.Rx.PeerFQDN && p.Up {
				c.Result = "pass"
				c.Detail = "The P-CSCF is connected (" + p.State + ")."
				return c
			}
		}
	}
	if site.Rx.PeerIP == "" {
		c.Result, c.Detail, c.Fix = "fail", "No PCRF address is set.", "Set the PCRF address in IMS setup → Packet core."
		return c
	}
	addr := net.JoinHostPort(site.Rx.PeerIP, strconv.Itoa(site.Rx.Port))
	pctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	r := ProbeCER(pctx, site.PCSCF.IP, addr, "pcscf."+site.Domain, site.Domain)
	c.Result = "fail"
	switch r.Outcome {
	case "accepted":
		c.Result = "warn"
		c.Detail = "The P-CSCF isn't connected yet, but the PCRF at " + addr + " accepts it: " + r.Message + ". Kamailio retries every 30 seconds."
		if r.PeerHost != "" && r.PeerHost != site.Rx.PeerFQDN {
			c.Result = "fail"
			c.Detail = fmt.Sprintf("The PCRF at %s calls itself %s, but EasyIMS expects %s, so the P-CSCF won't use it.", addr, r.PeerHost, site.Rx.PeerFQDN)
			c.Fix = "Make the PCRF identity in IMS setup → Packet core match pcrf.conf's Identity (or the other way round)."
		} else if r.PeerRealm != "" && r.PeerRealm != rxRealm(site) {
			c.Result = "fail"
			c.Detail = fmt.Sprintf("The PCRF's realm is %s, but EasyIMS sends Rx requests to realm %s.", r.PeerRealm, rxRealm(site))
			c.Fix = "Set the PCRF realm in IMS setup → Packet core to " + r.PeerRealm + "."
		}
	case "unknown_peer":
		c.Detail = "The PCRF at " + addr + " answers but rejects the P-CSCF: " + r.Message + "."
		c.Fix = "Add the ConnectPeer line from requirement 6 to pcrf.conf on the core and restart open5gs-pcrfd."
	case "refused":
		c.Detail = "Nothing accepts connections on " + addr + ": " + r.Message + "."
		c.Fix = "Check the PCRF's ListenOn and port in pcrf.conf, and that open5gs-pcrfd runs."
	case "timeout":
		c.Detail = r.Message + "."
		c.Fix = "Check routing and firewalls between " + site.PCSCF.IP + " and " + addr + ", and pcrf.conf's ListenOn."
	default:
		c.Detail = r.Message
	}
	return c
}

// n5Check asks the SCP to discover a PCF for an AF, as the P-CSCF does.
func n5Check(ctx context.Context, site ims.Site) Check {
	c := Check{ID: "n5", Title: "N5 to the PCF (through the SCP)"}
	if site.N5.SCPIP == "" {
		c.Result, c.Detail, c.Fix = "fail", "No SCP address is set.", "Set the SCP address in IMS setup → Packet core."
		return c
	}
	base := "http://" + net.JoinHostPort(site.N5.SCPIP, strconv.Itoa(site.N5.SCPPort))
	n, err := discoverPCF(ctx, base)
	switch {
	case err != nil:
		c.Result, c.Detail = "fail", err.Error()
		c.Fix = "Make the SCP listen on an address EasyIMS can reach (requirement 7) and check the firewall."
	case n == 0:
		c.Result, c.Detail = "fail", "The SCP answers, but no PCF is registered in the NRF."
		c.Fix = "Start open5gs-pcfd and check that it registers with the NRF."
	default:
		c.Result, c.Detail = "pass", fmt.Sprintf("The SCP at %s finds %d PCF instance(s).", base, n)
	}
	return c
}

// discoverPCF sends a read-only NRF discovery request over cleartext HTTP/2.
func discoverPCF(ctx context.Context, base string) (int, error) {
	tr := &http.Transport{Protocols: new(http.Protocols)}
	tr.Protocols.SetUnencryptedHTTP2(true)
	defer tr.CloseIdleConnections()
	cl := &http.Client{Transport: tr, Timeout: 5 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/nnrf-disc/v1/nf-instances?target-nf-type=PCF&requester-nf-type=AF", nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Accept", "application/json")
	// Open5GS's SCP takes the requester's NF type from User-Agent and
	// answers 500 ("No User-Agent") when it isn't one; the P-CSCF's N5
	// client sends "AF" too (http_client useragent).
	req.Header.Set("User-Agent", "AF")
	// Delegated discovery (indirect communication): the SCP forwards the
	// request to its NRF. Without these headers the SCP takes the request
	// for itself and answers 400 "Invalid API name".
	req.Header.Set("3gpp-Sbi-Discovery-target-nf-type", "NRF")
	req.Header.Set("3gpp-Sbi-Discovery-service-names", "nnrf-disc")
	resp, err := cl.Do(req)
	if err != nil {
		return 0, fmt.Errorf("no HTTP/2 answer from %s: %v", base, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("discovery through %s returned HTTP %d", base, resp.StatusCode)
	}
	var res struct {
		NFInstances []json.RawMessage `json:"nfInstances"`
	}
	if err := json.Unmarshal(b, &res); err != nil {
		return 0, fmt.Errorf("unreadable discovery answer: %v", err)
	}
	return len(res.NFInstances), nil
}

// Validate checks the core type, version and access types.
func (p Profile) Validate() error {
	if p.Core != "open5gs" && p.Core != "generic" {
		return fmt.Errorf("unknown core type %q", p.Core)
	}
	if p.Core == "open5gs" && p.Version != "2.7" && p.Version != "2.8" {
		return fmt.Errorf("unsupported Open5GS version %q", p.Version)
	}
	if !p.VoLTE && !p.VoNR {
		return errors.New("choose VoLTE, VoNR or both")
	}
	switch p.EPDG {
	case "", EPDGVectorCore, EPDGOsmo, EPDGGeneric:
	default:
		return fmt.Errorf("unknown ePDG %q", p.EPDG)
	}
	return validateMetrics(p.Metrics)
}
