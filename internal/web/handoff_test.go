package web

import (
	"context"
	"slices"
	"testing"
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
