package mobile

import (
	"context"
	"image"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/phone"
	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/session"
)

func TestSessionChipTouchHeightAndMenuGate(t *testing.T) {
	th := Theme()
	m1 := phone.Machine{ID: "m1", Name: "work"}
	a := &App{
		th:    th,
		fleet: phone.NewFleet([]phone.Machine{m1}),
		links: map[string]*link{"m1": {m: m1, online: true}},
		st:    model.State{Sessions: []model.Session{{ID: "s1", Name: "main"}}},
	}
	var ops op.Ops
	gtx := C{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Constraints{Max: image.Pt(280, 100)}}
	d := a.sessionChip(gtx, "main")
	if d.Size.Y < int(touch) {
		t.Fatalf("sessionChip height = %d, want >= %d (44dp zoomed)", d.Size.Y, int(touch))
	}
	// With one session and one machine, clicking the chip must not open a menu.
	a.list.sessions.Click()
	ops.Reset()
	a.listLayout(C{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(280, 600))})
	if a.list.menu != "" {
		t.Fatalf("single-session chip opened menu %q", a.list.menu)
	}
	// With two machines, clicking the chip opens the sessions menu.
	m2 := phone.Machine{ID: "m2", Name: "box"}
	a.fleet = phone.NewFleet([]phone.Machine{m1, m2})
	a.links["m2"] = &link{m: m2, online: true}
	ops.Reset()
	a.listLayout(C{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(280, 600))})
	a.list.sessions.Click()
	ops.Reset()
	a.listLayout(C{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(280, 600))})
	if a.list.menu != "sessions" {
		t.Fatalf("multi-machine chip menu = %q, want sessions", a.list.menu)
	}
}

func TestScreenRetryAndOfflineKeys(t *testing.T) {
	th := Theme()
	c := newChat("p1")
	c.scr.open = true
	c.scr.text = "hello"
	c.scr.read = true
	retries, keys := 0, 0
	api := &screenFakeAPI{onKey: func() { keys++ }}
	env := chatEnv{
		Open: true, Online: false, Offline: "Offline", CanScreen: true, CanKey: true,
		Tab:   remote.Tab{Item: remote.Item{Pane: "p1", Tab: "work"}},
		Retry: func() { retries++ },
		Do: func(call func(context.Context, chatAPI) error, done func(error)) {
			done(call(context.Background(), api))
		},
	}
	var ops op.Ops
	gtx := C{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(390, 844))}
	c.screenLayout(gtx, th, env)
	c.retry.Click()
	c.scr.keys[4].Click() // Enter
	ops.Reset()
	c.screenLayout(gtx, th, env)
	if retries != 1 {
		t.Fatalf("screen Retry calls = %d, want 1", retries)
	}
	if keys != 0 {
		t.Fatalf("offline screen sent %d key presses, want 0", keys)
	}
}

type screenFakeAPI struct {
	fakeAPI
	onKey func()
}

func (s *screenFakeAPI) Key(context.Context, string, string) error {
	if s.onKey != nil {
		s.onKey()
	}
	return nil
}

func TestAskCardOfflineStepHeightAndMenuFallback(t *testing.T) {
	th := Theme()
	var ops op.Ops
	gtx := C{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Constraints{Max: image.Pt(390, 800)}}

	// Offline disables terminal approval actions.
	c := newChat("p1")
	calls := 0
	env := chatEnv{
		Open: true, Online: false,
		Tab: remote.Tab{Item: remote.Item{Pane: "p1", Agent: "claude", State: "pending-approval", Answer: true, Detail: "rm -rf tmp"}},
		Do:  func(call func(context.Context, chatAPI) error, done func(error)) { calls++ },
	}
	c.askCard(gtx, th, env)
	c.card.allow.Click()
	c.card.deny.Click()
	ops.Reset()
	c.askCard(gtx, th, env)
	if calls != 0 {
		t.Fatalf("offline approval sent %d requests, want 0", calls)
	}

	// Offline disables chat approval/question requests.
	c2 := newChat("c1")
	req := remote.Request{ID: "r1", Kind: "plan", Detail: "Ship it"}
	env2 := chatEnv{
		Open: true, Online: false,
		Tab: remote.Tab{Item: remote.Item{Pane: "c1", Agent: "claude", State: "plan-ready", Requests: []remote.Request{req}}},
		Do:  func(call func(context.Context, chatAPI) error, done func(error)) { calls++ },
	}
	ops.Reset()
	c2.askCard(gtx, th, env2)
	c2.card.reqs[0].allow.Click()
	c2.card.reqs[0].deny.Click()
	ops.Reset()
	c2.askCard(gtx, th, env2)
	if calls != 0 {
		t.Fatalf("offline plan sent %d requests, want 0", calls)
	}

	// Terminal menu fallback offers Open screen and opens the screen view.
	c3 := newChat("p2")
	env3 := chatEnv{
		Open: true, Online: true, CanScreen: true,
		Tab: remote.Tab{Item: remote.Item{Pane: "p2", Agent: "claude", State: "pending-approval"}},
	}
	ops.Reset()
	c3.askCard(gtx, th, env3)
	c3.card.openScreen.Click()
	ops.Reset()
	c3.askCard(gtx, th, env3)
	if !c3.scr.open {
		t.Fatal("Open screen fallback button did not open Screen view")
	}

	// Clickable stepPill meets the 44dp touch target minimum.
	var pill widget.Clickable
	ops.Reset()
	d := stepPill(gtx, th, &pill, "Color", true, false)
	if d.Size.Y < 44 {
		t.Fatalf("stepPill height = %d, want >= 44", d.Size.Y)
	}
}

