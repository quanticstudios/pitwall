package pinned

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// TestFSTraverseOnly: a repo behind a folder pitwall may only search, not
// list, is served on Linux, which opens every element but the last with
// O_PATH.
func TestFSTraverseOnly(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores folder permissions")
	}
	dir := tempDir(t)
	mkdir(t, filepath.Join(dir, "gate", "repo"))
	if err := os.Chmod(filepath.Join(dir, "gate"), 0o111); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(filepath.Join(dir, "gate"), 0o755) })
	root, _, err := Open(filepath.Join(dir, "gate", "repo"))
	if err != nil {
		t.Fatalf("Open behind a traverse-only folder = %v", err)
	}
	root.Close()
}

// fakeStatx answers statx with mask and btime for every call, as a file
// system that reports them.
func fakeStatx(t *testing.T, mask uint32, btime int64) {
	t.Helper()
	real := statx
	statx = func(dirfd int, path string, flags, m int, st *unix.Statx_t) error {
		if err := real(dirfd, path, flags, m, st); err != nil {
			return err
		}
		st.Mask &^= unix.STATX_BTIME
		st.Mask |= mask
		st.Btime = unix.StatxTimestamp{Sec: btime}
		return nil
	}
	t.Cleanup(func() { statx = real })
}

// TestPinnedIDBirthTime: the same (dev, ino) with another birth time is
// another object, as when a folder is removed and its inode reused.
func TestPinnedIDBirthTime(t *testing.T) {
	dir := tempDir(t)
	fakeStatx(t, unix.STATX_BTIME, 100)
	_, first, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	fakeStatx(t, unix.STATX_BTIME, 200)
	_, second, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if first.Dev != second.Dev || first.Ino != second.Ino {
		t.Fatalf("the fake changed dev or ino: %v, %v", first, second)
	}
	if first == second {
		t.Fatal("two birth times gave one ID")
	}
}

// TestPinnedIDNoBirthTime: a file system that reports no birth time (NFS,
// some FUSE) cannot bind an ID, and says why.
func TestPinnedIDNoBirthTime(t *testing.T) {
	dir := tempDir(t)
	fakeStatx(t, 0, 0)
	if _, _, err := Open(dir); code(err) != "unsupported" {
		t.Fatalf("Open without a birth time = %v, want unsupported", err)
	}
	if _, err := Trust(dir); code(err) != "unsupported" {
		t.Fatalf("Trust without a birth time = %v, want unsupported", err)
	}
}

// TestRepoOpenNoBirthTime: a trusted repo whose file system stops
// reporting birth times (remounted over NFS) answers unsupported with the
// reason, not refused, so a web command can say which capability is
// missing.
func TestRepoOpenNoBirthTime(t *testing.T) {
	isolateGit(t)
	r, err := Trust(newRepo(t, tempDir(t), "a"))
	if err != nil {
		t.Fatal(err)
	}
	fakeStatx(t, 0, 0)
	if err := r.Verify(); code(err) != "unsupported" || !strings.Contains(err.Error(), "birth time") {
		t.Fatalf("Verify without a birth time = %v (%s), want unsupported", err, code(err))
	}
}

// TestRepoVerifyBirthTime: Repo.Verify refuses a top with the trusted
// (dev, ino) and another birth time, for that reason alone: the git
// folder kept its ID too.
func TestRepoVerifyBirthTime(t *testing.T) {
	isolateGit(t)
	repo := newRepo(t, tempDir(t), "a")
	fakeStatx(t, unix.STATX_BTIME, 100)
	r, err := Trust(repo)
	if err != nil {
		t.Fatal(err)
	}
	fakeStatx(t, unix.STATX_BTIME, 200)
	if err := r.Verify(); code(err) != "refused" || !strings.Contains(err.Error(), "was replaced") {
		t.Fatalf("Verify of a top with another birth time = %v, want refused: replaced", err)
	}
}

// TestRenameUnsupported: a kernel or file system without RENAME_NOREPLACE
// answers unsupported rather than a rename that could replace.
func TestRenameUnsupported(t *testing.T) {
	dir := tempDir(t)
	mkdir(t, filepath.Join(dir, "x"))
	d := openDir(t, dir)
	real := renameat2
	renameat2 = func(int, string, int, string, uint) error { return unix.EINVAL }
	defer func() { renameat2 = real }()
	if err := RenameNoReplace(d, "x", d, "y"); code(err) != "unsupported" {
		t.Fatalf("RenameNoReplace = %v, want unsupported", err)
	}
}

func openFDs(t *testing.T) int {
	t.Helper()
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	return len(entries)
}
