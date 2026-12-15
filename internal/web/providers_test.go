package web

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	chat "github.com/quanticstudios/pitwall/internal/session"
)

type fakeProviderChats struct {
	*fakeChats
	providers []proto.ChatProvider
	snaps     map[string]chat.Snapshot
	archived  []model.Chat
	subs      map[string]map[Sink]bool
}

func (f *fakeProviderChats) Archived() []model.Chat {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.archived)
}

func (f *fakeProviderChats) LegacyList(archived bool) []model.Chat {
	chats := f.List()
	if archived {
		chats = f.Archived()
	}
	return slices.DeleteFunc(chats, func(ch model.Chat) bool {
		return !IsLegacyProvider(ch.Provider) || strings.HasSuffix(ch.ID, "-mixed")
	})
}

func (f *fakeProviderChats) Subscribe(id string, s Sink) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.snaps[id]; ok {
		if f.subs == nil {
			f.subs = map[string]map[Sink]bool{}
		}
		if f.subs[id] == nil {
			f.subs[id] = map[Sink]bool{}
		}
		f.subs[id][s] = true
		return nil
	}
	f.mu.Unlock()
	err := f.fakeChats.Subscribe(id, s)
	f.mu.Lock()
	return err
}

func (f *fakeProviderChats) Unsubscribe(id string, s Sink) {
	f.mu.Lock()
	if f.subs[id] != nil {
		delete(f.subs[id], s)
	}
	f.mu.Unlock()
	f.fakeChats.Unsubscribe(id, s)
}

func (f *fakeProviderChats) pushDelta(id string, seq int64, raw string) {
	f.mu.Lock()
	var sinks []Sink
	for s := range f.subs[id] {
		sinks = append(sinks, s)
	}
	f.mu.Unlock()
	for _, s := range sinks {
		s.Deltas(proto.ChatDeltas{Chat: id, Seq: seq - 1, Deltas: [][]byte{[]byte(raw)}})
	}
}

func (f *fakeProviderChats) notifyList() {
	f.mu.Lock()
	var sinks []Sink
	for s := range f.lists {
		sinks = append(sinks, s)
	}
	f.mu.Unlock()
	for _, s := range sinks {
		s.ListChanged()
	}
}

func (f *fakeProviderChats) Do(m any) any {
	switch msg := m.(type) {
	case proto.ChatProviders:
		return proto.ChatProviderList{Providers: f.providers}
	case proto.ChatNew:
		id := "chat-" + string(msg.Provider)
		ws := "ws-" + string(msg.Provider)
		now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
		stamp := chat.Stamp(now)
		snap := chat.Snapshot{
			SessionID: id, PaneID: id, WorkspaceID: ws, Provider: msg.Provider,
			Content: []chat.Item{}, Turns: []chat.TurnSummary{}, PendingApprovals: []chat.Approval{}, PendingUserInputs: []chat.InputRequest{},
			SessionState: chat.StateReady, PermissionMode: "default", InteractionMode: "build", UpdatedAt: stamp,
		}
		var seq int64
		for _, ev := range []chat.Event{
			{Type: chat.EventTurnStarted, TurnID: "turn-1", CreatedAt: stamp},
			{Type: chat.EventContent, TurnID: "turn-1", ItemID: "item-1", Kind: chat.KindAssistantText, Text: "ok", CreatedAt: stamp},
			{Type: chat.EventTurnCompleted, TurnID: "turn-1", State: chat.TurnCompleted, CreatedAt: stamp},
		} {
			for _, d := range chat.Reduce(snap, ev) {
				seq++
				d.Version, d.SessionID, d.Seq, d.Revision, d.UpdatedAt = chat.DeltaVersion, id, seq, seq, stamp
				snap, _ = chat.Apply(&snap, seq-1, d)
			}
		}
		f.mu.Lock()
		if f.snaps == nil {
			f.snaps = map[string]chat.Snapshot{}
		}
		f.snaps[id] = snap
		f.chats = append(f.chats, model.Chat{
			ID: id, WorkspaceID: ws, Provider: msg.Provider, State: chat.StateReady, Turns: 1, Seq: 1, UpdatedAt: now,
		})
		f.mu.Unlock()
		return proto.ChatResult{Chat: id}
	}
	return f.fakeChats.Do(m)
}

