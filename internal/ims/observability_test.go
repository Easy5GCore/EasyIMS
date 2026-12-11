package ims

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/paulmataruso/easyims/internal/observability"
)

func renderedByPath(t *testing.T, s Site) map[string]File {
	t.Helper()
	s.Normalize()
	files, err := Render(s)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]File{}
	for _, f := range files {
		out[f.Path] = f
	}
	return out
}

func TestRenderMonitoring(t *testing.T) {
	s := testSite()
	s.Metrics.RetentionDays = 30
	s.Metrics.RetentionSizeGB = 20
	s.Metrics.ScrapeInterval = 30
	s.Metrics.Ports.PCSCF = 19161
	s.Normalize()
	fs := renderedByPath(t, s)

	prom := fs["/etc/prometheus/prometheus.yml"]
	if prom.Component != MonitoringComponent {
		t.Fatalf("prometheus.yml component %q", prom.Component)
	}
	for _, want := range []string{
		"scrape_interval: 30s", "scrape_timeout: 10s",
		`ims_domain: "` + s.Domain + `"`,
		`targets: ["127.0.0.1:9090"]`, `targets: ["127.0.0.1:9100"]`,
		`targets: ["127.0.0.1:19161"]`, "role: pcscf",
		`targets: ["127.0.0.1:9162"]`, "role: icscf",
		`targets: ["127.0.0.1:9163"]`, "role: scscf",
		`targets: ["127.0.0.1:9164"]`, `targets: ["127.0.0.1:9191"]`,
		`targets: ["127.0.0.1:9104"]`, `targets: ["127.0.0.1:9121"]`,
	} {
		if !strings.Contains(prom.Content, want) {
			t.Errorf("prometheus.yml lacks %q", want)
		}
	}
	args := fs["/etc/default/prometheus"].Content
	if !strings.Contains(args, `ARGS="--web.listen-address=127.0.0.1:9090 --storage.tsdb.retention.time=30d --storage.tsdb.retention.size=20GB"`) {
		t.Errorf("/etc/default/prometheus:\n%s", args)
	}
	for path, want := range map[string]string{
		"/etc/default/prometheus-node-exporter":    "--web.listen-address=127.0.0.1:9100 ",
		"/etc/default/prometheus-mysqld-exporter":  "--web.listen-address=127.0.0.1:9104 --config.my-cnf=/etc/prometheus/mysqld-exporter.cnf",
		"/etc/default/prometheus-redis-exporter":   "-web.listen-address=127.0.0.1:9121 ",
		"/etc/kamailio_pcscf/pcscf.cfg":            "listen=tcp:127.0.0.1:19161\n#!define WITH_PROMETHEUS\n#!define PROM_PORT 19161\n",
		"/etc/kamailio_icscf/icscf.cfg":            "listen=tcp:127.0.0.1:9162\n#!define WITH_PROMETHEUS\n#!define PROM_PORT 9162\n",
		"/etc/kamailio_scscf/scscf.cfg":            "listen=tcp:127.0.0.1:9163\n#!define WITH_PROMETHEUS\n#!define PROM_PORT 9163\n",
		"/etc/rtpengine/rtpengine.conf":            "listen-http = 127.0.0.1:9164\n",
		"/etc/pyhss/config.yaml":                   "bind_port: 9191",
		"/etc/systemd/system/pyhss-metric.service": "ExecStart=/opt/pyhss/.venv/bin/python /opt/pyhss/services/metricService.py",
	} {
		f, ok := fs[path]
		if !ok {
			t.Errorf("%s not rendered", path)
			continue
		}
		if !strings.Contains(f.Content, want) {
			t.Errorf("%s lacks %q", path, want)
		}
	}
	// The SIP listeners stay first: Kamailio sends from the first socket of
	// a protocol when none is forced.
	pc := fs["/etc/kamailio_pcscf/pcscf.cfg"].Content
	if strings.Index(pc, "listen=tcp:"+s.PCSCF.IP) > strings.Index(pc, "listen=tcp:127.0.0.1:19161") {
		t.Error("metrics listener declared before the SIP listener")
	}
	if !fs["/etc/systemd/system/pyhss-metric.service"].Unit {
		t.Error("pyhss-metric.service is not marked as a unit")
	}
	if f := fs["/etc/default/prometheus-mysqld-exporter"]; f.Mode != 0o640 || f.Group != "prometheus" {
		t.Errorf("mysqld exporter options: %o %s", f.Mode, f.Group)
	}

	ini := fs["/etc/grafana/grafana.ini"]
	if ini.Component != GrafanaComponent || ini.Group != "grafana" || ini.Mode != 0o640 {
		t.Errorf("grafana.ini: %s %s %o", ini.Component, ini.Group, ini.Mode)
	}
	// grafana.ini and the proxy must agree.
	for _, want := range []string{
		"protocol = socket\n", "socket = " + observability.GrafanaSocket + "\n",
		"root_url = " + observability.GrafanaOrigin + observability.SubPath + "\n", "serve_from_sub_path = true\n",
		"[auth.proxy]\nenabled = true\n", "header_name = " + observability.HeaderUser + "\n",
		"headers = Name:" + observability.HeaderName + " Role:" + observability.HeaderRole + "\n",
		"disable_login_form = true\n", "[auth.anonymous]\nenabled = false\n", "[auth.basic]\nenabled = false\n",
		"reporting_enabled = false\n", "check_for_updates = false\n", "disable_initial_admin_creation = true\n",
		"default_home_dashboard_path = " + observability.DashboardsDir + "/ims-overview.json\n",
	} {
		if !strings.Contains(ini.Content, want) {
			t.Errorf("grafana.ini lacks %q", want)
		}
	}
	dsrc := fs["/etc/grafana/provisioning/datasources/easyims.yaml"].Content
	for _, want := range []string{"uid: " + observability.DatasourceUID, "url: http://127.0.0.1:9090", "timeInterval: 30s"} {
		if !strings.Contains(dsrc, want) {
			t.Errorf("datasource lacks %q", want)
		}
	}
	if !strings.Contains(fs["/etc/grafana/provisioning/dashboards/easyims.yaml"].Content, "path: "+observability.DashboardsDir) {
		t.Error("dashboard provider path")
	}
	ds, err := observability.Dashboards()
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range ds {
		f, ok := fs[observability.DashboardsDir+"/"+d.File]
		if !ok || !json.Valid([]byte(f.Content)) || f.Component != GrafanaComponent {
			t.Errorf("dashboard %s: rendered %v", d.File, ok)
		}
	}

	if got := startOrder(s); !slices.Contains(got, "prometheus.service") || got[len(got)-1] != "grafana-server.service" {
		t.Errorf("start order %v", got)
	}
}

