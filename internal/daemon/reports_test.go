package daemon

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/store"
)

func TestParseReport(t *testing.T) {
	for _, c := range []struct {
		name, msg  string
		status     model.ReportStatus
		line, body string
	}{
		{"done", "Fixed 4 gaps.\nSuite green.\n\nDONE", model.ReportDone, "Fixed 4 gaps.", "Fixed 4 gaps.\nSuite green."},
		{"blocked", "Built the parser.\nBLOCKED: needs the card's placement", model.ReportBlocked, "needs the card's placement", "Built the parser."},
		{"blocked bare", "Tried twice.\nBLOCKED", model.ReportBlocked, "Tried twice.", "Tried twice."},
		{"neither", "Still running the suite.", model.ReportProgress, "Still running the suite.", "Still running the suite."},
		{"trailing whitespace", "## Status\n**Shipped** the fix.\n  DONE  \n\n \t", model.ReportDone, "Shipped the fix.", "## Status\n**Shipped** the fix."},
		{"emphasis", "All green.\n**DONE**", model.ReportDone, "All green.", "All green."},
		{"quotes DONE mid-text", "The last line must say DONE.\nI have not checked CI yet.", model.ReportProgress, "The last line must say DONE.", "The last line must say DONE.\nI have not checked CI yet."},
		{"DONE inside a line", "Tests: DONE", model.ReportProgress, "Tests: DONE", "Tests: DONE"},
		{"not blocked", "BLOCKEDNESS is a word", model.ReportProgress, "BLOCKEDNESS is a word", "BLOCKEDNESS is a word"},
	} {
		s, line, body := parseReport(c.msg)
		if s != c.status || line != c.line || body != c.body {
			t.Errorf("%s: got %q %q %q, want %q %q %q", c.name, s, line, body, c.status, c.line, c.body)
		}
	}
}

// TestReportHeadline checks a card opens with what the worker did, not with
// the finished-and-committed line it often starts on, and that a line saying
// something is wrong is never taken for that opener.
func TestReportHeadline(t *testing.T) {
	for body, want := range map[string]string{
		"Status: complete. Split and duplicate now work on clips. It's committed locally as `bcba0b07` on `polish-regions`, not pushed.": "Split and duplicate now work on clips. It's committed locally as bcba0b07 on polish-regions, not pushed.",
		"Status: the context menu is finished and committed locally as `3cf65047`.":                                                      "The context menu is finished and committed locally as 3cf65047.",
		"Status: finished and committed locally on `polish-edit` as `a67e2ab2`. Nothing was pushed. All 10 views render the same.":       "All 10 views render the same.",
		"Status: finished and committed as `7ecacdb9` on `polish-timeline`, with nothing pushed. All 10 views match.":                    "All 10 views match.",
		"Done, committed as 4628dd50.\n\n- `fit` keeps the ratio":                                                                        "fit keeps the ratio",
		"## Status\nComplete.\n## Changes\nThe mixer has faders.":                                                                        "The mixer has faders.",
		"## Do not merge: CI failed\nUpdated the parser.":                                                                                "Do not merge: CI failed",
		"Status: `FAIL`. The parser is new.":                                                                                             "FAIL. The parser is new.",
		"Done, but `make test` is red. The parser is new.":                                                                               "Done, but make test is red. The parser is new.",
		"Status: not finished. The build fails.":                                                                                         "Not finished. The build fails.",
		"Status: finished, not committed. The hook fails.":                                                                               "Finished, not committed. The hook fails.",
		"Everything that works is already committed on `x` as `b1caf634`.":                                                               "Everything that works is already committed on x as b1caf634.",
		"Status: finished and committed as `4628dd50`.":                                                                                  "Status: finished and committed as 4628dd50.",
		"pitwall.toml has the new key.":                                                                                                  "pitwall.toml has the new key.",
		"完了しました。":                                                                                                                        "完了しました。",
		"":                                                                                                                               "",
	} {
		if got := reportHeadline(body); got != want {
			t.Errorf("reportHeadline(%q)\n got %q\nwant %q", body, got, want)
		}
	}
}

// stop ends a turn of pane's Claude with reply as its last message.
func stop(t *testing.T, d *Daemon, pane, reply string) {
	t.Helper()
	msg, _ := json.Marshal(reply)
	claudeHook(t, d, pane, `{"hook_event_name":"UserPromptSubmit","prompt":"go"}`)
	claudeHook(t, d, pane, `{"hook_event_name":"Stop","last_assistant_message":`+string(msg)+`}`)
}

