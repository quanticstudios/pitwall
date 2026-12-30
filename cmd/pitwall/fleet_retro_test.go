package main

import (
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/fleet"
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
					Agent: "engineer", Respawns: 1, Fixes: 2, Result: model.PRMerged}},
				{ID: "DEMO-2", Ticket: "DEMO-2", Title: "Second", Workspace: "w2", Outcome: &model.FleetOutcome{Started: start.Add(time.Hour), UnknownCI: true}},
				{ID: "DEMO-3", Ticket: "DEMO-3", Workspace: "w3", Stack: "st", Outcome: &model.FleetOutcome{Started: start, Agent: "qa", Drivers: []string{"Neon"}}},
				{ID: "DEMO-4", Ticket: "DEMO-4", Workspace: "w4"},
				{ID: "DEMO-5", Ticket: "DEMO-5"},
				{ID: "landed", Ticket: "DEMO-99", Landed: start}, // no worker and nothing left to do: not in a retro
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
		return "", readRefused("no pane " + pane)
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
		one.RedCI != 2 || one.Respawns != 1 || one.ReviewRounds != 2 || one.FirstPRSeconds == nil || *one.FirstPRSeconds != 23*60 || one.Result != "merged" || one.PR != 11 {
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

	ws, _, err = collectRetro(retroState(start), "w0", start.Add(time.Minute), nil, read)
	if err != nil || len(ws) != 2 || ws[0].Ticket != "DEMO-2" || ws[1].Ticket != "DEMO-4" {
		t.Errorf("since keeps the later start and the unknown one: %+v, %v", ws, err)
	}
	if _, _, err := collectRetro(retroState(start), "w2", time.Time{}, nil, read); err == nil || !strings.Contains(err.Error(), "no fleet plan") {
		t.Errorf("a tab without a plan: %v", err)
	}
	broken := func(string) (string, error) { return "", io.EOF }
	if _, _, err := collectRetro(retroState(start), "w0", time.Time{}, nil, broken); err == nil {
		t.Error("a lost daemon must fail the collection, not read as reports that are gone")
	}
}

