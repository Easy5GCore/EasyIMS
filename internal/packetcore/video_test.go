package packetcore

import (
	"strings"
	"testing"

	"github.com/paulmataruso/easyims/internal/ims"
)

// The sheet asks for the QCI 2 / 5QI 2 PCC rule unless video is blocked.
func TestVideoRuleRequirement(t *testing.T) {
	find := func(site ims.Site) *Requirement {
		site.PCSCF.IP = "192.0.2.10"
		site.Normalize()
		for _, r := range Sheet(DefaultProfile(), Inputs{Site: site, UEPools: []string{"10.45.0.0/16"}}) {
			if strings.Contains(r.Title, "QCI 2 / 5QI 2") {
				r := r
				return &r
			}
		}
		return nil
	}
	site := ims.Defaults()
	r := find(site)
	if r == nil {
		t.Fatal("no QCI 2 / 5QI 2 requirement")
	}
	if len(r.Snippets) != 1 || !strings.Contains(r.Snippets[0].Text, "QCI 2") {
		t.Errorf("snippets: %+v", r.Snippets)
	}
	site.Video = ims.Video{MaxKbps: 512}
	r = find(site)
	if r == nil || !strings.Contains(strings.Join(r.Notes, "\n"), "512 Kbps") {
		t.Errorf("the cap is not in the notes: %+v", r)
	}
	site.Video.Block = true
	if find(site) != nil {
		t.Error("blocked video still asks for a QCI 2 rule")
	}
}
