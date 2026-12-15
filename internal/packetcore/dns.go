package packetcore

import (
	"fmt"
	"net/netip"
	"strings"

	"github.com/paulmataruso/easyims/internal/ims"
)

// DNSRecord is one record the packet core's DNS server needs.
type DNSRecord struct {
	Name  string `json:"name" doc:"Fully qualified owner name"`
	Type  string `json:"type"`
	Value string `json:"value"`
	Why   string `json:"why"`
}

// DNSSnippet is configuration text for one DNS server product.
type DNSSnippet struct {
	Server string `json:"server" doc:"e.g. BIND, dnsmasq, Unbound"`
	File   string `json:"file,omitempty" required:"false"`
	Text   string `json:"text"`
}

// DNSGuide is what a packet core with its own DNS server needs so that it
// can use this installation's 3GPP names instead of IP addresses.
type DNSGuide struct {
	Zone   string `json:"zone" doc:"The IMS home domain (EasyIMS is authoritative for it)"`
	Parent string `json:"parent" doc:"The zone that delegates it, e.g. mnc001.mcc001.3gppnetwork.org"`
	// Servers are the addresses EasyIMS's DNS answers on for other hosts.
	Servers []string `json:"servers"`
	// Mode is the IMS setup DNS mode (bind or hosts).
	Mode string `json:"mode"`
	// Delegation is zone-file text for the parent zone (preferred).
	Delegation string `json:"delegation"`
	// Forward are forward-zone snippets, for when the core's DNS doesn't
	// host the parent zone.
	Forward []DNSSnippet `json:"forward"`
	// Records are the records to copy when the core hosts the names
	// itself instead of asking EasyIMS.
	Records []DNSRecord `json:"records"`
	// RecordsZone is Records as zone-file text.
	RecordsZone string `json:"records_zone"`
	// CoreNames are the names EasyIMS uses for the core's functions; the
	// core's DNS should give the same answers.
	CoreNames []DNSRecord `json:"core_names"`
	Notes     []string    `json:"notes"`
}

// external reports whether ip is reachable from other hosts (not loopback
// or unspecified).
func external(ip string) bool {
	a, err := netip.ParseAddr(ip)
	return err == nil && !a.IsLoopback() && !a.IsUnspecified()
}

