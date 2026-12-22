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
	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/forge"
	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

// fleetDaemon has a parent tab "p" with pane "pa" and its worker "w",
// pane "wa", on the small lane since start, both with Claude Code at its
// prompt. s is what Options.Fleet returns.
func fleetDaemon(t *testing.T, start time.Time, s *config.Settings, edit ...func(*Options)) (*Daemon, *fakes) {
	t.Helper()
	tab := func(id, pane string) []model.Tab {
		return []model.Tab{{ID: id + "t", Layout: &layout.Node{Pane: pane}}}
	}
	f := &fakes{statsCalls: map[string]int{}}
	f.saved = model.State{
		Sessions: []model.Session{{ID: "s", Name: "work"}},
		Workspaces: []model.Workspace{
			{ID: "p", SessionID: "s", Name: "orchestrator", Tabs: tab("p", "pa"), ActiveTab: "pt"},
			{ID: "w", SessionID: "s", Name: "fix-login", NameSet: true, Branch: "fix-login", Path: "/r", Parent: "p", Tabs: tab("w", "wa"), ActiveTab: "wt",
				Lane: model.Lane{Name: "small", Start: start}},
		},
		Panes: []model.Pane{{ID: "pa", WorkspaceID: "p"}, {ID: "wa", WorkspaceID: "w"}},
	}
	o := f.options()
	o.Derive = agent.Derive
	o.Fleet = func() config.Settings { return *s }
	for _, f := range edit {
		f(&o)
	}
	d, err := NewWith(o)
	if err != nil {
		t.Fatal(err)
	}
	claudeHook(t, d, "pa", `{"hook_event_name":"SessionStart","source":"startup"}`)
	claudeHook(t, d, "wa", `{"hook_event_name":"SessionStart","source":"startup"}`)
	return d, f
}

func fleetSettings() config.Settings {
	return config.Settings{Fleet: config.FleetSettings{On: true, Nudge: "Wrap up now.", Escalate: "parent", Lanes: []config.LaneSettings{
		{Name: "small", Preset: "Quick", Timebox: 30 * time.Minute},
		{Name: "normal", Timebox: time.Hour},
		{Name: "big", Timebox: 2 * time.Hour},
	}}}
}

func snapshot(d *Daemon) model.State {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.snapshot()
}

// TestFleetTimebox: a lane worker past its timebox with no pull request
// gets one nudge, its parent one line past twice the timebox, and an open
// pull request stops both.
func TestFleetTimebox(t *testing.T) {
	t0 := time.Now()
	s := fleetSettings()
	d, _ := fleetDaemon(t, t0, &s)
	enableFleetHistory(t, d)
	// Hold delivery so every note stays queued for inspection after checkFleet.
	d.sendMu.Lock()
	defer d.sendMu.Unlock()
	check := func(d *Daemon, now time.Time, worker, parent string) {
		t.Helper()
		d.checkFleet(now)
		d.mu.Lock()
		defer d.mu.Unlock()
		for pane, text := range map[string]string{"wa": worker, "pa": parent} {
			var want []letter
			if text != "" {
				want = []letter{{text: text}}
			}
			if got := d.mail.queue[pane]; !slices.EqualFunc(got, want, func(a, b letter) bool { return a.text == b.text }) {
				t.Fatalf("at %s, pane %s: queue %+v, want %+v", now.Sub(t0), pane, got, want)
			}
		}
	}

	check(d, t0.Add(10*time.Minute), "", "")
	check(d, t0.Add(31*time.Minute), s.Fleet.Nudge, "")
	check(d, t0.Add(40*time.Minute), s.Fleet.Nudge, "")
	parent := "pitwall: worker #2.1 fix-login on the small lane is past twice its 30m timebox with no pull request open."
	check(d, t0.Add(61*time.Minute), s.Fleet.Nudge, parent)
	check(d, t0.Add(90*time.Minute), s.Fleet.Nudge, parent)
	got := d.RecentFleetMessages("p")
	if len(got) != 2 || got[0].Excerpt != s.Fleet.Nudge || got[1].Excerpt != parent {
		t.Fatalf("timebox history = %+v", got)
	}
	expectFleetMessage(t, got[0], model.FleetNudge, model.FleetQueued, model.FleetPitwall, "wa")
	expectFleetMessage(t, got[1], model.FleetNudge, model.FleetQueued, model.FleetPitwall, "pa")
	if l := snapshot(d).Workspaces[1].Lane; !l.Nudged || !l.Told || !l.NudgedAt.Equal(t0.Add(31*time.Minute)) || !l.ToldAt.Equal(t0.Add(61*time.Minute)) {
		t.Fatalf("lane %+v: want Nudged and Told kept for a restart", l)
	}

	// With a pull request open, nothing goes to either.
	d2, _ := fleetDaemon(t, t0, &s)
	d2.sendMu.Lock()
	defer d2.sendMu.Unlock()
	d2.mu.Lock()
	d2.st.PRs["w"] = model.PR{Number: 3, State: model.PROpen}
	d2.mu.Unlock()
	check(d2, t0.Add(3*time.Hour), "", "")

	// Fleet mode off: nothing.
	s.Fleet.On = false
	d3, _ := fleetDaemon(t, t0, &s)
	d3.sendMu.Lock()
	defer d3.sendMu.Unlock()
	check(d3, t0.Add(3*time.Hour), "", "")
}

