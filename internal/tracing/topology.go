package tracing

import (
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
)

// columnOrder is the left-to-right order of the ladder.
var columnOrder = []string{RoleUE, RolePCSCF, RoleICSCF, RoleSCSCF, RoleTAS, RoleSMSC, RoleHSS, RolePCRF, RoleOCS}

// roleUnits are the systemd units whose logs explain a role's behaviour.
var roleUnits = map[string][]string{
	RolePCSCF: {"kamailio-pcscf.service"},
	RoleICSCF: {"kamailio-icscf.service"},
	RoleSCSCF: {"kamailio-scscf.service"},
	RoleHSS:   {"pyhss-diameter.service", "pyhss-hss.service"},
}

// nodeRoles maps siptrace HEP capture ids / node names to roles.
var nodeRoles = map[string]string{"pcscf": RolePCSCF, "icscf": RoleICSCF, "scscf": RoleSCSCF}

// captureIDs are the HEP capture ids set in the CSCF templates.
var captureIDs = map[uint32]string{101: "pcscf", 102: "icscf", 103: "scscf"}

// topology resolves addresses to IMS functions from the saved site.
type topology struct {
	byAddr   map[netip.AddrPort]string
	byIP     map[netip.Addr]string
	hostRole map[string]string // Diameter identity (FQDN) → role
	sip      []agentapi.CapturePorts
	diameter []agentapi.CapturePorts
}

func newTopology(site ims.Site) *topology {
	site.Normalize()
	t := &topology{byAddr: map[netip.AddrPort]string{}, byIP: map[netip.Addr]string{}, hostRole: map[string]string{}}
	ipRoles := map[netip.Addr][]string{}
	add := func(role, ip string, port int, kind string) {
		a, err := netip.ParseAddr(ip)
		if err != nil {
			return
		}
		a = a.Unmap()
		if !slices.Contains(ipRoles[a], role) {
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
	add(RolePCSCF, site.PCSCF.IP, site.PCSCF.Port, "sip")
	if site.PCSCF.IPsec {
		add(RolePCSCF, site.PCSCF.IP, site.PCSCF.IPsecClientPort, "sip")
		add(RolePCSCF, site.PCSCF.IP, site.PCSCF.IPsecServerPort, "sip")
	}
	add(RolePCSCF, site.PCSCF.IP, site.PCSCF.DiameterPort, "diameter")
	add(RoleICSCF, site.ICSCF.IP, site.ICSCF.Port, "sip")
	add(RoleICSCF, site.ICSCF.IP, site.ICSCF.DiameterPort, "diameter")
	add(RoleSCSCF, site.SCSCF.IP, site.SCSCF.Port, "sip")
	add(RoleSCSCF, site.SCSCF.IP, site.SCSCF.DiameterPort, "diameter")
	add(RoleHSS, site.HSS.IP, site.HSS.DiameterPort, "diameter")
	if site.SCSCF.ASIP != "" {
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
	if site.OCS.IP != "" {
		add(RoleOCS, site.OCS.IP, 0, "")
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
