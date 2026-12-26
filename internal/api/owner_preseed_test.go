package api

import (
	"bytes"
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Easy5GCore/EasyCore-HA/ownerclaim"
)

// writePreseed makes a preseed for a fresh secret and writes it where the
// node would find it. callers limits where the claim may come from.
func writePreseed(t *testing.T, callers []string, ttl time.Duration) (secret []byte, path string) {
	t.Helper()
	secret = ownerclaim.NewSecret()
	p, err := ownerclaim.EasyIMS.NewPreseed(secret, ownerclaim.PreseedInfo{
		Manager: ownerclaim.PreseedManager{Name: "manager-west", URL: "https://manager.example.com"}, CallerAddresses: callers}, time.Now(), ttl)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := p.Marshal()
	path = filepath.Join(t.TempDir(), "owner-preseed.json")
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return secret, path
}

func (e *ownerEnv) takePreseed(path string, extra ...string) (bool, error) {
	ap, _ := netip.ParseAddrPort(strings.TrimPrefix(e.ts.URL, "https://"))
	return e.own.TakePreseed(context.Background(), path, extra, ap, e.fp)
}

func (e *ownerEnv) preseedClaim(secret []byte) (*ownerclaim.Result, error) {
	c, err := ownerclaim.EasyIMS.NewPreseedClient(secret, e.ts.URL, 10*time.Second)
	if err != nil {
		e.t.Fatal(err)
	}
	return c.Claim(context.Background(), ownerclaim.CoreInfo{InstanceID: "mgr-1", Name: "manager-west", Product: "easymanager", Version: "0.1.0"},
		ownerclaim.Owner{InstanceID: "mgr-1", Name: "manager-west", Product: "easymanager", Version: "0.1.0",
			Nodes:           []ownerclaim.OwnerNode{{Name: "a", URL: "https://198.51.100.5", Fingerprint: e.fp}},
			CallerAddresses: []string{"127.0.0.1"}})
}

// The whole flow with fakes: the preseed becomes the offer at first start and
// is shredded (with cloud-init's copy), the manager claims with the secret,
// the pin comes back authenticated, and the verifier is encrypted at rest.
func TestPreseedClaimAtBirth(t *testing.T) {
	e := newOwnerEnv(t, nil)
	secret, path := writePreseed(t, []string{"127.0.0.0/8"}, 0)
	ci := filepath.Join(filepath.Dir(path), "user-data.txt")
	if err := os.WriteFile(ci, []byte("secret copy"), 0o600); err != nil {
		t.Fatal(err)
	}
	taken, err := e.takePreseed(path, ci)
	if err != nil || !taken {
		t.Fatalf("take: %v %v", taken, err)
	}
	for _, f := range []string{path, ci} {
		if _, err := os.Stat(f); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s survived the first start: %v", f, err)
		}
	}
	// The verifier is sealed in the database, not stored in the clear.
	v, _ := ownerclaim.EasyIMS.PreseedVerifier(secret)
	var sealed []byte
	var state string
	if err := e.db.QueryRow(`SELECT secret, state FROM owner_code WHERE id = 1`).Scan(&sealed, &state); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, v) || strings.Contains(state, string(v)) {
		t.Fatal("the verifier is stored in the clear")
	}

	res, err := e.preseedClaim(secret)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	if res.Node.Fingerprint != e.fp || res.Account == "" || res.Token == "" {
		t.Fatalf("claim result: %+v (want pin %s)", res, e.fp)
	}
	// The owner token works.
	if st, out := e.call("GET", "/owner", res.Token, nil); st != 200 || out["owned"] != true {
		t.Fatalf("GET /owner: %d %v", st, out["_raw"])
	}
	// One use: a second claim is refused.
	if _, err := e.preseedClaim(secret); err == nil {
		t.Fatal("a preseed took two claims")
	}
}

