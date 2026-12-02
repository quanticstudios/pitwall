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

	// An arrow the popup ignores refuses before Enter.
	before := len(lp.got())
	if err := d.pressOffer(id, activity().UpdatedAt.UnixNano(), no); err == nil || !strings.Contains(err.Error(), "did not move") {
		t.Fatalf("ignored arrow: %v", err)
	}
	if got := lp.got()[before:]; strings.Contains(got, "\r") {
		t.Fatalf("pressed Enter after an ignored arrow: %q", got)
	}

	// Down moves the cursor onto No, then Enter picks it.
	lp.mu.Lock()
	lp.wrote = func() {
		if s := string(lp.input); strings.HasSuffix(s, "[B") || strings.HasSuffix(s, "OB") {
			wp.show(onNo, false)
		}
	}
	lp.mu.Unlock()
	before = len(lp.got())
	must(t, d.pressOffer(id, activity().UpdatedAt.UnixNano(), no))
	waitUntil(t, "Down then Enter", func() bool { return strings.HasSuffix(lp.got()[before:], "B\r") })
	lp.mu.Lock()
	lp.wrote = nil
	lp.mu.Unlock()

	wp.show(idle, false)
	waitUntil(t, "popup closed", func() bool { return d.stateOf(id) == model.StateCompleted })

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
