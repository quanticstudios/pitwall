package mobile

import (
	"image"
	"slices"
	"strings"
	"testing"
	"time"

	"gioui.org/app"
	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/phone"
	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// inboxApp is an app paired with desktop and box: desktop's billing
// asks to run a command, its since-you-left asks a question with two
// options, box's crisp-borders failed CI, and box has two agents at work.
func inboxApp() *App {
	ms := []phone.Machine{{ID: "m1", Name: "desktop"}, {ID: "m2", Name: "box"}}
	a := &App{th: theme.Dark(), fleet: phone.NewFleet(ms), links: map[string]*link{"m1": {online: true}, "m2": {online: true}}}
	q := &agent.Question{ID: "q", Prompt: "Where should the card live?", Options: []agent.QuestionOption{{Label: "Marker (Recommended)"}, {Label: "Card"}}}
	a.fleet.Set("m1", []remote.Tab{
		{ID: "w1", Item: remote.Item{Pane: "p1", Tab: "billing", State: "pending-approval", Answer: true, At: 5},
			Inbox: []model.InboxItem{{Kind: model.InboxApproval, WorkspaceID: "w1", PaneID: "p1", At: 5, Tab: "billing", Text: "wants to run go test ./..."}}},
		{ID: "w2", Item: remote.Item{Pane: "p2", Tab: "since-you-left", State: "awaiting-input", Detail: "Where should the card live?", Question: q}},
	})
	a.fleet.Set("m2", []remote.Tab{
		{ID: "w3", Item: remote.Item{Pane: "p3", Tab: "crisp-borders", State: "completed"},
			Inbox: []model.InboxItem{{Kind: model.InboxCI, WorkspaceID: "w3", Tab: "crisp-borders", Text: "CI failed: test"}}},
		{ID: "w4", Item: remote.Item{Pane: "p4", Tab: "chat-spinner", State: "working"}},
		{ID: "w5", Item: remote.Item{Pane: "p5", Tab: "question-answer", State: "working"}},
	})
	return a
}

// TestInboxRows checks the section's rows across two machines: the
// answers first in pairing order, a tab from a daemon without the inbox
// read from its state, then the failure.
func TestInboxRows(t *testing.T) {
	a := inboxApp()
	rows := a.dockRows()
	var got []string
	for _, r := range rows {
		got = append(got, r.m.Name+"/"+r.it.Tab+"/"+string(r.it.Kind))
	}
	want := []string{"desktop/billing/approval", "desktop/since-you-left/question", "box/crisp-borders/ci"}
	if !slices.Equal(got, want) {
		t.Fatalf("rows %v, want %v", got, want)
	}
	if opts := dockOptions(rows[1]); len(opts) != 2 {
		t.Fatalf("question options %+v", opts)
	}
	if opts := dockOptions(rows[0]); opts != nil {
		t.Fatalf("approval options %+v", opts)
	}
}

// TestInboxFolds keeps the section to one line while folded, and none at
// all while nothing waits, even with agents at work.
func TestInboxFolds(t *testing.T) {
	a := inboxApp()
	height := func() int {
		gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Constraints{Max: image.Pt(360, 2000)}}
		return a.inbox(gtx).Size.Y
	}
	if h := height(); h < 3*int(rowH) {
		t.Fatalf("three items, open, take %d px; want a header and three cards", h)
	}
	a.updates.settings.DockFolded = true
	if h := height(); h >= 2*int(rowH) {
		t.Fatalf("folded, it takes %d px; want one row", h)
	}
	a.updates.settings.DockFolded = false
	a.fleet.Set("m1", nil)
	a.fleet.Set("m2", []remote.Tab{{ID: "w4", Item: remote.Item{Pane: "p4", State: "working"}}})
	if h := height(); h != 0 {
		t.Fatalf("one agent at work and nothing waiting takes %d px", h)
	}
}

func bottomNavTestApp() *App {
	a := inboxApp()
	a.th = Theme()
	a.w, a.ui = new(app.Window), make(chan func(), 16)
	a.sb.TreeOnly, a.sb.Fill, a.sb.Touch, a.sb.ExpandAll, a.sb.Answers = true, true, true, true, true
	a.sb.AllHosts, a.sb.SeparateWorkers, a.sb.Rev = true, true, 1
	for _, m := range a.fleet.Machines {
		a.links[m.ID] = &link{m: m, online: true, conn: new(phone.Conn)}
	}
	a.refresh()
	return a
}

