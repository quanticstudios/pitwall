//go:build unix

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/agentenv"
	"github.com/quanticstudios/pitwall/internal/daemon"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

const somePage = "https://example.com/device?code=AB-12&x=$(id)`id`;'\""

// openerName is what this system opens a page with.
func openerName() string {
	if runtime.GOOS == "darwin" {
		return "open"
	}
	return "xdg-open"
}

// localOpener makes a PATH whose opener is script, a sh body, with $LOG a
// file the test reads, and BROWSER pitwall's launcher, run by this binary.
func localOpener(t *testing.T, script string) (launcher string, calls func() []string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bin, dir := t.TempDir(), launcherDir(t)
	logFile := filepath.Join(dir, "calls")
	t.Setenv("LOG", logFile)
	if script != "" {
		body := "#!/bin/sh\necho \"BROWSER=${BROWSER-unset} $#\" \"$@\" >>\"$LOG\"\n" + script + "\n"
		if err := os.WriteFile(filepath.Join(bin, openerName()), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, tool := range []string{"sh", "node"} {
		if p, err := exec.LookPath(tool); err == nil {
			if p, err = filepath.EvalSymlinks(p); err == nil && filepath.Base(p) != "mise" {
				os.Symlink(p, filepath.Join(bin, tool))
			}
		}
	}
	t.Setenv("PATH", bin)
	t.Setenv("PITWALL_TEST_MAIN", "1") // TestMain runs main for the launcher
	if launcher, err = writeLauncher(dir, exe); err != nil || launcher == "" {
		t.Fatalf("launcher %q: %v", launcher, err)
	}
	t.Setenv("BROWSER", launcher)
	t.Setenv("LAUNCHER", launcher)
	return launcher, func() []string {
		b, _ := os.ReadFile(logFile)
		return strings.FieldsFunc(string(b), func(r rune) bool { return r == '\n' })
	}
}

// launcherDir is a temp dir with a name every tool can take in BROWSER:
// macOS' own and a test's name can hold characters some split on.
func launcherDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "pw")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

func runTool(t *testing.T, name string, args ...string) (code int, errOut string) {
	t.Helper()
	cmd := exec.Command(name, args...)
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	done := make(chan error, 1)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		var exit *exec.ExitError
		if err != nil && !errors.As(err, &exit) {
			t.Fatal(err)
		}
		return cmd.ProcessState.ExitCode(), buf.String()
	case <-time.After(20 * time.Second):
		cmd.Process.Kill()
		t.Fatalf("%s hangs: %s", name, &buf)
		return 0, ""
	}
}

// With no daemon to ask, the launcher runs the system's opener as a tool
// would without BROWSER: once, the URL one argument, BROWSER gone, and the
// opener's exit code back.
func TestOpenPageRunsLocalOpener(t *testing.T) {
	for _, want := range []int{0, 3} {
		launcher, calls := localOpener(t, fmt.Sprintf("exit %d", want))
		code, out := runTool(t, launcher, somePage)
		if got := calls(); code != want || len(got) != 1 || got[0] != "BROWSER=unset 1 "+somePage {
			t.Fatalf("exit %d, want %d; opener ran as %q: %s", code, want, got, out)
		}
		if strings.Contains(out, somePage) != (want != 0) {
			t.Fatalf("exit %d printed %q", want, out)
		}
	}
	// What is no web page never reaches a window and opens as before.
	launcher, calls := localOpener(t, "exit 0")
	t.Setenv("PITWALL_PANE", "p")
	for _, arg := range []string{"mailto:a@example.com", "/tmp/a b.html", "file:///tmp/x"} {
		if code, out := runTool(t, launcher, arg); code != 0 {
			t.Fatalf("%s: exit %d: %s", arg, code, out)
		}
	}
	if got := calls(); len(got) != 3 || got[1] != "BROWSER=unset 1 /tmp/a b.html" {
		t.Fatalf("opener ran as %q", got)
	}
}

// No browser at all: the command prints the URL and fails.
func TestOpenPageNoBrowser(t *testing.T) {
	launcher, _ := localOpener(t, "")
	if code, out := runTool(t, launcher, somePage); code == 0 || !strings.Contains(out, somePage) {
		t.Fatalf("exit %d: %q", code, out)
	}
}

