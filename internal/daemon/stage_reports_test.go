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
	"github.com/quanticstudios/pitwall/internal/logs"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/skills"
	"github.com/quanticstudios/pitwall/internal/store"
	"github.com/quanticstudios/pitwall/internal/web"
)

var allCLIs = map[string]bool{"claude": true, "codex": true, "agy": true}

// chainDaemon runs worker "eng" of tab "orch" as an engineer whose chain ends
// with a reviewer, and keeps reports in a folder of the test's.
func chainDaemon(t *testing.T) (*Daemon, *fakes, *config.Settings, skills.Env) {
	t.Helper()
	senv := setupStageSkills(t)
	s := stageSettings()
	d, f, repo := newStageDaemon(t, &s, allCLIs, senv)
	shortSends(t, d)
	d.o.StageReports = filepath.Join(t.TempDir(), "stage-reports")
	d.mu.Lock()
	d.setProvider("po", model.ProviderClaude)
	d.mu.Unlock()
	must(t, d.newWorkspace(t.Context(), proto.NewWorkspace{Root: repo, ParentPane: "po", Name: "eng", Agent: "engineer", LaneBrief: "Add cache."}))
	return d, f, &s, senv
}

// shortSends makes messages go in at once, until the test ends.
func shortSends(t *testing.T, d *Daemon) {
	t.Helper()
	settle, quiet, look := sendSettle.set(time.Millisecond), sendQuiet.set(time.Millisecond), sendLook.set(5*time.Millisecond)
	t.Cleanup(func() {
		// why: see TestSend; a look can outlive the test.
		d.mu.Lock()
		for _, w := range d.mail.wake {
			w.Stop()
		}
		clear(d.mail.queue)
		d.mu.Unlock()
		d.sendMu.Lock()
		sendSettle.set(settle)
		sendQuiet.set(quiet)
		sendLook.set(look)
		d.sendMu.Unlock()
	})
}

