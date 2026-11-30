package sidebar

import (
	"image"
	"slices"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

func footerHarness(s *Sidebar, st *model.State, now *time.Time) (
	frame func() ([]string, []Event),
	hover func(p f32.Point) []string,
	click func(p f32.Point) ([]string, []Event),
) {
	var r input.Router
	var ops op.Ops
	th := theme.Dark()
	frame = func() ([]string, []Event) {
		ops.Reset()
		gtx := layout.Context{
			Ops:         &ops,
			Source:      r.Source(),
			Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(image.Pt(288, 600)),
			Now:         *now,
		}
		_, evs := s.Layout(gtx, th, st, "s1", "w1")
		r.Frame(&ops)
		return collectSemantics(&r), evs
	}
	hover = func(p f32.Point) []string {
		r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: p})
		got, _ := frame()
		return got
	}
	click = func(p f32.Point) ([]string, []Event) {
		r.Queue(
			pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: p},
			pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: p},
			pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: p},
		)
		return frame()
	}
	return frame, hover, click
}

// TestFooterIconRowOrderAndNoAddFolder verifies left-aligned icon order
// (settings, skillshare with badge, detached tabs, bar chart), right-aligned
// update icon only when an update exists, and no Add folder button.
func TestFooterIconRowOrderAndNoAddFolder(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	st := loadTestState(nil)
	s := Sidebar{Skillshare: true, SkillshareWaiting: 3}
	frame, hover, click := footerHarness(&s, &st, &now)

	got, _ := frame()
	if slices.Contains(got, "Add folder") {
		t.Fatalf("footer still renders Add folder button: %q", got)
	}
	if !slices.Contains(got, "3") {
		t.Fatalf("skillshare count badge missing: %q", got)
	}

	// Footer width is 288-1 = 287; row center Y = 600 - 8 - 14 = 578.
	const rowY = float32(600 - 8 - 14)
	slotX := func(i int) float32 { return float32(8 + i*(28+4) + 14) }
	rightX := float32(287 - 8 - 14)

	// Left-aligned order with skillshare: settings, skillshare, detached, bar chart.
	hover(f32.Pt(slotX(0), rowY))
	if !s.settings.Hovered() {
		t.Fatal("slot 0 is not settings")
	}
	if _, evs := click(f32.Pt(slotX(0), rowY)); !slices.Contains(evs, Event(OpenSettings{})) {
		t.Fatalf("clicking slot 0 emitted %#v, want OpenSettings", evs)
	}

	hover(f32.Pt(slotX(1), rowY))
	if !s.skillshareBt.Hovered() {
		t.Fatal("slot 1 is not skillshare")
	}
	if _, evs := click(f32.Pt(slotX(1), rowY)); !slices.Contains(evs, Event(ToggleSkillshare{})) {
		t.Fatalf("clicking slot 1 emitted %#v, want ToggleSkillshare", evs)
	}

	hover(f32.Pt(slotX(2), rowY))
	if !s.detached.Hovered() {
		t.Fatal("slot 2 is not detached tabs")
	}
	got, _ = click(f32.Pt(slotX(2), rowY))
	if !s.detachedOpen || !slices.Contains(got, "Detached tabs") {
		t.Fatalf("clicking slot 2 did not open detached menu: open=%v labels=%q", s.detachedOpen, got)
	}
	// Close detached menu by clicking trigger again.
	click(f32.Pt(slotX(2), rowY))
	if s.detachedOpen {
		t.Fatal("second click did not close detached menu")
	}

	hover(f32.Pt(slotX(3), rowY))
	if !s.loadModeBt.Hovered() {
		t.Fatal("slot 3 is not machine load bar chart")
	}
	got, evs := click(f32.Pt(slotX(3), rowY))
	if !s.loadModeOpen || len(evs) != 0 {
		t.Fatalf("clicking slot 3: open=%v evs=%#v, want open menu and no direct SetMachineLoad", s.loadModeOpen, evs)
	}
	if !slices.Contains(got, "Always") || !slices.Contains(got, "When overloaded") || !slices.Contains(got, "Off") {
		t.Fatalf("machine load menu missing options: %q", got)
	}
	click(f32.Pt(slotX(3), rowY))

	// Right edge has no update icon when s.Update is empty.
	hover(f32.Pt(rightX, rowY))
	if s.upgrade.Hovered() {
		t.Fatal("update icon hit area present when s.Update is empty")
	}
	if _, evs := click(f32.Pt(rightX, rowY)); slices.Contains(evs, Event(RunUpdate{})) {
		t.Fatalf("clicking empty right edge emitted RunUpdate: %#v", evs)
	}

	// When s.Update is set, the refresh icon sits right-aligned and triggers RunUpdate.
	s.Update = "Update"
	frame()
	hover(f32.Pt(rightX, rowY))
	if !s.upgrade.Hovered() {
		t.Fatal("update icon is not at the footer right edge when s.Update is set")
	}
	if _, evs := click(f32.Pt(rightX, rowY)); !slices.Contains(evs, Event(RunUpdate{})) {
		t.Fatalf("clicking right-edge update icon emitted %#v, want RunUpdate", evs)
	}

	// Without skillshare, left icons shift cleanly: settings, detached, bar chart.
	s.Skillshare = false
	frame()
	hover(f32.Pt(slotX(0), rowY))
	if !s.settings.Hovered() {
		t.Fatal("without skillshare, slot 0 is not settings")
	}
	hover(f32.Pt(slotX(1), rowY))
	if !s.detached.Hovered() {
		t.Fatal("without skillshare, slot 1 is not detached")
	}
	hover(f32.Pt(slotX(2), rowY))
	if !s.loadModeBt.Hovered() {
		t.Fatal("without skillshare, slot 2 is not bar chart")
	}
}

