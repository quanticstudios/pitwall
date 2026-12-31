package web

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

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
	if r.Type == "mergePR" && r.DeleteBranch {
		return map[string]any{"merged": true, "branchDeleted": true, "warning": "the repo's config changed"}, nil
	}
	if r.Type == "mergePR" {
		return nil, nil // as the daemon's merge answers
	}
	return map[string]any{"head": r.Type}, nil
}

// TestGitScope: the plain token reads and is refused every write, mergePR
// in any form included; the git.write token is welcomed with the writes
// and runs them.
func TestGitScope(t *testing.T) {
	f, s, hs := gitServer(t)
	s.GitWrite = fixed(gitToken)
	var v viewer

	c, _ := dial(t, hs, "", "")
	c.send(t, hi(goodToken, Protocol))
	caps := c.json(t)["capabilities"].([]any)
	if !slices.Contains(caps, any("gitStatus")) || slices.Contains(caps, any("gitPush")) || slices.Contains(caps, any(GitScope)) || slices.Contains(caps, any("mergePR")) || slices.Contains(caps, any("approveWorkflows")) || !slices.Contains(caps, any(RichChecks)) {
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
	for i, opt := range []map[string]any{{}, {"method": "squash"}, {"auto": true}, {"deleteBranch": true}} {
		id := string(rune('p' + i))
		m := map[string]any{"type": "mergePR", "id": id, "sessionId": "chat-1"}
		maps.Copy(m, opt)
		c.send(t, m)
		if m := expectResult(t, &v, c, id, false); m["code"] != "refused" {
			t.Fatalf("mergePR %v with the plain token: %v", opt, m)
		}
	}

	g, _ := dial(t, hs, "", "")
	g.send(t, hi(gitToken, Protocol))
	caps = g.json(t)["capabilities"].([]any)
	if !slices.Contains(caps, any("gitPush")) || !slices.Contains(caps, any(GitScope)) || !slices.Contains(caps, any("listSessions")) || !slices.Contains(caps, any("mergePR")) || !slices.Contains(caps, any("approveWorkflows")) {
		t.Fatalf("git.write token capabilities %v", caps)
	}
	g.send(t, map[string]any{"type": "gitCommit", "id": "4", "sessionId": "chat-1", "message": "m"})
	if m := expectResult(t, &v, g, "4", false); m["code"] != "invalid" {
		t.Fatalf("gitCommit without expectedBranch: %v", m)
	}
	g.send(t, map[string]any{"type": "gitCommit", "id": "5", "sessionId": "chat-1", "message": "m", "expectedBranch": "fix", "paths": []string{"a.go"}})
	expectResult(t, &v, g, "5", true)
	g.send(t, map[string]any{"type": "mergePR", "id": "6", "sessionId": "chat-1", "method": "octopus", "expectedHead": "abc"})
	if m := expectResult(t, &v, g, "6", false); m["code"] != "invalid" {
		t.Fatalf("mergePR with a bad method: %v", m)
	}
	g.send(t, map[string]any{"type": "mergePR", "id": "7", "sessionId": "chat-1", "method": "rebase", "auto": true, "expectedHead": "abc"})
	expectResult(t, &v, g, "7", true)
	// With no expectedHead pitwall cannot tell which head the client saw.
	g.send(t, map[string]any{"type": "mergePR", "id": "8", "sessionId": "chat-1"})
	if m := expectResult(t, &v, g, "8", false); m["code"] != "invalid" {
		t.Fatalf("mergePR without expectedHead: %v", m)
	}
	g.send(t, map[string]any{"type": "approveWorkflows", "id": "9", "sessionId": "chat-1"})
	if m := expectResult(t, &v, g, "9", false); m["code"] != "invalid" {
		t.Fatalf("approveWorkflows without expectedHead: %v", m)
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.got) != 3 || f.got[1].Type != "gitCommit" || !slices.Equal(f.got[1].Paths, []string{"a.go"}) || !reflect.DeepEqual(f.got[2], GitRequest{Type: "mergePR", SessionID: "chat-1", Limit: 100, Method: "rebase", Auto: true, ExpectedHead: "abc"}) {
		t.Fatalf("git got %+v", f.got)
	}
}

// gitServer is a server whose chats are a fakeGit with chat-1 in tab w,
// which has pull request #7.
func gitServer(t *testing.T) (*fakeGit, *Server, *httptest.Server) {
	fc := newFakeChats(t)
	fc.chats = []model.Chat{{ID: "chat-1", WorkspaceID: "w", Provider: model.ProviderClaude, State: "ready"}}
	f := &fakeGit{fakeForge: &fakeForge{fakeChats: fc, prs: map[string]model.PR{"w": {Number: 7, State: model.PROpen,
		Checks: []model.Check{{Name: "ci", State: model.CheckFail, Status: "action-required", URL: "https://ci.example/1", Workflow: "CI", Started: time.Unix(1, 0).UTC()}}}}}}
	s, hs := newServer(t, fixed(goodToken))
	s.Chats = f
	return f, s, hs
}

// TestMergeFrameDecodes: a mergePR whose options do not decode, or are
// null, is invalid, and nothing merges, whatever the token.
func TestMergeFrameDecodes(t *testing.T) {
	f, s, hs := gitServer(t)
	s.GitWrite = fixed(gitToken)
	var v viewer
	for _, tok := range []string{goodToken, gitToken} {
		c, _ := dial(t, hs, "", "")
		c.send(t, hi(tok, Protocol))
		c.json(t)
		for i, auto := range []any{"true", nil} {
			id := string(rune('1' + i))
			c.send(t, map[string]any{"type": "mergePR", "id": id, "sessionId": "chat-1", "expectedHead": "abc", "auto": auto})
			if m := expectResult(t, &v, c, id, false); m["code"] != "invalid" {
				t.Fatalf("mergePR with auto %#v: %v", auto, m)
			}
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.got) != 0 {
		t.Fatalf("a malformed mergePR ran: %v", f.got)
	}
}

// TestForgeOnlyMerge: a server with pull requests but no git serves no
// mergePR, whatever the token, rather than merge without the git write's
// checks.
func TestForgeOnlyMerge(t *testing.T) {
	f, s, hs := gitServer(t)
	s.Chats = f.fakeForge
	s.GitWrite = fixed(gitToken)
	var v viewer
	for i, tok := range []string{goodToken, gitToken} {
		c, _ := dial(t, hs, "", "")
		c.send(t, hi(tok, Protocol))
		if caps := c.json(t)["capabilities"].([]any); slices.Contains(caps, any("mergePR")) {
			t.Fatalf("capabilities %v", caps)
		}
		id := string(rune('1' + i))
		c.send(t, map[string]any{"type": "mergePR", "id": id, "sessionId": "chat-1"})
		if m := expectResult(t, &v, c, id, false); m["code"] != "unsupported" {
			t.Fatalf("mergePR on a server with no git: %v", m)
		}
	}
}

// TestPairedSessionNoScope: a browser or phone session's hello token, on a
// server that also has a git.write token, reads but is not welcomed with
// the scope and is refused every write, a plain mergePR included.
func TestPairedSessionNoScope(t *testing.T) {
	f, _, _ := gitServer(t)
	open := filepath.Join(t.TempDir(), "web-open.json")
	s := &Server{Token: fixed(goodToken), GitWrite: fixed(gitToken), Version: "test", Chats: f, OpenPath: open,
		Client: &Client{Dir: "testdata/bundle", Live: func(owner string) bool { return owner == goodToken }}}
	hs := httptest.NewServer(s.Handler())
	t.Cleanup(func() { s.Close(); hs.Close() })
	resp := get(t, hs, "/_pitwall/bootstrap", openSession(t, hs, open))
	var b struct{ Token string }
	if err := json.Unmarshal([]byte(body(resp)), &b); err != nil || !tokenRe.MatchString(b.Token) {
		t.Fatalf("bootstrap: %v %+v", err, b)
	}
	var v viewer
	c, _ := dial(t, hs, "", "")
	c.send(t, hi(b.Token, Protocol))
	if caps := c.json(t)["capabilities"].([]any); slices.Contains(caps, any(GitScope)) || slices.Contains(caps, any("gitPush")) {
		t.Fatalf("session capabilities %v", caps)
	}
	c.send(t, map[string]any{"type": "gitPush", "id": "1", "sessionId": "chat-1", "expectedBranch": "fix"})
	if m := expectResult(t, &v, c, "1", false); m["code"] != "refused" {
		t.Fatalf("gitPush from a session: %v", m)
	}
	c.send(t, map[string]any{"type": "mergePR", "id": "2", "sessionId": "chat-1"})
	if m := expectResult(t, &v, c, "2", false); m["code"] != "refused" {
		t.Fatalf("mergePR from a session: %v", m)
	}
	c.send(t, map[string]any{"type": "prChecks", "id": "3", "sessionId": "chat-1"})
	expectResult(t, &v, c, "3", true)
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.got) != 1 || f.got[0].Type != "prChecks" {
		t.Fatalf("git got %+v", f.got)
	}
}

// TestRichChecks: the list, streamed or from listSessions, carries a
// check's detail only to a client that asked for richChecks in its hello.
func TestRichChecks(t *testing.T) {
	_, _, hs := gitServer(t)
	for _, rich := range []bool{false, true} {
		var v viewer
		c, _ := dial(t, hs, "", "")
		h := hi(goodToken, Protocol)
		if rich {
			h["capabilities"] = []string{RichChecks}
		}
		c.send(t, h)
		c.json(t)
		c.send(t, map[string]any{"type": "subscribeSessions", "id": "1"})
		expectResult(t, &v, c, "1", true)
		check := v.next(t, c)["chats"].([]any)[0].(map[string]any)["pr"].(map[string]any)["checks"].([]any)[0].(map[string]any)
		if _, has := check["status"]; has != rich || rich && (check["url"] != "https://ci.example/1" || check["workflow"] != "CI" || check["startedAt"] == nil) {
			t.Fatalf("rich %v: check %v", rich, check)
		}
		c.send(t, map[string]any{"type": "listSessions", "id": "2"})
		check = expectResult(t, &v, c, "2", true)["data"].(map[string]any)["chats"].([]any)[0].(map[string]any)["pr"].(map[string]any)["checks"].([]any)[0].(map[string]any)
		if _, has := check["status"]; has != rich {
			t.Fatalf("rich %v: listSessions check %v", rich, check)
		}
	}
}

// TestV050Frames: an old client's hello, the welcome it gets, its plain
// mergePR with the plain token and the refusal, and the same mergePR with
// the git.write token, invalid without expectedHead, all match the schema
// Arke pins, v0.5.0's.
func TestV050Frames(t *testing.T) {
	root := load(t, "testdata/web-protocol.v0.5.0.schema.json").(schema)
	_, s, hs := gitServer(t)
	s.GitWrite = fixed(gitToken)
	var frames []any
	for _, tok := range []string{goodToken, gitToken} {
		c, _ := dial(t, hs, "", "")
		send := func(m map[string]any) {
			var sent any
			b, _ := json.Marshal(m)
			json.Unmarshal(b, &sent)
			frames = append(frames, sent)
			c.send(t, m)
		}
		send(hi(tok, Protocol))
		frames = append(frames, c.json(t))
		send(map[string]any{"type": "mergePR", "id": "1", "sessionId": "chat-1"})
		m := c.json(t)
		frames = append(frames, m)
		if want := map[string]string{goodToken: "refused", gitToken: "invalid"}[tok]; m["ok"] != false || m["code"] != want {
			t.Fatalf("v0.5.0 mergePR, want %s: %v", want, m)
		}
	}
	for _, f := range frames {
		if errs := validate(root, root, f, "frame"); len(errs) > 0 {
			t.Errorf("v0.5.0 rejects %v: %v", f, errs)
		}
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

// fakeDeleter is fakeGit whose mergePR serves deleteBranch when on.
type fakeDeleter struct {
	*fakeGit
	on bool
}

func (f fakeDeleter) DeletesBranches() bool { return f.on }

// TestDeleteBranchCapability: deleteBranch is offered only to the git.write
// token, and only by a server whose mergePR serves it; the plain token is
// refused it whatever the server.
func TestDeleteBranchCapability(t *testing.T) {
	for _, on := range []bool{true, false} {
		f, s, hs := gitServer(t)
		s.GitWrite = fixed(gitToken)
		s.Chats = fakeDeleter{f, on}
		for _, tok := range []string{goodToken, gitToken} {
			c, _ := dial(t, hs, "", "")
			c.send(t, hi(tok, Protocol))
			caps := c.json(t)["capabilities"].([]any)
			if want := on && tok == gitToken; slices.Contains(caps, any(DeleteBranch)) != want {
				t.Fatalf("server serving deleteBranch %v, git.write %v: capabilities %v", on, tok == gitToken, caps)
			}
		}
	}
	_, s, hs := gitServer(t)
	s.GitWrite = fixed(gitToken)
	c, _ := dial(t, hs, "", "")
	c.send(t, hi(gitToken, Protocol))
	if caps := c.json(t)["capabilities"].([]any); slices.Contains(caps, any(DeleteBranch)) {
		t.Fatalf("a Git with no DeletesBranches offers deleteBranch: %v", caps)
	}
	// A warning after the commit point is the result's, not its data's (B9).
	var v viewer
	c.send(t, map[string]any{"type": "mergePR", "id": "1", "sessionId": "chat-1", "expectedHead": "abc", "deleteBranch": true})
	m := expectResult(t, &v, c, "1", true)
	if d, _ := m["data"].(map[string]any); m["warning"] != "the repo's config changed" || d["warning"] != nil || d["branchDeleted"] != true {
		t.Fatalf("mergePR with a warning: %v", m)
	}
}

// fakeBlocker is fakeGit whose mergePR with deleteBranch waits until its
// context ends, and says how it ended.
type fakeBlocker struct {
	*fakeGit
	ended chan error
}

func (f fakeBlocker) DeletesBranches() bool { return true }

func (f fakeBlocker) Git(ctx context.Context, r GitRequest) (map[string]any, error) {
	if !r.DeleteBranch {
		return f.fakeGit.Git(ctx, r)
	}
	select {
	case <-ctx.Done():
		f.ended <- ctx.Err()
	case <-time.After(5 * time.Second):
		f.ended <- nil
	}
	return nil, ctx.Err()
}

// TestDeleteBranchCancelOnClose: a connection that closes while mergePR
// with deleteBranch runs cancels it, so the branch is kept unless its push
// already started (deleteBranch.md, Cancellation).
func TestDeleteBranchCancelOnClose(t *testing.T) {
	f, s, hs := gitServer(t)
	s.GitWrite = fixed(gitToken)
	b := fakeBlocker{f, make(chan error, 1)}
	s.Chats = b
	c, _ := dial(t, hs, "", "")
	c.send(t, hi(gitToken, Protocol))
	c.json(t)
	c.send(t, map[string]any{"type": "mergePR", "id": "1", "sessionId": "chat-1", "expectedHead": "abc", "deleteBranch": true})
	time.Sleep(50 * time.Millisecond)
	c.nc.Close()
	if err := <-b.ended; !errors.Is(err, context.Canceled) {
		t.Fatalf("the request's context ended with %v, want cancelled when the connection closed", err)
	}
}

// TestRotateFleetAct: Rotate replaces a fleet.act token too, and adds none.
func TestRotateFleetAct(t *testing.T) {
	path := filepath.Join(t.TempDir(), "web.json")
	if f, _ := Rotate(path); f.FleetAct != "" {
		t.Fatalf("rotate granted fleet.act: %+v", f)
	}
	if err := write(path, File{Token: goodToken, FleetAct: gitToken}); err != nil {
		t.Fatal(err)
	}
	if f, _ := Rotate(path); f.FleetAct == gitToken || !tokenRe.MatchString(f.FleetAct) {
		t.Fatalf("rotate kept the fleet.act token: %+v", f)
	}
}
