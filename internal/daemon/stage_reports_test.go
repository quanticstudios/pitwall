package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/logs"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/pane"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/skills"
	"github.com/quanticstudios/pitwall/internal/store"
	"github.com/quanticstudios/pitwall/internal/tmuxshim"
	"github.com/quanticstudios/pitwall/internal/vt"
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

// holdSends keeps messages queued until release, or a failed test's end, whose
// cleanup needs the lock.
func holdSends(t *testing.T, d *Daemon) (release func()) {
	d.sendMu.Lock()
	release = sync.OnceFunc(d.sendMu.Unlock)
	t.Cleanup(release)
	return release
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
	release := holdSends(t, d) // hold delivery: the notes stay queued to read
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
	release()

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
	rev := claudeReviewer(t, d)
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

// TestStageHeldBySubagentStop: the hold that a SubagentStop brings replaces
// the DONE card the turn already posted.
func TestStageHeldBySubagentStop(t *testing.T) {
	d, _, _, _ := chainDaemon(t)
	d.sendMu.Lock()
	defer d.sendMu.Unlock()
	stageDone(t, d, "Added cache.\nDONE", 1)
	rev := claudeReviewer(t, d)
	claudeHook(t, d, rev, `{"hook_event_name":"UserPromptSubmit","session_id":"r","prompt":"x"}`)
	claudeHook(t, d, rev, `{"hook_event_name":"Stop","session_id":"r","last_assistant_message":"Looks fine.\nDONE","background_tasks":[{"type":"subagent","status":"running","id":"s1"}]}`)
	cards := len(snapshot(d).Reports["po"])
	claudeHook(t, d, rev, `{"hook_event_name":"SubagentStop","session_id":"r","background_tasks":[]}`)
	w, _, _ := worker(t, d)
	got := snapshot(d).Reports["po"]
	if w.Lane.StageHold() != model.HoldNoVerdict || len(got) != cards || got[len(got)-1].Pane != rev || got[len(got)-1].Status != model.ReportBlocked || !strings.Contains(got[len(got)-1].Line, "no readable verdict") {
		t.Fatalf("hold %q, cards %+v", w.Lane.StageHold(), got)
	}
}

// TestStageHoldChanges: a held reviewer that is blocked says why in place of
// the missing verdict, and a different hold is told again.
func TestStageHoldChanges(t *testing.T) {
	d, _, _, _ := chainDaemon(t)
	d.sendMu.Lock()
	defer d.sendMu.Unlock()
	d.mu.Lock()
	for i := range d.st.Workspaces {
		if w := &d.st.Workspaces[i]; w.Name == "eng" {
			w.Lane.Stages = []model.StageStep{{Agent: "reviewer", Pane: d.agentPane(*w)}, {Agent: "qa"}}
		}
	}
	d.mu.Unlock()
	stageDone(t, d, "Looks odd.\nDONE", 0)
	if w := stageDone(t, d, "BLOCKED: no access to the logs", 0); w.Lane.HoldReason() != "no access to the logs" {
		t.Fatalf("hold %q", w.Lane.StageHold())
	}
	if w := stageDone(t, d, "Verdict: FIX\nDONE", 0); w.Lane.StageHold() != model.HoldNoAuthor {
		t.Fatalf("hold %q", w.Lane.StageHold())
	}
	if got := queueOf(d, "po"); len(got) != 2 || !strings.Contains(got[1], "no earlier stage can make it") {
		t.Fatalf("told %q", got)
	}
}

// TestStageFixWithoutAuthor: a FIX no stage can take does not go on to qa.
func TestStageFixWithoutAuthor(t *testing.T) {
	d, _, _, _ := chainDaemon(t)
	d.mu.Lock()
	for i := range d.st.Workspaces {
		if w := &d.st.Workspaces[i]; w.Name == "eng" {
			w.Lane.Stages = []model.StageStep{{Agent: "reviewer", Pane: d.agentPane(*w)}, {Agent: "qa"}}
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

// TestStageTooLongForWindows: a prompt that stays too long with its report cut
// fails the hand-off and says so, and a long diff stat is cut.
func TestStageTooLongForWindows(t *testing.T) {
	old := argvLimit
	t.Cleanup(func() { argvLimit = old })
	d, f, _, _ := chainDaemon(t)
	d.o.DiffStat = func(context.Context, string) (string, error) { return strings.Repeat("a.go +1 -1\n", 5000), nil }
	argvLimit = 300
	if w := stageDone(t, d, "Added cache.\nDONE", 0); w.Lane.PendingAdvance != nil || !strings.Contains(snapshot(d).Notice, "too long for a Windows command line") {
		t.Fatalf("lane %+v, notice %q", w.Lane, snapshot(d).Notice)
	}
	argvLimit = old
	stageDone(t, d, "Added cache.\nDONE", 1)
	if p := sentPrompt(f); strings.Count(p, "a.go +1 -1") > maxFixStat/11+1 || !strings.Contains(p, "[pitwall cut the last ") {
		t.Fatalf("a prompt of %d bytes", len(p))
	}
}

// TestStageReportAfterCrash: a hand-off resumed before its report was saved
// keeps the turn's own words, with an earlier turn's report before them.
func TestStageReportAfterCrash(t *testing.T) {
	d, f, _, _ := chainDaemon(t)
	w, eng, _ := worker(t, d)
	d.saveReport(eng, "An earlier turn.")
	must(t, d.advanceStage(t.Context(), w.ID, eng, 0, 1, "", "The last turn.\nDONE", false, false))
	inOrder(t, sentPrompt(f), "An earlier turn.", "The last turn.")
}

// TestStageSignOffLongReport: the sign-off form's short copy is not what the
// frontend gets.
func TestStageSignOffLongReport(t *testing.T) {
	d, f, _, _ := chainDaemon(t)
	d.mu.Lock()
	for i := range d.st.Workspaces {
		if w := &d.st.Workspaces[i]; w.Name == "eng" {
			w.Lane.Stages = []model.StageStep{{Agent: "designer", Pane: d.agentPane(*w)}, {Agent: "frontend"}}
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

// queueSome puts one message of each kind in the queue of the worker's pane,
// mid-turn, and returns the channel of the script's send --wait.
func queueSome(t *testing.T, d *Daemon) chan error {
	t.Helper()
	_, eng, prov := worker(t, d)
	must(t, d.agentEvent(t.Context(), proto.AgentEvent{Pane: eng, Provider: prov, Payload: []byte(`{"hook_event_name":"UserPromptSubmit","session_id":"sess-` + eng + `","prompt":"work"}`)}))
	must(t, d.send(proto.Send{Pane: eng, From: "po", Text: "Also cover the empty cache."}))
	d.mu.Lock()
	d.chatEnqueue(eng, session.QueuedInput{ID: "row", Text: "And the full one."}, letter{text: "And the full one.", quoted: []string{"a quoted file"}, plain: true, window: true, owner: prov})
	d.chatEnqueue(eng, session.QueuedInput{ID: "failed", Text: "It failed once.", Error: "not sent"}, letter{text: "It failed once.", plain: true, window: true, owner: prov})
	d.mail.queue[eng] = append(d.mail.queue[eng], letter{text: "From my phone.", plain: true, phone: 7, owner: prov}, letter{text: restartLine, plain: true})
	d.mu.Unlock()
	waited := make(chan error, 1)
	go func() {
		r, err := d.sendReport(context.Background(), proto.Send{Pane: eng, Text: "A script waits.", Wait: true, Timeout: 20 * time.Second})
		if err == nil && !r.Delivered {
			t.Errorf("send --wait: %+v", r)
		}
		waited <- err
	}()
	for !slices.Contains(queueOf(d, eng), "A script waits.") {
		time.Sleep(time.Millisecond)
	}
	return waited
}

// TestStageQueuedMessages: what waits for a stage goes at the end of the next
// one's first prompt, each with who sent it, and into neither pane.
func TestStageQueuedMessages(t *testing.T) {
	d, f, _, _ := chainDaemon(t)
	release := holdSends(t, d) // why: a phone message would steer the turn that still runs
	waited := queueSome(t, d)
	before := len(f.panes)
	stageDone(t, d, "Added cache.\nDONE", 1)
	release()
	_, rev, _ := worker(t, d)
	prompt := sentPrompt(f)
	inOrder(t, prompt, "Added cache.", "for the engineer you replace",
		"pitwall send @po", "Also cover the empty cache.",
		"message from the user]", "And the full one.", "a quoted file",
		"message from the user]", "From my phone.",
		"message from a script]", "A script waits.",
		"message from the user]", "It failed once.")
	if strings.Contains(prompt, restartLine) {
		t.Fatalf("the old session's restart line went along:\n%s", prompt)
	}
	if err := <-waited; err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)
	if got := f.panes[before-1].got() + f.panes[before].got(); got != "" || len(queueOf(d, rev)) != 0 {
		t.Fatalf("typed %q, queued %q", got, queueOf(d, rev))
	}
	if n := snapshot(d).Notice; strings.Contains(n, "ropped") || strings.Contains(n, "not delivered") {
		t.Fatalf("notice %q", n)
	}
}

// TestStageQueuedMessageUnfit: a message no prompt can carry is reported to
// the agent that sent it, or on the tab when no agent did.
func TestStageQueuedMessageUnfit(t *testing.T) {
	d, f, _, _ := chainDaemon(t)
	d.sendMu.Lock() // the note stays queued to read
	defer d.sendMu.Unlock()
	_, eng, prov := worker(t, d)
	must(t, d.agentEvent(t.Context(), proto.AgentEvent{Pane: eng, Provider: prov, Payload: []byte(`{"hook_event_name":"UserPromptSubmit","session_id":"s","prompt":"work"}`)}))
	must(t, d.send(proto.Send{Pane: eng, From: "po", Text: "Too long. " + strings.Repeat("x", maxFirstPrompt)}))
	must(t, d.send(proto.Send{Pane: eng, From: "po", Text: "This one fits."}))
	d.mu.Lock()
	d.chatEnqueue(eng, session.QueuedInput{ID: "row", Text: "See this."}, letter{text: "See this.", images: []string{"/tmp/a.png"}, plain: true, window: true, owner: prov})
	d.mu.Unlock()
	stageDone(t, d, "Added cache.\nDONE", 1)
	if p := sentPrompt(f); !strings.Contains(p, "This one fits.") || strings.Contains(p, "Too long.") || strings.Contains(p, "See this.") {
		t.Fatalf("prompt of %d bytes", len(p))
	}
	if got := queueOf(d, "po"); len(got) != 1 || !strings.Contains(got[0], "was not delivered") || !strings.Contains(got[0], "Too long.") {
		t.Fatalf("the sender got %q", got)
	}
	if n := snapshot(d).Notice; !strings.Contains(n, "not delivered: 2") {
		t.Fatalf("notice %q", n)
	}
}

// TestStageStartFailsKeepsQueue: messages stay with the old agent when the
// next one does not start.
func TestStageStartFailsKeepsQueue(t *testing.T) {
	d, _, _, _ := chainDaemon(t)
	d.sendMu.Lock()
	defer d.sendMu.Unlock()
	_, eng, prov := worker(t, d)
	must(t, d.agentEvent(t.Context(), proto.AgentEvent{Pane: eng, Provider: prov, Payload: []byte(`{"hook_event_name":"UserPromptSubmit","session_id":"s","prompt":"work"}`)}))
	must(t, d.send(proto.Send{Pane: eng, From: "po", Text: "Also cover the empty cache."}))
	d.o.StartPane = func(pane.Config) (Pane, error) { return nil, errors.New("no pty") }
	sendStopHook(t, d, eng, prov, "Added cache.\nDONE")
	w := waitWorkspaceStage(t, d, "eng", 0)
	if got := queueOf(d, eng); w.Lane.PendingAdvance != nil || !slices.Equal(got, []string{"Also cover the empty cache."}) {
		t.Fatalf("queued %q, lane %+v", got, w.Lane)
	}
}

// stopsOnLook is a pane whose agent ends its turn while deliver reads it.
type stopsOnLook struct {
	*fakePane
	look func()
}

func (p stopsOnLook) Snapshot() vt.Grid { p.look(); return p.fakePane.Snapshot() }

// TestStageDeliverRechecks: a hand-off that begins while deliver judges the
// pane keeps the message out of the agent about to be replaced.
func TestStageDeliverRechecks(t *testing.T) {
	d, f, _, _ := chainDaemon(t)
	_, eng, prov := worker(t, d)
	release := holdSends(t, d)
	sendStopHook(t, d, eng, prov, "Still at it.")
	d.mu.Lock()
	old := d.panes[eng].(*fakePane)
	var once sync.Once
	d.panes[eng] = stopsOnLook{old, func() {
		once.Do(func() {
			d.mu.Lock()
			d.stageAdvancing = map[string]bool{d.st.Panes[slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == eng })].WorkspaceID: true}
			d.mu.Unlock()
		})
	}}
	d.mail.queue[eng] = []letter{{from: "po", text: "Also cover the empty cache."}}
	d.live.hookAt[eng] = time.Now().Add(-time.Minute)
	delete(d.mail.typed, eng)
	d.mu.Unlock()
	release()
	d.deliver(eng)
	if got := queueOf(d, eng); old.got() != "" || len(got) != 1 {
		t.Fatalf("typed %q, queued %q, %d panes", old.got(), got, len(f.panes))
	}
}

// TestStageQueueSavedAfterState: the queue file keeps a handed-over message
// until the state with the prompt that has it is saved, so a crash between
// the two repeats it and never loses it.
func TestStageQueueSavedAfterState(t *testing.T) {
	d, _, _, _ := chainDaemon(t)
	d.o.Queues = filepath.Join(t.TempDir(), "queues.json")
	stopQueues(t, d)
	inFile := func() bool {
		b, _ := os.ReadFile(d.o.Queues)
		return strings.Contains(string(b), "Also cover the empty cache.")
	}
	var seen, early atomic.Bool
	_, eng, prov := worker(t, d)
	d.saveMu.Lock()
	d.o.Save = func(st model.State) error {
		d.saveQueues() // as another pane's change would
		if w, _ := workspaceByName(st, "eng"); w.Lane.StageIndex == 1 && !seen.Swap(true) {
			early.Store(!inFile())
		}
		return nil
	}
	d.saveMu.Unlock()
	must(t, d.agentEvent(t.Context(), proto.AgentEvent{Pane: eng, Provider: prov, Payload: []byte(`{"hook_event_name":"UserPromptSubmit","session_id":"s","prompt":"work"}`)}))
	must(t, d.send(proto.Send{Pane: eng, From: "po", Text: "Also cover the empty cache."}))
	d.saveQueues()
	if !inFile() {
		t.Fatal("the message was not saved")
	}
	stageDone(t, d, "Added cache.\nDONE", 1)
	if early.Load() {
		t.Fatal("the message left the queue file before the state was saved")
	}
	for end := time.Now().Add(5 * time.Second); inFile(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the message stays in the queue file")
		}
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
	cmd := startedPane(t, d2, rev).Cmd
	inOrder(t, cmd[len(cmd)-1], "The last thing.", "Also cover the empty cache.")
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
	fix(t, d, web.FleetFix{Target: "DEMO-1", Force: true, Review: strings.Repeat("A finding.\n", 4000) + "The last finding."})
	for name, last := range map[string]string{"wa.fix-report.md": "The last thing.\nDONE", "wa.fix-review.md": "The last finding."} {
		file := filepath.Join(d.o.StageReports, name)
		b, err := os.ReadFile(file)
		if err != nil || !strings.HasSuffix(strings.TrimSpace(string(b)), last) || !strings.Contains(sentPrompt(f), "The full text is in "+file) {
			t.Fatalf("%s: %d bytes, %v", name, len(b), err)
		}
	}
	inOrder(t, sentPrompt(f), "What to do:", "pitwall send @pa", "Mind the login test.")
}

// TestStageEndFromSplit: only the pane pitwall started for a stage ends it.
// A state file without its id, with a split, leaves it unknown: any DONE then
// holds the stage and the orchestrator is told, once, until a respawn.
func TestStageEndFromSplit(t *testing.T) {
	d, _, s, senv := chainDaemon(t)
	release := holdSends(t, d)
	stageDone(t, d, "Added cache.\nDONE", 1)
	w, rev, prov := worker(t, d)
	split := addSplit(t, d, w.ID)
	d.mu.Lock()
	if d.agentPane(w) != split {
		t.Fatal("the split is not the first agent")
	}
	d.mu.Unlock()
	sendStopHook(t, d, split, model.ProviderClaude, "Verdict: SHIP\nDONE")
	if w, _, _ = worker(t, d); w.Lane.StageIndex != 1 || w.Lane.StageHold() != "" || len(queueOf(d, "po")) != 0 {
		t.Fatalf("the split ended or held the stage: %+v", w.Lane)
	}
	saved := snapshot(d)
	sendStopHook(t, d, rev, prov, "Verdict: SHIP\nDONE")
	if w, _, _ = worker(t, d); w.Lane.CurrentStage() != "done" {
		t.Fatalf("the reviewer's own SHIP did not count: %+v", w.Lane)
	}
	release()

	d = restartStages(t, saved, s, senv, true)
	d.sendMu.Lock()
	defer d.sendMu.Unlock()
	sendStopHook(t, d, rev, prov, "Verdict: SHIP\nDONE")
	sendStopHook(t, d, split, model.ProviderClaude, "Verdict: SHIP\nDONE")
	w, _, _ = worker(t, d)
	if told := queueOf(d, "po"); w.Lane.StageIndex != 1 || w.Lane.StageHold() != model.HoldNoPane || len(told) != 1 || !strings.Contains(told[0], "respawn") {
		t.Fatalf("after a restart: %+v, told %q", w.Lane, told)
	}
	must(t, d.handle(t.Context(), proto.AgentEvent{Pane: rev, Provider: prov, Payload: []byte(`{"hook_event_name":"UserPromptSubmit","session_id":"r","prompt":"x"}`)}))
	must(t, d.respawnAs(t.Context(), proto.RespawnAs{Workspace: w.ID, Pane: rev, Preset: w.Lane.Driver}))
	w, _, _ = worker(t, d)
	own := w.Lane.Stages[1].Pane
	if own == "" || own == split || w.Lane.StageHold() != "" {
		t.Fatalf("after a respawn: %+v", w.Lane)
	}
	sendStopHook(t, d, own, prov, "Verdict: SHIP\nDONE")
	if w, _, _ = worker(t, d); w.Lane.CurrentStage() != "done" {
		t.Fatalf("the respawned reviewer's SHIP did not count: %+v", w.Lane)
	}
}

// TestStagePaneGone: with the stage's own pane exited, another agent's DONE
// holds an engineer's stage too.
func TestStagePaneGone(t *testing.T) {
	d, _, _, _ := chainDaemon(t)
	w, eng, _ := worker(t, d)
	split := addSplit(t, d, w.ID)
	d.mu.Lock()
	for i := range d.st.Panes {
		if d.st.Panes[i].ID == eng {
			d.st.Panes[i].Exited = true
		}
	}
	d.mu.Unlock()
	sendStopHook(t, d, split, model.ProviderClaude, "All good.\nDONE")
	if w, _, _ = worker(t, d); w.Lane.StageIndex != 0 || w.Lane.StageHold() != model.HoldNoPane {
		t.Fatalf("lane %+v", w.Lane)
	}
}

// restartStages is a daemon that starts from st, saved to disk; old drops the
// stages' pane ids first, as a pitwall that did not save them left it.
func restartStages(t *testing.T, st model.State, s *config.Settings, senv skills.Env, old bool, edit ...func(*Options)) *Daemon {
	t.Helper()
	st.Workspaces = slices.Clone(st.Workspaces)
	for i := range st.Workspaces {
		w := &st.Workspaces[i]
		w.Lane.Stages = slices.Clone(w.Lane.Stages)
		for j := range w.Lane.Stages {
			if old {
				w.Lane.Stages[j].Pane = ""
			}
		}
	}
	path := filepath.Join(t.TempDir(), "state.json")
	must(t, store.Save(path, st))
	d := newDaemonFromSavedState(t, path, s, allCLIs, senv, edit...)
	shortSends(t, d)
	d.mu.Lock()
	d.setProvider("po", model.ProviderClaude)
	d.mu.Unlock()
	return d
}

// TestStageEndAfterRestart: the pane pitwall started for a stage still ends it
// after a restart, and a split beside it still does not. A state file without
// the pane's id gives it back only to a tab's one agent pane.
func TestStageEndAfterRestart(t *testing.T) {
	for _, stage := range []string{"engineer", "one stage", "reviewer"} {
		for _, split := range []bool{false, true} {
			for _, old := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s, split %t, old state %t", stage, split, old), func(t *testing.T) {
					d, _, s, senv := chainDaemon(t)
					from, msg := 0, "Added cache.\nDONE"
					switch stage {
					case "one stage":
						d.mu.Lock()
						for i := range d.st.Workspaces {
							if l := &d.st.Workspaces[i].Lane; len(l.Stages) > 0 {
								l.Stages = l.Stages[:1]
							}
						}
						d.mu.Unlock()
					case "reviewer":
						stageDone(t, d, msg, 1)
						from, msg = 1, "Verdict: SHIP\nDONE"
					}
					w, own, prov := worker(t, d)
					sendStopHook(t, d, own, prov, "Still at it.") // its session is known, so it resumes
					other := ""
					if split {
						other = addSplit(t, d, w.ID)
					}
					d = restartStages(t, snapshot(d), s, senv, old)
					d.sendMu.Lock()
					defer d.sendMu.Unlock()
					if split && !old {
						sendStopHook(t, d, other, model.ProviderClaude, msg)
						if w, _, _ := worker(t, d); w.Lane.StageIndex != from || w.Lane.StageHold() != "" {
							t.Fatalf("the split ended or held the stage: %+v", w.Lane)
						}
					}
					sendStopHook(t, d, own, prov, msg)
					if split && old {
						if w, _, _ := worker(t, d); w.Lane.StageIndex != from || w.Lane.StageHold() != model.HoldNoPane {
							t.Fatalf("not held: %+v", w.Lane)
						}
						return
					}
					if w := waitWorkspaceStage(t, d, "eng", from+1); w.Lane.StageHold() != "" {
						t.Fatalf("held: %+v", w.Lane)
					}
				})
			}
		}
	}
}

// TestStagePaneReused: a failed resume leaves a shell under the stage's pane
// id. An agent the user starts there does not end the stage, over another
// restart too, and neither does one of another kind.
func TestStagePaneReused(t *testing.T) {
	for name, reuse := range map[string]func(p *model.Pane){
		"shell":         func(p *model.Pane) { p.Cmd, p.Held = nil, false },
		"another agent": func(p *model.Pane) { p.Cmd = []string{"opencode"} },
	} {
		for _, old := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, old state %t", name, old), func(t *testing.T) {
				d, _, s, senv := chainDaemon(t)
				_, eng, prov := worker(t, d)
				sendStopHook(t, d, eng, prov, "Still at it.")
				st := snapshot(d)
				i := slices.IndexFunc(st.Panes, func(p model.Pane) bool { return p.ID == eng })
				st.Panes = slices.Clone(st.Panes)
				reuse(&st.Panes[i])
				d = restartStages(t, st, s, senv, old)
				sendStopHook(t, d, eng, prov, "All good.\nDONE")
				if w, _, _ := worker(t, d); w.Lane.StageIndex != 0 || w.Lane.StageHold() != model.HoldNoPane {
					t.Fatalf("lane %+v", w.Lane)
				}
			})
		}
	}
}

