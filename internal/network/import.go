package network

import (
	"fmt"
	"net/netip"
	"sort"
	"strings"

	"github.com/goccy/go-yaml"
)

// LiveLink is the part of a live link the importer needs.
type LiveLink struct {
	Name    string
	Kind    string // netlink type: device, dummy, vlan, bridge, bond, ...
	PermMAC string
	MAC     string
	Static  []string // permanent addresses in CIDR form
}

// ImportNetplan builds a model from `netplan get all` output, looking up
// names of MAC-matched interfaces in the live links. Settings EasyIMS can't
// represent are returned as warnings, so nothing is lost silently.
func ImportNetplan(doc string, live []LiveLink) (Model, []string, error) {
	var root struct {
		Network map[string]any `yaml:"network"`
	}
	if err := yaml.Unmarshal([]byte(doc), &root); err != nil {
		return Model{}, nil, fmt.Errorf("netplan: %w", err)
	}
	var m Model
	var warn []string
	w := func(f string, a ...any) { warn = append(warn, fmt.Sprintf(f, a...)) }
	sections := map[string]string{"ethernets": KindEthernet, "dummy-devices": KindDummy, "vlans": KindVLAN, "bridges": KindBridge, "bonds": KindBond}
	known := map[string]bool{"version": true, "renderer": true}
	for k := range sections {
		known[k] = true
	}
	for k := range root.Network {
		if !known[k] {
			w("netplan section %q is not imported", k)
		}
	}
	if r, _ := root.Network["renderer"].(string); r != "" && r != "networkd" {
		w("netplan renderer is %q; EasyIMS uses systemd-networkd", r)
	}
	// Ethernet ids may differ from names; VLAN links and members refer to ids.
	idName := map[string]string{}
	type pending struct {
		id   string
		kind string
		def  map[string]any
	}
	var all []pending
	for sec, kind := range sections {
		defs, _ := root.Network[sec].(map[string]any)
		for id, d := range defs {
			dm, _ := d.(map[string]any)
			all = append(all, pending{id, kind, dm})
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].kind+all[i].id < all[j].kind+all[j].id })
	for _, p := range all {
		name := p.id
		if p.kind == KindEthernet {
			if sn, _ := p.def["set-name"].(string); sn != "" {
				name = sn
			} else if match, _ := p.def["match"].(map[string]any); match != nil {
				mac, _ := match["macaddress"].(string)
				for _, l := range live {
					if mac != "" && (strings.EqualFold(l.PermMAC, mac) || strings.EqualFold(l.MAC, mac)) {
						name = l.Name
					}
				}
			}
		}
		idName[p.id] = name
	}
	for _, p := range all {
		f, routes := importOne(idName[p.id], p.kind, p.def, idName, w)
		m.Interfaces = append(m.Interfaces, f)
		m.Routes = append(m.Routes, routes...)
	}
	m.Normalize()
	return m, warn, nil
}

