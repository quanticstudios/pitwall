package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/guard"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/pane"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/web"
)

// fixDaemon is fleetDaemon with worker "w" on preset Quick in a real
// folder, asked to "Fix the login redirect." and finished with a report,
// under task DEMO-1 of the plan of "p".
func fixDaemon(t *testing.T, edit ...func(*Options)) (*Daemon, *fakes, *config.Settings) {
	t.Helper()
	t.Setenv("CLAUDE_CONFIG_DIR", hookedDir(t)) // a guarded agent starts only with them
	s := fleetSettings()
	s.Presets = []config.AgentPreset{
		{Name: "Quick", Agent: "claude", Args: []string{"--model", "sonnet"}},
		{Name: "Deep", Agent: "claude", Args: []string{"--model", "opus"}},
	}
	d, f := fleetDaemon(t, time.Now().Add(-time.Hour), &s, edit...)
	d.o.DiffStat = func(context.Context, string) (string, error) { return "login.go +3 -1", nil }
	d.o.Branch = func(context.Context, string) (string, bool) { return "fix-login", true } // w.Path is no repository
	must(t, d.setFleetPlan("p", model.FleetPlan{Tasks: []model.FleetTask{{ID: "DEMO-1", Ticket: "DEMO-1", Title: "Fix login", Workspace: "w"}}}))
	d.mu.Lock()
	w := d.workspace("w")
	w.Path = t.TempDir()
	w.Lane.Driver, w.Lane.Model, w.Lane.Timebox = "Quick", "sonnet", 30*time.Minute
	for i := range d.st.Panes {
		if d.st.Panes[i].ID == "wa" {
			d.st.Panes[i].Cmd = []string{"claude", "--model", "sonnet", "Fix the login redirect."}
			d.st.Panes[i].Env = []string{guard.Env + "=1", guard.SecretsEnv + "=1"}
			d.st.Panes[i].Held = true // as every tab opened with a command
		}
	}
	d.fleetAttempt(w, nil, time.Now().Add(-time.Hour))
	d.mu.Unlock()
	workerTurn(t, d, "wa", "Redirect fixed in login.go.\nDONE")
	return d, f, &s
}

// workerTurn is one finished turn of a Claude Code worker that ends in msg.
func workerTurn(t *testing.T, d *Daemon, pane, msg string) {
	t.Helper()
	sendStopHook(t, d, pane, model.ProviderClaude, msg)
}

// startedPane is the record of pane id, whose process runs.
func startedPane(t *testing.T, d *Daemon, id string) model.Pane {
	t.Helper()
	for _, p := range d.state().Panes {
		if p.ID == id && !p.Exited {
			return p
		}
	}
	t.Fatalf("no running pane %s", id)
	return model.Pane{}
}

func fix(t *testing.T, d *Daemon, m web.FleetFix) (tab, pane string) {
	t.Helper()
	tab, pane, err := d.fixFleet(t.Context(), m)
	if err != nil {
		t.Fatalf("fleet fix: %v", err)
	}
	return tab, pane
}

// inOrder reports the first of parts that text lacks after the one before.
func inOrder(t *testing.T, text string, parts ...string) {
	t.Helper()
	rest := text
	for _, p := range parts {
		_, after, ok := strings.Cut(rest, p)
		if !ok {
			t.Fatalf("%q is missing or out of order in:\n%s", p, text)
		}
		rest = after
	}
}

// TestFleetFixOpenTab: a fix round replaces the finished agent in its tab,
// on its preset and guard, with every part of the prompt in order.
func TestFleetFixOpenTab(t *testing.T) {
	d, f, _ := fixDaemon(t)
	tab, id := fix(t, d, web.FleetFix{Target: "DEMO-1", From: "pa", Review: "1. The query string is lost.", Rejected: []string{"a cookie\nfor the target"}})
	st := snapshot(d)
	if tab != "w" || slices.ContainsFunc(st.Panes, func(p model.Pane) bool { return p.ID == "wa" }) || st.Workspace("w").Tabs[0].Layout.Pane != id {
		t.Fatalf("tab %q pane %q, layout %+v", tab, id, st.Workspace("w").Tabs[0].Layout)
	}
	cmd := f.lastCmd()
	if !slices.Equal(cmd[:3], []string{"claude", "--model", "sonnet"}) || !slices.ContainsFunc(startedPane(t, d, id).Env, guard.EnvOn) {
		t.Fatalf("command %q, env %q", cmd[:3], startedPane(t, d, id).Env)
	}
	inOrder(t, cmd[len(cmd)-1],
		"fix round 1",
		"Original task", "Fix the login redirect.",
		"last report", "Redirect fixed in login.go.",
		"Review", "1. The query string is lost.",
		"changes against the default branch", "login.go +3 -1",
		"Rejected approaches", "- a cookie for the target\n",
		"What to do", "Fix the findings", "you reject and why", "push")
	if r := d.read(proto.Read{Pane: "wa"}); !strings.Contains(r.Text, "Redirect fixed") {
		t.Fatalf("the replaced agent's reply: %+v", r)
	}

	l := st.Workspace("w").Lane
	if l.Name != "small" || l.Driver != "Quick" || l.Timebox != 30*time.Minute || time.Since(l.AttemptStart) > time.Minute || l.Escalated ||
		!strings.Contains(l.RouteReason, "Fix round 1") {
		t.Fatalf("lane %+v", l)
	}
	out := st.Fleet["p"].Tasks[0].Outcome
	if out.Fixes != 1 || out.Respawns != 0 || !slices.Equal(out.Drivers, []string{"Quick", "Quick"}) || out.Task != "Fix the login redirect." {
		t.Fatalf("outcome %+v", out)
	}
}

