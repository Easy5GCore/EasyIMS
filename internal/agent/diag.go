package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

// Peer diagnosis and the don't-fragment ping test (read-only). Everything
// here is cached for diagTTL and rate limited, so a page that polls cannot
// turn into a scanner: at most 16 targets per request, 8 probes at a time,
// and a token bucket of diagBurst new probes refilled at one per
// diagRefill.
const (
	diagTTL        = 20 * time.Second
	diagMaxTargets = 16
	diagBurst      = 24
	diagRefill     = 2 * time.Second
	diagConnectTO  = 2 * time.Second
)

type diagCache struct {
	mu     sync.Mutex
	items  map[string]diagItem
	tokens float64
	last   time.Time
	sem    chan struct{}
	// pmtuLast limits the ping test to one run per interval.
	pmtuLast time.Time
}

type diagItem struct {
	at  time.Time
	res agentapi.DiagResult
}

var diag = &diagCache{items: map[string]diagItem{}, tokens: diagBurst, sem: make(chan struct{}, 8)}

// take uses one probe token; false when the bucket is empty.
func (c *diagCache) take(now time.Time) bool {
	if c.last.IsZero() {
		c.last = now
	}
	c.tokens += float64(now.Sub(c.last)) / float64(diagRefill)
	if c.tokens > diagBurst {
		c.tokens = diagBurst
	}
	c.last = now
	if c.tokens < 1 {
		return false
	}
	c.tokens--
	return true
}

func (s *Server) handleDiagPeers(w http.ResponseWriter, r *http.Request) {
	var req agentapi.DiagRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err)
		return
	}
	if len(req.Targets) > diagMaxTargets {
		writeErr(w, http.StatusBadRequest, "bad_request", fmt.Errorf("at most %d targets", diagMaxTargets))
		return
	}
	for _, t := range req.Targets {
		if err := validDiagTarget(t); err != nil {
			writeErr(w, http.StatusUnprocessableEntity, "diag", err)
			return
		}
	}
	out := agentapi.DiagResponse{Results: make([]agentapi.DiagResult, len(req.Targets))}
	var wg sync.WaitGroup
	for i, t := range req.Targets {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out.Results[i] = diag.run(r.Context(), t)
		}()
	}
	wg.Wait()
	writeJSON(w, out)
}

