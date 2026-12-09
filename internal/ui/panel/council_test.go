package panel

import (
	"image"
	"slices"
	"testing"
	"time"

	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// The leading position is the one most seats hold; a seat that changed
// it since the last round moved; the foot counts each round's holders
// and the seats still writing.
func TestCouncilPositions(t *testing.T) {
	c := shotSitting()
	rs := councilRoundsOf(c, shotLive())
	if len(rs) != 2 || len(rs[1]) != 3 || rs[1][2].Text == "" {
		t.Fatalf("rounds %+v", rs)
	}
	if got := leading(rs[0]); got != "Postgres row" {
		t.Fatalf("leading %q", got)
	}
	if !moved(rs, 1, "Astra") || moved(rs, 1, "Fable") || moved(rs, 1, "Neon") || moved(rs, 0, "Astra") {
		t.Fatal("moved")
	}
	if got, want := agreeLine(rs), "2 of 3 after round 1. 2 of 3 so far in round 2, one seat still writing."; got != want {
		t.Fatalf("agreeLine %q, want %q", got, want)
	}
	if got := councilStatus(c); got != "Round 2 of 2, rebuttals" {
		t.Fatalf("status %q", got)
	}
	if got := peekTarget(c); got != "s3" {
		t.Fatalf("peek %q", got)
	}
	d := shotDone()
	if got := peekTarget(d); got != "s1" {
		t.Fatalf("peek when all are done %q", got)
	}
	// Live positions are sentences: the same claim with more detail is no move.
	same := "Queue due retries in Postgres on the delivery row (`next_attempt_at`, claimed with a lease), not in a Redis stream."
	more := "Queue due retries in postgres on the delivery row, claimed with a lease, with the final UPDATE guarded."
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{same, more, true},
		{same, "Postgres, with a next_attempt_at column, and no Redis stream.", true},
		{same, "Queue due retries in a Redis stream, not Postgres.", false},
		{"Not in Postgres", "Postgres", false},
		{"Redis stream", "Postgres", false},
	} {
		if got := samePosition(c.a, c.b); got != c.want {
			t.Errorf("samePosition(%q, %q) = %v", c.a, c.b, got)
		}
	}
	if got := turnText("Replying to: Quill\n\n**Where Quill is right**\nUse `next_attempt_at`.\nPosition: Postgres."); got != "Where Quill is right\nUse next_attempt_at." {
		t.Errorf("turnText %q", got)
	}
	if positionHead(same) != "Queue due retries in Postgres on the delivery row" {
		t.Fatalf("positionHead %q", positionHead(same))
	}
	if rs := councilRoundsOf(d, nil); len(rs) != 2 {
		t.Fatalf("the chair's turn counted as a round: %d rounds", len(rs))
	}
	if took, n := seatTook(d.Seats[0]); took != (55+27+16)*time.Second || n != 2*16_000+1500 {
		t.Fatalf("seatTook %v %d", took, n)
	}
	c.Phase = model.CouncilChairing
	if got := councilStatus(c); got != "Fable is writing the verdict" {
		t.Fatalf("status while chairing %q", got)
	}
	c.Phase, c.Errors = model.CouncilFailed, []string{"Astra's pane exited"}
	if got := councilStatus(c); got != "Failed: Astra's pane exited" {
		t.Fatalf("failed status %q", got)
	}
}

// Council is always listed on an agent tab, with a live dot while it sits;
// a shell's tab has none.
func TestCouncilTab(t *testing.T) {
	in := &Input{Pane: &model.Pane{Provider: model.ProviderClaude}}
	tabs := councilTabs(in)
	if len(tabs) != 1 || tabs[0].view != ViewCouncil || tabs[0].live {
		t.Fatalf("agent tab with no council: tabs %+v", tabs)
	}
	in.Council = shotSitting()
	if tabs := councilTabs(in); len(tabs) != 1 || !tabs[0].live {
		t.Fatal("no live dot while the council sits")
	}
	in.Council.Phase = model.CouncilDone
	if tabs := councilTabs(in); tabs[0].live {
		t.Fatal("live dot after the council rose")
	}
	shell := &Input{Pane: &model.Pane{}}
	if tabs := councilTabs(shell); len(tabs) != 0 {
		t.Fatalf("Council on a shell's tab: %+v", tabs)
	}
}

