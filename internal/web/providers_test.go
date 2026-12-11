package web

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	chat "github.com/quanticstudios/pitwall/internal/session"
)

type fakeProviderChats struct {
	*fakeChats
	providers []proto.ChatProvider
	snaps     map[string]chat.Snapshot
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
	settings config.Settings
	got      []proto.HostCheck
	problems []proto.HostProblem
}

func (f *fakeHostChecker) Settings() config.Settings { return f.settings }

func (f *fakeHostChecker) CheckStart(_ context.Context, m proto.HostCheck) []proto.HostProblem {
	f.mu.Lock()
	f.got = append(f.got, m)
	f.mu.Unlock()
	return f.problems
}

func (f *fakeHostChecker) checks() []proto.HostCheck {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.got)
}

func TestWebListProviders(t *testing.T) {
	fc := &fakeProviderChats{
		fakeChats: newFakeChats(t),
		providers: []proto.ChatProvider{
			{ID: model.ProviderAntigravity, Name: "antigravity", Path: "/usr/bin/agy", Version: "1.5.26", SignedIn: "yes"},
			{ID: model.ProviderClaude, Name: "claude", Path: "/usr/bin/claude", Version: "2.1.339", SignedIn: "no", Fix: "Run `claude login`"},
			{ID: model.ProviderOpenCode, Name: "opencode", SignedIn: "unknown", Fix: "Install OpenCode and add `opencode` to PATH"},
			{ID: model.Provider("acp:custom"), Name: "custom"},
		},
	}
	s, hs := newServer(t, fixed(goodToken))
	s.Chats = fc
	c, _ := dial(t, hs, "", "")
	c.send(t, hi(goodToken, Protocol))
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
	if cl["id"] != "claude" || cl["path"] != "/usr/bin/claude" || cl["version"] != "2.1.339" || cl["signed_in"] != "no" || cl["fix"] != "Run `claude login`" {
		t.Fatalf("claude entry: %v", cl)
	}
	oc := provs[2].(map[string]any)
	if _, hasPath := oc["path"]; hasPath || oc["signed_in"] != "unknown" {
		t.Fatalf("missing opencode entry: %v", oc)
	}
}

func TestWebHostCheck(t *testing.T) {
	hc := &fakeHostChecker{
		settings: config.Settings{
			Presets: []config.AgentPreset{{Name: "safe", Agent: "claude", Guard: true}},
		},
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

	c.send(t, map[string]any{"type": "hostCheck", "id": "h1", "preset": "safe", "repo": "~/src"})
	r := c.json(t)
	if r["ok"] != true || r["id"] != "h1" {
		t.Fatalf("hostCheck: %v", r)
	}
	probs := r["data"].(map[string]any)["problems"].([]any)
	if len(probs) != 1 || probs[0].(map[string]any)["what"] != "claude is not on the daemon's PATH" {
		t.Fatalf("problems: %v", probs)
	}
	if got := hc.checks(); len(got) != 1 || got[0].Repo != "~/src" || !slices.Contains(got[0].Env, "PITWALL_GUARD=1") {
		t.Fatalf("CheckStart got: %+v", got)
	}

	// Unknown keys are ignored on WebSocket per protocol rules, while other control commands stay unsupported.
	c.send(t, map[string]any{"type": "hostCheck", "id": "h2", "cmd": []string{"sh"}, "extra": 1})
	if r := c.json(t); r["ok"] != true || r["id"] != "h2" {
		t.Fatalf("unknown field on WebSocket hostCheck: %v", r)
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
	c.send(t, hi(goodToken, Protocol))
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
