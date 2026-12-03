package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/logs"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/pane"
	"github.com/quanticstudios/pitwall/internal/progstatus"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/vt"
	"github.com/quanticstudios/pitwall/internal/web"
)

// talkDaemon is a daemon with real hook parsing and one tab of panes a and
// b, neither reported on yet.
func talkDaemon(t *testing.T) (*Daemon, *fakes) {
	t.Helper()
	return talkDaemonWith(t, func(*Options) {})
}

// talkDaemonWith is talkDaemon with its options edited before it starts.
func talkDaemonWith(t *testing.T, edit func(*Options)) (*Daemon, *fakes) {
	t.Helper()
	f := &fakes{statsCalls: map[string]int{}}
	f.saved = model.State{
		Sessions: []model.Session{{ID: "s", Name: "work"}},
		Workspaces: []model.Workspace{{ID: "w", SessionID: "s", Name: "w", Tabs: []model.Tab{{ID: "t", Layout: &layout.Node{
			Dir: layout.Horizontal, Children: []*layout.Node{{Pane: "a"}, {Pane: "b"}}}}}, ActiveTab: "t"}},
		Panes: []model.Pane{{ID: "a", WorkspaceID: "w"}, {ID: "b", WorkspaceID: "w"}},
	}
	o := f.options()
	o.Derive = agent.Derive
	edit(&o)
	d, err := NewWith(o)
	if err != nil {
		t.Fatal(err)
	}
	return d, f
}

func claudeHook(t *testing.T, d *Daemon, pane, payload string) {
	t.Helper()
	if err := d.agentEvent(context.Background(), proto.AgentEvent{Pane: pane, Provider: model.ProviderClaude, Payload: []byte(payload)}); err != nil {
		t.Fatal(err)
	}
}

func TestPrompt(t *testing.T) {
	d, f := talkDaemon(t)
	refused := func(pane, want string) {
		t.Helper()
		if err := d.prompt(proto.Prompt{Pane: pane, Text: "fix it"}); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("prompt %s: %v, want an error with %q", pane, err, want)
		}
	}
	refused("b", "runs no agent")
	d.mu.Lock()
	d.setProvider("b", model.ProviderAider) // an agent pitwall reads from its screen
	d.mu.Unlock()
	refused("b", "reports nothing through hooks")

	claudeHook(t, d, "a", `{"hook_event_name":"UserPromptSubmit","prompt":"plan"}`)
	refused("a", "working")
	claudeHook(t, d, "a", `{"hook_event_name":"PermissionRequest","tool_name":"Bash","tool_input":{"description":"Run make"}}`)
	refused("a", "waits on the user: Bash\nRun make")
	claudeHook(t, d, "a", `{"hook_event_name":"Stop","last_assistant_message":"done"}`)
	f.pane(0).mu.Lock()
	f.pane(0).screen = []string{" Do you want to proceed?", " > 1. Yes", " Esc to cancel"}
	f.pane(0).mu.Unlock()
	refused("a", "shows a prompt")
	if got := f.pane(0).got(); got != "" {
		t.Fatalf("a refused prompt typed %q", got)
	}

	f.pane(0).mu.Lock()
	f.pane(0).screen, f.pane(0).modes = nil, vt.Modes{BracketedPaste: true}
	f.pane(0).mu.Unlock()
	if err := d.prompt(proto.Prompt{Pane: "a", Text: "fix\x1b[201~ it"}); err != nil {
		t.Fatal(err)
	}
	want := "\x1b[200~fix[201~ it\x1b[201~\r"
	if got := gotAfter(t, f.pane(0), 0, len(want)); got != want {
		t.Fatalf("typed %q, want %q", got, want)
	}

	// Codex sends its first hook with its first prompt: seen running, it
	// takes one.
	d.mu.Lock()
	d.setProvider("b", model.ProviderCodex)
	d.mu.Unlock()
	if err := d.prompt(proto.Prompt{Pane: "b", Text: "review"}); err != nil {
		t.Fatal(err)
	}
	if got := gotAfter(t, f.pane(1), 0, 7); got != "review\r" {
		t.Fatalf("codex got %q", got)
	}
}

// The full last message of a finished turn is kept per pane, redacted and
// capped, until the next prompt or the pane closes.
func TestRead(t *testing.T) {
	d, f := talkDaemon(t)
	read := func(pane string) proto.ReadResult { return d.read(proto.Read{Pane: pane}) }
	if r := read("a"); r.Err == "" {
		t.Fatalf("a reply before any turn: %+v", r)
	}
	long := strings.Repeat("é", maxReply+10)
	claudeHook(t, d, "a", `{"hook_event_name":"Stop","last_assistant_message":"`+long+`"}`)
	if r := read("a"); len([]rune(r.Text)) != maxReply {
		t.Fatalf("kept %d runes, want %d", len([]rune(r.Text)), maxReply)
	}
	claudeHook(t, d, "a", `{"hook_event_name":"Stop","last_assistant_message":"The plan:\n1. API_KEY=hunter2hunter2"}`)
	if r := read("a"); r.Err != "" || r.Text != "The plan:\n1. API_KEY="+logs.Redacted {
		t.Fatalf("read %+v", r)
	}
	// A subagent's stop is no reply of the pane's agent.
	claudeHook(t, d, "a", `{"hook_event_name":"SubagentStop","last_assistant_message":"inner"}`)
	if r := read("a"); !strings.HasPrefix(r.Text, "The plan") {
		t.Fatalf("after SubagentStop: %+v", r)
	}
	if err := d.prompt(proto.Prompt{Pane: "a", Text: "again"}); err != nil {
		t.Fatal(err)
	}
	if r := read("a"); r.Err == "" {
		t.Fatalf("the last turn's reply after a new prompt: %+v", r)
	}

	f.pane(1).mu.Lock()
	f.pane(1).screen = []string{"$ make   ", "", "ok", "", ""}
	f.pane(1).mu.Unlock()
	if r := d.read(proto.Read{Pane: "b", Screen: true}); r.Text != "$ make\n\nok" {
		t.Fatalf("screen %q", r.Text)
	}

	claudeHook(t, d, "a", `{"hook_event_name":"Stop","last_assistant_message":"bye"}`)
	if err := d.closePane("a"); err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	_, kept := d.replies["a"]
	d.mu.Unlock()
	if kept || read("a").Err == "" {
		t.Fatal("a closed pane's reply is kept")
	}
}

// TestSend queues messages per pane and types each, under a header naming
// its sender, when the agent sits at its prompt and the user is not
// typing, one per turn.
func TestSend(t *testing.T) {
	d, f := talkDaemon(t)
	oldSettle, oldQuiet := sendSettle.set(250*time.Millisecond), sendQuiet.set(300*time.Millisecond)
	t.Cleanup(func() {
		// why: a deliver timer can outlive the test and read these as they
		// are put back. An empty queue makes a late deliver return before
		// reading them, and sendMu waits out one already running.
		d.mu.Lock()
		for _, w := range d.mail.wake {
			w.Stop()
		}
		clear(d.mail.queue)
		d.mu.Unlock()
		d.sendMu.Lock()
		sendSettle.set(oldSettle)
		sendQuiet.set(oldQuiet)
		d.sendMu.Unlock()
	})
	a := f.pane(0)
	send := func(from, text string) error {
		t.Helper()
		return d.send(proto.Send{Pane: "a", From: from, Text: text})
	}
	// typed waits for the next message after n bytes of a's input.
	typed := func(n int, text string) {
		t.Helper()
		want := `[pitwall: message from claude in #1.2; reply with: pitwall send @b "..."] ` + text + "\r"
		if got := gotAfter(t, a, n, len(want)); got != want {
			t.Fatalf("typed %q, want %q", got, want)
		}
	}
	// quiet checks that nothing past n bytes reached a.
	quiet := func(n int) {
		t.Helper()
		time.Sleep(150 * time.Millisecond)
		if got := a.got(); len(got) != n {
			t.Fatalf("typed %q too soon", got[n:])
		}
	}
	d.mu.Lock()
	d.setProvider("b", model.ProviderClaude)
	d.mu.Unlock()

	if err := d.send(proto.Send{Pane: "a", From: "a", Text: "me"}); err == nil || !strings.Contains(err.Error(), "sending pane") {
		t.Fatalf("a send to its own pane: %v", err)
	}
	if err := send("b", "hi"); err == nil || !strings.Contains(err.Error(), "runs no agent") {
		t.Fatalf("a send to a shell: %v", err)
	}

	// Idle: typed at once, after the header.
	claudeHook(t, d, "a", `{"hook_event_name":"SessionStart","source":"startup"}`)
	if err := send("b", "hi"); err != nil {
		t.Fatal(err)
	}
	typed(0, "hi")
	n := len(a.got())

	// Working: typed sendSettle after the Stop, two in order, one per turn.
	claudeHook(t, d, "a", `{"hook_event_name":"UserPromptSubmit","prompt":"hi"}`)
	if err := send("b", "one"); err != nil {
		t.Fatal(err)
	}
	if err := send("b", "two"); err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	queued := d.snapshot().Queued["a"]
	d.mu.Unlock()
	if queued != 2 {
		t.Fatalf("queued %d, want 2", queued)
	}
	quiet(n)
	claudeHook(t, d, "a", `{"hook_event_name":"Stop","last_assistant_message":"ok"}`)
	quiet(n) // sendSettle
	typed(n, "one")
	n = len(a.got())
	if err := send("b", "three"); err != nil { // a wake before the turn "one" started reports
		t.Fatal(err)
	}
	quiet(n)
	claudeHook(t, d, "a", `{"hook_event_name":"UserPromptSubmit","prompt":"one"}`)
	claudeHook(t, d, "a", `{"hook_event_name":"Stop","last_assistant_message":"ok"}`)
	typed(n, "two")
	n = len(a.got())
	claudeHook(t, d, "a", `{"hook_event_name":"UserPromptSubmit","prompt":"two"}`)
	claudeHook(t, d, "a", `{"hook_event_name":"Stop","last_assistant_message":"ok"}`)
	typed(n, "three")
	n = len(a.got())

	// Blocked: held until the prompt is answered and the turn ends.
	claudeHook(t, d, "a", `{"hook_event_name":"UserPromptSubmit","prompt":"three"}`)
	claudeHook(t, d, "a", `{"hook_event_name":"PermissionRequest","tool_name":"Bash","tool_input":{"description":"Run make"}}`)
	if err := send("b", "held"); err != nil {
		t.Fatal(err)
	}
	quiet(n)
	claudeHook(t, d, "a", `{"hook_event_name":"PostToolUse","tool_name":"Bash"}`)
	quiet(n)
	claudeHook(t, d, "a", `{"hook_event_name":"Stop","last_assistant_message":"ok"}`)
	typed(n, "held")
	n = len(a.got())

	// A key of the user's holds the next message for sendQuiet; a focus
	// report is no key.
	claudeHook(t, d, "a", `{"hook_event_name":"UserPromptSubmit","prompt":"held"}`)
	claudeHook(t, d, "a", `{"hook_event_name":"Stop","last_assistant_message":"ok"}`)
	d.noteUserKey("a", []byte("x"))
	if err := send("b", "four"); err != nil {
		t.Fatal(err)
	}
	quiet(n)
	typed(n, "four")
	n = len(a.got())
	d.mu.Lock()
	key := d.mail.keyAt["a"]
	d.mu.Unlock()
	d.noteUserKey("a", []byte("\x1b[I"))
	d.mu.Lock()
	focused := d.mail.keyAt["a"]
	d.mu.Unlock()
	if focused != key {
		t.Fatal("a focus report counts as a key")
	}

	// The loop guard: agents get sendLimit messages to a pane between two
	// of the user's keys; a script is not counted.
	claudeHook(t, d, "a", `{"hook_event_name":"UserPromptSubmit","prompt":"four"}`)
	d.noteUserKey("a", []byte("y"))
	for i := range sendLimit {
		if err := send("b", fmt.Sprint(i)); err != nil {
			t.Fatalf("message %d: %v", i+1, err)
		}
	}
	if err := send("b", "more"); err == nil || !strings.Contains(err.Error(), "ask the user") {
		t.Fatalf("message %d: %v", sendLimit+1, err)
	}
	if err := send("", "from cron"); err != nil {
		t.Fatalf("a script past the limit: %v", err)
	}
	d.noteUserKey("a", []byte("z"))
	if err := send("b", "more"); err != nil {
		t.Fatalf("after a key: %v", err)
	}

	// Closing the pane drops its queue; a send to it then fails.
	if err := d.closePane("a"); err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	left, st := len(d.mail.queue), d.snapshot()
	d.mu.Unlock()
	if left != 0 || st.Queued != nil {
		t.Fatalf("a closed pane keeps %d queues, %v", left, st.Queued)
	}
	if err := send("b", "hello?"); err == nil || !strings.Contains(err.Error(), "no running pane") {
		t.Fatalf("a send to a closed pane: %v", err)
	}
	quiet(n)
}

