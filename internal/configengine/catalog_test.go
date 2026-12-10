package configengine

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/paulmataruso/easyims/internal/agentapi"
	"github.com/paulmataruso/easyims/internal/cfgformat"
)

// fakeAgent serves files from memory.
type fakeAgent struct{ files map[string]string }

func (f fakeAgent) ReadFile(_ context.Context, path string) (*agentapi.FileInfo, error) {
	c, ok := f.files[path]
	return &agentapi.FileInfo{Path: path, Exists: ok, Content: c, Size: int64(len(c))}, nil
}
func (f fakeAgent) StatFiles(context.Context, []string) ([]agentapi.FileInfo, error) { return nil, nil }
func (f fakeAgent) ListFiles(_ context.Context, dir string) ([]agentapi.FileInfo, error) {
	var out []agentapi.FileInfo
	for p, c := range f.files {
		if strings.HasPrefix(p, dir+"/") {
			out = append(out, agentapi.FileInfo{Path: p, Exists: true, Size: int64(len(c))})
		}
	}
	return out, nil
}
func (fakeAgent) WriteFiles(context.Context, agentapi.FileWriteBatchRequest) ([]agentapi.FileInfo, error) {
	return nil, errors.New("read-only")
}
func (fakeAgent) Validate(context.Context, agentapi.ValidateRequest) (*agentapi.ValidateResponse, error) {
	return nil, errors.New("unsupported")
}
func (fakeAgent) Units(context.Context, []string) ([]agentapi.UnitStatus, error) { return nil, nil }
func (fakeAgent) UnitAction(context.Context, string, string) (*agentapi.UnitActionResponse, error) {
	return nil, errors.New("unsupported")
}

const (
	pMain = "/etc/kamailio_pcscf/kamailio_pcscf.cfg"
	pSite = "/etc/kamailio_pcscf/pcscf.cfg"
	pMO   = "/etc/kamailio_pcscf/route/mo.cfg"
)

func testEngine() (*Engine, Component) {
	agent := fakeAgent{files: map[string]string{
		pMain:                           "#!KAMAILIO\nimport_file \"pcscf.cfg\"\nchildren=4\nloadmodule \"tm.so\"\n#!ifdef WITH_IPSEC\nloadmodule \"ims_ipsec_pcscf.so\"\n#!endif\nmodparam(\"tm\", \"fr_timer\", 10000)\nrequest_route {\n\troute(MO);\n}\n",
		pSite:                           "listen=udp:192.0.2.1:5060\n#!define WITH_IPSEC\n",
		pMO:                             "route[MO] {\n\tt_relay();\n}\n",
		"/etc/kamailio_pcscf/pcscf.xml": "<DiameterPeer/>\n",
	}}
	var comp Component
	for _, c := range DefaultComponents() {
		if c.Name == "pcscf" {
			comp = c
		}
	}
	e := New(nil, agent, nil, nil, nil, nil, nil, []Component{comp})
	return e, comp
}