// TestFleetCarriedTimebox: a worker that brought its lane's timebox and
// nudge from another machine gets that nudge past that timebox with fleet
// mode off here, and fleet mode on here does not replace them. A lane
// worker without them still needs fleet mode on.
func TestFleetCarriedTimebox(t *testing.T) {
	t0 := time.Now()
	for _, on := range []bool{false, true} {
		s := fleetSettings()
		s.Fleet.On = on
		d, _ := fleetDaemon(t, t0, &s)
		d.sendMu.Lock()
		d.mu.Lock()
		d.st.Workspaces[1].Lane.Timebox, d.st.Workspaces[1].Lane.Nudge = 5*time.Minute, "Wrap up, from there."
		d.mu.Unlock()
		d.checkFleet(t0.Add(6 * time.Minute))
		d.mu.Lock()
		got := d.mail.queue["wa"]
		d.mu.Unlock()
		d.sendMu.Unlock()
		if len(got) != 1 || got[0].text != "Wrap up, from there." {
			t.Fatalf("fleet on %v: worker queue %+v, want the carried nudge", on, got)
		}
	}
	s := fleetSettings()
	s.Fleet.On = false
	d, _ := fleetDaemon(t, t0, &s)
	d.sendMu.Lock()
	defer d.sendMu.Unlock()
	d.checkFleet(t0.Add(3 * time.Hour))
	d.mu.Lock()
	defer d.mu.Unlock()
	if got := d.mail.queue["wa"]; len(got) != 0 {
		t.Fatalf("fleet off, no carried timebox: worker queue %+v", got)
	}
}

// Zero disables the source lane's timer even when this daemon's lane has one.
func TestFleetCarriedTimeboxDisabled(t *testing.T) {
	t0 := time.Now()
	s := fleetSettings()
	d, _ := fleetDaemon(t, t0, &s)
	d.sendMu.Lock()
	defer d.sendMu.Unlock()
	d.mu.Lock()
	d.st.Workspaces[1].Lane.Nudge = "Wrap up, from there."
	d.mu.Unlock()
	d.checkFleet(t0.Add(3 * time.Hour))
	d.mu.Lock()
	defer d.mu.Unlock()
	if l := d.st.Workspaces[1].Lane; l.Nudged || l.Told || len(d.mail.queue["wa"]) != 0 {
		t.Fatalf("disabled carried timer used this daemon's lane: %+v; queue %+v", l, d.mail.queue["wa"])
	}
}