func TestTerminalQuestionEmptyOtherBlocked(t *testing.T) {
	th := Theme()
	api := &inputAPI{}
	c := newChat("p1")
	env := chatEnv{
		Open: true, Online: true,
		Tab: remote.Tab{Item: remote.Item{
			Pane: "p1", State: "awaiting-input",
			Question: &agent.Question{ID: "q1", Prompt: "Pick one", Other: true},
		}},
		Do: func(call func(context.Context, chatAPI) error, done func(error)) {
			done(call(context.Background(), api))
		},
	}
	var ops op.Ops
	gtx := C{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Constraints{Max: image.Pt(390, 800)}}
	c.askCard(gtx, th, env)
	c.card.otherSend.Click()
	ops.Reset()
	c.askCard(gtx, th, env)
	if len(api.questions) != 0 {
		t.Fatalf("empty Send Other sent %v, want none", api.questions)
	}
	c.card.other.SetText("custom answer")
	ops.Reset()
	c.askCard(gtx, th, env)
	c.card.otherSend.Click()
	ops.Reset()
	c.askCard(gtx, th, env)
	if len(api.questions) != 1 || api.questions[0] != "custom answer" {
		t.Fatalf("Send Other = %v, want [custom answer]", api.questions)
	}
}

func TestStreamingReplyHealsAndReparsesFinal(t *testing.T) {
	th := Theme()
	c := newChat("p1")
	r := c.row(1)
	var ops op.Ops
	gtx := C{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Constraints{Max: image.Pt(390, 2000)}}
	src := "Working on **cart.go"
	c.replyAt(gtx, th, r, src, replySize, true)
	if !r.live || !r.parsed {
		t.Fatalf("streaming state: live=%v parsed=%v", r.live, r.parsed)
	}
	healedBlocks := &r.doc.Blocks()[0]
	// Finalizing the turn with the same text reparses without healing.
	ops.Reset()
	c.replyAt(gtx, th, r, src, replySize, false)
	if r.live {
		t.Fatal("final reply kept live=true")
	}
	if &r.doc.Blocks()[0] == healedBlocks {
		t.Fatal("final reply reused healed streaming AST")
	}
}

func TestNewTabEditClearsErrorNote(t *testing.T) {
	th := Theme()
	m := phone.Machine{ID: "m1", Name: "desk"}
	a := &App{
		th:    th,
		fleet: phone.NewFleet([]phone.Machine{m}),
		links: map[string]*link{"m1": {m: m, online: true, hello: phone.Hello{Start: true}}},
	}
	a.form = newForm{
		on: true, loaded: true, machine: "m1", folder: 0, worktree: true, note: "Name the new worktree's branch",
		list: layout.List{Axis: layout.Vertical},
		opts: remote.NewOptions{
			Folders: []remote.Folder{{Path: "/tmp/repo", Git: true}},
			Agents:  []remote.Agent{{ID: "claude", Name: "Claude"}},
		},
	}
	var r input.Router
	var ops op.Ops
	frame := func() {
		ops.Reset()
		gtx := C{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(390, 844))}
		a.newLayout(gtx)
		r.Frame(&ops)
	}
	frame()
	ops.Reset()
	gtx := C{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(390, 844))}
	gtx.Execute(key.FocusCmd{Tag: &a.form.branch})
	a.newLayout(gtx)
	r.Frame(&ops)
	r.Queue(key.EditEvent{Text: "fix-ui"})
	frame()
	if a.form.note != "" {
		t.Fatalf("editing branch kept error note %q", a.form.note)
	}
}

