package ims

import (
	"context"
	"testing"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/network"
)

// liveFileAgent answers reads from its files (absent: Exists false).
type liveFileAgent struct{ *fakeFileAgent }

func (a liveFileAgent) ReadFile(_ context.Context, p string) (*agentapi.FileInfo, error) {
	c, ok := a.files[p]
	return &agentapi.FileInfo{Path: p, Exists: ok, Content: c}, nil
}

func (a liveFileAgent) ListFiles(context.Context, string) ([]agentapi.FileInfo, error) {
	return nil, nil
}

func TestRenderedStates(t *testing.T) {
	s := testSite()
	st := State{Site: s, Applied: &s, Deployed: true}
	f := &fakeFileAgent{files: map[string]string{"/etc/hosts": "127.0.0.1 localhost\n"}}
	p := &Provisioner{agent: liveFileAgent{f}}

	// Nothing deployed: no files.
	v, err := p.renderedFrom(context.Background(), State{Site: s}, nil, true)
	if err != nil || v.Deployed || len(v.Files) != 0 {
		t.Fatalf("undeployed: %+v %v", v, err)
	}

	net := []network.FileChange{{Name: "firewall", Path: "/etc/easyims.nft", Status: "added", After: "table inet x {}\n"}}
	v, err = p.renderedFrom(context.Background(), st, net, true)
	if err != nil || !v.Deployed || len(v.Files) < 5 {
		t.Fatalf("rendered: %+v %v", v, err)
	}
	live := map[string]string{}
	sawNet := false
	for _, x := range v.Files {
		if x.Kind == "network" {
			sawNet = true
			if x.State != RenderedMissing || x.Edit != "plan" {
				t.Errorf("%s: %+v", x.Path, x)
			}
			continue
		}
		if x.Path == "/etc/hosts" {
			live[x.Path] = *x.Rendered
			continue
		}
		if x.State != RenderedMissing || x.RenderedSHA256 == "" || x.Rendered == nil || x.LiveExists {
			t.Fatalf("%s: %+v", x.Path, x)
		}
		live[x.Path] = *x.Rendered
	}
	if !sawNet {
		t.Fatal("no network file")
	}

	// The live files equal the rendering: in sync.
	f.files = live
	v, err = p.renderedFrom(context.Background(), st, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range v.Files {
		if x.Rendered != nil || x.Live != nil {
			t.Errorf("%s: content=false still returned text", x.Path)
		}
		if x.State != RenderedInSync {
			t.Errorf("%s: %s, want in_sync", x.Path, x.State)
		}
	}
}

func TestRenderedState(t *testing.T) {
	for _, c := range []struct {
		pf   PreviewFile
		want string
	}{
		{PreviewFile{Status: "new"}, RenderedMissing},
		{PreviewFile{Status: "delete"}, RenderedRemoved},
		{PreviewFile{Status: "unchanged"}, RenderedInSync},
		{PreviewFile{Status: "unchanged", Edits: "kept"}, RenderedHandEdited},
		{PreviewFile{Status: "changed", Edits: "merged"}, RenderedHandEdited},
		{PreviewFile{Status: "conflict", Edits: "conflict"}, RenderedConflict},
		{PreviewFile{Status: "changed", Edits: "overwrite"}, RenderedPending},
		{PreviewFile{Status: "changed"}, RenderedPending},
	} {
		if got := renderedState(c.pf); got != c.want {
			t.Errorf("%+v: %s, want %s", c.pf, got, c.want)
		}
	}
}