func (f *fakeProviderChats) Read(id string, after int64) (proto.ChatDeltas, error) {
	f.mu.Lock()
	snap, ok := f.snaps[id]
	f.mu.Unlock()
	if ok {
		b, _ := json.Marshal(snap)
		return proto.ChatDeltas{Chat: id, Seq: 1, Snapshot: b}, nil
	}
	return f.fakeChats.Read(id, after)
}

type fakeHostChecker struct {
	mu       sync.Mutex
	got      []model.Provider
	problems []proto.HostProblem
	err      error
}

func (f *fakeHostChecker) CheckProvider(_ context.Context, provider model.Provider) ([]proto.HostProblem, error) {
	f.mu.Lock()
	f.got = append(f.got, provider)
	err := f.err
	f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return f.problems, nil
}

func (f *fakeHostChecker) checks() []model.Provider {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.got)
}

func TestWebListProviders(t *testing.T) {
	fc := &fakeProviderChats{
		fakeChats: newFakeChats(t),
		providers: []proto.ChatProvider{
			{ID: model.ProviderAntigravity, Name: "antigravity", Path: "/usr/bin/agy", Version: "1.5.26", SignedIn: "yes"},
			{ID: model.ProviderClaude, Name: "claude", Path: "/usr/bin/claude", Version: "2.1.339", SignedIn: "no", Fix: "Run `claude auth login`"},
			{ID: model.ProviderOpenCode, Name: "opencode", SignedIn: "unknown", Fix: "Install OpenCode and add `opencode` to PATH"},
			{ID: model.Provider("acp:custom"), Name: "custom"},
		},
	}
	s, hs := newServer(t, fixed(goodToken))
	s.Chats = fc
	c, _ := dial(t, hs, "", "")
	h := hi(goodToken, Protocol)
	h["capabilities"] = []string{"allProviders"}
	c.send(t, h)
	w := c.json(t)
	if !slices.Contains(w["capabilities"].([]any), any("listProviders")) {
		t.Fatalf("welcome capabilities %v lack listProviders", w["capabilities"])
	}
	c.send(t, map[string]any{"type": "listProviders", "id": "p1"})
	r := c.json(t)
	if r["ok"] != true || r["id"] != "p1" {
		t.Fatalf("listProviders: %v", r)
	}
	provs, _ := r["data"].(map[string]any)["providers"].([]any)
	if len(provs) != 4 {
		t.Fatalf("got %d providers, want 4: %v", len(provs), r)
	}
	cl := provs[1].(map[string]any)
	if cl["id"] != "claude" || cl["path"] != "/usr/bin/claude" || cl["version"] != "2.1.339" || cl["signed_in"] != "no" || cl["fix"] != "Run `claude auth login`" {
		t.Fatalf("claude entry: %v", cl)
	}
	oc := provs[2].(map[string]any)
	if _, hasPath := oc["path"]; hasPath || oc["signed_in"] != "unknown" {
		t.Fatalf("missing opencode entry: %v", oc)
	}
	legacy, _ := dial(t, hs, "", "")
	legacy.send(t, hi(goodToken, Protocol))
	_ = legacy.json(t)
	legacy.send(t, map[string]any{"type": "listProviders", "id": "legacy"})
	r = legacy.json(t)
	if r["ok"] != true {
		t.Fatalf("legacy listProviders: %v", r)
	}
	provs = r["data"].(map[string]any)["providers"].([]any)
	if len(provs) != 2 || provs[0].(map[string]any)["id"] != "antigravity" || provs[1].(map[string]any)["id"] != "claude" {
		t.Fatalf("legacy listProviders: got %v, want Antigravity and Claude", provs)
	}
}

