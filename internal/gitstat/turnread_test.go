package gitstat

import (
	"context"
	"testing"
)

func TestCheckpointRetentionKeepsPairedEnds(t *testing.T) {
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
