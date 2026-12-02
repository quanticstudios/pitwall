package panel

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gioui.org/gpu/headless"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/ui/chatin"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// shotPlan is a plan as Claude writes one: a heading, prose, a list and
// a code block.
const shotPlan = `# Cache the board's columns

The board recomputes its columns on every frame. Keep them until the state changes.

1. Add a ` + "`columns`" + ` cache to the board, keyed by the state's sequence number.
2. Drop the cache when a tab closes.
3. Measure the frame time before and after.

` + "```sh\ngo test ./internal/ui/board\ngo test -bench Columns ./internal/ui/board\n```" + `

Nothing else changes.`

// planSnap is a chat waiting on shotPlan's approval.
func planSnap() *session.Snapshot {
	plan := shotPlan
	return &session.Snapshot{SessionID: "plan", Provider: model.ProviderClaude, SessionState: session.StateWaiting,
		Content: []session.Item{{ID: "u1", Kind: session.KindUserPrompt, Text: "Plan a cache for the board's columns."},
			{ID: "a1", Kind: session.KindAssistantText, Text: "Here is the plan."}},
		PendingApprovals: []session.Approval{{ID: "p1", RequestType: session.RequestPlan, Detail: &plan, Request: &session.ToolRequest{ToolName: "ExitPlanMode"}}},
		PlanApproval:     &session.PlanApproval{ID: "p1", Detail: &plan}}
}

// planFrame draws tr over a composer as the app does, w by h at scale 1,
// after setup runs between the first frames; nil img when there is no GPU.
func planFrame(t *testing.T, tr *Transcript, s *session.Snapshot, w, h int, setup func()) *image.RGBA {
	t.Helper()
	th := theme.Dark()
	win, err := headless.NewWindow(w, h)
	if err != nil {
		t.Skip(err)
	}
	defer win.Release()
	var cmp chatin.Composer
	var ops op.Ops
	now := time.Date(2026, 12, 2, 14, 4, 0, 0, time.UTC)
	for i := range 5 {
		if i == 2 && setup != nil {
			setup()
		}
		ops.Reset()
		now = now.Add(16 * time.Millisecond)
		gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(w, h)), Now: now}
		env := chatin.Env{Chat: "c", Snap: s, Width: 760, Gutter: LedgerGutter(s.Provider), Ledger: tr.ChatLayout == LayoutLedger, Key: tr.Key, Answer: tr.Answer, Branch: "plan-comments"}
		layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions { return tr.Layout(gtx, th, s, false) }),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions { return cmp.Layout(gtx, th, env) }),
		)
		if err := win.Frame(&ops); err != nil {
			t.Fatal(err)
		}
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	if err := win.Screenshot(img); err != nil {
		t.Fatal(err)
	}
	return img
}

// TestPlanCommentsShot draws the plan card at 1440 wide in both layouts,
// as it waits and with comments on it, into $PITWALL_PLAN_SHOTS.
func TestPlanCommentsShot(t *testing.T) {
	dir := os.Getenv("PITWALL_PLAN_SHOTS")
	if dir == "" {
		t.Skip("PITWALL_PLAN_SHOTS names no folder")
	}
	for _, lay := range []string{LayoutColumn, LayoutLedger} {
		for _, tc := range []struct {
			name  string
			setup func(tr *Transcript)
		}{
			{"plain", nil},
			{"comments", shotComments},
		} {
			s := planSnap()
			tr := &Transcript{Dir: "/repo", ChatLayout: lay, Width: 760}
			var setup func()
			if tc.setup != nil {
				setup = func() { tc.setup(tr) }
			}
			img := planFrame(t, tr, s, 1440, 1100, setup)
			f, err := os.Create(filepath.Join(dir, "plan-"+tc.name+"-"+lay+".png"))
			if err != nil {
				t.Fatal(err)
			}
			if err := png.Encode(f, img); err != nil {
				t.Fatal(err)
			}
			f.Close()
		}
	}
}

// shotComments puts two saved comments on the plan, one on a code line,
// and opens the field on a list item with text in it.
func shotComments(tr *Transcript) {
	tr.plan.notes = []*planNote{
		{at: planAt{0, -1}, quote: "Cache the board's columns", text: "Keep one cache per tab, not one for the window."},
		{at: planAt{5, 1}, quote: "go test -bench Columns ./internal/ui/board", text: "Run it with -count 5 so the numbers settle."},
	}
	tr.openPlanNote(planAt{3, -1}, "Drop the cache when a tab closes.")
	tr.plan.edit.ed.SetText("Also when the tab's folder changes")
}