// xdg-open runs BROWSER, and the launcher runs xdg-open: neither an opener
// that follows BROWSER nor one that runs the launcher whatever its
// environment says can loop.
func TestOpenPageNeverLoops(t *testing.T) {
	// The tail of xdg-open's open_generic: BROWSER, else a list of its own.
	_, calls := localOpener(t, `[ "$(wc -l <"$LOG" 2>/dev/null || echo 0)" -lt 20 ] || exit 99
[ -n "$BROWSER" ] || exit 4
"$BROWSER" "$1"`)
	if code, out := runTool(t, openerName(), somePage); code != 4 || len(calls()) != 2 {
		t.Fatalf("exit %d after %q: %s", code, calls(), out)
	}
	n := 0
	_, calls = localOpener(t, `BROWSER="$LAUNCHER"; export BROWSER
exec "$LAUNCHER" "$1"`)
	code, out := runTool(t, os.Getenv("LAUNCHER"), somePage)
	if n = len(calls()); code == 0 || n != 1 || !strings.Contains(out, somePage) {
		t.Fatalf("exit %d after %d runs: %s", code, n, out)
	}
}

// Vite and Create React App run a BROWSER that ends in .js with Node, their
// own arguments before the URL.
func TestLauncherUnderNode(t *testing.T) {
	launcher, calls := localOpener(t, "exit 3")
	node := filepath.Join(os.Getenv("PATH"), "node")
	if _, err := os.Stat(node); err != nil {
		t.Skip("no node")
	}
	for _, pkg := range []string{"", `{"type":"module"}`} {
		if pkg != "" {
			if err := os.WriteFile(filepath.Join(filepath.Dir(launcher), "package.json"), []byte(pkg), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		before := len(calls())
		code, out := runTool(t, node, launcher, "--open", "--port", "3000", somePage)
		if got := calls(); code != 3 || len(got) != before+1 || got[before] != "BROWSER=unset 1 "+somePage {
			t.Fatalf("package.json %q: exit %d, opener ran as %q: %s", pkg, code, got, out)
		}
	}
}

func TestLauncherExecutablePath(t *testing.T) {
	dir := launcherDir(t)
	exe := filepath.Join(dir, "it's \"pitwall\"\\bin")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\"\nexit 7\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	launcher, err := writeLauncher(dir, exe)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range []string{"sh", "node"} {
		if _, err := exec.LookPath(tool); tool == "node" && err != nil {
			continue
		}
		if code, out := runTool(t, tool, launcher, somePage); code != 7 || out != "open-page\n"+somePage+"\n" {
			t.Errorf("%s: exit %d, output %q", tool, code, out)
		}
	}
	for _, sep := range []string{"\n", "\r", "\u2028", "\u2029"} {
		if got, err := writeLauncher(dir, exe+sep+"next"); got != "" || err == nil {
			t.Errorf("accepted line break %q in executable path", sep)
		}
	}
}

// A launcher in a folder that tools would split BROWSER at is not used.
func TestLauncherPath(t *testing.T) {
	for _, name := range []string{"a b", "a:b", "a%sb", "a'b", "a$b"} {
		if got, err := writeLauncher(filepath.Join(t.TempDir(), name), "/bin/true"); got != "" || err == nil {
			t.Errorf("%q: %q, %v", name, got, err)
		}
	}
	dir := launcherDir(t)
	got, err := writeLauncher(dir, "/opt/it's here/pitwall")
	if err != nil || filepath.Base(got) != agentenv.Launcher {
		t.Fatalf("%q, %v", got, err)
	}
	if fi, err := os.Stat(got); err != nil || fi.Mode().Perm() != 0o755 {
		t.Fatalf("mode %v, %v", fi.Mode(), err)
	}
}

// pageAsker runs pitwall open-page in pane "p" against a daemon at level
// that answers each page with answer.
func pageAsker(t *testing.T, level int, answer func(proto.OpenPage) any) (code int, out string) {
	t.Helper()
	sock := sockPath(t, "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	t.Setenv("PITWALL_SOCKET", sock)
	t.Setenv("PITWALL_PANE", "p")
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			conn := proto.NewConn(nc)
			for {
				m, err := conn.Recv()
				if err != nil {
					break
				}
				switch m := m.(type) {
				case proto.Sync:
					conn.Send(proto.StateMsg{State: model.State{}, Level: level})
				case proto.OpenPage:
					if m.Pane != "p" || m.URL != somePage {
						t.Errorf("asked for %+v", m)
					}
					if a := answer(m); a != nil {
						conn.Send(a)
						continue
					}
					conn.Close()
				}
			}
			conn.Close()
		}
	}()
	return runTool(t, os.Getenv("LAUNCHER"), somePage)
}

// The window's answer decides: opened there ends it, denied prints the URL
// and fails, Here and an older daemon run the opener on this machine.
func TestOpenPageFollowsWindow(t *testing.T) {
	for _, tc := range []struct {
		name   string
		level  int
		answer any
		code   int
		local  bool
	}{
		{"opened", proto.OpenPageLevel, proto.PageOpened{Opened: true}, 0, false},
		{"denied", proto.OpenPageLevel, proto.PageOpened{Why: "denied"}, 1, false},
		{"here", proto.OpenPageLevel, proto.PageOpened{Here: true}, 5, true},
		{"daemon error", proto.OpenPageLevel, proto.Error{Message: "no"}, 5, true},
		{"daemon goes away", proto.OpenPageLevel, nil, 1, false},
		{"older daemon", proto.OpenPageLevel - 1, nil, 5, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, calls := localOpener(t, "exit 5")
			code, out := pageAsker(t, tc.level, func(proto.OpenPage) any { return tc.answer })
			if code != tc.code || len(calls()) == 1 != tc.local || strings.Contains(out, somePage) != (code != 0) {
				t.Fatalf("exit %d, opener ran as %q: %s", code, calls(), out)
			}
		})
	}
}

