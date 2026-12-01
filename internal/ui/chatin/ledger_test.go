package chatin

import (
	"context"
	"image"
	"testing"
	"time"

	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/ui/anim"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// spin is a pane chat's spinner row item, in turn ("" for none).
func spin(turn, text string) session.Item {
	it := session.Item{ID: session.LiveStatus, Kind: session.KindSystem, Text: text}
	if turn != "" {
		it.TurnID = &turn
	}
	return it
}

// The status line says the agent's own spinner row while a turn runs,
// falls back to Working… with elapsed time when there is none, and puts
// what waits on the user over it.
func TestLedgerStatus(t *testing.T) {
	now := time.Date(2026, 11, 27, 13, 5, 13, 0, time.UTC)
	ago := func(d time.Duration) string { return now.Add(-d).Format(time.RFC3339Nano) }
	turn := "t1"
	for _, tc := range []struct {
		name string
		s    *session.Snapshot
		note string
		ok   bool
		msg  string
		tone string
	}{
		{"approval", &session.Snapshot{PendingApprovals: []session.Approval{{ID: "a1"}}}, "", false, "Waiting for approval", "yellow"},
		{"question", &session.Snapshot{PendingUserInputs: []session.InputRequest{{ID: "q1"}}}, "", false, "Waiting for answer", "yellow"},
		{"plan", &session.Snapshot{PlanApproval: &session.PlanApproval{ID: "p1"}}, "", false, "Waiting for plan review", "yellow"},
		{"limit", &session.Snapshot{UsageLimit: &session.UsageLimit{Label: "5-hour"}}, "", false, "Usage limit reached", "yellow"},
		{"working", &session.Snapshot{SessionState: session.StateRunning, Running: true}, "", false, "Working…", "muted"},
		{"working-under-1s", &session.Snapshot{SessionState: session.StateRunning, Running: true, Turns: []session.TurnSummary{{ID: turn, State: session.TurnRunning, StartedAt: ago(400 * time.Millisecond)}}}, "", false, "Working…", "muted"},
		{"working-turn-sec", &session.Snapshot{SessionState: session.StateRunning, Running: true, Turns: []session.TurnSummary{{ID: turn, State: session.TurnRunning, StartedAt: ago(13 * time.Second)}}}, "", false, "Working… 13s", "muted"},
		{"working-turn-min", &session.Snapshot{SessionState: session.StateRunning, Running: true, Turns: []session.TurnSummary{{ID: turn, State: session.TurnRunning, StartedAt: ago(2*time.Minute + 5*time.Second)}}}, "", false, "Working… 2m 05s", "muted"},
		{"working-turn-hour", &session.Snapshot{SessionState: session.StateRunning, Running: true, Turns: []session.TurnSummary{{ID: turn, State: session.TurnRunning, StartedAt: ago(time.Hour + 5*time.Minute)}}}, "", false, "Working… 1h 05m", "muted"},
		{"working-prompt-stamp", &session.Snapshot{SessionState: session.StateRunning, Running: true, Content: []session.Item{{ID: "p1", Kind: session.KindUserPrompt, CreatedAt: ago(9 * time.Second)}}}, "", false, "Working… 9s", "muted"},
		{"working-item-stamp", &session.Snapshot{SessionState: session.StateRunning, Running: true, Content: []session.Item{{ID: "p1", Kind: session.KindUserPrompt, CreatedAt: ago(20 * time.Second)}, {ID: "c1", Kind: session.KindToolCall, CreatedAt: ago(7 * time.Second)}}}, "", false, "Working… 7s", "muted"},
		{"working-updated-at", &session.Snapshot{SessionState: session.StateRunning, Running: true, UpdatedAt: ago(4 * time.Second)}, "", false, "Working… 4s", "muted"},
		{"spinner", &session.Snapshot{SessionState: session.StateRunning, Running: true, Turns: []session.TurnSummary{{ID: turn, State: session.TurnRunning, StartedAt: ago(13 * time.Second)}}, Live: []session.Item{spin("t1", "Nesting… 9s · ↓ 232 tokens")}}, "", false, "Nesting… 9s · ↓ 232 tokens", "muted"},
		{"compaction", &session.Snapshot{SessionState: session.StateRunning, Running: true, Live: []session.Item{spin("", "Compacting conversation… 7s")}}, "", false, "Working…", "muted"},
		{"spinner-approval", &session.Snapshot{SessionState: session.StateRunning, Running: true, PendingApprovals: []session.Approval{{ID: "a1"}}, Live: []session.Item{spin("t1", "Nesting… 9s")}}, "", false, "Waiting for approval", "yellow"},
		{"spinner-idle", &session.Snapshot{SessionState: session.StateReady, Live: []session.Item{spin("t1", "Nesting… 9s")}}, "", false, "", ""},
		{"idle", &session.Snapshot{SessionState: session.StateReady}, "", false, "", ""},
		{"error-note", &session.Snapshot{SessionState: session.StateReady}, "Failed to attach", false, "Failed to attach", "red"},
		{"ok-note", &session.Snapshot{SessionState: session.StateReady}, "Kept files", true, "Kept files", "muted"},
	} {
		_, msg, tone, _ := ledgerStatus(tc.s, tc.note, tc.ok, now)
		if msg != tc.msg || tone != tc.tone {
			t.Errorf("%s: got (%q, %q), want (%q, %q)", tc.name, msg, tone, tc.msg, tc.tone)
		}
	}

	// Under reduce_motion the spinner holds still, so the fallback elapsed
	// timer schedules a 1 Hz wakeup on the next whole second. With motion on,
	// the spinner asks for the next frame.
	anim.SetReduced(true)
	defer anim.SetReduced(false)
	th := theme.Dark()
	var c Composer
	var r input.Router
	var ops op.Ops
	snap := &session.Snapshot{
		SessionID: "c1", SessionState: session.StateRunning, Running: true,
		Turns: []session.TurnSummary{{ID: turn, State: session.TurnRunning, StartedAt: ago(13*time.Second + 300*time.Millisecond)}},
	}
	gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(800, 200)), Now: now}
	c.Layout(gtx, th, Env{Chat: "c1", Snap: snap, Width: 760, Ledger: true})
	r.Frame(&ops)
	wake, ok := r.WakeupTime()
	if !ok {
		t.Fatal("fallback status did not schedule a wakeup for the next second")
	}
	if d := wake.Sub(now); d != 700*time.Millisecond {
		t.Fatalf("fallback wakeup in %v, want 700ms (next second boundary)", d)
	}
	anim.SetReduced(false)
	ops.Reset()
	c.Layout(gtx, th, Env{Chat: "c1", Snap: snap, Width: 760, Ledger: true})
	r.Frame(&ops)
	if wake, ok := r.WakeupTime(); !ok || wake.After(now) {
		t.Fatalf("spinner wakeup = (%v, %v), want the next frame so it turns", wake, ok)
	}
}

