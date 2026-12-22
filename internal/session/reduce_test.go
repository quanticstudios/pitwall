package session

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
)

// step reduces e on s, applies the deltas as the chat loop would, and
// returns the result and the delta types.
func step(t *testing.T, s Snapshot, e Event) (Snapshot, []DeltaType) {
	t.Helper()
	var types []DeltaType
	seq := int64(1)
	for _, d := range Reduce(s, e) {
		types = append(types, d.Type)
		d.Version, d.SessionID, d.Seq, d.Revision, d.UpdatedAt = DeltaVersion, s.SessionID, seq+1, s.Revision+1, e.CreatedAt
		if d.Snapshot != nil {
			d.Snapshot.Revision, d.Snapshot.UpdatedAt = d.Revision, d.UpdatedAt
		}
		n, err := Apply(&s, seq, d)
		if err != nil {
			t.Fatalf("%s: %v", d.Type, err)
		}
		s, seq = n, seq+1
	}
	return s, types
}

func base(p model.Provider) Snapshot {
	return Snapshot{SessionID: "c1", PaneID: "c1", WorkspaceID: "w1", Provider: p, SessionState: StateRunning, Running: true, RuntimeGeneration: 1}
}

func running(s Snapshot, id string) Snapshot {
	s.Turns = append(s.Turns, TurnSummary{ID: id, Provider: s.Provider, StartedAt: "t0", State: TurnRunning})
	return s
}

func TestReduceExit(t *testing.T) {
	for _, tc := range []struct {
		code      *int
		turnState string
		state     string
	}{
		{nil, TurnInterrupted, StateStopped},
		{ptr(0), TurnInterrupted, StateStopped},
		{ptr(1), TurnFailed, StateError},
	} {
		s := running(base(model.ProviderClaude), "t1")
		s.PendingApprovals = []Approval{{ID: "r1", RequestType: RequestPlan}}
		s.PlanApproval = &PlanApproval{ID: "r1"}
		n, _ := step(t, s, Event{Type: EventExited, CreatedAt: "t9", ExitCode: tc.code})
		if n.Turns[0].State != tc.turnState || n.Turns[0].CompletedAt == nil || *n.Turns[0].CompletedAt != "t9" {
			t.Errorf("exit %v: turn %+v, want %s at t9", tc.code, n.Turns[0], tc.turnState)
		}
		if n.SessionState != tc.state || n.Running || len(n.PendingApprovals) != 0 || n.PlanApproval != nil {
			t.Errorf("exit %v: state %s running %v approvals %v plan %v", tc.code, n.SessionState, n.Running, n.PendingApprovals, n.PlanApproval)
		}
	}
}

func TestReduceTurnStartedBindsPrompts(t *testing.T) {
	s := running(base(model.ProviderClaude), "t1")
	s.Content = []Item{
		{ID: "p1", Kind: KindUserPrompt, TurnID: ptr("t1"), UpdatedAt: "a"},
		{ID: "p2", Kind: KindUserPrompt, TurnID: ptr("t1"), UpdatedAt: "b"}, // sent mid-turn, held by the agent
		{ID: "p3", Kind: KindUserPrompt, UpdatedAt: "c"},                    // sent between turns
	}
	s.Turns[0].State = TurnCompleted
	n, _ := step(t, s, Event{Type: EventTurnStarted, CreatedAt: "t5", TurnID: "t2", QueuedSendCount: 1})
	var got []string
	for _, it := range n.Content {
		got = append(got, *it.TurnID+"@"+it.UpdatedAt)
	}
	if want := []string{"t1@a", "t2@b", "t2@t5"}; !reflect.DeepEqual(got, want) {
		t.Errorf("prompts %v, want %v", got, want)
	}
	if n.SessionState != StateRunning || len(n.Turns) != 2 || n.Turns[1].State != TurnRunning {
		t.Errorf("state %s turns %+v", n.SessionState, n.Turns)
	}
}

func TestReduceCoalescesAssistantText(t *testing.T) {
	for _, tc := range []struct {
		provider model.Provider
		items    int
	}{
		{model.ProviderClaude, 1},
		{model.ProviderCodex, 2},       // Codex messages stay apart
		{model.ProviderAntigravity, 2}, // Antigravity messages stay apart
	} {
		s := running(base(tc.provider), "t1")
		s, _ = step(t, s, Event{Type: EventContent, CreatedAt: "1", Kind: KindAssistantText, ItemID: "a", Text: "One."})
		s, types := step(t, s, Event{Type: EventContent, CreatedAt: "2", Kind: KindAssistantText, ItemID: "b", Text: " Two."})
		if len(s.Content) != tc.items {
			t.Errorf("%s: %d items (%v), want %d", tc.provider, len(s.Content), types, tc.items)
		}
		if tc.items == 1 && (s.Content[0].Text != "One. Two." || types[0] != DeltaItemTextAppend) {
			t.Errorf("%s: %q via %v", tc.provider, s.Content[0].Text, types)
		}
	}
}

