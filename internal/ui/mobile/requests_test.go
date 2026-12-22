//go:build !android

package mobile

import (
	"context"
	"encoding/json"
	"image"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	graph "github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/phone"
	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

func TestMobileRequests(t *testing.T) {
	a := bottomNavTestApp()
	a.fleet.Set("m2", nil)
	for _, test := range []struct {
		name, state string
		kind        model.InboxKind
		want        int
	}{
		{"CI", "completed", model.InboxCI, 0}, {"error", "error", model.InboxBlocked, 0},
		{"form", "working", model.InboxForm, 1}, {"question", "awaiting-input", model.InboxQuestion, 1},
		{"legacy plan", "plan-ready", "", 1}, {"finished", "completed", "", 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			tab := remote.Tab{ID: "w", Item: remote.Item{Pane: "p", Agent: "codex", Session: "main", State: test.state}}
			if test.kind != "" {
				tab.Inbox = []model.InboxItem{{Kind: test.kind, WorkspaceID: "w", PaneID: "p", Text: "Check this"}}
			}
			a.fleet.Set("m1", []remote.Tab{tab})
			a.refresh()
			if got := phone.NeedsYou(&a.st, a.session); got != test.want {
				t.Errorf("session %d want %d", got, test.want)
			}
			if got := a.needsYouCount(); got != test.want {
				t.Errorf("badge %d, want %d", got, test.want)
			}
			if (groupOf(tab) == needsYou) != (test.want > 0) {
				t.Errorf("wrong feed group for %s", test.name)
			}
			if test.kind == model.InboxForm && cardLine(tab) != "Check this" {
				t.Errorf("form label %q", cardLine(tab))
			}
		})
	}
}

func TestMobileOffline(t *testing.T) {
	a := bottomNavTestApp()
	a.links["m1"].online = false
	if a.needsYouCount() != 0 || len(a.dockRows()) != 1 {
		t.Fatal("offline questions still counted")
	}
	l := a.links["m1"]
	a.event(a.fleet, l, phone.Event{Name: "hello"})
	if l.online || a.needsYouCount() != 0 {
		t.Fatal("hello revived cached prompts")
	}
	a.event(a.fleet, l, phone.Event{Name: "tabs", Tabs: a.fleet.TabsOf("m1")[1:]})
	if !l.online || a.needsYouCount() != 1 {
		t.Fatal("fresh tab list did not replace cached prompts")
	}
}

func TestMobileDraft(t *testing.T) {
	a, _, _ := feedApp(t)
	a.fleet.Client("b").Server = ":"
	a.openChat("b/arke")
	a.chat.cmp.ed.SetText("unsent")
	a.closeChat()
	a.openChat("b/qa")
	if a.chat.cmp.ed.Text() != "" {
		t.Fatal("draft appeared in a different pane")
	}
	a.closeChat()
	a.openChat("b/arke")
	if got := a.chat.cmp.ed.Text(); got != "unsent" {
		t.Fatalf("reopened draft %q", got)
	}
	var finish func(error)
	a.chat.sendDraft(chatEnv{Do: func(call func(context.Context, chatAPI) error, done func(error)) { finish = done }})
	a.closeChat()
	a.openChat("b/arke")
	finish(nil)
	if a.chat.cmp.ed.Len() != 0 || a.chat.cmp.sending {
		t.Fatal("a send that finished while switching chats left a duplicate draft")
	}
}

func TestMobileRetry(t *testing.T) {
	a, r, frame := feedApp(t)
	a.fleet.Set("b", nil)
	tab := a.fleet.TabsOf("d")[0]
	tab.At = 0
	tab.Requests = []remote.Request{{ID: "approve", Kind: "approval"}}
	a.fleet.Set("d", []remote.Tab{tab})
	a.refresh()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "failed", 503) }))
	defer s.Close()
	a.fleet.Client("d").Server = s.URL + "/"
	frame()
	frame()
	drag(r, frame, f32.Pt(100, 240), 200)
	select {
	case f := <-a.ui:
		f()
	case <-time.After(3 * time.Second):
		t.Fatal("no response")
	}
	frame()
	c := a.triage.card(phone.NS("d", "p-billing"))
	if a.list.note == "" || c.sent || a.links["d"].online {
		t.Fatalf("error %q, sent %t", a.list.note, c.sent)
	}
	a.event(a.fleet, a.links["d"], phone.Event{Name: "tabs", Tabs: a.fleet.TabsOf("d")})
	frame()
	c.allow.Click()
	frame()
	if !c.sent {
		t.Fatal("fresh request did not allow retry")
	}
	select {
	case finish := <-a.ui:
		finish()
	case <-time.After(3 * time.Second):
		t.Fatal("retry did not complete")
	}
}

