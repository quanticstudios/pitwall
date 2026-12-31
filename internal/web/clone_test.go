package web

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/clone"
)

// fakeCloner is fakeGit that clones: each GitClone sends one progress
// step, then waits for release, then answers warning and err.
type fakeCloner struct {
	*fakeGit
	release chan struct{}
	warning string
	err     error
}

func (f *fakeCloner) CanClone() bool { return true }

func (f *fakeCloner) GitClone(ctx context.Context, _, _, _ string, progress func(string, int)) (string, error) {
	progress("Receiving objects", 45)
	select {
	case <-f.release:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	return f.warning, f.err
}

// TestGitCloneCommand: gitClone is offered, and runs, only with git.write
// and only on Linux; it needs sessionId, url and path; a third clone while
// two run is busy; a result carries the path and a cleanup warning, after
// a progress frame.
func TestGitCloneCommand(t *testing.T) {
	g, s, hs := gitServer(t)
	s.GitWrite = fixed(gitToken)
	f := &fakeCloner{fakeGit: g, release: make(chan struct{}), warning: "the staging folder was not removed"}
	s.Chats = f
	var v viewer

	c, _ := dial(t, hs, "", "")
	c.send(t, hi(goodToken, Protocol))
	if caps := c.json(t)["capabilities"].([]any); slices.Contains(caps, any("gitClone")) {
		t.Fatalf("plain token offered gitClone: %v", caps)
	}
	c.send(t, map[string]any{"type": "gitClone", "id": "1", "sessionId": "chat-1", "url": "https://example.com/o/r", "path": "r"})
	want := map[bool]string{true: "refused", false: "unsupported"}[runtime.GOOS == "linux"]
	if m := expectResult(t, &v, c, "1", false); m["code"] != want {
		t.Fatalf("gitClone with the plain token: %v, want %s", m, want)
	}

	g2, _ := dial(t, hs, "", "")
	g2.send(t, hi(gitToken, Protocol))
	if caps := g2.json(t)["capabilities"].([]any); slices.Contains(caps, any("gitClone")) != (runtime.GOOS == "linux") {
		t.Fatalf("git.write capabilities on %s: %v", runtime.GOOS, caps)
	}
	if runtime.GOOS != "linux" {
		return
	}
	g2.send(t, map[string]any{"type": "gitClone", "id": "2", "sessionId": "chat-1", "url": "https://example.com/o/r"})
	if m := expectResult(t, &v, g2, "2", false); m["code"] != "invalid" {
		t.Fatalf("gitClone without path: %v", m)
	}
	for _, id := range []string{"a", "b"} {
		g2.send(t, map[string]any{"type": "gitClone", "id": id, "sessionId": "chat-1", "url": "https://example.com/o/r", "path": "r"})
	}
	var progress int
	for progress < 2 {
		if m := g2.json(t); m["type"] == "gitCloneProgress" && m["phase"] == "Receiving objects" && m["percent"] == 45.0 {
			progress++
		}
	}
	g2.send(t, map[string]any{"type": "gitClone", "id": "c", "sessionId": "chat-1", "url": "https://example.com/o/r", "path": "r"})
	if m := expectResult(t, &v, g2, "c", false); m["code"] != "busy" {
		t.Fatalf("a third clone: %v, want busy", m)
	}
	close(f.release)
	for range 2 {
		m := g2.json(t)
		if m["type"] != "result" || m["ok"] != true || data(m)["path"] != "r" || m["warning"] != f.warning {
			t.Fatalf("clone result %v", m)
		}
	}
}

// TestCloneProgressQueue: progress on a client that does not read waits
// for room only until the clone's context ends, and a newer step replaces
// the one still queued (C2).
func TestCloneProgressQueue(t *testing.T) {
	c := newConn(nil, nil, true) // no writer: nothing drains
	t.Cleanup(func() { close(c.dead) })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	progress := cloneProgress(ctx, c, "64")
	progress("Receiving objects", 5)
	progress("Receiving objects", 10)
	c.mu.Lock()
	queued := slices.Clone(c.q)
	c.dropControl("gitCloneProgress\x00" + "64")
	for c.frames < maxFrames { // a queue full of other frames
		c.push(out{frame: []byte(`{}`)})
	}
	c.mu.Unlock()
	if len(queued) != 1 || !strings.Contains(string(queued[0].frame), `"percent":10`) {
		t.Fatalf("queued %d frames, want the newest step only: %v", len(queued), queued)
	}
	done := make(chan struct{})
	go func() { progress("Resolving deltas", 50); close(done) }()
	select {
	case <-done:
		t.Fatal("progress went through a full queue")
	case <-time.After(50 * time.Millisecond):
	}
	cancel() // the clone's deadline
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("progress still waits after the clone ended")
	}
}

// waitCloner clones nothing: with wait, each GitClone holds until its ctx
// ends; it reports its start and how its ctx ended.
type waitCloner struct {
	*fakeGit
	wait    bool
	started chan struct{}
	ended   chan error
}

func newWaitCloner(g *fakeGit, wait bool) *waitCloner {
	return &waitCloner{fakeGit: g, wait: wait, started: make(chan struct{}, 4), ended: make(chan error, 4)}
}

func (f *waitCloner) CanClone() bool { return true }

func (f *waitCloner) GitClone(ctx context.Context, _, _, _ string, _ func(string, int)) (string, error) {
	f.started <- struct{}{}
	if f.wait {
		<-ctx.Done()
	}
	f.ended <- ctx.Err()
	return "", ctx.Err()
}

// slotsFree waits for both clone slots to be free.
func slotsFree(t *testing.T) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); len(clones) != 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d clone slots still held", len(clones))
		}
	}
}

