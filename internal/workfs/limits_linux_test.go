package workfs

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/quanticstudios/pitwall/internal/pinned"
)

// openFDs is how many files this process holds.
func openFDs(t *testing.T) int {
	t.Helper()
	des, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	return len(des) - 1 // ReadDir's own
}

// TestFSOutOfHandles: in a child test process whose RLIMIT_NOFILE is
// lowered to just above what it holds, step by step, every command
// answers ok or busy, never conflict, refused or invalid: a resource the
// OS ran out of is not a change.
func TestFSOutOfHandles(t *testing.T) {
	if os.Getenv("WORKFS_NOFILE_CHILD") == "" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestFSOutOfHandles$", "-test.v")
		cmd.Env = append(os.Environ(), "WORKFS_NOFILE_CHILD=1")
		if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "busy seen") {
			t.Fatalf("child: %v\n%s", err, out)
		}
		return
	}
	dir, r := repo(t, Guard{})
	write(t, filepath.Join(dir, "a", "b", "c", "f"), "x")
	git(t, dir, "add", ".")
	var lim syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &lim); err != nil {
		t.Fatal(err)
	}
	busy := 0
	ops := map[string]func() error{
		"open": func() error {
			h, chain, err := pinned.OpenChain(r.repo.Path)
			if err != nil {
				return err
			}
			root, err := New(h, r.repo, chain, Guard{})
			if err == nil {
				root.Close()
			}
			return err
		},
		"list":   func() error { _, err := r.List(context.Background(), "a/b/c", 0); return err },
		"read":   func() error { _, err := r.Read("a/b/c/f"); return err },
		"write":  func() error { _, err := r.Write(context.Background(), "a/b/c/g", "y"); return err },
		"search": func() error { _, err := r.Search(context.Background(), "", "x", 0, 0); return err },
	}
	for name, op := range ops {
		for k := range 24 {
			low := lim
			low.Cur = uint64(openFDs(t) + k)
			if err := syscall.Setrlimit(syscall.RLIMIT_NOFILE, &low); err != nil {
				t.Fatal(err)
			}
			err := op()
			syscall.Setrlimit(syscall.RLIMIT_NOFILE, &lim)
			switch c := Code(err); {
			case err == nil:
			case c == "busy":
				busy++
			default:
				t.Errorf("%s with %d handles to spare = %v (%q), want ok or busy", name, k, err, c)
			}
		}
	}
	if busy > 0 {
		t.Log("busy seen")
	}
}

// TestFSHandlesReleased: 200 failed and 200 cancelled requests of every
// kind leave the process holding the handles it held before.
func TestFSHandlesReleased(t *testing.T) {
	dir, r := repo(t, Guard{})
	write(t, filepath.Join(dir, "a", "f"), "x")
	os.Link(filepath.Join(dir, "a", "f"), filepath.Join(dir, "a", "hard"))
	git(t, dir, "add", ".")
	done, cancel := context.WithCancel(context.Background())
	cancel()
	before := openFDs(t)
	for i := range 200 {
		bad := []string{".git/config", "a/gone", "a/hard", "a/f/x", "NUL"}[i%5]
		r.List(context.Background(), bad, 0)
		r.Read(bad)
		r.Write(context.Background(), bad, "y")
		r.Search(context.Background(), bad, "x", 0, 0)
		r.List(done, "a", 0)
		r.Write(done, "a/new", "y")
		r.Search(done, "", "x", 0, 0)
	}
	if after := openFDs(t); after != before {
		t.Fatalf("%d handles after the requests, %d before", after, before)
	}
}
