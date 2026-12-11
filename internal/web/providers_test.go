package web

import (
	"context"
	"slices"
	"sync"
	"testing"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

type fakeProviderChats struct {
	*fakeChats
	providers []proto.ChatProvider
}

func (f *fakeProviderChats) Do(m any) any {
	if _, ok := m.(proto.ChatProviders); ok {
		return proto.ChatProviderList{Providers: f.providers}
	}
	return f.fakeChats.Do(m)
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

	// Unknown field is rejected as invalid, and control commands stay unsupported.
	c.send(t, map[string]any{"type": "hostCheck", "id": "h2", "cmd": []string{"sh"}, "extra": 1})
	if r := c.json(t); r["code"] != "invalid" {
		t.Fatalf("unknown field: %v", r)
	}
	c.send(t, map[string]any{"type": "newTab", "id": "h3", "dir": "/tmp", "cmd": []string{"sh"}})
	if r := c.json(t); r["code"] != "unsupported" {
		t.Fatalf("newTab on WebSocket: %v", r)
	}
}
