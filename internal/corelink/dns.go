package corelink

import (
	"context"
	"encoding/json"
	"net/http"
	"time"
)

// CoreDNS is the manifest's dns object as far as EasyIMS reads it.
type CoreDNS struct {
	// Mode is the core's own DNS mode: local, or easydns after its handover.
	Mode string `json:"mode"`
	// Servers are where EasyIMS forwards the epc/5gc zones.
	Servers []string `json:"servers"`
	// Delegations are the core's delegations to EasyIMS (empty once the core
	// publishes the IMS zones itself).
	Delegations json.RawMessage `json:"delegations,omitempty"`
	// EasyDNS is nil when the core owns no EasyDNS.
	EasyDNS *CoreEasyDNS `json:"easydns"`
}

// CoreEasyDNS is the EasyDNS pair the core owns.
type CoreEasyDNS struct {
	Owned     bool     `json:"owned"`
	Servers   []string `json:"servers"`
	Names     []string `json:"names"`
	Auth      string   `json:"auth"`
	Recursive string   `json:"recursive"`
	// IMSZones: the core publishes the zones EasyIMS pushed.
	IMSZones bool `json:"ims_zones"`
}

// DNSPushRecord, DNSPushZone and DNSPush are the body of PUT /link/ims/dns.
type DNSPushRecord struct {
	Name   string `json:"name"`
	Type   string `json:"type"`
	TTL    int    `json:"ttl"`
	Rdata  string `json:"rdata"`
	Reason string `json:"reason,omitempty"`
}

type DNSPushZone struct {
	Name    string          `json:"name"`
	TTL     int             `json:"ttl"`
	Records []DNSPushRecord `json:"records"`
}

type DNSPush struct {
	Schema string        `json:"schema"`
	Mode   string        `json:"mode"`
	Zones  []DNSPushZone `json:"zones"`
}

// DNSPushResult answers PUT /link/ims/dns.
type DNSPushResult struct {
	Stored    bool     `json:"stored"`
	ETag      string   `json:"etag"`
	CoreMode  string   `json:"core_mode"`
	Published bool     `json:"published"`
	Records   int      `json:"records"`
	Notes     []string `json:"notes"`
}

// DNSStored answers GET /link/ims/dns.
type DNSStored struct {
	Stored    bool            `json:"stored"`
	Doc       json.RawMessage `json:"doc"`
	ETag      string          `json:"etag"`
	StoredAt  *time.Time      `json:"stored_at"`
	CoreMode  string          `json:"core_mode"`
	Published bool            `json:"published"`
}

// DNSLookupRequest and DNSLookupResult are POST /link/dns/lookup.
type DNSLookupRequest struct {
	Name   string `json:"name"`
	Type   string `json:"type"`
	Server string `json:"server"`
	NoRec  bool   `json:"norec"`
}

type DNSRR struct {
	Name string `json:"name"`
	Type string `json:"type"`
	TTL  int    `json:"ttl"`
	Data string `json:"data"`
}

type DNSLookupResult struct {
	Server    string   `json:"server"`
	Address   string   `json:"address"`
	Status    string   `json:"status"`
	Answer    []DNSRR  `json:"answer"`
	Authority []DNSRR  `json:"authority"`
	Flags     []string `json:"flags"`
	RTTMs     float64  `json:"rtt_ms"`
	Error     string   `json:"error"`
}

// PutIMSDNS publishes EasyIMS's IMS zone records to the core.
func (c *Client) PutIMSDNS(ctx context.Context, d DNSPush) (*DNSPushResult, error) {
	var r DNSPushResult
	if err := c.do(ctx, http.MethodPut, "/link/ims/dns", d, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

// IMSDNS reads what the core stored of the last publication.
func (c *Client) IMSDNS(ctx context.Context) (*DNSStored, error) {
	var r DNSStored
	if err := c.do(ctx, http.MethodGet, "/link/ims/dns", nil, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

// DNSLookup asks one of the core's EasyDNS servers a question through the core.
func (c *Client) DNSLookup(ctx context.Context, q DNSLookupRequest) (*DNSLookupResult, error) {
	var r DNSLookupResult
	if err := c.do(ctx, http.MethodPost, "/link/dns/lookup", q, &r); err != nil {
		return nil, err
	}
	return &r, nil
}
