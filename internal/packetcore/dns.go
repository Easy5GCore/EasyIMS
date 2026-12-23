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
	// Zones are every zone the core's DNS hands to EasyIMS: the IMS domain
	// and, with Ut on, its pub zone (the XCAP name); Parents match them.
	Zones   []string `json:"zones" doc:"The zones to delegate or forward to EasyIMS: the IMS domain first"`
	Parents []string `json:"parents" doc:"The zone above each of Zones, where its delegation goes"`
	// Servers are the addresses EasyIMS's DNS answers on for other hosts.
	Servers []string `json:"servers"`
	// Mode is the IMS setup DNS mode (bind or hosts).
	Mode string `json:"mode"`
	// Delegation is zone-file text for the parent zones (preferred).
	Delegation string `json:"delegation"`
	// Forward are forward-zone snippets, for when the core's DNS doesn't
	// host the parent zones.
	Forward []DNSSnippet `json:"forward"`
	// Records are the records to copy when the core hosts the zones
	// itself instead of asking EasyIMS: what EasyIMS's own zones publish
	// at addresses other hosts can reach.
	Records []DNSRecord `json:"records"`
	// RecordsZone is Records as zone-file text.
	RecordsZone string `json:"records_zone"`
	// CoreNames are the names EasyIMS uses for the core's functions; the
	// core's DNS should give the same answers.
	CoreNames []DNSRecord `json:"core_names"`
	Notes     []string    `json:"notes"`
}

// fqdn is a zone-relative owner as a full name.
func fqdn(owner, zone string) string {
	if owner == "@" {
		return zone
	}
	return owner + "." + zone
}

// recordWhy says what an address record in EasyIMS's zones is for.
func recordWhy(owner string) string {
	switch owner {
	case "@":
		return "The home domain points at the P-CSCF, the phones' entry point."
	case "pcscf":
		return "The P-CSCF: its Diameter identity on Rx, the AF on N5, and P-CSCF discovery."
	case "xcap":
		return "Ut (XCAP) for supplementary services: phones may look it up through the internet APN."
	case "mms":
		return "The MMSC: phones look it up through the internet APN."
	case "smsc":
		return "The SMSC (SMS over IMS)."
	case "tas":
		return "The telephony application server."
	case "ibcf":
		return "The PSTN gateway (IBCF)."
	case "conf":
		return "The conference focus."
	}
	return "Published by EasyIMS's DNS."
}

// srvWhy says what an SRV record in EasyIMS's zones is for.
func srvWhy(owner, target string) string {
	proto := "UDP"
	if strings.HasPrefix(owner, "_sip._tcp") {
		proto = "TCP"
	}
	if strings.HasPrefix(owner, "_sip.") {
		if target == "pcscf" {
			return "SIP over " + proto + " to the P-CSCF."
		}
		return "SIP over " + proto + " to " + target + "."
	}
	return "Service record for " + target + "."
}

// external reports whether ip is reachable from other hosts (not loopback
// or unspecified).
func external(ip string) bool {
	a, err := netip.ParseAddr(ip)
	return err == nil && !a.IsLoopback() && !a.IsUnspecified()
}