type fakeFileCloner struct {
	*fakeCloner
	got chan []clone.File
}

func (f *fakeFileCloner) GitCloneFiles(_ context.Context, _, _, _ string, files []clone.File, _ func(string, int)) (string, error) {
	f.got <- files
	return "", nil
}

// TestGitCloneFilesScope: files need git.write and ignored.files on one
// connection, which alone sees cloneFiles; a refused clone never starts,
// and an error about a file does not repeat its text.
func TestGitCloneFilesScope(t *testing.T) {
	if !cloneOS {
		t.Skip("gitClone is not served here")
	}
	g, s, hs := gitServer(t)
	s.GitWrite = fixed(gitToken)
	s.Scopes = func() (map[string]string, error) { return map[string]string{FilesScope: scopeToken}, nil }
	f := &fakeFileCloner{fakeCloner: &fakeCloner{fakeGit: g, release: make(chan struct{})}, got: make(chan []clone.File, 1)}
	s.Chats = f
	frame := func(files any) map[string]any {
		return map[string]any{"type": "gitClone", "id": "1", "sessionId": "chat-1", "url": "https://example.com/o/r", "path": "r", "files": files}
	}
	files := []map[string]any{{"path": ".env", "text": "A=1"}}
	for _, c := range []struct {
		name, token string
		scopes      []string
		ok          bool
	}{
		{"plain", goodToken, nil, false},
		{"git.write alone", gitToken, nil, false},
		{"ignored.files alone", scopeToken, nil, false},
		{"both", gitToken, []string{scopeToken}, true},
	} {
		var v viewer
		ws, _ := dial(t, hs, "", "")
		h := hi(c.token, Protocol)
		if c.scopes != nil {
			h["scopeTokens"] = c.scopes
		}
		ws.send(t, h)
		if got := slices.Contains(ws.json(t)["capabilities"].([]any), any("cloneFiles")); got != c.ok {
			t.Errorf("%s: cloneFiles offered %v", c.name, got)
		}
		ws.send(t, frame(files))
		if m := expectResult(t, &v, ws, "1", c.ok); !c.ok && m["code"] != "refused" {
			t.Errorf("%s: %v", c.name, m)
		}
		if !c.ok && len(f.got) != 0 {
			t.Fatalf("%s: the clone started", c.name)
		}
		if c.ok {
			ws.send(t, frame("SECRET=1"))
			if m := expectResult(t, &v, ws, "1", false); m["code"] != "invalid" || strings.Contains(m["message"].(string), "SECRET") {
				t.Errorf("files that is no list: %v", m)
			}
		}
	}
	if got := <-f.got; len(got) != 1 || got[0] != (clone.File{Path: ".env", Text: "A=1"}) {
		t.Errorf("the cloner got %+v", got)
	}
}

// TestGitCloneDisconnect: closing the connection cancels a running clone
// and frees its slot.
func TestGitCloneDisconnect(t *testing.T) {
	if !cloneOS {
		t.Skip("gitClone is not served here")
	}
	g, s, hs := gitServer(t)
	s.GitWrite = fixed(gitToken)
	f := newWaitCloner(g, true)
	s.Chats = f
	c, _ := dial(t, hs, "", "")
	c.send(t, hi(gitToken, Protocol))
	c.json(t)
	c.send(t, map[string]any{"type": "gitClone", "id": "1", "sessionId": "chat-1", "url": "https://example.com/o/r", "path": "r"})
	<-f.started
	c.nc.Close()
	select {
	case err := <-f.ended:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("the clone's context ended with %v, want canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("closing the connection did not stop the clone")
	}
	slotsFree(t)
}

// TestGitCloneDeadline: a clone past its deadline answers timeout and
// frees its slot.
func TestGitCloneDeadline(t *testing.T) {
	if !cloneOS {
		t.Skip("gitClone is not served here")
	}
	g, s, hs := gitServer(t)
	s.GitWrite = fixed(gitToken)
	f := newWaitCloner(g, true)
	s.Chats = f
	old := cloneTimeout
	cloneTimeout = 100 * time.Millisecond
	t.Cleanup(func() { cloneTimeout = old })
	var v viewer
	c, _ := dial(t, hs, "", "")
	c.send(t, hi(gitToken, Protocol))
	c.json(t)
	c.send(t, map[string]any{"type": "gitClone", "id": "1", "sessionId": "chat-1", "url": "https://example.com/o/r", "path": "r"})
	if m := expectResult(t, &v, c, "1", false); m["code"] != "timeout" {
		t.Fatalf("a clone past its deadline: %v, want timeout", m)
	}
	if err := <-f.ended; !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("the clone's context ended with %v", err)
	}
	slotsFree(t)
}

// TestGitCloneSlotFreeWhileReplyWaits: a clone that ended frees its slot
// even while its result waits for room on a client that does not read, so
// two stuck clients cannot hold every slot (C2).
func TestGitCloneSlotFreeWhileReplyWaits(t *testing.T) {
	if !cloneOS {
		t.Skip("gitClone is not served here")
	}
	f := newWaitCloner(nil, false)
	s := &Server{Chats: f}
	c := newConn(nil, nil, false) // no writer: nothing drains
	c.gitWrite = true
	c.mu.Lock()
	for c.frames < maxFrames {
		c.push(out{frame: []byte(`{}`)})
	}
	c.mu.Unlock()
	defer close(c.dead)
	for _, id := range []string{"1", "2"} {
		s.cloneCommand(c, "gitClone", id, []byte(`{"sessionId":"chat-1","url":"https://example.com/o/r","path":"r"}`))
		<-f.ended
	}
	slotsFree(t)
}
