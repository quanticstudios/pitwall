package remote

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/crew"
	"github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
)

func TestWorkerJSONRoundTripAndBackwardCompat(t *testing.T) {
	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	w := Worker{
		Worker:    model.Worker{ID: "w1", Name: "eng-3482", Group: model.WorkNeedsYou, Chip: "1 for you", Since: now.Add(-4 * time.Minute)},
		Pane:      "p1",
		Agent:     "claude",
		Stage:     fleet.StageCI,
		Idle:      fleet.IdleSilent,
		State:     model.LaneNeedsYou,
		StartedAt: now.Add(-20 * time.Minute),
		History: []WorkerEvent{
			{State: model.LaneWorking, At: now.Add(-20 * time.Minute)},
			{State: model.LaneNeedsYou, At: now.Add(-4 * time.Minute)},
		},
		PR: &WorkerPR{
			Number: 617,
			State:  model.PROpen,
			Checks: []WorkerCheck{{Name: "test", State: model.CheckPending}},
		},
		Queued:        1,
		Queue:         []QueueRow{{ID: "q1", Text: "run benchmarks"}},
		At:            now.Add(-4 * time.Minute).UnixNano(),
		ActivityState: string(model.StatePendingApproval),
		Command:       "go test ./...",
		Answer:        true,
		Buttons:       []string{"Allow once"},
		FormID:        "f1",
		FormTitle:     "Deploy?",
		FormButtons:   []WorkerFormButton{{ID: "yes", Label: "Yes"}},
	}
	b, err := json.Marshal(w)
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatal(err)
	}
	if stage, ok := raw["stage"].(float64); !ok || int(stage) != int(fleet.StageCI) {
		t.Fatalf("wire JSON stage = %T(%v), want number %d", raw["stage"], raw["stage"], fleet.StageCI)
	}
	if idle, ok := raw["idle"].(string); !ok || idle != "silent" {
		t.Fatalf("wire JSON idle = %T(%v), want string \"silent\"", raw["idle"], raw["idle"])
	}
	var got Worker
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got.ID != "w1" || got.State != model.LaneNeedsYou || got.Stage != fleet.StageCI || got.Idle != fleet.IdleSilent || len(got.History) != 2 || got.PR == nil || got.PR.Number != 617 || got.At != w.At || !got.Answer {
		t.Fatalf("round-trip worker = %+v", got)
	}
	cw := got.ToCrew()
	if cw.State != model.LaneNeedsYou || len(cw.History) != 2 || cw.PR == nil || cw.PR.CI() != model.CheckPending || cw.Activity == nil || cw.Activity.Command != "go test ./..." {
		t.Fatalf("ToCrew = %+v", cw)
	}

	// Older daemon JSON with only model.Worker fields still decodes and infers lane state.
	oldJSON := `{"id":"w-old","name":"legacy","group":2,"chip":"CI running","since":"2026-12-01T14:50:00Z"}`
	var legacy Worker
	if err := json.Unmarshal([]byte(oldJSON), &legacy); err != nil {
		t.Fatal(err)
	}
	if legacy.ToCrew().State != model.LaneCI {
		t.Fatalf("legacy inferred state = %q, want ci", legacy.ToCrew().State)
	}
}

func TestInferLaneStateTable(t *testing.T) {
	cases := []struct {
		name  string
		group model.WorkGroup
		chip  string
		want  model.LaneState
	}{
		{"working", model.WorkMoving, "working", model.LaneWorking},
		{"ci running", model.WorkMoving, "CI running", model.LaneCI},
		{"pr open", model.WorkMoving, "PR open", model.LanePROpen},
		{"ready to merge", model.WorkMoving, "ready to merge", model.LanePROpen},
		{"review", model.WorkMoving, "review", model.LanePROpen},
		{"parked defaults idle", model.WorkMoving, "parked", model.LaneIdle},
		{"background defaults idle", model.WorkMoving, "background", model.LaneIdle},
		{"unknown defaults idle", model.WorkMoving, "unknown", model.LaneIdle},
		{"empty moving defaults idle", model.WorkMoving, "", model.LaneIdle},
		{"needs you question", model.WorkNeedsYou, "1 for you", model.LaneNeedsYou},
		{"needs you ci failed", model.WorkNeedsYou, "CI failed", model.LaneFailed},
		{"blocked", model.WorkBlocked, "error", model.LaneFailed},
		{"done merged", model.WorkDone, "merged", model.LaneMerged},
		{"done plain", model.WorkDone, "done", model.LaneDone},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := inferLaneState(model.Worker{Group: tc.group, Chip: tc.chip})
			if got != tc.want {
				t.Fatalf("inferLaneState(group=%v, chip=%q) = %q, want %q", tc.group, tc.chip, got, tc.want)
			}
		})
	}
}

