package gitstat

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The tests of exportHandoff (docs/designs/eng-3894/handoff.md). Each
// builds a real repo in a temp folder and checks the export against what
// git itself does with the same files.

// exportRepo is a repo with one commit holding files, its global config
// isolated, and p's probes for programs that must never run.
func exportRepo(t *testing.T, files map[string]string) (*probes, string) {
	t.Helper()
	p := newProbes(t)
	dir := pinRepo(t, p, "")
	for name, body := range files {
		put(t, dir, name, body)
	}
	if len(files) > 0 {
		mustPlain(t, dir, "add", "-A")
		mustPlain(t, dir, "commit", "-q", "-m", "files")
	}
	return p, dir
}

func put(t *testing.T, dir, name, body string) {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// gitIn runs git in dir as a person would, with env added and stdin fed.
func gitIn(t *testing.T, dir string, env []string, stdin []byte, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdin = bytes.NewReader(stdin)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, stderr.String())
	}
	return strings.TrimSpace(string(out))
}

func export(t *testing.T, dir string, limit int) (Handoff, error) {
	t.Helper()
	top, r := pinnedRepo(t, dir)
	return ExportHandoff(context.Background(), top, r, limit)
}

func mustExport(t *testing.T, dir string) Handoff {
	t.Helper()
	h, err := export(t, dir, 8<<20)
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	return h
}

// addAllTree is the tree git add -A gives for dir, built in an index of
// its own so the repo is left as it was.
func addAllTree(t *testing.T, dir string) string {
	t.Helper()
	// why: an index read from HEAD holds no stat data, so git hashes every file; a copy of the real one would keep a racily clean entry's old blob.
	env := []string{"GIT_INDEX_FILE=" + filepath.Join(t.TempDir(), "index")}
	gitIn(t, dir, env, nil, "read-tree", "HEAD")
	gitIn(t, dir, env, nil, "add", "-A")
	return gitIn(t, dir, env, nil, "write-tree")
}

// appliedTree is the tree h's patch gives applied on h.Head, in an index
// of its own.
func appliedTree(t *testing.T, dir string, h Handoff) string {
	t.Helper()
	env := []string{"GIT_INDEX_FILE=" + filepath.Join(t.TempDir(), "index")}
	gitIn(t, dir, env, nil, "read-tree", h.Head)
	if len(h.Patch) > 0 {
		gitIn(t, dir, env, h.Patch, "apply", "--cached", "--binary")
	}
	return gitIn(t, dir, env, nil, "write-tree")
}

func sameAsAddAll(t *testing.T, dir string) Handoff {
	t.Helper()
	h := mustExport(t, dir)
	if got, want := appliedTree(t, dir, h), addAllTree(t, dir); got != want {
		t.Fatalf("the patch gives tree %s, git add -A gives %s\n%s\n---\n%s", got, want, gitIn(t, dir, nil, nil, "ls-tree", "-r", got), gitIn(t, dir, nil, nil, "ls-tree", "-r", want))
	}
	return h
}

// TestExportFixtureKinds: a changed file, a binary file, an executable, a
// symlink, a new file in a new folder, a deleted file and a gitlink; the
// patch applied on the commit gives the tree git add -A gives, ignored
// files stay behind, and the submodule is listed.
func TestExportFixtureKinds(t *testing.T) {
	_, dir := exportRepo(t, map[string]string{"a.txt": "one\n", "gone.txt": "bye\n", ".gitignore": "*.log\n"})
	head := gitIn(t, dir, nil, nil, "rev-parse", "HEAD")
	gitIn(t, dir, nil, nil, "update-index", "--add", "--cacheinfo", "160000,"+head+",sub")
	mustPlain(t, dir, "commit", "-q", "-m", "gitlink")
	os.Mkdir(filepath.Join(dir, "sub"), 0o755) // a submodule not checked out, as git leaves it
	put(t, dir, "a.txt", "one\ntwo\n")
	put(t, dir, "bin.dat", "\x00\x01\x02binary\x00")
	put(t, dir, "run.sh", "#!/bin/sh\n")
	os.Chmod(filepath.Join(dir, "run.sh"), 0o755)
	os.Symlink("a.txt", filepath.Join(dir, "link"))
	put(t, dir, "new/deep/file.txt", "new\n")
	put(t, dir, "debug.log", "ignored\n")
	os.Remove(filepath.Join(dir, "gone.txt"))
	h := sameAsAddAll(t, dir)
	if bytes.Contains(h.Patch, []byte("debug.log")) {
		t.Errorf("an ignored file is in the patch")
	}
	if !slices.Equal(h.Submodules, []string{"sub"}) {
		t.Errorf("submodules = %v, want [sub]", h.Submodules)
	}
	if h.Format != 1 || h.ObjectFormat != "sha1" || h.Capture != "per-file" {
		t.Errorf("format %d %q capture %q, want 1 sha1 per-file", h.Format, h.ObjectFormat, h.Capture)
	}
}