func worker(t *testing.T, d *Daemon) (w model.Workspace, pane string, prov model.Provider) {
	t.Helper()
	w, ok := workspaceByName(snapshot(d), "eng")
	if !ok {
		t.Fatal("no worker tab")
	}
	p, ok := d.o.Fleet().FindPreset(w.Lane.Driver)
	if !ok {
		t.Fatalf("no preset %q", w.Lane.Driver)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return w, d.agentPane(w), agent.Identify("", p.Agent)
}

// stageDone ends the worker's turn with msg and waits for stage idx.
func stageDone(t *testing.T, d *Daemon, msg string, idx int) model.Workspace {
	t.Helper()
	_, pane, prov := worker(t, d)
	sendStopHook(t, d, pane, prov, msg)
	return waitWorkspaceStage(t, d, "eng", idx)
}

// stopQueues ends d's writes of its queue file before the test's folder goes.
func stopQueues(t *testing.T, d *Daemon) {
	t.Cleanup(func() {
		d.mu.Lock()
		d.closing = true
		clear(d.mail.queue)
		data, gen := d.queuesJSON()
		d.mu.Unlock()
		d.writeQueues(data, gen) // an earlier save still on its way is now too old to write
	})
}

func queueOf(d *Daemon, pane string) (texts []string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, l := range d.mail.queue[pane] {
		texts = append(texts, l.text)
	}
	return texts
}

func sentPrompt(f *fakes) string { cmd := f.lastCmd(); return cmd[len(cmd)-1] }

// TestStageVerdictWithText: a verdict with more text on its line hands back.
func TestStageVerdictWithText(t *testing.T) {
	d, f, _, _ := chainDaemon(t)
	stageDone(t, d, "Added cache.\nDONE", 1)
	w := stageDone(t, d, "Verdict: FIX, two blocking findings\n1. cache.go:42 races\nDONE", 0)
	if w.Lane.Agent != "engineer" || !strings.Contains(sentPrompt(f), "cache.go:42 races") {
		t.Fatalf("lane %+v", w.Lane)
	}
}

// TestStageNoVerdict: a reviewer's DONE without a verdict holds the chain,
// shows on the tab and tells the parent once, over a restart too. A later
// verdict goes on with the findings it gave before.
func TestStageNoVerdict(t *testing.T) {
	d, _, s, senv := chainDaemon(t)
	d.sendMu.Lock() // hold delivery: the notes stay queued to read
	stageDone(t, d, "Added cache.\nDONE", 1)
	check := func(d *Daemon) {
		t.Helper()
		st := snapshot(d)
		w, _ := workspaceByName(st, "eng")
		act := st.TabActivity(w.ID)
		if w.Lane.StageIndex != 1 || w.Lane.PendingAdvance != nil || w.Lane.StageChain() != "engineer ✓ → reviewer ● (no verdict)" ||
			act == nil || act.ReportStatus != model.ReportBlocked || !strings.Contains(act.Detail, "no readable verdict") || st.WorkerLaneState(w) != model.LaneNeedsYou {
			t.Fatalf("chain %q, activity %+v, state %s", w.Lane.StageChain(), act, st.WorkerLaneState(w))
		}
	}
	stageDone(t, d, "1. cache.go:42 races, please fix it.\nDONE", 1)
	check(d)
	_, rev, _ := worker(t, d)
	notes := queueOf(d, "po")
	if len(notes) != 1 || !strings.Contains(notes[0], "no readable verdict") || !strings.Contains(notes[0], "pitwall read @"+rev) {
		t.Fatalf("notes to the parent: %q", notes)
	}
	st := snapshot(d)
	if cards := st.Reports["po"]; len(cards) == 0 || cards[len(cards)-1].Status != model.ReportBlocked {
		t.Fatalf("report cards %+v", cards)
	}
	stageDone(t, d, "I said so above.\nDONE", 1)
	check(d)
	if n := len(queueOf(d, "po")); n != 1 {
		t.Fatalf("told %d times", n)
	}
	d.sendMu.Unlock()

	path := filepath.Join(t.TempDir(), "state.json")
	st = snapshot(d)
	for i := range st.Panes {
		if st.Panes[i].ID == rev {
			st.Panes[i].SessionID, st.Panes[i].ResumeCmd = "sess-"+rev, []string{"codex", "resume", "sess-" + rev}
		}
	}
	must(t, store.Save(path, st))
	d2 := newDaemonFromSavedState(t, path, s, allCLIs, senv)
	d2.o.StageReports = d.o.StageReports
	if w, _ := workspaceByName(snapshot(d2), "eng"); w.Lane.StageHold() != model.HoldNoVerdict {
		t.Fatalf("after a restart: %+v", w.Lane)
	}
	w := stageDone(t, d2, "Verdict: FIX\nDONE", 0)
	d2.mu.Lock()
	i := slices.IndexFunc(d2.st.Panes, func(p model.Pane) bool { return p.ID == d2.agentPane(w) || p.ID == w.Lane.Stages[0].Pane })
	prompt := d2.st.Panes[i].Cmd[len(d2.st.Panes[i].Cmd)-1]
	d2.mu.Unlock()
	if !strings.Contains(prompt, "cache.go:42 races") {
		t.Fatalf("the engineer lost the findings:\n%s", prompt)
	}
}

// TestStageNoVerdictInBackground: a reviewer with a subagent still running is
// not held until that ends.
func TestStageNoVerdictInBackground(t *testing.T) {
	d, _, _, _ := chainDaemon(t)
	d.sendMu.Lock()
	defer d.sendMu.Unlock()
	stageDone(t, d, "Added cache.\nDONE", 1)
	_, rev, _ := worker(t, d)
	claudeHook(t, d, rev, `{"hook_event_name":"UserPromptSubmit","session_id":"r","prompt":"x"}`)
	claudeHook(t, d, rev, `{"hook_event_name":"Stop","session_id":"r","last_assistant_message":"Looks fine.\nDONE","background_tasks":[{"type":"subagent","status":"running","id":"s1"}]}`)
	if w, _, _ := worker(t, d); w.Lane.StageHold() != "" || len(queueOf(d, "po")) != 0 {
		t.Fatalf("held with a subagent running: %+v", w.Lane)
	}
	claudeHook(t, d, rev, `{"hook_event_name":"Stop","session_id":"r","last_assistant_message":"Looks fine.\nDONE","background_tasks":[]}`)
	if w, _, _ := worker(t, d); w.Lane.StageHold() != model.HoldNoVerdict || len(queueOf(d, "po")) != 1 {
		t.Fatalf("not held once it ended: %+v", w.Lane)
	}
}

// TestStageFixWithoutAuthor: a FIX no stage can take does not go on to qa.
func TestStageFixWithoutAuthor(t *testing.T) {
	d, _, _, _ := chainDaemon(t)
	d.mu.Lock()
	for i := range d.st.Workspaces {
		if w := &d.st.Workspaces[i]; w.Name == "eng" {
			w.Lane.Stages = []model.StageStep{{Agent: "reviewer"}, {Agent: "qa"}}
		}
	}
	d.mu.Unlock()
	if w := stageDone(t, d, "Verdict: FIX\nDONE", 0); w.Lane.StageHold() != model.HoldNoAuthor || w.Lane.PendingAdvance != nil {
		t.Fatalf("lane %+v", w.Lane)
	}
}

// TestStageLongReport: a report past what the prompt holds is cut with a mark
// that names a file with all of it, redacted. pitwall read has it whole.
func TestStageLongReport(t *testing.T) {
	d, f, _, _ := chainDaemon(t)
	stageDone(t, d, "Added cache.\nDONE", 1)
	_, rev, _ := worker(t, d)
	long := "Verdict: FIX\nAPI_KEY=hunter2hunter2\n" + strings.Repeat("A finding of the review.\n", 4000) + "The last finding.\nDONE"
	stageDone(t, d, long, 0)
	file := filepath.Join(d.o.StageReports, rev+".md")
	prompt := sentPrompt(f)
	if !strings.Contains(prompt, "[pitwall cut the last ") || !strings.Contains(prompt, "The full text is in "+file) || strings.Contains(prompt, "The last finding.") {
		t.Fatalf("prompt of %d bytes does not name %s", len(prompt), file)
	}
	b, err := os.ReadFile(file)
	if err != nil || strings.TrimSpace(string(b)) != logs.Redact(long) || strings.Contains(string(b), "hunter2") {
		t.Fatalf("the kept report has %d bytes, want %d: %v", len(b), len(long), err)
	}
	if r := d.read(proto.Read{Pane: rev}); r.Text != logs.Redact(long) {
		t.Fatalf("read has %d bytes of %d: %s", len(r.Text), len(long), r.Err)
	}

	// One that fits goes in whole, past the 6,000 characters of old.
	mid := strings.Repeat("Did a thing.\n", 1000) + "The last thing.\nDONE"
	stageDone(t, d, mid, 1)
	if prompt := sentPrompt(f); !strings.Contains(prompt, "The last thing.") || strings.Contains(prompt, "[pitwall cut") {
		t.Fatal("a report that fits was cut")
	}
}

// TestStageReportWindowsArgv: where a command line is short, the report is cut
// further, with the same mark.
func TestStageReportWindowsArgv(t *testing.T) {
	old := argvLimit
	argvLimit = 12000
	t.Cleanup(func() { argvLimit = old })
	d, f, _, _ := chainDaemon(t)
	stageDone(t, d, strings.Repeat("Did a \"thing\".\n", 1500)+"DONE", 1)
	if n := windowsArgv(f.lastCmd()); n > argvLimit || !strings.Contains(sentPrompt(f), "The full text is in ") {
		t.Fatalf("a command line of %d", n)
	}
}

// TestStageSignOffLongReport: the sign-off form's short copy is not what the
// frontend gets.
func TestStageSignOffLongReport(t *testing.T) {
	d, f, _, _ := chainDaemon(t)
	d.mu.Lock()
	for i := range d.st.Workspaces {
		if w := &d.st.Workspaces[i]; w.Name == "eng" {
			w.Lane.Stages = []model.StageStep{{Agent: "designer"}, {Agent: "frontend"}}
		}
	}
	d.mu.Unlock()
	w := stageDone(t, d, strings.Repeat("A design note.\n", 700)+"The last note.\nDONE", 0)
	so := w.Lane.SignOff
	if so == nil || !strings.Contains(so.Summary, "The full text is in ") || strings.Contains(so.Report, "The last note.") {
		t.Fatalf("sign-off %+v", so)
	}
	must(t, d.handleSignOffAnswer(t.Context(), w.ID, d.stagePane(w), 0, *so, proto.FormAnswer{Answers: `{"button":"build"}`}))
	waitWorkspaceStage(t, d, "eng", 1)
	if !strings.Contains(sentPrompt(f), "The last note.") {
		t.Fatal("the frontend's prompt is cut")
	}
}

func (d *Daemon) stagePane(w model.Workspace) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.stagePaneLocked(w)
}