func TestCrewHTTPRoutesAndFeedStream(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	code, err := Pair(dir, "phone", now)
	if err != nil {
		t.Fatal(err)
	}
	var pressed struct {
		pane, label string
		at          int64
	}
	var formed struct {
		id, button string
		cancel     bool
	}
	var asked struct {
		tab, pane string
	}
	ch := make(chan struct{})
	srv := &Server{
		Dir:   dir,
		now:   func() time.Time { return now },
		Items: func() []Item { return nil },
		Tabs: func() []Tab {
			return []Tab{{Item: Item{Pane: "lead", Tab: "Lead", Agent: "claude"}, ID: "ws-lead", Send: true}}
		},
		Changed: func() <-chan struct{} { return ch },
		ChatEntries: func(chat string) ([]flow.Entry, string, bool) {
			return []flow.Entry{{Seq: 1, Kind: flow.EntryUser, Text: "go"}}, "claude-opus", true
		},
		ChatFeed: func(chat string) (*Feed, bool) {
			f := flow.Feed{
				Turns: []flow.Turn{{Start: now.Add(-10 * time.Minute), Subagents: []int{1}}},
				Subagents: []flow.Subagent{
					{ID: "s-stale", Name: "yesterday", Start: now.Add(-20 * time.Hour), End: now.Add(-19 * time.Hour)},
					{ID: "s1", Name: "recon sk-123456789012345678901234567890", Type: "Explore", Model: "claude-opus sk-123456789012345678901234567890", Start: now.Add(-5 * time.Minute), Latest: "checked files"},
				},
			}
			return FeedFromFlowAt(f, now), true
		},
		Press: func(pane string, at int64, label string) error {
			pressed.pane, pressed.at, pressed.label = pane, at, label
			return nil
		},
		FormAnswer: func(id, button string, cancel bool) error {
			formed.id, formed.button, formed.cancel = id, button, cancel
			return nil
		},
		AskStatus: func(tab, pane string) error {
			asked.tab, asked.pane = tab, pane
			return nil
		},
		Peek: func(tab, pane string) ([]PeekLine, error) {
			return PeekLinesFromCrew([]crew.ScreenLine{{Text: "Running go test", Tone: crew.ToneBlue}}), nil
		},
		SendReport: func(pane, text string) (SendResult, error) {
			return SendResult{ID: 9, Queued: true, Reason: "claude is busy"}, nil
		},
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Pair to obtain token.
	resp, err := http.Post(ts.URL+"/api/pair", "application/json", strings.NewReader(`{"code":"`+code+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	var paired struct{ Token string }
	json.NewDecoder(resp.Body).Decode(&paired)
	resp.Body.Close()

	do := func(method, path, body string) *http.Response {
		req, _ := http.NewRequest(method, ts.URL+path, bytes.NewBufferString(body))
		req.Header.Set("Authorization", "Bearer "+paired.Token)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}

	// POST /api/press
	r := do("POST", "/api/press", `{"pane":"p1","at":"1234567890123456789","label":"Yes, allow"}`)
	r.Body.Close()
	if r.StatusCode != 200 || pressed.pane != "p1" || pressed.at != 1234567890123456789 || pressed.label != "Yes, allow" {
		t.Fatalf("press = status %d, got %+v", r.StatusCode, pressed)
	}

	// POST /api/form
	r = do("POST", "/api/form", `{"id":"f1","button":"ship","cancel":false}`)
	r.Body.Close()
	if r.StatusCode != 200 || formed.id != "f1" || formed.button != "ship" || formed.cancel {
		t.Fatalf("form = status %d, got %+v", r.StatusCode, formed)
	}

	// POST /api/ask-status
	r = do("POST", "/api/ask-status", `{"tab":"w1","pane":"p1"}`)
	r.Body.Close()
	if r.StatusCode != 200 || asked.tab != "w1" || asked.pane != "p1" {
		t.Fatalf("ask-status = status %d, got %+v", r.StatusCode, asked)
	}
	r = do("POST", "/api/ask-status", `{}`)
	r.Body.Close()
	if r.StatusCode != 400 {
		t.Fatalf("empty ask-status = status %d, want 400", r.StatusCode)
	}

	// GET /api/peek
	r = do("GET", "/api/peek?tab=w1&pane=p1", "")
	var peekOut struct{ Lines []PeekLine }
	json.NewDecoder(r.Body).Decode(&peekOut)
	r.Body.Close()
	if r.StatusCode != 200 || len(peekOut.Lines) != 1 || peekOut.Lines[0].Text != "Running go test" || peekOut.Lines[0].Tone != "blue" {
		t.Fatalf("peek = status %d, %+v", r.StatusCode, peekOut)
	}

	// POST /api/send returns id + queued/reason.
	r = do("POST", "/api/send", `{"pane":"p1","text":"hi"}`)
	var sendOut SendResult
	json.NewDecoder(r.Body).Decode(&sendOut)
	r.Body.Close()
	if r.StatusCode != 200 || sendOut.ID != 9 || !sendOut.Queued || sendOut.Reason != "claude is busy" {
		t.Fatalf("send = status %d, %+v", r.StatusCode, sendOut)
	}

	// GET /api/stream?pane=lead emits hello (press/form/peek=true) and feed.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", ts.URL+"/api/stream?pane=lead", nil)
	req.Header.Set("Authorization", "Bearer "+paired.Token)
	sr, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer sr.Body.Close()
	sc := bufio.NewScanner(sr.Body)
	var gotHello map[string]any
	var gotFeed Feed
	var ev string
	for sc.Scan() {
		line := sc.Text()
		if s, ok := strings.CutPrefix(line, "event: "); ok {
			ev = s
		} else if s, ok := strings.CutPrefix(line, "data: "); ok {
			switch ev {
			case "hello":
				json.Unmarshal([]byte(s), &gotHello)
			case "feed":
				json.Unmarshal([]byte(s), &gotFeed)
				cancel()
			}
		}
	}
	if gotHello["press"] != true || gotHello["form"] != true || gotHello["peek"] != true || gotHello["askStatus"] != true {
		t.Fatalf("hello capabilities = %+v", gotHello)
	}
	if len(gotFeed.Subagents) != 1 || gotFeed.Subagents[0].ID != "s1" {
		t.Fatalf("feed subagents = %+v, want only kept s1 (stale filtered before wire)", gotFeed.Subagents)
	}
	if gotFeed.LastTurn == nil || len(gotFeed.LastTurn.Subagents) != 1 || gotFeed.LastTurn.Subagents[0] != 0 {
		t.Fatalf("feed LastTurn.Subagents = %+v, want remapped [0]", gotFeed.LastTurn)
	}
	if strings.Contains(gotFeed.Subagents[0].Name, "sk-1234567890") {
		t.Fatalf("feed did not redact secret in Name: %q", gotFeed.Subagents[0].Name)
	}
	if strings.Contains(gotFeed.Subagents[0].Model, "sk-1234567890") {
		t.Fatalf("feed did not redact secret in Model: %q", gotFeed.Subagents[0].Model)
	}
	if !strings.Contains(gotFeed.Subagents[0].Model, "claude-opus") {
		t.Fatalf("feed dropped model prefix during redaction: %q", gotFeed.Subagents[0].Model)
	}
	items := crew.BuildItems(nil, gotFeed.ToFlow(), now)
	if len(items) != 1 || items[0].Subagent == nil || items[0].Subagent.ID != "s1" {
		t.Fatalf("crew.BuildItems from remote.Feed = %+v, want only s1", items)
	}
}

func TestFeedResendsAfterMidStreamReset(t *testing.T) {
	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	entries := []flow.Entry{
		{Seq: 1, Kind: flow.EntryUser, Text: "first"},
		{Seq: 2, Kind: flow.EntryAssistant, Text: "second"},
	}
	feed := &Feed{Subagents: []Subagent{{ID: "s1", Name: "audit", Start: now.Add(-2 * time.Minute)}}}
	srv := &Server{
		ChatEntries: func(string) ([]flow.Entry, string, bool) { return entries, "claude-opus", true },
		ChatFeed:    func(string) (*Feed, bool) { return feed, true },
	}
	tabs := []Tab{{Item: Item{Pane: "lead", Tab: "Lead", Agent: "claude"}, ID: "ws-lead"}}
	var v chatView
	var events []string
	send := func(ev string, _ any) bool {
		events = append(events, ev)
		return true
	}

	// Initial poll sends reset + feed.
	if !srv.chatEvents(&v, tabs, "lead", send) {
		t.Fatal("initial chatEvents returned false")
	}
	// Second poll with unchanged entries & feed sends nothing.
	events = nil
	if !srv.chatEvents(&v, tabs, "lead", send) {
		t.Fatal("steady chatEvents returned false")
	}
	if len(events) != 0 {
		t.Fatalf("steady poll emitted %v, want none", events)
	}

	// Entries shrink (mid-stream reset) with unchanged feed must re-send feed after reset.
	entries = []flow.Entry{{Seq: 1, Kind: flow.EntryUser, Text: "restarted"}}
	events = nil
	if !srv.chatEvents(&v, tabs, "lead", send) {
		t.Fatal("reset chatEvents returned false")
	}
	if len(events) != 2 || events[0] != "reset" || events[1] != "feed" {
		t.Fatalf("mid-stream reset events = %v, want [reset feed]", events)
	}
}

func TestTabButtonsAndAlwaysAllowPress(t *testing.T) {
	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	st := model.State{
		Sessions: []model.Session{{ID: "s", Name: "work"}},
		Workspaces: []model.Workspace{
			{ID: "w1", SessionID: "s", Label: "worker", Tabs: []model.Tab{{ID: "t1", Layout: &layout.Node{Pane: "p1"}}}, ActiveTab: "t1"},
			{ID: "w2", SessionID: "s", Label: "exited", Tabs: []model.Tab{{ID: "t2", Layout: &layout.Node{Pane: "p2"}}}, ActiveTab: "t2"},
		},
		Panes: []model.Pane{
			{ID: "p1", WorkspaceID: "w1", Provider: model.ProviderClaude},
			{ID: "p2", WorkspaceID: "w2", Provider: model.ProviderClaude, Exited: true},
		},
		Activities: []model.Activity{
			{PaneID: "p1", WorkspaceID: "w1", Provider: model.ProviderClaude, State: model.StatePendingApproval, Detail: "Bash: go test", Buttons: []string{agent.AllowAlways}, UpdatedAt: now},
			{PaneID: "p2", WorkspaceID: "w2", Provider: model.ProviderClaude, State: model.StatePendingApproval, Buttons: []string{agent.AllowAlways}, UpdatedAt: now},
		},
	}

	tabs := Tabs(st, nil)
	if len(tabs) != 2 {
		t.Fatalf("tabs = %d, want 2", len(tabs))
	}
	if !tabs[0].Answer || !slices.Equal(tabs[0].Buttons, []string{agent.AllowAlways}) {
		t.Fatalf("live tab = %+v, want Answer=true and Buttons=[Allow always]", tabs[0])
	}
	if tabs[1].Answer || len(tabs[1].Buttons) != 0 {
		t.Fatalf("exited tab = %+v, want Answer=false and no Buttons", tabs[1])
	}
	items := Items(st)
	if len(items) == 0 || !slices.Equal(items[0].Buttons, []string{agent.AllowAlways}) {
		t.Fatalf("items = %+v, want Buttons=[Allow always]", items)
	}

	// Phone crew worker converts to QuestionOptions with Always allow third,
	// whose SendText routes through POST /api/press.
	rw := Worker{
		Worker:        model.Worker{ID: "w1", Name: "worker", Group: model.WorkNeedsYou},
		Pane:          "p1",
		Agent:         string(model.ProviderClaude),
		State:         model.LaneNeedsYou,
		At:            now.UnixNano(),
		ActivityState: string(model.StatePendingApproval),
		Command:       "go test ./...",
		Answer:        true,
		Buttons:       []string{agent.AllowAlways},
	}
	cw := rw.ToCrew()
	opts := crew.QuestionOptions(&cw, true, true, Answerable)
	if len(opts) != 3 || opts[2].Label != "Always allow" || opts[2].SendText != agent.AllowAlways || !opts[2].Menu || opts[2].Disabled {
		t.Fatalf("phone crew options = %+v, want Always allow third via Menu", opts)
	}
}
