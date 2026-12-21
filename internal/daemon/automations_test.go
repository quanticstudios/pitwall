package daemon

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

func automationDaemon(t *testing.T, trigger string) *Daemon {
	t.Helper()
	dir := t.TempDir()
	repo := filepath.Join(dir, "repo")
	mkdir(t, repo)
	path := filepath.Join(dir, "config.toml")
	must(t, os.WriteFile(path, []byte(fmt.Sprintf("[[automations]]\nname='review'\nrepo='%s'\nagent='codex'\nguarded=false\nprompt='{{event}} {{branch}} {{payload}}'\n%s", repo, trigger)), 0600))
	s, p := config.LoadFile(path)
	if len(p) != 0 {
		t.Fatal(p)
	}
	f := &fakes{statsCalls: map[string]int{}}
	d := newDaemon(t, f.options())
	d.automations.settings = s
	d.served = t.Context()
	return d
}

func TestAutomationWebhook(t *testing.T) {
	d := automationDaemon(t, "webhook='build'\nsecret_env='TEST_BUILD_KEY'")
	t.Setenv("TEST_BUILD_KEY", "token")
	for _, tc := range []struct {
		method, key, body string
		want              int
	}{
		{"GET", "Bearer token", "", 405},
		{"POST", "", "", 401},
		{"POST", "Bearer nope", "", 401},
		{"POST", "Bearer token", strings.Repeat("x", 65537), 413},
		{"POST", "Bearer token", "\x00", 400},
		{"POST", "Bearer token", "$(id) {{repo}}", 202},
		{"POST", "Bearer token", "again", 429},
	} {
		r := httptest.NewRequest(tc.method, "/api/hooks/build", strings.NewReader(tc.body))
		r.Header.Set("Authorization", tc.key)
		w := httptest.NewRecorder()
		d.automationHooks(t.Context()).ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Fatalf("got %d want %d", w.Code, tc.want)
		}
	}
	st := d.state()
	if len(st.Panes) != 1 || st.Panes[0].Cmd[1] != "webhook  $(id) {{repo}}" {
		t.Fatal(st.Panes)
	}
}

func TestAutomationTabDone(t *testing.T) {
	d := automationDaemon(t, "event='tab_done'\ncooldown='1h'")
	ctx := t.Context()
	repo := d.automations.settings.Automations[0].Repo
	must(t, d.handle(ctx, proto.NewSession{Cwd: repo, Cmd: []string{"claude", "work"}}))
	done := func(i int) {
		must(t, d.handle(ctx, proto.AgentEvent{Pane: d.state().Panes[i].ID, Provider: model.ProviderClaude, Payload: []byte(model.StateCompleted)}))
	}
	done(0)
	waitUntil(t, "automation worker", func() bool { return len(d.state().Panes) == 2 })
	if !strings.HasPrefix(d.state().Panes[1].Cmd[1], "tab_done ") {
		t.Fatal(d.state().Panes)
	}
	done(1)
	if err := d.handle(ctx, proto.TriggerAutomation{Name: "review"}); err != errLimited {
		t.Fatalf("cooldown: %v", err)
	}
}

func TestAutomationPRFailed(t *testing.T) {
	d := automationDaemon(t, "event='pr_failed'")
	d.o.PR = func(context.Context, string) (*model.PR, error) {
		return &model.PR{State: model.PROpen, Checks: []model.Check{{State: model.CheckFail}}}, nil
	}
	repo := d.automations.settings.Automations[0].Repo
	must(t, d.handle(t.Context(), proto.NewSession{Cwd: repo, Cmd: []string{"claude", "work"}}))
	d.pollPRs(t.Context(), time.Now())
	waitUntil(t, "PR worker", func() bool { return len(d.state().Panes) == 2 })
	if d.state().Panes[1].Cmd[1] != "pr_failed repo " {
		t.Fatal(d.state().Panes)
	}
}

func TestAutomationManualLimit(t *testing.T) {
	d := automationDaemon(t, "cron='* * * * *'\nmax_concurrent=2")
	ctx := t.Context()
	fire := proto.TriggerAutomation{Name: "review"}
	results := make(chan error, 8)
	for range cap(results) {
		go func() { results <- d.handle(ctx, fire) }()
	}
	starts := 0
	for range cap(results) {
		switch err := <-results; err {
		case nil:
			starts++
		case errLimited:
		default:
			t.Error(err)
		}
	}
	st := d.state()
	if starts != 2 || len(st.Panes) != 2 {
		t.Fatalf("%d starts, %d panes", starts, len(st.Panes))
	}
	must(t, d.handle(ctx, proto.AgentEvent{Pane: st.Panes[0].ID, Provider: model.ProviderCodex, Payload: []byte(model.StateCompleted)}))
	must(t, d.handle(ctx, fire))
	if len(d.state().Panes) != 3 {
		t.Fatal("completed worker held a slot")
	}
}

func TestAutomationGuard(t *testing.T) {
	d := automationDaemon(t, "event='tab_done'")
	d.automations.settings.Automations[0].Guarded = true
	t.Setenv("CODEX_HOME", t.TempDir())
	fire := proto.TriggerAutomation{Name: "review"}
	if err := d.handle(t.Context(), fire); err == nil || len(d.state().Panes) != 0 {
		t.Fatal("started without guard hooks")
	}
	t.Setenv("CODEX_HOME", hookedDir(t))
	must(t, d.handle(t.Context(), fire))
	if len(d.state().Panes) != 1 {
		t.Fatal("guarded retry did not start")
	}
}
