package daemon

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/web/webtest"
)

func checkSidebarFrames(t *testing.T, clients ...*wsClient) {
	t.Helper()
	checkFrames(t, webtest.LoadSchema(t), clients...)
}

// checkV050Frames checks a legacy client's frames against the v0.5.0
// schema Arke pins, not the current one.
func checkV050Frames(t *testing.T, clients ...*wsClient) {
	t.Helper()
	data, err := os.ReadFile("../web/testdata/pitwall-v0.5.0.web-protocol.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var root map[string]any
	if err := json.Unmarshal(data, &root); err != nil {
		t.Fatal(err)
	}
	checkFrames(t, root, clients...)
}

func checkFrames(t *testing.T, root map[string]any, clients ...*wsClient) {
	t.Helper()
	for _, c := range clients {
		c.mu.Lock()
		frames := slices.Clone(c.pushed)
		for _, result := range c.results {
			frames = append(frames, result)
		}
		c.mu.Unlock()
		for _, frame := range frames {
			for _, err := range webtest.Validate(root, root, frame, fmt.Sprint(frame["type"])) {
				t.Error(err)
			}
		}
	}
}

func TestWebSidebarNegotiation(t *testing.T) {
	d, err := NewWith((&fakes{statsCalls: map[string]int{}}).options())
	if err != nil {
		t.Fatal(err)
	}
	d.st.Sessions = []model.Session{{ID: "s"}}
	d.st.Workspaces = []model.Workspace{{ID: "w", SessionID: "s", Path: "/project", Branch: "main"}}
	d.st.Chats = []model.Chat{{ID: "c", WorkspaceID: "w", Provider: model.ProviderAntigravity, State: "ready"}}
	d.setLoad(model.MachineLoad{CPU: 10, Mem: 20, DiskFree: 30})
	addr := webOn(t, d)
	legacy, legacyWelcome := dialWebHello(t, addr, "legacy", webToken)
	if slices.Contains(legacyWelcome["capabilities"].([]any), any("setInbox")) {
		t.Fatalf("legacy welcome advertised sidebar commands: %v", legacyWelcome)
	}
	list := map[string]any{"type": "listSessions"}
	if got := legacy.call(list); at(got, "data.chats.0.branch") != nil || at(got, "data.chats.0.path") != nil {
		t.Fatalf("legacy list gained sidebar fields: %v", got)
	}
	c, welcome := dialWebHello(t, addr, "sidebar", webToken, "sidebarState")
	if !slices.Contains(welcome["capabilities"].([]any), any("setInbox")) {
		t.Fatalf("welcome lacks setInbox: %v", welcome)
	}
	if got := c.call(list); at(got, "data.chats.0.branch") != "main" || at(got, "data.chats.0.path") != "/project" {
		t.Fatalf("opted-in list: %v", got)
	}
	if got := c.call(map[string]any{"type": "setInbox", "sessionId": "c", "settled": true}); got["ok"] != true {
		t.Fatalf("opted-in Antigravity inbox update: %v", got)
	}
	if got := c.call(map[string]any{"type": "machineLoad"}); at(got, "data.load.cpu") != float64(10) {
		t.Fatalf("machineLoad: %v", got)
	}
}

func TestWebSidebarSettledPages(t *testing.T) {
	d, err := NewWith((&fakes{statsCalls: map[string]int{}}).options())
	if err != nil {
		t.Fatal(err)
	}
	d.st.Sessions = []model.Session{{ID: "s"}}
	now := time.Now()
	for _, id := range []string{"b", "a", "c"} {
		d.st.Workspaces = append(d.st.Workspaces, model.Workspace{ID: id, SessionID: "s", Settled: now})
		d.st.Chats = append(d.st.Chats, model.Chat{ID: id, WorkspaceID: id, Provider: model.ProviderClaude, State: "ready"})
	}
	c, _ := dialWebHello(t, webOn(t, d), "sidebar", webToken, "sidebarState")
	defer checkSidebarFrames(t, c)
	req := map[string]any{"type": "listSettled", "limit": 1}
	for _, want := range []string{"a", "b", "c"} {
		got := c.call(req)
		if at(got, "data.chats.0.id") != want || at(got, "data.chats.1") != nil {
			t.Fatalf("page for %s: %v", want, got)
		}
		cursor := at(got, "data.nextCursor")
		if (cursor == nil) != (want == "c") {
			t.Fatalf("page for %s: nextCursor = %v", want, cursor)
		}
		req["cursor"] = cursor
	}
}

func TestWebSidebarInboxAndOrder(t *testing.T) {
	d, err := NewWith((&fakes{statsCalls: map[string]int{}}).options())
	if err != nil {
		t.Fatal(err)
	}
	d.savePending = true
	d.st.Sessions = []model.Session{{ID: "s", Order: []string{"a", "g", "h"}}, {ID: "other"}}
	d.st.Projects = []model.Project{
		{ID: "g", SessionID: "s", Name: "Group G"},
		{ID: "h", SessionID: "s", Name: "Group H"},
		{ID: "foreign", SessionID: "other", Name: "Other group"},
	}
	d.st.Workspaces = []model.Workspace{
		{ID: "a", SessionID: "s"},
		{ID: "b", SessionID: "s", ProjectID: "g"},
		{ID: "c", SessionID: "s", ProjectID: "h"},
		{ID: "worker", SessionID: "s", Parent: "a"},
	}
	d.st.Chats = []model.Chat{
		{ID: "chat", WorkspaceID: "a", Provider: model.ProviderClaude, State: "ready"},
		{ID: "child", WorkspaceID: "worker", Provider: model.ProviderClaude, State: "ready"},
	}
	c, _ := dialWebHello(t, webOn(t, d), "sidebar", webToken, "sidebarState")
	defer checkSidebarFrames(t, c)
	list := map[string]any{"type": "listSessions"}
	if got := c.call(list); at(got, "data.chats.1.orderKey") != float64(1) {
		t.Fatalf("worker should sort immediately after its parent: %v", got)
	}
	snooze := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	call := func(frame map[string]any, wantCode string) {
		t.Helper()
		got := c.call(frame)
		if (wantCode == "" && got["ok"] != true) || (wantCode != "" && got["code"] != wantCode) {
			t.Fatalf("%v: got %v, want code %q", frame, got, wantCode)
		}
	}
	call(map[string]any{"type": "setInbox", "sessionId": "chat", "settled": true, "snoozedUntil": snooze, "autoSettleOptOut": true}, "")
	call(map[string]any{"type": "setInbox", "sessionId": "chat", "settled": false}, "")
	if got := c.call(list); at(got, "data.chats.0.settledAt") != nil ||
		at(got, "data.chats.0.autoSettleOptOut") != true ||
		at(got, "data.chats.0.snoozedUntil") != snooze.Format(time.RFC3339) {
		t.Fatalf("partial inbox update: %v", got)
	}
	call(map[string]any{"type": "setInbox", "sessionId": "chat", "snoozedUntil": nil}, "")
	if got := c.call(list); at(got, "data.chats.0.snoozedUntil") != nil {
		t.Fatalf("wake did not clear snooze: %v", got)
	}

	call(map[string]any{"type": "moveSession", "sessionId": "chat", "groupId": "foreign"}, "invalid")
	call(map[string]any{"type": "moveSession", "sessionId": "chat", "groupId": "g", "before": "c"}, "invalid")
	call(map[string]any{"type": "moveSession", "sessionId": "chat", "groupId": "g", "before": "b"}, "")
	call(map[string]any{"type": "moveGroup", "groupId": "h", "before": "g"}, "")
	if got := c.call(list); at(got, "data.chats.0.groupId") != "g" ||
		at(got, "data.chats.0.orderKey") != float64(1) ||
		at(got, "data.chats.0.groupOrder") != float64(1) {
		t.Fatalf("moved row: %v", got)
	}
	call(map[string]any{"type": "moveSession", "sessionId": "chat", "before": "h"}, "")
	if got := c.call(list); at(got, "data.chats.0.groupId") != nil || at(got, "data.chats.0.orderKey") != float64(0) {
		t.Fatalf("ungrouped row: %v", got)
	}

	// A desktop action based on an older snapshot must preserve the
	// other field as set by the web client in the meantime.
	call(map[string]any{"type": "setInbox", "sessionId": "chat", "settled": true}, "")
	must(t, d.setTabInbox(proto.SetTabInbox{WorkspaceID: "a", Only: proto.InboxSnoozedUntil, SnoozedUntil: snooze}))
	if got := c.call(list); at(got, "data.chats.0.settledAt") == nil ||
		at(got, "data.chats.0.snoozedUntil") != snooze.Format(time.RFC3339) {
		t.Fatalf("desktop snooze overwrote settlement: %v", got)
	}
	must(t, d.setTabInbox(proto.SetTabInbox{WorkspaceID: "a", Only: proto.InboxSettled}))
	if got := c.call(list); at(got, "data.chats.0.settledAt") != nil ||
		at(got, "data.chats.0.snoozedUntil") != snooze.Format(time.RFC3339) {
		t.Fatalf("desktop unsettle overwrote snooze: %v", got)
	}
}

func TestWebSidebarPushes(t *testing.T) {
	d, err := NewWith((&fakes{statsCalls: map[string]int{}}).options())
	if err != nil {
		t.Fatal(err)
	}
	d.savePending = true
	d.st.Sessions = []model.Session{{ID: "s"}}
	d.st.Workspaces = []model.Workspace{{ID: "w", SessionID: "s", Path: "/project", Branch: "main"}}
	d.st.Chats = []model.Chat{{ID: "chat", WorkspaceID: "w", Provider: model.ProviderClaude, State: "ready"}}
	d.st.Activities = []model.Activity{{
		PaneID: "chat", WorkspaceID: "w", Provider: model.ProviderClaude, State: model.StateWorking, UpdatedAt: time.Now(),
	}}
	addr := webOn(t, d)
	legacy := dialWeb(t, addr, "legacy")
	c, _ := dialWebHello(t, addr, "sidebar", webToken, "sidebarState")
	defer checkSidebarFrames(t, c)
	defer checkV050Frames(t, legacy)
	subscribe := map[string]any{"type": "subscribeSessions"}
	for _, client := range []*wsClient{legacy, c} {
		if got := client.call(subscribe); got["ok"] != true {
			t.Fatalf("subscribeSessions: %v", got)
		}
		client.wait(map[string]any{"type": "sessions"})
	}
	c.wait(map[string]any{"type": "machineLoadChanged", "load": nil})
	c.wait(map[string]any{"type": "notice", "notice": nil})
	if got := c.call(map[string]any{"type": "machineLoad"}); got["code"] != "unsupported" {
		t.Fatalf("load before the first sample: %v", got)
	}

	d.setLoad(model.MachineLoad{CPU: 42, Mem: -1, DiskFree: 30, Seq: 2})
	c.until("new machine load sample", func() map[string]any {
		for _, m := range c.pushed {
			if m["type"] == "machineLoadChanged" && at(m, "load.cpu") == float64(42) {
				return m
			}
		}
		return nil
	})
	d.mu.Lock()
	d.st.Workspaces[0].Branch, d.st.Workspaces[0].Path = "topic", "/project/checkout"
	d.changed()
	d.mu.Unlock()
	c.until("workspace branch and path update", func() map[string]any {
		for _, m := range c.pushed {
			if m["type"] == "sessionsChanged" && at(m, "changed.0.branch") == "topic" &&
				at(m, "changed.0.path") == "/project/checkout" {
				return m
			}
		}
		return nil
	})
	d.mu.Lock()
	d.st.Notice = "API_KEY=example-secret"
	d.st.Activities[0].State = model.StatePendingApproval
	d.st.Activities[0].Detail = "Approve the edit"
	d.st.Activities[0].UpdatedAt = time.Now()
	d.st.Stats["w"] = model.BranchStats{Additions: 5, Deletions: 1, Ahead: 2, MergeStatus: model.MergeClean}
	d.st.Servers = map[string][]model.Server{"w": {{Name: "vite", Ports: []int{5173}, Agent: true}}}
	d.changed()
	d.mu.Unlock()

	n := c.wait(map[string]any{"type": "notification", "sessionId": "chat", "urgent": true})
	if n["state"] != "pending-approval" || n["message"] != "Approve the edit" || n["readActivityKey"] == "" {
		t.Fatalf("notification: %v", n)
	}
	row := c.call(map[string]any{"type": "listSessions"})
	if at(row, "data.chats.0.path") != "/project/checkout" ||
		at(row, "data.chats.0.stats.additions") != float64(5) ||
		at(row, "data.chats.0.servers.0.ports.0") != float64(5173) ||
		at(row, "data.chats.0.unread") != true {
		t.Fatalf("updated row: %v", row)
	}
	read := map[string]any{"type": "markRead", "sessionId": "chat", "readActivityKey": "stale"}
	if got := c.call(read); got["code"] != "conflict" {
		t.Fatalf("stale markRead: %v", got)
	}
	read["readActivityKey"] = n["readActivityKey"]
	if got := c.call(read); got["ok"] != true {
		t.Fatalf("markRead: %v", got)
	}
	if got := c.call(map[string]any{"type": "listSessions"}); at(got, "data.chats.0.unread") != false ||
		at(got, "data.chats.0.lastVisitedAt") == nil {
		t.Fatalf("read chat: %v", got)
	}

	notice := c.until("redacted notice", func() map[string]any {
		for _, m := range c.pushed {
			if m["type"] == "notice" && at(m, "notice.message") == "API_KEY=[redacted]" {
				return m
			}
		}
		return nil
	})
	dismiss := map[string]any{"type": "dismissNotice", "noticeKey": "stale"}
	if got := c.call(dismiss); got["ok"] != true {
		t.Fatalf("stale dismissNotice: %v", got)
	}
	d.mu.Lock()
	stillPresent := d.st.Notice != ""
	d.mu.Unlock()
	if !stillPresent {
		t.Fatal("stale key dismissed the notice")
	}
	dismiss["noticeKey"] = at(notice, "notice.key")
	if got := c.call(dismiss); got["ok"] != true {
		t.Fatalf("dismissNotice: %v", got)
	}
	c.until("notice cleared", func() map[string]any {
		clears := 0
		for _, m := range c.pushed {
			if m["type"] == "notice" && m["notice"] == nil {
				clears++
				if clears == 2 {
					return m
				}
			}
		}
		return nil
	})
	if got := legacy.call(read); got["code"] != "unsupported" {
		t.Fatalf("legacy markRead: %v", got)
	}
	legacy.mu.Lock()
	defer legacy.mu.Unlock()
	for _, m := range legacy.pushed {
		if m["type"] != "welcome" && m["type"] != "sessions" {
			t.Fatalf("legacy connection got sidebar push: %v", m)
		}
	}
}