// TestStageMovesQueuedMessages: what waits for a stage's turn to end goes to
// the stage that replaces it, once that one's first turn is over.
func TestStageMovesQueuedMessages(t *testing.T) {
	d, f, _, _ := chainDaemon(t)
	_, eng, prov := worker(t, d)
	must(t, d.agentEvent(t.Context(), proto.AgentEvent{Pane: eng, Provider: prov, Payload: []byte(`{"hook_event_name":"UserPromptSubmit","session_id":"sess-` + eng + `","prompt":"work"}`)}))
	must(t, d.send(proto.Send{Pane: eng, From: "po", Text: "Also cover the empty cache."}))
	d.mu.Lock()
	d.chatEnqueue(eng, session.QueuedInput{ID: "row", Text: "And the full one."}, letter{text: "And the full one.", plain: true, window: true, owner: prov})
	d.mu.Unlock()
	waited := make(chan error, 1)
	go func() {
		r, err := d.sendReport(context.Background(), proto.Send{Pane: eng, Text: "A script waits.", Wait: true, Timeout: 20 * time.Second})
		if err == nil && !r.Delivered {
			t.Errorf("send --wait: %+v", r)
		}
		waited <- err
	}()
	for len(queueOf(d, eng)) < 3 {
		time.Sleep(time.Millisecond)
	}
	before := len(f.panes)
	stageDone(t, d, "Added cache.\nDONE", 1)
	w, rev, revProv := worker(t, d)
	time.Sleep(30 * time.Millisecond)
	p := f.panes[before]
	if got := queueOf(d, rev); len(got) != 3 || p.got() != "" || f.panes[before-1].got() != "" {
		t.Fatalf("queued %q, typed %q", got, p.got())
	}
	if n := snapshot(d).Notice; strings.Contains(n, "Dropped") {
		t.Fatalf("notice %q", n)
	}
	// Its own first turn starts and ends: then they go in, one a turn.
	turn := func() {
		must(t, d.agentEvent(t.Context(), proto.AgentEvent{Pane: rev, Provider: revProv, Payload: []byte(`{"hook_event_name":"UserPromptSubmit","session_id":"r","prompt":"x"}`)}))
		must(t, d.agentEvent(t.Context(), proto.AgentEvent{Pane: rev, Provider: revProv, Payload: []byte(`{"hook_event_name":"Stop","session_id":"r","last_assistant_message":"Reading."}`)}))
	}
	for i, want := range []string{"Also cover the empty cache.", "A script waits.", "And the full one."} {
		turn()
		for end := time.Now().Add(5 * time.Second); !strings.Contains(p.got(), want); time.Sleep(time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("message %d never came: %q, queue %q: %s, %+v", i, p.got(), queueOf(d, rev), d.holdReason(rev), func() *model.Activity { st := snapshot(d); return st.TabActivity(w.ID) }())
			}
		}
	}
	if got := p.got(); strings.Count(got, "[pitwall: sent to the previous engineer, which you replaced") != 2 || !strings.Contains(got, "pitwall send @po") {
		t.Fatalf("typed %q", got)
	}
	if err := <-waited; err != nil {
		t.Fatal(err)
	}
}

