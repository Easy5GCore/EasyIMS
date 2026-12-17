package packetcore

// Read-only status of the packet core from its own Prometheus metrics.
//
// Open5GS functions expose metrics on a configurable server (the
// `metrics:` block of each function's yaml, port 9090 by default) in the
// Prometheus text format. The names read here are those of Open5GS's
// src/<nf>/metrics.c:
//
//	MME   enb (eNBs connected over S1), enb_ue (UEs with an S1 context),
//	      mme_session (PDN sessions)
//	AMF   gnb (gNBs connected over NG), ran_ue (UEs with an NG context),
//	      amf_session, fivegs_amffunction_rm_registeredsubnbr{plmnid,snssai}
//	      (registered UEs), and the registration, paging and
//	      authentication counters
//	SMF   gtp2_sessions_active (4G PDN sessions), bearers_active,
//	      fivegs_smffunction_sm_sessionnbr{plmnid,snssai} (5G PDU sessions)
//	UPF   fivegs_upffunction_upf_sessionnbr
//	PCF   fivegs_pcffunction_pa_sessionnbr{plmnid,snssai}
//
// None of them carries a per-radio label, so a count per eNB/gNB is not
// available from metrics: the figures are totals. Nothing is ever written
// to the core: each target gets one HTTP GET of /metrics.

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// MetricsNFs are the network functions whose metrics are read, in the
// order the page lists them.
var MetricsNFs = []string{"mme", "amf", "smf", "upf", "pcf"}

// QuietAfter is how long radios may be connected with no phone seen
// before the status says so.
const QuietAfter = 15 * time.Minute

const (
	scrapeTimeout   = 3 * time.Second
	scrapeMaxBody   = 4 << 20
	statusMaxAge    = 10 * time.Second
	pollEvery       = 30 * time.Second
	maxMetricsHosts = 5
)

// MetricsTarget is where one function's metrics are read.
type MetricsTarget struct {
	NF      string `json:"nf" enum:"mme,amf,smf,upf,pcf" doc:"The packet core function"`
	Address string `json:"address" doc:"host:port of the function's metrics server (the metrics: block of its yaml, default port 9090); /metrics is read over plain HTTP. It must be an address EasyIMS can reach: the packaged default of 127.0.0.x only listens on the core host itself"`
}

