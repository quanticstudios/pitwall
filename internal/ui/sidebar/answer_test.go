package sidebar

import (
	"slices"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

func TestFitPills(t *testing.T) {
	const gap, least, more = 4, 48, 30
	for _, tc := range []struct {
		name          string
		natural       []int
		w             int
		shown, widest int
	}{
		{"all fit", []int{60, 60}, 170, 2, 60},
		{"widest gives way first", []int{50, 200}, 170, 2, 116},
		{"both cut evenly", []int{200, 200}, 170, 2, 83},
		{"short pills stay whole", []int{40, 40, 40}, 128, 3, 40},
		{"too many leave for +N", []int{60, 60, 60, 60, 60, 60}, 170, 2, 60},
		{"no room for any", []int{200}, 20, 0, 0},
	} {
		shown, widest := fitPills(tc.natural, tc.w, gap, least, more)
		if shown != tc.shown || widest != tc.widest {
			t.Errorf("%s: got %d at %d, want %d at %d", tc.name, shown, widest, tc.shown, tc.widest)
		}
	}
}

// findOn moves the pointer over the sidebar until over reports it is on the
// button, and returns where.
func (h *replyHarness) findOn(over func() bool) f32.Point {
	h.t.Helper()
	for y := float32(chromeTop); y < float32(chromeTop+104); y += 8 { // an answer button is 18 high and wider than 24
		for x := float32(20); x < 280; x += 12 {
			h.r.Queue(pointer.Event{Kind: pointer.Move, Position: f32.Pt(x, y), Source: pointer.Mouse})
			h.frame()
			if over() {
				return f32.Pt(x, y)
			}
		}
	}
	h.t.Fatal("no such button on the row")
	return f32.Point{}
}

func (h *replyHarness) clickAt(p f32.Point) []Event {
	h.r.Queue(pointer.Event{Kind: pointer.Press, Position: p, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary})
	h.r.Queue(pointer.Event{Kind: pointer.Release, Position: p, Source: pointer.Mouse})
	return h.frame()
}

// A click belongs to the question it was pressed on: when the question or the
// button's label changes before the release, nothing is answered.
func TestClickKeepsItsQuestion(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(a *model.Activity)
		want   bool
	}{
		{"unchanged", func(*model.Activity) {}, true},
		{"new question", func(a *model.Activity) { a.UpdatedAt, a.Detail = time.Unix(8, 0), "Delete production?" }, false},
		{"new labels", func(a *model.Activity) { a.Buttons = []string{"No", "Yes"} }, false},
	} {
		h := newReplyHarness(t)
		a := &h.st.Activities[1]
		a.UpdatedAt, a.Detail, a.Buttons = time.Unix(7, 0), "Delete staging?", []string{"Yes", "No"}
		h.frame()
		r := h.s.row("w")
		p := h.findOn(func() bool { return r.choices.btn[0].Hovered() })
		h.r.Queue(pointer.Event{Kind: pointer.Press, Position: p, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary})
		h.frame()
		tc.change(a)
		h.frame()
		h.r.Queue(pointer.Event{Kind: pointer.Release, Position: p, Source: pointer.Mouse})
		pressed := slices.ContainsFunc(h.frame(), func(e Event) bool { _, ok := e.(Press); return ok })
		if pressed != tc.want {
			t.Errorf("%s: pressed %v, want %v", tc.name, pressed, tc.want)
		}
	}
}

