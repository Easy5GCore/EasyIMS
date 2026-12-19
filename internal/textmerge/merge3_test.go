package textmerge

import "testing"

func TestMerge3Table(t *testing.T) {
	cases := []struct {
		name               string
		base, ours, theirs string
		want               string
		conflicts          int
	}{
		{"neighbouring changes merge", "backend: native\nworkers: 2\ncpu_affinity: [2, 3]\n",
			"backend: dpdk\nworkers: 2\ncpu_affinity: [2, 3]\n",   // draft: line 1
			"backend: native\nworkers: 4\ncpu_affinity: [4, 5]\n", // live: lines 2-3
			"backend: dpdk\nworkers: 4\ncpu_affinity: [4, 5]\n", 0},
		{"same line differently", "a\nb\nc\n", "a\nX\nc\n", "a\nY\nc\n", "a\nX\nc\n", 1},
		{"same line same way", "a\nb\nc\n", "a\nX\nc\n", "a\nX\nc\n", "a\nX\nc\n", 0},
		{"one conflict among clean lines", "a\nb\nc\nd\n", "A\nB\nc\nd\n", "a\nBB\nC\nd\n", "A\nB\nC\nd\n", 1},
		{"adjacent clashing lines are one conflict", "a\nb\nc\n", "X\nY\nc\n", "P\nQ\nc\n", "X\nY\nc\n", 1},
		{"different line counts stay a conflict", "a\nb\nc\n", "a\nX\nY\nc\n", "a\nZ\nc\n", "a\nX\nY\nc\n", 1},
		{"one side only", "a\nb\n", "a\nb\n", "a\nZ\n", "a\nZ\n", 0},
		{"far apart", "a\nb\nc\nd\ne\n", "A\nb\nc\nd\ne\n", "a\nb\nc\nd\nE\n", "A\nb\nc\nd\nE\n", 0},
	}
	for _, c := range cases {
		got, conf := Merge3(c.base, c.ours, c.theirs)
		if got != c.want || len(conf) != c.conflicts {
			t.Errorf("%s: got %q with %d conflicts %v, want %q with %d", c.name, got, len(conf), conf, c.want, c.conflicts)
		}
	}
}

func TestMergePick(t *testing.T) {
	base, ours, theirs := "a\nb\nc\n", "a\nX\nc\n", "a\nY\nc\n"
	got, cs := Merge(base, ours, theirs, func(Conflict) bool { return false })
	if got != theirs || len(cs) != 1 {
		t.Fatalf("theirs: %q %v", got, cs)
	}
	if cs[0].Line != 2 || cs[0].Ours != "X\n" || cs[0].Theirs != "Y\n" || cs[0].ID == "" {
		t.Fatalf("conflict: %+v", cs[0])
	}
	got, cs2 := Merge(base, ours, theirs, func(Conflict) bool { return true })
	if got != ours || cs2[0].ID != cs[0].ID {
		t.Fatalf("ours: %q, id not stable", got)
	}
}

func TestMerge3SameChangeWithComment(t *testing.T) {
	base := "sgwu:\n  performance:\n    backend: native\n  pfcp:\n"
	ours := "sgwu:\n  performance:\n    backend: native\n    receive_buffer: 4194304   # raised by hand\n  pfcp:\n"
	theirs := "sgwu:\n  performance:\n    backend: native\n    receive_buffer: 4194304\n  pfcp:\n"
	got, conflicts := Merge3(base, ours, theirs)
	if len(conflicts) != 0 || got != ours {
		t.Fatalf("same setting, comment only on ours: got %q, conflicts %v", got, conflicts)
	}
	// A replaced line: ours keeps its comment when the values agree.
	base = "a: 1\nb: 2\n"
	got, conflicts = Merge3(base, "a: 1\nb: 3 # why\n", "a: 1\nb: 3\n")
	if len(conflicts) != 0 || got != "a: 1\nb: 3 # why\n" {
		t.Fatalf("replaced line: got %q, conflicts %v", got, conflicts)
	}
	// Different values are still a conflict, comment or not.
	if _, conflicts = Merge3(base, "a: 1\nb: 3 # why\n", "a: 1\nb: 4\n"); len(conflicts) != 1 {
		t.Fatalf("different values: conflicts %v", conflicts)
	}
}

func TestSameLine(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"x: 1\n", "x: 1\n", true},
		{"x: 1   # note\n", "x: 1\n", true},
		{"x: 1\t# note\n", "x: 1 # other\n", true},
		{"x: 1\n", "x: 2 # note\n", false},
		{"# one\n", "# two\n", false},
		{"\n", "  \n", false},
		{"url: http://h/#frag\n", "url: http://h/\n", false},
		{`x: "a # b"` + "\n", `x: "a` + "\n", false},
		{`x: "a # b" # c` + "\n", `x: "a # b"` + "\n", true},
	} {
		if got := sameLine(c.a, c.b); got != c.want {
			t.Errorf("sameLine(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}
