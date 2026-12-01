package main

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/remote"
)

// demo is the phone page's API over demo tabs: the real remote.Server,
// with tabs, a transcript and answers made up here, for screenshots and
// the emulator. Nothing in it is anyone's real work.
type demo struct {
	mu      sync.Mutex
	dir     string
	tabs    []remote.Tab
	feeds   map[string]*remote.Feed
	peeks   map[string][]remote.PeekLine
	changed chan struct{}
	next    uint64
	menus   map[string]bool // by pane, a menu on its screen that holds its queue
}

// serveDemo serves demo variant (0 or 1, two machines' worth) at addr and
// returns its server and a pairing code good for 10 minutes.
func serveDemo(addr string, variant int) (url, code string, err error) {
	dir, err := os.MkdirTemp("", "pitwall-phone-demo-")
	if err != nil {
		return "", "", err
	}
	d := &demo{dir: dir, changed: make(chan struct{})}
	if err := d.fill(variant); err != nil {
		return "", "", err
	}
	icons := &remote.Icons{}
	s := &remote.Server{Dir: dir, Version: "demo", Icons: icons,
		Items: func() []remote.Item { return nil },
		Tabs: func() []remote.Tab {
			tabs := d.list()
			for i := range tabs {
				tabs[i].Icon = icons.Of(tabs[i].Dir)
			}
			return tabs
		},
		Changed:     d.wait,
		ChatEntries: d.entries,
		ChatFeed:    d.feed,
		Send:        d.send,
		SendReport:  d.sendReport,
		Command:     d.command,
		Answer:      d.answer,
		Press:       d.press,
		FormAnswer:  d.formAnswer,
		Peek:        d.peek,
		Reply:       func(pane string, _ int64, text string) error { _, err := d.send(pane, text); return err },
		Screen:      d.screen,
		Key:         d.key,
		Stop:        d.stop,
		AwayDismiss: d.awayDismiss,

		NewOptions: d.newOptions,
		Start:      d.start,
		CloseTab:   d.closeTab,
		Restart:    d.restart,
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return "", "", err
	}
	go http.Serve(ln, s.Handler())
	code, err = remote.Pair(dir, "demo phone", time.Now())
	return "http://" + ln.Addr().String() + "/", code, err
}

// newOptions offers the demo's repos in session, every agent, and a preset.
func (d *demo) newOptions(session string) remote.NewOptions {
	d.mu.Lock()
	defer d.mu.Unlock()
	o := remote.NewOptions{Agents: remote.Agents([]config.AgentPreset{{Name: "Opus, high effort", Agent: "claude"}}, func(string) error { return nil })}
	for _, t := range d.tabs {
		if t.Dir != "" && (t.Session == session || session == "") && !slices.ContainsFunc(o.Folders, func(f remote.Folder) bool { return f.Path == t.Dir }) {
			o.Folders = append(o.Folders, remote.Folder{Path: t.Dir, Name: t.Repo, Git: true})
		}
	}
	return o
}

// start opens a made-up tab at the top of its session, idle at its prompt.
func (d *demo) start(n remote.NewTab) (tab, pane string, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.next++
	id := fmt.Sprintf("new%d", d.next)
	agent := n.Agent
	if strings.HasPrefix(agent, "preset:") {
		agent = "claude"
	}
	t := remote.Tab{ID: id, Branch: n.Branch, Dir: n.Dir, Repo: filepath.Base(n.Dir)}
	t.Pane, t.Tab, t.Session, t.Agent, t.At = "p-"+id, cmp.Or(n.Branch, filepath.Base(n.Dir)), cmp.Or(n.Session, "demo"), agent, time.Now().UnixNano()
	t.Provider, t.Send, t.Picker = model.Provider(agent), agent != remote.Terminal, agent == "claude"
	d.tabs = append([]remote.Tab{t}, d.tabs...)
	d.touch()
	return t.ID, t.Pane, nil
}