// TestExportFormatField: format and objectFormat are set, sha256 repos
// included.
func TestExportFormatField(t *testing.T) {
	p := newProbes(t)
	isolate(t, p.dir, "")
	dir := filepath.Join(p.dir, "repo256")
	os.Mkdir(dir, 0o755)
	mustPlain(t, dir, "init", "-q", "--object-format=sha256")
	put(t, dir, "a.txt", "one\n")
	mustPlain(t, dir, "add", "-A")
	mustPlain(t, dir, "commit", "-q", "-m", "a")
	put(t, dir, "a.txt", "two\n")
	put(t, dir, "b.txt", "new\n")
	h := sameAsAddAll(t, dir)
	if h.Format != 1 || h.ObjectFormat != "sha256" || len(h.Head) != 64 {
		t.Fatalf("format %d %q head %q, want 1 sha256 and a 64-digit head", h.Format, h.ObjectFormat, h.Head)
	}
}

// TestExportEOLMatchesGitAdd: pitwall's end-of-line conversion gives the
// blob git add gives, for every rule convert.c applies on the way in.
func TestExportEOLMatchesGitAdd(t *testing.T) {
	crlf := "one\r\ntwo\r\n"
	for _, c := range []struct {
		name, autocrlf, attrs, head, work string
	}{
		{"autocrlf true", "true", "", "one\n", crlf},
		{"autocrlf input", "input", "", "one\n", crlf},
		{"autocrlf false", "false", "", "one\n", crlf},
		{"text=auto", "false", "* text=auto\n", "one\n", crlf},
		{"text", "false", "* text\n", "one\n", crlf},
		{"eol=crlf", "false", "* eol=crlf\n", "one\n", crlf},
		{"eol=lf", "false", "* eol=lf\n", "one\n", crlf},
		{"text eol=crlf", "false", "* text eol=crlf\n", "one\n", crlf},
		{"-text", "true", "* -text\n", "one\n", crlf},
		{"crlf legacy", "false", "* crlf\n", "one\n", crlf},
		{"binary with CR", "true", "", "one\n", "a\r\nb\x00\r\n"},
		{"lone CR", "true", "", "one\n", "a\rb\r\n"},
		{"HEAD holds CR", "true", "", "x\r\ny\r\n", crlf + "three\r\n"},
		{"HEAD holds CR, text", "false", "* text\n", "x\r\ny\r\n", crlf + "three\r\n"},
		{"many nonprintables", "true", "", "one\n", "\x01\x02\x03\x04\x05\x06\x07a\r\n"},
		{"ends with ^Z", "true", "", "one\n", "a\r\n\x1a"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, dir := exportRepo(t, nil)
			mustPlain(t, dir, "config", "core.autocrlf", "false")
			put(t, dir, "f.txt", c.head)
			mustPlain(t, dir, "add", "-A")
			mustPlain(t, dir, "commit", "-q", "-m", "f")
			mustPlain(t, dir, "config", "core.autocrlf", c.autocrlf)
			if c.attrs != "" {
				put(t, dir, ".git/info/attributes", c.attrs)
			}
			put(t, dir, "f.txt", c.work)
			put(t, dir, "new.txt", c.work)
			sameAsAddAll(t, dir)
		})
	}
}

// TestExportRefusesConversions: a changed path whose attributes ask for a
// filter, ident or a working-tree encoding answers unsupported with the
// path, and no program runs.
func TestExportRefusesConversions(t *testing.T) {
	for _, attr := range []string{"filter=lfs", "ident", "working-tree-encoding=UTF-16"} {
		t.Run(attr, func(t *testing.T) {
			p, dir := exportRepo(t, map[string]string{"a.txt": "one\n"})
			mustPlain(t, dir, "config", "filter.lfs.clean", p.script("clean"))
			put(t, dir, ".git/info/attributes", "a.txt "+attr+"\n")
			put(t, dir, "a.txt", "two\n")
			_, err := export(t, dir, 8<<20)
			if codeOf(err) != "unsupported" || !strings.Contains(err.Error(), "a.txt") {
				t.Fatalf("export = %v, want unsupported naming a.txt", err)
			}
			if ran := p.ran(); len(ran) > 0 {
				t.Fatalf("ran %v", ran)
			}
		})
	}
}

