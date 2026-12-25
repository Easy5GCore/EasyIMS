package network

// frr-reload.py's delta: parsing its --test output, and labelling each line
// with what applying it does to the sessions (l3-routing-plan §6.1). The
// classes come from the lab runs of research note 15 §A4; the "expected"
// ones are standard FRR behaviour not exercised there.

import (
	"regexp"
	"slices"
	"strings"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

// DeltaSep joins a delta line to its parent contexts.
const DeltaSep = agentapi.FRRDeltaSep

// ReloadDelta is a parsed frr-reload.py --test.
type ReloadDelta struct {
	Add    []string `json:"add"`
	Delete []string `json:"delete"`
}

// ParseReloadOutput reads frr-reload.py --test output into leaf lines with
// their context.
func ParseReloadOutput(out string) ReloadDelta {
	add, del := agentapi.ParseFRRReload(out)
	return ReloadDelta{Add: add, Delete: del}
}

// Impact classes of a delta line.
const (
	ImpactHitless       = "hitless"
	ImpactBGPReset      = "bgp-reset"
	ImpactBGPResetMaybe = "bgp-reset-expected"
	ImpactOSPFDrop      = "ospf-adjacency"
	ImpactOSPFClear     = "ospf-clear"
	ImpactProcess       = "process"
)

// RoutingImpact groups delta lines with the same effect on one target.
type RoutingImpact struct {
	Class  string   `json:"class" enum:"hitless,bgp-reset,bgp-reset-expected,ospf-adjacency,ospf-clear,process" doc:"hitless: applied without touching sessions (lab-verified); bgp-reset: resets the BGP session (lab-verified); bgp-reset-expected: resets it (standard FRR behaviour); ospf-adjacency: drops the OSPF adjacency until both ends match; ospf-clear: takes effect after the OSPF process restarts; process: starts, stops or reloads FRR daemons"`
	Target string   `json:"target" doc:"The neighbor, link or object affected"`
	Text   string   `json:"text" doc:"What happens, in plain words"`
	Lines  []string `json:"lines"`
}

var (
	reNeighbor = regexp.MustCompile(`neighbor (\S+) (\S+)`)
	reIface    = regexp.MustCompile(`^interface (\S+)`)
	// reStubArea is the per-address form used on stub interfaces.
	reStubArea = regexp.MustCompile(`^ip ospf area \S+ \S+$`)
)

// ClassifyDelta labels each line of d; transits are the interfaces that
// form adjacencies (any other interface only announces its addresses).
func ClassifyDelta(d ReloadDelta, transits []string) []RoutingImpact {
	var out []RoutingImpact
	add := func(class, target, text, line string) {
		for i := range out {
			if out[i].Class == class && out[i].Target == target {
				out[i].Lines = append(out[i].Lines, line)
				return
			}
		}
		out = append(out, RoutingImpact{Class: class, Target: target, Text: text, Lines: []string{line}})
	}
	// A neighbor whose remote-as line is only added is new: its session
	// starts, no running session resets.
	remoteAS := func(lines []string) map[string]bool {
		out := map[string]bool{}
		for _, l := range lines {
			parts := strings.Split(l, DeltaSep)
			if !strings.HasPrefix(strings.TrimPrefix(parts[0], "no "), "router bgp") || len(parts) < 2 {
				continue
			}
			if mm := reNeighbor.FindStringSubmatch(strings.TrimPrefix(parts[len(parts)-1], "no ")); mm != nil && mm[2] == "remote-as" {
				out[mm[1]] = true
			}
		}
		return out
	}
	added, removed := remoteAS(d.Add), remoteAS(d.Delete)
	classify := func(line string, deleted bool) {
		parts := strings.Split(line, DeltaSep)
		leaf := strings.TrimPrefix(parts[len(parts)-1], "no ")
		top := strings.TrimPrefix(parts[0], "no ")
		switch {
		case strings.HasPrefix(top, "router bgp"):
			if len(parts) == 1 {
				add(ImpactBGPResetMaybe, "BGP", "BGP starts or stops: every session is (re)established", line)
				return
			}
			if mm := reNeighbor.FindStringSubmatch(leaf); mm != nil {
				peer, what := mm[1], mm[2]
				switch {
				case !deleted && added[peer] && !removed[peer]:
					add(ImpactHitless, peer, "adds the neighbor "+peer+": its session starts, other sessions are not touched", line)
					return
				case deleted && removed[peer] && !added[peer]:
					add(ImpactBGPResetMaybe, peer, "removes the neighbor "+peer+": its session ends", line)
					return
				}
				switch what {
				case "password":
					add(ImpactBGPReset, peer, "resets the BGP session with "+peer+" (it stays down until both ends have the same password)", line)
				case "bfd":
					if deleted && strings.TrimSpace(leaf) == "neighbor "+peer+" bfd" {
						add(ImpactBGPReset, peer, "resets the BGP session with "+peer+" (BFD turned off)", line)
					} else {
						add(ImpactHitless, peer, "applied without resetting the session with "+peer, line)
					}
				case "remote-as", "update-source", "ebgp-multihop", "ttl-security", "activate", "local-as":
					add(ImpactBGPResetMaybe, peer, "resets the BGP session with "+peer, line)
				case "shutdown":
					add(ImpactBGPResetMaybe, peer, "brings the session with "+peer+" down or up", line)
				default:
					add(ImpactHitless, peer, "applied without resetting the session with "+peer, line)
				}
				return
			}
			switch {
			case strings.HasPrefix(leaf, "bgp router-id"), strings.HasPrefix(leaf, "bgp ebgp-requires-policy"), strings.HasPrefix(leaf, "bgp graceful-restart"):
				add(ImpactBGPResetMaybe, "BGP", "resets every BGP session", line)
			default:
				add(ImpactHitless, "BGP", "applied without resetting BGP sessions", line)
			}
		case strings.HasPrefix(top, "interface "):
			mm := reIface.FindStringSubmatch(top)
			iface := mm[1]
			switch {
			case !slices.Contains(transits, iface) || strings.Contains(leaf, "passive") || reStubArea.MatchString(leaf):
				add(ImpactHitless, iface, "changes what "+iface+" announces; adjacencies stay up", line)
			case strings.Contains(leaf, " area") || strings.Contains(leaf, "network ") || strings.Contains(leaf, "authentication") ||
				strings.Contains(leaf, "message-digest-key") || strings.Contains(leaf, "hello-interval") || strings.Contains(leaf, "dead-interval"):
				add(ImpactOSPFDrop, iface, "drops the OSPF adjacency on "+iface+" until both ends match", line)
			default:
				add(ImpactHitless, iface, "applied on "+iface+" without dropping the adjacency", line)
			}
		case strings.HasPrefix(top, "key chain "):
			add(ImpactOSPFDrop, strings.TrimPrefix(top, "key chain "), "a changed key drops the adjacency after the dead interval until the neighbor has the same key", line)
		case strings.HasPrefix(top, "router ospf"):
			if len(parts) == 1 {
				add(ImpactProcess, "OSPF", "OSPF starts or stops", line)
				return
			}
			if strings.Contains(leaf, "router-id") {
				add(ImpactOSPFClear, "OSPF", "a new router ID takes effect when the OSPF process restarts (clear ip ospf process)", line)
				return
			}
			add(ImpactHitless, "OSPF", "applied without dropping adjacencies", line)
		case strings.HasPrefix(top, "bfd"):
			add(ImpactHitless, "BFD", "BFD timers change; sessions stay up", line)
		default:
			add(ImpactHitless, "policy", "prefix-lists, route-maps and routes: applied without resetting anything", line)
		}
	}
	for _, l := range d.Delete {
		classify(l, true)
	}
	for _, l := range d.Add {
		classify(l, false)
	}
	return out
}

// Disruptive reports whether an impact touches a session.
func (i RoutingImpact) Disruptive() bool {
	return i.Class != ImpactHitless
}