// TestFleetEscalate: once auto_send_failures has sent a lane worker's
// failures twice and CI fails on a new head, escalate = "parent" tells its
// parent once, and "respawn" replaces its agent with the big lane's preset
// in the same tab, the contract and what went wrong as its brief.
func TestFleetEscalate(t *testing.T) {
	parallel(t)
	t0 := time.Now()
	failing := []model.Check{{Name: "test", State: model.CheckFail}}
	setup := func(s *config.Settings) (*Daemon, *fakes) {
		d, f := fleetDaemon(t, t0, s)
		enableFleetHistory(t, d)
		d.o.PR = func(context.Context, string) (*model.PR, error) {
			return &model.PR{Number: 7, State: model.PROpen, Checks: failing, Head: "h3"}, nil
		}
		d.o.AutoSendFailures = func() bool { return true }
		d.o.Head = func(context.Context, string) (string, error) { return "h3", nil }
		d.o.Failures = func(context.Context, string) ([]forge.FailedCheck, error) {
			return []forge.FailedCheck{{Name: "test", URL: "https://ci/1", Log: "boom"}}, nil
		}
		d.o.DiffStat = func(context.Context, string) (string, error) { return "login.go +4 -1", nil }
		d.mu.Lock()
		d.prs.sent[prKey("/r", "fix-login")] = []string{"h1", "h2"}
		d.mu.Unlock()
		return d, f
	}

	s := fleetSettings()
	d, f := setup(&s)
	d.pollPRs(context.Background(), t0)
	parent := f.paneNamed("pa")
	waitUntil(t, "the escalation's Enter", func() bool { return strings.HasSuffix(parent.got(), "\r") })
	if got := parent.got(); !strings.Contains(got, "fix-login: CI failed again on pull request #7 after pitwall sent it the failures twice (test).") {
		t.Fatalf("parent got %q", got)
	}
	waitUntil(t, "parent escalation delivered", func() bool {
		history := d.RecentFleetMessages("p")
		return len(history) == 1 && history[0].State == model.FleetDelivered
	})
	expectFleetMessage(t, d.RecentFleetMessages("p")[0], model.FleetEscalation, model.FleetDelivered, model.FleetPitwall, "pa")
	n := len(parent.got())
	// Hold delivery so a duplicate stays in the queue for inspection.
	func() {
		d.sendMu.Lock()
		defer d.sendMu.Unlock()
		d.pollPRs(context.Background(), t0.Add(time.Hour))
		d.mu.Lock()
		defer d.mu.Unlock()
		if got := parent.got(); len(got) != n || len(d.mail.queue["pa"]) != 0 {
			t.Fatalf("a second escalation: input %q, queue %+v", got, d.mail.queue["pa"])
		}
		if got := f.paneNamed("wa").got(); got != "" || len(d.mail.queue["wa"]) != 0 {
			t.Fatalf("a third send of the failures: input %q, queue %+v", got, d.mail.queue["wa"])
		}
	}()

	// The snapshot shows the worker's finished turn as PR open.
	claudeHook(t, d, "wa", `{"hook_event_name":"Stop","last_assistant_message":"ok"}`)
	if i := slices.IndexFunc(snapshot(d).Activities, func(a model.Activity) bool { return a.PaneID == "wa" }); i < 0 || snapshot(d).Activities[i].State != model.StatePROpen {
		t.Fatalf("snapshot activities %+v: want wa pr-open", snapshot(d).Activities)
	}

	contract := filepath.Join(t.TempDir(), "contract.md")
	os.WriteFile(contract, []byte("Commit on the branch.\n"), 0o644)
	s = fleetSettings()
	s.Fleet.Escalate, s.Fleet.Contract = "respawn", contract
	s.Fleet.Lanes[2].Preset = "Deep"
	hooked := "CLAUDE_CONFIG_DIR=" + hookedDir(t)
	s.Presets = []config.AgentPreset{{Name: "Deep", Agent: "claude", Args: []string{"--effort", "max"}, Env: []string{"A=1", hooked}, Guard: true}}
	d, f = setup(&s)
	d.sendMu.Lock()
	defer d.sendMu.Unlock()
	d.mu.Lock()
	d.st.Workspaces[1].Lane.Driver = "Quick"
	d.st.Workspaces[1].Lane.Model = "sonnet"
	d.keepPaneSettings("wa", d.panes["wa"], model.ProviderClaude, "Sonnet 5.5", "high")
	d.mu.Unlock()
	f.paneNamed("wa").draw("$ go test ./...", "FAIL login_test.go:12")
	d.pollPRs(context.Background(), t0)
	snap := snapshot(d)
	var panes []model.Pane
	for _, p := range snap.Panes {
		if p.WorkspaceID == "w" {
			panes = append(panes, p)
		}
	}
	if len(panes) != 1 || panes[0].ID == "wa" {
		t.Fatalf("worker tab's panes %+v: want one new pane", panes)
	}
	escalated := d.RecentFleetMessages("p")
	if len(escalated) != 1 {
		t.Fatalf("respawn history = %+v", escalated)
	}
	expectFleetMessage(t, escalated[0], model.FleetEscalation, model.FleetDelivered, model.FleetPitwall, panes[0].ID)
	cmd := panes[0].Cmd
	if len(cmd) != 4 || cmd[0] != "claude" || cmd[1] != "--effort" {
		t.Fatalf("respawned %q", cmd)
	}
	brief := cmd[3]
	for _, w := range []string{"Commit on the branch.\n\nYou take over this branch", "pull request #7", "login.go +4 -1", "boom", "FAIL login_test.go:12"} {
		if !strings.Contains(brief, w) {
			t.Errorf("brief lacks %q:\n%s", w, brief)
		}
	}
	if !slices.Equal(panes[0].Env, []string{"A=1", hooked, "PITWALL_GUARD=1"}) {
		t.Errorf("env %q", panes[0].Env)
	}
	if l := snap.Workspaces[1].Lane; l.Name != "big" || !l.Escalated || !l.EscalatedAt.Equal(t0) ||
		l.Driver != "Deep" || l.Effort != "max" || l.PrevDriver != "Quick" || l.PrevModel != "Sonnet 5.5" ||
		l.RouteReason == "" || !l.OrigStart.Equal(t0) || !l.AttemptStart.After(t0) || l.Timebox != 2*time.Hour {
		t.Errorf("respawned lane: %+v", l)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if got := f.paneNamed("pa").got(); got != "" || len(d.mail.queue["pa"]) != 0 {
		t.Fatalf("the parent of a respawned worker: input %q, queue %+v", got, d.mail.queue["pa"])
	}
}

// TestFleetRespawnKeepsGuard: a worker started with --guard keeps the
// guard when the big lane's agent replaces it, though neither the preset
// nor guard_workers asks for it.
func TestFleetRespawnKeepsGuard(t *testing.T) {
	t0 := time.Now()
	s := fleetSettings()
	s.Fleet.Escalate = "respawn"
	s.Fleet.Lanes[2].Preset = "Deep"
	hooked := "CLAUDE_CONFIG_DIR=" + hookedDir(t)
	s.Presets = []config.AgentPreset{{Name: "Deep", Agent: "claude", Env: []string{hooked}}}
	d, _ := fleetDaemon(t, t0, &s)
	d.o.PR = func(context.Context, string) (*model.PR, error) {
		return &model.PR{Number: 7, State: model.PROpen, Checks: []model.Check{{Name: "test", State: model.CheckFail}}, Head: "h3"}, nil
	}
	d.o.AutoSendFailures = func() bool { return true }
	d.o.Head = func(context.Context, string) (string, error) { return "h3", nil }
	d.o.Failures = func(context.Context, string) ([]forge.FailedCheck, error) {
		return []forge.FailedCheck{{Name: "test", URL: "https://ci/1", Log: "boom"}}, nil
	}
	d.mu.Lock()
	d.prs.sent[prKey("/r", "fix-login")] = []string{"h1", "h2"}
	d.st.Panes[slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == "wa" })].Env = []string{"PITWALL_GUARD=1"}
	d.mu.Unlock()
	d.sendMu.Lock()
	defer d.sendMu.Unlock()
	d.pollPRs(context.Background(), t0)
	for _, p := range snapshot(d).Panes {
		if p.WorkspaceID == "w" && p.ID != "wa" {
			if !slices.Equal(p.Env, []string{hooked, "PITWALL_GUARD=1"}) {
				t.Fatalf("respawned with env %q", p.Env)
			}
			return
		}
	}
	t.Fatal("no respawned pane")
}

