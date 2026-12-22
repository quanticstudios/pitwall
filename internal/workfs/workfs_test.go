package workfs

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/quanticstudios/pitwall/internal/pinned"
)

// repo makes a git repo in a temp folder, trusts it and opens it with g.
func repo(t *testing.T, g Guard) (string, *Root) {
	t.Helper()
	dir := t.TempDir()
	git(t, dir, "init", "-q")
	return dir, open(t, dir, g)
}

func open(t *testing.T, dir string, g Guard) *Root {
	t.Helper()
	r, err := pinned.Trust(dir)
	if err != nil {
		t.Fatal(err)
	}
	h, chain, err := pinned.OpenChain(r.Path)
	if err != nil {
		t.Fatal(err)
	}
	root, err := New(h, r, chain, g)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { root.Close() })
	return root
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func codeOf(err error) string {
	var c interface{ Code() string }
	if errors.As(err, &c) {
		return c.Code()
	}
	return ""
}

func idOf(t *testing.T, path string) pinned.ID {
	t.Helper()
	h, id, err := pinned.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	h.Close()
	return id
}

func names(l Listing) []string {
	var out []string
	for _, e := range l.Entries {
		out = append(out, e.Name)
	}
	return out
}

func TestFSListAndRead(t *testing.T) {
	dir, r := repo(t, Guard{})
	write(t, filepath.Join(dir, "b.txt"), "bee\n")
	write(t, filepath.Join(dir, "a", "x.md"), "# x\n")
	os.Symlink("b.txt", filepath.Join(dir, "link"))
	l, err := r.List(context.Background(), ".", 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := names(l); !slices.Equal(got, []string{"a", "b.txt", "link"}) {
		t.Fatalf("entries %v, want a b.txt link (no .git)", got)
	}
	kinds := map[string]string{}
	for _, e := range l.Entries {
		kinds[e.Name] = e.Kind
	}
	if kinds["a"] != "directory" || kinds["b.txt"] != "file" || kinds["link"] != "symlink" {
		t.Fatalf("kinds %v", kinds)
	}
	if text, err := r.Read("a/x.md"); err != nil || text != "# x\n" {
		t.Fatalf("Read = %q, %v", text, err)
	}
	if _, err := r.Read("link"); codeOf(err) != "invalid" {
		t.Fatalf("Read of a symlink = %v, want invalid", err)
	}
	if _, err := r.Read("nope.txt"); codeOf(err) != "not-found" {
		t.Fatalf("Read of a missing file = %v, want not-found", err)
	}
	if _, err := r.Read("../x"); codeOf(err) != "invalid" {
		t.Fatalf("Read of ../x = %v, want invalid", err)
	}
	l, err = r.List(context.Background(), ".", 1)
	if err != nil || len(l.Entries) != 1 || l.TruncatedBy != "entries" {
		t.Fatalf("List limit 1 = %+v, %v", l, err)
	}
}

// TestFSEmptyDir: an empty folder lists as [], never null.
func TestFSEmptyDir(t *testing.T) {
	dir, r := repo(t, Guard{})
	os.Mkdir(filepath.Join(dir, "e"), 0o700)
	l, err := r.List(context.Background(), "e", 0)
	if err != nil || l.Entries == nil || len(l.Entries) != 0 {
		t.Fatalf("List(e) = %#v, %v", l, err)
	}
}

// TestFSInvalidUTF8Names: a name with byte 0xff is left out and counted.
func TestFSInvalidUTF8Names(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("only Linux takes any bytes in a name")
	}
	dir, r := repo(t, Guard{})
	write(t, filepath.Join(dir, "bad\xff"), "x")
	write(t, filepath.Join(dir, "good"), "x")
	l, err := r.List(context.Background(), ".", 0)
	if err != nil || !slices.Equal(names(l), []string{"good"}) || l.Skipped != 1 {
		t.Fatalf("List = %+v, %v; want good, skipped 1", l, err)
	}
}

// TestFSGitAliases: names that are .git on some OS are refused.
func TestFSGitAliases(t *testing.T) {
	_, r := repo(t, Guard{})
	for _, p := range []string{".git/config", ".GIT/config", ".git./config", ".git /config", "GIT~1/config", "git~1/config", ".git::$INDEX_ALLOCATION/config", ".g\u200cit/config", "\ufeff.git/config"} {
		if _, err := r.Read(p); codeOf(err) != "refused" {
			t.Errorf("Read(%q) = %v, want refused", p, err)
		}
	}
	if _, err := r.List(context.Background(), ".git", 0); codeOf(err) != "refused" {
		t.Errorf("List(.git) = %v, want refused", err)
	}
}

