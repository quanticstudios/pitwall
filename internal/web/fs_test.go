package web

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/pinned"
	"github.com/quanticstudios/pitwall/internal/workfs"
)

// fakeWorkspace is fakeChats with one trusted repo top for chat-1.
type fakeWorkspace struct {
	*fakeChats
	repo pinned.Repo
}

func (f *fakeWorkspace) WorkspaceRoot(id string) (*workfs.Root, error) {
	if id != "chat-1" {
		return nil, errors.New("no such chat")
	}
	h, err := f.repo.Open()
	if err != nil {
		return nil, err
	}
	_, chain, err := pinned.OpenChain(f.repo.Path)
	if err != nil {
		h.Close()
		return nil, err
	}
	return workfs.New(h, f.repo, chain, workfs.Guard{})
}

// TestFSCommands: every fs command's results and refusals match the
// schema; fsWriteFile is offered and runs only with git.write.
func TestFSCommands(t *testing.T) {
	if !fsServed {
		t.Skip("the fs commands are not served on " + runtime.GOOS)
	}
	isolateGit(t)
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	writeT(t, filepath.Join(dir, "a.txt"), "the needle\n")
	repo, err := pinned.Trust(dir)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeWorkspace{fakeChats: newFakeChats(t), repo: repo}
	s, hs := newServer(t, fixed(goodToken))
	s.Chats = f
	s.GitWrite = fixed(gitToken)
	var v viewer
	n := 0
	call := func(c *client, m map[string]any, wantOK bool) map[string]any {
		t.Helper()
		n++
		id := string(rune('a'+n%26)) + string(rune('a'+n/26))
		m["id"] = id
		c.send(t, m)
		return expectResult(t, &v, c, id, wantOK)
	}

	plain, _ := dial(t, hs, "", "")
	plain.send(t, hi(goodToken, Protocol))
	caps := plain.json(t)["capabilities"].([]any)
	if !slices.Contains(caps, any("fsReadFile")) || slices.Contains(caps, any("fsWriteFile")) || slices.Contains(caps, any("gitClone")) {
		t.Fatalf("plain token capabilities %v", caps)
	}
	if d := call(plain, map[string]any{"type": "fsListDir", "sessionId": "chat-1"}, true)["data"].(map[string]any); d["truncated"] != false || len(d["entries"].([]any)) != 1 {
		t.Fatalf("fsListDir %v", d)
	}
	if d := call(plain, map[string]any{"type": "fsListDir", "sessionId": "chat-1", "limit": 1}, true)["data"].(map[string]any); len(d["entries"].([]any)) != 1 {
		t.Fatalf("fsListDir limit 1 %v", d)
	}
	if d := call(plain, map[string]any{"type": "fsReadFile", "sessionId": "chat-1", "path": "a.txt"}, true)["data"].(map[string]any); d["text"] != "the needle\n" {
		t.Fatalf("fsReadFile %v", d)
	}
	if d := call(plain, map[string]any{"type": "fsSearchContent", "sessionId": "chat-1", "query": "needle"}, true)["data"].(map[string]any); len(d["matches"].([]any)) != 1 || d["untrackedSearched"] != true {
		t.Fatalf("fsSearchContent %v", d)
	}
	for _, c := range []struct {
		m    map[string]any
		code string
	}{
		{map[string]any{"type": "fsReadFile", "sessionId": "chat-1", "path": ".git/config"}, "refused"},
		{map[string]any{"type": "fsReadFile", "sessionId": "chat-1", "path": "../x"}, "invalid"},
		{map[string]any{"type": "fsReadFile", "sessionId": "chat-1", "path": "gone"}, "not-found"},
		{map[string]any{"type": "fsWriteFile", "sessionId": "chat-1", "path": "b.txt", "text": "x"}, "refused"},
		{map[string]any{"type": "fsSearchContent", "sessionId": "chat-1", "query": ""}, "invalid"},
		{map[string]any{"type": "gitClone", "sessionId": "chat-1", "url": "https://example.com/r.git", "path": "r"}, "unsupported"},
	} {
		if r := call(plain, c.m, false); r["code"] != c.code {
			t.Errorf("%v: %v, want %s", c.m, r, c.code)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "b.txt")); err == nil {
		t.Fatal("fsWriteFile wrote with the plain token")
	}

	g, _ := dial(t, hs, "", "")
	g.send(t, hi(gitToken, Protocol))
	if caps := g.json(t)["capabilities"].([]any); !slices.Contains(caps, any("fsWriteFile")) {
		t.Fatalf("git.write capabilities %v", caps)
	}
	call(g, map[string]any{"type": "fsWriteFile", "sessionId": "chat-1", "path": "sub/b.txt", "text": "written"}, true)
	if b, _ := os.ReadFile(filepath.Join(dir, "sub", "b.txt")); string(b) != "written" {
		t.Fatalf("b.txt = %q", b)
	}
	if r := call(g, map[string]any{"type": "fsWriteFile", "sessionId": "chat-1", "path": ".mcp.json", "text": "{}"}, false); r["code"] != "refused" {
		t.Fatalf("fsWriteFile .mcp.json: %v", r)
	}
}

