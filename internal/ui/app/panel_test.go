package app

import (
	"context"
	"errors"
	"image"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/io/key"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/config"
	graph "github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/ui/panel"
)

// TestPanelWidth: the panel takes its full width when the panes keep
// theirs, shrinks to its minimum, then hides.
func TestPanelWidth(t *testing.T) {
	for _, c := range []struct{ avail, want int }{
		{1200, 432}, // room to spare
		{760, 400},  // shrinks so the panes keep 360
		{680, 320},  // at its minimum
		{679, 0},    // hidden
		{0, 0},
	} {
		if got := panelWidth(c.avail, 432, 320, 360); got != c.want {
			t.Errorf("panelWidth(%d) = %d, want %d", c.avail, got, c.want)
		}
	}
}

// TestPanelToggle: Ctrl+Shift+L opens and closes the panel in both presets
// and never reaches the pane, while Ctrl+L reaches it to clear the screen.
func TestPanelToggle(t *testing.T) {
	for _, b := range []*config.Bindings{aide, conventional} {
		now := time.Now() // stands still: on a slow machine the slide ended between key presses
		u, keys := keyWindowClock(t, b, func() time.Time { return now })
		fb := u.b.(*FakeBackend)
		fb.mu.Lock()
		fb.st.Panes[0].Provider = model.ProviderClaude
		fb.st.Panes[0].Transcript = "/t/1.jsonl"
		fb.mu.Unlock()
		if got := keys(press("L", key.ModCtrl|key.ModShift)); got != "" || !u.nav.panelOpen() {
			t.Fatalf("%s: Ctrl+Shift+L: open %v, pane got %q", b.Preset, u.nav.panelOpen(), got)
		}
		if got := keys(press("L", key.ModCtrl|key.ModShift)); got != "" || u.nav.panelOpen() {
			t.Fatalf("%s: second Ctrl+Shift+L: open %v, pane got %q", b.Preset, u.nav.panelOpen(), got)
		}
		if got := keys(press("L", key.ModCtrl)); got != "\x0c" || u.nav.panelOpen() {
			t.Fatalf("%s: Ctrl+L: open %v, pane got %q, want the clear-screen byte", b.Preset, u.nav.panelOpen(), got)
		}
		u.panel.mu.Lock()
		sliding := u.panel.watching != ""
		u.panel.mu.Unlock()
		if !sliding {
			t.Fatalf("%s: the panel stopped before it slid out", b.Preset)
		}
		var ops op.Ops // a frame once the slide is over
		u.layout(gl.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: gl.Exact(image.Pt(1280, 800)), Now: u.panelAt.Add(time.Second)})
		u.panel.mu.Lock()
		watching := u.panel.watching
		u.panel.mu.Unlock()
		if watching != "" {
			t.Fatalf("%s: closing the panel left the watch on %q", b.Preset, watching)
		}
	}
}

// TestPanelFollow: Watch starts for a pane with a transcript, keeps
// running while nothing changes, restarts on a new transcript, drops a
// stale feed, and stops with the panel.
func TestPanelFollow(t *testing.T) {
	type watch struct {
		ctx     context.Context
		path    string
		changed func(flow.Feed)
	}
	var mu sync.Mutex
	var watches []watch
	oldW := watchFeed
	t.Cleanup(func() { watchFeed = oldW })
	watchFeed = func(ctx context.Context, _ model.Provider, path string, changed func(flow.Feed)) {
		mu.Lock()
		watches = append(watches, watch{ctx, path, changed})
		mu.Unlock()
	}
	started := func(n int) []watch {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
			mu.Lock()
			w := append([]watch(nil), watches...)
			mu.Unlock()
			if len(w) >= n {
				return w
			}
		}
		t.Fatalf("%d watches started, want %d", len(watches), n)
		return nil
	}
	invalidated := make(chan struct{}, 16)
	inv := func() { invalidated <- struct{}{} }

	var s sidePanel
	pane := &model.Pane{ID: "p1", Provider: model.ProviderClaude, Transcript: "/t/1.jsonl"}
	s.follow(&model.Pane{ID: "p1", Provider: model.ProviderClaude}, inv) // no transcript yet
	s.follow(pane, inv)
	s.follow(pane, inv)
	w := started(1)
	w[0].changed(flow.Feed{Turns: []flow.Turn{{Prompt: "one"}}})
	<-invalidated
	s.mu.Lock()
	got := s.feed
	s.mu.Unlock()
	if got == nil || got.Turns[0].Prompt != "one" {
		t.Fatalf("feed = %+v, want the first watch's", got)
	}

	pane2 := *pane
	pane2.Transcript = "/t/2.jsonl"
	s.follow(&pane2, inv)
	w = started(2)
	if w[0].ctx.Err() == nil || w[1].path != "/t/2.jsonl" {
		t.Fatalf("a new transcript left the old watch running or did not start one: %v, %q", w[0].ctx.Err(), w[1].path)
	}
	w[0].changed(flow.Feed{Turns: []flow.Turn{{Prompt: "stale"}}})
	s.mu.Lock()
	got = s.feed
	s.mu.Unlock()
	if got != nil {
		t.Fatalf("a stale watch's feed landed: %+v", got)
	}

	s.stop()
	if w[1].ctx.Err() == nil {
		t.Fatal("stop left the watch running")
	}
	if len(started(0)) != 2 {
		t.Fatal("follow restarted a watch for an unchanged transcript")
	}
}