// Allow and Deny belong to the prompt they were pressed on: when a new one comes
// up before the release, nothing is answered.
func TestClickKeepsItsPrompt(t *testing.T) {
	for _, tc := range []struct {
		name   string
		button func(r *rowState) *widget.Clickable
		allow  bool
		change func(a *model.Activity)
		want   bool
	}{
		{"allow unchanged", func(r *rowState) *widget.Clickable { return &r.allow }, true, func(*model.Activity) {}, true},
		{"deny unchanged", func(r *rowState) *widget.Clickable { return &r.deny }, false, func(*model.Activity) {}, true},
		{"allow, new prompt", func(r *rowState) *widget.Clickable { return &r.allow }, true, func(a *model.Activity) { a.UpdatedAt = time.Unix(8, 0) }, false},
		{"deny, new prompt", func(r *rowState) *widget.Clickable { return &r.deny }, false, func(a *model.Activity) { a.UpdatedAt = time.Unix(8, 0) }, false},
		{"allow, prompt gone", func(r *rowState) *widget.Clickable { return &r.allow }, true, func(a *model.Activity) { a.State = model.StateWorking }, false},
	} {
		h := newReplyHarness(t)
		h.s.Answers = true
		a := &h.st.Activities[1]
		a.UpdatedAt, a.State = time.Unix(7, 0), model.StatePendingApproval
		h.frame()
		b := tc.button(h.s.row("w"))
		p := h.findOn(b.Hovered)
		h.r.Queue(pointer.Event{Kind: pointer.Press, Position: p, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary})
		h.frame()
		tc.change(a)
		h.frame()
		h.r.Queue(pointer.Event{Kind: pointer.Release, Position: p, Source: pointer.Mouse})
		var got []Event
		for _, e := range h.frame() {
			if _, ok := e.(Answer); ok {
				got = append(got, e)
			}
		}
		var want []Event
		if tc.want {
			want = []Event{Answer{PaneID: "p", At: time.Unix(7, 0).UnixNano(), Allow: tc.allow}}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: answered %v, want %v", tc.name, got, want)
		}
	}
}

// A question's option presses its label for the prompt the row shows, a
// narrow row's hidden ones open the tab, and on a menu without buttons Reply
// opens the tab instead of a sheet whose Enter would pick an option.
func TestRowChoices(t *testing.T) {
	h := newReplyHarness(t)
	at := time.Unix(7, 0)
	a := &h.st.Activities[1]
	a.UpdatedAt = at
	a.Buttons, a.Menu = []string{"Redis", "SQLite"}, true
	h.frame()
	r := h.s.row("w")
	p := h.findOn(func() bool { return r.choices.btn[1].Hovered() })
	want := Event(Press{PaneID: "p", At: at.UnixNano(), Label: "SQLite"})
	if evs := h.clickAt(p); !slices.Contains(evs, want) {
		t.Fatalf("SQLite sent %v", evs)
	}

	a.Buttons = []string{"Frankfurt", "Amsterdam", "Helsinki", "Warsaw", "Dublin", "Madrid"}
	h.frame()
	p = h.findOn(func() bool { return r.choices.more.Hovered() })
	if evs := h.clickAt(p); !slices.ContainsFunc(evs, func(e Event) bool { _, ok := e.(SelectWorkspace); return ok }) {
		t.Fatalf("+N sent %v", evs)
	}

	a.Buttons = nil
	h.frame()
	p = h.findOn(func() bool { return r.reply.Hovered() })
	evs := h.clickAt(p)
	if h.s.reply.ws != "" || !slices.ContainsFunc(evs, func(e Event) bool { _, ok := e.(SelectWorkspace); return ok }) {
		t.Fatalf("Reply on a menu: sheet on %q, sent %v", h.s.reply.ws, evs)
	}

	a.Menu = false
	h.frame()
	h.clickAt(h.findOn(func() bool { return r.reply.Hovered() }))
	if h.s.reply.ws != "w" {
		t.Fatal("Reply on a plain question opened no sheet")
	}
}

// Clicking Reply on a tab with a waiting pitwall form brings up the tab and its
// form instead of opening the sidebar text reply sheet, including on shell tabs.
func TestReplyOnWaitingFormSelectsTab(t *testing.T) {
	h := newReplyHarness(t)
	h.st.Forms = []model.Form{{ID: "f1", WorkspaceID: "w", PaneID: "p", Title: "Pick skills", Waits: true}}
	h.frame()
	r := h.s.row("w")
	evs := h.clickAt(h.findOn(func() bool { return r.reply.Hovered() }))
	if h.s.reply.ws != "" || !slices.ContainsFunc(evs, func(e Event) bool {
		sel, ok := e.(SelectWorkspace)
		return ok && sel.WorkspaceID == "w"
	}) {
		t.Fatalf("Reply on a waiting form: sheet on %q, sent %v", h.s.reply.ws, evs)
	}

	// Shell tab with a waiting form also shows Reply and selects its tab.
	h.st.Forms = append(h.st.Forms, model.Form{ID: "f2", WorkspaceID: "sh", PaneID: "ps", Title: "Shell form", Waits: true})
	v := newView(layout.Context{}, theme.Dark(), &h.st, "", "x")
	if !h.s.replyable(v, "sh", false, v.ownActivity("sh")) {
		t.Fatal("shell tab with a waiting form should offer Reply")
	}
}

