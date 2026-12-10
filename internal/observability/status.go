package observability

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"sync"
	"time"
)

// Status is the state of the monitoring stack, read from Prometheus's and
// Grafana's own APIs.
type Status struct {
	Prometheus PrometheusStatus `json:"prometheus"`
	Grafana    GrafanaStatus    `json:"grafana"`
}

// PrometheusStatus is Prometheus and its scrape targets.
type PrometheusStatus struct {
	Up      bool           `json:"up"`
	Version string         `json:"version,omitempty" required:"false"`
	Error   string         `json:"error,omitempty" required:"false"`
	Targets []ScrapeTarget `json:"targets"`
}

// ScrapeTarget is one endpoint Prometheus scrapes.
type ScrapeTarget struct {
	Job        string    `json:"job"`
	Instance   string    `json:"instance"`
	Role       string    `json:"role,omitempty" required:"false"`
	Health     string    `json:"health" enum:"up,down,unknown"`
	LastError  string    `json:"last_error,omitempty" required:"false"`
	LastScrape time.Time `json:"last_scrape,omitzero" required:"false"`
	// DurationMS is how long the last scrape took.
	DurationMS float64 `json:"duration_ms"`
}

// GrafanaStatus is Grafana's health endpoint.
type GrafanaStatus struct {
	Up       bool   `json:"up"`
	Version  string `json:"version,omitempty" required:"false"`
	Database string `json:"database,omitempty" required:"false"`
	Error    string `json:"error,omitempty" required:"false"`
}

// Checker reads the stack's state.
type Checker struct {
	// PrometheusURL is Prometheus's base URL, e.g. http://127.0.0.1:9090.
	PrometheusURL string
	Upstream      Upstream
}

// Check asks Prometheus and Grafana concurrently. Errors are reported in
// the result, never as a failure of the check itself.
func (c Checker) Check(ctx context.Context) Status {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	st := Status{Prometheus: PrometheusStatus{Targets: []ScrapeTarget{}}}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); st.Prometheus = c.prometheus(ctx) }()
	go func() { defer wg.Done(); st.Grafana = c.grafana(ctx) }()
	wg.Wait()
	return st
}

func getJSON(ctx context.Context, client *http.Client, u string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return json.Unmarshal(b, out)
}

func (c Checker) prometheus(ctx context.Context) PrometheusStatus {
	out := PrometheusStatus{Targets: []ScrapeTarget{}}
	client := &http.Client{}
	var build struct {
		Data struct {
			Version string `json:"version"`
		} `json:"data"`
	}
	if err := getJSON(ctx, client, c.PrometheusURL+"/api/v1/status/buildinfo", &build); err != nil {
		out.Error = "Prometheus is not answering: " + err.Error()
		return out
	}
	out.Up, out.Version = true, build.Data.Version
	var targets struct {
		Data struct {
			Active []struct {
				Labels             map[string]string `json:"labels"`
				Health             string            `json:"health"`
				LastError          string            `json:"lastError"`
				LastScrape         time.Time         `json:"lastScrape"`
				LastScrapeDuration float64           `json:"lastScrapeDuration"`
			} `json:"activeTargets"`
		} `json:"data"`
	}
	if err := getJSON(ctx, client, c.PrometheusURL+"/api/v1/targets?state=active", &targets); err != nil {
		out.Error = "scrape targets: " + err.Error()
		return out
	}
	for _, t := range targets.Data.Active {
		h := t.Health
		if h != "up" && h != "down" {
			h = "unknown"
		}
		st := ScrapeTarget{Job: t.Labels["job"], Instance: t.Labels["instance"], Role: t.Labels["role"], Health: h,
			LastError: t.LastError, DurationMS: t.LastScrapeDuration * 1000}
		if !t.LastScrape.IsZero() && t.LastScrape.Year() > 1 {
			st.LastScrape = t.LastScrape
		}
		out.Targets = append(out.Targets, st)
	}
	sort.SliceStable(out.Targets, func(i, j int) bool {
		if out.Targets[i].Job != out.Targets[j].Job {
			return out.Targets[i].Job < out.Targets[j].Job
		}
		return out.Targets[i].Role < out.Targets[j].Role
	})
	return out
}

func (c Checker) grafana(ctx context.Context) GrafanaStatus {
	out := GrafanaStatus{}
	base := "http://" + GrafanaHost
	client := &http.Client{}
	if c.Upstream.Socket != "" {
		sock := c.Upstream.Socket
		client.Transport = &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", sock)
		}}
	} else {
		base = c.Upstream.URL
	}
	var h struct {
		Database string `json:"database"`
		Version  string `json:"version"`
	}
	if err := getJSON(ctx, client, base+SubPath+"api/health", &h); err != nil {
		out.Error = "Grafana is not answering: " + err.Error()
		return out
	}
	out.Up, out.Version, out.Database = h.Database == "ok", h.Version, h.Database
	if !out.Up {
		out.Error = "Grafana's database is " + h.Database
	}
	return out
}
