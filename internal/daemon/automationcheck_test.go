package daemon

import (
	"bytes"
	"context"
	"errors"
	"log"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/proto"
)

// checkDaemon is automationDaemon with check run by sh in the repo it
// returns, and with {{check}} in the prompt.
func checkDaemon(t *testing.T, check, trigger string) (*Daemon, string) {
	t.Helper()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	d := automationDaemon(t, trigger+"\ncheck='''"+check+"'''")
	d.o.AutomationChecks = filepath.Join(t.TempDir(), "checks.json")
	a := &d.automations.settings.Automations[0]
	a.Prompt = "{{event}} {{payload}} {{check}}"
	return d, a.Repo
}

func lastCheck(t *testing.T, d *Daemon) string {
	t.Helper()
	checks, err := ReadAutomationChecks(d.o.AutomationChecks)
	must(t, err)
	if c, ok := checks["review"]; ok && time.Since(c.At) > time.Minute {
		t.Fatalf("check ran at %s", c.At)
	}
	return checks["review"].Result
}

var fireReview = proto.TriggerAutomation{Name: "review"}

// Only a check that exits 0 with output starts the agent. The others take
// neither the cooldown nor the only slot, or the last run could not start.
func TestAutomationCheck(t *testing.T) {
	d, repo := checkDaemon(t, "echo x >>runs; cat work && [ ! -e fail ]", "event='tab_done'\ncooldown='1h'")
	work := func(s string) { must(t, os.WriteFile(filepath.Join(repo, "work"), []byte(s), 0600)) }
	fire := func() error { return d.handle(t.Context(), fireReview) }
	refused := func(want string) {
		t.Helper()
		if err := fire(); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("got %v, want %q", err, want)
		}
		if got := lastCheck(t, d); !strings.Contains(got, want) {
			t.Fatalf("recorded %q, want %q", got, want)
		}
		if n := len(d.state().Panes); n != 0 {
			t.Fatalf("%q: %d panes", want, n)
		}
	}
	refused("exit 1") // no work file
	for _, quiet := range []string{"", "\n \n"} {
		work(quiet)
		if err := fire(); err != errNoWork || lastCheck(t, d) != "no output" || len(d.state().Panes) != 0 {
			t.Fatalf("quiet check: %v, %q", err, lastCheck(t, d))
		}
	}
	work("a\x00b")
	refused("NUL")
	work("\xff")
	refused("UTF-8")
	work(strings.Repeat("x", 64<<10+1))
	refused("64 KiB")
	must(t, os.WriteFile(filepath.Join(repo, "fail"), nil, 0600))
	work("printed before it failed")
	refused("exit 1")
	must(t, os.Remove(filepath.Join(repo, "fail")))

	work("$(id) {{event}} {{payload}}\n")
	must(t, fire())
	if got := d.state().Panes[0].Cmd[1]; got != "manual  $(id) {{event}} {{payload}}\n" {
		t.Fatalf("prompt %q", got)
	}
	if got := lastCheck(t, d); got != "output" {
		t.Fatalf("recorded %q", got)
	}
	// Cooling down: the check does not even run.
	before, _ := os.ReadFile(filepath.Join(repo, "runs"))
	if err := fire(); err != errLimited {
		t.Fatalf("cooldown: %v", err)
	}
	if after, _ := os.ReadFile(filepath.Join(repo, "runs")); len(after) != len(before) {
		t.Fatal("ran the check during the cooldown")
	}
}

func TestAutomationCheckFullOutput(t *testing.T) {
	d, repo := checkDaemon(t, "cat work", "event='tab_done'")
	prev, prevArg := argvLimit, argLimit
	argvLimit, argLimit = 0, 0
	t.Cleanup(func() { argvLimit, argLimit = prev, prevArg })
	must(t, os.WriteFile(filepath.Join(repo, "work"), bytes.Repeat([]byte("x"), 64<<10), 0600))
	must(t, d.handle(t.Context(), fireReview))
	if n := strings.Count(d.state().Panes[0].Cmd[1], "x"); n != 64<<10 {
		t.Fatalf("%d bytes reached the prompt", n)
	}
}

// Linux refuses one argument of 128 KiB, which a payload and a check's
// output reach together.
func TestAutomationLongArg(t *testing.T) {
	d, repo := checkDaemon(t, "cat work", "event='tab_done'")
	prev := argLimit
	argLimit = 100
	t.Cleanup(func() { argLimit = prev })
	must(t, os.WriteFile(filepath.Join(repo, "work"), bytes.Repeat([]byte("x"), 100), 0600))
	if err := d.handle(t.Context(), fireReview); err != errLongArgv || len(d.state().Panes) != 0 {
		t.Fatalf("got %v", err)
	}
}

func TestAutomationCheckCannotStart(t *testing.T) {
	d, repo := checkDaemon(t, "echo work", "event='tab_done'")
	must(t, os.Remove(repo))
	if err := d.handle(t.Context(), fireReview); err == nil || !strings.HasPrefix(lastCheck(t, d), "failed: ") || len(d.state().Panes) != 0 {
		t.Fatalf("missing repo: %v, %q", err, lastCheck(t, d))
	}
}

func TestAutomationCheckTimeout(t *testing.T) {
	d, repo := checkDaemon(t, "(sleep 2; echo x >late) & echo work; sleep 60", "event='tab_done'\ncheck_timeout='300ms'")
	start := time.Now()
	err := d.handle(t.Context(), fireReview)
	if err == nil || !strings.Contains(err.Error(), "timed out after 300ms") || len(d.state().Panes) != 0 {
		t.Fatalf("got %v", err)
	}
	if took := time.Since(start); took > 20*time.Second {
		t.Fatalf("the timeout took %s", took)
	}
	time.Sleep(2500 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(repo, "late")); err == nil {
		t.Fatal("a process the check started outlived it")
	}
}

