package chfgw

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
)

// metrics is a minimal Prometheus registry (text exposition format 0.0.4):
// labelled counters plus gauges computed at scrape time. Every name has
// the easyims_chfgw_ prefix.
type metrics struct {
	mu       sync.Mutex
	counters map[string]map[string]float64 // name -> label set -> value
	types    map[string]string             // name -> counter (default) or untyped
	help     map[string]string
	gauges   []gauge
}

type gauge struct {
	name, help string
	fn         func() []sample
}

type sample struct {
	labels string // `a="x",b="y"`
	value  float64
}

func newMetrics() *metrics {
	m := &metrics{counters: map[string]map[string]float64{}, types: map[string]string{}, help: map[string]string{}}
	m.describe("easyims_chfgw_ccr_total", "Credit-Control-Requests answered, by request type and Result-Code.")
	m.describe("easyims_chfgw_unreachable_total", "Credit-Control-Requests answered 3002/3004 because no CHF answered in time.")
	m.describe("easyims_chfgw_nchf_requests_total", "Nchf_ConvergedCharging requests, by operation, CHF and outcome (HTTP status, timeout, transport_error, token_error).")
	m.describe("easyims_chfgw_nchf_request_duration_seconds_sum", "Total time spent in Nchf requests, by operation and CHF.")
	m.describe("easyims_chfgw_nchf_request_duration_seconds_count", "Number of timed Nchf requests, by operation and CHF.")
	m.describe("easyims_chfgw_failovers_total", "Requests sent to the backup CHF after the first gave no usable answer.")
	m.describe("easyims_chfgw_sessions_expired_total", "Charging sessions dropped (and released on their CHF) after going idle without a CCR-Termination.")
	m.describe("easyims_chfgw_sessions_restored_total", "Charging sessions read back from the state directory at start and carried on.")
	m.describe("easyims_chfgw_sessions_orphans_released_total", "Saved charging sessions found idle beyond their limit at start and released on their CHF.")
	m.describe("easyims_chfgw_state_errors_total", "Failures to write, remove or read a saved charging session.")
	m.describe("easyims_chfgw_records_total", "Charging records written to the spool, by result.")
	m.describe("easyims_chfgw_record_errors_total", "Charging records that could not be written to the spool.")
	m.describe("easyims_chfgw_oauth_token_fetches_total", "OAuth 2.0 access token requests, by result.")
	m.describe("easyims_chfgw_nrf_discoveries_total", "NRF CHF discoveries, by result.")
	m.describe("easyims_chfgw_notifications_total", "CHF notifications received, by type and result.")
	return m
}

func (m *metrics) describe(name, help string) {
	m.mu.Lock()
	m.help[name] = help
	if m.counters[name] == nil {
		m.counters[name] = map[string]float64{}
	}
	if strings.HasSuffix(name, "_sum") || strings.HasSuffix(name, "_count") {
		m.types[name] = "untyped"
	}
	m.mu.Unlock()
}

// inc adds 1 to a counter; labels are name/value pairs.
func (m *metrics) inc(name string, labels ...string) { m.add(name, 1, labels...) }

func (m *metrics) add(name string, v float64, labels ...string) {
	l := labelSet(labels...)
	m.mu.Lock()
	if m.counters[name] == nil {
		m.counters[name] = map[string]float64{}
	}
	m.counters[name][l] += v
	m.mu.Unlock()
}

// labelSet renders name/value pairs as `a="x",b="y"`.
func labelSet(labels ...string) string {
	var b strings.Builder
	for i := 0; i+1 < len(labels); i += 2 {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, "%s=%q", labels[i], sanitizeLabel(labels[i+1]))
	}
	return b.String()
}

func sanitizeLabel(s string) string {
	if len(s) > 128 {
		s = s[:128]
	}
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == '"' || r == '\\' {
			return '_'
		}
		return r
	}, s)
}

// value is one counter's value for an exact label set.
func (m *metrics) value(name string, labels ...string) float64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.counters[name][labelSet(labels...)]
}

// byLabel sums a counter per value of one label.
func (m *metrics) byLabel(name, label string) map[string]float64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]float64{}
	prefix := label + `="`
	for set, v := range m.counters[name] {
		for _, part := range strings.Split(set, ",") {
			if strings.HasPrefix(part, prefix) {
				out[strings.TrimSuffix(strings.TrimPrefix(part, prefix), `"`)] += v
			}
		}
	}
	return out
}

func (m *metrics) gauge(name, help string, fn func() []sample) {
	m.mu.Lock()
	m.gauges = append(m.gauges, gauge{name, help, fn})
	m.mu.Unlock()
}

func (m *metrics) write(w io.Writer) {
	m.mu.Lock()
	names := make([]string, 0, len(m.counters))
	for n := range m.counters {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		typ := m.types[n]
		if typ == "" {
			typ = "counter"
		}
		fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s %s\n", n, m.help[n], n, typ)
		sets := make([]string, 0, len(m.counters[n]))
		for l := range m.counters[n] {
			sets = append(sets, l)
		}
		sort.Strings(sets)
		for _, l := range sets {
			writeSample(w, n, l, m.counters[n][l])
		}
	}
	gs := append([]gauge(nil), m.gauges...)
	m.mu.Unlock()
	for _, g := range gs {
		fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s gauge\n", g.name, g.help, g.name)
		for _, s := range g.fn() {
			writeSample(w, g.name, s.labels, s.value)
		}
	}
}

func writeSample(w io.Writer, name, labels string, v float64) {
	if labels == "" {
		fmt.Fprintf(w, "%s %g\n", name, v)
		return
	}
	fmt.Fprintf(w, "%s{%s} %g\n", name, labels, v)
}
