//go:build unix

package e2e_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/daemon"
	"github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/forge"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/store"
	"github.com/quanticstudios/pitwall/internal/timelog"
)

// fakeForge is one pull request the test moves through its states.
type fakeForge struct {
	mu  sync.Mutex
	dir string // the worker's checkout; other tabs have no pull request
	pr  *model.PR
}

func (f *fakeForge) set(dir string, pr model.PR) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dir, f.pr = dir, &pr
}

func (f *fakeForge) view(dir string) *model.PR {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.pr == nil || dir != f.dir {
		return nil
	}
	pr := *f.pr
	return &pr
}

// fakeAgents puts claude and codex scripts first on PATH. The scripts
// acknowledge a CI prompt after Return. Pitwall flattens the paste because
// the fake leaves bracketed paste off.
func fakeAgents(t *testing.T) string {
	t.Helper()
	bin := t.TempDir()
	acks := filepath.Join(t.TempDir(), "ci-acks")
	t.Setenv("PITWALL_TEST_CI_ACKS", acks)
	for _, name := range []string{"claude", "codex"} {
		script := "#!/bin/sh\nstty icanon icrnl -igncr -echo -echonl || exit 1\nprintf 'fake-" + name + " ready\\n'\n" + `
while IFS= read -r prompt; do
	case "$prompt" in
		*"FAIL h"*)
			head="${prompt#*"FAIL "}"
			head="${head%% *}"
			printf '%s\n' "$head" >> "$PITWALL_TEST_CI_ACKS"
			printf 'submitted %s\n' "$head"
			;;
	esac
done
`
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return acks
}

// lineConn speaks the JSON line protocol that scripts and the CLI use.
type lineConn struct {
	nc net.Conn
	br *bufio.Reader
}

func dialLines(t *testing.T) *lineConn {
	t.Helper()
	path, err := proto.SocketPath()
	if err != nil {
		t.Fatal(err)
	}
	nc, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { nc.Close() })
	nc.SetDeadline(time.Now().Add(time.Minute))
	c := &lineConn{nc, bufio.NewReader(nc)}
	if w := c.call(t, `{"type":"hello","protocol":1,"client":{"name":"e2e"}}`, "welcome"); w["protocol"] != 1.0 {
		t.Fatalf("welcome %v", w)
	}
	return c
}

// call sends req and returns the first frame of type want whose id is
// req's, or any frame of type want when req has no id.
func (c *lineConn) call(t *testing.T, req, want string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(req), &m); err != nil {
		t.Fatal(err)
	}
	if _, err := c.nc.Write([]byte(req + "\n")); err != nil {
		t.Fatal(err)
	}
	for {
		l, err := c.br.ReadBytes('\n')
		if err != nil {
			t.Fatalf("%s: %v", req, err)
		}
		var r map[string]any
		if err := json.Unmarshal(l, &r); err != nil {
			t.Fatalf("%s: %q: %v", req, l, err)
		}
		if r["type"] == want && (m["id"] == nil || r["id"] == m["id"]) {
			return r
		}
	}
}

func (c *lineConn) ok(t *testing.T, req string) map[string]any {
	t.Helper()
	r := c.call(t, req, "result")
	if r["ok"] != true {
		t.Fatalf("%s: %v", req, r)
	}
	d, _ := r["data"].(map[string]any)
	return d
}

// workerPane is the pane of tab id.
func workerPane(s model.State, id string) string {
	return s.Panes[slices.IndexFunc(s.Panes, func(p model.Pane) bool { return p.WorkspaceID == id })].ID
}