// A hook can name the session file before the daemon sees the agent; the
// watch starts once the provider is known, not with an empty one.
func TestPanelWatchWaitsForProvider(t *testing.T) {
	var mu sync.Mutex
	var got []model.Provider
	oldW := watchFeed
	t.Cleanup(func() { watchFeed = oldW })
	watchFeed = func(_ context.Context, p model.Provider, _ string, _ func(flow.Feed)) {
		mu.Lock()
		got = append(got, p)
		mu.Unlock()
	}
	var s sidePanel
	defer s.stop()
	s.follow(&model.Pane{ID: "p1", Transcript: "/t/1.jsonl"}, func() {})
	s.follow(&model.Pane{ID: "p1", Provider: model.ProviderClaude, Transcript: "/t/1.jsonl"}, func() {})
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		mu.Lock()
		n := len(got)
		mu.Unlock()
		if n > 0 {
			break
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 || got[0] != model.ProviderClaude {
		t.Fatalf("watches started with providers %q, want one with claude", got)
	}
}

// TestSlide: a slide starts hidden or shown, eases out over 200ms, asks for
// frames until it ends, and a zero start means no slide.
func TestSlide(t *testing.T) {
	var u ui
	at := time.Now()
	for _, c := range []struct {
		after time.Duration
		open  bool
		want  float32
	}{
		{0, true, 0}, {0, false, 1},
		{100 * time.Millisecond, true, 0.875}, {100 * time.Millisecond, false, 0.125},
		{200 * time.Millisecond, true, 1}, {time.Second, false, 0},
	} {
		if got := u.slide(gl.Context{Ops: new(op.Ops), Now: at.Add(c.after)}, at, c.open); got != c.want {
			t.Errorf("slide after %v, open %v = %v, want %v", c.after, c.open, got, c.want)
		}
	}
	if got := u.slide(gl.Context{Ops: new(op.Ops), Now: at}, time.Time{}, false); got != 0 {
		t.Errorf("no slide, closed = %v, want 0", got)
	}
}

func TestCrewWorkersQueuedTasksAndManagedChat(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	queuedAt := now.Add(-9 * time.Minute)
	lead := model.Workspace{ID: "lead", SessionID: "s", Name: "lead"}
	chatWS := model.Workspace{
		ID: "w-chat", SessionID: "s", Name: "chat-worker", Parent: "lead", Chat: "c-1",
		Lane: model.Lane{Agent: "engineer", Model: "claude-sonnet-4-6", Effort: "medium", Start: now.Add(-15 * time.Minute)},
	}
	st := model.State{
		Sessions:   []model.Session{{ID: "s", Name: "work"}},
		Workspaces: []model.Workspace{lead, chatWS},
		Chats: []model.Chat{
			{ID: "c-1", WorkspaceID: "w-chat", Provider: model.ProviderClaude, Model: "claude-opus-4-6", Effort: "high"},
		},
		Fleet: map[string]model.FleetPlan{
			"lead": {
				Cast: map[string]string{"docs": "neon"},
				Tasks: []model.FleetTask{
					{
						ID:       "q1",
						Ticket:   "ENG-3910",
						Title:    "Write pairing docs",
						Stages:   []string{"docs"},
						WaitsFor: []model.FleetWait{{Task: "w-chat"}},
						QueuedAt: queuedAt,
					},
					{
						ID:       "q2",
						Ticket:   "ENG-3911",
						Title:    "Audit auth",
						Driver:   "Deep",
						QueuedAt: queuedAt,
					},
				},
			},
		},
	}

	u := &ui{
		b: NewFakeBackend(),
		cfg: config.Settings{
			Presets: []config.AgentPreset{
				{Name: "Deep", Agent: "claude", Args: []string{"--model", "opus", "--effort", "high"}},
			},
		},
	}
	got := u.crewWorkersAt(&st, lead, now)
	if len(got) != 3 {
		t.Fatalf("crewWorkersAt = %d workers, want 3 (active chat + 2 queued tasks): %+v", len(got), got)
	}
	byID := map[string]panel.Worker{}
	for _, w := range got {
		byID[w.ID] = w
	}

	cw, ok := byID["w-chat"]
	if !ok {
		t.Fatal("missing managed chat worker w-chat")
	}
	if cw.ChatID != "c-1" || cw.Provider != model.ProviderClaude || cw.Model != "claude-opus-4-6" || cw.Effort != "high" {
		t.Fatalf("managed chat worker = %+v, want live claude / claude-opus-4-6 / high over launch metadata", cw)
	}

	qw, ok := byID["lead/q1"]
	if !ok {
		t.Fatal("missing queued worker lead/q1")
	}
	if !qw.QueuedTask || qw.Ticket != "ENG-3910" || qw.Title != "Write pairing docs" || qw.Agent != "docs" || qw.Provider != model.ProviderAntigravity || qw.Model != "neon" || qw.Stage != graph.StageQueued || qw.WaitsFor != "w-chat" {
		t.Fatalf("queued worker projection = %+v", qw)
	}
	if qw.Face == nil || qw.Face.Name != "docs" {
		t.Fatalf("queued worker face = %+v, want docs face", qw.Face)
	}
	if !qw.StateSince.Equal(queuedAt) {
		t.Fatalf("queued worker StateSince = %v, want %v", qw.StateSince, queuedAt)
	}

	qDeep, ok := byID["lead/q2"]
	if !ok {
		t.Fatal("missing queued worker lead/q2")
	}
	if !qDeep.QueuedTask || qDeep.Driver != "Deep" || qDeep.Provider != model.ProviderClaude || qDeep.Model != "opus" || qDeep.Effort != "high" {
		t.Fatalf("queued Deep preset worker = %+v, want Deep / claude / opus / high", qDeep)
	}

	// Queue-only plan (no active worker tabs) still projects queued tasks.
	stQueueOnly := st
	stQueueOnly.Workspaces = []model.Workspace{lead}
	stQueueOnly.Chats = nil
	only := u.crewWorkersAt(&stQueueOnly, lead, now)
	if len(only) != 2 || !only[0].QueuedTask || only[0].ID != "lead/q1" {
		t.Fatalf("queue-only crewWorkersAt = %+v, want 2 queued workers", only)
	}
}

type failSendBackend struct {
	*FakeBackend
}

func (f *failSendBackend) Send(any) error { return errors.New("disconnected") }

func TestCrewAskStatusRouting(t *testing.T) {
	fb := NewFakeBackend()
	st := fb.State()
	u := &ui{b: fb}

	// Connected daemon at current protocol level routes to proto.AskStatus and records confirmation note.
	u.crewAction(&st, panel.CrewAction{Kind: panel.CrewAskStatus, WorkspaceID: "w-silent", PaneID: "p-silent"})
	if !slices.Contains(fb.Sent(), any(proto.AskStatus{Workspace: "w-silent", Pane: "p-silent"})) {
		t.Fatalf("CrewAskStatus did not send proto.AskStatus: %+v", fb.Sent())
	}
	if note, isErr := u.panel.view.SendFeedback("w-silent"); note != "Asked for status" || isErr {
		t.Fatalf("SendFeedback(connected) = (%q, %v), want (Asked for status, false)", note, isErr)
	}

	// Older daemon below AskStatusLevel sends nothing and records an error note.
	u.b = &levelBackend{FakeBackend: fb, level: proto.AskStatusLevel - 1}
	before := len(fb.Sent())
	u.crewAction(&st, panel.CrewAction{Kind: panel.CrewAskStatus, WorkspaceID: "w-old", PaneID: "p-old"})
	if len(fb.Sent()) != before {
		t.Fatalf("older daemon sent AskStatus: %d -> %d", before, len(fb.Sent()))
	}
	if note, isErr := u.panel.view.SendFeedback("w-old"); !isErr || !strings.Contains(note, "older pitwall") {
		t.Fatalf("SendFeedback(older daemon) = (%q, %v), want error mentioning older pitwall", note, isErr)
	}

	// Disconnected backend records an error note instead of claiming delivery.
	u.b = &failSendBackend{FakeBackend: fb}
	u.crewAction(&st, panel.CrewAction{Kind: panel.CrewAskStatus, WorkspaceID: "w-off", PaneID: "p-off"})
	if note, isErr := u.panel.view.SendFeedback("w-off"); !isErr || !strings.Contains(note, "Not connected") {
		t.Fatalf("SendFeedback(disconnected) = (%q, %v), want Not connected error", note, isErr)
	}
}
