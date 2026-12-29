package main

import (
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/agentenv"
	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/proto"
)

// pageWait is how long open-page waits for the window's answer. Then it
// takes the page back, so none opens long after the command gave up.
const pageWait = 2 * time.Minute

// writeLauncher writes the command panes get as BROWSER, which runs exe's
// open-page, to dir and returns its path. It has to be one path: xdg-open
// splits BROWSER at colons and spaces, gh as a shell does, and Python fills
// in %s, so a dir with such characters gets none.
//
// It is a shell script that is JavaScript too. Vite and Create React App
// run a BROWSER ending in .js with Node, and take any other for an app name,
// which macOS' open -a cannot find.
func writeLauncher(dir, exe string) (string, error) {
	path := filepath.Join(dir, agentenv.Launcher)
	if strings.ContainsAny(path, " \t\n:%'\"\\$`*?[]{}()<>|&;#~!") {
		return "", fmt.Errorf("the path %q cannot go in BROWSER", path)
	}
	// A JavaScript line break would end the // comment around the shell command.
	if strings.ContainsAny(exe, "\r\n\u2028\u2029") {
		return "", errors.New("the executable path contains a line break")
	}
	script := "#!/bin/sh\n" +
		`":" //; exec ` + shellQuote(exe) + ` open-page "$@"` + "\n" +
		`import("node:child_process").then((c) => process.exit(c.spawnSync("/bin/sh", [process.argv[1], ...process.argv.slice(-1)], { stdio: "inherit" }).status ?? 1));` + "\n"
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	// why: renamed over the old one, which a pane may be running.
	f, err := os.CreateTemp(dir, ".browser-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(script)
	if err = errors.Join(err, f.Chmod(0o755), f.Close()); err != nil {
		return "", err
	}
	return path, os.Rename(f.Name(), path)
}

// paneBrowser is the BROWSER for this daemon's panes, "" for none.
func paneBrowser() string {
	if runtime.GOOS == "windows" {
		return ""
	}
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	path, err := writeLauncher(config.StateDir(), exe)
	if err != nil {
		log.Printf("panes get no BROWSER: %q", err)
		return ""
	}
	return path
}

// runOpenPage is pitwall open-page, the BROWSER of panes: it opens a page
// on the machine whose window shows this pane, else runs the opener that
// would have run without it, and returns that one's exit code. When no page
// opened it prints the URL and fails, so the tool that ran it goes on to
// its own instructions.
func runOpenPage(args []string, in io.Reader, out, errOut io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(errOut, "usage: pitwall open-page <url>")
		return 2
	}
	page := args[len(args)-1]
	fail := func(why string) {
		fmt.Fprintf(errOut, "pitwall: %s. Open this page in a browser:\n%s\n", why, page)
	}
	if os.Getenv(agentenv.Opening) != "" {
		fail("the system's opener runs pitwall's BROWSER again")
		return 1
	}
	if pane := os.Getenv("PITWALL_PANE"); pane != "" && len(args) == 1 && proto.CheckPageURL(page) == nil {
		switch a, err := askWindow(pane, page); {
		case err != nil:
			fail("no answer from the window that shows this pane")
			return 1
		case a.Opened:
			return 0
		case !a.Here:
			fail("the page did not open: " + a.Why)
			return 1
		}
	}
	code, err := openHere(args, in, out, errOut)
	if err != nil {
		fail(err.Error())
	} else if code != 0 && proto.CheckPageURL(page) == nil {
		fail("no browser opened the page")
	}
	return code
}

// askWindow asks the daemon for page and waits for its answer. It is Here
// for a daemon that is not there, is older or refuses; err means that a
// window may have the page and never answered.
func askWindow(pane, page string) (proto.PageOpened, error) {
	here := proto.PageOpened{Here: true}
	conn, err := dialCLI()
	if err != nil {
		return here, nil
	}
	defer conn.Close()
	if m, err := syncMsg(conn); err != nil || m.Level < proto.OpenPageLevel {
		return here, nil
	}
	if conn.socket.SetDeadline(time.Now().Add(pageWait)) != nil || conn.Send(proto.OpenPage{Pane: pane, URL: page}) != nil {
		return here, nil
	}
	for {
		m, err := conn.Recv()
		if err != nil {
			return proto.PageOpened{}, err
		}
		switch m := m.(type) {
		case proto.PageOpened:
			return m, nil
		case proto.Error:
			return here, nil
		}
	}
}

// openHere runs the system's opener on args and returns its exit code.
// BROWSER is gone from its environment: xdg-open runs BROWSER, which is
// this command.
func openHere(args []string, in io.Reader, out, errOut io.Writer) (int, error) {
	openers := []string{"xdg-open", "x-www-browser", "www-browser", "wslview"} // gh's list
	if runtime.GOOS == "darwin" {
		openers = []string{"open"}
	}
	for _, name := range openers {
		path, err := exec.LookPath(name)
		if err != nil {
			continue
		}
		cmd := exec.Command(path, args...)
		cmd.Env = append(slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "BROWSER=") }), agentenv.Opening+"=1")
		cmd.Stdin, cmd.Stdout, cmd.Stderr = in, out, errOut
		if err := cmd.Run(); err != nil {
			var exit *exec.ExitError
			if !errors.As(err, &exit) {
				return 1, errors.New("cannot run " + name)
			}
			if exit.ExitCode() < 0 { // killed by a signal
				return 1, nil
			}
			return exit.ExitCode(), nil
		}
		return 0, nil
	}
	return 1, errors.New("no browser here")
}
