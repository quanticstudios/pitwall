//go:build linux

package daemon

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

func writeFakeProc(t *testing.T, root string, pid, ppid, sid int, comm string, utime, stime, start, rssPages uint64, uid int, cgroup string) {
	t.Helper()
	dir := filepath.Join(root, fmt.Sprint(pid))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// /proc/<pid>/stat fields after "(comm)": state(0) ppid(1) pgrp(2) session(3) ... utime(11) stime(12) ... num_threads(17) ... starttime(19) vsize(20) rss(21)
	stat := fmt.Sprintf("%d (%s) R %d %d %d 0 0 0 0 0 0 0 %d %d 0 0 20 0 1 0 %d 0 %d\n",
		pid, comm, ppid, sid, sid, utime, stime, start, rssPages)
	if err := os.WriteFile(filepath.Join(dir, "stat"), []byte(stat), 0o644); err != nil {
		t.Fatal(err)
	}
	status := fmt.Sprintf("Name:\t%s\nUid:\t%d\t%d\t%d\t%d\n", comm, uid, uid, uid, uid)
	if err := os.WriteFile(filepath.Join(dir, "status"), []byte(status), 0o644); err != nil {
		t.Fatal(err)
	}
	if cgroup != "" {
		if err := os.WriteFile(filepath.Join(dir, "cgroup"), []byte("0::"+cgroup+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestLoadProcScannerGrouping(t *testing.T) {
	fakeProc := t.TempDir()
	origProc := procRoot
	procRoot = fakeProc
	t.Cleanup(func() { procRoot = origProc })

	uid := os.Getuid()
	writeUptime := func(sec float64) {
		if err := os.WriteFile(filepath.Join(fakeProc, "uptime"), []byte(fmt.Sprintf("%.2f 0.00\n", sec)), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Tab w1 owns session 100 (shell 100 -> claude 101 -> go test 102, plus detached child 103 whose ppid is 101).
	// External agent codex runs as pid 200 -> child cargo 201 outside pitwall.
	// Desktop app Chromium runs in a systemd scope as pid 300.
	// System daemon runs as root (uid 0) pid 400.
	owners := map[int]paneLoadOwner{
		100: {paneID: "p1", workspaceID: "w1", tabName: "api-server", agent: "claude"},
	}

	// Scan 1 at t=100s establishes baseline ticks.
	writeUptime(100)
	writeFakeProc(t, fakeProc, 100, 1, 100, "bash", 10, 0, 100, 100, uid, "")
	writeFakeProc(t, fakeProc, 101, 100, 100, "claude", 100, 0, 110, 500, uid, "")
	writeFakeProc(t, fakeProc, 102, 101, 100, "compile", 200, 0, 120, 400, uid, "")
	writeFakeProc(t, fakeProc, 103, 101, 103, "worker", 50, 0, 130, 100, uid, "")
	writeFakeProc(t, fakeProc, 200, 1, 200, "codex", 100, 0, 140, 300, uid, "")
	writeFakeProc(t, fakeProc, 201, 200, 200, "cargo", 100, 0, 150, 200, uid, "")
	writeFakeProc(t, fakeProc, 300, 1, 300, "chrome", 100, 0, 160, 1000, uid, "/user.slice/app-uwsm-chromium-1234.scope")
	writeFakeProc(t, fakeProc, 400, 1, 400, "journald", 100, 0, 170, 50, 0, "")

	sc := newLoadProcScanner()
	if got := sc.scan(owners, 4); len(got) != 0 {
		t.Fatalf("first scan returned %+v, want empty baseline", got)
	}

	// Scan 2 at t=105s (elapsed = 5s, 4 threads -> 2000 ticks = 100% of machine).
	// Tab w1: +10 + 100 + 600 + 90 = +800 ticks -> 800/100/5 = 1.6 cores -> 40% of 4 threads.
	// External codex: +50 + 350 = +400 ticks -> 0.8 cores -> 20% of 4 threads.
	// Chromium: +200 ticks -> 0.4 cores -> 10% of 4 threads.
	// System: +100 ticks -> 0.2 cores -> 5% of 4 threads.
	writeUptime(105)
	writeFakeProc(t, fakeProc, 100, 1, 100, "bash", 20, 0, 100, 100, uid, "")
	writeFakeProc(t, fakeProc, 101, 100, 100, "claude", 200, 0, 110, 500, uid, "")
	writeFakeProc(t, fakeProc, 102, 101, 100, "compile", 800, 0, 120, 400, uid, "")
	writeFakeProc(t, fakeProc, 103, 101, 103, "worker", 140, 0, 130, 100, uid, "")
	writeFakeProc(t, fakeProc, 200, 1, 200, "codex", 150, 0, 140, 300, uid, "")
	writeFakeProc(t, fakeProc, 201, 200, 200, "cargo", 450, 0, 150, 200, uid, "")
	writeFakeProc(t, fakeProc, 300, 1, 300, "chrome", 300, 0, 160, 1000, uid, "/user.slice/app-uwsm-chromium-1234.scope")
	writeFakeProc(t, fakeProc, 400, 1, 400, "journald", 200, 0, 170, 50, 0, "")

	got := sc.scan(owners, 4)
	if len(got) != 4 {
		t.Fatalf("got %d users %+v, want 4", len(got), got)
	}
	check := func(i int, kind model.LoadUserKind, name, ws, agent string, wantPct float64) {
		t.Helper()
		u := got[i]
		if u.Kind != kind || u.Name != name || u.WorkspaceID != ws || u.Agent != agent || math.Abs(u.CPUPct-wantPct) > 0.01 {
			t.Errorf("user[%d] = %+v, want kind=%v name=%q ws=%q agent=%q cpu=%.1f", i, u, kind, name, ws, agent, wantPct)
		}
	}
	check(0, model.LoadUserTab, "api-server", "w1", "claude", 40)
	check(1, model.LoadUserAgent, "codex", "", "codex", 20)
	check(2, model.LoadUserApp, "Chromium", "", "", 10)
	check(3, model.LoadUserSystem, "System", "", "", 5)
}

func TestServersShareLoadSnapshotButStopRechecks(t *testing.T) {
	d, sys := serversDaemon(t)
	orig := procRoot
	procRoot = t.TempDir()
	t.Cleanup(func() { procRoot = orig })
	if err := os.WriteFile(filepath.Join(procRoot, "uptime"), []byte("100 0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	writeFakeProc(t, procRoot, 10, 1, 10, "zsh", 0, 0, 1, 1, os.Getuid(), "")
	writeFakeProc(t, procRoot, 11, 10, 10, "npm", 0, 0, 1, 1, os.Getuid(), "")
	writeFakeProc(t, procRoot, 12, 11, 10, "node", 0, 0, 2, 1, os.Getuid(), "")
	d.o.loadSampler = newLinuxLoadSampler()
	d.o.loadSampler.readProcs(nil, 1)
	// The live table no longer has the server by the time the panel polls.
	sys.mu.Lock()
	delete(sys.table, 12)
	sys.mu.Unlock()
	d.checkServers()
	if got := d.state().Servers["w1"]; len(got) != 1 || got[0].PID != 12 {
		t.Fatalf("server poll missed the load snapshot: %+v", got)
	}
	d.serverStop(t.Context(), proto.ServerStop{Workspace: "w1", PID: 12, Port: 3000})
	if len(sys.signals) != 0 || len(d.state().Servers["w1"]) != 0 {
		t.Fatal("stop used stale process data")
	}
}
