package remote

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/crew"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
)

func TestWorkerJSONRoundTripAndBackwardCompat(t *testing.T) {
	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	w := Worker{
		Worker:    model.Worker{ID: "w1", Name: "eng-3482", Group: model.WorkNeedsYou, Chip: "1 for you", Since: now.Add(-4 * time.Minute)},
		Pane:      "p1",
		Agent:     "claude",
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
	var got Worker
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got.ID != "w1" || got.State != model.LaneNeedsYou || len(got.History) != 2 || got.PR == nil || got.PR.Number != 617 || got.At != w.At || !got.Answer {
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
				Turns: []flow.Turn{{Start: now.Add(-10 * time.Minute), Subagents: []int{0}}},
				Subagents: []flow.Subagent{
					{ID: "s1", Name: "recon sk-123456789012345678901234567890", Type: "Explore", Start: now.Add(-5 * time.Minute), Latest: "checked files"},
					{ID: "s-stale", Name: "yesterday", Start: now.Add(-20 * time.Hour), End: now.Add(-19 * time.Hour)},
				},
			}
			return FeedFromFlow(f), true
		},
		Press: func(pane string, at int64, label string) error {
			pressed.pane, pressed.at, pressed.label = pane, at, label
			return nil
		},
		FormAnswer: func(id, button string, cancel bool) error {
			formed.id, formed.button, formed.cancel = id, button, cancel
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
	if gotHello["press"] != true || gotHello["form"] != true || gotHello["peek"] != true {
		t.Fatalf("hello capabilities = %+v", gotHello)
	}
	if len(gotFeed.Subagents) != 2 {
		t.Fatalf("feed subagents = %+v, want 2", gotFeed.Subagents)
	}
	if strings.Contains(gotFeed.Subagents[0].Name, "sk-1234567890") {
		t.Fatalf("feed did not redact secret: %q", gotFeed.Subagents[0].Name)
	}
	// Stale subagent drops out when passed through shared crew.BuildItems.
	items := crew.BuildItems(nil, gotFeed.ToFlow(), now)
	if len(items) != 1 || items[0].Subagent == nil || items[0].Subagent.ID != "s1" {
		t.Fatalf("crew.BuildItems from remote.Feed = %+v, want only s1", items)
	}
}
