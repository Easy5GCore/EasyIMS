package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/cluster"
	"github.com/paulmataruso/easyims/internal/corelink"
	"github.com/paulmataruso/easyims/internal/easydns"
	"github.com/paulmataruso/easyims/internal/ims"
)

// DNSServers is the DNS page's EasyDNS Servers tab.
type DNSServers struct {
	Mode          string        `json:"mode" enum:"local,easydns" doc:"EasyIMS's DNS mode: local (its own BIND, or /etc/hosts) or easydns (handed over to EasyDNS)"`
	Linked        bool          `json:"linked" doc:"EasyIMS is paired with a core"`
	EasyDNSLinked bool          `json:"easydns_linked" doc:"The core owns an EasyDNS pair (its manifest says so): EasyIMS can hand its DNS over"`
	CoreDNSMode   string        `json:"core_dns_mode,omitempty" required:"false" enum:",local,easydns" doc:"The core's own DNS mode (easydns once its BIND is handed over)"`
	IMSZones      bool          `json:"ims_zones" doc:"The core publishes the zones EasyIMS pushed"`
	Servers       []string      `json:"servers" doc:"The EasyDNS name server addresses (ns1, ns2)"`
	Names         []string      `json:"names" doc:"The name servers' names"`
	Auth          string        `json:"auth,omitempty" required:"false" doc:"The floating authoritative address"`
	Recursive     string        `json:"recursive,omitempty" required:"false" doc:"The floating recursive address"`
	Pair          *cluster.Pair `json:"pair,omitempty" required:"false" doc:"The EasyDNS pair as the core's cluster model draws it: each node's name server, loopback, role, answering"`
	CoreUIURL     string        `json:"core_ui_url,omitempty" required:"false" doc:"The core's web UI"`
	CoreDNSPage   string        `json:"core_dns_page_url,omitempty" required:"false" doc:"The core's DNS page"`
	ReadAt        *time.Time    `json:"read_at,omitempty" required:"false" doc:"When the core's manifest was last read"`
}

// DNSRecordsView is the Records tab.
type DNSRecordsView struct {
	Mode        string            `json:"mode" enum:"local,easydns"`
	Deployed    bool              `json:"deployed" doc:"The IMS core is deployed; before that there are no zones"`
	Zones       []ims.PubZone     `json:"zones" doc:"The zones and records EasyIMS publishes to the core, names absolute"`
	Local       []ims.LocalRecord `json:"local" doc:"Names that stay on this host (loopback addresses): never published"`
	Hash        string            `json:"hash" doc:"Content hash of the publication"`
	Count       int               `json:"count"`
	CoreEasyDNS bool              `json:"core_easydns" doc:"The core owns an EasyDNS, so the publication is sent"`
	Push        easydns.PushState `json:"push"`
	UpToDate    bool              `json:"up_to_date" doc:"The core holds exactly what is shown"`
}

// DNSBind is the EasyIMS BIND (Local) tab.
type DNSBind struct {
	Mode          string `json:"mode" enum:"local,easydns"`
	Managed       bool   `json:"managed" doc:"BIND is in the managed set (modes bind and easydns); false in hosts mode"`
	DNSMode       string `json:"dns_mode" enum:"bind,hosts,easydns" doc:"The IMS setup's DNS mode as saved"`
	Unit          string `json:"unit"`
	ActiveState   string `json:"active_state,omitempty" required:"false"`
	SubState      string `json:"sub_state,omitempty" required:"false"`
	UnitFileState string `json:"unit_file_state,omitempty" required:"false"`
	EasyDNSLinked bool   `json:"easydns_linked" doc:"EasyDNS is linked and EasyIMS is still local: hand over to retire BIND"`
	Editor        string `json:"editor" doc:"The BIND component's editor"`
}

