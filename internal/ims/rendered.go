package ims

import (
	"context"
	"fmt"
	"slices"
	"sort"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/configengine"
	"github.com/paulmataruso/easyims/internal/network"
)

// Rendered-file states: how the live file stands against the rendering of
// the plan in force.
const (
	// RenderedInSync: the live file is what the plan renders.
	RenderedInSync = "in_sync"
	// RenderedHandEdited: the live file holds a hand edit; the next
	// deployment keeps it (or merges it into the new rendering).
	RenderedHandEdited = "hand_edited"
	// RenderedConflict: a hand edit and the rendering changed the same
	// lines; a deployment refuses until the file is fixed.
	RenderedConflict = "conflict"
	// RenderedPending: the rendering differs from the live file and no
	// hand edit explains it (the next deployment writes it).
	RenderedPending = "render_pending"
	// RenderedMissing: the file is rendered but not on the host.
	RenderedMissing = "missing"
	// RenderedRemoved: the file is on the host but no longer rendered.
	RenderedRemoved = "removed"
)

// RenderedFile is one file the plan in force renders, read only. Secret
// values are replaced by placeholders in both texts.
type RenderedFile struct {
	Path      string `json:"path" example:"/etc/kamailio_pcscf/kamailio.cfg"`
	Component string `json:"component,omitempty" required:"false" doc:"The configuration-engine component the file belongs to (empty: a host file the engine does not manage)" example:"pcscf"`
	Kind      string `json:"kind" enum:"ims,network" doc:"ims: a service or host file of the plan; network: a file of the host network (networkd, firewall, FRR, sysctl)"`
	Language  string `json:"language" example:"kamailio"`
	State     string `json:"state" enum:"in_sync,hand_edited,conflict,render_pending,missing,removed" doc:"The live file against the rendering"`
	// Drift is true for every state but in_sync.
	Drift          bool     `json:"drift"`
	RenderedSHA256 string   `json:"rendered_sha256" doc:"sha256 of the rendering as masked here"`
	LiveSHA256     string   `json:"live_sha256" required:"false" doc:"sha256 of the live file as masked here (empty: absent)"`
	LiveExists     bool     `json:"live_exists"`
	Size           int      `json:"size" doc:"Bytes of the rendering"`
	Rendered       *string  `json:"rendered,omitempty" required:"false" doc:"The rendering (secrets masked); absent with hashes_only"`
	Live           *string  `json:"live,omitempty" required:"false" doc:"The live file (secrets masked); absent with hashes_only"`
	Conflicts      []string `json:"conflicts,omitempty" required:"false"`
	Notes          []string `json:"notes,omitempty" required:"false"`
	// Edit says how the file can be changed: the draft of its component
	// ("component_draft", Advanced mode), the plan ("plan": change the
	// settings and deploy) or not at all by hand ("read_only").
	Edit string `json:"edit" enum:"component_draft,plan,read_only" doc:"How an admin changes this file"`
}

// RenderedView is the plan in force as files.
type RenderedView struct {
	// Deployed is false before the first deployment: there is no plan in
	// force and no files.
	Deployed bool           `json:"deployed"`
	Files    []RenderedFile `json:"files"`
}

// Rendered renders the plan in force (the applied site; nothing is
// written) and sets each file against the live one. netFiles are the host
// network files (networkd, firewall, FRR, sysctl) as the network service
// previews them for its current model; they are added as kind "network".
func (p *Provisioner) Rendered(ctx context.Context, netFiles []network.FileChange, content bool) (*RenderedView, error) {
	st, err := p.Load(ctx)
	if err != nil {
		return nil, err
	}
	return p.renderedFrom(ctx, st, netFiles, content)
}

