package app

import (
	"slices"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/ui/board"
	"github.com/quanticstudios/pitwall/internal/ui/fleet"
)

func TestFleetPaletteApproval(t *testing.T) {
	u, b, keys, frame, _ := fleetWindow(t)
	for i := range b.st.Activities {
		a := &b.st.Activities[i]
		if a.WorkspaceID == "orch" || a.WorkspaceID == "w3" {
			a.State, a.Detail, a.Options = model.StatePendingApproval, "Allow bash?", nil
		}
	}
	u.fleet.view.Selected = "w3"
	keys(press("F", ctrlAlt))
	armAnswers(frame)
	st := b.State()
	u.runAction(&st, config.Action{Name: "allow_prompt"})
	u.fleet.view.Selected = "w2" // The new selection has not been drawn.
	u.runAction(&st, config.Action{Name: "deny_prompt"})
	var answers []proto.Answer
	for _, m := range b.Sent() {
		if a, ok := m.(proto.Answer); ok {
			answers = append(answers, a)
		}
	}
	if len(answers) != 1 || answers[0].Pane != "pw3" || !answers[0].Allow || !u.fleet.on {
		t.Fatalf("palette sent %+v, Fleet open %v; want Allow on pw3 and Fleet open", answers, u.fleet.on)
	}
}

func TestPeekAnswersOverFleet(t *testing.T) {
	for _, via := range []string{"key", "palette"} {
		t.Run(via, func(t *testing.T) {
			u, b, keys, _, _ := fleetWindow(t)
			var want proto.Answer
			for i := range b.st.Activities {
				a := &b.st.Activities[i]
				if a.WorkspaceID == "orch" || a.WorkspaceID == "w3" {
					a.State, a.Detail, a.Options = model.StatePendingApproval, "Allow bash?", nil
				}
				if a.PaneID == "pw3" {
					want = proto.Answer{Pane: a.PaneID, At: a.UpdatedAt.UnixNano(), Allow: true}
				}
			}
			u.fleet.view.Selected = "w3"
			keys(press("F", ctrlAlt), press(key.NameSpace, 0))
			if u.nav.peek != "pw3" {
				t.Fatalf("Space peeked at %q, want pw3", u.nav.peek)
			}
			cs := key.ModCtrl | key.ModShift
			if via == "key" {
				keys(press("Y", cs))
			} else {
				keys(press("P", cs), press("A", 0), press("L", 0), press("L", 0), press("O", 0), press("W", 0))
				if !u.pal.open || u.pal.query != "allow" {
					t.Fatalf("palette open %v, query %q", u.pal.open, u.pal.query)
				}
				keys(press(key.NameReturn, 0))
			}
			var answers []proto.Answer
			for _, m := range b.Sent() {
				switch m := m.(type) {
				case proto.Answer:
					answers = append(answers, m)
				case proto.Input:
					t.Errorf("approval typed %q into %s", m.Data, m.Pane)
				}
			}
			if !slices.Equal(answers, []proto.Answer{want}) || u.nav.peek != "pw3" || !u.fleet.on {
				t.Fatalf("answers %+v, want %+v; peek %q, Fleet open %v", answers, want, u.nav.peek, u.fleet.on)
			}
		})
	}
}

func TestBoardPaletteApproval(t *testing.T) {
	now := time.Now().Add(-board.Arming - time.Second)
	u, keys := keyWindowClock(t, conventional, func() time.Time { return now })
	st := u.b.State()
	u.nav.selectWorkspace(&st, "w4", "g") // This tab has an approval behind Board.
	keys(press("M", key.ModCtrl|key.ModShift))
	u.runAction(&st, config.Action{Name: "allow_prompt"})
	keys(press(key.NameDownArrow, 0))
	u.runAction(&st, config.Action{Name: "deny_prompt"})
	var answers []proto.Answer
	for _, m := range u.b.(*FakeBackend).Sent() {
		if a, ok := m.(proto.Answer); ok {
			answers = append(answers, a)
		}
	}
	if len(answers) != 1 || answers[0].Allow || !u.boardOn {
		t.Fatalf("palette sent %+v, Board open %v; want Deny on the focused card and Board open", answers, u.boardOn)
	}
}

type observingFleet struct {
	*FakeFleet
	onSend func(any)
}

func (b observingFleet) Send(msg any) error {
	b.onSend(msg)
	return b.FakeFleet.Send(msg)
}