// TestFSNestedDotGit: the same names deep in the tree are refused.
func TestFSNestedDotGit(t *testing.T) {
	dir, r := repo(t, Guard{})
	write(t, filepath.Join(dir, "vendor", "x", ".git", "config"), "[core]\n")
	for _, p := range []string{"vendor/x/.git/config", "vendor/x/.GIT/config", "vendor/x/GIT~1"} {
		if _, err := r.Read(p); codeOf(err) != "refused" {
			t.Errorf("Read(%q) = %v, want refused", p, err)
		}
	}
	l, err := r.List(context.Background(), "vendor/x", 0)
	if err != nil || len(l.Entries) != 0 {
		t.Fatalf("List(vendor/x) = %+v, %v; want no .git", l, err)
	}
}

// TestFSNormalization: names are compared after NFC and case folding, so
// another spelling of a refused name is refused.
func TestFSNormalization(t *testing.T) {
	_, r := repo(t, Guard{})
	if fold("caf\u00e9") != fold("cafe\u0301") || fold("\u212a") != fold("k") {
		t.Fatalf("fold does not equate NFD and NFC spellings")
	}
	if _, err := r.Write(context.Background(), "sub/.mcp.j\u017fon", "{}"); codeOf(err) != "refused" {
		t.Errorf("Write(.mcp.j\u017fon) = %v, want refused", err)
	}
	if _, err := r.Write(context.Background(), ".CLAUDE/settings.json", "{}"); codeOf(err) != "refused" {
		t.Errorf("Write(.CLAUDE) = %v, want refused", err)
	}
}

// TestFSWindowsReservedNames: device names, at the end and in the middle.
func TestFSWindowsReservedNames(t *testing.T) {
	_, r := repo(t, Guard{})
	for _, p := range []string{"nul", "CON.txt", "com1.log", "a/LPT9/b", "aux", "a:b", "a\\b", "x.", "x "} {
		if _, err := r.Read(p); codeOf(err) != "invalid" {
			t.Errorf("Read(%q) = %v, want invalid", p, err)
		}
	}
	if _, err := r.Read(strings.Repeat("a", 256)); codeOf(err) != "invalid" {
		t.Errorf("a 256-byte element: %v, want invalid", err)
	}
	if _, err := r.Read(strings.Repeat("a/", 2049) + "b"); codeOf(err) != "invalid" {
		t.Errorf("a path over 4096 bytes: %v, want invalid", err)
	}
}

// TestFSTrashHidden: .worktrees/.trash at the root is refused and hidden.
func TestFSTrashHidden(t *testing.T) {
	dir, r := repo(t, Guard{})
	write(t, filepath.Join(dir, ".worktrees", ".trash", "old", "f.txt"), "gone")
	write(t, filepath.Join(dir, ".worktrees", "wt", "f.txt"), "here")
	if _, err := r.Read(".worktrees/.trash/old/f.txt"); codeOf(err) != "refused" {
		t.Errorf("Read in the trash = %v, want refused", err)
	}
	if _, err := r.List(context.Background(), ".worktrees/.Trash", 0); codeOf(err) != "refused" {
		t.Errorf("List of the trash = %v, want refused", err)
	}
	l, err := r.List(context.Background(), ".worktrees", 0)
	if err != nil || !slices.Equal(names(l), []string{"wt"}) {
		t.Fatalf("List(.worktrees) = %+v, %v; want wt only", l, err)
	}
}

// TestFSHardLinkRefused: a file with a second name answers ErrLinked.
func TestFSHardLinkRefused(t *testing.T) {
	dir, r := repo(t, Guard{})
	outside := filepath.Join(t.TempDir(), "secret")
	write(t, outside, "key")
	if err := os.Link(outside, filepath.Join(dir, "x")); err != nil {
		t.Skip(err)
	}
	if _, err := r.Read("x"); codeOf(err) != "refused" || !strings.Contains(err.Error(), ErrLinked.Error()) {
		t.Fatalf("Read of a hard link = %v, want refused with %q", err, ErrLinked)
	}
}

