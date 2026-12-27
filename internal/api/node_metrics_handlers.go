package api

import (
	"context"
	"io"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/paulmataruso/easyims/internal/auth"
)

// DefaultNodeExporter is the node exporter the installer sets up on loopback.
const DefaultNodeExporter = "http://127.0.0.1:9100/metrics"

const maxNodeMetrics = 16 << 20

// registerNodeMetrics serves this host's node-exporter text to EasyManager, which
// feeds it to the core's Prometheus (job cluster_hosts) so one place sees every
// host's disk and memory. Only the owner token reads it, on the active node and
// on the standby alike (it is in standbyScopeOps); the exporter itself stays on
// loopback and no port is opened.
func (s *Server) registerNodeMetrics() {
	huma.Register(s.api, huma.Operation{OperationID: "getNodeMetrics", Method: http.MethodGet, Path: "/metrics/node",
		Summary: "This host's node-exporter metrics (Prometheus text), for EasyManager (owner token)",
		Description: "200 with the Prometheus text of the node exporter on this host's loopback address, so EasyManager can feed every " +
			"host's disk and memory to the core's Prometheus without a port opened on the node. Served by the active node and by the " +
			"standby. 503 when the node exporter does not answer; 409 managed_by_easymanager for any caller but the owner token.",
		Tags: []string{"observability"}},
		func(ctx context.Context, _ *struct{}) (*huma.StreamResponse, error) {
			if _, err := require(ctx, auth.PermServicesRead); err != nil {
				return nil, err
			}
			if _, err := s.ownerOnly(ctx, "read the node's metrics"); err != nil {
				return nil, err
			}
			url := s.d.NodeExporterURL
			if url == "" {
				url = DefaultNodeExporter
			}
			rctx, cancel := context.WithTimeout(ctx, 8*time.Second)
			defer cancel()
			req, err := http.NewRequestWithContext(rctx, http.MethodGet, url, nil)
			if err != nil {
				return nil, s.internal(err)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				return nil, problem(http.StatusServiceUnavailable, "metrics.node_exporter_down", "the node exporter does not answer on this host")
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				return nil, problem(http.StatusBadGateway, "metrics.node_exporter", "the node exporter answered "+resp.Status)
			}
			text, err := io.ReadAll(io.LimitReader(resp.Body, maxNodeMetrics))
			if err != nil {
				return nil, problem(http.StatusBadGateway, "metrics.node_exporter", "the node exporter's answer could not be read")
			}
			return &huma.StreamResponse{Body: func(hc huma.Context) {
				hc.SetHeader("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
				_, _ = hc.BodyWriter().Write(text)
			}}, nil
		})
}
