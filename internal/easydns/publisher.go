// Package easydns is EasyIMS's side of "EasyDNS replaces BIND": it publishes
// the IMS zone records to the core (which owns the EasyDNS pair), checks that
// EasyDNS answers them, and hands EasyIMS's own DNS over to the EasyDNS name
// servers (and back). The core is EasyDNS's single source: EasyIMS never
// talks to EasyDNS except to ask it questions.
package easydns

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/paulmataruso/easyims/internal/corelink"
	"github.com/paulmataruso/easyims/internal/ims"
)

// KV is the settings store the state is kept in.
type KV interface {
	Get(ctx context.Context, name string) (string, bool, error)
	Put(ctx context.Context, name, value string) error
}

const (
	pushSetting     = "easydns.push"
	handoverSetting = "easydns.handover"
)

// Refresh is how long a publication stands without being sent again.
const Refresh = 10 * time.Minute

// PushState is the result of the last publication.
type PushState struct {
	Hash      string     `json:"hash" doc:"Content hash of what was last sent"`
	At        *time.Time `json:"at,omitempty" required:"false" doc:"When the last successful push was made"`
	Mode      string     `json:"mode,omitempty" required:"false" enum:",local,easydns" doc:"EasyIMS's DNS mode in the last push"`
	ETag      string     `json:"etag,omitempty" required:"false" doc:"The core's entity tag of the stored publication"`
	Stored    bool       `json:"stored" doc:"The core stored the publication"`
	Published bool       `json:"published" doc:"The core serves the zones through EasyDNS now"`
	CoreMode  string     `json:"core_mode,omitempty" required:"false" doc:"The core's own DNS mode in the answer"`
	Records   int        `json:"records" doc:"Records the core accepted"`
	Notes     []string   `json:"notes" doc:"What the core noted about the publication"`
	Node      string     `json:"node,omitempty" required:"false" doc:"The core node that took the last push"`
	Error     string     `json:"error,omitempty" required:"false" doc:"Why the last attempt failed"`
	ErrorCode string     `json:"error_code,omitempty" required:"false" doc:"The core's code for the failure, when it gave one"`
	ErrorAt   *time.Time `json:"error_at,omitempty" required:"false" doc:"When the last attempt failed"`
}

// CoreAPI is what the publisher and the checks need of a core client.
type CoreAPI interface {
	PutIMSDNS(ctx context.Context, d corelink.DNSPush) (*corelink.DNSPushResult, error)
	IMSDNS(ctx context.Context) (*corelink.DNSStored, error)
	DNSLookup(ctx context.Context, q corelink.DNSLookupRequest) (*corelink.DNSLookupResult, error)
	Manifest(ctx context.Context) (*corelink.CoreInfo, error)
}

// Publisher sends the IMS zone records to the core when they change.
type Publisher struct {
	KV KV
	// Site returns the site in force and whether it is deployed.
	Site func(ctx context.Context) (ims.Site, bool, error)
	Now  func() time.Time

	mu     sync.Mutex
	loaded bool
	last   PushState
}

func (p *Publisher) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

func (p *Publisher) load(ctx context.Context) {
	if p.loaded {
		return
	}
	p.loaded = true
	if p.KV == nil {
		return
	}
	if raw, ok, err := p.KV.Get(ctx, pushSetting); err == nil && ok {
		_ = json.Unmarshal([]byte(raw), &p.last)
	}
}

func (p *Publisher) save(ctx context.Context) {
	if p.KV == nil {
		return
	}
	if b, err := json.Marshal(p.last); err == nil {
		_ = p.KV.Put(ctx, pushSetting, string(b))
	}
}

// Last is the result of the last publication.
func (p *Publisher) Last(ctx context.Context) PushState {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.load(ctx)
	st := p.last
	if st.Notes == nil {
		st.Notes = []string{}
	}
	return st
}

// Doc is what would be sent now, and the names that stay local.
func (p *Publisher) Doc(ctx context.Context) (ims.PubDoc, []ims.LocalRecord, bool, error) {
	s, deployed, err := p.Site(ctx)
	if err != nil {
		return ims.PubDoc{}, nil, false, err
	}
	d, l := ims.Publication(s)
	return d, l, deployed, nil
}

func toPush(d ims.PubDoc) corelink.DNSPush {
	out := corelink.DNSPush{Schema: d.Schema, Mode: d.Mode, Zones: []corelink.DNSPushZone{}}
	for _, z := range d.Zones {
		pz := corelink.DNSPushZone{Name: z.Name, TTL: z.TTL, Records: []corelink.DNSPushRecord{}}
		for _, r := range z.Records {
			pz.Records = append(pz.Records, corelink.DNSPushRecord{Name: r.Name, Type: r.Type, TTL: r.TTL, Rdata: r.Rdata, Reason: r.Reason})
		}
		out.Zones = append(out.Zones, pz)
	}
	return out
}

// Sync pushes the publication when it changed, when the last push is older
// than Refresh, when another core node answers than took the last push (a
// failover), when the core says it holds nothing of it, or when force is set.
// node is the core node that answers c. It reports whether it pushed.
func (p *Publisher) Sync(ctx context.Context, c CoreAPI, node string, m *corelink.CoreInfo, force bool) (PushState, bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.load(ctx)
	doc, _, deployed, err := p.Doc(ctx)
	if err != nil {
		return p.last, false, err
	}
	if !deployed {
		return p.last, false, errors.New("the IMS core is not deployed yet: nothing to publish")
	}
	hash := doc.Hash()
	now := p.now()
	due := force || hash != p.last.Hash || p.last.At == nil || now.Sub(*p.last.At) >= Refresh ||
		(node != "" && p.last.Node != "" && node != p.last.Node)
	if m != nil && m.DNS != nil && m.DNS.Mode == "easydns" && m.DNS.EasyDNS != nil && !m.DNS.EasyDNS.IMSZones && p.last.Stored {
		due = true // the core lost what it was sent
	}
	if !due {
		return p.last, false, nil
	}
	res, err := c.PutIMSDNS(ctx, toPush(doc))
	if err != nil {
		p.last.Error, p.last.ErrorCode = err.Error(), corelink.Code(err)
		t := now
		p.last.ErrorAt = &t
		p.last.Hash = ""
		p.save(ctx)
		return p.last, true, err
	}
	t := now
	notes := res.Notes
	if notes == nil {
		notes = []string{}
	}
	p.last = PushState{Hash: hash, At: &t, Mode: doc.Mode, ETag: res.ETag, Stored: res.Stored, Published: res.Published,
		CoreMode: res.CoreMode, Records: res.Records, Notes: notes, Node: node}
	p.save(ctx)
	return p.last, true, nil
}

// AfterBeat is the link service's hook: it publishes after a heartbeat the
// core accepted, when the core owns an EasyDNS.
func (p *Publisher) AfterBeat(ctx context.Context, c *corelink.Client, _ *corelink.Link, m *corelink.CoreInfo) {
	if m == nil || m.DNS == nil || m.DNS.EasyDNS == nil || !m.DNS.EasyDNS.Owned {
		return
	}
	_, _, _ = p.Sync(ctx, c, c.Answered, m, false)
}
