package daemon

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/quanticstudios/pitwall/internal/proto"
)

func TestWebGitDiffReads(t *testing.T) {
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
