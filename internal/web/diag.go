package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/errlog"
	"github.com/quanticstudios/pitwall/internal/logs"
	"github.com/quanticstudios/pitwall/internal/timelog"
)

// diagCommands are the read-only diagnostics and config reads. None
// changes the daemon, its files or its config.
var diagCommands = []string{"doctor", "errlog", "timelog", "keepAwake", "getConfig", "validateConfig"}

// The log reads' limits and doctor's time. Vars for tests.
var (
	logSince      = 24 * time.Hour
	logLimit      = 200
	maxLogLimit   = 1000
	doctorTimeout = time.Minute
)

// ErrDoctorBusy is Diagnostics.Doctor's error while another doctor runs.
var ErrDoctorBusy = errors.New("doctor is already running")

// Diagnostics is what the diagnostics reads ask the daemon.
type Diagnostics interface {
	// Doctor is pitwall doctor's checks, in its order, or an error when
	// it did not run to its end; ErrDoctorBusy while another one runs.
	Doctor(ctx context.Context) ([]DoctorCheck, error)
	// ErrorLog and TimeLog are errors.jsonl's and timing.jsonl's lines
	// at or after since, oldest first.
	ErrorLog(since time.Time) ([]errlog.Event, error)
	TimeLog(since time.Time) ([]timelog.Event, error)
	KeepAwake() KeepAwake
	// ConfigPath is the config.toml the daemon reads.
	ConfigPath() string
}

// DoctorCheck is one line of pitwall doctor.
type DoctorCheck struct {
	Status string `json:"status"` // ok, fail, warn or info
	Text   string `json:"text"`
	Fix    string `json:"fix,omitempty"`
}

// KeepAwake is [agents] keep_awake and the sleep lock it holds.
type KeepAwake struct {
	Enabled      bool `json:"enabled"`
	GraceSeconds int  `json:"graceSeconds"`
	Available    bool `json:"available"` // this host can hold a sleep lock
	Holding      bool `json:"holding"`
	Failed       bool `json:"failed"` // the lock failed; off until the daemon restarts
}

type diagFrame struct {
	Since *string `json:"since"`
	Limit *int    `json:"limit"`
	Text  *string `json:"text"`
}

// diag answers diagCommands.
func (s *Server) diag(c *conn, typ, id string, msg []byte) bool {
	if s.Diag == nil || !slices.Contains(diagCommands, typ) {
		return false
	}
	var f diagFrame
	if err := json.Unmarshal(msg, &f); err != nil {
		c.reply(result(id, "invalid", fmt.Sprintf("%s: %v", typ, err)))
		return true
	}
	switch typ {
	case "doctor":
		ctx, cancel := context.WithTimeout(s.ctlOf(c).ctx, doctorTimeout)
		go func() {
			defer cancel()
			checks, err := s.Diag.Doctor(ctx)
			if err != nil {
				code := "conflict"
				switch {
				case errors.Is(err, ErrDoctorBusy):
					code = "busy"
				case errors.Is(err, context.DeadlineExceeded):
					code = "timeout"
				}
				c.reply(result(id, code, logs.Redact(err.Error())))
				return
			}
			failed := false
			for i, ch := range checks {
				checks[i].Text, checks[i].Fix = logs.Redact(ch.Text), logs.Redact(ch.Fix)
				failed = failed || ch.Status == "fail"
			}
			c.reply(ok(id, "", map[string]any{"checks": checks, "failed": failed}))
		}()
	case "errlog", "timelog":
		since, limit, err := f.window(time.Now())
		if err != nil {
			c.reply(result(id, "invalid", fmt.Sprintf("%s: %v", typ, err)))
			return true
		}
		go func() {
			if typ == "errlog" {
				evs, err := s.Diag.ErrorLog(since)
				for i := range evs {
					evs[i].Command, evs[i].Output = logs.Redact(evs[i].Command), logs.Redact(evs[i].Output)
				}
				c.reply(logAnswer(id, "errors", evs, limit, err))
			} else {
				evs, err := s.Diag.TimeLog(since)
				c.reply(logAnswer(id, "timing", evs, limit, err))
			}
		}()
	case "keepAwake":
		c.reply(ok(id, "", map[string]any{"keepAwake": s.Diag.KeepAwake()}))
	case "getConfig": // loading may ask the desktop its color scheme: off the reader
		go func() {
			path := s.Diag.ConfigPath()
			cfg, problems, notes := config.Effective(path)
			c.reply(ok(id, "", map[string]any{"config": cfg, "path": path, "configCheck": configCheck(problems, notes)}))
		}()
	case "validateConfig":
		if f.Text == nil {
			c.reply(result(id, "invalid", "validateConfig needs text, the config.toml to check"))
			return true
		}
		go func() {
			problems, notes := config.Check(s.Diag.ConfigPath(), []byte(*f.Text))
			c.reply(ok(id, "", map[string]any{"configCheck": configCheck(problems, notes)}))
		}()
	}
	return true
}

// window is the frame's since, a day ago by default, and its limit.
func (f diagFrame) window(now time.Time) (time.Time, int, error) {
	since, limit := now.Add(-logSince), logLimit
	if f.Since != nil {
		t, err := time.Parse(time.RFC3339, *f.Since)
		if err != nil {
			return since, 0, fmt.Errorf("since is an RFC 3339 time: %v", err)
		}
		since = t
	}
	if f.Limit != nil {
		if *f.Limit < 1 || *f.Limit > maxLogLimit {
			return since, 0, fmt.Errorf("limit is a whole number from 1 to %d", maxLogLimit)
		}
		limit = *f.Limit
	}
	return since, limit, nil
}

// logAnswer is the last limit of evs, oldest first, under key.
func logAnswer[E any](id, key string, evs []E, limit int, err error) map[string]any {
	if err != nil {
		return answer(id, nil, err)
	}
	cut := len(evs) > limit
	if cut {
		evs = evs[len(evs)-limit:]
	}
	if evs == nil {
		evs = []E{}
	}
	return ok(id, "", map[string]any{key: evs, "truncated": cut})
}

func configCheck(problems, notes []config.Problem) map[string]any {
	wire := func(ps []config.Problem) []map[string]any {
		out := []map[string]any{}
		for _, p := range ps {
			out = append(out, map[string]any{"file": p.File, "line": p.Line, "message": logs.Redact(p.Msg)})
		}
		return out
	}
	return map[string]any{"problems": wire(problems), "notes": wire(notes)}
}
