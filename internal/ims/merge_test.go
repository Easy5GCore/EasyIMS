package ims

import "testing"

func TestMerge3(t *testing.T) {
	base := "a\nmodparam(\"tm\", \"fr_timer\", 5000)\nb\nc\n#!define DOMAIN \"x\"\nd\n"
	ours := "a\nmodparam(\"tm\", \"fr_timer\", 8000)\nb\nc\n#!define DOMAIN \"x\"\nd\n"   // admin tuned a timer
	theirs := "a\nmodparam(\"tm\", \"fr_timer\", 5000)\nb\nc\n#!define DOMAIN \"y\"\nd\n" // wizard changed the domain
	got, conf := merge3(base, ours, theirs)
	want := "a\nmodparam(\"tm\", \"fr_timer\", 8000)\nb\nc\n#!define DOMAIN \"y\"\nd\n"
	if len(conf) != 0 || got != want {
		t.Fatalf("clean merge failed: %v\n%s", conf, got)
	}
	// Both changed the same line differently.
	theirs2 := "a\nmodparam(\"tm\", \"fr_timer\", 6000)\nb\nc\n#!define DOMAIN \"x\"\nd\n"
	if _, conf := merge3(base, ours, theirs2); len(conf) != 1 {
		t.Fatalf("expected one conflict, got %v", conf)
	}
	// Identical changes on both sides are not a conflict.
	if got, conf := merge3(base, ours, ours); len(conf) != 0 || got != ours {
		t.Fatalf("same change: %v", conf)
	}
	// Added lines on both sides in different places.
	ours3 := "a\nmodparam(\"tm\", \"fr_timer\", 5000)\nmodparam(\"tm\", \"fr_inv_timer\", 90000)\nb\nc\n#!define DOMAIN \"x\"\nd\n"
	theirs3 := "a\nmodparam(\"tm\", \"fr_timer\", 5000)\nb\nc\n#!define DOMAIN \"x\"\n#!define WITH_X\nd\n"
	got, conf = merge3(base, ours3, theirs3)
	want = "a\nmodparam(\"tm\", \"fr_timer\", 5000)\nmodparam(\"tm\", \"fr_inv_timer\", 90000)\nb\nc\n#!define DOMAIN \"x\"\n#!define WITH_X\nd\n"
	if len(conf) != 0 || got != want {
		t.Fatalf("insertions: %v\n%s", conf, got)
	}
}
