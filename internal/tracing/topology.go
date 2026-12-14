package tracing

import (
	"net"
	"net/netip"
	"slices"
	"strings"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/ims"
	"github.com/paulmataruso/easyims/internal/tracing/wire"
)

// IMS function names used as ladder columns.
const (
	RoleUE    = "UE"
	RolePCSCF = "P-CSCF"
	RoleICSCF = "I-CSCF"
	RoleSCSCF = "S-CSCF"
	RoleHSS   = "HSS"
	RoleTAS   = "AS/TAS"
	RolePCRF  = "PCRF"
	RoleSMSC  = "SMSC"
	RoleOCS   = "OCS"
	// RolePSTN is the PSTN gateway (IBCF/MGCF); RoleCarrier is a SIP trunk
	// carrier on its far side.
	RolePSTN    = "PSTN GW"
	RoleCarrier = "Carrier"
)

// columnOrder is the left-to-right order of the ladder.
var columnOrder = []string{RoleUE, RolePCSCF, RoleICSCF, RoleSCSCF, RolePSTN, RoleCarrier, RoleTAS, RoleSMSC, RoleHSS, RolePCRF, RolePCF, RoleOCS}

// roleUnits are the systemd units whose logs explain a role's behaviour.
var roleUnits = map[string][]string{
	RolePCSCF: {"kamailio-pcscf.service"},
	RoleICSCF: {"kamailio-icscf.service"},
	RoleSCSCF: {"kamailio-scscf.service"},
	RoleHSS:   {"pyhss-diameter.service", "pyhss-hss.service"},
	RolePSTN:  {"asterisk.service"},
	RoleTAS:   {"kamailio-tas.service", "easyims-mmtel.service", "asterisk-conference.service", "asterisk-voicemail.service"},
}

// nodeRoles maps siptrace HEP capture ids / node names to roles.
var nodeRoles = map[string]string{"pcscf": RolePCSCF, "icscf": RoleICSCF, "scscf": RoleSCSCF, "pstn": RolePSTN, "tas": RoleTAS}

// captureIDs are the HEP capture ids set in the CSCF templates and the
// PSTN gateway's hep.conf.
var captureIDs = map[uint32]string{101: "pcscf", 102: "icscf", 103: "scscf", ims.HEPCaptureIDPSTN: "pstn", ims.HEPCaptureIDTAS: "tas"}

// topology resolves addresses to IMS functions from the saved site.
type topology struct {
	byAddr   map[netip.AddrPort]string
	byIP     map[netip.Addr]string
	hostRole map[string]string // Diameter identity (FQDN) → role
	sip      []agentapi.CapturePorts
	diameter []agentapi.CapturePorts
	pstn     bool // the PSTN gateway is on
	tas      bool // the built-in TAS is on
	// pstnIMS is the gateway's IMS-side address and trunks its carrier
	// trunks, to put right what Asterisk's HEP says about its own side.
	pstnIMS netip.AddrPort
	trunks  []trunk
	// pcscf is the P-CSCF's SIP address, pcscfN5 its N5 end (the SIP
	// address with the N5 notification listener's port) and n5 the SCP it
	// sends N5 to: pcscfN5 and n5 are the two ends of the N5 records the
	// P-CSCF reports.
	pcscf, pcscfN5, n5 netip.AddrPort
}

// trunk is one carrier trunk: the gateway's address for it and the
// carrier's addresses, where they are literal (FQDNs resolve later).
type trunk struct {
	name  string
	bind  netip.AddrPort
	peers []netip.Prefix
}

// carrierName names the carrier a literal address belongs to, if any.
func (t *topology) carrierName(a netip.Addr) string {
	for _, tr := range t.trunks {
		for _, p := range tr.peers {
			if p.Contains(a.Unmap()) {
				return tr.name
			}
		}
	}
	return ""
}