func TestReduceTool(t *testing.T) {
	call := func(status string, exit *int, cmd string) *ToolCall {
		return &ToolCall{CallID: "c", Command: cmd, ExitCode: exit, Input: json.RawMessage(`{}`), Status: status, ToolName: "Bash"}
	}
	s := running(base(model.ProviderClaude), "t1")
	s, _ = step(t, s, Event{Type: EventContent, CreatedAt: "1", Kind: KindToolCall, ItemID: "c", Tool: call("running", nil, "ls")})
	for _, tc := range []struct {
		tool *ToolCall
		want []DeltaType
	}{
		{call("failed", nil, "ls"), []DeltaType{DeltaToolEnd}},
		{call("running", nil, "ls -a"), []DeltaType{DeltaItemPatch}},
		{call("completed", ptr(2), "ls -a"), []DeltaType{DeltaItemPatch}}, // with another change, one patch
	} {
		e := Event{Type: EventContent, CreatedAt: "2", Kind: KindToolCall, ItemID: "c", Tool: tc.tool}
		n, types := step(t, s, e)
		want := *tc.tool // stamped as aide's withToolTimes does
		want.StartedAt = "1"
		if want.Status != "running" {
			want.EndedAt = "2"
		}
		if !reflect.DeepEqual(types, tc.want) || !reflect.DeepEqual(*n.Content[0].Tool, want) || n.Content[0].UpdatedAt != "2" {
			t.Errorf("%+v: %v gives %+v, want %v", tc.tool, types, n.Content[0], tc.want)
		}
	}
}

// TestReduceBackground: a background call that ended stays ended through
// output that says it runs, takes the end its provider reports, and gives
// nothing to a new call that has its id.
func TestReduceBackground(t *testing.T) {
	type ev struct{ status, background, want string }
	for name, evs := range map[string][]ev{
		"late output":         {{"completed", "running", "running"}, {"completed", "killed", "killed"}, {"completed", "running", "killed"}},
		"finished at a stop":  {{"completed", "running", "running"}, {"completed", "killed", "killed"}, {"completed", "running", "killed"}, {"completed", "completed", "completed"}, {"completed", "running", "completed"}},
		"id used again":       {{"completed", "killed", "killed"}, {"running", "", ""}, {"completed", "running", "running"}, {"completed", "killed", "killed"}},
		"ordinary call":       {{"completed", "completed", "completed"}, {"running", "", ""}, {"completed", "", ""}},
		"ordinary call, done": {{"completed", "killed", "killed"}, {"completed", "", ""}},
	} {
		s := running(base(model.ProviderClaude), "t1")
		for i, e := range evs {
			s, _ = step(t, s, Event{Type: EventContent, CreatedAt: fmt.Sprint(i), Kind: KindToolCall, ItemID: "c",
				Tool: &ToolCall{CallID: "c", ToolName: "Bash", Input: json.RawMessage(`{}`), Status: e.status, Background: e.background}})
			if got := s.Content[0].Tool; got.Background != e.want || got.Status != e.status {
				t.Errorf("%s, event %d: %s %q, want %s %q", name, i, got.Status, got.Background, e.status, e.want)
			}
		}
	}
}

func TestReduceRequestReopened(t *testing.T) {
	s := running(base(model.ProviderCodex), "t1")
	s, _ = step(t, s, Event{Type: EventRequestOpened, CreatedAt: "1", RequestID: "r", Detail: "one"})
	n, types := step(t, s, Event{Type: EventRequestOpened, CreatedAt: "2", RequestID: "r", Detail: "two"})
	if !reflect.DeepEqual(types, []DeltaType{DeltaSnapshot}) || len(n.PendingApprovals) != 1 || *n.PendingApprovals[0].Detail != "two" {
		t.Errorf("%v: %+v", types, n.PendingApprovals)
	}
	n, _ = step(t, n, Event{Type: EventRequestResolved, CreatedAt: "3", RequestID: "r"})
	if n.SessionState != StateRunning || n.Detail != nil {
		t.Errorf("after resolve: %s %v", n.SessionState, n.Detail)
	}
}