func TestLedgerComposerLayoutAndAttach(t *testing.T) {
	th := theme.Dark()
	used, maxTok := int64(71_000), int64(200_000)
	mdl, eff := "claude-opus-5-5", "high"
	snap := &session.Snapshot{
		SessionID:      "c1",
		Provider:       model.ProviderClaude,
		SessionState:   session.StateReady,
		PermissionMode: ModeAccept,
		Model:          &mdl,
		Effort:         &eff,
		Usage:          &session.Usage{ContextTokens: &used, MaxTokens: &maxTok},
	}
	var c Composer
	readCh := make(chan struct{}, 1)
	env := Env{
		Chat:      "c1",
		Snap:      snap,
		Width:     894,
		Focus:     true,
		Ledger:    true,
		Images:    true,
		Commands:  true,
		Branch:    "chat-ledger",
		Mentions:  func(string) []string { return []string{"main.go"} },
		ReadImage: func(context.Context) ([]byte, error) { readCh <- struct{}{}; return pngOf(4, 4), nil },
	}
	var ops op.Ops
	draw := func() layout.Dimensions {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(1100, 300)), Now: time.Now()}
		return c.Layout(gtx, th, env)
	}
	d := draw()
	if d.Size.Y <= 0 {
		t.Fatalf("Ledger composer drew zero height: %v", d.Size)
	}

	// Clicking the round + attach button opens its popover; clicking Mention inserts @.
	c.attachBtn.Click()
	draw()
	if !c.menu || c.which != &c.attachBtn {
		t.Fatal("attach button did not open attach menu")
	}
	c.click("attach:file").Click()
	draw()
	if c.Text() != "@" {
		t.Fatalf("attach file inserted %q, want @", c.Text())
	}

	// Clicking Send with text emits proto.ChatSend just like Column.
	c.SetText("hello ledger")
	c.sendBtn.Click()
	draw()
	msgs := c.Messages()
	if len(msgs) != 1 {
		t.Fatalf("messages = %d, want 1", len(msgs))
	}
	if send, ok := msgs[0].(proto.ChatSend); !ok || send.Text != "hello ledger" {
		t.Fatalf("unexpected message %#v", msgs[0])
	}

	// Clicking Paste image in attach menu triggers ReadImage.
	c.attachBtn.Click()
	draw()
	c.click("attach:image").Click()
	draw()
	select {
	case <-readCh:
	case <-time.After(time.Second):
		t.Fatal("Paste image did not call ReadImage")
	}

	// Unknown post-compaction usage renders the empty track meter without panicking.
	snap.Usage = &session.Usage{MaxTokens: &maxTok}
	if d := draw(); d.Size.Y <= 0 {
		t.Fatalf("Ledger composer with unknown meter drew zero height: %v", d.Size)
	}
	_ = key.NameReturn
}