// TestExportFilterAddedAfterCheck: a clean filter added to the repo's
// config and attributes once the attributes were read never runs, and
// the patch has the raw bytes.
func TestExportFilterAddedAfterCheck(t *testing.T) {
	p, dir := exportRepo(t, map[string]string{"a.txt": "one\n"})
	put(t, dir, "a.txt", "secret plain text\n")
	exportStep = func(step, _ string) {
		if step == "attributes" {
			mustPlain(t, dir, "config", "filter.x.clean", p.script("clean"))
			mustPlain(t, dir, "config", "filter.x.process", p.script("process"))
			put(t, dir, ".git/info/attributes", "* filter=x\n")
		}
	}
	t.Cleanup(func() { exportStep = nil })
	h := mustExport(t, dir)
	if ran := p.ran(); len(ran) > 0 {
		t.Fatalf("ran %v", ran)
	}
	if !bytes.Contains(h.Patch, []byte("+secret plain text")) {
		t.Fatalf("the patch lacks the raw bytes:\n%s", h.Patch)
	}
}

// TestExportModes: with core.filemode false, a tracked file keeps HEAD's
// mode and a new one is 100644; with true, the executable bit is read.
func TestExportModes(t *testing.T) {
	_, dir := exportRepo(t, map[string]string{"a.sh": "x\n"})
	os.Chmod(filepath.Join(dir, "a.sh"), 0o755)
	put(t, dir, "b.sh", "y\n")
	os.Chmod(filepath.Join(dir, "b.sh"), 0o755)
	if h := sameAsAddAll(t, dir); !bytes.Contains(h.Patch, []byte("new mode 100755")) {
		t.Errorf("filemode true: no mode change in\n%s", h.Patch)
	}
	mustPlain(t, dir, "config", "core.filemode", "false")
	h := sameAsAddAll(t, dir)
	if bytes.Contains(h.Patch, []byte("100755")) {
		t.Errorf("filemode false: an executable bit in\n%s", h.Patch)
	}
}

// TestExportSymlinksOff: with core.symlinks false, a regular file where
// HEAD has a symlink is read as the link's target and keeps mode 120000.
func TestExportSymlinksOff(t *testing.T) {
	_, dir := exportRepo(t, map[string]string{"a.txt": "one\n"})
	os.Symlink("a.txt", filepath.Join(dir, "link"))
	mustPlain(t, dir, "add", "-A")
	mustPlain(t, dir, "commit", "-q", "-m", "link")
	mustPlain(t, dir, "config", "core.symlinks", "false")
	os.Remove(filepath.Join(dir, "link"))
	put(t, dir, "link", "b.txt")
	h := sameAsAddAll(t, dir)
	if bytes.Contains(h.Patch, []byte("100644")) || !bytes.Contains(h.Patch, []byte("+b.txt")) {
		t.Fatalf("the link file did not stay a link:\n%s", h.Patch)
	}
}

// TestExportGitDirRedirect: a .git turned into a gitfile to another repo
// is refused before any git runs; a core.worktree naming another tree has
// no effect, so nothing of the other tree is sent.
func TestExportGitDirRedirect(t *testing.T) {
	_, dir := exportRepo(t, map[string]string{"a.txt": "one\n"})
	other := filepath.Join(filepath.Dir(dir), "other")
	os.Mkdir(other, 0o755)
	mustPlain(t, other, "init", "-q")
	put(t, other, "theirs.txt", "not yours\n")
	mustPlain(t, other, "add", "-A")
	mustPlain(t, other, "commit", "-q", "-m", "other")

	mustPlain(t, dir, "config", "core.worktree", other)
	put(t, dir, "a.txt", "two\n")
	h := mustExport(t, dir)
	if bytes.Contains(h.Patch, []byte("theirs")) || !bytes.Contains(h.Patch, []byte("+two")) {
		t.Fatalf("core.worktree changed what was read:\n%s", h.Patch)
	}
	mustPlain(t, dir, "config", "--unset", "core.worktree")

	top, r := pinnedRepo(t, dir)
	os.Rename(filepath.Join(dir, ".git"), filepath.Join(dir, "git-away"))
	put(t, dir, ".git", "gitdir: "+filepath.Join(other, ".git")+"\n")
	h, err := ExportHandoff(context.Background(), top, r, 8<<20)
	if codeOf(err) != "refused" || bytes.Contains(h.Patch, []byte("theirs")) {
		t.Fatalf("export through a planted gitfile = %v, want refused", err)
	}
}

// TestExportFileSwappedForSymlink: a file that becomes a symlink to a
// secret between pitwall's check and its open is never followed.
func TestExportFileSwappedForSymlink(t *testing.T) {
	_, dir := exportRepo(t, map[string]string{"a.txt": "one\n"})
	secret := filepath.Join(t.TempDir(), "id_ed25519")
	os.WriteFile(secret, []byte("PRIVATE KEY BYTES"), 0o600)
	put(t, dir, "new.txt", "harmless\n")
	exportStep = func(step, name string) {
		if step == "open" && name == "new.txt" {
			os.Remove(filepath.Join(dir, "new.txt"))
			os.Symlink(secret, filepath.Join(dir, "new.txt"))
		}
	}
	t.Cleanup(func() { exportStep = nil })
	h, err := export(t, dir, 8<<20)
	if bytes.Contains(h.Patch, []byte("PRIVATE KEY")) {
		t.Fatal("the secret's bytes are in the patch")
	}
	if codeOf(err) != "conflict" {
		t.Fatalf("export = %v, want conflict", err)
	}
}

