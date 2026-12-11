package agent

import "testing"

func TestMonitoringAllowList(t *testing.T) {
	for _, p := range []string{
		"/etc/prometheus/prometheus.yml",
		"/etc/prometheus/mysqld-exporter.cnf",
		"/etc/default/prometheus",
		"/etc/default/prometheus-node-exporter",
		"/etc/default/prometheus-mysqld-exporter",
		"/etc/default/prometheus-redis-exporter",
		"/etc/grafana/grafana.ini",
		"/etc/grafana/provisioning/datasources/easyims.yaml",
		"/etc/grafana/dashboards/easyims/ims-overview.json",
		"/etc/systemd/system/pyhss-metric.service",
	} {
		if !pathAllowed(p) {
			t.Errorf("%s not allowed", p)
		}
	}
	for _, p := range []string{
		"/etc/default/prometheus-pushgateway",
		"/etc/default/grafana-server",
		"/etc/systemd/system/prometheus.service",
		"/etc/systemd/system/grafana-server.service.d/override.conf",
		"/var/lib/grafana/grafana.db",
	} {
		if pathAllowed(p) {
			t.Errorf("%s allowed", p)
		}
	}
	for _, u := range []string{"prometheus.service", "prometheus-node-exporter.service", "prometheus-mysqld-exporter.service",
		"prometheus-redis-exporter.service", "grafana-server.service", "pyhss-metric.service"} {
		if !unitAllowed(u) {
			t.Errorf("unit %s not allowed", u)
		}
	}
	for _, u := range []string{"prometheus-pushgateway.service", "grafana-agent.service", "prometheus-x.socket"} {
		if unitAllowed(u) {
			t.Errorf("unit %s allowed", u)
		}
	}
	argv, err := validators["promtool"]("/run/easyims/stage/x/prometheus.yml", nil)
	if err != nil || len(argv) != 4 || argv[0] != "promtool" || argv[1] != "check" || argv[2] != "config" {
		t.Errorf("promtool validator: %v %v", argv, err)
	}
}
