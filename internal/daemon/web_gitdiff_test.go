package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/gitstat"
	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

func TestWebGitDiffReads(t *testing.T) {
	parallel(t)
	repo := gitRepo(t)
	write := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("file.txt", "before\ncontext\nafter\n")
	gitIn(t, repo, "add", ".")
	gitIn(t, repo, "commit", "-m", "base for diff reads")
	base := gitIn(t, repo, "rev-parse", "HEAD")
	gitIn(t, repo, "checkout", "-b", "feature")
	write("file.txt", "before\ncontext\ncommitted\n")
	gitIn(t, repo, "commit", "-am", "one commit")
	commit := gitIn(t, repo, "rev-parse", "HEAD")
	write("file.txt", "before\ncontext\nstaged\n")
	gitIn(t, repo, "add", "file.txt")
	write("file.txt", "before\ncontext\ncommitted\n")
	write("[new].txt", "untracked\n")
	write("n.txt", "would match a glob\n")
	write("image.png", "\x89PNG\r\n\x1a\n\x00")

	d := forkDaemon(t, &spyProvider{}, true)
	session := chatDo(t, d, proto.ChatNew{Dir: repo}).Chat
	c, welcome := dialWebHello(t, webOn(t, d), "aide", webToken)
	capabilities, _ := welcome["capabilities"].([]any)
	for _, command := range []string{"gitFiles", "gitDiff", "gitCommits", "gitFileContents"} {
		if !slices.Contains(capabilities, any(command)) {
			t.Errorf("missing capability %q in %v", command, welcome)
		}
	}
	call := func(typ string, args map[string]any) map[string]any {
		args["type"], args["sessionId"] = typ, session
		r := c.call(args)
		if r["ok"] != true && !(typ == "gitFileContents" && r["code"] == "invalid") {
			t.Fatalf("%s: %v", typ, r)
		}
		return r
	}
	r := call("gitFiles", map[string]any{"scope": "uncommitted"})
	if at(r, "data.gitFiles.staged.0.path") != "file.txt" || at(r, "data.gitFiles.unstaged.0.path") != "file.txt" ||
		at(r, "data.gitFiles.untracked.0.path") != "[new].txt" {
		t.Fatalf("gitFiles: %v", r)
	}
	r = call("gitDiff", map[string]any{"scope": "uncommitted", "paths": []string{"file.txt", "[new].txt"}, "contextLines": 0})
	if !strings.Contains(at(r, "data.gitDiff.stagedPatch").(string), "-committed\n+staged") ||
		!strings.Contains(at(r, "data.gitDiff.unstagedPatch").(string), "-staged\n+committed") ||
		at(r, "data.gitDiff.untracked.0.text") != "untracked\n" || at(r, "data.gitDiff.untracked.1") != nil {
		t.Errorf("gitDiff: %v", r)
	}
	r = call("gitDiff", map[string]any{"scope": "branch", "base": base, "paths": []string{"file.txt"}})
	if !strings.Contains(at(r, "data.gitDiff.patch").(string), "-after\n+committed") {
		t.Errorf("branch diff: %v", r)
	}
	r = call("gitCommits", map[string]any{"limit": 1})
	if at(r, "data.gitCommits.commits.0.sha") != commit || at(r, "data.gitCommits.truncated") != true {
		t.Errorf("gitCommits: %v", r)
	}
	r = call("gitDiff", map[string]any{"scope": "commit", "commit": commit})
	if !strings.Contains(at(r, "data.gitDiff.patch").(string), "-after\n+committed") || at(r, "data.gitDiff.untracked.0") != nil {
		t.Errorf("commit diff: %v", r)
	}
	r = call("gitFileContents", map[string]any{"path": "file.txt", "ref": base, "startLine": 2, "lineCount": 1})
	if at(r, "data.gitFileContents.text") != "context\n" || at(r, "data.gitFileContents.truncated") != true {
		t.Errorf("gitFileContents: %v", r)
	}
	r = call("gitFileContents", map[string]any{"path": "image.png"})
	if at(r, "data.gitFileContents.mimeType") != "image/png" || at(r, "data.gitFileContents.data") != "iVBORw0KGgoA" {
		t.Errorf("binary contents: %v", r)
	}
	for _, path := range []string{"../file.txt", ".git/config", "/etc/passwd"} {
		r = call("gitFileContents", map[string]any{"path": path})
		if r["code"] != "invalid" {
			t.Errorf("gitFileContents %q: %v", path, r)
		}
	}
}

