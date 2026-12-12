package daemon

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
)

// metrics is a minimal Prometheus registry (text exposition format 0.0.4):
// labelled counters plus gauges computed at scrape time.
type metrics struct {
	mu       sync.Mutex
	counters map[string]map[string]float64 // name -> label set -> value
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
	return &metrics{counters: map[string]map[string]float64{}, help: map[string]string{}}
}

func (m *metrics) describe(name, help string) {
	m.mu.Lock()
	m.help[name] = help
	if m.counters[name] == nil {
		m.counters[name] = map[string]float64{}
	}
	m.mu.Unlock()
}

// inc adds 1 to a counter; labels are name/value pairs.
func (m *metrics) inc(name string, labels ...string) { m.add(name, 1, labels...) }

func (m *metrics) add(name string, v float64, labels ...string) {
	var b strings.Builder
	for i := 0; i+1 < len(labels); i += 2 {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, "%s=%q", labels[i], sanitizeLabel(labels[i+1]))
	}
	m.mu.Lock()
	if m.counters[name] == nil {
		m.counters[name] = map[string]float64{}
	}
	m.counters[name][b.String()] += v
	m.mu.Unlock()
}

func sanitizeLabel(s string) string {
	if len(s) > 64 {
		s = s[:64]
	}
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == '"' || r == '\\' {
			return '_'
		}
		return r
	}, s)
}

// total sums a counter over the label sets containing match ("" for all).
func (m *metrics) total(name, match string) float64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	var t float64
	for l, v := range m.counters[name] {
		if match == "" || strings.Contains(l, match) {
			t += v
		}
	}
	return t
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
		fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s counter\n", n, m.help[n], n)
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
