package daemon

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/web"
)

const fleetActToken = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"

// actClient is a fleet.act connection to d.
func actClient(t *testing.T, d *Daemon) *wsClient {
	t.Helper()
	ws := &web.Server{
		Token:    func() (string, error) { return webToken, nil },
		FleetAct: func() (string, error) { return fleetActToken, nil },
		Chats:    chatHub{d}, Fleet: ctlHub{d},
	}
	hs := httptest.NewServer(ws.Handler())
	t.Cleanup(func() { ws.Close(); hs.Close() })
	c, welcome := dialWebToken(t, strings.TrimPrefix(hs.URL, "http://"), fleetActToken)
	if caps, _ := welcome["capabilities"].([]any); !slices.Contains(caps, any("answerWorker")) {
		t.Fatalf("welcome %v", welcome)
	}
	return c
}

// question reads what worker w asks, nil for nothing.
func (c *wsClient) question() map[string]any {
	c.t.Helper()
	r := c.call(map[string]any{"type": "readWorkerQuestion", "tab": "w"})
	if r["ok"] != true {
		c.t.Fatalf("readWorkerQuestion: %v", r)
	}
	q, _ := dataOf(r)["workerQuestion"].(map[string]any)
	return q
}

func optionLabels(q map[string]any) string {
	var out []string
	opts, _ := q["options"].([]any)
	for _, o := range opts {
		out = append(out, o.(map[string]any)["label"].(string))
	}
	return strings.Join(out, "|")
}

func agentScreen(t *testing.T, file string) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "agent", "testdata", file))
	must(t, err)
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

