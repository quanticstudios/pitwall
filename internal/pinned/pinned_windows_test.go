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

var ntQueryObject = windows.NewLazySystemDLL("ntdll.dll").NewProc("NtQueryObject")

// processHandleTableEntryInfo is PROCESS_HANDLE_TABLE_ENTRY_INFO.
type processHandleTableEntryInfo struct {
	HandleValue      windows.Handle
	HandleCount      uintptr
	PointerCount     uintptr
	GrantedAccess    uint32
	ObjectTypeIndex  uint32
	HandleAttributes uint32
	Reserved         uint32
}

// openFDs counts this process's File, Process and Job handles: the kinds
// pinned and exec open. Not GetProcessHandleCount: each OS thread the Go
// runtime adds holds six handles of its own (a Thread, two Events, two
// timers, a WaitCompletionPacket; runtime minit), and a run that needs one
// more thread grows that count with nothing leaked.
func openFDs(t *testing.T) int {
	t.Helper()
	buf := make([]uint64, 1<<14)
	for {
		var need uint32
		err := windows.NtQueryInformationProcess(windows.CurrentProcess(), windows.ProcessHandleInformation,
			unsafe.Pointer(&buf[0]), uint32(len(buf)*8), &need)
		if err == windows.STATUS_INFO_LENGTH_MISMATCH {
			buf = make([]uint64, need/8+1024)
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		break
	}
	// PROCESS_HANDLE_SNAPSHOT_INFORMATION: NumberOfHandles, Reserved, Handles.
	entries := unsafe.Slice((*processHandleTableEntryInfo)(unsafe.Pointer(&buf[2])), buf[0])
	names := map[uint32]string{}
	n := 0
	for _, e := range entries {
		name, ok := names[e.ObjectTypeIndex]
		if !ok {
			// PUBLIC_OBJECT_TYPE_INFORMATION starts with its TypeName; the
			// name's characters follow in the same buffer.
			info := make([]uint64, 128)
			if r, _, _ := ntQueryObject.Call(uintptr(e.HandleValue), 2, // ObjectTypeInformation
				uintptr(unsafe.Pointer(&info[0])), uintptr(len(info)*8), 0); r != 0 {
				continue // closed since the snapshot
			}
			name = (*windows.NTUnicodeString)(unsafe.Pointer(&info[0])).String()
			names[e.ObjectTypeIndex] = name
		}
		if name == "File" || name == "Process" || name == "Job" {
			n++
		}
	}
	if n == 0 {
		t.Fatal("no File, Process or Job handle in the snapshot: its layout is read wrong")
	}
	return n
}

// children counts this process's descendants still running, from a
// snapshot of the process list.
func children(t *testing.T) int {
	t.Helper()
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(snap)
	parent := map[uint32]uint32{}
	e := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		parent[e.ProcessID] = e.ParentProcessID
	}
	self, n := uint32(os.Getpid()), 0
	for pid := range parent {
		// why: a bounded climb, since a reused PID can make the parent links loop.
		for p, i := parent[pid], 0; p != 0 && i < 64; p, i = parent[p], i+1 {
			if p == self {
				n++
				break
			}
		}
	}
	return n
}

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
	root, _, err := Open(filepath.Join(dir, "up", "work"))
	if err != nil {
		t.Fatal(err)
	}
	d, err := root.Open(".")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := Command(ctx, d, "powershell", "-NoProfile", "-Command", "Start-Sleep -Seconds 30")
	// why: Windows refuses to rename a folder while any handle is open
	// inside it, so the test's own handles would hold "up" for the whole
	// test; from here only Command's chain and the child hold it.
	d.Close()
	root.Close()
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
// holds one, delays the rename; it is retried and succeeds. The first
// attempt met the hold: the rename waited at least one retry gap.
func TestRenameRetrySharingViolation(t *testing.T) {
	for _, dir := range testDirs(t) {
		if err := os.WriteFile(filepath.Join(dir, "f"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		d := openDir(t, dir)
		held, err := os.Open(filepath.Join(dir, "f")) // no FILE_SHARE_DELETE
		if err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		time.AfterFunc(200*time.Millisecond, func() { held.Close() })
		if err := RenameNoReplace(d, "f", d, "g"); err != nil {
			t.Fatalf("%s: rename after a short hold = %v", dir, err)
		}
		if waited := time.Since(start); waited < renameGap {
			t.Fatalf("%s: the rename took %v: its first attempt did not meet the hold", dir, waited)
		}
	}
}

// TestRenameInUseVsDenied: a file another program keeps open answers
// conflict, in use, and so does a folder with a file open inside it, whose
// open for DELETE succeeds and whose rename Windows answers with access
// denied; one whose DELETE access is denied answers refused.
func TestRenameInUseVsDenied(t *testing.T) {
	for _, dir := range testDirs(t) {
		mkdir(t, filepath.Join(dir, "busydir"))
		os.WriteFile(filepath.Join(dir, "busydir", "f"), nil, 0o644)
		inside, err := os.Open(filepath.Join(dir, "busydir", "f"))
		if err != nil {
			t.Fatal(err)
		}
		bd := openDir(t, dir)
		err = RenameNoReplace(bd, "busydir", bd, "busydir2")
		inside.Close()
		if code(err) != "conflict" || !strings.Contains(err.Error(), "in use") {
			t.Errorf("%s: rename of a folder with a file open in it = %v, want conflict, in use", dir, err)
		}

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
