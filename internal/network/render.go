package network

import (
	"fmt"
	"slices"
	"sort"
	"strings"
)

// File name rules shared with the agent.
const (
	NetworkDir   = "/etc/systemd/network"
	FilePrefix   = "05-easyims-"
	NetworkdConf = "/etc/systemd/networkd.conf.d/50-easyims.conf"
)

const header = "# Managed by EasyIMS. Edits here are overwritten: use the web UI.\n"

// NetworkdConfContent keeps networkd from removing routes and rules other
// software installs (ADR-0010), FRR's zebra among them (ADR-0023).
const NetworkdConfContent = header + `[Network]
ManageForeignRoutes=no
ManageForeignRoutingPolicyRules=no
ManageForeignNextHops=no
`

// Rendered is one networkd file, by base name inside NetworkDir.
type Rendered struct {
	Name    string `json:"name"`
	Content string `json:"content"`
}

type ini struct{ b strings.Builder }

func (w *ini) section(name string) { fmt.Fprintf(&w.b, "\n[%s]\n", name) }
func (w *ini) kv(k string, v any)  { fmt.Fprintf(&w.b, "%s=%v\n", k, v) }
func (w *ini) kvs(k string, v []string) {
	for _, x := range v {
		w.kv(k, x)
	}
}

func yn(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// Render returns the networkd files for the model, sorted by name.
// The model must be normalized and valid.
func Render(m Model) []Rendered { return render(m, nil) }

// render is Render with floating: the addresses (by interface) an HA node
// keeps out of the persistent files.
func render(m Model, floating map[string][]string) []Rendered {
	var out []Rendered
	add := func(name, kind string, w *ini) {
		out = append(out, Rendered{Name: FilePrefix + name + "." + kind, Content: header + strings.TrimPrefix(w.b.String(), "\n")})
	}
	for _, f := range m.Interfaces {
		if f.Kind == KindEthernet && f.MAC != "" {
			w := &ini{}
			w.section("Match")
			w.kv("PermanentMACAddress", f.MAC)
			w.section("Link")
			w.kv("Name", f.Name)
			add(f.Name, "link", w)
		}
		if f.Kind != KindEthernet {
			w := &ini{}
			w.section("NetDev")
			w.kv("Name", f.Name)
			w.kv("Kind", f.Kind)
			if f.Description != "" {
				w.kv("Description", oneLine(f.Description))
			}
			if f.MTU > 0 && f.Kind != KindBond && f.Kind != KindBridge {
				w.kv("MTUBytes", f.MTU)
			}
			switch f.Kind {
			case KindVLAN:
				w.section("VLAN")
				w.kv("Id", f.VLANID)
			case KindBond:
				w.section("Bond")
				w.kv("Mode", f.Bond.Mode)
				if f.Bond.MIIMonitorMs > 0 {
					w.kv("MIIMonitorSec", fmt.Sprintf("%dms", f.Bond.MIIMonitorMs))
				}
				if f.Bond.LACPRate != "" {
					w.kv("LACPTransmitRate", f.Bond.LACPRate)
				}
				if f.Bond.TransmitHashPolicy != "" {
					w.kv("TransmitHashPolicy", f.Bond.TransmitHashPolicy)
				}
			case KindBridge:
				w.section("Bridge")
				w.kv("STP", yn(f.Bridge.STP))
			}
			add(f.Name, "netdev", w)
		}
		add(f.Name, "network", networkFile(m, f, floating[f.Name]))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func networkFile(m Model, f Interface, floating []string) *ini {
	w := &ini{}
	w.section("Match")
	w.kv("Name", f.Name)
	master := m.MasterOf(f.Name)
	optional := !f.Enabled || f.Kind == KindDummy || master != "" || (len(f.Addresses) == 0 && !f.DHCP4 && !f.DHCP6)
	if f.MTU > 0 || !f.Enabled || optional {
		w.section("Link")
	}
	if f.MTU > 0 {
		w.kv("MTUBytes", f.MTU)
	}
	if !f.Enabled {
		w.kv("ActivationPolicy", "down")
	}
	if optional {
		w.kv("RequiredForOnline", "no")
	}
	w.section("Network")
	if f.Description != "" {
		w.kv("Description", oneLine(f.Description))
	}
	if master != "" {
		mi := m.Find(master)
		if mi.Kind == KindBond {
			w.kv("Bond", master)
		} else {
			w.kv("Bridge", master)
		}
		if mi.Kind == KindBond && mi.Bond != nil && mi.Bond.Primary == f.Name {
			w.kv("PrimarySlave", "yes")
		}
		w.kv("LinkLocalAddressing", "no")
		w.kv("IPv6AcceptRA", "no")
	} else {
		dhcp := "no"
		switch {
		case f.DHCP4 && f.DHCP6:
			dhcp = "yes"
		case f.DHCP4:
			dhcp = "ipv4"
		case f.DHCP6:
			dhcp = "ipv6"
		}
		w.kv("DHCP", dhcp)
		w.kv("LinkLocalAddressing", "ipv6")
		w.kv("IPv6AcceptRA", yn(f.AcceptRA))
		if f.Kind == KindDummy || f.Kind == KindBridge {
			w.kv("ConfigureWithoutCarrier", "yes")
		}
		w.kvs("Address", slices.DeleteFunc(slices.Clone(f.Addresses), func(a string) bool { return slices.Contains(floating, a) }))
		if f.Gateway4 != "" && !floatingDefault(m) {
			w.kv("Gateway", f.Gateway4)
		}
		if f.Gateway6 != "" {
			w.kv("Gateway", f.Gateway6)
		}
		w.kvs("DNS", f.DNS)
		if len(f.Domains) > 0 {
			w.kv("Domains", strings.Join(f.Domains, " "))
		}
	}
	w.kvs("VLAN", m.VLANsOn(f.Name))
	if master == "" && f.Gateway4 != "" && floatingDefault(m) {
		// 'Prefer a learned default': the static default becomes a
		// floating route that zebra reads as distance 250.
		w.section("Route")
		w.kv("Gateway", f.Gateway4)
		w.kv("Metric", floatingMetric)
	}
	for _, r := range m.Routes {
		if r.Interface != f.Name || r.Source == SourceLearned || r.Recursive {
			continue // a learned UE pool has no static route; FRR holds a recursive fallback
		}
		w.section("Route")
		w.kv("Destination", r.Destination)
		if r.Gateway != "" {
			w.kv("Gateway", r.Gateway)
		}
		if r.OnLink {
			w.kv("GatewayOnLink", "yes")
		}
		switch {
		case r.Source == SourceLearnedFallback:
			w.kv("Metric", floatingMetric)
		case r.Metric > 0:
			w.kv("Metric", r.Metric)
		}
		if r.Table > 0 {
			w.kv("Table", r.Table)
		}
	}
	return w
}

// floatingDefault reports whether the static IPv4 default gateway yields
// to a learned default.
func floatingDefault(m Model) bool {
	return m.Routing != nil && m.Routing.Import.PreferLearnedDefault
}

// Plan is what applying a new model needs besides writing the files.
type Plan struct {
	// Delete are virtual links to remove first: gone from the model, or with a
	// property the kernel can't change in place (kind, VLAN ID/parent, bond mode).
	Delete []string `json:"delete"`
	// Reconfigure are the links networkd must reconfigure.
	Reconfigure []string `json:"reconfigure"`
}

// MakePlan compares the committed model with the new one.
func MakePlan(old, cur Model) Plan {
	p := Plan{Delete: []string{}, Reconfigure: []string{}}
	for _, o := range old.Interfaces {
		n := cur.Find(o.Name)
		if o.Kind == KindEthernet {
			if n == nil {
				p.Reconfigure = append(p.Reconfigure, o.Name)
			}
			continue
		}
		switch {
		case n == nil, n.Kind != o.Kind,
			o.Kind == KindVLAN && (n.VLANID != o.VLANID || n.Parent != o.Parent),
			o.Kind == KindBond && n.Bond != nil && o.Bond != nil && n.Bond.Mode != o.Bond.Mode:
			p.Delete = append(p.Delete, o.Name)
		}
	}
	for _, n := range cur.Interfaces {
		if !slices.Contains(p.Reconfigure, n.Name) {
			p.Reconfigure = append(p.Reconfigure, n.Name)
		}
	}
	sort.Strings(p.Delete)
	sort.Strings(p.Reconfigure)
	return p
}
