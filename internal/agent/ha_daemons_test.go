package agent

import (
	"errors"
	"slices"
	"testing"
)

// A freshly joined node b runs FRR with the package's daemons file (ospfd=no):
// the role's frr.conf needs ospfd, so ApplyFRR must write the daemons file and
// restart FRR. A node whose daemons already run what the role needs (any
// node a deployment configured, the active one included) keeps its file and
// is only reloaded; a daemon the role does not need is never turned off.
func TestMissingDaemons(t *testing.T) {
	pkg := "zebra=yes\nbgpd=no\nospfd=no\nbfdd=no\n#ospfd=yes\nospfd_options=\"  -A 127.0.0.1\"\n"
	want := "bgpd=no\nospfd=yes\nbfdd=no\n"
	if got := missingDaemons(pkg, want); !slices.Equal(got, []string{"ospfd"}) {
		t.Fatalf("fresh node b: missing %q, want [ospfd]", got)
	}
	deployed := "bgpd=yes\nospfd=yes\nbfdd=yes\n"
	if got := missingDaemons(deployed, want); len(got) != 0 {
		t.Fatalf("deployed node: missing %q, want none (no FRR restart)", got)
	}
	if got := missingDaemons("", "ospfd=yes\nbfdd = yes\n"); !slices.Equal(got, []string{"bfdd", "ospfd"}) {
		t.Fatalf("no daemons file: missing %q", got)
	}
	if got := missingDaemons(pkg, ""); len(got) != 0 {
		t.Fatalf("nothing wanted: missing %q", got)
	}
}

// The reconcile applies the role every 5 s; ApplyFRR reloaded FRR each time
// (three frr-reload.py runs, about 15 % of a CPU on the throwaway pair). It
// skips the reload only when frr.conf already holds the conf, FRR runs and
// no daemon the conf needs is off (and then only if the running
// configuration matches the file).
func TestFRRUpToDate(t *testing.T) {
	conf := "router ospf\n ospf router-id 192.0.2.1\n"
	if !frrUpToDate([]byte(conf), nil, conf, true, false) {
		t.Fatal("same file, FRR running: must be up to date")
	}
	for name, ok := range map[string]bool{
		"file differs": frrUpToDate([]byte(conf+"!\n"), nil, conf, true, false),
		"file missing": frrUpToDate(nil, errors.New("no file"), conf, true, false),
		"FRR stopped":  frrUpToDate([]byte(conf), nil, conf, false, false),
		"daemon off":   frrUpToDate([]byte(conf), nil, conf, true, true),
	} {
		if ok {
			t.Errorf("%s: reported up to date", name)
		}
	}
}
