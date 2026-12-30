package mmtelnode

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/Easy5GCore/EasyCore-HA/hostjob"
	"github.com/Easy5GCore/EasyCore-MMTel/daemon"
)

// The module version in go.mod (what the API links and renders) and the pin
// install-mmtel.sh builds are one tag, and the tag's minor is the schema.
func TestPinMatchesTheLinkedModule(t *testing.T) {
	gomod, err := os.ReadFile("../../go.mod")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^\s*github\.com/Easy5GCore/EasyCore-MMTel (v\S+)`).FindSubmatch(gomod)
	if m == nil {
		t.Fatal("go.mod does not require github.com/Easy5GCore/EasyCore-MMTel")
	}
	env := Env{InstallerDir: "../../packaging/mmtel"}
	pin := env.Pinned()
	if pin.Tag != string(m[1]) {
		t.Errorf("go.mod requires EasyCore-MMTel %s but packaging/mmtel/source.env pins %s: bump both together", m[1], pin.Tag)
	}
	if !TagRe.MatchString(pin.Tag) {
		t.Fatalf("SOURCE_TAG %q is not a vX.Y.Z tag", pin.Tag)
	}
	if minor := TagSchema(pin.Tag); minor != daemon.Schema {
		t.Errorf("SOURCE_TAG %s reads schema %d but the linked daemon.Schema is %d", pin.Tag, minor, daemon.Schema)
	}
	if pin.Schema != daemon.Schema {
		t.Errorf("the pinned schema %d is not daemon.Schema %d", pin.Schema, daemon.Schema)
	}
	if !CommitRe.MatchString(pin.Commit) {
		t.Errorf("SOURCE_REF %q is not a 40-hex commit", pin.Commit)
	}
	if !strings.HasPrefix(pin.Repo, "https://github.com/Easy5GCore/EasyCore-MMTel") {
		t.Errorf("SOURCE_REPO %q", pin.Repo)
	}
	src, _ := os.ReadFile(filepath.Join(env.InstallerDir, "source.env"))
	for _, k := range []string{"GO_VERSION=", "GO_SHA256="} {
		if !strings.Contains(string(src), "\n"+k) {
			t.Errorf("source.env has no %s", k)
		}
	}
	if !regexp.MustCompile(`(?m)^GO_SHA256=[0-9a-f]{64}$`).Match(src) {
		t.Error("GO_SHA256 is not a sha256")
	}
}

func TestParseTags(t *testing.T) {
	c := func(n int) string { return strings.Repeat(strconv.Itoa(n), 40) }
	out := strings.Join([]string{
		c(1) + "\trefs/tags/v0.1.0",
		c(2) + "\trefs/tags/v0.1.2",
		c(3) + "\trefs/tags/v0.1.2^{}", // an annotated tag: this is the commit
		c(4) + "\trefs/tags/v0.2.0",
		c(5) + "\trefs/tags/v0.2.0-rc1",
		c(6) + "\trefs/tags/v1.0",
		c(7) + "\trefs/tags/latest",
		c(8) + "\trefs/heads/main",
		"short\trefs/tags/v0.9.9",
	}, "\n")
	got := ParseTags([]byte(out), 1)
	var s []string
	for _, x := range got {
		s = append(s, x.Tag+" "+x.Commit[:1]+" "+strconv.Itoa(x.Schema)+" "+strconv.FormatBool(x.Compatible))
	}
	want := "v0.2.0 4 2 false|v0.1.2 3 1 true|v0.1.0 1 1 true"
	if strings.Join(s, "|") != want {
		t.Errorf("%s\nwant %s", strings.Join(s, "|"), want)
	}
}

func TestParseVersionLine(t *testing.T) {
	r, n, ok := ParseVersionLine("easyims-mmtel v0.1.0 d207618afb896541f46357e1c826bcde2ab3f9f0 schema 1")
	if !ok || r.Version != "v0.1.0" || r.Commit != "d207618afb896541f46357e1c826bcde2ab3f9f0" || n != 1 {
		t.Errorf("%v %d %v", r, n, ok)
	}
	if _, _, ok := ParseVersionLine("easyims-mmtel dev unknown"); ok {
		t.Error("a short line parsed")
	}
}

func TestUpgradeArgsValidate(t *testing.T) {
	good := UpgradeArgs{Ref: "v0.1.1", ExpectedCommit: strings.Repeat("a", 40)}
	if err := good.Validate(); err != nil {
		t.Error(err)
	}
	for _, bad := range []UpgradeArgs{{Ref: "main", ExpectedCommit: good.ExpectedCommit}, {Ref: "v0.1", ExpectedCommit: good.ExpectedCommit},
		{Ref: "v0.1.1", ExpectedCommit: "abc"}, {Ref: "v0.1.1; rm", ExpectedCommit: good.ExpectedCommit}} {
		if bad.Validate() == nil {
			t.Errorf("%+v passed", bad)
		}
	}
}

// Both kinds run detached, in their own unit: inside the agent's sandbox GNU
// tar cannot unpack the Go toolchain (openat2 answers ENOSYS there).
func TestKindsRunDetached(t *testing.T) {
	reg := hostjob.NewRegistry()
	if err := (Env{}).Register(reg); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{KindUpgrade, KindRollback} {
		k, err := reg.Get(name)
		if err != nil {
			t.Fatal(err)
		}
		if !k.Detach {
			t.Errorf("%s is not detached", name)
		}
	}
}