func (d *demo) closeTab(tab string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.tabs = slices.DeleteFunc(d.tabs, func(t remote.Tab) bool { return t.ID == tab })
	for i := range d.tabs {
		if len(d.tabs[i].Workers) > 0 {
			d.tabs[i].Workers = slices.DeleteFunc(slices.Clone(d.tabs[i].Workers), func(w remote.Worker) bool { return w.ID == tab })
		}
	}
	d.touch()
	return nil
}

func (d *demo) restart(pane string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	t, err := d.tab(pane)
	if err != nil || !t.Exited {
		return errors.New("that pane is still running")
	}
	t.Exited, t.ExitCode, t.State, t.Label = false, 0, "", ""
	t.Send, t.Picker = t.Agent != remote.Terminal, t.Agent == "claude"
	d.touch()
	return nil
}

func (d *demo) list() []remote.Tab {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.tabs)
}

func (d *demo) wait() <-chan struct{} {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.changed
}

// touch tells every stream the list changed. Callers hold d.mu.
func (d *demo) touch() {
	close(d.changed)
	d.changed = make(chan struct{})
}

func (d *demo) tab(pane string) (*remote.Tab, error) {
	i := slices.IndexFunc(d.tabs, func(t remote.Tab) bool { return t.Pane == pane })
	if i < 0 {
		return nil, fmt.Errorf("no running pane %s", pane)
	}
	return &d.tabs[i], nil
}

func busy(t *remote.Tab) bool {
	return t.State == string(model.StateWorking) || t.State == string(model.StatePendingApproval) || t.State == string(model.StateAwaitingInput)
}

// sendReport reports delivered vs queued and mirrors updates into parent Workers.
func (d *demo) sendReport(pane, text string) (remote.SendResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	t, err := d.tab(pane)
	if err != nil {
		return remote.SendResult{}, err
	}
	if !t.Send {
		return remote.SendResult{}, errors.New("the pane runs no agent pitwall knows")
	}
	d.next++
	queued := t.State == string(model.StateWorking) || t.State == string(model.StatePendingApproval)
	if t.State == string(model.StateAwaitingInput) {
		t.State, t.Label, t.Detail = string(model.StateWorking), "Working", ""
		queued = false
		d.updateWorkerLocked(t.ID, func(w *remote.Worker) {
			w.Group, w.Chip, w.State = model.WorkMoving, "working", model.LaneWorking
			w.ActivityState, w.Detail, w.Options, w.Buttons = string(model.StateWorking), "", nil, nil
			w.History = append(w.History, remote.WorkerEvent{State: model.LaneWorking, At: time.Now()})
		})
	} else if queued {
		t.Queued++
		row := remote.QueueRow{ID: fmt.Sprintf("q-%d", d.next), Text: text}
		t.Queue = append(t.Queue, row)
		d.updateWorkerLocked(t.ID, func(w *remote.Worker) {
			w.Queued++
			w.Queue = append(w.Queue, row)
		})
	} else if t.Transcript != "" {
		appendLines(t.Transcript, userLine(text))
		t.State, t.Label, t.Detail = string(model.StateWorking), "Working", ""
	}
	d.touch()
	if queued {
		return remote.SendResult{ID: d.next, Queued: true, Reason: t.Agent + " is busy"}, nil
	}
	return remote.SendResult{ID: d.next, Delivered: true}, nil
}

func (d *demo) updateWorkerLocked(id string, fn func(*remote.Worker)) {
	for i := range d.tabs {
		for j := range d.tabs[i].Workers {
			if d.tabs[i].Workers[j].ID == id {
				ws := slices.Clone(d.tabs[i].Workers)
				fn(&ws[j])
				d.tabs[i].Workers = ws
			}
		}
	}
}

func (d *demo) press(pane string, at int64, label string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	t, err := d.tab(pane)
	if err != nil {
		return err
	}
	t.State, t.Label, t.Detail = string(model.StateWorking), "Working", ""
	d.updateWorkerLocked(t.ID, func(w *remote.Worker) {
		w.Group, w.Chip, w.State = model.WorkMoving, "working", model.LaneWorking
		w.ActivityState, w.Detail, w.Buttons, w.Options = string(model.StateWorking), "", nil, nil
		w.History = append(w.History, remote.WorkerEvent{State: model.LaneWorking, At: time.Now()})
	})
	d.touch()
	return nil
}

