package daemon

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/session"
)

// trustCard is the chat card pane id's chat shows now, after a catch-up.
func trustCard(t *testing.T, d *Daemon, id string) ([]session.InputRequest, []session.Approval) {
	t.Helper()
	pc, live, ok := d.paneChatOf(id)
	if !ok {
		t.Fatal("no pane chat")
	}
	pc.mu.Lock()
	defer pc.mu.Unlock()
	_ = pc.catchUp(live)
	return slices.Clone(pc.snap.PendingUserInputs), slices.Clone(pc.snap.PendingApprovals)
}

// TestTrustCard: each agent's folder-trust prompt, captured from its
// current version, makes the tab wait and notify, and shows in the pane's
// chat and on the phone's tab as a question with the agent's own options and
// no typed answer; the phone's answer presses the option on the screen, a
// typed answer presses nothing, and the card goes when the prompt does.
func TestTrustCard(t *testing.T) {
	oldWait := answerWait.set(time.Second)
	t.Cleanup(func() { answerWait.set(oldWait) })
	for _, c := range []struct {
		name, file, idle string
		fg               int
		from, to         string // the cursor rows before and after Down
		options          []string
		pick, keys       string
	}{
		{"claude", "popups/claude-trust-folder-2-1-352.txt", "claude-idle.txt", 100, " ❯ No, exit\n   Yes, I trust", "   No, exit\n ❯ Yes, I trust",
			[]string{"No, exit", "Yes, I trust this folder"}, "Yes, I trust this folder", "B\r"},
		{"claude 2.1.355", "popups/claude-trust-folder-2-1-355.txt", "claude-idle.txt", 100, " ❯ No, exit\n   Yes, I trust", "   No, exit\n ❯ Yes, I trust",
			[]string{"No, exit", "Yes, I trust this folder"}, "Yes, I trust this folder", "B\r"},
		{"codex", "popups/codex-trust-folder-0-179.txt", "codex-idle.txt", 300, "", "",
			[]string{"Trust and continue", "Back to Agent Command Center"}, "Trust and continue", "\r"},
		{"agy", "popups/agy-trust-folder-1-6-1.txt", "antigravity-idle.txt", 900, "", "",
			[]string{"Yes, I trust this folder", "No, exit"}, "No, exit", "\x1b"},
	} {
		t.Run(c.name, func(t *testing.T) {
			d, lp, id := openLive(t, c.fg)
			wp := &wideLivePane{lp}
			d.mu.Lock()
			d.panes[id] = wp
			d.mu.Unlock()
			if c.name == "agy" { // as TestAgyHookedScreenPromptsAndNotification starts agy
				shortenWaitTimings(t, 20*time.Millisecond, 500*time.Millisecond, 200*time.Millisecond)
				useReportHooks(d)
				wp.show(loadAgentScreen(t, "antigravity-working.txt"), false)
				for _, name := range []string{"session_start.json", "pre_invocation.json"} {
					b, err := os.ReadFile(filepath.Join("..", "agent", "testdata", "antigravity", name))
					if err != nil {
						t.Fatal(err)
					}
					must(t, d.agentEvent(context.Background(), proto.AgentEvent{Pane: id, Provider: model.ProviderAntigravity, Payload: agent.FromAntigravity(b)}))
				}
			}
			d.mu.Lock()
			notif, _ := model.DecideNotifications(model.Notifications{}, d.attended(), false, "", time.Now())
			d.mu.Unlock()
			screen := loadAgentScreen(t, c.file)
			wp.show(screen, false)
			if c.from != "" {
				lp.mu.Lock()
				lp.wrote = func() {
					if s := string(lp.input); strings.HasSuffix(s, "[B") || strings.HasSuffix(s, "OB") {
						wp.show(strings.Replace(screen, c.from, c.to, 1), false)
					}
				}
				lp.mu.Unlock()
			}
			waitUntil(t, "trust waits", func() bool {
				a := d.activityOf(id)
				return a.State == model.StateAwaitingInput && len(a.Buttons) > 0
			})
			d.mu.Lock()
			_, sent := model.DecideNotifications(notif, d.attended(), false, "", time.Now().Add(model.NotificationInterval+time.Second))
			d.mu.Unlock()
			if len(sent) != 1 || sent[0].State != model.StateAwaitingInput {
				t.Fatalf("notifications %+v", sent)
			}

			inputs, approvals := trustCard(t, d, id)
			if len(approvals) != 0 || len(inputs) != 1 || len(inputs[0].Questions) != 1 {
				t.Fatalf("cards: inputs %+v, approvals %+v", inputs, approvals)
			}
			q := inputs[0].Questions[0]
			var labels []string
			for _, o := range q.Options {
				labels = append(labels, o.Label)
			}
			if !slices.Equal(labels, c.options) || q.AllowCustomAnswer == nil || *q.AllowCustomAnswer {
				t.Fatalf("question %+v", q)
			}

			// The phone lists the same card on the tab and answers it by id.
			var phone []remote.Request
			for _, tab := range d.phoneTabs() {
				if tab.Pane == id {
					phone = tab.Requests
				}
			}
			if len(phone) != 1 || phone[0].ID != inputs[0].ID || phone[0].Kind != "input" || len(phone[0].Questions) != 1 || len(phone[0].Questions[0].Options) != len(c.options) {
				t.Fatalf("phone requests %+v", phone)
			}

			_, live, _ := d.paneChatOf(id)
			before := len(lp.got())
			if err := d.paneAnswer(id, live, proto.ChatAnswer{Chat: id, Request: inputs[0].ID, Answers: map[string][]string{q.ID: {"maybe later"}}}); err == nil || lp.got()[before:] != "" {
				t.Fatalf("a typed answer: %v, keys %q", err, lp.got()[before:])
			}
			must(t, d.remoteInput(id, phone[0].ID, map[string][]string{q.ID: {c.pick}}))
			waitUntil(t, "keys", func() bool { return strings.HasSuffix(lp.got()[before:], c.keys) })

			wp.show(loadAgentScreen(t, c.idle), false)
			waitUntil(t, "card gone", func() bool {
				inputs, _ := trustCard(t, d, id)
				return len(inputs) == 0
			})
		})
	}
}

