package gitstat

import (
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestReadTreeStatePinnedNoFilter: a clean filter from the person's own
// config, which git status would run on a touched file, never runs; the
// changes are still listed: modified, staged, untracked, deleted, and a
// touched file with the same bytes is not one, unless a filter applies
// (README B7).
func TestReadTreeStatePinnedNoFilter(t *testing.T) {
	p := newProbes(t)
	root := pinRepo(t, p, "[filter \"probe\"]\n\tclean = "+p.script("clean")+"\n")
	for name, text := range map[string]string{".gitattributes": "*.filt filter=probe\n", "a.txt": "a\n", "d.txt": "d\n", "e.txt": "e\n", "x.filt": "x\n"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustPlain(t, root, "add", ".")
	mustPlain(t, root, "commit", "-q", "-m", "files")
	feat := filepath.Join(root, ".worktrees", "feat")
	mustPlain(t, root, "worktree", "add", "-q", "-b", "feat", feat)
	p.ran()

	later := time.Now().Add(time.Hour)
	os.WriteFile(filepath.Join(feat, "a.txt"), []byte("A\n"), 0o644)
	os.WriteFile(filepath.Join(feat, "b.txt"), []byte("b\n"), 0o644)
	mustPlain(t, feat, "-c", "filter.probe.clean=", "add", "b.txt")
	os.WriteFile(filepath.Join(feat, "c.txt"), []byte("c\n"), 0o644)
	os.Remove(filepath.Join(feat, "d.txt"))
	os.Chtimes(filepath.Join(feat, "e.txt"), later, later)
	os.Chtimes(filepath.Join(feat, "x.filt"), later, later)

	top, r := pinnedRepo(t, feat)
	st, err := ReadTreeStatePinned(context.Background(), top, r)
	if err != nil {
		t.Fatal(err)
	}
	if ran := p.ran(); len(ran) > 0 {
		t.Fatalf("ran %v", ran)
	}
	// x.filt, touched, has raw bytes equal to its blob, the probe's empty
	// output, but only its filter, which pitwall does not run, tells.
	if want := []string{"a.txt", "b.txt", "c.txt", "d.txt", "x.filt"}; !slices.Equal(st.Changed, want) {
		t.Fatalf("changed %q, want %q", st.Changed, want)
	}
	if st.BranchRef != "refs/heads/feat" || st.Head == "" {
		t.Fatalf("head %q branch %q", st.Head, st.BranchRef)
	}
}

// TestReadTreeStatePinnedSameStat: a same-size edit with its time set
// back to the index's, and a submodule checked out in the tree, are both
// listed: the edit changed ctime, and a submodule's commits are not read.
func TestReadTreeStatePinnedSameStat(t *testing.T) {
	p := newProbes(t)
	root := pinRepo(t, p, "")
	old := time.Now().Add(-time.Hour)
	a := filepath.Join(root, "a.txt")
	os.WriteFile(a, []byte("before\n"), 0o644)
	os.Chtimes(a, old, old)
	sub := filepath.Join(root, "sub")
	mustPlain(t, root, "init", "-q", sub)
	mustPlain(t, sub, "commit", "-q", "--allow-empty", "-m", "s")
	mustPlain(t, root, "add", "a.txt", "sub")
	mustPlain(t, root, "commit", "-q", "-m", "files")
	time.Sleep(10 * time.Millisecond) // a ctime the index did not record
	os.WriteFile(a, []byte("after!\n"), 0o644)
	os.Chtimes(a, old, old)

	top, r := pinnedRepo(t, root)
	st, err := ReadTreeStatePinned(context.Background(), top, r)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"a.txt", "sub"}; !slices.Equal(st.Changed, want) {
		t.Fatalf("changed %q, want %q", st.Changed, want)
	}
}

// TestReadTreeStatePinnedFileMode: with core.fileMode=false a file whose
// executable bit alone changed is not listed, as git status says; with it
// on, it is.
func TestReadTreeStatePinnedFileMode(t *testing.T) {
	// git reads 0x1 and 1k as true too.
	for _, mode := range []string{"false", "true", "0x1", "1k"} {
		t.Run(mode, func(t *testing.T) {
			p := newProbes(t)
			root := pinRepo(t, p, "")
			a := filepath.Join(root, "a.sh")
			os.WriteFile(a, []byte("echo a\n"), 0o644)
			mustPlain(t, root, "add", "a.sh")
			mustPlain(t, root, "commit", "-q", "-m", "a")
			mustPlain(t, root, "config", "core.fileMode", mode)
			os.Chmod(a, 0o755)
			top, r := pinnedRepo(t, root)
			st, err := ReadTreeStatePinned(context.Background(), top, r)
			if err != nil {
				t.Fatal(err)
			}
			if want := mode != "false"; slices.Contains(st.Changed, "a.sh") != want {
				t.Fatalf("changed %q with core.fileMode=%s", st.Changed, mode)
			}
		})
	}
}

// TestReadTreeStatePinnedEOL: a touched file checked out with CRLF that
// git stores with LF, by an eol attribute or by core.autocrlf, is not
// listed; a file git does not convert whose LFs became CRLFs is, and so is
// one a filter would convert, which pitwall does not run (README B7).
func TestReadTreeStatePinnedEOL(t *testing.T) {
	p := newProbes(t)
	root := pinRepo(t, p, "")
	for name, text := range map[string]string{
		".gitattributes": "attr.txt text eol=crlf\nplain.txt -text\nfilt.txt filter=probe text eol=crlf\n",
		"attr.txt":       "one\ntwo\n", "auto.txt": "one\ntwo\n", "plain.txt": "one\ntwo\n", "filt.txt": "one\ntwo\n",
	} {
		os.WriteFile(filepath.Join(root, name), []byte(text), 0o644)
	}
	mustPlain(t, root, "add", ".")
	mustPlain(t, root, "commit", "-q", "-m", "files")
	mustPlain(t, root, "config", "core.autocrlf", "true")
	feat := filepath.Join(root, ".worktrees", "feat")
	mustPlain(t, root, "worktree", "add", "-q", "-b", "feat", feat)
	later := time.Now().Add(time.Hour)
	for _, name := range []string{"attr.txt", "auto.txt", "filt.txt"} {
		b, _ := os.ReadFile(filepath.Join(feat, name))
		if string(b) != "one\r\ntwo\r\n" {
			t.Fatalf("%s checked out as %q", name, b)
		}
		os.Chtimes(filepath.Join(feat, name), later, later)
	}
	os.WriteFile(filepath.Join(feat, "plain.txt"), []byte("one\r\ntwo\r\n"), 0o644)
	top, r := pinnedRepo(t, feat)
	st, err := ReadTreeStatePinned(context.Background(), top, r)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"filt.txt", "plain.txt"}; !slices.Equal(st.Changed, want) {
		t.Fatalf("changed %q, want %q", st.Changed, want)
	}
	if ran := p.ran(); len(ran) > 0 {
		t.Fatalf("ran %v", ran)
	}
}