// TestRetroLocal: a local-only worker is not one that is missing a pull
// request, whether its plan or only its lane says so.
func TestRetroLocal(t *testing.T) {
	st := retroState(time.Now())
	st.PRs = nil
	st.Workspaces[1].Lane.Local = true   // DEMO-2
	st.Fleet["w0"].Tasks[3].Local = true // DEMO-4
	ws, _, err := collectRetro(st, "w0", time.Time{}, nil, func(string) (string, error) { return "DONE", nil })
	if err != nil || len(ws) != 4 || ws[0].Local || !ws[1].Local || !ws[3].Local {
		t.Fatalf("collected %+v, %v", ws, err)
	}
	var out strings.Builder
	printRetroFacts(&out, retroReport{Workers: []retroWorker{ws[1], ws[3]}})
	if s := out.String(); strings.Count(s, "local only, so no pull request\n") != 2 || strings.Contains(s, "first pull request") {
		t.Errorf("facts:\n%s", s)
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

// TestRetroNoteCommand pastes the printed command into every shell found
// here: the note arrives as one word and nothing in it runs.
func TestRetroNoteCommand(t *testing.T) {
	text := `-n $(touch pwned) "q" 'it'"'"'s' ` + "`touch pwned`" + ` ; touch pwned !! | ${HOME}` + "\n&& touch pwned\x1b[2J"
	b, err := json.Marshal(map[string]any{"proposals": []any{map[string]any{"kind": "note", "text": text, "tickets": []string{"DEMO-1"}}}})
	if err != nil {
		t.Fatal(err)
	}
	got, dropped, err := parseRetro(string(b), []retroWorker{{Ticket: "DEMO-1"}})
	if err != nil || len(got) != 1 {
		t.Fatalf("%+v, %q, %v", got, dropped, err)
	}
	note := got[0].Text
	if strings.HasPrefix(note, "-") || strings.ContainsAny(note, "\n\x1b") || got[0].Command != noteCommand(note, runtime.GOOS == "windows") {
		t.Fatalf("note %q, command %q", note, got[0].Command)
	}
	const add = "pitwall fleet notes add "
	args, ok := strings.CutPrefix(noteCommand(note, false), add)
	if !ok {
		t.Fatalf("command %q", noteCommand(note, false))
	}
	for _, name := range []string{"sh", "bash", "zsh", "fish"} {
		sh, err := exec.LookPath(name)
		if err != nil {
			continue
		}
		dir := t.TempDir()
		cmd := exec.Command(sh)
		cmd.Stdin = strings.NewReader(`printf '%s|' ` + args + "\n")
		cmd.Dir = dir
		out, err := cmd.Output()
		if err != nil || string(out) != note+"|" {
			t.Errorf("%s read %q for %q, %v", name, out, note, err)
		}
		if left, _ := os.ReadDir(dir); len(left) != 0 {
			t.Errorf("%s: the note ran a command: %v", name, left)
		}
	}

	for _, tc := range []struct {
		windows    bool
		text, want string
	}{
		{false, "don't", add + `'don'\''t'`},
		{false, `x\'; touch pwned; '`, ""}, // fish reads \' inside single quotes as a quote
		{false, `ends in \`, ""},
		{true, "don't", add + "'don''t'"},
		{true, "x'; calc; '", add + "'x''; calc; '''"},
		{true, "x\u2018\u2019\u201a\u201b; calc", add + "'x\u2018\u2018\u2019\u2019\u201a\u201a\u201b\u201b; calc'"}, // PowerShell ends a string at any of them
		{true, `C:\Users is slow`, add + `'C:\Users is slow'`},
		{true, "x & calc", ""}, // cmd.exe has no single quotes
		{true, `say "x"`, ""},
	} {
		if got := noteCommand(tc.text, tc.windows); got != tc.want {
			t.Errorf("windows %v, %q: %q, want %q", tc.windows, tc.text, got, tc.want)
		}
	}
	var out strings.Builder
	printRetroProposals(&out, retroReport{Proposals: []retroProposal{{Kind: "note", Text: `a\b`, Tickets: []string{"DEMO-1"}}}})
	if s := out.String(); !strings.Contains(s, `[note] a\b (DEMO-1)`) || !strings.Contains(s, "No command") || strings.Contains(s, "notes add") {
		t.Errorf("a note without a command prints %q", s)
	}
}

func TestRetroRepeatedNotes(t *testing.T) {
	start := time.Date(2026, 1, 2, 12, 0, 0, 0, time.Local)
	workers := []retroWorker{
		{Ticket: "DEMO-1", started: start, Report: "All done.\n\nTestSlowSocket failed once under load and passed alone."},
		{Ticket: "DEMO-2", started: start.Add(2 * time.Hour), Report: "Known gap: the shell here is zsh, so a variable before a colon is a modifier.\n\nTestSlowSocket is slow."},
		{Ticket: "DEMO-3", started: start},
		{Ticket: "DEMO-4", Report: "TestSlowSocket failed; nobody knows when this worker started."},
	}
	note := func(text string, at time.Time) fleet.Note {
		return fleet.Note{Text: text, Date: at.Format(time.DateOnly), Time: at.UTC()}
	}
	for _, tc := range []struct {
		name string
		note fleet.Note
		want []string
	}{
		{"before both, the same day", note("TestSlowSocket is flaky; rerun it alone", start.Add(-time.Minute)), []string{"DEMO-1", "DEMO-2"}},
		{"between them", note("TestSlowSocket is flaky; rerun it alone", start.Add(time.Hour)), []string{"DEMO-2"}},
		{"after both, the same day", note("TestSlowSocket is flaky; rerun it alone", start.Add(3*time.Hour)), nil},
		{"words, no names", note("The shell is zsh: a colon after a variable is a modifier", start.Add(-time.Hour)), []string{"DEMO-2"}},
		{"in no report", note("Chromium sockets need a short TMPDIR", start.Add(-time.Hour)), nil},
		{"no time, the day before", fleet.Note{Text: "TestSlowSocket is flaky", Date: "2026-01-01"}, []string{"DEMO-1", "DEMO-2"}},
		{"no time, the start day", fleet.Note{Text: "TestSlowSocket is flaky", Date: "2026-01-02"}, nil},
		{"no time or date", fleet.Note{Text: "TestSlowSocket is flaky"}, nil},
	} {
		got := repeatedNotes([]fleet.Note{tc.note}, workers)
		if len(tc.want) == 0 && len(got) != 0 || len(tc.want) != 0 && (len(got) != 1 || got[0].Note != tc.note.Text || !slices.Equal(got[0].Tickets, tc.want)) {
			t.Errorf("%s: %+v, want %q", tc.name, got, tc.want)
		}
	}
}

// TestRetroNotesRepo checks that the notes are those of the orchestrator's
// repository, whatever the current folder is.
func TestRetroNotesRepo(t *testing.T) {
	setHome(t, t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	plan, other, gone := gitRepo(t), gitRepo(t), filepath.Join(t.TempDir(), "gone")
	for dir, text := range map[string]string{plan: "the plan's note", other: "another repository's note"} {
		if _, err := fleet.SharedOf(filepath.Join(dir, ".git")).AddNote(text); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(other)
	st := model.State{
		Workspaces: []model.Workspace{{ID: "open", Path: plan}, {ID: "removed", Path: gone, RepoCommonDir: filepath.Join(plan, ".git")}, {ID: "none", Path: gone}},
		Closed:     []model.ClosedTab{{ID: "c", Tab: model.Workspace{ID: "closed", Path: plan}}},
	}
	for owner, want := range map[string]string{"open": "the plan's note", "removed": "the plan's note", "closed": "the plan's note", "none": "", "unknown": ""} {
		var got []string
		for _, n := range fleetNotes(st, owner) {
			got = append(got, n.Text)
		}
		if strings.Join(got, "|") != want {
			t.Errorf("%s: %q, want %q", owner, got, want)
		}
	}
	onHost = "box"
	defer func() { onHost = "" }()
	if got := fleetNotes(st, "open"); len(got) != 0 {
		t.Errorf("another machine's plan got this machine's notes: %+v", got)
	}
}