func TestMobileSplitApproval(t *testing.T) {
	a, _, _ := feedApp(t)
	output := make(chan string, 2)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Pane, At string }
		json.NewDecoder(r.Body).Decode(&req)
		output <- r.URL.Path + "/" + req.Pane + "/" + req.At
		http.Error(w, "failed", 503)
	}))
	defer s.Close()
	a.fleet.Client("d").Server = s.URL + "/"
	tab := a.fleet.TabsOf("d")[0]
	tab.Pane = "first"
	tab.At = 10
	tab.Inbox = []model.InboxItem{{Kind: model.InboxApproval, PaneID: "first", At: 10}, {Kind: model.InboxApproval, PaneID: "second", At: 20}}
	a.fleet.Set("d", []remote.Tab{tab})
	a.refresh()
	rows := a.dockRows()
	a.dockAnswer(rows[1], -1)
	if len(a.dock.busy) != 0 {
		t.Fatal("the second pane borrowed the first pane's approval")
	}
	a.openRequest(rows[1])
	select {
	case finish := <-a.ui:
		finish()
	case <-time.After(3 * time.Second):
		t.Fatal("no desktop request")
	}
	if got := <-output; got != "/api/open/second/" {
		t.Fatalf("opened %s", got)
	}
	a.dockAnswer(rows[0], -2)
	select {
	case <-a.ui:
	case <-time.After(3 * time.Second):
		t.Fatal("no request")
	}
	if len(a.dock.busy) != 1 {
		t.Errorf("expected only primary prompt to be answerable, got %d", len(a.dock.busy))
	}
	if got := <-output; got != "/api/answer/first/10" {
		t.Fatalf("wrong target %s", got)
	}
}

func TestLaterPersistsOnlyForSameRequest(t *testing.T) {
	a, _, _ := feedApp(t)
	a.dir = t.TempDir()
	first := a.triageItems()[0]
	a.setLater(first, true)
	settings, err := loadPhoneSettings(a.dir)
	if err != nil {
		t.Fatal(err)
	}
	b, _, _ := feedApp(t)
	b.dir, b.updates.settings = a.dir, settings
	b.pruneLater("d")
	if b.needsYouCount() != 1 || len(b.dockRows()) != 2 || b.group("b", first.Tab) != deferred {
		t.Fatal("deferred request counted on reopen")
	}
	b.setLater(first, false)
	if b.needsYouCount() != 2 {
		t.Fatal("undo did not restore request")
	}
	b.setLater(first, true)
	tab := first.Tab
	tab.Requests = []remote.Request{{ID: "new", Kind: "input"}}
	b.event(b.fleet, b.links["b"], phone.Event{Name: "tabs", Tabs: []remote.Tab{tab}})
	if b.needsYouCount() != 2 || len(b.updates.settings.Later) != 0 {
		t.Fatal("new request inherited Later")
	}
}

func TestSearchAcrossMachines(t *testing.T) {
	a, _, _ := feedApp(t)
	v := &a.triage
	v.searching = true
	it := a.triageItems()[0]
	it.Tab.Branch = "release/client"
	for _, query := range []string{"BOX", " arke ", "CLIENT"} {
		v.search.SetText(query)
		if !v.matches(it) {
			t.Fatalf("missed %s", query)
		}
	}
	v.onlyWaiting = true
	it.Group = blocked
	if v.matches(it) {
		t.Fatal("blocked agent in waiting filter")
	}
}

func TestFormsOnSamePane(t *testing.T) {
	a := bottomNavTestApp()
	a.fleet.Set("m2", nil)
	tab := a.fleet.TabsOf("m1")[0]
	tab.State = "working"
	tab.Inbox = []model.InboxItem{
		{Kind: model.InboxForm, PaneID: tab.Pane, Form: "first"},
		{Kind: model.InboxForm, PaneID: tab.Pane, Form: "second"},
	}
	a.fleet.Set("m1", []remote.Tab{tab})
	a.refresh()
	rows := a.dockRows()
	if len(rows) != 2 || rows[0].key() == rows[1].key() || a.needsYouCount() != 1 {
		t.Fatal("two forms need separate controls and one tab badge")
	}
}

