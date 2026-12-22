package main

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/timelog"
)

// retroState is orchestrator w0's plan: a merged worker whose tab closed, an
// open one, one whose tab left the history, one that closed without a
// report, and one never started.
func retroState(start time.Time) model.State {
	leaf := func(pane string) []model.Tab { return []model.Tab{{ID: "t" + pane, Layout: &layout.Node{Pane: pane}}} }
	return model.State{
		Sessions: []model.Session{{ID: "s", Name: "main"}},
		Workspaces: []model.Workspace{
			{ID: "w0", SessionID: "s", Name: "lead", NameSet: true, Tabs: leaf("p0")},
			{ID: "w2", SessionID: "s", Name: "two", Parent: "w0", Tabs: leaf("p2"),
				Lane: model.Lane{Agent: "docs", Driver: "Opus", Model: "opus"}},
		},
		Panes: []model.Pane{
			{ID: "p0", WorkspaceID: "w0", Provider: model.ProviderClaude},
			{ID: "p2", WorkspaceID: "w2", Provider: model.ProviderClaude},
		},
		PRs: map[string]model.PR{"w2": {Number: 12, State: model.PROpen}},
		Closed: []model.ClosedTab{
			{ID: "c1", Tab: model.Workspace{ID: "w1", Lane: model.Lane{Agent: "engineer", Driver: "Sol", Model: "sol"}},
				Pane: model.Pane{ID: "p1", Provider: model.ProviderCodex}, PR: 11, FinishedWorker: true},
			{ID: "c4", Tab: model.Workspace{ID: "w4"}, Pane: model.Pane{ID: "p4", Provider: model.ProviderCodex}},
		},
		Fleet: map[string]model.FleetPlan{"w0": {
			Stacks: []model.FleetStack{{Name: "st", Branch: "st", PR: 9, Pull: &model.PR{Number: 9, State: model.PRMerged}}},
			Tasks: []model.FleetTask{
				{ID: "DEMO-1", Ticket: "DEMO-1", Title: "First", Workspace: "w1", Outcome: &model.FleetOutcome{
					Started: start, FirstPR: start.Add(23 * time.Minute), FailingHeads: []string{"a", "b"}, Drivers: []string{"Sol", "Sol"},
					Agent: "engineer", Respawns: 1, Result: model.PRMerged}},
				{ID: "DEMO-2", Ticket: "DEMO-2", Title: "Second", Workspace: "w2", Outcome: &model.FleetOutcome{Started: start.Add(time.Hour), UnknownCI: true}},
				{ID: "DEMO-3", Ticket: "DEMO-3", Workspace: "w3", Stack: "st", Outcome: &model.FleetOutcome{Started: start, Agent: "qa", Drivers: []string{"Neon"}}},
				{ID: "DEMO-4", Ticket: "DEMO-4", Workspace: "w4"},
				{ID: "DEMO-5", Ticket: "DEMO-5"},
			},
		}},
	}
}

