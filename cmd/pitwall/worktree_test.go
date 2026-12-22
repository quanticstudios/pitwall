package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/creack/pty"
	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/gitstat"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/teardown"
)

// gitRepo is a repo in a temp folder, by the name git prints for it: on
// Windows the long form of %TEMP%'s 8.3 short names, on macOS /private/var.
func gitRepo(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "--initial-branch=main"}, {"commit", "--allow-empty", "-m", "init"}, {"branch", "side"}} {
		args = append([]string{"-C", dir, "-c", "user.name=CLI Test", "-c", "user.email=cli@example.invalid", "-c", "commit.gpgsign=false"}, args...)
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %q: %v: %s", args, err, out)
		}
	}
	return dir
}

func worktreeOutput(args ...string) (int, string, string) {
	var out, stderr bytes.Buffer
	code := runWorktree(args, nil, &out, &stderr)
	return code, out.String(), stderr.String()
}

// new opens the tab through the daemon, with the repo's group, from an
// existing branch.
func TestWorktreeNew(t *testing.T) {
	repo := gitRepo(t)
	t.Chdir(repo)
	before := model.State{
		Sessions: []model.Session{{ID: "s", Name: "main"}},
		Projects: []model.Project{{ID: "g", SessionID: "s", Root: repo, Kind: model.ProjectGit}},
	}
	after := before
	after.Workspaces = []model.Workspace{{ID: "w", SessionID: "s", ProjectID: "g", Name: "side"}}
	fakeCLI(t, cliExchange{state: before},
		cliExchange{request: proto.NewWorkspace{ProjectID: "g", Name: "fix", From: model.WorktreeFrom{Kind: model.FromBranch, Ref: "side"}}, state: after})
	if code, out, stderr := worktreeOutput("new", "fix", "--branch", "side"); code != 0 || out != "#1\n" {
		t.Fatalf("%d %q %s", code, out, stderr)
	}
}

// With no session at all, new has the daemon make one with the repo's
// group, as pitwall new does.
func TestWorktreeNewFirst(t *testing.T) {
	repo := gitRepo(t)
	t.Chdir(repo)
	grouped := model.State{
		Sessions: []model.Session{{ID: "s", Name: "main"}},
		Projects: []model.Project{{ID: "g", SessionID: "s", Root: repo, Kind: model.ProjectGit}},
	}
	after := grouped
	after.Workspaces = []model.Workspace{{ID: "w", SessionID: "s", ProjectID: "g", Name: "fix"}}
	fakeCLI(t, cliExchange{}, cliExchange{request: proto.AddProject{Path: repo}, state: grouped},
		cliExchange{request: proto.NewWorkspace{ProjectID: "g", Name: "fix", From: model.WorktreeFrom{Ref: "side"}}, state: after})
	if code, out, stderr := worktreeOutput("new", "fix", "--from", "side"); code != 0 || out != "#1\n" {
		t.Fatalf("%d %q %s", code, out, stderr)
	}
}