func TestUpdateProgressZeroTotalSafe(t *testing.T) {
	a := &App{th: Theme()}
	a.updates.downloadCancel = func() {}
	a.updates.downloadSize = 0
	a.updates.progress.Store(1024)
	var ops op.Ops
	gtx := C{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Constraints{Max: image.Pt(300, 20)}}
	d := a.updateProgress(gtx)
	if d.Size.X != 300 || d.Size.Y <= 0 {
		t.Fatalf("updateProgress(0 total) size = %v", d.Size)
	}
	a.updates.downloadSize = 100
	a.updates.progress.Store(500)
	ops.Reset()
	d = a.updateProgress(gtx)
	if d.Size.X != 300 || d.Size.Y <= 0 {
		t.Fatalf("updateProgress(overflow) size = %v", d.Size)
	}
}

func TestTriageCardOfflineDisablesActions(t *testing.T) {
	th := Theme()
	m := phone.Machine{ID: "m1", Name: "desk"}
	l := &link{m: m, online: false}
	a := &App{
		th:    th,
		fleet: phone.NewFleet([]phone.Machine{m}),
		links: map[string]*link{"m1": l},
	}
	item := triageItem{
		Machine: m,
		Tab: remote.Tab{Item: remote.Item{
			Pane: "p1", At: 42, Tab: "deploy", Agent: "claude", State: "pending-approval", Answer: true, Detail: "git push",
		}},
		Group: needsYou,
	}
	var ops op.Ops
	gtx := C{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Constraints{Max: image.Pt(390, 400)}}
	a.triageCard(gtx, item)
	card := a.triage.card(item.key())
	card.allow.Click()
	card.deny.Click()
	ops.Reset()
	a.triageCard(gtx, item)
	if card.sent {
		t.Fatal("offline triage card sent an answer")
	}
}

func TestPairCodeStepPreservesAddMachineContext(t *testing.T) {
	a := &App{th: Theme(), adding: true}
	a.pair.manual = true
	if got := a.pairTitle(); got != "Add a machine" {
		t.Fatalf("pairTitle while adding = %q, want Add a machine", got)
	}
	var ops op.Ops
	gtx := C{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(390, 844))}
	a.pairLayout(gtx)
	a.pair.cancel.Click()
	ops.Reset()
	a.pairLayout(gtx)
	if a.adding {
		t.Fatal("Cancel in codeStep did not exit adding flow")
	}
}

func TestEmptyTranscriptTextAndQuestionFallback(t *testing.T) {
	if s := emptyTranscriptText(true); !strings.Contains(s, "Screen") {
		t.Fatalf("emptyTranscriptText(true) = %q, want mention of Screen", s)
	}
	if s := emptyTranscriptText(false); strings.Contains(s, "Screen") {
		t.Fatalf("emptyTranscriptText(false) = %q, should not mention Screen", s)
	}
	// Verify empty agent in terminal question does not panic or emit leading space.
	c := newChat("p1")
	env := chatEnv{
		Open: true, Online: true,
		Tab: remote.Tab{Item: remote.Item{
			Pane: "p1", Agent: "", State: "awaiting-input",
			Question: &agent.Question{ID: "q", Prompt: "Continue?", Multi: true, Options: []agent.QuestionOption{{Label: "Yes", Selected: true}}},
		}},
	}
	var ops op.Ops
	gtx := C{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Constraints{Max: image.Pt(390, 800)}}
	c.askCard(gtx, Theme(), env)
	req := remote.Request{ID: "r", Kind: "input", Questions: []session.Question{{ID: "q1", Prompt: "Test?"}}}
	env.Tab.Question = nil
	env.Tab.Requests = []remote.Request{req}
	ops.Reset()
	c.askCard(gtx, Theme(), env)
}

