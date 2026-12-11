package daemon

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/remote"
)

func TestPhoneCrewWorkersHistoryPRPeekAndForms(t *testing.T) {
	oldDelay, oldStill := settleDelay.set(20*time.Millisecond), stillFor.set(10*time.Millisecond)
	oldSettle, oldLook, oldReply := sendSettle.set(time.Millisecond), sendLook.set(10*time.Millisecond), replyDelay.set(time.Millisecond)
	oldAnswer := answerWait.set(0)
	t.Cleanup(func() {
		settleDelay.set(oldDelay)
		stillFor.set(oldStill)
		sendSettle.set(oldSettle)
		sendLook.set(oldLook)
		replyDelay.set(oldReply)
		answerWait.set(oldAnswer)
	})

	now := time.Now().UTC()
	f := &fakes{statsCalls: map[string]int{}}
	ws := func(id, pane, name, parent string) model.Workspace {
		return model.Workspace{
			ID: id, SessionID: "s", Name: name, Parent: parent, Branch: "feat/" + id,
			Tabs: []model.Tab{{ID: "t" + id, Layout: &layout.Node{Pane: pane}}}, ActiveTab: "t" + id,
		}
	}
	f.saved = model.State{
		Sessions: []model.Session{{ID: "s", Name: "work"}},
		Workspaces: []model.Workspace{
			ws("w1", "a", "lead", ""),
			ws("w-ask", "p-ask", "fix-parser", "w1"),
			ws("w-form", "p-form", "ship-release", "w1"),
		},
		Panes: []model.Pane{
			{ID: "a", WorkspaceID: "w1", Provider: model.ProviderClaude},
			{ID: "p-ask", WorkspaceID: "w-ask", Provider: model.ProviderClaude},
			{ID: "p-form", WorkspaceID: "w-form", Provider: model.ProviderClaude},
		},
		PRs: map[string]model.PR{
			"w-ask": {
				Number: 617,
				State:  model.PROpen,
				Checks: []model.Check{{Name: "build", State: model.CheckPass}, {Name: "test", State: model.CheckPending}},
			},
		},
		WorkerHistory: map[string][]model.WorkerEvent{
			"w-ask": {
				{State: model.LaneWorking, At: now.Add(-20 * time.Minute)},
				{State: model.LaneCI, At: now.Add(-5 * time.Minute)},
			},
			"w-form": {
				{State: model.LaneWorking, At: now.Add(-15 * time.Minute)},
				{State: model.LaneNeedsYou, At: now.Add(-2 * time.Minute)},
			},
		},
	}
	o := f.options()
	o.RemoteDir = t.TempDir()
	d, err := NewWith(o)
	if err != nil {
		t.Fatal(err)
	}
	call := pairPhone(t, d)

	setScreen(f.pane(0), []string{"> "})
	event(t, d, "a", "completed")

	d.mu.Lock()
	d.st.PRs = map[string]model.PR{
		"w-ask": {
			Number: 617,
			State:  model.PROpen,
			Checks: []model.Check{{Name: "build", State: model.CheckPass}, {Name: "test", State: model.CheckPending}},
		},
	}
	d.mu.Unlock()

	// Set Claude approval screen on p-ask (with a secret line that must never leak into tabs JSON).
	setScreen(f.pane(1), []string{
		"SECRET-WORKER-SCROLLBACK sk-123456789012345678901234567890",
		"● Updated parser and verified edge cases.",
		"Do you want to proceed?",
		"❯ 1. Yes",
		"  2. No",
		"────────────────────────────────────────",
		"❯ ",
		"────────────────────────────────────────",
	})
	event(t, d, "p-ask", "pending-approval")

	// Open a button-only waiting form on p-form.
	if err := d.openForm(nil, proto.OpenForm{
		ID:   "deploy-1",
		Pane: "p-form",
		Spec: `<form title="Deploy staging?"><button id="deploy">Deploy</button><button id="cancel" cancel>Cancel</button></form>`,
	}); err != nil {
		t.Fatal(err)
	}

	tabs := d.phoneTabs()
	var lead *remote.Tab
	for i := range tabs {
		if tabs[i].ID == "w1" {
			lead = &tabs[i]
			break
		}
	}
	if lead == nil {
		t.Fatal("lead tab w1 missing")
	}
	b, _ := json.Marshal(tabs)
	if strings.Contains(string(b), "SECRET-WORKER-SCROLLBACK") {
		t.Fatalf("phoneTabs leaked worker scrollback: %s", b)
	}
	if len(lead.Workers) != 2 {
		t.Fatalf("lead.Workers = %+v, want 2", lead.Workers)
	}

	var wAsk, wForm *remote.Worker
	for i := range lead.Workers {
		switch lead.Workers[i].ID {
		case "w-ask":
			wAsk = &lead.Workers[i]
		case "w-form":
			wForm = &lead.Workers[i]
		}
	}
	if wAsk == nil || wForm == nil {
		t.Fatalf("missing workers: %+v", lead.Workers)
	}
	if wAsk.State != model.LaneNeedsYou || wAsk.Pane != "p-ask" || wAsk.PR == nil || wAsk.PR.Number != 617 {
		t.Fatalf("wAsk = %+v", wAsk)
	}
	if len(wAsk.History) < 2 {
		t.Fatalf("wAsk.History = %+v, want worker history transmitted", wAsk.History)
	}
	if !wAsk.Answer {
		t.Fatalf("wAsk.Answer = false, want true for confirmed Claude approval")
	}
	if wForm.FormID != "deploy-1" || wForm.FormTitle != "Deploy staging?" || len(wForm.FormButtons) != 2 {
		t.Fatalf("wForm = %+v", wForm)
	}

	// POST /api/form rejects unknown buttons and answers a valid button-only form.
	code, _ := call("POST", "/api/form", `{"id":"deploy-1","button":"bogus","cancel":false}`)
	if code != 409 {
		t.Fatalf("POST /api/form bogus button = %d, want 409", code)
	}
	code, body := call("POST", "/api/form", `{"id":"deploy-1","button":"deploy","cancel":false}`)
	if code != 200 {
		t.Fatalf("POST /api/form = %d %q", code, body)
	}
	d.mu.Lock()
	remainingForms := len(d.st.Forms)
	d.mu.Unlock()
	if remainingForms != 0 {
		t.Fatalf("forms remaining after POST /api/form = %d, want 0", remainingForms)
	}

	// POST /api/form rejects forms that have input/choice fields.
	if err := d.openForm(nil, proto.OpenForm{
		ID:   "fields-1",
		Pane: "p-form",
		Spec: `<form title="Need input"><input id="note"/><button id="ok">OK</button></form>`,
	}); err != nil {
		t.Fatal(err)
	}
	code, _ = call("POST", "/api/form", `{"id":"fields-1","button":"ok","cancel":false}`)
	if code != 409 {
		t.Fatalf("POST /api/form with input fields = %d, want 409", code)
	}

	// GET /api/peek returns redacted worker lines without leaking input box chrome or raw secret keys.
	code, body = call("GET", "/api/peek?tab=w-ask&pane=p-ask", "")
	if code != 200 {
		t.Fatalf("GET /api/peek = %d %q", code, body)
	}
	if strings.Contains(body, "sk-1234567890") {
		t.Fatalf("peek leaked unredacted secret: %s", body)
	}
	if strings.Contains(body, "────────") {
		t.Fatalf("peek leaked input box chrome: %s", body)
	}

	// POST /api/send to a pane waiting on approval queues instead of typing into the approval prompt.
	code, body = call("POST", "/api/send", `{"pane":"p-ask","text":"please hold"}`)
	if code != 200 {
		t.Fatalf("POST /api/send queued = %d %q", code, body)
	}
	var sendRes remote.SendResult
	if err := json.Unmarshal([]byte(body), &sendRes); err != nil {
		t.Fatal(err)
	}
	if !sendRes.Queued || sendRes.Delivered {
		t.Fatalf("send to approval-waiting worker = %+v, want queued=true delivered=false", sendRes)
	}

	// POST /api/send to an idle pane (a) delivers immediately.
	code, body = call("POST", "/api/send", `{"pane":"a","text":"status check"}`)
	if code != 200 {
		t.Fatalf("POST /api/send delivered = %d %q", code, body)
	}
	var delivRes remote.SendResult
	if err := json.Unmarshal([]byte(body), &delivRes); err != nil {
		t.Fatal(err)
	}
	if !delivRes.Delivered || delivRes.Queued {
		t.Fatalf("send to ready pane = %+v, want delivered=true queued=false", delivRes)
	}

	// POST /api/ask-status queues proto.AskStatusPrompt into the worker's delivery queue.
	code, body = call("POST", "/api/ask-status", `{"tab":"w-ask","pane":"p-ask"}`)
	if code != 200 {
		t.Fatalf("POST /api/ask-status = %d %q", code, body)
	}
	d.mu.Lock()
	var sawAsk bool
	for _, l := range d.mail.queue["p-ask"] {
		if l.text == proto.AskStatusPrompt {
			sawAsk = true
		}
	}
	d.mu.Unlock()
	if !sawAsk {
		t.Fatal("POST /api/ask-status did not queue AskStatusPrompt")
	}
}