// TestFooterLoadModeMenuSetsMachineLoad verifies the bar chart icon opens a
// dropdown menu (never click-to-cycle) whose entries emit SetMachineLoad.
func TestFooterLoadModeMenuSetsMachineLoad(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	st := loadTestState(&model.MachineLoad{CPU: 22, Mem: 45, DiskFree: 60, Seq: 1})
	s := Sidebar{MachineLoad: config.MachineLoadAlways}
	frame, _, click := footerHarness(&s, &st, &now)
	frame()

	const rowY = float32(600 - 8 - 14)
	chartPt := f32.Pt(float32(8+2*(28+4)+14), rowY)

	for i, want := range []string{config.MachineLoadAlways, config.MachineLoadWarn, config.MachineLoadOff} {
		got, evs := click(chartPt)
		if !s.loadModeOpen || len(evs) != 0 {
			t.Fatalf("step %d: opening menu got open=%v evs=%#v", i, s.loadModeOpen, evs)
		}
		for _, lbl := range []string{"Machine load", "Always", "When overloaded", "Off"} {
			if !slices.Contains(got, lbl) {
				t.Fatalf("step %d: menu missing %q in %q", i, lbl, got)
			}
		}
		s.loadModeItem[i].Click()
		_, evs = frame()
		if s.loadModeOpen {
			t.Fatalf("step %d: menu stayed open after picking %q", i, want)
		}
		if !slices.Contains(evs, Event(SetMachineLoad{Mode: want})) {
			t.Fatalf("step %d: emitted %#v, want SetMachineLoad{%q}", i, evs, want)
		}
		s.MachineLoad = want
	}
}

// TestFooterTooltips verifies every footer icon shows its tooltip after
// footTipDelay and hides it while a menu is open.
func TestFooterTooltips(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	st := loadTestState(nil)
	s := Sidebar{Skillshare: true, Update: "Restart to finish"}
	frame, hover, _ := footerHarness(&s, &st, &now)
	frame()

	const rowY = float32(600 - 8 - 14)
	slotX := func(i int) float32 { return float32(8 + i*(28+4) + 14) }
	rightX := float32(287 - 8 - 14)

	cases := []struct {
		x   float32
		tip string
	}{
		{slotX(0), "Settings"},
		{slotX(1), "Skillshare"},
		{slotX(2), "Detached tabs"},
		{slotX(3), "Machine load"},
		{rightX, "Restart to finish"},
	}

	// First tooltip waits for footTipDelay.
	got := hover(f32.Pt(cases[0].x, rowY))
	if slices.Contains(got, cases[0].tip) {
		t.Fatalf("tooltip %q showed before delay", cases[0].tip)
	}
	now = now.Add(footTipDelay)
	got, _ = frame()
	if !slices.Contains(got, cases[0].tip) {
		t.Fatalf("tooltip %q did not show after delay: %q", cases[0].tip, got)
	}

	// Subsequent icons show their tooltips (chaining immediately within footTipChain).
	for _, tc := range cases[1:] {
		now = now.Add(50 * time.Millisecond)
		got = hover(f32.Pt(tc.x, rowY))
		if !slices.Contains(got, tc.tip) {
			t.Fatalf("hovering x=%v did not show tooltip %q: %q", tc.x, tc.tip, got)
		}
	}

	// Opening a menu suppresses footer tooltips.
	s.loadModeOpen = true
	got, _ = frame()
	if slices.Contains(got, "Restart to finish") {
		t.Fatalf("tooltip stayed visible while menu open: %q", got)
	}
}

// TestHeaderPlusMenuHasAddFolder verifies clicking the header "+" button opens
// a menu with "New tab" and "Add folder" emitting NewTab{Loose: true} and AddProject{}.
func TestHeaderPlusMenuHasAddFolder(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	st := loadTestState(nil)
	var s Sidebar
	frame, _, click := footerHarness(&s, &st, &now)
	frame()

	// Header "+" button sits inside w-1 = 287, right padding 18dp, size 28dp.
	plusPt := f32.Pt(float32(287-18-14), float32(headerH/2))

	got, evs := click(plusPt)
	if !s.newMenuOpen || len(evs) != 0 {
		t.Fatalf("clicking header +: open=%v evs=%#v", s.newMenuOpen, evs)
	}
	if !slices.Contains(got, "New tab") || !slices.Contains(got, "Add folder") {
		t.Fatalf("header + menu labels = %q, want New tab and Add folder", got)
	}

	s.newMenuItem[1].Click()
	_, evs = frame()
	if s.newMenuOpen || !slices.Contains(evs, Event(AddProject{})) {
		t.Fatalf("Add folder click: open=%v evs=%#v, want AddProject", s.newMenuOpen, evs)
	}

	// Clicking "New tab" in the same menu emits NewTab{Loose: true}.
	click(plusPt)
	s.newMenuItem[0].Click()
	_, evs = frame()
	if s.newMenuOpen || !slices.Contains(evs, Event(NewTab{Loose: true})) {
		t.Fatalf("New tab click: open=%v evs=%#v, want NewTab{Loose: true}", s.newMenuOpen, evs)
	}
}