func TestWebCheckpointRangeExcludesBetweenTurnChanges(t *testing.T) {
	parallel(t)
	repo := gitRepo(t)
	write := func(name, contents string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, name), []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("spaces.txt", "x y\n")
	gitIn(t, repo, "add", ".")
	gitIn(t, repo, "commit", "-m", "baseline")
	spy := &spyProvider{edit: func(n int) {
		if n == 1 {
			write("turn-one.txt", "first\n")
			write("spaces.txt", "x  y\n")
		} else {
			write("turn-two.txt", "second\n")
		}
	}}
	d := forkDaemon(t, spy, true)
	session := chatDo(t, d, proto.ChatNew{Dir: repo}).Chat
	chatTurns(t, d, session, nil, "one")
	gitIn(t, repo, "add", ".")
	gitIn(t, repo, "commit", "-m", "turn one")
	write("imported.txt", "from upstream\n")
	gitIn(t, repo, "add", ".")
	gitIn(t, repo, "commit", "-m", "imported between turns")
	chatTurns(t, d, session, nil, "two")
	one, two := chatTurnID(t, d, session, 0), chatTurnID(t, d, session, 1)
	c := dialWeb(t, webOn(t, d), "aide")
	r := c.call(map[string]any{"type": "checkpointDiff", "sessionId": session, "turnId": one, "ignoreWhitespace": true, "includeNumstat": true})
	if patch, _ := at(r, "data.patch").(string); !strings.Contains(patch, "turn-one.txt") ||
		strings.Contains(patch, "imported.txt") || strings.Contains(patch, "spaces.txt") || at(r, "data.numstat.0.path") != "turn-one.txt" {
		t.Errorf("single turn patch or numstat: %v", r)
	}
	r = c.call(map[string]any{"type": "checkpointDiff", "sessionId": session, "fromTurnId": one, "toTurnId": two})
	if patch, _ := at(r, "data.patch").(string); !strings.Contains(patch, "turn-two.txt") || !strings.Contains(patch, "turn-one.txt") {
		t.Errorf("range patch: %v", r)
	}
}

func TestWebGitDiffReviewErrors(t *testing.T) {
	parallel(t)
	repo := gitRepo(t)
	writeGitReadFile(t, repo, "tracked.txt", "before\n")
	gitIn(t, repo, "add", ".")
	gitIn(t, repo, "commit", "-m", "tracked file")
	writeGitReadFile(t, repo, "tracked.txt", strings.Repeat("x\n", 1<<20))
	d := forkDaemon(t, &spyProvider{}, true)
	session := chatDo(t, d, proto.ChatNew{Dir: repo}).Chat
	c := dialWeb(t, webOn(t, d), "aide")
	for _, tc := range []struct {
		args    map[string]any
		code    string
		message string
	}{
		{map[string]any{"type": "gitDiff", "scope": "branch", "base": "missing-base"}, "not-found", "missing-base"},
		{map[string]any{"type": "gitDiff", "scope": "commit", "commit": "012345abcdef"}, "not-found", "012345abcdef"},
		{map[string]any{"type": "gitFileContents", "path": "tracked.txt", "ref": "missing-ref"}, "not-found", "missing-ref"},
		{map[string]any{"type": "gitDiff", "scope": "uncommitted", "paths": slices.Repeat([]string{"tracked.txt"}, 1001)}, "invalid", "1000"},
		{map[string]any{"type": "gitDiff", "scope": "uncommitted", "paths": []string{strings.Repeat("a", 4097)}}, "invalid", "4096"},
		{map[string]any{"type": "gitDiff", "scope": "uncommitted", "paths": slices.Repeat([]string{strings.Repeat("a", 4000)}, 100)}, "invalid", "262144"},
		{map[string]any{"type": "gitDiff", "scope": "uncommitted"}, "tooLarge", "output"},
	} {
		tc.args["sessionId"] = session
		r := c.call(tc.args)
		message, _ := r["message"].(string)
		if r["code"] != tc.code || !strings.Contains(message, tc.message) {
			t.Errorf("%s: got %v, want %s and %q", tc.args["type"], r, tc.code, tc.message)
		}
	}
}

