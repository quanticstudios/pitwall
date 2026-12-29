package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/textfile"
)

func TestReadFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	write := func(name, data string) string {
		t.Helper()
		p := filepath.Join(home, name)
		if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	main := write("main.go", "package main\n")
	bin := write("a.bin", "\x00\x01")
	pic := write("a.png", "\x89PNG\x00")
	big := write("big.log", "")
	if err := os.Truncate(big, textfile.MaxBytes+1); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ path, data, err string }{
		{main, "package main\n", ""},
		{"~/main.go", "package main\n", ""},
		{pic, "\x89PNG\x00", ""},
		{bin, "", "not a text file"},
		{big, "", "larger than 10 MiB"},
		{home, "", "a folder"},
		{filepath.Join(home, "gone.go"), "", "no such file"},
		{"main.go", "", "not a full path"},
	} {
		got := answerReadFile(proto.ReadFile{ID: 7, Path: c.path})
		if c.err == "no such file" && os.PathSeparator == '\\' {
			c.err = "cannot find"
		}
		if got.ID != 7 || string(got.Data) != c.data || !strings.Contains(got.Err, c.err) || (got.Err == "") != (c.err == "") {
			t.Errorf("%s: %q, %q, want %q, %q", c.path, got.Data, got.Err, c.data, c.err)
		}
		if strings.Contains(got.Err, home) {
			t.Errorf("%s: the error repeats the path: %q", c.path, got.Err)
		}
	}
}

// TestReadFileReply: the socket answers with the file under the ID asked.
func TestReadFileReply(t *testing.T) {
	sock, stop := runWith(t, &fakes{statsCalls: map[string]int{}}, func(*Options) {})
	defer stop()
	p := filepath.Join(t.TempDir(), "a.go")
	if err := os.WriteFile(p, []byte("package a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := dialHello(t, sock, proto.Hello{Version: proto.Version, Level: proto.Level, Kind: "gui", Cwd: t.TempDir()})
	c.send(proto.ReadFile{ID: 3, Path: p})
	r := c.waitFor("the file", func(m any) bool { _, ok := m.(proto.ReadFileResult); return ok }).(proto.ReadFileResult)
	if r.ID != 3 || string(r.Data) != "package a\n" || r.Err != "" {
		t.Errorf("got %+v", r)
	}
}
