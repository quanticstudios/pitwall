package clone

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// TestCloneDiskFull: a destination file system with no room left, a 1 MiB
// tmpfs CI mounts at PITWALL_TEST_SMALLFS, answers the error and leaves
// nothing; a retry once there is room succeeds (Sol cl-s7).
func TestCloneDiskFull(t *testing.T) {
	small := os.Getenv("PITWALL_TEST_SMALLFS")
	if small == "" {
		if os.Getenv("GITHUB_ACTIONS") == "true" {
			t.Fatal("CI must mount PITWALL_TEST_SMALLFS (.github/workflows/ci.yml)")
		}
		t.Skip("needs PITWALL_TEST_SMALLFS, a small tmpfs")
	}
	url := source(t)
	s, clones := openStage(t)
	top, err := os.MkdirTemp(small, "pitwall-clone-test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(top) })
	var st syscall.Statfs_t
	if err := syscall.Statfs(top, &st); err != nil {
		t.Fatal(err)
	}
	// Leave 16 KiB: the clone's .git alone needs more.
	filler := filepath.Join(small, "filler")
	if err := os.WriteFile(filler, make([]byte, int64(st.Bavail)*st.Bsize-16<<10), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(filler) })
	w := workspace(t, top)
	if _, err := run(s, w, "r", url); err == nil || !strings.Contains(err.Error(), "no room left") {
		t.Fatalf("Run on a full file system = %v, want no room left", err)
	}
	empty(t, top)
	empty(t, clones)
	os.Remove(filler)
	if _, err := run(s, w, "r", url); err != nil {
		t.Fatalf("the retry with room: %v", err)
	}
	published(t, filepath.Join(top, "r"))
	empty(t, clones)
}
