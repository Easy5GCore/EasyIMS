package owner

import (
	"fmt"
	"net/netip"
	"strings"
	"time"
)

// ManagerNode is one EasyManager node in the owner record: its API URL and
// certificate pin, and, for a pair, what EasyManager last told about it: its
// role, its addresses and its health. The fields after the pin are optional
// (an older EasyManager, or a single one, sends none).
type ManagerNode struct {
	Name        string `json:"name,omitempty" maxLength:"64" doc:"The node's name"`
	URL         string `json:"url" maxLength:"256" doc:"The node's web/API base URL (https)"`
	Fingerprint string `json:"fingerprint" maxLength:"128" doc:"SHA-256 fingerprint of the node's HTTPS certificate"`
	Role        string `json:"role,omitempty" required:"false" enum:"active,standby,unknown," doc:"The node's role in EasyManager's pair, as EasyManager last told (empty: not told)"`
	Management  string `json:"management,omitempty" required:"false" maxLength:"64" doc:"The node's management address"`
	Transit     string `json:"transit,omitempty" required:"false" maxLength:"64" doc:"The node's address on the transit network"`
	Loopback    string `json:"loopback,omitempty" required:"false" maxLength:"64" doc:"The node's loopback /32"`
	Health      string `json:"health,omitempty" required:"false" enum:"ok,failing,unknown," doc:"The node's health as EasyManager last told"`
}

// ResendEvery is how often EasyManager re-sends its record (PUT /owner) even
// when nothing changed; a record older than three of these is stale: the
// roles and health in it are shown as unknown (StaleAfter).
const ResendEvery = 30 * time.Second

// StaleAfter is the age after which the roles and health in the record are no
// longer trusted.
const StaleAfter = 3 * ResendEvery

// Stale reports whether the record is too old for its roles and health.
func (r *Record) Stale(now time.Time) bool { return now.Sub(r.UpdatedAt) > StaleAfter }

func checkNodeExtras(n ManagerNode, i int) (ManagerNode, error) {
	bad := func(f string) error { return fmt.Errorf("%w: nodes[%d].%s", ErrInvalid, i, f) }
	out := ManagerNode{Role: strings.TrimSpace(n.Role), Health: strings.TrimSpace(n.Health)}
	switch out.Role {
	case "", "active", "standby", "unknown":
	default:
		return out, bad("role is active, standby or unknown")
	}
	switch out.Health {
	case "", "ok", "failing", "unknown":
	default:
		return out, bad("health is ok, failing or unknown")
	}
	for f, p := range map[string]*string{"management": &out.Management, "transit": &out.Transit, "loopback": &out.Loopback} {
		v := ""
		switch f {
		case "management":
			v = n.Management
		case "transit":
			v = n.Transit
		default:
			v = n.Loopback
		}
		v = strings.TrimSpace(v)
		if v != "" {
			if _, err := netip.ParseAddr(v); err != nil {
				return out, bad(f + " is an IP address")
			}
		}
		*p = v
	}
	return out, nil
}
