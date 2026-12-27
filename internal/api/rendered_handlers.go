package api

import (
	"context"
	"net/http"
	"sort"

	"github.com/danielgtaylor/huma/v2"

	"github.com/paulmataruso/easyims/internal/auth"
	"github.com/paulmataruso/easyims/internal/ims"
	"github.com/paulmataruso/easyims/internal/network"
	"github.com/paulmataruso/easyims/internal/osnode"
)

// ConfigOverride is one thing an admin added on top of the plan's own
// rendering (Advanced mode and hand edits), read only here: the change goes
// through the operations in edit_via, which keep the draft, review and
// deploy flow (hand edits always win, drafts rebase, deploys merge).
type ConfigOverride struct {
	Kind        string   `json:"kind" enum:"component_draft,hand_edit,sysctl,routing_advanced" doc:"component_draft: an open Advanced-mode draft of a component; hand_edit: a live file edited by hand (a deployment keeps it); sysctl: the operator's kernel parameters; routing_advanced: the extra FRR lines of the network model"`
	Target      string   `json:"target" doc:"The component, file or setting the override is on"`
	Files       []string `json:"files,omitempty" required:"false"`
	Summary     string   `json:"summary"`
	Stale       bool     `json:"stale,omitempty" required:"false" doc:"A draft file was made against an older live file and rebased onto it"`
	EditVia     []string `json:"edit_via" doc:"Operation ids that create, change or delete this override"`
	ReadOnly    bool     `json:"read_only" doc:"True: this node cannot change it through the API at all"`
	ReadOnlyWhy string   `json:"read_only_why,omitempty" required:"false"`
}

// hostNetworkFiles previews the host network files of the network model in
// force (nothing is applied); none when the network service is not there.
func (s *Server) hostNetworkFiles(ctx context.Context) ([]network.FileChange, *network.Model) {
	if s.d.Network == nil {
		return nil, nil
	}
	m, err := s.d.Network.Current(ctx)
	if err != nil {
		return nil, nil
	}
	p, err := s.d.Network.Preview(ctx, m, adminOf(ctx))
	if err != nil || p == nil {
		return nil, &m
	}
	return p.Files, &m
}

// renderedIMS is the provisioner that renders the plan in force: the node's
// own, or on a standby the read-only one over the replica (Deps.StandbyIMS).
// Nil when there is none.
func (s *Server) renderedIMS(ctx context.Context) *ims.Provisioner {
	if s.d.IMS != nil {
		return s.d.IMS
	}
	if s.standby && s.d.StandbyIMS != nil {
		p, err := s.d.StandbyIMS(ctx)
		if err != nil {
			s.d.Log.Warn("standby provisioner", "err", err)
			return nil
		}
		return p
	}
	return nil
}