var hostRe = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?)*$`)

// validateMetrics checks the targets: known functions, one each, a
// host:port that is a usable unicast address or a host name.
func validateMetrics(ts []MetricsTarget) error {
	if len(ts) > maxMetricsHosts {
		return fmt.Errorf("at most %d metrics endpoints", maxMetricsHosts)
	}
	seen := map[string]bool{}
	for _, t := range ts {
		if !containsStr(MetricsNFs, t.NF) {
			return fmt.Errorf("unknown function %q for a metrics endpoint (use %s)", t.NF, strings.Join(MetricsNFs, ", "))
		}
		if seen[t.NF] {
			return fmt.Errorf("the %s has more than one metrics endpoint", strings.ToUpper(t.NF))
		}
		seen[t.NF] = true
		if err := validateMetricsAddr(t.Address); err != nil {
			return fmt.Errorf("%s metrics endpoint: %w", strings.ToUpper(t.NF), err)
		}
	}
	return nil
}

func validateMetricsAddr(a string) error {
	if a != strings.TrimSpace(a) || a == "" {
		return errors.New("enter host:port")
	}
	host, port, err := net.SplitHostPort(a)
	if err != nil {
		return errors.New("enter host:port, for example 10.100.0.30:9090 or [2001:db8::30]:9090")
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return fmt.Errorf("port %q is not 1-65535", port)
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		switch {
		case ip.IsUnspecified():
			return errors.New("0.0.0.0 is where a server listens, not an address to read from")
		case ip.IsMulticast():
			return errors.New("a multicast address can't be read from")
		case ip.IsLinkLocalUnicast():
			return errors.New("a link-local address isn't allowed")
		}
		return nil
	}
	if !hostRe.MatchString(host) || len(host) > 253 {
		return fmt.Errorf("%q is neither an IP address nor a host name", host)
	}
	return nil
}

// metricSet holds one scrape: per metric name, the sum of its series.
type metricSet struct {
	sum   map[string]float64
	count map[string]int
}

func (m metricSet) get(name string) *int {
	if m.count[name] == 0 {
		return nil
	}
	v := int(m.sum[name])
	return &v
}

// parseMetrics reads Prometheus text. Series of one name are added up;
// negative series are counted as zero (a gauge that was decremented too
// often must not hide the others).
func parseMetrics(r io.Reader) metricSet {
	m := metricSet{sum: map[string]float64{}, count: map[string]int{}}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || line[0] == '#' {
			continue
		}
		end := strings.IndexAny(line, "{ \t")
		if end <= 0 {
			continue
		}
		name := line[:end]
		rest := line[end:]
		if rest[0] == '{' {
			j := strings.LastIndexByte(rest, '}')
			if j < 0 {
				continue
			}
			rest = rest[j+1:]
		}
		f := strings.Fields(rest)
		if len(f) == 0 {
			continue
		}
		v, err := strconv.ParseFloat(f[0], 64)
		if err != nil || v != v {
			continue
		}
		if v < 0 {
			v = 0
		}
		m.sum[name] += v
		m.count[name]++
	}
	return m
}

func scrape(ctx context.Context, addr string) (metricSet, time.Duration, error) {
	tr := &http.Transport{Proxy: nil, DisableKeepAlives: true}
	cl := &http.Client{Transport: tr, Timeout: scrapeTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer tr.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/metrics", nil)
	if err != nil {
		return metricSet{}, 0, err
	}
	t0 := time.Now()
	resp, err := cl.Do(req)
	if err != nil {
		return metricSet{}, 0, errors.New(shortNetErr(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return metricSet{}, 0, fmt.Errorf("HTTP %d from /metrics", resp.StatusCode)
	}
	m := parseMetrics(io.LimitReader(resp.Body, scrapeMaxBody))
	if len(m.count) == 0 {
		return metricSet{}, 0, errors.New("the answer holds no Prometheus metrics")
	}
	return m, time.Since(t0), nil
}

func shortNetErr(err error) string {
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return "no answer within " + scrapeTimeout.String()
	}
	var oe *net.OpError
	if errors.As(err, &oe) && oe.Err != nil {
		return oe.Op + ": " + oe.Err.Error()
	}
	return err.Error()
}

// TargetStatus is one metrics endpoint's last read.
type TargetStatus struct {
	NF        string `json:"nf"`
	Address   string `json:"address"`
	Reachable bool   `json:"reachable"`
	Error     string `json:"error,omitempty" required:"false"`
	LatencyMs int    `json:"latency_ms"`
}

// Signal is a plain-language observation about the core.
type Signal struct {
	Level string `json:"level" enum:"ok,info,warn,err"`
	Text  string `json:"text"`
}

// CoreStatus is the packet core's live state from its metrics. A figure
// is absent when no endpoint for the function that reports it was read.
type CoreStatus struct {
	At         time.Time      `json:"at"`
	Configured bool           `json:"configured" doc:"At least one metrics endpoint is set"`
	Targets    []TargetStatus `json:"targets"`

	Radios4G    *int `json:"radios_4g,omitempty" required:"false" doc:"eNBs connected to the MME (S1)"`
	UEs4G       *int `json:"ues_4g,omitempty" required:"false" doc:"UEs with a signalling connection through an eNB right now (idle phones aren't counted)"`
	Sessions4G  *int `json:"sessions_4g,omitempty" required:"false" doc:"PDN sessions the MME holds"`
	Radios5G    *int `json:"radios_5g,omitempty" required:"false" doc:"gNBs connected to the AMF (NG)"`
	UEs5G       *int `json:"ues_5g,omitempty" required:"false" doc:"UEs with a signalling connection through a gNB right now"`
	Registered5 *int `json:"registered_5g,omitempty" required:"false" doc:"UEs registered at the AMF"`
	Sessions5G  *int `json:"sessions_5g,omitempty" required:"false" doc:"PDU sessions the AMF holds"`
	PDN         *int `json:"pdn_sessions,omitempty" required:"false" doc:"4G PDN sessions at the SMF/PGW-C"`
	PDU         *int `json:"pdu_sessions,omitempty" required:"false" doc:"5G PDU sessions at the SMF"`
	Bearers     *int `json:"bearers,omitempty" required:"false" doc:"Bearers at the SMF"`
	UPFSessions *int `json:"upf_sessions,omitempty" required:"false" doc:"PFCP sessions at the UPF"`
	PCFSessions *int `json:"pcf_sessions,omitempty" required:"false" doc:"Policy associations at the PCF"`

	Quiet4GMin *int     `json:"quiet_4g_minutes,omitempty" required:"false" doc:"Minutes since EasyIMS last saw a phone connected through an eNB, while an eNB is connected"`
	Quiet5GMin *int     `json:"quiet_5g_minutes,omitempty" required:"false" doc:"Minutes since EasyIMS last saw phone activity through a gNB, while a gNB is connected"`
	Watching   string   `json:"watching" doc:"What the quiet figures are based on"`
	Signals    []Signal `json:"signals"`
}

// tracker remembers when phones were last seen: the core's metrics are
// instantaneous, so "no phone for 15 minutes" needs EasyIMS's own memory,
// which a restart empties.
type tracker struct {
	radio4, radio5 time.Time // radios first seen in this stretch
	act4, act5     time.Time // last phone activity
	sess4          int
	ctr5           float64
	have4, have5   bool
}

type statusCache struct {
	mu   sync.Mutex
	at   time.Time
	key  string
	last *CoreStatus
	tr   tracker
}

// Status reads the configured metrics endpoints (at most every 10 s) and
// derives the signals. It never changes anything on the core.
func (s *Service) Status(ctx context.Context) (*CoreStatus, error) {
	p, err := s.Profile(ctx)
	if err != nil {
		return nil, err
	}
	return s.status(ctx, p.Metrics, statusMaxAge), nil
}

func targetsKey(ts []MetricsTarget) string {
	var b strings.Builder
	for _, t := range ts {
		b.WriteString(t.NF + "=" + t.Address + ";")
	}
	return b.String()
}

func (s *Service) status(ctx context.Context, ts []MetricsTarget, maxAge time.Duration) *CoreStatus {
	c := &s.sc
	c.mu.Lock()
	defer c.mu.Unlock()
	key := targetsKey(ts)
	if c.last != nil && c.key == key && time.Since(c.at) < maxAge {
		return c.last
	}
	if c.key != key {
		c.tr = tracker{}
	}
	now := time.Now().UTC()
	out := &CoreStatus{At: now, Configured: len(ts) > 0, Targets: []TargetStatus{}, Signals: []Signal{},
		Watching: "EasyIMS's own observations since it started or the endpoints last changed"}
	sets := map[string]metricSet{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	res := make([]TargetStatus, len(ts))
	for i, t := range ts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			m, d, err := scrape(ctx, t.Address)
			r := TargetStatus{NF: t.NF, Address: t.Address, Reachable: err == nil, LatencyMs: int(d.Milliseconds())}
			if err != nil {
				r.Error = err.Error()
			} else {
				mu.Lock()
				sets[t.NF] = m
				mu.Unlock()
			}
			res[i] = r
		}()
	}
	wg.Wait()
	out.Targets = append(out.Targets, res...)
	fill(out, sets)
	c.tr.observe(out, sets, now)
	out.Signals = signals(out, ts)
	c.at, c.key, c.last = now, key, out
	return out
}

func fill(o *CoreStatus, sets map[string]metricSet) {
	if m, ok := sets["mme"]; ok {
		o.Radios4G, o.UEs4G, o.Sessions4G = m.get("enb"), m.get("enb_ue"), m.get("mme_session")
	}
	if m, ok := sets["amf"]; ok {
		o.Radios5G, o.UEs5G, o.Sessions5G = m.get("gnb"), m.get("ran_ue"), m.get("amf_session")
		o.Registered5 = m.get("fivegs_amffunction_rm_registeredsubnbr")
	}
	if m, ok := sets["smf"]; ok {
		o.PDN, o.PDU, o.Bearers = m.get("gtp2_sessions_active"), m.get("fivegs_smffunction_sm_sessionnbr"), m.get("bearers_active")
	}
	if m, ok := sets["upf"]; ok {
		o.UPFSessions = m.get("fivegs_upffunction_upf_sessionnbr")
	}
	if m, ok := sets["pcf"]; ok {
		o.PCFSessions = m.get("fivegs_pcffunction_pa_sessionnbr")
	}
}

// amfActivity names the AMF counters that move when phones are active.
var amfActivity = []string{
	"fivegs_amffunction_rm_reginitreq", "fivegs_amffunction_rm_regmobreq", "fivegs_amffunction_rm_regperiodreq",
	"fivegs_amffunction_mm_paging5greq", "fivegs_amffunction_amf_authreq", "fivegs_amffunction_mm_confupdate",
}

func (t *tracker) observe(o *CoreStatus, sets map[string]metricSet, now time.Time) {
	if o.Radios4G != nil {
		if *o.Radios4G == 0 {
			t.radio4, t.have4 = time.Time{}, false
		} else {
			if t.radio4.IsZero() {
				t.radio4, t.act4 = now, now
			}
			sess := 0
			if o.Sessions4G != nil {
				sess = *o.Sessions4G
			}
			if (o.UEs4G != nil && *o.UEs4G > 0) || (t.have4 && sess != t.sess4) {
				t.act4 = now
			}
			t.sess4, t.have4 = sess, true
			q := int(now.Sub(t.act4) / time.Minute)
			o.Quiet4GMin = &q
		}
	}
	if o.Radios5G != nil {
		if *o.Radios5G == 0 {
			t.radio5, t.have5 = time.Time{}, false
		} else {
			if t.radio5.IsZero() {
				t.radio5, t.act5 = now, now
			}
			var ctr float64
			for _, n := range amfActivity {
				ctr += sets["amf"].sum[n]
			}
			if (o.UEs5G != nil && *o.UEs5G > 0) || (t.have5 && ctr != t.ctr5) {
				t.act5 = now
			}
			t.ctr5, t.have5 = ctr, true
			q := int(now.Sub(t.act5) / time.Minute)
			o.Quiet5GMin = &q
		}
	}
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

func signals(o *CoreStatus, ts []MetricsTarget) []Signal {
	out := []Signal{}
	add := func(l, t string) { out = append(out, Signal{Level: l, Text: t}) }
	if len(ts) == 0 {
		return out
	}
	for _, t := range o.Targets {
		if !t.Reachable {
			add("warn", fmt.Sprintf("The %s's metrics at %s can't be read: %s.", strings.ToUpper(t.NF), t.Address, t.Error))
		}
	}
	quietMin := int(QuietAfter / time.Minute)
	if o.Radios4G != nil {
		switch {
		case *o.Radios4G == 0:
			add("warn", "No eNB is connected to the MME: 4G phones can't attach. Check the radio's S1 link.")
		case o.Quiet4GMin != nil && *o.Quiet4GMin >= quietMin && o.UEs4G != nil && *o.UEs4G == 0:
			add("warn", fmt.Sprintf("%s connected to the MME, but no phone has been seen through it for %d min. If phones should be on it, check that its cell is on air: a connected S1 link doesn't mean the radio transmits.",
				plural(*o.Radios4G, "4G radio is", "4G radios are"), *o.Quiet4GMin))
		default:
			add("ok", fmt.Sprintf("%s connected to the MME.", plural(*o.Radios4G, "4G radio", "4G radios")))
		}
	}
	if o.Radios5G != nil {
		switch {
		case *o.Radios5G == 0:
			add("warn", "No gNB is connected to the AMF: 5G phones can't register. Check the radio's NG link.")
		case o.Quiet5GMin != nil && *o.Quiet5GMin >= quietMin && o.UEs5G != nil && *o.UEs5G == 0:
			add("warn", fmt.Sprintf("%s connected to the AMF, but no phone activity for %d min. If phones should be on it, check that its cell is on air.",
				plural(*o.Radios5G, "5G radio is", "5G radios are"), *o.Quiet5GMin))
		default:
			add("ok", fmt.Sprintf("%s connected to the AMF.", plural(*o.Radios5G, "5G radio", "5G radios")))
		}
	}
	if o.Sessions4G != nil && o.PDN != nil && *o.Sessions4G > 0 && *o.PDN == 0 {
		add("warn", "The MME holds PDN sessions but the SMF has none: the S11/S5 path between them isn't working.")
	}
	if o.Registered5 != nil && o.PDU != nil && *o.Registered5 > 0 && *o.PDU == 0 {
		add("warn", "UEs are registered at the AMF but the SMF has no PDU sessions.")
	}
	return out
}

// RunMetricsWatcher polls the endpoints every 30 s while any is set, so
// "no phone for 15 minutes" is known even when nobody has the page open.
func (s *Service) RunMetricsWatcher(ctx context.Context) {
	t := time.NewTicker(pollEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			p, err := s.Profile(ctx)
			if err != nil || len(p.Metrics) == 0 {
				continue
			}
			s.status(ctx, p.Metrics, pollEvery/2)
		}
	}
}