// TestFleetFixCarriesRejected: a later round keeps the earlier rounds'
// rejected approaches and the first task, and repeats neither.
func TestFleetFixCarriesRejected(t *testing.T) {
	d, f, _ := fixDaemon(t)
	_, id := fix(t, d, web.FleetFix{Target: "@wa", Review: "one", Rejected: []string{"a cookie", "a global"}})
	claudeHook(t, d, id, `{"hook_event_name":"SessionStart","source":"startup"}`)
	workerTurn(t, d, id, "Second report.\nDONE")
	_, _ = fix(t, d, web.FleetFix{Target: "DEMO-1", Review: "two", Rejected: []string{"a cookie", "a retry"}, Preset: "Deep"})
	cmd := f.lastCmd()
	prompt := cmd[len(cmd)-1]
	inOrder(t, prompt, "fix round 2", "Fix the login redirect.", "Second report.", "two", "Rejected approaches", "- a cookie\n- a global\n- a retry\n", "What to do")
	if strings.Count(prompt, "Fix the login redirect.") != 1 || strings.Contains(prompt, "Redirect fixed") || cmd[2] != "opus" {
		t.Fatalf("command %q", cmd)
	}
	st := snapshot(d)
	out := st.Fleet["p"].Tasks[0].Outcome
	if out.Fixes != 2 || !slices.Equal(out.Rejected, []string{"a cookie", "a global", "a retry"}) {
		t.Fatalf("outcome %+v", out)
	}
}

// TestFleetFixClosedTab: the worker's tab closed, so the round opens it
// again in its worktree and lane, with the same prompt.
func TestFleetFixClosedTab(t *testing.T) {
	for _, target := range []string{"DEMO-1", "@w", "@wa", "fix-login"} {
		t.Run(target, func(t *testing.T) {
			d, f, _ := fixDaemon(t)
			d.mu.Lock()
			dir := d.workspace("w").Path
			closeAll(d.removeWorkspace("w"))
			d.mu.Unlock()

			tab, id := fix(t, d, web.FleetFix{Target: target, From: "pa", Review: "The query string is lost.", Rejected: []string{"a cookie"}})
			st := snapshot(d)
			w := st.Workspace(tab)
			if w == nil || w.Path != dir || w.Parent != "p" || w.Lane.Name != "small" || w.Lane.Driver != "Quick" || w.Tabs[0].Layout.Pane != id || len(st.Closed) != 0 {
				t.Fatalf("reopened tab %+v, %d closed", w, len(st.Closed))
			}
			if got := startedPane(t, d, id); got.Cwd != dir || !slices.ContainsFunc(got.Env, guard.EnvOn) || !slices.ContainsFunc(got.Env, guard.SecretsOn) {
				t.Fatalf("started in %q with %q", got.Cwd, got.Env)
			}
			cmd := f.lastCmd()
			inOrder(t, cmd[len(cmd)-1], "Fix the login redirect.", "Redirect fixed in login.go.", "The query string is lost.", "login.go +3 -1", "- a cookie", "What to do")
			task := st.Fleet["p"].Tasks[0]
			if task.Workspace != tab || task.Outcome.Fixes != 1 || task.Outcome.Respawns != 0 || !slices.Equal(task.Outcome.Rejected, []string{"a cookie"}) {
				t.Fatalf("task %+v, outcome %+v", task, task.Outcome)
			}
			if r := d.read(proto.Read{Pane: "wa"}); !strings.Contains(r.Text, "Redirect fixed") {
				t.Fatalf("the closed agent's reply: %+v", r)
			}
		})
	}
}

// closeWorker closes tab w, as close_done_workers does.
func closeWorker(d *Daemon, id string) {
	d.mu.Lock()
	closing := d.removeWorkspace(id)
	d.mu.Unlock()
	closeAll(closing)
}

// fixPrompt is the first prompt of the agent that started last.
func fixPrompt(f *fakes) string {
	cmd := f.lastCmd()
	return cmd[len(cmd)-1]
}

