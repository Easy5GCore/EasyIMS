package ims

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha1"
	"encoding/binary"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

// The optional ePDG check (ADR-0028; Wi-Fi Calling and Health pages, off
// by default). It is read-only: it resolves the ePDG name the way a phone
// does and sends one IKEv2 IKE_SA_INIT (RFC 7296 1.2) to each address,
// then stops. No IKE_AUTH follows, so no tunnel or session is set up; the
// ePDG drops its half-open state after its own timeout. Results are kept
// for a minute, so reloading the page does not send more.

// EPDGProbeResult is the last ePDG check.
type EPDGProbeResult struct {
	CheckedAt time.Time `json:"checked_at"`
	// Target is what was checked: the configured address or name, else the
	// PLMN's ePDG name.
	Target string `json:"target"`
	// FromPLMN says Target is the name phones build from the PLMN.
	FromPLMN bool      `json:"from_plmn"`
	DNS      *EPDGDNS  `json:"dns,omitempty" required:"false"`
	IKE      []IKEPing `json:"ike"`
	// Status sums it up: ok (an address answered with an accepted
	// proposal), warn, fail.
	Status  string `json:"status" enum:"ok,warn,fail"`
	Summary string `json:"summary"`
	// Diagnosis is the cause when no address answered IKE: the route to
	// the ePDG and what the exchange showed (set by Health).
	Diagnosis *agentapi.DiagResult `json:"diagnosis,omitempty" required:"false"`
}

// EPDGDNS is the name lookup.
type EPDGDNS struct {
	Name string `json:"name"`
	// Resolver is the DNS server asked ("" for this host's resolver).
	Resolver  string   `json:"resolver"`
	Addresses []string `json:"addresses"`
	Error     string   `json:"error,omitempty" required:"false"`
}

// IKEPing is one IKE_SA_INIT exchange.
type IKEPing struct {
	Address string `json:"address" doc:"ip:port"`
	// Result: ok (the ePDG chose a proposal), no_proposal_chosen,
	// invalid_ke_payload (it wants a Diffie-Hellman group not offered),
	// error_notify (another error), no_answer, unreachable (ICMP port
	// unreachable: the host is up, nothing listens), no_route (this host has
	// no route to the address), bad_reply (not IKEv2).
	Result string `json:"result" enum:"ok,no_proposal_chosen,invalid_ke_payload,error_notify,no_answer,unreachable,no_route,bad_reply"`
	Detail string `json:"detail"`
	RTTMs  int64  `json:"rtt_ms"`
	// Chosen is the proposal the ePDG accepted, when it did.
	Chosen []string `json:"chosen"`
	// NATT: the ePDG answered with NAT detection payloads, so it supports
	// NAT traversal (UDP 4500), which phones behind home routers need.
	NATT bool `json:"nat_t" doc:"The ePDG supports NAT traversal (it sent NAT detection payloads)"`
}

type probeCache struct {
	mu  sync.Mutex
	key string
	at  time.Time
	res *EPDGProbeResult
}

// probeTTL is how long a check result is reused.
const probeTTL = time.Minute

// EPDGCheck runs the ePDG check of site s, or returns the last result
// when the same check ran less than a minute ago. nil when it is off.
func (p *Provisioner) EPDGCheck(ctx context.Context, s Site) *EPDGProbeResult {
	if !s.WiFi.Probe.Enabled {
		return nil
	}
	key := s.WiFi.Probe.Address + "|" + s.WiFi.Probe.Resolver + "|" + s.EPDGName()
	c := &p.epdgProbe
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.res != nil && c.key == key && time.Since(c.at) < probeTTL {
		return c.res
	}
	r := ProbeEPDG(ctx, s, 5*time.Second)
	c.key, c.at, c.res = key, time.Now(), r
	return r
}

// dnsPort is the resolver port (tests change it).
var dnsPort = "53"

