package corelink

import (
	"context"
	"testing"
	"time"
)

// The manifest the link already reads carries the core's build: it must
// replace the one captured at pairing, and an HA pair reports the node that
// answered.
func TestFollowCoreVersion(t *testing.T) {
	l := &Link{CoreVersion: "cada97f"}
	l.followCore("v0.1.0-152-g63c5c70")
	if l.CoreVersion != "v0.1.0-152-g63c5c70" {
		t.Errorf("version %q not refreshed", l.CoreVersion)
	}
	l.followCore("")
	if l.CoreVersion != "v0.1.0-152-g63c5c70" {
		t.Errorf("an empty version wiped it: %q", l.CoreVersion)
	}

	mk := func(v string) map[string]any {
		return map[string]any{"revision": 1, "product": map[string]any{"version": v}}
	}
	a, b := newNode(t, mk("v1-a")), newNode(t, mk("v1-b"))
	a.standby.Store(true)
	c := &Client{Sleep: func(time.Duration) {}, Endpoints: []Endpoint{a.endpoint(t, "a"), b.endpoint(t, "b")}}
	m, err := c.Manifest(context.Background())
	if err != nil || c.Answered != "b" {
		t.Fatalf("manifest %v answered %q", err, c.Answered)
	}
	l.followCore(m.Product.Version)
	if l.CoreVersion != "v1-b" {
		t.Errorf("HA: version %q, want the answering node's v1-b", l.CoreVersion)
	}
}