// TestFleetFixProfile: the new agent runs on the worker's account profile,
// also when the worker's tab closed.
func TestFleetFixProfile(t *testing.T) {
	for _, closed := range []bool{false, true} {
		d, _, _ := fixDaemon(t)
		profile := []string{"CODEX_HOME=/acct/work", "PITWALL_PROFILE=work"}
		d.mu.Lock()
		d.workspace("w").Profile = "work"
		for i := range d.st.Panes {
			if d.st.Panes[i].ID == "wa" {
				d.st.Panes[i].Env = append(d.st.Panes[i].Env, profile...)
			}
		}
		d.mu.Unlock()
		if closed {
			closeWorker(d, "w")
		}
		_, id := fix(t, d, web.FleetFix{Target: "DEMO-1", Review: "r"})
		if got := profileVars(startedPane(t, d, id).Env); !slices.Equal(got, profile) {
			t.Errorf("closed %v: profile %q, want %q", closed, got, profile)
		}
	}
}

// TestFleetFixTaskUnknown: a worker that got its task by a message has no
// kept task, and no later round takes a hand-over brief for one, be it a
// fix round's or the fleet view's respawn's.
func TestFleetFixTaskUnknown(t *testing.T) {
	for _, first := range []string{"fix", "respawn"} {
		t.Run(first, func(t *testing.T) {
			d, f, _ := fixDaemon(t)
			d.clearFleetPlan("p")
			d.mu.Lock()
			d.workspace("w").Lane = model.Lane{}
			for i := range d.st.Panes {
				if d.st.Panes[i].ID == "wa" {
					d.st.Panes[i].Cmd = []string{"claude"}
				}
			}
			d.mu.Unlock()
			if first == "fix" {
				fix(t, d, web.FleetFix{Target: "@w", Review: "Finding one.", Preset: "Quick"})
			} else {
				must(t, d.respawnAs(t.Context(), proto.RespawnAs{Workspace: "w", Pane: "wa", Preset: "Quick"}))
			}
			st := snapshot(d)
			id := st.Workspace("w").Tabs[0].Layout.Pane
			claudeHook(t, d, id, `{"hook_event_name":"SessionStart","source":"startup"}`)
			workerTurn(t, d, id, "Second report.\nDONE")
			fix(t, d, web.FleetFix{Target: "@w", Review: "Finding two."})
			prompt := fixPrompt(f)
			inOrder(t, prompt, "Original task: pitwall did not keep its text", "Second report.", "Finding two.")
			if strings.Count(prompt, "You take over this branch") != 1 || strings.Contains(prompt, "Finding one.") {
				t.Fatalf("the prompt quotes an earlier one:\n%s", prompt)
			}
		})
	}
}

// TestFleetFixPlanGone: the rounds, the rejected approaches and the first
// task outlive a plan that dropped the task while the worker's tab was
// closed, also when the user opened that tab again before the next round.
func TestFleetFixPlanGone(t *testing.T) {
	for name, drop := range map[string]func(*Daemon) error{
		"cleared": func(d *Daemon) error { d.clearFleetPlan("p"); return nil },
		"removed": func(d *Daemon) error {
			return d.patchFleetPlan("p", model.FleetPatch{RemoveTasks: []string{"DEMO-1"}})
		},
	} {
		for _, reopen := range []bool{false, true} {
			t.Run(name, func(t *testing.T) {
				d, f, _ := fixDaemon(t)
				tab, id := fix(t, d, web.FleetFix{Target: "DEMO-1", Review: "Finding one.", Rejected: []string{"a cookie"}})
				claudeHook(t, d, id, `{"hook_event_name":"SessionStart","source":"startup"}`)
				workerTurn(t, d, id, "Second report.\nDONE")
				closeWorker(d, tab)
				must(t, drop(d))
				m := web.FleetFix{Target: "fix-login", Review: "Finding two."}
				if reopen {
					must(t, d.reopenTab(t.Context(), proto.ReopenTab{ID: snapshot(d).Closed[0].ID}))
					m.Preset, m.Force = "Quick", true
				}
				tab, _ = fix(t, d, m)
				prompt := fixPrompt(f)
				inOrder(t, prompt, "fix round 2", "<task>\nFix the login redirect.\n</task>", "Finding two.", "Rejected approaches", "- a cookie\n", "What to do")
				if strings.Contains(prompt, "Finding one.") {
					t.Fatalf("the prompt quotes the last round's:\n%s", prompt)
				}
				st := snapshot(d)
				if out := st.Workspace(tab).Lane.Outcome; out == nil || out.Fixes != 2 || !slices.Equal(out.Rejected, []string{"a cookie"}) {
					t.Fatalf("outcome %+v", out)
				}
			})
		}
	}
	// A task added again for the closed tab takes the outcome back.
	d, _, _ := fixDaemon(t)
	fix(t, d, web.FleetFix{Target: "DEMO-1", Review: "r"})
	closeWorker(d, "w")
	d.clearFleetPlan("p")
	must(t, d.setFleetPlan("p", model.FleetPlan{Tasks: []model.FleetTask{{ID: "DEMO-1", Workspace: "w"}}}))
	if out := snapshot(d).Fleet["p"].Tasks[0].Outcome; out == nil || out.Fixes != 1 {
		t.Fatalf("outcome of the task added again: %+v", out)
	}
}

