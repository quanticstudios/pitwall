package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

// parlReplies are a quick run's replies by role.
var parlReplies = map[string]string{
	"router": `{"domain":"general","secondary":null,"kind":"decide","objective":"Pick a store.","proposal":null,"hasProposal":false,"criteria":[],
		"complexity":0,"consequence":0,"uncertainty":1,"evidenceNeeded":false,"testable":false,"missingInputs":[]}`,
	"sponsor": `{"summary":"Keep Postgres","proposal":"Keep the row.","claims":[{"text":"It is one table.","basis":"observed","evidenceIds":["file:queue.go:2-3","file:.env:1-1","file:../out.txt:1-1"],"criterionIds":[]}],
		"objections":[],"assumptions":[],"checks":[],"reversal":"Load."}`,
	"opposition": `{"summary":"Nothing against it","proposal":null,"claims":[],"objections":[],"assumptions":[],"checks":[],"reversal":"Load."}`,
	"clerk":      `{"issues":[],"dispositions":[],"commonGround":[],"uniqueFindings":[],"missingCoverage":[]}`,
	"speaker": `{"verdict":"select","selectedIds":["P1"],"answer":"Keep Postgres.","rationale":"One table is enough.","alternatives":[],"criteria":[],"disputes":[],
		"dissent":null,"reversal":"Load.","uncertainties":[],"evidenceIds":["E2"],"nextStep":null,"question":null,"closeCall":false}`,
}

func parlDaemon(t *testing.T, on bool) (*Daemon, *fakes, string) {
	bin, dir := t.TempDir(), t.TempDir()
	for name, text := range map[string]string{"queue.go": "one\ntwo\nthree\n", ".env": "TOKEN=x\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	exe := ""
	if runtime.GOOS == "windows" {
		exe = ".exe"
	}
	claude, codex := filepath.Join(bin, "claude"+exe), filepath.Join(bin, "codex"+exe)
	for _, f := range []string{claude, codex} {
		if err := os.WriteFile(f, nil, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	s := config.Settings{
		Presets: []config.AgentPreset{
			{Name: "Opus", Agent: claude, Args: []string{"--model", "claude-opus-5-6"}},
			{Name: "Sol", Agent: codex, Args: []string{"-m", "gpt-6.2-sol"}},
		},
		Council:    config.CouncilSettings{Seats: []string{"Opus", "Sol"}, Chair: "Opus", Rounds: 2, SendVerdict: true},
		Parliament: config.ParliamentSettings{Enabled: on, Depth: "auto", MinDepth: "quick"},
	}
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	d, f := talkDaemonWith(t, func(o *Options) { o.Fleet = func() config.Settings { return s } })
	d.mu.Lock()
	for i := range d.st.Panes {
		d.st.Panes[i].Cwd = dir
	}
	d.st.Workspaces[0].Path = dir
	d.mu.Unlock()
	claudeHook(t, d, "a", `{"hook_event_name":"SessionStart","source":"startup"}`)
	t.Cleanup(func() { // a step still saving would write into a folder being removed
		d.mu.Lock()
		d.closing = true
		d.mu.Unlock()
		d.parl.step.Lock()
		d.parl.step.Unlock()
	})
	return d, f, dir
}

func parlRun(d *Daemon) model.Council {
	d.mu.Lock()
	defer d.mu.Unlock()
	if c := d.st.Workspaces[0].Council.Clone(); c != nil {
		return *c
	}
	return model.Council{}
}

// running waits until n jobs run and returns them.
func running(t *testing.T, d *Daemon, n int) []model.ParliamentJob {
	t.Helper()
	var out []model.ParliamentJob
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		out = nil
		c := parlRun(d)
		if c.Run == nil {
			continue
		}
		for _, j := range c.Run.Jobs {
			if j.State == model.JobRunning {
				out = append(out, j)
			}
		}
		if len(out) == n {
			return out
		}
		if c.Run.State.Over() {
			t.Fatalf("the run ended %s: %s", c.Run.State, c.Run.FailWhy)
		}
	}
	t.Fatalf("%d jobs run, want %d: %+v", len(out), n, out)
	return nil
}

func parlAnswer(t *testing.T, d *Daemon, pane, reply string) {
	t.Helper()
	b, _ := json.Marshal(map[string]string{"hook_event_name": "Stop", "last_assistant_message": reply})
	claudeHook(t, d, pane, string(b))
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if !slices.ContainsFunc(parlRun(d).Run.Jobs, func(j model.ParliamentJob) bool { return j.Pane == pane }) {
			return
		}
	}
	t.Fatalf("the turn in %s does not count", pane)
}

func parlEnd(t *testing.T, d *Daemon) model.Council {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if c := parlRun(d); c.Run != nil && !c.Sitting() {
			return c
		}
	}
	t.Fatalf("the run does not end: %+v", parlRun(d).Run.Events)
	return model.Council{}
}