// TestFleetScenario runs one fleet task end to end against a temp daemon,
// fake agents and a fake forge: a plan with a queued follow-up, a launch
// that auto routing moves off a preset at its usage limit, a pull
// request, CI that fails three times, a respawn on the next preset, the
// merge and the recorded outcome.
func TestFleetScenario(t *testing.T) {
	isolate(t)
	t.Setenv("HOME", t.TempDir()) // the fake agents' launches touch no real config
	acks := fakeAgents(t)
	now := time.Now()
	settings := config.Settings{
		Fleet: config.FleetSettings{On: true, Routing: config.RoutingStatic, Escalate: "respawn", LimitFallbackAt: 85, Lanes: []config.LaneSettings{
			{Name: "small", Preset: "Sol", Fallbacks: []string{"Opus", "Deep"}, Timebox: 30 * time.Minute},
			{Name: "big", Preset: "Big", Timebox: 2 * time.Hour},
		}},
		Presets: []config.AgentPreset{
			{Name: "Sol", Agent: "codex", Args: []string{"--model", "sol"}},
			{Name: "Opus", Agent: "claude", Args: []string{"--model", "opus"}},
			{Name: "Deep", Agent: "claude", Args: []string{"--model", "opus", "--effort", "max"}},
			{Name: "Big", Agent: "codex", Args: []string{"--model", "sol", "-c", "model_reasoning_effort=high"}},
		},
	}
	f := &fakeForge{}
	o := daemon.Defaults()
	o.DevProxy.Enabled = false
	o.UpdateScreenPatterns = nil
	o.Fleet = func() config.Settings { return settings }
	o.Limits = func() []flow.Limit {
		return []flow.Limit{{Provider: model.ProviderCodex, Seen: now, Windows: []flow.Window{{Minutes: 300, Used: 85, Resets: now.Add(time.Hour)}}}}
	}
	o.PR = func(_ context.Context, dir string) (*model.PR, error) { return f.view(dir), nil }
	o.PRs = func(_ context.Context, dirs []string) map[string]forge.Result {
		out := map[string]forge.Result{}
		for _, dir := range dirs {
			out[dir] = forge.Result{PR: f.view(dir)}
		}
		return out
	}
	o.PRWait = func(time.Time, time.Duration) time.Duration { return 0 }
	o.PRInvalidate = nil
	o.PRTick = 50 * time.Millisecond
	o.GroupPR = func(context.Context, string, string) (*model.PR, error) { return nil, nil }
	o.AutoSendFailures = func() bool { return true }
	o.Head = func(_ context.Context, dir string) (string, error) {
		if pr := f.view(dir); pr != nil {
			return pr.Head, nil
		}
		return "", nil
	}
	o.Failures = func(_ context.Context, dir string) ([]forge.FailedCheck, error) {
		pr := f.view(dir)
		if pr == nil {
			return nil, nil
		}
		return []forge.FailedCheck{{Name: "test-" + pr.Head, Log: "FAIL " + pr.Head}}, nil
	}
	o.DiffStat = nil
	startDaemonWith(t, o)

	gui := connect(t, "gui")
	orch := newWorkspace(t, gui)
	orchPane := openPane(t, gui, orch.ID, []string{"sh"}).ID
	c := dialLines(t)

	// DEMO-2 declares passing checks on DEMO-1 as its wait condition.
	c.ok(t, fmt.Sprintf(`{"type":"fleetSet","id":"set","tab":"@%s","patch":{"Tasks":[`+
		`{"ID":"DEMO-1","Ticket":"DEMO-1","Title":"Fix login","Lane":"small"},`+
		`{"ID":"DEMO-2","Ticket":"DEMO-2","Title":"Add logout","Lane":"small","WaitsFor":[{"Task":"DEMO-1","Until":"ci"}]}]}}`, orch.ID))
	plan := waitState(t, gui, func(s model.State) bool { return len(s.Fleet[orch.ID].Tasks) == 2 }).Fleet[orch.ID]
	if !plan.Task("DEMO-1").Queued() || !plan.Task("DEMO-2").Queued() {
		t.Fatalf("plan before launch: %+v", plan)
	}

	// An explicit auto launch reads limits synchronously in a static fleet.
	repo := gitRepo(t)
	worker := c.ok(t, fmt.Sprintf(`{"type":"worktreeNew","id":"start","repo":%q,"name":"demo-1","parentPane":%q,"task":"DEMO-1","lane":"small","routing":"auto","ticket":"DEMO-1","title":"Fix login","cmd":["fix the login form"]}`, repo, orchPane))["tab"].(string)
	st := waitState(t, gui, func(s model.State) bool {
		return s.Workspace(worker) != nil && slices.ContainsFunc(s.Panes, func(p model.Pane) bool { return p.WorkspaceID == worker })
	})
	w := *st.Workspace(worker)
	if w.Lane.Driver != "Opus" || w.Lane.Route == nil || len(w.Lane.Route.Rejected) != 1 ||
		w.Lane.Route.Rejected[0].Preset != "Sol" || !strings.Contains(w.Lane.Route.Rejected[0].Reason, "85%") {
		t.Fatalf("auto routing: lane %+v, route %+v", w.Lane, w.Lane.Route)
	}
	if plan = st.Fleet[orch.ID]; plan.Task("DEMO-1").Workspace != worker || !plan.Task("DEMO-2").Queued() {
		t.Fatalf("plan after launch: %+v", plan)
	}
	g := fleet.SnapshotOf(st, orch.SessionID).Graph
	var followUp *fleet.Lane
	for _, l := range g.Lanes() {
		if l.ID == orch.ID+"/DEMO-2" {
			followUp = l
		}
	}
	if followUp == nil || !followUp.Queued || !slices.Equal(followUp.WaitsFor, []fleet.Wait{
		{Task: "DEMO-1", Ticket: "DEMO-1", Until: model.WaitCI},
	}) {
		t.Fatalf("follow-up in graph: %+v", followUp)
	}
	agentPane := workerPane(st, worker)
	gui.waitFor(t, timeout, frameContains(agentPane, "fake-claude ready"))
	hook := connect(t, "hook")
	claude := func(pane, payload string) {
		hook.send(t, proto.AgentEvent{Pane: pane, Provider: model.ProviderClaude, Payload: []byte(payload)})
	}
	claude(agentPane, `{"hook_event_name":"SessionStart","source":"startup"}`)
	claude(agentPane, stop)
	waitActivity(t, gui, agentPane, model.StateCompleted)

	// The worker opens a pull request; CI fails on two heads and pitwall
	// sends the agent each failure.
	pr := model.PR{Number: 7, State: model.PROpen, Head: "h1", Base: "main", Checks: []model.Check{{Name: "test", State: model.CheckPending}}}
	f.set(w.Path, pr)
	waitState(t, gui, func(s model.State) bool { return s.PRs[worker].Number == 7 })
	for _, head := range []string{"h1", "h2"} {
		pr.Head, pr.Checks = head, []model.Check{{Name: "test", State: model.CheckFail}}
		f.set(w.Path, pr)
		var screen string
		match := frameContains(agentPane, "submitted "+head)
		if !gui.waitUntil(timeout, func(msg any) bool {
			if f, ok := msg.(proto.Frame); ok && f.Pane == agentPane {
				screen = gridText(f.Grid)
			}
			return match(msg)
		}) {
			b, _ := os.ReadFile(o.FleetMessages)
			t.Fatalf("fake agent did not submit CI prompt for %s\n%s\njournal %s", head, screen, b)
		}
		claude(agentPane, `{"hook_event_name":"UserPromptSubmit"}`)
		claude(agentPane, stop)
	}

	// A third failing head escalates: Deep, next on the lane, replaces Opus.
	pr.Head = "h3"
	f.set(w.Path, pr)
	st = waitState(t, gui, func(s model.State) bool {
		w := s.Workspace(worker)
		return w != nil && w.Lane.Driver == "Deep"
	})
	w = *st.Workspace(worker)
	if w.Lane.PrevDriver != "Opus" || !w.Lane.Escalated || !strings.Contains(w.Lane.RouteReason, "Deep") ||
		w.Lane.Name != "small" || w.Lane.Timebox != 30*time.Minute || st.PRs[worker].Head != "h3" ||
		slices.ContainsFunc(st.Panes, func(p model.Pane) bool { return p.ID == agentPane }) {
		t.Fatalf("after escalation: lane %+v", w.Lane)
	}
	respawned := workerPane(st, worker)
	gui.waitFor(t, timeout, frameContains(respawned, "fake-claude ready"))

	if got, err := os.ReadFile(acks); err != nil || string(got) != "h1\nh2\n" {
		t.Fatalf("submitted CI prompts: %q, %v", got, err)
	}
	gui.send(t, proto.FleetMessages{ID: 1, Workspace: worker})
	journal := gui.waitFor(t, timeout, func(msg any) bool {
		r, ok := msg.(proto.FleetMessagesResult)
		return ok && r.ID == 1
	}).(proto.FleetMessagesResult)
	deliveries := slices.DeleteFunc(journal.Messages, func(m model.FleetMessage) bool {
		return m.Kind != model.FleetCI || m.To.Pane != agentPane
	})
	if journal.Err != "" || len(deliveries) != 2 ||
		deliveries[0].State != model.FleetDelivered || deliveries[1].State != model.FleetDelivered {
		t.Fatalf("CI deliveries to original pane: %+v, journal error %q", deliveries, journal.Err)
	}

	// The new agent's fix passes and the pull request merges.
	pr.Head, pr.Checks = "h4", []model.Check{{Name: "test", State: model.CheckPass}}
	f.set(w.Path, pr)
	waitState(t, gui, func(s model.State) bool {
		p := s.PRs[worker]
		return p.Head == "h4" && p.State == model.PROpen && p.CI() == model.CheckPass
	})
	pr.State = model.PRMerged
	f.set(w.Path, pr)
	st = waitState(t, gui, func(s model.State) bool {
		_, task, ok := s.FleetTaskOf(worker)
		return ok && task.Outcome != nil && task.Outcome.Result == model.PRMerged
	})
	_, task, _ := st.FleetTaskOf(worker)
	out := task.Outcome
	if out.FirstPR.IsZero() || !out.Escalated || out.Respawns != 1 || !slices.Equal(out.Drivers, []string{"Opus", "Deep"}) ||
		!slices.Equal(out.FailingHeads, []string{"h1", "h2", "h3"}) {
		t.Fatalf("outcome: %+v", out)
	}

	// timing.jsonl keeps the outcome for Settings, Fleet.
	path := filepath.Join(filepath.Dir(store.Path()), "timing.jsonl")
	for deadline := time.Now().Add(timeout); ; time.Sleep(20 * time.Millisecond) {
		events, err := timelog.Read(path, now)
		if err == nil && slices.ContainsFunc(events, func(e timelog.Event) bool {
			return e.Kind == timelog.Merged && e.Task == "DEMO-1" && e.Tab == worker &&
				e.Preset == "Deep" && e.PR == 7 && !e.FirstTry
		}) {
			thirdFailure := slices.IndexFunc(events, func(e timelog.Event) bool {
				return e.Tab == worker && e.Kind == timelog.Checks && e.Head == "h3" && e.CI == "fail"
			})
			respawn := slices.IndexFunc(events, func(e timelog.Event) bool {
				return e.Tab == worker && e.Kind == timelog.Respawn && e.Preset == "Deep"
			})
			if thirdFailure < 0 || respawn <= thirdFailure {
				t.Fatalf("third failing head at %d, respawn at %d", thirdFailure, respawn)
			}
			break
		}
		if time.Now().After(deadline) {
			b, _ := os.ReadFile(path)
			t.Fatalf("timing log lacks the task's Deep merge: %v\n%s", err, b)
		}
	}
	sum, err := timelog.ReadFleetOutcomes(path, repo, time.Now())
	if err != nil || len(sum.Presets) != 2 {
		t.Fatalf("timing outcomes: %+v, %v", sum, err)
	}
	opus, deep := sum.Presets[1], sum.Presets[0]
	if opus.Preset != "Opus" || opus.FirstPRs != 1 || opus.Respawns != 1 || opus.CIBounces != 3 || deep.Preset != "Deep" || deep.FirstTryMerges != 0 {
		t.Fatalf("timing outcomes: %+v", sum.Presets)
	}
}
