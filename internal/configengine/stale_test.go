package configengine

import (
	"context"
	"errors"
	"testing"

	"github.com/paulmataruso/easyims/internal/jobs"
)

// A hand edit of a neighbouring line doesn't make the draft stale: it is
// rebased onto the live file, and applying keeps the hand edit.
func TestDraftFollowsHandEdit(t *testing.T) {
	r := newRollbackEnv(t)
	ctx := context.Background()
	r.agent.set(r.main, "backend: native\nworkers: 2\ncpu_affinity: [2, 3]\n")
	r.record(t)
	if err := r.e.PutDraftFile(ctx, r.comp, r.main, "backend: dpdk\nworkers: 2\ncpu_affinity: [2, 3]\n", 0); err != nil {
		t.Fatal(err)
	}
	// Someone edits the lines the draft left alone.
	r.agent.set(r.main, "backend: native\nworkers: 4\ncpu_affinity: [4, 5]\n")
	want := "backend: dpdk\nworkers: 4\ncpu_affinity: [4, 5]\n"

	fc, err := r.e.File(ctx, r.comp, r.main)
	if err != nil {
		t.Fatal(err)
	}
	if fc.Draft == nil || *fc.Draft != want || !fc.Rebased || len(fc.Conflicts) != 0 {
		t.Fatalf("file view: %+v", fc)
	}
	rv, err := r.e.Review(ctx, r.comp)
	if err != nil {
		t.Fatal(err)
	}
	if rv.Conflicts || len(rv.Files) != 1 || !rv.Files[0].Rebased || rv.Files[0].Modified != want {
		t.Fatalf("review: %+v", rv)
	}
	id, err := r.e.Apply(ctx, ApplyRequest{Component: r.comp, ActorName: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	if j := r.wait(t, id); j.Status != jobs.StatusSucceeded {
		t.Fatalf("apply %s: %s", j.Status, j.Error)
	}
	if got := r.agent.get(r.main); got != want {
		t.Fatalf("live file after apply: %q", got)
	}
}

// A hand edit of the same line is a conflict that needs an answer; each
// answer keeps or replaces just that line.
func TestDraftConflictNeedsAnswer(t *testing.T) {
	for _, choice := range []string{ChoiceLive, ChoiceMine} {
		t.Run(choice, func(t *testing.T) {
			r := newRollbackEnv(t)
			ctx := context.Background()
			r.agent.set(r.main, "a: 1\nkeep: x\nc: 3\n")
			r.record(t)
			if err := r.e.PutDraftFile(ctx, r.comp, r.main, "a: draft\nkeep: x\nc: draft\n", 0); err != nil {
				t.Fatal(err)
			}
			r.agent.set(r.main, "a: hand\nkeep: x\nc: 3\n")

			rv, err := r.e.Review(ctx, r.comp)
			if err != nil {
				t.Fatal(err)
			}
			if !rv.Conflicts || len(rv.Files[0].Conflicts) != 1 {
				t.Fatalf("review: %+v", rv)
			}
			cf := rv.Files[0].Conflicts[0]
			if cf.Live != "a: hand\n" || cf.Mine != "a: draft\n" {
				t.Fatalf("conflict: %+v", cf)
			}
			if _, err := r.e.Apply(ctx, ApplyRequest{Component: r.comp, ActorName: "alice"}); !errors.Is(err, ErrUnresolved) {
				t.Fatalf("apply without an answer: %v", err)
			}
			if r.agent.get(r.main) != "a: hand\nkeep: x\nc: 3\n" {
				t.Fatal("a refused apply wrote the file")
			}
			id, err := r.e.Apply(ctx, ApplyRequest{Component: r.comp, ActorName: "alice",
				Resolutions: map[string]map[string]string{r.main: {cf.ID: choice}}})
			if err != nil {
				t.Fatal(err)
			}
			if j := r.wait(t, id); j.Status != jobs.StatusSucceeded {
				t.Fatalf("apply %s: %s", j.Status, j.Error)
			}
			want := "a: hand\nkeep: x\nc: draft\n"
			if choice == ChoiceMine {
				want = "a: draft\nkeep: x\nc: draft\n"
			}
			if got := r.agent.get(r.main); got != want {
				t.Fatalf("live file: %q, want %q", got, want)
			}
		})
	}
}