// TestFSAuthOffReader: a slow gate on one request does not hold up the
// next frame on the connection (F9).
func TestFSAuthOffReader(t *testing.T) {
	if !fsServed {
		t.Skip("the fs commands are not served on " + runtime.GOOS)
	}
	release := make(chan struct{})
	hook := func() { <-release }
	fsBlocked.Store(&hook)
	t.Cleanup(func() { fsBlocked.Store(nil) })
	f := &fakeWorkspace{fakeChats: newFakeChats(t)}
	s, hs := newServer(t, fixed(goodToken))
	s.Chats = f
	c, _ := dial(t, hs, "", "")
	c.send(t, hi(goodToken, Protocol))
	c.json(t)
	var v viewer
	c.send(t, map[string]any{"type": "fsListDir", "id": "slow", "sessionId": "chat-1"})
	c.send(t, map[string]any{"type": "listProjects", "id": "fast"})
	done := make(chan map[string]any, 1)
	go func() { done <- expectResult(t, &v, c, "fast", true) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the next frame waited on the fs command's gate")
	}
	close(release)
}

// TestFSSearchReplyCap: the whole fsSearchContent reply, envelope and a
// long id included, stays at most MaxSearchReply bytes encoded.
func TestFSSearchReplyCap(t *testing.T) {
	if !fsServed {
		t.Skip("the fs commands are not served on " + runtime.GOOS)
	}
	isolateGit(t)
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	writeT(t, filepath.Join(dir, "a.txt"), strings.Repeat("the needle\n", 500))
	repo, err := pinned.Trust(dir)
	if err != nil {
		t.Fatal(err)
	}
	m0 := workfs.MaxSearchReply
	t.Cleanup(func() { workfs.MaxSearchReply = m0 })
	workfs.MaxSearchReply = 4096
	s, hs := newServer(t, fixed(goodToken))
	s.Chats = &fakeWorkspace{fakeChats: newFakeChats(t), repo: repo}
	c, _ := dial(t, hs, "", "")
	c.send(t, hi(goodToken, Protocol))
	c.json(t)
	var v viewer
	id := strings.Repeat("i", 1000)
	c.send(t, map[string]any{"type": "fsSearchContent", "id": id, "sessionId": "chat-1", "query": "needle", "limit": 1000})
	r := expectResult(t, &v, c, id, true)
	b, _ := json.Marshal(r)
	if d := r["data"].(map[string]any); len(b) > 4096 || d["truncatedBy"] != "reply" {
		t.Fatalf("reply of %d bytes, truncatedBy %v; want at most 4096 and reply", len(b), d["truncatedBy"])
	}
}
