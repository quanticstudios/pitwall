package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

// codexMenus is a fake Codex 0.172 TUI's /model and /permissions menus,
// as TestCodexMenu reads them: the model menu, then the reasoning menu
// for the pick, whose last row opens Max and Ultra. s there sets the
// session's model and effort; Enter saves them as the default, counted in
// saved. Full Access asks to confirm. Up and Down wrap; Esc goes back.
type codexMenus struct {
	mu                  sync.Mutex
	model, effort, mode string
	saved, sessionSet   int
	open                string // "", "model", "effort", "advanced", "mode" or "confirm"
	at, pick            int
}

var (
	codexModelRows  = []string{"GPT-6.2-Sol", "GPT-6.2-Astra", "GPT-6.1 Terra"}
	codexModelIDs   = []string{"gpt-6.2-sol", "gpt-6.2-astra", "gpt-6.1-terra"}
	codexEffortRows = []string{"Low", "Medium", "High", "Extra high", "More reasoning…"}
	codexEffortIDs  = []string{"low", "medium", "high", "xhigh", "", "max", "ultra"}
	codexModeRows   = []string{"Ask for approval", "Approve for me", "Full Access", "Read Only"}
	codexModeIDs    = []string{"ask-for-approval", "approve-for-me", "full-access", "read-only"}
)

// settle waits for the keys in flight to close the menus: pane input
// lands after the command returns.
func (m *codexMenus) settle(t *testing.T) {
	t.Helper()
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		m.mu.Lock()
		open := m.open
		m.mu.Unlock()
		if open == "" {
			return
		}
	}
}

func fakeCodexMenus(p *fakePane) *codexMenus {
	m := &codexMenus{model: "gpt-6.2-sol", effort: "medium", mode: "ask-for-approval"}
	seen := 0
	idx := func(ids []string, v string) int {
		for i, x := range ids {
			if x == v {
				return i
			}
		}
		return 0
	}
	menu := func(title string, rows []string, current int, footer string) []string {
		out := []string{"• earlier work", "", "  " + title, ""}
		for i, r := range rows {
			cur := "  "
			if i == m.at {
				cur = "› "
			}
			if i == current {
				r += " (current)"
			}
			out = append(out, fmt.Sprintf("%s%d. %-24s description", cur, i+1, r))
		}
		return append(out, "", "  "+footer)
	}
	draw := func() {
		switch m.open {
		case "model":
			p.screen = menu("Select Model and Effort", codexModelRows, idx(codexModelIDs, m.model), "enter select · esc back")
		case "effort":
			footer := "enter default · s session · esc back"
			if m.at == 4 {
				footer = "enter select · esc back"
			}
			p.screen = menu("Select Reasoning Level for "+codexModelRows[m.pick], codexEffortRows, idx(codexEffortIDs, m.effort), footer)
		case "advanced":
			p.screen = menu("Advanced Reasoning", []string{"Max", "Ultra"}, idx(codexEffortIDs, m.effort)-5, "enter default · s session · esc back")
		case "mode":
			p.screen = menu("Update Model Permissions", codexModeRows, idx(codexModeIDs, m.mode), "enter select · esc back")
		case "confirm":
			p.screen = menu("Enable full access?", []string{"Yes, continue anyway", "Cancel"}, -1, "enter select · esc back")
		default:
			p.screen = []string{"› Ask Codex to do anything", "", "  " + codexModelRows[idx(codexModelIDs, m.model)] + " " + m.effort + " · ~/repo"}
		}
	}
	rows := map[string]int{"model": 3, "effort": 5, "advanced": 2, "mode": 4, "confirm": 2}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.wrote = func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		in, all := string(p.input[seen:]), string(p.input)
		seen = len(p.input)
		n := rows[m.open]
		switch {
		case m.open == "" && strings.HasSuffix(all, "/model\r"):
			m.open, m.at = "model", idx(codexModelIDs, m.model)
		case m.open == "" && strings.HasSuffix(all, "/permissions\r"):
			m.open, m.at = "mode", idx(codexModeIDs, m.mode)
		case m.open == "":
		case in == "\x1b[B":
			m.at = (m.at + 1) % n
		case in == "\x1b[A":
			m.at = (m.at + n - 1) % n
		case in == "\x1b":
			m.open = map[string]string{"effort": "model", "advanced": "effort", "confirm": "mode"}[m.open]
			m.at = 0
		case m.open == "model" && in == "\r":
			m.open, m.pick, m.at = "effort", m.at, min(idx(codexEffortIDs, m.effort), 4)
		case m.open == "effort" && m.at == 4 && in == "\r":
			m.open, m.at = "advanced", max(idx(codexEffortIDs, m.effort)-5, 0)
		case (m.open == "effort" || m.open == "advanced") && in == "\r":
			m.saved++
			m.open = ""
		case (m.open == "effort" && m.at < 4 || m.open == "advanced") && in == "s":
			i := m.at
			if m.open == "advanced" {
				i += 5
			}
			m.model, m.effort, m.open = codexModelIDs[m.pick], codexEffortIDs[i], ""
			m.sessionSet++
		case m.open == "mode" && in == "\r" && m.at == 2:
			m.open, m.at = "confirm", 0
		case m.open == "mode" && in == "\r":
			m.mode, m.open = codexModeIDs[m.at], ""
		case m.open == "confirm" && in == "\r":
			if m.at == 0 {
				m.mode = "full-access"
			}
			m.open = ""
		}
		draw()
	}
	draw()
	return m
}

