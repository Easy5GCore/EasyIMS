package network

import (
	"strings"
	"testing"
)

// Moving the P-CSCF and media to another address closes their rules on
// the old address and opens them on the new one; the rendered ruleset
// follows. Restoring the previous snapshot loads the old ruleset exactly.
func TestServiceAddressChangeAndRestore(t *testing.T) {
	m, before, auto := fwFixture()
	after := make([]Binding, len(before))
	copy(after, before)
	for i := range after {
		if after[i].UsedBy != "The EasyIMS web UI" && after[i].From != FromLocal {
			after[i].Address = "172.16.0.221"
		}
	}
	ch := DiffServiceRules(m.Firewall, before, after)
	var opened, closed int
	for _, c := range ch {
		switch {
		case c.Change == "open" && c.Address == "172.16.0.221":
			opened++
		case c.Change == "close" && c.Address == "172.16.0.220":
			closed++
		default:
			t.Errorf("unexpected change %+v", c)
		}
		if c.Service == "The EasyIMS web UI" || c.Service == "The I-CSCF" {
			t.Errorf("unchanged or local service changed: %+v", c)
		}
	}
	if opened != 5 || closed != 5 {
		t.Errorf("opened %d, closed %d; want 5 and 5: %+v", opened, closed, ch)
	}
	old, nw := RenderFirewall(m, before, auto), RenderFirewall(m, after, auto)
	if !strings.Contains(nw, `ip daddr 172.16.0.221 ip saddr @ue_v4 udp dport 5060 accept`) || strings.Contains(nw, `ip daddr 172.16.0.220 ip saddr @ue_v4 udp dport 5060`) {
		t.Error("the new ruleset doesn't follow the P-CSCF")
	}

	req := restoreRequest(m, FirewallState{Managed: true, Ruleset: old, Active: true})
	if req.Firewall == nil || *req.Firewall != old {
		t.Fatal("the restore doesn't load the previous ruleset")
	}
	files := Render(m)
	if len(req.Files) != len(files) || len(req.Delete) != 0 || len(req.Reconfigure) != 0 {
		t.Errorf("the restore must leave the interfaces as they are: %+v", req)
	}
	if len(DiffServiceRules(m.Firewall, before, before)) != 0 {
		t.Error("no change must change no rule")
	}
}