// ProbeEPDG resolves the ePDG and sends each address an IKE_SA_INIT,
// within budget.
func ProbeEPDG(ctx context.Context, s Site, budget time.Duration) *EPDGProbeResult {
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	r := &EPDGProbeResult{CheckedAt: time.Now().UTC(), IKE: []IKEPing{}}
	target := s.WiFi.Probe.Address
	if target == "" {
		target, r.FromPLMN = s.EPDGName(), true
	}
	r.Target = target
	var addrs []netip.Addr
	if a, err := netip.ParseAddr(target); err == nil {
		addrs = []netip.Addr{a}
	} else {
		d := &EPDGDNS{Name: target, Resolver: s.WiFi.Probe.Resolver, Addresses: []string{}}
		r.DNS = d
		res := net.DefaultResolver
		if d.Resolver != "" {
			server := net.JoinHostPort(d.Resolver, dnsPort)
			res = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
				var dl net.Dialer
				return dl.DialContext(ctx, network, server)
			}}
		}
		dctx, dcancel := context.WithTimeout(ctx, 2*time.Second)
		ips, err := res.LookupNetIP(dctx, "ip", target)
		dcancel()
		if err != nil {
			d.Error = dnsError(err)
		}
		for _, ip := range ips {
			ip = ip.Unmap()
			d.Addresses = append(d.Addresses, ip.String())
			if ip.IsLoopback() || ip.IsUnspecified() {
				// Public DNS answers 127.0.0.1 for the ePDG names of test
				// PLMNs such as 001-01: a sinkhole, never probed.
				d.Error = "the name resolves to " + ip.String() + ", a sinkhole (public DNS does this for test PLMNs such as 001-01), not an ePDG"
				continue
			}
			addrs = append(addrs, ip)
		}
	}
	if len(addrs) > 4 {
		addrs = addrs[:4]
	}
	var wg sync.WaitGroup
	pings := make([]IKEPing, len(addrs))
	for i, a := range addrs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			pings[i] = ikePing(ctx, netip.AddrPortFrom(a, 500))
		}()
	}
	wg.Wait()
	r.IKE = append(r.IKE, pings...)
	r.Status, r.Summary = summarizeProbe(r)
	return r
}

func dnsError(err error) string {
	var de *net.DNSError
	if errors.As(err, &de) {
		switch {
		case de.IsNotFound:
			return "no such name (NXDOMAIN or no address records): the resolver doesn't serve the ePDG name"
		case de.IsTimeout:
			return "the DNS server did not answer"
		}
		return de.Err
	}
	return err.Error()
}

