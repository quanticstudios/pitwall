//go:build unix

package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/proto"
)

// TestUpdateDrill is the release drill. It builds this pitwall, or under
// nogui this pitwall-core, as v0.0.1 and v0.0.2, serves v0.0.2 as the
// latest release, and starts v0.0.1's daemon in temporary directories with
// an agent TUI, a dev server and a test loop in panes. Then it runs
// v0.0.1's update. In "handoff" all three must keep running under v0.0.2's
// daemon, with their screens and scrollback. In "refused" the release's
// daemon refuses the handoff, and the update must fail naming update
// --restart while v0.0.1's daemon keeps serving and all three keep running.
// In "explicit restart" update --restart must restart the daemon. The
// "back" runs start v0.0.2's daemon and run v0.0.2's update --version
// v0.0.1, an older release that a plain update would not install: it hands
// over, a refusal keeps v0.0.2's daemon, and --restart forces it.
func TestUpdateDrill(t *testing.T) {
	bins := t.TempDir()
	// Model a release without --version at the previous protocol level,
	// than just relabeling this checkout. A refused downgrade's retry then
	// runs an updater that cannot understand the flag we used to install it.
	replace := make(map[string]string)
	for file, change := range map[string]func([]byte) []byte{
		"../../internal/proto/proto.go": func(b []byte) []byte {
			return bytes.Replace(b, fmt.Appendf(nil, "const Level = %d", proto.Level), fmt.Appendf(nil, "const Level = %d", proto.Level-1), 1)
		},
		"update.go": func(b []byte) []byte {
			const signature = "func updateArgs(args []string) (restart bool, tag string, err error) {"
			return bytes.Replace(b, []byte(signature), []byte(signature+`
	for _, arg := range args {
		if arg == "--version" { return false, "", errors.New("usage: pitwall update [--restart]") }
	}`), 1)
		},
	} {
		source, err := filepath.Abs(file)
		if err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(source)
		if err != nil {
			t.Fatal(err)
		}
		changed := change(b)
		if bytes.Equal(b, changed) {
			t.Fatalf("old release fixture did not change %s", file)
		}
		replacement := filepath.Join(bins, filepath.Base(file))
		if err := os.WriteFile(replacement, changed, 0o600); err != nil {
			t.Fatal(err)
		}
		replace[source] = replacement
	}
	data, err := json.Marshal(map[string]any{"Replace": replace})
	if err != nil {
		t.Fatal(err)
	}
	overlay := filepath.Join(bins, "old-release.json")
	if err := os.WriteFile(overlay, data, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"v0.0.1", "v0.0.2"} {
		var flags []string
		if v == "v0.0.1" {
			flags = []string{"-overlay", overlay}
		}
		buildPitwall(t, filepath.Join(bins, v), v, binName != "pitwall", flags...)
	}
	run := drillRun{daemon: filepath.Join(bins, "v0.0.1"), release: filepath.Join(bins, "v0.0.2"), tag: "v0.0.2", flavor: binName}
	back := drillRun{daemon: run.release, release: run.daemon, tag: "v0.0.1", flavor: binName, version: true}
	refused, restart := run, run
	refused.refuse = true
	restart.refuse, restart.restart = true, true
	backRefused, backRestart := back, back
	backRefused.refuse = true
	backRestart.refuse, backRestart.restart = true, true
	for _, c := range []struct {
		name string
		run  drillRun
	}{
		{"handoff", run}, {"refused", refused}, {"explicit restart", restart},
		{"back", back}, {"back refused", backRefused}, {"back restart", backRestart},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			drill(t, c.run)
		})
	}
}

