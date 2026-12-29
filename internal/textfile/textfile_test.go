package textfile

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestRead(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.go")
	if err := os.WriteFile(p, []byte("package a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	b, fi, err := Read(p, 10)
	if err != nil || string(b) != "package a\n" || fi.Size() != 10 {
		t.Fatalf("Read = %q, %v, %v", b, fi, err)
	}
	for _, c := range []struct {
		path  string
		limit int64
		want  error
	}{
		{p, 9, ErrTooLarge},
		{dir, 10, ErrDir},
		{filepath.Join(dir, "gone"), 10, fs.ErrNotExist},
	} {
		if _, _, err := Read(c.path, c.limit); !errors.Is(err, c.want) {
			t.Errorf("Read(%s, %d) = %v, want %v", c.path, c.limit, err, c.want)
		}
	}
}

func TestBinary(t *testing.T) {
	for _, c := range []struct {
		in        string
		cut, want bool
	}{
		{"", false, false},
		{"héllo\n", false, false},
		{"a\x00b", false, true},
		{"\xff\xfe", false, true},
		{"h\xc3", false, true},
		{"h\xc3", true, false},
	} {
		if got := Binary([]byte(c.in), c.cut); got != c.want {
			t.Errorf("Binary(%q, %v) = %v", c.in, c.cut, got)
		}
	}
}