// TestExportHardLinkRefused: a changed file with a second link, which an
// agent could make to a file it may not read, is refused (README A6).
func TestExportHardLinkRefused(t *testing.T) {
	_, dir := exportRepo(t, map[string]string{"a.txt": "one\n"})
	secret := filepath.Join(filepath.Dir(dir), "secret")
	os.WriteFile(secret, []byte("PRIVATE"), 0o600)
	if err := os.Link(secret, filepath.Join(dir, "leak")); err != nil {
		t.Skip("no hard links here:", err)
	}
	h, err := export(t, dir, 8<<20)
	if codeOf(err) != "refused" || !strings.Contains(err.Error(), "leak") || bytes.Contains(h.Patch, []byte("PRIVATE")) {
		t.Fatalf("export = %v, want refused naming leak", err)
	}
}

// TestExportBasis: the bundle starts at the merge base with the upstream,
// else the default branch; with neither, the whole history, and over the
// limit that says to push the branch first.
func TestExportBasis(t *testing.T) {
	_, origin := exportRepo(t, map[string]string{"a.txt": "one\n"})
	clone := filepath.Join(filepath.Dir(origin), "clone")
	mustPlain(t, filepath.Dir(origin), "clone", "-q", origin, clone)
	base := gitIn(t, clone, nil, nil, "rev-parse", "HEAD")
	mustPlain(t, clone, "switch", "-q", "-c", "feature", "--track", "origin/main")
	put(t, clone, "b.txt", "b\n")
	mustPlain(t, clone, "add", "-A")
	mustPlain(t, clone, "commit", "-q", "-m", "b")
	h := mustExport(t, clone)
	if h.Base != base || h.Branch != "feature" || len(h.Bundle) == 0 {
		t.Fatalf("upstream: base %s branch %q bundle %d, want %s feature and a bundle", h.Base, h.Branch, len(h.Bundle), base)
	}
	heads := gitIn(t, clone, nil, h.Bundle, "bundle", "list-heads", "/dev/stdin")
	if !strings.Contains(heads, h.Head) {
		t.Fatalf("the bundle's heads %q lack %s", heads, h.Head)
	}

	mustPlain(t, clone, "branch", "--unset-upstream")
	if h := mustExport(t, clone); h.Base != base {
		t.Fatalf("default branch: base %s, want %s", h.Base, base)
	}

	// why: the receiving side can fetch only what a remote has, so a local main or a local upstream is no base.
	_, local := exportRepo(t, map[string]string{"a.txt": "one\n"})
	mustPlain(t, local, "switch", "-q", "-c", "feature")
	mustPlain(t, local, "branch", "--set-upstream-to=main")
	if h := mustExport(t, local); h.Base != "" || len(h.Bundle) == 0 {
		t.Fatalf("local-only main: base %q bundle %d, want no base and the whole history", h.Base, len(h.Bundle))
	}

	_, lone := exportRepo(t, map[string]string{"a.txt": strings.Repeat("x", 4096)})
	mustPlain(t, lone, "branch", "-m", "dev")
	h, err := export(t, lone, 8<<20)
	if err != nil || h.Base != "" || len(h.Bundle) == 0 {
		t.Fatalf("no base: %v base %q bundle %d, want the whole history", err, h.Base, len(h.Bundle))
	}
	if _, err := export(t, lone, 100); !errors.Is(err, ErrHandoffSize) || !strings.Contains(err.Error(), "push the branch first") {
		t.Fatalf("no base over the limit = %v, want ErrHandoffSize saying push the branch first", err)
	}
}

// TestExportSizeBoundary: exactly the limit is sent; one byte less of
// room is ErrHandoffSize. Untracked bytes count as they are read.
func TestExportSizeBoundary(t *testing.T) {
	_, dir := exportRepo(t, map[string]string{"a.txt": "one\n"})
	put(t, dir, "a.txt", "two\n")
	put(t, dir, "b.txt", "three\n")
	h := mustExport(t, dir)
	n := len(h.Bundle) + len(h.Patch)
	if _, err := export(t, dir, n); err != nil {
		t.Fatalf("exactly the limit (%d): %v", n, err)
	}
	if _, err := export(t, dir, n-1); !errors.Is(err, ErrHandoffSize) {
		t.Fatalf("one byte over: %v, want ErrHandoffSize", err)
	}
	put(t, dir, "huge.bin", strings.Repeat("z", 1<<20))
	if _, err := export(t, dir, 64<<10); !errors.Is(err, ErrHandoffSize) {
		t.Fatalf("a huge untracked file: %v, want ErrHandoffSize", err)
	}
}