// TestWorkerQuestion: a fleet.act connection reads what a plain-tab worker
// asks and answers it once. An answer to a question that changed, was
// answered or is gone is refused, and types nothing.
func TestWorkerQuestion(t *testing.T) {
	s := fleetSettings()
	d, f := fleetDaemon(t, time.Now(), &s)
	c := actClient(t, d)
	p := f.pane(1) // wa, the worker's
	say := func(q any, extra map[string]any) map[string]any {
		frame := map[string]any{"type": "answerWorker", "tab": "w", "question": q}
		for k, v := range extra {
			frame[k] = v
		}
		return c.call(frame)
	}
	stale := func(q any, extra map[string]any) {
		t.Helper()
		before := p.got()
		if r := say(q, extra); r["code"] != "stale" {
			t.Fatalf("answer to %v: %v, want stale", q, r)
		}
		if got := p.got(); got != before {
			t.Fatalf("a refused answer typed %q", got[len(before):])
		}
	}

	// At its prompt it asks nothing, finished turn included.
	if q := c.question(); q != nil {
		t.Fatalf("an idle worker asks %v", q)
	}
	claudeHook(t, d, "wa", `{"hook_event_name":"UserPromptSubmit","prompt":"go"}`)
	claudeHook(t, d, "wa", `{"hook_event_name":"Stop"}`)
	stale("made-up", map[string]any{"text": "hello"})

	// An approval.
	setScreen(p, commandForm(" git push origin HEAD"))
	claudeHook(t, d, "wa", `{"hook_event_name":"PermissionRequest","tool_name":"Bash","tool_input":{"command":"git push origin HEAD"}}`)
	q := c.question()
	if q["kind"] != "approval" || !strings.HasPrefix(optionLabels(q), "Allow|Deny") || q["command"] != "git push origin HEAD" || q["text"] != false || q["pane"] != "wa" {
		t.Fatalf("approval %v", q)
	}
	if r := say(q["id"], map[string]any{"text": "yes"}); r["code"] != "invalid" || p.got() != "" {
		t.Fatalf("text for an approval: %v, typed %q", r, p.got())
	}
	if r := say(q["id"], map[string]any{"option": 9}); r["code"] != "invalid" || p.got() != "" {
		t.Fatalf("an option it lacks: %v, typed %q", r, p.got())
	}
	if r := say(q["id"], map[string]any{"option": 0}); r["ok"] != true {
		t.Fatalf("allow: %v", r)
	}
	if got := gotAfter(t, p, 0, 1); got != "1" {
		t.Fatalf("allow typed %q", got)
	}
	stale(q["id"], map[string]any{"option": 0}) // answered already, the prompt still drawn

	// A question on screen, then another in its place.
	setScreen(p, agentScreen(t, "claude-ask-single.txt"))
	claudeHook(t, d, "wa", `{"hook_event_name":"PreToolUse","tool_name":"AskUserQuestion","tool_input":{"questions":[{"question":"Which color?","options":[{"label":"Red (warm)"},{"label":"Blue (cool)"}]}]}}`)
	old := c.question()
	if old["kind"] != "question" || old["prompt"] != "Which color?" || optionLabels(old) != "Red (warm)|Blue (cool)" || old["text"] != true {
		t.Fatalf("question %v", old)
	}
	if r := say(old["id"], map[string]any{"action": "submit"}); r["code"] != "invalid" {
		t.Fatalf("submit on a single choice: %v", r)
	}
	setScreen(p, agentScreen(t, "claude-ask-multi.txt"))
	stale(old["id"], map[string]any{"option": 1})
	if q = c.question(); q["multi"] != true || q["submit"] != true {
		t.Fatalf("multi question %v", q)
	}
	n := len(p.got())
	if r := say(q["id"], map[string]any{"option": 1}); r["ok"] != true {
		t.Fatalf("tick: %v", r)
	}
	if got := gotAfter(t, p, n, 4); got != "\x1b[B " {
		t.Fatalf("tick typed %q", got)
	}

	// A form of buttons over the tab; one with fields is for the window.
	owner := &client{}
	must(t, d.openForm(owner, proto.OpenForm{Pane: "wa", ID: "f1", Spec: `<form title="Ship it?"><button id="go">Ship</button><button id="no" cancel>Stop</button></form>`}))
	q = c.question()
	if q["kind"] != "form" || q["prompt"] != "Ship it?" || optionLabels(q) != "Ship|Stop" {
		t.Fatalf("form %v", q)
	}
	r := say(q["id"], map[string]any{"option": 0})
	owner.mu.Lock()
	sent := slices.Clone(owner.msgs)
	owner.mu.Unlock()
	if r["ok"] != true || len(sent) != 1 || sent[0].(proto.FormAnswer).Answers != `{"button":"go"}` {
		t.Fatalf("form answer: %v, owner got %v", r, sent)
	}
	stale(q["id"], map[string]any{"option": 0})
	must(t, d.openForm(owner, proto.OpenForm{Pane: "wa", ID: "f2", Spec: `<form title="Why?"><input id="why"/><button id="go">Send</button></form>`}))
	if q = c.question(); q["kind"] != "form" || optionLabels(q) != "" || q["note"] == nil {
		t.Fatalf("form with fields %v", q)
	}

	// Only a worker's tab.
	for tab, code := range map[string]string{"p": "conflict", "gone": "not-found"} {
		if r := c.call(map[string]any{"type": "readWorkerQuestion", "tab": tab}); r["code"] != code {
			t.Fatalf("tab %s: %v, want %s", tab, r, code)
		}
		if r := c.call(map[string]any{"type": "answerWorker", "tab": tab, "question": "x", "text": "hi"}); r["code"] != code {
			t.Fatalf("answer to tab %s: %v, want %s", tab, r, code)
		}
	}
	if got := f.pane(0).got(); got != "" {
		t.Fatalf("the orchestrator's tab got %q", got)
	}
}

// TestWorkerAnswerUnchanged: when the question stays after the keys, the
// answer is an error and the same question takes no second one, whose keys
// a slow agent could give its next question. That next one can be answered.
func TestWorkerAnswerUnchanged(t *testing.T) {
	old := answerWait.set(100 * time.Millisecond)
	t.Cleanup(func() { answerWait.set(old) })
	s := fleetSettings()
	d, f := fleetDaemon(t, time.Now(), &s)
	c := actClient(t, d)
	p := f.pane(1)
	setScreen(p, agentScreen(t, "claude-ask-single.txt"))
	claudeHook(t, d, "wa", `{"hook_event_name":"PreToolUse","tool_name":"AskUserQuestion","tool_input":{"questions":[{"question":"Which color?","options":[{"label":"Red (warm)"},{"label":"Blue (cool)"}]}]}}`)
	answer := func() map[string]any {
		return c.call(map[string]any{"type": "answerWorker", "tab": "w", "question": c.question()["id"], "option": 0})
	}
	if r := answer(); r["code"] != "conflict" {
		t.Fatalf("ignored keys: %v", r)
	}
	typed := gotAfter(t, p, 0, 1)
	if r := answer(); r["code"] != "stale" || p.got() != typed {
		t.Fatalf("again: %v, typed %q after %q", r, p.got(), typed)
	}
	q := c.question()
	if q["note"] == nil || q["text"] != false || q["options"].([]any)[0].(map[string]any)["disabled"] != true {
		t.Fatalf("a question with an answer on its way: %v", q)
	}
	p.mu.Lock()
	p.screen = agentScreen(t, "claude-ask-second.txt")
	p.wrote = func() { p.screen = []string{"working"} }
	p.mu.Unlock()
	if r := answer(); r["ok"] != true {
		t.Fatalf("the next question: %v", r)
	}
}

