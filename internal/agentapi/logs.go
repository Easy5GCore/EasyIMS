package agentapi

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// FirewallLogPrefix starts every kernel log line written by EasyIMS's
// nftables rules (internal/network renders "easyims-drop: " and friends).
// The agent only returns kernel messages that start with it.
const FirewallLogPrefix = "easyims-"

// LogQuery selects journal entries from allow-listed units and, optionally,
// EasyIMS firewall messages. Exactly one reading mode applies:
//   - Follow: the last Tail entries, then new ones until the request ends
//     (or entries after After, when it is set);
//   - Before: entries strictly older than the cursor, newest first;
//   - After: entries strictly newer than the cursor, oldest first;
//   - From: entries from the cursor (inclusive), oldest first;
//   - Reverse: the newest entries, newest first (bounded by Since/Until);
//   - otherwise: oldest first from Since.
type LogQuery struct {
	Units    []string
	Firewall bool
	// All reads the whole journal: no unit filter and every kernel message
	// (units and Firewall are then ignored).
	All bool
	// MaxPriority keeps entries with priority <= MaxPriority (0 emerg … 7 debug).
	MaxPriority int
	Since       time.Time
	Until       time.Time
	After       string
	Before      string
	From        string
	Reverse     bool
	Follow      bool
	Tail        int
	// Limit is the most entries returned (not counting filtered ones).
	Limit int
	// Match holds RE2 patterns; an entry is returned only if its redacted
	// message matches all of them.
	Match []string
	// ScanLimit bounds the entries examined; TimeLimit the time spent.
	ScanLimit int
	TimeLimit time.Duration
	// CountOnly returns only the trailer (with Matched), no entries.
	CountOnly bool
}

// Values encodes the query for the agent.
func (q LogQuery) Values() url.Values {
	v := url.Values{}
	for _, u := range q.Units {
		v.Add("unit", u)
	}
	if q.Firewall {
		v.Set("firewall", "1")
	}
	if q.All {
		v.Set("all", "1")
	}
	v.Set("prio", strconv.Itoa(q.MaxPriority))
	if !q.Since.IsZero() {
		v.Set("since", strconv.FormatInt(q.Since.UnixMicro(), 10))
	}
	if !q.Until.IsZero() {
		v.Set("until", strconv.FormatInt(q.Until.UnixMicro(), 10))
	}
	for k, s := range map[string]string{"after": q.After, "before": q.Before, "from": q.From} {
		if s != "" {
			v.Set(k, s)
		}
	}
	if q.Reverse {
		v.Set("reverse", "1")
	}
	if q.Follow {
		v.Set("follow", "1")
		v.Set("tail", strconv.Itoa(q.Tail))
	}
	if q.Limit > 0 {
		v.Set("limit", strconv.Itoa(q.Limit))
	}
	for _, m := range q.Match {
		v.Add("match", m)
	}
	if q.ScanLimit > 0 {
		v.Set("scan", strconv.Itoa(q.ScanLimit))
	}
	if q.TimeLimit > 0 {
		v.Set("timeout_ms", strconv.FormatInt(q.TimeLimit.Milliseconds(), 10))
	}
	if q.CountOnly {
		v.Set("count", "1")
	}
	return v
}

// ParseLogQuery decodes Values. It checks syntax only; the agent applies
// its allow-lists and limits.
func ParseLogQuery(v url.Values) (LogQuery, error) {
	q := LogQuery{
		Units:     v["unit"],
		Firewall:  v.Get("firewall") == "1",
		All:       v.Get("all") == "1",
		After:     v.Get("after"),
		Before:    v.Get("before"),
		From:      v.Get("from"),
		Reverse:   v.Get("reverse") == "1",
		Follow:    v.Get("follow") == "1",
		Match:     v["match"],
		CountOnly: v.Get("count") == "1",
	}
	num := func(key string, def int) (int, error) {
		s := v.Get(key)
		if s == "" {
			return def, nil
		}
		n, err := strconv.Atoi(s)
		if err != nil {
			return 0, fmt.Errorf("%s: not a number", key)
		}
		return n, nil
	}
	var err error
	if q.MaxPriority, err = num("prio", 7); err != nil {
		return q, err
	}
	if q.Tail, err = num("tail", 0); err != nil {
		return q, err
	}
	if q.Limit, err = num("limit", 0); err != nil {
		return q, err
	}
	if q.ScanLimit, err = num("scan", 0); err != nil {
		return q, err
	}
	ms, err := num("timeout_ms", 0)
	if err != nil {
		return q, err
	}
	q.TimeLimit = time.Duration(ms) * time.Millisecond
	for key, t := range map[string]*time.Time{"since": &q.Since, "until": &q.Until} {
		s := v.Get(key)
		if s == "" {
			continue
		}
		us, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return q, fmt.Errorf("%s: not a number", key)
		}
		*t = time.UnixMicro(us).UTC()
	}
	return q, nil
}

