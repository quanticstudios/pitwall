package ports

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseStat(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want Proc
		ok   bool
	}{
		{"42 (node) S 7 42 3 34816 42 4194304", Proc{42, 7, 42, 3, "node"}, true},
		{"42 (my (odd) name) R 7 8 9 0", Proc{42, 7, 8, 9, "my (odd) name"}, true},
		{"42 (node) Z 7 8 9 0", Proc{}, false},
		{"42 (node) S 7", Proc{}, false},
		{"garbage", Proc{}, false},
	} {
		got, ok := parseStat(42, tc.in, nil)
		if ok != tc.ok || got != tc.want {
			t.Errorf("parseStat(%q) = %+v %v, want %+v %v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

// readProcFile reads a file whole: one that fits buf in one read, a
// longer one in full, and a missing one as an error.
func TestReadProcFile(t *testing.T) {
	dir := t.TempDir()
	small, long := filepath.Join(dir, "stat"), filepath.Join(dir, "status")
	if err := os.WriteFile(small, []byte("1 (sh) S 0 1 1"), 0o600); err != nil {
		t.Fatal(err)
	}
	text := strings.Repeat("Uid:\t1000\n", 20)
	if err := os.WriteFile(long, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 64)
	if b, err := readProcFile(small, buf); err != nil || string(b) != "1 (sh) S 0 1 1" {
		t.Errorf("small file: %q, %v", b, err)
	}
	if b, err := readProcFile(long, buf); err != nil || string(b) != text {
		t.Errorf("file longer than buf: %d bytes, %v; want %d", len(b), err, len(text))
	}
	if _, err := readProcFile(filepath.Join(dir, "gone"), buf); err == nil {
		t.Error("missing file read without an error")
	}
	b, err := readProcFile("/proc/self/stat", buf[:0:0])
	if _, ok := parseStat(os.Getpid(), string(b), nil); err != nil || !ok {
		t.Errorf("/proc/self/stat with no buffer: %q, %v", b, err)
	}
}
