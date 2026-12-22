package daemon

import (
	"bytes"
	"context"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

// notesDaemon is a stage daemon with a contract, a lane and the notes of
// its repository, none yet.
func notesDaemon(t *testing.T) (d *Daemon, start func(proto.NewWorkspace) (model.Workspace, string), last func() string, notes fleet.Shared) {
	t.Helper()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	senv := setupStageSkills(t)
	s := stageSettings()
	s.Fleet.On = true
	s.Fleet.Contract = filepath.Join(t.TempDir(), "contract.md")
	must(t, os.WriteFile(s.Fleet.Contract, []byte("CONTRACT LINE\n"), 0o600))
	s.Fleet.Lanes = []config.LaneSettings{{Name: "small", Preset: s.Presets[0].Name}}
	d, f, repo := newStageDaemon(t, &s, map[string]bool{"claude": true, "codex": true, "agy": true}, senv)
	d.o.CommonDir = func(_ context.Context, dir string) string {
		if dir != repo && !strings.HasPrefix(dir, repo+string(filepath.Separator)) {
			t.Errorf("notes looked up for %s, outside %s", dir, repo)
		}
		return repo
	}
	last = func() string {
		cmd := f.panes[len(f.panes)-1].cfg.Cmd
		return cmd[len(cmd)-1]
	}
	start = func(m proto.NewWorkspace) (model.Workspace, string) {
		t.Helper()
		m.Root, m.ParentPane = repo, "po"
		must(t, d.newWorkspace(t.Context(), m))
		w, ok := workspaceByName(snapshot(d), m.Name)
		if !ok {
			t.Fatalf("no tab %s", m.Name)
		}
		return w, last()
	}
	return d, start, last, fleet.SharedOf(repo)
}

func addNote(t *testing.T, notes fleet.Shared, text string) string {
	t.Helper()
	_, err := notes.AddNote(text)
	must(t, err)
	return notes.NotesBlock()
}

func TestFleetNotesOnLane(t *testing.T) {
	d, start, last, notes := notesDaemon(t)
	if _, got := start(proto.NewWorkspace{Name: "before", Lane: "small", LaneBrief: "LANE TASK"}); got != "CONTRACT LINE\n\nLANE TASK" {
		t.Fatalf("lane prompt without notes = %q", got)
	}
	block := addNote(t, notes, "TestSlow is flaky")
	w, got := start(proto.NewWorkspace{Name: "after", Lane: "small", LaneBrief: "LANE TASK"})
	if got != "CONTRACT LINE\n\n"+block+"LANE TASK" {
		t.Fatalf("lane prompt with a note = %q", got)
	}
	respawnWorker(t, d, w)
	if got := last(); !strings.HasPrefix(got, "CONTRACT LINE\n\n"+block+"You take over this branch") {
		t.Fatalf("respawn prompt = %q", got)
	}
}

// respawnWorker replaces w's agent with the first preset of another agent.
func respawnWorker(t *testing.T, d *Daemon, w model.Workspace) {
	t.Helper()
	pane := d.agentPane(w)
	old, _ := d.o.Fleet().FindPreset(w.Lane.Driver)
	d.mu.Lock()
	for i := range d.st.Panes {
		if d.st.Panes[i].ID == pane {
			d.st.Panes[i].Provider = model.ProviderClaude // the fakes detect no agent
		}
	}
	d.mu.Unlock()
	for _, p := range d.o.Fleet().Presets {
		if p.Agent != old.Agent {
			must(t, d.handle(t.Context(), proto.RespawnAs{Workspace: w.ID, Pane: pane, Preset: p.Name}))
			return
		}
	}
	t.Fatal("no preset of another agent")
}

func TestFleetNotesOnNamedAgentsAndStages(t *testing.T) {
	d, start, last, notes := notesDaemon(t)
	named := []string{"designer", "engineer", "mechanic", "reviewer"}
	without := map[string]string{}
	for _, name := range named {
		_, without[name] = start(proto.NewWorkspace{Name: name + "-before", Agent: name, LaneBrief: "NAMED TASK"})
	}
	block := addNote(t, notes, "TestSlow is flaky")
	var engineer model.Workspace
	clis := map[string]bool{}
	ordered := func(what, prompt, role string) {
		t.Helper()
		rest := prompt
		for _, part := range []string{"BODY_PITWALL", "CONTRACT LINE\n\n" + block + role} {
			if part == "BODY_PITWALL" && strings.HasPrefix(prompt, "/pitwall ") {
				continue // slashed in place of pasted
			}
			_, after, ok := strings.Cut(rest, part)
			if !ok {
				t.Fatalf("%s: %q missing or out of order in\n%s", what, part, prompt)
			}
			rest = after
		}
	}
	for _, name := range named {
		w, got := start(proto.NewWorkspace{Name: name + "-after", Agent: name, LaneBrief: "NAMED TASK"})
		ordered(name, got, "You are the fleet's ")
		if !strings.HasSuffix(got, "\n\nNAMED TASK") || strings.Replace(got, block, "", 1) != without[name] {
			t.Errorf("%s: the notes changed more than their block:\n%s\nwithout:\n%s", name, got, without[name])
		}
		p, _ := d.o.Fleet().FindPreset(w.Lane.Driver)
		clis[p.Agent] = true
		if name == "engineer" {
			engineer = w
		}
	}
	if len(clis) < 2 {
		t.Errorf("only %v started; want more than one agent CLI", clis)
	}

	// A later stage, then a respawn of it.
	sendStopHook(t, d, d.agentPane(engineer), model.ProviderCodex, "Built it.\nDONE")
	next := waitWorkspaceStage(t, d, "engineer-after", 1)
	ordered("stage "+next.Lane.Agent, last(), "You are the fleet's "+next.Lane.Agent)
	respawnWorker(t, d, next)
	ordered("respawned stage", last(), "You are the fleet's ")
	if !strings.Contains(last(), "You take over this branch") {
		t.Fatalf("not a respawn prompt:\n%s", last())
	}
}

// On Windows, notes that would overflow the command line give way to a
// line that says how to read them.
func TestFleetNotesTooLongForWindows(t *testing.T) {
	_, start, _, notes := notesDaemon(t)
	_, plain := start(proto.NewWorkspace{Name: "plain", Agent: "engineer", LaneBrief: "NAMED TASK"})
	block := addNote(t, notes, strings.Repeat("n", 300))
	prev := argvLimit
	t.Cleanup(func() { argvLimit = prev })

	argvLimit = windowsArgv([]string{plain}) + argvRoom + windowsArgv([]string{block})
	if _, got := start(proto.NewWorkspace{Name: "fits", Agent: "engineer", LaneBrief: "NAMED TASK"}); !strings.Contains(got, block) {
		t.Fatalf("notes that fit were left out:\n%s", got)
	}
	argvLimit = windowsArgv([]string{plain}) + argvRoom + windowsArgv([]string{fleet.NotesPointer})
	_, named := start(proto.NewWorkspace{Name: "named", Agent: "engineer", LaneBrief: "NAMED TASK"})
	if strings.Contains(named, "nnnn") || !strings.Contains(named, "CONTRACT LINE\n\n"+fleet.NotesPointer+"You are the fleet's ") {
		t.Fatalf("named prompt over the limit:\n%s", named)
	}
	argvLimit = argvRoom + 300
	_, lane := start(proto.NewWorkspace{Name: "lane", Lane: "small", LaneBrief: "LANE TASK"})
	if lane != "CONTRACT LINE\n\n"+fleet.NotesPointer+"LANE TASK" {
		t.Fatalf("lane prompt over the limit = %q", lane)
	}
}

// Without a contract a brief's leading skill stays first, where the agent
// expands it, and a brief another machine put its notes in gets no second block.
func TestFleetNotesKeepLeadingSkill(t *testing.T) {
	d, start, _, notes := notesDaemon(t)
	s := d.o.Fleet()
	s.Fleet.Contract = ""
	d.o.Fleet = func() config.Settings { return s }
	if _, got := start(proto.NewWorkspace{Name: "plain", Lane: "small", LaneBrief: "/tdd fix login"}); got != "/tdd fix login" {
		t.Fatalf("prompt without notes = %q", got)
	}
	block := addNote(t, notes, "TestSlow is flaky")
	_, got := start(proto.NewWorkspace{Name: "skill", Lane: "small", LaneBrief: "/tdd fix login"})
	if got != "/tdd "+block+"fix login" {
		t.Fatalf("prompt with a note = %q", got)
	}
	addNote(t, notes, "only on this host")
	if _, again := start(proto.NewWorkspace{Name: "again", Lane: "small", LaneBrief: got}); again != got {
		t.Fatalf("a brief with notes became %q", again)
	}
}

// Notes that git kept pitwall from finding are missed in the log.
func TestFleetNotesLogsNoCommonDir(t *testing.T) {
	d, start, _, notes := notesDaemon(t)
	addNote(t, notes, "TestSlow is flaky")
	d.o.CommonDir = func(context.Context, string) string { return "" }
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	_, got := start(proto.NewWorkspace{Name: "x", Lane: "small", LaneBrief: "LANE TASK"})
	log.SetOutput(os.Stderr) // the daemon may still log to it
	if got != "CONTRACT LINE\n\nLANE TASK" || !strings.Contains(logged.String(), "fleet notes: ") {
		t.Fatalf("prompt %q, log %q", got, logged.String())
	}
}
