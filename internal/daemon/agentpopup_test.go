package daemon

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/timelog"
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
	timing := filepath.Join(t.TempDir(), "timing.jsonl")
	tl, err := timelog.Open(timing)
	if err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	d.o.Timing = tl
	d.mu.Unlock()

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
	d.mu.Lock()
	d.o.Timing = nil
	d.mu.Unlock()
	tl.Close(time.Second)
	evs, err := timelog.Read(timing, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range evs {
		if e.Kind == timelog.Turn {
			t.Fatalf("a popup between turns logged a turn: %+v", e)
		}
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

// trustPane opens an unhooked Claude Code pane on its trust dialog, with a
// path line of path, and waits for its buttons.
func trustPane(t *testing.T, path string) (*Daemon, *livePane, *wideLivePane, string, string) {
	t.Helper()
	d, lp, id := openLive(t, 100)
	wp := &wideLivePane{lp}
	d.mu.Lock()
	d.panes[id] = wp
	d.mu.Unlock()
	screen := strings.Replace(loadAgentScreen(t, "popups/claude-trust-folder.txt"), "/home/tester/.cache/popup-probe/scratch", path, 1)
	wp.show(screen, false)
	waitUntil(t, "trust waits", func() bool { return slices.Contains(d.activityOf(id).Buttons, "Yes, I trust this folder") })
	return d, lp, wp, id, screen
}

// onYes is the trust screen with its cursor moved to Yes.
func onYes(screen string) string {
	return strings.Replace(screen, " ❯ No, exit\n   Yes, I trust", "   No, exit\n ❯ Yes, I trust", 1)
}

// TestPopupChangedMidPress refuses Enter when, after its arrow, the
// screen shows another folder's dialog, even one that differs only past a
// wide gap.
func TestPopupChangedMidPress(t *testing.T) {
	oldWait := answerWait.set(time.Second)
	t.Cleanup(func() { answerWait.set(oldWait) })
	d, lp, wp, id, screen := trustPane(t, "/tmp/project   A")
	other := onYes(strings.Replace(screen, "/tmp/project   A", "/tmp/project   B", 1))
	lp.mu.Lock()
	lp.wrote = func() {
		if s := string(lp.input); strings.HasSuffix(s, "[B") || strings.HasSuffix(s, "OB") {
			wp.show(other, false)
		}
	}
	lp.mu.Unlock()
	before := len(lp.got())
	if err := d.pressOffer(id, d.activityOf(id).UpdatedAt.UnixNano(), "Yes, I trust this folder"); err == nil {
		t.Fatal("pressed on into another folder's dialog")
	}
	if got := lp.got()[before:]; strings.Contains(got, "\r") {
		t.Fatalf("keys %q", got)
	}
}

// TestPopupOtherKeys refuses Enter when another key reached the tab after
// the button's arrow, before the screen showed it.
func TestPopupOtherKeys(t *testing.T) {
	oldWait := answerWait.set(time.Second)
	t.Cleanup(func() { answerWait.set(oldWait) })
	d, lp, wp, id, screen := trustPane(t, "/tmp/project")
	lp.mu.Lock()
	lp.wrote = func() {
		if s := string(lp.input); strings.HasSuffix(s, "[B") || strings.HasSuffix(s, "OB") {
			go func() {
				_ = d.handle(context.Background(), proto.Input{Pane: id, Data: []byte("x")})
				wp.show(onYes(screen), false)
			}()
		}
	}
	lp.mu.Unlock()
	before := len(lp.got())
	if err := d.pressOffer(id, d.activityOf(id).UpdatedAt.UnixNano(), "Yes, I trust this folder"); err == nil {
		t.Fatal("pressed Enter after another key")
	}
	if got := lp.got()[before:]; strings.Contains(got, "\r") {
		t.Fatalf("keys %q", got)
	}
}

// TestPopupQueueFull leaves the popup answerable when its input queue
// refused the button's key: nothing reached the agent.
func TestPopupQueueFull(t *testing.T) {
	d, lp, id := openLive(t, 300)
	wp := &wideLivePane{lp}
	d.mu.Lock()
	d.panes[id] = wp
	d.mu.Unlock()
	const label = "Trust and continue"
	wp.show(loadAgentScreen(t, "popups/codex-trust-folder-80.txt"), false)
	waitUntil(t, "trust waits", func() bool { return slices.Contains(d.activityOf(id).Buttons, label) })
	at := d.activityOf(id).UpdatedAt.UnixNano()
	d.mu.Lock()
	in := d.inputs[id]
	d.inputs[id] = make(chan []byte) // no reader: every key is refused
	d.mu.Unlock()
	if err := d.pressOffer(id, at, label); err == nil {
		t.Fatal("a refused key reported success")
	}
	d.mu.Lock()
	d.inputs[id] = in
	d.mu.Unlock()
	before := len(lp.got())
	must(t, d.pressOffer(id, at, label))
	waitUntil(t, "Enter", func() bool { return lp.got()[before:] == "\r" })
}

// TestPopupStuckOwn latches only the popup a failed press was for: a
// second folder's dialog that replaced it stays answerable.
func TestPopupStuckOwn(t *testing.T) {
	oldWait := answerWait.set(300 * time.Millisecond)
	t.Cleanup(func() { answerWait.set(oldWait) })
	d, lp, wp, id, screen := trustPane(t, "/tmp/project-a")
	at := d.activityOf(id).UpdatedAt
	first := make(chan error, 1)
	go func() { first <- d.pressOffer(id, at.UnixNano(), "Yes, I trust this folder") }()
	waitUntil(t, "Down", func() bool { return strings.Contains(lp.got(), "B") })
	wp.show(strings.Replace(screen, "/tmp/project-a", "/tmp/project-b", 1), false)
	waitUntil(t, "the row moves on", func() bool { return !d.activityOf(id).UpdatedAt.Equal(at) })
	if err := <-first; err == nil {
		t.Fatal("the first press went on")
	}
	time.Sleep(answerWait.get())
	before := len(lp.got())
	must(t, d.pressOffer(id, d.activityOf(id).UpdatedAt.UnixNano(), "No, exit"))
	waitUntil(t, "Enter", func() bool { return lp.got()[before:] == "\r" })
}

// TestPopupForegroundChanged forgets a popup when its agent leaves the
// foreground: the next agent at an idle prompt gets none of the last one's
// state back.
func TestPopupForegroundChanged(t *testing.T) {
	d, lp, id := openLive(t, 100)
	wp := &wideLivePane{lp}
	d.mu.Lock()
	d.panes[id] = wp
	d.mu.Unlock()
	wp.show(loadAgentScreen(t, "claude-spinner.txt"), false)
	waitUntil(t, "working", func() bool { return d.stateOf(id) == model.StateWorking })
	wp.show(loadAgentScreen(t, "claude-idle.txt"), false)
	waitUntil(t, "completed", func() bool { return d.stateOf(id) == model.StateCompleted })
	wp.show(loadAgentScreen(t, "popups/synthetic-claude-auto-mode-default.txt"), false)
	waitUntil(t, "popup waits", func() bool { return d.stateOf(id) == model.StateAwaitingInput })

	wp.show(idleScreen, false)
	lp.fgGroup.Store(200) // the shell
	waitUntil(t, "shell", func() bool { return d.stateOf(id) == "" })
	wp.show(loadAgentScreen(t, "codex-idle.txt"), false)
	lp.fgGroup.Store(300)
	time.Sleep(200 * time.Millisecond)
	if a := d.activityOf(id); a.State != "" {
		t.Fatalf("codex got %s %q", a.Provider, a.State)
	}
}