func importOne(name, kind string, d map[string]any, idName map[string]string, w func(string, ...any)) (Interface, []Route) {
	f := Interface{Name: name, Kind: kind, Enabled: true, AcceptRA: true}
	handled := map[string]bool{}
	get := func(k string) any { handled[k] = true; return d[k] }
	str := func(k string) string { s, _ := get(k).(string); return s }
	boolean := func(k string, def bool) bool {
		switch v := get(k).(type) {
		case bool:
			return v
		case string:
			return v == "true" || v == "yes"
		}
		return def
	}
	num := func(v any) int {
		switch n := v.(type) {
		case uint64:
			return int(n)
		case int64:
			return int(n)
		case int:
			return n
		case float64:
			return int(n)
		}
		return 0
	}
	strs := func(v any) []string {
		var out []string
		l, _ := v.([]any)
		for _, x := range l {
			switch y := x.(type) {
			case string:
				out = append(out, y)
			case map[string]any:
				for k := range y {
					out = append(out, k) // address with options; options are dropped
					w("%s: options on address %s are not imported", name, k)
				}
			}
		}
		return out
	}
	f.DHCP4 = boolean("dhcp4", false)
	f.DHCP6 = boolean("dhcp6", false)
	f.AcceptRA = boolean("accept-ra", true)
	f.Addresses = strs(get("addresses"))
	f.MTU = num(get("mtu"))
	f.Gateway4 = str("gateway4")
	f.Gateway6 = str("gateway6")
	if ns, _ := get("nameservers").(map[string]any); ns != nil {
		f.DNS = strs(ns["addresses"])
		f.Domains = strs(ns["search"])
	}
	if opt := get("optional"); opt != nil {
		_ = opt // RequiredForOnline is derived; nothing to keep
	}
	get("link-local")
	get("renderer")
	switch kind {
	case KindEthernet:
		get("set-name")
		if match, _ := get("match").(map[string]any); match != nil {
			f.MAC, _ = match["macaddress"].(string)
			for k := range match {
				if k != "macaddress" && k != "name" {
					w("%s: match on %q is not imported", name, k)
				}
			}
		}
	case KindVLAN:
		f.VLANID = num(get("id"))
		f.Parent = idName[str("link")]
		if f.Parent == "" {
			f.Parent = str("link")
		}
	case KindBridge, KindBond:
		for _, mem := range strs(get("interfaces")) {
			if n := idName[mem]; n != "" {
				mem = n
			}
			f.Members = append(f.Members, mem)
		}
		params, _ := get("parameters").(map[string]any)
		if kind == KindBond {
			f.Bond = &BondOpts{Mode: "balance-rr"}
			if v, _ := params["mode"].(string); v != "" {
				f.Bond.Mode = v
			}
			if v, _ := params["lacp-rate"].(string); v != "" {
				f.Bond.LACPRate = v
			}
			if v, _ := params["transmit-hash-policy"].(string); v != "" {
				f.Bond.TransmitHashPolicy = v
			}
			if v, _ := params["primary"].(string); v != "" {
				f.Bond.Primary = idName[v]
			}
			if v, ok := params["mii-monitor-interval"]; ok {
				f.Bond.MIIMonitorMs = msValue(v)
			}
			for k := range params {
				if k != "mode" && k != "lacp-rate" && k != "transmit-hash-policy" && k != "primary" && k != "mii-monitor-interval" {
					w("%s: bond parameter %q is not imported", name, k)
				}
			}
		} else {
			f.Bridge = &BridgeOpts{STP: true}
			if v, ok := params["stp"].(bool); ok {
				f.Bridge.STP = v
			}
			for k := range params {
				if k != "stp" {
					w("%s: bridge parameter %q is not imported", name, k)
				}
			}
		}
	}
	var routes []Route
	rl, _ := get("routes").([]any)
	for _, r := range rl {
		rm, _ := r.(map[string]any)
		to, _ := rm["to"].(string)
		via, _ := rm["via"].(string)
		rt := Route{Destination: to, Gateway: via, Interface: name, Metric: num(rm["metric"]), Table: num(rm["table"])}
		if ol, ok := rm["on-link"].(bool); ok {
			rt.OnLink = ol
		}
		for k := range rm {
			if k != "to" && k != "via" && k != "metric" && k != "table" && k != "on-link" {
				w("%s: route option %q is not imported", name, k)
			}
		}
		// A plain default route becomes the interface's gateway.
		if (to == "default" || to == "0.0.0.0/0" || to == "::/0") && rt.Metric == 0 && rt.Table == 0 && !rt.OnLink {
			if g, err := netip.ParseAddr(via); err == nil {
				if g.Is4() && f.Gateway4 == "" {
					f.Gateway4 = via
					continue
				}
				if g.Is6() && f.Gateway6 == "" {
					f.Gateway6 = via
					continue
				}
			}
		}
		routes = append(routes, rt)
	}
	for k := range d {
		if !handled[k] {
			w("%s: netplan setting %q is not imported", name, k)
		}
	}
	return f, routes
}

func msValue(v any) int {
	switch n := v.(type) {
	case uint64:
		return int(n)
	case int64:
		return int(n)
	case string:
		var x int
		if _, err := fmt.Sscanf(strings.TrimSuffix(n, "ms"), "%d", &x); err == nil {
			return x
		}
	}
	return 0
}

// ImportLive builds a model from the running links when there is no netplan
// configuration: ethernet links with permanent addresses, and the default
// gateways from the main routing table.
func ImportLive(live []LiveLink, gw4, gw6 map[string]string) Model {
	var m Model
	for _, l := range live {
		if l.Kind != "device" || reservedName(l.Name) {
			continue
		}
		f := Interface{Name: l.Name, Kind: KindEthernet, Enabled: true, AcceptRA: true, Addresses: l.Static, MAC: l.PermMAC}
		f.Gateway4 = gw4[l.Name]
		f.Gateway6 = gw6[l.Name]
		m.Interfaces = append(m.Interfaces, f)
	}
	m.Normalize()
	return m
}
