//go:build unix

package pinned

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// children counts this process's unreaped children: 0 when wait4 finds none.
func children(t *testing.T) int {
	t.Helper()
	n := 0
	for {
		pid, err := unix.Wait4(-1, nil, unix.WNOHANG, nil)
		switch {
		case errors.Is(err, unix.ECHILD):
			return n
		case err != nil:
			t.Fatal(err)
		case pid == 0:
			return n + 1 // one still running
		}
		n++
	}
}

// TestGitFileFIFO: a gitfile swapped for a FIFO between its Lstat and its
// open does not block the open; the type check after it refuses.
func TestGitFileFIFO(t *testing.T) {
	dir := tempDir(t)
	p := filepath.Join(dir, ".git")
	if err := os.WriteFile(p, []byte("gitdir: x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	os.Remove(p)
	if err := unix.Mkfifo(p, 0o644); err != nil {
		t.Skipf("no FIFOs here: %v", err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	done := make(chan error, 1)
	go func() { _, err := readGitFile(root, ".git", fi); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("a FIFO was read as a gitfile")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("readGitFile blocked on a FIFO")
	}
}
