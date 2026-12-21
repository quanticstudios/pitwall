//go:build windows

package devshot

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

// Chromium holds lockfile open without FILE_SHARE_DELETE while it runs; one
// left by a copied profile or a power cut is held by nobody.
func TestResetWindowsLockfile(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	project := t.TempDir()
	dir, err := ProfilePath(project)
	if err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(dir, "lockfile")
	mk := func() {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	mk()
	if err := os.WriteFile(lock, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := Reset(t.Context(), project); err != nil {
		t.Fatal("stale lockfile blocked reset:", err)
	}
	mk()
	name, _ := windows.UTF16PtrFromString(lock)
	h, err := windows.CreateFile(name, windows.GENERIC_WRITE, windows.FILE_SHARE_READ, nil, windows.CREATE_ALWAYS, windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_DELETE_ON_CLOSE, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := Reset(t.Context(), project); err == nil {
		t.Fatal("reset a profile a running browser holds")
	}
	windows.CloseHandle(h)
	if err := Reset(t.Context(), project); err != nil {
		t.Fatal(err)
	}
}