// claudeBox is a Claude Code screen with text in its input box.
var claudeBox = []string{"────────", "❯ half a thought", "────────"}

// setScreen sets what pane p's screen shows.
func setScreen(p *fakePane, rows []string) {
	p.mu.Lock()
	p.screen = rows
	p.mu.Unlock()
}

// draftDaemon is talkDaemon with short message timings, and pane a's agent
// past a first turn.
func draftDaemon(t *testing.T) (*Daemon, *fakePane) {
	t.Helper()
	d, f := talkDaemon(t)
	oldSettle, oldQuiet, oldLook, oldBgStill := sendSettle.set(time.Millisecond), sendQuiet.set(50*time.Millisecond), sendLook.set(10*time.Millisecond), bgStill.set(15*time.Millisecond)
	t.Cleanup(func() {
		// why: see TestSend; a look can outlive the test.
		d.mu.Lock()
		for _, w := range d.mail.wake {
			w.Stop()
		}
		clear(d.mail.queue)
		d.mu.Unlock()
		d.sendMu.Lock()
		sendSettle.set(oldSettle)
		sendQuiet.set(oldQuiet)
		sendLook.set(oldLook)
		bgStill.set(oldBgStill)
		d.sendMu.Unlock()
	})
	claudeHook(t, d, "a", `{"hook_event_name":"UserPromptSubmit","prompt":"plan"}`)
	claudeHook(t, d, "a", `{"hook_event_name":"Stop","last_assistant_message":"ok"}`)
	return d, f.pane(0)
}

func TestEmptyPlanTitlesHoldMessages(t *testing.T) {
	for _, title := range []string{
		"Exit plan mode? · from a subagent",
		"Exit plan mode? · from the planner agent",
		"Exit plan mode?                                         2 of 2",
	} {
		t.Run(title, func(t *testing.T) {
			d, p := draftDaemon(t)
			setScreen(p, strings.Split(strings.Replace(emptyPlanScreen, "Exit plan mode?", title, 1), "\n"))
			if err := d.send(proto.Send{Pane: "a", Text: "continue"}); err != nil {
				t.Fatal(err)
			}
			time.Sleep(200 * time.Millisecond)
			if got := p.got(); got != "" {
				t.Fatalf("typed %q into the empty plan", got)
			}
			d.mu.Lock()
			queued := len(d.mail.queue["a"])
			d.mu.Unlock()
			if queued != 1 {
				t.Fatalf("queue = %d, want 1", queued)
			}
		})
	}
}

func TestPlanQuoteAcceptsMessage(t *testing.T) {
	d, p := draftDaemon(t)
	setScreen(p, []string{"The dialog says Claude wants to exit plan mode.", "❯ "})
	if err := d.send(proto.Send{Pane: "a", Text: "continue"}); err != nil {
		t.Fatal(err)
	}
	want := scriptHeader + "continue\r"
	if got := gotAfter(t, p, 0, len(want)); got != want {
		t.Fatalf("chat quote holds message: got %q, want %q", got, want)
	}
}

func draftHeld(d *Daemon, pane string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.snapshot().DraftHeld[pane]
}

const scriptHeader = "[pitwall: message from a script] "

// A message waits while the input box holds the user's text, however long ago
// they stopped typing, and goes in queue order by itself once the box empties.
func TestDraftHoldsMessages(t *testing.T) {
	d, a := draftDaemon(t)
	setScreen(a, claudeBox)
	d.noteUserKey("a", []byte("t"))
	for _, text := range []string{"one", "two"} {
		if err := d.send(proto.Send{Pane: "a", Text: text}); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(200 * time.Millisecond)
	if got := a.got(); got != "" {
		t.Fatalf("typed %q into the draft", got)
	}
	if !draftHeld(d, "a") {
		t.Fatal("the row does not say the draft holds the message")
	}
	if err := d.prompt(proto.Prompt{Pane: "a", Text: "now"}); !errors.Is(err, errDraft) {
		t.Fatalf("prompt over a draft: %v", err)
	}

	// The box empties with no key, hook or send: the next look finds it.
	setScreen(a, []string{"────────", "❯ ", "────────"})
	want := scriptHeader + "one\r"
	if got := gotAfter(t, a, 0, len(want)); got != want {
		t.Fatalf("typed %q, want %q", got, want)
	}
	if draftHeld(d, "a") {
		t.Fatal("the row still waits on a draft that is gone")
	}
	n := len(want)
	claudeHook(t, d, "a", `{"hook_event_name":"UserPromptSubmit","prompt":"one"}`)
	claudeHook(t, d, "a", `{"hook_event_name":"Stop","last_assistant_message":"ok"}`)
	want = scriptHeader + "two\r"
	if got := gotAfter(t, a, n, len(want)); got != want {
		t.Fatalf("typed %q, want %q", got, want)
	}
}

// The user sends the draft: the message follows the turn it started, not the
// draft's own Enter.
func TestDraftSentReleasesMessage(t *testing.T) {
	d, a := draftDaemon(t)
	setScreen(a, claudeBox)
	d.noteUserKey("a", []byte("t"))
	if err := d.send(proto.Send{Pane: "a", Text: "one"}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	d.noteUserKey("a", []byte("\r"))
	setScreen(a, []string{"────────", "❯ ", "────────"})
	claudeHook(t, d, "a", `{"hook_event_name":"UserPromptSubmit","prompt":"half a thought"}`)
	time.Sleep(100 * time.Millisecond)
	if got := a.got(); got != "" {
		t.Fatalf("typed %q during the user's turn", got)
	}
	claudeHook(t, d, "a", `{"hook_event_name":"Stop","last_assistant_message":"ok"}`)
	want := scriptHeader + "one\r"
	if got := gotAfter(t, a, 0, len(want)); got != want {
		t.Fatalf("typed %q, want %q", got, want)
	}
}

// Without a box to read, or with text the user cannot have typed, a message
// waits only for the pause after the last key.
func TestDraftFallback(t *testing.T) {
	for _, tc := range []struct {
		name   string
		screen []string
		key    bool
		prov   model.Provider
	}{
		{"no box on screen", []string{"something else entirely"}, true, model.ProviderClaude},
		{"no key since the last prompt", claudeBox, false, model.ProviderClaude},
		{"agent with no known box", claudeBox, true, model.ProviderGemini},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, a := draftDaemon(t)
			d.mu.Lock()
			d.setProvider("a", tc.prov)
			d.mu.Unlock()
			setScreen(a, tc.screen)
			if tc.key {
				d.noteUserKey("a", []byte("t"))
			}
			if err := d.send(proto.Send{Pane: "a", Text: "one"}); err != nil {
				t.Fatal(err)
			}
			want := scriptHeader + "one\r"
			if got := gotAfter(t, a, 0, len(want)); got != want {
				t.Fatalf("typed %q, want %q", got, want)
			}
		})
	}

	// A misread box in a typed-in pane stops holding once the user's prompt goes in.
	d, a := draftDaemon(t)
	d.noteUserKey("a", []byte("\r"))
	claudeHook(t, d, "a", `{"hook_event_name":"UserPromptSubmit","prompt":"more"}`)
	claudeHook(t, d, "a", `{"hook_event_name":"Stop","last_assistant_message":"ok"}`)
	setScreen(a, claudeBox)
	if err := d.send(proto.Send{Pane: "a", Text: "one"}); err != nil {
		t.Fatal(err)
	}
	want := scriptHeader + "one\r"
	if got := gotAfter(t, a, 0, len(want)); got != want {
		t.Fatalf("typed %q, want %q", got, want)
	}
}

// Only the user's own Return before a prompt hook ends their draft: another
// turn's hook leaves it, however soon after a key it comes.
func TestDraftSurvivesOtherTurn(t *testing.T) {
	d, a := draftDaemon(t)
	setScreen(a, claudeBox)
	otherTurn := func() {
		t.Helper()
		claudeHook(t, d, "a", `{"hook_event_name":"UserPromptSubmit","prompt":"background task finished"}`)
		claudeHook(t, d, "a", `{"hook_event_name":"Stop","last_assistant_message":"ok"}`)
		if _, _, err := d.ready("a"); !errors.Is(err, errDraft) {
			t.Fatalf("the draft remains on screen but ready returns %v", err)
		}
	}
	d.noteUserKey("a", []byte("t"))
	otherTurn()
	// A late hook of the prompt before: Return, then a new draft.
	d.noteUserKey("a", []byte("\r"))
	d.noteUserKey("a", []byte("t"))
	otherTurn()
	// Shift+Enter starts a new line and submits nothing.
	d.noteUserKey("a", []byte("\x1b[13;2u"))
	otherTurn()
}

func TestCSIKeyRejectsNegativeCode(t *testing.T) {
	if key, edit, enter := csiKey("\x1b[-4294967199u"); key || edit || enter {
		t.Fatalf("negative key code: pressed=%v edited=%v enter=%v", key, edit, enter)
	}
}