func summarizeProbe(r *EPDGProbeResult) (string, string) {
	if r.DNS != nil && len(r.IKE) == 0 {
		where := "this host's resolver"
		if r.DNS.Resolver != "" {
			where = "DNS server " + r.DNS.Resolver
		}
		if len(r.DNS.Addresses) > 0 {
			return "fail", fmt.Sprintf("%s answers %s with %s, a sinkhole, not an ePDG. Public DNS does this for test PLMNs such as 001-01. Phones on Wi-Fi resolve the name through the Wi-Fi network's DNS: that resolver must answer it with the ePDG's address, or phones need a static ePDG address.", where, r.DNS.Name, strings.Join(r.DNS.Addresses, ", "))
		}
		return "fail", fmt.Sprintf("%s does not resolve %s (%s). Phones on Wi-Fi resolve it through the Wi-Fi network's DNS: that resolver must answer for it, or phones need a static ePDG address.", where, r.DNS.Name, r.DNS.Error)
	}
	ok, answered := 0, 0
	for _, p := range r.IKE {
		switch p.Result {
		case "ok":
			ok++
			answered++
		case "no_proposal_chosen", "invalid_ke_payload", "error_notify":
			answered++
		}
	}
	switch {
	case ok == len(r.IKE) && ok > 0:
		return "ok", fmt.Sprintf("The ePDG answers IKEv2 and accepts a proposal phones offer (%d address(es)).", ok)
	case ok > 0:
		return "warn", fmt.Sprintf("%d of %d ePDG address(es) accept a proposal phones offer; phones that pick another address fail.", ok, len(r.IKE))
	case answered > 0:
		return "fail", "The ePDG answers IKEv2 but refuses the proposals phones commonly offer: widen its IKE proposals (AES-CBC or AES-GCM, SHA-1/SHA-2, MODP-1024/2048)."
	}
	var refused, noRoute, silent int
	for _, p := range r.IKE {
		switch p.Result {
		case "unreachable":
			refused++
		case "no_route":
			noRoute++
		case "no_answer":
			silent++
		}
	}
	switch {
	case refused > 0 && noRoute == 0 && silent == 0:
		return "fail", "ICMP port unreachable: the ePDG's host is up, but nothing listens on UDP 500. Is the ePDG running? (A service that keeps crashing and restarting looks like this too: check its logs.)"
	case noRoute > 0 && refused == 0 && silent == 0:
		return "fail", "No route to the ePDG's address from this host: the network it lives on isn't reachable. Check the routing status (OSPF/BGP neighbors, MTU) and static routes."
	case silent > 0 && refused == 0 && noRoute == 0:
		return "fail", "No answer on UDP 500 and no ICMP error: the ePDG's host is down, or a firewall between drops the packets (a host that is up with nothing listening would have answered with ICMP port unreachable)."
	}
	return "fail", "No ePDG address answered IKE_SA_INIT on UDP 500 from this host (some refused, some had no route or stayed silent: see each address)."
}

// IKEv2 numbers (RFC 7296 3, IANA "IKEv2 Parameters").
const (
	ikeSA, ikeKE, ikeNonce, ikeNotify, ikeVendor = 33, 34, 40, 41, 43
	ikeSAInit                                    = 34
	notifyNoProposal, notifyInvalidKE            = 14, 17
	notifyNATSrc, notifyNATDst, notifyCookie     = 16388, 16389, 16390
)

var ikeNames = map[int]map[int]string{
	1: {3: "3DES", 12: "AES-CBC", 13: "AES-CTR", 18: "AES-CCM-8", 19: "AES-GCM-8", 20: "AES-GCM-16"},
	2: {1: "PRF-HMAC-MD5", 2: "PRF-HMAC-SHA1", 4: "PRF-AES128-XCBC", 5: "PRF-HMAC-SHA2-256", 6: "PRF-HMAC-SHA2-384", 7: "PRF-HMAC-SHA2-512"},
	3: {1: "HMAC-MD5-96", 2: "HMAC-SHA1-96", 5: "AES-XCBC-96", 12: "HMAC-SHA2-256-128", 13: "HMAC-SHA2-384-192", 14: "HMAC-SHA2-512-256"},
	4: {2: "MODP-1024", 5: "MODP-1536", 14: "MODP-2048", 19: "ECP-256", 20: "ECP-384", 31: "Curve25519"},
}

var notifyNames = map[int]string{1: "UNSUPPORTED_CRITICAL_PAYLOAD", 4: "INVALID_IKE_SPI", 5: "INVALID_MAJOR_VERSION", 7: "INVALID_SYNTAX",
	14: "NO_PROPOSAL_CHOSEN", 17: "INVALID_KE_PAYLOAD", 43: "TEMPORARY_FAILURE"}

type transform struct{ typ, id, keyLen int }

// probeProposals are what phones commonly offer (AOSP's defaults:
// AES-CBC, SHA-1/SHA-2/AES-XCBC, MODP-1024/1536/2048), plus AES-GCM and
// ECP-256.
var probeProposals = [][]transform{
	{{1, 12, 128}, {1, 12, 256}, {2, 5, 0}, {2, 2, 0}, {3, 12, 0}, {3, 2, 0}, {3, 5, 0}, {4, 14, 0}, {4, 2, 0}, {4, 5, 0}, {4, 19, 0}},
	{{1, 20, 128}, {1, 20, 256}, {2, 5, 0}, {2, 2, 0}, {4, 14, 0}, {4, 19, 0}},
}