// A run gives every job a session of its own with its own files, reads the
// lines a role cites, closes each session after its turn, and queues the
// ruling for the tab's agent.
func TestParliament(t *testing.T) {
	d, f, _ := parlDaemon(t, false)
	start := proto.CouncilStart{Pane: "a", Question: "Postgres or Redis?", Mode: model.ModeParliament}
	if err := d.startCouncil(context.Background(), start); err == nil || !strings.Contains(err.Error(), "Parliament is off") {
		t.Fatalf("off: %v", err)
	}
	d, f, _ = parlDaemon(t, true)
	if err := d.startCouncil(context.Background(), start); err != nil {
		t.Fatal(err)
	}
	if err := d.startCouncil(context.Background(), start); err == nil || !strings.Contains(err.Error(), "sits on this tab already") {
		t.Fatalf("a second run: %v", err)
	}
	pointer := regexp.MustCompile(`are in (.+?): read`)
	seen, dirs := map[string]bool{}, map[string]bool{}
	for _, n := range []int{1, 2, 1, 1} {
		jobs := running(t, d, n)
		for _, j := range jobs {
			d.mu.Lock()
			var cmd []string
			for _, p := range d.st.Panes {
				if p.ID == j.Pane {
					cmd = p.Cmd
				}
			}
			stored := d.storedState()
			d.mu.Unlock()
			if slices.ContainsFunc(stored.Panes, func(p model.Pane) bool { return p.ID == j.Pane }) {
				t.Error("the store keeps a job's pane")
			}
			if !slices.Contains(cmd, "plan") && !slices.Contains(cmd, "read-only") {
				t.Errorf("%s is not read only: %q", j.Role, cmd)
			}
			m := pointer.FindStringSubmatch(cmd[len(cmd)-1])
			if m == nil {
				t.Fatalf("%s got %q", j.Role, cmd)
			}
			text, err := os.ReadFile(m[1])
			data, err2 := os.ReadFile(filepath.Join(filepath.Dir(m[1]), "packet.json"))
			if err != nil || err2 != nil || !strings.Contains(string(text), "JSON") || !strings.Contains(string(data), "Postgres or Redis?") {
				t.Errorf("%s files: %v %v", j.Role, err, err2)
			}
			dirs[filepath.Dir(m[1])] = true
			seen[j.Role] = true
		}
		for _, j := range jobs {
			parlAnswer(t, d, j.Pane, parlReplies[j.Role])
		}
	}
	c := parlEnd(t, d)
	if c.Phase != model.CouncilDone || c.Run.Ruling == nil || c.Verdict == nil || c.SentAt.IsZero() {
		t.Fatalf("ended %s, %s, %v", c.Phase, c.Run.FailWhy, c.Run.Limits)
	}
	if len(seen) != 5 || len(dirs) != 5 {
		t.Errorf("roles %v in %d folders", seen, len(dirs))
	}
	var cited []model.Evidence
	for _, ev := range c.Run.Evidence {
		if ev.Kind == "source" {
			cited = append(cited, ev)
		}
	}
	if len(cited) != 1 || cited[0].Excerpt != "two\nthree" || cited[0].Locator != "queue.go:2-3" {
		t.Errorf("evidence %+v", cited)
	}
	d.mu.Lock()
	left := len(d.st.Panes)
	d.mu.Unlock()
	if left != 2 {
		t.Errorf("%d panes are left, want the tab's 2", left)
	}
	if got := gotAfter(t, f.pane(0), 0, 80); !strings.Contains(got, "A parliament of 4 roles on 2 models") || !strings.Contains(got, "Keep Postgres.") || !strings.Contains(got, "message from pitwall]") || strings.Contains(got, "reply with") {
		t.Errorf("a got %q", got)
	}
	for dir := range dirs {
		if _, err := os.Stat(dir); err == nil {
			t.Errorf("%s is left", dir)
		}
	}
	// A plain council on the tab forgets the run.
	start.Mode = ""
	if err := d.startCouncil(context.Background(), start); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(parliamentFile("w")); err == nil || parlRun(d).Run != nil {
		t.Error("the run is still there")
	}
}

