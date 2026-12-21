package main

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/quanticstudios/pitwall/internal/devshot"
)

func TestBrowserProfileCommands(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", home)
	project := t.TempDir()
	dir, err := devshot.ProfilePath(project)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	run := func(args ...string) error { out.Reset(); return runBrowser(append(args, project), &out) }
	if err := run("status"); err != nil || !strings.Contains(out.String(), dir) || !strings.Contains(out.String(), "0 bytes") || !strings.Contains(out.String(), "stopped") {
		t.Fatal(err, out.String())
	}
	source := filepath.Join(home, "chromium", "Default")
	if runtime.GOOS == "darwin" {
		t.Setenv("HOME", home)
		source = filepath.Join(home, "Library/Application Support/Chromium/Default")
	}
	if runtime.GOOS == "windows" {
		t.Setenv("LocalAppData", home)
		source = filepath.Join(home, "Chromium/User Data/Default")
	}
	if err := os.MkdirAll(source, 0700); err != nil {
		t.Fatal(err)
	}
	data := `{"roots":{"bookmark_bar":{"children":[]}},"version":1}`
	src := filepath.Join(source, "Bookmarks")
	if err := os.WriteFile(src, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run("import", "--from", "chromium"); err != nil {
		t.Fatal(err)
	}
	if err := run("import", "--from", "chromium"); err == nil {
		t.Fatal("overwrote profile")
	}
	if b, err := os.ReadFile(filepath.Join(dir, "Default", "Bookmarks")); err != nil || string(b) != data {
		t.Fatal(err, string(b))
	}
	if err := run("reset"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(src); err != nil || string(b) != data {
		t.Fatal("source changed")
	}
}

func TestFirefoxImport(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	if err := os.Mkdir(filepath.Join(home, "Downloads"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "Downloads", "bookmarks.json"), []byte(`{"children":[{"children":[{"title":"Docs","uri":"https://example.org/"},{"uri":"javascript:bad()"}]}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := runBrowser([]string{"import", "--from", "firefox", home}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	dir, _ := devshot.ProfilePath(home)
	b, err := os.ReadFile(filepath.Join(dir, "Default", "Bookmarks"))
	if err != nil || !bytes.Contains(b, []byte("https://example.org/")) || bytes.Contains(b, []byte("javascript:")) {
		t.Fatal(err, string(b))
	}
}

func TestBrowserArgs(t *testing.T) {
	home := t.TempDir()
	t.Chdir(home)
	t.Setenv("XDG_STATE_HOME", "relative")
	for _, args := range [][]string{{"status", "-h"}, {"reset", "--help"}, {"open", "--unknown"}, {"import", "--from=chrome", "--bad"}, {"import", "--from", "--help"}} {
		if err := runBrowser(args, &bytes.Buffer{}); err == nil || err.Error() != browserUsage {
			t.Error(args, err)
		}
	}
	if err := runBrowser([]string{"open", "about:blank"}, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "state directory") {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("HOME", home)
	t.Setenv("LocalAppData", home)
	for _, args := range [][]string{{"import", "--from=chrome"}, {"import", home, "--from", "chrome"}} {
		if err := runBrowser(args, &bytes.Buffer{}); !os.IsNotExist(err) {
			t.Error(args, err)
		}
	}
}
