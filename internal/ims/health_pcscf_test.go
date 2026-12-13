package ims

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/paulmataruso/easyims/internal/agentapi"
)

// pcscfStatsAgent answers the P-CSCF's uptime and statistics only.
type pcscfStatsAgent struct{ stats string }

func (pcscfStatsAgent) Units(context.Context, []string) ([]agentapi.UnitStatus, error) {
	return nil, nil
}

func (a pcscfStatsAgent) KamailioRPC(_ context.Context, role, method string, _ ...any) (json.RawMessage, error) {
	switch role + " " + method {
	case "pcscf core.uptime":
		return json.RawMessage(`{"uptime":60}`), nil
	case "pcscf stats.fetch":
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