func (d *demo) formAnswer(id, button string, cancel bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	for i := range d.tabs {
		for j := range d.tabs[i].Workers {
			if d.tabs[i].Workers[j].FormID == id {
				ws := slices.Clone(d.tabs[i].Workers)
				ws[j].FormID, ws[j].FormTitle, ws[j].FormButtons = "", "", nil
				ws[j].Group, ws[j].Chip, ws[j].State = model.WorkMoving, "working", model.LaneWorking
				ws[j].History = append(ws[j].History, remote.WorkerEvent{State: model.LaneWorking, At: time.Now()})
				d.tabs[i].Workers = ws
			}
		}
	}
	d.touch()
	return nil
}

func (d *demo) peek(tab, pane string) ([]remote.PeekLine, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if lines, ok := d.peeks[tab]; ok {
		return slices.Clone(lines), nil
	}
	if lines, ok := d.peeks[pane]; ok {
		return slices.Clone(lines), nil
	}
	return []remote.PeekLine{{Text: "Working on branch changes…", Tone: "muted"}}, nil
}

func (d *demo) feed(pane string) (*remote.Feed, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	f, ok := d.feeds[pane]
	return f, ok
}

// send queues text behind a turn, as the daemon does, or puts it in the
// transcript at once.
func (d *demo) send(pane, text string) (uint64, error) {
	res, err := d.sendReport(pane, text)
	return res.ID, err
}

// command takes /model, /effort and /mode only between turns, as the
// daemon does, with its words.
func (d *demo) command(pane, command string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	t, err := d.tab(pane)
	if err != nil {
		return err
	}
	if busy(t) {
		return errors.New("claude is working on a turn; try again when it waits at its input box")
	}
	what, value, _ := strings.Cut(strings.TrimPrefix(command, "/"), " ")
	switch {
	case what == "mode":
		t.Mode = value
	case what == "effort":
		t.Effort = value
	case t.Agent == string(model.ProviderAntigravity):
		t.Model = value
	case t.Transcript != "":
		appendLines(t.Transcript, assistantLine(demoModel(value), "Set model to "+value+"."))
	}
	d.touch()
	return nil
}

// entries is the agy tab's chat, which the daemon reads from agy's own
// transcript; false for the others, which the page reads itself.
func (d *demo) entries(pane string) ([]flow.Entry, string, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if t, err := d.tab(pane); err != nil || t.Agent != string(model.ProviderAntigravity) {
		return nil, "", false
	}
	return []flow.Entry{
		{Seq: 1, Kind: flow.EntryUser, Text: "Search takes two seconds on a cold start. Make the index load lazily."},
		{Seq: 2, Kind: flow.EntryTool, Tool: "Read", Arg: "internal/search/index.go", Done: true},
		{Seq: 3, Kind: flow.EntryAssistant, Text: "The index now loads on the first query, not at startup. A cold start takes 140 ms, and the first search 0.6 s."},
	}, "", true
}

func (d *demo) awayDismiss(pane string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if t, err := d.tab(pane); err == nil {
		t.Away = nil
		d.touch()
	}
}

func (d *demo) answer(pane string, at int64, allow bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	t, err := d.tab(pane)
	if err != nil {
		return err
	}
	if t.At != at || !t.Answer {
		return errors.New("that prompt is gone")
	}
	t.Answer, t.Detail, t.At = false, "", time.Now().UnixNano()
	t.State, t.Label = string(model.StateWorking), "Working"
	if !allow {
		t.State, t.Label = string(model.StateCompleted), "Done"
	}
	d.touch()
	return nil
}

// screen is pane's made-up screen: the autocompact dialog while its menu
// is up, else the agent at its prompt.
func (d *demo) screen(pane string) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	t, err := d.tab(pane)
	if err != nil {
		return "", err
	}
	if d.menus[pane] {
		return menuScreen, nil
	}
	return " ▐▛███▜▌   Claude Code v2.1.330\n▝▜█████▛▘  Opus 5.5 · Claude Max\n\n> " + t.Tab + "\n\n● " + t.Label + "\n\n────────────────────────────────────────\n> \n────────────────────────────────────────\n  ⏵⏵ accept edits on (shift+tab to cycle)", nil
}