var hostRe = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9._-]{0,251}[A-Za-z0-9])?$`)

func validDiagTarget(t agentapi.DiagTarget) error {
	if t.ID == "" || len(t.ID) > 128 {
		return errors.New("a target needs an id")
	}
	if _, err := netip.ParseAddr(t.Host); err != nil && !hostRe.MatchString(t.Host) {
		return fmt.Errorf("%q is not a host name or an address", t.Host)
	}
	switch t.Proto {
	case "tcp", "sctp":
		if t.Port < 1 || t.Port > 65535 {
			return fmt.Errorf("port %d is out of range", t.Port)
		}
	case "none":
	default:
		return fmt.Errorf("protocol %q must be tcp, sctp or none", t.Proto)
	}
	return nil
}

// run answers from the cache, or probes within the rate limit.
func (c *diagCache) run(ctx context.Context, t agentapi.DiagTarget) agentapi.DiagResult {
	key := fmt.Sprintf("%s|%s|%d|%s", t.ID, t.Host, t.Port, t.Proto)
	now := time.Now()
	c.mu.Lock()
	it, ok := c.items[key]
	if ok && now.Sub(it.at) < diagTTL {
		c.mu.Unlock()
		it.res.Cached = true
		return it.res
	}
	if !c.take(now) {
		c.mu.Unlock()
		if ok {
			it.res.Cached = true
			return it.res
		}
		return agentapi.DiagResult{ID: t.ID, Resolve: agentapi.DiagResolve{Host: t.Host, Addresses: []string{}}, Level: "warn",
			Cause: "Diagnosis skipped: too many checks in a short time (they are rate limited); it runs again shortly."}
	}
	c.mu.Unlock()
	c.sem <- struct{}{}
	res := diagnose(ctx, t)
	<-c.sem
	c.mu.Lock()
	if len(c.items) > 256 {
		for k, v := range c.items {
			if now.Sub(v.at) > time.Minute {
				delete(c.items, k)
			}
		}
	}
	c.items[key] = diagItem{at: time.Now(), res: res}
	c.mu.Unlock()
	return res
}

// diagnose resolves, looks up the route and connects.
func diagnose(ctx context.Context, t agentapi.DiagTarget) agentapi.DiagResult {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	res := agentapi.DiagResult{ID: t.ID}
	res.Resolve = resolveHost(ctx, t.Host)
	if res.Resolve.Error == "" && len(res.Resolve.Addresses) > 0 {
		addr := res.Resolve.Addresses[0]
		res.Route = routeLookup(ctx, addr)
		if res.Route.Error == "" && t.Proto != "none" {
			res.Connect = connectTest(ctx, t.Proto, addr, t.Port)
		}
	}
	res.Level, res.Cause = diagCause(res, t)
	return res
}

// resolveHost resolves host the way this host does (hosts file first, then
// the resolvers in resolv.conf) and says which one answered: Go's resolver
// only dials a DNS server when /etc/hosts doesn't have the name.
func resolveHost(ctx context.Context, host string) agentapi.DiagResolve {
	r := agentapi.DiagResolve{Host: host, Addresses: []string{}}
	if a, err := netip.ParseAddr(host); err == nil {
		r.Source, r.Addresses = "address", []string{a.Unmap().String()}
		return r
	}
	var mu sync.Mutex
	server := ""
	res := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
		var d net.Dialer
		c, err := d.DialContext(ctx, network, address)
		if err == nil {
			mu.Lock()
			server = address
			mu.Unlock()
		}
		return c, err
	}}
	ips, err := res.LookupNetIP(ctx, "ip4", host)
	if err != nil || len(ips) == 0 {
		var err6 error
		ips, err6 = res.LookupNetIP(ctx, "ip6", host)
		if err6 != nil && err != nil {
			err = err6
		}
	}
	mu.Lock()
	srv := server
	mu.Unlock()
	if srv == "" {
		r.Source = "/etc/hosts"
	} else {
		r.Source = "dns " + strings.TrimSuffix(srv, ":53")
		if strings.HasPrefix(srv, "127.0.0.53") {
			r.Source += " (systemd-resolved)"
		}
	}
	if len(ips) == 0 {
		r.Error = "no address"
		var de *net.DNSError
		switch {
		case errors.As(err, &de) && de.IsNotFound:
			r.Error = "no such name (NXDOMAIN or no address record)"
		case errors.As(err, &de) && de.IsTimeout:
			r.Error = "the DNS server did not answer"
		case err != nil:
			r.Error = err.Error()
		}
		return r
	}
	for _, ip := range ips {
		r.Addresses = append(r.Addresses, ip.Unmap().String())
	}
	return r
}

// ipJSON runs `ip -j args...`.
func ipJSON(ctx context.Context, args ...string) (json.RawMessage, string, error) {
	cmd := exec.CommandContext(ctx, "ip", append([]string{"-j"}, args...)...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	return out, strings.TrimSpace(stderr.String()), err
}

func routeLookup(ctx context.Context, addr string) *agentapi.DiagRoute {
	rt := &agentapi.DiagRoute{Address: addr}
	get, serr, err := ipJSON(ctx, "route", "get", addr)
	if err != nil {
		rt.Error = strings.TrimPrefix(serr, "RTNETLINK answers: ")
		if rt.Error == "" {
			rt.Error = "no route"
		}
		return rt
	}
	match, _, _ := ipJSON(ctx, "route", "show", "to", "match", addr)
	def, _, _ := ipJSON(ctx, "route", "show", "default")
	if addr6, _ := netip.ParseAddr(addr); addr6.Is6() {
		get, serr, err = ipJSON(ctx, "-6", "route", "get", addr)
		if err != nil {
			rt.Error = strings.TrimPrefix(serr, "RTNETLINK answers: ")
			return rt
		}
		match, _, _ = ipJSON(ctx, "-6", "route", "show", "to", "match", addr)
		def, _, _ = ipJSON(ctx, "-6", "route", "show", "default")
	}
	parseRoute(rt, get, match, def)
	return rt
}

type ipRoute struct {
	Dst      string `json:"dst"`
	Gateway  string `json:"gateway"`
	Dev      string `json:"dev"`
	Protocol string `json:"protocol"`
	Scope    string `json:"scope"`
	Metric   int    `json:"metric"`
}

// parseRoute fills rt from `ip -j route get`, `... show to match` and
// `... show default`. The best matching route is the longest prefix on the
// device (and gateway) the kernel chose.
func parseRoute(rt *agentapi.DiagRoute, get, match, def json.RawMessage) {
	var g []ipRoute
	if json.Unmarshal(get, &g) != nil || len(g) == 0 {
		rt.Error = "no route"
		return
	}
	rt.Interface, rt.Gateway = g[0].Dev, g[0].Gateway
	var m, d []ipRoute
	_ = json.Unmarshal(match, &m)
	_ = json.Unmarshal(def, &d)
	if len(d) > 0 {
		best := d[0]
		for _, r := range d {
			if r.Metric < best.Metric {
				best = r
			}
		}
		rt.MgmtInterface = best.Dev
	}
	var best *ipRoute
	bestLen := -1
	for i, r := range m {
		if r.Dev != rt.Interface || (rt.Gateway != "" && r.Gateway != rt.Gateway) {
			continue
		}
		l := 0
		if r.Dst != "default" {
			if p, err := netip.ParsePrefix(r.Dst); err == nil {
				l = p.Bits()
			} else {
				l = 32
			}
		}
		if l > bestLen || l == bestLen && r.Metric < best.Metric {
			best, bestLen = &m[i], l
		}
	}
	if best == nil {
		rt.Source, rt.Prefix = "other", ""
		rt.Default = rt.Gateway != "" && rt.Interface == rt.MgmtInterface
	} else {
		rt.Prefix = best.Dst
		rt.Default = best.Dst == "default"
		switch {
		case rt.Default:
			rt.Source = "default"
		case best.Protocol == "kernel" || best.Protocol == "" && best.Gateway == "":
			rt.Source = "connected"
		case best.Protocol == "boot" || best.Protocol == "static":
			rt.Source = "static"
		case best.Protocol == "ospf" || best.Protocol == "bgp" || best.Protocol == "dhcp":
			rt.Source = best.Protocol
		default:
			rt.Source = "other"
		}
	}
	rt.ViaMgmt = rt.Default || rt.MgmtInterface != "" && rt.Interface == rt.MgmtInterface && rt.Source != "connected"
}

// connectTest tries one connection.
func connectTest(ctx context.Context, proto, addr string, port int) *agentapi.DiagConnect {
	c := &agentapi.DiagConnect{Proto: proto, Address: addr, Port: port}
	start := time.Now()
	var err error
	switch proto {
	case "sctp":
		err = sctpConnect(ctx, addr, port, diagConnectTO)
	default:
		d := net.Dialer{Timeout: diagConnectTO}
		var conn net.Conn
		conn, err = d.DialContext(ctx, "tcp", net.JoinHostPort(addr, strconv.Itoa(port)))
		if err == nil {
			_ = conn.Close()
		}
	}
	c.RTTMs = time.Since(start).Milliseconds()
	c.Result, c.Detail = classifyConnect(err)
	return c
}

func classifyConnect(err error) (string, string) {
	switch {
	case err == nil:
		return "ok", ""
	case errors.Is(err, unix.ECONNREFUSED):
		return "refused", "connection refused: the host answered, nothing listens on that port"
	case errors.Is(err, unix.ENETUNREACH), errors.Is(err, unix.EHOSTUNREACH), errors.Is(err, unix.ENETDOWN):
		return "unreachable", err.Error()
	case errors.Is(err, unix.ETIMEDOUT), errors.Is(err, context.DeadlineExceeded), os.IsTimeout(err):
		return "timeout", "no answer"
	case errors.Is(err, unix.EPROTONOSUPPORT), errors.Is(err, unix.ESOCKTNOSUPPORT), errors.Is(err, unix.EAFNOSUPPORT):
		return "error", "this host's kernel has no SCTP (the sctp module is not loaded)"
	}
	return "error", err.Error()
}

// sctpConnect makes a one-to-one SCTP association and closes it.
func sctpConnect(ctx context.Context, addr string, port int, timeout time.Duration) error {
	a, err := netip.ParseAddr(addr)
	if err != nil {
		return err
	}
	var fd int
	var sa unix.Sockaddr
	if a.Is4() {
		fd, err = unix.Socket(unix.AF_INET, unix.SOCK_STREAM|unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC, unix.IPPROTO_SCTP)
		sa = &unix.SockaddrInet4{Port: port, Addr: a.As4()}
	} else {
		fd, err = unix.Socket(unix.AF_INET6, unix.SOCK_STREAM|unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC, unix.IPPROTO_SCTP)
		sa = &unix.SockaddrInet6{Port: port, Addr: a.As16()}
	}
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	err = unix.Connect(fd, sa)
	if err == nil {
		return nil
	}
	if !errors.Is(err, unix.EINPROGRESS) {
		return err
	}
	deadline := time.Now().Add(timeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	for {
		left := time.Until(deadline)
		if left <= 0 {
			return unix.ETIMEDOUT
		}
		fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLOUT}}
		n, perr := unix.Poll(fds, int(left.Milliseconds())+1)
		if perr != nil && !errors.Is(perr, unix.EINTR) {
			return perr
		}
		if n > 0 {
			break
		}
	}
	soerr, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_ERROR)
	if err != nil {
		return err
	}
	if soerr != 0 {
		return unix.Errno(soerr)
	}
	return nil
}

// diagCause makes the one-line cause, most significant finding first.
func diagCause(r agentapi.DiagResult, t agentapi.DiagTarget) (level, cause string) {
	via := func() string {
		rt := r.Route
		s := "via " + rt.Interface
		if rt.Gateway != "" {
			s += " gateway " + rt.Gateway
		}
		return s
	}
	switch {
	case r.Resolve.Error != "":
		return "err", fmt.Sprintf("%s does not resolve (%s answered: %s). Fix the name in DNS or /etc/hosts.", t.Host, r.Resolve.Source, r.Resolve.Error)
	case r.Route != nil && r.Route.Error != "":
		return "err", fmt.Sprintf("No route to %s (%s): the network it lives on isn't reachable from this host; check the routing status (OSPF/BGP neighbors) and static routes.", r.Route.Address, r.Route.Error)
	}
	rt, c := r.Route, r.Connect
	where := ""
	if rt != nil && rt.ViaMgmt {
		if rt.Default {
			where = fmt.Sprintf("Traffic to %s leaves by the default route (%s, the management link), not the service network: no specific route to it was learned. Check the OSPF/BGP neighbors and the transit link (an OSPF neighbor stuck in ExStart/Exchange is usually an MTU mismatch).", rt.Address, via())
		} else {
			where = fmt.Sprintf("Traffic to %s leaves by the management interface %s (%s route), not the service network.", rt.Address, rt.Interface, rt.Source)
		}
	}
	if c == nil {
		if where != "" {
			return "warn", where
		}
		return "ok", fmt.Sprintf("Route to %s: %s (%s route).", rt.Address, via(), rt.Source)
	}
	svc := fmt.Sprintf("%s/%d", c.Proto, c.Port)
	switch c.Result {
	case "ok":
		if where != "" {
			return "warn", where + " The " + svc + " connection works, so the path exists, but not the intended one."
		}
		return "warn", fmt.Sprintf("%s connects (%s, %d ms) but the peer is not in an open state: the transport is fine, so look at the peer's own logs (realm, identity, capabilities exchange).", svc, via(), c.RTTMs)
	case "refused":
		return "err", fmt.Sprintf("%s is refused by %s: the host is reachable (%s) but nothing listens on %s. Is the peer's service running?%s", svc, rt.Address, via(), svc, orSpace(where))
	case "timeout":
		if where != "" {
			return "err", where + fmt.Sprintf(" No answer on %s either.", svc)
		}
		return "err", fmt.Sprintf("No answer on %s from %s (%s): a firewall in between, no return route, or the host is down.", svc, rt.Address, via())
	case "unreachable":
		return "err", fmt.Sprintf("%s is unreachable (%s): no usable route.", rt.Address, c.Detail)
	}
	return "err", fmt.Sprintf("The %s test failed: %s.", svc, c.Detail)
}

func orSpace(s string) string {
	if s == "" {
		return ""
	}
	return " " + s
}

// ----- OSPF MTU test -----

var (
	ifaceRe   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:@-]{0,14}$`)
	pingMTURe = regexp.MustCompile(`mtu\s*=\s*(\d+)`)
	pingRecv  = regexp.MustCompile(`(\d+) packets transmitted, (\d+) received`)
)