// The phone sets a Codex pane's model, effort and permissions through
// its menus, for the session only, and never saves them to config.toml.
func TestPhoneCommandCodex(t *testing.T) {
	old := phoneCodexModels
	phoneCodexModels = func() []string { return append(codexModelIDs[:3:3], "gpt-9") } // gpt-9: one the menu lacks
	t.Cleanup(func() { phoneCodexModels = old })
	d, f, do := phoneDaemon(t)
	if err := d.agentEvent(context.Background(), proto.AgentEvent{Pane: "a", Provider: model.ProviderCodex, Payload: []byte("completed")}); err != nil {
		t.Fatal(err)
	}
	menus := fakeCodexMenus(f.pane(0))
	cmd := func(what, value string) (int, string) {
		b, _ := json.Marshal(map[string]string{"pane": "a", "what": what, "value": value})
		return do("POST", "/api/command", string(b))
	}
	a := d.phoneTabs()[0]
	if a.Agent != "codex" || a.Model != "gpt-6.2-sol" || a.Effort != "medium" || len(a.Models) != 4 || len(a.Efforts) != 6 || len(a.Modes) != 4 || a.Mode != "" {
		t.Fatalf("codex tab %+v", a)
	}

	for _, tc := range []struct{ what, value, model, effort, mode string }{
		{"model", "gpt-6.1-terra", "gpt-6.1-terra", "medium", ""},
		{"effort", "xhigh", "gpt-6.1-terra", "xhigh", ""},
		{"effort", "ultra", "gpt-6.1-terra", "ultra", ""},
		{"model", "gpt-6.2-sol", "gpt-6.2-sol", "ultra", ""}, // the effort it starts on, under More reasoning
		{"effort", "low", "gpt-6.2-sol", "low", ""},
		{"mode", "read-only", "", "", "read-only"},
		{"mode", "full-access", "", "", "full-access"},
	} {
		if st, body := cmd(tc.what, tc.value); st != 200 {
			t.Fatalf("%s %s: %d %s", tc.what, tc.value, st, body)
		}
		menus.settle(t)
		menus.mu.Lock()
		if tc.model != "" && (menus.model != tc.model || menus.effort != tc.effort) || tc.mode != "" && menus.mode != tc.mode || menus.open != "" {
			t.Errorf("%s %s: %s %s %s, menu %q", tc.what, tc.value, menus.model, menus.effort, menus.mode, menus.open)
		}
		menus.mu.Unlock()
	}
	if got := d.phoneTabs()[0].Mode; got != "full-access" {
		t.Errorf("tab mode %q after the pick", got)
	}
	// A model the menu lacks: the menu comes round, and Esc backs out.
	if st, body := cmd("model", "gpt-9"); st != 409 || !strings.Contains(body, "offers no gpt-9") {
		t.Errorf("missing model: %d %s", st, body)
	}
	menus.settle(t)
	menus.mu.Lock()
	defer menus.mu.Unlock()
	if menus.open != "" || menus.saved != 0 || menus.sessionSet != 5 {
		t.Errorf("menu %q, saved %d, session %d", menus.open, menus.saved, menus.sessionSet)
	}
}