func (s *Server) registerRendered() {
	tags := []string{"config"}

	type listIn struct {
		HashesOnly bool `query:"hashes_only" doc:"Leave out the rendered and live texts: hashes and states only"`
	}
	huma.Register(s.api, huma.Operation{OperationID: "listRenderedFiles", Method: http.MethodGet, Path: "/config/rendered", Tags: tags,
		Summary: "Every file the plan in force renders, read only, against the live file",
		Description: "Renders the plan in force (the site last deployed; nothing is written) and sets each file against the live one: content (secrets masked), " +
			"sha256 of both, and the state (in_sync, hand_edited, conflict, render_pending, missing, removed). A hand edit that a deployment keeps or merges " +
			"is hand_edited; the rendering shown is EasyIMS's own, before any merge. It includes the host network files (networkd, firewall, FRR, sysctl). " +
			"Works on a standby with the owner token. Needs config.read."},
		func(ctx context.Context, in *listIn) (*struct{ Body ims.RenderedView }, error) {
			if _, err := require(ctx, auth.PermConfigRead); err != nil {
				return nil, err
			}
			prov := s.renderedIMS(ctx)
			if prov == nil {
				return nil, huma.Error503ServiceUnavailable("the IMS provisioner is not running")
			}
			nf, _ := s.hostNetworkFiles(ctx)
			v, err := prov.Rendered(ctx, nf, !in.HashesOnly)
			if err != nil {
				return nil, s.imsErr(err)
			}
			return &struct{ Body ims.RenderedView }{Body: *v}, nil
		})

	type fileIn struct {
		Path string `query:"path" required:"true" doc:"Absolute path of a rendered file"`
	}
	huma.Register(s.api, huma.Operation{OperationID: "getRenderedFile", Method: http.MethodGet, Path: "/config/rendered/file", Tags: tags,
		Summary:     "One rendered file with its text and the live text",
		Description: "404 when the plan in force does not render that path. Works on a standby with the owner token. Needs config.read."},
		func(ctx context.Context, in *fileIn) (*struct{ Body ims.RenderedFile }, error) {
			if _, err := require(ctx, auth.PermConfigRead); err != nil {
				return nil, err
			}
			prov := s.renderedIMS(ctx)
			if prov == nil {
				return nil, huma.Error503ServiceUnavailable("the IMS provisioner is not running")
			}
			nf, _ := s.hostNetworkFiles(ctx)
			v, err := prov.Rendered(ctx, nf, true)
			if err != nil {
				return nil, s.imsErr(err)
			}
			for _, f := range v.Files {
				if f.Path == in.Path {
					return &struct{ Body ims.RenderedFile }{Body: f}, nil
				}
			}
			return nil, huma.Error404NotFound("the plan in force does not render " + in.Path)
		})

	huma.Register(s.api, huma.Operation{OperationID: "listConfigOverrides", Method: http.MethodGet, Path: "/config/overrides", Tags: tags,
		Summary: "What an admin added on top of the rendering: Advanced drafts, hand edits, sysctl, extra FRR lines",
		Description: "Read only. Each entry names the operations that create, change or delete it (the existing draft, review and deploy flow; " +
			"nothing here bypasses it). Works on a standby with the owner token (open drafts are the active node's, so they are absent there). Needs config.read."},
		func(ctx context.Context, _ *struct{}) (*struct{ Body []ConfigOverride }, error) {
			if _, err := require(ctx, auth.PermConfigRead); err != nil {
				return nil, err
			}
			out := []ConfigOverride{}
			if !s.standby && s.d.Config2 != nil {
				for _, c := range s.d.Config2.Components() {
					d, err := s.d.Config2.GetDraft(ctx, c.Name)
					if err != nil || d == nil || len(d.Files) == 0 {
						continue
					}
					o := ConfigOverride{Kind: "component_draft", Target: c.Name, Summary: c.Name + ": an open draft",
						EditVia: []string{"putDraftFile", "changeSettings", "discardDraft", "reviewDraft", "applyDraft"}}
					for p, f := range d.Files {
						o.Files = append(o.Files, p)
						o.Stale = o.Stale || f.Rebased
					}
					sort.Strings(o.Files)
					out = append(out, o)
				}
			}
			if prov := s.renderedIMS(ctx); prov != nil {
				if v, err := prov.Rendered(ctx, nil, false); err == nil {
					for _, f := range v.Files {
						if f.State == ims.RenderedHandEdited || f.State == ims.RenderedConflict {
							o := ConfigOverride{Kind: "hand_edit", Target: f.Path, Files: []string{f.Path},
								Summary: "The live file holds a hand edit (" + f.State + "); a deployment keeps it"}
							if f.Edit == "component_draft" {
								o.EditVia = []string{"putDraftFile", "applyDraft"}
							} else {
								o.ReadOnly, o.ReadOnlyWhy = true, "a host file: it is rendered from the plan; change the plan or the Advanced snippet"
								o.EditVia = []string{}
							}
							out = append(out, o)
						}
					}
				}
			}
			if s.d.OSNode != nil {
				var a osnode.SysctlArgs
				if _, err := s.d.OSNode.Env.Load("sysctl", &a); err == nil && len(a.Values) > 0 {
					keys := make([]string, 0, len(a.Values))
					for k := range a.Values {
						keys = append(keys, k)
					}
					sort.Strings(keys)
					out = append(out, ConfigOverride{Kind: "sysctl", Target: "sysctl", Summary: "Kernel parameters: " + joinMax(keys, 8),
						EditVia: []string{"putSysctl"}})
				}
			}
			if s.d.Network != nil {
				if m, err := s.d.Network.Current(ctx); err == nil && m.Routing != nil && m.Routing.Advanced != "" {
					out = append(out, ConfigOverride{Kind: "routing_advanced", Target: "network.routing.advanced",
						Summary: "Extra FRR lines appended last", EditVia: []string{"previewNetwork", "applyNetwork"}})
				}
			}
			return &struct{ Body []ConfigOverride }{Body: out}, nil
		})
}

func joinMax(s []string, n int) string {
	if len(s) > n {
		s = append(append([]string{}, s[:n]...), "...")
	}
	r := ""
	for i, x := range s {
		if i > 0 {
			r += ", "
		}
		r += x
	}
	return r
}