// TestWorkerAnswerReplay: a box ticked and cleared again leaves the screen
// as it was, and the first answer sent once more is still refused. The
// question that is back can be answered under its new id.
func TestWorkerAnswerReplay(t *testing.T) {
	s := fleetSettings()
	d, f := fleetDaemon(t, time.Now(), &s)
	c := actClient(t, d)
	p := f.pane(1)
	clear := agentScreen(t, "claude-ask-3q-step2-multi.txt")
	ticked := strings.Split(strings.Replace(strings.Join(clear, "\n"), "1. [ ]", "1. [✔]", 1), "\n")
	setScreen(p, clear)
	claudeHook(t, d, "wa", `{"hook_event_name":"PreToolUse","tool_name":"AskUserQuestion","tool_input":{"questions":[{"question":"Which toppings?","multiSelect":true,"options":[{"label":"Cheese"},{"label":"Olives"},{"label":"Onion"}]}]}}`)
	tick := func(id any) map[string]any {
		return c.call(map[string]any{"type": "answerWorker", "tab": "w", "question": id, "option": 0})
	}
	first := c.question()["id"]
	if again := c.question()["id"]; again != first {
		t.Fatalf("an unchanged question went from %v to %v", first, again)
	}
	if r := tick(first); r["ok"] != true {
		t.Fatalf("tick: %v", r)
	}
	setScreen(p, ticked)
	if r := tick(c.question()["id"]); r["ok"] != true {
		t.Fatalf("clear: %v", r)
	}
	setScreen(p, clear)
	typed := gotAfter(t, p, 0, 2)
	if r := tick(first); r["code"] != "stale" || p.got() != typed {
		t.Fatalf("the first answer again: %v, typed %q after %q", r, p.got(), typed)
	}
	if r := tick(c.question()["id"]); r["ok"] != true {
		t.Fatalf("tick once more: %v", r)
	}
}

// TestWorkerQuestionIndex: steps count from 1, and one whose number the
// screen does not say has no index.
func TestWorkerQuestionIndex(t *testing.T) {
	s := fleetSettings()
	d, f := fleetDaemon(t, time.Now(), &s)
	c := actClient(t, d)
	setScreen(f.pane(1), agentScreen(t, "claude-ask-single.txt"))
	claudeHook(t, d, "wa", `{"hook_event_name":"PreToolUse","tool_name":"AskUserQuestion","tool_input":{"questions":[{"question":"Which color?","options":[{"label":"Red"},{"label":"Blue"}]}]}}`)
	for _, tc := range []struct {
		prov         model.Provider
		file         string
		index, total any
	}{
		{model.ProviderClaude, "claude-ask-single.txt", 1.0, 1.0},
		{model.ProviderClaude, "claude-ask-3q-step2-multi.txt", nil, 3.0},
		{model.ProviderClaude, "claude-ask-3q-review.txt", nil, 3.0},
		{model.ProviderCodex, "codex-ask-3q-step1.txt", 1.0, 3.0},
		{model.ProviderCodex, "codex-ask-3q-step2.txt", 2.0, 3.0},
		{model.ProviderAntigravity, "agy-ask-3q-step3.txt", 3.0, 3.0},
	} {
		d.mu.Lock()
		d.st.Panes[slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == "wa" })].Provider = tc.prov
		d.mu.Unlock()
		setScreen(f.pane(1), agentScreen(t, tc.file))
		if q := c.question(); q["index"] != tc.index || q["total"] != tc.total {
			t.Errorf("%s: question %v of %v, want %v of %v", tc.file, q["index"], q["total"], tc.index, tc.total)
		}
	}
}

