package gitstat

import (
	"context"
	"strings"
	"testing"
)

func TestCheckpointRetentionKeepsPairedEnds(t *testing.T) {
	parallel(t)
	dir := repo(t)
	ctx := context.Background()
	var starts, ends []string
	for range KeepTurns + 1 {
		start, err := CheckpointWithRetention(ctx, dir, "w1", 0)
		if err != nil {
			t.Fatal(err)
		}
		end, err := EndTurn(ctx, dir, "w1")
		if err != nil {
			t.Fatal(err)
		}
		starts, ends = append(starts, start), append(ends, end)
	}
	bounds, err := CheckpointBounds(ctx, dir, "w1")
	if err != nil || len(bounds) != KeepTurns+1 || bounds[starts[0]] != ends[0] {
		t.Fatalf("unlimited retention: %v, %v", bounds, err)
	}

	last, err := CheckpointWithRetention(ctx, dir, "w1", 2)
	if err != nil {
		t.Fatal(err)
	}
	bounds, err = CheckpointBounds(ctx, dir, "w1")
	if end, found := bounds[last]; err != nil || len(bounds) != 2 || bounds[starts[KeepTurns]] != ends[KeepTurns] || !found || end != "" {
		t.Fatalf("bounded retention: %v, %v", bounds, err)
	}
	if refs := runGit(t, dir, "for-each-ref", "--format=%(refname)", "refs/pitwall/turns/w1/1-end"); refs != "" {
		t.Errorf("orphaned end ref: %q", refs)
	}
}

func TestRewindDropsReplayedAndFutureEnds(t *testing.T) {
	parallel(t)
	dir := repo(t)
	ctx := context.Background()
	starts := turnsIn(t, dir,
		func() { writeFile(t, dir, "one.txt", "one\n") },
		func() { writeFile(t, dir, "two.txt", "two\n") },
		func() { writeFile(t, dir, "three.txt", "three\n") })
	if _, err := RewindTurn(ctx, dir, "w", starts[1], false); err != nil {
		t.Fatal(err)
	}
	refs := runGit(t, dir, "for-each-ref", "--format=%(refname)", "refs/pitwall/turns/w")
	for _, gone := range []string{"/2-end", "/3-end", "/end"} {
		if strings.Contains(refs, gone) {
			t.Errorf("rewind left %s: %s", gone, refs)
		}
	}
	if !strings.Contains(refs, "/1-end") {
		t.Errorf("rewind lost the older turn end: %s", refs)
	}
}

func TestEndTurnAtSkipsOldAndMissingCheckpoints(t *testing.T) {
	parallel(t)
	dir := repo(t)
	ctx := context.Background()
	starts := turnsIn(t, dir, func() { writeFile(t, dir, "one.txt", "one\n") })
	if _, err := Checkpoint(ctx, dir, "w"); err != nil {
		t.Fatal(err)
	}
	before := runGit(t, dir, "for-each-ref", "refs/pitwall/turns/w")
	for _, rev := range []string{"", starts[0]} {
		if end, err := EndTurnAt(ctx, dir, "w", rev); err != nil || end != "" {
			t.Errorf("EndTurnAt %q = %q, %v", rev, end, err)
		}
	}
	if after := runGit(t, dir, "for-each-ref", "refs/pitwall/turns/w"); after != before {
		t.Fatalf("stale end changed refs:\n%s", after)
	}
}
