package api

import (
	"slices"
	"strings"
	"testing"

	"github.com/paulmataruso/easyims/internal/logs"
)

func TestJSONChanges(t *testing.T) {
	a := []byte(`{"max_messages":100000,"max_age_hours":24,"list":["a","b"],"nested":{"x":1}}`)
	b := []byte(`{"max_messages":200000,"max_age_hours":24,"list":["a"],"nested":{"x":1,"y":true}}`)
	got := jsonChanges(a, b)
	want := []string{`list[1]: "b" → (none)`, "max_messages: 100000 → 200000", "nested.y: (none) → true"}
	if !slices.Equal(got, want) {
		t.Fatalf("changes %q, want %q", got, want)
	}
	if len(jsonChanges(a, a)) != 0 {
		t.Fatal("no change expected")
	}
}

func TestRedaction(t *testing.T) {
	out := prettyRedacted(map[string]any{"pstn": map[string]any{"carriers": []any{map[string]any{"name": "c1", "password": "hunter2", "has_password": true}}},
		"opc": "00112233", "public_key": "ssh-ed25519 AAAA"})
	if strings.Contains(out, "hunter2") || strings.Contains(out, "00112233") {
		t.Fatalf("a secret is shown: %s", out)
	}
	if !strings.Contains(out, "ssh-ed25519") || !strings.Contains(out, `"has_password": true`) {
		t.Fatalf("too much redacted: %s", out)
	}
	ch := jsonChanges([]byte(`{"password":"a"}`), []byte(`{"password":"b"}`))
	if len(ch) != 0 {
		t.Fatalf("a secret change is listed: %q", ch)
	}
}

func TestPlanLogShip(t *testing.T) {
	d := func(id uint64, name, host string) logShipDest {
		return logShipDest{ID: id, DestinationInput: logs.DestinationInput{Name: name, Host: host, Port: 22, User: "u", RemoteDir: "logs", Functions: []string{}}}
	}
	cur := []logShipDest{d(1, "a", "h1"), d(3, "c", "h3"), d(4, "new", "h4")}
	target := []logShipDest{d(1, "a", "h1-old"), d(2, "b", "h2"), d(3, "c", "h3")}
	p := planLogShip(cur, target)
	if len(p.update) != 1 || p.update[0].ID != 1 || !p.hostKey[1] {
		t.Fatalf("update: %+v", p.update)
	}
	if len(p.recreate) != 1 || p.recreate[0].Name != "b" {
		t.Fatalf("recreate: %+v", p.recreate)
	}
	if len(p.remove) != 1 || p.remove[0].Name != "new" {
		t.Fatalf("remove: %+v", p.remove)
	}
	if e := p.effects(); len(e) != 3 || !strings.Contains(e[1], "new SSH key pair") {
		t.Fatalf("effects: %q", e)
	}
}