func (s *Server) handlePMTU(w http.ResponseWriter, r *http.Request) {
	var req agentapi.PMTURequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err)
		return
	}
	a, err := netip.ParseAddr(req.Address)
	if err != nil || a.IsLoopback() || a.IsMulticast() || a.IsUnspecified() {
		writeErr(w, http.StatusUnprocessableEntity, "pmtu", errors.New("the address must be a neighbor's unicast IP address"))
		return
	}
	if !ifaceRe.MatchString(req.Interface) {
		writeErr(w, http.StatusUnprocessableEntity, "pmtu", errors.New("the interface name is not valid"))
		return
	}
	diag.mu.Lock()
	if time.Since(diag.pmtuLast) < 2*time.Second {
		diag.mu.Unlock()
		writeErr(w, http.StatusTooManyRequests, "pmtu", errors.New("the MTU test runs at most once every 2 seconds"))
		return
	}
	diag.pmtuLast = time.Now()
	diag.mu.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	// Only a neighbor on that interface's own subnet is pinged: this is
	// the OSPF adjacency's MTU check, not a general ping.
	rt := routeLookup(ctx, a.String())
	if rt.Error != "" || rt.Interface != req.Interface || rt.Gateway != "" {
		writeErr(w, http.StatusUnprocessableEntity, "pmtu", fmt.Errorf("%s is not directly connected to %s", a, req.Interface))
		return
	}
	out, err := pingPMTU(ctx, a, req.Interface, req.MTU)
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, "pmtu", err)
		return
	}
	writeJSON(w, out)
}