func TestRenderMonitoringOff(t *testing.T) {
	s := testSite()
	s.Metrics.Enabled = false
	fs := renderedByPath(t, s)
	for p, f := range fs {
		if f.Component == MonitoringComponent || f.Component == GrafanaComponent {
			t.Errorf("%s rendered with monitoring off", p)
		}
	}
	for _, p := range []string{"/etc/kamailio_pcscf/pcscf.cfg", "/etc/kamailio_icscf/icscf.cfg", "/etc/kamailio_scscf/scscf.cfg"} {
		c := fs[p].Content
		if strings.Contains(c, "127.0.0.1:916") || strings.Contains(c, "\n#!define WITH_PROMETHEUS") || !strings.Contains(c, "##!define WITH_PROMETHEUS") {
			t.Errorf("%s still has the metrics listener", p)
		}
	}
	if strings.Contains(fs["/etc/rtpengine/rtpengine.conf"].Content, "listen-http") {
		t.Error("rtpengine still listens for HTTP")
	}
	if slices.Contains(startOrder(s), "prometheus.service") {
		t.Error("monitoring units started with monitoring off")
	}
}

func TestMetricsDefaultsAndValidation(t *testing.T) {
	// A site saved before monitoring existed gets the defaults.
	var old Site
	if err := json.Unmarshal([]byte(`{"domain":"ims.example"}`), &old); err != nil {
		t.Fatal(err)
	}
	old.Metrics.normalize()
	if old.Metrics != DefaultMetrics() {
		t.Errorf("old site: %+v", old.Metrics)
	}
	// A saved "off" stays off, with the other settings filled in.
	var off0 Site
	if err := json.Unmarshal([]byte(`{"metrics":{"enabled":false}}`), &off0); err != nil {
		t.Fatal(err)
	}
	off0.Metrics.normalize()
	if off0.Metrics.Enabled || off0.Metrics.Ports.Prometheus != 9090 || off0.Metrics.RetentionDays != 15 {
		t.Errorf("saved off: %+v", off0.Metrics)
	}

	bad := func(mod func(*Metrics), want string) {
		t.Helper()
		m := DefaultMetrics()
		mod(&m)
		errs := m.validate()
		for _, e := range errs {
			if strings.Contains(e.Error(), want) {
				return
			}
		}
		t.Errorf("want an error containing %q, got %v", want, errs)
	}
	bad(func(m *Metrics) { m.RetentionDays = 0 }, "retention")
	bad(func(m *Metrics) { m.RetentionSizeGB = -1 }, "size limit")
	bad(func(m *Metrics) { m.ScrapeInterval = 2 }, "scrape interval")
	bad(func(m *Metrics) { m.Ports.Node = 80 }, "1024–65535")
	bad(func(m *Metrics) { m.Ports.HSS = 8080 }, "already used")
	bad(func(m *Metrics) { m.Ports.Redis = m.Ports.MariaDB }, "both use port")
	if errs := DefaultMetrics().validate(); len(errs) != 0 {
		t.Errorf("defaults: %v", errs)
	}
	off := DefaultMetrics()
	off.Enabled, off.Ports.Node = false, 1
	if errs := off.validate(); len(errs) != 0 {
		t.Errorf("monitoring off is not validated: %v", errs)
	}
	if m := (Metrics{ScrapeInterval: 5}); m.scrapeTimeout() != 5 {
		t.Error("scrape timeout above the interval")
	}

	// A metrics port that collides with a CSCF on 127.0.0.1.
	s := testSite()
	s.Normalize()
	s.ICSCF.IP, s.ICSCF.Port = "127.0.0.1", s.Metrics.Ports.Node
	if !s.ASPortsClash() {
		t.Error("clash between the I-CSCF and the node exporter not found")
	}
	s.Metrics.Enabled = false
	if s.ASPortsClash() {
		t.Error("clash reported with monitoring off")
	}
}