// A command in a real pane runs BROWSER: with a window on another machine
// the page goes there and nothing opens here, without one the opener here
// gets it.
func TestOpenPageFromPane(t *testing.T) {
	launcher, calls := localOpener(t, "exit 6")
	setHome(t, t.TempDir())
	for _, k := range []string{"XDG_STATE_HOME", "XDG_CONFIG_HOME", "XDG_RUNTIME_DIR"} {
		t.Setenv(k, t.TempDir())
	}
	os.Unsetenv("BROWSER") // the daemon sets it
	sock := sockPath(t, "d.sock")
	t.Setenv("PITWALL_SOCKET", sock)
	o := daemon.Defaults()
	o.Browser = launcher
	d, err := daemon.NewWith(o)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- d.Serve(ctx, ln) }()
	t.Cleanup(func() { cancel(); <-served })

	dir := t.TempDir()
	run := func(name string, far bool) (code string) {
		t.Helper()
		result, gate := filepath.Join(dir, name), filepath.Join(dir, name+".gate")
		script := `while [ ! -e "$1" ]; do read -t 1 _ 2>/dev/null || :; done; "$BROWSER" "$2"; echo $? >"$3.tmp"; exec 3<"$3.tmp"; read c <&3; echo "$c" >"$3"; exec cat`
		if code, out, stderr := cliOutput("new", "-n", name, "--", "sh", "-c", script, "sh", gate, somePage, result); code != 0 {
			t.Fatalf("new: %d %s%s", code, out, stderr)
		}
		nc, err := net.Dial("unix", sock)
		if err != nil {
			t.Fatal(err)
		}
		defer nc.Close()
		win := proto.NewConn(nc)
		win.Send(proto.Hello{Version: proto.Version, Level: proto.Level, Kind: "gui"})
		if far {
			win.Send(proto.PageWindow{})
		}
		nc.SetReadDeadline(time.Now().Add(20 * time.Second))
		for viewed := false; ; {
			m, err := win.Recv()
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			switch m := m.(type) {
			case proto.StateMsg:
				for _, w := range m.State.Workspaces {
					if w.Name == name && !viewed {
						viewed = true
						for _, p := range m.State.Panes {
							if p.WorkspaceID == w.ID {
								win.Send(proto.View{Panes: []string{p.ID}})
							}
						}
						win.Send(proto.Favicon{Dir: "/none"}) // answered once View is in
					}
				}
			case proto.FaviconResult:
				if err := os.WriteFile(gate, nil, 0o600); err != nil {
					t.Fatal(err)
				}
				if !far {
					waitFor(t, name+"'s exit code", func() bool { b, _ := os.ReadFile(result); code = strings.TrimSpace(string(b)); return code != "" })
					return code
				}
			case proto.OpenPage:
				if m.URL != somePage {
					t.Fatalf("the window got %q", m.URL)
				}
				win.Send(proto.PageOpened{Pane: m.Pane, ID: m.ID, Opened: true})
				waitFor(t, name+"'s exit code", func() bool { b, _ := os.ReadFile(result); code = strings.TrimSpace(string(b)); return code != "" })
				return code
			}
		}
	}
	if code := run("far", true); code != "0" || len(calls()) != 0 {
		t.Fatalf("a window on another machine: exit %s, opener here ran as %q", code, calls())
	}
	if code := run("near", false); code != "6" || len(calls()) != 1 {
		t.Fatalf("a window here: exit %s, opener ran as %q", code, calls())
	}
}

// A daemon started from a pane drops the launcher it got as BROWSER, which
// is not the user's choice, and keeps one that is.
func TestDaemonSetupDropsOwnBrowser(t *testing.T) {
	setHome(t, t.TempDir())
	sock := filepath.Join(t.TempDir(), "pitwall.sock")
	t.Setenv("PITWALL_SOCKET", sock)
	for in, want := range map[string]bool{"/old/" + agentenv.Launcher: false, "firefox": true, "": true} {
		t.Setenv("BROWSER", in)
		daemonSetup(sock)
		if got, ok := os.LookupEnv("BROWSER"); ok != want || got != in && ok {
			t.Errorf("%q: now %q, set %v", in, got, ok)
		}
	}
}