// TestExportCapCopy: io.Copy into the capped writer cannot go past it.
func TestExportCapCopy(t *testing.T) {
	w := &capped{limit: 10}
	_, err := io.Copy(w, strings.NewReader(strings.Repeat("a", 100)))
	if !errors.Is(err, ErrHandoffSize) || len(w.buf) > 10 {
		t.Fatalf("io.Copy: %v with %d bytes, want ErrHandoffSize within 10", err, len(w.buf))
	}
	w = &capped{limit: 3}
	if _, err := w.Write([]byte("abc")); err != nil {
		t.Fatalf("exactly the limit: %v", err)
	}
}

// TestExportStates: an empty repo is invalid; a merge, a rebase or a
// cherry-pick in progress, and unmerged entries, are unsupported; a
// shallow repo with no base says to push; a sparse checkout's missing
// files are not deletions.
func TestExportStates(t *testing.T) {
	p := newProbes(t)
	isolate(t, p.dir, "")
	empty := filepath.Join(p.dir, "empty")
	os.Mkdir(empty, 0o755)
	mustPlain(t, empty, "init", "-q")
	if _, err := export(t, empty, 8<<20); codeOf(err) != "invalid" || !strings.Contains(err.Error(), "no commits") {
		t.Errorf("empty repo: %v, want invalid", err)
	}

	for _, state := range []string{"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "BISECT_LOG", "rebase-merge/", "rebase-apply/"} {
		_, dir := exportRepo(t, map[string]string{"a.txt": "one\n"})
		head := gitIn(t, dir, nil, nil, "rev-parse", "HEAD")
		if name, ok := strings.CutSuffix(state, "/"); ok {
			os.Mkdir(filepath.Join(dir, ".git", name), 0o755)
		} else {
			put(t, dir, ".git/"+state, head+"\n")
		}
		if _, err := export(t, dir, 8<<20); codeOf(err) != "unsupported" || !strings.Contains(err.Error(), "first") {
			t.Errorf("%s: %v, want unsupported", state, err)
		}
	}

	_, dir := exportRepo(t, map[string]string{"a.txt": "one\n"})
	mustPlain(t, dir, "switch", "-q", "-c", "side")
	put(t, dir, "a.txt", "side\n")
	mustPlain(t, dir, "commit", "-q", "-am", "side")
	mustPlain(t, dir, "switch", "-q", "main")
	put(t, dir, "a.txt", "main\n")
	mustPlain(t, dir, "commit", "-q", "-am", "main")
	plain(t, dir, nil, "merge", "side")
	os.Remove(filepath.Join(dir, ".git", "MERGE_HEAD"))
	if _, err := export(t, dir, 8<<20); codeOf(err) != "unsupported" {
		t.Errorf("unmerged entries: %v, want unsupported", err)
	}

	_, sparse := exportRepo(t, map[string]string{"a.txt": "one\n", "b.txt": "two\n"})
	mustPlain(t, sparse, "update-index", "--skip-worktree", "b.txt")
	os.Remove(filepath.Join(sparse, "b.txt"))
	if h := mustExport(t, sparse); len(h.Patch) != 0 {
		t.Errorf("sparse: a skip-worktree file became a change:\n%s", h.Patch)
	}

	_, origin := exportRepo(t, map[string]string{"a.txt": "one\n"})
	put(t, origin, "a.txt", "two\n")
	mustPlain(t, origin, "commit", "-q", "-am", "two")
	shallow := filepath.Join(filepath.Dir(origin), "shallow")
	mustPlain(t, filepath.Dir(origin), "clone", "-q", "--depth=1", "file://"+origin, shallow)
	mustPlain(t, shallow, "remote", "remove", "origin")
	mustPlain(t, shallow, "branch", "-m", "dev")
	if _, err := export(t, shallow, 8<<20); codeOf(err) != "unsupported" || !strings.Contains(err.Error(), "shallow") {
		t.Errorf("shallow with no base: %v, want unsupported", err)
	}
}

