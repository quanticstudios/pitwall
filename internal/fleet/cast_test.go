package fleet

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/roster"
	"github.com/quanticstudios/pitwall/internal/skills"
)

func TestMatchModelID(t *testing.T) {
	cases := []struct {
		family, raw, want string
	}{
		{"claude", "opus", "opus"},
		{"claude", "claude-opus-5-5", "opus"},
		{"claude", "claude-opus-5-5[1m]", "opus"},
		{"claude", "claude-sonnet-5-5", "sonnet"},
		{"claude", "claude-fable-5-2", "fable"},
		{"claude", "claude-haiku-5-5", "haiku"},
		{"gpt", "gpt-6.2-sol", "sol"},
		{"gpt", "gpt-6.2-astra", "astra"},
		{"gpt", "gpt-6-luna", "luna"},
		{"gemini", "gemini-4-neon-high", "neon"},
		{"gemini", "Gemini 4 Neon (High)", "neon"},
		{"gemini", "gemini-4-carbon", "carbon"},
		{"gemini", "Gemini Helium (Medium)", "helium"},
		{"gemini", "gemini-helium-xhigh", "helium"},
		{"gemini", "Gemini Neon (High)", "neon"},
		{"", "gpt-6.2-sol", "sol"},
		{"claude", "gpt-6.2-sol", ""},
		{"claude", "", ""},
	}
	for _, tc := range cases {
		if got := MatchModelID(tc.family, tc.raw); got != tc.want {
			t.Errorf("MatchModelID(%q, %q) = %q, want %q", tc.family, tc.raw, got, tc.want)
		}
	}
}