// TestReleaseHandoff checks updates in both directions between this
// checkout and the last release. The handoff CI job sets
// PITWALL_BASELINE to the release's Linux binary and fails on a skip.
func TestReleaseHandoff(t *testing.T) {
	base := os.Getenv("PITWALL_BASELINE")
	if base == "" {
		t.Skip("PITWALL_BASELINE names no release binary")
	}
	bins := t.TempDir()
	desktop := filepath.Join(bins, "pitwall")
	desktopRefused := filepath.Join(bins, "pitwall-refused")
	core, coreOld := filepath.Join(bins, "pitwall-core"), filepath.Join(bins, "pitwall-core-v0.0.1")
	buildPitwall(t, desktop, "v99.0.0", false)
	buildRefusingPitwall(t, desktopRefused)
	buildPitwall(t, core, "v99.0.0", true)
	buildPitwall(t, coreOld, "v0.0.1", true)
	// a: the release's update installs this desktop build and hands over.
	t.Run("release-update", func(t *testing.T) {
		t.Parallel()
		drill(t, drillRun{daemon: base, release: desktop, tag: "v99.0.0", flavor: "pitwall"})
	})
	// b: this build refuses the handoff; the release's update keeps its
	// daemon serving and fails, as every release since v0.2.14 does.
	t.Run("release-update-refused", func(t *testing.T) {
		t.Parallel()
		drill(t, drillRun{daemon: base, release: desktop, tag: "v99.0.0", flavor: "pitwall", refuse: true})
	})
	// c: the migration path. This build replaces the release's binary, as
	// get.sh does, and its update meets a refused handoff: the release's
	// daemon keeps serving and every program keeps running.
	t.Run("migration-refused", func(t *testing.T) {
		t.Parallel()
		drill(t, drillRun{daemon: base, updater: desktopRefused, release: desktopRefused, tag: "v99.0.0", flavor: "pitwall", refuse: true})
	})
	// d: pitwall-core's update fetches the core archive and hands the
	// release's daemon over to it.
	t.Run("core-update", func(t *testing.T) {
		t.Parallel()
		drill(t, drillRun{daemon: base, updater: coreOld, release: core, tag: "v99.0.0", flavor: "pitwall-core"})
	})
	t.Run("downgrade", func(t *testing.T) {
		t.Parallel()
		out, err := exec.Command(base, "--version").Output()
		if err != nil {
			t.Fatal(err)
		}
		tag, isCore := strings.CutSuffix(strings.TrimPrefix(strings.TrimSpace(string(out)), "pitwall "), " (core)")
		daemon := desktop
		if isCore {
			daemon = core
		}
		drill(t, drillRun{daemon: daemon, release: base, tag: tag, flavor: filepath.Base(daemon), version: true})
	})
}

// buildPitwall builds this checkout as version into out; with core, as
// pitwall-core, whatever GOFLAGS says.
func buildPitwall(t *testing.T, out, version string, core bool, flags ...string) {
	t.Helper()
	args := []string{"build", "-o", out, "-ldflags", "-X main.version=" + version}
	if core {
		args = append(args, "-tags", "nogui")
	}
	args = append(args, flags...)
	cmd := exec.Command("go", append(args, ".")...)
	if core {
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build %s: %v\n%s", version, err, out)
	}
}