// sipRoles are the functions that speak SIP. A SIP message's address that
// matches another function by IP only (the lab's PCRF host also runs a
// test carrier) is not that function.
var sipRoles = map[string]bool{RolePCSCF: true, RoleICSCF: true, RoleSCSCF: true, RoleTAS: true, RoleSMSC: true, RolePSTN: true}

// roleProto is role for a message of proto. N5 has two ends only: the
// P-CSCF, and the PCF (through the SCP) at the other.
func (t *topology) roleProto(ap netip.AddrPort, proto string) string {
	ap = netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port())
	r, ok := t.byAddr[ap]
	if !ok {
		r = t.byIP[ap.Addr()]
	}
	switch {
	case proto == "n5" && r != RolePCSCF:
		return RolePCF
	case !ok && proto == "sip" && !sipRoles[r]:
		return ""
	}
	return r
}

// fixPSTN corrects the gateway's own side of a message Asterisk mirrored.
// res_hep_pjsip reports a guess, not the transport the message used: the
// interface the kernel would pick and the first UDP transport's port
// (127.0.0.1:5060 towards the I-CSCF, the host address with port 5060
// towards a carrier, which is the P-CSCF's address). The peer side is
// right, and tells which leg it is.
func (t *topology) fixPSTN(src, dst netip.AddrPort) (netip.AddrPort, netip.AddrPort) {
	if t == nil || !t.pstn {
		return src, dst
	}
	for _, tr := range t.trunks {
		for _, p := range tr.peers {
			switch {
			case p.Contains(dst.Addr()):
				return tr.bind, dst
			case p.Contains(src.Addr()):
				return src, tr.bind
			}
		}
	}
	ims := func(a netip.AddrPort) bool {
		r := t.byAddr[a]
		return r == RolePCSCF || r == RoleICSCF || r == RoleSCSCF || r == RoleTAS || r == RoleSMSC
	}
	switch {
	case src.Addr().IsLoopback() && ims(dst):
		return t.pstnIMS, dst
	case dst.Addr().IsLoopback() && ims(src):
		return src, t.pstnIMS
	}
	// A carrier known by name only: the gateway's side is the one on a
	// trunk's address.
	for _, tr := range t.trunks {
		switch {
		case src.Addr() == tr.bind.Addr():
			return tr.bind, dst
		case dst.Addr() == tr.bind.Addr():
			return src, tr.bind
		}
	}
	return src, dst
}

