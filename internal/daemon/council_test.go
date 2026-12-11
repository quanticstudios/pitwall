package daemon

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

// A council starts its seats read only in panes no layout shows, sits out
// a seat that cannot start, sends round 2 when every answer is in, has the
// chair write the verdict and queues it for the tab's agent; Stop closes
// the seats' panes.
func TestCouncil(t *testing.T) {
	bin := t.TempDir()
	claude := filepath.Join(bin, "claude")
	if runtime.GOOS == "windows" {
		claude += ".exe"
	}
	if err := os.WriteFile(claude, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	s := config.Settings{
		Presets: []config.AgentPreset{
			{Name: "Fable", Agent: claude, Args: []string{"--model", "claude-fable-5-2"}},
			{Name: "Opus", Agent: claude},
			{Name: "Astra", Agent: filepath.Join(bin, "codex")},
		},
		Council: config.CouncilSettings{Seats: []string{"Fable", "Opus", "Astra"}, Chair: "Fable", Rounds: 2, SendVerdict: true},
	}
	d, f := talkDaemonWith(t, func(o *Options) { o.Fleet = func() config.Settings { return s } })
	state := t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	ctx := context.Background()
	start := func() error {
		return d.startCouncil(ctx, proto.CouncilStart{Pane: "a", Question: "Postgres or Redis?", Context: model.CouncilContext{Diff: true}})
	}
	if err := start(); err == nil || !strings.Contains(err.Error(), "runs no agent") {
		t.Fatalf("a runs nothing yet: %v", err)
	}
	claudeHook(t, d, "a", `{"hook_event_name":"SessionStart","source":"startup"}`)
	d.mu.Lock()
	d.convening = map[string]bool{"w": true} // another start between its two locks
	d.mu.Unlock()
	if err := start(); err == nil || !strings.Contains(err.Error(), "sits on this tab already") {
		t.Fatalf("a start while another convenes: %v", err)
	}
	d.mu.Lock()
	delete(d.convening, "w")
	d.mu.Unlock()
	if err := start(); err != nil {
		t.Fatal(err)
	}
	if err := start(); err == nil || !strings.Contains(err.Error(), "sits on this tab already") {
		t.Fatalf("a second council: %v", err)
	}
	council := func() model.Council {
		d.mu.Lock()
		defer d.mu.Unlock()
		return *d.st.Workspaces[0].Council.Clone()
	}
	c := council()
	if len(c.Seats) != 3 || c.Phase != model.CouncilAnswers || c.Seats[2].State != model.SeatSatOut || !strings.Contains(c.Seats[2].Reason, "codex is not installed") {
		t.Fatalf("council %+v", c)
	}
	if c.Seats[0].Model != "claude-fable-5-2" || c.Seats[0].Provider != model.ProviderClaude {
		t.Errorf("seat %+v", c.Seats[0])
	}
	fable, opus := c.Seats[0].Pane, c.Seats[1].Pane
	d.mu.Lock()
	inLayout := layout.Panes(d.st.Workspaces[0].Tabs[0].Layout)
	var cmd []string
	for _, p := range d.st.Panes {
		if p.ID == fable {
			cmd = p.Cmd
		}
	}
	stored := d.storedState()
	count := d.st.PaneCount("w")
	d.mu.Unlock()
	if slices.Contains(inLayout, fable) || cmd == nil {
		t.Fatalf("seat %s: in layout %v, cmd %q", fable, inLayout, cmd)
	}
	brief := filepath.Join(state, "pitwall", "council", "a.md")
	if want := []string{claude, "--model", "claude-fable-5-2", "--permission-mode", "plan"}; !slices.Equal(cmd[:5], want) || !strings.Contains(cmd[5], brief) {
		t.Errorf("seat cmd %q", cmd)
	}
	if b, err := os.ReadFile(brief); err != nil || !strings.Contains(string(b), "Postgres or Redis?") || !strings.Contains(string(b), "git diff --merge-base") {
		t.Errorf("brief %q %v", b, err)
	}
	if slices.ContainsFunc(stored.Panes, func(p model.Pane) bool { return p.ID == fable || p.ID == opus }) {
		t.Error("the store keeps a seat's pane")
	}
	if count != 2 {
		t.Errorf("PaneCount counts seats: %d", count)
	}

	// Round 1 ends: each seat gets the round 2 file.
	seatPane := func(i int) *fakePane { return f.pane(2 + i) }
	claudeHook(t, d, fable, `{"hook_event_name":"Stop","last_assistant_message":"Row.\nPosition: Postgres row"}`)
	if c := council(); c.Phase != model.CouncilAnswers || c.Seats[0].State != model.SeatDone {
		t.Fatalf("one answer in: %+v", c)
	}
	claudeHook(t, d, opus, `{"hook_event_name":"Stop","last_assistant_message":"Stream.\nPosition: Redis stream"}`)
	if c := council(); c.Phase != model.CouncilRebuttals || c.Seats[1].Turns[0].Position != "Redis stream" {
		t.Fatalf("round 2: %+v", c)
	}
	round2 := filepath.Join(state, "pitwall", "council", "a.round2.md")
	for i := range 2 {
		if got := gotAfter(t, seatPane(i), 0, 40); !strings.Contains(got, "Round 2 of the council: read "+round2) {
			t.Errorf("seat %d got %q", i, got)
		}
	}
	if b, _ := os.ReadFile(round2); !strings.Contains(string(b), "## Opus\n\nStream.") {
		t.Errorf("round 2 file %q", b)
	}

	// Round 2 ends: the chair writes the verdict.
	n := len(seatPane(0).got())
	claudeHook(t, d, opus, `{"hook_event_name":"Stop","last_assistant_message":"Replying to: Fable\nMoved.\nPosition: Postgres row"}`)
	claudeHook(t, d, fable, `{"hook_event_name":"Stop","last_assistant_message":"Still row.\nPosition: Postgres row"}`)
	if c := council(); c.Phase != model.CouncilChairing || c.Seats[0].State != model.SeatWriting {
		t.Fatalf("chairing: %+v", c)
	}
	if got := gotAfter(t, seatPane(0), n, 30); !strings.Contains(got, "You chair the council") {
		t.Errorf("chair got %q", got)
	}
	d.mu.Lock()
	d.st.Workspaces[0].Council.Hold = true // as send_verdict = false
	d.mu.Unlock()
	claudeHook(t, d, fable, `{"hook_event_name":"Stop","last_assistant_message":"Agreed:\n- Keep the row.\nNext: write the worker."}`)
	c = council()
	if c.Phase != model.CouncilDone || c.Verdict == nil || c.Verdict.Next != "write the worker." || !c.SentAt.IsZero() {
		t.Fatalf("verdict: %+v", c)
	}
	n = len(f.pane(0).got())
	if err := d.sendCouncil(proto.CouncilSend{WorkspaceID: "w"}); err != nil {
		t.Fatal(err)
	}
	if got := gotAfter(t, f.pane(0), n, 80); !strings.Contains(got, "The council (Fable and Opus) agreed on 1 point and split on 0.") || !strings.Contains(got, "Next: write the worker.") {
		t.Errorf("a got %q", got)
	}
	if err := d.sendCouncil(proto.CouncilSend{WorkspaceID: "w"}); err == nil {
		t.Error("the verdict went twice")
	}

	// The next council on the tab closes the last one's seats.
	has := func(ids ...string) bool {
		d.mu.Lock()
		defer d.mu.Unlock()
		return slices.ContainsFunc(d.st.Panes, func(p model.Pane) bool { return slices.Contains(ids, p.ID) })
	}
	if err := start(); err != nil {
		t.Fatal(err)
	}
	c = council()
	if has(fable, opus) || c.Phase != model.CouncilAnswers {
		t.Fatalf("a new council: old seats left %v, phase %s", has(fable, opus), c.Phase)
	}
	fable, opus = c.Seats[0].Pane, c.Seats[1].Pane

	// A seat whose turn fails leaves the council; its pane stays to read.
	claudeHook(t, d, opus, `{"hook_event_name":"StopFailure","error":"server_error","last_assistant_message":"API Error: 500"}`)
	if c := council(); c.Seats[1].State != model.SeatFailed || !strings.Contains(c.Seats[1].Reason, "its turn failed: API Error: 500") || !has(opus) {
		t.Fatalf("failed turn: %+v", c.Seats[1])
	}
	claudeHook(t, d, fable, `{"hook_event_name":"Stop","last_assistant_message":"Position: row"}`)
	if c := council(); c.Phase != model.CouncilChairing {
		t.Fatalf("one seat left chairs: %s", c.Phase)
	}

	if err := d.stopCouncil(proto.CouncilStop{WorkspaceID: "w"}); err != nil {
		t.Fatal(err)
	}
	if c := council(); has(fable, opus) || c.Phase != model.CouncilStopped || c.Ended.IsZero() {
		t.Errorf("stopped: seats left %v, phase %s", has(fable, opus), c.Phase)
	} else {
		for _, seat := range c.Seats {
			if seat.Pane != "" {
				t.Errorf("stopped council kept seat %s pane ID %q", seat.Name, seat.Pane)
			}
		}
	}
}

// When the chair's pane exits while writing the verdict, the council ends with
// no verdict, keeps the completed rounds, records "Pane exited" on the chair,
// and does not promote another seat.
func TestCouncilChairExit(t *testing.T) {
	bin := t.TempDir()
	claude := filepath.Join(bin, "claude")
	if runtime.GOOS == "windows" {
		claude += ".exe"
	}
	if err := os.WriteFile(claude, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	s := config.Settings{
		Presets: []config.AgentPreset{
			{Name: "Fable", Agent: claude},
			{Name: "Opus", Agent: claude},
		},
		Council: config.CouncilSettings{Seats: []string{"Fable", "Opus"}, Chair: "Fable", Rounds: 1, SendVerdict: true},
	}
	d, f := talkDaemonWith(t, func(o *Options) { o.Fleet = func() config.Settings { return s } })
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	claudeHook(t, d, "a", `{"hook_event_name":"SessionStart","source":"startup"}`)
	if err := d.startCouncil(context.Background(), proto.CouncilStart{Pane: "a", Question: "Postgres or Redis?"}); err != nil {
		t.Fatal(err)
	}
	council := func() model.Council {
		d.mu.Lock()
		defer d.mu.Unlock()
		return *d.st.Workspaces[0].Council.Clone()
	}
	c := council()
	fable, opus := c.Seats[0].Pane, c.Seats[1].Pane
	claudeHook(t, d, fable, `{"hook_event_name":"Stop","last_assistant_message":"Row.\nPosition: Postgres row"}`)
	claudeHook(t, d, opus, `{"hook_event_name":"Stop","last_assistant_message":"Stream.\nPosition: Redis stream"}`)
	if c := council(); c.Phase != model.CouncilChairing || c.Chair != "Fable" {
		t.Fatalf("chairing: %+v", c)
	}
	opusBefore := len(f.pane(3).got())
	d.exited(fable, f.pane(2))
	c = council()
	if c.Phase != model.CouncilFailed || c.Verdict != nil || c.Ended.IsZero() {
		t.Fatalf("after chair exit: phase=%s verdict=%v ended=%v", c.Phase, c.Verdict, c.Ended)
	}
	if c.Chair != "Fable" || c.Seats[0].State != model.SeatFailed || c.Seats[0].FailCause != model.FailPaneExited || c.Seats[0].Reason != "Pane exited" {
		t.Fatalf("chair seat: chair=%q seat=%+v", c.Chair, c.Seats[0])
	}
	if c.Seats[1].State != model.SeatDone || len(c.Seats[1].Turns) != 1 {
		t.Fatalf("surviving seat should stay done without chairing: %+v", c.Seats[1])
	}
	if len(c.Seats[0].Turns) < 1 || c.Seats[0].Turns[0].Position != "Postgres row" || c.Seats[1].Turns[0].Position != "Redis stream" {
		t.Fatalf("completed round turns were not kept: %+v", c.Seats)
	}
	if got := f.pane(3).got()[opusBefore:]; strings.Contains(got, "You chair the council") {
		t.Errorf("surviving seat was promoted to chair: %q", got)
	}

	// Chair failing with an API error (even one mentioning "closed") also ends
	// the council with no verdict and records FailTurnError.
	if err := d.startCouncil(context.Background(), proto.CouncilStart{Pane: "a", Question: "Postgres or Redis?"}); err != nil {
		t.Fatal(err)
	}
	c = council()
	fable2, opus2 := c.Seats[0].Pane, c.Seats[1].Pane
	claudeHook(t, d, fable2, `{"hook_event_name":"Stop","last_assistant_message":"Row.\nPosition: Postgres row"}`)
	claudeHook(t, d, opus2, `{"hook_event_name":"Stop","last_assistant_message":"Stream.\nPosition: Redis stream"}`)
	opus2Before := len(f.pane(5).got())
	claudeHook(t, d, fable2, `{"hook_event_name":"StopFailure","error":"server_error","last_assistant_message":"connection closed"}`)
	c = council()
	if c.Phase != model.CouncilFailed || c.Verdict != nil || c.Ended.IsZero() {
		t.Fatalf("after chair API error: phase=%s verdict=%v ended=%v", c.Phase, c.Verdict, c.Ended)
	}
	if c.Seats[0].State != model.SeatFailed || c.Seats[0].FailCause != model.FailTurnError || !strings.Contains(c.Seats[0].Reason, "connection closed") {
		t.Fatalf("chair API error seat = %+v", c.Seats[0])
	}
	if got := f.pane(5).got()[opus2Before:]; strings.Contains(got, "You chair the council") {
		t.Errorf("surviving seat was promoted after chair API error: %q", got)
	}
}

// Under two seats that can start, a council does not start, and says why.
func TestCouncilRefused(t *testing.T) {
	s := config.Settings{
		Presets: []config.AgentPreset{{Name: "A", Agent: "/nowhere/claude"}, {Name: "B", Agent: "/nowhere/gemini"}},
		Council: config.CouncilSettings{Seats: []string{"A", "B"}, Rounds: 2},
	}
	d, _ := talkDaemonWith(t, func(o *Options) { o.Fleet = func() config.Settings { return s } })
	claudeHook(t, d, "a", `{"hook_event_name":"SessionStart","source":"startup"}`)
	err := d.startCouncil(context.Background(), proto.CouncilStart{Pane: "a", Question: "Q?"})
	if err == nil || !strings.Contains(err.Error(), "A: claude is not installed") || !strings.Contains(err.Error(), "B: pitwall has no read-only mode for gemini") {
		t.Fatalf("refusal %v", err)
	}

	// A seat at sit_out_at on its usage window sits out, with the reason.
	codex := filepath.Join(t.TempDir(), "codex")
	if runtime.GOOS == "windows" {
		codex += ".exe" // LookPath finds only a name with an executable extension
	}
	if err := os.WriteFile(codex, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	s.Presets[1] = config.AgentPreset{Name: "B", Agent: codex}
	s.Council.SitOutAt = 85
	d.o.Limits = func() []flow.Limit {
		return []flow.Limit{{Provider: model.ProviderCodex, Seen: time.Now(), Windows: []flow.Window{{Minutes: 10080, Used: 91, Resets: time.Now().Add(time.Hour)}}}}
	}
	if err := d.startCouncil(context.Background(), proto.CouncilStart{Pane: "a", Question: "Q?"}); err == nil || !strings.Contains(err.Error(), "B: Codex weekly at 91% (limit 85%)") {
		t.Fatalf("over its limit: %v", err)
	}
	s.Council.Seats = nil
	if err := d.startCouncil(context.Background(), proto.CouncilStart{Pane: "a", Question: "Q?"}); err == nil || !strings.Contains(err.Error(), "set two to five") {
		t.Fatalf("no seats: %v", err)
	}
}
