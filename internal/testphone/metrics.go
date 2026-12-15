package testphone

import (
	"fmt"
	"net/http"
	"strings"
	"time"
)

// MetricsHandler serves the test phone's Prometheus metrics (easyims_testphone_*).
// It is served on loopback only, on the port the site gives it.
func (s *Service) MetricsHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		st, err := s.Status(ctx)
		if err != nil {
			http.Error(w, "test phone state unavailable", http.StatusServiceUnavailable)
			return
		}
		var b strings.Builder
		g := func(name, help string) {
			fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s gauge\n", name, help, name)
		}
		bool01 := func(v bool) int {
			if v {
				return 1
			}
			return 0
		}
		g("easyims_testphone_enabled", "1 when the built-in test phone runs on a schedule.")
		fmt.Fprintf(&b, "easyims_testphone_enabled %d\n", bool01(st.Settings.Enabled))
		g("easyims_testphone_interval_seconds", "Seconds between scheduled runs.")
		fmt.Fprintf(&b, "easyims_testphone_interval_seconds %d\n", st.Settings.IntervalMinutes*60)
		g("easyims_testphone_running", "1 while a run is in progress.")
		fmt.Fprintf(&b, "easyims_testphone_running %d\n", bool01(st.Running))
		if st.Last != nil {
			g("easyims_testphone_last_run_ok", "1 when the last run passed every step, 0 when a step failed.")
			fmt.Fprintf(&b, "easyims_testphone_last_run_ok %d\n", bool01(st.Last.OK))
			g("easyims_testphone_last_run_timestamp_seconds", "When the last run finished (Unix time).")
			fmt.Fprintf(&b, "easyims_testphone_last_run_timestamp_seconds %d\n", st.Last.FinishedAt.Unix())
			g("easyims_testphone_last_run_duration_seconds", "How long the last run took.")
			fmt.Fprintf(&b, "easyims_testphone_last_run_duration_seconds %.3f\n", float64(st.Last.DurationMS)/1000)
			g("easyims_testphone_step_ok", "1 when the step passed in the last run, 0 when it failed; steps that were skipped are left out.")
			for _, x := range st.Last.Steps {
				if x.Status != StatusSkipped {
					fmt.Fprintf(&b, "easyims_testphone_step_ok{step=%q} %d\n", x.Name, bool01(x.Status == StatusOK))
				}
			}
			g("easyims_testphone_step_duration_seconds", "How long each step took in the last run.")
			for _, x := range st.Last.Steps {
				if x.Status != StatusSkipped {
					fmt.Fprintf(&b, "easyims_testphone_step_duration_seconds{step=%q} %.3f\n", x.Name, float64(x.DurationMS)/1000)
				}
			}
		}
		if st.LastOKAt != nil {
			g("easyims_testphone_last_success_timestamp_seconds", "When the last passing run finished (Unix time).")
			fmt.Fprintf(&b, "easyims_testphone_last_success_timestamp_seconds %d\n", st.LastOKAt.Unix())
		}
		fmt.Fprintf(&b, "# HELP easyims_testphone_runs_total Runs since this service started, by result.\n# TYPE easyims_testphone_runs_total counter\n")
		fmt.Fprintf(&b, "easyims_testphone_runs_total{result=\"ok\"} %d\neasyims_testphone_runs_total{result=\"failed\"} %d\n", s.okRuns.Load(), s.failedRuns.Load())
		g("easyims_testphone_state", "1 for the current state: disabled, never_run, ok, failing or stale.")
		for _, name := range []string{StateDisabled, StateNever, StateOK, StateFailing, StateStale} {
			fmt.Fprintf(&b, "easyims_testphone_state{state=%q} %d\n", name, bool01(st.State == name))
		}
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(b.String()))
	})
}

// Serve serves the metrics on addr (127.0.0.1:port) until the server is
// closed, with extra handlers by pattern (other easyims-api metrics on the
// same loopback listener, each its own scrape job).
func (s *Service) Serve(addr string, extra map[string]http.Handler) *http.Server {
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", s.MetricsHandler())
	for pattern, h := range extra {
		mux.Handle(pattern, h)
	}
	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			s.log.Error("test phone metrics listener stopped", "addr", addr, "err", err)
		}
	}()
	return srv
}