func TestReduceIgnores(t *testing.T) {
	for _, e := range []Event{{Type: EventLimit, Limit: &Limit{}}, {Type: EventResumeID, ResumeID: "x"}, {Type: "something.new"}} {
		if ds := Reduce(base(model.ProviderClaude), e); ds != nil {
			t.Errorf("%s: %v", e.Type, ds)
		}
	}
}

func TestSummarize(t *testing.T) {
	m := func(model string, in int64, cost *float64) ModelUsage {
		return ModelUsage{Model: ptr(model), InputTokens: in, OutputTokens: 1, CachedInputTokens: ptr[int64](in), EstimatedCostUSD: cost}
	}
	reports := []UsageReport{
		// One scope reports cumulative totals: the larger counts once.
		{ID: "1", ScopeID: "q1", Provider: "claude", RuntimeGeneration: 1, Models: []ModelUsage{m("a", 10, ptr(0.1))}, EstimatedCostUSD: ptr(0.1)},
		{ID: "2", ScopeID: "q1", Provider: "claude", RuntimeGeneration: 1, Models: []ModelUsage{m("a", 30, ptr(0.3))}, EstimatedCostUSD: ptr(0.3)},
		// Another scope adds, and its unknown cost leaves the total incomplete.
		{ID: "3", ScopeID: "q2", Provider: "claude", RuntimeGeneration: 1, Models: []ModelUsage{m("a", 5, nil)}},
	}
	got := summarize(reports)
	if got.InputTokens != 35 || got.OutputTokens != 2 || *got.CachedInputTokens != 35 || got.EstimatedCostUSD != 0.3 || got.IsCostComplete || len(got.Models) != 1 || got.Models[0].EstimatedCostUSD != nil {
		b, _ := json.Marshal(got)
		t.Errorf("summary %s", b)
	}
}

func TestReduceUsageLimit(t *testing.T) {
	reset := time.Date(2030, 1, 1, 19, 0, 0, 0, time.UTC)
	for _, provider := range []model.Provider{model.ProviderClaude, model.ProviderCodex} {
		s := base(provider)
		n, types := step(t, s, Event{Type: EventLimit, CreatedAt: Stamp(reset), Limit: &Limit{Rejected: true, Resets: reset, Windows: []LimitWindow{{Minutes: 300, Used: 100, Resets: reset}}}})
		if n.UsageLimit == nil || n.UsageLimit.Provider != provider || n.UsageLimit.Label != "5-hour limit" || n.UsageLimit.ResetsAt == nil || *n.UsageLimit.ResetsAt != Stamp(reset) || !slices.Equal(types, []DeltaType{DeltaLimit}) {
			t.Fatalf("limit: %+v %v", n.UsageLimit, types)
		}
		if s.UsageLimit != nil {
			t.Fatal("mutated previous snapshot")
		}
		n, _ = step(t, n, Event{Type: EventTurnCompleted, State: TurnFailed, CreatedAt: Stamp(reset)})
		if n.UsageLimit == nil {
			t.Fatal("lost the limit at the failed turn")
		}
		n, _ = step(t, n, Event{Type: EventTurnStarted, TurnID: "resume", CreatedAt: Stamp(reset)})
		if n.UsageLimit != nil {
			t.Fatal("next turn kept the limit")
		}
		n, _ = step(t, n, Event{Type: EventLimit, CreatedAt: Stamp(reset), Limit: &Limit{Rejected: true}})
		if n.UsageLimit == nil || n.UsageLimit.ResetsAt != nil {
			t.Fatal("unknown reset must be null")
		}
	}
}

// Commands and the provider's model and mode reach the snapshot as one
// session.patch, survive Apply and a JSON round trip, and an empty list
// removes the key.
func TestReduceCommandsAndSettings(t *testing.T) {
	cmds := []Command{{Name: "review", Description: "Review the diff", Hint: "[target]"}, {Name: "config", Terminal: true}}
	s, types := step(t, base(model.ProviderClaude), Event{Type: EventCommands, CreatedAt: "t1", Commands: cmds})
	if !slices.Equal(types, []DeltaType{DeltaSessionPatch}) || !reflect.DeepEqual(s.Commands, cmds) {
		t.Fatalf("commands: %v %+v", types, s.Commands)
	}
	s, types = step(t, s, Event{Type: EventSettings, CreatedAt: "t2", Model: "acme-large", Mode: "plan"})
	if !slices.Equal(types, []DeltaType{DeltaSessionPatch}) || s.Model == nil || *s.Model != "acme-large" ||
		s.PermissionMode != "plan" || s.InteractionMode != "plan" || !reflect.DeepEqual(s.Commands, cmds) {
		t.Fatalf("settings: %v %+v", types, s)
	}
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var back Snapshot
	if err = json.Unmarshal(b, &back); err != nil || !reflect.DeepEqual(back.Commands, cmds) {
		t.Fatalf("round trip: %v %+v", err, back.Commands)
	}
	if _, types = step(t, s, Event{Type: EventCommands, CreatedAt: "t3", Commands: cmds}); !slices.Equal(types, []DeltaType{DeltaSessionPatch}) {
		t.Fatalf("unchanged: %v", types)
	}
	if d := Reduce(s, Event{Type: EventCommands, CreatedAt: "t3", Commands: cmds}); len(d[0].Set) > 0 && string(d[0].Set) != "{}" || d[0].Unset != nil {
		t.Fatalf("unchanged commands patch: %s %v", d[0].Set, d[0].Unset)
	}
	s, _ = step(t, s, Event{Type: EventCommands, CreatedAt: "t4"})
	if s.Commands != nil || s.PermissionMode != "plan" {
		t.Fatalf("cleared: %+v", s)
	}
}