func TestAskCardSameFrameConflictingClicksDispatchOnce(t *testing.T) {
	th := Theme()
	var ops op.Ops
	gtx := C{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Constraints{Max: image.Pt(390, 800)}}

	// Terminal card: Allow + Deny tapped in the same frame sends only one request.
	c := newChat("p1")
	calls := 0
	env := chatEnv{
		Open: true, Online: true,
		Tab: remote.Tab{Item: remote.Item{Pane: "p1", Agent: "claude", State: "pending-approval", Answer: true, Detail: "ls"}},
		Do:  func(call func(context.Context, chatAPI) error, done func(error)) { calls++ },
	}
	c.askCard(gtx, th, env)
	c.card.allow.Click()
	c.card.deny.Click()
	ops.Reset()
	c.askCard(gtx, th, env)
	if calls != 1 {
		t.Fatalf("terminal card same-frame clicks sent %d requests, want 1", calls)
	}

	// Chat request card: Allow + Deny + Allow-session in the same frame sends only one request.
	c2 := newChat("c1")
	calls = 0
	req := remote.Request{ID: "r1", Kind: "approval", Command: "ls"}
	env2 := chatEnv{
		Open: true, Online: true,
		Tab: remote.Tab{Item: remote.Item{Pane: "c1", Agent: "claude", State: "pending-approval", Requests: []remote.Request{req}}},
		Do:  func(call func(context.Context, chatAPI) error, done func(error)) { calls++ },
	}
	ops.Reset()
	c2.askCard(gtx, th, env2)
	c2.card.reqs[0].allow.Click()
	c2.card.reqs[0].session.Click()
	c2.card.reqs[0].deny.Click()
	ops.Reset()
	c2.askCard(gtx, th, env2)
	if calls != 1 {
		t.Fatalf("chat request card same-frame clicks sent %d requests, want 1", calls)
	}
}

func TestNewTabEditAndStartSameFrameUsesEditedBranch(t *testing.T) {
	th := Theme()
	m := phone.Machine{ID: "m1", Name: "desk"}
	a := &App{
		th:    th,
		fleet: phone.NewFleet([]phone.Machine{m}),
		links: map[string]*link{"m1": {m: m, online: true, hello: phone.Hello{Start: true}}},
	}
	a.form = newForm{
		on: true, loaded: true, machine: "m1", folder: 0, worktree: true,
		list: layout.List{Axis: layout.Vertical},
		opts: remote.NewOptions{
			Folders: []remote.Folder{{Path: "/tmp/repo", Git: true}},
			Agents:  []remote.Agent{{ID: "claude", Name: "Claude"}},
		},
	}
	var r input.Router
	var ops op.Ops
	frame := func(focus *widget.Editor) {
		ops.Reset()
		gtx := C{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(390, 844))}
		if focus != nil {
			gtx.Execute(key.FocusCmd{Tag: focus})
		}
		a.newLayout(gtx)
		r.Frame(&ops)
	}
	frame(nil)
	frame(&a.form.branch)
	// Queue an IME edit and Start click in the same frame; Start must see the typed branch.
	r.Queue(key.EditEvent{Text: "fix-same-frame"})
	a.form.start.Click()
	frame(nil)
	if a.form.note != "" {
		t.Fatalf("same-frame edit + Start failed validation with %q", a.form.note)
	}
	if got := a.form.branch.Text(); got != "fix-same-frame" {
		t.Fatalf("branch = %q, want fix-same-frame", got)
	}
}

func TestScreenOfflineUnreadDoesNotScheduleSpinner(t *testing.T) {
	th := Theme()
	c := newChat("p1")
	c.scr.open = true
	now := time.Unix(1e9, 0)
	env := chatEnv{
		Open: true, Online: false, Offline: "Offline", CanScreen: true, CanKey: true, Now: now,
		Tab: remote.Tab{Item: remote.Item{Pane: "p1", Tab: "work"}},
	}
	var r input.Router
	var ops op.Ops
	gtx := C{Ops: &ops, Source: r.Source(), Now: now, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(390, 844))}
	c.screenLayout(gtx, th, env)
	r.Frame(&ops)
	if wake, ok := r.WakeupTime(); ok {
		t.Fatalf("offline unread Screen scheduled wakeup at %v", wake)
	}
}

func TestCompletedReplyNotHealedBeforeNextPrompt(t *testing.T) {
	th := Theme()
	c := newChat("p1")
	c.reset(phone.Entries{Entries: []flow.Entry{
		{Seq: 1, Kind: flow.EntryUser, Text: "hi"},
		{Seq: 2, Kind: flow.EntryAssistant, Text: "literal **stars"},
	}})
	var ops op.Ops
	gtx := C{Ops: &ops, Now: time.Unix(1e9, 0), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(390, 600))}
	// Tab transitions to working before the next prompt arrives: prior reply must not heal.
	c.log(gtx, th, chatEnv{Open: true, Online: true, Tab: remote.Tab{Item: remote.Item{Pane: "p1", State: "working"}}})
	if r := c.row(2); r.live {
		t.Fatal("completed reply from previous turn was marked live/healed")
	}
	// An assistant entry actively arriving via add while busy IS healed.
	c.add(phone.Entries{Entries: []flow.Entry{
		{Seq: 3, Kind: flow.EntryUser, Text: "next"},
		{Seq: 4, Kind: flow.EntryAssistant, Text: "streaming **bold"},
	}})
	ops.Reset()
	c.log(gtx, th, chatEnv{Open: true, Online: true, Tab: remote.Tab{Item: remote.Item{Pane: "p1", State: "working"}}})
	if r := c.row(4); !r.live {
		t.Fatal("actively streaming assistant reply was not marked live/healed")
	}
}