// TestFleetFixClosedBranch: a closed worker whose worktree is on another
// branch now, or on none, is refused with both named, and nothing starts.
func TestFleetFixClosedBranch(t *testing.T) {
	for now, want := range map[string]string{"main": "main", "": "no branch"} {
		d, f, _ := fixDaemon(t)
		closeWorker(d, "w")
		d.o.Branch = func(context.Context, string) (string, bool) { return now, true }
		before, started := snapshot(d), len(f.panes)
		_, _, err := d.fixFleet(t.Context(), web.FleetFix{Target: "DEMO-1", Review: "r", Rejected: []string{"a cookie"}})
		if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "fix-login") {
			t.Fatalf("on %q: %v", now, err)
		}
		st := snapshot(d)
		if len(f.panes) != started || len(st.Closed) != 1 || len(st.Workspaces) != len(before.Workspaces) || st.Fleet["p"].Tasks[0].Outcome.Fixes != 0 {
			t.Fatalf("on %q: %d started, %d closed, %d tabs", now, len(f.panes)-started, len(st.Closed), len(st.Workspaces))
		}
	}
}

// TestFleetFixWindowsArgv: where the command line has a limit, the parts
// are cut, with marks, until the whole command fits; a small part stays
// whole, and a command that cannot fit starts nothing.
func TestFleetFixWindowsArgv(t *testing.T) {
	prev := argvLimit
	t.Cleanup(func() { argvLimit = prev })
	argvLimit = 32000
	d, f, _ := fixDaemon(t)
	d.mu.Lock()
	for i := range d.st.Panes {
		if d.st.Panes[i].ID == "wa" {
			d.st.Panes[i].Cmd[3] = "Task " + strings.Repeat(`say "word" `, 1000)
		}
	}
	d.replies["wa"] = "Report " + strings.Repeat("line of report\n", 750)
	d.mu.Unlock()
	fix(t, d, web.FleetFix{Target: "DEMO-1", Review: "Findings " + strings.Repeat(`C:\dir finding `, 850), Rejected: []string{"a cookie"}})
	if n := windowsArgv(f.lastCmd()); n > argvLimit || n < argvLimit*3/4 {
		t.Fatalf("command line of %d units, limit %d", n, argvLimit)
	}
	inOrder(t, fixPrompt(f), "Task say", "[pitwall cut ", "Report line", "Findings C:", "login.go +3 -1", "- a cookie\n", "What to do", "push")

	argvLimit = 200
	d, _, _ = fixDaemon(t)
	if _, _, err := d.fixFleet(t.Context(), web.FleetFix{Target: "DEMO-1", Review: "r"}); err == nil || !strings.Contains(err.Error(), "command line") || d.panes["wa"] == nil {
		t.Fatalf("a command that cannot fit: %v", err)
	}
}

// TestFleetFixExpired: a task whose closed tab has left the history says
// so, with the worktree when git still lists it.
func TestFleetFixExpired(t *testing.T) {
	repo := gitRepo(t)
	for _, branch := range []string{"login-page", "info/demo-1-login", "demo-12"} {
		gitIn(t, repo, "worktree", "add", "-b", branch, filepath.Join(filepath.Dir(repo), "tree-"+filepath.Base(branch)))
	}
	for branch, want := range map[string]string{
		"login-page": "tree-login-page:",
		"":           "tree-demo-1-login:", // by the ticket in the branch's name
		"no-tree":    "git worktree list",
	} {
		d, _, _ := fixDaemon(t)
		d.mu.Lock()
		d.workspace("p").Path = repo
		d.st.Fleet["p"].Tasks[0].Branch = branch
		d.mu.Unlock()
		closeWorker(d, "w")
		d.mu.Lock()
		d.st.Closed = nil
		d.mu.Unlock()
		_, _, err := d.fixFleet(t.Context(), web.FleetFix{Target: "demo-1", From: "pa", Review: "r"})
		if err == nil || !strings.Contains(err.Error(), "history") || !strings.Contains(err.Error(), want) || strings.Count(err.Error(), "tree-") > 1 {
			t.Errorf("branch %q: %v", branch, err)
		}
	}
}

