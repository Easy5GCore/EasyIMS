package agentapi

import "context"

// NetProbeRequest asks which of some addresses already answer ARP on an
// interface's subnet. Read-only: the agent sends a one-byte UDP datagram to
// each address (the kernel resolves it with ARP) and reads the neighbour
// table. It changes no configuration.
type NetProbeRequest struct {
	Interface string   `json:"interface"`
	Addresses []string `json:"addresses"`
}

// NetProbeResponse lists the addresses with a live neighbour entry.
type NetProbeResponse struct {
	InUse []string `json:"in_use"`
}

// MaxProbeAddresses bounds one probe.
const MaxProbeAddresses = 64

// NetProbe probes addresses on an interface (see NetProbeRequest).
func (c *Client) NetProbe(ctx context.Context, req NetProbeRequest) (*NetProbeResponse, error) {
	var out NetProbeResponse
	return &out, c.do(ctx, "POST", "/v1/net/probe", req, &out)
}
