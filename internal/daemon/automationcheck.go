package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"time"
	"unicode/utf8"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/logs"
	"github.com/quanticstudios/pitwall/internal/race"
	"github.com/quanticstudios/pitwall/internal/store"
)

// checkError is why a check that ran started no agent.
type checkError struct{ error }

var (
	errCheckBusy = errors.New("automation is still running its check")
	errNoWork    = checkError{errors.New("the check printed nothing, so no agent started")}
)

// automationTextMax bounds a webhook body and a check's output.
const automationTextMax = 64 << 10

func plainText(b []byte) bool { return utf8.Valid(b) && bytes.IndexByte(b, 0) < 0 }

// AutomationCheck is an automation's last check, for pitwall automations ls.
type AutomationCheck struct {
	At     time.Time `json:"at"`
	Result string    `json:"result"` // "output", "no output" or "failed: <why>"
}

// AutomationChecksPath is the file that holds every automation's last check.
func AutomationChecksPath() string { return filepath.Join(config.StateDir(), "automation-checks.json") }

// ReadAutomationChecks reads the last checks in path by automation name.
func ReadAutomationChecks(path string) (map[string]AutomationCheck, error) {
	checks := map[string]AutomationCheck{}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return checks, nil
	}
	if err == nil {
		err = json.Unmarshal(data, &checks)
	}
	return checks, err
}

// claimCheck reserves a's check, which startChecked then runs. It refuses a
// start that no check could let through: a sender gets that answer at once.
func (d *Daemon) claimCheck(a config.Automation, event, branch, payload string) error {
	if _, _, err := d.automationCmd(a, event, branch, payload, "x"); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	r := &d.automations
	if r.checking[a.Name] {
		return errCheckBusy
	}
	if d.automationLimited(a, time.Now()) {
		return errLimited
	}
	if r.checking == nil {
		r.checking = map[string]bool{}
	}
	r.checking[a.Name] = true
	return nil
}

// startChecked runs the check claimCheck reserved and, when it has output,
// starts a's worker.
func (d *Daemon) startChecked(ctx context.Context, a config.Automation, event, branch, payload, session string) error {
	out, err := d.runCheck(ctx, a)
	if err != nil {
		return err
	}
	return d.startAutomationWorker(ctx, a, event, branch, payload, out, session)
}

// runCheck returns what a's check printed. It logs and records a failure.
func (d *Daemon) runCheck(ctx context.Context, a config.Automation) (string, error) {
	defer func() {
		d.mu.Lock()
		delete(d.automations.checking, a.Name)
		d.mu.Unlock()
	}()
	at := time.Now()
	out := &checkOutput{}
	err := race.Exec(ctx, a.Repo, a.Check, d.noHookSecrets(), a.CheckTimeout, out)
	switch {
	case ctx.Err() != nil:
		return "", ctx.Err() // the daemon stops: the check did not end by itself
	case out.over:
		err = errors.New("it printed more than 64 KiB")
	case err == nil && !plainText(out.data):
		err = errors.New("its output is not UTF-8 text without NUL bytes")
	}
	if err != nil {
		why := logs.Redact(err.Error())
		d.saveCheck(a.Name, AutomationCheck{At: at, Result: "failed: " + why})
		if d.logHourly(a.Name + " check") {
			log.Printf("automation %s: %q", a.Name, "check failed: "+why)
		}
		return "", checkError{errors.New("check failed: " + why)}
	}
	if len(bytes.TrimSpace(out.data)) == 0 {
		d.saveCheck(a.Name, AutomationCheck{At: at, Result: "no output"})
		return "", errNoWork
	}
	d.saveCheck(a.Name, AutomationCheck{At: at, Result: "output"})
	return string(out.data), nil
}

func (d *Daemon) saveCheck(name string, c AutomationCheck) {
	path := d.o.AutomationChecks
	if path == "" {
		return
	}
	d.automations.checksFile.Lock()
	defer d.automations.checksFile.Unlock()
	checks, err := ReadAutomationChecks(path)
	if err != nil || checks == nil {
		checks = map[string]AutomationCheck{} // unreadable: start over
	}
	checks[name] = c
	data, err := json.Marshal(checks)
	if err == nil {
		err = store.WriteAtomic(path, data)
	}
	if err != nil {
		log.Printf("automation %s: last check not saved: %q", name, err)
	}
}

// checkOutput keeps a check's output and refuses more than
// automationTextMax, which closes the check's stdout.
type checkOutput struct {
	data []byte
	over bool
}

func (o *checkOutput) Write(p []byte) (int, error) {
	if len(o.data)+len(p) > automationTextMax {
		o.over = true
		return 0, errors.New("too much output")
	}
	o.data = append(o.data, p...)
	return len(p), nil
}
