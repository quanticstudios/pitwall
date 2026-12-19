package pinned

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// TestFSTraverseOnly: on macOS a repo behind a folder pitwall may only
// search answers refused with the permission reason.
func TestFSTraverseOnly(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores folder permissions")
	}
	dir := tempDir(t)
	mkdir(t, filepath.Join(dir, "gate", "repo"))
	if err := os.Chmod(filepath.Join(dir, "gate"), 0o111); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(filepath.Join(dir, "gate"), 0o755) })
	_, _, err := Open(filepath.Join(dir, "gate", "repo"))
	if code(err) != "refused" || !strings.Contains(err.Error(), "permission") {
		t.Fatalf("Open behind a traverse-only folder = %v, want refused with the permission reason", err)
	}
}

func openFDs(t *testing.T) int {
	t.Helper()
	n := 0
	for fd := range unix.Getdtablesize() {
		if _, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0); err == nil {
			n++
		}
	}
	return n
}