func TestWebHostCheck(t *testing.T) {
	hc := &fakeHostChecker{
		problems: []proto.HostProblem{
			{What: "claude is not on the daemon's PATH", Fix: "install it", Warn: false},
		},
	}
	s, hs := newServer(t, fixed(goodToken))
	s.HostCheck = hc
	c, _ := dial(t, hs, "", "")
	c.send(t, hi(goodToken, Protocol))
	w := c.json(t)
	caps := w["capabilities"].([]any)
	if !slices.Contains(caps, any("hostCheck")) {
		t.Fatalf("welcome capabilities %v lack hostCheck", caps)
	}
	if slices.Contains(caps, any("newTab")) {
		t.Fatalf("welcome capabilities %v unexpectedly list newTab", caps)
	}

	c.send(t, map[string]any{"type": "hostCheck", "id": "h1", "provider": "claude", "repo": "~/src"})
	r := c.json(t)
	if r["ok"] != true || r["id"] != "h1" {
		t.Fatalf("hostCheck: %v", r)
	}
	probs := r["data"].(map[string]any)["problems"].([]any)
	if len(probs) != 1 || probs[0].(map[string]any)["what"] != "claude is not on the daemon's PATH" {
		t.Fatalf("problems: %v", probs)
	}
	if got := hc.checks(); !slices.Equal(got, []model.Provider{model.ProviderClaude}) {
		t.Fatalf("CheckProvider got: %+v", got)
	}

	// WebSocket hostCheck refuses cmd and env and requires provider, while other control commands stay unsupported.
	for _, frame := range []map[string]any{
		{"type": "hostCheck", "id": "h2", "cmd": []string{"sh"}},
		{"type": "hostCheck", "id": "h2b", "provider": "claude", "cmd": []string{"sh"}},
		{"type": "hostCheck", "id": "h2c", "provider": "claude", "env": []string{"A=1"}},
		{"type": "hostCheck", "id": "h2d", "repo": "~/src"},
	} {
		c.send(t, frame)
		if r := c.json(t); r["ok"] != false || r["code"] != "invalid" {
			t.Fatalf("%v: got %v, want invalid", frame, r)
		}
	}
	if got := hc.checks(); len(got) != 1 {
		t.Fatalf("refused requests called CheckProvider: %+v", got)
	}
	c.send(t, map[string]any{"type": "newTab", "id": "h3", "dir": "/tmp", "cmd": []string{"sh"}})
	if r := c.json(t); r["code"] != "unsupported" {
		t.Fatalf("newTab on WebSocket: %v", r)
	}
}

func TestWebProviderResponsesMatchSchema(t *testing.T) {
	root := loadSchema(t)
	fc := &fakeProviderChats{
		fakeChats: newFakeChats(t),
		providers: []proto.ChatProvider{
			{ID: model.ProviderAntigravity, Name: "antigravity", Path: "/usr/bin/agy", Version: "1.5.26", SignedIn: "yes"},
			{ID: model.ProviderGemini, Name: "gemini", Path: "/usr/bin/gemini", Version: "0.72.1", SignedIn: "unknown"},
			{ID: model.ProviderOpenCode, Name: "opencode", Path: "/usr/bin/opencode", Version: "1.19.4", SignedIn: "yes"},
			{ID: model.Provider("acp:custom"), Name: "custom"},
		},
	}
	s, hs := newServer(t, fixed(goodToken))
	s.Chats = fc
	c, _ := dial(t, hs, "", "")
	h := hi(goodToken, Protocol)
	h["capabilities"] = []string{"allProviders"}
	c.send(t, h)
	_ = c.json(t)

	for _, id := range []string{"antigravity", "gemini", "opencode", "acp:custom"} {
		c.send(t, map[string]any{"type": "start", "id": "start-" + id, "dir": "/tmp", "provider": id})
		sr := c.json(t)
		if sr["ok"] != true {
			t.Fatalf("start %s: %v", id, sr)
		}
		if errs := validate(root, root, sr, "start "+id); len(errs) > 0 {
			t.Errorf("start %s schema errors:\n%s", id, strings.Join(errs, "\n"))
		}
		sessID := sr["data"].(map[string]any)["sessionId"].(string)
		c.send(t, map[string]any{"type": "read", "id": "read-" + id, "sessionId": sessID})
		rr := c.json(t)
		if rr["ok"] != true {
			t.Fatalf("read %s: %v", id, rr)
		}
		if errs := validate(root, root, rr, "read "+id); len(errs) > 0 {
			t.Errorf("read %s schema errors:\n%s", id, strings.Join(errs, "\n"))
		}
	}
	c.send(t, map[string]any{"type": "listSessions", "id": "ls1"})
	ls := c.json(t)
	if ls["ok"] != true {
		t.Fatalf("listSessions: %v", ls)
	}
	if errs := validate(root, root, ls, "listSessions"); len(errs) > 0 {
		t.Errorf("listSessions schema errors:\n%s", strings.Join(errs, "\n"))
	}
}