func tapAt(r *input.Router, frame func(), pt f32.Point) {
	r.Queue(
		pointer.Event{Kind: pointer.Press, Source: pointer.Touch, PointerID: 1, Position: pt},
		pointer.Event{Kind: pointer.Release, Source: pointer.Touch, PointerID: 1, Position: pt},
	)
	frame()
}

func TestBottomNavSwitchingTouchHeightAndOnlyOnListScreen(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	a := bottomNavTestApp()

	// Verify real touch target height is >= 56dp under zoom (and no double-padding).
	var navOps op.Ops
	navGtx := layout.Context{
		Ops:         &navOps,
		Metric:      unit.Metric{PxPerDp: zoom, PxPerSp: zoom},
		Constraints: layout.Constraints{Max: image.Pt(390, 844)},
		Now:         now,
	}
	navD := a.bottomNav(navGtx)
	if navD.Size.Y < 56 {
		t.Fatalf("bottomNav height = %d dp, want >= 56", navD.Size.Y)
	}
	// Keyboard inset (>= keyboardInsetMin) hides the bar; system nav inset (< keyboardInsetMin) keeps it.
	a.keyboardOpen = unit.Dp(48) >= keyboardInsetMin
	if a.keyboardOpen {
		t.Fatal("48dp system nav bar inset treated as keyboard")
	}
	a.keyboardOpen = unit.Dp(280) >= keyboardInsetMin
	if !a.keyboardOpen {
		t.Fatal("280dp keyboard inset not detected as keyboard")
	}
	navOps.Reset()
	if d := a.bottomNav(navGtx); d.Size != (image.Point{}) {
		t.Fatalf("bottomNav size with keyboard open = %v, want zero", d.Size)
	}
	a.keyboardOpen = false

	var r input.Router
	var ops op.Ops
	const W, H = 390, 844
	frame := func() {
		ops.Reset()
		gtx := layout.Context{
			Ops:         &ops,
			Source:      r.Source(),
			Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(W, H)),
			Now:         now,
		}
		a.layoutFrame(gtx)
		r.Frame(&ops)
	}
	frame()
	frame()

	// Tapping where the old top segmented bar used to sit (~75dp down) does NOT switch views.
	tapAt(&r, frame, f32.Pt(195, 75))
	if a.list.feed {
		t.Fatal("tap at old top segmented bar position switched to Agents")
	}

	// Tapping the middle third of the bottom bar switches from Tabs -> Agents.
	tapAt(&r, frame, f32.Pt(195, H-24))
	if !a.list.feed {
		t.Fatal("tap on Agents in bottom bar did not switch to Agents")
	}

	// The right third opens Usage.
	tapAt(&r, frame, f32.Pt(325, H-24))
	if a.list.feed || !a.list.usage {
		t.Fatal("tap on Usage in bottom bar did not switch to Usage")
	}
	// The test machines' daemons advertise no usage: a quiet line each, no call.
	if u := a.usage; u.pending != 0 || len(u.notes) != len(a.fleet.Machines) || !strings.HasPrefix(u.notes[0], "Update pitwall on ") {
		t.Fatalf("Usage on older daemons: pending %d, notes %q", u.pending, u.notes)
	}

	// Tapping the left third switches to Tabs.
	tapAt(&r, frame, f32.Pt(65, H-24))
	if a.list.feed || a.list.usage {
		t.Fatal("tap on Tabs in bottom bar did not switch back to Tabs")
	}

	// While keyboard is open on the list screen, bottom bar is hidden and taps do not switch.
	a.keyboardOpen = true
	frame()
	tapAt(&r, frame, f32.Pt(195, H-24))
	if a.list.feed {
		t.Fatal("bottom bar switched while keyboard was open")
	}
	a.keyboardOpen = false
	frame()

	// Not shown in Chat view.
	a.openChat(phone.NS("m1", "w1"))
	frame()
	tapAt(&r, frame, f32.Pt(195, H-24))
	if a.list.feed {
		t.Fatal("bottom bar active on chat screen")
	}

	// Not shown in Screen view.
	a.chat.scr.show()
	frame()
	tapAt(&r, frame, f32.Pt(195, H-24))
	if a.list.feed {
		t.Fatal("bottom bar active on Screen view")
	}
	a.chat.scr.open = false
	a.closeChat()

	// Not shown in Settings or New tab screens.
	a.machines = true
	frame()
	tapAt(&r, frame, f32.Pt(195, H-24))
	if a.list.feed {
		t.Fatal("bottom bar active on Settings screen")
	}
	a.machines = false

	a.form.on = true
	frame()
	tapAt(&r, frame, f32.Pt(195, H-24))
	if a.list.feed {
		t.Fatal("bottom bar active on New tab screen")
	}
	a.form.on = false
}