// TestStageMovedMessageDropped: a moved message its new stage never gets is
// reported to the agent that sent it.
func TestStageMovedMessageDropped(t *testing.T) {
	d, _, _, _ := chainDaemon(t)
	d.sendMu.Lock()
	defer d.sendMu.Unlock()
	_, eng, prov := worker(t, d)
	must(t, d.agentEvent(t.Context(), proto.AgentEvent{Pane: eng, Provider: prov, Payload: []byte(`{"hook_event_name":"UserPromptSubmit","session_id":"s","prompt":"work"}`)}))
	must(t, d.send(proto.Send{Pane: eng, From: "po", Text: "Also cover the empty cache."}))
	stageDone(t, d, "Added cache.\nDONE", 1)
	_, rev, _ := worker(t, d)
	must(t, d.closePane(rev))
	if got := queueOf(d, "po"); len(got) != 1 || !strings.Contains(got[0], "was not delivered") || !strings.Contains(got[0], "Also cover the empty cache.") {
		t.Fatalf("the sender got %q", got)
	}
}

// TestStageQueueOverRestart: a restart mid hand-off keeps the queued message
// for the next stage, though the old stage's agent does not resume.
func TestStageQueueOverRestart(t *testing.T) {
	d, _, s, senv := chainDaemon(t)
	release := make(chan struct{})
	started := make(chan struct{}, 1)
	d.o.DiffStat = func(context.Context, string) (string, error) {
		started <- struct{}{}
		<-release
		return "", nil
	}
	_, eng, prov := worker(t, d)
	d.o.Queues = filepath.Join(t.TempDir(), "queues.json")
	stopQueues(t, d)
	must(t, d.agentEvent(t.Context(), proto.AgentEvent{Pane: eng, Provider: prov, Payload: []byte(`{"hook_event_name":"UserPromptSubmit","session_id":"s","prompt":"work"}`)}))
	must(t, d.send(proto.Send{Pane: eng, From: "po", Text: "Also cover the empty cache."}))
	sendStopHook(t, d, eng, prov, strings.Repeat("Did a thing.\n", 1000)+"The last thing.\nDONE")
	<-started
	st := snapshot(d)
	path := filepath.Join(t.TempDir(), "state.json")
	must(t, store.Save(path, st))
	d.mu.Lock()
	data, _ := d.queuesJSON()
	d.mu.Unlock()
	queues := filepath.Join(t.TempDir(), "queues.json")
	must(t, os.WriteFile(queues, data, 0o600))
	reports := filepath.Join(t.TempDir(), "reports")
	must(t, os.CopyFS(reports, os.DirFS(d.o.StageReports)))
	close(release)

	d2 := newDaemonFromSavedState(t, path, s, allCLIs, senv, func(o *Options) { o.Queues, o.StageReports = queues, reports })
	stopQueues(t, d2)
	w := waitWorkspaceStage(t, d2, "eng", 1)
	rev := w.Lane.Stages[1].Pane
	if got := queueOf(d2, rev); !slices.Equal(got, []string{"Also cover the empty cache."}) {
		t.Fatalf("queued for the next stage: %q, notice %q", got, snapshot(d2).Notice)
	}
	if cmd := startedPane(t, d2, rev).Cmd; !strings.Contains(cmd[len(cmd)-1], "The last thing.") {
		t.Fatal("the report was cut over the restart")
	}
	d2.mu.Lock()
	data, _ = d2.queuesJSON()
	d2.mu.Unlock()
	if !strings.Contains(string(data), `"was": "the previous engineer"`) {
		t.Fatalf("saved queue %s", data)
	}
}

