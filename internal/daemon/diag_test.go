package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/errlog"
	"github.com/quanticstudios/pitwall/internal/timelog"
	"github.com/quanticstudios/pitwall/internal/web"
)

// TestParseDoctor: each line of pitwall doctor is one check, a fix line
// belongs to the check above it.
func TestParseDoctor(t *testing.T) {
	out := "info pitwall 0.31.0\nok   pitwall on PATH: /usr/bin/pitwall\nFAIL hooks: ~/.claude/settings.json needs: added Stop\n     fix: pitwall hooks install\nwarn pitwall-core is 0.30 and this pitwall is 0.31\n     fix: pitwall-core update\nok   config: ~/.config/pitwall/config.toml\n"
	want := []web.DoctorCheck{
		{Status: "info", Text: "pitwall 0.31.0"},
		{Status: "ok", Text: "pitwall on PATH: /usr/bin/pitwall"},
		{Status: "fail", Text: "hooks: ~/.claude/settings.json needs: added Stop", Fix: "pitwall hooks install"},
		{Status: "warn", Text: "pitwall-core is 0.30 and this pitwall is 0.31", Fix: "pitwall-core update"},
		{Status: "ok", Text: "config: ~/.config/pitwall/config.toml"},
	}
	if got := parseDoctor(out); !reflect.DeepEqual(got, want) {
		t.Errorf("parseDoctor:\n%+v\nwant\n%+v", got, want)
	}
}

// TestDiagLogs: the logs' reads see what the daemon wrote, and a daemon
// without logs reads none.
func TestDiagLogs(t *testing.T) {
	dir := t.TempDir()
	errs, err := errlog.Open(filepath.Join(dir, "errors.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	timing, err := timelog.Open(filepath.Join(dir, "timing.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	errs.Add(errlog.Event{T: now, Kind: errlog.Command, Command: "make", Output: "no rule", Exit: 2})
	timing.Add(timelog.Event{T: now, Kind: "turn", Ms: 10})
	errs.Close(time.Second)
	timing.Close(time.Second)
	h := ctlHub{&Daemon{o: Options{Errors: errs, Timing: timing}}}
	if evs, err := h.ErrorLog(now.Add(-time.Minute)); err != nil || len(evs) != 1 || evs[0].Command != "make" {
		t.Errorf("ErrorLog: %v %+v", err, evs)
	}
	if evs, err := h.TimeLog(now.Add(-time.Minute)); err != nil || len(evs) != 1 || evs[0].Ms != 10 {
		t.Errorf("TimeLog: %v %+v", err, evs)
	}
	if evs, err := h.ErrorLog(now.Add(time.Minute)); err != nil || len(evs) != 0 {
		t.Errorf("ErrorLog after since: %v %+v", err, evs)
	}
	none := ctlHub{&Daemon{}}
	if evs, err := none.ErrorLog(time.Time{}); err != nil || len(evs) != 0 {
		t.Errorf("ErrorLog without a log: %v %+v", err, evs)
	}
	if evs, err := none.TimeLog(time.Time{}); err != nil || len(evs) != 0 {
		t.Errorf("TimeLog without a log: %v %+v", err, evs)
	}
	if ka := none.KeepAwake(); ka != (web.KeepAwake{}) {
		t.Errorf("KeepAwake without the options: %+v", ka)
	}
}

// fakeDoctor is this test binary run as pitwall doctor, which ctlHub.Doctor
// starts when doctorExe names it.
func fakeDoctor(mode string) int {
	fmt.Print("info pitwall test\nok   daemon: v1\n")
	switch mode {
	case "ok":
		return 0
	case "fail":
		fmt.Print("FAIL hooks: ~/.claude/settings.json needs: added Stop\n     fix: pitwall hooks install\n")
		return 1
	case "exit1": // exit 1 without a failed check: not doctor's finding
		return 1
	case "hang":
		time.Sleep(time.Minute)
	}
	return 2 // "crash": a panic's exit, after part of the output
}

// runFakeDoctor makes ctlHub.Doctor run fakeDoctor in mode.
func runFakeDoctor(t *testing.T, mode string) {
	t.Setenv("PITWALL_FAKE_DOCTOR", mode)
	old := doctorExe
	doctorExe = func() (string, error) { return os.Args[0], nil }
	t.Cleanup(func() { doctorExe = old })
}

// TestDoctorProcess: doctor's checks come back when it passes and when a
// check fails; any other exit is an error, never a partial list.
func TestDoctorProcess(t *testing.T) {
	h := ctlHub{&Daemon{}}
	runFakeDoctor(t, "ok")
	if checks, err := h.Doctor(t.Context()); err != nil || len(checks) != 2 || checks[1] != (web.DoctorCheck{Status: "ok", Text: "daemon: v1"}) {
		t.Errorf("passing doctor: %v %+v", err, checks)
	}
	runFakeDoctor(t, "fail")
	checks, err := h.Doctor(t.Context())
	if err != nil || len(checks) != 3 || checks[2] != (web.DoctorCheck{Status: "fail", Text: "hooks: ~/.claude/settings.json needs: added Stop", Fix: "pitwall hooks install"}) {
		t.Errorf("failing check: %v %+v", err, checks)
	}
	for _, mode := range []string{"crash", "exit1"} {
		runFakeDoctor(t, mode)
		if checks, err := h.Doctor(t.Context()); err == nil || checks != nil {
			t.Errorf("%s: %v %+v, want an error and no checks", mode, err, checks)
		}
	}
}

// TestDoctorOncePerDaemon: every transport's ctlHub shares one guard, so a
// second doctor anywhere while one runs is busy.
func TestDoctorOncePerDaemon(t *testing.T) {
	d := &Daemon{}
	runFakeDoctor(t, "hang")
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { _, err := ctlHub{d}.Doctor(ctx); done <- err }()
	for !d.doctoring.Load() {
		time.Sleep(time.Millisecond)
	}
	if _, err := (ctlHub{d}).Doctor(t.Context()); !errors.Is(err, web.ErrDoctorBusy) {
		t.Errorf("second doctor: %v, want ErrDoctorBusy", err)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("canceled doctor: %v", err)
	}
	runFakeDoctor(t, "ok")
	if _, err := (ctlHub{d}).Doctor(t.Context()); err != nil {
		t.Errorf("doctor after the first ended: %v", err)
	}
}
