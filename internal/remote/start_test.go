package remote

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
)

func TestAgentsAndArgv(t *testing.T) {
	look := func(cmd string) error {
		if cmd == "codex" {
			return errors.New("not found")
		}
		return nil
	}
	as := Agents([]config.AgentPreset{{Name: "fast", Agent: "/usr/bin/opencode", Args: []string{"-m", "x"}}}, look)
	var ids []string
	for _, a := range as {
		ids = append(ids, a.ID)
	}
	if want := []string{"claude", "agy", "terminal", "preset:fast"}; !slices.Equal(ids, want) {
		t.Fatalf("agents %q, want %q", ids, want)
	}
	cases := []struct {
		agent, brief, preset string
		cmd                  []string
	}{
		{"claude", "", "", []string{"claude"}},
		{"claude", "fix it; rm -rf /", "", []string{"claude", "fix it; rm -rf /"}}, // one argument, no shell
		{"agy", "go", "", []string{"agy", "-i", "go"}},
		{"terminal", "", "", nil},
		{"preset:fast", "go", "fast", []string{"--prompt", "go"}}, // after the preset's own args
		{"preset:fast", "", "fast", nil},
	}
	for _, c := range cases {
		a := as[slices.IndexFunc(as, func(a Agent) bool { return a.ID == c.agent })]
		preset, cmd := a.Argv(c.brief)
		if preset != c.preset || !slices.Equal(cmd, c.cmd) {
			t.Errorf("%s %q: %q %q, want %q %q", c.agent, c.brief, preset, cmd, c.preset, c.cmd)
		}
	}
}

func TestFolders(t *testing.T) {
	home, repo, plain, closed := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	st := model.State{
		Sessions: []model.Session{{ID: "s1", Name: "main", Order: []string{"w1", "w2", "w3", "w4"}}, {ID: "s2", Name: "other", Order: []string{"w5"}}},
		Workspaces: []model.Workspace{
			{ID: "w1", SessionID: "s1", Path: filepath.Join(repo, ".worktrees", "x"), RepoRoot: filepath.Join(repo, ".worktrees", "x"), WorktreeRoot: repo, Branch: "x"},
			{ID: "w2", SessionID: "s1", Path: plain},
			{ID: "w3", SessionID: "s1", Path: home},
			{ID: "w4", SessionID: "s1", Path: filepath.Join(plain, "gone")},
			{ID: "w5", SessionID: "s2", Path: t.TempDir()},
		},
		Closed: []model.ClosedTab{{Tab: model.Workspace{Path: closed, RepoRoot: closed}, Session: "main"}, {Tab: model.Workspace{Path: plain}, Session: "main"}},
	}
	got := Folders(st, "main", home)
	want := []Folder{{repo, filepath.Base(repo), true}, {plain, filepath.Base(plain), false}, {home, "~", false}, {closed, filepath.Base(closed), true}}
	if !slices.Equal(got, want) {
		t.Fatalf("folders\n%v\nwant\n%v", got, want)
	}
}

