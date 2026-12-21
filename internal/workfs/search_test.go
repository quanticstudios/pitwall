package workfs

import (
	"bufio"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func paths(m Matches) []string {
	var out []string
	for _, x := range m.Matches {
		out = append(out, x.Path)
	}
	slices.Sort(out)
	return out
}

func set[T any](t *testing.T, v *T, to T) {
	old := *v
	*v = to
	t.Cleanup(func() { *v = old })
}

func TestFSSearch(t *testing.T) {
	dir, r := repo(t, Guard{})
	write(t, filepath.Join(dir, "a.txt"), "one needle\ntwo\nneedle three\n")
	write(t, filepath.Join(dir, "sub", "b.go"), "// needle\n")
	write(t, filepath.Join(dir, "bin"), "needle\x00")
	write(t, filepath.Join(dir, "ignored.log"), "needle")
	write(t, filepath.Join(dir, ".gitignore"), "*.log\n")
	write(t, filepath.Join(dir, ".worktrees", ".trash", "x", "t.txt"), "needle")
	git(t, dir, "add", "a.txt")
	m, err := r.Search(context.Background(), ".", "needle", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"a.txt", "a.txt"}
	if untracked {
		want = []string{"a.txt", "a.txt", "sub/b.go"}
	}
	if got := paths(m); !slices.Equal(got, want) || m.TruncatedBy != "" || m.UntrackedSearched != untracked {
		t.Fatalf("Search = %v %+v, want %v", got, m, want)
	}
	if i := slices.IndexFunc(m.Matches, func(x Match) bool { return x.Path == "a.txt" }); m.Matches[i].Line != 1 || m.Matches[i].Text != "one needle" {
		t.Fatalf("a.txt's first match %+v", m.Matches[i])
	}
	if untracked {
		if m, err := r.Search(context.Background(), "sub", "needle", 0, 0); err != nil || !slices.Equal(paths(m), []string{"sub/b.go"}) {
			t.Fatalf("Search(sub) = %v, %v", paths(m), err)
		}
	}
	if _, err := r.Search(context.Background(), ".", "a\nb", 0, 0); codeOf(err) != "invalid" {
		t.Fatalf("a two-line query: %v", err)
	}
}

// TestFSMacUntrackedNotSearched: where the listing has no memory bound,
// untracked files are not searched and the reply says so.
func TestFSMacUntrackedNotSearched(t *testing.T) {
	dir, r := repo(t, Guard{})
	write(t, filepath.Join(dir, "new.txt"), "needle\n")
	m, err := r.Search(context.Background(), ".", "needle", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "darwin" && (untracked || len(m.Matches) != 0 || m.UntrackedSearched) {
		t.Fatalf("macOS searched untracked files: %+v", m)
	}
	if untracked != (len(m.Matches) == 1) || m.UntrackedSearched != untracked {
		t.Fatalf("Search = %+v with untracked %v", m, untracked)
	}
}

// TestFSSearchBounds: files, matches and reply bounds, and the deadline,
// each answer what was found with truncatedBy.
func TestFSSearchBounds(t *testing.T) {
	dir, r := repo(t, Guard{})
	for _, n := range []string{"a", "b", "c", "d"} {
		write(t, filepath.Join(dir, n), "x\nx\n")
	}
	git(t, dir, "add", ".")
	search := func() Matches {
		t.Helper()
		m, err := r.Search(context.Background(), ".", "x", 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	func() {
		set(t, &maxSearchFiles, 2)
		if m := search(); m.TruncatedBy != "files" || len(m.Matches) != 4 {
			t.Errorf("files cap: %+v", m)
		}
	}()
	maxSearchFiles = 20000
	if m, _ := r.Search(context.Background(), ".", "x", 3, 0); m.TruncatedBy != "matches" || len(m.Matches) != 3 {
		t.Errorf("matches cap: %+v", m)
	}
	func() {
		set(t, &MaxSearchReply, 100)
		if m := search(); m.TruncatedBy != "reply" || len(m.Matches) == 0 || len(m.Matches) >= 8 {
			t.Errorf("reply cap: %+v", m)
		}
	}()
	MaxSearchReply = 2 << 20
	func() {
		set(t, &searchTimeout, 150*time.Millisecond)
		set(t, &searched, func(string) { time.Sleep(60 * time.Millisecond) })
		if m := search(); m.TruncatedBy != "deadline" || len(m.Matches) >= 8 {
			t.Errorf("deadline: %+v", m)
		}
	}()
}

// TestFSByteBudgetBoundary: files that sum to exactly the budget are all
// searched; one byte over stops at the budget, never across it.
func TestFSByteBudgetBoundary(t *testing.T) {
	dir, r := repo(t, Guard{})
	write(t, filepath.Join(dir, "a"), "x\n12")
	write(t, filepath.Join(dir, "b"), "x\n1234")
	git(t, dir, "add", ".")
	set(t, &maxSearchBytes, 10)
	if m, err := r.Search(context.Background(), ".", "x", 0, 0); err != nil || m.TruncatedBy != "" || len(m.Matches) != 2 {
		t.Fatalf("at the budget: %+v, %v", m, err)
	}
	write(t, filepath.Join(dir, "c"), "x")
	git(t, dir, "add", "c")
	if m, err := r.Search(context.Background(), ".", "x", 0, 0); err != nil || m.TruncatedBy != "bytes" || len(m.Matches) != 2 {
		t.Fatalf("one byte over: %+v, %v", m, err)
	}
}

// TestFSSearchMemoryCap: a listing over its memory cap is killed and
// answers truncated by memory.
func TestFSSearchMemoryCap(t *testing.T) {
	if !untracked {
		t.Skip("no memory bound here")
	}
	dir, r := repo(t, Guard{})
	write(t, filepath.Join(dir, "a"), "x")
	set(t, &listingMemory, 1<<20)
	m, err := r.Search(context.Background(), ".", "x", 0, 0)
	if err != nil || m.TruncatedBy != "memory" {
		t.Fatalf("Search = %+v, %v; want truncated by memory", m, err)
	}
}

// TestFSCancelLargeListing: the client leaves part way; the search answers
// its context's error, git is gone, no handle is left open, and the next
// search answers ok.
func TestFSCancelLargeListing(t *testing.T) {
	if runtime.GOOS != "linux" {
		// why: off Linux the listing has tracked files only, so these untracked ones never reach the cancel.
		t.Skip("fsSearchContent is served on Linux only")
	}
	dir, r := repo(t, Guard{})
	for i := range 200 {
		write(t, filepath.Join(dir, "d", "f"+strings.Repeat("0", 3)+string(rune('a'+i%26))+string(rune('a'+i/26))), "x\n")
	}
	before := fds(t)
	var stop context.CancelFunc
	n := 0
	set(t, &searched, func(string) {
		if n++; n == 5 {
			stop()
		}
	})
	for range 20 {
		n = 0
		ctx, cancel := context.WithCancel(context.Background())
		stop = cancel
		_, err := r.Search(ctx, ".", "x", 0, 0)
		cancel()
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Search after cancel = %v, want canceled", err)
		}
	}
	searched = nil
	if after := fds(t); after > before {
		t.Fatalf("%d handles open after, %d before", after, before)
	}
	if m, err := r.Search(context.Background(), ".", "x", 1, 0); err != nil || len(m.Matches) != 1 {
		t.Fatalf("the next search = %+v, %v", m, err)
	}
}

func fds(t *testing.T) int {
	if runtime.GOOS != "linux" {
		return 0
	}
	es, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	return len(es)
}

// TestFSGitDirRedirect: .git made a gitfile to another repo answers
// refused; a core.worktree naming another tree has no effect; no other
// tree's name is in a reply or an error.
func TestFSGitDirRedirect(t *testing.T) {
	dir, r := repo(t, Guard{})
	write(t, filepath.Join(dir, "mine.txt"), "needle\n")
	git(t, dir, "add", ".")
	other := t.TempDir()
	git(t, other, "init", "-q")
	write(t, filepath.Join(other, "theirs-secret.txt"), "needle\n")
	git(t, other, "add", ".")

	git(t, dir, "config", "core.worktree", other)
	m, err := r.Search(context.Background(), ".", "needle", 0, 0)
	if err != nil || !slices.Equal(paths(m), []string{"mine.txt"}) {
		t.Fatalf("with core.worktree: %v, %v", paths(m), err)
	}
	git(t, dir, "config", "--unset", "core.worktree")

	os.Rename(filepath.Join(dir, ".git"), filepath.Join(dir, ".git-away"))
	t.Cleanup(func() {
		os.Remove(filepath.Join(dir, ".git"))
		os.Rename(filepath.Join(dir, ".git-away"), filepath.Join(dir, ".git"))
	})
	write(t, filepath.Join(dir, ".git"), "gitdir: "+filepath.Join(other, ".git")+"\n")
	m, err = r.Search(context.Background(), ".", "needle", 0, 0)
	if codeOf(err) != "refused" || strings.Contains(errString(err), "theirs") || len(m.Matches) != 0 {
		t.Fatalf("with a gitfile to another repo: %+v, %v; want refused", m, err)
	}
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func TestNextNameSkipsLongNames(t *testing.T) {
	in := "a\x00" + strings.Repeat("b", maxPath+10) + "\x00c\x00"
	br := bufio.NewReaderSize(strings.NewReader(in), 16)
	var got []string
	for {
		n, err := nextName(br)
		if err != nil {
			break
		}
		got = append(got, n)
	}
	if !slices.Equal(got, []string{"a", "", "c"}) {
		t.Fatalf("names %q", got)
	}
}

// TestFSSearchGitErrorHidden: git's diagnostics, which can name files of
// another tree, never reach the reply.
func TestFSSearchGitErrorHidden(t *testing.T) {
	dir, r := repo(t, Guard{})
	write(t, filepath.Join(dir, "a"), "x")
	git(t, dir, "add", "a")
	if err := os.WriteFile(filepath.Join(dir, ".git", "index"), []byte("DIRC garbage, not an index"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := r.Search(context.Background(), "", "x", 0, 0)
	if Code(err) != "provider" || strings.Contains(err.Error(), "index") || strings.Contains(err.Error(), "signature") {
		t.Fatalf("Search over a broken index = %v (%s); want provider, without git's text", err, Code(err))
	}
}
