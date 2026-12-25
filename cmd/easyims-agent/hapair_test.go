package main

import "testing"

// The pairing probe's port is the web UI's, from http.listen.
func TestGUIPort(t *testing.T) {
	for in, want := range map[string]uint16{
		"198.51.100.10:8443": 8443,
		"198.51.100.10:443":  443,
		"[2001:db8::1]:9443": 9443,
		"198.51.100.10":      443,
		"198.51.100.10:0":    443,
		"198.51.100.10:x":    443,
	} {
		if got := guiPort(in); got != want {
			t.Errorf("%s: %d, want %d", in, got, want)
		}
	}
}
