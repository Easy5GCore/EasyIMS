package agentapi

import "context"

// Peer diagnosis (read-only): why is a peer down? The agent resolves the
// peer's name, looks up the route the host would use and tries one
// connection, so the Health page can show the cause next to the symptom.
// The agent does it (not the API) because it is the one component that
// sees the host's resolver files and routing tables as they are, and it
// holds the cache and the rate limit in one place.

// DiagTarget is one peer to diagnose.
type DiagTarget struct {
	// ID is the caller's key for the result.
	ID string `json:"id"`
	// Host is a name or an IP address.
	Host string `json:"host"`
	// Port and Proto (tcp, sctp, or "none" for a route lookup only) are
	// what to connect to.
	Port  int    `json:"port"`
	Proto string `json:"proto"`
}

// DiagRequest asks for several diagnoses at once (at most 16).
type DiagRequest struct {
	Targets []DiagTarget `json:"targets"`
}

// DiagResolve is the name lookup: which resolver answered.
type DiagResolve struct {
	Host string `json:"host"`
	// Source is what answered: "address" (the host is an address),
	// "/etc/hosts", or "dns <server>".
	Source    string   `json:"source"`
	Addresses []string `json:"addresses"`
	Error     string   `json:"error,omitempty" required:"false"`
}

// DiagRoute is the kernel's route lookup for the peer's address.
type DiagRoute struct {
	Address   string `json:"address"`
	Interface string `json:"interface"`
	Gateway   string `json:"gateway,omitempty" required:"false"`
	// Source is where the route came from: connected, static, ospf, bgp,
	// dhcp, default (a default route, whatever installed it) or other.
	Source string `json:"source"`
	// Prefix is the matching route's destination ("default" for a default route).
	Prefix string `json:"prefix"`
	// Default is true when the best route is a default route.
	Default bool `json:"default"`
	// MgmtInterface is the interface of the host's default route, the
	// management link on a typical appliance.
	MgmtInterface string `json:"mgmt_interface,omitempty" required:"false"`
	// ViaMgmt is true when the route leaves by the management interface or
	// is a default route: not the service or transit network.
	ViaMgmt bool   `json:"via_mgmt"`
	Error   string `json:"error,omitempty" required:"false" doc:"Set when there is no route"`
}

// DiagConnect is one connection attempt.
type DiagConnect struct {
	Proto   string `json:"proto"`
	Address string `json:"address"`
	Port    int    `json:"port"`
	// Result: ok, refused (the host answered: nothing listens), timeout
	// (no answer: filtered, down or no return path), unreachable (no
	// route or ICMP unreachable) or error.
	Result string `json:"result" enum:"ok,refused,timeout,unreachable,error"`
	Detail string `json:"detail,omitempty" required:"false"`
	RTTMs  int64  `json:"rtt_ms"`
}

// DiagResult is the diagnosis of one target.
type DiagResult struct {
	ID      string       `json:"id"`
	Resolve DiagResolve  `json:"resolve"`
	Route   *DiagRoute   `json:"route,omitempty" required:"false"`
	Connect *DiagConnect `json:"connect,omitempty" required:"false"`
	// Level is ok (reachable), warn (reachable, but suspicious) or err.
	Level string `json:"level" enum:"ok,warn,err"`
	// Cause is the one-line cause.
	Cause string `json:"cause"`
	// Cached is true when the agent answered from its cache (at most 20 s old).
	Cached bool `json:"cached"`
}

// DiagResponse is the diagnoses, in request order.
type DiagResponse struct {
	Results []DiagResult `json:"results"`
}

// PMTURequest sends a few don't-fragment pings of one size to a neighbor
// on a connected interface (OSPF's MTU check).
type PMTURequest struct {
	Address   string `json:"address"`
	Interface string `json:"interface"`
	// MTU is the packet size to test; 0 uses the interface's MTU.
	MTU int `json:"mtu"`
}

// PMTUResponse is the ping result.
type PMTUResponse struct {
	Interface    string `json:"interface"`
	InterfaceMTU int    `json:"interface_mtu"`
	TestedMTU    int    `json:"tested_mtu"`
	Sent         int    `json:"sent"`
	Received     int    `json:"received"`
	// Result: ok (all answered), too_big (the path needs smaller packets),
	// no_answer (nothing answered: ICMP may be filtered) or error.
	Result string `json:"result" enum:"ok,too_big,no_answer,error"`
	// SeenMTU is the smaller MTU the kernel or a router reported, when it did.
	SeenMTU int    `json:"seen_mtu,omitempty" required:"false"`
	Detail  string `json:"detail"`
}

// DiagPeers diagnoses peers.
func (c *Client) DiagPeers(ctx context.Context, req DiagRequest) (*DiagResponse, error) {
	var out DiagResponse
	return &out, c.do(ctx, "POST", "/v1/diag/peers", req, &out)
}

// PingPMTU runs a don't-fragment ping test.
func (c *Client) PingPMTU(ctx context.Context, req PMTURequest) (*PMTUResponse, error) {
	var out PMTUResponse
	return &out, c.do(ctx, "POST", "/v1/diag/pmtu", req, &out)
}