func TestPhoneCrewQueuedOnlyPlanAndChatModel(t *testing.T) {
	now := time.Now().UTC()
	queuedAt := now.Add(-8 * time.Minute)
	f := &fakes{statsCalls: map[string]int{}}
	f.saved = model.State{
		Sessions: []model.Session{{ID: "s", Name: "work"}},
		Workspaces: []model.Workspace{
			{
				ID: "lead-q", SessionID: "s", Name: "queue-only",
				Tabs: []model.Tab{{ID: "tq", Layout: &layout.Node{Pane: "pq"}}}, ActiveTab: "tq",
			},
			{
				ID: "lead-chat", SessionID: "s", Name: "chat-lead",
				Tabs: []model.Tab{{ID: "tlc", Layout: &layout.Node{Pane: "plc"}}}, ActiveTab: "tlc",
			},
		},
		Panes: []model.Pane{
			{ID: "pq", WorkspaceID: "lead-q", Provider: model.ProviderClaude},
			{ID: "plc", WorkspaceID: "lead-chat", Provider: model.ProviderClaude},
		},
		Fleet: map[string]model.FleetPlan{
			"lead-q": {
				Cast: map[string]string{"docs": "sonnet"},
				Tasks: []model.FleetTask{
					{
						ID:       "t-1",
						Ticket:   "ENG-3900",
						Title:    "Docs with secret sk-123456789012345678901234567890",
						Stages:   []string{"docs"},
						WaitsFor: []model.FleetWait{{Task: "t-0"}},
						QueuedAt: queuedAt,
					},
					{
						ID:       "t-2",
						Ticket:   "ENG-3901",
						Title:    "Deep audit",
						Driver:   "Deep",
						QueuedAt: queuedAt,
					},
				},
			},
		},
	}
	o := f.options()
	o.RemoteDir = t.TempDir()
	o.Fleet = func() config.Settings {
		return config.Settings{
			Presets: []config.AgentPreset{
				{Name: "Deep", Agent: "claude", Args: []string{"--model", "opus", "--effort", "high"}},
			},
		}
	}
	d, err := NewWith(o)
	if err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	d.st.Workspaces = append(d.st.Workspaces, model.Workspace{
		ID: "w-chat", SessionID: "s", Name: "chat-worker", Parent: "lead-chat", Chat: "c-1",
		Lane: model.Lane{Agent: "engineer", Model: "claude-sonnet-4-6", Effort: "low", Start: now.Add(-5 * time.Minute)},
	})
	d.st.Chats = append(d.st.Chats, model.Chat{
		ID: "c-1", WorkspaceID: "w-chat", Provider: model.ProviderClaude, Model: "claude-opus-4-6", Effort: "medium",
	})
	d.mu.Unlock()

	tabs := d.phoneTabs()
	byID := map[string]*remote.Tab{}
	for i := range tabs {
		byID[tabs[i].ID] = &tabs[i]
	}

	// Queue-only plan still populates Tab.Workers for the phone Crew sheet.
	leadQ := byID["lead-q"]
	if leadQ == nil || len(leadQ.Workers) != 2 {
		t.Fatalf("lead-q workers = %+v, want 2 queued workers", leadQ)
	}
	qw := leadQ.Workers[0]
	if !qw.QueuedTask || qw.Ticket != "ENG-3900" || qw.Role != "docs" || qw.Model != "sonnet" || qw.Agent != string(model.ProviderClaude) || qw.WaitsFor != "t-0" {
		t.Fatalf("queued phone worker = %+v", qw)
	}
	if !qw.StateSince.Equal(queuedAt) {
		t.Fatalf("queued phone StateSince = %v, want %v", qw.StateSince, queuedAt)
	}
	if strings.Contains(qw.Title, "sk-1234567890") || strings.Contains(qw.Name, "sk-1234567890") {
		t.Fatalf("queued phone title leaked secret: %+v", qw)
	}
	qDeep := leadQ.Workers[1]
	if !qDeep.QueuedTask || qDeep.Driver != "Deep" || qDeep.Agent != string(model.ProviderClaude) || qDeep.Model != "opus" || qDeep.Effort != "high" {
		t.Fatalf("queued Deep preset phone worker = %+v, want Deep / claude / opus / high", qDeep)
	}

	// Managed chat worker includes Model and Effort from State.Chats.
	leadChat := byID["lead-chat"]
	if leadChat == nil || len(leadChat.Workers) != 1 {
		t.Fatalf("lead-chat workers = %+v, want 1 chat worker", leadChat)
	}
	cw := leadChat.Workers[0]
	if cw.Chat != "c-1" || cw.Agent != string(model.ProviderClaude) || cw.Model != "claude-opus-4-6" || cw.Effort != "medium" {
		t.Fatalf("managed chat phone worker = %+v, want claude / claude-opus-4-6 / medium", cw)
	}
}

