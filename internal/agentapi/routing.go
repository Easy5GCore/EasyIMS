package agentapi

import (
	"context"
	"encoding/json"
	"strings"
)

// Dynamic routing with FRR (ADR-0023). FRR is the network transaction's
// third backend, next to networkd and nftables: the API renders the files,
// the agent checks, applies, re-checks and rolls them back.

// RoutingFirewallBegin and RoutingFirewallEnd mark the routing rules in
// the ruleset file, so the recovery switch can drop them without the
// renderer.
const (
	RoutingFirewallBegin = "# EasyIMS routing rules begin"
	RoutingFirewallEnd   = "# EasyIMS routing rules end"
)

// RoutingSecretName is the secret-store name of a routing secret: kind
// "bgp" (a neighbor's TCP-MD5 password, id = its address) or "ospf" (a
// transit link's OSPF key, id = the interface). The renderer writes
// «secret:<name>» placeholders, and the agent redacts the live values
// back to the same placeholders, so diffs compare equal.
func RoutingSecretName(kind, id string) string {
	return "network.routing." + kind + "." + strings.NewReplacer(":", "-", "%", "-", "/", "-").Replace(id)
}

// NetRouting is the FRR part of a network change.
type NetRouting struct {
	// Enabled runs FRR; false stops and disables it and puts the files
	// that were there before EasyIMS managed FRR back.
	Enabled bool `json:"enabled"`
	// FRRConf is /etc/frr/frr.conf with the secrets in it (the agent never
	// logs it). Daemons is /etc/frr/daemons.
	FRRConf string `json:"frr_conf"`
	Daemons string `json:"daemons"`
	// Exporter is /etc/default/prometheus-frr-exporter.
	Exporter string `json:"exporter"`
	// PromTargets is Prometheus's file_sd target list for the FRR exporter
	// (an empty list when routing is off).
	PromTargets string `json:"prom_targets"`
	// Advanced are the operator's own lines (trimmed). A residual delta
	// after the apply made only of these is a warning; any other residual
	// line means the renderer is not canonical and the change rolls back.
	Advanced []string `json:"advanced,omitempty"`
}

// NetRoutingState is the FRR side of the live network state.
type NetRoutingState struct {
	// Installed is true when FRR and frr-reload.py are present.
	Installed bool `json:"installed"`
	Enabled   bool `json:"enabled"`
	Active    bool `json:"active"`
	// Daemons that run (zebra, bgpd, ospfd, ...).
	Daemons []string `json:"daemons"`
	// Managed is true once EasyIMS wrote frr.conf.
	Managed bool `json:"managed"`
	// FRRConf is frr.conf with every secret replaced by a placeholder.
	FRRConf string `json:"frr_conf"`
	// FileChanged is true when frr.conf is no longer the file EasyIMS
	// last applied (someone edited it, or ran "write" in vtysh). The
	// agent compares hashes itself: a hash of a file holding secrets
	// never leaves the host's root-only state directory.
	FileChanged bool   `json:"file_changed"`
	DaemonsConf string `json:"daemons_conf"`
	Exporter    string `json:"exporter"`
	// ExporterActive is the prometheus-frr-exporter service state.
	ExporterActive bool `json:"exporter_active"`
}

// RoutingCheckRequest checks a staged frr.conf (with its secrets).
type RoutingCheckRequest struct {
	FRRConf string `json:"frr_conf"`
}

// RoutingIssue is one problem vtysh found.
type RoutingIssue struct {
	Line int    `json:"line"`
	Text string `json:"text"`
}

// RoutingDelta is frr-reload.py's comparison of a file with the running
// configuration. Lines keep their context ("router bgp 65010" / " neighbor
// ..."): each entry is one line with its parents, joined by " > ".
type RoutingDelta struct {
	// Computed is false when FRR isn't running (every line is new).
	Computed bool     `json:"computed"`
	Add      []string `json:"add"`
	Delete   []string `json:"delete"`
	// Raw is frr-reload.py's output with secrets redacted.
	Raw string `json:"raw"`
}

// RoutingCheckResponse is the result of `vtysh -C` and `frr-reload.py --test`.
type RoutingCheckResponse struct {
	// Checked is false when FRR isn't installed (nothing could check it).
	Checked  bool           `json:"checked"`
	SyntaxOK bool           `json:"syntax_ok"`
	Issues   []RoutingIssue `json:"issues"`
	Output   string         `json:"output"`
	Delta    RoutingDelta   `json:"delta"`
}

// RoutingQueryRequest runs one allow-listed, read-only FRR query. Args are
// validated as addresses or prefixes; the agent builds the command itself.
type RoutingQueryRequest struct {
	Query string   `json:"query"`
	Args  []string `json:"args,omitempty"`
}

// RoutingQueryResponse is the query's JSON output (or text for
// running_delta), with secrets redacted.
type RoutingQueryResponse struct {
	JSON json.RawMessage `json:"json,omitempty"`
	Text string          `json:"text,omitempty"`
}

// RoutingCheck checks a staged frr.conf.
func (c *Client) RoutingCheck(ctx context.Context, req RoutingCheckRequest) (*RoutingCheckResponse, error) {
	var out RoutingCheckResponse
	return &out, c.do(ctx, "POST", "/v1/routing/check", req, &out)
}

// RoutingQuery runs an allow-listed FRR query.
func (c *Client) RoutingQuery(ctx context.Context, req RoutingQueryRequest) (*RoutingQueryResponse, error) {
	var out RoutingQueryResponse
	return &out, c.do(ctx, "POST", "/v1/routing/query", req, &out)
}

// RoutingDisable stops and disables FRR at once, outside any transaction:
// the `easyimsctl routing disable` recovery path.
func (c *Client) RoutingDisable(ctx context.Context) (*NetRoutingState, error) {
	var out NetRoutingState
	return &out, c.do(ctx, "POST", "/v1/routing/disable", struct{}{}, &out)
}