// TestFSReadFileSizeBoundary: 1 MiB reads, one byte more is tooLarge.
func TestFSReadFileSizeBoundary(t *testing.T) {
	dir, r := repo(t, Guard{})
	write(t, filepath.Join(dir, "max"), strings.Repeat("a", MaxFileBytes))
	write(t, filepath.Join(dir, "over"), strings.Repeat("a", MaxFileBytes+1))
	if text, err := r.Read("max"); err != nil || len(text) != MaxFileBytes {
		t.Fatalf("Read(max) = %d bytes, %v", len(text), err)
	}
	if text, err := r.Read("over"); codeOf(err) != "tooLarge" || text != "" {
		t.Fatalf("Read(over) = %d bytes, %v; want tooLarge", len(text), err)
	}
}

// TestFSReadChangedDuringRead: a file that grows while read is conflict.
func TestFSReadChangedDuringRead(t *testing.T) {
	dir, r := repo(t, Guard{})
	p := filepath.Join(dir, "grow")
	write(t, p, "start\n")
	duringRead = func() {
		f, _ := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
		f.WriteString("more\n")
		f.Close()
	}
	t.Cleanup(func() { duringRead = nil })
	if text, err := r.Read("grow"); codeOf(err) != "conflict" || text != "" {
		t.Fatalf("Read = %q, %v; want conflict, no text", text, err)
	}
}

// TestFSListDirReadError: the folder goes away part way; conflict, no list.
func TestFSListDirReadError(t *testing.T) {
	dir, r := repo(t, Guard{})
	for i := range 3000 {
		write(t, filepath.Join(dir, "big", "f"+strconv.Itoa(i)), "")
	}
	duringList = func() { os.RemoveAll(filepath.Join(dir, "big")) }
	t.Cleanup(func() { duringList = nil })
	l, err := r.List(context.Background(), "big", 0)
	if codeOf(err) != "conflict" || l.Entries != nil {
		t.Fatalf("List = %d entries, %v; want conflict, no list", len(l.Entries), err)
	}
}

// TestFSAllCommandsKeepHandle: after the open, the tab folder is renamed
// away and another repo put at its path; list and read act on the
// original.
func TestFSAllCommandsKeepHandle(t *testing.T) {
	dir, r := repo(t, Guard{})
	write(t, filepath.Join(dir, "f.txt"), "original")
	moved := dir + "-moved"
	if err := os.Rename(dir, moved); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(moved) })
	write(t, filepath.Join(dir, "f.txt"), "impostor")
	write(t, filepath.Join(dir, "only-impostor"), "x")
	if text, err := r.Read("f.txt"); err != nil || text != "original" {
		t.Fatalf("Read = %q, %v; want original", text, err)
	}
	l, err := r.List(context.Background(), ".", 0)
	if err != nil || slices.Contains(names(l), "only-impostor") {
		t.Fatalf("List = %v, %v", names(l), err)
	}
	if _, err := r.Write(context.Background(), "new.txt", "w"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(moved, "new.txt")); err != nil {
		t.Fatalf("the write did not land in the original: %v", err)
	}
}

// TestFSGuard: the home folder and its ancestors are refused as the root,
// an account folder as the root, as an ancestor of it and as any element.
func TestFSGuard(t *testing.T) {
	dir := t.TempDir()
	git(t, dir, "init", "-q")
	os.Mkdir(filepath.Join(dir, "acct"), 0o700)
	write(t, filepath.Join(dir, "acct", "creds"), "x")
	write(t, filepath.Join(dir, "ok.txt"), "x")
	dirID, acctID := idOf(t, dir), idOf(t, filepath.Join(dir, "acct"))
	parentID := idOf(t, filepath.Dir(dir))
	newRoot := func(g Guard) (*Root, error) {
		r, _ := pinned.Trust(dir)
		h, chain, err := pinned.OpenChain(r.Path)
		if err != nil {
			t.Fatal(err)
		}
		root, err := New(h, r, chain, g)
		if err != nil {
			h.Close()
		}
		return root, err
	}
	for name, g := range map[string]Guard{
		"home":            {Home: dirID},
		"home's ancestor": {Above: []pinned.ID{dirID}},
		"account":         {Accounts: []pinned.ID{dirID}},
		"account above":   {Accounts: []pinned.ID{parentID}},
	} {
		if _, err := newRoot(g); codeOf(err) != "refused" {
			t.Errorf("%s: New = %v, want refused", name, err)
		}
	}
	for name, g := range map[string]Guard{"account inside": {Accounts: []pinned.ID{acctID}}, "home inside": {Home: acctID}} {
		root, err := newRoot(g)
		if err != nil {
			t.Fatalf("%s: New = %v", name, err)
		}
		if _, err := root.Read("acct/creds"); codeOf(err) != "refused" {
			t.Errorf("%s: Read = %v, want refused", name, err)
		}
		if _, err := root.List(context.Background(), "acct", 0); codeOf(err) != "refused" {
			t.Errorf("%s: List = %v, want refused", name, err)
		}
		if _, err := root.Read("ok.txt"); err != nil {
			t.Errorf("%s: Read(ok.txt) = %v", name, err)
		}
		// TestFSGuardFirstSight: moved away after the walk's first look, the
		// folder is still refused, not missed as not-found.
		acct := filepath.Join(dir, "acct")
		afterCheck = func(part string) {
			if part == "acct" {
				os.Rename(acct, acct+".aside")
			}
		}
		_, err = root.Read("acct/creds")
		afterCheck = nil
		os.Rename(acct+".aside", acct)
		if codeOf(err) != "refused" {
			t.Errorf("%s, moved after its check: Read = %v, want refused", name, err)
		}
		root.Close()
	}
}

