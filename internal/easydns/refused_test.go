package easydns

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/paulmataruso/easyims/internal/corelink"
	"github.com/paulmataruso/easyims/internal/ims"
)

// refusingCore refuses (link.dns_zone_foreign) a push that carries a zone
// outside accept, saying so the way the core does, and stores the rest.
type refusingCore struct {
	mu     sync.Mutex
	accept []string
	quote  bool // the older message: it quotes the first refused zone only
	puts   []corelink.DNSPush
}

func (f *refusingCore) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("PUT /api/v1/link/ims/dns", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		var d corelink.DNSPush
		_ = json.NewDecoder(r.Body).Decode(&d)
		f.puts = append(f.puts, d)
		for _, z := range d.Zones {
			ok := false
			for _, a := range f.accept {
				ok = ok || a == z.Name
			}
			if ok {
				continue
			}
			msg := `zone \"` + z.Name + `\" is not an IMS zone of this core (` + strings.Join(f.accept, ", ") + `)`
			if f.quote {
				msg = `zone \"` + z.Name + `\" is not under a PLMN the core serves with IMS`
			}
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"code":"link.dns_zone_foreign","detail":"` + msg + `"}`))
			return
		}
		n := 0
		for _, z := range d.Zones {
			n += len(z.Records)
		}
		_ = json.NewEncoder(w).Encode(corelink.DNSPushResult{Stored: true, ETag: `"e1"`, CoreMode: "easydns", Published: true, Records: n, Notes: []string{}})
	})
	return mux
}

func refusedRig(t *testing.T, f *refusingCore) (*Publisher, *corelink.Client, ims.Site) {
	t.Helper()
	srv := httptest.NewServer(f.handler())
	t.Cleanup(srv.Close)
	site := testSite()
	site.MCC, site.MNC = "001", "01"
	site.ExtraDomains = []ims.ExtraDomain{{MCC: "315", MNC: "010"}}
	site.Normalize()
	pub := &Publisher{KV: &memKV{}, Site: func(context.Context) (ims.Site, bool, error) { return site, true, nil }}
	return pub, &corelink.Client{Base: srv.URL, Token: "t", HTTP: http.DefaultClient}, site
}

func zoneNames(d corelink.DNSPush) []string {
	var out []string
	for _, z := range d.Zones {
		out = append(out, z.Name)
	}
	return out
}

func TestRefusedExtraZoneIsLeftOutAndPushedOnce(t *testing.T) {
	for _, quote := range []bool{false, true} {
		f := &refusingCore{quote: quote}
		pub, c, site := refusedRig(t, f)
		f.accept = []string{site.Domain}
		st, pushed, err := pub.Sync(context.Background(), c, "a", nil, true)
		if err != nil || !pushed || !st.Stored {
			t.Fatalf("quote=%v: %+v %v %v", quote, st, pushed, err)
		}
		if len(f.puts) != 2 {
			t.Fatalf("quote=%v: %d pushes, want exactly 2", quote, len(f.puts))
		}
		extra := "ims.mnc010.mcc315.3gppnetwork.org"
		if strings.Join(zoneNames(f.puts[0]), " ") == strings.Join(zoneNames(f.puts[1]), " ") {
			t.Errorf("quote=%v: the second push still carries every zone", quote)
		}
		for _, z := range zoneNames(f.puts[1]) {
			if z == extra {
				t.Errorf("quote=%v: the second push has the refused zone %s", quote, z)
			}
		}
		if len(f.puts[1].Zones) == 0 || f.puts[1].Zones[0].Name != site.Domain {
			t.Errorf("quote=%v: the primary zone is not in the second push: %v", quote, zoneNames(f.puts[1]))
		}
		if len(st.RefusedZones) == 0 || st.RefusedZones[0] != extra || st.Error != "" {
			t.Errorf("quote=%v: status %+v", quote, st)
		}
		if last := pub.Last(context.Background()); len(last.RefusedZones) == 0 {
			t.Errorf("quote=%v: the stored status lost the refused zones", quote)
		}
	}
}

func TestRefusedPrimaryZoneStillFails(t *testing.T) {
	f := &refusingCore{accept: []string{"ims.mnc999.mcc999.3gppnetwork.org"}}
	pub, c, _ := refusedRig(t, f)
	st, _, err := pub.Sync(context.Background(), c, "a", nil, true)
	if err == nil || st.ErrorCode != "link.dns_zone_foreign" || len(st.RefusedZones) != 0 {
		t.Fatalf("a refused primary zone must fail: %+v %v", st, err)
	}
	if len(f.puts) != 1 {
		t.Errorf("%d pushes, want 1 (no retry when the primary is refused)", len(f.puts))
	}
}

func TestRefusedAgainAfterRetryFailsWithoutLoop(t *testing.T) {
	f := &refusingCore{quote: true}
	pub, c, site := refusedRig(t, f)
	f.accept = []string{"x." + site.Domain} // the core takes none of the zones
	if _, _, err := pub.Sync(context.Background(), c, "a", nil, true); err == nil {
		t.Fatal("want a failure")
	}
	if len(f.puts) > 2 {
		t.Errorf("%d pushes, at most one retry", len(f.puts))
	}
}