// TestStageResumeWithSplit: a hand-off that a restart resumes replaces the
// stage's own pane and never the split before it. When that pane is gone or
// not known, the stage is held, the split stays and the parent is told.
func TestStageResumeWithSplit(t *testing.T) {
	for _, tc := range []string{"known", "gone", "old state"} {
		t.Run(tc, func(t *testing.T) {
			d, _, s, senv := chainDaemon(t)
			w, eng, prov := worker(t, d)
			sendStopHook(t, d, eng, prov, "Still at it.")
			split := addSplit(t, d, w.ID)
			sendStopHook(t, d, split, model.ProviderClaude, "Hello.")
			d.mu.Lock()
			d.workspace(w.ID).Lane.PendingAdvance = &model.StageAdvance{TargetIndex: 1, Report: "Added cache."}
			d.mu.Unlock()
			st := snapshot(d)
			if tc == "gone" {
				st.Panes = slices.DeleteFunc(slices.Clone(st.Panes), func(p model.Pane) bool { return p.ID == eng })
			}
			d = restartStages(t, st, s, senv, tc == "old state")
			release := holdSends(t, d)
			defer release()
			d.worktreeJobs.Wait()
			st = snapshot(d)
			w, _ = workspaceByName(st, "eng")
			has := func(id string) bool {
				return slices.ContainsFunc(st.Panes, func(p model.Pane) bool { return p.ID == id })
			}
			if !has(split) || w.Lane.PendingAdvance != nil {
				t.Fatalf("the split is there: %t; lane %+v", has(split), w.Lane)
			}
			if tc == "known" {
				if w.Lane.StageIndex != 1 || has(eng) {
					t.Fatalf("not handed on: %+v", w.Lane)
				}
				return
			}
			if w.Lane.StageIndex != 0 || w.Lane.StageHold() != model.HoldNoPane || st.WorkerLaneState(w) != model.LaneNeedsYou {
				t.Fatalf("not held: %+v", w.Lane)
			}
			if told := queueOf(d, "po"); len(told) != 1 || !strings.Contains(told[0], "could not go on") {
				t.Fatalf("told %q", told)
			}
		})
	}
}