func TestSplitQuestion(t *testing.T) {
	a := inboxApp()
	tab := a.fleet.TabsOf("m1")[1]
	tab.Inbox = []model.InboxItem{{Kind: model.InboxQuestion, PaneID: "other", Text: "Other pane"}, {Kind: model.InboxQuestion, PaneID: tab.Pane}}
	a.fleet.Set("m1", []remote.Tab{tab})
	a.refresh()
	rows := a.dockRows()
	if a.needsYouCount() != 1 || len(rows) != 3 || dockOptions(rows[0]) != nil || len(dockOptions(rows[1])) != 2 {
		t.Fatal("split questions must count once and only offer options for the matching pane")
	}
	a.dock.btns = map[string]*dockButtons{rows[1].key(): {}}
	a.refresh()
	if len(a.dock.btns) != 1 {
		t.Fatal("same request lost its buttons")
	}
	tab.At++
	a.fleet.Set("m1", []remote.Tab{tab})
	a.refresh()
	if len(a.dock.btns) != 0 {
		t.Fatal("old buttons survived a new question")
	}
}

// TestHomeListShowsAgentStatesWithoutFleetRow: the home list has no Fleet
// row even when a machine serves a fleet with failed lanes; each failed,
// blocked or needs-you agent shows its state on its own row instead.
func TestHomeListShowsAgentStatesWithoutFleetRow(t *testing.T) {
	ms := []phone.Machine{{ID: "m1", Name: "desktop"}, {ID: "m2", Name: "box"}}
	a := &App{
		th:    theme.Dark(),
		fleet: phone.NewFleet(ms),
		links: map[string]*link{
			"m1": {m: ms[0], online: true, hello: phone.Hello{Fleet: true}},
			"m2": {m: ms[1], online: true, hello: phone.Hello{Fleet: true}},
		},
	}
	a.list.feed = true
	a.fleet.Set("m1", []remote.Tab{
		{ID: "w1", Item: remote.Item{Pane: "p1", Tab: "fix-login", Agent: "claude", Session: "main", State: "completed"},
			Inbox: []model.InboxItem{{Kind: model.InboxCI, WorkspaceID: "w1", Text: "CI failed: server, check"}}},
		{ID: "w-ask", Item: remote.Item{Pane: "p-ask", Tab: "approve-me", Agent: "claude", Session: "main", State: string(model.StatePendingApproval), At: 10},
			Inbox: []model.InboxItem{{Kind: model.InboxApproval, WorkspaceID: "w-ask", PaneID: "p-ask", At: 10, Text: "go test"}}},
		{ID: "w-err", Item: remote.Item{Pane: "p-err", Tab: "errored", Agent: "codex", Session: "main", State: string(model.StateError), Detail: "API error"}},
	})
	a.fleet.Set("m2", []remote.Tab{
		{ID: "w2", Item: remote.Item{Pane: "p2", Tab: "sidebar-state", Agent: "codex", Session: "main", State: "completed"},
			Inbox: []model.InboxItem{{Kind: model.InboxCI, WorkspaceID: "w2", Text: "CI failed: windows-test"}}},
	})
	a.fleetSnaps = map[string][]graph.Snapshot{
		"m2": {{Graph: graph.Graph{Repos: []graph.Repo{{Root: "m2/pitwall", Base: "main", Groups: []graph.Group{{Name: graph.OwnGroup, Lanes: []*graph.Lane{
			{ID: "m2/w2", Workspace: "m2/w2", State: model.LaneFailed, Stage: graph.StageCI, Attention: graph.AttentionFailed},
		}}}}}}}},
	}
	a.refresh()

	var r input.Router
	var ops op.Ops
	gtx := layout.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(390, 1600))}
	a.listLayout(gtx)
	r.Frame(&ops)
	var labels []string
	for _, n := range r.AppendSemantics(nil) {
		if n.Desc.Label != "" {
			labels = append(labels, n.Desc.Label)
		}
	}
	for _, l := range labels {
		if l == "Fleet" || strings.HasSuffix(l, " failed") && !strings.HasPrefix(l, "CI failed") {
			t.Fatalf("home list still shows the Fleet row: %q in %q", l, labels)
		}
	}
	for _, want := range []string{"1 needs you", "Needs you", "Blocked", "fix-login", "CI failed: server, check", "sidebar-state", "CI failed: windows-test", "errored", "Stopped: API error"} {
		if !slices.Contains(labels, want) {
			t.Errorf("home list lacks %q: %q", want, labels)
		}
	}
	if a.needsYouCount() != 1 {
		t.Errorf("needs-you badge = %d, want 1", a.needsYouCount())
	}
}

