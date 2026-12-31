package network

import (
	"net/netip"
	"strings"
	"testing"
)

func pfx(ss ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(ss))
	for i, s := range ss {
		out[i] = netip.MustParsePrefix(s)
	}
	return out
}

func TestUnionPrefixes(t *testing.T) {
	a := pfx("10.45.0.0/24", "10.46.0.0/24")
	// Empty b returns a unchanged (so a render without core pools is identical).
	if got := unionPrefixes(a, nil); len(got) != 2 {
		t.Fatalf("union with nil b = %v", got)
	}
	// b merges, deduped, a first.
	got := unionPrefixes(a, pfx("10.46.0.0/24", "10.48.0.0/24"))
	want := pfx("10.45.0.0/24", "10.46.0.0/24", "10.48.0.0/24")
	if len(got) != len(want) {
		t.Fatalf("union = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("union[%d] = %v, want %v", i, got[i], want[i])
		}
	}
}

func TestImportEntriesCustomAppendsCorePools(t *testing.T) {
	ip := &ImportPolicy{Preset: ImportCustom, Accept: []string{"192.0.2.0/24 le 32", "10.47.0.0/24 le 32"}}
	core := pfx("10.47.0.0/24", "10.48.0.0/24") // 10.47 already in the accept list
	got := importEntries(ip, core, core, true)
	joined := strings.Join(got, "\n")
	if !strings.Contains(joined, "192.0.2.0/24 le 32") {
		t.Fatalf("custom lost the operator entry: %v", got)
	}
	if !strings.Contains(joined, "10.48.0.0/24 le 32") {
		t.Fatalf("custom did not accept the new core pool: %v", got)
	}
	if strings.Count(joined, "10.47.0.0/24") != 1 {
		t.Fatalf("core pool duplicated an existing accept entry: %v", got)
	}
}

func TestImportEntriesCorePoolsEmptyUnchanged(t *testing.T) {
	ip := &ImportPolicy{Preset: ImportCustom, Accept: []string{"192.0.2.0/24 le 32"}}
	got := importEntries(ip, nil, nil, true)
	if len(got) != 1 || got[0] != "192.0.2.0/24 le 32" {
		t.Fatalf("empty core pools changed custom output: %v", got)
	}
}

// RenderFRR: a custom-preset neighbour accepts the core's pools when
// FRRInput.CorePools is set, and the render is identical when it is empty.
func TestRenderFRRCorePools(t *testing.T) {
	fx := routingFixtures()
	m := fx["bgp-multihop-ibgp"] // a custom-preset import fixture

	base := RenderFRR(m, fixtureInput()).Conf
	in := fixtureInput()
	in.CorePools = pfx("10.48.0.0/24")
	withCore := RenderFRR(m, in).Conf

	if strings.Contains(base, "10.48.0.0/24") {
		t.Fatal("fixture unexpectedly already had the core pool")
	}
	if !strings.Contains(withCore, "permit 10.48.0.0/24 le 32") {
		t.Fatalf("custom import did not accept the core pool with CorePools set:\n%s", withCore)
	}

	// ue-pools preset also carries the core pool (via the unioned pool set).
	mu := fx["import-ue-pools"]
	inu := fixtureInput()
	inu.CorePools = pfx("10.48.0.0/24")
	if !strings.Contains(RenderFRR(mu, inu).Conf, "permit 10.48.0.0/24 le 32") {
		t.Fatal("ue-pools import did not carry the core pool")
	}
}
