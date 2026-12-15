package agent

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The menus and footer are Codex 0.172's, as a 120x40 PTY showed them,
// descriptions cut to fit gridOf's 100 columns.
func TestCodexMenu(t *testing.T) {
	models := gridOf(
		"• Model changed to gpt-6.2-sol high",
		"",
		"  Select Model and Effort",
		"",
		"  1. GPT-6.2-Sol              Fast, go-to model for coding and everyday work.",
		"› 2. GPT-6.2-Astra (current)  Our most capable model for complex coding and professional work.",
		"  3. GPT-6.1 Terra            Efficient model that excels at visual understanding.",
		"↓",
		"",
		"  enter select · esc back")
	head, rows, cursor, session, ok := CodexMenu(models)
	want := []MenuRow{{1, "GPT-6.2-Sol"}, {2, "GPT-6.2-Astra (current)"}, {3, "GPT-6.1 Terra"}}
	if !ok || session || cursor != 2 || !slices.Equal(rows, want) || !strings.Contains(head, CodexModelMenu) {
		t.Fatalf("models: %q %v %d %v %v", head, rows, cursor, session, ok)
	}
	for v, n := range map[string]int{"gpt-6.1-terra": 3, "GPT-6.2-Sol": 1, "current": 2, "gpt-6-luna": -1} {
		if got := CodexRow(rows, v); got != n {
			t.Errorf("%s: row %d, want %d", v, got, n)
		}
	}

	efforts := gridOf(
		"  Select Reasoning Level for GPT-6.2-Astra",
		"",
		"  1. Low (default)     Fast responses with lighter reasoning",
		"› 2. Medium (current)  Balances speed and reasoning depth for everyday tasks",
		"  3. High              Greater reasoning depth for complex problems",
		"  4. Extra high        Extra high reasoning depth for complex problems",
		"  5. More reasoning…   Max and Ultra consume usage limits faster",
		"",
		"  enter default · s session · esc back")
	head, rows, cursor, session, ok = CodexMenu(efforts)
	if !ok || !session || cursor != 2 || len(rows) != 5 || !strings.Contains(head, CodexEffortMenu) {
		t.Fatalf("efforts: %q %v %d %v %v", head, rows, cursor, session, ok)
	}
	for v, n := range map[string]int{"xhigh": 4, "low": 1, "default": 1, "current": 2, "more-reasoning…": 5, "max": -1} {
		if got := CodexRow(rows, v); got != n {
			t.Errorf("%s: row %d, want %d", v, got, n)
		}
	}

	modes := gridOf(
		"  Update Model Permissions",
		"",
		"› 1. Ask for approval (current)  Read and edit workspace files and run commands, with approval",
		"                                 required for internet access or edits outside the workspace",
		"  2. Approve for me              Only ask for actions detected as potentially unsafe",
		"  3. Full Access                 Use with caution: Codex can edit files outside this workspace",
		"                                 without approval",
		"  4. Read Only                   Read workspace files, with approval required for edits",
		"",
		"  enter select · esc back")
	head, rows, _, _, ok = CodexMenu(modes)
	if !ok || len(rows) != 4 || !strings.Contains(head, CodexModeMenu) {
		t.Fatalf("modes: %q %v %v", head, rows, ok)
	}
	for i, m := range CodexModes {
		if got := CodexRow(rows, m); got != []int{4, 1, 2, 3}[i] {
			t.Errorf("%s: row %d", m, got)
		}
	}

	confirm := gridOf(
		"                          Enable full access?",
		"                          When Codex runs with full access, it can edit any file on your",
		"                          computer and run commands with network, without your approval.",
		"",
		"                        › 1. Yes, continue anyway  Apply full access for this session",
		"                          2. Cancel                Go back without enabling full access",
		"                          enter select · esc back",
		"› Ask Codex to do anything",
		"  GPT-6.2-Astra medium · ~/repo")
	if head, rows, cursor, _, ok := CodexMenu(confirm); !ok || cursor != 1 || len(rows) != 2 || !strings.Contains(head, CodexFullAccess) {
		t.Fatalf("confirm: %q %v %d %v", head, rows, cursor, ok)
	}

	idle := gridOf(
		"• Model changed to gpt-6.2-astra xhigh for this session only",
		"",
		"› Ask Codex to do anything",
		"",
		"  GPT-6.1 Terra xhigh · /tmp/claude-1000/very/long/path/that/",
		"  cwork",
		"  ← for agents · ? for shortcuts")
	if _, _, _, _, ok := CodexMenu(idle); ok {
		t.Error("idle screen read as a menu")
	}
	if m, e, ok := CodexFooter(idle); !ok || m != "gpt-6.1-terra" || e != "xhigh" {
		t.Errorf("footer: %q %q %v", m, e, ok)
	}
	if _, _, ok := CodexFooter(efforts); ok {
		t.Error("footer read under a menu")
	}
}

func TestCodexModels(t *testing.T) {
	dir := t.TempDir()
	cache := `{"models":[{"slug":"gpt-6.2-astra","visibility":"list","priority":2},{"slug":"gpt-reserve","visibility":"hide","priority":3},{"slug":"gpt-6.2-sol","visibility":"list","priority":1}]}`
	if err := os.WriteFile(filepath.Join(dir, "models_cache.json"), []byte(cache), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := CodexModels(dir); !slices.Equal(got, []string{"gpt-6.2-sol", "gpt-6.2-astra"}) {
		t.Errorf("models %q", got)
	}
	if got := CodexModels(t.TempDir()); got != nil {
		t.Errorf("no cache: %q", got)
	}
}

func TestCodexModelCatalog(t *testing.T) {
	dir := t.TempDir()
	raw := `{"models":[
		{"slug":"gpt-6.2-sol","display_name":"GPT-6.2 Sol","visibility":"list","priority":1,"default_reasoning_level":"high","supported_reasoning_levels":[{"effort":"low"},{"effort":"high"},{"effort":"xhigh"}],"context_window":272000},
		{"slug":"hidden-model","visibility":"hide","priority":0}
	]}`
	if err := os.WriteFile(filepath.Join(dir, "models_cache.json"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	got := CodexModelCatalog(dir)
	if len(got) != 1 || got[0].ID != "gpt-6.2-sol" || got[0].DefaultEffort != "high" || got[0].ContextWindow != 272000 || len(got[0].Efforts) != 3 {
		t.Fatalf("CodexModelCatalog = %+v", got)
	}
}
