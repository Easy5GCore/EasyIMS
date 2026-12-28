// Package logs is EasyIMS's central logging: the merged, filtered view of
// every component's journal (served over REST and the WebSocket), exports,
// and shipping batches to remote servers over SSH/SFTP.
//
// All log text comes from easyims-agent, which reads journald for
// allow-listed units only and redacts secrets before anything leaves it.
package logs

import (
	"fmt"
	"slices"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/configengine"
)

// Function is a group of log sources that make up one IMS or host function
// (the unit of the "function" filter).
type Function struct {
	ID    string   `json:"id"`
	Title string   `json:"title"`
	Group string   `json:"group" doc:"ims, hss, media, pstn, sms, data, host or management"`
	Units []string `json:"units"`
	// Kernel functions read EasyIMS's firewall messages from the kernel log.
	Kernel bool `json:"kernel,omitempty"`
	// All functions select the whole journal, not a list of units.
	All bool `json:"all,omitempty" doc:"Selects the whole journal: every unit, the kernel and anything no other function names"`
}

// systemFunction is the catch-all: the whole journal of the node, which is
// every entry no other function claims (sshd, cron, systemd, kernel...).
const systemFunction = "system"

// componentFunctions renames configuration components whose name is a
// product rather than a function. Components not listed keep their own
// name and title, so new ones (TAS, SBC, monitoring…) appear automatically.
var componentFunctions = map[string]struct{ id, title string }{
	"pyhss":     {"hss", "HSS"},
	"rtpengine": {"media", "Media"},
	"mariadb":   {"database", "Database"},
	"redis":     {"cache", "Cache"},
	"dns":       {"dns", "DNS"},
	"asterisk":  {"pstn", "PSTN gateway"},
	"chrony":    {"time", "Time"},
}

// hostFunctions are log sources that are not configuration components.
var hostFunctions = []Function{
	{ID: "time", Title: "Time", Group: "host", Units: []string{"chrony.service"}},
	{ID: "network", Title: "Network", Group: "host", Units: []string{"systemd-networkd.service", "systemd-resolved.service"}},
	// FRR's daemons (zebra, ospfd, bgpd, bfdd, watchfrr) log to the journal
	// under frr.service.
	{ID: "routing", Title: "Dynamic routing", Group: "host", Units: []string{"frr.service"}},
	{ID: "firewall", Title: "Firewall", Group: "host", Kernel: true},
	{ID: "easyims", Title: "EasyIMS", Group: "management",
		Units: []string{"easyims-api.service", "easyims-agent.service", "easyims-net-guard.service", "easyims-firewall.service", "easyims-host-guard.service"}},
	// Everything the other functions do not name; no units of its own.
	{ID: systemFunction, Title: "System (all other logs)", Group: "host", All: true},
}

// Catalog maps functions to their units and back.
type Catalog struct {
	Functions []Function
	byID      map[string]int
	byUnit    map[string]string
	kernel    string
}

// NewCatalog builds the catalog from the configuration components plus the
// host functions. A unit belongs to the first function that lists it.
func NewCatalog(comps []configengine.Component) *Catalog {
	c := &Catalog{byID: map[string]int{}, byUnit: map[string]string{}}
	add := func(f Function) {
		var units []string
		for _, u := range f.Units {
			if _, taken := c.byUnit[u]; !taken {
				c.byUnit[u] = f.ID
				units = append(units, u)
			}
		}
		if len(units) == 0 && !f.Kernel && !f.All {
			return
		}
		if units == nil {
			units = []string{}
		}
		f.Units = units
		if i, ok := c.byID[f.ID]; ok {
			c.Functions[i].Units = append(c.Functions[i].Units, units...)
			return
		}
		if f.Kernel && c.kernel == "" {
			c.kernel = f.ID
		}
		c.byID[f.ID] = len(c.Functions)
		c.Functions = append(c.Functions, f)
	}
	for _, comp := range comps {
		f := Function{ID: comp.Name, Title: comp.Title, Group: comp.Group, Units: comp.Units}
		if m, ok := componentFunctions[comp.Name]; ok {
			f.ID, f.Title = m.id, m.title
		}
		add(f)
	}
	for _, f := range hostFunctions {
		add(f)
	}
	return c
}

// FunctionOf returns the function an entry belongs to.
func (c *Catalog) FunctionOf(e agentapi.LogEntry) string {
	if e.Kernel {
		return c.kernel
	}
	if f, ok := c.byUnit[e.Unit]; ok {
		return f
	}
	return systemFunction
}

// Function returns a function by ID.
func (c *Catalog) Function(id string) (Function, bool) {
	i, ok := c.byID[id]
	if !ok {
		return Function{}, false
	}
	return c.Functions[i], true
}

// Resolve turns function IDs and unit names into the units to read, whether
// firewall messages are included and whether the whole journal is read.
// Empty selections mean every function; firewall drops, which can outnumber
// everything else, are part of "everything" only when withKernel is set
// (log shipping), and the live viewer shows them when Firewall is picked.
// With withKernel, "everything" really is everything (all): the system
// function and anything no function names. all implies firewall.
func (c *Catalog) Resolve(fns, units []string, withKernel bool) ([]string, bool, bool, error) {
	var out []string
	firewall, all := false, false
	if len(fns) == 0 && len(units) == 0 {
		for _, f := range c.Functions {
			out = append(out, f.Units...)
			firewall = firewall || (f.Kernel && withKernel)
		}
		if withKernel {
			return out, true, true, nil
		}
		return out, firewall, false, nil
	}
	for _, id := range fns {
		f, ok := c.Function(id)
		if !ok {
			return nil, false, false, fmt.Errorf("unknown function %q", id)
		}
		out = append(out, f.Units...)
		firewall = firewall || f.Kernel || f.All
		all = all || f.All
	}
	for _, u := range units {
		if _, ok := c.byUnit[u]; !ok {
			return nil, false, false, fmt.Errorf("unit %q is not an EasyIMS log source", u)
		}
		out = append(out, u)
	}
	slices.Sort(out)
	return slices.Compact(out), firewall, all, nil
}