func TestLegacyProviderDeltaFields(t *testing.T) {
	gemini := model.ProviderGemini
	for _, tc := range []struct {
		name  string
		delta chat.Delta
		want  bool
	}{
		{"usage reports", chat.Delta{Type: chat.DeltaUsageReports, UsageReports: []chat.UsageReport{{Provider: "opencode"}}}, true},
		{"Jev usage reports", chat.Delta{Type: chat.DeltaUsageReports, UsageReports: []chat.UsageReport{{Provider: "jev"}}}, false},
		{"usage limit", chat.Delta{Type: chat.DeltaLimit, Limit: &chat.UsageLimit{Provider: gemini}}, true},
		{"live items", chat.Delta{Type: chat.DeltaLive, Live: []chat.Item{{Provider: &gemini}}}, true},
		{"item patch", chat.Delta{Type: chat.DeltaItemPatch, Patch: json.RawMessage(`{"provider":"gemini"}`)}, true},
		{"snapshot live items", chat.Delta{Type: chat.DeltaSnapshot, Snapshot: &chat.Snapshot{
			Provider: model.ProviderAntigravity, Live: []chat.Item{{Provider: &gemini}},
		}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := json.Marshal(tc.delta)
			if err != nil {
				t.Fatal(err)
			}
			if got := deltaHasNewProvider(raw); got != tc.want {
				t.Errorf("deltaHasNewProvider(%s) = %t, want %t", raw, got, tc.want)
			}
		})
	}
}

