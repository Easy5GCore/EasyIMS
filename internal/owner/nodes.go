package owner

import (
	"context"
	"net"
	"net/netip"
	"os"
	"strconv"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/hanode"
	"github.com/Easy5GCore/EasyCore-HA/ownerclaim"
	_ "github.com/paulmataruso/easyims/internal/haprod" // the HA module's EasyIMS names
)

// PairNode is one node of the EasyIMS pair as EasyManager needs it to reach
// and pin it.
type PairNode struct {
	Letter      string `json:"letter" enum:"a,b" doc:"The node's letter in the HA pair (a for a standalone node)"`
	Name        string `json:"name" doc:"The node's host name"`
	URL         string `json:"url" doc:"The node's API URL (https://<management address>:<port>)" example:"https://192.0.2.10:8443"`
	Fingerprint string `json:"fingerprint" doc:"SHA-256 of the node's API leaf certificate, upper-case colon-hex: EasyManager pins it" example:"AB:CD:..."`
}

// PairNodes is GET /owner/nodes.
type PairNodes struct {
	Nodes []PairNode `json:"nodes"`
}

// PutSelfNode writes this node's own row (its letter is the key); each node
// of an HA pair writes only its own, and the replicated database carries it
// to the other.
func (s *Service) PutSelfNode(ctx context.Context, n PairNode) error {
	_, err := s.o.DB.ExecContext(ctx, `REPLACE INTO owner_nodes (letter, name, url, fingerprint, updated_at) VALUES (?,?,?,?,?)`,
		n.Letter, n.Name, n.URL, n.Fingerprint, s.now())
	return err
}

// Nodes lists the pair's nodes, a before b.
func (s *Service) Nodes(ctx context.Context) (*PairNodes, error) {
	rows, err := s.o.DB.QueryContext(ctx, `SELECT letter, name, url, fingerprint FROM owner_nodes ORDER BY letter`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := &PairNodes{Nodes: []PairNode{}}
	for rows.Next() {
		var n PairNode
		if err := rows.Scan(&n.Letter, &n.Name, &n.URL, &n.Fingerprint); err != nil {
			return nil, err
		}
		out.Nodes = append(out.Nodes, n)
	}
	return out, rows.Err()
}

// SelfNode describes this node: the letter and management address of the HA
// node file (haNodePath; none: a standalone node, letter a, its first global
// address), the API port of listen, and the certificate's fingerprint.
// ok is false when no address can be told.
func SelfNode(haNodePath, listen, fingerprint string) (PairNode, bool) {
	fp, err := ownerclaim.NormFingerprint(fingerprint)
	if err != nil {
		return PairNode{}, false
	}
	host, _ := os.Hostname()
	n := PairNode{Letter: "a", Name: host, Fingerprint: fp}
	var addr netip.Addr
	if hn, err := hanode.LoadOrNil(haNodePath); err == nil && hn != nil {
		n.Letter, addr = string(hn.ID), hn.Management
		if hn.Hostname != "" {
			n.Name = hn.Hostname
		}
	} else {
		addr = firstGlobal()
	}
	_, p, err := net.SplitHostPort(listen)
	if err != nil {
		return PairNode{}, false
	}
	if port, err := strconv.ParseUint(p, 10, 16); err != nil || port == 0 || !addr.IsValid() || addr.IsUnspecified() {
		return PairNode{}, false
	}
	n.URL = "https://" + net.JoinHostPort(addr.String(), p)
	return n, true
}

// firstGlobal is this host's first non-loopback, non-link-local address.
func firstGlobal() netip.Addr {
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if ip, ok := netip.AddrFromSlice(a.(*net.IPNet).IP); ok {
			ip = ip.Unmap()
			if ip.IsGlobalUnicast() && !ip.IsLinkLocalUnicast() {
				return ip
			}
		}
	}
	return netip.Addr{}
}

// KeepSelfNode writes this node's row now and again whenever the
// certificate's fingerprint changes, until ctx ends (it checks every
// minute).
func (s *Service) KeepSelfNode(ctx context.Context, haNodePath, listen string, fingerprint func() string, onErr func(error)) {
	last := ""
	put := func() {
		fp := fingerprint()
		if fp == "" || fp == last {
			return
		}
		n, ok := SelfNode(haNodePath, listen, fp)
		if !ok {
			return
		}
		if err := s.PutSelfNode(ctx, n); err != nil {
			if onErr != nil {
				onErr(err)
			}
			return
		}
		last = fp
	}
	put()
	go func() {
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				put()
			}
		}
	}()
}