// TestFleetFixHelper: an agent split beside the worker is never the one a
// round replaces, wherever it sits and whether the worker still runs.
func TestFleetFixHelper(t *testing.T) {
	split := func(t *testing.T, d *Daemon, beside string) string {
		t.Helper()
		id, err := d.openPaneEnv(proto.OpenPane{WorkspaceID: "w", Target: beside, Cmd: []string{"claude", "Look at the tests."}}, "", nil)
		must(t, err)
		claudeHook(t, d, id, `{"hook_event_name":"SessionStart","source":"startup"}`)
		workerTurn(t, d, id, "Helper report.")
		return id
	}
	exit := func(d *Daemon, pane string) {
		d.mu.Lock()
		defer d.mu.Unlock()
		for i := range d.st.Panes {
			if d.st.Panes[i].ID == pane {
				d.st.Panes[i].Exited = true
			}
		}
	}
	for name, setup := range map[string]func(d *Daemon){
		"worker runs":   func(*Daemon) {},
		"worker exited": func(d *Daemon) { exit(d, "wa") },
		"helper first": func(d *Daemon) {
			d.mu.Lock()
			defer d.mu.Unlock()
			slices.Reverse(d.workspace("w").Tabs[0].Layout.Children)
		},
	} {
		t.Run(name, func(t *testing.T) {
			d, f, _ := fixDaemon(t)
			helper := split(t, d, "wa")
			setup(d)
			_, id := fix(t, d, web.FleetFix{Target: "DEMO-1", Review: "r"})
			startedPane(t, d, helper)
			if strings.Contains(fixPrompt(f), "Helper report.") || slices.ContainsFunc(snapshot(d).Panes, func(p model.Pane) bool { return p.ID == "wa" }) {
				t.Fatalf("the worker was not the one replaced:\n%s", fixPrompt(f))
			}
			// The next round finds the replacement, not the helper either.
			claudeHook(t, d, id, `{"hook_event_name":"SessionStart","source":"startup"}`)
			workerTurn(t, d, id, "Second report.\nDONE")
			_, id = fix(t, d, web.FleetFix{Target: "DEMO-1", Review: "r"})
			startedPane(t, d, helper)
			inOrder(t, fixPrompt(f), "Second report.")
			// Nor does the closed tab's record take the helper, which is now
			// the older pane, for the worker.
			claudeHook(t, d, id, `{"hook_event_name":"SessionStart","source":"startup"}`)
			workerTurn(t, d, id, "Third report.\nDONE")
			closeWorker(d, "w")
			_, id = fix(t, d, web.FleetFix{Target: "DEMO-1", Review: "r"})
			inOrder(t, fixPrompt(f), "Third report.")
			if env := startedPane(t, d, id).Env; !slices.ContainsFunc(env, guard.EnvOn) {
				t.Fatalf("the reopened worker lost its guard: %q", env)
			}
		})
	}
	t.Run("worker gone", func(t *testing.T) {
		d, _, _ := fixDaemon(t)
		helper := split(t, d, "wa")
		must(t, d.handle(t.Context(), proto.ClosePane{Pane: "wa"}))
		_, _, err := d.fixFleet(t.Context(), web.FleetFix{Target: "DEMO-1", Review: "r", Force: true})
		if err == nil || !strings.Contains(err.Error(), "close the tab") {
			t.Fatalf("err %v", err)
		}
		startedPane(t, d, helper)
	})
}

// TestFleetFixReportSources: with no kept reply the last report comes from
// the stored session, and with neither the prompt says there is none.
func TestFleetFixReportSources(t *testing.T) {
	const sid = "0f8e2a60-0000-4000-8000-000000000001"
	for _, stored := range []bool{true, false} {
		d, f, _ := fixDaemon(t)
		home := os.Getenv("CLAUDE_CONFIG_DIR")
		d.mu.Lock()
		d.replies = nil
		for i := range d.st.Panes {
			if d.st.Panes[i].ID == "wa" {
				d.st.Panes[i].SessionID, d.st.Panes[i].Provider = sid, model.ProviderClaude
			}
		}
		d.mu.Unlock()
		want := "No report is kept"
		file := filepath.Join(home, "projects", "-r", sid+".jsonl")
		if stored {
			want = "Report from the transcript."
			must(t, os.MkdirAll(filepath.Dir(file), 0o755))
			must(t, os.WriteFile(file, []byte(`{"type":"user","uuid":"u1","sessionId":"`+sid+`","cwd":"/r","timestamp":"2026-11-18T10:00:00Z","message":{"role":"user","content":"go"}}
{"type":"assistant","uuid":"a1","timestamp":"2026-11-18T10:00:01Z","message":{"id":"m1","model":"claude-opus-5-5","content":[{"type":"text","text":"Report from the transcript."}]}}
`), 0o600))
		}
		fix(t, d, web.FleetFix{Target: "DEMO-1", Review: "r"})
		cmd := f.lastCmd()
		inOrder(t, cmd[len(cmd)-1], "last report", want, "Review")
	}
}

// TestFleetFixBounds: each part is cut to its size with a mark, and the
// whole prompt stays under Linux's 128 KiB for one argument.
func TestFleetFixBounds(t *testing.T) {
	d, f, _ := fixDaemon(t)
	big := strings.Repeat("é", 200<<10)
	d.mu.Lock()
	for i := range d.st.Panes {
		if d.st.Panes[i].ID == "wa" {
			d.st.Panes[i].Cmd[3] = "Task " + big
		}
	}
	d.replies["wa"] = "Report " + big
	d.mu.Unlock()
	d.o.DiffStat = func(context.Context, string) (string, error) { return "Stat " + big, nil }
	fix(t, d, web.FleetFix{Target: "DEMO-1", Review: "Findings " + big, Rejected: []string{big, "the newest"}})
	cmd := f.lastCmd()
	prompt := cmd[len(cmd)-1]
	if len(prompt) > 100<<10 || strings.Count(prompt, "[pitwall cut ") != 5 || !strings.Contains(prompt, "- the newest\n") || strings.ContainsRune(prompt, '\uFFFD') {
		t.Fatalf("prompt of %d bytes with %d marks", len(prompt), strings.Count(prompt, "[pitwall cut "))
	}
}

