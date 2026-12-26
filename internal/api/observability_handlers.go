package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/ims"
	"github.com/paulmataruso/easyims/internal/observability"
)

// ObservabilityState is the monitoring stack as the Dashboards page shows it.
type ObservabilityState struct {
	// Enabled is the site's monitoring switch (IMS setup → Services).
	Enabled bool `json:"enabled"`
	// Retention says how long Prometheus keeps samples.
	Retention string `json:"retention"`
	// GrafanaPath is where Grafana is served, behind the EasyIMS session.
	GrafanaPath string `json:"grafana_path"`
	// GrafanaRole is the Grafana role the caller gets.
	GrafanaRole string                    `json:"grafana_role" enum:"Viewer,Editor,Admin"`
	Dashboards  []observability.Dashboard `json:"dashboards"`
	// Status is read from Prometheus and Grafana; absent with monitoring off.
	Status *observability.Status `json:"status,omitempty" required:"false"`
}

func (s *Server) registerObservability() {
	huma.Register(s.api, huma.Operation{OperationID: "getObservability", Method: http.MethodGet, Path: "/observability",
		Summary: "Monitoring: Prometheus scrape targets, Grafana and the provisioned dashboards", Tags: []string{"observability"}},
		func(ctx context.Context, _ *struct{}) (*struct{ Body ObservabilityState }, error) {
			p, err := require(ctx, auth.PermServicesRead)
			if err != nil {
				return nil, err
			}
			st, err := s.d.IMS.Load(ctx)
			if err != nil {
				return nil, s.internal(err)
			}
			site := st.Site
			site.Normalize()
			dashboards, err := observability.Dashboards()
			if err != nil {
				return nil, s.internal(err)
			}
			role, _ := observability.RoleFor(p)
			out := ObservabilityState{Enabled: site.Metrics.Enabled, Retention: ims.RetentionText(site.Metrics),
				GrafanaPath: observability.SubPath, GrafanaRole: string(role), Dashboards: dashboards}
			if site.Metrics.Enabled {
				status := ims.MonitoringChecker(site).Check(ctx)
				out.Status = &status
			}
			return &struct{ Body ObservabilityState }{Body: out}, nil
		})
}

// grafanaProxy serves /grafana/ (ADR-0019): Grafana on its Unix socket,
// signed in as the EasyIMS user through auth.proxy.
func (s *Server) grafanaProxy() http.Handler {
	return observability.NewProxy(observability.ProxyOptions{
		Upstream:    observability.Upstream{Socket: observability.GrafanaSocket},
		Principal:   func(r *http.Request) *auth.Principal { return principalFrom(r.Context()) },
		DropCookies: []string{SessionCookie},
		LoginPath:   "/login",
		// Behind EasyManager's /p/<seg> proxy Grafana's pages and redirects are
		// rewritten to live under the prefix.
		Prefix: grafanaPrefix,
		Log:    s.d.Log,
	})
}

// grafanaPrefix is the proxy prefix Grafana's pages are rewritten to
// (EasyManager's /p/<seg>), by the same validation the UI's base path uses;
// "" for no header or an invalid one.
func grafanaPrefix(r *http.Request) string {
	return easyEnvOf(r).Base
}
