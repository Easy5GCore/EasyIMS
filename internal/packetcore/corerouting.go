package packetcore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"time"
)

const coreRoutingSetting = "packetcore.core_routing"

// PoolRoutes is what the packet core page shows about the core's UE pools:
// what the core said and the proposal that follows from it.
type PoolRoutes struct {
	Known bool          `json:"known" doc:"The core's UE routing has been recorded (from the link's manifest)"`
	Core  CoreRouting   `json:"core" doc:"What the core's manifest says about its UE pools"`
	Plan  PoolRoutePlan `json:"plan" doc:"The static routes proposed for them, compared with the network model"`
}

// ValidateCoreRouting checks a core routing view before it is stored.
func ValidateCoreRouting(c CoreRouting) error {
	if c.Mode != "l2" && c.Mode != "l3" {
		return errors.New("the mode must be l2 or l3")
	}
	if c.NextHop != "" {
		if a, err := netip.ParseAddr(c.NextHop); err != nil || !a.Is4() {
			return fmt.Errorf("%q is not an IPv4 address", c.NextHop)
		}
	}
	for _, p := range c.Pools {
		if _, ok := canon(p); !ok {
			return fmt.Errorf("%q is not an IPv4 pool (CIDR)", p)
		}
	}
	seen := map[string]bool{}
	for _, p := range c.Peers {
		a, err := netip.ParseAddr(p.Address)
		if err != nil {
			return fmt.Errorf("peer %q is not an address", p.Address)
		}
		if seen[a.String()] {
			return fmt.Errorf("peer %s is listed twice", a)
		}
		seen[a.String()] = true
		if p.Node != "" && p.Node != "a" && p.Node != "b" {
			return fmt.Errorf("peer %s: node %q is neither a nor b", a, p.Node)
		}
	}
	if len(c.Peers) > 8 {
		return errors.New("a core has at most 8 BGP speakers")
	}
	return nil
}

// CoreRoutingView returns the last recorded view of the core's UE pools.
func (s *Service) CoreRoutingView(ctx context.Context) (CoreRouting, bool, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE name = ?`, coreRoutingSetting).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return CoreRouting{Pools: []string{}}, false, nil
	}
	if err != nil {
		return CoreRouting{}, false, err
	}
	var c CoreRouting
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		return CoreRouting{}, false, err
	}
	if c.Pools == nil {
		c.Pools = []string{}
	}
	return c, true, nil
}

// SetCoreRouting records the core's UE routing view. The link calls it on
// every heartbeat and manifest refresh; a view that did not change is not
// written again. It changes nothing on the host: the proposal is read
// through PoolRoutes and applied from the Network page's review.
func (s *Service) SetCoreRouting(ctx context.Context, c CoreRouting) error {
	if err := ValidateCoreRouting(c); err != nil {
		return err
	}
	if c.Pools == nil {
		c.Pools = []string{}
	}
	if old, ok, err := s.CoreRoutingView(ctx); err == nil && ok {
		o, n := old, c
		o.SeenAt, n.SeenAt, o.Revision, n.Revision = "", "", 0, 0
		ob, _ := json.Marshal(o)
		nb, _ := json.Marshal(n)
		if string(ob) == string(nb) {
			return nil
		}
	}
	c.SeenAt = time.Now().UTC().Format(time.RFC3339)
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO app_settings (name, value) VALUES (?, ?) ON DUPLICATE KEY UPDATE value = VALUES(value)`, coreRoutingSetting, string(b))
	return err
}

// PoolRoutes compares the recorded core view with the network model.
func (s *Service) PoolRoutes(ctx context.Context) (*PoolRoutes, error) {
	c, known, err := s.CoreRoutingView(ctx)
	if err != nil {
		return nil, err
	}
	out := &PoolRoutes{Known: known, Core: c}
	if !known {
		out.Plan = PoolRoutePlan{Changes: []PoolRouteChange{}, RouterNeeds: []RouterNeed{}, Notes: []string{}, Problems: []string{}, InSync: true}
		return out, nil
	}
	m, err := s.net.Current(ctx)
	if err != nil {
		return nil, err
	}
	out.Plan = PlanPoolRoutes(m, c)
	return out, nil
}