// TestMobileSeatRequests answers a council seat's prompts, on a pane that
// is not the tab's chat, without the desktop: its folder-trust question
// through the offers its screen shows, and its approval with Allow and
// Deny once the daemon confirmed it. A seat's prompt the daemon cannot
// answer still opens on the desktop.
func TestMobileSeatRequests(t *testing.T) {
	a, _, _ := feedApp(t)
	output := make(chan string, 4)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Pane, At, Label string }
		json.NewDecoder(r.Body).Decode(&req)
		output <- r.URL.Path + "/" + req.Pane + "/" + req.At + "/" + req.Label
		w.Write([]byte("{}"))
	}))
	defer s.Close()
	a.fleet.Client("d").Server = s.URL + "/"
	tab := a.fleet.TabsOf("d")[0]
	tab.Pane, tab.At, tab.State, tab.Answer, tab.Question, tab.Requests = "chat", 5, "working", false, nil, nil
	tab.Inbox = []model.InboxItem{
		{Kind: model.InboxQuestion, PaneID: "seat", At: 10, Text: "Trust this folder?", Answers: []string{"Trust", "Don't trust"}},
		{Kind: model.InboxApproval, PaneID: "seat2", At: 20, Text: "wants to run ls", Answer: true},
		{Kind: model.InboxApproval, PaneID: "seat3", At: 30, Text: "wants to run rm"},
	}
	a.fleet.Set("d", []remote.Tab{tab})
	a.refresh()
	rows := a.dockRows()
	if len(rows) < 3 {
		t.Fatalf("rows %d", len(rows))
	}
	trust, approve, other := rows[0], rows[1], rows[2]
	if trust.desktop() || approve.desktop() || !other.desktop() {
		t.Fatalf("desktop: trust %t, approval %t, unconfirmed %t", trust.desktop(), approve.desktop(), other.desktop())
	}
	if opts := dockOptions(trust); len(opts) != 2 || opts[1].Label != "Don't trust" {
		t.Fatalf("trust options %+v", opts)
	}
	if !seatApproval(approve) || seatApproval(other) {
		t.Fatal("only the confirmed seat approval takes Allow and Deny")
	}
	wait := func(want string) {
		t.Helper()
		select {
		case f := <-a.ui:
			f()
		case <-time.After(3 * time.Second):
			t.Fatal("no response")
		}
		if got := <-output; got != want {
			t.Fatalf("sent %s, want %s", got, want)
		}
	}
	a.dockAnswer(trust, 1)
	wait("/api/press/seat/10/Don't trust")
	a.dockAnswer(approve, -1)
	wait("/api/answer/seat2/20/")
	a.dockAnswer(other, -1)
	if len(a.dock.busy) != 0 {
		t.Fatal("an unconfirmed seat approval was answered")
	}
	a.openRequest(other)
	wait("/api/open/seat3//")
}

// TestFeedSeatTrust shows a council seat's folder-trust question on the
// Agents feed with its own answers, not as a desktop-only card, and a tap
// on Trust presses it on the seat's pane.
func TestFeedSeatTrust(t *testing.T) {
	a, r, frame := feedApp(t)
	a.fleet.Set("b", nil)
	output := make(chan string, 2)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Pane, At, Label string }
		json.NewDecoder(r.Body).Decode(&req)
		output <- r.URL.Path + "/" + req.Pane + "/" + req.At + "/" + req.Label
		w.Write([]byte("{}"))
	}))
	defer s.Close()
	a.fleet.Client("d").Server = s.URL + "/"
	tab := a.fleet.TabsOf("d")[0]
	tab.Pane, tab.At, tab.State, tab.Answer, tab.Question, tab.Requests = "chat", 5, "working", false, nil, nil
	tab.Inbox = []model.InboxItem{{Kind: model.InboxQuestion, PaneID: "seat", At: 10, Text: "Trust this folder?", Answers: []string{"Trust", "Don't trust"}}}
	a.fleet.Set("d", []remote.Tab{tab})
	a.refresh()
	frame()
	frame()
	var labels []string
	for _, n := range r.AppendSemantics(nil) {
		labels = append(labels, n.Desc.Label)
	}
	all := strings.Join(labels, "|")
	if !slices.Contains(labels, "Trust") || !slices.Contains(labels, "Don't trust") || strings.Contains(all, "On desktop") {
		t.Fatalf("feed labels %q", labels)
	}
	var c *triageCard
	for _, card := range a.triage.cards {
		c = card
	}
	c.options[0].Click()
	frame()
	select {
	case f := <-a.ui:
		f()
	case <-time.After(3 * time.Second):
		t.Fatal("no press")
	}
	if got := <-output; got != "/api/press/seat/10/Trust" {
		t.Fatalf("sent %s", got)
	}
}