// TestStagePhoneMessageOverCrash: a phone message that went into the next
// stage's prompt, or waits for the hand-off, is there again after a crash
// before the new state is saved.
func TestStagePhoneMessageOverCrash(t *testing.T) {
	d, _, s, senv := chainDaemon(t)
	d.o.Queues = filepath.Join(t.TempDir(), "queues.json")
	stopQueues(t, d)
	_, eng, prov := worker(t, d)
	sendStopHook(t, d, eng, prov, "Still at it.")
	d.sendMu.Lock()
	defer d.sendMu.Unlock()
	d.mu.Lock()
	d.mail.queue[eng] = []letter{{text: "From my phone.", quoted: []string{"a quoted file"}, plain: true, window: true, phone: 7, owner: prov}}
	d.mu.Unlock()
	var before model.State // what is on disk when the new state is about to be saved
	var queues []byte
	d.saveMu.Lock()
	d.o.Save = func(st model.State) error {
		w, _ := workspaceByName(st, "eng")
		switch {
		case w.Lane.PendingAdvance != nil:
			before = st
		case w.Lane.StageIndex == 1 && queues == nil:
			queues, _ = os.ReadFile(d.o.Queues)
		}
		return nil
	}
	d.saveMu.Unlock()
	d.o.DiffStat = func(context.Context, string) (string, error) { return "", d.saveState(false) }
	stageDone(t, d, "Added cache.\nDONE", 1)
	d.saveMu.Lock()
	defer d.saveMu.Unlock()
	if before.Workspaces == nil || !strings.Contains(string(queues), "From my phone.") {
		t.Fatalf("queue file at the save: %s", queues)
	}
	file := filepath.Join(t.TempDir(), "queues.json")
	must(t, os.WriteFile(file, queues, 0o600))
	d2 := restartStages(t, before, s, senv, false, func(o *Options) { o.Queues = file })
	stopQueues(t, d2)
	w := waitWorkspaceStage(t, d2, "eng", 1)
	cmd := startedPane(t, d2, w.Lane.Stages[1].Pane).Cmd
	inOrder(t, cmd[len(cmd)-1], "Added cache.", "message from the user]", "From my phone.", "a quoted file")
}

