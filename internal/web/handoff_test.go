package web

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/quanticstudios/pitwall/internal/model"
)

// fakeHandoff is fakeGit that also serves the worktree commands, and keeps
// the exportHandoff requests that reach it.
type fakeHandoff struct {
	*fakeGit
	exports int
}

func (f *fakeHandoff) WorktreeCommand(_ context.Context, typ string, _ WorktreeRequest, _ func(map[string]any)) (map[string]any, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if typ == "exportHandoff" {
		f.exports++
	}
	return map[string]any{"handoff": map[string]any{
		"chat": map[string]any{"sessionId": "chat-1", "dir": "/r", "provider": "claude", "snapshot": map[string]any{}},
		"git":  map[string]any{"format": 1, "objectFormat": "sha1", "capture": "per-file", "head": "eb7213d2f00d5c0de1a2b3c4d5e6f708192a3b4c"},
	}}, nil
}

// TestHandoffScope: exportHandoff is offered to and served for the
// git.write token only, refused to the plain one, and answers unsupported
// on an OS not cleared for it, whatever the token, without reaching the
// daemon.
func TestHandoffScope(t *testing.T) {
	cleared := handoffCleared.Load()
	t.Cleanup(func() { handoffCleared.Store(cleared) })
	g, s, hs := gitServer(t)
	f := &fakeHandoff{fakeGit: g}
	s.Chats, s.GitWrite = f, fixed(gitToken)
	call := func(token string) (caps []any, m map[string]any) {
		var v viewer
		c, _ := dial(t, hs, "", "")
		c.send(t, hi(token, Protocol))
		caps = c.json(t)["capabilities"].([]any)
		c.send(t, map[string]any{"type": "exportHandoff", "id": "1", "sessionId": "chat-1"})
		return caps, expectResult(t, &v, c, "1", token == gitToken && handoffCleared.Load())
	}
	if caps, m := call(goodToken); slices.Contains(caps, any("exportHandoff")) || m["code"] != map[bool]string{true: "refused", false: "unsupported"}[cleared] {
		t.Fatalf("plain token: %v %v", caps, m)
	}
	if caps, _ := call(gitToken); slices.Contains(caps, any("exportHandoff")) != cleared {
		t.Fatalf("git.write token on %v: capabilities %v", cleared, caps)
	}
	handoffCleared.Store(false)
	if caps, m := call(gitToken); slices.Contains(caps, any("exportHandoff")) || m["code"] != "unsupported" {
		t.Fatalf("an OS not cleared: %v %v", caps, m)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if want := map[bool]int{true: 1, false: 0}[cleared]; f.exports != want {
		t.Fatalf("%d exports reached the daemon, want %d", f.exports, want)
	}
}

// TestHandoffProviders: an export of a chat of each provider pitwall runs,
// an ACP agent's included, validates against the schema (H7).
func TestHandoffProviders(t *testing.T) {
	root := loadSchema(t)
	def := root["$defs"].(schema)["handoffExport"].(schema)
	for _, p := range append(slices.Clone(model.Agents), "acp:agent") {
		v := map[string]any{
			"chat": map[string]any{"sessionId": "chat-1", "dir": "/r", "provider": string(p), "model": "m", "effort": "high",
				"permissionMode": "default", "title": "t", "pinned": false, "createdAt": "2026-12-21T00:00:00Z", "updatedAt": "2026-12-21T00:00:00Z", "snapshot": map[string]any{}},
			"git": map[string]any{"format": 1, "objectFormat": "sha1", "capture": "per-file", "branch": "main", "head": "eb7213d2f00d5c0de1a2b3c4d5e6f708192a3b4c",
				"base": "eb7213d2f00d5c0de1a2b3c4d5e6f708192a3b4c", "bundle": "AA==", "patch": "AA==", "skipped": []any{"x"}, "submodules": []any{"sub"}},
		}
		var value any
		if err := json.Unmarshal(mustJSON(v), &value); err != nil {
			t.Fatal(err)
		}
		if errs := validate(root, def, value, "handoff"); len(errs) != 0 {
			t.Errorf("%s: %v", p, errs)
		}
	}
}