func ikePing(ctx context.Context, to netip.AddrPort) IKEPing {
	p := IKEPing{Address: to.String(), Chosen: []string{}}
	group := 14
	var cookie []byte
	for attempt := 0; attempt < 3; attempt++ {
		var spi [8]byte
		_, _ = rand.Read(spi[:])
		pkt, err := buildSAInit(spi, group, cookie, to)
		if err != nil {
			p.Result, p.Detail = "bad_reply", err.Error()
			return p
		}
		reply, rtt, err := exchangeUDP(ctx, to, pkt)
		p.RTTMs = rtt.Milliseconds()
		if err != nil {
			switch {
			case errors.Is(err, syscall.ECONNREFUSED):
				p.Result, p.Detail = "unreachable", "ICMP port unreachable: the host is up but nothing listens on UDP 500 at this address (is the ePDG running?)"
			case isNoRoute(err):
				p.Result, p.Detail = "no_route", "this host has no route to this address (or a router answered ICMP network/host unreachable): check the routing status"
			default:
				p.Result, p.Detail = "no_answer", "no answer to IKE_SA_INIT on UDP 500 (three tries) and no ICMP error either: a firewall drops it, or the host is down"
			}
			return p
		}
		a, err := parseSAInitReply(reply, spi)
		if err != nil {
			p.Result, p.Detail = "bad_reply", err.Error()
			return p
		}
		switch {
		case a.cookie != nil && cookie == nil:
			cookie = a.cookie // RFC 7296 2.6: send it again with the cookie
			continue
		case a.notify == notifyInvalidKE && a.wantGroup != 0 && a.wantGroup != group && supportedGroup(a.wantGroup) && attempt < 2:
			group = a.wantGroup
			continue
		case a.notify == notifyNoProposal:
			p.Result, p.Detail = "no_proposal_chosen", "NO_PROPOSAL_CHOSEN: the ePDG accepts none of the proposals phones commonly offer (AES-CBC/AES-GCM, SHA-1/SHA-2, MODP-1024/1536/2048, ECP-256)"
		case a.notify == notifyInvalidKE:
			p.Result, p.Detail = "invalid_ke_payload", fmt.Sprintf("INVALID_KE_PAYLOAD: the ePDG wants Diffie-Hellman group %d (%s), which phones don't commonly offer", a.wantGroup, nameOr(4, a.wantGroup))
		case a.notify != 0 && a.notify < 16384:
			p.Result, p.Detail = "error_notify", "the ePDG refused IKE_SA_INIT with "+notifyName(a.notify)
		case len(a.chosen) > 0:
			p.Result, p.Chosen, p.NATT = "ok", a.chosen, a.nat
			p.Detail = "IKE_SA_INIT answered with " + strings.Join(a.chosen, ", ")
			if group != 14 {
				p.Detail += fmt.Sprintf(" (after asking for group %d)", group)
			}
		default:
			p.Result, p.Detail = "bad_reply", "an IKE_SA_INIT reply without a chosen proposal"
		}
		return p
	}
	p.Result, p.Detail = "error_notify", "the ePDG kept asking for another cookie or group"
	return p
}

// isNoRoute is an ICMP network or host unreachable (from a router), or
// the kernel having no route at all.
func isNoRoute(err error) bool {
	return errors.Is(err, syscall.ENETUNREACH) || errors.Is(err, syscall.EHOSTUNREACH) || errors.Is(err, syscall.ENETDOWN)
}

func supportedGroup(g int) bool { return g == 2 || g == 5 || g == 14 || g == 19 || g == 31 }

func nameOr(typ, id int) string {
	if n, ok := ikeNames[typ][id]; ok {
		return n
	}
	return "transform " + strconv.Itoa(id)
}