// TestExportIndexNotByPath: .git/index swapped for a symlink to a large
// file, then a FIFO, before the export or during it: the export answers
// as for an index at HEAD, never follows the link and never blocks.
func TestExportIndexNotByPath(t *testing.T) {
	_, dir := exportRepo(t, map[string]string{"a.txt": "one\n"})
	put(t, dir, "a.txt", "two\n")
	idx := filepath.Join(dir, ".git", "index")
	big := filepath.Join(t.TempDir(), "big")
	os.WriteFile(big, bytes.Repeat([]byte("x"), 1<<20), 0o600)
	unaffected := func(what string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		top, r := pinnedRepo(t, dir)
		h, err := ExportHandoff(ctx, top, r, 8<<20)
		if err != nil || !bytes.Contains(h.Patch, []byte("+two")) || bytes.Contains(h.Patch, []byte("xxxx")) {
			t.Fatalf("%s: %v, patch:\n%s", what, err, h.Patch)
		}
	}
	os.Remove(idx)
	os.Symlink(big, idx)
	unaffected("a symlinked index")
	os.Remove(idx)
	if err := mkfifo(idx); err != nil {
		t.Skip("no FIFOs here")
	}
	unaffected("a FIFO index")
	os.Remove(idx)
	mustPlain(t, dir, "read-tree", "HEAD")
	exportStep = func(step, _ string) {
		if step == "bundle" {
			os.Remove(idx)
			mkfifo(idx)
		}
	}
	t.Cleanup(func() { exportStep = nil })
	unaffected("a FIFO swapped in during the export")
}

// TestExportTornFile: a file rewritten during its read is read again;
// rewritten every time, the export answers conflict with its path.
func TestExportTornFile(t *testing.T) {
	_, dir := exportRepo(t, map[string]string{"a.txt": "one\n"})
	put(t, dir, "a.txt", "two\n")
	writes := 0
	exportStep = func(step, name string) {
		if step == "read" && name == "a.txt" && writes < 1 {
			writes++
			put(t, dir, "a.txt", "three, longer\n")
		}
	}
	t.Cleanup(func() { exportStep = nil })
	if h := mustExport(t, dir); !bytes.Contains(h.Patch, []byte("+three, longer")) {
		t.Fatalf("a torn read was sent:\n%s", h.Patch)
	}
	exportStep = func(step, name string) {
		if step == "read" && name == "a.txt" {
			writes++
			put(t, dir, "a.txt", strings.Repeat("w", writes))
		}
	}
	if _, err := export(t, dir, 8<<20); codeOf(err) != "conflict" || !strings.Contains(err.Error(), "a.txt") {
		t.Fatalf("rewritten every read: %v, want conflict naming a.txt", err)
	}
}

// TestExportHeadMoved: a commit landing during the export answers
// conflict.
func TestExportHeadMoved(t *testing.T) {
	_, dir := exportRepo(t, map[string]string{"a.txt": "one\n"})
	put(t, dir, "a.txt", "two\n")
	exportStep = func(step, _ string) {
		if step == "attributes" {
			mustPlain(t, dir, "commit", "-q", "--allow-empty", "-m", "moved")
		}
	}
	t.Cleanup(func() { exportStep = nil })
	if _, err := export(t, dir, 8<<20); codeOf(err) != "conflict" || !strings.Contains(err.Error(), "HEAD moved") {
		t.Fatalf("export = %v, want conflict: HEAD moved", err)
	}
}

// TestExportBundleIsHead: HEAD moved during bundle create and moved back
// before the last check answers conflict, never a bundle of another
// commit than head.
func TestExportBundleIsHead(t *testing.T) {
	_, dir := exportRepo(t, map[string]string{"a.txt": "one\n"})
	put(t, dir, "a.txt", "two\n")
	head := gitIn(t, dir, nil, nil, "rev-parse", "HEAD")
	exportStep = func(step, _ string) {
		switch step {
		case "bundle":
			mustPlain(t, dir, "commit", "-q", "--allow-empty", "-m", "moved")
		case "attributes":
			mustPlain(t, dir, "update-ref", "HEAD", head)
		}
	}
	t.Cleanup(func() { exportStep = nil })
	if h, err := export(t, dir, 8<<20); codeOf(err) != "conflict" || !strings.Contains(err.Error(), "HEAD moved") {
		t.Fatalf("export = %v (head %s, bundle heads %q), want conflict: HEAD moved", err, h.Head, h.Bundle)
	}
}

// TestExportWritesNoRepoObjects: the blobs and tree the export writes go
// to a private object folder, so a .git/objects swapped for a link to
// another folder during the export receives none of them.
func TestExportWritesNoRepoObjects(t *testing.T) {
	_, dir := exportRepo(t, map[string]string{"a.txt": "one\n"})
	put(t, dir, "a.txt", "two\n")
	put(t, dir, "new.txt", "brand new\n")
	objs := filepath.Join(dir, ".git", "objects")
	elsewhere := filepath.Join(t.TempDir(), "objects")
	list := func() []string {
		var names []string
		filepath.WalkDir(elsewhere, func(p string, _ os.DirEntry, _ error) error { names = append(names, p); return nil })
		return names
	}
	var before []string
	exportStep = func(step, _ string) {
		if step == "attributes" {
			if err := os.Rename(objs, elsewhere); err != nil {
				t.Error(err)
			}
			os.Symlink(elsewhere, objs)
			before = list()
		}
	}
	t.Cleanup(func() { exportStep = nil })
	h := mustExport(t, dir)
	if after := list(); !slices.Equal(after, before) {
		t.Fatalf("the export wrote through the redirected objects folder: %v", slices.DeleteFunc(after, func(n string) bool { return slices.Contains(before, n) }))
	}
	if !bytes.Contains(h.Patch, []byte("+brand new")) {
		t.Fatalf("patch:\n%s", h.Patch)
	}
}