// TestWebQueue: a fleet.act connection reorders, removes and starts
// queued tasks, and the daemon starts them in the new order.
func TestWebQueue(t *testing.T) {
	f := &fakes{statsCalls: map[string]int{}}
	o := f.options()
	o.MaxRunning = func() int { return 1 }
	d := newDaemon(t, o)
	ctx := context.Background()
	dir := t.TempDir()
	must(t, d.handle(ctx, proto.NewSession{Cwd: dir, Cmd: []string{"claude", "first"}}))
	must(t, d.handle(ctx, proto.AgentEvent{Pane: d.state().Panes[0].ID, Provider: model.ProviderClaude, Payload: []byte(model.StateWorking)}))
	for _, title := range []string{"one", "two", "three"} {
		must(t, d.handle(ctx, proto.NewTask{Task: model.Task{Dir: dir, Cmd: []string{"codex", title}}, Queue: true}))
	}
	d.mu.Lock()
	d.st.Tasks = append(d.st.Tasks, model.Task{ID: "other", SessionID: "elsewhere", Dir: dir, Cmd: []string{"codex", "x"}, NextStart: time.Now().Add(time.Hour)})
	d.mu.Unlock()
	c := actClient(t, d)
	ids := map[string]string{}
	titles := func() string {
		t.Helper()
		var out []string
		r := c.call(map[string]any{"type": "queueList"})
		rows, _ := dataOf(r)["tasks"].([]any)
		for _, row := range rows {
			row := row.(map[string]any)
			ids[row["title"].(string)] = row["id"].(string)
			out = append(out, row["title"].(string))
		}
		return strings.Join(out, " ")
	}
	do := func(typ, code string, frame map[string]any) {
		t.Helper()
		frame["type"] = typ
		if r := c.call(frame); code == "" && r["ok"] != true || code != "" && r["code"] != code {
			t.Fatalf("%s %v: %v, want %q", typ, frame, r, code)
		}
	}
	if got := titles(); got != "one two three" {
		t.Fatalf("queue %q", got)
	}
	do("queueMove", "", map[string]any{"task": ids["three"], "before": ids["one"]})
	do("queueMove", "", map[string]any{"task": ids["one"]})
	if got := titles(); got != "three two one" {
		t.Fatalf("after the moves %q", got)
	}
	do("queueMove", "", map[string]any{"task": ids["two"], "before": ids["two"]})
	do("queueMove", "not-found", map[string]any{"task": ids["two"], "before": "gone"})
	do("queueMove", "conflict", map[string]any{"task": ids["two"], "before": "other"})
	do("queueDrop", "", map[string]any{"task": ids["three"]})
	do("queueDrop", "not-found", map[string]any{"task": ids["three"]})
	if got := titles(); got != "two one" || len(d.state().Workspaces) != 1 {
		t.Fatalf("after the drop %q, %d tabs", got, len(d.state().Workspaces))
	}
	do("queueStart", "", map[string]any{"task": ids["one"]}) // past the limit, as Start now
	st := d.state()
	if got := titles(); got != "two" || len(st.Workspaces) != 2 || !slices.Equal(st.Panes[1].Cmd, []string{"codex", "one"}) {
		t.Fatalf("after the start %q, panes %+v", got, st.Panes)
	}
}

// TestWebRespawnAs: a fleet.act connection respawns a worker as another
// preset, and only a worker whose agent is the one it names.
func TestWebRespawnAs(t *testing.T) {
	s := fleetSettings()
	s.Presets = []config.AgentPreset{{Name: "Deep", Agent: "claude", Args: []string{"--model", "opus"}}}
	d, _ := fleetDaemon(t, time.Now(), &s)
	c := actClient(t, d)
	for _, tc := range [][4]string{{"p", "pa", "Deep", "conflict"}, {"w", "old", "Deep", "conflict"}, {"w", "wa", "Nope", "conflict"}, {"gone", "wa", "Deep", "not-found"}} {
		if r := c.call(map[string]any{"type": "respawnAs", "tab": tc[0], "pane": tc[1], "preset": tc[2]}); r["code"] != tc[3] {
			t.Fatalf("respawnAs %v: %v", tc, r)
		}
	}
	has := func(id string) bool {
		return slices.ContainsFunc(snapshot(d).Panes, func(p model.Pane) bool { return p.ID == id })
	}
	if !has("wa") || !has("pa") {
		t.Fatal("a refused respawn closed an agent")
	}
	if r := c.call(map[string]any{"type": "respawnAs", "tab": "@w", "pane": "wa", "preset": "Deep"}); r["ok"] != true {
		t.Fatalf("respawnAs: %v", r)
	}
	st := snapshot(d)
	if has("wa") || st.Workspace("w").Lane.Driver != "Deep" {
		t.Fatalf("after respawnAs: %+v", st.Workspace("w").Lane)
	}
}