func interfaceMTU(ctx context.Context, iface string) (int, error) {
	raw, _, err := ipJSON(ctx, "link", "show", "dev", iface)
	if err != nil {
		return 0, fmt.Errorf("no interface %s", iface)
	}
	var l []struct {
		MTU int `json:"mtu"`
	}
	if json.Unmarshal(raw, &l) != nil || len(l) == 0 || l[0].MTU == 0 {
		return 0, fmt.Errorf("the MTU of %s is not known", iface)
	}
	return l[0].MTU, nil
}

func pingPMTU(ctx context.Context, a netip.Addr, iface string, mtu int) (*agentapi.PMTUResponse, error) {
	own, err := interfaceMTU(ctx, iface)
	if err != nil {
		return nil, err
	}
	if mtu == 0 {
		mtu = own
	}
	hdr := 28 // IPv4 20 + ICMP 8
	cmdName := "ping"
	if a.Is6() {
		hdr = 48 // IPv6 40 + ICMPv6 8
	}
	if mtu < 576 || mtu > 65535 || mtu-hdr < 0 {
		return nil, errors.New("the MTU to test must be between 576 and 65535")
	}
	args := []string{"-c", "3", "-W", "2", "-i", "0.3", "-M", "do", "-s", strconv.Itoa(mtu - hdr), "-I", iface, a.String()}
	raw, _ := exec.CommandContext(ctx, cmdName, args...).CombinedOutput()
	return parsePing(string(raw), iface, own, mtu), nil
}