// renderedFrom is Rendered for a loaded state.
func (p *Provisioner) renderedFrom(ctx context.Context, st State, netFiles []network.FileChange, content bool) (*RenderedView, error) {
	out := &RenderedView{Files: []RenderedFile{}}
	if !st.Deployed {
		return out, nil
	}
	out.Deployed = true
	s := st.Live()
	s.Normalize()
	files, err := p.renderAll(ctx, s)
	if err != nil {
		return nil, err
	}
	// A hand edit that is kept or merged is in f.Content; the rendering
	// itself is f.rendered (set by mergeEdits).
	edits, err := p.mergeEdits(ctx, files, map[string]bool{}, false)
	if err != nil {
		return nil, err
	}
	stale, err := p.staleZoneFiles(ctx, files)
	if err != nil {
		return nil, err
	}
	files = append(files, stale...)
	for _, f := range files {
		pf := PreviewFile{Path: f.Path, Component: f.Component, Language: languageOf(f.Path), Modified: f.Content}
		if f.rendered != "" {
			pf.Modified = f.rendered
		}
		live, err := p.agent.ReadFile(ctx, f.Path)
		if err != nil && !agentapi.IsCode(err, "not_found") {
			return nil, fmt.Errorf("%s: %w", f.Path, err)
		}
		exists := err == nil && live != nil && live.Exists
		if f.Delete {
			if !exists {
				continue
			}
			pf.Status, pf.Modified = "delete", ""
		} else if !exists {
			pf.Status = "new"
		} else {
			masked, _ := configengine.Mask(f.Component, f.Path, live.Content)
			pf.Original = masked
			pf.Status = "changed"
			if masked == f.Content {
				pf.Status = "unchanged"
			}
			if e, ok := edits[f.Path]; ok {
				pf.Edits, pf.Conflicts = e.status, e.conflicts
				if e.status == "conflict" {
					pf.Status = "conflict"
				}
			}
		}
		if exists && f.Delete {
			pf.Original, _ = configengine.Mask(f.Component, f.Path, live.Content)
		}
		out.Files = append(out.Files, renderedFileOf(pf, "ims", content))
	}
	for _, nf := range netFiles {
		pf := PreviewFile{Path: nf.Path, Language: languageOf(nf.Path), Original: nf.Before, Modified: nf.After}
		switch nf.Status {
		case "added":
			pf.Status = "new"
		case "removed":
			pf.Status = "delete"
		case "unchanged":
			pf.Status = "unchanged"
		default:
			pf.Status = "changed"
		}
		rf := renderedFileOf(pf, "network", content)
		if nf.Name != "" {
			rf.Notes = append(rf.Notes, "network file: "+nf.Name)
		}
		out.Files = append(out.Files, rf)
	}
	sort.Slice(out.Files, func(i, j int) bool { return out.Files[i].Path < out.Files[j].Path })
	return out, nil
}

// renderedFileOf builds the view of one compared file (Original is the
// masked live text, Modified the rendering).
func renderedFileOf(pf PreviewFile, kind string, content bool) RenderedFile {
	comp := pf.Component
	rendered, _ := configengine.Mask(comp, pf.Path, pf.Modified)
	rf := RenderedFile{Path: pf.Path, Component: comp, Kind: kind, Language: pf.Language, Conflicts: pf.Conflicts}
	rf.RenderedSHA256, rf.Size = shaOf(rendered), len(pf.Modified)
	rf.LiveExists = pf.Status != "new"
	if rf.LiveExists {
		rf.LiveSHA256 = shaOf(pf.Original)
	}
	rf.State = renderedState(pf)
	rf.Drift = rf.State != RenderedInSync
	switch {
	case comp != "" && slices.Contains(Components, comp):
		rf.Edit = "component_draft"
	case kind == "network":
		rf.Edit = "plan"
	default:
		rf.Edit = "read_only"
	}
	if content {
		live := pf.Original
		rf.Rendered, rf.Live = &rendered, &live
	}
	return rf
}

// renderedState is the state of a previewed file: a kept or merged hand
// edit wins (hand_edited), as a deployment keeps it.
func renderedState(pf PreviewFile) string {
	switch {
	case pf.Status == "new":
		return RenderedMissing
	case pf.Status == "delete":
		return RenderedRemoved
	case pf.Status == "conflict" || pf.Edits == "conflict":
		return RenderedConflict
	case pf.Edits == "kept" || pf.Edits == "merged":
		return RenderedHandEdited
	case pf.Status == "unchanged":
		return RenderedInSync
	}
	return RenderedPending
}