type dnsLookupBody struct {
	Name   string `json:"name" minLength:"1" maxLength:"253" doc:"The name to look up, such as pcscf.ims.mnc001.mcc001.3gppnetwork.org"`
	Type   string `json:"type" enum:"A,AAAA,CNAME,NS,SRV,NAPTR,TXT,SOA,PTR" doc:"The record type"`
	Server string `json:"server" enum:"ns1,ns2,auth,recursive" doc:"Which EasyDNS server to ask: a name server, or a floating address"`
	NoRec  bool   `json:"norec" doc:"Ask without recursion: the server answers only from the zones it holds"`
}

// DNSLookupAnswer is the core's answer to a lookup.
type DNSLookupAnswer struct {
	Server    string           `json:"server"`
	Address   string           `json:"address" doc:"The address the core asked"`
	Status    string           `json:"status" doc:"NOERROR, NXDOMAIN, SERVFAIL..."`
	Answer    []corelink.DNSRR `json:"answer"`
	Authority []corelink.DNSRR `json:"authority"`
	Flags     []string         `json:"flags" doc:"The header flags, for example qr and aa (authoritative)"`
	RTTMs     float64          `json:"rtt_ms"`
	Error     string           `json:"error,omitempty" required:"false"`
}

type dnsConfirm struct {
	Body struct {
		Confirm bool `json:"confirm" doc:"Must be true: the handover switches this host's DNS to EasyDNS (BIND stays as a forward-only cache)"`
	}
}

func dnsErr(err error) error {
	var ce *corelink.Error
	var he huma.StatusError
	switch {
	case errors.Is(err, easydns.ErrBusy):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, easydns.ErrNotReady):
		return huma.Error409Conflict(err.Error())
	case errors.As(err, &he):
		return err
	case errors.As(err, &ce):
		switch ce.Status {
		case http.StatusConflict, http.StatusUnprocessableEntity, http.StatusTooManyRequests, http.StatusNotFound:
			return huma.NewError(ce.Status, ce.Error())
		}
	}
	return coreErr(err)
}