func TestPhoneCrewMetadataMappingAndRedaction(t *testing.T) {
	now := time.Now().UTC()
	started := now.Add(-25 * time.Minute)
	stateAt := now.Add(-4 * time.Minute)
	f := &fakes{statsCalls: map[string]int{}}
	f.saved = model.State{
		Sessions: []model.Session{{ID: "s", Name: "work"}},
		Workspaces: []model.Workspace{
			{
				ID: "lead", SessionID: "s", Name: "lead",
				Tabs: []model.Tab{{ID: "tl", Layout: &layout.Node{Pane: "pl"}}}, ActiveTab: "tl",
			},
			{
				ID: "w-meta", SessionID: "s", Name: "meta-worker", Parent: "lead", Branch: "feat/ENG-3810",
				Tabs:      []model.Tab{{ID: "tm", Layout: &layout.Node{Pane: "pm"}}},
				ActiveTab: "tm",
				FleetMeta: model.FleetMeta{
					Ticket: "ENG-3810",
					Title:  "Fix auth token sk-secret1234567890123456789012345",
				},
				Lane: model.Lane{
					Name:       "normal",
					Agent:      "engineer",
					Model:      "gpt-6-2-sol",
					Effort:     "high",
					Driver:     "sol high",
					Start:      started,
					Timebox:    45 * time.Minute,
					StageIndex: 1,
					Stages:     []model.StageStep{{Agent: "engineer"}, {Agent: "reviewer"}},
				},
			},
		},
		Panes: []model.Pane{
			{ID: "pl", WorkspaceID: "lead", Provider: model.ProviderClaude},
			{ID: "pm", WorkspaceID: "w-meta", Provider: model.ProviderCodex},
		},
	}
	o := f.options()
	o.RemoteDir = t.TempDir()
	d, err := NewWith(o)
	if err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	if d.st.Stats == nil {
		d.st.Stats = map[string]model.BranchStats{}
	}
	d.st.Stats["w-meta"] = model.BranchStats{Additions: 142, Deletions: 58, Pushed: true}
	if d.st.PRs == nil {
		d.st.PRs = map[string]model.PR{}
	}
	d.st.PRs["w-meta"] = model.PR{
		Number: 712,
		State:  model.PROpen,
		Checks: []model.Check{
			{Name: "test sk-check1234567890123456789012345", State: model.CheckFail},
			{Name: "lint", State: model.CheckPass},
		},
	}
	d.st.Activities = append(d.st.Activities, model.Activity{
		PaneID:      "pm",
		WorkspaceID: "w-meta",
		Provider:    model.ProviderCodex,
		State:       model.StateCompleted,
		UpdatedAt:   stateAt,
	})
	if d.st.WorkerHistory == nil {
		d.st.WorkerHistory = map[string][]model.WorkerEvent{}
	}
	d.st.WorkerHistory["w-meta"] = []model.WorkerEvent{
		{State: model.LaneWorking, At: started},
		{State: model.LaneIdle, At: stateAt},
	}
	if d.st.Reports == nil {
		d.st.Reports = map[string][]model.Report{}
	}
	d.st.Reports["lead"] = []model.Report{
		{Tab: "w-meta", At: stateAt.Add(time.Second), Line: "Leaked ghp_0123456789abcdef0123456789abcdef0123 in logs"},
	}
	d.mu.Unlock()

	tabs := d.phoneTabs()
	var lead *remote.Tab
	for i := range tabs {
		if tabs[i].ID == "lead" {
			lead = &tabs[i]
			break
		}
	}
	if lead == nil || len(lead.Workers) != 1 {
		t.Fatalf("lead workers = %+v, want 1", lead)
	}
	rw := lead.Workers[0]
	if rw.Ticket != "ENG-3810" || rw.Role != "reviewer" || rw.Model != "gpt-6-2-sol" || rw.Effort != "high" || rw.Driver != "sol high" {
		t.Fatalf("metadata mapping wrong: %+v", rw)
	}
	if rw.Stage != fleet.StageCI || rw.Timebox != 45*time.Minute || rw.Additions != 142 || rw.Deletions != 58 {
		t.Fatalf("stage/stats mapping wrong: %+v", rw)
	}
	if rw.Face == nil || rw.Face.Name != "reviewer" {
		t.Fatalf("face = %+v, want reviewer", rw.Face)
	}
	if len(rw.FailedChecks) != 1 {
		t.Fatalf("FailedChecks = %v, want 1 redacted check", rw.FailedChecks)
	}
	b, _ := json.Marshal(lead.Workers)
	raw := string(b)
	for _, secret := range []string{"sk-secret1234567890", "sk-check1234567890", "ghp_0123456789abcdef"} {
		if strings.Contains(raw, secret) {
			t.Fatalf("phone worker payload leaked secret %q: %s", secret, raw)
		}
	}
}