// TestRestartTellsSender: a saved message whose pane does not come back is
// reported to its sender.
func TestRestartTellsSender(t *testing.T) {
	d, _ := talkDaemon(t)
	d.o.Queues = filepath.Join(t.TempDir(), "queues.json")
	stopQueues(t, d)
	d.mu.Lock()
	defer d.mu.Unlock()
	d.setProvider("a", model.ProviderClaude)
	must(t, os.WriteFile(d.o.Queues, []byte(`{"gone":{"mail":[{"from":"a","text":"rebase first"},{"text":"from a script"}]}}`), 0o600))
	d.loadQueues()
	if q := d.mail.queue["a"]; len(q) != 1 || !strings.Contains(q[0].text, "rebase first") || !strings.Contains(q[0].text, "was not delivered") {
		t.Fatalf("the sender got %+v", q)
	}
	d.mail.wake["a"].Stop()
	clear(d.mail.queue)
}

// TestFleetFixLongAndQueued: a fix round names the files of what it cuts and
// passes on what waited for the agent it replaces.
func TestFleetFixLongAndQueued(t *testing.T) {
	d, f, _ := fixDaemon(t)
	d.o.StageReports = filepath.Join(t.TempDir(), "reports")
	d.sendMu.Lock()
	defer d.sendMu.Unlock()
	workerTurn(t, d, "wa", strings.Repeat("Did a thing.\n", 2000)+"The last thing.\nDONE")
	claudeHook(t, d, "wa", `{"hook_event_name":"UserPromptSubmit","session_id":"sess-wa","prompt":"more"}`)
	must(t, d.send(proto.Send{Pane: "wa", From: "pa", Text: "Mind the login test."}))
	_, id := fix(t, d, web.FleetFix{Target: "DEMO-1", Force: true, Review: strings.Repeat("A finding.\n", 4000) + "The last finding."})
	for name, last := range map[string]string{"wa.fix-report.md": "The last thing.\nDONE", "wa.fix-review.md": "The last finding."} {
		file := filepath.Join(d.o.StageReports, name)
		b, err := os.ReadFile(file)
		if err != nil || !strings.HasSuffix(strings.TrimSpace(string(b)), last) || !strings.Contains(sentPrompt(f), "The full text is in "+file) {
			t.Fatalf("%s: %d bytes, %v", name, len(b), err)
		}
	}
	if got := queueOf(d, id); !slices.Equal(got, []string{"Mind the login test."}) {
		t.Fatalf("queued for the new agent: %q", got)
	}
}