func TestDraftInputReports(t *testing.T) {
	for _, tt := range []struct {
		name, data string
		key        bool
	}{
		{"focus in", "\x1b[I", false},
		{"focus out", "\x1b[O", false},
		{"focus batch", "\x1b[I\x1b[O", false},
		{"SGR wheel", "\x1b[<64;2;3M", false},
		{"classic wheel", "\x1b[M`#%", false},
		{"focus and wheel", "\x1b[O\x1b[<65;2;3M", false},
		{"empty paste", "\x1b[200~\x1b[201~", false},
		{"key release", "\x1b[97;1:3u", false},
		{"arrow release", "\x1b[1;1:3A", false},
		{"OSC response", "\x1b]11;rgb:0000/0000/0000\x1b\\", false},
		{"resize report", "\x1b[8;36;120t", false},
		{"device attributes", "\x1b[?1;2c", false},
		{"cursor position", "\x1b[33;2R", false},
		{"Kitty above Unicode", "\x1b[1114112u", false},
		{"Kitty overflowing text", "\x1b[4294967393u", false},
		{"Kitty overflowing Ctrl U", "\x1b[4294967413;5u", false},
		{"Kitty overflowing Alt B", "\x1b[4294967394;3u", false},
		{"Kitty Unicode limit", "\x1b[1114111u", true},
		{"home", "\x1b[H", true},
		{"end", "\x1bOF", true},
		{"left", "\x1b[D", true},
		{"function key", "\x1bOP", true},
		{"Ctrl A", "\x01", true},
		{"Kitty Ctrl A", "\x1b[97;5u", true},
		{"Ctrl E", "\x05", true},
		{"Alt B", "\x1bb", true},
		{"Alt F", "\x1bF", true},
		{"Kitty Alt B", "\x1b[98;3u", true},
		{"Kitty Alt F", "\x1b[102;3u", true},
		{"Ctrl function key", "\x1b[1;5P", true},
		{"Kitty private control key", "\x1b[57358;5u", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d, _ := talkDaemon(t)
			claudeHook(t, d, "a", `{"hook_event_name":"Stop"}`)
			d.noteUserKey("a", []byte(tt.data))
			d.mu.Lock()
			defer d.mu.Unlock()
			if d.mail.drafting["a"] || !d.mail.returnAt["a"].IsZero() {
				t.Fatal("non-editing input starts a draft")
			}
			if got := !d.mail.keyAt["a"].IsZero(); got != tt.key {
				t.Fatalf("counts as a key = %v, want %v", got, tt.key)
			}
		})
	}
}

func TestDraftInputEdits(t *testing.T) {
	for _, tt := range []struct {
		name, data string
		enter      bool
	}{
		{"text after focus", "\x1b[Ix", false},
		{"text after SGR wheel", "\x1b[<64;2;3Mx", false},
		{"text after classic wheel", "\x1b[M`#%x", false},
		{"unicode", "\u4e16\u754c", false},
		{"combining mark", "\u0301", false},
		{"paste", "\x1b[200~some text\x1b[201~", false},
		{"paste newline", "\x1b[200~\r\n\x1b[201~", false},
		{"backspace", "\x7f", false},
		{"escape", "\x1b", false},
		{"Kitty escape", "\x1b[27u", false},
		{"double escape", "\x1b\x1b", false},
		{"Kitty double escape", "\x1b[27u\x1b[27u", false},
		{"delete", "\x1b[3~", false},
		{"completion", "\t", false},
		{"history", "\x1bOA", false},
		{"accept suggestion", "\x1b[C", false},
		{"delete line", "\x15", false},
		{"Kitty text", "\x1b[97u", false},
		{"Kitty emoji", "\x1b[128512u", false},
		{"Kitty delete line", "\x1b[117;5u", false},
		{"shift enter", "\x1b[13;2u", false},
		{"enter", "\r", true},
		{"Kitty enter", "\x1b[13u", true},
		{"keypad enter", "\x1b[57414u", true},
		{"enter and focus", "x\r\x1b[O", true},
		{"enter and release", "\x1b[13u\x1b[13;1:3u", true},
		{"edit after enter", "\r\x1b[Oy", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d, _ := talkDaemon(t)
			d.noteUserKey("a", []byte(tt.data))
			d.mu.Lock()
			defer d.mu.Unlock()
			if !d.mail.drafting["a"] {
				t.Fatal("editing input leaves the draft unprotected")
			}
			if got := !d.mail.returnAt["a"].IsZero(); got != tt.enter {
				t.Fatalf("pending Return = %v, want %v", got, tt.enter)
			}
		})
	}
}

func TestDraftReturnSurvivesReports(t *testing.T) {
	d, _ := talkDaemon(t)
	d.noteUserKey("a", []byte("\r"))
	d.noteUserKey("a", []byte("\x1b[I\x1b[O\x1b[200~\x1b[201~\x1b[97;1:3u"))
	d.noteUserKey("a", []byte("\x1b[H"))
	d.mu.Lock()
	defer d.mu.Unlock()
	d.notePrompt("a", time.Now())
	if d.mail.drafting["a"] {
		t.Fatal("reports or cursor movement stop the prompt hook clearing a submitted draft")
	}
}

func TestDraftIgnoresWindowMetadata(t *testing.T) {
	_, f := talkDaemon(t)
	d, sock, stop := runDaemon(t, f, func(*Options) {})
	defer stop()
	for range 2 {
		c := dialHello(t, sock, proto.Hello{Version: proto.Version, Level: proto.Level, Kind: "gui", Session: "work"})
		c.send(proto.Resize{Pane: "a", Cols: 120, Rows: 36})
		c.send(proto.View{Panes: []string{"a"}})
		c.send(proto.SeePane{Pane: "a"})
		c.send(proto.Sync{})
		c.waitState("window metadata handled", func(model.State) bool { return true })
		// A second Sync puts the barrier after any initial state from Hello.
		c.send(proto.Sync{})
		c.waitState("window metadata barrier", func(model.State) bool { return true })
		d.mu.Lock()
		draft, key, enter := d.mail.drafting["a"], d.mail.keyAt["a"], d.mail.returnAt["a"]
		d.mu.Unlock()
		if draft || !key.IsZero() || !enter.IsZero() {
			t.Fatalf("attach, resize or focus metadata counts as typing: draft=%v, key=%v, enter=%v", draft, key, enter)
		}
		c.conn.Close()
	}
}