// TestFleetFixFailedStart: an agent that cannot start leaves the old one,
// or the closed tab, as it was, and saves no rejection.
func TestFleetFixFailedStart(t *testing.T) {
	fail := errors.New("no such program")
	for _, closed := range []bool{false, true} {
		d, _, _ := fixDaemon(t)
		if closed {
			d.mu.Lock()
			closeAll(d.removeWorkspace("w"))
			d.mu.Unlock()
		}
		d.o.StartPane = func(pane.Config) (Pane, error) { return nil, fail }
		if _, _, err := d.fixFleet(t.Context(), web.FleetFix{Target: "DEMO-1", Review: "r", Rejected: []string{"a cookie"}}); !errors.Is(err, fail) {
			t.Fatalf("closed %v: %v", closed, err)
		}
		st := snapshot(d)
		if out := st.Fleet["p"].Tasks[0].Outcome; out.Fixes != 0 || out.Rejected != nil {
			t.Fatalf("closed %v: outcome %+v", closed, out)
		}
		if closed {
			if len(st.Closed) != 1 || len(st.Workspaces) != 1 || st.Fleet["p"].Tasks[0].Workspace != "w" {
				t.Fatalf("closed tab lost: %d closed, %d tabs", len(st.Closed), len(st.Workspaces))
			}
		} else if d.panes["wa"] == nil || st.Workspace("w").Tabs[0].Layout.Pane != "wa" {
			t.Fatal("the old agent is gone")
		}
	}
}