// coreDNS builds the DNS card for a site.
func coreDNS(s ims.Site) DNSGuide {
	d := DNSGuide{Zone: s.Domain, Mode: s.DNS.Mode, Servers: []string{}, Forward: []DNSSnippet{}, Records: []DNSRecord{},
		CoreNames: []DNSRecord{}, Notes: []string{}}
	if i := strings.IndexByte(s.Domain, '.'); i > 0 {
		d.Parent = s.Domain[i+1:]
	}
	if s.DNS.Mode == "bind" {
		for _, a := range s.DNS.ServeIPs {
			if external(a) {
				d.Servers = append(d.Servers, a)
			}
		}
	}

	// Delegation and forwarding (EasyIMS stays the single source of truth).
	ns := "ns." + s.Domain
	if len(d.Servers) > 0 && d.Parent != "" {
		label := strings.TrimSuffix(s.Domain, "."+d.Parent)
		var b strings.Builder
		fmt.Fprintf(&b, "; In zone %s: hand %s to EasyIMS.\n", d.Parent, s.Domain)
		fmt.Fprintf(&b, "%-12s IN NS  %s.\n", label, ns)
		for _, a := range d.Servers {
			fmt.Fprintf(&b, "%-12s IN %-4s %s\n", "ns."+label, aType(a), a)
		}
		// Lab-seen: with only a global forwarder, BIND asks it for the
		// delegated names (NXDOMAIN from a public resolver).
		fmt.Fprintf(&b, "; BIND with a forwarders option: add  forwarders { };  to the %s zone\n", d.Parent)
		b.WriteString("; statement in named.conf, or the IMS names go to the forwarder instead.\n")
		d.Delegation = b.String()

		fw := strings.Join(d.Servers, "; ") + ";"
		d.Forward = append(d.Forward,
			DNSSnippet{Server: "BIND", File: "named.conf.local", Text: fmt.Sprintf(
				"zone \"%s\" {\n\ttype forward;\n\tforward only;\n\tforwarders { %s };\n};\n", s.Domain, fw)},
			DNSSnippet{Server: "dnsmasq", File: "/etc/dnsmasq.d/easyims.conf", Text: func() string {
				var b strings.Builder
				for _, a := range d.Servers {
					fmt.Fprintf(&b, "server=/%s/%s\n", s.Domain, a)
				}
				return b.String()
			}()},
			DNSSnippet{Server: "Unbound", File: "/etc/unbound/unbound.conf.d/easyims.conf", Text: func() string {
				var b strings.Builder
				fmt.Fprintf(&b, "server:\n\tdomain-insecure: \"%s\"\n\nforward-zone:\n\tname: \"%s\"\n", s.Domain, s.Domain)
				for _, a := range d.Servers {
					fmt.Fprintf(&b, "\tforward-addr: %s\n", a)
				}
				return b.String()
			}()},
		)
	}

	// Records to copy: only names other hosts can reach. The I-CSCF,
	// S-CSCF and HSS listen on loopback addresses and stay internal.
	add := func(name, typ, value, why string) {
		d.Records = append(d.Records, DNSRecord{Name: name, Type: typ, Value: value, Why: why})
	}
	if external(s.PCSCF.IP) {
		add(s.Domain, aType(s.PCSCF.IP), s.PCSCF.IP, "The home domain points at the P-CSCF, the phones' entry point.")
		add("pcscf."+s.Domain, aType(s.PCSCF.IP), s.PCSCF.IP, "The P-CSCF: its Diameter identity on Rx, the AF on N5, and P-CSCF discovery.")
		add("_sip._udp.pcscf."+s.Domain, "SRV", fmt.Sprintf("0 0 %d pcscf.%s.", s.PCSCF.Port, s.Domain), "SIP over UDP to the P-CSCF.")
		add("_sip._tcp.pcscf."+s.Domain, "SRV", fmt.Sprintf("0 0 %d pcscf.%s.", s.PCSCF.Port, s.Domain), "SIP over TCP to the P-CSCF.")
		if s.Rx.Enabled {
			add("_diameter._tcp.pcscf."+s.Domain, "SRV", fmt.Sprintf("0 0 %d pcscf.%s.", s.PCSCF.DiameterPort, s.Domain), "Rx: where the PCRF reaches the P-CSCF's Diameter.")
		}
	}
	if s.SMSC.Enabled && external(s.SMSC.IP) {
		add("smsc."+s.Domain, aType(s.SMSC.IP), s.SMSC.IP, "The SMSC (SMS over IMS).")
	}
	if s.SCSCF.ASIP != "" && external(s.SCSCF.ASIP) {
		add("tas."+s.Domain, aType(s.SCSCF.ASIP), s.SCSCF.ASIP, "The telephony application server.")
	}
	var rz strings.Builder
	fmt.Fprintf(&rz, "; Records for %s (copy into the core's DNS only if it hosts this zone itself).\n", s.Domain)
	for _, r := range d.Records {
		fmt.Fprintf(&rz, "%s. IN %-5s %s\n", r.Name, r.Type, r.Value)
	}
	d.RecordsZone = rz.String()

	// Names EasyIMS uses for the core.
	if s.Rx.Enabled && s.Rx.PeerFQDN != "" {
		d.CoreNames = append(d.CoreNames, DNSRecord{Name: s.Rx.PeerFQDN, Type: aType(s.Rx.PeerIP), Value: s.Rx.PeerIP, Why: "The PCRF (Rx peer)."})
	}
	if s.N5.Enabled && s.N5.SCPIP != "" {
		d.CoreNames = append(d.CoreNames, DNSRecord{Name: "scp." + s.Domain5GC, Type: aType(s.N5.SCPIP), Value: s.N5.SCPIP, Why: "The SCP (N5 to the PCF)."})
	}
	if s.N5.PCFIP != "" {
		d.CoreNames = append(d.CoreNames, DNSRecord{Name: "pcf." + s.Domain5GC, Type: aType(s.N5.PCFIP), Value: s.N5.PCFIP, Why: "The PCF."})
	}
	if s.OCS.IP != "" {
		d.CoreNames = append(d.CoreNames, DNSRecord{Name: "ocs." + s.EPCRealm, Type: aType(s.OCS.IP), Value: s.OCS.IP, Why: "The online charging system."})
	}

	switch {
	case s.DNS.Mode != "bind":
		d.Notes = append(d.Notes, "IMS setup uses /etc/hosts instead of a DNS server, so the core can't ask EasyIMS: copy the records into the core's DNS, or switch IMS setup → DNS to BIND.")
	case len(d.Servers) == 0:
		d.Notes = append(d.Notes, "EasyIMS's DNS answers only on this host. Add an address under IMS setup → DNS → serve on (an address the core can reach) to delegate or forward the IMS domain to it.")
	default:
		d.Notes = append(d.Notes, "Delegating (or forwarding) keeps EasyIMS the only place these names are kept: changes in IMS setup reach the core without editing its DNS again.")
	}
	d.Notes = append(d.Notes, "The I-CSCF, S-CSCF and HSS listen on loopback addresses inside this host; don't publish them to the core.")
	if len(d.CoreNames) > 0 {
		d.Notes = append(d.Notes, "EasyIMS also answers for the core names below with the addresses from IMS setup. If your DNS holds them too, keep both the same.")
	}
	return d
}

func aType(ip string) string {
	if a, err := netip.ParseAddr(ip); err == nil && a.Is6() && !a.Is4In6() {
		return "AAAA"
	}
	return "A"
}
