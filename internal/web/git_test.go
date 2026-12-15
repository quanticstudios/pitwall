package web

import (
	"context"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/quanticstudios/pitwall/internal/model"
)

const gitToken = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// fakeGit is fakeForge that also runs git commands, and keeps them.
type fakeGit struct {
	*fakeForge
	got []GitRequest
}

func (f *fakeGit) Git(_ context.Context, r GitRequest) (map[string]any, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.got = append(f.got, r)
	return map[string]any{"head": r.Type}, nil
}

// TestGitScope: the plain token reads and is refused every write, merges
// included; the git.write token is welcomed with the writes and runs them,
// mergePR through the same git path.
func TestGitScope(t *testing.T) {
	fc := newFakeChats(t)
	fc.chats = []model.Chat{{ID: "chat-1", WorkspaceID: "w", Provider: model.ProviderClaude, State: "ready"}}
	f := &fakeGit{fakeForge: &fakeForge{fakeChats: fc, prs: map[string]model.PR{"w": {Number: 7, State: model.PROpen}}}}
	s, hs := newServer(t, fixed(goodToken))
	s.Chats = f
	s.GitWrite = fixed(gitToken)
	var v viewer

	c, _ := dial(t, hs, "", "")
	c.send(t, hi(goodToken, Protocol))
	caps := c.json(t)["capabilities"].([]any)
	if !slices.Contains(caps, any("gitStatus")) || slices.Contains(caps, any("gitPush")) || slices.Contains(caps, any(GitScope)) || slices.Contains(caps, any("mergePR")) {
		t.Fatalf("plain token capabilities %v", caps)
	}
	c.send(t, map[string]any{"type": "gitStatus", "id": "1", "sessionId": "chat-1"})
	if d := expectResult(t, &v, c, "1", true)["data"].(map[string]any); d["head"] != "gitStatus" {
		t.Fatalf("gitStatus %v", d)
	}
	for i, typ := range gitWrites {
		id := string(rune('a' + i))
		c.send(t, map[string]any{"type": typ, "id": id, "sessionId": "chat-1", "expectedBranch": "fix", "message": "m"})
		if m := expectResult(t, &v, c, id, false); m["code"] != "refused" {
			t.Fatalf("%s with the plain token: %v", typ, m)
		}
	}
	c.send(t, map[string]any{"type": "mergePR", "id": "2", "sessionId": "chat-1", "method": "squash"})
	if m := expectResult(t, &v, c, "2", false); m["code"] != "refused" {
		t.Fatalf("mergePR with a method and the plain token: %v", m)
	}
	c.send(t, map[string]any{"type": "mergePR", "id": "3", "sessionId": "chat-1"})
	if m := expectResult(t, &v, c, "3", false); m["code"] != "refused" {
		t.Fatalf("plain mergePR with the plain token: %v", m)
	}

	g, _ := dial(t, hs, "", "")
	g.send(t, hi(gitToken, Protocol))
	caps = g.json(t)["capabilities"].([]any)
	if !slices.Contains(caps, any("gitPush")) || !slices.Contains(caps, any(GitScope)) || !slices.Contains(caps, any("listSessions")) || !slices.Contains(caps, any("mergePR")) {
		t.Fatalf("git.write token capabilities %v", caps)
	}
	g.send(t, map[string]any{"type": "gitCommit", "id": "4", "sessionId": "chat-1", "message": "m"})
	if m := expectResult(t, &v, g, "4", false); m["code"] != "invalid" {
		t.Fatalf("gitCommit without expectedBranch: %v", m)
	}
	g.send(t, map[string]any{"type": "gitCommit", "id": "5", "sessionId": "chat-1", "message": "m", "expectedBranch": "fix", "paths": []string{"a.go"}})
	expectResult(t, &v, g, "5", true)
	g.send(t, map[string]any{"type": "mergePR", "id": "6", "sessionId": "chat-1", "method": "octopus"})
	if m := expectResult(t, &v, g, "6", false); m["code"] != "invalid" {
		t.Fatalf("mergePR with a bad method: %v", m)
	}
	g.send(t, map[string]any{"type": "mergePR", "id": "7", "sessionId": "chat-1", "method": "rebase", "auto": true})
	expectResult(t, &v, g, "7", true)
	g.send(t, map[string]any{"type": "mergePR", "id": "8", "sessionId": "chat-1"})
	expectResult(t, &v, g, "8", true)

	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.got) != 4 || f.got[3].Type != "mergePR" || f.got[1].Type != "gitCommit" || !slices.Equal(f.got[1].Paths, []string{"a.go"}) || !reflect.DeepEqual(f.got[2], GitRequest{Type: "mergePR", SessionID: "chat-1", Limit: 100, Method: "rebase", Auto: true}) {
		t.Fatalf("git got %+v", f.got)
	}
	if len(f.merged) != 0 {
		t.Fatalf("mergePR went around the git checks: %v", f.merged)
	}
}

// TestGitScopeNeedsGrant: with no git.write token granted, a token that
// is not web.json's is refused at hello, whatever it looks like.
func TestGitScopeNeedsGrant(t *testing.T) {
	s, hs := newServer(t, fixed(goodToken))
	s.Chats = newFakeChats(t)
	s.GitWrite = fixed("")
	c, _ := dial(t, hs, "", "")
	c.send(t, hi(gitToken, Protocol))
	if code, _ := c.closed(t); code != 4001 {
		t.Fatalf("close code %d, want 4001", code)
	}
}

// TestGrant: Grant adds a git.write token next to the plain one and takes
// it away; Rotate replaces both, and adds none that was not granted.
func TestGrant(t *testing.T) {
	path := filepath.Join(t.TempDir(), "web.json")
	if f, _ := Rotate(path); f.GitWrite != "" {
		t.Fatalf("rotate granted git.write: %+v", f)
	}
	f, err := Grant(path, true)
	if err != nil || !tokenRe.MatchString(f.GitWrite) || f.GitWrite == f.Token {
		t.Fatalf("grant: %+v %v", f, err)
	}
	r, _ := Rotate(path)
	if r.GitWrite == f.GitWrite || !tokenRe.MatchString(r.GitWrite) {
		t.Fatalf("rotate kept the git.write token: %+v", r)
	}
	if f, _ := Grant(path, false); f.GitWrite != "" || f.Token != r.Token {
		t.Fatalf("revoke: %+v", f)
	}
}