// TestTrustCardStale: a trust card answered after the screen moved on, to
// the idle prompt or to another folder's trust prompt, is refused and sends
// no keys.
func TestTrustCardStale(t *testing.T) {
	oldWait := answerWait.set(time.Second)
	t.Cleanup(func() { answerWait.set(oldWait) })
	const yes = "Yes, I trust this folder"
	screen := loadAgentScreen(t, "popups/claude-trust-folder-2-1-352.txt")
	for _, c := range []struct{ name, next string }{
		{"idle", loadAgentScreen(t, "claude-idle.txt")},
		{"another folder", strings.Replace(screen, "/home/tester/.cache/popup-probe/scratch", "/home/tester/.cache/popup-probe/other", 1)},
	} {
		t.Run(c.name, func(t *testing.T) {
			d, lp, id := openLive(t, 100)
			wp := &wideLivePane{lp}
			d.mu.Lock()
			d.panes[id] = wp
			d.mu.Unlock()
			wp.show(screen, false)
			waitUntil(t, "trust waits", func() bool { return slices.Contains(d.activityOf(id).Buttons, yes) })
			inputs, _ := trustCard(t, d, id)
			if len(inputs) != 1 {
				t.Fatalf("cards %+v", inputs)
			}
			at := d.activityOf(id).UpdatedAt
			wp.show(c.next, false)
			waitUntil(t, "moved on", func() bool { return !d.activityOf(id).UpdatedAt.Equal(at) })
			_, live, _ := d.paneChatOf(id)
			before := len(lp.got())
			err := d.paneAnswer(id, live, proto.ChatAnswer{Chat: id, Request: inputs[0].ID, Answers: map[string][]string{"trust": {yes}}})
			t.Logf("refused: %v", err)
			if time.Sleep(100 * time.Millisecond); err == nil || lp.got()[before:] != "" {
				t.Fatalf("stale answer: %v, keys %q", err, lp.got()[before:])
			}
		})
	}
}
