//go:build unix

package textfile

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// TestReadRefusesSpecial: a pipe, a link to one and a device are refused
// at once, not waited on.
func TestReadRefusesSpecial(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "pipe.go")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skip("mkfifo:", err)
	}
	link := filepath.Join(dir, "link.go")
	if err := os.Symlink(fifo, link); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{fifo, link, "/dev/zero"} {
		done := make(chan error, 1)
		go func() { _, _, err := Read(p, MaxBytes); done <- err }()
		select {
		case err := <-done:
			if !errors.Is(err, ErrSpecial) {
				t.Errorf("%s: %v", p, err)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("%s: still waiting", p)
		}
	}
}
