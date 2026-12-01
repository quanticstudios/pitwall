package crew

import (
	"slices"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/session"
)

func TestAxisSpanMaxCapsTicks(t *testing.T) {
	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	for _, ago := range []time.Duration{
		25 * time.Second,
		4 * time.Minute,
		22 * time.Minute,
		100 * time.Minute,
		5 * time.Hour,
		36 * time.Hour,
	} {
		span, ticks := AxisSpanMax(now.Add(-ago), now, 3)
		if span < ago {
			t.Errorf("ago=%v: span=%v < ago", ago, span)
		}
		if len(ticks) > 3 {
			t.Errorf("ago=%v: len(ticks)=%d (%v), want <= 3", ago, len(ticks), ticks)
		}
		if len(ticks) < 2 || ticks[len(ticks)-1] != "now" {
			t.Errorf("ago=%v: ticks=%v, want ending in now", ago, ticks)
		}
	}
	span, ticks := AxisSpanMax(now.Add(-22*time.Minute), now, 3)
	if span != 30*time.Minute || !slices.Equal(ticks, []string{"30m ago", "15m", "now"}) {
		t.Fatalf("30m capped ticks = (%v, %v), want (30m, [30m ago, 15m, now])", span, ticks)
	}
}

func TestQuestionOptionsAllowBlockedAndForms(t *testing.T) {
	answerable := func(a model.Activity) bool {
		return a.State == model.StatePendingApproval && a.Provider == model.ProviderClaude
	}
	w := &Worker{
		Worker:       model.Worker{ID: "w1", Name: "worker"},
		PaneID:       "p1",
		State:        model.LaneNeedsYou,
		AllowBlocked: "cannot confirm prompt",
		Activity: &model.Activity{
			PaneID:   "p1",
			Provider: model.ProviderClaude,
			State:    model.StatePendingApproval,
			Command:  "rm -rf /tmp/x",
		},
	}
	opts := QuestionOptions(w, true, true, answerable)
	if len(opts) != 2 || !opts[0].Approval || !opts[0].Allow || !opts[0].Disabled || !opts[1].Approval || opts[1].Allow || opts[1].Disabled {
		t.Fatalf("AllowBlocked options = %+v, want Allow disabled and Deny enabled", opts)
	}

	// Button-only form takes precedence and does not emit text answers.
	w.FormID = "f1"
	w.FormTitle = "Ship release?"
	w.FormButtons = []FormButton{{ID: "ship", Label: "Ship"}, {ID: "cancel", Label: "Cancel", Cancel: true}}
	opts = QuestionOptions(w, true, true, answerable)
	if len(opts) != 2 || opts[0].FormID != "f1" || opts[0].FormButtonID != "ship" || !opts[1].FormCancel {
		t.Fatalf("form options = %+v, want Ship + Cancel form buttons", opts)
	}
}

func TestPRBadge(t *testing.T) {
	if got, st := PRBadge(nil); got != "no PR" || st != model.LaneIdle {
		t.Fatalf("PRBadge(nil) = (%q, %q), want (no PR, idle)", got, st)
	}
	if got, st := PRBadge(&model.PR{Number: 617, State: model.PRMerged}); got != "#617 merged" || st != model.LaneMerged {
		t.Fatalf("merged badge = (%q, %q)", got, st)
	}
	if got, st := PRBadge(&model.PR{Number: 617, State: model.PROpen, Checks: []model.Check{{Name: "build", State: model.CheckPass}, {Name: "test", State: model.CheckPending}}}); got != "#617 CI 1/2" || st != model.LaneCI {
		t.Fatalf("pending badge = (%q, %q)", got, st)
	}
	if got, st := PRBadge(&model.PR{Number: 617, State: model.PROpen, Checks: []model.Check{{Name: "test", State: model.CheckFail}}}); got != "#617 CI 1 failed" || st != model.LaneFailed {
		t.Fatalf("failed badge = (%q, %q)", got, st)
	}
	if got, st := PRBadge(&model.PR{Number: 617, State: model.PROpen, Checks: []model.Check{{Name: "test", State: model.CheckPass}}}); got != "#617 1/1" || st != model.LaneMerged {
		t.Fatalf("passed badge = (%q, %q)", got, st)
	}
}

func TestChatPeekLines(t *testing.T) {
	turnID := "t1"
	snap := session.Snapshot{
		Turns: []session.TurnSummary{{ID: turnID, State: session.TurnRunning}},
		Content: []session.Item{
			{Kind: session.KindUserPrompt, TurnID: &turnID, Text: "fix tests"},
			{Kind: session.KindAssistantText, TurnID: &turnID, Text: "Updated the parser.\nRunning tests now."},
			{Kind: session.KindToolCall, TurnID: &turnID, Tool: &session.ToolCall{
				ToolName: "Bash",
				Status:   "running",
				Command:  "go test ./internal/crew",
			}},
		},
	}
	lines := ChatPeekLines(snap, 6)
	if len(lines) != 3 {
		t.Fatalf("peek lines = %+v, want 3", lines)
	}
	if lines[0].Text != "Updated the parser." || lines[1].Text != "Running tests now." {
		t.Fatalf("reply lines = %+v", lines[:2])
	}
	if lines[2].Text != "Running go test ./internal/crew" || lines[2].Tone != ToneBlue {
		t.Fatalf("tool line = %+v, want blue Running go test ./internal/crew", lines[2])
	}
}
