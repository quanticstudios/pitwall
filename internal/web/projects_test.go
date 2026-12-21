package web

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

// fakeFiles is fakeChats with the tabs ws.
type fakeFiles struct {
	*fakeChats
	ws []model.Workspace
}

func (f *fakeFiles) Workspaces() []model.Workspace { return f.ws }

// filesClient serves f and returns call, which sends a command with the
// next id and returns its result,.
func filesClient(t *testing.T, f Chats) (welcome map[string]any, call func(map[string]any) map[string]any) {
	t.Helper()
	s, hs := newServer(t, fixed(goodToken))
	s.Chats = f
	c, _ := dial(t, hs, "", "")
	c.send(t, hi(goodToken, Protocol))
	welcome = c.json(t)
	var v viewer
	n := 0
	return welcome, func(m map[string]any) map[string]any {
		t.Helper()
		n++
		id := fmt.Sprint("f", n)
		m["id"] = id
		c.send(t, m)
		r := v.next(t, c) // checks the schema
		if r["type"] != "result" || r["id"] != id {
			t.Fatalf("got %v, want the result of %s", r, id)
		}
		return r
	}
}

func writeT(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func gitT(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func isolateGit(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
}

// TestWorkspaceCommandsRefused: a Chats without the workspace gate offers
// none of the workspace file commands and answers each unsupported, saying
// why, so a client falls back; gitClone is refused everywhere.
func TestWorkspaceCommandsRefused(t *testing.T) {
	welcome, call := filesClient(t, &fakeFiles{fakeChats: newFakeChats(t)})
	for _, typ := range slices.Concat(fsReads, fsWrites, []string{"gitClone"}) {
		if slices.Contains(welcome["capabilities"].([]any), any(typ)) {
			t.Errorf("welcome.capabilities offers %s", typ)
		}
		r := call(map[string]any{"type": typ, "sessionId": "chat-1", "path": "a.txt", "text": "x", "query": "x", "url": "https://example.com/r.git"})
		if r["ok"] != false || r["code"] != "unsupported" || !strings.Contains(fmt.Sprint(r["message"]), "not served") {
			t.Errorf("%s: %v, want unsupported with the reason", typ, r)
		}
	}
}

// TestListProjectsDetails: details adds a repo's remote and icon; without
// it the projects are as before, which v0.5.0's schema checks.
func TestListProjectsDetails(t *testing.T) {
	isolateGit(t)
	root := t.TempDir()
	gitT(t, root, "init")
	gitT(t, root, "remote", "add", "origin", "git@github.com:Owner/repo.git")
	icon := []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`)
	writeT(t, filepath.Join(root, "favicon.svg"), string(icon))
	plain := t.TempDir()
	f := &fakeFiles{fakeChats: newFakeChats(t), ws: []model.Workspace{
		{ID: "w", Path: root, RepoRoot: root}, {ID: "x", Path: plain},
	}}
	_, call := filesClient(t, f)
	r := call(map[string]any{"type": "listProjects"})
	ps := data(r)["projects"].([]any)
	if _, has := ps[0].(map[string]any)["remote"]; has || len(ps) != 2 {
		t.Fatalf("details without asking: %v", ps)
	}
	r = call(map[string]any{"type": "listProjects", "details": true})
	ps = data(r)["projects"].([]any)
	p := ps[0].(map[string]any)
	ic, _ := p["icon"].(map[string]any)
	if p["remote"] != "https://github.com/Owner/repo" || ic["name"] != "favicon.svg" || ic["mimeType"] != "image/svg+xml" {
		t.Fatalf("project: %v", p)
	}
	if b, _ := base64.StdEncoding.DecodeString(ic["data"].(string)); !bytes.Equal(b, icon) {
		t.Errorf("icon data %q", b)
	}
	if _, has := ps[1].(map[string]any)["remote"]; has {
		t.Errorf("a folder that is no repo has a remote: %v", ps[1])
	}
}

// startFiles is fakeFiles whose start succeeds, keeping the message.
type startFiles struct {
	*fakeFiles
	mu  sync.Mutex
	got proto.ChatNew
}

func (f *startFiles) sent() proto.ChatNew { f.mu.Lock(); defer f.mu.Unlock(); return f.got }

func (f *startFiles) Do(m any) any {
	if n, ok := m.(proto.ChatNew); ok {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.got = n
		return proto.ChatResult{Chat: "chat-1"}
	}
	return f.fakeFiles.Do(m)
}

// TestPinnedV050Schema: what a v0.5.0 client gets, the welcome, a start
// without a profile and a listProjects without details, still passes the
// schema Arke pins (a copy of Arke's api/schemas file), so no new field
// leaks to a client that did not ask for it.
func TestPinnedV050Schema(t *testing.T) {
	pinned := load(t, "testdata/pitwall-v0.5.0.web-protocol.schema.json").(schema)
	check := func(what string, m map[string]any) {
		t.Helper()
		if errs := validate(pinned, pinned, m, what); len(errs) > 0 {
			t.Errorf("%s fails the pinned v0.5.0 schema: %v\n%v", what, errs, m)
		}
	}
	isolateGit(t)
	root := t.TempDir()
	gitT(t, root, "init")
	gitT(t, root, "remote", "add", "origin", "https://github.com/o/r.git")
	writeT(t, filepath.Join(root, "favicon.svg"), `<svg xmlns="http://www.w3.org/2000/svg"/>`)
	f := &startFiles{fakeFiles: &fakeFiles{fakeChats: newFakeChats(t), ws: []model.Workspace{{ID: "w", Path: root, RepoRoot: root}}}}
	welcome, call := filesClient(t, f)
	check("welcome", welcome)
	start := map[string]any{"type": "start", "id": "s", "provider": "claude", "dir": root}
	check("start", start)
	r := call(start)
	check("start's result", r)
	if got := f.sent(); r["ok"] != true || got.Profile != "" || got.Dir != root {
		t.Errorf("start: %v, sent %+v", r, got)
	}
	r = call(map[string]any{"type": "listProjects"})
	check("listProjects' result", r)
	if ps := data(r)["projects"].([]any); len(ps) != 1 {
		t.Fatalf("projects %v", ps)
	}
	r = call(map[string]any{"type": "listProjects", "details": true})
	if errs := validate(pinned, pinned, r, "details"); len(errs) == 0 {
		t.Error("the pinned schema takes a project's icon and remote, so this test would miss a leak")
	}
}