func TestBottomNavAgentsBadgeEqualsNeedsYou(t *testing.T) {
	a := bottomNavTestApp()
	want := 0
	for _, s := range a.st.Sessions {
		want += phone.NeedsYou(&a.st, s.ID)
	}
	if got := a.needsYouCount(); got != want || got != 2 {
		t.Fatalf("needsYouCount = %d, want %d (2)", got, want)
	}
	// Clear needs-you tabs across all machines: badge drops to 0.
	a.fleet.Set("m1", []remote.Tab{{ID: "w4", Item: remote.Item{Pane: "p4", Tab: "work", Session: "main", Agent: "claude", State: "working"}}})
	a.fleet.Set("m2", nil)
	a.refresh()
	if got := a.needsYouCount(); got != 0 {
		t.Fatalf("needsYouCount with nothing waiting = %d, want 0", got)
	}
}

func TestBottomNavNothingDrawnOrHitUnderBar(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	a := bottomNavTestApp()
	// Fold Needs you so the tab tree fills all the way down to the bottom bar.
	a.updates.settings.DockFolded = true
	// Add enough tabs so both Tabs and Agents overflow the 420dp viewport height.
	var many []remote.Tab
	for i := range 12 {
		id := "w" + string(rune('a'+i))
		many = append(many, remote.Tab{
			ID: id,
			Item: remote.Item{
				Pane: "p-" + id, Tab: "tab-" + id, Session: "main", Agent: "claude", State: "working",
			},
		})
	}
	a.fleet.Set("m1", many)
	a.refresh()

	var r input.Router
	var ops op.Ops
	const W, H = 360, 420
	frame := func() {
		ops.Reset()
		gtx := layout.Context{
			Ops:         &ops,
			Source:      r.Source(),
			Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(W, H)),
			Now:         now,
		}
		a.layoutFrame(gtx)
		r.Frame(&ops)
	}

	// Tabs view: tapping inside the bottom bar switches to Agents and NEVER opens a tab row underneath.
	frame()
	frame()
	tapAt(&r, frame, f32.Pt(180, H-20))
	if !a.list.feed {
		t.Fatal("tap in bottom bar did not switch to Agents")
	}
	if a.chat != nil {
		t.Fatalf("tap in bottom bar leaked to tab row underneath (opened %q)", a.chat.pane)
	}

	// Agents view: tapping inside the bottom bar switches back to Tabs and NEVER opens an agent card underneath.
	frame()
	tapAt(&r, frame, f32.Pt(90, H-20))
	if a.list.feed {
		t.Fatal("tap in bottom bar did not switch back to Tabs")
	}
	if a.chat != nil {
		t.Fatalf("tap in bottom bar leaked to agent card underneath (opened %q)", a.chat.pane)
	}
}

// TestSeenRowPill: a finished turn the user has looked at has no pill.
func TestSeenRowPill(t *testing.T) {
	for _, state := range []string{"completed", "pr-open"} {
		tab := remote.Tab{Item: remote.Item{State: state, Label: "Done"}}
		if text, _, _ := tabStatePill(theme.Dark(), tab); text == "" {
			t.Errorf("%s: a new turn has no pill", state)
		}
		tab.Seen = true
		if text, _, _ := tabStatePill(theme.Dark(), tab); text != "" {
			t.Errorf("%s: a seen turn still says %q", state, text)
		}
	}
}