// The shell is gone at once here, but not the process that prints.
func TestAutomationCheckTimeoutWhileOutputDrains(t *testing.T) {
	d, _ := checkDaemon(t, "(sleep 0.4; echo late) &", "event='tab_done'\ncheck_timeout='100ms'")
	err := d.handle(t.Context(), fireReview)
	if err == nil || !strings.Contains(err.Error(), "timed out after 100ms") || len(d.state().Panes) != 0 {
		t.Fatalf("got %v, %d panes", err, len(d.state().Panes))
	}
	if got := lastCheck(t, d); !strings.Contains(got, "timed out after 100ms") {
		t.Fatalf("recorded %q", got)
	}
}

// A check sees no webhook's secret, its own or another automation's, and
// still sees the rest of the daemon's environment.
func TestAutomationCheckHidesHookSecrets(t *testing.T) {
	d, _ := checkDaemon(t, `echo "[$TEST_OWN_KEY$TEST_OTHER_KEY] $TEST_PLAIN" >&2; exit 3`, "webhook='build'\nsecret_env='TEST_OWN_KEY'")
	other := d.automations.settings.Automations[0]
	other.Name, other.Webhook, other.SecretEnv, other.Enabled = "other", "other", "TEST_OTHER_KEY", false
	d.automations.settings.Automations = append(d.automations.settings.Automations, other)
	t.Setenv("TEST_OWN_KEY", "own-value")
	t.Setenv("TEST_OTHER_KEY", "other-value")
	t.Setenv("TEST_PLAIN", "plain")
	var buf bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(prev)
	err := d.handle(t.Context(), fireReview)
	if err == nil {
		t.Fatal("exit 3 passed")
	}
	for where, got := range map[string]string{"error": err.Error(), "log": buf.String(), "record": lastCheck(t, d)} {
		if !strings.Contains(got, "exit 3: [] plain") {
			t.Errorf("%s: %q", where, got)
		}
	}
}

// A webhook sender gets its answer while the check runs, and nothing else
// can start a second one; the daemon's lock stays free.
func TestAutomationCheckWebhook(t *testing.T) {
	d, repo := checkDaemon(t, "echo x >>runs; until [ -e go ]; do sleep 0.05; done; echo work", "webhook='build'\nsecret_env='TEST_BUILD_KEY'")
	t.Setenv("TEST_BUILD_KEY", "token")
	post := func(body string) int {
		r := httptest.NewRequest("POST", "/api/hooks/build", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer token")
		w := httptest.NewRecorder()
		d.automationHooks(t.Context()).ServeHTTP(w, r)
		return w.Code
	}
	if code := post("{{check}} $(id)"); code != 202 {
		t.Fatalf("got %d", code)
	}
	waitUntil(t, "check", func() bool { _, err := os.Stat(filepath.Join(repo, "runs")); return err == nil })
	if code := post("again"); code != 429 {
		t.Fatalf("second webhook got %d", code)
	}
	if err := d.handle(t.Context(), fireReview); err != errCheckBusy {
		t.Fatalf("second check: %v", err)
	}
	if n := len(d.state().Panes); n != 0 {
		t.Fatalf("%d panes before the check ended", n)
	}
	must(t, os.WriteFile(filepath.Join(repo, "go"), nil, 0600))
	d.worktreeJobs.Wait()
	st := d.state()
	if len(st.Panes) != 1 || st.Panes[0].Cmd[1] != "webhook {{check}} $(id) work\n" {
		t.Fatal(st.Panes)
	}
	if runs, _ := os.ReadFile(filepath.Join(repo, "runs")); string(runs) != "x\n" {
		t.Fatalf("runs %q", runs)
	}
}

func TestAutomationCheckStops(t *testing.T) {
	d, repo := checkDaemon(t, "echo x >runs; sleep 60", "event='tab_done'")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- d.handle(ctx, fireReview) }()
	waitUntil(t, "check", func() bool { _, err := os.Stat(filepath.Join(repo, "runs")); return err == nil })
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the check outlived the daemon")
	}
	if got := lastCheck(t, d); got != "" {
		t.Fatalf("recorded %q", got)
	}
}

func TestAutomationCheckLoggedHourly(t *testing.T) {
	d, _ := checkDaemon(t, "echo https://user:pa55word@example.com/repo >&2; exit 3", "event='tab_done'")
	var buf bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(prev)
	a := d.automations.settings.Automations[0]
	run := func() {
		d.runAutomation(t.Context(), a, "tab_done", "", "")
		d.worktreeJobs.Wait()
	}
	for range 3 {
		run()
	}
	if n := strings.Count(buf.String(), "\n"); n != 1 || !strings.Contains(buf.String(), "automation review: \"check failed: exit 3") {
		t.Fatalf("logged %d lines: %s", n, buf.String())
	}
	if strings.Contains(buf.String()+lastCheck(t, d), "pa55word") {
		t.Fatal("kept a password")
	}
	d.mu.Lock()
	for name := range d.automations.limitLogged {
		d.automations.limitLogged[name] = time.Now().Add(-time.Hour)
	}
	d.mu.Unlock()
	run()
	if n := strings.Count(buf.String(), "\n"); n != 2 {
		t.Fatalf("after an hour logged %d lines", n)
	}
}