// Without a daemon, ls lists the worktrees, rm refuses one with changes
// and names them, and prune lists the ones no tab uses.
func TestWorktreeOffline(t *testing.T) {
	repo := gitRepo(t)
	t.Setenv("PITWALL_SOCKET", filepath.Join(t.TempDir(), "none.sock"))
	t.Setenv("PITWALL_PANE", "")
	t.Chdir(repo)
	if out, err := exec.Command("git", "-C", repo, "worktree", "add", "-b", "fix", filepath.Join(repo, ".worktrees", "fix")).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if err := os.WriteFile(filepath.Join(repo, ".worktrees", "fix", "notes.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, stderr := worktreeOutput("ls")
	if lines := strings.Split(strings.TrimSpace(out), "\n"); code != 0 || len(lines) != 3 ||
		!strings.HasPrefix(strings.Join(strings.Fields(lines[2]), " "), "- fix 1 file 0 0 ") {
		t.Fatalf("ls %d %q %s", code, out, stderr)
	}
	code, out, _ = worktreeOutput("prune")
	if code != 0 || !strings.Contains(out, "fix  ") || !strings.Contains(out, "changed") {
		t.Fatalf("prune %d %q", code, out)
	}
	code, _, stderr = worktreeOutput("rm", "fix")
	if code != 1 || !strings.Contains(stderr, "notes.txt") || !strings.Contains(stderr, "--force") {
		t.Fatalf("rm %d %s", code, stderr)
	}
	if code, _, stderr = worktreeOutput("rm", "fix", "--force"); code != 0 {
		t.Fatalf("rm --force %d %s", code, stderr)
	}
	if _, err := os.Stat(filepath.Join(repo, ".worktrees", "fix")); !os.IsNotExist(err) {
		t.Fatalf("worktree remains: %v", err)
	}
	for _, bad := range [][]string{{"rm", "fix"}, {"new", "x"}, {"ls", "x"}, {"new", "x", "--from", "main", "--pr", "2"}, {"frob"}} {
		if code, _, _ := worktreeOutput(bad...); code == 0 {
			t.Errorf("%q succeeded", bad)
		}
	}
}

// new --lane starts the lane's preset with the words after -- as one
// brief, the worker contract before it, and names the lane to the daemon;
// lanes lists them, and fleet mode off or an unknown lane is refused.
func TestWorktreeLane(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	sh, _ = filepath.Abs(sh)
	repo := gitRepo(t)
	cfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)
	t.Setenv("PITWALL_PANE", "")
	contract := filepath.Join(repo, "contract.md")
	os.WriteFile(contract, []byte("Commit on the branch.\n"), 0o644)
	os.MkdirAll(filepath.Join(cfg, "pitwall"), 0o755)
	write := func(on bool) {
		os.WriteFile(filepath.Join(cfg, "pitwall", "config.toml"), []byte(`[[agents.preset]]
name = "Quick"
agent = "sh"
args = ["-c", "true"]

[fleet]
enabled = `+map[bool]string{true: "true", false: "false"}[on]+`
contract = "contract.md"

[fleet.small]
preset = "Quick"
timebox = 15
`), 0o600)
	}
	write(true)
	t.Chdir(repo)
	before := model.State{
		Sessions: []model.Session{{ID: "s", Name: "main"}},
		Projects: []model.Project{{ID: "g", SessionID: "s", Root: repo, Kind: model.ProjectGit}},
	}
	after := before
	after.Workspaces = []model.Workspace{{ID: "w", SessionID: "s", ProjectID: "g", Name: "fix"}}
	for _, tc := range []struct {
		level int
		msg   proto.NewWorkspace
	}{
		{proto.Level, proto.NewWorkspace{LaneBrief: "Fix the login redirect.", LaneContract: contract, LanePrograms: map[string]string{"sh": sh}}},
		{proto.FleetLaunchPathsLevel - 1, proto.NewWorkspace{LaneBrief: "Fix the login redirect."}},
		{proto.FleetRoutingLevel - 1, proto.NewWorkspace{Cmd: []string{sh, "-c", "true", "Commit on the branch.\n\nFix the login redirect."}, Driver: "Quick"}},
	} {
		tc.msg.ProjectID, tc.msg.Name, tc.msg.Lane = "g", "fix", "small"
		fakeCLI(t, cliExchange{state: before, level: tc.level}, cliExchange{request: tc.msg, state: after})
		if code, out, stderr := worktreeOutput("new", "fix", "--lane", "small", "--", "Fix the login", "redirect."); code != 0 || out != "#1\n" {
			t.Fatalf("level %d: %d %q %s", tc.level, code, out, stderr)
		}
	}
	if code, out, _ := worktreeOutput("lanes"); code != 0 || !strings.Contains(out, "small   Quick") || !strings.Contains(out, "15m") || !strings.Contains(out, "(none: lane off)") {
		t.Fatalf("lanes %d %q", code, out)
	}
	fakeCLI(t, cliExchange{state: before, level: proto.Level}, cliExchange{
		request: proto.NewWorkspace{
			ProjectID: "g", Name: "fix", Lane: "small", LaneBrief: "Fix login.",
			LaneContract: contract, LanePrograms: map[string]string{"sh": sh},
			FleetMeta: model.FleetMeta{Ticket: "DEMO-1", Title: "Fix login", Stack: "fleet/cli"},
			Routing:   "auto", DriverOverride: "Quick", DriverReason: "Compare presets",
		}, state: after,
	})
	if code, out, stderr := worktreeOutput("new", "fix", "--lane", "small", "--ticket", "DEMO-1", "--title", "Fix login", "--stack", "fleet/cli", "--routing", "auto", "--driver", "Quick", "--reason", "Compare presets", "--", "Fix login."); code != 0 || out != "#1\n" {
		t.Fatalf("fleet launch flags: %d %q %s", code, out, stderr)
	}
	fakeCLI(t, cliExchange{state: before, level: proto.FleetLaunchOptionsLevel - 1})
	if code, _, stderr := worktreeOutput("new", "fix", "--ticket", "DEMO-1"); code == 0 || !strings.Contains(stderr, "older than these fleet flags") {
		t.Fatalf("old daemon: %d %q", code, stderr)
	}
	fakeCLI(t, cliExchange{state: before, level: proto.Level}, cliExchange{
		request: proto.NewWorkspace{
			ProjectID: "g", Name: "fix", Lane: "small", LaneBrief: "Fix login.", Local: true,
			LaneContract: contract, LanePrograms: map[string]string{"sh": sh},
		}, state: after,
	})
	if code, out, stderr := worktreeOutput("new", "fix", "--lane", "small", "--local", "--", "Fix login."); code != 0 || out != "#1\n" {
		t.Fatalf("--local: %d %q %s", code, out, stderr)
	}
	fakeCLI(t, cliExchange{state: before, level: proto.LocalLevel - 1})
	if code, _, stderr := worktreeOutput("new", "fix", "--lane", "small", "--local", "--", "Fix login."); code == 0 || !strings.Contains(stderr, "older than these fleet flags") {
		t.Fatalf("--local on an old daemon: %d %q", code, stderr)
	}
	for args, want := range map[string]string{
		"new x --local -- claude go":                             "--local needs --as or --lane",
		"new x --lane big -- go":                                 `no lane "big"`,
		"new x --lane small":                                     "--lane needs a brief",
		"new x --lane small --preset Quick -- go":                "one of --preset and --lane",
		"new x --lane small --routing random -- go":              "use static or auto",
		"new x --routing auto":                                   "require --lane",
		"new x --lane small --driver Quick -- go":                "--driver requires --reason",
		"new x --lane small --reason why -- go":                  "--reason requires --driver",
		"new x --lane small --driver Missing --reason why -- go": "unknown preset",
	} {
		if code, _, stderr := worktreeOutput(strings.Fields(args)...); code == 0 || !strings.Contains(stderr, want) {
			t.Errorf("%s: %d %q, want %q", args, code, stderr, want)
		}
	}
	write(false)
	if code, _, stderr := worktreeOutput("new", "x", "--lane", "small", "--", "go"); code == 0 || !strings.Contains(stderr, "fleet mode") {
		t.Errorf("fleet off: %d %q", code, stderr)
	}
}

func TestWorktreeRemoveSharedFolder(t *testing.T) {
	repo := gitRepo(t)
	path := filepath.Join(repo, ".worktrees", "shared")
	if out, err := exec.Command("git", "-C", repo, "worktree", "add", "-b", "shared", path).CombinedOutput(); err != nil {
		t.Fatalf("worktree: %v %s", err, out)
	}
	before := model.State{Workspaces: []model.Workspace{{ID: "owner", Path: path, WorktreeRoot: repo}, {ID: "fork", Path: path, NameSet: true, Name: "side question"}}}
	var stderr bytes.Buffer
	if err := removeWorktree(context.Background(), nil, nil, &stderr, before, repo, "shared", false, false, proto.Level); err == nil || !strings.Contains(err.Error(), "side question") {
		t.Fatalf("rm: %v", err)
	}
	fakeCLI(t, cliExchange{request: proto.DeleteWorkspace{WorkspaceID: "owner", Force: true, SkipTeardown: true}, state: model.State{}})
	conn, err := dialCLI()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := removeWorktree(context.Background(), conn, nil, &stderr, before, repo, "shared", true, false, proto.Level); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stderr.String(), "side question") || !strings.Contains(stderr.String(), "without their folder") || !strings.Contains(stderr.String(), "Teardown is skipped") {
		t.Fatalf("warning %q", stderr.String())
	}
}