// A daemon that stops right as a run ends has saved the end: a run saved as
// going on would take its last turn again.
func TestParliamentSavedAtShutdown(t *testing.T) {
	d, _, _ := parlDaemon(t, true)
	if err := d.startCouncil(context.Background(), proto.CouncilStart{Pane: "a", Question: "Postgres or Redis?", Mode: model.ModeParliament}); err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{1, 2, 1, 1, 1} {
		j := running(t, d, n)[0]
		parlAnswer(t, d, j.Pane, parlReplies[j.Role])
	}
	parlEnd(t, d)
	d.shutdown()
	var s savedParliament
	b, err := os.ReadFile(parliamentFile("w"))
	if err == nil {
		err = json.Unmarshal(b, &s)
	}
	if err != nil || s.Council.Sitting() {
		t.Fatalf("saved %+v: %v", s.Council, err)
	}
}

// Stop ends a run and its sessions. A restart runs again only the turns it
// lost.
func TestParliamentStopAndRestart(t *testing.T) {
	d, _, _ := parlDaemon(t, true)
	start := proto.CouncilStart{Pane: "a", Question: "Postgres or Redis?", Mode: model.ModeParliament}
	if err := d.startCouncil(context.Background(), start); err != nil {
		t.Fatal(err)
	}
	running(t, d, 1)
	if err := d.stopCouncil(proto.CouncilStop{WorkspaceID: "w"}); err != nil {
		t.Fatal(err)
	}
	c := parlRun(d)
	d.mu.Lock()
	left := len(d.st.Panes)
	d.mu.Unlock()
	if c.Phase != model.CouncilStopped || c.Run.State != model.ParlCancelled || left != 2 {
		t.Fatalf("stopped: %s, %s, %d panes", c.Phase, c.Run.State, left)
	}

	// A follow-up needs a ruling; a stopped follow-up passes on the one it had.
	start.FollowUp = true
	if err := d.startCouncil(context.Background(), start); err == nil {
		t.Error("a follow-up on no ruling started")
	}
	d.mu.Lock()
	d.workspace("w").Council.Run.Prior = &model.ParliamentPrior{Question: "Before?", Answer: "The row."}
	d.mu.Unlock()
	if err := d.startCouncil(context.Background(), start); err != nil {
		t.Fatal(err)
	}
	if p := parlRun(d).Run.Prior; p == nil || p.Answer != "The row." {
		t.Errorf("prior %+v", p)
	}
	running(t, d, 1)
	if err := d.stopCouncil(proto.CouncilStop{WorkspaceID: "w"}); err != nil {
		t.Fatal(err)
	}
	start.FollowUp = false

	if err := d.startCouncil(context.Background(), start); err != nil {
		t.Fatal(err)
	}
	parlAnswer(t, d, running(t, d, 1)[0].Pane, parlReplies["router"])
	jobs := running(t, d, 2)
	parlAnswer(t, d, jobs[0].Pane, parlReplies[jobs[0].Role])
	lost := running(t, d, 1)[0]
	d.parl.step.Lock() // the file is written at the end of a step
	d.parl.step.Unlock()
	state := os.Getenv("XDG_STATE_HOME")
	d.mu.Lock()
	d.closing = true
	d.mu.Unlock()

	d2, _, _ := parlDaemon(t, true)
	t.Setenv("XDG_STATE_HOME", state)
	d2.loadParliaments()
	again := running(t, d2, 1)[0]
	if again.Role != lost.Role || again.ID == lost.ID {
		t.Fatalf("lost %+v, runs %+v", lost, again)
	}
	parlAnswer(t, d2, again.Pane, parlReplies[again.Role])
	parlAnswer(t, d2, running(t, d2, 1)[0].Pane, parlReplies["clerk"])
	parlAnswer(t, d2, running(t, d2, 1)[0].Pane, parlReplies["speaker"])
	if c := parlEnd(t, d2); c.Run.State != model.ParlCompleted || c.Run.Calls != 6 {
		t.Errorf("after the restart: %s %s, %d calls", c.Run.State, c.Run.FailWhy, c.Run.Calls)
	}
}

func TestKeepsSecrets(t *testing.T) {
	for p, want := range map[string]bool{".env": true, "app/.env.local": true, ".env.example": false, "certs/tls.pem": true, ".git/config": true,
		"id_rsa": true, "internal/secrets.go": true, "queue.go": false, "docs/env.md": false} {
		if got := keepsSecrets(p); got != want {
			t.Errorf("%s: %v", p, got)
		}
	}
}