func TestWebProviderCapabilityGating(t *testing.T) {
	fc := &fakeProviderChats{
		fakeChats: newFakeChats(t),
	}
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	stamp := chat.Stamp(now)
	makeSnap := func(id string, p model.Provider) chat.Snapshot {
		return chat.Snapshot{
			SessionID: id, PaneID: id, WorkspaceID: "ws-" + id, Provider: p,
			Content: []chat.Item{}, Turns: []chat.TurnSummary{}, PendingApprovals: []chat.Approval{}, PendingUserInputs: []chat.InputRequest{},
			SessionState: chat.StateReady, PermissionMode: "default", InteractionMode: "build", UpdatedAt: stamp,
		}
	}
	mixed := func(id string) chat.Snapshot {
		snap := makeSnap(id, model.ProviderClaude)
		snap.Turns = []chat.TurnSummary{{ID: "gemini-turn", Provider: model.ProviderGemini}}
		return snap
	}
	fc.snaps = map[string]chat.Snapshot{
		"c-claude": makeSnap("c-claude", model.ProviderClaude),
		"c-codex":  makeSnap("c-codex", model.ProviderCodex),
		"c-gemini": makeSnap("c-gemini", model.ProviderGemini),
		"c-open":   makeSnap("c-open", model.ProviderOpenCode),
		"c-mixed":  mixed("c-mixed"),
		"a-claude": makeSnap("a-claude", model.ProviderClaude),
		"a-mixed":  mixed("a-mixed"),
	}
	fc.chats = []model.Chat{
		{ID: "c-claude", WorkspaceID: "ws-c-claude", Provider: model.ProviderClaude, State: chat.StateReady, UpdatedAt: now},
		{ID: "c-codex", WorkspaceID: "ws-c-codex", Provider: model.ProviderCodex, State: chat.StateReady, UpdatedAt: now},
		{ID: "c-gemini", WorkspaceID: "ws-c-gemini", Provider: model.ProviderGemini, State: chat.StateReady, UpdatedAt: now},
		{ID: "c-open", WorkspaceID: "ws-c-open", Provider: model.ProviderOpenCode, State: chat.StateReady, UpdatedAt: now},
		{ID: "c-mixed", WorkspaceID: "ws-c-mixed", Provider: model.ProviderClaude, State: chat.StateReady, UpdatedAt: now},
	}
	fc.archived = []model.Chat{
		{ID: "a-claude", WorkspaceID: "ws-a-claude", Provider: model.ProviderClaude, State: chat.StateReady, UpdatedAt: now},
		{ID: "a-gemini", WorkspaceID: "ws-a-gemini", Provider: model.ProviderGemini, State: chat.StateReady, UpdatedAt: now},
		{ID: "a-mixed", WorkspaceID: "ws-a-mixed", Provider: model.ProviderClaude, State: chat.StateReady, UpdatedAt: now},
	}

	s, hs := newServer(t, fixed(goodToken))
	s.Chats = fc

	// Legacy client does not announce "allProviders" in hello.capabilities.
	old, _ := dial(t, hs, "", "")
	old.send(t, hi(goodToken, Protocol))
	_ = old.json(t)

	old.send(t, map[string]any{"type": "listSessions", "id": "ls1"})
	lsOld := old.json(t)
	if lsOld["ok"] != true {
		t.Fatalf("legacy listSessions: %v", lsOld)
	}
	chatsOld := lsOld["data"].(map[string]any)["chats"].([]any)
	if len(chatsOld) != 2 {
		t.Fatalf("legacy listSessions returned %d chats, want 2 (claude+codex only): %v", len(chatsOld), chatsOld)
	}
	for _, raw := range chatsOld {
		p := raw.(map[string]any)["provider"]
		if p != "claude" && p != "codex" {
			t.Fatalf("legacy listSessions leaked provider %q", p)
		}
	}

	old.send(t, map[string]any{"type": "listSessions", "id": "ls2", "archived": true})
	archOld := old.json(t)["data"].(map[string]any)["chats"].([]any)
	if len(archOld) != 1 || archOld[0].(map[string]any)["id"] != "a-claude" {
		t.Fatalf("legacy archived listSessions: %v", archOld)
	}

	// subscribeSessions emits only legacy providers in sessions frame.
	old.send(t, map[string]any{"type": "subscribeSessions", "id": "sub1"})
	if ack := old.json(t); ack["ok"] != true {
		t.Fatalf("subscribeSessions ack: %v", ack)
	}
	sessFrame := old.json(t)
	if sessFrame["type"] != "sessions" || len(sessFrame["chats"].([]any)) != 2 {
		t.Fatalf("legacy sessions frame: %v", sessFrame)
	}

	// read, subscribe, start, set, and import for new providers return unsupported for legacy client.
	for _, frame := range []map[string]any{
		{"type": "read", "id": "r1", "sessionId": "c-gemini"},
		{"type": "read", "id": "r-mixed", "sessionId": "c-mixed"},
		{"type": "subscribe", "id": "s1", "sessionId": "c-gemini"},
		{"type": "send", "id": "sn1", "sessionId": "c-gemini", "text": "hi"},
		{"type": "unarchive", "id": "un1", "sessionId": "c-gemini"},
		{"type": "forceStop", "id": "fs1", "sessionId": "c-gemini"},
		{"type": "compact", "id": "cp1", "sessionId": "c-gemini"},
		{"type": "start", "id": "st1", "dir": "/tmp", "provider": "gemini"},
		{"type": "set", "id": "set1", "sessionId": "c-claude", "provider": "opencode"},
		{"type": "import", "id": "imp1", "sessionId": "imp-1", "dir": "/tmp", "provider": "gemini", "snapshot": map[string]any{"sessionId": "imp-1"}},
	} {
		old.send(t, frame)
		r := old.json(t)
		if r["ok"] != false || r["code"] != "unsupported" || !strings.Contains(r["message"].(string), "allProviders") {
			t.Errorf("legacy %s: got %v, want unsupported", frame["type"], r)
		}
	}
	// If a subscribed claude chat switches to gemini, legacy client gets removed (never a delta with gemini)
	// and sessionsChanged removes it instead of emitting provider "gemini".
	old.send(t, map[string]any{"type": "subscribe", "id": "sub-cl", "sessionId": "c-claude"})
	if r := old.json(t); r["ok"] != true {
		t.Fatalf("subscribe claude: %v", r)
	}
	if d := old.json(t); d["type"] != "deltas" {
		t.Fatalf("initial claude snapshot: %v", d)
	}
	fc.mu.Lock()
	fc.chats[0].Provider = model.ProviderGemini
	fc.mu.Unlock()
	fc.pushDelta("c-claude", 2, `{"version":1,"sessionId":"c-claude","seq":2,"revision":2,"updatedAt":"`+stamp+`","type":"session.patch","set":{"provider":"gemini"}}`)
	fc.notifyList()
	gotFrames := []map[string]any{old.json(t), old.json(t)}
	sawRemoved, sawListRemoved := false, false
	for _, f := range gotFrames {
		switch f["type"] {
		case "removed":
			if f["sessionId"] == "c-claude" {
				sawRemoved = true
			}
		case "sessionsChanged":
			if rem, _ := f["removed"].([]any); slices.Contains(rem, any("c-claude")) && len(f["changed"].([]any)) == 0 {
				sawListRemoved = true
			}
		default:
			t.Fatalf("legacy client received unexpected frame after provider switch: %v", f)
		}
	}
	if !sawRemoved || !sawListRemoved {
		t.Fatalf("after provider switch, got frames %v, want removed and sessionsChanged removal", gotFrames)
	}

	// Client announcing "allProviders" receives all chats and can read/start them.
	modern, _ := dial(t, hs, "", "")
	h := hi(goodToken, Protocol)
	h["capabilities"] = []string{"allProviders"}
	modern.send(t, h)
	_ = modern.json(t)

	modern.send(t, map[string]any{"type": "listSessions", "id": "mls"})
	lsNew := modern.json(t)["data"].(map[string]any)["chats"].([]any)
	if len(lsNew) != 5 {
		t.Fatalf("allProviders listSessions returned %d chats, want 5: %v", len(lsNew), lsNew)
	}
	modern.send(t, map[string]any{"type": "read", "id": "mr", "sessionId": "c-mixed"})
	if r := modern.json(t); r["ok"] != true {
		t.Fatalf("allProviders read mixed chat: %v", r)
	}
	modern.send(t, map[string]any{"type": "start", "id": "ms", "dir": "/tmp", "provider": "gemini"})
	if r := modern.json(t); r["ok"] != true {
		t.Fatalf("allProviders start gemini: %v", r)
	}
	old.send(t, map[string]any{"type": "start", "id": "st-agy", "dir": "/tmp", "provider": "antigravity"})
	if r := old.json(t); r["ok"] != true {
		t.Fatalf("legacy start Antigravity: %v", r)
	}
}