// parsePing reads iputils ping's summary.
func parsePing(out, iface string, own, mtu int) *agentapi.PMTUResponse {
	r := &agentapi.PMTUResponse{Interface: iface, InterfaceMTU: own, TestedMTU: mtu, Sent: 3}
	if m := pingRecv.FindStringSubmatch(out); m != nil {
		r.Sent, _ = strconv.Atoi(m[1])
		r.Received, _ = strconv.Atoi(m[2])
	}
	if m := pingMTURe.FindStringSubmatch(out); m != nil {
		r.SeenMTU, _ = strconv.Atoi(m[1])
	}
	switch {
	case r.Received > 0 && r.Received == r.Sent:
		r.Result, r.Detail = "ok", fmt.Sprintf("%d of %d don't-fragment packets of %d bytes were answered: the path carries this size.", r.Received, r.Sent, mtu)
	case r.SeenMTU > 0 || strings.Contains(out, "Frag needed") || strings.Contains(out, "too long") || strings.Contains(out, "Message too long"):
		r.Result = "too_big"
		r.Detail = fmt.Sprintf("%d-byte packets with the don't-fragment bit don't fit", mtu)
		if r.SeenMTU > 0 {
			r.Detail += fmt.Sprintf(": the smallest MTU on the path is %d", r.SeenMTU)
		}
		r.Detail += ". Set the same MTU on both ends of the link (or ignore the MTU check in OSPF as a stopgap)."
	case r.Received == 0 && strings.Contains(out, "packets transmitted"):
		r.Result, r.Detail = "no_answer", fmt.Sprintf("No answer to %d-byte don't-fragment pings. A router that drops oversized packets silently looks like this, so does ICMP filtering: try a smaller size to tell them apart.", mtu)
	case r.Received > 0:
		r.Result, r.Detail = "no_answer", fmt.Sprintf("Only %d of %d packets of %d bytes were answered: the path is lossy or drops some.", r.Received, r.Sent, mtu)
	default:
		r.Result, r.Detail = "error", strings.TrimSpace(firstLine(out))
	}
	return r
}
