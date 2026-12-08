package fleet

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
)

func TestFleetRingCycles(t *testing.T) {
	a, b, c := &Ring{Branch: "a"}, &Ring{Branch: "b"}, &Ring{Branch: "c"}
	a.Under, b.Under, c.Under = b, c, b
	seen := make(map[*Ring]bool)
	cutRingCycle(a, seen)
	cutRingCycle(b, seen)
	if a.Under != b || b.Under != c || c.Under != nil {
		t.Fatal("expected only the cyclic base link to be removed")
	}
	if _, err := json.Marshal(a); err != nil {
		t.Fatal(err)
	}
}

func TestSnapshotOfEvaluatesSilence(t *testing.T) {
	ended := time.Now().UTC().Add(-SilentAfter - time.Minute)
	st := model.State{
		Sessions: []model.Session{{ID: "s", Name: "work"}},
		Workspaces: []model.Workspace{
			{ID: "o", SessionID: "s", Name: "lead", RepoRoot: "/r"},
			{ID: "w", SessionID: "s", Parent: "o", Name: "worker", Branch: "eng-1-task", RepoRoot: "/r",
				Lane: model.Lane{Start: ended.Add(-5 * time.Minute)}},
		},
		Activities: []model.Activity{{WorkspaceID: "w", PaneID: "pw", Provider: model.ProviderClaude, State: model.StateCompleted, UpdatedAt: ended}},
		WorkerHistory: map[string][]model.WorkerEvent{
			"w": {{State: model.LaneWorking, At: ended.Add(-5 * time.Minute)}, {State: model.LaneIdle, At: ended}},
		},
	}

	before := SnapshotOfAt(st, "s", ended.Add(SilentAfter-time.Second))
	l := before.Graph.Lanes()[0]
	if l.Idle != IdleSilent || l.Silent || l.Attention != AttentionNone {
		t.Fatalf("before SilentAfter: idle=%q silent=%v att=%v", l.Idle, l.Silent, l.Attention)
	}

	at := SnapshotOfAt(st, "s", ended.Add(SilentAfter))
	l = at.Graph.Lanes()[0]
	if l.Idle != IdleSilent || !l.Silent || l.Attention != AttentionNeedsYou {
		t.Fatalf("at SilentAfter: idle=%q silent=%v att=%v", l.Idle, l.Silent, l.Attention)
	}

	later := SnapshotOfAt(st, "s", ended.Add(SilentAfter+30*time.Second))
	if !reflect.DeepEqual(at, later) {
		t.Fatalf("snapshot changed across silence polls:\nat:    %+v\nlater: %+v", at.Graph.Lanes()[0], later.Graph.Lanes()[0])
	}

	live := SnapshotOf(st, "s")
	l = live.Graph.Lanes()[0]
	if !l.Silent || l.Attention != AttentionNeedsYou {
		t.Fatalf("SnapshotOf live: silent=%v att=%v, want true/AttentionNeedsYou", l.Silent, l.Attention)
	}
}
