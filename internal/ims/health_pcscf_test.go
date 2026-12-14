package ims

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

// pcscfStatsAgent answers a CSCF's uptime and statistics only (the
// P-CSCF's unless role is set).
type pcscfStatsAgent struct{ stats, role string }

func (pcscfStatsAgent) Units(context.Context, []string) ([]agentapi.UnitStatus, error) {
	return nil, nil
}

func (a pcscfStatsAgent) KamailioRPC(_ context.Context, role, method string, _ ...any) (json.RawMessage, error) {
	want := a.role
	if want == "" {
		want = "pcscf"
	}
	if role != want {
		return nil, errors.New("unexpected")
	}
	switch method {
	case "core.uptime":
		return json.RawMessage(`{"uptime":60}`), nil
	case "stats.fetch":
		return json.RawMessage(a.stats), nil
	}
	return nil, errors.New("unexpected")
}

func (pcscfStatsAgent) Rtpengine(context.Context, string) (json.RawMessage, error) {
	return nil, errors.New("unexpected")
}

func (pcscfStatsAgent) Asterisk(context.Context, string, string) (string, error) {
	return "", errors.New("unexpected")
}

// The P-CSCF card's registered figures are the registered contacts only
// (patch 0034); the records kept for de-registered or pending UEs show on
// their own.
func TestPCSCFRegisteredFigures(t *testing.T) {
	metric := func(f *NFHealth, label string) (string, bool) {
		for _, m := range f.Metrics {
			if m.Label == label {
				return m.Value, true
			}
		}
		return "", false
	}
	p := &Provisioner{}
	f := &NFHealth{Key: "pcscf", Metrics: []Metric{}, Problems: []string{}}
	p.kamailioHealth(context.Background(), pcscfStatsAgent{stats: `{"ims_usrloc_pcscf.registered_contacts":"0","ims_usrloc_pcscf.registered_impus":"0","ims_usrloc_pcscf.unregistered_contacts":"1"}`}, f)
	for label, want := range map[string]string{"Registered contacts": "0", "Registered IMPUs": "0", "Contacts not registered": "1"} {
		if got, _ := metric(f, label); got != want {
			t.Errorf("%s: %q, want %q", label, got, want)
		}
	}
	// A P-CSCF built without patch 0034 has no unregistered_contacts.
	f = &NFHealth{Key: "pcscf", Metrics: []Metric{}, Problems: []string{}}
	p.kamailioHealth(context.Background(), pcscfStatsAgent{stats: `{"ims_usrloc_pcscf.registered_contacts":"2"}`}, f)
	if _, ok := metric(f, "Contacts not registered"); ok {
		t.Errorf("figure without the statistic: %+v", f.Metrics)
	}
}

// The S-CSCF card's registered IMPUs are the registered ones only (patch
// 0035): the IMPUs it keeps unregistered (after a call or an SMS to an
// unregistered user) show on their own. Without the patch the figure is the
// record count, named as such.
func TestSCSCFRegisteredIMPUs(t *testing.T) {
	metric := func(f *NFHealth, label string) (string, bool) {
		for _, m := range f.Metrics {
			if m.Label == label {
				return m.Value, true
			}
		}
		return "", false
	}
	p := &Provisioner{}
	f := &NFHealth{Key: "scscf", Metrics: []Metric{}, Problems: []string{}}
	p.kamailioHealth(context.Background(), pcscfStatsAgent{role: "scscf", stats: `{"ims_usrloc_scscf.active_impus":"2","ims_usrloc_scscf.registered_impus":"0","ims_usrloc_scscf.unregistered_impus":"2","ims_usrloc_scscf.active_contacts":"0"}`}, f)
	for label, want := range map[string]string{"Registered IMPUs": "0", "IMPUs kept unregistered": "2", "Contacts": "0"} {
		if got, _ := metric(f, label); got != want {
			t.Errorf("%s: %q, want %q", label, got, want)
		}
	}
	if _, ok := metric(f, "IMPU records"); ok {
		t.Errorf("record count shown with the patch's statistics: %+v", f.Metrics)
	}
	f = &NFHealth{Key: "scscf", Metrics: []Metric{}, Problems: []string{}}
	p.kamailioHealth(context.Background(), pcscfStatsAgent{role: "scscf", stats: `{"ims_usrloc_scscf.active_impus":"2"}`}, f)
	if _, ok := metric(f, "Registered IMPUs"); ok {
		t.Errorf("registered IMPUs claimed without the statistic: %+v", f.Metrics)
	}
	if got, _ := metric(f, "IMPU records"); got != "2" {
		t.Errorf("IMPU records: %q", got)
	}
}