// TestReadTreeStatePinnedLiteralSet: check-attr prints text=set and
// crlf=set as it prints bare text and crlf, but git converts no line ends
// for the string set, so with core.autocrlf off LFs made CRLFs are a
// change, as git status says.
func TestReadTreeStatePinnedLiteralSet(t *testing.T) {
	p := newProbes(t)
	root := pinRepo(t, p, "")
	for name, text := range map[string]string{
		".gitattributes": "text.txt text=set\ncrlf.txt crlf=set\n",
		"text.txt":       "one\ntwo\n", "crlf.txt": "one\ntwo\n",
	} {
		os.WriteFile(filepath.Join(root, name), []byte(text), 0o644)
	}
	mustPlain(t, root, "add", ".")
	mustPlain(t, root, "commit", "-q", "-m", "files")
	for _, name := range []string{"text.txt", "crlf.txt"} {
		os.WriteFile(filepath.Join(root, name), []byte("one\r\ntwo\r\n"), 0o644)
	}
	want := []string{"crlf.txt", "text.txt"}
	if got := porcelainNames(t, root); !slices.Equal(got, want) {
		t.Fatalf("git status lists %q, want %q", got, want)
	}
	top, r := pinnedRepo(t, root)
	st, err := ReadTreeStatePinned(context.Background(), top, r)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(st.Changed, want) {
		t.Fatalf("changed %q, want %q", st.Changed, want)
	}
}