func fileView(t *testing.T, e *Engine, c Component, d *Draft, path string, opts FileOptions) *FileContent {
	t.Helper()
	ctx := context.Background()
	content, err := e.effective(ctx, c, d, path)
	if err != nil {
		t.Fatal(err)
	}
	st, err := cfgformat.ForPath(path).Parse(content)
	if err != nil {
		t.Fatal(err)
	}
	out := &FileContent{Settings: st}
	if err := e.attachCatalog(ctx, c, d, path, out, opts); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestAttachCatalog(t *testing.T) {
	e, c := testEngine()
	if c.Root != "/etc/kamailio_pcscf" {
		t.Fatalf("component = %+v", c)
	}
	out := fileView(t, e, c, nil, pMain, FileOptions{})
	if out.Catalog == nil || out.Catalog.Project != "kamailio" || !out.Catalog.Home {
		t.Fatalf("catalog = %+v", out.Catalog)
	}
	unset := map[string]bool{}
	for _, it := range out.Catalog.Unset {
		unset[it.Key] = it.Addable
		if it.Key == "core:listen" && it.SetIn != pSite {
			t.Errorf("listen set in %q", it.SetIn)
		}
	}
	if !unset["modparam:tm:fr_inv_timer"] || !unset["modparam:ims_ipsec_pcscf:ipsec_client_port"] {
		t.Error("loaded modules' parameters missing")
	}
	for _, s := range out.Settings {
		if s.Key == "modparam:tm:fr_timer" && s.Doc != "modparam:tm:fr_timer" {
			t.Errorf("fr_timer doc = %q", s.Doc)
		}
	}

	// A draft of the site file is what the main file's view sees.
	d := &Draft{Component: "pcscf", Files: map[string]DraftFile{pSite: {Content: "#!define WITH_IPSEC\n"}}}
	out = fileView(t, e, c, d, pMain, FileOptions{})
	for _, it := range out.Catalog.Unset {
		if it.Key == "core:listen" && (it.SetIn != "" || !it.Addable) {
			t.Errorf("listen removed in the draft should be addable here: %+v", it)
		}
	}

	// The route file: no settings of its own, nothing unset.
	out = fileView(t, e, c, nil, pMO, FileOptions{AllModules: true})
	if out.Catalog == nil || out.Catalog.Home || len(out.Catalog.Unset) != 0 {
		t.Errorf("route file catalog = %+v", out.Catalog)
	}
}

func TestCompleteCreate(t *testing.T) {
	ch, err := completeCreate("pcscf", pMain, cfgformat.Change{Key: "core:mpath", Value: "/usr/lib/kamailio/modules", Create: true, Enabled: true})
	if err != nil || ch.Key != "core:loadpath" || ch.Kind != "core" || ch.Name != "loadpath" || ch.Type != cfgformat.TypeString {
		t.Errorf("alias = %+v, %v", ch, err)
	}
	ch, err = completeCreate("pcscf", pMain, cfgformat.Change{Key: "modparam:tm:auto_inv_100", Value: "1", Create: true, Enabled: true})
	if err != nil || ch.Section != "tm" || ch.Type != cfgformat.TypeInt {
		t.Errorf("modparam bool = %+v, %v", ch, err)
	}
	ch, err = completeCreate("pcscf", pSite, cfgformat.Change{Key: "define:WITH_RX", Create: true, Enabled: true})
	if err != nil || ch.Kind != "define" || ch.Type != cfgformat.TypeFlag {
		t.Errorf("define switch = %+v, %v", ch, err)
	}
	if _, err := completeCreate("pyhss", "/etc/pyhss/config.yaml", cfgformat.Change{Key: "yaml:hss.transport", Value: "UDP", Create: true}); err == nil {
		t.Error("enum value outside the allowed values accepted")
	}
	if _, err := completeCreate("pyhss", "/etc/pyhss/config.yaml", cfgformat.Change{Key: "yaml:database.password", Value: "x", Create: true}); err == nil {
		t.Error("secret accepted from the form")
	}
	if _, err := completeCreate("scscf", "/etc/kamailio_scscf/kamailio_scscf.cfg", cfgformat.Change{Key: "core:pstn.gw_ip", Value: "1.2.3.4", Create: true}); err == nil {
		t.Error("custom global parameter accepted")
	}
	if _, err := completeCreate("pcscf", pMain, cfgformat.Change{Key: "modparam:tm:no_such_param", Value: "1", Create: true}); err == nil {
		t.Error("unknown parameter accepted without kind and name")
	}
	ch, err = completeCreate("rtpengine", "/etc/rtpengine/rtpengine.conf", cfgformat.Change{Key: "ini:rtpengine.port-max", Value: "40000", Create: true, Enabled: true})
	if err != nil || ch.Section != "rtpengine" || ch.Name != "port-max" {
		t.Errorf("rtpengine = %+v, %v", ch, err)
	}
}