func notifyName(t int) string {
	if n, ok := notifyNames[t]; ok {
		return n
	}
	return "notify type " + strconv.Itoa(t)
}

// exchangeUDP sends pkt and waits for one reply, retransmitting after 1 s
// and 2 s (RFC 7296 2.1 leaves the timers to the initiator).
func exchangeUDP(ctx context.Context, to netip.AddrPort, pkt []byte) ([]byte, time.Duration, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "udp", to.String())
	if err != nil {
		return nil, 0, err
	}
	defer conn.Close()
	buf := make([]byte, 4096)
	start := time.Now()
	for i, wait := range []time.Duration{time.Second, 2 * time.Second, 2 * time.Second} {
		if i > 0 && ctx.Err() != nil {
			break
		}
		sent := time.Now()
		if _, err := conn.Write(pkt); err != nil {
			return nil, 0, err
		}
		deadline := sent.Add(wait)
		if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
			deadline = dl
		}
		_ = conn.SetReadDeadline(deadline)
		n, err := conn.Read(buf)
		if err == nil {
			return buf[:n], time.Since(sent), nil
		}
		if errors.Is(err, syscall.ECONNREFUSED) || isNoRoute(err) {
			return nil, time.Since(start), err
		}
	}
	return nil, time.Since(start), errors.New("timeout")
}

// RFC 3526 group 14 and RFC 2409 group 2 primes; the generator is 2.
var (
	modp2048 = mustHex("FFFFFFFFFFFFFFFFC90FDAA22168C234C4C6628B80DC1CD129024E088A67CC74020BBEA63B139B22514A08798E3404DDEF9519B3CD3A431B302B0A6DF25F14374FE1356D6D51C245E485B576625E7EC6F44C42E9A637ED6B0BFF5CB6F406B7EDEE386BFB5A899FA5AE9F24117C4B1FE649286651ECE45B3DC2007CB8A163BF0598DA48361C55D39A69163FA8FD24CF5F83655D23DCA3AD961C62F356208552BB9ED529077096966D670C354E4ABC9804F1746C08CA18217C32905E462E36CE3BE39E772C180E86039B2783A2EC07A28FB5C55DF06F4C52C9DE2BCBF6955817183995497CEA956AE515D2261898FA051015728E5A8AACAA68FFFFFFFFFFFFFFFF")
	modp1024 = mustHex("FFFFFFFFFFFFFFFFC90FDAA22168C234C4C6628B80DC1CD129024E088A67CC74020BBEA63B139B22514A08798E3404DDEF9519B3CD3A431B302B0A6DF25F14374FE1356D6D51C245E485B576625E7EC6F44C42E9A637ED6B0BFF5CB6F406B7EDEE386BFB5A899FA5AE9F24117C4B1FE649286651ECE65381FFFFFFFFFFFFFFFF")
	modp1536 = mustHex("FFFFFFFFFFFFFFFFC90FDAA22168C234C4C6628B80DC1CD129024E088A67CC74020BBEA63B139B22514A08798E3404DDEF9519B3CD3A431B302B0A6DF25F14374FE1356D6D51C245E485B576625E7EC6F44C42E9A637ED6B0BFF5CB6F406B7EDEE386BFB5A899FA5AE9F24117C4B1FE649286651ECE45B3DC2007CB8A163BF0598DA48361C55D39A69163FA8FD24CF5F83655D23DCA3AD961C62F356208552BB9ED529077096966D670C354E4ABCA237327FFFFFFFFFFFFFFFF")
)

func mustHex(s string) *big.Int {
	n, ok := new(big.Int).SetString(s, 16)
	if !ok {
		panic("bad prime")
	}
	return n
}

