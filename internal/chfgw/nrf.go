package chfgw

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// discovery finds CHFs with Nnrf_NFDiscovery (TS 29.510 §5.3, §6.2):
// GET {nrf}/nnrf-disc/v1/nf-instances with target-nf-type CHF and
// service-names nchf-convergedcharging, cached for the SearchResult's
// validityPeriod.
type discovery struct {
	cfg    *Config
	client func(string) *http.Client
	m      *metrics
	log    *slog.Logger

	mu         sync.Mutex
	roots      []string
	validUntil time.Time
	last       time.Time // last successful discovery
	lastErr    string
	lastErrAt  time.Time
}

// retryInterval is how soon a failed discovery is tried again.
const retryInterval = 30 * time.Second

// searchResult is the part of SearchResult (TS 29.510 §6.2.6.2.2) used.
type searchResult struct {
	ValidityPeriod int         `json:"validityPeriod"`
	NFInstances    []nfProfile `json:"nfInstances"`
}

type nfProfile struct {
	NFInstanceID  string               `json:"nfInstanceId"`
	NFType        string               `json:"nfType"`
	NFStatus      string               `json:"nfStatus"`
	FQDN          string               `json:"fqdn"`
	IPv4Addresses []string             `json:"ipv4Addresses"`
	IPv6Addresses []string             `json:"ipv6Addresses"`
	Priority      *int                 `json:"priority"`
	NFServices    []nfService          `json:"nfServices"`    // up to Rel-16
	NFServiceList map[string]nfService `json:"nfServiceList"` // Rel-17 on
}

type nfService struct {
	ServiceInstanceID string `json:"serviceInstanceId"`
	ServiceName       string `json:"serviceName"`
	Versions          []struct {
		APIVersionInURI string `json:"apiVersionInUri"`
	} `json:"versions"`
	Scheme          string       `json:"scheme"`
	NFServiceStatus string       `json:"nfServiceStatus"`
	FQDN            string       `json:"fqdn"`
	IPEndPoints     []ipEndPoint `json:"ipEndPoints"`
	APIPrefix       string       `json:"apiPrefix"`
	Priority        *int         `json:"priority"`
}

type ipEndPoint struct {
	IPv4Address string `json:"ipv4Address"`
	IPv6Address string `json:"ipv6Address"`
	Port        int    `json:"port"`
}