func TestAskStatusQueuesPrompt(t *testing.T) {
	s := fleetSettings()
	d, _ := fleetDaemon(t, time.Now(), &s)
	// Mark the worker busy so the queued letter stays in d.mail.queue for inspection.
	d.mu.Lock()
	d.st.Activities = append(d.st.Activities, model.Activity{
		PaneID: "wa", WorkspaceID: "w", Provider: model.ProviderClaude, State: model.StateWorking, UpdatedAt: time.Now(),
	})
	d.mu.Unlock()

	if err := d.handle(t.Context(), proto.AskStatus{Workspace: "w"}); err != nil {
		t.Fatalf("AskStatus by workspace: %v", err)
	}
	d.mu.Lock()
	q := slices.Clone(d.mail.queue["wa"])
	d.mail.queue["wa"] = nil
	d.mu.Unlock()
	if len(q) != 1 || q[0].text != proto.AskStatusPrompt {
		t.Fatalf("queue after AskStatus(workspace) = %+v, want 1 letter %q", q, proto.AskStatusPrompt)
	}

	if err := d.handle(t.Context(), proto.AskStatus{Workspace: "w", Pane: "wa"}); err != nil {
		t.Fatalf("AskStatus by pane: %v", err)
	}
	d.mu.Lock()
	q = slices.Clone(d.mail.queue["wa"])
	d.mail.queue["wa"] = nil
	d.mu.Unlock()
	if len(q) != 1 || q[0].text != proto.AskStatusPrompt {
		t.Fatalf("queue after AskStatus(pane) = %+v, want 1 letter %q", q, proto.AskStatusPrompt)
	}

	if err := d.handle(t.Context(), proto.AskStatus{Workspace: "missing"}); err == nil {
		t.Fatal("AskStatus accepted missing workspace")
	}
	if err := d.handle(t.Context(), proto.AskStatus{Workspace: "w", Pane: "pa"}); err == nil {
		t.Fatal("AskStatus accepted pane belonging to another workspace")
	}
}
