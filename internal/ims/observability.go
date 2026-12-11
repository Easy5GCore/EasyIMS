package ims

import (
	"context"
	"fmt"

	"github.com/paulmataruso/easyims/internal/observability"
)

// Config-engine components of the monitoring stack (ADR-0019).
const (
	// MonitoringComponent is Prometheus, its exporters and the pyHSS
	// metric service.
	MonitoringComponent = "monitoring"
	// GrafanaComponent is Grafana and its provisioning.
	GrafanaComponent = "grafana"
)

// MonitoringUnits are started after the IMS functions, in this order.
var MonitoringUnits = []string{
	"pyhss-metric.service",
	"prometheus-node-exporter.service",
	"prometheus-mysqld-exporter.service",
	"prometheus-redis-exporter.service",
	"prometheus.service",
	"grafana-server.service",
}

// grafanaData are the values grafana.ini and the provisioning files share
// with the /grafana/ proxy in easyims-api.
type grafanaData struct {
	Socket, SubPath, Origin                 string
	HeaderUser, HeaderName, HeaderRole      string
	DashboardsDir, DatasourceUID, FolderUID string
	HomeFile                                string
}

// observabilityData is what the monitoring templates see.
type observabilityData struct {
	Site
	ScrapeTimeout int
	Grafana       grafanaData
}

func observabilityLayout() []mapping {
	const p, g = "observability/prometheus/", "observability/grafana/"
	mon, gr := MonitoringComponent, GrafanaComponent
	return []mapping{
		{p + "prometheus.yml.tmpl", "/etc/prometheus/prometheus.yml", mon, 0o644, "root", "root"},
		{p + "prometheus.default.tmpl", "/etc/default/prometheus", mon, 0o644, "root", "root"},
		{p + "node-exporter.default.tmpl", "/etc/default/prometheus-node-exporter", mon, 0o644, "root", "root"},
		{p + "mysqld-exporter.default.tmpl", "/etc/default/prometheus-mysqld-exporter", mon, 0o640, "root", "prometheus"},
		{p + "mysqld-exporter.cnf", "/etc/prometheus/mysqld-exporter.cnf", mon, 0o640, "root", "prometheus"},
		{p + "redis-exporter.default.tmpl", "/etc/default/prometheus-redis-exporter", mon, 0o644, "root", "root"},
		{"systemd/pyhss-metric.service", "/etc/systemd/system/pyhss-metric.service", mon, 0o644, "root", "root"},
		{g + "grafana.ini.tmpl", "/etc/grafana/grafana.ini", gr, 0o640, "root", "grafana"},
		{g + "datasource.yaml.tmpl", "/etc/grafana/provisioning/datasources/easyims.yaml", gr, 0o640, "root", "grafana"},
		{g + "dashboards.yaml.tmpl", "/etc/grafana/provisioning/dashboards/easyims.yaml", gr, 0o640, "root", "grafana"},
	}
}

// observabilityFiles renders Prometheus, the exporters' options, Grafana and
// the dashboards. With monitoring off nothing is rendered: the files stay
// as they are and the services are stopped.
func observabilityFiles(s Site) ([]File, error) {
	if !s.Metrics.Enabled {
		return nil, nil
	}
	dashboards, err := observability.Dashboards()
	if err != nil {
		return nil, err
	}
	home := ""
	for _, d := range dashboards {
		if d.UID == observability.HomeDashboardUID {
			home = d.File
		}
	}
	data := observabilityData{
		Site:          s,
		ScrapeTimeout: s.Metrics.scrapeTimeout(),
		Grafana: grafanaData{
			Socket: observability.GrafanaSocket, SubPath: observability.SubPath, Origin: observability.GrafanaOrigin,
			HeaderUser: observability.HeaderUser, HeaderName: observability.HeaderName, HeaderRole: observability.HeaderRole,
			DashboardsDir: observability.DashboardsDir, DatasourceUID: observability.DatasourceUID, FolderUID: observability.FolderUID,
			HomeFile: home,
		},
	}
	out, err := renderMappings(observabilityLayout(), data)
	if err != nil {
		return nil, err
	}
	for _, d := range dashboards {
		out = append(out, File{Path: observability.DashboardsDir + "/" + d.File, Component: GrafanaComponent,
			Content: string(d.JSON), Mode: 0o640, Owner: "root", Group: "grafana"})
	}
	return out, nil
}

// PrometheusURL is where the site's Prometheus answers.
func (m Metrics) PrometheusURL() string {
	return fmt.Sprintf("http://%s:%d", metricsAddr, m.Ports.Prometheus)
}

// MonitoringChecker reads the site's Prometheus and Grafana.
func MonitoringChecker(s Site) observability.Checker {
	s.Metrics.normalize()
	return observability.Checker{PrometheusURL: s.Metrics.PrometheusURL(), Upstream: observability.Upstream{Socket: observability.GrafanaSocket}}
}

// monitoringHealth reports the scrape targets and Grafana on the Health page.
func monitoringHealth(ctx context.Context, s Site, f *NFHealth) {
	st := MonitoringChecker(s).Check(ctx)
	if st.Prometheus.Error != "" {
		f.Problems = append(f.Problems, st.Prometheus.Error)
	}
	if st.Grafana.Error != "" {
		f.Problems = append(f.Problems, st.Grafana.Error)
	}
	if st.Prometheus.Up {
		f.Version = "Prometheus " + st.Prometheus.Version
		up := 0
		for _, t := range st.Prometheus.Targets {
			if t.Health == "up" {
				up++
				continue
			}
			name := t.Job
			if t.Role != "" {
				name += " " + t.Role
			}
			msg := name + " (" + t.Instance + ") is not scraped"
			if t.LastError != "" {
				msg += ": " + t.LastError
			}
			f.Problems = append(f.Problems, msg)
		}
		tone := ""
		if up < len(st.Prometheus.Targets) {
			tone = "warn"
		}
		f.Metrics = append(f.Metrics, Metric{Label: "Targets up", Value: fmt.Sprintf("%d of %d", up, len(st.Prometheus.Targets)), Tone: tone})
		f.Metrics = append(f.Metrics, Metric{Label: "Retention", Value: RetentionText(s.Metrics)})
	}
	if st.Grafana.Up {
		f.Metrics = append(f.Metrics, Metric{Label: "Grafana", Value: st.Grafana.Version})
	}
}

// RetentionText describes how long Prometheus keeps samples.
func RetentionText(m Metrics) string {
	t := fmt.Sprintf("%d days", m.RetentionDays)
	if m.RetentionSizeGB > 0 {
		t += fmt.Sprintf(", at most %d GB", m.RetentionSizeGB)
	}
	return t
}
