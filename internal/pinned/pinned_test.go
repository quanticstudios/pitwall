package pinned

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// tempDir is t.TempDir with its links resolved, since Open walks only a
// path with no link in it (macOS's /var is one).
func tempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func code(err error) string {
	var c interface{ Code() string }
	if errors.As(err, &c) {
		return c.Code()
	}
	return ""
}

func mkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestOpenPlainPath(t *testing.T) {
	dir := tempDir(t)
	mkdir(t, filepath.Join(dir, "a", "b"))
	if err := os.WriteFile(filepath.Join(dir, "a", "b", "f"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	root, id, err := Open(filepath.Join(dir, "a", "b"))
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if b, err := root.ReadFile("f"); err != nil || string(b) != "x" {
		t.Fatalf("ReadFile = %q, %v", b, err)
	}
	again, id2, err := Open(filepath.Join(dir, "a", "b"))
	if err != nil {
		t.Fatal(err)
	}
	again.Close()
	if id.IsZero() || id != id2 {
		t.Fatalf("IDs %v and %v of one folder", id, id2)
	}
	_, other, err := Open(filepath.Join(dir, "a"))
	if err != nil {
		t.Fatal(err)
	}
	if other == id {
		t.Fatal("two folders have one ID")
	}
}

func TestOpenRefuses(t *testing.T) {
	dir := tempDir(t)
	mkdir(t, filepath.Join(dir, "real"))
	if err := os.WriteFile(filepath.Join(dir, "file"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	link := runtime.GOOS != "windows"
	if link {
		if err := os.Symlink(filepath.Join(dir, "real"), filepath.Join(dir, "link")); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct{ path, code string }{
		{"relative/path", "invalid"},
		{dir + string(filepath.Separator) + ".." + string(filepath.Separator) + filepath.Base(dir), "invalid"},
		{filepath.Join(dir, "file"), "invalid"},
		{filepath.Join(dir, "missing"), "not-found"},
		{filepath.Join(dir, "link"), "invalid"},
		{filepath.Join(dir, "link", "x"), "invalid"},
	} {
		if !link && strings.Contains(c.path, "link") {
			continue
		}
		root, _, err := Open(c.path)
		if err == nil {
			root.Close()
		}
		if code(err) != c.code {
			t.Errorf("Open(%s) = %v (%s), want %s", c.path, err, code(err), c.code)
		}
	}
}

// TestOpenSymlinkSwap: an element swapped for a symlink between pitwall's
// check and its open is refused, never followed.
func TestOpenSymlinkSwap(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need a privilege on Windows; TestPinnedIrregular covers junctions")
	}
	dir := tempDir(t)
	mkdir(t, filepath.Join(dir, "a"))
	mkdir(t, filepath.Join(dir, "elsewhere"))
	if err := os.WriteFile(filepath.Join(dir, "elsewhere", "secret"), []byte("s"), 0o644); err != nil {
		t.Fatal(err)
	}
	afterCheck = func(part string) {
		if part != "a" {
			return
		}
		afterCheck = nil
		os.Rename(filepath.Join(dir, "a"), filepath.Join(dir, "a-moved"))
		os.Symlink(filepath.Join(dir, "elsewhere"), filepath.Join(dir, "a"))
	}
	defer func() { afterCheck = nil }()
	root, _, err := Open(filepath.Join(dir, "a"))
	if err == nil {
		_, rerr := root.ReadFile("secret")
		root.Close()
		t.Fatalf("Open followed the swapped symlink (secret read: %v)", rerr == nil)
	}
	if c := code(err); c != "conflict" && c != "invalid" {
		t.Fatalf("Open = %v (%s), want conflict or invalid", err, c)
	}
}

// TestOpenFolderSwap: an element replaced by another folder after the
// check is refused, so the root handed back is the folder pitwall checked.
func TestOpenFolderSwap(t *testing.T) {
	dir := tempDir(t)
	mkdir(t, filepath.Join(dir, "a"))
	mkdir(t, filepath.Join(dir, "b"))
	afterCheck = func(part string) {
		if part != "a" {
			return
		}
		afterCheck = nil
		os.Rename(filepath.Join(dir, "a"), filepath.Join(dir, "a-moved"))
		os.Rename(filepath.Join(dir, "b"), filepath.Join(dir, "a"))
	}
	defer func() { afterCheck = nil }()
	root, _, err := Open(filepath.Join(dir, "a"))
	if err == nil {
		root.Close()
		t.Fatal("Open answered a folder other than the one it checked")
	}
	if code(err) != "conflict" {
		t.Fatalf("Open = %v (%s), want conflict", err, code(err))
	}
}

// TestOpenComparesWholeID: an element whose handle has another ID than
// the one checked through its parent is refused, even when only the birth
// time or the high half of a Windows file ID differs: (dev, ino) and
// os.SameFile's 64-bit index would take it for the same folder.
func TestOpenComparesWholeID(t *testing.T) {
	dir := tempDir(t)
	mkdir(t, filepath.Join(dir, "a"))
	defer func() { afterOpen = nil }()
	for name, bump := range map[string]func(*ID){
		"birth time":      func(id *ID) { id.Birth++ },
		"128-bit file ID": func(id *ID) { id.Ino[1]++ },
	} {
		afterOpen = func(part string, id *ID) {
			if part == "a" {
				bump(id)
			}
		}
		root, _, err := Open(filepath.Join(dir, "a"))
		if err == nil {
			root.Close()
		}
		if code(err) != "conflict" {
			t.Errorf("%s differs: Open = %v (%s), want conflict", name, err, code(err))
		}
	}
}

func TestRenameNoReplace(t *testing.T) {
	dir := tempDir(t)
	mkdir(t, filepath.Join(dir, "from", "x"))
	mkdir(t, filepath.Join(dir, "to", "taken"))
	from, to := openDir(t, filepath.Join(dir, "from")), openDir(t, filepath.Join(dir, "to"))
	err := RenameNoReplace(from, "x", to, "taken")
	if !errors.Is(err, fs.ErrExist) {
		t.Fatalf("rename onto a taken name = %v, want ErrExist", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "from", "x")); err != nil {
		t.Fatalf("the source moved: %v", err)
	}
	if err := RenameNoReplace(from, "x", to, "y"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "to", "y")); err != nil {
		t.Fatalf("the rename did not land: %v", err)
	}
	if err := RenameNoReplace(from, "x", to, "z"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("rename of a missing name = %v, want ErrNotExist", err)
	}
}

// TestMoveAsideVerifies: the moved object's ID is the authority. One that
// is not the expected object is moved back, and the move answers conflict.
func TestMoveAsideVerifies(t *testing.T) {
	dir := tempDir(t)
	mkdir(t, filepath.Join(dir, "from", "want"))
	mkdir(t, filepath.Join(dir, "to"))
	from, to := openDir(t, filepath.Join(dir, "from")), openDir(t, filepath.Join(dir, "to"))
	want, err := IDAt(from, "want")
	if err != nil {
		t.Fatal(err)
	}
	mkdir(t, filepath.Join(dir, "from", "other"))
	err = MoveAside(from, "other", to, "trash-1", want)
	if code(err) != "conflict" {
		t.Fatalf("MoveAside of another object = %v, want conflict", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "from", "other")); err != nil {
		t.Fatalf("the wrong object was not moved back: %v", err)
	}
	if err := MoveAside(from, "want", to, "trash-2", want); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "to", "trash-2")); err != nil {
		t.Fatal(err)
	}
}

// TestMoveAsideRecoveryName: when the old name is taken again by the time
// a wrong object would move back, it goes to a recovery name instead of
// replacing what is there.
func TestMoveAsideRecoveryName(t *testing.T) {
	dir := tempDir(t)
	mkdir(t, filepath.Join(dir, "from", "a"))
	mkdir(t, filepath.Join(dir, "to"))
	from, to := openDir(t, filepath.Join(dir, "from")), openDir(t, filepath.Join(dir, "to"))
	beforeVerify = func() {
		beforeVerify = nil
		mkdir(t, filepath.Join(dir, "from", "a"))
	}
	defer func() { beforeVerify = nil }()
	err := MoveAside(from, "a", to, "trash", ID{Dev: 1})
	if code(err) != "conflict" {
		t.Fatalf("MoveAside = %v, want conflict", err)
	}
	entries, _ := os.ReadDir(filepath.Join(dir, "from"))
	if len(entries) != 2 {
		t.Fatalf("from holds %v, want a and a recovery name", entries)
	}
}

func openDir(t *testing.T, path string) *os.File {
	t.Helper()
	root, _, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	f, err := root.Open(".")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}
