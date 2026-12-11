package agentapi

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// SiptraceRequest switches Kamailio siptrace on a CSCF at runtime
// (siptrace.status on|off|check); no restart is involved.
type SiptraceRequest struct {
	Role  string `json:"role"`  // pcscf | icscf | scscf
	State string `json:"state"` // on | off | check
}

// SiptraceResponse is the module's state after the request.
type SiptraceResponse struct {
	Role    string `json:"role"`
	Enabled bool   `json:"enabled"`
}

// CapturePorts is a port range and the protocol carried on it.
type CapturePorts struct {
	From int    `json:"from"`
	To   int    `json:"to"`
	Kind string `json:"kind"` // sip | diameter
}

// CaptureStartRequest starts a bounded packet capture.
type CaptureStartRequest struct {
	Interfaces  []string       `json:"interfaces"`
	Ports       []CapturePorts `json:"ports"`
	Hosts       []string       `json:"hosts,omitempty"` // only packets to or from these addresses
	DurationSec int            `json:"duration_sec"`
	MaxBytes    int64          `json:"max_bytes"`
}

// CaptureInfo is a capture's state. Frames are masked (authentication keys
// and vectors removed) before they are written to disk.
type CaptureInfo struct {
	ID         string         `json:"id"`
	State      string         `json:"state"` // running | finished | failed
	Reason     string         `json:"reason,omitempty"`
	Interfaces []string       `json:"interfaces"`
	Ports      []CapturePorts `json:"ports"`
	Hosts      []string       `json:"hosts,omitempty"`
	Started    time.Time      `json:"started"`
	Ends       time.Time      `json:"ends"`
	Finished   *time.Time     `json:"finished,omitempty"`
	Frames     int            `json:"frames"`  // written to the pcap
	Bytes      int64          `json:"bytes"`   // pcap size
	Masked     int            `json:"masked"`  // frames that had secrets removed
	Dropped    int            `json:"dropped"` // dropped by the kernel
	MaxBytes   int64          `json:"max_bytes"`
}

// CaptureIDRequest names a capture.
type CaptureIDRequest struct {
	ID string `json:"id"`
}

// JournalRange returns up to max log lines of a unit between since and until.
func (c *Client) JournalRange(ctx context.Context, unit string, since, until time.Time, max int) ([]JournalEntry, error) {
	q := url.Values{}
	q.Set("unit", unit)
	q.Set("lines", strconv.Itoa(max))
	q.Set("since", strconv.FormatInt(since.Unix(), 10))
	q.Set("until", strconv.FormatInt(until.Unix()+1, 10))
	resp, err := c.get(ctx, "/v1/journal?"+q.Encode())
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	out := []JournalEntry{}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		var e JournalEntry
		if json.Unmarshal(sc.Bytes(), &e) == nil {
			out = append(out, e)
		}
	}
	return out, sc.Err()
}

// Siptrace switches (or checks) Kamailio siptrace on one CSCF.
func (c *Client) Siptrace(ctx context.Context, role, state string) (*SiptraceResponse, error) {
	var out SiptraceResponse
	return &out, c.do(ctx, http.MethodPost, "/v1/ims/siptrace", SiptraceRequest{Role: role, State: state}, &out)
}

// CaptureStart starts a packet capture.
func (c *Client) CaptureStart(ctx context.Context, req CaptureStartRequest) (*CaptureInfo, error) {
	var out CaptureInfo
	return &out, c.do(ctx, http.MethodPost, "/v1/capture/start", req, &out)
}

// CaptureStop stops a running capture.
func (c *Client) CaptureStop(ctx context.Context, id string) (*CaptureInfo, error) {
	var out CaptureInfo
	return &out, c.do(ctx, http.MethodPost, "/v1/capture/stop", CaptureIDRequest{ID: id}, &out)
}

// CaptureDelete removes a finished capture.
func (c *Client) CaptureDelete(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodPost, "/v1/capture/delete", CaptureIDRequest{ID: id}, nil)
}

// Captures lists the captures the agent holds, newest first.
func (c *Client) Captures(ctx context.Context) ([]CaptureInfo, error) {
	var out []CaptureInfo
	return out, c.do(ctx, http.MethodGet, "/v1/capture/list", nil, &out)
}

// CapturePcap streams a capture's masked frames, starting at frame index
// from, as a pcap file. next is the index after the last frame included.
func (c *Client) CapturePcap(ctx context.Context, id string, from int) (body io.ReadCloser, next int, err error) {
	q := url.Values{}
	q.Set("id", id)
	q.Set("from", strconv.Itoa(from))
	resp, err := c.get(ctx, "/v1/capture/pcap?"+q.Encode())
	if err != nil {
		return nil, 0, err
	}
	next, _ = strconv.Atoi(resp.Header.Get("X-Capture-Next"))
	return resp.Body, next, nil
}

// get performs a GET whose body the caller reads; agent errors are decoded.
func (c *Client) get(ctx context.Context, path string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://agent"+path, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("agent unavailable: %w", err)
	}
	if resp.StatusCode >= 300 {
		defer resp.Body.Close()
		var e Error
		_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&e)
		if e.Error == "" {
			e.Error = resp.Status
		}
		return nil, &RemoteError{Status: resp.StatusCode, Code: e.Code, Msg: e.Error}
	}
	return resp, nil
}