// keData is a valid public value for the group (the private key is
// thrown away: the exchange never gets further).
func keData(group int) ([]byte, error) {
	modp := func(p *big.Int) ([]byte, error) {
		x, err := rand.Int(rand.Reader, new(big.Int).Sub(p, big.NewInt(3)))
		if err != nil {
			return nil, err
		}
		x.Add(x, big.NewInt(2))
		return new(big.Int).Exp(big.NewInt(2), x, p).FillBytes(make([]byte, (p.BitLen()+7)/8)), nil
	}
	switch group {
	case 2:
		return modp(modp1024)
	case 5:
		return modp(modp1536)
	case 14:
		return modp(modp2048)
	case 19:
		k, err := ecdh.P256().GenerateKey(rand.Reader)
		if err != nil {
			return nil, err
		}
		return k.PublicKey().Bytes()[1:], nil // RFC 5903 7: x | y, no 0x04
	case 31:
		k, err := ecdh.X25519().GenerateKey(rand.Reader)
		if err != nil {
			return nil, err
		}
		return k.PublicKey().Bytes(), nil
	}
	return nil, fmt.Errorf("group %d is not supported", group)
}

func payload(next byte, body []byte) []byte {
	b := make([]byte, 4, 4+len(body))
	b[0] = next
	binary.BigEndian.PutUint16(b[2:], uint16(4+len(body)))
	return append(b, body...)
}

func natHash(spi [8]byte, ap netip.AddrPort) []byte {
	h := sha1.New()
	h.Write(spi[:])
	h.Write(make([]byte, 8))
	h.Write(ap.Addr().AsSlice())
	var port [2]byte
	binary.BigEndian.PutUint16(port[:], ap.Port())
	h.Write(port[:])
	return h.Sum(nil)
}

func notifyBody(typ int, data []byte) []byte {
	b := []byte{0, 0, 0, 0}
	binary.BigEndian.PutUint16(b[2:], uint16(typ))
	return append(b, data...)
}

// buildSAInit builds an IKE_SA_INIT request: [N(COOKIE)], SA, KE, Ni,
// N(NAT_DETECTION_SOURCE_IP), N(NAT_DETECTION_DESTINATION_IP). The source
// NAT hash is of an unspecified address, so the ePDG sees a NAT, as it
// would for most phones on Wi-Fi.
func buildSAInit(spi [8]byte, group int, cookie []byte, to netip.AddrPort) ([]byte, error) {
	var sa []byte
	for i, prop := range probeProposals {
		var ts []byte
		for j, t := range prop {
			tb := []byte{3, 0, 0, 0, byte(t.typ), 0, 0, 0}
			if j == len(prop)-1 {
				tb[0] = 0
			}
			binary.BigEndian.PutUint16(tb[6:], uint16(t.id))
			if t.keyLen > 0 {
				tb = append(tb, 0x80, 14, byte(t.keyLen>>8), byte(t.keyLen))
			}
			binary.BigEndian.PutUint16(tb[2:], uint16(len(tb)))
			ts = append(ts, tb...)
		}
		pb := []byte{2, 0, 0, 0, byte(i + 1), 1, 0, byte(len(prop))}
		if i == len(probeProposals)-1 {
			pb[0] = 0
		}
		binary.BigEndian.PutUint16(pb[2:], uint16(8+len(ts)))
		sa = append(sa, append(pb, ts...)...)
	}
	ke, err := keData(group)
	if err != nil {
		return nil, err
	}
	keBody := make([]byte, 4, 4+len(ke))
	binary.BigEndian.PutUint16(keBody, uint16(group))
	keBody = append(keBody, ke...)
	nonce := make([]byte, 32)
	_, _ = rand.Read(nonce)
	src := natHash(spi, netip.AddrPortFrom(netip.IPv4Unspecified(), 500))
	if to.Addr().Is6() {
		src = natHash(spi, netip.AddrPortFrom(netip.IPv6Unspecified(), 500))
	}
	var body []byte
	first := byte(ikeSA)
	if cookie != nil {
		first = ikeNotify
		body = append(body, payload(ikeSA, notifyBody(notifyCookie, cookie))...)
	}
	body = append(body, payload(ikeKE, sa)...)
	body = append(body, payload(ikeNonce, keBody)...)
	body = append(body, payload(ikeNotify, nonce)...)
	body = append(body, payload(ikeNotify, notifyBody(notifyNATSrc, src))...)
	body = append(body, payload(0, notifyBody(notifyNATDst, natHash(spi, to)))...)
	hdr := make([]byte, 28)
	copy(hdr, spi[:])
	hdr[16], hdr[17], hdr[18], hdr[19] = first, 0x20, ikeSAInit, 0x08
	binary.BigEndian.PutUint32(hdr[24:], uint32(28+len(body)))
	return append(hdr, body...), nil
}

