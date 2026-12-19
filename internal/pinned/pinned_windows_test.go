package pinned

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var getProcessHandleCount = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetProcessHandleCount")

func openFDs(t *testing.T) int {
	t.Helper()
	var n uint32
	if r, _, err := getProcessHandleCount.Call(uintptr(windows.CurrentProcess()), uintptr(unsafe.Pointer(&n))); r == 0 {
		t.Fatal(err)
	}
	return int(n)
}

// children is 0: Windows leaves no zombie to count, and the job object
// test in childproc checks that descendants stop.
func children(*testing.T) int { return 0 }

// testDirs are the folders the Windows tests run in: the temp folder's
// file system, and a ReFS Dev Drive when PITWALL_TEST_REFS names one.
func testDirs(t *testing.T) []string {
	dirs := []string{tempDir(t)}
	if refs := os.Getenv("PITWALL_TEST_REFS"); refs != "" {
		d, err := os.MkdirTemp(refs, "pinned")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(d) })
		dirs = append(dirs, d)
	}
	return dirs
}

// TestPinnedIDFileIdInfo: the ID is the 128-bit FileIdInfo form and the
// volume serial, and tells two folders apart.
func TestPinnedIDFileIdInfo(t *testing.T) {
	for _, dir := range testDirs(t) {
		mkdir(t, filepath.Join(dir, "a"))
		mkdir(t, filepath.Join(dir, "b"))
		_, a, err := Open(filepath.Join(dir, "a"))
		if err != nil {
			t.Fatal(err)
		}
		_, b, err := Open(filepath.Join(dir, "b"))
		if err != nil {
			t.Fatal(err)
		}
		f, err := os.Open(filepath.Join(dir, "a"))
		if err != nil {
			t.Fatal(err)
		}
		var info fileIDInfo
		err = windows.GetFileInformationByHandleEx(windows.Handle(f.Fd()), windows.FileIdInfo, (*byte)(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		if a.Dev != info.VolumeSerialNumber || a.Ino[0] != *(*uint64)(unsafe.Pointer(&info.FileID[0])) || a.Ino[1] != *(*uint64)(unsafe.Pointer(&info.FileID[8])) {
			t.Fatalf("%s: ID %v, FileIdInfo %v", dir, a, info)
		}
		if a == b {
			t.Fatalf("%s: two folders have one ID %v", dir, a)
		}
	}
}

// TestPinnedIrregular: Go reports a junction as ModeIrregular, and Open
// refuses a path through one.
func TestPinnedIrregular(t *testing.T) {
	dir := tempDir(t)
	mkdir(t, filepath.Join(dir, "target"))
	junction := filepath.Join(dir, "junction")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", junction, filepath.Join(dir, "target")).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J: %v: %s", err, out)
	}
	fi, err := os.Lstat(junction)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode()&os.ModeIrregular == 0 {
		t.Fatalf("Go reports a junction as %v, not ModeIrregular: Open's check relies on it", fi.Mode())
	}
	if _, _, err := Open(junction); code(err) != "invalid" {
		t.Fatalf("Open through a junction = %v, want invalid", err)
	}
}

// TestPinnedShareMode: while Command's child runs, its folder and the
// folder above cannot be renamed, so the path the child started at cannot
// change under it.
func TestPinnedShareMode(t *testing.T) {
	dir := tempDir(t)
	mkdir(t, filepath.Join(dir, "up", "work"))
	d := openDir(t, filepath.Join(dir, "up", "work"))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := Command(ctx, d, "powershell", "-NoProfile", "-Command", "Start-Sleep -Seconds 30")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Wait()
	for _, p := range []string{filepath.Join(dir, "up", "work"), filepath.Join(dir, "up")} {
		if err := os.Rename(p, p+"-moved"); err == nil {
			t.Errorf("renamed %s while the child ran in it", p)
		}
	}
	cancel()
	cmd.Wait()
	if err := os.Rename(filepath.Join(dir, "up"), filepath.Join(dir, "up-moved")); err != nil {
		t.Fatalf("the chain was not released after Wait: %v", err)
	}
}

// TestRenameRetrySharingViolation: a handle held for 200 ms, as Defender
// holds one, delays the rename; it is retried and succeeds.
func TestRenameRetrySharingViolation(t *testing.T) {
	for _, dir := range testDirs(t) {
		if err := os.WriteFile(filepath.Join(dir, "f"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		held, err := os.Open(filepath.Join(dir, "f")) // no FILE_SHARE_DELETE
		if err != nil {
			t.Fatal(err)
		}
		time.AfterFunc(200*time.Millisecond, func() { held.Close() })
		d := openDir(t, dir)
		if err := RenameNoReplace(d, "f", d, "g"); err != nil {
			t.Fatalf("%s: rename after a short hold = %v", dir, err)
		}
	}
}

// TestRenameInUseVsDenied: a file another program keeps open answers
// conflict, in use; one whose DELETE access is denied answers refused.
func TestRenameInUseVsDenied(t *testing.T) {
	for _, dir := range testDirs(t) {
		os.WriteFile(filepath.Join(dir, "busy"), nil, 0o644)
		held, err := os.Open(filepath.Join(dir, "busy"))
		if err != nil {
			t.Fatal(err)
		}
		d := openDir(t, dir)
		err = RenameNoReplace(d, "busy", d, "busy2")
		held.Close()
		if code(err) != "conflict" || !strings.Contains(err.Error(), "in use") {
			t.Errorf("%s: rename of a held file = %v, want conflict, in use", dir, err)
		}

		mkdir(t, filepath.Join(dir, "locked"))
		os.WriteFile(filepath.Join(dir, "locked", "f"), nil, 0o644)
		deny := func(path, perm string) {
			if out, err := exec.Command("icacls", path, "/deny", "*S-1-1-0:("+perm+")").CombinedOutput(); err != nil {
				t.Fatalf("icacls %s: %v: %s", path, err, out)
			}
			t.Cleanup(func() { exec.Command("icacls", path, "/remove:d", "*S-1-1-0").Run() })
		}
		deny(filepath.Join(dir, "locked", "f"), "D")
		deny(filepath.Join(dir, "locked"), "DC")
		ld := openDir(t, filepath.Join(dir, "locked"))
		if err := RenameNoReplace(ld, "f", ld, "g"); code(err) != "refused" {
			t.Errorf("%s: rename without DELETE access = %v, want refused", dir, err)
		}
	}
}