// Clicking the Council tab opens Convene with the question prefilled and the
// caret focused in the question field; Ctrl+Enter convenes with the same
// action as the Convene button, and does nothing when blocked.
func TestCouncilClickOpensReadyAndCtrlEnterConvenes(t *testing.T) {
	th := theme.Dark()
	var p Panel
	var r input.Router
	var ops op.Ops
	in := Input{Now: shotNow, Pane: &model.Pane{ID: "p", Provider: model.ProviderClaude}, Convene: shotConvene()}
	frame := func() {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(432, 760)), Now: shotNow}
		p.Layout(gtx, th, in)
		r.Frame(&ops)
	}

	frame()
	if p.View() != ViewTimeline {
		t.Fatalf("initial view = %q, want timeline", p.View())
	}
	if p.tabBtn[ViewCouncil] == nil {
		t.Fatal("Council tab button missing on agent tab with no council")
	}

	// Click the Council tab: opens Convene, prefills question, focuses editor with caret at end.
	p.tabBtn[ViewCouncil].Click()
	frame()
	if p.View() != ViewCouncil {
		t.Fatalf("view after clicking Council = %q, want council", p.View())
	}
	if p.cn.q.Text() != shotQuestion {
		t.Fatalf("question = %q, want %q", p.cn.q.Text(), shotQuestion)
	}
	if start, end := p.cn.q.Selection(); start != p.cn.q.Len() || end != p.cn.q.Len() {
		t.Fatalf("caret = (%d, %d), want end (%d, %d)", start, end, p.cn.q.Len(), p.cn.q.Len())
	}
	if !p.Editing() {
		t.Fatal("Editing() = false right after clicking Council tab")
	}
	frame() // Router delivers focus to &p.cn.q
	if !r.Source().Focused(&p.cn.q) {
		t.Fatal("question editor did not receive keyboard focus")
	}

	// Typing goes straight into the question field at the caret.
	start, end := p.cn.q.Selection()
	r.Queue(key.EditEvent{Range: key.Range{Start: start, End: end}, Text: " Weigh ops cost."})
	frame()
	wantQ := shotQuestion + " Weigh ops cost."
	if p.cn.q.Text() != wantQ {
		t.Fatalf("after typing: question = %q, want %q", p.cn.q.Text(), wantQ)
	}

	// Ctrl+Enter convenes with the exact same action as the Convene button.
	r.Queue(key.Event{Name: key.NameReturn, Modifiers: key.ModCtrl, State: key.Press})
	frame()
	acts := p.CouncilActions()
	if len(acts) != 1 || acts[0].Kind != CouncilConvene {
		t.Fatalf("Ctrl+Enter actions = %+v, want one CouncilConvene", acts)
	}
	wantCtx := []string{"chat", "diff", "file:deliver.ts"}
	if acts[0].Question != wantQ || !slices.Equal(acts[0].Context, wantCtx) || acts[0].Rounds != 2 {
		t.Fatalf("Ctrl+Enter action = %+v, want question=%q ctx=%v rounds=2", acts[0], wantQ, wantCtx)
	}

	// Clicking the Convene button produces the same action.
	p.cn.convene.Click()
	frame()
	btnActs := p.CouncilActions()
	if len(btnActs) != 1 || btnActs[0].Kind != CouncilConvene || btnActs[0].Question != acts[0].Question ||
		!slices.Equal(btnActs[0].Context, acts[0].Context) || btnActs[0].Rounds != acts[0].Rounds {
		t.Fatalf("button action = %+v, want same as Ctrl+Enter %+v", btnActs, acts[0])
	}

	// Blocked Convene refuses Ctrl+Enter.
	in.Convene.Blocked = "no hooks"
	frame()
	r.Queue(key.Event{Name: key.NameReturn, Modifiers: key.ModCtrl, State: key.Press})
	frame()
	if acts := p.CouncilActions(); len(acts) != 0 {
		t.Fatalf("blocked Ctrl+Enter emitted %+v, want none", acts)
	}
}

// Blocked Convene translates short councilBlocked reasons to plain words,
// hides the Convene button, and shows Set up seats when fewer than 2 seats
// are configured.
func TestCouncilBlocked(t *testing.T) {
	for why, want := range map[string]string{
		"no seats set":   "A council needs at least two seats.",
		"no hooks":       "This agent has no pitwall hooks.",
		"daemon too old": "Restart the pitwall daemon to convene a council.",
		"a council sits": "A council is already sitting on this tab.",
		"no agent":       "No live agent is running in this tab.",
		"no tab":         "No tab is open.",
		"custom reason":  "custom reason",
	} {
		if got := councilBlockedText(why); got != want {
			t.Errorf("councilBlockedText(%q) = %q, want %q", why, got, want)
		}
	}

	th := theme.Dark()
	var p Panel
	var ops op.Ops
	in := Input{Now: shotNow, Pane: &model.Pane{ID: "p", Provider: model.ProviderClaude}, Convene: shotConvene()}
	in.Convene.Blocked = "no seats set"
	in.Convene.Seats = nil
	p.SetView(ViewCouncil)
	for _, w := range []int{432, 320} {
		ops.Reset()
		gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(w, 760)), Now: shotNow}
		p.Layout(gtx, th, in)
	}
	p.cn.setupSeats.Click()
	ops.Reset()
	gtx := layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(432, 760)), Now: shotNow}
	p.Layout(gtx, th, in)
	acts := p.CouncilActions()
	if len(acts) != 1 || acts[0].Kind != CouncilSettings {
		t.Fatalf("Set up seats actions = %+v, want CouncilSettings", acts)
	}

	// Non-seat block renders cleanly at narrow width too.
	in.Convene.Blocked = "no hooks"
	in.Convene.Seats = shotSeats()
	ops.Reset()
	gtx = layout.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(320, 760)), Now: shotNow}
	p.Layout(gtx, th, in)
}
