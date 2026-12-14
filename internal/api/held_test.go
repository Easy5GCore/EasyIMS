package api

import (
	"testing"
	"time"
)

func TestHeld(t *testing.T) {
	wiped := map[string]bool{}
	h := newHeld(func(v string) { wiped[v] = true }, 2)
	a, _ := h.put(1, "a")
	if _, ok := h.get(2, a); ok {
		t.Fatal("another user's item")
	}
	if v, ok := h.get(1, a); !ok || v != "a" {
		t.Fatal("own item")
	}
	time.Sleep(time.Millisecond)
	b, _ := h.put(1, "b")
	time.Sleep(time.Millisecond)
	h.put(1, "c") // over the limit: the oldest goes
	if _, ok := h.get(1, a); ok || !wiped["a"] {
		t.Fatal("oldest kept")
	}
	if h.remove(2, b) {
		t.Fatal("removed another user's item")
	}
	if !h.remove(1, b) || !wiped["b"] {
		t.Fatal("remove")
	}
	h.items[heldID()] = &heldItem[string]{owner: 1, expires: time.Now().Add(-time.Second), value: "old"}
	h.sweep()
	if !wiped["old"] {
		t.Fatal("expired item kept")
	}
}
