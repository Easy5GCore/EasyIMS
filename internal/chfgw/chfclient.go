package chfgw

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// maxBody bounds a CHF, NRF or token answer read into memory.
const maxBody = 1 << 20

// chfClient sends Nchf requests: the HTTP transports, the CHF list (static
// or discovered), tokens, and per-CHF health for the status page.
type chfClient struct {
	cfg     *Config
	log     *slog.Logger
	m       *metrics
	clients map[string]*http.Client // by URL scheme
	tokens  *tokenSource            // nil: OAuth2 off
	disc    *discovery              // nil: NRF off
	ua      string

	mu    sync.Mutex
	roots map[string]*rootState
}

// rootState is one CHF's health as last seen.
type rootState struct {
	URI       string
	Source    string // static or nrf
	Up        bool
	Known     bool // at least one request went to it
	LastOK    time.Time
	LastErr   string
	LastErrAt time.Time
	LatencyMS float64
}

// apiRoot is a CHF to try.
type apiRoot struct {
	URI    string
	Source string
}

func newCHFClient(cfg *Config, log *slog.Logger, m *metrics) (*chfClient, error) {
	c := &chfClient{
		cfg: cfg, log: log, m: m, clients: map[string]*http.Client{}, roots: map[string]*rootState{},
		ua: cfg.CHF.NRF.RequesterNFType + "-" + cfg.NF.Name,
	}
	for _, scheme := range []string{"http", "https"} {
		hc, err := newHTTPClient(cfg, scheme)
		if err != nil {
			return nil, err
		}
		c.clients[scheme] = hc
	}
	if cfg.CHF.OAuth2.Enabled {
		c.tokens = &tokenSource{cfg: cfg, client: c.client, m: m, log: log, sem: make(chan struct{}, 1)}
	}
	if cfg.CHF.NRF.Enabled {
		c.disc = &discovery{cfg: cfg, client: c.client, m: m, log: log}
	}
	for _, r := range cfg.CHF.APIRoots {
		c.roots[strings.TrimRight(r, "/")] = &rootState{URI: strings.TrimRight(r, "/"), Source: "static"}
	}
	return c, nil
}

// protocolFor is the HTTP version used for a URL scheme.
func protocolFor(cfg *Config, scheme string) string {
	if cfg.CHF.Protocol == "http1" {
		return "http1"
	}
	if scheme == "https" {
		return "h2"
	}
	return "h2c"
}

// newHTTPClient builds the client for one scheme: HTTP/2 over TLS (ALPN),
// HTTP/2 with prior knowledge over cleartext, or HTTP/1.1. With a CA file
// it trusts only that bundle.
func newHTTPClient(cfg *Config, scheme string) (*http.Client, error) {
	tlsCfg, err := cfg.CHF.TLS.config()
	if err != nil {
		return nil, err
	}
	timeout := cfg.CHF.Timeout.D()
	tr := &http.Transport{
		Proxy:               nil, // the CHF is in the core network; never via a proxy
		DialContext:         (&net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second}).DialContext,
		TLSClientConfig:     tlsCfg,
		TLSHandshakeTimeout: timeout,
		MaxIdleConnsPerHost: 16,
		IdleConnTimeout:     90 * time.Second,
	}
	p := new(http.Protocols)
	switch protocolFor(cfg, scheme) {
	case "http1":
		p.SetHTTP1(true)
	case "h2":
		p.SetHTTP2(true)
	case "h2c":
		p.SetUnencryptedHTTP2(true)
	}
	tr.Protocols = p
	return &http.Client{
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			// TS 29.500 §6.10.9 redirects (307/308) are followed, a few hops.
			if len(via) >= 3 {
				return http.ErrUseLastResponse
			}
			return nil
		},
	}, nil
}

// client returns the HTTP client for a URL.
func (c *chfClient) client(rawURL string) *http.Client {
	if strings.HasPrefix(strings.ToLower(rawURL), "https:") {
		return c.clients["https"]
	}
	return c.clients["http"]
}

// apiRoots are the CHFs for a new session or event, primary first: the
// discovered ones while the NRF has given some, else the static list.
func (c *chfClient) apiRoots() []apiRoot {
	if c.disc != nil {
		if found := c.disc.current(len(c.cfg.CHF.APIRoots) > 0); len(found) > 0 {
			out := make([]apiRoot, 0, len(found))
			for _, r := range found {
				out = append(out, apiRoot{URI: r, Source: "nrf"})
			}
			return out
		}
	}
	out := make([]apiRoot, 0, len(c.cfg.CHF.APIRoots))
	for _, r := range c.cfg.CHF.APIRoots {
		out = append(out, apiRoot{URI: strings.TrimRight(r, "/"), Source: "static"})
	}
	return out
}