func TestUpdateInstallSpinningStopsOnAndroidConfirm(t *testing.T) {
	th := Theme()
	now := time.Unix(1e9, 0)
	check := func(name string, setup func(*App), wantWake bool) {
		t.Helper()
		a := &App{th: th}
		setup(a)
		for _, surface := range []struct {
			label string
			draw  func(C) D
		}{
			{"updateLine", a.updateLine},
			{"updateSettings", a.updateSettings},
		} {
			var r input.Router
			var ops op.Ops
			gtx := C{Ops: &ops, Source: r.Source(), Now: now, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(390, 200))}
			surface.draw(gtx)
			r.Frame(&ops)
			_, woke := r.WakeupTime()
			if woke != wantWake {
				t.Errorf("%s (%s): wakeup=%v, want %v", name, surface.label, woke, wantWake)
			}
		}
	}
	check("confirm in Android stays idle", func(a *App) {
		a.updates.installing = true
		a.updates.installNote = "Confirm installation in Android."
	}, false)
	check("preparing spins", func(a *App) {
		a.updates.installing = true
		a.updates.installNote = "Preparing installation…"
	}, true)
	check("downloading spins", func(a *App) {
		a.updates.installing = true
		a.updates.installNote = "Downloading update…"
		a.updates.downloadCancel = func() {}
	}, true)
}

func TestPairCodeRings(t *testing.T) {
	for _, tc := range []struct {
		name               string
		addr, code, note   string
		wantAddr, wantCode bool
	}{
		{"no error", "https://box.lan", "ABCD", "", false, false},
		{"both empty", "", "", "Paste the link pitwall remote pair prints, or the address and the code", true, true},
		{"addr empty", "", "ABCD", "Paste the link pitwall remote pair prints, or the address and the code", true, false},
		{"code empty", "https://box.lan", "", "Paste the link pitwall remote pair prints, or the address and the code", false, true},
		{"wrong code", "https://box.lan", "ABCD", "That code was wrong, used or expired. Run pitwall remote pair again for a new one", false, true},
		{"bad url", "ftp://box.lan", "ABCD", "That is not an http or https address", true, false},
		{"conn refused", "https://box.lan", "ABCD", "Nothing answers there: is pitwall's phone page on?", true, false},
		{"dns error", "https://box.lan", "ABCD", "Cannot find box.lan on the network", true, false},
		{"timeout", "https://box.lan", "ABCD", "The computer did not answer in time", true, false},
		{"unreachable", "https://box.lan", "ABCD", "The network cannot reach the computer", true, false},
		{"dropped", "https://box.lan", "ABCD", "The connection dropped", true, false},
	} {
		gotAddr, gotCode := pairCodeRings(tc.addr, tc.code, tc.note)
		if gotAddr != tc.wantAddr || gotCode != tc.wantCode {
			t.Errorf("%s: pairCodeRings = (%v, %v), want (%v, %v)", tc.name, gotAddr, gotCode, tc.wantAddr, tc.wantCode)
		}
	}
}

// TestStreamingReplyKeepsFolds: a <details> the user opened in a live
// reply stays open as the next tokens arrive.
func TestStreamingReplyKeepsFolds(t *testing.T) {
	th := Theme()
	c := newChat("p1")
	r := c.row(1)
	var rt input.Router
	var ops op.Ops
	gtx := C{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Constraints{Max: image.Pt(390, 2000)}, Source: rt.Source()}
	src := "<details>\n<summary>Plan</summary>\n\nstep one\n\n</details>\n\nWorking"
	frame := func(src string) {
		ops.Reset()
		c.replyAt(gtx, th, r, src, replySize, true)
		rt.Frame(&ops)
	}
	frame(src)
	rt.Queue(
		pointer.Event{Kind: pointer.Press, Source: pointer.Touch, Buttons: pointer.ButtonPrimary, Position: f32.Pt(20, 8)},
		pointer.Event{Kind: pointer.Release, Source: pointer.Touch, Buttons: pointer.ButtonPrimary, Position: f32.Pt(20, 8)},
	)
	frame(src)
	if !r.doc.Shown(1) {
		t.Fatal("setup: a tap on the summary did not open the fold")
	}
	frame(src + " on it")
	if !r.doc.Shown(1) {
		t.Error("the open fold snapped shut when the reply grew")
	}
}