// buildRefusingPitwall builds a candidate with an incompatible handoff
// protocol. A shell wrapper cannot simulate refusal once preinstalled:
// os.Executable inside its exec'd binary bypasses the wrapper.
func buildRefusingPitwall(t *testing.T, out string) {
	t.Helper()
	source, err := filepath.Abs("../../internal/daemon/handoff.go")
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	replacement := filepath.Join(dir, "handoff.go")
	changed := regexp.MustCompile(`const handoffVersion = \d+`).ReplaceAll(b, []byte("const handoffVersion = 999"))
	if bytes.Equal(b, changed) {
		t.Fatal("handoff version fixture did not change the protocol")
	}
	if err := os.WriteFile(replacement, changed, 0o600); err != nil {
		t.Fatal(err)
	}
	overlay := filepath.Join(dir, "overlay.json")
	data, err := json.Marshal(map[string]any{"Replace": map[string]string{source: replacement}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(overlay, data, 0o600); err != nil {
		t.Fatal(err)
	}
	buildPitwall(t, out, "v99.0.0", false, "-overlay", overlay)
}

// drillRun is one update the drill runs.
type drillRun struct {
	daemon string // a binary whose daemon serves the panes first; it runs the update unless updater is set
	// updater runs the update instead, installed as flavor once the panes
	// run: next to daemon as pitwall-core, or over it as pitwall. When it is
	// release, the latest build is already installed, as after get.sh.
	updater string
	release string // the binary served as release tag, in flavor's archive
	tag     string
	flavor  string // pitwall or pitwall-core
	refuse  bool   // the release's daemon refuses the handoff
	restart bool   // run update --restart
	version bool   // run update --version tag
}

func drill(t *testing.T, r drillRun) {
	dir := t.TempDir()
	// why: a socket path must fit in 104 bytes on macOS, and $TMPDIR there is long.
	run, err := os.MkdirTemp("/tmp", "pwdrill")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(run) })
	// why: the daemon rewrites installed agent skills at start; an older
	// release's daemon would write its own over the real ones.
	// Every process gets this environment through its exec.Cmd, not
	// t.Setenv, so runs can go in parallel; a later entry wins in exec.
	d := &drillDir{dir: dir, sock: filepath.Join(run, "pitwall", "pitwall.sock"), env: os.Environ()}
	for k, v := range map[string]string{
		"HOME": filepath.Join(dir, "home"), "XDG_STATE_HOME": filepath.Join(dir, "state"),
		"XDG_DATA_HOME": filepath.Join(dir, "data"), "PITWALL_ATTACH": "",
		"XDG_CONFIG_HOME": filepath.Join(dir, "config"), "XDG_CACHE_HOME": filepath.Join(dir, "cache"),
		"CLAUDE_CONFIG_DIR": filepath.Join(dir, "claude"), "CODEX_HOME": filepath.Join(dir, "codex"),
		"PI_CODING_AGENT_DIR": filepath.Join(dir, "pi"), "OPENCODE_CONFIG_DIR": filepath.Join(dir, "opencode"),
		"XDG_RUNTIME_DIR": run, "SHELL": "/bin/sh", "PITWALL_SOCKET": "", "PITWALL_PANE": "",
	} {
		d.env = append(d.env, k+"="+v)
	}
	release := r.release
	refusal := "drill: the release refuses"
	if r.refuse && r.updater == r.release {
		refusal = "handoff request" // preinstalled candidate has another handoffVersion
	} else if r.refuse {
		release = filepath.Join(dir, "refusing")
		script := `#!/bin/sh
if [ "$2" = --handoff ]; then printf 'drill: the release refuses' >&3; exit 1; fi
if [ "$1" = daemon ] && [ "$XDG_RUNTIME_DIR" = "$DRILL_RUN" ]; then
  echo ready > "$DRILL_RUN/restarting"
  while [ ! -f "$DRILL_RUN/continue" ]; do sleep 0.02; done
fi
exec ` + r.release + " \"$@\"\n"
		if r.restart {
			d.env = append(d.env, "DRILL_RUN="+run)
		}
		if err := os.WriteFile(release, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	d.env = append(d.env, "PITWALL_UPDATE_URL="+serveRelease(t, r.flavor, r.tag, release)+"/releases/latest")

	// install renames, as get.sh does, so it can replace a running binary.
	install := func(src, name string) string {
		t.Helper()
		bin := filepath.Join(dir, "bin", name)
		os.MkdirAll(filepath.Dir(bin), 0o755)
		// why: cp holds the write fd, not this process; a parallel run's
		// fork would inherit ours and fail an exec of bin with ETXTBSY.
		if out, err := exec.Command("cp", src, bin+".new").CombinedOutput(); err != nil {
			t.Fatalf("cp %s: %v\n%s", src, err, out)
		}
		if err := os.Rename(bin+".new", bin); err != nil {
			t.Fatal(err)
		}
		return bin
	}
	// bin serves the panes until the update, upd runs it and serves them after.
	bin := install(r.daemon, r.flavor)
	if r.updater != "" {
		bin = install(r.daemon, "pitwall")
	}
	daemonLog, err := os.Create(filepath.Join(dir, "daemon.out"))
	if err != nil {
		t.Fatal(err)
	}
	defer daemonLog.Close()
	old := exec.Command(bin, "daemon")
	old.Env = d.env
	old.Stdout, old.Stderr = daemonLog, daemonLog
	if err := old.Start(); err != nil {
		t.Fatal(err)
	}
	go old.Wait()
	var pids []int // every process to end: the daemons, then the panes'
	t.Cleanup(func() {
		if b, err := os.ReadFile(d.sock + ".lock"); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
				pids = append([]int{pid}, pids...)
			}
		}
		pids = append([]int{old.Process.Pid}, pids...)
		for _, pid := range pids {
			syscall.Kill(pid, syscall.SIGTERM)
		}
		// The daemons save their state on the way out, into dir.
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if syscall.Kill(pids[0], 0) != nil && syscall.Kill(pids[1], 0) != nil {
				break
			}
		}
		if t.Failed() {
			logs, _ := os.ReadFile(filepath.Join(dir, "state", "pitwall", "daemon.log"))
			crash, _ := os.ReadFile(filepath.Join(dir, "state", "pitwall", "crash.log"))
			t.Logf("daemon.log:\n%s\ncrash.log:\n%s", logs, crash)
		}
	})
	until(t, "the daemon to listen", func() bool {
		c, err := net.Dial("unix", d.sock)
		if err == nil {
			c.Close()
		}
		return err == nil
	})

	tui := `echo $$ > tui.pid; printf '\033[?1049h\033[H\033[1mClaude Code\033[0m drill\r\n'; i=0; while :; do i=$((i+1)); printf '\033[3;1Hturn %d ' $i; sleep 0.1; done`
	// Fill the scrollback immediately, then keep producing output so the
	// checks after the update still prove that the same loop is running.
	loop := `echo $$ > loop.pid; i=0; while :; do i=$((i+1)); echo "test run $i ok"; if [ "$i" -ge 80 ]; then sleep 0.05; fi; done`
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	server := "exec env PITWALL_DRILL_SERVE=server.addr " + self
	for name, script := range map[string]string{"agent": tui, "loop": loop, "server": server} {
		pitwall(t, bin, d, "new", "-d", "-n", name, "--", "sh", "-c", script)
	}
	tuiPID, loopPID := pidFile(t, dir, "tui.pid"), pidFile(t, dir, "loop.pid")
	addr, serverPID := serverFile(t, dir)
	pids = append(pids, tuiPID, loopPID, serverPID)
	loopPane := drillPane(t, bin, d, "loop")
	until(t, "the loop to scroll", func() bool { return found(t, d.sock, loopPane, "test run 80 ok") })
	if !found(t, d.sock, loopPane, "test run 1 ok") {
		t.Fatal("the loop's first line is not in its scrollback before the update")
	}
	before := get(t, addr)
	turn := counter(t, bin, d, "agent", `turn (\d+)`)
	original, err := drillDoctor(d.sock)
	if err != nil {
		t.Fatalf("ask the original daemon its build: %v", err)
	}

	upd := bin
	if r.updater != "" {
		upd = install(r.updater, r.flavor)
	}
	args := []string{"update"}
	if r.restart {
		args = append(args, "--restart")
	}
	if r.version {
		args = append(args, "--version", r.tag)
	}
	cmd := exec.Command(upd, args...)
	cmd.Env = d.env
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if r.restart {
		func() {
			defer os.WriteFile(filepath.Join(run, "continue"), nil, 0600)
			until(t, "restart between daemons", func() bool { _, err := os.Stat(filepath.Join(run, "restarting")); return err == nil })
			checkStateOwner(t, r.release, d, cmd.Process.Pid)
		}()
	}
	err = cmd.Wait()
	out := output.Bytes()
	kept := r.refuse && !r.restart // the update keeps the old daemon and fails
	if (err != nil) != kept {
		t.Fatalf("pitwall %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	t.Logf("pitwall %s:\n%s", strings.Join(args, " "), out)
	installed := "Installed " + r.flavor + " " + r.tag + " over "
	if r.updater == r.release {
		installed = "pitwall " + r.tag + " is the latest release."
		if strings.Contains(string(out), "Installed ") {
			t.Error("migration update installed again after the installer had replaced the binary")
		}
	}
	if want := installed; !strings.Contains(string(out), want) {
		t.Errorf("pitwall update did not say %q", want)
	}
	want := "pitwall " + r.tag + "\n"
	if r.flavor == "pitwall-core" {
		want = "pitwall " + r.tag + " (core)\n"
	}
	if v := pitwall(t, upd, d, "--version"); v != want {
		t.Errorf("the installed %s says %q, want %q", r.flavor, v, want)
	}
	if kept {
		again := r.flavor + " update --restart restarts it"
		if r.version {
			again = r.flavor + " update --restart --version " + r.tag + " restarts it"
		}
		for _, want := range []string{"could not take over (", refusal, "The old daemon keeps serving", again} {
			if !strings.Contains(string(out), want) {
				t.Errorf("pitwall update did not say %q", want)
			}
		}
		if err := syscall.Kill(old.Process.Pid, 0); err != nil {
			t.Errorf("the old daemon (pid %d) stopped: %v", old.Process.Pid, err)
		}
		for name, pid := range map[string]int{"agent": tuiPID, "loop": loopPID, "server": serverPID} {
			if err := syscall.Kill(pid, 0); err != nil {
				t.Errorf("%s (pid %d) stopped in the update: %v", name, pid, err)
			}
		}
		if after := get(t, addr); after <= before {
			t.Errorf("the dev server answered %d after %d", after, before)
		}
		m, err := drillDoctor(d.sock)
		if err != nil || m.Build != original.Build {
			t.Fatalf("retained daemon: build %q, err %v; want %q", m.Build, err, original.Build)
		}
		// Use the original executable: the installed one has been replaced.
		// Reading advancing output proves the daemon still serves its panes,
		// rather than merely leaving their processes alive while frozen.
		n := counter(t, r.daemon, d, "loop", `test run (\d+) ok`)
		until(t, "the retained daemon to read new loop output", func() bool {
			return counter(t, r.daemon, d, "loop", `test run (\d+) ok`) > n
		})
		until(t, "the retained daemon to read new agent output", func() bool {
			return counter(t, r.daemon, d, "agent", `turn (\d+)`) > turn
		})
		if !found(t, d.sock, loopPane, "test run 1 ok") {
			t.Error("the retained daemon lost the loop's scrollback")
		}
		if r.version {
			if !strings.Contains(string(out), "reinstall an updater that supports --version without touching the daemon") {
				t.Fatal("the refused downgrade gave no recovery for a release without --version")
			}
			// The installed old release cannot run the suggested retry. Put a
			// capable updater back, as the install script does without touching
			// the daemon, then request the downgrade and restart together.
			retryCmd := func() *exec.Cmd {
				c := exec.Command(upd, "update", "--restart", "--version", r.tag)
				c.Env = d.env
				return c
			}
			if retry, err := retryCmd().CombinedOutput(); err == nil || !bytes.Contains(retry, []byte("usage:")) {
				t.Fatalf("old updater accepted --version: %v\n%s", err, retry)
			}
			install(r.daemon, r.flavor)
			if retry, err := retryCmd().CombinedOutput(); err != nil || !bytes.Contains(retry, []byte("The daemon restarted.")) {
				t.Fatalf("forced downgrade after restoring updater: %v\n%s", err, retry)
			}
			until(t, "the forced downgrade to run "+r.tag, func() bool {
				m, err := drillDoctor(d.sock)
				return err == nil && m.Build == r.tag && m.Level == proto.Level-1
			})
			until(t, "the forced downgrade to stop the loop", func() bool { return syscall.Kill(loopPID, 0) != nil })
		}
		return
	}
	until(t, "the daemon to run "+r.tag, func() bool {
		m, err := drillDoctor(d.sock)
		return err == nil && m.Build == r.tag
	})

	var owner int
	until(t, "replacement daemon pid", func() bool {
		b, _ := os.ReadFile(d.sock + ".lock")
		owner, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		return owner > 1 && owner != old.Process.Pid
	})
	// The baseline release may predate the state folder lock.
	if r.release != os.Getenv("PITWALL_BASELINE") {
		checkStateOwner(t, upd, d, owner)
	}

	if r.refuse {
		for _, want := range []string{"could not take over (drill: the release refuses)", "The daemon restarted."} {
			if !strings.Contains(string(out), want) {
				t.Errorf("pitwall update did not say %q", want)
			}
		}
		until(t, "the restart to end the loop", func() bool { return syscall.Kill(loopPID, 0) != nil })
		return
	}
	if !strings.Contains(string(out), "The new daemon took over; every program in a pane kept running.") {
		t.Error("pitwall update did not say the new daemon took over")
	}
	for name, pid := range map[string]int{"agent": tuiPID, "loop": loopPID, "server": serverPID} {
		if err := syscall.Kill(pid, 0); err != nil {
			t.Errorf("%s (pid %d) stopped in the update: %v", name, pid, err)
		}
	}
	if pidFile(t, dir, "loop.pid") != loopPID {
		t.Error("the loop started again")
	}
	if after := get(t, addr); after <= before {
		t.Errorf("the dev server answered %d after %d", after, before)
	}
	if !found(t, d.sock, loopPane, "test run 1 ok") {
		t.Error("the loop's first line left its scrollback in the update")
	}
	n := counter(t, upd, d, "loop", `test run (\d+) ok`)
	until(t, "the loop to keep running", func() bool { return counter(t, upd, d, "loop", `test run (\d+) ok`) > n })
	until(t, "the agent to keep drawing", func() bool { return counter(t, upd, d, "agent", `turn (\d+)`) > turn })
	if screen := pitwall(t, upd, d, "read", "agent", "--screen"); !strings.Contains(screen, "Claude Code drill") {
		t.Errorf("the agent's screen lost its header:\n%s", screen)
	}
}

// serveRelease serves bin as release tag in flavor's Linux or macOS
// archive, the way GitHub serves releases to update.Check and
// update.Install, and returns the server's URL. Only that archive is
// there, so an update that asks for the other flavor fails.
func serveRelease(t *testing.T, flavor, tag, bin string) string {
	arc := releaseArchive(t, flavor, bin)
	name := fmt.Sprintf("%s_%s_%s.tar.gz", flavor, runtime.GOOS, runtime.GOARCH)
	sum := sha256.Sum256(arc)
	files := map[string][]byte{
		"/releases/download/" + tag + "/" + name:       arc,
		"/releases/download/" + tag + "/checksums.txt": fmt.Appendf(nil, "%x  %s\n", sum, name),
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/releases/latest" {
			http.Redirect(w, r, "/releases/tag/"+tag, http.StatusFound)
			return
		}
		if b, ok := files[r.URL.Path]; ok {
			w.Write(b)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// archives holds each binary's release archive by flavor and path: the
// drill serves the same two builds in run after run.
var archives = struct {
	sync.Mutex
	m map[[2]string][]byte
}{m: map[[2]string][]byte{}}

// releaseArchive is bin as the only file, named flavor, of a .tar.gz.
func releaseArchive(t *testing.T, flavor, bin string) []byte {
	t.Helper()
	archives.Lock()
	defer archives.Unlock()
	if arc, ok := archives.m[[2]string{flavor, bin}]; ok {
		return arc
	}
	data, err := os.ReadFile(bin)
	if err != nil {
		t.Fatal(err)
	}
	var arc bytes.Buffer
	// Stored, not deflated: deflating a 70 MB binary took seconds a run.
	zw, err := gzip.NewWriterLevel(&arc, gzip.NoCompression)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(zw)
	tw.WriteHeader(&tar.Header{Name: flavor, Mode: 0o755, Size: int64(len(data)), Typeflag: tar.TypeReg})
	tw.Write(data)
	tw.Close()
	zw.Close()
	archives.m[[2]string{flavor, bin}] = arc.Bytes()
	return arc.Bytes()
}

// serveDrill is the drill's dev server: it writes its address and pid to
// file, then answers each request with how many it has answered.
func serveDrill(file string) int {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Println(err)
		return 1
	}
	if err := os.WriteFile(file, fmt.Appendf(nil, "%s %d", ln.Addr(), os.Getpid()), 0o600); err != nil {
		fmt.Println(err)
		return 1
	}
	n := 0
	http.Serve(ln, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		fmt.Printf("GET %s %d\n", r.URL.Path, n)
		fmt.Fprint(w, n)
	}))
	return 1
}