func TestWorktreePruneKeepsNestedTab(t *testing.T) {
	repo := gitRepo(t)
	tree := filepath.Join(repo, ".worktrees", "used")
	if out, err := exec.Command("git", "-C", repo, "worktree", "add", "-b", "used", tree).CombinedOutput(); err != nil {
		t.Fatalf("worktree: %v %s", err, out)
	}
	t.Chdir(repo)
	fakeCLI(t, cliExchange{state: model.State{Workspaces: []model.Workspace{{ID: "fork", Path: filepath.Join(tree, "sub")}}}})
	if code, out, stderr := worktreeOutput("prune"); code != 0 || !strings.Contains(out, "Every worktree under .worktrees has a tab.") {
		t.Fatalf("prune %d %q %s", code, out, stderr)
	}
}

func TestWorktreeTeardownCLI(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	for _, mode := range []string{"user", "repo flag", "repo terminal yes", "repo terminal no", "repo noninteractive", "failure", "force"} {
		t.Run(mode, func(t *testing.T) {
			repo := gitRepo(t)
			t.Chdir(repo)
			t.Setenv("PITWALL_SOCKET", filepath.Join(t.TempDir(), "none.sock"))
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			path, _, err := gitstat.AddWorktree(context.Background(), repo, "feature", model.WorktreeFrom{})
			if err != nil {
				t.Fatal(err)
			}
			if err := teardown.SavePorts(path, model.PortBlock{First: 4010, Last: 4019}); err != nil {
				t.Fatal(err)
			}
			cmd := `printf '%s %s %s' "$PORT" "$PITWALL_PORT_BASE" "$PITWALL_PORTS" > ../../ran; echo stopped`
			if mode == "failure" || mode == "force" {
				cmd = "echo cli-failure; exit 9"
			}
			cfg, content := config.Path(), "[worktrees]\n"
			if strings.HasPrefix(mode, "repo") {
				cfg, content = filepath.Join(repo, config.WorktreeFile), ""
			}
			if err := os.MkdirAll(filepath.Dir(cfg), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(cfg, []byte(content+fmt.Sprintf("teardown = %q\n", cmd)), 0o600); err != nil {
				t.Fatal(err)
			}
			args := []string{"rm", "feature"}
			if mode == "repo flag" {
				args = append(args, "--teardown")
			}
			if mode == "force" {
				args = append(args, "--force")
			}
			var out, stderr bytes.Buffer
			code := 0
			terminal := strings.HasPrefix(mode, "repo terminal")
			if terminal {
				if runtime.GOOS == "windows" {
					t.Skip("no PTY on Windows")
				}
				command := exec.Command(os.Args[0], append([]string{"worktree"}, args...)...)
				command.Env = append(os.Environ(), "PITWALL_TEST_MAIN=1")
				command.Stderr = &stderr
				master, err := pty.Start(command)
				if err != nil {
					t.Fatal(err)
				}
				defer master.Close()
				answer := "yes\n"
				if mode == "repo terminal no" {
					answer = "no\n"
				}
				if _, err := master.Write([]byte(answer)); err != nil {
					t.Fatal(err)
				}
				if err := command.Wait(); err != nil {
					code = 1
				}
			} else {
				code = runWorktree(args, nil, &out, &stderr)
			}
			_, statErr := os.Stat(path)
			if mode == "failure" {
				if code != 1 || statErr != nil || !strings.Contains(stderr.String(), "cli-failure") {
					t.Fatalf("%d %v %s", code, statErr, &stderr)
				}
				return
			}
			if code != 0 || !os.IsNotExist(statErr) {
				t.Fatalf("%d %v %s", code, statErr, &stderr)
			}
			data, err := os.ReadFile(filepath.Join(repo, "ran"))
			if mode == "user" || mode == "repo flag" || mode == "repo terminal yes" {
				if err != nil || string(data) != "4010 4010 4010-4019" {
					t.Fatalf("ports %q %v", data, err)
				}
			} else if !os.IsNotExist(err) {
				t.Fatal("unapproved teardown ran")
			}
			if mode == "repo terminal no" || mode == "repo noninteractive" {
				if !strings.Contains(stderr.String(), "Teardown skipped") || !strings.Contains(stderr.String(), "printf") {
					t.Fatalf("no skip notice: %s", &stderr)
				}
			}
			if terminal && (!strings.Contains(stderr.String(), "Run this command? [y/N]") || !strings.Contains(stderr.String(), "PITWALL_PORTS")) {
				t.Fatalf("missing prompt: %s", &stderr)
			}
		})
	}
}

func TestWorktreeTeardownRequest(t *testing.T) {
	for _, force := range []bool{false, true} {
		t.Run(fmt.Sprint(force), func(t *testing.T) {
			repo := gitRepo(t)
			t.Chdir(repo)
			path, _, err := gitstat.AddWorktree(context.Background(), repo, "feature", model.WorktreeFrom{})
			if err != nil {
				t.Fatal(err)
			}
			before := model.State{Workspaces: []model.Workspace{{ID: "w", Path: path, WorktreeRoot: repo}}}
			after := model.State{Notice: "Teardown skipped: would run repo-stop"}
			approved := "repo-stop"
			if force {
				approved = ""
				after.Notice = ""
			}
			level := proto.Level
			if force {
				level = proto.TeardownLevel - 1
			}
			fakeCLI(t, cliExchange{state: before, level: level}, cliExchange{request: proto.DeleteWorkspace{WorkspaceID: "w", Force: force, SkipTeardown: force, Teardown: approved}, state: after})
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			if err := os.MkdirAll(filepath.Join(repo, ".pitwall"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(repo, config.WorktreeFile), []byte("teardown = 'repo-stop'\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			args := []string{"rm", "feature", "--teardown"}
			if force {
				args = append(args, "--force")
			}
			code, _, stderr := worktreeOutput(args...)
			if code != 0 || !force && !strings.Contains(stderr, after.Notice) {
				t.Fatalf("%d %s", code, stderr)
			}
		})
	}
}

func TestWorktreeNewAs(t *testing.T) {
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git")
	}
	repo := gitRepo(t)
	cfg := t.TempDir()
	binDir := t.TempDir()
	claudeBin := filepath.Join(binDir, exeName("claude"))
	if err := os.WriteFile(claudeBin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Keep git on PATH while exposing only claude among agent CLIs.
	if runtime.GOOS == "windows" {
		t.Setenv("PATH", binDir+string(os.PathListSeparator)+filepath.Dir(gitPath))
	} else {
		if err := os.Symlink(gitPath, filepath.Join(binDir, "git")); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", binDir)
	}
	t.Setenv("XDG_CONFIG_HOME", cfg)
	t.Setenv("PITWALL_PANE", "")
	if err := os.MkdirAll(filepath.Join(cfg, "pitwall"), 0o755); err != nil {
		t.Fatal(err)
	}
	contract := filepath.Join(repo, "contract.md")
	if err := os.WriteFile(contract, []byte("Contract.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg, "pitwall", "config.toml"), []byte("[[agents.preset]]\nname = \"Opus\"\nagent = \"claude\"\n\n[fleet]\ncontract = \"contract.md\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo)

	before := model.State{
		Sessions: []model.Session{{ID: "s", Name: "main"}},
		Projects: []model.Project{{ID: "g", SessionID: "s", Root: repo, Kind: model.ProjectGit}},
	}
	after := before
	after.Workspaces = []model.Workspace{{
		ID: "w", SessionID: "s", ProjectID: "g", Name: "design-card",
		Lane: model.Lane{Agent: "designer", SkillWarnings: []string{`built-in skill "ux-ui" is not installed for claude; skipping`}},
	}}
	fakeCLI(t, cliExchange{state: before, level: proto.Level}, cliExchange{
		request: proto.NewWorkspace{
			ProjectID:    "g",
			Name:         "design-card",
			Agent:        "designer",
			LaneBrief:    "Design the card.",
			LaneContract: contract,
			LanePrograms: map[string]string{"claude": claudeBin},
		},
		state: after,
	})
	code, out, stderr := worktreeOutput("new", "design-card", "--as", "designer", "--", "Design the card.")
	if code != 0 || out != "#1\n" || !strings.Contains(stderr, "ux-ui") {
		t.Fatalf("worktree new --as: code=%d out=%q stderr=%q", code, out, stderr)
	}

	// Task is optional with --as.
	fakeCLI(t, cliExchange{state: before, level: proto.Level}, cliExchange{
		request: proto.NewWorkspace{
			ProjectID:    "g",
			Name:         "design-empty",
			Agent:        "designer",
			LaneContract: contract,
			LanePrograms: map[string]string{"claude": claudeBin},
		},
		state: after,
	})
	if code, out, stderr := worktreeOutput("new", "design-empty", "--as", "designer"); code != 0 || out != "#1\n" {
		t.Fatalf("worktree new --as without task: code=%d out=%q stderr=%q", code, out, stderr)
	}

	// Old daemon refuses --as cleanly.
	fakeCLI(t, cliExchange{state: before, level: proto.NamedAgentsLevel - 1})
	if code, _, stderr := worktreeOutput("new", "design-old", "--as", "designer"); code == 0 || !strings.Contains(stderr, "older than these fleet flags") {
		t.Fatalf("old daemon --as: code=%d stderr=%q", code, stderr)
	}

	// Invalid flag combinations.
	for args, want := range map[string]string{
		"new x --as designer --preset Opus":            "one of --as and --preset",
		"new x --as designer --host box":               "--as cannot be used with --host",
		"new x --as designer --routing auto":           "--routing cannot be used with --as",
		"new x --as designer --lane huge":              "unknown lane",
		"new x --as designer --driver Opus":            "--driver requires --reason",
		"new x --as designer --reason just":            "--reason requires --driver",
		"new x --as designer --driver Nope --reason x": "unknown preset",
	} {
		if code, _, stderr := worktreeOutput(strings.Fields(args)...); code == 0 || !strings.Contains(stderr, want) {
			t.Errorf("%s: code=%d stderr=%q, want %q", args, code, stderr, want)
		}
	}
}