func (s *Server) registerEasyDNS() {
	tags := []string{"dns"}
	mgr, pub := s.d.EasyDNS, s.d.EasyDNSPub

	huma.Register(s.api, huma.Operation{OperationID: "getDNSServers", Method: http.MethodGet, Path: "/dns/servers",
		Summary: "The EasyDNS pair the core owns, as the core's manifest and cluster model describe it, and EasyIMS's own DNS mode. Read from what the heartbeat last fetched: asks nothing", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body DNSServers }, error) {
			if _, err := require(ctx, auth.PermConfigRead); err != nil {
				return nil, err
			}
			st, err := s.d.IMS.Load(ctx)
			if err != nil {
				return nil, s.internal(err)
			}
			out := DNSServers{Mode: ims.DNSMode(st.Live()), Servers: []string{}, Names: []string{}}
			if l, _ := s.d.CoreLink.Link(ctx); l != nil {
				out.Linked, out.CoreUIURL = true, l.CoreUI
				if l.CoreUI != "" {
					out.CoreDNSPage = strings.TrimSuffix(l.CoreUI, "/") + "/dns"
				}
			}
			if d, at := s.d.CoreLink.DNS(); d != nil {
				out.CoreDNSMode = d.Mode
				if !at.IsZero() {
					out.ReadAt = &at
				}
				if e := d.EasyDNS; e != nil && e.Owned {
					out.EasyDNSLinked, out.IMSZones, out.Auth, out.Recursive = true, e.IMSZones, e.Auth, e.Recursive
					out.Servers = append(out.Servers, e.Servers...)
					out.Names = append(out.Names, e.Names...)
				}
			}
			if m, _ := s.d.CoreLink.Cluster(); m != nil {
				for _, p := range m.Pairs {
					if p.Kind == cluster.KindDNS && p.State != "absent" {
						p := p
						out.Pair = &p
					}
				}
			}
			return &struct{ Body DNSServers }{Body: out}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getDNSRecords", Method: http.MethodGet, Path: "/dns/records",
		Summary: "The IMS zones and records EasyIMS publishes to the core (names absolute, loopback names left out) with each record's reason, and the result of the last push", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body DNSRecordsView }, error) {
			if _, err := require(ctx, auth.PermConfigRead); err != nil {
				return nil, err
			}
			doc, local, deployed, err := pub.Doc(ctx)
			if err != nil {
				return nil, s.internal(err)
			}
			v := DNSRecordsView{Mode: doc.Mode, Deployed: deployed, Zones: doc.Zones, Local: local, Hash: doc.Hash(), Count: doc.Count(), Push: pub.Last(ctx)}
			if d, _ := s.d.CoreLink.DNS(); d != nil && d.EasyDNS != nil && d.EasyDNS.Owned {
				v.CoreEasyDNS = true
			}
			v.UpToDate = v.Push.Stored && v.Push.Hash == v.Hash && v.Push.Error == ""
			return &struct{ Body DNSRecordsView }{Body: v}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "publishDNSRecords", Method: http.MethodPost, Path: "/dns/publish",
		Summary: "Send the IMS zone records to the core now (EasyIMS also does it by itself when they change, and at least every 10 minutes). Needs a core that owns an EasyDNS", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body easydns.PushState }, error) {
			if _, err := require(ctx, auth.PermConfigWrite); err != nil {
				return nil, err
			}
			c, _, err := s.d.CoreLink.Client(ctx)
			if err != nil {
				return nil, coreErr(err)
			}
			defer s.d.CoreLink.Done(c)
			st, _, err := pub.Sync(ctx, c, c.Answered, nil, true)
			if err != nil {
				return nil, dnsErr(err)
			}
			return &struct{ Body easydns.PushState }{Body: st}, nil
		})

	type lookupIn struct{ Body dnsLookupBody }
	huma.Register(s.api, huma.Operation{OperationID: "lookupDNS", Method: http.MethodPost, Path: "/dns/lookup",
		Summary: "Ask one of the core's EasyDNS servers a question through the core (the core rate-limits it: 429 with Retry-After). 409 when the core owns no EasyDNS", Tags: tags},
		func(ctx context.Context, in *lookupIn) (*struct{ Body DNSLookupAnswer }, error) {
			if _, err := require(ctx, auth.PermConfigRead); err != nil {
				return nil, err
			}
			c, _, err := s.d.CoreLink.Client(ctx)
			if err != nil {
				return nil, coreErr(err)
			}
			defer s.d.CoreLink.Done(c)
			r, err := c.DNSLookup(ctx, corelink.DNSLookupRequest{Name: strings.TrimSpace(in.Body.Name), Type: in.Body.Type, Server: in.Body.Server, NoRec: in.Body.NoRec})
			if err != nil {
				return nil, dnsErr(err)
			}
			a := DNSLookupAnswer{Server: r.Server, Address: r.Address, Status: r.Status, Answer: r.Answer, Authority: r.Authority, Flags: r.Flags, RTTMs: r.RTTMs, Error: r.Error}
			if a.Answer == nil {
				a.Answer = []corelink.DNSRR{}
			}
			if a.Authority == nil {
				a.Authority = []corelink.DNSRR{}
			}
			if a.Flags == nil {
				a.Flags = []string{}
			}
			return &struct{ Body DNSLookupAnswer }{Body: a}, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "previewDNSHandover", Method: http.MethodGet, Path: "/dns/handover",
		Summary: "What handing EasyIMS's DNS over to EasyDNS needs and does: the checks (the core's mode and publication, lookups of EasyIMS's own names at ns1 and ns2 through the core and directly from this host on UDP 53), the changes in order, and the last handover. Asks the core and the name servers; changes nothing", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body easydns.HandoverPreview }, error) {
			if _, err := require(ctx, auth.PermConfigRead); err != nil {
				return nil, err
			}
			pv, err := mgr.Preview(ctx)
			if err != nil {
				return nil, s.internal(err)
			}
			return &struct{ Body easydns.HandoverPreview }{Body: *pv}, nil
		})

	type jobOut struct {
		Body struct {
			JobID uint64 `json:"job_id" doc:"The deployment job carrying it out: its steps are the progress; a failed check rolls everything back in reverse"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "applyDNSHandover", Method: http.MethodPost, Path: "/dns/handover/apply",
		Summary: "Hand EasyIMS's DNS over to EasyDNS as one deployment job: checks, BIND turned into a forward-only cache for this host (no zones, forwarding to ns1 and ns2) that stays in the HA managed set, the resolver drop-in, loopback names to /etc/hosts, a check that the names resolve, then the core is told. Any failed check rolls back to the local BIND", Tags: tags, DefaultStatus: http.StatusAccepted},
		func(ctx context.Context, in *dnsConfirm) (*jobOut, error) {
			p, err := require(ctx, auth.PermConfigWrite)
			if err != nil {
				return nil, err
			}
			if !in.Body.Confirm {
				return nil, huma.Error422UnprocessableEntity("confirm must be true")
			}
			id, err := mgr.Apply(ctx, easydns.HandoverActor{ID: p.UserID, Name: p.Username, IP: clientIP(ctx)})
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "dns.handover", TargetType: "dns", Result: audit.ResultFailure, Error: err.Error()})
				return nil, dnsErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "dns.handover", TargetType: "dns", Details: map[string]any{"job_id": id}})
			out := &jobOut{}
			out.Body.JobID = id
			return out, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "revertDNSHandover", Method: http.MethodPost, Path: "/dns/handover/revert",
		Summary: "Take EasyIMS's DNS back from EasyDNS: BIND starts again and the resolver points at it. A deployment-history rollback to a version from before the handover does the same", Tags: tags, DefaultStatus: http.StatusAccepted},
		func(ctx context.Context, in *dnsConfirm) (*jobOut, error) {
			p, err := require(ctx, auth.PermConfigWrite)
			if err != nil {
				return nil, err
			}
			if !in.Body.Confirm {
				return nil, huma.Error422UnprocessableEntity("confirm must be true")
			}
			id, err := mgr.Revert(ctx, easydns.HandoverActor{ID: p.UserID, Name: p.Username, IP: clientIP(ctx)})
			if err != nil {
				s.auditWrite(ctx, audit.Entry{Action: "dns.revert", TargetType: "dns", Result: audit.ResultFailure, Error: err.Error()})
				return nil, dnsErr(err)
			}
			s.auditWrite(ctx, audit.Entry{Action: "dns.revert", TargetType: "dns", Details: map[string]any{"job_id": id}})
			out := &jobOut{}
			out.Body.JobID = id
			return out, nil
		})

	huma.Register(s.api, huma.Operation{OperationID: "getDNSBind", Method: http.MethodGet, Path: "/dns/bind",
		Summary: "EasyIMS's own BIND (local mode): whether it is the IMS's DNS, the state of named, and whether EasyDNS is linked so it can be retired", Tags: tags},
		func(ctx context.Context, _ *struct{}) (*struct{ Body DNSBind }, error) {
			if _, err := require(ctx, auth.PermConfigRead); err != nil {
				return nil, err
			}
			st, err := s.d.IMS.Load(ctx)
			if err != nil {
				return nil, s.internal(err)
			}
			site := st.Live()
			site.Normalize()
			b := DNSBind{Mode: ims.DNSMode(site), DNSMode: site.DNS.Mode, Managed: site.DNS.Mode == "bind" || site.DNS.Mode == "easydns", Unit: "named.service", Editor: "/config/dns"}
			if us, err := s.d.Agent.Units(ctx, []string{"named.service"}); err == nil && len(us) > 0 {
				b.ActiveState, b.SubState, b.UnitFileState = us[0].ActiveState, us[0].SubState, us[0].UnitFileState
			}
			if d, _ := s.d.CoreLink.DNS(); d != nil && d.EasyDNS != nil && d.EasyDNS.Owned && b.Mode == "local" {
				b.EasyDNSLinked = true
			}
			return &struct{ Body DNSBind }{Body: b}, nil
		})
}