func TestReportCards(t *testing.T) {
	s := fleetSettings()
	d, _ := fleetDaemon(t, time.Now(), &s)
	stop(t, d, "wa", "Opened PR #566 with the fix.\nDONE")
	got := snapshot(d).Reports["pa"]
	if len(got) != 1 {
		t.Fatalf("cards %+v, want one in the orchestrator's chat", snapshot(d).Reports)
	}
	if r := got[0]; r.Tab != "w" || r.Name != "fix-login" || r.PR != 566 || r.Status != model.ReportDone || r.Line != "Opened PR #566 with the fix." {
		t.Fatalf("card %+v", r)
	}
	// The same turn's Stop again (a hook sent twice) posts nothing new.
	d.mu.Lock()
	d.noteReport(d.st.Panes[1], "Opened PR #566 with the fix.\nDONE", "", time.Now())
	d.mu.Unlock()
	if n := len(snapshot(d).Reports["pa"]); n != 1 {
		t.Fatalf("%d cards after a repeated turn, want 1", n)
	}
	stop(t, d, "wa", "Rebased.\nBLOCKED: CI is red on main")
	stop(t, d, "wa", "Halfway there.")
	got = snapshot(d).Reports["pa"]
	if len(got) != 3 || got[1].Status != model.ReportBlocked || got[1].Line != "CI is red on main" || got[2].Status != model.ReportProgress {
		t.Fatalf("cards %+v, want Done, Blocked, In progress", got)
	}
	// The orchestrator's own turns post nothing.
	stop(t, d, "pa", "Merged it.\nDONE")
	if n := len(snapshot(d).Reports); n != 1 {
		t.Fatalf("%d chats have cards, want only the orchestrator's", n)
	}
}

func TestReportCardsCap(t *testing.T) {
	s := fleetSettings()
	d, _ := fleetDaemon(t, time.Now(), &s)
	for range maxReports + 5 {
		stop(t, d, "wa", "Step.")
	}
	got := snapshot(d).Reports["pa"]
	if len(got) != maxReports || got[len(got)-1].Turn != maxReports+5 {
		t.Fatalf("%d cards, last turn %d", len(got), got[len(got)-1].Turn)
	}
}

func TestWorkerIdleSurvivesReportEvictionAndRestart(t *testing.T) {
	s := fleetSettings()
	d, f := fleetDaemon(t, time.Now(), &s)
	d.mu.Lock()
	d.st.Panes[1].SessionID = "sess-wa"
	d.st.Workspaces = append(d.st.Workspaces, model.Workspace{
		ID: "w2", SessionID: "s", Name: "other", NameSet: true, Parent: "p", Path: "/r",
		Tabs: []model.Tab{{ID: "w2t", Layout: &layout.Node{Pane: "wb"}}}, ActiveTab: "w2t",
	})
	d.st.Panes = append(d.st.Panes, model.Pane{ID: "wb", WorkspaceID: "w2", Provider: model.ProviderClaude})
	d.mu.Unlock()
	claudeHook(t, d, "wb", `{"hook_event_name":"SessionStart","source":"startup"}`)

	stop(t, d, "wa", "Still checking the failure.")
	st := snapshot(d)
	w := *st.Workspace("w")
	if got := st.WorkerLaneState(w); got != model.LaneIdle {
		t.Fatalf("after progress turn: WorkerLaneState = %q, want idle", got)
	}
	histBefore := append([]model.WorkerEvent(nil), st.WorkerHistory["w"]...)
	if len(histBefore) == 0 || histBefore[len(histBefore)-1].State != model.LaneIdle {
		t.Fatalf("WorkerHistory after progress turn = %+v, want ending in idle", histBefore)
	}

	// Evict w's card from Reports by posting more than maxReports newer cards from w2.
	for range maxReports + 5 {
		stop(t, d, "wb", "Step.")
	}
	st = snapshot(d)
	if got := st.WorkerLaneState(*st.Workspace("w")); got != model.LaneIdle {
		t.Fatalf("after report eviction: WorkerLaneState = %q, want idle", got)
	}
	if got := st.WorkerHistory["w"]; len(got) != len(histBefore) || got[len(got)-1] != histBefore[len(histBefore)-1] {
		t.Fatalf("WorkerHistory changed after report eviction: got %+v, want %+v", got, histBefore)
	}

	// Persist state to disk and restart the daemon.
	statePath := filepath.Join(t.TempDir(), "state.json")
	d.mu.Lock()
	saved := d.saveSnapshot()
	d.mu.Unlock()
	if err := store.Save(statePath, saved); err != nil {
		t.Fatalf("store.Save: %v", err)
	}
	loaded, err := store.Load(statePath)
	if err != nil {
		t.Fatalf("store.Load: %v", err)
	}
	f2 := &fakes{statsCalls: map[string]int{}, saved: loaded}
	o := f2.options()
	o.Derive = agent.Derive
	o.Fleet = func() config.Settings { return s }
	d2, err := NewWith(o)
	if err != nil {
		t.Fatalf("NewWith restart: %v", err)
	}
	_ = f
	d2.mu.Lock()
	d2.recordWorkerHistory(time.Now().Add(time.Minute))
	d2.mu.Unlock()
	st2 := snapshot(d2)
	if got := st2.WorkerLaneState(*st2.Workspace("w")); got != model.LaneIdle {
		t.Fatalf("after restart: WorkerLaneState = %q, want idle", got)
	}
	if got := st2.WorkerHistory["w"]; len(got) != len(histBefore) || got[len(got)-1].State != model.LaneIdle || !got[len(got)-1].At.Equal(histBefore[len(histBefore)-1].At) {
		t.Fatalf("WorkerHistory after restart = %+v, want %+v", got, histBefore)
	}
}

