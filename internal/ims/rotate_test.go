package ims

import (
	"context"
	"crypto/rand"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/paulmataruso/easyims/internal/appconfig"
	"github.com/paulmataruso/easyims/internal/configengine"
	"github.com/paulmataruso/easyims/internal/db"
	"github.com/paulmataruso/easyims/internal/jobs"
	"github.com/paulmataruso/easyims/internal/secrets"
	"github.com/paulmataruso/easyims/internal/secretstore"
)

// The conference site's generated secrets, with their copies, files,
// services and database accounts; carrier passwords are never listed.
func TestRotatableFor(t *testing.T) {
	s := conferenceSite()
	s.PSTN = pstnSite().PSTN
	list, err := rotatableFor(s, configengine.DefaultComponents())
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]RotatableSecret{}
	for _, r := range list {
		by[r.Name] = r
		if userSecret(r.Name) {
			t.Errorf("carrier password listed: %s", r.Name)
		}
	}
	ari, ok := by[ConferenceARISecret()]
	if !ok || !slices.Contains(ari.Copies, mmtelARISecret()) || !slices.Contains(ari.Files, conferenceDir+"ari.conf") ||
		!slices.Contains(ari.Files, mmtelConfig) || !slices.Contains(ari.Units, "asterisk-conference.service") ||
		!slices.Contains(ari.Units, "easyims-mmtel.service") || ari.Database != "" {
		t.Errorf("conference ARI password: %+v", ari)
	}
	key := by["pyhss.config.provisioning_key"]
	if !slices.Contains(key.Copies, mmtelHSSKeySecret()) || !slices.Contains(key.Units, "pyhss-api.service") {
		t.Errorf("pyHSS key: %+v", key)
	}
	if by[MMTelDBSecret()].Database != "mmtel" || by["pcscf.pcscf.url_pcscf"].Database != "pcscf" {
		t.Error("database accounts")
	}
	if _, ok := by[mmtelARISecret()]; ok {
		t.Error("a copy is not listed on its own")
	}
}

// A rotation's new values are generated right before the rendering reads
// them; other deployments have no such step.
func TestRotationStep(t *testing.T) {
	p := &Provisioner{}
	s := conferenceSite()
	names := func(spec jobs.Spec) []string {
		var out []string
		for _, st := range spec.Steps {
			out = append(out, st.Name)
		}
		return out
	}
	plain := names(p.deploySpec(DeployRequest{Site: s}, s))
	if slices.Contains(plain, "Generate new secret values") {
		t.Fatal("a plain deployment rotates nothing")
	}
	rot := names(p.deploySpec(DeployRequest{Site: s, rotate: []string{ConferenceARISecret()}, keepDraft: true}, s))
	i := slices.Index(rot, "Generate new secret values")
	if i < 0 || rot[i+1] != "Render configuration" {
		t.Errorf("steps: %v", rot)
	}
}

func TestStaleSecret(t *testing.T) {
	rendered := "a=«secret:x.y.a»\nb=«secret:x.y.b»\n"
	if n := staleSecret(rendered, map[string]string{"x.y.a": "1", "x.y.b": "2"}, map[string]string{"x.y.a": "1", "x.y.b": "2"}); n != "" {
		t.Errorf("same values: %q", n)
	}
	if n := staleSecret(rendered, map[string]string{"x.y.a": "1", "x.y.b": "old"}, map[string]string{"x.y.a": "1", "x.y.b": "new"}); n != "x.y.b" {
		t.Errorf("changed value: %q", n)
	}
}

// With a database (EASYIMS_TEST_DB): the rotation step stores a new value
// and, while nothing used it yet, its undo puts the old one back.
func TestRotationStepDB(t *testing.T) {
	spec := os.Getenv("EASYIMS_TEST_DB")
	if spec == "" {
		t.Skip("EASYIMS_TEST_DB not set (user:password@host:port/database)")
	}
	cred, rest, _ := strings.Cut(spec, "@")
	user, pass, _ := strings.Cut(cred, ":")
	addr, name, _ := strings.Cut(rest, "/")
	ctx := context.Background()
	d, err := db.Open(ctx, appconfig.Database{User: user, Password: pass, Address: addr, Name: name})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if err := db.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	kek := make([]byte, 32)
	_, _ = rand.Read(kek)
	box, _ := secrets.New(kek)
	st := secretstore.New(d, box)
	const n, old = "rotatetest.ari.password", "Zq9-old-rotate-value"
	if _, err := st.Put(ctx, n, old, "test"); err != nil {
		t.Fatal(err)
	}
	p := &Provisioner{secrets: st}
	s := conferenceSite()
	spec2 := p.deploySpec(DeployRequest{Site: s, rotate: []string{n}, keepDraft: true}, s)
	step := stepNamed(t, spec2, "Generate new secret values")
	sc := &jobs.StepContext{Context: ctx, Detail: func(string) {}, Values: map[string]any{}, Log: jobs.NewPrelude()}
	if err := step.Do(sc); err != nil {
		t.Fatal(err)
	}
	v, _ := st.Get(ctx, n)
	if v == old || len(v) < 30 {
		t.Fatal("no new value")
	}
	if err := step.Undo(sc); err != nil {
		t.Fatal(err)
	}
	if v, _ = st.Get(ctx, n); v != old {
		t.Error("undo before anything used the value puts the old one back")
	}
	_ = st.Delete(ctx, n)
}
