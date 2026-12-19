package daemon

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/errlog"
	"github.com/quanticstudios/pitwall/internal/timelog"
	"github.com/quanticstudios/pitwall/internal/web"
)

var _ web.Diagnostics = ctlHub{}

// Doctor runs this pitwall's doctor in a process of its own, so a check
// that hangs or panics cannot take the daemon with it.
func (h ctlHub) Doctor(ctx context.Context) ([]web.DoctorCheck, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, self, "doctor")
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if _, failed := errors.AsType[*exec.ExitError](err); failed && ctx.Err() == nil {
		err = nil // doctor exits 1 when a check failed
	}
	if err != nil {
		return nil, err
	}
	return parseDoctor(string(out)), nil
}

// parseDoctor reads runDoctor's lines: a mark of four, a space, the text,
// and under a failed or warned check its "     fix: " line.
func parseDoctor(out string) []web.DoctorCheck {
	var checks []web.DoctorCheck
	for line := range strings.Lines(out) {
		line = strings.TrimRight(line, "\n")
		if fix, ok := strings.CutPrefix(line, "     fix: "); ok && len(checks) > 0 {
			checks[len(checks)-1].Fix = fix
			continue
		}
		mark, text, ok := strings.Cut(line, " ")
		status := map[string]string{"ok": "ok", "FAIL": "fail", "warn": "warn", "info": "info"}[mark]
		if !ok || status == "" {
			continue
		}
		checks = append(checks, web.DoctorCheck{Status: status, Text: strings.TrimLeft(text, " ")})
	}
	return checks
}

func (h ctlHub) ErrorLog(since time.Time) ([]errlog.Event, error) {
	if h.d.o.Errors == nil {
		return nil, nil
	}
	return errlog.Read(h.d.o.Errors.Path(), since)
}

func (h ctlHub) TimeLog(since time.Time) ([]timelog.Event, error) {
	if h.d.o.Timing == nil {
		return nil, nil
	}
	return timelog.Read(h.d.o.Timing.Path(), since)
}

// KeepAwake is keepAwakeLoop's last state, or the setting alone before it
// runs and on a host that cannot hold a sleep lock.
func (h ctlHub) KeepAwake() web.KeepAwake {
	if ka := h.d.awake.Load(); ka != nil {
		return *ka
	}
	var ka web.KeepAwake
	if h.d.o.KeepAwake != nil {
		on, grace := h.d.o.KeepAwake()
		ka = web.KeepAwake{Enabled: on, GraceSeconds: int(grace.Seconds()), Available: h.d.o.InhibitIdle != nil}
	}
	return ka
}

func (h ctlHub) ConfigPath() string { return config.Path() }