// TestFleetFixMidTurn: a working agent, or one whose background task runs,
// is refused without Force.
func TestFleetFixMidTurn(t *testing.T) {
	for name, payload := range map[string]string{
		"working":    `{"hook_event_name":"UserPromptSubmit","session_id":"sess-wa","prompt":"more"}`,
		"permission": `{"hook_event_name":"PermissionRequest","session_id":"sess-wa","tool_name":"Bash","tool_input":{"command":"ls"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			d, _, _ := fixDaemon(t)
			claudeHook(t, d, "wa", payload)
			_, _, err := d.fixFleet(t.Context(), web.FleetFix{Target: "DEMO-1", Review: "r"})
			if err == nil || !strings.Contains(err.Error(), "--force") || d.panes["wa"] == nil {
				t.Fatalf("err %v", err)
			}
			fix(t, d, web.FleetFix{Target: "DEMO-1", Review: "r", Force: true})
		})
	}
	// A turn that starts while the prompt is prepared counts too.
	d, _, _ := fixDaemon(t)
	d.o.DiffStat = func(context.Context, string) (string, error) {
		claudeHook(t, d, "wa", `{"hook_event_name":"UserPromptSubmit","session_id":"sess-wa","prompt":"more"}`)
		return "", nil
	}
	if _, _, err := d.fixFleet(t.Context(), web.FleetFix{Target: "DEMO-1", Review: "r"}); err == nil || d.panes["wa"] == nil {
		t.Fatalf("a turn that started meanwhile: %v", err)
	}
}

// TestFleetFixPermission: only the owner's tab and the user's own shell may
// run a fix round, open tab or closed.
func TestFleetFixPermission(t *testing.T) {
	for _, closed := range []bool{false, true} {
		for _, tc := range []struct {
			from string
			ok   bool
		}{
			{"", true}, {"pa", true}, {"shell", true},
			{"sibling", false}, {"sibling-shell", false}, {"stranger", false}, {"gone", false}, {"wa", false},
		} {
			d, _, _ := fixDaemon(t)
			d.mu.Lock()
			add := func(id, parent string, prov model.Provider) {
				d.st.Workspaces = append(d.st.Workspaces, model.Workspace{ID: "t-" + id, SessionID: "s", Name: id, Parent: parent})
				d.st.Panes = append(d.st.Panes, model.Pane{ID: id, WorkspaceID: "t-" + id, Provider: prov})
			}
			add("shell", "", "")
			add("sibling", "p", model.ProviderClaude)
			add("sibling-shell", "p", "")
			add("stranger", "", model.ProviderClaude)
			if closed {
				closeAll(d.removeWorkspace("w"))
			}
			d.mu.Unlock()
			_, _, err := d.fixFleet(t.Context(), web.FleetFix{Target: "DEMO-1", From: tc.from, Review: "r"})
			if (err == nil) != tc.ok {
				t.Errorf("closed %v, from %q: %v", closed, tc.from, err)
			}
		}
	}
}

// TestFleetFixRefusals: requests with nothing to do, or nowhere to do it.
func TestFleetFixRefusals(t *testing.T) {
	for want, change := range map[string]func(*Daemon, *web.FleetFix){
		"the review is empty": func(_ *Daemon, m *web.FleetFix) { m.Review = " \n" },
		`no preset "Nope"`:    func(_ *Daemon, m *web.FleetFix) { m.Preset = "Nope" },
		"no worker":           func(_ *Daemon, m *web.FleetFix) { m.Target = "DEMO-9" },
		"not a fleet worker":  func(_ *Daemon, m *web.FleetFix) { m.Target = "@pa" },
		"pass --preset":       func(d *Daemon, _ *web.FleetFix) { d.o.Fleet = func() config.Settings { return fleetSettings() } },
		"several tasks match": func(d *Daemon, _ *web.FleetFix) {
			d.st.Workspaces = append(d.st.Workspaces, model.Workspace{ID: "w2", SessionID: "s", Parent: "q"})
			d.st.Fleet["q"] = model.FleetPlan{Tasks: []model.FleetTask{{ID: "DEMO-1", Ticket: "DEMO-1", Workspace: "w2"}}}
		},
		"sign-off": func(d *Daemon, _ *web.FleetFix) { d.workspace("w").Lane.SignOff = &model.StageSignOff{} },
		"is gone": func(d *Daemon, _ *web.FleetFix) {
			dir := d.workspace("w").Path
			closeAll(d.removeWorkspace("w"))
			if err := os.RemoveAll(dir); err != nil {
				panic(err)
			}
		},
	} {
		d, _, _ := fixDaemon(t)
		m := web.FleetFix{Target: "DEMO-1", Review: "r"}
		d.mu.Lock()
		change(d, &m)
		d.mu.Unlock()
		if _, _, err := d.fixFleet(t.Context(), m); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %q, got %v", want, err)
		}
	}
}

// TestFleetFixKeepsEscalation: a round gives the new agent its own two CI
// sends, and a third failure still escalates once per task.
func TestFleetFixKeepsEscalation(t *testing.T) {
	d, _, _ := fixDaemon(t)
	d.mu.Lock()
	w := d.workspace("w")
	key := prKey(d.st.LivePath(*w), w.Branch)
	d.prs.sent[key] = []string{"h1", "h2"}
	d.prs.red[key] = prRed{}
	d.mu.Unlock()
	fix(t, d, web.FleetFix{Target: "DEMO-1", Review: "r"})
	due := func(head string) int {
		d.mu.Lock()
		defer d.mu.Unlock()
		d.st.PRs["w"] = model.PR{Number: 7, State: model.PROpen, Head: head, Checks: []model.Check{{Name: "ci", State: model.CheckFail}}}
		return len(d.escalations(map[string]bool{key: true}, map[string]string{"w": key}, "respawn", time.Now()))
	}
	if n := due("h3"); n != 0 {
		t.Fatalf("the new agent escalated before its own sends: %d", n)
	}
	d.mu.Lock()
	d.prs.sent[key] = []string{"h3", "h4"}
	d.mu.Unlock()
	if n := due("h5"); n != 1 {
		t.Fatalf("escalations after two more sends: %d", n)
	}
	fix(t, d, web.FleetFix{Target: "DEMO-1", Review: "r", Force: true})
	d.mu.Lock()
	d.prs.sent[key] = []string{"h6", "h7"}
	d.mu.Unlock()
	if n := due("h8"); n != 0 {
		t.Fatalf("a task escalated twice: %d", n)
	}
}

// TestFleetFixNamedAgent: a round after a review stage goes back to the
// author's role, skills and preset, tells it to commit only, and still has
// the first task after both hand-offs.
func TestFleetFixNamedAgent(t *testing.T) {
	senv := setupStageSkills(t)
	s := stageSettings()
	d, f, repo := newStageDaemon(t, &s, map[string]bool{"claude": true, "codex": true, "agy": true}, senv)
	must(t, d.newWorkspace(t.Context(), proto.NewWorkspace{
		Root: repo, ParentPane: "po", Name: "demo-1", Agent: "engineer", FleetMeta: model.FleetMeta{Ticket: "DEMO-1"}, LaneBrief: "Fix the login redirect.",
	}))
	w, _ := workspaceByName(snapshot(d), "demo-1")
	author, first := w.Lane, f.lastCmd()
	prov := func(l model.Lane) model.Provider {
		p, _ := s.FindPreset(l.Driver)
		return map[string]model.Provider{"claude": model.ProviderClaude, "codex": model.ProviderCodex, "agy": model.ProviderAntigravity}[p.Agent]
	}
	sendStopHook(t, d, d.agentPane(w), prov(author), "Author report.\nDONE")
	w = waitWorkspaceStage(t, d, "demo-1", 1)
	sendStopHook(t, d, w.Tabs[0].Layout.Pane, prov(w.Lane), "Reading the diff.")
	if w.Lane.Agent != "reviewer" {
		t.Fatalf("stage 1 is %q", w.Lane.Agent)
	}
	_, id := fix(t, d, web.FleetFix{Target: "DEMO-1", From: "po", Review: "The query string is lost.", Force: true})
	w, _ = workspaceByName(snapshot(d), "demo-1")
	if w.Lane.Agent != "engineer" || w.Lane.Driver != author.Driver || w.Lane.Effort != author.Effort || !slices.Equal(w.Lane.Skills, author.Skills) ||
		w.Lane.StageIndex != 0 || w.Lane.Stages[0].Pane != id || w.Lane.Stages[1].Pane != "" {
		t.Fatalf("lane %+v, want the author's %+v", w.Lane, author)
	}
	cmd := f.lastCmd()
	if !slices.Equal(cmd[:len(cmd)-1], first[:len(first)-1]) {
		t.Fatalf("args %q, want %q", cmd[:len(cmd)-1], first[:len(first)-1])
	}
	prompt := cmd[len(cmd)-1]
	inOrder(t, prompt, stageMiddleLine, "Original task", "Fix the login redirect.", "Author report.", "The query string is lost.", "Rejected approaches", "None so far", "What to do", "Commit on the branch")
	if strings.Count(prompt, "Fix the login redirect.") != 1 {
		t.Fatalf("the task repeats in:\n%s", prompt)
	}
}

// TestFleetFixNotes: the new agent gets the fleet notes once, before the
// brief, and not a second time as part of the original task.
func TestFleetFixNotes(t *testing.T) {
	d, f, _ := fixDaemon(t)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	common := t.TempDir()
	d.o.CommonDir = func(context.Context, string) string { return common }
	_, err := fleet.SharedOf(common).AddNote("The clock test is flaky.")
	must(t, err)
	d.mu.Lock()
	i := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == "wa" })
	d.st.Panes[i].Cmd = []string{"claude", "--model", "sonnet", fleet.NotesFor("", common) + "Fix the login redirect."}
	d.mu.Unlock()
	for round := range 2 {
		_, id := fix(t, d, web.FleetFix{Target: "DEMO-1", From: "pa", Review: "The query string is lost."})
		cmd := f.lastCmd()
		prompt := cmd[len(cmd)-1]
		inOrder(t, prompt, "The clock test is flaky.", "Original task", "Fix the login redirect.", "The query string is lost.")
		if strings.Count(prompt, "The clock test is flaky.") != 1 {
			t.Fatalf("round %d repeats the notes:\n%s", round+1, prompt)
		}
		workerTurn(t, d, id, "Done again.\nDONE")
	}
}

// TestStoredReplyCodex: a Codex worker's last message comes from its
// rollout, in the account folder its pane ran with.
func TestStoredReplyCodex(t *testing.T) {
	const sid = "0f8e2a60-0000-4000-8000-000000000002"
	home := t.TempDir()
	dir := filepath.Join(home, "sessions", "2026", "11", "18")
	must(t, os.MkdirAll(dir, 0o755))
	must(t, os.WriteFile(filepath.Join(dir, "rollout-2026-11-18T10-00-00-"+sid+".jsonl"), []byte(`{"timestamp":"2026-11-18T10:00:00Z","type":"session_meta","payload":{"id":"`+sid+`","cwd":"/r"}}
{"timestamp":"2026-11-18T10:00:01Z","type":"event_msg","payload":{"type":"item_completed","item":{"type":"AgentMessage","id":"m8","content":[{"type":"Text","text":"Looking."}]}}}
{"timestamp":"2026-11-18T10:00:02Z","type":"event_msg","payload":{"type":"item_completed","item":{"type":"AgentMessage","id":"m13","content":[{"type":"Text","text":"Codex report."}]}}}
`), 0o600))
	p := model.Pane{Provider: model.ProviderCodex, SessionID: sid, Env: []string{"CODEX_HOME=" + home}}
	if got := storedReply(p); got != "Codex report." {
		t.Fatalf("stored reply %q", got)
	}
	// Without CODEX_HOME it is .codex in the home folder, which on Windows
	// no HOME names.
	hold := t.TempDir()
	must(t, os.Rename(filepath.Join(home, "sessions"), filepath.Join(hold, "sessions")))
	must(t, os.Mkdir(filepath.Join(home, ".codex"), 0o755))
	must(t, os.Rename(filepath.Join(hold, "sessions"), filepath.Join(home, ".codex", "sessions")))
	t.Setenv("CODEX_HOME", "")
	t.Setenv("HOME", home)
	if runtime.GOOS == "windows" {
		must(t, os.Unsetenv("HOME"))
		t.Setenv("USERPROFILE", home)
	}
	p.Env = nil
	if got := storedReply(p); got != "Codex report." {
		t.Fatalf("stored reply from the home folder %q", got)
	}
	p.SessionID = "../*"
	if got := storedReply(p); got != "" {
		t.Fatalf("a session id that is a pattern read %q", got)
	}
}
