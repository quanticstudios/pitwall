package web

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/pinned"
)

// children is how many child processes this process has.
func children(t *testing.T) int {
	t.Helper()
	tasks, _ := filepath.Glob("/proc/self/task/*/children")
	n := 0
	for _, f := range tasks {
		b, _ := os.ReadFile(f)
		n += len(strings.Fields(string(b)))
	}
	return n
}

func handles(t *testing.T) int {
	t.Helper()
	des, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	return len(des)
}

// TestFSCancelLargeTree: the connection closes during a search of a
// 200,000-file tree. git is gone, the slot is free, the handle count is
// back where it was, and the next request answers ok.
func TestFSCancelLargeTree(t *testing.T) {
	if testing.Short() {
		t.Skip("makes 200,000 files")
	}
	isolateGit(t)
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	for i := range 200 {
		sub := filepath.Join(dir, strconv.Itoa(i))
		os.Mkdir(sub, 0o700)
		for j := range 1000 {
			if err := os.WriteFile(filepath.Join(sub, strconv.Itoa(j)), []byte("hay\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	repo, err := pinned.Trust(dir)
	if err != nil {
		t.Fatal(err)
	}
	s, hs := newServer(t, fixed(goodToken))
	s.Chats = &fakeWorkspace{fakeChats: newFakeChats(t), repo: repo}
	before, kids := handles(t), children(t)
	c, _ := dial(t, hs, "", "")
	c.send(t, hi(goodToken, Protocol))
	c.json(t)
	c.send(t, map[string]any{"type": "fsSearchContent", "id": "big", "sessionId": "chat-1", "query": "needle"})
	waitFor(t, "the search to start", func() bool { return len(fsSlots) == 1 })
	time.Sleep(50 * time.Millisecond)
	c.nc.Close()
	waitFor(t, "the slot, git and the handles to be released", func() bool {
		return len(fsSlots) == 0 && children(t) == kids && handles(t) == before
	})
	next, _ := dial(t, hs, "", "")
	next.send(t, hi(goodToken, Protocol))
	next.json(t)
	var v viewer
	next.send(t, map[string]any{"type": "fsListDir", "id": "after", "sessionId": "chat-1"})
	expectResult(t, &v, next, "after", true)
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}