func TestPaneActionsRevealTarget(t *testing.T) {
	for _, overlay := range []string{"Fleet", "Board", "Monitor"} {
		t.Run(overlay, func(t *testing.T) {
			u, b, keys, frame, _ := fleetWindow(t)
			toggle := map[string]func(){"Fleet": u.toggleFleet, "Board": u.toggleBoard, "Monitor": u.toggleMonitor}[overlay]
			popup := config.Chord{Name: "G", Mods: ctrlAlt}
			u.cfg.Popups = []config.Popup{{Chord: popup, Command: []string{"sh"}}}
			sent := 0
			u.b = observingFleet{b, func(msg any) {
				want, target := "porch", ""
				switch m := msg.(type) {
				case proto.ClosePane:
					target = m.Pane
				case proto.ClearPane:
					target = m.Pane
				case proto.OpenPane:
					target = m.Target
				case proto.OpenPopup:
					want, target = "orch", m.WorkspaceID
				default:
					return
				}
				sent++
				if u.fleet.on || u.boardOn || u.mon.on || target != want {
					t.Errorf("%T on %q, Fleet %v, Board %v, Monitor %v", msg, target, u.fleet.on, u.boardOn, u.mon.on)
				}
			}}
			toggle()
			frame()
			keys(press(popup.Name, popup.Mods))
			u.boardOn, u.mon.on = false, false
			u.closeFleet()
			toggle()
			frame()
			st := b.State()
			u.runAction(&st, config.Action{Name: "clear_pane"})
			u.boardOn, u.mon.on = false, false
			u.closeFleet()
			toggle()
			u.runAction(&st, config.Action{Name: "split_down", Pane: true})
			frame()
			u.boardOn, u.mon.on = false, false
			u.closeFleet()
			u.nav.setFocus("porch")
			toggle()
			frame()
			keys(press("W", key.ModCtrl|key.ModShift))
			if sent != 4 {
				t.Fatalf("sent %d pane actions, want 4", sent)
			}
		})
	}
}

func TestFleetRespawnRefusalClearsProgress(t *testing.T) {
	var r *input.Router
	u, b, keys, frame, _ := fleetWindow(t, &r)
	u.fleet.view.Selected = "w3"
	keys(press("F", ctrlAlt))
	click := func(x, y float32) {
		p := f32.Pt(x, y)
		r.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: p},
			pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: p})
		frame()
	}
	click(1220, 832) // Respawn as
	for range 20 {
		frame()
	}
	keys(press(key.NameDownArrow, 0), press(key.NameReturn, 0)) // First preset
	click(1220, 832)                                            // Confirm
	frame()
	if !slices.Contains(b.Sent(), any(proto.RespawnAs{Workspace: "w3", Pane: "pw3", Preset: "Opus high"})) {
		t.Fatal("inspector did not send RespawnAs for w3")
	}
	if got := u.fleet.shownInspect.Feedback; got != "Respawning as Opus high…" {
		t.Fatalf("feedback before refusal = %q", got)
	}
	b.st.Notice = proto.RespawnRefusedPrefix + "no preset \"Opus high\""
	frame()
	if got := u.fleet.shownInspect.Feedback; got != "" {
		t.Fatalf("feedback after refusal = %q, want progress cleared", got)
	}
}

func TestFleetRespawnClearsOldRefusal(t *testing.T) {
	u, b, keys, frame, _ := fleetWindow(t)
	u.fleet.view.Selected = "w3"
	keys(press("F", ctrlAlt))
	stale := proto.RespawnRefusedPrefix + "no preset \"Opus high\""
	b.st.Notice = stale
	st := b.State()
	f, workers := u.fleetFrame(&st, time.Now())
	u.fleetAct(&st, fleet.Act{Kind: fleet.ActRespawn, Lane: "w3", Pane: "pw3", Preset: "Opus high"}, workers["w3"], f.Inspect)
	frame()
	if got := u.fleet.shownInspect.Feedback; got != "Respawning as Opus high…" {
		t.Fatalf("feedback while the old refusal is still in state = %q", got)
	}
	sent := b.Sent()
	dismiss := slices.Index(sent, any(proto.DismissNotice{Notice: stale}))
	respawn := slices.Index(sent, any(proto.RespawnAs{Workspace: "w3", Pane: "pw3", Preset: "Opus high"}))
	if dismiss < 0 || respawn <= dismiss {
		t.Fatal("expected the old refusal to be dismissed before sending RespawnAs")
	}
	b.st.Notice = ""
	frame()
	b.st.Notice = stale
	frame()
	if got := u.fleet.shownInspect.Feedback; got != "" {
		t.Fatalf("feedback after the retry was refused = %q, want progress cleared", got)
	}
}

func TestFleetCrewReturnYieldsToPalette(t *testing.T) {
	var r *input.Router
	u, _, keys, frame, focused := fleetWindow(t, &r)
	u.nav.panelOpen = true
	for range 20 {
		frame()
	}
	u.panel.view.FocusCrew()
	frame()
	frame()
	keys(press("F", 0))
	for range 20 {
		frame()
	}
	if !u.fleet.on || u.fleet.back != "crew" {
		t.Fatal("Fleet did not open from Crew")
	}
	r.Queue(press(key.NameEscape, 0))
	frame()
	r.Queue(press("P", key.ModCtrl|key.ModShift))
	frame()
	for range 20 {
		frame()
		if !u.pal.open || !focused(&u.pal.ed) || u.panel.view.CrewFocused() {
			t.Fatalf("palette open %v, editor focused %v, Crew focused %v",
				u.pal.open, focused(&u.pal.ed), u.panel.view.CrewFocused())
		}
	}
}