// coreDNS builds the DNS card for a site.
func coreDNS(s ims.Site) DNSGuide {
	d := DNSGuide{Zone: s.Domain, Mode: s.DNS.Mode, Zones: []string{}, Parents: []string{}, Servers: []string{},
		Forward: []DNSSnippet{}, Records: []DNSRecord{}, CoreNames: []DNSRecord{}, Notes: []string{}}
	for _, z := range ims.HandedZones(s) {
		if i := strings.IndexByte(z, '.'); i > 0 {
			d.Zones = append(d.Zones, z)
			d.Parents = append(d.Parents, z[i+1:])
		}
	}
	if len(d.Parents) > 0 {
		d.Parent = d.Parents[0]
	}
	if s.DNS.Mode == "bind" {
		for _, a := range s.DNS.ServeIPs {
			if external(a) {
				d.Servers = append(d.Servers, a)
			}
		}
	}

	// Delegation and forwarding (EasyIMS stays the single source of truth).
	if len(d.Servers) > 0 && len(d.Zones) > 0 {
		var b strings.Builder
		for i, z := range d.Zones {
			p := d.Parents[i]
			label := strings.TrimSuffix(z, "."+p)
			if i > 0 {
				b.WriteString("\n")
			}
			fmt.Fprintf(&b, "; In zone %s: hand %s to EasyIMS.\n", p, z)
			fmt.Fprintf(&b, "%-12s IN NS  ns.%s.\n", label, z)
			for _, a := range d.Servers {
				fmt.Fprintf(&b, "%-12s IN %-4s %s\n", "ns."+label, aType(a), a)
			}
		}
		// Lab-seen: with only a global forwarder, BIND asks it for the
		// delegated names (NXDOMAIN from a public resolver).
		fmt.Fprintf(&b, "\n; BIND with a forwarders option: add  forwarders { };  to the statement of %s\n", strings.Join(d.Parents, " and "))
		b.WriteString("; in named.conf, or the IMS names go to the forwarder instead.\n")
		d.Delegation = b.String()

		fw := strings.Join(d.Servers, "; ") + ";"
		var bindF, dnsmasq, unbound strings.Builder
		unbound.WriteString("server:\n")
		for _, z := range d.Zones {
			fmt.Fprintf(&bindF, "zone \"%s\" {\n\ttype forward;\n\tforward only;\n\tforwarders { %s };\n};\n", z, fw)
			for _, a := range d.Servers {
				fmt.Fprintf(&dnsmasq, "server=/%s/%s\n", z, a)
			}
			fmt.Fprintf(&unbound, "\tdomain-insecure: \"%s\"\n", z)
		}
		for _, z := range d.Zones {
			fmt.Fprintf(&unbound, "\nforward-zone:\n\tname: \"%s\"\n", z)
			for _, a := range d.Servers {
				fmt.Fprintf(&unbound, "\tforward-addr: %s\n", a)
			}
		}
		d.Forward = append(d.Forward,
			DNSSnippet{Server: "BIND", File: "named.conf.local", Text: bindF.String()},
			DNSSnippet{Server: "dnsmasq", File: "/etc/dnsmasq.d/easyims.conf", Text: dnsmasq.String()},
			DNSSnippet{Server: "Unbound", File: "/etc/unbound/unbound.conf.d/easyims.conf", Text: unbound.String()},
		)
	}

	// Records to copy: what EasyIMS's own zones publish at addresses other
	// hosts can reach. The I-CSCF, S-CSCF and HSS listen on loopback
	// addresses and stay internal.
	var rz strings.Builder
	for _, z := range d.Zones {
		recs := ims.ZoneRecords(s, z)
		reach := map[string]bool{}
		for _, r := range recs {
			if (r.Type == "A" || r.Type == "AAAA") && r.Owner != "ns" && external(r.Data) {
				reach[r.Owner] = true
			}
		}
		var addrs, srvs []DNSRecord
		for _, r := range recs {
			switch r.Type {
			case "A", "AAAA":
				if reach[r.Owner] {
					addrs = append(addrs, DNSRecord{Name: fqdn(r.Owner, z), Type: r.Type, Value: r.Data, Why: recordWhy(r.Owner)})
				}
			case "SRV":
				f := strings.Fields(r.Data)
				if len(f) == 4 && reach[f[3]] {
					srvs = append(srvs, DNSRecord{Name: fqdn(r.Owner, z), Type: "SRV",
						Value: strings.Join(f[:3], " ") + " " + fqdn(f[3], z) + ".", Why: srvWhy(r.Owner, f[3])})
				}
			}
		}
		if len(addrs)+len(srvs) == 0 {
			continue
		}
		fmt.Fprintf(&rz, "; Records for %s (copy into the core's DNS only if it hosts this zone itself).\n", z)
		for _, r := range append(addrs, srvs...) {
			d.Records = append(d.Records, r)
			fmt.Fprintf(&rz, "%s. IN %-5s %s\n", r.Name, r.Type, r.Value)
		}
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
	case s.DNS.Mode == "easydns":
		d.Notes = append(d.Notes, "EasyDNS serves the IMS zones now (EasyIMS's own BIND is only a forward-only cache for its host): the core publishes them from the records EasyIMS sends, so there is nothing to delegate or copy.")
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
