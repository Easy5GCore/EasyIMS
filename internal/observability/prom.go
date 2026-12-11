package observability

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// Prom reads Prometheus's query API.
type Prom struct {
	// URL is Prometheus's base URL, e.g. http://127.0.0.1:9090.
	URL    string
	Client *http.Client
}

// Point is one sample of a range query.
type Point struct {
	T time.Time
	V float64
}

// ErrNoData is returned by Query when the expression yields no series.
var ErrNoData = errors.New("no data")

type promReply struct {
	Status    string `json:"status"`
	Error     string `json:"error"`
	ErrorType string `json:"errorType"`
	Data      struct {
		ResultType string          `json:"resultType"`
		Result     json.RawMessage `json:"result"`
	} `json:"data"`
}

type promSeries struct {
	Value  []any   `json:"value"`
	Values [][]any `json:"values"`
}

func (p Prom) get(ctx context.Context, path string, v url.Values) (*promReply, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.URL+path+"?"+v.Encode(), nil)
	if err != nil {
		return nil, err
	}
	c := p.Client
	if c == nil {
		c = http.DefaultClient
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	var r promReply
	// Prometheus answers a bad expression with HTTP 400 and a JSON error.
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, fmt.Errorf("prometheus: HTTP %d", resp.StatusCode)
	}
	if r.Status != "success" {
		return nil, fmt.Errorf("prometheus: %s: %s", r.ErrorType, r.Error)
	}
	return &r, nil
}

// Query evaluates an instant query and returns the value of its first
// series, e.g. of sum(...). ErrNoData means the expression matched nothing.
func (p Prom) Query(ctx context.Context, q string) (float64, error) {
	r, err := p.get(ctx, "/api/v1/query", url.Values{"query": {q}})
	if err != nil {
		return 0, err
	}
	switch r.Data.ResultType {
	case "scalar":
		var s []any
		if err := json.Unmarshal(r.Data.Result, &s); err != nil {
			return 0, err
		}
		return sampleValue(s)
	case "vector":
		var vs []promSeries
		if err := json.Unmarshal(r.Data.Result, &vs); err != nil {
			return 0, err
		}
		if len(vs) == 0 {
			return 0, ErrNoData
		}
		return sampleValue(vs[0].Value)
	}
	return 0, fmt.Errorf("prometheus: unexpected result type %q", r.Data.ResultType)
}

// QueryRange evaluates q every step from start to end and returns its
// first series. Steps where the expression has no value are left out.
func (p Prom) QueryRange(ctx context.Context, q string, start, end time.Time, step time.Duration) ([]Point, error) {
	v := url.Values{
		"query": {q},
		"start": {strconv.FormatInt(start.Unix(), 10)},
		"end":   {strconv.FormatInt(end.Unix(), 10)},
		"step":  {strconv.FormatFloat(step.Seconds(), 'f', -1, 64)},
	}
	r, err := p.get(ctx, "/api/v1/query_range", v)
	if err != nil {
		return nil, err
	}
	if r.Data.ResultType != "matrix" {
		return nil, fmt.Errorf("prometheus: unexpected result type %q", r.Data.ResultType)
	}
	var ms []promSeries
	if err := json.Unmarshal(r.Data.Result, &ms); err != nil {
		return nil, err
	}
	out := []Point{}
	if len(ms) == 0 {
		return out, nil
	}
	for _, s := range ms[0].Values {
		if len(s) < 2 {
			continue
		}
		ts, ok := s[0].(float64)
		if !ok {
			continue
		}
		f, err := sampleValue(s)
		if err != nil {
			continue
		}
		out = append(out, Point{T: time.Unix(int64(ts), 0).UTC(), V: f})
	}
	return out, nil
}

// sampleValue reads the value of a [time, "value"] pair. NaN and the
// infinities, which a ratio over an empty window yields, count as no data.
func sampleValue(s []any) (float64, error) {
	if len(s) < 2 {
		return 0, ErrNoData
	}
	str, ok := s[1].(string)
	if !ok {
		return 0, ErrNoData
	}
	f, err := strconv.ParseFloat(str, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, ErrNoData
	}
	return f, nil
}