// LogEntry is one journal entry, already redacted by the agent.
type LogEntry struct {
	TS     time.Time `json:"ts"`
	Cursor string    `json:"cursor"`
	// Unit is the systemd unit; empty for kernel (firewall) messages.
	Unit   string `json:"unit,omitempty"`
	Kernel bool   `json:"kernel,omitempty"`
	// Priority is the syslog severity (0 emerg … 7 debug).
	Priority int `json:"priority"`
	// Facility is the syslog facility, -1 when the entry has none.
	Facility int    `json:"facility"`
	Ident    string `json:"ident,omitempty"`
	PID      string `json:"pid,omitempty"`
	Message  string `json:"message"`
}

// LogEnd is the trailer of a non-follow log read.
type LogEnd struct {
	// Cursor is the last entry examined (returned or filtered out): pass it
	// as After (forward reads) or Before (reverse reads) to continue.
	Cursor  string `json:"cursor,omitempty"`
	Scanned int    `json:"scanned"`
	Matched int    `json:"matched"`
	// Done is true when the journal had nothing more in this direction.
	Done bool `json:"done"`
	// Truncated is true when ScanLimit or TimeLimit stopped the read.
	Truncated bool `json:"truncated,omitempty"`
	// Error reports a journalctl failure (for example an unknown cursor).
	Error string `json:"error,omitempty"`
	// SkippedUnits were requested but are not on the agent's allow-list.
	SkippedUnits []string `json:"skipped_units,omitempty"`
}

// LogStreamItem is one line of the agent's NDJSON log stream.
type LogStreamItem struct {
	E   *LogEntry `json:"e,omitempty"`
	End *LogEnd   `json:"end,omitempty"`
}

// ErrLogStreamCut is returned when a non-follow read ends without a trailer.
var ErrLogStreamCut = errors.New("log stream ended early")

// Logs reads journal entries. fn is called for every entry in journal
// order; returning an error stops the read. For non-follow reads the
// trailer is returned; follow reads run until ctx ends and return nil.
func (c *Client) Logs(ctx context.Context, q LogQuery, fn func(LogEntry) error) (*LogEnd, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://agent/v1/logs?"+q.Values().Encode(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("agent unavailable: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		var e Error
		_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&e)
		if e.Error == "" {
			e.Error = resp.Status
		}
		return nil, &RemoteError{Status: resp.StatusCode, Code: e.Code, Msg: e.Error}
	}
	return ReadLogStream(ctx, resp.Body, fn)
}

// ReadLogStream decodes the agent's NDJSON log stream.
func ReadLogStream(ctx context.Context, r io.Reader, fn func(LogEntry) error) (*LogEnd, error) {
	br := bufio.NewReaderSize(r, 64*1024)
	for {
		line, err := br.ReadBytes('\n')
		if len(strings.TrimSpace(string(line))) > 0 {
			var it LogStreamItem
			if jerr := json.Unmarshal(line, &it); jerr != nil {
				return nil, fmt.Errorf("decode log stream: %w", jerr)
			}
			switch {
			case it.End != nil:
				return it.End, nil
			case it.E != nil:
				if ferr := fn(*it.E); ferr != nil {
					return nil, ferr
				}
			}
		}
		if err != nil {
			if ctx.Err() != nil {
				return nil, nil
			}
			if errors.Is(err, io.EOF) {
				return nil, ErrLogStreamCut
			}
			return nil, err
		}
	}
}