// key answers the menu with Esc, Enter or a digit, which lets the queued
// message go in; other keys change nothing.
func (d *demo) key(pane, key string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	t, err := d.tab(pane)
	if err != nil {
		return err
	}
	if d.menus[pane] && (key == "esc" || key == "enter" || key == "1" || key == "2") {
		delete(d.menus, pane)
		t.Hold, t.HoldMenu, t.Queued = "", false, 0
		t.State, t.Label = string(model.StateWorking), "Working"
		d.touch()
	}
	return nil
}

// stop ends a working tab's turn.
func (d *demo) stop(pane string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	t, err := d.tab(pane)
	if err != nil {
		return err
	}
	if t.State == string(model.StateWorking) {
		t.State, t.Label, t.Detail = string(model.StateCompleted), "Interrupted", ""
		d.touch()
	}
	return nil
}

const menuScreen = ` ▐▛███▜▌   Claude Code v2.1.330
▝▜█████▛▘  Opus 5.5 · Claude Max
  ▘▘ ▝▝    ~/src/shop

> Tidy the cart tests

● Merged the three table tests into one and dropped the sleeps.

╭──────────────────────────────────────────────────────────╮
│ We recommend compacting earlier                          │
│                                                          │
│ Autocompact at 400k tokens?                              │
│                                                          │
│ ❯ 1. Yes, compact at 400k                                │
│   2. No, keep the default                                │
│                                                          │
│ Enter to confirm · esc not now                           │
╰──────────────────────────────────────────────────────────╯`

// demoModel is the id a Claude Code turn reports for a /model name.
func demoModel(name string) string {
	switch name {
	case "opus[1m]":
		return "claude-opus-5-5[1m]"
	case "default", "opus":
		return "claude-opus-5-5"
	case "fable":
		return "claude-fable-5-1"
	}
	return "claude-" + name + "-5-5"
}