func TestProgressTurnWithBackgroundTasksStaysIdle(t *testing.T) {
	s := fleetSettings()
	d, _ := fleetDaemon(t, time.Now(), &s)
	claudeHook(t, d, "wa", `{"hook_event_name":"UserPromptSubmit","prompt":"run build"}`)
	claudeHook(t, d, "wa", `{"hook_event_name":"Stop","last_assistant_message":"Started the build on box.","background_tasks":[{"type":"shell","status":"running"}]}`)

	// Simulate the background shell finishing several seconds after Stop so
	// SubagentStop's UpdatedAt is well past the Stop report timestamp.
	d.mu.Lock()
	for chat, rs := range d.st.Reports {
		for i := range rs {
			rs[i].At = rs[i].At.Add(-30 * time.Second)
		}
		d.st.Reports[chat] = rs
	}
	d.mu.Unlock()

	claudeHook(t, d, "wa", `{"hook_event_name":"SubagentStop","agent_id":"s1","agent_type":"","last_assistant_message":"memo","background_tasks":[]}`)
	st := snapshot(d)
	if a := d.activityOf("wa"); a.State != model.StateCompleted {
		t.Fatalf("after SubagentStop: activity state = %q, want completed", a.State)
	}
	if got := st.WorkerLaneState(*st.Workspace("w")); got != model.LaneIdle {
		t.Fatalf("after background SubagentStop on progress turn: WorkerLaneState = %q, want idle", got)
	}
}

func TestBlockedTurnReadsNeedsYou(t *testing.T) {
	s := fleetSettings()
	d, _ := fleetDaemon(t, time.Now(), &s)
	d.mu.Lock()
	d.st.Panes[1].SessionID = "sess-wa"
	d.mu.Unlock()

	stop(t, d, "wa", "Tried twice.\nBLOCKED: need API key")
	st := snapshot(d)
	if got := st.WorkerLaneState(*st.Workspace("w")); got != model.LaneNeedsYou {
		t.Fatalf("after BLOCKED turn: WorkerLaneState = %q, want needs-you", got)
	}
	if hist := st.WorkerHistory["w"]; len(hist) == 0 || hist[len(hist)-1].State != model.LaneNeedsYou {
		t.Fatalf("WorkerHistory after BLOCKED = %+v, want ending in needs-you", hist)
	}

	// Survives persistence and restart.
	statePath := filepath.Join(t.TempDir(), "state.json")
	d.mu.Lock()
	saved := d.saveSnapshot()
	d.mu.Unlock()
	if err := store.Save(statePath, saved); err != nil {
		t.Fatalf("store.Save: %v", err)
	}
	loaded, err := store.Load(statePath)
	if err != nil {
		t.Fatalf("store.Load: %v", err)
	}
	f2 := &fakes{statsCalls: map[string]int{}, saved: loaded}
	o := f2.options()
	o.Derive = agent.Derive
	o.Fleet = func() config.Settings { return s }
	d2, err := NewWith(o)
	if err != nil {
		t.Fatalf("NewWith restart: %v", err)
	}
	st2 := snapshot(d2)
	if got := st2.WorkerLaneState(*st2.Workspace("w")); got != model.LaneNeedsYou {
		t.Fatalf("after restart on BLOCKED turn: WorkerLaneState = %q, want needs-you", got)
	}

	// Starting a new turn clears BLOCKED; finishing with DONE reads done.
	claudeHook(t, d, "wa", `{"hook_event_name":"UserPromptSubmit","prompt":"try with key"}`)
	st = snapshot(d)
	if got := st.WorkerLaneState(*st.Workspace("w")); got != model.LaneWorking {
		t.Fatalf("after new prompt: WorkerLaneState = %q, want working", got)
	}
	claudeHook(t, d, "wa", `{"hook_event_name":"Stop","last_assistant_message":"Fixed.\nDONE"}`)
	st = snapshot(d)
	if got := st.WorkerLaneState(*st.Workspace("w")); got != model.LaneDone {
		t.Fatalf("after DONE turn: WorkerLaneState = %q, want done", got)
	}
}

func TestReportText(t *testing.T) {
	for msg, want := range map[string]string{
		"**Status.** ok\n\n- a\n- b\n\nDONE": "**Status.** ok\n\n- a\n- b",
		"still going\nmore":                  "still going\nmore",
		"DONE":                               "",
		"why\nBLOCKED: no key":               "why",
	} {
		if got := reportText(msg); got != want {
			t.Errorf("reportText(%q) = %q, want %q", msg, got, want)
		}
	}
}