// TestReadTreeStatePinnedFilterNames: filter= picks the driver named "",
// and check-attr prints a driver named unspecified as no filter at all,
// so a file under either, whose bytes differ only in line ends, counts as
// changed: pitwall runs no driver to know.
func TestReadTreeStatePinnedFilterNames(t *testing.T) {
	p := newProbes(t)
	root := pinRepo(t, p, "")
	for name, text := range map[string]string{
		".gitattributes": "empty.txt filter= text eol=crlf\nplain.txt text eol=crlf\n",
		"empty.txt":      "one\ntwo\n", "plain.txt": "one\ntwo\n",
	} {
		os.WriteFile(filepath.Join(root, name), []byte(text), 0o644)
	}
	mustPlain(t, root, "add", ".")
	mustPlain(t, root, "commit", "-q", "-m", "files")
	for _, name := range []string{"empty.txt", "plain.txt"} {
		os.WriteFile(filepath.Join(root, name), []byte("one\r\ntwo\r\n"), 0o644)
	}
	read := func() []string {
		top, r := pinnedRepo(t, root)
		st, err := ReadTreeStatePinned(context.Background(), top, r)
		if err != nil {
			t.Fatal(err)
		}
		return st.Changed
	}
	if got, want := read(), []string{"empty.txt"}; !slices.Equal(got, want) {
		t.Fatalf("changed %q, want %q", got, want)
	}
	mustPlain(t, root, "config", "filter.unspecified.clean", p.script("clean"))
	if got, want := read(), []string{"empty.txt", "plain.txt"}; !slices.Equal(got, want) {
		t.Fatalf("with a driver named unspecified, changed %q, want %q", got, want)
	}
	if ran := p.ran(); len(ran) > 0 {
		t.Fatalf("ran %v", ran)
	}
}