// TestExportStagedSubmoduleRemoval: a gitlink removed from the index keeps
// HEAD's entry, as every gitlink does, and stays listed.
func TestExportStagedSubmoduleRemoval(t *testing.T) {
	_, dir := exportRepo(t, map[string]string{"a.txt": "one\n"})
	head := gitIn(t, dir, nil, nil, "rev-parse", "HEAD")
	gitIn(t, dir, nil, nil, "update-index", "--add", "--cacheinfo", "160000,"+head+",sub")
	mustPlain(t, dir, "commit", "-q", "-m", "gitlink")
	mustPlain(t, dir, "rm", "-q", "--cached", "sub")
	put(t, dir, "a.txt", "two\n")
	h := mustExport(t, dir)
	if bytes.Contains(h.Patch, []byte("sub")) || !slices.Equal(h.Submodules, []string{"sub"}) {
		t.Fatalf("submodules %v, patch:\n%s", h.Submodules, h.Patch)
	}
}

// TestExportModeFromOpenedFile: the executable bit is the opened file's,
// so a file swapped between the look and the open is sent with its own
// mode, never the old file's mode with the new bytes.
func TestExportModeFromOpenedFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no executable bit")
	}
	_, dir := exportRepo(t, map[string]string{"run.sh": "old\n"})
	put(t, dir, "run.sh", "edited\n")
	exportStep = func(step, name string) {
		if step == "open" && name == "run.sh" {
			os.Remove(filepath.Join(dir, "run.sh"))
			os.WriteFile(filepath.Join(dir, "run.sh"), []byte("#!/bin/sh\n"), 0o755)
		}
	}
	t.Cleanup(func() { exportStep = nil })
	h := mustExport(t, dir)
	if !bytes.Contains(h.Patch, []byte("new mode 100755")) || !bytes.Contains(h.Patch, []byte("+#!/bin/sh")) {
		t.Fatalf("patch:\n%s", h.Patch)
	}
}

// TestExportRoundTrip: a fixed fixture gives one tree, checked in, so the
// macOS and Windows gating jobs can show they give the same. Only kinds
// every OS writes alike: no executable, no symlink.
func TestExportRoundTrip(t *testing.T) {
	_, dir := exportRepo(t, map[string]string{"a.txt": "one\n", "gone.txt": "bye\n", "keep/b.txt": "b\n"})
	put(t, dir, "a.txt", "one\ntwo\n")
	put(t, dir, "bin.dat", "\x00\x01\x02binary\x00")
	put(t, dir, "new/deep/file.txt", "new\n")
	os.Remove(filepath.Join(dir, "gone.txt"))
	const want = "61d4fafa79b829561dd196a0ea848b9d532b62b9"
	if got := appliedTree(t, dir, mustExport(t, dir)); got != want {
		t.Fatalf("tree %s, want %s", got, want)
	}
}

// TestExportDiffReadsNoWorkTree: the patch's old side is HEAD's blob,
// never the work tree's file read by path, which git's diff takes in its
// place when the index says the file is clean.
func TestExportDiffReadsNoWorkTree(t *testing.T) {
	_, dir := exportRepo(t, map[string]string{"a.txt": "one\n"})
	// why: the same size, inode and old mtime, with ctime not trusted, is what an edit within the index's second looks like to git.
	mustPlain(t, dir, "config", "core.trustctime", "false")
	old := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	a := filepath.Join(dir, "a.txt")
	os.Chtimes(a, old, old)
	mustPlain(t, dir, "update-index", "--refresh")
	put(t, dir, "a.txt", "two\n")
	os.Chtimes(a, old, old)
	if h := mustExport(t, dir); !bytes.Contains(h.Patch, []byte("-one")) || !bytes.Contains(h.Patch, []byte("+two")) {
		t.Fatalf("patch:\n%s", h.Patch)
	}
}