func TestResolvePreset(t *testing.T) {
	s := config.Settings{
		Presets: []config.AgentPreset{
			{Name: "Opus high", Agent: "claude", Args: []string{"--model", "claude-opus-5-5", "--effort", "high", "--permission-mode", "default"}},
			{Name: "Opus medium", Agent: "claude", Args: []string{"--model", "claude-opus-5-5", "--effort", "medium"}},
			{Name: "Sonnet", Agent: "claude", Args: []string{"--model", "claude-sonnet-5-5", "--permission-mode", "default"}},
			{Name: "Sol", Agent: "codex", Args: []string{"-m", "gpt-6.2-sol", "--no-daemon"}},
			{Name: "Neon hyphen", Agent: "agy", Args: []string{"--model", "gemini-4-neon-high"}},
			{Name: "Carbon paren", Agent: "agy", Args: []string{"--model", "Gemini 4 Carbon (High)"}},
		},
	}

	// Exact CLI + model + effort match wins over other efforts.
	p, args, err := ResolvePreset(s, "opus", "medium")
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "Opus medium" || !slices.Equal(args, p.Args) {
		t.Fatalf("opus medium = (%q, %v), want Opus medium", p.Name, args)
	}

	// Preset without effort receives the agent's effort while keeping other flags.
	p, args, err = ResolvePreset(s, "sonnet", "high")
	if err != nil {
		t.Fatal(err)
	}
	wantSonnet := []string{"--model", "claude-sonnet-5-5", "--effort", "high", "--permission-mode", "default"}
	if p.Name != "Sonnet" || !slices.Equal(args, wantSonnet) {
		t.Fatalf("sonnet high = (%q, %v), want (Sonnet, %v)", p.Name, args, wantSonnet)
	}

	// Codex preset without effort adds -c model_reasoning_effort=<effort>.
	p, args, err = ResolvePreset(s, "sol", "xhigh")
	if err != nil {
		t.Fatal(err)
	}
	wantSol := []string{"-m", "gpt-6.2-sol", "-c", "model_reasoning_effort=xhigh", "--no-daemon"}
	if p.Name != "Sol" || !slices.Equal(args, wantSol) {
		t.Fatalf("sol xhigh = (%q, %v), want (Sol, %v)", p.Name, args, wantSol)
	}

	// A GPT model no preset names borrows the Sol preset's flags.
	p, args, err = ResolvePreset(s, "astra", "medium")
	if err != nil {
		t.Fatal(err)
	}
	wantAstra := []string{"-m", "gpt-6.3-astra", "-c", "model_reasoning_effort=medium", "--no-daemon"}
	if p.Name != "Sol" || !slices.Equal(args, wantAstra) || !slices.Equal(p.Args, wantAstra) {
		t.Fatalf("astra medium = (%q, %v), want (Sol, %v)", p.Name, args, wantAstra)
	}

	// agy hyphenated effort suffix is adjusted cleanly.
	p, args, err = ResolvePreset(s, "neon", "medium")
	if err != nil {
		t.Fatal(err)
	}
	wantNeon := []string{"--model", "gemini-4-neon-medium"}
	if p.Name != "Neon hyphen" || !slices.Equal(args, wantNeon) {
		t.Fatalf("neon medium = (%q, %v), want (Neon hyphen, %v)", p.Name, args, wantNeon)
	}

	// agy parenthesized effort suffix is adjusted cleanly.
	p, args, err = ResolvePreset(s, "carbon", "xhigh")
	if err != nil {
		t.Fatal(err)
	}
	wantCarbon := []string{"--model", "Gemini 4 Carbon (XHigh)"}
	if p.Name != "Carbon paren" || !slices.Equal(args, wantCarbon) {
		t.Fatalf("carbon xhigh = (%q, %v), want (Carbon paren, %v)", p.Name, args, wantCarbon)
	}

	// Missing preset returns a clear error naming the model and the preset needed.
	_, _, err = ResolvePreset(s, "haiku", "medium")
	if err == nil {
		t.Fatal("expected error for missing haiku preset")
	}
	for _, want := range []string{"Haiku 5.5", "haiku", "claude", "Haiku 5.5 medium"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing preset error %q does not mention %q", err.Error(), want)
		}
	}

	// Preset without --model / -m cannot be cast; error explains why and names it.
	sUnmodeled := config.Settings{
		Presets: []config.AgentPreset{
			{Name: "Codex default", Agent: "codex", Args: []string{"--no-daemon"}},
		},
	}
	_, _, err = ResolvePreset(sUnmodeled, "sol", "high")
	if err == nil {
		t.Fatal("expected error when only unmodeled codex preset exists")
	}
	for _, want := range []string{"GPT-6.2 Sol", "Codex default", "-m / --model", "cannot be cast"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("unmodeled preset error %q does not mention %q", err.Error(), want)
		}
	}
}