func (d *demo) fill(variant int) error {
	now := time.Now()
	ago := func(m time.Duration) int64 { return now.Add(-m * time.Minute).UnixNano() }
	race, readme := filepath.Join(d.dir, "race.jsonl"), filepath.Join(d.dir, "readme.jsonl")
	if err := os.WriteFile(race, []byte(strings.Join(raceTranscript, "\n")+"\n"), 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(readme, []byte(strings.Join(readmeTranscript, "\n")+"\n"), 0o600); err != nil {
		return err
	}
	tab := func(id, session, group, name, agent, state, label, branch string, at int64) remote.Tab {
		t := remote.Tab{ID: id, Group: group, Branch: branch}
		t.Pane, t.Tab, t.Session, t.Agent, t.State, t.Label, t.At = "p-"+id, name, session, agent, state, label, at
		t.Provider = model.Provider(agent)
		t.Send = agent != "terminal"
		t.Picker = agent == "claude"
		if t.Picker {
			t.Models, t.Efforts, t.Modes, t.Mode = remote.Models, remote.Efforts, remote.ModesOf(t.Provider, "default"), "default"
		}
		return t
	}
	repos, err := d.repos()
	if err != nil {
		return err
	}
	in := func(t remote.Tab, repo string) remote.Tab {
		t.Repo, t.Dir = repo, repos[repo]
		return t
	}
	rate := tab("rate", "demo", "api", "Add rate limits", "codex", "pending-approval", "Approval", "feat/rate-limit", ago(1))
	rate.Detail, rate.Answer = "go test ./internal/limiter/...", true
	pr := tab("pr", "demo", "api", "Review the PR", "pi", "awaiting-input", "Input", "review/1.4", ago(2))
	pr.Detail, pr.Reply = "Should the review cover the docs changes too?", true
	fix := tab("fix", "demo", "", "Fix the checkout race", "claude", "working", "Working", "fix/checkout-race", ago(0))
	fix.Transcript, fix.Spinner = race, "Flibbertigibbeting… 11s · ↓ 789 tokens · thinking"
	doc := tab("doc", "demo", "", "Update the README", "claude", "completed", "Done", "docs/install", ago(12))
	doc.Transcript = readme
	tidy := tab("tidy", "demo", "", "Tidy the cart tests", "claude", "completed", "Done", "test/cart", ago(1))
	tidy.Transcript, tidy.Queued = readme, 1
	tidy.Hold, tidy.HoldMenu = "claude: a menu is open in the agent's terminal", true
	site := tab("site", "demo", "", "Port the docs site", "claude", "parked", "Parked", "docs/site", ago(60))
	logs := tab("logs", "demo", "", "server logs", "terminal", "", "", "main", ago(180))
	nightly := tab("nightly", "demo", "", "Run the nightly build", "claude", "exited", "Exited 1", "ci/nightly", ago(30))
	nightly.Exited, nightly.ExitCode, nightly.Send, nightly.Picker = true, 1, false, false
	nightly = in(nightly, "shop")
	certs := tab("certs", "infra", "", "Rotate the certs", "claude", "error", "Error", "ops/certs", ago(4))
	certs.Detail = "x509: certificate has expired"
	search := tab("search", "demo", "", "Speed up the search index", "antigravity", "completed", "Done", "perf/search", ago(6))
	search.Models = []string{"gemini-4-neon", "gemini-4-carbon", "gemini-4-argon", "gemini-3.8-flash", "claude-opus-5-5", "claude-sonnet-5-5"}
	search.Efforts, search.Modes = remote.AgyEfforts, remote.AgyModes
	search.Mode, search.Model, search.Effort = "auto", "Gemini 4 Neon", "high"
	search = in(search, "shop")
	search.Away = &model.Away{Chat: "p-search", Since: now.Add(-47 * time.Minute), At: now, Replies: 1, Turns: 1, Commands: 2,
		Edited: []string{"index.go"}, EditedN: 1, Tests: "passed", Item: "x", Seq: 2,
		Status: "The index now loads on the first query; cold start is 140 ms.", Needs: "Review the change, or say if the first query may take 0.6 s."}
	rate, pr, fix, doc, site, certs, tidy = in(rate, "api"), in(pr, "api"), in(fix, "shop"), in(doc, "docs"), in(site, "docs"), in(certs, "infra"), in(tidy, "shop")

	// Orchestrator tab with a Crew of 4 workers (question, working, CI, merged)
	// plus a running subagent so -demo 1 exercises the full phone Crew sheet.
	agoT := func(m time.Duration) time.Time { return now.Add(-m * time.Minute) }
	crewLead := in(tab("crew", "demo", "", "Ship the v1.4 release", "claude", "working", "Working", "release/1.4", ago(0)), "shop")
	crewLead.Transcript = race
	wAsk := in(tab("w-ask", "demo", "", "eng-3473-top-memory", "claude", "awaiting-input", "Input", "feat/top-memory", ago(4)), "shop")
	wAsk.Parent = "crew"
	wAsk.Detail, wAsk.Reply = "Should Top memory sit under Top CPU or replace swap?", true
	wAsk.Transcript = readme
	wWork := in(tab("w-work", "demo", "", "eng-3474-freeze-log", "codex", "working", "Working", "fix/freeze-log", ago(6)), "shop")
	wWork.Parent = "crew"
	wWork.Queued = 1
	wWork.Queue = []remote.QueueRow{{ID: "q-bench", Text: "Run benchmarks before opening PR"}}
	wCI := in(tab("w-ci", "demo", "", "eng-3475-ci-shards", "claude", "working", "CI running", "feat/ci-shards", ago(2)), "shop")
	wCI.Parent = "crew"
	wMerged := in(tab("w-merged", "demo", "", "eng-3471-theme-tokens", "claude", "completed", "Done", "feat/theme-tokens", ago(11)), "shop")
	wMerged.Parent = "crew"
	crewLead.Workers = []remote.Worker{
		{
			Worker:        model.Worker{ID: "w-ask", Name: "eng-3473-top-memory", Group: model.WorkNeedsYou, Chip: "1 for you", Since: agoT(4)},
			Pane:          "p-w-ask",
			Agent:         "claude",
			State:         model.LaneNeedsYou,
			StartedAt:     agoT(24),
			At:            ago(4),
			ActivityState: string(model.StateAwaitingInput),
			Detail:        "Should Top memory sit under Top CPU or replace swap?",
			Options:       []string{"Under Top CPU", "Replace swap"},
			PR: &remote.WorkerPR{
				Number: 619,
				State:  model.PROpen,
				Checks: []remote.WorkerCheck{{Name: "vet", State: model.CheckPass}},
			},
			History: []remote.WorkerEvent{
				{State: model.LaneWorking, At: agoT(24)},
				{State: model.LaneNeedsYou, At: agoT(4)},
			},
		},
		{
			Worker:    model.Worker{ID: "w-work", Name: "eng-3474-freeze-log", Group: model.WorkMoving, Chip: "working", Since: agoT(6), Host: "box"},
			Pane:      "p-w-work",
			Agent:     "codex",
			State:     model.LaneWorking,
			StartedAt: agoT(18),
			Queued:    1,
			Queue:     []remote.QueueRow{{ID: "q-bench", Text: "Run benchmarks before opening PR"}},
			History: []remote.WorkerEvent{
				{State: model.LaneWorking, At: agoT(18)},
			},
		},
		{
			Worker:    model.Worker{ID: "w-ci", Name: "eng-3475-ci-shards", Group: model.WorkMoving, Chip: "CI running", Since: agoT(2)},
			Pane:      "p-w-ci",
			Agent:     "claude",
			State:     model.LaneCI,
			StartedAt: agoT(28),
			PR: &remote.WorkerPR{
				Number: 617,
				State:  model.PROpen,
				Checks: []remote.WorkerCheck{
					{Name: "build", State: model.CheckPass},
					{Name: "vet", State: model.CheckPass},
					{Name: "race-tests", State: model.CheckPending},
				},
			},
			History: []remote.WorkerEvent{
				{State: model.LaneWorking, At: agoT(28)},
				{State: model.LaneCI, At: agoT(6)},
			},
		},
		{
			Worker:    model.Worker{ID: "w-merged", Name: "eng-3471-theme-tokens", Group: model.WorkDone, Chip: "merged", Since: agoT(11)},
			Pane:      "p-w-merged",
			Agent:     "claude",
			State:     model.LaneMerged,
			StartedAt: agoT(38),
			PR: &remote.WorkerPR{
				Number: 615,
				State:  model.PRMerged,
				Checks: []remote.WorkerCheck{{Name: "test", State: model.CheckPass}},
			},
			History: []remote.WorkerEvent{
				{State: model.LaneWorking, At: agoT(38)},
				{State: model.LaneCI, At: agoT(24)},
				{State: model.LanePROpen, At: agoT(18)},
				{State: model.LaneMerged, At: agoT(11)},
			},
		},
	}

	d.tabs = []remote.Tab{crewLead, wAsk, wWork, wCI, wMerged, rate, pr, fix, search, tidy, nightly, doc, site, logs, certs}
	if variant == 1 {
		deps := tab("deps", "main", "", "Bump the deps", "codex", "working", "Working", "chore/deps", ago(0))
		notes := tab("notes", "main", "", "Write the release notes", "claude", "awaiting-input", "Input", "docs/release", ago(3))
		notes.Detail, notes.Reply = "Should the notes name the contributors?", true
		lead := tab("lead", "demo", "", "Ship the v1.4 release", "claude", "working", "Working", "release/1.4", ago(0))
		tests := tab("tests", "demo", "", "Port the flaky tests", "codex", "working", "Working", "fix/flaky", ago(1))
		tests.Parent = "lead"
		lint := tab("lint", "demo", "", "Fix the lint errors", "claude", "pending-approval", "Approval", "fix/lint", ago(2))
		lint.Parent, lint.Detail, lint.Answer = "lead", "golangci-lint run ./...", true
		lead, tests, lint, deps, notes = in(lead, "shop"), in(tests, "shop"), in(lint, "shop"), in(deps, "api"), in(notes, "docs")
		d.tabs = []remote.Tab{lead, tests, lint, search, deps, notes}
	}
	// why: every daemon's ids are its own random ones; two demo servers in one app must not share any.
	tag := hex.EncodeToString(binary.BigEndian.AppendUint64(nil, rand.Uint64()))[:6]
	d.menus = map[string]bool{}
	d.feeds = map[string]*remote.Feed{}
	d.peeks = map[string][]remote.PeekLine{}
	for i := range d.tabs {
		origID := d.tabs[i].ID
		d.tabs[i].ID, d.tabs[i].Pane = tag+d.tabs[i].ID, tag+d.tabs[i].Pane
		if d.tabs[i].HoldMenu {
			d.menus[d.tabs[i].Pane] = true
		}
		if d.tabs[i].Parent != "" {
			d.tabs[i].Parent = tag + d.tabs[i].Parent
		}
		for j := range d.tabs[i].Workers {
			d.tabs[i].Workers[j].ID = tag + d.tabs[i].Workers[j].ID
			if d.tabs[i].Workers[j].Pane != "" {
				d.tabs[i].Workers[j].Pane = tag + d.tabs[i].Workers[j].Pane
			}
		}
		switch origID {
		case "crew":
			d.feeds[d.tabs[i].Pane] = &remote.Feed{
				Subagents: []remote.Subagent{
					{
						ID:     "sub-audit",
						Name:   "Audit hit targets",
						Type:   "Explore",
						Prompt: "Check 44dp hit targets and axis ticks across mobile sheets.",
						Start:  agoT(8),
						Latest: "Checking button dimensions in crewsheet.go.",
						Calls: []remote.SubagentCall{
							{Tool: "Grep", Arg: "crewHit", Time: agoT(7)},
							{Tool: "Read", Arg: "internal/ui/mobile/crewsheet.go", Time: agoT(6), Running: true},
						},
					},
					{
						ID:    "sub-stale",
						Name:  "Yesterday recon",
						Type:  "Explore",
						Start: now.Add(-20 * time.Hour),
						End:   now.Add(-19 * time.Hour),
					},
				},
				LastTurn: &remote.FeedTurn{
					Start:        agoT(15),
					LastActivity: agoT(2),
					Subagents:    []int{0},
				},
			}
		case "w-work":
			d.peeks[d.tabs[i].ID] = []remote.PeekLine{
				{Text: "Replaced the blocking flush in log writer with a bounded ring."},
				{Text: "Verifying no stalls under concurrent load."},
				{Text: "Running go test -race ./internal/ui/sidebar", Tone: "blue"},
			}
		case "w-ci":
			d.peeks[d.tabs[i].ID] = []remote.PeekLine{
				{Text: "Split slow tests across 4 CI shards and pushed PR #617."},
				{Text: "Waiting for race-tests check to complete.", Tone: "muted"},
			}
		case "w-merged":
			d.peeks[d.tabs[i].ID] = []remote.PeekLine{
				{Text: "PR #615 merged cleanly to main.", Tone: "green"},
			}
		}
	}
	return nil
}

func appendLines(path string, lines ...string) {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	f.WriteString(strings.Join(lines, "\n") + "\n")
}

func jsonLine(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func userLine(text string) string {
	return jsonLine(map[string]any{"type": "user", "timestamp": time.Now().UTC().Format(time.RFC3339),
		"message": map[string]any{"role": "user", "content": text}})
}

func assistantLine(modelID string, blocks ...any) string {
	content := make([]any, len(blocks))
	for i, b := range blocks {
		if s, ok := b.(string); ok {
			b = map[string]any{"type": "text", "text": s}
		}
		content[i] = b
	}
	return jsonLine(map[string]any{"type": "assistant", "timestamp": time.Now().UTC().Format(time.RFC3339),
		"message": map[string]any{"role": "assistant", "model": modelID, "content": content}})
}

func toolUse(id, name string, input map[string]any) map[string]any {
	return map[string]any{"type": "tool_use", "id": id, "name": name, "input": input}
}

func toolResult(id, out string, failed bool) string {
	return jsonLine(map[string]any{"type": "user", "timestamp": time.Now().UTC().Format(time.RFC3339),
		"message": map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": id, "content": out, "is_error": failed}}}})
}

const raceOut = `WARNING: DATA RACE
Write by goroutine 31:
  checkout.(*Cart).Add()
      cart.go:42 +0x64
Previous read by goroutine 30:
  checkout.(*Cart).Total()
      cart.go:57 +0x3c
FAIL  example.com/shop/internal/checkout`

const opus = "claude-opus-5-5"

var raceTranscript = []string{
	userLine("The checkout total is off under load. Find the race and fix it."),
	assistantLine(opus, "I'll run the test under the race detector first, then read the cart code it points at.",
		toolUse("t1", "Bash", map[string]any{"command": "go test -race -count=20 ./internal/checkout/"})),
	toolResult("t1", raceOut, true),
	assistantLine(opus, toolUse("t2", "Read", map[string]any{"file_path": "internal/checkout/cart.go"})),
	toolResult("t2", "package checkout\n\ntype Cart struct {\n\titems []Item\n}", false),
	assistantLine(opus, "Found it. `Add` appends to `c.items` while `Total` ranges over it, and neither takes a lock. The fix:\n\n1. Give `Cart` a `sync.Mutex`.\n2. Hold it in `Add`, `Remove` and `Total`.\n\n```go\nfunc (c *Cart) Total() int {\n\tc.mu.Lock()\n\tdefer c.mu.Unlock()\n\t...\n}\n```",
		toolUse("t3", "Edit", map[string]any{"file_path": "internal/checkout/cart.go", "old_string": "type Cart struct {", "new_string": "type Cart struct {\n\tmu sync.Mutex"})),
	toolResult("t3", "The file internal/checkout/cart.go has been updated.", false),
	assistantLine(opus, toolUse("t4", "Bash", map[string]any{"command": "go test -race -count=50 ./internal/checkout/"})),
}

var readmeTranscript = []string{
	userLine("Update the README's install steps for the new installer."),
	assistantLine(opus, "Done. The README now starts with `curl -fsSL https://example.com/get.sh | sh`, and the old manual steps moved under **Build from source**."),
}

// repos makes the demo's repos under d.dir, by name: api and shop with an
// SVG favicon, infra with a PNG one, docs with none, for its letter tile.
func (d *demo) repos() (map[string]string, error) {
	tile := image.NewNRGBA(image.Rect(0, 0, 32, 32))
	for i := range 32 * 32 {
		x, y := i%32, i/32
		c := color.NRGBA{R: 0x16, G: 0xa3, B: 0x4a, A: 0xff}
		if x >= 10 && x < 22 && y >= 10 && y < 22 {
			c = color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}
		}
		tile.SetNRGBA(x, y, c)
	}
	var infra bytes.Buffer
	if err := png.Encode(&infra, tile); err != nil {
		return nil, err
	}
	files := map[string]map[string][]byte{
		"api": {"public/favicon.svg": []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32"><rect width="32" height="32" rx="7" fill="#0ea5e9"/>` +
			`<path d="M12 9l-5 7 5 7M20 9l5 7-5 7" stroke="#fff" stroke-width="3" fill="none" stroke-linecap="round" stroke-linejoin="round"/></svg>`)},
		"shop": {"favicon.svg": []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32"><circle cx="16" cy="16" r="16" fill="#f59e0b"/>` +
			`<path d="M8 11h16l-2.5 11h-11z" fill="#fff"/></svg>`)},
		"infra": {"favicon.png": infra.Bytes()},
		"docs":  {},
	}
	out := map[string]string{}
	for name, fs := range files {
		root := filepath.Join(d.dir, "repos", name)
		fs[".git/HEAD"] = []byte("ref: refs/heads/main\n")
		for f, b := range fs {
			if err := os.MkdirAll(filepath.Dir(filepath.Join(root, f)), 0o700); err != nil {
				return nil, err
			}
			if err := os.WriteFile(filepath.Join(root, f), b, 0o600); err != nil {
				return nil, err
			}
		}
		out[name] = root
	}
	return out, nil
}