func newTopology(site ims.Site) *topology {
	site.Normalize()
	t := &topology{byAddr: map[netip.AddrPort]string{}, byIP: map[netip.Addr]string{}, hostRole: map[string]string{}}
	ipRoles := map[netip.Addr][]string{}
	// addPort maps one address; add also lets the IP alone stand for the
	// role when no other function shares it.
	addPort := func(role, ip string, port int, kind string, byIP bool) {
		a, err := netip.ParseAddr(ip)
		if err != nil {
			return
		}
		a = a.Unmap()
		if byIP && !slices.Contains(ipRoles[a], role) {
			ipRoles[a] = append(ipRoles[a], role)
		}
		if port <= 0 || port > 65535 {
			return
		}
		t.byAddr[netip.AddrPortFrom(a, uint16(port))] = role
		list := &t.sip
		if kind == "diameter" {
			list = &t.diameter
		}
		if !slices.ContainsFunc(*list, func(p agentapi.CapturePorts) bool { return p.From == port }) {
			*list = append(*list, agentapi.CapturePorts{From: port, To: port, Kind: kind})
		}
	}
	add := func(role, ip string, port int, kind string) { addPort(role, ip, port, kind, true) }
	add(RolePCSCF, site.PCSCF.IP, site.PCSCF.Port, "sip")
	if a, err := netip.ParseAddr(site.PCSCF.IP); err == nil && site.PCSCF.Port > 0 && site.PCSCF.Port <= 65535 {
		t.pcscf = netip.AddrPortFrom(a.Unmap(), uint16(site.PCSCF.Port))
	}
	if site.PCSCF.IPsec {
		// Every protected port pair, not just the first: each UE gets its
		// own (5100+n, 6100+n).
		for n := range max(site.PCSCF.IPsecMaxConn, 1) {
			add(RolePCSCF, site.PCSCF.IP, site.PCSCF.IPsecClientPort+n, "sip")
			add(RolePCSCF, site.PCSCF.IP, site.PCSCF.IPsecServerPort+n, "sip")
		}
	}
	add(RolePCSCF, site.PCSCF.CoreAddr(), site.PCSCF.DiameterPort, "diameter")
	add(RoleICSCF, site.ICSCF.IP, site.ICSCF.Port, "sip")
	add(RoleICSCF, site.ICSCF.IP, site.ICSCF.DiameterPort, "diameter")
	add(RoleSCSCF, site.SCSCF.IP, site.SCSCF.Port, "sip")
	add(RoleSCSCF, site.SCSCF.IP, site.SCSCF.DiameterPort, "diameter")
	add(RoleHSS, site.HSS.IP, site.HSS.DiameterPort, "diameter")
	t.tas = site.MMTel.Enabled
	if site.MMTel.Enabled {
		add(RoleTAS, site.MMTel.IP, site.MMTel.Port, "sip")
	} else if site.SCSCF.ASIP != "" {
		add(RoleTAS, site.SCSCF.ASIP, site.SCSCF.ASPort, "sip")
	}
	if site.Rx.Enabled {
		add(RolePCRF, site.Rx.PeerIP, site.Rx.Port, "diameter")
		if site.Rx.PeerFQDN != "" {
			t.hostRole[strings.ToLower(site.Rx.PeerFQDN)] = RolePCRF
		}
	}
	if site.SMSC.Enabled {
		add(RoleSMSC, site.SMSC.IP, site.SMSC.Port, "sip")
	}
	// The SCP by its address and port only: it is no capture port, and its
	// host often runs the PCRF too.
	if a, err := netip.ParseAddr(site.N5.SCPIP); err == nil && site.N5.Enabled && site.N5.SCPPort > 0 && site.N5.SCPPort <= 65535 {
		t.n5 = netip.AddrPortFrom(a.Unmap(), uint16(site.N5.SCPPort))
		if _, taken := t.byAddr[t.n5]; !taken {
			t.byAddr[t.n5] = RolePCF
		}
	}
	// The P-CSCF's N5 end: its address with the notification listener's
	// port (no capture port either). Its N5 requests leave from ephemeral
	// ports; the listener is the port the PCF knows it by.
	if a, err := netip.ParseAddr(site.PCSCF.CoreAddr()); err == nil && site.N5.Enabled && site.N5.BindPort > 0 && site.N5.BindPort <= 65535 {
		t.pcscfN5 = netip.AddrPortFrom(a.Unmap(), uint16(site.N5.BindPort))
		if _, taken := t.byAddr[t.pcscfN5]; !taken {
			t.byAddr[t.pcscfN5] = RolePCSCF
		}
	}
	t.pstn = site.PSTN.Enabled
	if site.PSTN.Enabled {
		add(RolePSTN, site.PSTN.IP, site.PSTN.Port, "sip")
		if a, err := netip.ParseAddr(site.PSTN.IP); err == nil {
			t.pstnIMS = netip.AddrPortFrom(a, uint16(site.PSTN.Port))
		}
		for _, c := range site.PSTN.Carriers {
			if !c.Enabled {
				continue
			}
			// A trunk usually shares the host address with the P-CSCF: only
			// its port says it is the gateway.
			addPort(RolePSTN, c.BindIP, c.BindPort, "sip", false)
			a, err := netip.ParseAddr(c.BindIP)
			if err != nil {
				continue
			}
			name := c.Name
			if name == "" {
				name = c.ID
			}
			tr := trunk{name: name, bind: netip.AddrPortFrom(a, uint16(c.BindPort))}
			for _, h := range c.Hosts {
				host := h
				if hp, err := netip.ParseAddrPort(h); err == nil {
					host = hp.Addr().String()
				} else if hh, _, err := net.SplitHostPort(h); err == nil {
					host = hh
				}
				if ip, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
					tr.peers = append(tr.peers, netip.PrefixFrom(ip, ip.BitLen()))
				}
			}
			for _, m := range c.Match {
				if p, err := netip.ParsePrefix(m); err == nil {
					tr.peers = append(tr.peers, p.Masked())
				} else if ip, err := netip.ParseAddr(m); err == nil {
					tr.peers = append(tr.peers, netip.PrefixFrom(ip, ip.BitLen()))
				}
			}
			t.trunks = append(t.trunks, tr)
		}
	}
	if site.OCS.IP != "" {
		add(RoleOCS, site.OCS.IP, 0, "")
	}
	// Online charging: the OCSs the S-CSCF and the SMSC send CCRs to, or in
	// CHF mode EasyIMS's Ro→Nchf gateway, which plays the OCS for them. By
	// address and port only: an OCS often shares its host with other nodes.
	for _, p := range site.ChargingPeers() {
		addPort(RoleOCS, p.IP, p.Port, "diameter", false)
		if p.Host != "" {
			t.hostRole[strings.ToLower(p.Host)] = RoleOCS
		}
	}
	for a, roles := range ipRoles {
		if len(roles) == 1 {
			t.byIP[a] = roles[0]
		}
	}
	for _, n := range ims.Names(site) {
		first, _, _ := strings.Cut(strings.ToLower(n.Name), ".")
		if r := roleFromHostLabel(first); r != "" {
			t.hostRole[strings.ToLower(n.Name)] = r
		}
	}
	return t
}

