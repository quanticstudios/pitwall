package daemon

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

// TestIdlePopup checks a popup on a hooked Claude Code pane between turns:
// it waits on the user with its title and options as buttons, a button walks
// the cursor with arrows it checks one by one, a popup the user opened in the
// TUI stays theirs, and the pane goes back to its last state when it closes.
func TestIdlePopup(t *testing.T) {
	shortenWaitTimings(t, 20*time.Millisecond, 90*time.Millisecond, 250*time.Millisecond)
	oldWait := answerWait.set(100 * time.Millisecond)
	t.Cleanup(func() { answerWait.set(oldWait) })
	d, lp, id := openLive(t, 100)
	wp := &wideLivePane{lp}
	d.mu.Lock()
	d.panes[id] = wp
	d.mu.Unlock()
	activity := func() model.Activity { return d.activityOf(id) }

	idle := loadAgentScreen(t, "claude-idle.txt")
	wp.show(idle, false)
	must(t, d.handle(context.Background(), proto.AgentEvent{Pane: id, Provider: model.ProviderClaude, Payload: []byte("completed")}))
	if s := d.stateOf(id); s != model.StateCompleted {
		t.Fatalf("state %q", s)
	}

	const title = "Make auto mode your default permission mode?"
	yes, no := "Yes, set auto mode as my default permission mode", "No, keep manual mode"
	onYes := loadAgentScreen(t, "popups/synthetic-claude-auto-mode-default.txt")
	onNo := strings.Replace(strings.Replace(onYes, " ❯ Yes", "   Yes", 1), "   No, keep", " ❯ No, keep", 1)
	wp.show(onYes, false)
	waitUntil(t, "popup waits", func() bool {
		a := activity()
		return a.State == model.StateAwaitingInput && len(a.Buttons) == 2
	})
	if a := activity(); a.Detail != title || !slices.Equal(a.Buttons, []string{yes, no}) {
		t.Fatalf("detail %q, buttons %q", a.Detail, a.Buttons)
	}
	d.mu.Lock()
	timed := d.turns.Has(id)
	d.mu.Unlock()
	if timed {
		t.Fatal("a popup between turns started a timed turn")
	}

	// An arrow the popup ignores refuses before Enter.
	before := len(lp.got())
	if err := d.pressOffer(id, activity().UpdatedAt.UnixNano(), no); err == nil || !strings.Contains(err.Error(), "did not move") {
		t.Fatalf("ignored arrow: %v", err)
	}
	if got := lp.got()[before:]; strings.Contains(got, "\r") {
		t.Fatalf("pressed Enter after an ignored arrow: %q", got)
	}

	// Until that Down shows, no button acts on the screen it left behind.
	time.Sleep(answerWait.get())
	if err := d.pressOffer(id, activity().UpdatedAt.UnixNano(), no); err == nil {
		t.Fatal("pressed again before the last Down showed")
	}
	if got := lp.got()[before:]; strings.Contains(got, "\r") {
		t.Fatalf("keys %q", got)
	}

	// The Down shows late; Enter picks No and the popup closes.
	wp.show(onNo, false)
	lp.mu.Lock()
	lp.wrote = func() {
		if strings.HasSuffix(string(lp.input), "\r") {
			wp.show(idle, false)
		}
	}
	lp.mu.Unlock()
	before = len(lp.got())
	must(t, d.pressOffer(id, activity().UpdatedAt.UnixNano(), no))
	waitUntil(t, "Enter", func() bool { return lp.got()[before:] == "\r" })
	lp.mu.Lock()
	lp.wrote = nil
	lp.mu.Unlock()

	waitUntil(t, "popup closed", func() bool { return d.stateOf(id) == model.StateCompleted })
	// The settle check the keys started finds the pane idle; the turn's
	// completed state stays.
	time.Sleep(4 * settleDelay.get())
	if s := d.stateOf(id); s != model.StateCompleted {
		t.Fatalf("after the popup closed the pane is %q", s)
	}

	// A popup the user opens with a key in the TUI stays theirs.
	d.noteUserKey(id, []byte("x"))
	wp.show(onYes, false)
	time.Sleep(120 * time.Millisecond)
	if s := d.stateOf(id); s != model.StateCompleted {
		t.Fatalf("user-opened popup made the pane %q", s)
	}
}

