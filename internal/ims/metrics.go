package ims

import (
	"encoding/json"
	"fmt"
	"slices"
)

// Metrics is the monitoring stack (ADR-0019): Prometheus scrapes every IMS
// function and the host, and Grafana shows the dashboards inside the
// EasyIMS web UI. Every metrics endpoint listens on 127.0.0.1 only.
type Metrics struct {
	Enabled bool `json:"enabled" doc:"Collect metrics with Prometheus and serve the Grafana dashboards"`
	// RetentionDays is how long Prometheus keeps samples.
	RetentionDays int `json:"retention_days" doc:"Days of metrics Prometheus keeps"`
	// RetentionSizeGB caps the metrics database; 0 means no size cap.
	RetentionSizeGB int `json:"retention_size_gb" doc:"Largest size of the metrics database in GB; 0 for no limit"`
	// ScrapeInterval is how often every endpoint is read, in seconds.
	ScrapeInterval int          `json:"scrape_interval" doc:"Seconds between scrapes"`
	Ports          MetricsPorts `json:"ports"`

	// present is set when a saved site has a metrics section, so a section
	// that only says "off" isn't taken for a site from before monitoring.
	present bool
}

// UnmarshalJSON records that the metrics section was there.
func (m *Metrics) UnmarshalJSON(b []byte) error {
	type plain Metrics
	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	*m = Metrics(p)
	m.present = true
	return nil
}

// MetricsPorts are the loopback TCP ports of Prometheus and every metrics
// endpoint it scrapes.
type MetricsPorts struct {
	Prometheus int `json:"prometheus" doc:"Prometheus web and API"`
	Node       int `json:"node" doc:"Host metrics (node exporter)"`
	PCSCF      int `json:"pcscf" doc:"P-CSCF statistics (Kamailio xhttp_prom)"`
	ICSCF      int `json:"icscf" doc:"I-CSCF statistics (Kamailio xhttp_prom)"`
	SCSCF      int `json:"scscf" doc:"S-CSCF statistics (Kamailio xhttp_prom)"`
	Media      int `json:"media" doc:"rtpengine HTTP listener (/metrics)"`
	HSS        int `json:"hss" doc:"pyHSS metric service"`
	MariaDB    int `json:"mariadb" doc:"MariaDB exporter"`
	Redis      int `json:"redis" doc:"Redis exporter"`
	Asterisk   int `json:"asterisk" required:"false" doc:"PSTN gateway (Asterisk) metrics"`
	TAS        int `json:"tas" required:"false" doc:"TAS statistics (Kamailio xhttp_prom)"`
	FRR        int `json:"frr" required:"false" doc:"Dynamic routing (prometheus-frr-exporter); scraped while dynamic routing is on"`
	TestPhone  int `json:"test_phone" required:"false" doc:"The built-in test phone's metrics (served by easyims-api on loopback)"`
}

// metricsAddr is where every metrics endpoint listens.
const metricsAddr = "127.0.0.1"

// DefaultMetrics returns the monitoring defaults. The exporters keep their
// usual ports; the Kamailio and rtpengine listeners use 9161–9164.
func DefaultMetrics() Metrics {
	return Metrics{
		Enabled: true, RetentionDays: 15, RetentionSizeGB: 0, ScrapeInterval: 15,
		Ports: MetricsPorts{Prometheus: 9090, Node: 9100, PCSCF: 9161, ICSCF: 9162, SCSCF: 9163, Media: 9164, HSS: 9191, MariaDB: 9104, Redis: 9121, Asterisk: 9188, TAS: 9165, FRR: 9342, TestPhone: 9171},
	}
}

// normalize applies the defaults to a site saved before monitoring existed
// (no metrics section at all) and to unset fields.
func (m *Metrics) normalize() {
	d := DefaultMetrics()
	if !m.present && *m == (Metrics{}) {
		*m = d
		return
	}
	if m.RetentionDays == 0 {
		m.RetentionDays = d.RetentionDays
	}
	if m.ScrapeInterval == 0 {
		m.ScrapeInterval = d.ScrapeInterval
	}
	fill := func(p *int, v int) {
		if *p == 0 {
			*p = v
		}
	}
	fill(&m.Ports.Prometheus, d.Ports.Prometheus)
	fill(&m.Ports.Node, d.Ports.Node)
	fill(&m.Ports.PCSCF, d.Ports.PCSCF)
	fill(&m.Ports.ICSCF, d.Ports.ICSCF)
	fill(&m.Ports.SCSCF, d.Ports.SCSCF)
	fill(&m.Ports.Media, d.Ports.Media)
	fill(&m.Ports.HSS, d.Ports.HSS)
	fill(&m.Ports.MariaDB, d.Ports.MariaDB)
	fill(&m.Ports.Redis, d.Ports.Redis)
	fill(&m.Ports.Asterisk, d.Ports.Asterisk)
	fill(&m.Ports.TAS, d.Ports.TAS)
	fill(&m.Ports.FRR, d.Ports.FRR)
	fill(&m.Ports.TestPhone, d.Ports.TestPhone)
}

type metricsEndpoint struct {
	name string
	port int
}

func (m Metrics) endpoints() []metricsEndpoint {
	p := m.Ports
	return []metricsEndpoint{
		{"Prometheus", p.Prometheus}, {"node exporter", p.Node},
		{"P-CSCF metrics", p.PCSCF}, {"I-CSCF metrics", p.ICSCF}, {"S-CSCF metrics", p.SCSCF},
		{"rtpengine metrics", p.Media}, {"HSS metrics", p.HSS},
		{"MariaDB exporter", p.MariaDB}, {"Redis exporter", p.Redis},
		{"PSTN gateway metrics", p.Asterisk},
		{"TAS metrics", p.TAS},
		{"FRR exporter", p.FRR},
		{"test phone metrics", p.TestPhone},
	}
}

// reservedLoopbackTCP are TCP ports other services already use on
// 127.0.0.1: BIND, rndc, MariaDB, Redis, the pyHSS API, the EasyIMS UI.
var reservedLoopbackTCP = []int{53, 953, 3306, 6379, 8080, 8443}

func (m Metrics) validate() []error {
	if !m.Enabled {
		return nil
	}
	var errs []error
	bad := func(f string, a ...any) { errs = append(errs, fmt.Errorf(f, a...)) }
	if m.RetentionDays < 1 || m.RetentionDays > 3650 {
		bad("metrics retention must be 1–3650 days")
	}
	if m.RetentionSizeGB < 0 || m.RetentionSizeGB > 10000 {
		bad("metrics size limit must be 0–10000 GB")
	}
	if m.ScrapeInterval < 5 || m.ScrapeInterval > 300 {
		bad("scrape interval must be 5–300 seconds")
	}
	seen := map[int]string{}
	for _, ep := range m.endpoints() {
		if ep.port < 1024 || ep.port > 65535 {
			bad("%s port %d must be 1024–65535", ep.name, ep.port)
			continue
		}
		if slices.Contains(reservedLoopbackTCP, ep.port) {
			bad("%s port %d is already used on 127.0.0.1", ep.name, ep.port)
		}
		if other, ok := seen[ep.port]; ok {
			bad("%s and %s both use port %d", other, ep.name, ep.port)
		}
		seen[ep.port] = ep.name
	}
	return errs
}

// scrapeTimeout is the scrape timeout: at most 10 s and never longer than
// the interval, as Prometheus requires.
func (m Metrics) scrapeTimeout() int {
	return min(10, m.ScrapeInterval)
}