// TestReadSmallSameFile: the second read refuses a path that no longer is
// the file the first one looked at: a link to an unchanged copy, or a link
// to the very file moved aside.
func TestReadSmallSameFile(t *testing.T) {
	dir := t.TempDir()
	write := func(name string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("one\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("a.txt")
	write("copy.txt")
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	fi, err := root.Lstat("a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if b, err := readSmall(root, "a.txt", fi); err != nil || string(b) != "one\n" {
		t.Fatalf("the same file: %q, %v", b, err)
	}
	os.Remove(filepath.Join(dir, "a.txt"))
	if err := os.Symlink("copy.txt", filepath.Join(dir, "a.txt")); err != nil {
		t.Skip(err)
	}
	if _, err := readSmall(root, "a.txt", fi); err == nil {
		t.Fatal("read a link to a copy as the file")
	}
	os.Remove(filepath.Join(dir, "a.txt"))
	write("a.txt")
	if fi, err = root.Lstat("a.txt"); err != nil {
		t.Fatal(err)
	}
	os.Rename(filepath.Join(dir, "a.txt"), filepath.Join(dir, "aside.txt"))
	os.Symlink("aside.txt", filepath.Join(dir, "a.txt"))
	if _, err := readSmall(root, "a.txt", fi); err == nil {
		t.Fatal("read a link to the moved file as the file")
	}
}

// porcelainNames are the paths git status --porcelain lists in dir.
func porcelainNames(t *testing.T, dir string) []string {
	t.Helper()
	cmd := exec.Command("git", "status", "--porcelain", "-z")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for rec := range strings.SplitSeq(string(out), "\x00") {
		if len(rec) > 3 {
			names = append(names, rec[3:])
		}
	}
	slices.Sort(names)
	return names
}

// readPinned is ReadTreeStatePinned's Changed for the tree at dir.
func readPinned(t *testing.T, dir string) []string {
	t.Helper()
	top, r := pinnedRepo(t, dir)
	st, err := ReadTreeStatePinned(context.Background(), top, r)
	if err != nil {
		t.Fatal(err)
	}
	return st.Changed
}

// TestReadTreeStatePinnedRawSame: raw bytes equal to the blob are not
// clean when git converts them on the way in: a working-tree-encoding
// file rewritten in the blob's UTF-8, and a CRLF blob a later text
// attribute makes git store with LF, also under text=unset eol=lf, which
// check-attr prints as -text. All are changed, as git status says.
func TestReadTreeStatePinnedRawSame(t *testing.T) {
	p := newProbes(t)
	root := pinRepo(t, p, "")
	os.WriteFile(filepath.Join(root, ".gitattributes"), []byte("enc.txt working-tree-encoding=ISO-8859-1\n"), 0o644)
	os.WriteFile(filepath.Join(root, "enc.txt"), []byte("caf\xe9\n"), 0o644)
	old := time.Now().Add(-time.Hour) // not racy, so no later git run re-adds them
	for _, name := range []string{"crlf.txt", "unset.txt"} {
		os.WriteFile(filepath.Join(root, name), []byte("a\r\nb\r\n"), 0o644)
		os.Chtimes(filepath.Join(root, name), old, old)
	}
	mustPlain(t, root, "add", ".")
	mustPlain(t, root, "commit", "-q", "-m", "files")
	os.WriteFile(filepath.Join(root, ".gitattributes"), []byte("enc.txt working-tree-encoding=ISO-8859-1\ncrlf.txt text\nunset.txt text=unset eol=lf\n"), 0o644)
	mustPlain(t, root, "add", ".gitattributes")
	mustPlain(t, root, "commit", "-q", "-m", "text")
	os.WriteFile(filepath.Join(root, "enc.txt"), []byte("caf\xc3\xa9\n"), 0o644) // the blob's bytes
	later := time.Now().Add(time.Hour)
	os.Chtimes(filepath.Join(root, "crlf.txt"), later, later)
	os.Chtimes(filepath.Join(root, "unset.txt"), later, later)
	want := []string{"crlf.txt", "enc.txt", "unset.txt"}
	if got := porcelainNames(t, root); !slices.Equal(got, want) {
		t.Fatalf("git status lists %q, want %q", got, want)
	}
	if got := readPinned(t, root); !slices.Equal(got, want) {
		t.Fatalf("changed %q, want %q", got, want)
	}
}

// TestStillAtGrown: a file appended to, rewritten in place with its size
// and mtime put back, or given a new mtime, after it was opened is not
// still at its stat, though it is the same file.
func TestStillAtGrown(t *testing.T) {
	dir := t.TempDir()
	name := filepath.Join(dir, "a.txt")
	os.WriteFile(name, []byte("one\n"), 0o644)
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	open := func() (*os.File, fs.FileInfo, time.Time) {
		f, err := root.Open("a.txt")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		st, _ := f.Stat()
		return f, st, changeTime(f, st)
	}
	f, st, before := open()
	if !stillAt(root, "a.txt", f, st, before) {
		t.Fatal("an untouched file moved")
	}
	w, _ := os.OpenFile(name, os.O_APPEND|os.O_WRONLY, 0)
	w.WriteString("two\n")
	w.Close()
	if stillAt(root, "a.txt", f, st, before) {
		t.Fatal("a grown file is still at its old stat")
	}
	f, st, before = open()
	time.Sleep(10 * time.Millisecond) // a ctime apart from before's
	w, _ = os.OpenFile(name, os.O_WRONLY, 0)
	w.WriteString("ONE\n")
	w.Close()
	os.Chtimes(name, st.ModTime(), st.ModTime())
	if stillAt(root, "a.txt", f, st, before) {
		t.Fatal("a file rewritten with its size and mtime put back is still at its old stat")
	}
	f, st, before = open()
	later := time.Now().Add(time.Hour)
	os.Chtimes(name, later, later)
	if stillAt(root, "a.txt", f, st, before) {
		t.Fatal("a file with a new mtime is still at its old stat")
	}
}

// TestReadTreeStatePinnedLinkedParent: a tracked folder replaced by a
// link to an ignored folder with the same files reads as deleted, as git
// status says, not as the files the link reaches.
func TestReadTreeStatePinnedLinkedParent(t *testing.T) {
	p := newProbes(t)
	root := pinRepo(t, p, "")
	os.WriteFile(filepath.Join(root, ".gitignore"), []byte("ign/\n"), 0o644)
	for _, d := range []string{"dir", "ign"} {
		os.Mkdir(filepath.Join(root, d), 0o755)
		os.WriteFile(filepath.Join(root, d, "a.txt"), []byte("a\n"), 0o644)
	}
	mustPlain(t, root, "add", ".")
	mustPlain(t, root, "commit", "-q", "-m", "files")
	os.RemoveAll(filepath.Join(root, "dir"))
	if err := os.Symlink("ign", filepath.Join(root, "dir")); err != nil {
		t.Skip(err)
	}
	want := []string{"dir", "dir/a.txt"}
	if got := porcelainNames(t, root); !slices.Equal(got, want) {
		t.Fatalf("git status lists %q, want %q", got, want)
	}
	if got := readPinned(t, root); !slices.Equal(got, want) {
		t.Fatalf("changed %q, want %q", got, want)
	}
}

// TestReadTreeStatePinnedGitlinks: a submodule's folder gone, or a file in
// its place, is changed; an empty folder, a deinitialized submodule, is
// clean, as git status says.
func TestReadTreeStatePinnedGitlinks(t *testing.T) {
	p := newProbes(t)
	root := pinRepo(t, p, "")
	out, err := exec.Command("git", "-C", root, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	head := strings.TrimSpace(string(out))
	for _, name := range []string{"gone", "empty", "file"} {
		mustPlain(t, root, "update-index", "--add", "--cacheinfo", "160000,"+head+","+name)
	}
	mustPlain(t, root, "commit", "-q", "-m", "links")
	os.Mkdir(filepath.Join(root, "empty"), 0o755)
	os.WriteFile(filepath.Join(root, "file"), []byte("x\n"), 0o644)
	want := []string{"file", "gone"}
	if got := porcelainNames(t, root); !slices.Equal(got, want) {
		t.Fatalf("git status lists %q, want %q", got, want)
	}
	if got := readPinned(t, root); !slices.Equal(got, want) {
		t.Fatalf("changed %q, want %q", got, want)
	}
}

// TestReadTreeStatePinnedParentSwapped: a tracked folder moved aside and
// replaced by a link to it just before the reader opens it reads as
// changed, as git status reads it after the swap, never as the clean file
// the link reaches.
func TestReadTreeStatePinnedParentSwapped(t *testing.T) {
	p := newProbes(t)
	root := pinRepo(t, p, "")
	os.Mkdir(filepath.Join(root, "dir"), 0o755)
	a := filepath.Join(root, "dir", "a.txt")
	os.WriteFile(a, []byte("a\n"), 0o644)
	old := time.Now().Add(-time.Hour) // not racy: the stat shortcut applies
	os.Chtimes(a, old, old)
	mustPlain(t, root, "add", ".")
	mustPlain(t, root, "commit", "-q", "-m", "files")
	if got := readPinned(t, root); len(got) != 0 {
		t.Fatalf("a clean tree reads as %q", got)
	}
	var swapped error
	once := sync.Once{}
	beforeOpenDir = func(part string) {
		if part != "dir" {
			return
		}
		once.Do(func() {
			swapped = os.Rename(filepath.Join(root, "dir"), filepath.Join(root, "moved"))
			if swapped == nil {
				swapped = os.Symlink("moved", filepath.Join(root, "dir"))
			}
		})
	}
	t.Cleanup(func() { beforeOpenDir = func(string) {} })
	got := readPinned(t, root)
	if swapped != nil {
		t.Skip(swapped)
	}
	if !slices.Contains(got, "dir/a.txt") {
		t.Fatalf("changed %q, want dir/a.txt", got)
	}
}

// TestStillAtUnknownCtime: a file whose ctime the reader could not read
// is not still at its stat: the reader cannot prove it unchanged.
func TestStillAtUnknownCtime(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\n"), 0o644)
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	f, err := root.Open("a.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st, _ := f.Stat()
	if stillAt(root, "a.txt", f, st, time.Time{}) {
		t.Fatal("an unknown ctime reads as unchanged")
	}
}