func TestRetroCollect(t *testing.T) {
	start := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	secret := "ghp_" + strings.Repeat("a", 24)
	read := func(pane string) (string, error) {
		switch pane {
		case "p1":
			return "Fixed.\x1b[31m token " + secret + "\nENGINEER FINISHED", nil
		case "p2":
			return "HEAD" + strings.Repeat("x", 3*retroReportRunes) + "TAIL", nil
		}
		return "", errors.New("no pane " + pane)
	}
	events := []timelog.Event{
		{T: start.Add(time.Minute), Task: "DEMO-3", Tab: "w3", ModelName: "neon-high"},
		{T: start.Add(-time.Hour), Task: "DEMO-4", Tab: "other", ModelName: "wrong"},
	}
	ws, queued, err := collectRetro(retroState(start), "w0", time.Time{}, events, read)
	if err != nil || len(ws) != 4 || len(queued) != 1 || queued[0] != "DEMO-5" {
		t.Fatalf("collected %+v, queued %q, %v", ws, queued, err)
	}
	one := ws[0]
	if one.Ticket != "DEMO-1" || one.Title != "First" || one.Role != "engineer" || one.Model != "sol" || one.Preset != "Sol" || one.Tab != "closed" ||
		one.RedCI != 2 || one.Respawns != 1 || one.FirstPRSeconds == nil || *one.FirstPRSeconds != 23*60 || one.Result != "merged" || one.PR != 11 {
		t.Errorf("closed worker: %+v", one)
	}
	if strings.Contains(one.Report, secret) || strings.ContainsRune(one.Report, '\x1b') || !strings.Contains(one.Report, "Fixed.") || !strings.HasSuffix(one.Report, "ENGINEER FINISHED") {
		t.Errorf("report not redacted or cleaned: %q", one.Report)
	}
	two := ws[1]
	if two.Tab != "open" || two.Role != "docs" || two.Result != "open" || two.PR != 12 || !two.RedCIMore || two.FirstPRSeconds != nil {
		t.Errorf("open worker: %+v", two)
	}
	if n := len([]rune(two.Report)); n > retroReportRunes+100 || !strings.HasPrefix(two.Report, "HEAD") || !strings.HasSuffix(two.Report, "TAIL") {
		t.Errorf("report of %d runes is not cut in its middle", n)
	}
	if three := ws[2]; three.Tab != "gone" || three.Role != "qa" || three.Preset != "Neon" || three.Model != "neon-high" || three.Result != "merged" || three.Report != "" || three.ReportGone == "" {
		t.Errorf("worker past the history: %+v", three)
	}
	if four := ws[3]; four.Model != "" || four.Result != "none" || !strings.Contains(four.ReportGone, "closed") {
		t.Errorf("worker closed without a report: %+v", four)
	}

	if n := reviewRounds(struct{ Fixes int }{2}); n == nil || *n != 2 {
		t.Errorf("review rounds: %v", n)
	}
	if n := reviewRounds(struct{}{}); n != nil {
		t.Errorf("review rounds without the field: %d", *n)
	}

	ws, _, err = collectRetro(retroState(start), "w0", start.Add(time.Minute), nil, read)
	if err != nil || len(ws) != 2 || ws[0].Ticket != "DEMO-2" || ws[1].Ticket != "DEMO-4" {
		t.Errorf("since keeps the later start and the unknown one: %+v, %v", ws, err)
	}
	if _, _, err := collectRetro(retroState(start), "w2", time.Time{}, nil, read); err == nil || !strings.Contains(err.Error(), "no fleet plan") {
		t.Errorf("a tab without a plan: %v", err)
	}
	broken := func(string) (string, error) { return "", retroReadError{errors.New("EOF")} }
	if _, _, err := collectRetro(retroState(start), "w0", time.Time{}, nil, broken); err == nil {
		t.Error("a lost daemon must fail the collection, not read as reports that are gone")
	}
}

func TestRetroReply(t *testing.T) {
	workers := []retroWorker{{Ticket: "DEMO-1"}, {Ticket: "DEMO-2"}}
	one := func(kind, text, tickets string) string {
		return `{"kind":"` + kind + `","text":"` + text + `","tickets":[` + tickets + `]}`
	}
	good := one("rule", "Run gofmt before the push.", `"DEMO-1"`)
	for _, tc := range []struct {
		name, reply string
		want        int    // proposals kept
		dropped     string // in the reasons for the others
		err         string
	}{
		{"none", `{"proposals":[]}`, 0, "", ""},
		{"fenced", "```json\n{\"proposals\":[" + good + "]}\n```", 1, "", ""},
		{"prose", "I could not find anything.", 0, "", "no JSON"},
		{"cut off", `{"proposals":[` + good, 0, "", "malformed"},
		{"wrong shape", `{"proposals":"none"}`, 0, "", "malformed"},
		{"no list", `{"ideas":[]}`, 0, "", "no proposals list"},
		{"empty", "", 0, "", "no JSON"},
		{"oversized", `{"proposals":[` + good + `]}` + strings.Repeat(" ", retroReplyBytes), 0, "", "larger than"},
		{"unknown ticket", `{"proposals":[` + one("code", "Fix it.", `"DEMO-1","DEMO-9"`) + "," + good + `]}`, 1, "DEMO-9", ""},
		{"no ticket", `{"proposals":[` + one("code", "Fix it.", "") + `]}`, 0, "names no ticket", ""},
		{"unknown kind", `{"proposals":[` + one("shell", "rm -rf /", `"DEMO-1"`) + `]}`, 0, "kind", ""},
		{"blank text", `{"proposals":[` + one("code", " - ", `"DEMO-1"`) + `]}`, 0, "no text", ""},
		{"long text", `{"proposals":[` + one("code", strings.Repeat("x", retroProposalRunes+1), `"DEMO-1"`) + `]}`, 0, "longer than", ""},
		{"over five", `{"proposals":[` + strings.Repeat(good+",", 6) + good + `]}`, 5, "more than 5", ""},
	} {
		got, dropped, err := parseRetro(tc.reply, workers)
		if len(got) != tc.want || !strings.Contains(strings.Join(dropped, "\n"), tc.dropped) || (tc.dropped == "") != (len(dropped) == 0) {
			t.Errorf("%s: kept %+v, dropped %q", tc.name, got, dropped)
		}
		if tc.err == "" && err != nil || tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)) {
			t.Errorf("%s: %v, want an error with %q", tc.name, err, tc.err)
		}
	}
}

