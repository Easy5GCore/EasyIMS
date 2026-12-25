package ims

import (
	"context"
	"fmt"
	"net/netip"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

// Paths of the DNS files EasyIMS manages.
const (
	BindOptionsPath  = "/etc/bind/named.conf.options"
	BindLocalPath    = "/etc/bind/named.conf.local"
	BindZoneDir      = "/etc/bind/zones"
	ResolvedDropIn   = "/etc/systemd/resolved.conf.d/easyims-dns.conf"
	dnsComponentName = "dns"
)

// hostName is a host name and its address.
type hostName struct {
	fqdn, ip string
}

// hostNames are the DNS names of every IMS function and of the packet-core
// functions the IMS talks to (3GPP TS 23.003 naming: <function>.<domain>).
// Names whose address isn't known yet are left out.
func hostNames(s Site) []hostName {
	d := s.Domain
	n := []hostName{
		{d, s.PCSCF.IP}, // the home domain resolves to the UE entry point
		{"pcscf." + d, s.PCSCF.IP},
		{"icscf." + d, s.ICSCF.IP},
		{"scscf." + d, s.SCSCF.IP},
		{"hss." + d, s.HSS.IP},
		{"tas." + d, tasIP(s)},
		{"ims-agw." + d, "127.0.0.1"}, // rtpengine control (media is on the P-CSCF address)
	}
	if s.SMSC.Enabled {
		n = append(n, hostName{"smsc." + d, s.SMSC.IP})
	}
	n = append(n, extraHomeHostNames(s)...)
	n = append(n, mmtelHostNames(s)...)
	n = append(n, mmsHostNames(s)...)
	if s.PSTN.Enabled {
		// The PSTN gateway: a SIP trunk is IBCF + TrGW (the BGCF is inside
		// the S-CSCF), so there are no bgcf. or mgcf. names.
		n = append(n, hostName{"ibcf." + d, s.PSTN.IP})
	}
	if s.Rx.Enabled && s.Rx.PeerFQDN != "" {
		n = append(n, hostName{s.Rx.PeerFQDN, s.Rx.PeerIP})
	}
	if s.N5.Enabled {
		n = append(n, hostName{"scp." + s.Domain5GC, s.N5.SCPIP})
	}
	if s.N5.PCFIP != "" {
		n = append(n, hostName{"pcf." + s.Domain5GC, s.N5.PCFIP})
	}
	charging := chargingHostNames(s)
	if s.OCS.IP != "" && !slices.ContainsFunc(charging, func(h hostName) bool { return h.fqdn == "ocs."+s.EPCRealm }) {
		n = append(n, hostName{"ocs." + s.EPCRealm, s.OCS.IP})
	}
	n = append(n, charging...)
	out := n[:0]
	for _, h := range n {
		if h.ip != "" && h.fqdn != "" {
			out = append(out, h)
		}
	}
	return out
}

// chargingHostNames are the names only the S-CSCF's Diameter stack looks
// up (the OCS peers, or the CHF gateway). cdp resolves a peer's name each
// time it connects, and the S-CSCF restarts with every charging change,
// so a change to these names restarts nothing else; their records are
// marked (chargingMark) for the restart planner to see that.
func chargingHostNames(s Site) []hostName {
	var out []hostName
	for _, p := range s.ChargingPeers() {
		out = append(out, hostName{p.Host, p.IP})
	}
	return out
}

// chargingMark ends the zone and hosts lines of chargingHostNames.
const chargingMark = "charging"

// isChargingName reports whether fqdn is one of chargingHostNames.
func isChargingName(s Site, fqdn string) bool {
	return slices.ContainsFunc(chargingHostNames(s), func(h hostName) bool { return h.fqdn == fqdn })
}

// mmsMark ends the zone and hosts lines of mmsHostNames: only phones look
// mms.<domain> up (in the MMSC URL), so a change to it restarts nothing.
const mmsMark = "mms"

// nameMark is the mark a name's zone and hosts lines end with: the names
// no CSCF, gateway or TAS resolves (chargingMark, mmsMark), "" otherwise.
func nameMark(s Site, fqdn string) string {
	switch {
	case isChargingName(s, fqdn):
		return chargingMark
	case slices.ContainsFunc(mmsHostNames(s), func(h hostName) bool { return h.fqdn == fqdn }):
		return mmsMark
	}
	return ""
}

// inZone returns the owner name of fqdn relative to zone ("@" for the apex).
func inZone(fqdn, zone string) (string, bool) {
	if fqdn == zone {
		return "@", true
	}
	if strings.HasSuffix(fqdn, "."+zone) {
		return strings.TrimSuffix(fqdn, "."+zone), true
	}
	return "", false
}

// zones are the zones BIND serves: the IMS domain, the EPC realm and the
// 5GC domain, the Ut pub zone, then each additional home domain and its pub
// zone.
func zones(s Site) []string {
	z := []string{s.Domain, s.EPCRealm, s.Domain5GC}
	if p := utPubZone(s); p != "" {
		z = append(z, p)
	}
	return append(z, extraHomeZones(s)...)
}

// outOfZone are names no managed zone covers; they go to /etc/hosts.
func outOfZone(s Site) []hostName {
	var out []hostName
	for _, h := range hostNames(s) {
		covered := false
		for _, z := range zones(s) {
			if _, ok := inZone(h.fqdn, z); ok {
				covered = true
			}
		}
		if !covered {
			out = append(out, h)
		}
	}
	return out
}

// isLoopbackIP reports a loopback address: such a name stays local to this
// host (EasyDNS never gets it).
func isLoopbackIP(ip string) bool {
	a, err := netip.ParseAddr(ip)
	return err == nil && a.IsLoopback()
}

func addrType(ip string) string {
	if a, err := netip.ParseAddr(ip); err == nil && a.Is6() && !a.Is4In6() {
		return "AAAA"
	}
	return "A"
}

// nsAddresses are the addresses BIND answers on (zone files only; in mode
// easydns BIND holds no zones and listens on 127.0.0.1 alone).
func nsAddresses(s Site) []string {
	return append([]string{"127.0.0.1"}, s.DNS.ServeIPs...)
}

const serialMarker = "; serial"

// renderZone writes a zone file; the serial is set later by withSerial.
func renderZone(s Site, zone string) string {
	var b strings.Builder
	rr := func(owner, typ, data string) {
		fmt.Fprintf(&b, "%-24s IN %-5s %s\n", owner, typ, data)
	}
	fmt.Fprintf(&b, "; Zone %s. Generated by the EasyIMS IMS setup wizard.\n", zone)
	fmt.Fprintf(&b, "$ORIGIN %s.\n$TTL %d\n", zone, s.DNS.TTL)
	fmt.Fprintf(&b, "@ IN SOA ns.%s. hostmaster.%s. (\n", zone, zone)
	fmt.Fprintf(&b, "\t1 %s\n\t3600 ; refresh\n\t900 ; retry\n\t604800 ; expire\n\t300 ) ; negative TTL\n\n", serialMarker)
	rr("@", "NS", "ns")
	for _, a := range nsAddresses(s) {
		if a == "127.0.0.1" && len(s.DNS.ServeIPs) > 0 {
			continue // advertise a reachable address when there is one
		}
		rr("ns", addrType(a), a)
	}
	b.WriteString("\n")

	if zone == s.Domain || isExtraHomeDomain(s, zone) {
		// RFC 3263: SIP requests for the home domain go to the I-CSCF.
		rr("@", "NAPTR", `10 50 "s" "SIP+D2U" "" _sip._udp`)
		rr("@", "NAPTR", `20 50 "s" "SIP+D2T" "" _sip._tcp`)
		rr("_sip._udp", "SRV", fmt.Sprintf("0 0 %d icscf", s.ICSCF.Port))
		rr("_sip._tcp", "SRV", fmt.Sprintf("0 0 %d icscf", s.ICSCF.Port))
		for _, r := range []struct {
			name string
			port int
		}{{"pcscf", s.PCSCF.Port}, {"icscf", s.ICSCF.Port}, {"scscf", s.SCSCF.Port}, {"tas", tasPort(s)}, {"smsc", s.SMSC.Port}, {"ibcf", s.PSTN.Port}} {
			if (r.name == "smsc" && !s.SMSC.Enabled) || (r.name == "tas" && tasIP(s) == "") || (r.name == "ibcf" && !s.PSTN.Enabled) {
				continue
			}
			rr("_sip._udp."+r.name, "SRV", fmt.Sprintf("0 0 %d %s", r.port, r.name))
			rr("_sip._tcp."+r.name, "SRV", fmt.Sprintf("0 0 %d %s", r.port, r.name))
		}
		if s.MMTel.Enabled && s.MMTel.Conference.Enabled && zone == s.Domain {
			// Conference URIs (sip:conf-…@conf.<domain>) resolve to the TAS's
			// SIP port, which hands them to the conference focus.
			rr("_sip._udp.conf", "SRV", fmt.Sprintf("0 0 %d conf", s.MMTel.Port))
			rr("_sip._tcp.conf", "SRV", fmt.Sprintf("0 0 %d conf", s.MMTel.Port))
		}
		// RFC 6733 realm-based Diameter discovery of the HSS.
		rr("_diameter._tcp", "SRV", fmt.Sprintf("0 0 %d hss", s.HSS.DiameterPort))
		b.WriteString("\n")
	}
	if s.Rx.Enabled {
		if owner, ok := inZone(s.Rx.PeerFQDN, zone); ok && owner != "@" && zone == s.Rx.Realm {
			rr("_diameter._tcp", "SRV", fmt.Sprintf("0 0 %d %s", s.Rx.Port, owner))
		}
	}
	if zone == s.Domain5GC && s.N5.Enabled && s.N5.SCPIP != "" {
		// The P-CSCF reaches the PCF's Npcf_PolicyAuthorization through the SCP.
		rr("_http._tcp.scp", "SRV", fmt.Sprintf("0 0 %d scp", s.N5.SCPPort))
	}
	var names []hostName
	for _, h := range hostNames(s) {
		if _, ok := inZone(h.fqdn, zone); ok && h.ip != "" {
			names = append(names, h)
		}
	}
	sort.SliceStable(names, func(i, j int) bool { return names[i].fqdn == zone && names[j].fqdn != zone })
	for _, h := range names {
		owner, _ := inZone(h.fqdn, zone)
		data := h.ip
		if m := nameMark(s, h.fqdn); m != "" {
			data += " ; " + m
		}
		rr(owner, addrType(h.ip), data)
	}
	return b.String()
}

var serialRe = regexp.MustCompile(`(?m)^(\s*)(\d+)(\s*` + regexp.QuoteMeta(serialMarker) + `)$`)

// withSerial gives a rendered zone a serial: the live one when nothing
// else changed, otherwise a newer one (YYYYMMDDnn, always increasing).
func withSerial(rendered, live string, now time.Time) string {
	set := func(n uint64) string {
		return serialRe.ReplaceAllString(rendered, "${1}"+strconv.FormatUint(n, 10)+"${3}")
	}
	base, _ := strconv.ParseUint(now.UTC().Format("20060102")+"01", 10, 64)
	m := serialRe.FindStringSubmatch(live)
	if m == nil {
		return set(base)
	}
	old, err := strconv.ParseUint(m[2], 10, 32)
	if err != nil {
		return set(base)
	}
	if set(old) == live {
		return live
	}
	if old+1 > base {
		base = old + 1
	}
	if base > 4294967295 {
		base = 1 // RFC 1982 wrap; secondaries need a manual reload
	}
	return set(base)
}

// IsZoneFile reports whether path is a managed zone file.
func IsZoneFile(path string) bool { return strings.HasPrefix(path, BindZoneDir+"/") }

func renderBindOptions(s Site) string {
	if s.DNS.Mode == "easydns" {
		return renderBindCacheOptions(s)
	}
	var v4, v6 []string
	for _, a := range nsAddresses(s) {
		if addrType(a) == "AAAA" {
			v6 = append(v6, a)
		} else {
			v4 = append(v4, a)
		}
	}
	v6 = append([]string{"::1"}, v6...)
	return fmt.Sprintf(`// BIND options. Generated by the EasyIMS IMS setup wizard.
// BIND is authoritative for the IMS and EPC zones only: it is not a
// resolver, so recursion is off.
options {
	directory "/var/cache/bind";
	listen-on port 53 { %s; };
	listen-on-v6 port 53 { %s; };
	recursion no;
	allow-query { any; };
	allow-transfer { none; };
	version none;
	minimal-responses yes;
};
`, strings.Join(v4, "; "), strings.Join(v6, "; "))
}

// renderBindCacheOptions are BIND's options in mode easydns: a forward-only
// cache for this host alone. EasyDNS is the only authoritative server, so
// BIND listens on 127.0.0.1 only (ServeIPs are ignored) and has no zones.
func renderBindCacheOptions(s Site) string {
	return fmt.Sprintf(`// BIND options. Generated by the EasyIMS IMS setup wizard.
// EasyDNS is authoritative for the IMS and EPC zones. This BIND is a
// forward-only cache for this host alone: it listens on 127.0.0.1, holds no
// zones and forwards every query to the EasyDNS name servers.
options {
	directory "/var/cache/bind";
	listen-on port 53 { 127.0.0.1; };
	listen-on-v6 { none; };
	allow-query { localhost; };
	recursion yes;
	allow-recursion { localhost; };
	forward only;
	forwarders { %s; };
	dnssec-validation no;
	allow-transfer { none; };
	version none;
	minimal-responses yes;
};
`, strings.Join(s.DNS.Servers, "; "))
}

func zonePath(zone string) string { return BindZoneDir + "/db." + zone }

func renderBindLocal(s Site) string {
	var b strings.Builder
	if s.DNS.Mode == "easydns" {
		fmt.Fprintf(&b, "// No zones here: the IMS and EPC zones live on EasyDNS (%s).\n// Generated by the EasyIMS IMS setup wizard.\n", strings.Join(s.DNS.Servers, ", "))
		return b.String()
	}
	b.WriteString("// Zones served by EasyIMS. Generated by the EasyIMS IMS setup wizard.\n")
	for _, z := range zones(s) {
		fmt.Fprintf(&b, "zone \"%s\" {\n\ttype primary;\n\tfile \"%s\";\n\tallow-update { none; };\n};\n", z, zonePath(z))
	}
	return b.String()
}

func renderResolvedDropIn(s Site) string {
	var doms []string
	for _, z := range zones(s) {
		doms = append(doms, "~"+z)
	}
	if s.DNS.Mode == "easydns" {
		return fmt.Sprintf(`# Generated by EasyIMS (DNS handed over to EasyDNS): queries for the IMS and
# EPC zones go to the local BIND cache, which forwards them to the EasyDNS
# name servers (%s); everything else is unchanged.
[Resolve]
DNS=127.0.0.1
Domains=%s
`, strings.Join(s.DNS.Servers, ", "), strings.Join(doms, " "))
	}
	return fmt.Sprintf(`# Generated by the EasyIMS IMS setup wizard: queries for the IMS and EPC
# zones go to the local BIND server; everything else is unchanged.
[Resolve]
DNS=127.0.0.1
Domains=%s
`, strings.Join(doms, " "))
}

// dnsFiles renders the BIND configuration, the zones (none in mode easydns:
// BIND is a forward-only cache there) and the resolver routing. In hosts mode it returns the resolver drop-in for deletion.
func dnsFiles(s Site) []File {
	if s.DNS.Mode != "bind" && s.DNS.Mode != "easydns" {
		return []File{{Path: ResolvedDropIn, Component: dnsComponentName, Delete: true}}
	}
	files := []File{
		{Path: BindOptionsPath, Component: dnsComponentName, Content: renderBindOptions(s), Mode: 0o644, Owner: "root", Group: "bind"},
		{Path: BindLocalPath, Component: dnsComponentName, Content: renderBindLocal(s), Mode: 0o644, Owner: "root", Group: "bind"},
	}
	for _, z := range zones(s) {
		if s.DNS.Mode == "easydns" {
			break // no zone files: existing ones stay on disk, unused
		}
		files = append(files, File{Path: zonePath(z), Component: dnsComponentName, Content: renderZone(s, z), Mode: 0o644, Owner: "root", Group: "bind"})
	}
	files = append(files, File{Path: ResolvedDropIn, Component: dnsComponentName, Content: renderResolvedDropIn(s), Mode: 0o644, Owner: "root", Group: "root"})
	return files
}

// staleZoneFiles returns, for removal, the zone files of zones BIND no
// longer serves, such as db.<old domain> after a domain change: files in
// BindZoneDir that an IMS deployment wrote (the history holds their
// rendering) and that the named.conf.local being deployed (files, with the
// admin's edits merged) doesn't name. A file EasyIMS never wrote, or one a
// zone still uses, stays. The removal is part of the deployment's review,
// and the removed file stays in the configuration history.
func (p *Provisioner) staleZoneFiles(ctx context.Context, files []File) ([]File, error) {
	local := ""
	deployed := map[string]bool{}
	for _, f := range files {
		if f.Delete {
			continue
		}
		if f.Path == BindLocalPath {
			local = f.Content
		}
		deployed[f.Path] = true
	}
	if local == "" || !strings.Contains(local, "zone \"") {
		// BIND isn't managed (hosts mode) or has no zones (easydns mode): its
		// files stay as they are.
		return nil, nil
	}
	live, err := p.agent.ListFiles(ctx, BindZoneDir)
	if err != nil {
		if agentapi.IsCode(err, "not_found") {
			return nil, nil
		}
		return nil, fmt.Errorf("list %s: %w", BindZoneDir, err)
	}
	var out []File
	for _, fi := range live {
		if path.Dir(fi.Path) != BindZoneDir || !strings.HasPrefix(path.Base(fi.Path), "db.") || deployed[fi.Path] ||
			strings.Contains(local, `"`+fi.Path+`"`) {
			continue
		}
		_, ours, err := p.engine.LastBase(ctx, dnsComponentName, fi.Path)
		if err != nil {
			return nil, err
		}
		if ours {
			out = append(out, File{Path: fi.Path, Component: dnsComponentName, Delete: true})
		}
	}
	return out, nil
}

// NameRecord is one DNS name the site defines.
type NameRecord struct {
	Name    string `json:"name"`
	Address string `json:"address"`
	// Zone is the managed zone holding it ("" means /etc/hosts).
	Zone string `json:"zone"`
}

// Names lists the site's DNS names and where each is published.
func Names(s Site) []NameRecord {
	s.Normalize()
	out := []NameRecord{}
	for _, h := range hostNames(s) {
		r := NameRecord{Name: h.fqdn, Address: h.ip}
		if s.DNS.Mode == "bind" || (s.DNS.Mode == "easydns" && !isLoopbackIP(h.ip)) {
			for _, z := range zones(s) {
				if _, ok := inZone(h.fqdn, z); ok {
					r.Zone = z
				}
			}
		}
		out = append(out, r)
	}
	return out
}

// ZoneRecord is one record of a zone EasyIMS's DNS serves. Owner is
// relative to the zone ("@" is the apex); Data is as the zone file has it.
type ZoneRecord struct {
	Owner string
	Type  string
	Data  string
}

// HandedZones are the zones another DNS server hands to EasyIMS, by
// delegation or forwarding: the IMS domain and, with Ut on, its pub zone
// (the XCAP name), then the same for each additional home domain. The EPC
// realm and 5GC zones belong to the packet core.
func HandedZones(s Site) []string {
	s.Normalize()
	z := []string{s.Domain}
	if p := utPubZone(s); p != "" {
		z = append(z, p)
	}
	return append(z, extraHomeZones(s)...)
}

// ZoneRecords are the records of zone as EasyIMS's DNS serves it (no SOA).
func ZoneRecords(s Site, zone string) []ZoneRecord {
	s.Normalize()
	var out []ZoneRecord
	for _, l := range strings.Split(renderZone(s, zone), "\n") {
		if i := strings.Index(l, " ; "); i >= 0 {
			l = l[:i]
		}
		f := strings.Fields(l)
		if len(f) < 4 || f[1] != "IN" || f[2] == "SOA" {
			continue
		}
		out = append(out, ZoneRecord{Owner: f[0], Type: f[2], Data: strings.Join(f[3:], " ")})
	}
	return out
}