// Clicking Reply on a tab whose designer sign-off form was dismissed selects
// the tab and emits OpenForm to reopen the form without opening the text sheet.
func TestReplyOnDismissedSignOffEmitsOpenForm(t *testing.T) {
	h := newReplyHarness(t)
	h.st.Workspaces[0].Lane.SignOff = &model.StageSignOff{NextAgent: "frontend", Dismissed: true}
	h.frame()
	r := h.s.row("w")
	evs := h.clickAt(h.findOn(func() bool { return r.reply.Hovered() }))
	if h.s.reply.ws != "" {
		t.Fatalf("dismissed sign-off Reply opened text sheet on %q", h.s.reply.ws)
	}
	if !slices.ContainsFunc(evs, func(e Event) bool { sel, ok := e.(SelectWorkspace); return ok && sel.WorkspaceID == "w" }) {
		t.Fatalf("dismissed sign-off Reply did not select workspace: %v", evs)
	}
	if !slices.ContainsFunc(evs, func(e Event) bool { of, ok := e.(OpenForm); return ok && of.WorkspaceID == "w" }) {
		t.Fatalf("dismissed sign-off Reply did not emit OpenForm: %v", evs)
	}
}

// An exited tab's Restart sits on the answer line under the row's text,
// as Reply does: the row grows by that line, the button sits as far into
// its row as Reply does into its own (less the Input tab's reason line),
// and a click on it is a Restart.
func TestRestartLine(t *testing.T) {
	h := newReplyHarness(t)
	h.st.Workspaces = append(h.st.Workspaces, model.Workspace{ID: "ex", Name: "Nightly import"})
	h.s.Restartable = func(id string) bool { return id == "ex" }
	h.frame()
	top := map[string]elem{}
	for _, x := range h.s.elems {
		if x.kind == 's' {
			top[x.id] = x
		}
	}
	gtx := layout.Context{Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}}
	th := theme.Dark()
	e := top["ex"]
	if got, want := e.bot-e.top, rowHeight(gtx, th)+actsGap+answerHeight(gtx, th); got != want {
		t.Errorf("the exited tab's row is %d high, want %d with its answer line", got, want)
	}
	// first finds the top edge of a button on row r, scanning down; the
	// list sits under the header, at most 120 below its content's top.
	// A button is 18 high, so rows 8 apart find it; then the rows above
	// that hit, one by one, find the same first point a 1-pixel scan does.
	hit := func(y float32, on func() bool) (f32.Point, bool) {
		for x := float32(40); x < 120; x += 16 {
			h.r.Queue(pointer.Event{Kind: pointer.Move, Position: f32.Pt(x, y), Source: pointer.Mouse})
			h.frame()
			if on() {
				return f32.Pt(x, y), true
			}
		}
		return f32.Point{}, false
	}
	first := func(r elem, on func() bool) f32.Point {
		const step = 8
		for y := float32(r.top); y < float32(r.bot+120); y += step {
			p, ok := hit(y, on)
			if !ok {
				continue
			}
			for fine := max(float32(r.top), y-step+1); fine < y; fine++ {
				if q, ok := hit(fine, on); ok {
					return q
				}
			}
			return p
		}
		t.Fatal("no such button")
		return f32.Point{}
	}
	reply := first(top["w"], func() bool { return h.s.row("w").reply.Hovered() })
	restart := first(e, func() bool { return h.s.row("ex").restart.Hovered() })
	_, l2 := rowLines(gtx, th)
	why := float32(statusGap + l2) // the Input tab's reason line
	if got, want := restart.Y-float32(e.top), reply.Y-float32(top["w"].top)-why; got != want {
		t.Errorf("Restart is %.0f into its row, Reply %.0f into its own without the reason line", got, want)
	}
	if evs := h.clickAt(restart); !slices.Contains(evs, Event(Restart{WorkspaceID: "ex"})) {
		t.Errorf("a click on Restart sent %v", evs)
	}
}