// designerStage makes the worker's running stage a designer's, with a frontend
// after it, ends it with DONE and names the open sign-off's spec.
func designerStage(t *testing.T, d *Daemon) (w model.Workspace, pane string) {
	t.Helper()
	w, pane, _ = worker(t, d)
	d.mu.Lock()
	d.workspace(w.ID).Lane.Stages = []model.StageStep{{Agent: "designer", Pane: pane}, {Agent: "frontend"}}
	d.mu.Unlock()
	w = stageDone(t, d, "Drew the modal.\nDONE", 0)
	if w.Lane.SignOff == nil {
		t.Fatalf("no sign-off: %+v", w.Lane)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	so := *w.Lane.SignOff
	so.Spec = "design/modal.md"
	d.workspace(w.ID).Lane.SignOff = &so
	return *d.workspace(w.ID), pane
}

// TestStageSignOffPaneLost: a sign-off that a restart finds without its stage's
// pane ends, open, dismissed or answered, so a fix round can run the stage
// again. The spec stays for the next stage.
func TestStageSignOffPaneLost(t *testing.T) {
	for _, tc := range []string{"old state", "dismissed", "build", "shell", "gone"} {
		t.Run(tc, func(t *testing.T) {
			d, _, s, senv := chainDaemon(t)
			w, own := designerStage(t, d)
			split := addSplit(t, d, w.ID)
			d.mu.Lock()
			switch l := &d.workspace(w.ID).Lane; tc {
			case "dismissed":
				l.SignOff.Dismissed = true
			case "build":
				l.PendingAdvance = &model.StageAdvance{TargetIndex: 1, Spec: l.SignOff.Spec, SignedOff: true}
			}
			d.mu.Unlock()
			st := snapshot(d)
			st.Panes = slices.Clone(st.Panes)
			i := slices.IndexFunc(st.Panes, func(p model.Pane) bool { return p.ID == own })
			switch tc {
			case "shell":
				st.Panes[i].Cmd, st.Panes[i].Held = nil, false
			case "gone":
				st.Panes = slices.Delete(st.Panes, i, i+1)
			}
			open, branch := tc != "shell" && tc != "gone", w.Branch
			d = restartStages(t, st, s, senv, open, func(o *Options) {
				o.Branch = func(context.Context, string) (string, bool) { return branch, true } // w.Path is no repository
			})
			release := holdSends(t, d)
			d.worktreeJobs.Wait()
			w, _ = workspaceByName(snapshot(d), "eng")
			if w.Lane.SignOff != nil || w.Lane.PendingAdvance != nil || w.Lane.StageHold() != model.HoldNoPane || w.Lane.SpecPath() != "design/modal.md" {
				t.Fatalf("after the restart: %+v", w.Lane)
			}
			if formOf(snapshot(d), stageSignOffFormID(w.ID)) != nil {
				t.Fatal("a form opened over another pane")
			}
			if told := queueOf(d, "po"); len(told) != 1 || !strings.Contains(told[0], "pitwall fleet fix") {
				t.Fatalf("told %q", told)
			}
			release()
			if !open { // the refusal says to close the tab first
				if _, _, err := d.fixFleet(t.Context(), web.FleetFix{Target: "@" + w.ID, Review: "Again."}); err == nil || !strings.Contains(err.Error(), "close the tab") {
					t.Fatalf("fix with the pane lost: %v", err)
				}
				closeWorker(d, w.ID)
			}
			tab, id := fix(t, d, web.FleetFix{Target: "@" + w.ID, Review: "Again.", Force: true})
			d.mu.Lock()
			w = *d.workspace(tab)
			d.mu.Unlock()
			if w.Lane.StageHold() != "" || w.Lane.Stages[0].Pane != id || open && !slices.ContainsFunc(snapshot(d).Panes, func(p model.Pane) bool { return p.ID == split }) {
				t.Fatalf("after the fix round: %+v", w.Lane)
			}
			_, _, prov := worker(t, d)
			sendStopHook(t, d, id, prov, "Drew it again.\nDONE")
			must(t, d.handle(t.Context(), proto.FormAnswer{ID: stageSignOffFormID(tab), Answers: `{"button":"build"}`}))
			w = waitWorkspaceStage(t, d, "eng", 1)
			cmd := startedPane(t, d, w.Lane.Stages[1].Pane).Cmd
			inOrder(t, cmd[len(cmd)-1], "design/modal.md", "Drew it again.")
		})
	}
}

// TestStageSignOffBuildSavesQueue: answering a sign-off with Build it saves the
// phone messages that wait for the hand-off, before the next agent starts.
func TestStageSignOffBuildSavesQueue(t *testing.T) {
	d, _, _, _ := chainDaemon(t)
	w, own := designerStage(t, d)
	d.sendMu.Lock()
	defer d.sendMu.Unlock()
	d.mu.Lock()
	d.mail.queue[own] = []letter{{text: "From my phone.", plain: true, window: true, phone: 7, owner: d.paneProvider(own)}}
	d.o.Queues = filepath.Join(t.TempDir(), "queues.json")
	d.mu.Unlock()
	stopQueues(t, d)
	var saved atomic.Bool
	d.o.DiffStat = func(context.Context, string) (string, error) {
		for end := time.Now().Add(5 * time.Second); !saved.Load() && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			b, _ := os.ReadFile(d.o.Queues)
			saved.Store(strings.Contains(string(b), "From my phone."))
		}
		return "", nil
	}
	must(t, d.handle(t.Context(), proto.FormAnswer{ID: stageSignOffFormID(w.ID), Answers: `{"button":"build"}`}))
	waitWorkspaceStage(t, d, "eng", 1)
	if !saved.Load() {
		t.Fatal("the hand-off ran with the phone message in no file")
	}
}