// A claim from an address the preseed does not name is refused before any
// proof, and does not burn the offer: the real manager can still claim.
func TestPreseedCallerEnforced(t *testing.T) {
	e := newOwnerEnv(t, nil)
	secret, path := writePreseed(t, []string{"198.51.100.9"}, 0)
	if taken, err := e.takePreseed(path); err != nil || !taken {
		t.Fatalf("take: %v %v", taken, err)
	}
	for i := 0; i < 5; i++ {
		_, err := e.preseedClaim(secret)
		var pe *ownerclaim.PeerError
		if !errors.As(err, &pe) || pe.Status != 403 || pe.Code != "owner.caller_not_allowed" {
			t.Fatalf("attempt %d from a foreign address: %v", i, err)
		}
	}
	st, out := e.call("GET", "/owner", e.admin, nil)
	if st != 200 || out["owned"] == true {
		t.Fatalf("a refused caller claimed the node: %d %v", st, out["_raw"])
	}
	var state string
	if err := e.db.QueryRow(`SELECT state FROM owner_code WHERE id = 1`).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(state, `"burnt":true`) || !strings.Contains(state, `"failures":0`) {
		t.Fatalf("refused callers counted against the offer: %s", state)
	}
}

// The preseed is shredded whatever happens: expired, malformed, for another
// product, or a node that is already owned.
func TestPreseedShreddedOnError(t *testing.T) {
	e := newOwnerEnv(t, nil)
	_, expired := writePreseed(t, nil, time.Minute)
	b, _ := os.ReadFile(expired)
	b = bytes.Replace(b, []byte(time.Now().UTC().Add(time.Minute).Format("2006-01-02")), []byte("2001-01-01"), 1)
	_ = os.WriteFile(expired, b, 0o600)
	bad := filepath.Join(t.TempDir(), "owner-preseed.json")
	_ = os.WriteFile(bad, []byte("not json"), 0o600)
	other := filepath.Join(t.TempDir(), "owner-preseed.json")
	ps, _ := ownerclaim.EasyOpen5GS.NewPreseed(ownerclaim.NewSecret(), ownerclaim.PreseedInfo{}, time.Now(), 0)
	ob, _ := ps.Marshal()
	_ = os.WriteFile(other, ob, 0o600)
	for name, p := range map[string]string{"expired": expired, "malformed": bad, "other product": other} {
		taken, err := e.takePreseed(p)
		if err == nil || taken {
			t.Errorf("%s: taken=%v err=%v", name, taken, err)
		}
		if _, serr := os.Stat(p); !errors.Is(serr, os.ErrNotExist) {
			t.Errorf("%s: the preseed survived the error", name)
		}
	}
	// An owned node ignores a preseed, and still shreds it.
	e.claimByCode()
	_, path := writePreseed(t, nil, 0)
	if taken, err := e.takePreseed(path); taken || err != nil {
		t.Errorf("owned node: taken=%v err=%v", taken, err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Error("the preseed survived on an owned node")
	}
	// No preseed: nothing happens.
	if taken, err := e.takePreseed(filepath.Join(t.TempDir(), "none")); taken || err != nil {
		t.Errorf("no preseed: taken=%v err=%v", taken, err)
	}
}

// claimByCode claims the node the ordinary way, with an owner code.
func (e *ownerEnv) claimByCode() {
	e.t.Helper()
	st, out := e.call("POST", "/owner/code", e.admin, map[string]any{"address": "127.0.0.1"})
	if st != 201 {
		e.t.Fatalf("code: %d %v", st, out["_raw"])
	}
	cl, err := ownerclaim.EasyIMS.NewClient(out["code"].(string), 10*time.Second)
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := cl.Claim(context.Background(), ownerclaim.CoreInfo{InstanceID: "m1", Name: "mgr", Product: "easymanager", Version: "1"},
		ownerclaim.Owner{InstanceID: "m1", Name: "mgr", Product: "easymanager", Version: "1",
			Nodes:           []ownerclaim.OwnerNode{{Name: "a", URL: "https://198.51.100.5", Fingerprint: e.fp}},
			CallerAddresses: []string{"127.0.0.1"}}); err != nil {
		e.t.Fatal(err)
	}
}