func TestPatchSnapshotCoversAllFields(t *testing.T) {
	// Ensure every Snapshot JSON key is handled directly by setSnapshotField/unsetSnapshotField
	// rather than falling into Extra.
	for k := range snapshotKeys {
		var s Snapshot
		var extra bool
		_ = setSnapshotField(&s, k, json.RawMessage("null"), func() { extra = true })
		if extra {
			t.Errorf("setSnapshotField missed Snapshot key %q", k)
		}
		unsetSnapshotField(&s, k, func() { extra = true })
		if extra {
			t.Errorf("unsetSnapshotField missed Snapshot key %q", k)
		}
	}
}

// BenchmarkStream measures Reduce, Apply, JSON marshaling, and session patching
// while streaming tokens onto a long conversation with 500 historical items.
func BenchmarkStream(b *testing.B) {
	s := running(base(model.ProviderClaude), "t500")
	bigOut := strings.Repeat("line of build output in tool call\n", 100)
	for i := range 500 {
		id := fmt.Sprintf("item-%d", i)
		s.Content = append(s.Content, Item{
			ID:        id,
			Kind:      KindToolCall,
			Provider:  ptr(model.ProviderClaude),
			TurnID:    ptr("t1"),
			CreatedAt: "t0",
			UpdatedAt: "t0",
			Tool:      &ToolCall{CallID: id, ToolName: "Bash", Status: "completed", Output: bigOut, Input: json.RawMessage(`{"command":"go test ./..."}`)},
		})
	}
	s.Content = append(s.Content, Item{
		ID:        "stream-msg",
		Kind:      KindAssistantText,
		Provider:  ptr(model.ProviderClaude),
		TurnID:    ptr("t500"),
		Text:      "Starting reply: ",
		CreatedAt: "t1",
		UpdatedAt: "t1",
	})

	b.Run("ReduceApplyMarshal", func(b *testing.B) {
		cur := s
		var seq int64 = 1
		ev := Event{Type: EventContent, CreatedAt: "t2", ItemID: "stream-msg", Kind: KindAssistantText, Text: "token "}
		b.ResetTimer()
		for b.Loop() {
			ds := Reduce(cur, ev)
			for _, dl := range ds {
				dl.Version, dl.SessionID, dl.Seq, dl.Revision, dl.UpdatedAt = DeltaVersion, cur.SessionID, seq+1, cur.Revision+1, ev.CreatedAt
				if _, err := json.Marshal(dl); err != nil {
					b.Fatal(err)
				}
				n, err := Apply(&cur, seq, dl)
				if err != nil {
					b.Fatal(err)
				}
				cur, seq = n, seq+1
			}
			// Keep text bounded so string growth itself doesn't dominate long bench runs.
			if len(cur.Content[len(cur.Content)-1].Text) > 8192 {
				cur = s
				seq = 1
			}
		}
	})

	b.Run("SessionPatch", func(b *testing.B) {
		cur := s
		var seq int64 = 1
		patch := Delta{
			Version:   DeltaVersion,
			SessionID: cur.SessionID,
			Type:      DeltaSessionPatch,
			Set:       json.RawMessage(`{"model":"claude-sonnet-4-6","queuePaused":false}`),
		}
		b.ResetTimer()
		for b.Loop() {
			patch.Seq = seq + 1
			patch.Revision = cur.Revision + 1
			patch.UpdatedAt = "t2"
			n, err := Apply(&cur, seq, patch)
			if err != nil {
				b.Fatal(err)
			}
			cur, seq = n, seq+1
		}
	})
}