func TestNewTabEndpoint(t *testing.T) {
	s, _ := newServer(t)
	dir := t.TempDir()
	var started []NewTab
	s.NewOptions = func(session string) NewOptions {
		return NewOptions{Agents: Agents(nil, func(string) error { return nil }), Folders: []Folder{{Path: dir, Name: "d", Git: true}}}
	}
	s.Start = func(nt NewTab) (string, string, error) {
		if nt.Dir == filepath.Join(dir, "busy") {
			return "", "", errors.New("the guard refused it")
		}
		started = append(started, nt)
		return "tab1", "pane1", nil
	}
	h := s.Handler()
	token := pairDevice(t, s, h, "phone")
	q := func(v string) string { b, _ := json.Marshal(v); return string(b) } // why: a Windows path has backslashes
	if st, body := call(t, h, "GET", "/api/new?session=main", token, ""); st != 200 || !strings.Contains(body, `"id":"terminal"`) || !strings.Contains(body, `"git":true`) || strings.Contains(body, "Program") {
		t.Fatalf("options: %d %s", st, body)
	}
	os.Mkdir(filepath.Join(dir, "busy"), 0o755)
	file := filepath.Join(dir, "f")
	os.WriteFile(file, nil, 0o644)
	bad := []struct{ body, want string }{
		{`{"dir":` + q(dir) + `,"agent":"sh -c evil"}`, "pick an agent"},
		{`{"dir":"relative","agent":"terminal"}`, "full path"},
		{`{"dir":` + q(filepath.Join(dir, "none")) + `,"agent":"terminal"}`, "no folder"},
		{`{"dir":` + q(file) + `,"agent":"terminal"}`, "no folder"},
		{`{"dir":` + q(dir) + `,"agent":"claude","worktree":true,"branch":"  "}`, "branch"},
		{`{"dir":` + q(dir) + `,"agent":"terminal","brief":"hi"}`, "no first message"},
		{`{"dir":` + q(dir) + `,"agent":"claude","brief":"--dangerously-skip-permissions"}`, "dash"},
		{`{"dir":` + q(dir) + `,"lane":"small","brief":"go"}`, "needs a worktree"},
	}
	for _, b := range bad {
		if st, body := call(t, h, "POST", "/api/new", token, b.body); st != 400 || !strings.Contains(body, b.want) {
			t.Errorf("%s: %d %s, want 400 %q", b.body, st, body, b.want)
		}
	}
	if st, body := call(t, h, "POST", "/api/new", token, `{"dir":`+q(filepath.Join(dir, "busy"))+`,"agent":"terminal"}`); st != 409 || !strings.Contains(body, "guard") {
		t.Errorf("refused start: %d %s", st, body)
	}
	if len(started) != 0 {
		t.Fatalf("started %v from bad requests", started)
	}
	st, body := call(t, h, "POST", "/api/new", token, `{"session":"main","dir":`+q(" "+dir+"/ ")+`,"agent":"terminal","branch":"ignored"}`)
	var out struct{ Tab, Pane string }
	json.Unmarshal([]byte(body), &out)
	if st != 200 || out.Tab != "tab1" || out.Pane != "pane1" {
		t.Fatalf("plain: %d %s", st, body)
	}
	if st, body := call(t, h, "POST", "/api/new", token, `{"session":"main","dir":`+q(dir)+`,"agent":"claude","worktree":true,"branch":" fix-login ","brief":"go"}`); st != 200 {
		t.Fatalf("worktree: %d %s", st, body)
	}
	if st, body := call(t, h, "POST", "/api/new", token, `{"session":"main","dir":`+q(dir)+`,"lane":"small","worktree":true,"branch":"worker","brief":"go"}`); st != 200 {
		t.Fatalf("lane worktree: %d %s", st, body)
	}
	want := []NewTab{
		{Session: "main", Dir: dir, Agent: "terminal"},
		{Session: "main", Dir: dir, Agent: "claude", Worktree: true, Branch: "fix-login", Brief: "go", Cmd: []string{"claude", "go"}},
		{Session: "main", Dir: dir, Worktree: true, Branch: "worker", Lane: "small", Brief: "go"},
	}
	if !slices.EqualFunc(started, want, equalNewTab) {
		t.Fatalf("started %+v\nwant %+v", started, want)
	}
}

func equalNewTab(a, b NewTab) bool {
	return a.Session == b.Session && a.Dir == b.Dir && a.Agent == b.Agent && a.Worktree == b.Worktree && a.Branch == b.Branch &&
		a.Brief == b.Brief && a.Lane == b.Lane && a.Preset == b.Preset && slices.Equal(a.Cmd, b.Cmd)
}