// TestRetroNoteCommand runs the printed command through a shell: the note
// arrives as one word and nothing in it runs.
func TestRetroNoteCommand(t *testing.T) {
	text := `-n $(touch pwned) "q" 'it'"'"'s' ` + "`touch pwned`" + ` ; touch pwned \ !! | ${HOME}` + "\n&& touch pwned\x1b[2J"
	b, err := json.Marshal(map[string]any{"proposals": []any{map[string]any{"kind": "note", "text": text, "tickets": []string{"DEMO-1"}}}})
	if err != nil {
		t.Fatal(err)
	}
	got, dropped, err := parseRetro(string(b), []retroWorker{{Ticket: "DEMO-1"}})
	if err != nil || len(got) != 1 {
		t.Fatalf("%+v, %q, %v", got, dropped, err)
	}
	args, ok := strings.CutPrefix(got[0].Command, "pitwall fleet notes add ")
	if !ok || strings.ContainsAny(got[0].Command, "\n\x1b") {
		t.Fatalf("command %q", got[0].Command)
	}
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh to parse the command with")
	}
	dir := t.TempDir()
	cmd := exec.Command(sh)
	cmd.Stdin = strings.NewReader(`printf '%s|' ` + args + "\n")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil || string(out) != got[0].Text+"|" || strings.HasPrefix(got[0].Text, "-") {
		t.Errorf("the shell read %q for %q, %v", out, got[0].Text, err)
	}
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Errorf("the note ran a command: %v", left)
	}
}

func TestRetroRepeatedNotes(t *testing.T) {
	start := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	workers := []retroWorker{
		{Ticket: "DEMO-1", started: start, Report: "All done.\n\nTestSlowSocket failed once under load and passed alone."},
		{Ticket: "DEMO-2", started: start, Report: "Known gap: the shell here is zsh, so a variable before a colon is a modifier."},
		{Ticket: "DEMO-3", started: start},
	}
	notes := []fleetNote{
		{Text: "TestSlowSocket is flaky; rerun it alone"},
		{Text: "The shell is zsh: a colon after a variable is a modifier"},
		{Text: "Chromium sockets need a short TMPDIR"},
		{Text: "TestSlowSocket flakes, added after they started", Date: "2026-01-03"},
	}
	got := repeatedNotes(notes, workers)
	if len(got) != 2 || got[0].Note != notes[0].Text || !slices.Equal(got[0].Tickets, []string{"DEMO-1"}) ||
		got[1].Note != notes[1].Text || !slices.Equal(got[1].Tickets, []string{"DEMO-2"}) {
		t.Errorf("repeated notes: %+v", got)
	}
	setHome(t, t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	if got := fleetNotes(); len(got) != 0 {
		t.Errorf("no notes store, but %+v", got)
	}
}
