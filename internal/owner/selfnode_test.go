package owner

import "testing"

// A standalone node that listens on one address names that address for
// EasyManager, not the host's first interface; a wildcard listen falls back
// to the host's own.
func TestSelfNodeStandaloneUsesTheListenAddress(t *testing.T) {
	fp := "00:11:22:33:44:55:66:77:88:99:AA:BB:CC:DD:EE:FF:00:11:22:33:44:55:66:77:88:99:AA:BB:CC:DD:EE:FF"
	n, ok := SelfNode("/nonexistent/node.yaml", "192.0.2.77:8443", fp)
	if !ok || n.Letter != "a" || n.URL != "https://192.0.2.77:8443" {
		t.Fatalf("listen address: %+v %v", n, ok)
	}
}
