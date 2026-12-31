package fleet

import (
	"encoding/json"
	"reflect"
	"strings"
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

// TestSnapshotWorkerFacts: a snapshot carries a worker's CI send-backs, its
// state history and its waiting sign-off, cut and redacted, and leaves the
// keys out for a worker with none of them.
func TestSnapshotWorkerFacts(t *testing.T) {
	at := time.Date(2026, 12, 31, 9, 0, 0, 0, time.UTC)
	secret := "ghp_" + strings.Repeat("a1B2", 9)
	history := []model.WorkerEvent{{State: model.LaneWorking, At: at}}
	for i := 1; i < maxLaneHistory+3; i++ {
		history = append(history, model.WorkerEvent{State: []model.LaneState{model.LaneWorking, model.LaneIdle}[i%2], At: at.Add(time.Duration(i) * time.Minute)})
	}
	lane := model.Lane{CISent: 2, CISentAt: at, SignOff: &model.StageSignOff{
		NextAgent: "frontend", Spec: "design/ENG-1.md", Summary: "token " + secret + " " + strings.Repeat("é", 2*maxSignOffText),
		Report: "the whole report", Images: []string{"design/a.png", "design/" + secret + ".png"}, MoreImages: true, OpenedAt: at,
	}}
	st := model.State{
		Sessions: []model.Session{{ID: "s", Name: "work"}},
		Workspaces: []model.Workspace{
			{ID: "o", SessionID: "s", Name: "lead", RepoRoot: "/r"},
			{ID: "w", SessionID: "s", Parent: "o", Name: "designer", RepoRoot: "/r", Lane: lane},
			{ID: "quiet", SessionID: "s", Parent: "o", Name: "quiet", RepoRoot: "/r"},
		},
		WorkerHistory: map[string][]model.WorkerEvent{"w": history},
	}
	lanes := map[string]*Lane{}
	for _, l := range SnapshotOfAt(st, "s", at).Graph.Lanes() {
		lanes[l.ID] = l
	}
	l := lanes["w"]
	if l.CISent != 2 || !l.CISentAt.Equal(at) {
		t.Errorf("CI send-backs = %d at %v", l.CISent, l.CISentAt)
	}
	if len(l.History) != maxLaneHistory || !l.HistoryCut || l.History[maxLaneHistory-1] != history[len(history)-1] {
		t.Errorf("history has %d events, cut %v, want the newest %d and cut", len(l.History), l.HistoryCut, maxLaneHistory)
	}
	so := l.SignOff
	if so == nil || so.Next != "frontend" || so.Spec != "design/ENG-1.md" || !so.OpenedAt.Equal(at) || len(so.Files) != 2 || so.Files[0] != "design/a.png" || !so.FilesCut {
		t.Fatalf("sign-off = %+v", so)
	}
	if n := len([]rune(so.Summary)); n != maxSignOffText || !so.SummaryCut {
		t.Errorf("summary has %d characters, cut %v", n, so.SummaryCut)
	}
	wire, _ := json.Marshal(l)
	if strings.Contains(string(wire), secret) || strings.Contains(string(wire), "the whole report") {
		t.Errorf("the lane shows a secret or the whole report: %s", wire)
	}
	wire, _ = json.Marshal(lanes["quiet"])
	for _, key := range []string{"CISent", "History", "SignOff"} {
		if strings.Contains(string(wire), `"`+key) {
			t.Errorf("a worker without %s has the key: %s", key, wire)
		}
	}

	st.Workspaces[1].Lane.PendingAdvance = &model.StageAdvance{TargetIndex: 1}
	for _, l := range SnapshotOfAt(st, "s", at).Graph.Lanes() {
		if l.SignOff != nil {
			t.Error("a signed-off design still waits")
		}
	}
}
