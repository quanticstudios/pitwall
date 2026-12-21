package workfs

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
)

// TestFSMountBoundary: the walk crosses mount points, and IDs carry the
// device. A tmpfs mounted inside the repo serves every command; a bind
// mount of the home folder at repo/h is refused by its ID. It mounts, so
// it runs only where CI sets PITWALL_FS_MOUNTS=1 in a private mount
// namespace (ci.yml, linux-fs); elsewhere it skips.
func TestFSMountBoundary(t *testing.T) {
	if os.Getenv("PITWALL_FS_MOUNTS") != "1" {
		t.Skip("mounts file systems: set PITWALL_FS_MOUNTS=1 in a private mount namespace")
	}
	home := t.TempDir()
	write(t, filepath.Join(home, "secret.txt"), "needle")
	dir := t.TempDir()
	git(t, dir, "init", "-q")
	mount := func(src, at, fstype string, flags uintptr) {
		t.Helper()
		if err := os.Mkdir(filepath.Join(dir, at), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := syscall.Mount(src, filepath.Join(dir, at), fstype, flags, ""); err != nil {
			t.Fatalf("mount %s: %v", at, err)
		}
		t.Cleanup(func() { syscall.Unmount(filepath.Join(dir, at), syscall.MNT_DETACH) })
	}
	mount(home, "h", "", syscall.MS_BIND)
	mount("tmpfs", "t", "tmpfs", 0)
	r := open(t, dir, Guard{Home: idOf(t, home)})

	if _, err := r.Write(context.Background(), "t/a.txt", "needle in tmpfs\n"); err != nil {
		t.Fatalf("Write on the tmpfs: %v", err)
	}
	if s, err := r.Read("t/a.txt"); err != nil || s != "needle in tmpfs\n" {
		t.Fatalf("Read on the tmpfs = %q, %v", s, err)
	}
	if l, err := r.List(context.Background(), "t", 0); err != nil || !slices.Equal(names(l), []string{"a.txt"}) {
		t.Fatalf("List of the tmpfs = %v, %v", names(l), err)
	}
	m, err := r.Search(context.Background(), "", "needle", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	var found []string
	for _, x := range m.Matches {
		found = append(found, x.Path)
	}
	if !slices.Equal(found, []string{"t/a.txt"}) {
		t.Fatalf("Search = %v, want only t/a.txt: never the bind-mounted home", found)
	}

	if _, err := r.List(context.Background(), "h", 0); codeOf(err) != "refused" {
		t.Errorf("List of the bind-mounted home = %v, want refused", err)
	}
	if _, err := r.Read("h/secret.txt"); codeOf(err) != "refused" {
		t.Errorf("Read below the bind-mounted home = %v, want refused", err)
	}
	if _, err := r.Write(context.Background(), "h/new.txt", "x"); codeOf(err) != "refused" {
		t.Errorf("Write below the bind-mounted home = %v, want refused", err)
	}
	if _, err := os.Stat(filepath.Join(home, "new.txt")); err == nil {
		t.Error("a write landed in the home folder")
	}
}