// TestMergeWhenGreenEndpoint: only a paired phone turns the switch, and a
// request that does not say on or off turns nothing.
func TestMergeWhenGreenEndpoint(t *testing.T) {
	t.Setenv("PITWALL_PANE", "")
	s, _ := newServer(t)
	var did []string
	s.MergeWhenGreen = func(tab string, on bool) error {
		if tab == "no-pr" {
			return errors.New("no open pull request")
		}
		did = append(did, tab+" "+strconv.FormatBool(on))
		return nil
	}
	h := s.Handler()
	token := pairDevice(t, s, h, "phone")
	for _, c := range []struct {
		token, body string
		want        int
	}{
		{token, `{"tab":"w1","on":true}`, 200}, {token, `{"tab":"w1","on":false}`, 200}, {token, `{"tab":"no-pr","on":true}`, 409},
		{token, `{"tab":"w1"}`, 400}, {token, `{"on":true}`, 400}, {"", `{"tab":"w1","on":true}`, 401},
	} {
		if st, _ := call(t, h, "POST", "/api/merge-when-green", c.token, c.body); st != c.want {
			t.Errorf("%s: %d, want %d", c.body, st, c.want)
		}
	}
	if want := []string{"w1 true", "w1 false"}; !slices.Equal(did, want) {
		t.Errorf("did %q, want %q", did, want)
	}
}

// TestMergeWhenGreenFromPane: a device an agent could have made, paired from
// inside a tab or known by its Tailscale login alone, cannot turn the switch
// on, and can turn it off.
func TestMergeWhenGreenFromPane(t *testing.T) {
	s, _ := newServer(t)
	var did []string
	s.MergeWhenGreen = func(tab string, on bool) error { did = append(did, strconv.FormatBool(on)); return nil }
	h := s.Handler()
	t.Setenv("PITWALL_PANE", "p1")
	token := pairDevice(t, s, h, "agent")
	if st, body := call(t, h, "POST", "/api/merge-when-green", token, `{"tab":"w1","on":true}`); st != 403 || !strings.Contains(body, "Settings, Phone") {
		t.Errorf("paired from a pane: %d %s", st, body)
	}
	if st, _ := call(t, h, "POST", "/api/merge-when-green", token, `{"tab":"w1","on":false}`); st != 200 {
		t.Errorf("turning it off: %d", st)
	}
	s.Authorize = func(*http.Request) (Device, int, string) {
		return Device{ID: "ts-1", Name: "me", Tailscale: true}, 0, ""
	}
	h = s.Handler()
	if st, _ := call(t, h, "POST", "/api/merge-when-green", "", `{"tab":"w1","on":true}`); st != 403 {
		t.Errorf("a tailnet login alone: %d", st)
	}
	if want := []string{"false"}; !slices.Equal(did, want) {
		t.Errorf("did %q, want %q", did, want)
	}
}

func TestCloseAndRestartEndpoints(t *testing.T) {
	s, _ := newServer(t)
	var did []string
	s.CloseTab = func(tab string) error { did = append(did, "close "+tab); return nil }
	s.Restart = func(pane string) error {
		if pane == "live" {
			return errors.New("that pane is still running")
		}
		did = append(did, "restart "+pane)
		return nil
	}
	h := s.Handler()
	token := pairDevice(t, s, h, "phone")
	if st, _ := call(t, h, "POST", "/api/close", token, `{"tab":"w1"}`); st != 200 {
		t.Errorf("close: %d", st)
	}
	if st, _ := call(t, h, "POST", "/api/close", token, `{}`); st != 400 {
		t.Errorf("close without a tab: %d", st)
	}
	if st, _ := call(t, h, "POST", "/api/restart", token, `{"pane":"p1"}`); st != 200 {
		t.Errorf("restart: %d", st)
	}
	if st, body := call(t, h, "POST", "/api/restart", token, `{"pane":"live"}`); st != 409 || !strings.Contains(body, "running") {
		t.Errorf("restart of a running pane: %d %s", st, body)
	}
	if st, _ := call(t, h, "POST", "/api/close", "", `{"tab":"w1"}`); st != 401 {
		t.Errorf("close unpaired: %d", st)
	}
	if want := []string{"close w1", "restart p1"}; !slices.Equal(did, want) {
		t.Errorf("did %q, want %q", did, want)
	}
}
