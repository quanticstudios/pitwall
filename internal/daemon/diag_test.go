package daemon

import (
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