// The window's deliveries pass the same check at typing time, from the live
// screen, and show on the row.
func TestWindowDeliverWaitsForDraft(t *testing.T) {
	d, a := draftDaemon(t)
	setScreen(a, claudeBox)
	d.noteUserKey("a", []byte("t"))
	if err := d.handle(t.Context(), proto.Deliver{Pane: "a", Text: "a comment", Images: []string{"/s/a.png"}}); err != nil {
		t.Fatal(err)
	}
	if err := d.send(proto.Send{Pane: "a", Text: "next"}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if got := a.got(); got != "" {
		t.Fatalf("typed %q into the draft", got)
	}
	if !draftHeld(d, "a") {
		t.Fatal("the row does not say the draft holds the delivery")
	}
	setScreen(a, []string{"────────", "❯ ", "────────"})
	want := "'/s/a.png'a comment\r"
	if got := gotAfter(t, a, 0, len(want)); got != want {
		t.Fatalf("typed %q, want %q", got, want)
	}
	if draftHeld(d, "a") {
		t.Fatal("the row still waits on a draft that is gone")
	}
	claudeHook(t, d, "a", `{"hook_event_name":"UserPromptSubmit","prompt":"a comment"}`)
	claudeHook(t, d, "a", `{"hook_event_name":"Stop","last_assistant_message":"ok"}`)
	next := scriptHeader + "next\r"
	if got := gotAfter(t, a, len(want), len(next)); got != next {
		t.Fatalf("typed %q, want %q", got, next)
	}
}

// A reply answers the question that a message ahead of it waits on, still not
// into a draft, and the message goes after the turn.
func TestWindowDeliverPassesQuestion(t *testing.T) {
	d, a := draftDaemon(t)
	claudeHook(t, d, "a", `{"hook_event_name":"PreToolUse","tool_name":"AskUserQuestion","tool_input":{"questions":[{"question":"Which path?"}]}}`)
	if err := d.send(proto.Send{Pane: "a", Text: "review this later"}); err != nil {
		t.Fatal(err)
	}
	setScreen(a, claudeBox)
	d.noteUserKey("a", []byte("t"))
	if err := d.handle(t.Context(), proto.Deliver{Pane: "a", Text: "use a.go", Seq: 3}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if got := a.got(); got != "" {
		t.Fatalf("typed %q into the draft", got)
	}
	if !draftHeld(d, "a") {
		t.Fatal("the row does not say the draft holds the reply")
	}
	setScreen(a, []string{"────────", "❯ ", "────────"})
	if got := gotAfter(t, a, 0, 9); got != "use a.go\r" {
		t.Fatalf("typed %q, want the reply", got)
	}
	if draftHeld(d, "a") {
		t.Fatal("the row still waits on a draft that is gone")
	}
	time.Sleep(100 * time.Millisecond)
	if got := a.got(); got != "use a.go\r" {
		t.Fatalf("typed %q with the question still open", got)
	}
	claudeHook(t, d, "a", `{"hook_event_name":"PostToolUse","tool_name":"AskUserQuestion"}`)
	claudeHook(t, d, "a", `{"hook_event_name":"Stop","last_assistant_message":"ok"}`)
	next := scriptHeader + "review this later\r"
	if got := gotAfter(t, a, 9, len(next)); got != next {
		t.Fatalf("typed %q, want %q", got, next)
	}
}

// A window letter behind a message that can go keeps the queue's order.
func TestWindowDeliverOrder(t *testing.T) {
	d, a := draftDaemon(t)
	if err := d.send(proto.Send{Pane: "a", Text: "first"}); err != nil {
		t.Fatal(err)
	}
	if err := d.handle(t.Context(), proto.Deliver{Pane: "a", Text: "second", Seq: 1}); err != nil {
		t.Fatal(err)
	}
	want := scriptHeader + "first\r"
	if got := gotAfter(t, a, 0, len(want)); got != want {
		t.Fatalf("typed %q, want %q", got, want)
	}
}

// Delivered reports a window letter once typed, and closing its pane first
// reports nothing, so the window can tell the two apart.
func TestWindowDeliverReportsDelivery(t *testing.T) {
	delivered := func(d *Daemon, pane string) (uint64, bool) {
		d.mu.Lock()
		defer d.mu.Unlock()
		seq, ok := d.snapshot().Delivered[pane]
		return seq, ok
	}
	d, a := draftDaemon(t)
	setScreen(a, claudeBox)
	d.noteUserKey("a", []byte("t"))
	if err := d.handle(t.Context(), proto.Deliver{Pane: "a", Text: "first", Seq: 5}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if seq, ok := delivered(d, "a"); ok {
		t.Fatalf("a held letter reads as delivered: %d", seq)
	}
	setScreen(a, []string{"────────", "❯ ", "────────"})
	if got := gotAfter(t, a, 0, 6); got != "first\r" {
		t.Fatalf("typed %q", got)
	}
	if seq, _ := delivered(d, "a"); seq != 5 {
		t.Fatalf("delivered %d, want 5", seq)
	}

	d, a = draftDaemon(t)
	setScreen(a, claudeBox)
	d.noteUserKey("a", []byte("t"))
	if err := d.handle(t.Context(), proto.Deliver{Pane: "a", Text: "lost", Seq: 6}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if err := d.closePane("a"); err != nil {
		t.Fatal(err)
	}
	if seq, ok := delivered(d, "a"); ok || a.got() != "" {
		t.Fatalf("after the close: delivered %d, typed %q", seq, a.got())
	}
}

// A delivery goes to the agents the window may reply to, which ready refuses:
// one asking a question, one with no hooks. A turn that began since holds it.
func TestWindowDeliverStates(t *testing.T) {
	d, a := draftDaemon(t)
	d.mu.Lock()
	d.st.Activities[d.activityIndex("a")].State = model.StateAwaitingInput
	d.mu.Unlock()
	if err := d.handle(t.Context(), proto.Deliver{Pane: "a", Text: "yes"}); err != nil {
		t.Fatal(err)
	}
	if got := gotAfter(t, a, 0, 4); got != "yes\r" {
		t.Fatalf("typed %q", got)
	}

	f := d.panes["b"].(*fakePane)
	d.mu.Lock()
	d.setProvider("b", model.ProviderAider)
	d.st.Activities = append(d.st.Activities, model.Activity{PaneID: "b", WorkspaceID: "w", Provider: model.ProviderAider, State: model.StateWorking})
	i := d.activityIndex("b")
	d.mu.Unlock()
	if err := d.handle(t.Context(), proto.Deliver{Images: []string{"/s/b.png"}, Pane: "b"}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if got := f.got(); got != "" {
		t.Fatalf("typed %q into a running turn", got)
	}
	// No hook reports this: the next look finds the turn over.
	d.mu.Lock()
	d.st.Activities[i].State = model.StateCompleted
	d.mu.Unlock()
	want := "'/s/b.png'\r"
	if got := gotAfter(t, f, 0, len(want)); got != want {
		t.Fatalf("image only: typed %q, want %q", got, want)
	}

	if err := d.handle(t.Context(), proto.Deliver{Pane: "b", Text: " "}); err == nil {
		t.Fatal("an empty delivery was queued")
	}
	if err := d.handle(t.Context(), proto.Deliver{Pane: "gone", Text: "hi"}); err == nil {
		t.Fatal("a delivery to no pane was queued")
	}
}

// The phone's reply does not land in a draft either.
func TestRemoteReplyRefusesDraft(t *testing.T) {
	d, a := draftDaemon(t)
	setScreen(a, claudeBox)
	d.noteUserKey("a", []byte("t"))
	d.mu.Lock()
	at := d.st.Activities[d.activityIndex("a")].UpdatedAt.UnixNano()
	d.mu.Unlock()
	if err := d.remoteReply("a", at, "yes"); err == nil || !strings.Contains(err.Error(), "draft") {
		t.Fatalf("reply over a draft: %v", err)
	}
	if got := a.got(); got != "" {
		t.Fatalf("typed %q into the draft", got)
	}
}

// A form on the screen holds the window's Reply, Request changes and review
// comments, whatever the state says, and they go once it is gone.
func TestWindowDeliverWaitsForForm(t *testing.T) {
	for _, state := range []model.AgentState{model.StateCompleted, model.StateAwaitingInput} {
		d, a := draftDaemon(t)
		d.mu.Lock()
		d.st.Activities[d.activityIndex("a")].State = state
		d.mu.Unlock()
		setScreen(a, []string{"Which database?", "> 1. Redis", "  2. SQLite", "Press enter to confirm or esc to cancel"})
		if err := d.handle(t.Context(), proto.Deliver{Pane: "a", Text: "use a.go", Seq: 1}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(200 * time.Millisecond)
		if got := a.got(); got != "" {
			t.Fatalf("%s: typed %q into the form", state, got)
		}
		d.mu.Lock()
		queued := len(d.mail.queue["a"])
		d.mu.Unlock()
		if queued != 1 {
			t.Fatalf("%s: queue %d", state, queued)
		}
		setScreen(a, []string{"────────", "❯ ", "────────"})
		if got := gotAfter(t, a, 0, 9); got != "use a.go\r" {
			t.Fatalf("%s: typed %q", state, got)
		}
	}
}

// A form up by the time of the Enter does not get it, however the delivery
// began, and neither a quote of a footer nor the paste's own echo counts.
func TestWindowDeliverEnter(t *testing.T) {
	defer replyDelay.set(replyDelay.set(150 * time.Millisecond))
	const menu = "Which database?\n> 1. Redis\n  2. SQLite\n"
	for _, tc := range []struct {
		name          string
		before, after string
		text, want    string
	}{
		{"menu with another footer", "❯ ", menu + "Press enter to confirm or esc to cancel", "use a.go", "use a.go\x15"},
		{"gemini's form", "❯ ", "Answer Questions\nWhich?\n│ ● 1. Postgres │\n│   2. SQLite   │", "use a.go", "use a.go\x15"},
		{"menu after a quoted footer", "The menu says Enter to select\n❯ ", menu + "Enter to select · Esc to cancel", "use a.go", "use a.go\x15"},
		{"quoted footer", "The menu says Enter to select\n❯ ", "The menu says Enter to select\n❯ use a.go", "use a.go", "use a.go\r"},
		{"numbered reply", "❯ ", "❯ 1. do a\n  2. do b", "1. do a\n2. do b", "1. do a 2. do b\r"},
	} {
		d, a := draftDaemon(t)
		setScreen(a, strings.Split(tc.before, "\n"))
		a.mu.Lock()
		a.wrote = func() { a.screen = strings.Split(tc.after, "\n") }
		a.mu.Unlock()
		if err := d.handle(t.Context(), proto.Deliver{Pane: "a", Text: tc.text}); err != nil {
			t.Fatal(err)
		}
		gotAfter(t, a, 0, len(tc.want))
		time.Sleep(2 * replyDelay.get())
		if got := a.got(); got != tc.want {
			t.Errorf("%s: typed %q, want %q", tc.name, got, tc.want)
		}
	}
}

// A Stop hook with a running background shell or subagent leaves the agent at
// its prompt (Working + Background), so send and prompt type into it.
func TestSendBackgroundReady(t *testing.T) {
	d, a := draftDaemon(t)
	claudeHook(t, d, "a", `{"hook_event_name":"UserPromptSubmit","prompt":"wait on workers"}`)
	claudeHook(t, d, "a", `{"hook_event_name":"Stop","background_tasks":[{"type":"shell","status":"running"}],"last_assistant_message":"waiting"}`)
	act := d.activityOf("a")
	if act.State != model.StateWorking || !act.Background {
		t.Fatalf("activity after Stop with background shell = %+v, want working+background", act)
	}
	if err := d.send(proto.Send{Pane: "a", Text: "check status"}); err != nil {
		t.Fatal(err)
	}
	want := scriptHeader + "check status\r"
	if got := gotAfter(t, a, 0, len(want)); got != want {
		t.Fatalf("typed %q, want %q", got, want)
	}
}

// A message queued while the target is mid-turn still goes out when the pane's
// state turns done or idle without a hook.
func TestSendDeliversWithoutHook(t *testing.T) {
	for _, next := range []model.AgentState{model.StateCompleted, ""} {
		name := string(next)
		if name == "" {
			name = "idle"
		}
		t.Run(name, func(t *testing.T) {
			d, a := draftDaemon(t)
			claudeHook(t, d, "a", `{"hook_event_name":"UserPromptSubmit","prompt":"work"}`)
			if err := d.send(proto.Send{Pane: "a", Text: "wake up"}); err != nil {
				t.Fatal(err)
			}
			time.Sleep(40 * time.Millisecond)
			if got := a.got(); got != "" {
				t.Fatalf("typed %q while working", got)
			}
			d.mu.Lock()
			if next == "" {
				d.st.Activities = nil
			} else {
				d.st.Activities[d.activityIndex("a")].State = next
			}
			d.mu.Unlock()
			want := scriptHeader + "wake up\r"
			if got := gotAfter(t, a, 0, len(want)); got != want {
				t.Fatalf("typed %q, want %q", got, want)
			}
		})
	}
}

// sendReport reports immediate delivery, exact queue hold reasons, --wait
// delivery, --wait timeout (keeping the message queued), and cancellation on
// close.
func TestSendReportAndWait(t *testing.T) {
	d, a := draftDaemon(t)
	ctx := t.Context()

	// Idle target: delivered immediately.
	res, err := d.sendReport(ctx, proto.Send{Pane: "a", Text: "now"})
	if err != nil || !res.Delivered || res.Queued {
		t.Fatalf("idle sendReport = %+v, %v; want Delivered", res, err)
	}
	wantNow := scriptHeader + "now\r"
	if got := gotAfter(t, a, 0, len(wantNow)); got != wantNow {
		t.Fatalf("typed %q, want %q", got, wantNow)
	}
	n := len(wantNow)

	// Mid-turn target: returns queued with reason immediately.
	claudeHook(t, d, "a", `{"hook_event_name":"UserPromptSubmit","prompt":"now"}`)
	res, err = d.sendReport(ctx, proto.Send{Pane: "a", Text: "first"})
	if err != nil || res.Delivered || !res.Queued || !strings.Contains(res.Reason, "working on a turn") {
		t.Fatalf("working sendReport = %+v, %v", res, err)
	}
	// Earlier message ahead in queue: reports queue depth.
	res, err = d.sendReport(ctx, proto.Send{Pane: "a", Text: "second"})
	if err != nil || res.Delivered || !res.Queued || !strings.Contains(res.Reason, "1 earlier message") {
		t.Fatalf("queued-ahead sendReport = %+v, %v", res, err)
	}

	// Blocked target: reports why the agent waits on the user.
	d2, _ := draftDaemon(t)
	claudeHook(t, d2, "a", `{"hook_event_name":"PermissionRequest","tool_name":"Bash","tool_input":{"description":"Run make"}}`)
	res, err = d2.sendReport(ctx, proto.Send{Pane: "a", Text: "held"})
	if err != nil || res.Delivered || !res.Queued || !strings.Contains(res.Reason, "waits on the user") {
		t.Fatalf("blocked sendReport = %+v, %v", res, err)
	}

	// Draft in input box: reports draft reason.
	d3, a3 := draftDaemon(t)
	setScreen(a3, claudeBox)
	d3.noteUserKey("a", []byte("t"))
	res, err = d3.sendReport(ctx, proto.Send{Pane: "a", Text: "drafted"})
	if err != nil || res.Delivered || !res.Queued || !strings.Contains(res.Reason, "draft") {
		t.Fatalf("draft sendReport = %+v, %v", res, err)
	}

	// Wait with timeout: times out while working, leaves message queued, and
	// still delivers once the turn finishes.
	d4, a4 := draftDaemon(t)
	claudeHook(t, d4, "a", `{"hook_event_name":"UserPromptSubmit","prompt":"busy"}`)
	res, err = d4.sendReport(ctx, proto.Send{Pane: "a", Text: "after timeout", Wait: true, Timeout: 40 * time.Millisecond})
	if err != nil || !res.TimedOut || !res.Queued || !strings.Contains(res.Reason, "working on a turn") {
		t.Fatalf("wait timeout = %+v, %v", res, err)
	}
	claudeHook(t, d4, "a", `{"hook_event_name":"Stop","last_assistant_message":"done"}`)
	want := scriptHeader + "after timeout\r"
	if got := gotAfter(t, a4, 0, len(want)); got != want {
		t.Fatalf("typed after timeout %q, want %q", got, want)
	}

	// Wait succeeds when the turn finishes in time.
	claudeHook(t, d4, "a", `{"hook_event_name":"UserPromptSubmit","prompt":"turn2"}`)
	done := make(chan proto.SendResult, 1)
	errCh := make(chan error, 1)
	go func() {
		r, e := d4.sendReport(ctx, proto.Send{Pane: "a", Text: "waited", Wait: true, Timeout: 2 * time.Second})
		if e != nil {
			errCh <- e
			return
		}
		done <- r
	}()
	waitUntil(t, "queued", func() bool {
		d4.mu.Lock()
		defer d4.mu.Unlock()
		return len(d4.mail.queue["a"]) == 1
	})
	claudeHook(t, d4, "a", `{"hook_event_name":"Stop","last_assistant_message":"done2"}`)
	select {
	case e := <-errCh:
		t.Fatal(e)
	case r := <-done:
		if !r.Delivered || r.TimedOut {
			t.Fatalf("wait delivered = %+v", r)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("sendReport --wait did not finish after Stop")
	}
	_ = n
}

// Queued pitwall send messages survive daemon restart via Options.Queues, wait
// for the resumed agent to settle past restartWait, and surface a notice if a
// pane or agent did not resume.
func TestSendPersistsAcrossRestart(t *testing.T) {
	oldSettle, oldLook := sendSettle.set(time.Millisecond), sendLook.set(10*time.Millisecond)
	t.Cleanup(func() { sendSettle.set(oldSettle); sendLook.set(oldLook) })

	qFile := filepath.Join(t.TempDir(), "chat-queues.json")
	f := &fakes{statsCalls: map[string]int{}}
	f.saved = model.State{
		Sessions: []model.Session{{ID: "s", Name: "work"}},
		Workspaces: []model.Workspace{{ID: "w", SessionID: "s", Name: "w", Tabs: []model.Tab{{ID: "t", Layout: &layout.Node{
			Dir: layout.Horizontal, Children: []*layout.Node{{Pane: "a"}, {Pane: "b"}, {Pane: "c"}}}}}, ActiveTab: "t"}},
		Panes: []model.Pane{
			{ID: "a", WorkspaceID: "w", Provider: model.ProviderClaude, SessionID: "sess-a"},
			{ID: "b", WorkspaceID: "w", Provider: model.ProviderClaude}, // no SessionID -> won't resume
			{ID: "c", WorkspaceID: "w", Provider: model.ProviderCodex},  // started in shell before first prompt -> won't resume
		},
	}
	o := f.options()
	o.Derive = agent.Derive
	o.SessionID = agent.SessionID
	o.Queues = qFile
	o.FleetMessages = filepath.Join(filepath.Dir(qFile), "fleet-messages.jsonl")
	d, err := NewWith(o)
	if err != nil {
		t.Fatal(err)
	}
	claudeHook(t, d, "a", `{"hook_event_name":"UserPromptSubmit","session_id":"sess-a","prompt":"busy"}`)
	claudeHook(t, d, "b", `{"hook_event_name":"UserPromptSubmit","prompt":"busy"}`)
	if err := d.agentEvent(context.Background(), proto.AgentEvent{Pane: "c", Provider: model.ProviderCodex, Payload: []byte(`{"hook_event_name":"UserPromptSubmit","prompt":"busy"}`)}); err != nil {
		t.Fatal(err)
	}
	if err := d.send(proto.Send{Pane: "a", Text: "survives restart"}); err != nil {
		t.Fatal(err)
	}
	if err := d.send(proto.Send{Pane: "b", Text: "pane wont resume"}); err != nil {
		t.Fatal(err)
	}
	if err := d.send(proto.Send{Pane: "c", Text: "codex shell wont resume"}); err != nil {
		t.Fatal(err)
	}
	d.saveQueues()
	queued := d.RecentFleetMessages("w")
	slices.SortFunc(queued, compareFleetRecipientPanes)
	if len(queued) != 3 {
		t.Fatalf("journal before restart = %+v", queued)
	}
	d.closeFleetJournal()
	// Save state verbatim as shutdown does: b and c keep their stale Provider
	// even though without SessionID they restore as plain shells.
	d.mu.Lock()
	s := d.storedState()
	d.mu.Unlock()
	f.saved = s

	d2, err := NewWith(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d2.closeFleetJournal)
	today := time.Now()
	today = time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, today.Location())
	persisted, err := d2.FleetMessages(today, "w", 0)
	must(t, err)
	slices.SortFunc(persisted, compareFleetRecipientPanes)
	if len(persisted) != 3 || persisted[1].ID != queued[1].ID || persisted[1].State != model.FleetDropped {
		t.Fatalf("journal after restart = %+v, before = %+v", persisted, queued)
	}
	t.Cleanup(func() {
		d2.mu.Lock()
		for _, w := range d2.mail.wake {
			w.Stop()
		}
		clear(d2.mail.queue)
		d2.mu.Unlock()
	})
	d2.mu.Lock()
	notice := d2.st.Notice
	aQueue := len(d2.mail.queue["a"])
	bQueue := len(d2.mail.queue["b"])
	cQueue := len(d2.mail.queue["c"])
	d2.mu.Unlock()
	if !strings.Contains(notice, "Dropped 2 queued message") || bQueue != 0 || cQueue != 0 {
		t.Fatalf("unresumed panes b/c: notice %q, bQueue %d, cQueue %d", notice, bQueue, cQueue)
	}
	// Neither plain shell pane may ever receive the dropped messages.
	time.Sleep(40 * time.Millisecond)
	if got := d2.panes["b"].(*fakePane).got(); got != "" {
		t.Fatalf("typed %q into unresumed shell pane b", got)
	}
	if got := d2.panes["c"].(*fakePane).got(); got != "" {
		t.Fatalf("typed %q into unresumed shell pane c", got)
	}
	// a had a mid-turn restartLine plus our persisted message.
	if aQueue != 2 {
		t.Fatalf("resumed pane a queue = %d, want 2 (restartLine + persisted send)", aQueue)
	}
	pA := d2.panes["a"].(*fakePane)
	time.Sleep(40 * time.Millisecond)
	if got := pA.got(); got != "" {
		t.Fatalf("typed %q before restartWait elapsed", got)
	}
	// Once restartWait elapses and the resumed session finishes restartLine's
	// turn, the persisted message is delivered.
	d2.mu.Lock()
	d2.resumed["a"] = time.Now().Add(-restartWait)
	d2.wake("a", 0)
	d2.mu.Unlock()
	claudeHook(t, d2, "a", `{"hook_event_name":"SessionStart","session_id":"sess-a","source":"resume"}`)
	gotAfter(t, pA, 0, len(restartLine)+1)
	n := len(pA.got())
	claudeHook(t, d2, "a", `{"hook_event_name":"UserPromptSubmit","session_id":"sess-a","prompt":"restart"}`)
	claudeHook(t, d2, "a", `{"hook_event_name":"Stop","session_id":"sess-a","last_assistant_message":"ok"}`)
	want := scriptHeader + "survives restart\r"
	if got := gotAfter(t, pA, n, len(want)); got != want {
		t.Fatalf("persisted send typed %q, want %q", got, want)
	}
	waitUntil(t, "delivery updates the restored message", func() bool {
		history := d2.RecentFleetMessages("w")
		return len(history) == 3 && slices.ContainsFunc(history, func(m model.FleetMessage) bool {
			return m.ID == queued[0].ID && m.State == model.FleetDelivered
		})
	})
}

// Closing a pane, exiting a held pane, or losing the agent inside a pane
// drops queued messages loudly: notifying --wait senders, setting Notice,
// emitting queued.dropped, and clearing State.Queued.
func TestSendDroppedOnCloseExitAndAgentLeft(t *testing.T) {
	watchEvents := func(d *Daemon) (chan web.ControlEvent, func()) {
		ch := make(chan web.ControlEvent, 16)
		stop := ctlHub{d}.WatchEvents(func(ev web.ControlEvent) { ch <- ev })
		return ch, stop
	}

	t.Run("closePane", func(t *testing.T) {
		d, _ := draftDaemon(t)
		evs, stop := watchEvents(d)
		defer stop()
		claudeHook(t, d, "a", `{"hook_event_name":"UserPromptSubmit","prompt":"busy"}`)
		errCh := make(chan error, 1)
		go func() {
			_, err := d.sendReport(t.Context(), proto.Send{Pane: "a", Text: "lost on close", Wait: true, Timeout: 2 * time.Second})
			errCh <- err
		}()
		waitUntil(t, "queued", func() bool {
			d.mu.Lock()
			defer d.mu.Unlock()
			return len(d.mail.queue["a"]) == 1
		})
		if err := d.closePane("a"); err != nil {
			t.Fatal(err)
		}
		if err := <-errCh; err == nil || !strings.Contains(err.Error(), "closed before the message was delivered") {
			t.Fatalf("wait err = %v, want close error", err)
		}
		d.mu.Lock()
		notice := d.st.Notice
		d.mu.Unlock()
		if !strings.Contains(notice, "Dropped 1 queued message") {
			t.Fatalf("notice = %q", notice)
		}
		select {
		case ev := <-evs:
			if ev.Event != "queued.dropped" || ev.Pane != "a" {
				t.Fatalf("event = %+v, want queued.dropped", ev)
			}
		case <-time.After(time.Second):
			t.Fatal("missing queued.dropped event")
		}
	})

	t.Run("held pane exits", func(t *testing.T) {
		d, a := draftDaemon(t)
		evs, stop := watchEvents(d)
		defer stop()
		d.mu.Lock()
		d.st.Panes[0].Held = true
		d.mu.Unlock()
		claudeHook(t, d, "a", `{"hook_event_name":"UserPromptSubmit","prompt":"busy"}`)
		errCh := make(chan error, 1)
		go func() {
			_, err := d.sendReport(t.Context(), proto.Send{Pane: "a", Text: "lost on exit", Wait: true, Timeout: 2 * time.Second})
			errCh <- err
		}()
		waitUntil(t, "queued", func() bool {
			d.mu.Lock()
			defer d.mu.Unlock()
			return len(d.mail.queue["a"]) == 1
		})
		a.code = 1
		a.Close()
		if err := <-errCh; err == nil || !strings.Contains(err.Error(), "exited with code 1") {
			t.Fatalf("wait err = %v, want exit error", err)
		}
		d.mu.Lock()
		qlen, notice := len(d.mail.queue["a"]), d.st.Notice
		d.mu.Unlock()
		if qlen != 0 || !strings.Contains(notice, "Dropped 1 queued message") {
			t.Fatalf("after held exit: qlen=%d notice=%q", qlen, notice)
		}
		select {
		case ev := <-evs:
			if ev.Event != "queued.dropped" || !strings.Contains(ev.Detail, "exited with code 1") {
				t.Fatalf("event = %+v", ev)
			}
		case <-time.After(time.Second):
			t.Fatal("missing queued.dropped event on held exit")
		}
	})

	t.Run("agent exits to shell", func(t *testing.T) {
		d, _ := draftDaemon(t)
		evs, stop := watchEvents(d)
		defer stop()
		claudeHook(t, d, "a", `{"hook_event_name":"UserPromptSubmit","prompt":"busy"}`)
		errCh := make(chan error, 1)
		go func() {
			_, err := d.sendReport(t.Context(), proto.Send{Pane: "a", Text: "agent gone", Wait: true, Timeout: 2 * time.Second})
			errCh <- err
		}()
		waitUntil(t, "queued", func() bool {
			d.mu.Lock()
			defer d.mu.Unlock()
			return len(d.mail.queue["a"]) == 1
		})
		// Agent leaves back to a plain shell.
		d.mu.Lock()
		delete(d.live.hookAt, "a")
		d.setProvider("a", "")
		d.dropActivity("a")
		d.mu.Unlock()
		if err := <-errCh; err == nil || !strings.Contains(err.Error(), "runs no agent") {
			t.Fatalf("wait err = %v, want runs no agent", err)
		}
		d.mu.Lock()
		qlen := len(d.mail.queue["a"])
		d.mu.Unlock()
		if qlen != 0 {
			t.Fatalf("queue left %d after agent exited to shell", qlen)
		}
		select {
		case ev := <-evs:
			if ev.Event != "queued.dropped" {
				t.Fatalf("event = %+v, want queued.dropped", ev)
			}
		case <-time.After(time.Second):
			t.Fatal("missing queued.dropped event")
		}
	})
}

// typeLetter failures: a mid-paste form does not emit queued.sent or trigger
// the 30s sendStart stall; transient input buffer pressure retries before
// pasting; persistent failure emits queued.failed and surfaces the error.
func TestSendTypeLetterFailureAndFormRetry(t *testing.T) {
	t.Run("form mid-paste does not stall for sendStart", func(t *testing.T) {
		oldReply := replyDelay.set(20 * time.Millisecond)
		t.Cleanup(func() { replyDelay.set(oldReply) })
		d, a := draftDaemon(t)
		evs := make(chan web.ControlEvent, 8)
		stop := ctlHub{d}.WatchEvents(func(ev web.ControlEvent) { evs <- ev })
		defer stop()

		menu := []string{"Which database?", "> 1. Redis", "  2. SQLite", "Press enter to confirm or esc to cancel"}
		setScreen(a, []string{"────────", "❯ ", "────────"})
		popped := false
		a.mu.Lock()
		a.wrote = func() {
			if !popped {
				popped = true
				a.screen = menu
			}
		}
		a.mu.Unlock()

		// Non-wait send sees the form and reports queued without emitting queued.sent.
		res, err := d.sendReport(t.Context(), proto.Send{Pane: "a", Text: "after form"})
		if err != nil || res.Delivered || !res.Queued || !strings.Contains(res.Reason, "menu") {
			t.Fatalf("sendReport over mid-paste form = %+v, %v", res, err)
		}
		select {
		case ev := <-evs:
			t.Fatalf("unexpected event before delivery: %+v", ev)
		default:
		}
		// Wait for clearBox's Ctrl+U to drain through the async input channel
		// before clearing the menu and recording the offset.
		wantClear := scriptHeader + "after form\x15"
		if got := gotAfter(t, a, 0, len(wantClear)); got != wantClear {
			t.Fatalf("before menu closed typed %q, want %q", got, wantClear)
		}
		// Close the menu: message delivers promptly (not stalled 30s on sendStart).
		before := len(wantClear)
		setScreen(a, []string{"────────", "❯ ", "────────"})
		want := scriptHeader + "after form\r"
		if got := gotAfter(t, a, before, len(want)); got != want {
			t.Fatalf("after form closed typed %q, want %q", got, want)
		}
		select {
		case ev := <-evs:
			if ev.Event != "queued.sent" {
				t.Fatalf("event = %+v, want queued.sent", ev)
			}
		case <-time.After(time.Second):
			t.Fatal("missing queued.sent after delivery")
		}
	})

	t.Run("persistent input full fails loudly", func(t *testing.T) {
		d, _ := draftDaemon(t)
		evs := make(chan web.ControlEvent, 8)
		stop := ctlHub{d}.WatchEvents(func(ev web.ControlEvent) { evs <- ev })
		defer stop()

		full := make(chan []byte, inputQueue)
		for len(full) < cap(full) {
			full <- []byte("x")
		}
		d.mu.Lock()
		live := d.inputs["a"]
		d.inputs["a"] = full
		d.mu.Unlock()
		t.Cleanup(func() {
			d.mu.Lock()
			d.inputs["a"] = live
			d.mu.Unlock()
		})

		_, err := d.sendReport(t.Context(), proto.Send{Pane: "a", From: "b", Text: "stuck", Wait: true, Timeout: 2 * time.Second})
		if err == nil || !strings.Contains(err.Error(), "not reading its input") {
			t.Fatalf("persistent full input err = %v", err)
		}
		d.mu.Lock()
		sentCount, notice := d.mail.sent["a"], d.st.Notice
		d.mu.Unlock()
		if sentCount != 0 || !strings.Contains(notice, "Message not sent:") {
			t.Fatalf("after failure: sent=%d notice=%q", sentCount, notice)
		}
		select {
		case ev := <-evs:
			if ev.Event != "queued.failed" || !strings.Contains(ev.Detail, "not reading its input") {
				t.Fatalf("event = %+v, want queued.failed", ev)
			}
		case <-time.After(time.Second):
			t.Fatal("missing queued.failed event")
		}
	})
}

// sendLimit refuses before unparking, failed unpark returns an error instead
// of stranding mail, pending startup restores queue cleanly, and resuming
// panes wait for restartWait.
func TestSendLimitParkedAndResuming(t *testing.T) {
	t.Run("sendLimit does not unpark", func(t *testing.T) {
		d, f := parkDaemon(t)
		park(t, d, f)
		n := len(f.panes)
		d.mu.Lock()
		d.mail.sent["a"] = sendLimit
		d.mu.Unlock()
		if err := d.send(proto.Send{Pane: "a", From: "b", Text: "too many"}); err == nil || !strings.Contains(err.Error(), "ask the user") {
			t.Fatalf("send past limit = %v", err)
		}
		if len(f.panes) != n || !parkedNow(d, "a") {
			t.Fatalf("sendLimit woke parked pane: panes %d (was %d), parked %v", len(f.panes), n, parkedNow(d, "a"))
		}
	})

	t.Run("failed unpark refuses CLI send and prompt but queues internal notes", func(t *testing.T) {
		d, f := parkDaemon(t)
		park(t, d, f)
		d.o.StartPane = func(pane.Config) (Pane, error) { return nil, errors.New("binary missing") }
		if _, err := d.sendReport(t.Context(), proto.Send{Pane: "a", Text: "hello"}); err == nil || !strings.Contains(err.Error(), "binary missing") {
			t.Fatalf("CLI sendReport on failed unpark = %v", err)
		}
		if err := d.prompt(proto.Prompt{Pane: "a", Text: "hello"}); err == nil || !strings.Contains(err.Error(), "binary missing") {
			t.Fatalf("prompt on failed unpark = %v", err)
		}
		d.mu.Lock()
		qlen := len(d.mail.queue["a"])
		d.mu.Unlock()
		if qlen != 0 {
			t.Fatalf("failed unpark CLI/prompt left %d queued messages", qlen)
		}
		// Daemon-internal notes (CI green, PR merged, fleet nudges) use d.send
		// and stay queued so they are not lost when unpark temporarily fails.
		if err := d.send(proto.Send{Pane: "a", Text: "CI is green"}); err != nil {
			t.Fatalf("internal send on failed unpark = %v, want nil (keep queued)", err)
		}
		d.mu.Lock()
		qlen = len(d.mail.queue["a"])
		d.mu.Unlock()
		if qlen != 1 {
			t.Fatalf("internal send queue = %d, want 1", qlen)
		}
	})

	t.Run("reparkFailed notifies wait caller", func(t *testing.T) {
		d, f := parkDaemon(t)
		park(t, d, f)
		n := f.paneCount()
		errCh := make(chan error, 1)
		go func() {
			_, err := d.sendReport(t.Context(), proto.Send{Pane: "a", Text: "hello", Wait: true, Timeout: 2 * time.Second})
			errCh <- err
		}()
		waitUntil(t, "unparked", func() bool { return f.paneCount() == n+1 })
		p := f.pane(n)
		p.code = 1
		p.Close()
		if err := <-errCh; err == nil || !strings.Contains(err.Error(), "exited with code 1 while resuming") {
			t.Fatalf("wait err on repark = %v", err)
		}
	})

	t.Run("resuming pane holds send until ready", func(t *testing.T) {
		d, a := draftDaemon(t)
		d.mu.Lock()
		d.resumed["a"] = time.Now()
		delete(d.mail.resumedReady, "a")
		d.mu.Unlock()
		res, err := d.sendReport(t.Context(), proto.Send{Pane: "a", Text: "wait for resume"})
		if err != nil || res.Delivered || !res.Queued || !strings.Contains(res.Reason, "resuming") {
			t.Fatalf("resuming sendReport = %+v, %v", res, err)
		}
		if got := a.got(); got != "" {
			t.Fatalf("typed %q into resuming pane", got)
		}
		d.mu.Lock()
		d.resumed["a"] = time.Now().Add(-restartWait)
		d.wake("a", 0)
		d.mu.Unlock()
		want := scriptHeader + "wait for resume\r"
		if got := gotAfter(t, a, 0, len(want)); got != want {
			t.Fatalf("after resume typed %q, want %q", got, want)
		}
	})

	t.Run("pending startup restore accepts send", func(t *testing.T) {
		d, _ := draftDaemon(t)
		d.mu.Lock()
		d.panes["a"] = nil
		d.inputs["a"] = nil
		d.restoring.pending = []string{"a"}
		d.mu.Unlock()
		res, err := d.sendReport(t.Context(), proto.Send{Pane: "a", Text: "queued during startup"})
		if err != nil || res.Delivered || !res.Queued || !strings.Contains(res.Reason, "starting after a restart") {
			t.Fatalf("restoring sendReport = %+v, %v", res, err)
		}
	})
}

// Codex and Antigravity panes whose busy or idle state comes from the screen
// or OSC 7501 rather than hooks hold sends while visibly busy and deliver
// promptly once idle without stalling for sendStart.
func TestSendCodexAndAntigravityScreenStates(t *testing.T) {
	t.Run("codex screen busy then idle", func(t *testing.T) {
		d, a := draftDaemon(t)
		d.mu.Lock()
		d.setProvider("a", model.ProviderCodex)
		delete(d.live.hookAt, "a")
		d.st.Activities = nil
		d.mu.Unlock()
		setScreen(a, agyScreenFixture(t, "codex-working.txt"))

		res, err := d.sendReport(t.Context(), proto.Send{Pane: "a", Text: "review"})
		if err != nil || res.Delivered || !res.Queued || !strings.Contains(res.Reason, "working on a turn") {
			t.Fatalf("codex screen-busy sendReport = %+v, %v", res, err)
		}
		time.Sleep(40 * time.Millisecond)
		if got := a.got(); got != "" {
			t.Fatalf("typed %q while codex screen was busy", got)
		}
		setScreen(a, agyScreenFixture(t, "codex-empty.txt"))
		want := scriptHeader + "review\r"
		if got := gotAfter(t, a, 0, len(want)); got != want {
			t.Fatalf("after codex idle typed %q, want %q", got, want)
		}
	})

	t.Run("antigravity screen busy then idle", func(t *testing.T) {
		d, a := draftDaemon(t)
		d.mu.Lock()
		d.setProvider("a", model.ProviderAntigravity)
		d.st.Activities = nil
		d.mu.Unlock()
		setScreen(a, agyScreenFixture(t, "antigravity-working.txt"))

		res, err := d.sendReport(t.Context(), proto.Send{Pane: "a", Text: "next"})
		if err != nil || res.Delivered || !res.Queued || !strings.Contains(res.Reason, "working on a turn") {
			t.Fatalf("agy screen-busy sendReport = %+v, %v", res, err)
		}
		setScreen(a, agyScreenFixture(t, "antigravity-idle.txt"))
		want := scriptHeader + "next\r"
		if got := gotAfter(t, a, 0, len(want)); got != want {
			t.Fatalf("after agy idle typed %q, want %q", got, want)
		}
	})

	t.Run("antigravity OSC 7501 ends wait without sendStart stall", func(t *testing.T) {
		d, a := draftDaemon(t)
		d.mu.Lock()
		d.setProvider("a", model.ProviderAntigravity)
		d.live.hookAt["a"] = time.Now().Add(-time.Second)
		d.mail.typed["a"] = time.Now() // prior message typed after last hook
		d.agyProgram("a", progstatus.Report{App: agyApp, State: progstatus.Blocked, Kind: progstatus.Question, Msg: "Which color?"})
		d.mu.Unlock()

		res, err := d.sendReport(t.Context(), proto.Send{Pane: "a", Text: "after question"})
		if err != nil || res.Delivered || !res.Queued || !strings.Contains(res.Reason, "waits on the user") {
			t.Fatalf("agy OSC blocked sendReport = %+v, %v", res, err)
		}
		d.mu.Lock()
		d.agyProgram("a", progstatus.Report{App: agyApp, State: progstatus.Idle})
		d.mu.Unlock()
		want := scriptHeader + "after question\r"
		if got := gotAfter(t, a, 0, len(want)); got != want {
			t.Fatalf("after agy OSC idle typed %q, want %q", got, want)
		}
	})

	t.Run("antigravity Stop with fullyIdle=false is ready", func(t *testing.T) {
		d, a := draftDaemon(t)
		payload := agent.FromAntigravity([]byte(`{"hookEventName":"Stop","conversationId":"c1","terminationReason":"NO_TOOL_CALL","fullyIdle":false}`))
		if err := d.agentEvent(t.Context(), proto.AgentEvent{Pane: "a", Provider: model.ProviderAntigravity, Payload: payload}); err != nil {
			t.Fatal(err)
		}
		act := d.activityOf("a")
		if act.State != model.StateWorking || !act.Background {
			t.Fatalf("agy fullyIdle=false activity = %+v", act)
		}
		res, err := d.sendReport(t.Context(), proto.Send{Pane: "a", Text: "subagent running"})
		if err != nil || !res.Delivered {
			t.Fatalf("agy background sendReport = %+v, %v", res, err)
		}
		want := scriptHeader + "subagent running\r"
		if got := gotAfter(t, a, 0, len(want)); got != want {
			t.Fatalf("typed %q, want %q", got, want)
		}
	})

	t.Run("antigravity checkQuiet recovers stuck working pane", func(t *testing.T) {
		d, a := draftDaemon(t)
		d.o.QuietAfter = func() time.Duration { return time.Millisecond }
		d.mu.Lock()
		d.setProvider("a", model.ProviderAntigravity)
		d.st.Activities[d.activityIndex("a")].Provider = model.ProviderAntigravity
		d.st.Activities[d.activityIndex("a")].State = model.StateWorking
		d.live.hookAt["a"] = time.Now().Add(-time.Second)
		d.mu.Unlock()
		setScreen(a, agyScreenFixture(t, "antigravity-idle.txt"))
		if err := d.send(proto.Send{Pane: "a", Text: "quiet recovered"}); err != nil {
			t.Fatal(err)
		}
		d.checkQuiet()
		time.Sleep(5 * time.Millisecond)
		d.checkQuiet()
		want := scriptHeader + "quiet recovered\r"
		if got := gotAfter(t, a, 0, len(want)); got != want {
			t.Fatalf("after agy checkQuiet typed %q, want %q", got, want)
		}
	})
}

// send --wait answers Queued (not an error) when the daemon stops so callers do
// not resend a letter that shutdown already persisted.
func TestSendWaitAcrossDaemonStopping(t *testing.T) {
	oldSettle, oldLook := sendSettle.set(time.Millisecond), sendLook.set(10*time.Millisecond)
	t.Cleanup(func() { sendSettle.set(oldSettle); sendLook.set(oldLook) })

	qFile := filepath.Join(t.TempDir(), "chat-queues.json")
	d, _ := talkDaemonWith(t, func(o *Options) { o.Queues = qFile })
	d.mu.Lock()
	d.st.Panes[0].Provider = model.ProviderClaude
	d.st.Panes[0].SessionID = "sess-a"
	d.mu.Unlock()
	claudeHook(t, d, "a", `{"hook_event_name":"UserPromptSubmit","session_id":"sess-a","prompt":"busy"}`)

	ln, err := net.Listen("unix", filepath.Join(t.TempDir(), "d.sock"))
	if err != nil {
		t.Fatal(err)
	}
	serveCtx, serveCancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- d.Serve(serveCtx, ln) }()
	waitUntil(t, "serving", func() bool {
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.served != nil
	})

	connCtx, connCancel := context.WithCancel(serveCtx)
	defer connCancel()
	type report struct {
		res proto.SendResult
		err error
	}
	ch := make(chan report, 1)
	go func() {
		res, err := d.sendReport(connCtx, proto.Send{Pane: "a", Text: "across restart", Wait: true, Timeout: 5 * time.Second})
		ch <- report{res, err}
	}()
	waitUntil(t, "queued", func() bool {
		d.mu.Lock()
		defer d.mu.Unlock()
		return len(d.mail.queue["a"]) == 1
	})

	serveCancel()
	if err := <-served; err != nil {
		t.Fatal(err)
	}
	got := <-ch
	if got.err != nil || !got.res.Queued || got.res.Delivered || !strings.Contains(got.res.Reason, "daemon restarting") {
		t.Fatalf("sendReport across daemon stop = %+v, %v; want Queued with daemon restarting", got.res, got.err)
	}
	data, err := os.ReadFile(qFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "across restart") {
		t.Fatalf("persisted queues missing letter: %s", data)
	}
}

// Restored mail waits past restartWait until either a hook arrives or
// agent.InputReady sees the agent's real input box (never typing on an empty
// or shell screen).
func TestSendRestoredRequiresHookOrInputReady(t *testing.T) {
	oldSettle, oldLook := sendSettle.set(time.Millisecond), sendLook.set(10*time.Millisecond)
	t.Cleanup(func() { sendSettle.set(oldSettle); sendLook.set(oldLook) })

	qFile := filepath.Join(t.TempDir(), "chat-queues.json")
	f := &fakes{statsCalls: map[string]int{}}
	f.saved = model.State{
		Sessions: []model.Session{{ID: "s", Name: "work"}},
		Workspaces: []model.Workspace{{ID: "w", SessionID: "s", Name: "w", Tabs: []model.Tab{{ID: "t", Layout: &layout.Node{
			Dir: layout.Horizontal, Children: []*layout.Node{{Pane: "a"}, {Pane: "b"}}}}}, ActiveTab: "t"}},
		Panes: []model.Pane{
			{ID: "a", WorkspaceID: "w", Provider: model.ProviderClaude, SessionID: "sess-a"},
			{ID: "b", WorkspaceID: "w", Provider: model.ProviderGemini, SessionID: "sess-b"},
		},
	}
	o := f.options()
	o.Derive = agent.Derive
	o.SessionID = agent.SessionID
	o.Queues = qFile
	raw, err := json.Marshal(map[string]savedQueue{
		"a": {Mail: []savedMail{{Text: "wait for box"}}},
		"b": {Mail: []savedMail{{Text: "wait for hook"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(qFile, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	d, err := NewWith(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		d.mu.Lock()
		for _, w := range d.mail.wake {
			w.Stop()
		}
		clear(d.mail.queue)
		d.mu.Unlock()
	})
	pA := d.panes["a"].(*fakePane)
	pB := d.panes["b"].(*fakePane)
	d.mu.Lock()
	d.resumed["a"] = time.Now().Add(-restartWait)
	d.resumed["b"] = time.Now().Add(-restartWait)
	d.wake("a", 0)
	d.wake("b", 0)
	d.mu.Unlock()

	// Neither hook nor InputReady: even with empty (Rows==0) or shell screens,
	// restored letters must not be typed.
	time.Sleep(50 * time.Millisecond)
	if got := pA.got(); got != "" {
		t.Fatalf("typed %q into resumed pane a with empty screen and no hook", got)
	}
	if got := pB.got(); got != "" {
		t.Fatalf("typed %q into resumed pane b with empty screen and no hook", got)
	}
	setScreen(pA, []string{"user@host:~$ "})
	time.Sleep(50 * time.Millisecond)
	if got := pA.got(); got != "" {
		t.Fatalf("typed %q into shell screen on resumed pane a", got)
	}

	// Drawing Claude's real input box unlocks pane a without needing a hook.
	setScreen(pA, []string{"────────", "❯ ", "────────"})
	wantA := scriptHeader + "wait for box\r"
	if got := gotAfter(t, pA, 0, len(wantA)); got != wantA {
		t.Fatalf("pane a after InputReady typed %q, want %q", got, wantA)
	}

	// Sending a hook unlocks pane b (Gemini has no InputReady box rule).
	if err := d.agentEvent(context.Background(), proto.AgentEvent{
		Pane:     "b",
		Provider: model.ProviderGemini,
		Payload:  []byte(`{"hook_event_name":"SessionStart","session_id":"sess-b"}`),
	}); err != nil {
		t.Fatal(err)
	}
	wantB := scriptHeader + "wait for hook\r"
	if got := gotAfter(t, pB, 0, len(wantB)); got != wantB {
		t.Fatalf("pane b after hook typed %q, want %q", got, wantB)
	}
}

type hookSnapPane struct {
	*fakePane
	onSnap func()
}

func (p *hookSnapPane) Snapshot() vt.Grid {
	if p.onSnap != nil {
		p.onSnap()
	}
	return p.fakePane.Snapshot()
}

// shutdown takes sendMu before snapshotting queues so an in-flight deliver is
// never both typed and persisted, and hitting a form or full input buffer while
// closing keeps the letter persisted instead of dropping it.
func TestSendShutdownSyncAndClosingPreserve(t *testing.T) {
	t.Run("shutdown waits for active deliver so letter is not duplicated", func(t *testing.T) {
		oldSettle, oldLook := sendSettle.set(time.Millisecond), sendLook.set(10*time.Millisecond)
		t.Cleanup(func() { sendSettle.set(oldSettle); sendLook.set(oldLook) })

		qFile := filepath.Join(t.TempDir(), "chat-queues.json")
		inReady := make(chan struct{})
		release := make(chan struct{})
		var releaseOnce sync.Once
		unblock := func() { releaseOnce.Do(func() { close(release) }) }
		d, f := talkDaemonWith(t, func(o *Options) {
			o.Queues = qFile
			origSave := o.Save
			o.Save = func(s model.State) error {
				// Without sendMu in shutdown, queuesJSON already ran before Save
				// while panes are still open; releasing deliver here lets it
				// type into the pane after queuesJSON snapshotted the letter.
				unblock()
				time.Sleep(40 * time.Millisecond)
				if origSave != nil {
					return origSave(s)
				}
				return nil
			}
		})
		claudeHook(t, d, "a", `{"hook_event_name":"UserPromptSubmit","session_id":"sess-a","prompt":"p"}`)
		claudeHook(t, d, "a", `{"hook_event_name":"Stop","session_id":"sess-a","last_assistant_message":"ok"}`)

		var once sync.Once
		base := f.pane(0)
		hp := &hookSnapPane{
			fakePane: base,
			onSnap: func() {
				once.Do(func() {
					close(inReady)
					<-release
				})
			},
		}
		d.mu.Lock()
		d.panes["a"] = hp
		d.mu.Unlock()

		// Bypass canQueue's Snapshot by enqueuing straight into queue and waking
		// deliver so the first Snapshot blocked is inside deliver -> ready().
		d.mu.Lock()
		d.mail.queue["a"] = append(d.mail.queue["a"], letter{text: "no duplicate"})
		d.wake("a", 0)
		d.mu.Unlock()

		<-inReady
		shutDone := make(chan struct{})
		go func() {
			d.shutdown()
			close(shutDone)
		}()
		// Give shutdown time to block on sendMu (or race past queuesJSON without it).
		time.Sleep(30 * time.Millisecond)
		unblock()
		<-shutDone

		typed := strings.Contains(base.got(), "no duplicate")
		data, err := os.ReadFile(qFile)
		if err != nil {
			t.Fatal(err)
		}
		persisted := strings.Contains(string(data), "no duplicate")
		if typed && persisted {
			t.Fatalf("letter was BOTH typed into pane and persisted in %s (duplicate on restart)", qFile)
		}
		if !typed && !persisted {
			t.Fatalf("letter was NEITHER typed nor persisted (lost on shutdown)")
		}
	})

	t.Run("form mid-paste while closing keeps letter persisted", func(t *testing.T) {
		oldReply := replyDelay.set(20 * time.Millisecond)
		t.Cleanup(func() { replyDelay.set(oldReply) })
		qFile := filepath.Join(t.TempDir(), "chat-queues.json")
		d, a := draftDaemon(t)
		d.o.Queues = qFile
		menu := []string{"Which database?", "> 1. Redis", "  2. SQLite", "Press enter to confirm or esc to cancel"}
		setScreen(a, []string{"────────", "❯ ", "────────"})
		a.mu.Lock()
		a.wrote = func() {
			a.screen = menu
			d.mu.Lock()
			d.closing = true
			d.mu.Unlock()
		}
		a.mu.Unlock()

		res, err := d.sendReport(t.Context(), proto.Send{Pane: "a", Text: "keep on form closing", Wait: true, Timeout: 2 * time.Second})
		if err != nil || !res.Queued || res.Delivered {
			t.Fatalf("sendReport form while closing = %+v, %v; want Queued", res, err)
		}
		d.mu.Lock()
		qlen := len(d.mail.queue["a"])
		d.mu.Unlock()
		if qlen != 1 {
			t.Fatalf("queue len = %d after form while closing, want 1", qlen)
		}
		data, err := os.ReadFile(qFile)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), "keep on form closing") {
			t.Fatalf("persisted queues missing letter after form while closing: %s", data)
		}
	})

	t.Run("errNotPasted while closing keeps letter persisted", func(t *testing.T) {
		qFile := filepath.Join(t.TempDir(), "chat-queues.json")
		d, _ := draftDaemon(t)
		d.o.Queues = qFile
		full := make(chan []byte, inputQueue)
		for len(full) < cap(full) {
			full <- []byte("x")
		}
		d.mu.Lock()
		live := d.inputs["a"]
		d.inputs["a"] = full
		d.mu.Unlock()
		t.Cleanup(func() {
			d.mu.Lock()
			d.inputs["a"] = live
			d.mu.Unlock()
		})
		notify := make(chan sendOutcome, 1)
		d.mu.Lock()
		d.mail.queue["a"] = []letter{{text: "keep on full closing", notify: notify, waitDelivery: true}}
		d.closing = true
		d.mu.Unlock()
		// Simulate closing flipping after deliver already passed its initial check:
		// clear closing so deliver enters typeLetter, and flip it via a snapshot hook.
		d.mu.Lock()
		d.closing = false
		base := d.panes["a"].(*fakePane)
		var once sync.Once
		d.panes["a"] = &hookSnapPane{
			fakePane: base,
			onSnap: func() {
				// First Snapshot is inside ready(); second is inside typeLetter().
				// Flip closing on the second Snapshot, right before handle(Input) hits errInputFull.
				d.mu.Lock()
				typed := !d.mail.typed["a"].IsZero()
				d.mu.Unlock()
				if !typed {
					return
				}
				once.Do(func() {
					d.mu.Lock()
					d.closing = true
					d.mu.Unlock()
				})
			},
		}
		d.mu.Unlock()

		d.deliver("a")
		select {
		case out := <-notify:
			if out.err != nil || !out.queued {
				t.Fatalf("notify on errNotPasted while closing = %+v, want queued without err", out)
			}
		case <-time.After(time.Second):
			t.Fatal("no outcome notified")
		}
		d.mu.Lock()
		qlen := len(d.mail.queue["a"])
		d.mu.Unlock()
		if qlen != 1 {
			t.Fatalf("queue len = %d after errNotPasted while closing, want 1", qlen)
		}
		data, err := os.ReadFile(qFile)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), "keep on full closing") {
			t.Fatalf("persisted queues missing letter after errNotPasted while closing: %s", data)
		}
	})
}

// Claude sitting idle at its prompt with background tasks can show a busy-looking
// footer without blocking send, whereas a self-started turn (spinner above box
// or streaming text above box without any new hook) still holds send.
func TestSendBackgroundFooterAndSelfStartedTurn(t *testing.T) {
	t.Run("background footer with esc to interrupt stays ready", func(t *testing.T) {
		d, a := draftDaemon(t)
		claudeHook(t, d, "a", `{"hook_event_name":"UserPromptSubmit","prompt":"start workers"}`)
		claudeHook(t, d, "a", `{"hook_event_name":"Stop","background_tasks":[{"type":"shell","status":"running"}],"last_assistant_message":"waiting"}`)
		setScreen(a, []string{
			"✻ Worked for 9s",
			"────────────────────────────────────────────────────────────────────────────────",
			"❯ ",
			"────────────────────────────────────────────────────────────────────────────────",
			"  ⏵⏵ accept edits on · 2 background tasks · ↓ to manage · esc to interrupt",
		})
		res, err := d.sendReport(t.Context(), proto.Send{Pane: "a", Text: "check workers"})
		if err != nil || !res.Delivered || res.Queued {
			t.Fatalf("sendReport with background footer = %+v, %v; want Delivered", res, err)
		}
		want := scriptHeader + "check workers\r"
		if got := gotAfter(t, a, 0, len(want)); got != want {
			t.Fatalf("typed %q, want %q", got, want)
		}
	})

	t.Run("self-started turn with spinner above box holds send", func(t *testing.T) {
		d, a := draftDaemon(t)
		claudeHook(t, d, "a", `{"hook_event_name":"UserPromptSubmit","prompt":"start workers"}`)
		claudeHook(t, d, "a", `{"hook_event_name":"Stop","background_tasks":[{"type":"shell","status":"running"}],"last_assistant_message":"waiting"}`)
		// Background task finished and Claude started a turn without firing any hook.
		setScreen(a, []string{
			"✢ Nesting… (2s · ↓ 40 tokens)",
			"────────────────────────────────────────────────────────────────────────────────",
			"❯ ",
			"────────────────────────────────────────────────────────────────────────────────",
			"  ⏵⏵ accept edits on · esc to interrupt",
		})
		res, err := d.sendReport(t.Context(), proto.Send{Pane: "a", Text: "after self turn"})
		if err != nil || res.Delivered || !res.Queued || !strings.Contains(res.Reason, "working on a turn") {
			t.Fatalf("sendReport during self-started spinner = %+v, %v; want Queued working", res, err)
		}
		if got := a.got(); got != "" {
			t.Fatalf("typed %q into self-started turn", got)
		}
		// Self-started turn finishes with Stop and idle screen.
		setScreen(a, []string{
			"✻ Worked for 4s",
			"────────────────────────────────────────────────────────────────────────────────",
			"❯ ",
			"────────────────────────────────────────────────────────────────────────────────",
			"  ⏵⏵ accept edits on",
		})
		claudeHook(t, d, "a", `{"hook_event_name":"Stop","last_assistant_message":"worker done"}`)
		want := scriptHeader + "after self turn\r"
		if got := gotAfter(t, a, 0, len(want)); got != want {
			t.Fatalf("after self-started turn typed %q, want %q", got, want)
		}
	})

	t.Run("self-started text-only streaming turn without spinner holds send", func(t *testing.T) {
		d, a := draftDaemon(t)
		claudeHook(t, d, "a", `{"hook_event_name":"UserPromptSubmit","prompt":"start workers"}`)
		claudeHook(t, d, "a", `{"hook_event_name":"Stop","background_tasks":[{"type":"shell","status":"running"}],"last_assistant_message":"waiting"}`)

		stopStream := make(chan struct{})
		streamDone := make(chan struct{})
		go func() {
			defer close(streamDone)
			for i := 0; ; i++ {
				setScreen(a, []string{
					fmt.Sprintf("● Background task finished, streaming line %d", i),
					"────────────────────────────────────────────────────────────────────────────────",
					"❯ ",
					"────────────────────────────────────────────────────────────────────────────────",
					"  ⏵⏵ accept edits on · 1 background task · ↓ to manage",
				})
				select {
				case <-stopStream:
					return
				case <-time.After(3 * time.Millisecond):
				}
			}
		}()
		time.Sleep(10 * time.Millisecond)

		res, err := d.sendReport(t.Context(), proto.Send{Pane: "a", Text: "wait for stream"})
		if err != nil || res.Delivered || !res.Queued || !strings.Contains(res.Reason, "working on a turn") {
			close(stopStream)
			<-streamDone
			t.Fatalf("sendReport during streaming self-turn = %+v, %v; want Queued working", res, err)
		}
		if got := a.got(); got != "" {
			close(stopStream)
			<-streamDone
			t.Fatalf("typed %q into streaming self-started turn", got)
		}

		close(stopStream)
		<-streamDone
		setScreen(a, []string{
			"✻ Worked for 4s",
			"────────────────────────────────────────────────────────────────────────────────",
			"❯ ",
			"────────────────────────────────────────────────────────────────────────────────",
			"  ⏵⏵ accept edits on",
		})
		claudeHook(t, d, "a", `{"hook_event_name":"Stop","last_assistant_message":"worker done"}`)
		want := scriptHeader + "wait for stream\r"
		if got := gotAfter(t, a, 0, len(want)); got != want {
			t.Fatalf("after streaming turn typed %q, want %q", got, want)
		}
	})
}

// With --wait --timeout, if the timer fires while typeLetter is mid-paste,
// sendReport reports "being typed" instead of "still queued".
func TestSendWaitTimeoutWhileBeingTyped(t *testing.T) {
	oldReply := replyDelay.set(120 * time.Millisecond)
	t.Cleanup(func() { replyDelay.set(oldReply) })
	d, a := draftDaemon(t)

	res, err := d.sendReport(t.Context(), proto.Send{Pane: "a", Text: "mid paste", Wait: true, Timeout: 25 * time.Millisecond})
	if err != nil || !res.TimedOut || res.Queued || res.Reason != "being typed" {
		t.Fatalf("wait timeout mid-paste = %+v, %v; want TimedOut, !Queued, Reason=%q", res, err, "being typed")
	}
	want := scriptHeader + "mid paste\r"
	if got := gotAfter(t, a, 0, len(want)); got != want {
		t.Fatalf("mid-paste message typed %q, want %q", got, want)
	}
}

// TestSendWakesAfterThaw: a letter queued while the daemon is frozen for a
// shutdown that is then called off is typed once Thaw runs, without waiting
// for a hook.
func TestSendWakesAfterThaw(t *testing.T) {
	d, f := talkDaemon(t)
	a := f.pane(0)
	claudeHook(t, d, "a", `{"hook_event_name":"SessionStart","source":"startup"}`)
	d.Freeze()
	if err := d.send(proto.Send{Pane: "a", Text: "after thaw"}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond)
	if got := a.got(); strings.Contains(string(got), "after thaw") {
		t.Fatalf("typed while frozen: %q", got)
	}
	d.Thaw()
	waitUntil(t, "the letter is typed after Thaw", func() bool { return strings.Contains(string(a.got()), "after thaw") })
}