func TestWebGitLiteralUnixFileNames(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows reserves colon and backslash in file names")
	}
	repo := gitRepo(t)
	names := []string{"a:b.txt", `a\b.txt`}
	for _, name := range names {
		writeGitReadFile(t, repo, name, "literal\n")
	}
	d := forkDaemon(t, &spyProvider{}, true)
	session := chatDo(t, d, proto.ChatNew{Dir: repo}).Chat
	c := dialWeb(t, webOn(t, d), "aide")
	for _, name := range names {
		r := c.call(map[string]any{"type": "gitFileContents", "sessionId": session, "path": name})
		if at(r, "data.gitFileContents.text") != "literal\n" {
			t.Errorf("contents of %q: %v", name, r)
		}
		r = c.call(map[string]any{"type": "gitDiff", "sessionId": session, "scope": "uncommitted", "paths": []string{name}})
		if at(r, "data.gitDiff.untracked.0.path") != name || at(r, "data.gitDiff.untracked.1") != nil {
			t.Errorf("diff for %q: %v", name, r)
		}
	}
}

func TestWebGitReadsStayInTabRepository(t *testing.T) {
	repo, outside := gitRepo(t), gitRepo(t)
	t.Setenv("HOME", outside)
	t.Setenv("USERPROFILE", outside)
	writeGitReadFile(t, repo, "local.txt", "tab repository\n")
	writeGitReadFile(t, outside, "private.txt", "fixture only\n")
	d := forkDaemon(t, &spyProvider{}, true)
	session := chatDo(t, d, proto.ChatNew{Dir: repo}).Chat
	h := chatHub{d}
	if err := h.on(session, func(c *chat) { c.cfg.Cwd = outside }); err != nil {
		t.Fatal(err)
	}
	c := dialWeb(t, webOn(t, d), "aide")
	read := func(id, path string) map[string]any {
		return c.call(map[string]any{"type": "gitFileContents", "sessionId": id, "path": path})
	}
	if r := read(session, "local.txt"); at(r, "data.gitFileContents.text") != "tab repository\n" {
		t.Errorf("read in tab repository: %v", r)
	}
	if r := read(session, "private.txt"); r["code"] != "not-found" {
		t.Errorf("read in different chat repository: %v", r)
	}
	homeChat := chatDo(t, d, proto.ChatNew{Dir: outside}).Chat
	if r := read(homeChat, "private.txt"); r["code"] != "refused" {
		t.Errorf("read in home repository: %v", r)
	}
	// A repo above HOME holds it too: refused as well.
	t.Setenv("HOME", filepath.Join(outside, "me"))
	t.Setenv("USERPROFILE", filepath.Join(outside, "me"))
	if r := read(homeChat, "private.txt"); r["code"] != "refused" {
		t.Errorf("read in a repository above home: %v", r)
	}
	other := gitRepo(t)
	writeGitReadFile(t, other, "private.txt", "different repository\n")
	_, ws, err := h.Tab(session)
	if err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	w := d.workspace(ws)
	w.Tabs = []model.Tab{{ID: "git-read-tab", Layout: layout.Leaf("git-read-pane")}}
	w.ActiveTab = "git-read-tab"
	d.st.Panes = append(d.st.Panes, model.Pane{ID: "git-read-pane", WorkspaceID: ws, Cwd: other})
	d.mu.Unlock()
	if r := read(session, "private.txt"); r["code"] != "refused" {
		t.Errorf("read after changing the live pane into another repository: %v", r)
	}
}