type unopenedChats struct {
	*fakeChats
	reads int
}

func (f *unopenedChats) Read(string, int64) (proto.ChatDeltas, error) {
	f.reads++
	return proto.ChatDeltas{}, errors.New("unopened chat")
}

func TestLegacySessionListDoesNotReadChats(t *testing.T) {
	f := &unopenedChats{fakeChats: newFakeChats(t)}
	f.chats = []model.Chat{{ID: "unopened", Provider: model.ProviderClaude}}
	s := &Server{Chats: f}
	var sent map[string]listed
	if frame := s.list(&sent, true, false, false); !strings.Contains(string(frame), "unopened") {
		t.Errorf("unopened chat missing from %s", frame)
	}
	s.list(&sent, false, false, false)
	if f.reads != 0 {
		t.Errorf("listing called Read %d times", f.reads)
	}
}

func TestOnlyLegacyProviders(t *testing.T) {
	for raw, want := range map[string]bool{
		``:                  true,
		`{"text":"no key"}`: true,
		`{"provider":"","content":[{"provider":"claude"},{"provider":null}]}`: true,
		`{"provider":"codex","text":"say \"provider\":\"gemini\""}`:           true,
		`{"provider":"gemini"}`:      false,
		`{"Provider" :"gemini"}`:     false,
		`{"\u0070rovider":"gemini"}`: false,
		`{"provider":"claude","pendingProviderSelection":{"mode":"gemini"}}`: false,
		`{"provider":"claude","turns":[{"provider":"jev"}]}`:                 false,
		`{"provider": "claude"}`:                                             true,
		`{"provider":"antigravity","text":"say \"hello\""}`:                  true,
		`{"usageReports":[{"provider":"antigravity"}]}`:                      false,
	} {
		if got := onlyLegacyProviders([]byte(raw)); got != want {
			t.Errorf("onlyLegacyProviders(%s) = %v, want %v", raw, got, want)
		}
	}
}