type saInitReply struct {
	chosen    []string
	notify    int
	wantGroup int
	cookie    []byte
	nat       bool
}

func parseSAInitReply(b []byte, spi [8]byte) (*saInitReply, error) {
	if len(b) < 28 {
		return nil, errors.New("a reply too short for IKEv2")
	}
	if string(b[:8]) != string(spi[:]) {
		return nil, errors.New("a reply for another exchange")
	}
	if b[17]>>4 != 2 {
		return nil, fmt.Errorf("a reply of IKE version %d, not 2", b[17]>>4)
	}
	if b[18] != ikeSAInit || b[19]&0x20 == 0 {
		return nil, errors.New("not an IKE_SA_INIT response")
	}
	l := int(binary.BigEndian.Uint32(b[24:]))
	if l > len(b) || l < 28 {
		return nil, errors.New("a truncated IKEv2 reply")
	}
	a := &saInitReply{chosen: []string{}}
	next, off := int(b[16]), 28
	for next != 0 {
		if off+4 > l {
			return nil, errors.New("a malformed IKEv2 payload")
		}
		plen := int(binary.BigEndian.Uint16(b[off+2:]))
		if plen < 4 || off+plen > l {
			return nil, errors.New("a malformed IKEv2 payload length")
		}
		body := b[off+4 : off+plen]
		switch next {
		case ikeSA:
			a.chosen = parseChosen(body)
		case ikeNotify:
			if len(body) >= 4 {
				spiSize := int(body[1])
				t := int(binary.BigEndian.Uint16(body[2:]))
				data := body[min(4+spiSize, len(body)):]
				switch {
				case t == notifyCookie:
					a.cookie = append([]byte(nil), data...)
				case t == notifyNATSrc || t == notifyNATDst:
					a.nat = true // the ePDG does NAT detection (NAT-T, IR.51 4.4)
				case t < 16384 && a.notify == 0:
					a.notify = t
					if t == notifyInvalidKE && len(data) >= 2 {
						a.wantGroup = int(binary.BigEndian.Uint16(data))
					}
				}
			}
		}
		next, off = int(b[off]), off+plen
	}
	return a, nil
}

func parseChosen(sa []byte) []string {
	out := []string{}
	if len(sa) < 8 {
		return out
	}
	plen := int(binary.BigEndian.Uint16(sa[2:]))
	if plen > len(sa) || plen < 8 {
		return out
	}
	spiSize := int(sa[6])
	n := int(sa[7])
	off := 8 + spiSize
	for i := 0; i < n && off+8 <= plen; i++ {
		tlen := int(binary.BigEndian.Uint16(sa[off+2:]))
		if tlen < 8 || off+tlen > plen {
			break
		}
		typ := int(sa[off+4])
		id := int(binary.BigEndian.Uint16(sa[off+6:]))
		name := nameOr(typ, id)
		if tlen >= 12 && sa[off+8] == 0x80 && sa[off+9] == 14 {
			name += "-" + strconv.Itoa(int(binary.BigEndian.Uint16(sa[off+10:])))
		}
		out = append(out, name)
		off += tlen
	}
	return out
}
