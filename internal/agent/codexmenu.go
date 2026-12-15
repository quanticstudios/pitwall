package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/quanticstudios/pitwall/internal/vt"
)

// Codex 0.172's /model opens "Select Model and Effort", whose pick opens
// "Select Reasoning Level for <model>"; its "More reasoning…" row opens
// "Advanced Reasoning" with Max and Ultra. Enter in a reasoning menu, or a
// row's digit, saves the pick as the default in config.toml; s applies it
// to the running session only. /permissions opens "Update Model
// Permissions", whose pick holds for the session; Full Access first asks
// "Enable full access?". Each menu's cursor starts on the current row.

// The titles of Codex's menus, as CodexMenu's head shows them.
const (
	CodexModelMenu    = "Select Model and Effort"
	CodexEffortMenu   = "Select Reasoning Level"
	CodexAdvancedMenu = "Advanced Reasoning"
	CodexModeMenu     = "Update Model Permissions"
	CodexFullAccess   = "Enable full access?"
)

// ↑ and ↓ alone on a row mark a menu scrolled to fit its pane.
var codexMenuRow = regexp.MustCompile(`^\s*([›»])?\s*([0-9]+)\.\s+(\S.*?)(?:\s{2,}|$)`)

// CodexMenu reads Codex's open menu: head, the lines above its rows, the
// rows it shows, top first, with Codex's "(current)" and "(default)" tags,
// and the row under the cursor. session is whether its footer offers s.
// ok is false while no menu is open.
func CodexMenu(g vt.Grid) (head string, rows []MenuRow, cursor int, session, ok bool) {
	y := g.Rows - 1
	for ; y >= 0 && !strings.Contains(rowText(g, y), "esc back"); y-- {
	}
	if y < 0 {
		return "", nil, 0, false, false
	}
	session = strings.Contains(rowText(g, y), "s session")
	top, gap := y, 0
	for y--; y >= 0 && gap < 3; y-- {
		l := rowText(g, y)
		m := codexMenuRow.FindStringSubmatch(l)
		if m == nil {
			if t := strings.TrimSpace(l); t != "" && t != "↑" && t != "↓" && len(l)-len(strings.TrimLeft(l, " ")) < 6 {
				break // the title
			}
			gap++ // a wrapped description, an arrow or a blank row
			continue
		}
		n, _ := strconv.Atoi(m[2])
		if len(rows) > 0 && n != rows[0].N-1 {
			break
		}
		rows = append([]MenuRow{{n, strings.TrimSpace(m[3])}}, rows...)
		if m[1] != "" {
			cursor = n
		}
		top, gap = y, 0
	}
	var lines []string
	for y = top - 1; y >= 0 && len(lines) < 4; y-- {
		if l := strings.TrimSpace(rowText(g, y)); l != "" {
			lines = append([]string{l}, lines...)
		}
	}
	return strings.Join(lines, " "), rows, cursor, session, len(rows) > 0 && cursor > 0
}

// CodexRow is the number of the row in rows that is value, or -1: a model
// id such as "gpt-6.1-terra" for "GPT-6.1 Terra", an effort such as
// "xhigh" for "Extra high", a CodexModes name, or "current" or "default"
// for the row Codex tags so.
func CodexRow(rows []MenuRow, value string) int {
	value = strings.ToLower(value)
	if value == "xhigh" {
		value = "extra-high"
	}
	for _, r := range rows {
		name := strings.ToLower(r.Name)
		if strings.Contains(name, "("+value+")") {
			return r.N
		}
		name = strings.NewReplacer(" (current)", "", " (default)", "").Replace(name)
		if strings.ReplaceAll(name, " ", "-") == value {
			return r.N
		}
	}
	return -1
}

// CodexModes are Codex's /permissions presets, as CodexRow names them.
var CodexModes = []string{"read-only", "ask-for-approval", "approve-for-me", "full-access"}

// CodexEfforts are the reasoning levels Codex's menus offer, lowest
// first; Max and Ultra sit under "More reasoning…".
var CodexEfforts = []string{"low", "medium", "high", "xhigh", "max", "ultra"}

// CodexFooter reads the model and effort under Codex's input box, as in
// "GPT-6.2-Astra xhigh · ~/repo": the model as its id, "gpt-6.2-astra".
// ok is false for a screen without that footer, as while a menu covers it.
func CodexFooter(g vt.Grid) (model, effort string, ok bool) {
	if _, _, _, _, open := CodexMenu(g); open {
		return "", "", false
	}
	for _, l := range bottomLines(g, 4) {
		before, _, found := strings.Cut(strings.TrimSpace(l), " · ")
		i := strings.LastIndex(before, " ")
		if !found || i < 0 {
			continue
		}
		if e := before[i+1:]; e == "default" || slices.Contains(CodexEfforts, e) {
			return strings.ToLower(strings.ReplaceAll(before[:i], " ", "-")), e, true
		}
	}
	return "", "", false
}

// CodexModelInfo describes one model from Codex's models_cache.json.
type CodexModelInfo struct {
	ID            string
	Name          string
	DefaultEffort string
	Efforts       []string
	ContextWindow int
}

// CodexModelCatalog reads Codex's models_cache.json in dir, sorted by
// priority, keeping models whose visibility is "list".
func CodexModelCatalog(dir string) []CodexModelInfo {
	b, err := os.ReadFile(filepath.Join(dir, "models_cache.json"))
	if err != nil {
		return nil
	}
	type effortEntry struct {
		Effort string `json:"effort"`
	}
	type entry struct {
		Slug                     string        `json:"slug"`
		DisplayName              string        `json:"display_name"`
		Visibility               string        `json:"visibility"`
		Priority                 int           `json:"priority"`
		DefaultReasoningLevel    string        `json:"default_reasoning_level"`
		SupportedReasoningLevels []effortEntry `json:"supported_reasoning_levels"`
		ContextWindow            int           `json:"context_window"`
	}
	var c struct{ Models []entry }
	if json.Unmarshal(b, &c) != nil {
		return nil
	}
	slices.SortStableFunc(c.Models, func(a, b entry) int { return a.Priority - b.Priority })
	var out []CodexModelInfo
	for _, m := range c.Models {
		if m.Visibility != "list" || m.Slug == "" {
			continue
		}
		var efforts []string
		for _, e := range m.SupportedReasoningLevels {
			if e.Effort != "" {
				efforts = append(efforts, e.Effort)
			}
		}
		name := m.DisplayName
		if name == "" {
			name = m.Slug
		}
		out = append(out, CodexModelInfo{
			ID:            m.Slug,
			Name:          name,
			DefaultEffort: m.DefaultReasoningLevel,
			Efforts:       efforts,
			ContextWindow: m.ContextWindow,
		})
	}
	return out
}

// CodexModels are the ids of the models Codex's /model lists, in its
// order, from the models_cache.json Codex keeps in dir, a CODEX_HOME; nil
// when it has none.
func CodexModels(dir string) []string {
	cat := CodexModelCatalog(dir)
	if len(cat) == 0 {
		return nil
	}
	out := make([]string, len(cat))
	for i, m := range cat {
		out[i] = m.ID
	}
	return out
}
