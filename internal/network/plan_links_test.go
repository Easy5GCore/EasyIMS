package network

import (
	"slices"
	"testing"
)

// Only links whose networkd files change are reconfigured; a firewall- or
// FRR-only change reconfigures none.
func TestLinksWithChangedFiles(t *testing.T) {
	files := []FileChange{
		{Name: FilePrefix + "ens19.network", Status: "changed"},
		{Name: FilePrefix + "eth0.network", Status: "unchanged"},
		{Name: FilePrefix + "vlan100.netdev", Status: "added"},
		{Name: FilePrefix + "dummy-old.network", Status: "removed"},
		{Name: "firewall.nft", Status: "changed"},
	}
	got := linksWithChangedFiles(files, []string{"dummy-pcscf", "ens19", "eth0", "vlan100"})
	if want := []string{"ens19", "vlan100"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	onlyFirewall := []FileChange{files[1], files[4]}
	if got := linksWithChangedFiles(onlyFirewall, []string{"eth0", "ens19"}); len(got) != 0 {
		t.Errorf("a firewall-only change reconfigures %v", got)
	}
}