// TestStagePaneRespawnedByTmux: tmux respawn-pane keeps the pane's id, but what
// it starts is not the stage's: its SHIP neither ends the stage nor releases
// the merge hold, also after a restart. A respawn by pitwall counts.
func TestStagePaneRespawnedByTmux(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the tmux shim is Unix only")
	}
	for name, cmd := range map[string][]string{"agent": {"claude", "review"}, "shell": {"claude review"}} {
		for _, old := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, old state %t", name, old), func(t *testing.T) {
				d, _, s, senv := chainDaemon(t)
				stageDone(t, d, "Added cache.\nDONE", 1)
				w, rev, _ := worker(t, d)
				d.mu.Lock()
				i := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == rev })
				// why: the shim only respawns panes with this mark, as its own splits have.
				d.st.Panes[i].Env = append(slices.Clone(d.st.Panes[i].Env), "TMUX_PANE="+tmuxshim.ID("%", rev))
				d.workspace(w.ID).AutoMerge = model.AutoMerge{On: true, Hold: true, Why: sentBack}
				d.mu.Unlock()
				args := append([]string{"respawn-pane", "-kt", tmuxshim.ID("%", rev), "--"}, cmd...)
				if _, err := d.tmux(proto.Tmux{From: rev, Args: args, Env: []string{"PATH=/bin", "TMUX=/tmp/test,1,0", "PITWALL_SOCKET=/tmp/test"}}); err != nil {
					t.Fatal(err)
				}
				ship := func(when string) {
					t.Helper()
					sendStopHook(t, d, rev, model.ProviderClaude, "Verdict: SHIP\nDONE")
					if w, _, _ = worker(t, d); w.Lane.StageIndex != 1 || w.Lane.StageHold() != model.HoldNoPane || !w.AutoMerge.Hold {
						t.Fatalf("%s: lane %+v, merge %+v", when, w.Lane, w.AutoMerge)
					}
				}
				saved := snapshot(d)
				ship("before a restart")
				d = restartStages(t, saved, s, senv, old)
				ship("after a restart")

				must(t, d.respawnAs(t.Context(), proto.RespawnAs{Workspace: w.ID, Pane: rev, Preset: w.Lane.Driver}))
				w, own, prov := worker(t, d)
				if own == rev || w.Lane.StageHold() != "" {
					t.Fatalf("after a respawn by pitwall: %+v", w.Lane)
				}
				sendStopHook(t, d, own, prov, "Verdict: SHIP\nDONE")
				if w, _, _ = worker(t, d); w.Lane.CurrentStage() != "done" || w.AutoMerge.Hold {
					t.Fatalf("its SHIP did not count: lane %+v, merge %+v", w.Lane, w.AutoMerge)
				}
			})
		}
	}
}

// claudeReviewer is the worker's pane, made one that runs Claude, whose hooks
// the test sends.
func claudeReviewer(t *testing.T, d *Daemon) string {
	t.Helper()
	_, rev, _ := worker(t, d)
	d.mu.Lock()
	defer d.mu.Unlock()
	d.st.Panes[slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == rev })].Cmd[0] = "claude"
	return rev
}

// addSplit puts another Claude before the stage's pane in tab ws.
func addSplit(t *testing.T, d *Daemon, ws string) string {
	t.Helper()
	d.mu.Lock()
	defer d.mu.Unlock()
	id := newID()
	must(t, d.start(id, []string{"claude"}, "", model.PortBlock{}, nil))
	d.st.Panes = append(d.st.Panes, model.Pane{ID: id, WorkspaceID: ws, Cmd: []string{"claude"}})
	w := d.workspace(ws)
	w.Tabs = append([]model.Tab{{ID: newID(), Layout: &layout.Node{Pane: id}}}, w.Tabs...)
	d.setProvider(id, model.ProviderClaude)
	return id
}
