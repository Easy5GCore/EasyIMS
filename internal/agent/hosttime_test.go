package agent

import (
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/configengine"
)

// The chrony validator accepts exactly the files the chrony configuration
// component manages.
func TestChronyValidatorFilesMatchTheComponent(t *testing.T) {
	var c configengine.Component
	for _, x := range configengine.DefaultComponents() {
		if x.Name == "chrony" {
			c = x
		}
	}
	if c.Root != chronyDir || c.Validator != "chrony" {
		t.Fatalf("chrony component: root %q, validator %q", c.Root, c.Validator)
	}
	for _, rel := range []string{"chrony.conf", "conf.d/easyims.conf", "conf.d/ubuntu-nts.conf", "sources.d/easyims.sources",
		"sources.d/ubuntu-ntp-pools.sources", "chrony.keys", "conf.d/README", "nts-bootstrap-ubuntu.crt",
		"sources.d/x.sources.disabled-by-easyims", "conf.d/sub/x.conf", "other.conf"} {
		managed := false
		for _, p := range c.Include {
			if ok, _ := path.Match(p, rel); ok {
				managed = true
			}
		}
		if got := chronyFileRe.MatchString(rel); got != managed {
			t.Errorf("%s: validator accepts %v, component manages %v", rel, got, managed)
		}
	}
}

func writeTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for rel, c := range files {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func readFile(t *testing.T, p string) (string, bool) {
	t.Helper()
	b, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return "", false
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(b), true
}

// The staged copy chronyd checks has the draft's files in place, the
// removed ones gone and the live rest, and its chrony.conf reads the copy's
// conf.d and sources.d.
func TestStageChrony(t *testing.T) {
	dir, stage := t.TempDir(), filepath.Join(t.TempDir(), "stage")
	writeTree(t, dir, map[string]string{
		"chrony.conf":                        "confdir " + dir + "/conf.d\nsourcedir " + dir + "/sources.d\nmakestep 1 3\n",
		"conf.d/ubuntu-nts.conf":             "ntstrustedcerts x.crt\n",
		"sources.d/ubuntu-ntp-pools.sources": "pool 1.ntp.ubuntu.com iburst\n",
		"sources.d/easyims.sources":          "server old.example.org iburst\n",
	})
	entry, err := stageChrony(dir, stage, map[string]string{
		"chrony.conf":               "confdir " + dir + "/conf.d\nsourcedir " + dir + "/sources.d\nmakestep 1 -1\n",
		"conf.d/site.conf":          "allow 10.0.0.0/8\n",
		"sources.d/easyims.sources": "server new.example.org iburst\n",
	}, []string{"sources.d/ubuntu-ntp-pools.sources"})
	if err != nil {
		t.Fatal(err)
	}
	if entry != filepath.Join(stage, "chrony.conf") {
		t.Fatalf("entry %s", entry)
	}
	for rel, want := range map[string]string{
		"chrony.conf":               "confdir " + stage + "/conf.d\nsourcedir " + stage + "/sources.d\nmakestep 1 -1\n",
		"conf.d/ubuntu-nts.conf":    "ntstrustedcerts x.crt\n",
		"conf.d/site.conf":          "allow 10.0.0.0/8\n",
		"sources.d/easyims.sources": "server new.example.org iburst\n",
	} {
		if got, ok := readFile(t, filepath.Join(stage, rel)); !ok || got != want {
			t.Errorf("staged %s = %q (exists %v), want %q", rel, got, ok, want)
		}
	}
	if _, ok := readFile(t, filepath.Join(stage, "sources.d/ubuntu-ntp-pools.sources")); ok {
		t.Error("a removed file was staged")
	}
	if got, _ := readFile(t, filepath.Join(dir, "sources.d/easyims.sources")); got != "server old.example.org iburst\n" {
		t.Errorf("the live file changed: %q", got)
	}
}

func TestChronyErrAt(t *testing.T) {
	for msg, want := range map[string]struct {
		file string
		line int
	}{
		"chrony rejects the configuration: Fatal error : Invalid directive at line 3 in file /etc/chrony/conf.d/site.conf":     {"conf.d/site.conf", 3},
		"chrony rejects the configuration: Could not parse server directive at line 1 in file /etc/chrony/sources.d/a.sources": {"sources.d/a.sources", 1},
		"chrony rejects the configuration: Fatal error : Could not open configuration file":                                    {"chrony.conf", 0},
	} {
		file, line := chronyErrAt(msg)
		if file != want.file || line != want.line {
			t.Errorf("%q: %s:%d, want %s:%d", msg, file, line, want.file, want.line)
		}
	}
}

// What the validator refuses before chronyd runs: a file that isn't one of
// chrony's, chrony.conf's removal, and a time settings file with lines the
// time settings page doesn't write.
func TestValidateChronyRequestRefusals(t *testing.T) {
	ctx := context.Background()
	for _, req := range []agentapi.ValidateRequest{
		{Overlay: map[string]string{"chrony.keys": "1 SHA256 HEX:00\n"}},
		{Remove: []string{"nts-bootstrap-ubuntu.crt"}},
	} {
		if _, err := validateChronyRequest(ctx, chronyDir, req); !errors.Is(err, errInvalid) {
			t.Errorf("%+v: got %v, want invalid", req, err)
		}
	}
	if _, err := validateChronyRequest(ctx, "/etc/bind", agentapi.ValidateRequest{}); !errors.Is(err, errInvalid) {
		t.Errorf("another root: got %v", err)
	}
	for want, req := range map[string]agentapi.ValidateRequest{
		"chrony.conf":         {Remove: []string{"chrony.conf"}},
		"conf.d/easyims.conf": {Overlay: map[string]string{"conf.d/easyims.conf": "makestep 1 3\n"}},
	} {
		resp, err := validateChronyRequest(ctx, chronyDir, req)
		if err != nil {
			t.Fatal(err)
		}
		if resp.OK || len(resp.Issues) != 1 || resp.Issues[0].File != want {
			t.Errorf("%+v: %+v", req, resp)
		}
		if want == "conf.d/easyims.conf" && !strings.Contains(resp.Output, "time settings page") {
			t.Errorf("the refusal doesn't say why: %s", resp.Output)
		}
	}
}

func TestCheckTimeSet(t *testing.T) {
	ok := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC).Unix()
	cases := []struct {
		name   string
		unix   int64
		synced bool
		bad    bool
	}{
		{"in range, not synced", ok, false, false},
		{"synced clock is not set by hand", ok, true, true},
		{"before the range", time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC).Unix(), false, true},
		{"zero", 0, false, true},
		{"negative", -1, false, true},
		{"at the upper bound", manualTimeMax.Unix(), false, true},
		{"just below the upper bound", manualTimeMax.Unix() - 1, false, false},
		{"far future", 1 << 40, false, true},
	}
	for _, c := range cases {
		err := checkTimeSet(agentapi.TimeSetRequest{Unix: c.unix}, c.synced)
		if (err != nil) != c.bad {
			t.Errorf("%s: err = %v, want bad = %v", c.name, err, c.bad)
		}
		var be badReq
		if err != nil && !errors.As(err, &be) {
			t.Errorf("%s: %v is not a badReq (would be a 500)", c.name, err)
		}
	}
}
