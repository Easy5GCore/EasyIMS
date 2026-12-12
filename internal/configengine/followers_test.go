package configengine

import (
	"slices"
	"strings"
	"testing"
)

func pyhssComponent(t *testing.T) Component {
	t.Helper()
	for _, c := range DefaultComponents() {
		if c.Name == "pyhss" {
			return c
		}
	}
	t.Fatal("no pyhss component")
	return Component{}
}

// An Advanced-mode change of the HSS's default iFC restarts the S-CSCF
// after pyHSS, like an IMS deployment that changes it; other pyHSS files
// restart pyHSS only.
func TestDefaultIFCChangeRestartsTheSCSCF(t *testing.T) {
	c := pyhssComponent(t)

	got := c.withFollowers([]string{"/etc/pyhss/config.yaml"})
	if slices.Contains(got.Units, "kamailio-scscf.service") || got.Disruptive != c.Disruptive {
		t.Fatalf("config.yaml change: units %v, disruptive %q", got.Units, got.Disruptive)
	}

	got = c.withFollowers([]string{"/etc/pyhss/config.yaml", "/opt/pyhss/default_ifc.xml"})
	want := append(slices.Clone(c.Units), "kamailio-scscf.service")
	if !slices.Equal(got.Units, want) || got.Apply != "restart" {
		t.Fatalf("default iFC change: units %v (want %v), apply %s", got.Units, want, got.Apply)
	}
	if !strings.Contains(got.Disruptive, c.Disruptive) || !strings.Contains(got.Disruptive, "registers again") {
		t.Fatalf("default iFC change: disruptive %q", got.Disruptive)
	}
	// The component itself is unchanged.
	if slices.Contains(c.Units, "kamailio-scscf.service") {
		t.Fatal("withFollowers changed the component's own units")
	}
}

func TestFollowersOnceAndNotOwnUnits(t *testing.T) {
	c := Component{Name: "x", Units: []string{"a.service"}, Apply: "reload", Followers: []Follower{
		{Path: "/f1", Unit: "b.service", Why: "b reads f1."},
		{Path: "/f2", Unit: "b.service", Why: "b reads f2."},
		{Path: "/f2", Unit: "a.service", Why: "a is its own."},
	}}
	units, why := c.followers([]string{"/f1", "/f2"})
	if !slices.Equal(units, []string{"b.service"}) || why != "b reads f1. b reads f2." {
		t.Fatalf("followers: %v %q", units, why)
	}
	if got := c.withFollowers([]string{"/f1"}); got.Apply != "reload" || !slices.Equal(got.Units, []string{"a.service", "b.service"}) {
		t.Fatalf("withFollowers: %+v", got)
	}
	none := Component{Name: "y", Apply: "none", Followers: c.Followers}
	if got := none.withFollowers([]string{"/f1"}); got.Apply != "restart" || !slices.Equal(got.Units, []string{"b.service"}) {
		t.Fatalf("withFollowers of an apply-none component: %+v", got)
	}
}