// collectionURL is {apiRoot}/nchf-convergedcharging/{v}/chargingdata.
func (c *chfClient) collectionURL(root string) string {
	return strings.TrimRight(root, "/") + "/nchf-convergedcharging/" + c.cfg.CHF.APIVersion + "/chargingdata"
}

// create runs Create on the primary CHF, then the backup when the primary
// gives no usable answer, within ctx (which carries the total budget).
func (c *chfClient) create(ctx context.Context, body []byte) chfResult {
	roots := c.apiRoots()
	if len(roots) == 0 {
		return chfResult{Op: "create", Err: errors.New("no CHF known (NRF gave none and no static api_roots)")}
	}
	var res chfResult
	for i, r := range roots {
		if i > 0 {
			if ctx.Err() != nil {
				break
			}
			res.Failovers++
			c.m.inc("easyims_chfgw_failovers_total", "operation", "create")
		}
		failovers := res.Failovers
		res = c.send(ctx, "create", r, c.collectionURL(r.URI), body)
		res.Failovers = failovers
		if !retryable(res.Status) {
			return res
		}
	}
	return res
}

// session runs Update or Release on the CHF holding the resource. When the
// CHF said FAILOVER_SUPPORTED and it does not answer, the same resource is
// tried on the other configured CHF.
func (c *chfClient) session(ctx context.Context, op string, s *session, body []byte) chfResult {
	res := c.send(ctx, op, apiRoot{URI: s.apiRoot, Source: s.rootSource}, s.resourceURI+"/"+op, body)
	if !retryable(res.Status) || !s.failover || ctx.Err() != nil {
		return res
	}
	ref := s.resourceURI[strings.LastIndexByte(s.resourceURI, '/')+1:]
	for _, r := range c.apiRoots() {
		if r.URI == s.apiRoot {
			continue
		}
		c.m.inc("easyims_chfgw_failovers_total", "operation", op)
		alt := c.send(ctx, op, r, c.collectionURL(r.URI)+"/"+ref+"/"+op, body)
		alt.Failovers = res.Failovers + 1
		if !retryable(alt.Status) {
			s.apiRoot, s.rootSource = r.URI, r.Source
			s.resourceURI = c.collectionURL(r.URI) + "/" + ref
		}
		return alt
	}
	return res
}

// send makes one request to one CHF (with a token, refreshed once on 401),
// bounded by chf.timeout and ctx.
func (c *chfClient) send(ctx context.Context, op string, root apiRoot, target string, body []byte) (res chfResult) {
	res = chfResult{Op: op, APIRoot: root.URI}
	start := time.Now()
	defer func() {
		res.LatencyMS = float64(time.Since(start).Microseconds()) / 1000
		c.observe(op, root, res)
	}()
	for attempt := 0; attempt < 2; attempt++ {
		if err := ctx.Err(); err != nil {
			res.Status, res.Err = 0, fmt.Errorf("budget exhausted before %s to %s: %w", op, root.URI, err)
			return res
		}
		rctx, cancel := context.WithTimeout(ctx, c.cfg.CHF.Timeout.D())
		var token string
		if c.tokens != nil {
			t, err := c.tokens.Token(rctx)
			if err != nil {
				cancel()
				res.Status, res.Err, res.TokenError = 0, fmt.Errorf("access token: %w", err), true
				return res
			}
			token = t
		}
		req, err := http.NewRequestWithContext(rctx, http.MethodPost, target, bytes.NewReader(body))
		if err != nil {
			cancel()
			res.Err = err
			return res
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, application/problem+json")
		req.Header.Set("User-Agent", c.ua)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := c.client(target).Do(req)
		if err != nil {
			cancel()
			res.Status, res.Err = 0, describeTransportError(err, rctx)
			return res
		}
		b, rerr := io.ReadAll(io.LimitReader(resp.Body, maxBody))
		resp.Body.Close()
		cancel()
		if rerr != nil {
			res.Status, res.Err = 0, fmt.Errorf("reading the answer: %w", rerr)
			return res
		}
		res.Status, res.Body, res.Err = resp.StatusCode, b, nil
		res.Busy = resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable
		if resp.StatusCode == http.StatusUnauthorized && c.tokens != nil && attempt == 0 {
			c.tokens.Invalidate(token)
			continue
		}
		if resp.StatusCode == http.StatusCreated {
			loc := resp.Header.Get("Location")
			if u, err := resp.Request.URL.Parse(loc); err == nil && loc != "" {
				res.Location = strings.TrimRight(u.String(), "/")
			}
		}
		if retryable(resp.StatusCode) || resp.StatusCode == http.StatusUnauthorized {
			res.Err = fmt.Errorf("%s answered %d", root.URI, resp.StatusCode)
		}
		return res
	}
	return res
}

// describeTransportError names timeouts plainly.
func describeTransportError(err error, ctx context.Context) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("timeout: %w", err)
	}
	return err
}

