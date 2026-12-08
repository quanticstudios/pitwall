package daemon

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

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
