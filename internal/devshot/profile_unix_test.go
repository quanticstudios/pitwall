//go:build unix

package devshot

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestResetSingletonLock(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	project := t.TempDir()
	dir, err := ProfilePath(project)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(dir, "SingletonLock")
	for _, owner := range []string{host + "-" + strconv.Itoa(os.Getpid()), "other-" + host + "-99999999", "broken", host + "-99999999"} {
		if err = os.Symlink(owner, lock); err != nil {
			t.Fatal(err)
		}
		err = Reset(t.Context(), project)
		if owner == host+"-99999999" {
			if err != nil {
				t.Fatal(err)
			}
		} else {
			if err == nil {
				t.Fatal("reset locked profile", owner)
			}
			if err = os.Remove(lock); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestOpenStartupFailure(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	bin := filepath.Join(t.TempDir(), "browser")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho startup-failed >&2\n"), 0700); err != nil {
		t.Fatal(err)
	}
	old := findBrowser
	defer func() { findBrowser = old }()
	findBrowser = func() string { return bin }
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	_, err := Open(ctx, t.TempDir(), "about:blank")
	if err == nil || !strings.Contains(err.Error(), "startup-failed") || strings.Contains(err.Error(), "<nil>") {
		t.Fatal(err)
	}
}

func TestPersistentLaunch(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	dir := t.TempDir()
	bin := filepath.Join(dir, "browser")
	if err := os.WriteFile(bin, []byte(`#!/bin/sh
echo "$@" >&2
echo "$TMPDIR" > "$REPORT"
`), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("REPORT", filepath.Join(dir, "report"))
	t.Setenv("TMPDIR", "/tmp")
	old := findBrowser
	defer func() { findBrowser = old }()
	findBrowser = func() string { return bin }
	_, err := Open(t.Context(), dir, "about:blank")
	_, headlessErr := headless(t.Context(), bin, "about:blank", dir, true)
	for _, e := range []error{err, headlessErr} {
		if e == nil || !strings.Contains(e.Error(), "--password-store=basic") {
			t.Error(e)
		}
	}
	if b, err := os.ReadFile(os.Getenv("REPORT")); err != nil || string(b) != "/tmp\n" {
		t.Fatal(string(b), err)
	}
}