func TestWebRewindPreviewKeepsWhitespaceOnlyRestores(t *testing.T) {
	parallel(t)
	repo := gitRepo(t)
	writeGitReadFile(t, repo, "spaces.txt", "x y\n")
	gitIn(t, repo, "add", ".")
	gitIn(t, repo, "commit", "-m", "baseline")
	d := forkDaemon(t, &spyProvider{edit: func(int) { writeGitReadFile(t, repo, "spaces.txt", "x  y\n") }}, true)
	session := chatDo(t, d, proto.ChatNew{Dir: repo}).Chat
	chatTurns(t, d, session, nil, "reformat")
	c := dialWeb(t, webOn(t, d), "aide")
	r := c.call(map[string]any{"type": "rewindPreview", "sessionId": session, "turnId": chatTurnID(t, d, session, 0), "ignoreWhitespace": true})
	if at(r, "data.files.0.path") != "spaces.txt" || !strings.Contains(fmt.Sprint(at(r, "data.patch")), "-x  y\n+x y\n") ||
		at(r, "data.turnFiles.0") != nil || at(r, "data.turnPatch") != "" {
		t.Fatalf("rewind preview lost its whitespace-only restore or included it in the turn patch: %v", r)
	}
}

func TestWebCheckpointReadWithLocalFilter(t *testing.T) {
	parallel(t)
	repo := gitRepo(t)
	gitIn(t, repo, "config", "filter.fixture.clean", "cat")
	writeGitReadFile(t, repo, "tracked.txt", "before\n")
	gitIn(t, repo, "add", ".")
	gitIn(t, repo, "commit", "-m", "baseline")
	d := forkDaemon(t, &spyProvider{edit: func(int) { writeGitReadFile(t, repo, "tracked.txt", "after\n") }}, true)
	d.o.EndTurnAt = nil
	session := chatDo(t, d, proto.ChatNew{Dir: repo}).Chat
	chatTurns(t, d, session, nil, "edit")
	c := dialWeb(t, webOn(t, d), "aide")
	for _, typ := range []string{"checkpointDiff", "rewindPreview"} {
		r := c.call(map[string]any{"type": typ, "sessionId": session, "turnId": chatTurnID(t, d, session, 0)})
		if r["ok"] != true || at(r, "data.files.0.path") != "tracked.txt" {
			t.Errorf("%s with local filter: %v", typ, r)
		}
	}
}

func TestWebCheckpointRetentionUsesDaemonConfig(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	path := config.Path()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("[git]\nkeep_turns = 1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	repo := gitRepo(t)
	d := forkDaemon(t, &spyProvider{}, true)
	d.o.Checkpoint = Defaults().Checkpoint
	session := chatDo(t, d, proto.ChatNew{Dir: repo}).Chat
	chatTurns(t, d, session, nil, "one", "two")
	c := dialWeb(t, webOn(t, d), "aide")
	r := c.call(map[string]any{"type": "checkpoints", "sessionId": session})
	if at(r, "data.checkpoints.0.turnId") != chatTurnID(t, d, session, 1) || at(r, "data.checkpoints.1") != nil {
		t.Fatalf("retention did not reach daemon checkpoints: %v", r)
	}
}

func TestWebFailedCheckpointDoesNotReplacePreviousEnd(t *testing.T) {
	repo := gitRepo(t)
	d := forkDaemon(t, &spyProvider{edit: func(n int) {
		writeGitReadFile(t, repo, "turn.txt", fmt.Sprintf("turn %d\n", n))
	}}, true)
	checkpoints := 0
	d.o.Checkpoint = func(ctx context.Context, dir, ws string) (string, error) {
		checkpoints++
		if checkpoints == 2 {
			return "", errors.New("fixture checkpoint failure")
		}
		return gitstat.Checkpoint(ctx, dir, ws)
	}
	session := chatDo(t, d, proto.ChatNew{Dir: repo}).Chat
	chatTurns(t, d, session, nil, "one", "two")
	c := dialWeb(t, webOn(t, d), "aide")
	r := c.call(map[string]any{"type": "checkpointDiff", "sessionId": session, "turnId": chatTurnID(t, d, session, 0)})
	patch := fmt.Sprint(at(r, "data.patch"))
	if !strings.Contains(patch, "+turn 1\n") || strings.Contains(patch, "+turn 2\n") {
		t.Fatalf("previous turn's end changed after a failed checkpoint: %v", r)
	}
}

func writeGitReadFile(t *testing.T, repo, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(repo, name), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}