// run discovers at start and again when the result expires (sooner after
// a failure), until ctx ends.
func (d *discovery) run(ctx context.Context) {
	for {
		wait := retryInterval
		if err := d.refresh(ctx); err == nil {
			d.mu.Lock()
			wait = time.Until(d.validUntil)
			d.mu.Unlock()
			if wait < retryInterval {
				wait = retryInterval
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// refresh runs one discovery.
func (d *discovery) refresh(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 2*d.cfg.CHF.Timeout.D())
	defer cancel()
	roots, validity, err := d.discover(ctx)
	d.mu.Lock()
	defer d.mu.Unlock()
	if err != nil {
		d.lastErr, d.lastErrAt = err.Error(), time.Now()
		d.m.inc("easyims_chfgw_nrf_discoveries_total", "result", "error")
		d.log.Warn("NRF discovery failed", "err", err)
		return err
	}
	d.m.inc("easyims_chfgw_nrf_discoveries_total", "result", "ok")
	d.roots, d.validUntil, d.last, d.lastErr = roots, time.Now().Add(validity), time.Now(), ""
	d.log.Info("NRF discovery", "chfs", roots, "valid_for", validity)
	return nil
}

// current returns the discovered CHFs. After validityPeriod has passed
// without a successful refresh they are dropped when a static fallback
// exists, and kept (stale) when there is nothing else.
func (d *discovery) current(haveStatic bool) []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if haveStatic && time.Now().After(d.validUntil) {
		return nil
	}
	return d.roots
}

func (d *discovery) status() (last time.Time, lastErr string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.last, d.lastErr
}

func (d *discovery) discover(ctx context.Context) ([]string, time.Duration, error) {
	q := url.Values{
		"target-nf-type":           {"CHF"},
		"requester-nf-type":        {d.cfg.CHF.NRF.RequesterNFType},
		"service-names":            {"nchf-convergedcharging"},
		"requester-nf-instance-id": {d.cfg.NF.InstanceID},
	}
	u := strings.TrimRight(d.cfg.CHF.NRF.URI, "/") + "/nnrf-disc/v1/nf-instances?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Accept", "application/json, application/problem+json")
	resp, err := d.client(u).Do(req)
	if err != nil {
		return nil, 0, describeTransportError(err, ctx)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return nil, 0, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, 0, fmt.Errorf("NRF answered %d", resp.StatusCode)
	}
	var sr searchResult
	if err := json.Unmarshal(b, &sr); err != nil {
		return nil, 0, fmt.Errorf("unreadable SearchResult: %w", err)
	}
	roots := apiRootsFromProfiles(sr.NFInstances, d.cfg.CHF.APIVersion)
	if len(roots) == 0 {
		return nil, 0, fmt.Errorf("NRF returned no usable CHF (%d profiles)", len(sr.NFInstances))
	}
	validity := time.Duration(sr.ValidityPeriod) * time.Second
	if validity <= 0 {
		validity = time.Hour
	}
	return roots, validity, nil
}

// apiRootsFromProfiles builds up to two apiRoots (TS 29.501 §4.4.1:
// {scheme}://{fqdn or address}[:{port}][/{apiPrefix}]) from registered
// nchf-convergedcharging services, best priority first (lower value), and
// services offering the configured API version before others.
func apiRootsFromProfiles(profiles []nfProfile, version string) []string {
	type cand struct {
		root     string
		verMatch bool
		prio     int
		order    int
	}
	var cands []cand
	for _, p := range profiles {
		if p.NFStatus != "" && p.NFStatus != "REGISTERED" {
			continue
		}
		services := append([]nfService{}, p.NFServices...)
		keys := make([]string, 0, len(p.NFServiceList))
		for k := range p.NFServiceList {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			services = append(services, p.NFServiceList[k])
		}
		for _, s := range services {
			if s.ServiceName != "nchf-convergedcharging" || (s.NFServiceStatus != "" && s.NFServiceStatus != "REGISTERED") {
				continue
			}
			root := serviceRoot(p, s)
			if root == "" {
				continue
			}
			match := len(s.Versions) == 0
			for _, v := range s.Versions {
				if v.APIVersionInURI == version {
					match = true
				}
			}
			prio := 65536
			if p.Priority != nil {
				prio = *p.Priority
			}
			if s.Priority != nil {
				prio = *s.Priority
			}
			cands = append(cands, cand{root, match, prio, len(cands)})
		}
	}
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].verMatch != cands[j].verMatch {
			return cands[i].verMatch
		}
		return cands[i].prio < cands[j].prio
	})
	var out []string
	for _, c := range cands {
		dup := false
		for _, o := range out {
			dup = dup || o == c.root
		}
		if !dup {
			out = append(out, c.root)
		}
		if len(out) == 2 {
			break
		}
	}
	return out
}

func serviceRoot(p nfProfile, s nfService) string {
	scheme := strings.ToLower(s.Scheme)
	if scheme != "http" && scheme != "https" {
		return ""
	}
	// An apiPrefix is a path (TS 29.510 NFService); free5GC's NRF registers
	// the CHF with its whole apiRoot there ("http://192.0.2.1:8000"): that
	// is used as the root.
	if u, err := url.Parse(strings.TrimSpace(s.APIPrefix)); err == nil && u.Host != "" &&
		(strings.EqualFold(u.Scheme, "http") || strings.EqualFold(u.Scheme, "https")) {
		return strings.TrimRight(u.String(), "/")
	}
	host, port := s.FQDN, 0
	if len(s.IPEndPoints) > 0 {
		ep := s.IPEndPoints[0]
		port = ep.Port
		if host == "" {
			host = ep.IPv4Address
			if host == "" {
				host = ep.IPv6Address
			}
		}
	}
	if host == "" {
		host = p.FQDN
	}
	if host == "" && len(p.IPv4Addresses) > 0 {
		host = p.IPv4Addresses[0]
	}
	if host == "" && len(p.IPv6Addresses) > 0 {
		host = p.IPv6Addresses[0]
	}
	if host == "" {
		return ""
	}
	hostport := host
	if strings.Contains(host, ":") {
		hostport = "[" + host + "]"
	}
	if port > 0 {
		hostport = net.JoinHostPort(host, strconv.Itoa(port))
	}
	root := scheme + "://" + hostport
	if prefix := strings.Trim(s.APIPrefix, "/"); prefix != "" {
		root += "/" + prefix
	}
	return root
}