// observe records metrics and health for one request.
func (c *chfClient) observe(op string, root apiRoot, res chfResult) {
	outcome := fmt.Sprint(res.Status)
	switch {
	case res.TokenError:
		outcome = "token_error"
	case res.Status == 0 && res.Err != nil && strings.HasPrefix(res.Err.Error(), "timeout"):
		outcome = "timeout"
	case res.Status == 0:
		outcome = "transport_error"
	}
	c.m.inc("easyims_chfgw_nchf_requests_total", "operation", op, "api_root", root.URI, "outcome", outcome)
	c.m.add("easyims_chfgw_nchf_request_duration_seconds_sum", res.LatencyMS/1000, "operation", op, "api_root", root.URI)
	c.m.add("easyims_chfgw_nchf_request_duration_seconds_count", 1, "operation", op, "api_root", root.URI)
	c.mu.Lock()
	defer c.mu.Unlock()
	st := c.roots[root.URI]
	if st == nil {
		st = &rootState{URI: root.URI, Source: root.Source}
		c.roots[root.URI] = st
	}
	st.Known, st.LatencyMS = true, res.LatencyMS
	now := time.Now()
	if retryable(res.Status) || res.Status == http.StatusUnauthorized || res.TokenError {
		st.Up = false
		st.LastErrAt = now
		if res.Err != nil {
			st.LastErr = res.Err.Error()
		} else {
			st.LastErr = fmt.Sprintf("HTTP %d", res.Status)
		}
		return
	}
	st.Up, st.LastOK = true, now
}

// rootStates lists the CHFs for the status page: those in use first, then
// any others seen.
func (c *chfClient) rootStates() []rootState {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []rootState
	seen := map[string]bool{}
	for _, r := range c.apiRoots() {
		st := c.roots[r.URI]
		if st == nil {
			st = &rootState{URI: r.URI, Source: r.Source}
			c.roots[r.URI] = st
		}
		st.Source = r.Source
		out = append(out, *st)
		seen[r.URI] = true
	}
	for uri, st := range c.roots {
		if !seen[uri] && st.Known {
			out = append(out, *st)
		}
	}
	return out
}

// probeInterval is how often an idle CHF is checked for reachability.
const probeInterval = 30 * time.Second

// probeLoop keeps "up" meaningful for CHFs that carry no traffic: every
// probeInterval, a CHF with no request in that time gets a GET on its
// chargingdata collection. Any HTTP answer (405 and 404 included) means
// the CHF is reachable over the configured protocol and TLS; no answer
// marks it down. Probes are not counted as Nchf requests.
func (c *chfClient) probeLoop(ctx context.Context) {
	t := time.NewTicker(probeInterval)
	defer t.Stop()
	for {
		c.probeIdle(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (c *chfClient) probeIdle(ctx context.Context) {
	for _, r := range c.apiRoots() {
		c.mu.Lock()
		st := c.roots[r.URI]
		busy := st != nil && st.Known && time.Since(lastActivity(st)) < probeInterval
		c.mu.Unlock()
		if busy {
			continue
		}
		c.probe(ctx, r)
	}
}

func lastActivity(st *rootState) time.Time {
	if st.LastOK.After(st.LastErrAt) {
		return st.LastOK
	}
	return st.LastErrAt
}

// probe checks one CHF.
func (c *chfClient) probe(ctx context.Context, r apiRoot) {
	pctx, cancel := context.WithTimeout(ctx, c.cfg.CHF.Timeout.D())
	defer cancel()
	target := c.collectionURL(r.URI)
	start := time.Now()
	req, err := http.NewRequestWithContext(pctx, http.MethodGet, target, nil)
	if err == nil {
		req.Header.Set("User-Agent", c.ua)
		var resp *http.Response
		resp, err = c.client(target).Do(req)
		if err == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxBody))
			resp.Body.Close()
		}
	}
	if err != nil {
		err = describeTransportError(err, pctx)
	}
	if ctx.Err() != nil {
		return // shutting down; not the CHF's fault
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	st := c.roots[r.URI]
	if st == nil {
		st = &rootState{URI: r.URI, Source: r.Source}
		c.roots[r.URI] = st
	}
	st.Known = true
	st.LatencyMS = float64(time.Since(start).Microseconds()) / 1000
	if err != nil {
		st.Up, st.LastErr, st.LastErrAt = false, err.Error(), time.Now()
		return
	}
	st.Up, st.LastOK = true, time.Now()
}
