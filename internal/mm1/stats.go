package mm1

import (
	"fmt"
	"io"
	"sort"
	"sync"
	"time"
)

// FrontEvent is one request in the status page's recent list.
type FrontEvent struct {
	Time       time.Time `json:"time"`
	Remote     string    `json:"remote"`
	Method     string    `json:"method"`
	Type       string    `json:"type"`
	Sender     string    `json:"sender,omitempty" required:"false"`
	Via        string    `json:"identified_by,omitempty" required:"false" enum:"token,address,header,"`
	Recipients int       `json:"recipients"`
	Bytes      int       `json:"bytes"`
	Status     int       `json:"status"`
	Result     string    `json:"result" enum:"accepted,refused,failed,forwarded"`
	Reason     string    `json:"reason,omitempty" required:"false"`
}

// FrontStatus is the front's state for EasyIMS (GET /status on the control
// listener).
type FrontStatus struct {
	Version  string    `json:"version"`
	Started  time.Time `json:"started"`
	Mode     string    `json:"identity_mode"`
	Listen   []string  `json:"listen"`
	Accepted uint64    `json:"accepted" doc:"Messages the MMSC accepted"`
	Refused  uint64    `json:"refused" doc:"Messages the front refused (sender unknown, recipient not local, limits)"`
	Failed   uint64    `json:"failed" doc:"Messages the MMSC refused or could not take"`
	// Retrievals counts phones fetching messages.
	Retrievals uint64 `json:"retrievals"`
	// Other counts notification responses, acknowledgements and reports.
	Other         uint64       `json:"other"`
	UpstreamError string       `json:"upstream_error,omitempty" required:"false"`
	UpstreamAt    *time.Time   `json:"upstream_error_at,omitempty" required:"false"`
	Recent        []FrontEvent `json:"recent"`
}

// Stats counts requests.
type Stats struct {
	mu       sync.Mutex
	started  time.Time
	counts   map[[2]string]uint64
	bytes    uint64
	recent   []FrontEvent
	upErr    string
	upErrAt  time.Time
	accepted uint64
	refused  uint64
	failed   uint64
	retr     uint64
	other    uint64
}

const recentMax = 100

func newStats() *Stats {
	return &Stats{started: time.Now().UTC(), counts: map[[2]string]uint64{}}
}

func (s *Stats) add(rq *request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	typ := rq.msgType
	if typ == "" {
		typ = "unknown"
	}
	s.counts[[2]string{typ, rq.result}]++
	s.bytes += uint64(rq.bytes)
	switch {
	case rq.result == "accepted":
		s.accepted++
	case rq.result == "refused":
		s.refused++
	case rq.result == "failed":
		s.failed++
	case typ == "retrieve":
		s.retr++
	default:
		s.other++
	}
	ev := FrontEvent{Time: time.Now().UTC(), Remote: rq.remote, Method: rq.method, Type: typ, Via: rq.via, Recipients: rq.recipients,
		Bytes: rq.bytes, Status: rq.status, Result: rq.result, Reason: rq.reason}
	if rq.sender != "" {
		ev.Sender = "+" + rq.sender
	}
	s.recent = append(s.recent, ev)
	if len(s.recent) > recentMax {
		s.recent = s.recent[len(s.recent)-recentMax:]
	}
}

func (s *Stats) upstreamError(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.upErr, s.upErrAt = err.Error(), time.Now().UTC()
}

// Snapshot is the current status.
func (s *Stats) Snapshot(cfg *Config, version string) FrontStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := FrontStatus{Version: version, Started: s.started, Mode: cfg.Identity.Mode, Listen: append([]string{}, cfg.Listen...),
		Accepted: s.accepted, Refused: s.refused, Failed: s.failed, Retrievals: s.retr, Other: s.other, UpstreamError: s.upErr}
	if !s.upErrAt.IsZero() {
		t := s.upErrAt
		st.UpstreamAt = &t
	}
	st.Recent = make([]FrontEvent, 0, len(s.recent))
	for i := len(s.recent) - 1; i >= 0; i-- {
		st.Recent = append(st.Recent, s.recent[i])
	}
	return st
}

// WriteMetrics writes the Prometheus text exposition.
func (s *Stats) WriteMetrics(w io.Writer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Fprintln(w, "# HELP easyims_mm1_requests_total MM1 requests by MMS message type and result.")
	fmt.Fprintln(w, "# TYPE easyims_mm1_requests_total counter")
	keys := make([][2]string, 0, len(s.counts))
	for k := range s.counts {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i][0] != keys[j][0] {
			return keys[i][0] < keys[j][0]
		}
		return keys[i][1] < keys[j][1]
	})
	for _, k := range keys {
		fmt.Fprintf(w, "easyims_mm1_requests_total{type=%q,result=%q} %d\n", k[0], k[1], s.counts[k])
	}
	fmt.Fprintln(w, "# HELP easyims_mm1_request_bytes_total Bytes of MMS PDUs phones sent.")
	fmt.Fprintln(w, "# TYPE easyims_mm1_request_bytes_total counter")
	fmt.Fprintf(w, "easyims_mm1_request_bytes_total %d\n", s.bytes)
	fmt.Fprintln(w, "# HELP easyims_mm1_start_time_seconds When easyims-mm1 started.")
	fmt.Fprintln(w, "# TYPE easyims_mm1_start_time_seconds gauge")
	fmt.Fprintf(w, "easyims_mm1_start_time_seconds %d\n", s.started.Unix())
}
