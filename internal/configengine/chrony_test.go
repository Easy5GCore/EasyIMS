package configengine

import (
	"context"
	"slices"
	"testing"
)

func defaultComponent(t *testing.T, name string) Component {
	t.Helper()
	for _, c := range DefaultComponents() {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("no %s component", name)
	return Component{}
}

// ubuntuChrony is /etc/chrony as Ubuntu's chrony package installs it, before
// the time settings page has written EasyIMS's own files, plus what EasyIMS
// leaves next to it (a validator stage, Ubuntu's parked pool file).
func ubuntuChrony() map[string]string {
	return map[string]string{
		"/etc/chrony/chrony.conf":                               "confdir /etc/chrony/conf.d\nsourcedir /etc/chrony/sources.d\nkeyfile /etc/chrony/chrony.keys\n",
		"/etc/chrony/chrony.keys":                               "#1 MD5 HEX:0123\n",
		"/etc/chrony/nts-bootstrap-ubuntu.crt":                  "-----BEGIN CERTIFICATE-----\n",
		"/etc/chrony/nts-bootstrap-staging-ubuntu.crt":          "-----BEGIN CERTIFICATE-----\n",
		"/etc/chrony/conf.d/README":                             "Files in this directory ending in .conf are read\n",
		"/etc/chrony/conf.d/ubuntu-nts.conf":                    "ntstrustedcerts /etc/chrony/nts-bootstrap-ubuntu.crt\n",
		"/etc/chrony/sources.d/README":                          "Files in this directory ending in .sources are read\n",
		"/etc/chrony/sources.d/ubuntu-ntp-pools.sources":        "pool 1.ntp.ubuntu.com iburst maxsources 1 nts prefer\n",
		"/etc/chrony/sources.d/old.sources.disabled-by-easyims": "pool ntp.example.org iburst\n",
		"/etc/chrony/.easyims-check-0a1b2c3d/chrony.conf":       "confdir /etc/chrony/.easyims-check-0a1b2c3d/conf.d\n",
	}
}

func listed(t *testing.T, e *Engine, c Component) []string {
	t.Helper()
	fs, err := e.listPaths(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, f := range fs {
		out = append(out, f.Path)
	}
	return out
}

// The chrony page lists chrony's own configuration (chrony.conf and the
// conf.d and sources.d files it reads) on a host where the time settings
// were never saved, not only EasyIMS's two files: before, it listed nothing
// there and said "No configuration files found".
func TestChronyListsTheHostsChronyFiles(t *testing.T) {
	c := defaultComponent(t, "chrony")
	ag := &memAgent{files: ubuntuChrony()}
	e := &Engine{agent: ag}

	want := []string{"/etc/chrony/chrony.conf", "/etc/chrony/conf.d/ubuntu-nts.conf", "/etc/chrony/sources.d/ubuntu-ntp-pools.sources"}
	if got := listed(t, e, c); !slices.Equal(got, want) {
		t.Fatalf("stock Ubuntu chrony: listed %q, want %q", got, want)
	}

	ag.set("/etc/chrony/conf.d/easyims.conf", "allow 10.0.0.0/8\n")
	ag.set("/etc/chrony/sources.d/easyims.sources", "server time.example.org iburst nts\n")
	want = []string{"/etc/chrony/chrony.conf", "/etc/chrony/conf.d/easyims.conf", "/etc/chrony/conf.d/ubuntu-nts.conf",
		"/etc/chrony/sources.d/easyims.sources", "/etc/chrony/sources.d/ubuntu-ntp-pools.sources"}
	if got := listed(t, e, c); !slices.Equal(got, want) {
		t.Fatalf("with the time settings saved: listed %q, want %q", got, want)
	}

	// Each listed file opens and saves (managed), and a new file chrony
	// would read can be added; the key file, certificates, READMEs, parked
	// files and validator stages are not the component's.
	for p, want := range map[string]bool{
		"/etc/chrony/chrony.conf":                               true,
		"/etc/chrony/conf.d/easyims.conf":                       true,
		"/etc/chrony/conf.d/site.conf":                          true,
		"/etc/chrony/sources.d/ubuntu-ntp-pools.sources":        true,
		"/etc/chrony/chrony.keys":                               false,
		"/etc/chrony/nts-bootstrap-ubuntu.crt":                  false,
		"/etc/chrony/conf.d/README":                             false,
		"/etc/chrony/sources.d/old.sources.disabled-by-easyims": false,
		"/etc/chrony/.easyims-check-0a1b2c3d/chrony.conf":       false,
		"/etc/chrony/conf.d/sub/x.conf":                         false,
		"/etc/chrony.conf":                                      false,
	} {
		if got, _ := e.managed(context.Background(), c, p); got != want {
			t.Errorf("managed(%s) = %v, want %v", p, got, want)
		}
	}

	// The validator gets paths relative to /etc/chrony, its Entry included.
	if c.Root != "/etc/chrony" || c.Entry != "chrony.conf" || e.rel(c, "/etc/chrony/conf.d/easyims.conf") != "conf.d/easyims.conf" {
		t.Fatalf("root %q, entry %q, rel %q", c.Root, c.Entry, e.rel(c, "/etc/chrony/conf.d/easyims.conf"))
	}
}

// A component without Include manages every file under its Root, as before.
func TestIncludeEmptyManagesTheWholeRoot(t *testing.T) {
	c := defaultComponent(t, "dns")
	e := &Engine{agent: &memAgent{files: map[string]string{"/etc/bind/named.conf": "", "/etc/bind/rndc.key": "", "/etc/bind/zones/db.ims": ""}}}
	want := []string{"/etc/bind/named.conf", "/etc/bind/rndc.key", "/etc/bind/zones/db.ims"}
	if got := listed(t, e, c); !slices.Equal(got, want) {
		t.Fatalf("listed %q, want %q", got, want)
	}
}
