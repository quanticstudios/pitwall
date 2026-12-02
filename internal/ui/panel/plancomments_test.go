package panel

import (
	"image"
	"strings"
	"testing"
	"time"

	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// TestPlanPrompt: comments go in plan order whatever order they were
// written in, each after a one-line quote of its block, and the request
// still reads once squeezed onto one line as a TUI's field takes it.
func TestPlanPrompt(t *testing.T) {
	notes := []*planNote{
		{at: planAt{4, 1}, quote: "go test -bench Columns", text: "Run it with -count 5."},
		{at: planAt{0, -1}, quote: "Cache the board's columns", text: " Keep one cache per tab.\n"},
		{at: planAt{4, 0}, quote: "go test ./internal/ui/board", text: "Add -race."},
	}
	want := `Please change the plan. My comments on it, in plan order:

1. On "Cache the board's columns":
Keep one cache per tab.

2. On "go test ./internal/ui/board":
Add -race.

3. On "go test -bench Columns":
Run it with -count 5.

Then show me the revised plan.`
	if got := planPrompt(notes); got != want {
		t.Fatalf("prompt:\n%s\nwant:\n%s", got, want)
	}
	one := strings.Join(strings.Fields(want), " ")
	if !strings.Contains(one, `in plan order: 1. On "Cache the board's columns": Keep one cache per tab. 2. On`) {
		t.Errorf("on one line it reads %q", one)
	}
	long := strings.Repeat("word ", 60)
	if q := planQuote(long + "\n\nmore"); len([]rune(q)) != maxPlanQuote || !strings.HasSuffix(q, "…") || strings.Contains(q, "\n") {
		t.Errorf("a long block quotes as %q", q)
	}
}

// TestPlanNotes: a click on a block opens its comment field, Enter saves
// the comment; a new request id for the same plan keeps it; Send sends
// one change request, a denial with the comments as its reason, never an
// approval; a refused send brings them back; and a plan that goes takes
// them with a line saying so, unless they were sent.
func TestPlanNotes(t *testing.T) {
	th := theme.Dark()
	now := time.Now()
	text := shotPlan
	plan := func(id string, text *string) {
		s := planSnap()
		s.PendingApprovals[0].ID, s.PendingApprovals[0].Detail = id, text
		s.PlanApproval.ID, s.PlanApproval.Detail = id, text
		*snap = *s
	}
	snap = planSnap()
	var tr Transcript
	var ops op.Ops
	var r input.Router
	frame := func() {
		ops.Reset()
		tr.Layout(layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(1200, 1400)), Now: now}, th, snap, false)
		r.Frame(&ops)
	}
	comment := func(at planAt, text string) {
		t.Helper()
		frame()
		c := tr.plan.hits[at]
		if c == nil {
			t.Fatalf("block %+v has no click target: %v", at, tr.plan.hits)
		}
		c.Click()
		frame()
		frame()
		if tr.plan.edit == nil || tr.plan.edit.at != at || !r.Source().Focused(&tr.plan.edit.ed) || !tr.Typing() {
			t.Fatalf("a click on %+v did not open a field with the keys", at)
		}
		tr.plan.edit.ed.SetText(text)
		r.Queue(key.Event{Name: key.NameReturn, State: key.Press}, key.Event{Name: key.NameReturn, State: key.Release})
		frame()
		frame()
		if tr.plan.edit != nil || tr.plan.note(at) == nil || tr.plan.note(at).text != text {
			t.Fatalf("Enter did not save the comment on %+v", at)
		}
	}

	frame()
	comment(planAt{5, 1}, "Run it with -count 5.")
	comment(planAt{0, -1}, "Keep one cache per tab.")
	if q := tr.plan.note(planAt{5, 1}).quote; q != "go test -bench Columns ./internal/ui/board" {
		t.Errorf("the code line's comment quotes %q", q)
	}
	if tr.Typing() || len(tr.Answers()) != 0 {
		t.Fatal("a saved comment holds the keys or answered the plan")
	}

	plan("p1-again", &text) // a pane's hook moved the request's id
	frame()
	if tr.plan == nil || tr.plan.id != "p1-again" || len(tr.plan.notes) != 2 {
		t.Fatalf("a new id for the same plan lost its comments: %+v", tr.plan)
	}

	tr.plan.send.Click()
	frame()
	got := tr.Answers()
	if len(got) != 1 || got[0].Request != "p1-again" || got[0].Decision != "deny" || got[0].Reason != planPrompt(tr.plan.notes) {
		t.Fatalf("Send answered %+v", got)
	}
	if !strings.HasPrefix(got[0].Reason, "Please change the plan.") {
		t.Fatalf("reason %q", got[0].Reason)
	}
	tr.Refused("p1-again")
	frame()
	if tr.plan == nil || tr.plan.sent || len(tr.plan.notes) != 2 {
		t.Fatal("a refused send lost the comments")
	}
	tr.plan.send.Click()
	frame()
	tr.Answers()
	snap.PendingApprovals, snap.PlanApproval = nil, nil
	frame()
	if tr.plan != nil || len(tr.done) != 1 || tr.done[0].line != "Sent back to refine" {
		t.Fatalf("a sent plan's going: plan %+v, lines %+v", tr.plan, tr.done)
	}

	// Approved past its comments: they go, and a line says so.
	plan("p2", &text)
	comment(planAt{2, -1}, "Say which tab.")
	tr.decide("p2", "allow")
	snap.PendingApprovals, snap.PlanApproval = nil, nil
	frame()
	if l := tr.done[len(tr.done)-1]; tr.plan != nil || l.line != "1 plan comment not sent" || l.what != "The plan was approved" {
		t.Fatalf("approved: plan %+v, line %+v", tr.plan, l)
	}

	// Replaced by another plan: the same.
	plan("p3", &text)
	comment(planAt{2, -1}, "Say which tab.")
	other := "# Another plan\n\nDo less."
	plan("p4", &other)
	frame()
	if l := tr.done[len(tr.done)-1]; tr.plan == nil || tr.plan.id != "p4" || len(tr.plan.notes) != 0 || l.what != "A new plan replaced it" {
		t.Fatalf("replaced: plan %+v, line %+v", tr.plan, l)
	}

	// Delete on a saved comment takes it away; an emptied field does too.
	plan("p5", &text)
	comment(planAt{0, -1}, "one")
	comment(planAt{2, -1}, "two")
	tr.plan.note(planAt{0, -1}).del.Click()
	frame()
	tr.openPlanNote(planAt{2, -1}, "x")
	frame()
	tr.plan.edit.ed.SetText("  ")
	tr.plan.save()
	if len(tr.plan.notes) != 0 {
		t.Fatalf("deleted comments stay: %+v", tr.plan.notes)
	}
}

// snap is TestPlanNotes' snapshot, which plan swaps in place.
var snap *session.Snapshot