// TestExportLeavesCheckout: the index, HEAD, every ref and every file are
// byte for byte the same after an export, a refused one included, and
// the temp folder is gone.
func TestExportLeavesCheckout(t *testing.T) {
	_, dir := exportRepo(t, map[string]string{"a.txt": "one\n"})
	put(t, dir, "a.txt", "two\n")
	put(t, dir, "new.txt", "new\n")
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	state := func() string {
		var b strings.Builder
		for _, name := range []string{".git/index", ".git/HEAD", "a.txt", "new.txt"} {
			data, _ := os.ReadFile(filepath.Join(dir, name))
			b.Write(data)
		}
		b.WriteString(gitIn(t, dir, nil, nil, "for-each-ref"))
		b.WriteString(gitIn(t, dir, []string{"GIT_OPTIONAL_LOCKS=0"}, nil, "status", "--porcelain"))
		return b.String()
	}
	before := state()
	mustExport(t, dir)
	export(t, dir, 10)
	if after := state(); after != before {
		t.Fatalf("the checkout changed:\n%s\nwant\n%s", after, before)
	}
	if left, _ := os.ReadDir(tmp); len(left) > 0 {
		t.Fatalf("temp files left: %v", left)
	}
}

// TestExportCancel: a cancel at the bundle, during the reads or with the
// private index made ends the export with the
// context's error, git gone, temp files gone, handles closed.
func TestExportCancel(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("counts /proc/self/fd")
	}
	_, dir := exportRepo(t, map[string]string{"a.txt": "one\n"})
	put(t, dir, "a.txt", "two\n")
	put(t, dir, "sub/b.txt", "b\n")
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	top, r := pinnedRepo(t, dir)
	step := ""
	run := func() error {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		exportStep = func(s, _ string) {
			if s == step {
				cancel()
			}
		}
		defer func() { exportStep = nil }()
		_, err := ExportHandoff(ctx, top, r, 8<<20)
		return err
	}
	run()
	fds := func() int { e, _ := os.ReadDir("/proc/self/fd"); return len(e) }
	start := fds()
	// why: bundle is git's own run, read is a file's hashing, tree is after the private index is made.
	for _, step = range []string{"bundle", "read", "tree"} {
		for range 20 {
			if err := run(); !errors.Is(err, context.Canceled) {
				t.Fatalf("cancelled at %s: export = %v", step, err)
			}
		}
	}
	if got := fds(); got > start {
		t.Fatalf("%d handles open, %d before", got, start)
	}
	if left, _ := os.ReadDir(tmp); len(left) > 0 {
		t.Fatalf("temp files left: %v", left)
	}
}

// TestExportEmbeddedRepo: an untracked repo inside the work tree, which
// git lists as a folder, is left out and named in skipped; the rest is
// exported.
func TestExportEmbeddedRepo(t *testing.T) {
	_, dir := exportRepo(t, map[string]string{"a.txt": "one\n"})
	inner := filepath.Join(dir, "inner")
	os.Mkdir(inner, 0o755)
	mustPlain(t, inner, "init", "-q")
	put(t, dir, "inner/x.txt", "inner\n")
	put(t, dir, "a.txt", "two\n")
	h := mustExport(t, dir)
	if !slices.Contains(h.Skipped, "inner/") || bytes.Contains(h.Patch, []byte("inner")) || !bytes.Contains(h.Patch, []byte("+two")) {
		t.Fatalf("skipped %v, patch:\n%s", h.Skipped, h.Patch)
	}
}

// TestExportAlternatesRefused: a repo that borrows objects through
// objects/info/alternates, which git would read wherever a link there
// leads, is refused, and no line of the file reaches the answer.
func TestExportAlternatesRefused(t *testing.T) {
	_, dir := exportRepo(t, map[string]string{"a.txt": "one\n"})
	secret := filepath.Join(t.TempDir(), "secret")
	os.WriteFile(secret, []byte("SECRET-LINE\n"), 0o600)
	os.Symlink(secret, filepath.Join(dir, ".git", "objects", "info", "alternates"))
	_, err := export(t, dir, 8<<20)
	if codeOf(err) != "unsupported" || strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("export with alternates = %v, want unsupported", err)
	}
}

// TestExportHidesGitErrors: what git prints on a failure, which can quote
// files it read, never reaches the error the client gets.
func TestExportHidesGitErrors(t *testing.T) {
	_, dir := exportRepo(t, map[string]string{"a.txt": "one\n"})
	top, r := pinnedRepo(t, dir)
	x := &exporter{ctx: context.Background(), root: top, r: r}
	err := x.run(x.ctx, nil, nil, io.Discard, "rev-parse", "--verify", "SECRET-REF")
	if err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("a failing git = %v, want an error without its output", err)
	}
}

// TestExportListingBounded: git's listings are read up to a bound, past
// which the export answers tooLarge instead of growing without end.
func TestExportListingBounded(t *testing.T) {
	_, dir := exportRepo(t, map[string]string{"a.txt": "one\n"})
	for i := range 50 {
		put(t, dir, "many/"+strings.Repeat("n", 100)+strconv.Itoa(i), "")
	}
	old := maxListing
	maxListing = 1 << 10
	t.Cleanup(func() { maxListing = old })
	if _, err := export(t, dir, 8<<20); codeOf(err) != "tooLarge" {
		t.Fatalf("export past the listing bound = %v, want tooLarge", err)
	}
}