func TestPhoneCrewRedactsResolvedChatAndPaneModels(t *testing.T) {
	now := time.Now().UTC()
	f := &fakes{statsCalls: map[string]int{}}
	f.saved = model.State{
		Sessions: []model.Session{{ID: "s", Name: "work"}},
		Workspaces: []model.Workspace{
			{
				ID: "lead", SessionID: "s", Name: "lead",
				Tabs: []model.Tab{{ID: "tl", Layout: &layout.Node{Pane: "pl"}}}, ActiveTab: "tl",
			},
			{
				ID: "w-pane", SessionID: "s", Name: "pane-worker", Parent: "lead",
				Tabs: []model.Tab{{ID: "tp", Layout: &layout.Node{Pane: "pp"}}}, ActiveTab: "tp",
			},
		},
		Panes: []model.Pane{
			{ID: "pl", WorkspaceID: "lead", Provider: model.ProviderClaude},
			{ID: "pp", WorkspaceID: "w-pane", Provider: model.ProviderCodex, Model: "custom-sk-pane1234567890123456789012345"},
		},
	}
	o := f.options()
	o.RemoteDir = t.TempDir()
	d, err := NewWith(o)
	if err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	for i := range d.st.Panes {
		if d.st.Panes[i].ID == "pp" {
			d.st.Panes[i].Model = "custom-sk-pane1234567890123456789012345"
		}
	}
	d.st.Workspaces = append(d.st.Workspaces, model.Workspace{
		ID: "w-chat", SessionID: "s", Name: "chat-worker", Parent: "lead", Chat: "c-secret",
		Lane: model.Lane{Model: "claude-sonnet-4-6", Effort: "low", Start: now.Add(-5 * time.Minute)},
	})
	d.st.Chats = append(d.st.Chats, model.Chat{
		ID: "c-secret", WorkspaceID: "w-chat", Provider: model.ProviderClaude,
		Model: "proxy-sk-chat1234567890123456789012345", Effort: "sk-effort1234567890123456789012345",
	})
	d.mu.Unlock()

	tabs := d.phoneTabs()
	var lead *remote.Tab
	for i := range tabs {
		if tabs[i].ID == "lead" {
			lead = &tabs[i]
			break
		}
	}
	if lead == nil || len(lead.Workers) != 2 {
		t.Fatalf("lead workers = %+v, want 2", lead)
	}
	b, _ := json.Marshal(lead.Workers)
	raw := string(b)
	for _, secret := range []string{"sk-chat1234567890", "sk-pane1234567890", "sk-effort1234567890"} {
		if strings.Contains(raw, secret) {
			t.Fatalf("phone worker payload leaked resolved model secret %q: %s", secret, raw)
		}
	}
}