// drillDir is one drill run's folder, its daemon's socket and the
// environment every process of the run gets.
type drillDir struct {
	dir, sock string
	env       []string
}

// pitwall runs bin with args in d and returns what it prints.
func pitwall(t *testing.T, bin string, d *drillDir, args ...string) string {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Dir, cmd.Env = d.dir, d.env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("pitwall %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return string(out)
}

// drillPane is the id of tab title's pane.
func drillPane(t *testing.T, bin string, d *drillDir, title string) string {
	t.Helper()
	var tabs []struct {
		Title string
		Panes []struct{ ID string } `json:"pane_list"`
	}
	if err := json.Unmarshal([]byte(pitwall(t, bin, d, "ls", "--json")), &tabs); err != nil {
		t.Fatal(err)
	}
	for _, tab := range tabs {
		if tab.Title == title && len(tab.Panes) > 0 {
			return tab.Panes[0].ID
		}
	}
	t.Fatalf("no tab %s", title)
	return ""
}

// drillDial connects to the daemon at sock as a CLI client.
func drillDial(sock string) (*cliConn, error) {
	nc, err := net.DialTimeout("unix", sock, 5*time.Second)
	if err != nil {
		return nil, err
	}
	return hello(nc, "cli")
}

// drillDoctor asks the daemon at sock its state, as doctorDaemon does.
func drillDoctor(sock string) (proto.StateMsg, error) {
	conn, err := drillDial(sock)
	if err != nil {
		return proto.StateMsg{}, err
	}
	defer conn.Close()
	return syncMsg(conn)
}

// found reports whether pane's scrollback or screen holds query.
func found(t *testing.T, sock, pane, query string) bool {
	t.Helper()
	conn, err := drillDial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.Send(proto.Search{Pane: pane, Query: query}); err != nil {
		t.Fatal(err)
	}
	for {
		m, err := conn.Recv()
		if err != nil {
			t.Fatal(err)
		}
		switch m := m.(type) {
		case proto.SearchResult:
			return len(m.Matches) > 0
		case proto.Error:
			t.Fatal(m.Message)
		}
	}
}

// counter is the last number re matches on tab's screen, 0 for none.
func counter(t *testing.T, bin string, d *drillDir, tab, re string) int {
	t.Helper()
	ms := regexp.MustCompile(re).FindAllStringSubmatch(pitwall(t, bin, d, "read", tab, "--screen"), -1)
	if len(ms) == 0 {
		return 0
	}
	n, _ := strconv.Atoi(ms[len(ms)-1][1])
	return n
}

func get(t *testing.T, addr string) int {
	t.Helper()
	resp, err := http.Get("http://" + addr)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	n, err := strconv.Atoi(string(b))
	if err != nil {
		t.Fatalf("dev server: %q", b)
	}
	return n
}

func pidFile(t *testing.T, dir, name string) int {
	t.Helper()
	var pid int
	until(t, name, func() bool {
		b, _ := os.ReadFile(filepath.Join(dir, name))
		pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		return pid > 0
	})
	return pid
}

func serverFile(t *testing.T, dir string) (addr string, pid int) {
	t.Helper()
	until(t, "the dev server", func() bool {
		b, _ := os.ReadFile(filepath.Join(dir, "server.addr"))
		_, err := fmt.Sscan(string(b), &addr, &pid)
		return err == nil
	})
	return addr, pid
}

// until waits up to 20 seconds for ok.
func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// A different runtime directory gives a second daemon its own socket.
func checkStateOwner(t *testing.T, bin string, d *drillDir, pid int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	second := exec.CommandContext(ctx, bin, "daemon")
	second.Env = append(d.env, "XDG_RUNTIME_DIR="+filepath.Join(filepath.Dir(filepath.Dir(d.sock)), "other"))
	out, err := second.CombinedOutput()
	if err == nil || ctx.Err() != nil {
		t.Fatalf("second daemon did not refuse startup: %v, %s", err, out)
	}
	for _, want := range []string{filepath.Join(d.dir, "state", "pitwall"), strconv.Itoa(pid), d.sock} {
		if !bytes.Contains(out, []byte(want)) {
			t.Errorf("refusal %q missing %q", out, want)
		}
	}
}

func TestDaemonStateLock(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "pwlock")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	bin := filepath.Join(dir, "pitwall-core")
	buildPitwall(t, bin, "v0.0.1", true)
	d := &drillDir{dir: dir, sock: filepath.Join(dir, "pitwall", "pitwall.sock"), env: []string{
		"HOME=" + dir, "XDG_STATE_HOME=" + filepath.Join(dir, "state"),
		"XDG_DATA_HOME=" + dir, "XDG_CONFIG_HOME=" + dir, "XDG_CACHE_HOME=" + dir,
		"XDG_RUNTIME_DIR=" + dir, "PATH=" + os.Getenv("PATH"), "PITWALL_TEST_OFFLINE=1",
	}}
	for range 2 {
		first := exec.CommandContext(t.Context(), bin, "daemon")
		first.Env = d.env
		first.Stderr = os.Stderr
		if err := first.Start(); err != nil {
			t.Fatal(err)
		}
		func() {
			defer first.Wait()
			defer first.Process.Kill()
			until(t, "daemon to serve", func() bool { _, err := drillDoctor(d.sock); return err == nil })
			if _, err := os.Stat(filepath.Join(dir, "state", "pitwall", "daemon.log")); err != nil {
				t.Fatal(err)
			}
			checkStateOwner(t, bin, d, first.Process.Pid)
		}()
	}
}