func roleFromHostLabel(l string) string {
	switch l {
	case "pcscf":
		return RolePCSCF
	case "icscf":
		return RoleICSCF
	case "scscf":
		return RoleSCSCF
	case "hss":
		return RoleHSS
	case "pcrf", "pcf", "dra":
		return RolePCRF
	case "tas", "as":
		return RoleTAS
	case "smsc":
		return RoleSMSC
	case "ibcf":
		return RolePSTN
	case "ocs":
		return RoleOCS
	}
	return ""
}

// role returns the IMS function at an address, or "".
func (t *topology) role(ap netip.AddrPort) string {
	ap = netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port())
	if r, ok := t.byAddr[ap]; ok {
		return r
	}
	return t.byIP[ap.Addr()]
}

// exact says whether an address and port is a function's own (not only its
// host's address).
func (t *topology) exact(ap netip.AddrPort) bool {
	_, ok := t.byAddr[netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port())]
	return ok
}

// hostRoleOf maps a Diameter Origin/Destination-Host to a role.
func (t *topology) hostRoleOf(host string) string {
	host = strings.ToLower(host)
	if r, ok := t.hostRole[host]; ok {
		return r
	}
	first, _, _ := strings.Cut(host, ".")
	return roleFromHostLabel(first)
}

// classify tells the reassembler what a flow carries.
func (t *topology) classify(src, dst netip.AddrPort, tr string) wire.Kind {
	in := func(list []agentapi.CapturePorts, p uint16) bool {
		return slices.ContainsFunc(list, func(r agentapi.CapturePorts) bool { return int(p) >= r.From && int(p) <= r.To })
	}
	if tr == "tcp" && (in(t.diameter, src.Port()) || in(t.diameter, dst.Port())) {
		return wire.KindDiameter
	}
	if in(t.sip, src.Port()) || in(t.sip, dst.Port()) {
		return wire.KindSIP
	}
	return wire.KindUnknown
}

// ports are the capture port ranges for the site.
func (t *topology) ports() []agentapi.CapturePorts {
	return append(slices.Clone(t.sip), t.diameter...)
}
