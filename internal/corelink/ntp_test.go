package corelink

import (
	"slices"
	"testing"
)

func TestNTPServers(t *testing.T) {
	got := NTPServers([]string{"198.51.100.49", "bad", "198.51.100.49", "0.0.0.0", "224.0.0.1", "fe80::1%eth0", "2001:db8::1", "192.0.2.1", "192.0.2.2", "192.0.2.3"})
	want := []string{"198.51.100.49", "2001:db8::1", "192.0.2.1", "192.0.2.2"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if got := NTPServers(nil); got == nil || len(got) != 0 {
		t.Fatalf("nil list: %#v", got)
	}
}