// TestFSLinkUnlinkedAfterOpen: the repo's name of a hard-linked file
// removed between the open and the link count leaves the outside name the
// only one; the file is still refused.
func TestFSLinkUnlinkedAfterOpen(t *testing.T) {
	dir, r := repo(t, Guard{})
	outside := filepath.Join(t.TempDir(), "secret")
	write(t, outside, "secret")
	if err := os.Link(outside, filepath.Join(dir, "x.md")); err != nil {
		t.Skip("no hard links here:", err)
	}
	afterOpen = func(string) { os.Remove(filepath.Join(dir, "x.md")) }
	t.Cleanup(func() { afterOpen = nil })
	if text, err := r.Read("x.md"); err == nil {
		t.Fatalf("Read = %q, want a refusal", text)
	}
}

// TestFSGitRenamed: git's folder renamed to an allowed name after the
// trust check is still refused, by its ID.
func TestFSGitRenamed(t *testing.T) {
	dir, r := repo(t, Guard{})
	if err := os.Rename(filepath.Join(dir, ".git"), filepath.Join(dir, "src")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Read("src/HEAD"); codeOf(err) != "refused" {
		t.Fatalf("Read src/HEAD: %v, want refused", err)
	}
	if _, err := r.List(context.Background(), "src", 0); codeOf(err) != "refused" {
		t.Fatalf("List src: %v, want refused", err)
	}
}

// TestFSListScanCap: a listing scans at most maxListScan names, exactly,
// and a scan cut short says so even when the entries limit is hit too.
func TestFSListScanCap(t *testing.T) {
	dir, r := repo(t, Guard{})
	for i := range 2000 {
		write(t, filepath.Join(dir, "d", strconv.Itoa(i)), "")
	}
	s0 := maxListScan
	t.Cleanup(func() { maxListScan = s0 })
	maxListScan = 1500
	l, err := r.List(context.Background(), "d", 5000)
	if err != nil || len(l.Entries) != 1500 || l.TruncatedBy != "scan" {
		t.Fatalf("List = %d entries, %q, %v; want 1500 and scan", len(l.Entries), l.TruncatedBy, err)
	}
	if l, err = r.List(context.Background(), "d", 10); err != nil || len(l.Entries) != 10 || l.TruncatedBy != "scan" {
		t.Fatalf("List limit 10 = %d entries, %q, %v; want 10 and scan", len(l.Entries), l.TruncatedBy, err)
	}
	maxListScan = 2000
	if l, err = r.List(context.Background(), "d", 5000); err != nil || len(l.Entries) != 2000 || l.TruncatedBy != "" {
		t.Fatalf("List of exactly the cap = %d entries, %q, %v; want 2000, not truncated", len(l.Entries), l.TruncatedBy, err)
	}
}

// TestFSListCanceled: a listing whose client left answers ctx's error.
func TestFSListCanceled(t *testing.T) {
	_, r := repo(t, Guard{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := r.List(ctx, ".", 0); !errors.Is(err, context.Canceled) {
		t.Fatalf("List = %v, want canceled", err)
	}
}