// TestTrustUnhooked answers folder trust, which Claude Code and Codex ask
// before any hook can fire: the screen alone makes the pane wait, and its
// trust button moves the cursor there before Enter.
func TestTrustUnhooked(t *testing.T) {
	oldWait := answerWait.set(time.Second)
	t.Cleanup(func() { answerWait.set(oldWait) })
	for _, tc := range []struct {
		fg          int
		file, title string
		from, to    string // the cursor rows before and after Down
		want        string // the keys the button sends
	}{
		{100, "claude-trust-folder.txt", "Accessing workspace:", " ❯ No, exit\n   Yes, I trust", "   No, exit\n ❯ Yes, I trust", "B\r"},
		{300, "codex-trust-folder-80.txt", "Folder access", "", "", "\r"},
	} {
		t.Run(tc.file, func(t *testing.T) {
			d, lp, id := openLive(t, tc.fg)
			wp := &wideLivePane{lp}
			d.mu.Lock()
			d.panes[id] = wp
			d.mu.Unlock()
			screen := loadAgentScreen(t, "popups/"+tc.file)
			wp.show(screen, false)
			label := map[int]string{100: "Yes, I trust this folder", 300: "Trust and continue"}[tc.fg]
			waitUntil(t, "trust waits", func() bool {
				a := d.activityOf(id)
				return a.State == model.StateAwaitingInput && slices.Contains(a.Buttons, label)
			})
			if a := d.activityOf(id); a.Detail != tc.title {
				t.Fatalf("detail %q", a.Detail)
			}
			if tc.from != "" {
				lp.mu.Lock()
				lp.wrote = func() {
					if s := string(lp.input); strings.HasSuffix(s, "[B") || strings.HasSuffix(s, "OB") {
						wp.show(strings.Replace(screen, tc.from, tc.to, 1), false)
					}
				}
				lp.mu.Unlock()
			}
			before := len(lp.got())
			must(t, d.pressOffer(id, d.activityOf(id).UpdatedAt.UnixNano(), label))
			waitUntil(t, "trust keys", func() bool { return strings.HasSuffix(lp.got()[before:], tc.want) })
			if got := lp.got()[before:]; strings.Count(got, "\r") != 1 {
				t.Fatalf("keys %q", got)
			}
		})
	}
}

// TestPopupMovedOn refuses a button shown for one popup once another with
// the same title replaced it: Codex's folder access for a second folder.
func TestPopupMovedOn(t *testing.T) {
	d, lp, id := openLive(t, 300)
	wp := &wideLivePane{lp}
	d.mu.Lock()
	d.panes[id] = wp
	d.mu.Unlock()
	const label = "Trust and continue"
	screen := loadAgentScreen(t, "popups/codex-trust-folder-80.txt")
	wp.show(screen, false)
	waitUntil(t, "trust waits", func() bool { return slices.Contains(d.activityOf(id).Buttons, label) })
	at := d.activityOf(id).UpdatedAt

	before := len(lp.got())
	wp.show(strings.Replace(screen, "codex-scratch-80", "other-folder", 1), false)
	if err := d.pressOffer(id, at.UnixNano(), label); err == nil {
		t.Fatal("a button for the first folder answered the second")
	}
	waitUntil(t, "the row moves on", func() bool { return !d.activityOf(id).UpdatedAt.Equal(at) })
	if err := d.pressOffer(id, at.UnixNano(), label); err == nil {
		t.Fatal("a stale button answered after the row moved on")
	}
	if got := lp.got()[before:]; got != "" {
		t.Fatalf("stale buttons sent %q", got)
	}
	must(t, d.pressOffer(id, d.activityOf(id).UpdatedAt.UnixNano(), label))
	waitUntil(t, "Enter", func() bool { return lp.got()[before:] == "\r" })
}

// TestPopupPressQueued keeps a second button from acting on a screen the
// first button's keys have not redrawn yet: Enter for No after a Down for
// Yes would pick Yes.
func TestPopupPressQueued(t *testing.T) {
	oldWait := answerWait.set(150 * time.Millisecond)
	t.Cleanup(func() { answerWait.set(oldWait) })
	d, lp, id := openLive(t, 100)
	wp := &wideLivePane{lp}
	d.mu.Lock()
	d.panes[id] = wp
	d.mu.Unlock()
	wp.show(loadAgentScreen(t, "popups/claude-trust-folder.txt"), false)
	const yes, no = "Yes, I trust this folder", "No, exit"
	waitUntil(t, "trust waits", func() bool { return slices.Contains(d.activityOf(id).Buttons, yes) })
	at := d.activityOf(id).UpdatedAt.UnixNano()

	before := len(lp.got())
	first := make(chan error, 1)
	go func() { first <- d.pressOffer(id, at, yes) }()
	waitUntil(t, "Down", func() bool { return strings.Contains(lp.got()[before:], "B") })
	if err := d.pressOffer(id, at, no); err == nil {
		t.Fatal("a second button pressed over the first one's Down")
	}
	<-first
	if got := lp.got()[before:]; strings.Contains(got, "\r") {
		t.Fatalf("keys %q", got)
	}
}

// TestPopupClosedUnhooked puts back the completed state of an unhooked
// pane when a popup over its idle prompt closes.
func TestPopupClosedUnhooked(t *testing.T) {
	d, lp, id := openLive(t, 100)
	wp := &wideLivePane{lp}
	d.mu.Lock()
	d.panes[id] = wp
	d.mu.Unlock()
	idle := loadAgentScreen(t, "claude-idle.txt")
	wp.show(loadAgentScreen(t, "claude-spinner.txt"), false)
	waitUntil(t, "working", func() bool { return d.stateOf(id) == model.StateWorking })
	wp.show(idle, false)
	waitUntil(t, "completed", func() bool { return d.stateOf(id) == model.StateCompleted })
	wp.show(loadAgentScreen(t, "popups/synthetic-claude-auto-mode-default.txt"), false)
	waitUntil(t, "popup waits", func() bool { return d.stateOf(id) == model.StateAwaitingInput })
	wp.show(idle, false)
	waitUntil(t, "popup closed", func() bool { return d.stateOf(id) != model.StateAwaitingInput })
	time.Sleep(4 * settleDelay.get())
	if s := d.stateOf(id); s != model.StateCompleted {
		t.Fatalf("after the popup closed the pane is %q", s)
	}
}
