package corelink

import (
	"net/netip"
	"strings"
	"time"
	"unicode/utf8"
)

// MaxPairService is how many service addresses a pair report may carry.
const MaxPairService = 64

// maxPairText caps every free-text field of a pair report, in runes.
const maxPairText = 64

// pairRoles are the roles a pair report may name; anything else reads as
// "unknown".
var pairRoles = map[string]bool{"active": true, "standby": true, "promoting": true, "demoting": true, "fault": true, "unknown": true}

// pairText trims s and cuts it to maxPairText runes.
func pairText(s string) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > maxPairText {
		s = string([]rune(s)[:maxPairText])
	}
	return s
}

// pairAddr returns the canonical form of an address, or "" when s is not
// one.
func pairAddr(s string) string {
	a, err := netip.ParseAddr(strings.TrimSpace(s))
	if err != nil {
		return ""
	}
	return a.Unmap().String()
}

// SanitisePair cleans a pair report read from the core's manifest before
// anything shows it: only nodes a and b, the sender a or b (else the whole
// report is dropped and nil comes back), short strings, valid addresses
// only, a known role, at most MaxPairService service addresses. The input
// is not changed.
func SanitisePair(in *Pair) *Pair {
	if in == nil {
		return nil
	}
	out := &Pair{Node: pairText(in.Node), Nodes: []PairNode{}}
	if out.Node != "a" && out.Node != "b" {
		return nil
	}
	seen := map[string]bool{}
	for _, n := range in.Nodes {
		id := pairText(n.ID)
		if (id != "a" && id != "b") || seen[id] {
			continue
		}
		seen[id] = true
		role := pairText(n.Role)
		if !pairRoles[role] {
			role = "unknown"
		}
		pn := PairNode{ID: id, Hostname: pairText(n.Hostname), Role: role, Management: pairAddr(n.Management),
			BGPAddress: pairAddr(n.BGPAddress), Version: pairText(n.Version)}
		if n.Holds != nil {
			h := *n.Holds
			pn.Holds = &h
		}
		out.Nodes = append(out.Nodes, pn)
	}
	if h := in.Health; h != nil {
		c := *h
		c.ReplicationFrom = pairText(c.ReplicationFrom)
		if c.ReplicationFrom != "a" && c.ReplicationFrom != "b" {
			c.ReplicationFrom = ""
		}
		out.Health = &c
	}
	for _, s := range in.Service {
		if a := pairAddr(s); a != "" && len(out.Service) < MaxPairService {
			out.Service = append(out.Service, a)
		}
	}
	return out
}

// CorePair is the core's pair report as last read from its manifest, and
// when it was read; nil when the core sent none (a single node, or an older
// core). It is kept in memory: the next manifest read replaces it.
func (s *Service) CorePair() (*Pair, time.Time) {
	s.pairMu.Lock()
	defer s.pairMu.Unlock()
	return s.corePair, s.corePairAt
}

// setCorePair records the pair of the manifest just read (nil clears it).
func (s *Service) setCorePair(p *Pair) {
	s.pairMu.Lock()
	defer s.pairMu.Unlock()
	s.corePair, s.corePairAt = p, time.Time{}
	if p != nil {
		s.corePairAt = time.Now().UTC()
	}
}
