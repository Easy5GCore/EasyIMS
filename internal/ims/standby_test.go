package ims

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/audit"
	"github.com/paulmataruso/easyims/internal/hanet"
)

// fakeFileAgent is a host with files and units.
type fakeFileAgent struct {
	fakeUnitAgent
	files  map[string]string
	writes []agentapi.FileWrite
}

func (f *fakeFileAgent) StatFiles(_ context.Context, paths []string) ([]agentapi.FileInfo, error) {
	var out []agentapi.FileInfo
	for _, p := range paths {
		c, ok := f.files[p]
		x := agentapi.FileInfo{Path: p, Exists: ok}
		if ok {
			x.SHA256 = shaOf(c)
		}
		out = append(out, x)
	}
	return out, nil
}

func (f *fakeFileAgent) WriteFiles(_ context.Context, req agentapi.FileWriteBatchRequest) ([]agentapi.FileInfo, error) {
	var out []agentapi.FileInfo
	for _, w := range req.Files {
		f.writes = append(f.writes, w)
		if w.Delete {
			delete(f.files, w.Path)
			out = append(out, agentapi.FileInfo{Path: w.Path})
			continue
		}
		c := w.Content
		for n, v := range req.Secrets {
			c = strings.ReplaceAll(c, "«secret:"+n+"»", v)
		}
		f.files[w.Path] = c
		out = append(out, agentapi.FileInfo{Path: w.Path, Exists: true, SHA256: shaOf(c)})
	}
	return out, nil
}

func withRecord(t *testing.T) {
	t.Helper()
	old := StandbyRecordFile
	StandbyRecordFile = filepath.Join(t.TempDir(), "record.json")
	t.Cleanup(func() { StandbyRecordFile = old })
}

func TestStandbyFilesKeepHandEditsAndSkipUnchanged(t *testing.T) {
	withRecord(t)
	f := &fakeFileAgent{files: map[string]string{"/etc/kamailio_pcscf/a.cfg": "same\n", "/etc/kamailio_pcscf/b.cfg": "old\n"}}
	p := &Provisioner{agent: f}
	files := []File{
		{Path: "/etc/kamailio_pcscf/a.cfg", Component: "pcscf", Content: "same\n"},
		{Path: "/etc/kamailio_pcscf/b.cfg", Component: "pcscf", Content: "new\n"},
		{Path: "/etc/kamailio_pcscf/c.cfg", Component: "pcscf", Content: "fresh\n"},
		{Path: "/etc/kamailio_pcscf/gone.cfg", Component: "pcscf", Delete: true},
	}
	rep := &StandbyReport{}
	changed, err := p.writeStandbyFiles(context.Background(), files, rep)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(changed, []string{"/etc/kamailio_pcscf/b.cfg", "/etc/kamailio_pcscf/c.cfg"}) {
		t.Fatalf("changed %v", changed)
	}
	// A hand edit on this node after the rendering wins at the next one.
	f.files["/etc/kamailio_pcscf/b.cfg"] = "edited here\n"
	files[1].Content = "newer\n"
	f.writes = nil
	rep = &StandbyReport{}
	if changed, err = p.writeStandbyFiles(context.Background(), files, rep); err != nil || len(changed) != 0 {
		t.Fatalf("second pass changed %v %v", changed, err)
	}
	if f.files["/etc/kamailio_pcscf/b.cfg"] != "edited here\n" || !strings.Contains(strings.Join(rep.Lines, "\n"), "keep edits made by hand on this node") {
		t.Fatalf("hand edit lost: %q %v", f.files["/etc/kamailio_pcscf/b.cfg"], rep.Lines)
	}
}

func TestStandbyPlanLinksIMSServicesNeverStartsThem(t *testing.T) {
	f := &fakeUnitAgent{}
	p := &Provisioner{agent: f}
	plan := []ServiceAction{
		{Unit: "kamailio-pcscf.service", Action: actRestart, Reason: "config changed"},
		{Unit: "named.service", Action: "start"},
		{Unit: "prometheus.service", Action: actRestart, Reason: "config changed"},
		{Unit: "asterisk-voicemail.service", Action: actStop},
	}
	linked, acted, err := p.runStandbyPlan(context.Background(), plan)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"enable kamailio-pcscf.service", "enable named.service", "enable prometheus.service", "restart prometheus.service", "disable asterisk-voicemail.service"}
	if linked != 2 || !slices.Equal(f.actions, want) || len(acted) != 2 {
		t.Fatalf("linked %d acted %v actions %q", linked, acted, f.actions)
	}
}

func TestHAUnitsOnlyOnAPairNode(t *testing.T) {
	f := &fakeFileAgent{files: map[string]string{}}
	p := &Provisioner{agent: f}
	old := haNodePath
	t.Cleanup(func() { haNodePath = old })
	haNodePath = filepath.Join(t.TempDir(), "node.yaml")
	s := Site{}
	if changed, err := p.ensureHAUnits(context.Background(), s); err != nil || changed || len(f.writes) != 0 {
		t.Fatalf("single node: %v %v %v", changed, err, f.writes)
	}
	if err := os.WriteFile(haNodePath, []byte("not: [valid"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := p.ensureHAUnits(context.Background(), s); err == nil {
		t.Fatal("an unusable node identity must stop the deployment")
	}
}

func TestOwnRendering(t *testing.T) {
	for c, own := range map[string]bool{"hosts": true, MonitoringComponent: true, GrafanaComponent: true, "": true, "pcscf": false, "pyhss": false, asteriskComponent: false} {
		if ownRendering(c) != own {
			t.Errorf("%q: %v", c, !own)
		}
	}
}

// Every service a deployment can start is either tied to the HA target or
// one of the host services that run on both nodes of a pair.
func TestEveryIMSServiceIsManagedOrRunsOnBoth(t *testing.T) {
	both := map[string]bool{}
	for _, u := range MonitoringUnits {
		if u != "pyhss-metric.service" {
			both[u] = true
		}
	}
	s := Site{DNS: DNS{Mode: "bind"}, PSTN: PSTN{Enabled: true}, MMTel: MMTel{Enabled: true}, MMS: MMS{Enabled: true}}
	s.Metrics.Enabled = true
	s.SMSC.Mode = "builtin"
	units := slices.Concat(startOrder(s), []string{CHFGWUnit, SMSCUnit, ConferenceUnit, VoicemailUnit})
	for _, u := range units {
		if !slices.Contains(hanet.ManagedUnits, u) && !both[u] {
			t.Errorf("%s is neither HA-managed nor a service of both nodes", u)
		}
	}
}

type fakeHANet struct {
	Network
	calls int
	err   error
}

func (f *fakeHANet) ReapplyHA(context.Context, audit.Actor) (bool, error) {
	f.calls++
	return true, f.err
}

func TestRedeployHAAppliesTheHostNetwork(t *testing.T) {
	n := &fakeHANet{}
	p := &Provisioner{net: n}
	if err := p.reapplyHANetwork(context.Background()); err != nil || n.calls != 1 {
		t.Fatalf("calls %d err %v", n.calls, err)
	}
	n.err = errors.New("refused")
	if err := p.reapplyHANetwork(context.Background()); err == nil || !strings.Contains(err.Error(), "host network") {
		t.Fatalf("error %v", err)
	}
	// A network service without the re-application (tests, old wiring): nothing.
	if err := (&Provisioner{}).reapplyHANetwork(context.Background()); err != nil {
		t.Fatal(err)
	}
}