func TestBuildFirstPromptOrderAndPerCLI(t *testing.T) {
	home := t.TempDir()
	skillRoot := filepath.Join(home, ".agents", "skills")
	writeSkill := func(name, body string) {
		p := filepath.Join(skillRoot, name, "SKILL.md")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("---\nname: "+name+"\n---\n"+body+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeSkill("pitwall", "PITWALL SKILL BODY")
	writeSkill("ux-ui", "UX UI SKILL BODY")
	writeSkill("agent-desktop", "DESKTOP SKILL BODY")

	cat := skills.Discover(skills.Env{
		Home:            home,
		ConfigHome:      filepath.Join(home, ".config"),
		ClaudeConfigDir: filepath.Join(home, ".claude"),
		CodexHome:       filepath.Join(home, ".codex"),
	})
	var res []skills.Resolved
	for _, name := range []string{"pitwall", "ux-ui", "agent-desktop"} {
		r, ok := cat.Resolve(name, model.ProviderCodex)
		if !ok {
			t.Fatalf("Resolve(%q) failed", name)
		}
		res = append(res, r)
	}

	const (
		contract = "CONTRACT: stay inside your worktree."
		brief    = "ROLE BRIEF: you are the designer."
		task     = "TASK: design the empty state."
	)

	// 1. agy: every skill slashed at the very start, then contract, brief, task.
	agyPrompt, err := BuildFirstPrompt(model.ProviderAntigravity, res, contract, brief, task)
	if err != nil {
		t.Fatal(err)
	}
	wantPrefix := "/pitwall /ux-ui /agent-desktop " + contract + "\n\n" + brief + "\n\n" + task
	if agyPrompt != wantPrefix {
		t.Errorf("agy prompt =\n%q\nwant:\n%q", agyPrompt, wantPrefix)
	}

	// 2. Claude: first skill slashed, rest pasted, then ---, contract, brief, task.
	claudePrompt, err := BuildFirstPrompt(model.ProviderClaude, res, contract, brief, task)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(claudePrompt, "/pitwall ## Skill: ux-ui") {
		t.Errorf("claude prompt should start with first slash then pasted rest:\n%s", claudePrompt)
	}
	if strings.Contains(claudePrompt, "PITWALL SKILL BODY") {
		t.Errorf("claude prompt should slash first skill, not paste it:\n%s", claudePrompt)
	}
	checkOrder(t, "claude", claudePrompt, []string{
		"/pitwall",
		"UX UI SKILL BODY",
		"DESKTOP SKILL BODY",
		contract,
		brief,
		task,
	})

	// 3. Codex: every skill pasted, then ---, contract, brief, task.
	codexPrompt, err := BuildFirstPrompt(model.ProviderCodex, res, contract, brief, task)
	if err != nil {
		t.Fatal(err)
	}
	if strings.HasPrefix(codexPrompt, "/") {
		t.Errorf("codex prompt should paste skills, not slash:\n%s", codexPrompt)
	}
	checkOrder(t, "codex", codexPrompt, []string{
		"PITWALL SKILL BODY",
		"UX UI SKILL BODY",
		"DESKTOP SKILL BODY",
		contract,
		brief,
		task,
	})
}

func checkOrder(t *testing.T, label, text string, needles []string) {
	t.Helper()
	prev := -1
	for _, n := range needles {
		idx := strings.Index(text, n)
		if idx < 0 {
			t.Fatalf("%s prompt missing %q:\n%s", label, n, text)
		}
		if idx <= prev {
			t.Fatalf("%s prompt has %q out of order (at %d, prev %d):\n%s", label, n, idx, prev, text)
		}
		prev = idx
	}
}

func TestAgentSkillSpecsDefaultVsUserPicked(t *testing.T) {
	builtinDesigner := roster.Agent{Name: "designer", Source: "builtin", Skills: []string{"ux-ui", "agent-desktop"}}
	customDesigner := roster.Agent{Name: "designer", Source: "/repo/.pitwall/agents/designer.md", Skills: []string{"ux-ui"}}

	// All built-in defaults: global + role skills have Default == true.
	sDefault := config.Settings{AgentSkills: []string{"pitwall"}}
	specs := AgentSkillSpecs(sDefault, builtinDesigner)
	for _, sp := range specs {
		if !sp.Default {
			t.Errorf("default spec %+v should have Default=true", sp)
		}
	}

	// Explicit [agents] skills makes global skills user-picked, while built-in role stays default.
	sGlobal := config.Settings{AgentSkills: []string{"pitwall", "my-skill"}, AgentSkillsSet: true}
	specs = AgentSkillSpecs(sGlobal, builtinDesigner)
	if specs[0].Default || specs[1].Default || !specs[2].Default {
		t.Errorf("explicit global specs = %+v", specs)
	}

	// Explicit [agents.designer] skills makes role skills user-picked.
	sRole := config.Settings{
		AgentSkills: []string{"pitwall"},
		AgentOverrides: map[string]config.AgentOverrideSettings{
			"designer": {Skills: []string{"custom-ui"}, SkillsSet: true},
		},
	}
	overridden := builtinDesigner
	overridden.Skills = []string{"custom-ui"}
	specs = AgentSkillSpecs(sRole, overridden)
	if !specs[0].Default || specs[1].Default {
		t.Errorf("overridden role specs = %+v", specs)
	}

	// Custom agent file makes its role skills user-picked.
	specs = AgentSkillSpecs(sDefault, customDesigner)
	if !specs[0].Default || specs[1].Default {
		t.Errorf("custom file specs = %+v", specs)
	}
}

func TestFamiliesOnAndOverQuota(t *testing.T) {
	s := config.Settings{
		Models: config.ModelsSettings{ProvidersOff: []string{"gpt"}},
		Presets: []config.AgentPreset{
			{Name: "Opus", Agent: "claude", Args: []string{"--model", "claude-opus-5-5"}},
		},
	}
	installed := map[string]bool{"claude": true, "codex": true}
	look := func(name string) (string, error) {
		if installed[name] {
			return "/usr/bin/" + name, nil
		}
		return "", errors.New("not found")
	}
	on := FamiliesOn(s, look, nil)
	if !on["claude"] || on["gpt"] || on["gemini"] {
		t.Fatalf("FamiliesOn = %v, want claude=true gpt=false gemini=false", on)
	}
	// extraPrograms enables gemini when caller PATH has agy.
	onExtra := FamiliesOn(s, look, map[string]string{"agy": "/opt/agy"})
	if !onExtra["gemini"] {
		t.Fatalf("FamiliesOn with extraPrograms = %v, want gemini=true", onExtra)
	}

	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	state := RouteState{
		Now: now,
		Limits: []flow.Limit{
			{
				Provider: model.ProviderClaude,
				Seen:     now.Add(-time.Minute),
				Windows:  []flow.Window{{Minutes: 300, Used: 86, Resets: now.Add(time.Hour)}},
			},
		},
	}
	if !ModelOverQuota(s, state, "opus") {
		t.Error("opus should be over quota at 86%")
	}
	if ModelOverQuota(s, state, "sol") {
		t.Error("sol should not be over quota with no codex limit")
	}
}

func TestCycleCastFromState(t *testing.T) {
	st := model.State{
		Sessions: []model.Session{
			{ID: "s1", Name: "work", FleetOwner: "owner"},
			{ID: "s2", Name: "empty"},
		},
		Workspaces: []model.Workspace{
			{ID: "owner", SessionID: "s1"},
			{ID: "parent", SessionID: "s1"},
			{ID: "child", SessionID: "s1", Parent: "parent"},
			{ID: "sibling", SessionID: "s1"},
			{ID: "alone", SessionID: "s2"},
		},
		Fleet: map[string]model.FleetPlan{
			"owner":  {Cast: map[string]string{"engineer": "opus"}},
			"parent": {Cast: map[string]string{"engineer": "neon"}},
		},
	}

	// Direct tab cast wins.
	if got := CycleCastFromState(st, "parent", "s1"); got["engineer"] != "neon" {
		t.Fatalf("direct cast = %v, want neon", got)
	}
	// Child tab falls back to tab.Parent's cast.
	if got := CycleCastFromState(st, "child", "s1"); got["engineer"] != "neon" {
		t.Fatalf("parent fallback cast = %v, want neon", got)
	}
	// Unparented tab in s1 falls back to session's FleetOwner.
	if got := CycleCastFromState(st, "sibling", ""); got["engineer"] != "opus" {
		t.Fatalf("session FleetOwner fallback cast = %v, want opus", got)
	}
	// Session ID alone falls back to FleetOwner.
	if got := CycleCastFromState(st, "", "s1"); got["engineer"] != "opus" {
		t.Fatalf("session-only FleetOwner cast = %v, want opus", got)
	}
	// Session without FleetOwner or cast returns nil.
	if got := CycleCastFromState(st, "alone", "s2"); got != nil {
		t.Fatalf("empty session cast = %v, want nil", got)
	}
}

func TestAuthorModelFromState(t *testing.T) {
	s := config.Settings{
		Presets: []config.AgentPreset{
			{Name: "Sol high", Agent: "codex", Args: []string{"-m", "gpt-6.2-sol"}},
			{Name: "Opus high", Agent: "claude", Args: []string{"--model", "claude-opus-5-5"}},
		},
	}
	st := model.State{
		Fleet: map[string]model.FleetPlan{
			"orch": {
				Tasks: []model.FleetTask{
					{
						ID:        "ENG-10",
						Ticket:    "ENG-10",
						Branch:    "feat-10",
						Workspace: "w1",
						Outcome:   &model.FleetOutcome{Drivers: []string{"Sol high"}},
					},
				},
			},
		},
		Workspaces: []model.Workspace{
			{ID: "w2", Branch: "feat-20", Lane: model.Lane{Agent: "engineer", Model: "claude-opus-5-5"}},
			{ID: "w3", Branch: "feat-20", Lane: model.Lane{Agent: "reviewer", Model: "gpt-6.2-sol"}},
		},
		Closed: []model.ClosedTab{
			{
				Tab:  model.Workspace{ID: "w4", Branch: "feat-30"},
				Pane: model.Pane{ID: "p4", WorkspaceID: "w4", Provider: model.ProviderAntigravity, Model: "gemini-4-neon-high"},
			},
		},
	}

	if got := AuthorModelFromState(st, s, "orch", "ENG-10", "ENG-10", "", 0); got != "sol" {
		t.Errorf("from fleet task = %q, want sol", got)
	}
	if got := AuthorModelFromState(st, s, "orch", "", "", "origin/feat-20", 0); got != "opus" {
		t.Errorf("from live branch (skipping reviewer) = %q, want opus", got)
	}
	if got := AuthorModelFromState(st, s, "orch", "", "", "feat-30", 0); got != "neon" {
		t.Errorf("from closed tab = %q, want neon", got)
	}

	// Custom preset with unrecognized model string resolves family from the preset's CLI.
	s.Presets = append(s.Presets, config.AgentPreset{Name: "Claude Next", Agent: "claude", Args: []string{"--model", "claude-next-preview"}})
	st.Workspaces = append(st.Workspaces,
		model.Workspace{ID: "w5", Branch: "feat-40", Lane: model.Lane{Agent: "engineer", Driver: "Claude Next", Model: "claude-next-preview"}},
		model.Workspace{ID: "w6", Branch: "feat-50", Lane: model.Lane{Agent: "engineer", Model: "gemini-future-1"}},
	)
	if got := AuthorModelFromState(st, s, "orch", "", "", "feat-40", 0); got != "claude" {
		t.Errorf("from custom claude preset = %q, want claude", got)
	}
	if got := AuthorModelFromState(st, s, "orch", "", "", "feat-50", 0); got != "gemini" {
		t.Errorf("from raw gemini model string = %q, want gemini", got)
	}
}

func TestLoadRosterMergesRanksByPerAxis(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	s := config.Settings{
		AgentOverrides: map[string]config.AgentOverrideSettings{
			"designer": {
				RanksBy: map[roster.Axis]int{roster.AxisCost: 0},
			},
		},
	}
	agents, errs := LoadRoster(s, "")
	if len(errs) != 0 {
		t.Fatalf("LoadRoster errs: %v", errs)
	}
	des, ok := FindAgent(agents, "designer")
	if !ok {
		t.Fatal("designer missing")
	}
	// Built-in designer has {intel: 1, ui_taste: 3, writing: 0, cost: 1}.
	// Overriding only cost=0 must keep intel=1 and ui_taste=3.
	if des.RanksBy[roster.AxisIntel] != 1 || des.RanksBy[roster.AxisUITaste] != 3 || des.RanksBy[roster.AxisWriting] != 0 || des.RanksBy[roster.AxisCost] != 0 {
		t.Fatalf("merged designer RanksBy = %v, want intel=1 ui_taste=3 writing=0 cost=0", des.RanksBy)
	}
}
