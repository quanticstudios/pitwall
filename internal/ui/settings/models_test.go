package settings

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/gpu/headless"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/skills"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

func testModelsSkillEnv(t *testing.T) skills.Env {
	t.Helper()
	home := t.TempDir()
	agentsSkills := filepath.Join(home, ".agents", "skills")
	writeSkill := func(name, desc string) {
		dir := filepath.Join(agentsSkills, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		body := "---\nname: " + name + "\ndescription: " + desc + "\n---\n# " + name + "\n"
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for name, desc := range map[string]string{
		"agent-desktop":       "Run, see, and drive GUI apps on a private display.",
		"code-review":         "Review changes since a base commit.",
		"codebase-design":     "Shared vocabulary for designing deep modules with clean seams.",
		"diagnosing-bugs":     "Diagnosis loop for hard bugs and performance regressions.",
		"fleet":               "Run a batch of tickets in parallel worktrees.",
		"impeccable":          "Design, critique, audit, and polish frontend interfaces and design systems.",
		"investigate-first":   "Diagnose ambiguous failures before editing.",
		"modern-web-guidance": "Look up modern web platform patterns.",
		"pitwall":             "Message other coding agents in pitwall panes.",
		"pro-design":          "Design and implement responsive interfaces.",
		"prototype":           "Build a throwaway prototype to answer a design question.",
		"reviewing-design":    "Review visual design across typography and spacing.",
		"surgical-patch":      "Fix bugs at the narrowest responsible layer.",
		"tdd":                 "Test-driven development: failing test first.",
		"unslop":              "Cut filler from user-facing writing.",
		"ux-ui":               "Frontend design workflow covering visual direction and polish.",
		"verify-and-stop":     "Prove existing work meets acceptance conditions.",
	} {
		writeSkill(name, desc)
	}
	return skills.Env{
		Home:            home,
		ConfigHome:      filepath.Join(home, ".config"),
		ClaudeConfigDir: filepath.Join(home, ".claude"),
		CodexHome:       filepath.Join(home, ".codex"),
	}
}

func testModelsView(t *testing.T) *ModelsView {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	return LoadModelsView(config.Settings{}, "", testModelsSkillEnv(t))
}

func TestModelsViewAutoCastAndReasons(t *testing.T) {
	mv := testModelsView(t)

	wantInitial := map[string]struct {
		model, reason, author string
	}{
		"orchestrator": {"fable", "pinned", ""},
		"designer":     {"opus", "auto", ""},
		"frontend":     {"astra", "auto", ""},
		"engineer":     {"astra", "auto", ""},
		"mechanic":     {"haiku", "auto", ""},
		"reviewer":     {"neon", "other-family", "astra"},
		"qa":           {"sol", "auto", ""},
		"docs":         {"neon", "auto", ""},
		"investigator": {"opus", "auto", ""},
	}
	if d, f, r := mv.Cast["designer"].Effort, mv.Cast["frontend"].Effort, mv.Cast["reviewer"].Effort; d != "high" || f != "medium" || r != "high" {
		t.Errorf("cast effort designer=%q frontend=%q reviewer=%q, want high, medium (astra as doer), high", d, f, r)
	}
	for name, want := range wantInitial {
		got := mv.Cast[name]
		if got.Model != want.model || got.Reason != want.reason || got.Author != want.author {
			t.Errorf("initial cast[%s] = (%q, %q, author=%q), want (%q, %q, author=%q)",
				name, got.Model, got.Reason, got.Author, want.model, want.reason, want.author)
		}
	}

	// Mechanic ranks by cost alone; luna is cheaper than haiku but below its min_intel.
	mech := mv.Cast["mechanic"]
	if len(mech.Ranked) == 0 || mech.Ranked[0].Model != "haiku" || mech.Ranked[0].Total != 28.5 {
		t.Fatalf("mechanic cast: %+v", mech.Ranked)
	}
	if i := slices.IndexFunc(mech.Ranked, func(r CastRanked) bool { return r.Model == "luna" }); i < 0 || mech.Ranked[i].Out == "" {
		t.Fatalf("luna is not out of mechanic: %+v", mech.Ranked)
	}

	// Reviewer excludes thinkers and engineer's family (gpt).
	rev := mv.Cast["reviewer"]
	outByModel := map[string]string{}
	for _, r := range rev.Ranked {
		if r.Out != "" {
			outByModel[r.Model] = r.Out
		}
	}
	if outByModel["fable"] != "thinker, decides only" || outByModel["sol"] != "author's family" {
		t.Errorf("reviewer excluded reasons = %v", outByModel)
	}

	// Pull Sol's cost down to 5: qa moves to helium, recording Boards alone = sol with
	// updated totals; frontend and engineer keep their prefer list (astra), so the reviewer still checks astra.
	edits := mv.SetScore("sol", AxisCost, 5)
	if len(edits) != 1 || edits[0].Table != "models.sol" || edits[0].Key != "cost" || edits[0].Value == nil || *edits[0].Value != "5" {
		t.Fatalf("SetScore(sol, cost, 5) edits = %+v", edits)
	}
	for agentName, want := range map[string]string{"qa": "helium"} {
		c := mv.Cast[agentName]
		if c.Model != want || c.DefaultModel != "sol" || c.PickTotal <= c.DefaultTotal {
			t.Errorf("after sol cost=5, cast[%s] = %+v, want model=%s default=sol with PickTotal>DefaultTotal", agentName, c, want)
		}
	}
	if fc := mv.Cast["frontend"]; fc.Model != "astra" {
		t.Errorf("after sol cost=5, frontend = %+v, want astra from its prefer list", fc)
	}
	if rc := mv.Cast["reviewer"]; rc.Model != "neon" || rc.Author != "astra" || rc.Reason != "other-family" {
		t.Errorf("after sol cost=5, reviewer = %+v, want neon checking astra", rc)
	}

	// Skip Claude: orchestrator falls back to best thinker (astra: 50 vs carbon: 43.5),
	// and Claude models list "Claude Code off".
	edits = mv.SetProvider("claude", false)
	if len(edits) != 1 || edits[0].Table != "models" || edits[0].Key != "providers_off" || edits[0].Value == nil || *edits[0].Value != `["claude"]` {
		t.Fatalf("SetProvider(claude, false) edits = %+v", edits)
	}
	if oc := mv.Cast["orchestrator"]; oc.Model != "astra" || oc.Reason != "pin-fallback" {
		t.Errorf("with claude off, orchestrator = %+v, want astra pin-fallback", oc)
	}
	foundClaudeOff := false
	for _, r := range mv.Cast["designer"].Ranked {
		if r.Model == "opus" && r.Out == "Claude Code off" {
			foundClaudeOff = true
		}
	}
	if !foundClaudeOff {
		t.Errorf("designer why missing opus (Claude Code off): %+v", mv.Cast["designer"].Ranked)
	}

	// Skip Gemini too (only GPT left): reviewer falls back to same-family.
	mv.SetProvider("gemini", false)
	if rc := mv.Cast["reviewer"]; rc.Model != "astra" || rc.Reason != "same-family" {
		t.Errorf("only gpt on: reviewer = %+v, want astra same-family", rc)
	}

	// Skip all providers: casts are empty without panicking.
	mv.SetProvider("gpt", false)
	if oc := mv.Cast["orchestrator"]; oc.Model != "" {
		t.Errorf("all off: orchestrator model = %q, want empty", oc.Model)
	}
	if dc := mv.Cast["designer"]; dc.Model != "" {
		t.Errorf("all off: designer model = %q, want empty", dc.Model)
	}

	// Re-enable all providers: providers_off key is removed (nil value).
	mv.SetProvider("claude", true)
	mv.SetProvider("gpt", true)
	edits = mv.SetProvider("gemini", true)
	if len(edits) != 1 || edits[0].Table != "models" || edits[0].Key != "providers_off" || edits[0].Value != nil {
		t.Fatalf("all providers back on: edits = %+v, want removal", edits)
	}
}

func TestModelsViewConfigEditsOnlyDefaults(t *testing.T) {
	mv := testModelsView(t)
	if got := mv.ConfigPreview(); got != "# Nothing changed. Auto uses the board scores." {
		t.Fatalf("clean ConfigPreview = %q", got)
	}

	// Score snap/clamp and removal when reset back to board default.
	edits := mv.SetScore("sol", AxisCost, 5.74) // snaps to 5.5
	if len(edits) != 1 || edits[0].Table != "models.sol" || edits[0].Key != "cost" || edits[0].Value == nil || *edits[0].Value != "5.5" {
		t.Fatalf("snapped score edit = %+v", edits)
	}
	if got := mv.SetScore("sol", AxisCost, 9); len(got) != 1 || got[0].Value != nil {
		t.Fatalf("score back to default = %+v, want nil removal", got)
	}

	// Weights write only axes that differ from defaults (nil removes unchanged keys).
	if got := mv.SetWeight("orchestrator", AxisIntel, 2); got != nil {
		t.Fatalf("pinned orchestrator accepted weight edit: %+v", got)
	}
	wEdits := mv.SetWeight("designer", AxisUITaste, 2)
	if len(wEdits) != 4 {
		t.Fatalf("weight edits count = %d, want 4", len(wEdits))
	}
	for _, e := range wEdits {
		if e.Table != "agents.designer.ranks_by" {
			t.Errorf("unexpected weight edit table: %+v", e)
		}
		if e.Key == "ui_taste" {
			if e.Value == nil || *e.Value != "2" {
				t.Errorf("changed axis ui_taste = %+v, want \"2\"", e)
			}
		} else if e.Value != nil {
			t.Errorf("unchanged axis %s should emit nil removal, got %+v", e.Key, e)
		}
	}
	// Reset weight back to default removes all 4 keys.
	wReset := mv.ResetWeight("designer", AxisUITaste)
	if len(wReset) != 4 {
		t.Fatalf("weight reset count = %d, want 4", len(wReset))
	}
	for _, e := range wReset {
		if e.Table != "agents.designer.ranks_by" || e.Value != nil {
			t.Errorf("weight reset expected nil, got %+v", e)
		}
	}

	// Skills edits for "all" ([agents] skills) and a named agent ([agents.designer] skills).
	addAll := mv.AddSkill("all", "tdd")
	if len(addAll) != 1 || addAll[0].Table != "agents" || addAll[0].Key != "skills" || addAll[0].Value == nil || *addAll[0].Value != `["pitwall", "tdd"]` {
		t.Fatalf("add all skill = %+v", addAll)
	}
	if dup := mv.AddSkill("all", "tdd"); dup != nil {
		t.Fatalf("duplicate add should be no-op, got %+v", dup)
	}
	rmAll := mv.RemoveSkill("all", "tdd")
	if len(rmAll) != 1 || rmAll[0].Table != "agents" || rmAll[0].Key != "skills" || rmAll[0].Value != nil {
		t.Fatalf("remove back to default = %+v, want nil", rmAll)
	}

	// Apply real edits to a temp config.toml and verify file contents and removals.
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("# keep me\n[theme]\nname = \"aide-dark\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var allEdits []ModelsEdit
	allEdits = append(allEdits, mv.SetProvider("gpt", false)...)
	allEdits = append(allEdits, mv.SetScore("opus", AxisUITaste, 8.5)...)
	allEdits = append(allEdits, mv.SetWeight("designer", AxisCost, 2)...)
	allEdits = append(allEdits, mv.AddSkill("designer", "impeccable")...)
	if err := ApplyModelsEdits(path, allEdits); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	got := string(data)
	for _, want := range []string{
		"# keep me",
		"[models]\nproviders_off = [\"gpt\"]",
		"[models.opus]\nui_taste = 8.5",
		"[agents.designer.ranks_by]\ncost = 2",
		"[agents.designer]\nskills = [\"ux-ui\", \"agent-desktop\", \"impeccable\"]",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("config.toml missing %q:\n%s", want, got)
		}
	}
	for _, unwanted := range []string{"intel = 1", "ui_taste = 3", "writing = 0"} {
		if strings.Contains(got, unwanted) {
			t.Errorf("config.toml wrote unchanged default weight %q:\n%s", unwanted, got)
		}
	}
	preview := mv.ConfigPreview()
	for _, want := range []string{"[models]", "[models.opus]", "ui_taste = 8.5  # boards: 5", "[agents.designer.ranks_by]", "cost = 2", "[agents.designer]"} {
		if !strings.Contains(preview, want) {
			t.Errorf("ConfigPreview missing %q:\n%s", want, preview)
		}
	}
	for _, unwanted := range []string{"intel = 1", "ui_taste = 3", "writing = 0"} {
		if strings.Contains(preview, unwanted) {
			t.Errorf("ConfigPreview included unchanged weight %q:\n%s", unwanted, preview)
		}
	}

	// Resetting everything removes every written key while preserving # keep me.
	var resets []ModelsEdit
	resets = append(resets, mv.SetProvider("gpt", true)...)
	resets = append(resets, mv.ResetAllScores()...)
	resets = append(resets, mv.ResetAllWeights()...)
	resets = append(resets, mv.ResetAllSkills()...)
	if err := ApplyModelsEdits(path, resets); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(path)
	for _, gone := range []string{"providers_off", "ui_taste = 8.5", "cost = 2", "impeccable"} {
		if strings.Contains(string(after), gone) {
			t.Errorf("config.toml still contains %q after reset:\n%s", gone, after)
		}
	}
	if !strings.Contains(string(after), "# keep me") {
		t.Errorf("config.toml lost user comment:\n%s", after)
	}
}

func TestModelsViewSkillSearchAndNoBoard(t *testing.T) {
	mv := testModelsView(t)

	// No-board flags from real boards and slider caption text.
	luna := mv.findModel("luna")
	if !luna.Scores[AxisUITaste].NoBoard || !mv.findModel("opus").Scores[AxisUITaste].NoBoard {
		t.Fatalf("expected opus and luna ui_taste to be NoBoard: %+v", luna.Scores)
	}
	if got := sliderWasText(sliderSpec{value: 5, base: 5, noBoard: true, isScore: true}); got != "no board, default 5" {
		t.Errorf("no-board unmoved caption = %q", got)
	}
	if got := sliderWasText(sliderSpec{value: 7, base: 5, noBoard: true, isScore: true}); got != "default 5, no board" {
		t.Errorf("no-board moved caption = %q", got)
	}
	if got := sliderWasText(sliderSpec{value: 5, base: 9, noBoard: false, isScore: true}); got != "boards 9" {
		t.Errorf("board moved caption = %q", got)
	}
	if got := sliderWasText(sliderSpec{value: 2, base: 1, isScore: false}); got != "default 1" {
		t.Errorf("weight moved caption = %q", got)
	}

	// Skill search excludes skills already on the row and ranks prefix > name contains > desc contains.
	allHits := mv.SearchSkills("designer", "")
	for _, sk := range allHits {
		if sk.Name == "ux-ui" || sk.Name == "agent-desktop" {
			t.Errorf("SearchSkills included already-assigned skill %q", sk.Name)
		}
	}
	hits := mv.SearchSkills("engineer", "design")
	if len(hits) < 3 {
		t.Fatalf("SearchSkills('design') too few hits: %+v", hits)
	}
	// Name contains ("codebase-design", "pro-design", "reviewing-design") must come before description-only matches (e.g. "impeccable").
	idxName, idxDesc := -1, -1
	for i, h := range hits {
		if h.Name == "codebase-design" {
			idxName = i
		}
		if h.Name == "impeccable" {
			idxDesc = i
		}
	}
	if idxName < 0 || idxDesc < 0 || idxName >= idxDesc {
		t.Errorf("expected name match before desc match: codebase-design=%d, impeccable=%d", idxName, idxDesc)
	}
	// Prefix match beats mid-name contains.
	pHits := mv.SearchSkills("engineer", "pro")
	if len(pHits) < 2 || pHits[0].Name != "pro-design" || pHits[1].Name != "prototype" {
		t.Errorf("prefix search 'pro' order = %+v", pHits[:min(3, len(pHits))])
	}
	if none := mv.SearchSkills("engineer", "zzzz-no-such-skill"); len(none) != 0 {
		t.Errorf("expected 0 hits, got %+v", none)
	}
}

func TestModelsPageUIInteractions(t *testing.T) {
	mv := testModelsView(t)
	var emitted []ModelsEdit
	mv.OnEdit = func(es []ModelsEdit) { emitted = append(emitted, es...) }

	var p Page
	p.Models = mv
	p.Show(filepath.Join(t.TempDir(), "config.toml"))
	p.focusSearch = false
	p.cat = catModels

	var r input.Router
	var ops op.Ops
	winSize := image.Pt(1400, 900)
	frame := func() Result {
		ops.Reset()
		gtx := gl.Context{
			Ops:         &ops,
			Source:      r.Source(),
			Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: gl.Exact(winSize),
			Now:         time.Unix(1e9, 0),
		}
		res := p.Keys(gtx)
		if l := p.Layout(gtx, theme.Dark(), p.s, nil); l != None {
			res = l
		}
		r.Frame(&ops)
		return res
	}
	pressKey := func(name key.Name) Result {
		r.Queue(key.Event{Name: name, State: key.Press})
		res := frame()
		r.Queue(key.Event{Name: name, State: key.Release})
		frame()
		return res
	}

	// Initial frame renders wide two-column layout and selects designer by default.
	frame()
	if p.md.selAgent != "designer" {
		t.Fatalf("default selected agent = %q, want designer", p.md.selAgent)
	}

	// 1. Provider dropdown: open Claude Code dropdown and pick Skip.
	const provDD = "models:prov:claude"
	p.btn("dd:" + provDD).Click()
	frame()
	if p.dd != provDD {
		t.Fatalf("provider dropdown not open: p.dd = %q", p.dd)
	}
	p.btn(provDD + ":skip").Click()
	frame()
	if mv.providerUse("claude") {
		t.Fatal("claude still enabled after picking Skip")
	}
	if len(emitted) == 0 || emitted[len(emitted)-1].Key != "providers_off" {
		t.Fatalf("expected providers_off edit, got %+v", emitted)
	}
	// Restore Claude to Use.
	p.btn("dd:" + provDD).Click()
	frame()
	p.btn(provDD + ":use").Click()
	frame()
	if !mv.providerUse("claude") {
		t.Fatal("claude not re-enabled after picking Use")
	}

	// 2. Sources disclosure toggle on opus.
	if p.md.sourcesOpen["opus"] {
		t.Fatal("sources started open")
	}
	p.btn("models:src:opus").Click()
	frame()
	if !p.md.sourcesOpen["opus"] {
		t.Fatal("clicking Sources did not expand opus sources")
	}
	p.btn("models:src:opus").Click()
	frame()
	if p.md.sourcesOpen["opus"] {
		t.Fatal("second click did not collapse opus sources")
	}

	// 3. Score slider keyboard + reset button + Reset all to boards.
	sl := p.md.slider("s:opus:cost")
	r.Queue(key.FocusEvent{Focus: true}) // ensure router is warm
	frame()
	// Drive slider directly via focused keyboard LeftArrow (cost 6 -> 5.5).
	slOps := op.Ops{}
	var slRouter input.Router
	slGtx := func() gl.Context {
		slOps.Reset()
		return gl.Context{
			Ops:         &slOps,
			Source:      slRouter.Source(),
			Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: gl.Exact(image.Pt(140, 80)),
			Now:         time.Unix(1e9, 0),
		}
	}
	var testSl modelSlider
	// Press on track at the left edge (x=7) -> snaps to min (1).
	_, _, _ = testSl.layout(&p, slGtx(), sliderSpec{label: "Cost", min: 1, max: 10, step: 0.5, value: 6, base: 6, isScore: true})
	slRouter.Frame(&slOps)
	slRouter.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(7, 30)})
	_, v, ch := testSl.layout(&p, slGtx(), sliderSpec{label: "Cost", min: 1, max: 10, step: 0.5, value: 6, base: 6, isScore: true})
	slRouter.Frame(&slOps)
	if !ch || v != 1 {
		t.Fatalf("track press at left edge: changed=%v v=%v, want true, 1", ch, v)
	}
	// Drag to midpoint -> snaps to 5.5 (Gio translates Move while pressed into Drag).
	slRouter.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(70, 30)})
	_, v, ch = testSl.layout(&p, slGtx(), sliderSpec{label: "Cost", min: 1, max: 10, step: 0.5, value: 1, base: 6, isScore: true})
	slRouter.Frame(&slOps)
	if !ch || v != 5.5 {
		t.Fatalf("track drag to mid: changed=%v v=%v, want true, 5.5", ch, v)
	}
	slRouter.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: f32.Pt(70, 30)})
	// Right arrow steps 5.5 -> 6.
	slRouter.Queue(key.Event{Name: key.NameRightArrow, State: key.Press})
	_, v, ch = testSl.layout(&p, slGtx(), sliderSpec{label: "Cost", min: 1, max: 10, step: 0.5, value: 5.5, base: 6, isScore: true})
	slRouter.Frame(&slOps)
	if !ch || v != 6 {
		t.Fatalf("RightArrow step: changed=%v v=%v, want true, 6", ch, v)
	}
	// Reset icon restores base.
	testSl.resetBtn.Click()
	_, v, ch = testSl.layout(&p, slGtx(), sliderSpec{label: "Cost", min: 1, max: 10, step: 0.5, value: 8, base: 6, isScore: true})
	if !ch || v != 6 {
		t.Fatalf("reset icon click: changed=%v v=%v, want true, 6", ch, v)
	}
	_ = sl

	// Override a score and click "Reset all to boards".
	mv.SetScore("sol", AxisCost, 5)
	frame()
	p.btn("models:reset-scores").Click()
	frame()
	if mv.HasScoreOverrides() {
		t.Fatal("Reset all to boards did not clear score overrides")
	}

	// 4. Auto cast agent selection via click (mechanic, orchestrator).
	p.btn("models:cast:mechanic").Click()
	frame()
	if p.md.selAgent != "mechanic" {
		t.Fatalf("after clicking mechanic, selAgent = %q", p.md.selAgent)
	}
	p.btn("models:cast:orchestrator").Click()
	frame()
	if p.md.selAgent != "orchestrator" {
		t.Fatalf("after clicking orchestrator, selAgent = %q", p.md.selAgent)
	}
	// Down arrow moves from orchestrator (0) to designer (1).
	pressKey(key.NameDownArrow)
	if p.md.selAgent != "designer" {
		t.Fatalf("DownArrow from orchestrator: selAgent = %q, want designer", p.md.selAgent)
	}

	// 5. Weights section: modify weight and click "Reset weights".
	mv.SetWeight("designer", AxisCost, 2)
	p.md.mainList.ScrollTo(17) // Weights header (17)
	frame()
	p.btn("models:reset-weights").Click()
	frame()
	if mv.HasWeightOverrides() {
		t.Fatal("Reset weights did not clear weight overrides")
	}

	// 6. Scroll to Skills section (item 31+), test skill remove, search + arrows + Enter + click + Escape, and Reset skills.
	p.md.mainList.ScrollTo(31) // Every agent (31), orchestrator (32), designer (33)
	frame()
	frame()

	// Remove "ux-ui" from designer.
	p.btn("models:skrm:designer:ux-ui").Click()
	frame()
	if slices.Contains(mv.SkillsOf("designer"), "ux-ui") {
		t.Fatal("clicking remove chip did not remove ux-ui from designer")
	}

	// Open skill search combobox on designer by focusing its editor, type "pro", ArrowDown, Enter.
	ed := p.md.skillEditor("designer")
	p.md.skSuppress = ""
	p.md.skillHadFoc["designer"] = false
	p.md.skFocus = "designer"
	frame()
	frame()
	if p.md.skillPop != "designer" {
		t.Fatalf("focusing designer Add skill did not open popover: skillPop=%q", p.md.skillPop)
	}
	ed.SetText("pro")
	frame()
	// With query "pro", hits are ["pro-design", "prototype", ...]. ArrowDown moves to "prototype".
	if res := pressKey(key.NameDownArrow); res != None {
		t.Fatalf("ArrowDown returned %v", res)
	}
	if p.md.skillAct != 1 {
		t.Fatalf("after ArrowDown, skillAct = %d, want 1", p.md.skillAct)
	}
	if res := pressKey(key.NameReturn); res != None {
		t.Fatalf("Enter returned %v", res)
	}
	if !slices.Contains(mv.SkillsOf("designer"), "prototype") {
		t.Fatalf("Enter did not add 'prototype' to designer skills: %v", mv.SkillsOf("designer"))
	}
	if p.md.skillPop != "" || ed.Text() != "" {
		t.Fatalf("after Enter, skillPop=%q text=%q, want closed and empty", p.md.skillPop, ed.Text())
	}

	// Click an option in the skill popover directly.
	p.md.skillPop = "designer"
	p.md.skillScroll = p.md.mainList.Position
	ed.SetText("tdd")
	frame()
	p.btn("models:skopt:tdd").Click()
	frame()
	if !slices.Contains(mv.SkillsOf("designer"), "tdd") || p.md.skillPop != "" {
		t.Fatalf("clicking skill option failed: skills=%v pop=%q", mv.SkillsOf("designer"), p.md.skillPop)
	}

	// Clicking outside closes the open skill popover.
	p.md.skillPop = "designer"
	p.md.skillScroll = p.md.mainList.Position
	frame()
	r.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(10, 10)})
	frame()
	r.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: f32.Pt(10, 10)})
	frame()
	if p.md.skillPop != "" {
		t.Fatalf("outside click did not close skill popover: skillPop=%q", p.md.skillPop)
	}

	// Escape precedence: first clears text, second closes popover, third closes Settings.
	p.md.skillPop = "designer"
	p.md.skillScroll = p.md.mainList.Position
	ed.SetText("tdd")
	frame()
	if res := pressKey(key.NameEscape); res != None || p.md.skillPop != "designer" || ed.Text() != "" {
		t.Fatalf("1st Escape: res=%v pop=%q text=%q, want None/designer/empty", res, p.md.skillPop, ed.Text())
	}
	if res := pressKey(key.NameEscape); res != None || p.md.skillPop != "" {
		t.Fatalf("2nd Escape: res=%v pop=%q, want None/empty", res, p.md.skillPop)
	}
	if res := pressKey(key.NameEscape); res != Closed {
		t.Fatalf("3rd Escape: res=%v, want Closed", res)
	}

	// Reset to pitwall's picks restores designer's skills (scroll to Skills header at item 29).
	p.md.mainList.ScrollTo(29)
	frame()
	p.btn("models:reset-skills").Click()
	frame()
	if mv.HasSkillOverrides() {
		t.Fatalf("Reset to pitwall's picks left overrides: designer=%v", mv.SkillsOf("designer"))
	}

	// 7. Narrow layout renders cleanly without panic.
	winSize = image.Pt(680, 800)
	p.md.mainList.Position = gl.Position{}
	frame()

	// 8. Global Settings search finds Models rows.
	if c := p.counts("scores"); c[catModels] == 0 {
		t.Errorf("Settings search 'scores' missed Models category: counts=%v", c)
	}
	if c := p.counts("skills"); c[catModels] == 0 {
		t.Errorf("Settings search 'skills' missed Models category: counts=%v", c)
	}
}

func TestModelsViewCustomRecastHook(t *testing.T) {
	mv := testModelsView(t)
	calls := 0
	mv.Recast = func(v *ModelsView) {
		calls++
		v.Cast = map[string]CastEntry{
			"designer": {Agent: "designer", Model: "neon", Reason: "cast"},
		}
	}
	mv.SetScore("opus", AxisIntel, 7)
	if calls != 1 || mv.Cast["designer"].Model != "neon" || mv.Cast["designer"].Reason != "cast" {
		t.Fatalf("custom Recast hook: calls=%d cast=%+v", calls, mv.Cast["designer"])
	}
}

func TestModelsPageDefaultSavesToConfigFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	mv := testModelsView(t) // OnEdit nil -> Page.Models wired -> writes through Page.save
	var p Page
	p.Models = mv
	p.Show(path)
	p.cat = catModels

	p.emitModelsEdits(mv, mv.SetScore("sol", AxisCost, 5))
	if p.result != Saved || p.err != "" {
		t.Fatalf("result=%v err=%q, want Saved and empty err", p.result, p.err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "[models.sol]\ncost = 5\n") {
		t.Fatalf("config.toml content = %q", string(data))
	}
}

func TestModelsPageNilShowsEmptyState(t *testing.T) {
	var p Page
	p.Show(filepath.Join(t.TempDir(), "config.toml"))
	p.cat = catModels
	p.th = theme.Dark()
	if p.modelsView() != nil {
		t.Fatal("nil Page.Models must not fall back to fake data")
	}
	if secs := p.modelsSearchSections(); len(secs) != 0 {
		t.Fatalf("nil Page.Models search sections = %d, want 0", len(secs))
	}
	var ops op.Ops
	gtx := gl.Context{
		Ops:         &ops,
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: gl.Exact(image.Pt(1200, 800)),
		Now:         time.Unix(1e9, 0),
	}
	p.Layout(gtx, p.th, p.s, nil)
}

func TestLoadModelsViewAppliesConfigOverridesAndSkills(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgDir)
	cfgPath := filepath.Join(cfgDir, "pitwall", "config.toml")
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, []byte(`
[models]
providers_off = ["gemini"]

[models.sol]
cost = 5

[agents]
skills = ["pitwall", "tdd"]

[agents.designer]
skills = ["ux-ui"]

[agents.designer.ranks_by]
cost = 2
`), 0o600); err != nil {
		t.Fatal(err)
	}
	s, probs := config.LoadFile(cfgPath)
	if len(probs) != 0 {
		t.Fatalf("LoadFile probs: %v", probs)
	}
	mv := LoadModelsView(s, "", testModelsSkillEnv(t))
	if mv.providerUse("gemini") || !mv.providerUse("claude") || !mv.providerUse("gpt") {
		t.Fatalf("providers = %+v", mv.Providers)
	}
	if sc := mv.findModel("sol").Scores[AxisCost]; sc.Value != 5 || sc.Default != 9 {
		t.Fatalf("sol cost score = %+v, want Value=5 Default=9", sc)
	}
	des := mv.findAgent("designer")
	if des.Weights[AxisIntel] != 1 || des.Weights[AxisUITaste] != 3 || des.Weights[AxisCost] != 2 {
		t.Fatalf("designer merged weights = %+v, want intel=1 ui_taste=3 cost=2", des.Weights)
	}
	if !slices.Equal(des.Skills, []string{"ux-ui"}) || !slices.Equal(des.DefaultSkills, []string{"ux-ui", "agent-desktop"}) {
		t.Fatalf("designer skills = %v default = %v", des.Skills, des.DefaultSkills)
	}
	if !slices.Equal(mv.EveryAgentSkills, []string{"pitwall", "tdd"}) {
		t.Fatalf("EveryAgentSkills = %v", mv.EveryAgentSkills)
	}
	if _, ok := mv.FindInstalledSkill("pro-design"); !ok {
		t.Fatalf("installed skills missing pro-design: %+v", mv.InstalledSkills)
	}
	// With gemini off and sol cost=5, engineer still takes the first model on its prefer list,
	// and Haiku's intel score of 4.5 sits below the engineer's floor of 6.
	got := mv.Cast["engineer"]
	if got.Model != "astra" || got.DefaultModel != "astra" {
		t.Fatalf("engineer cast = %+v, want astra (default astra)", got)
	}
	if !slices.ContainsFunc(got.Ranked, func(r CastRanked) bool {
		return r.Model == "haiku" && r.Out == "below min intel"
	}) {
		t.Errorf("engineer rankings = %+v, want Haiku excluded as below min intel", got.Ranked)
	}
}

// TestModelsShots renders Settings, Models in aide-dark and aide-light at 1440
// wide to $PITWALL_SETTINGS_SHOTS using the real roster and discovered skills.
func TestModelsShots(t *testing.T) {
	outDir := os.Getenv("PITWALL_SETTINGS_SHOTS")
	if outDir == "" {
		t.Skip("PITWALL_SETTINGS_SHOTS is not set")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	skillEnv := testModelsSkillEnv(t)
	for _, shot := range []struct {
		themeName, file string
		width, height   int
	}{
		{"aide-dark", "dark", 1440, 3300},
		{"aide-light", "light", 1440, 3300},
	} {
		dir := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", dir)
		path := filepath.Join(dir, "config.toml")
		cfg := "[theme]\nname = \"" + shot.themeName + "\"\n\n[models.sol]\ncost = 5\n"
		if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
			t.Fatal(err)
		}
		s, probs := config.LoadFile(path)
		if len(probs) != 0 {
			t.Fatalf("LoadFile probs: %v", probs)
		}
		th, err := theme.New(s.Theme, s.Font)
		if err != nil {
			t.Fatal(err)
		}
		var p Page
		p.Show(path)
		p.s, p.probs, p.th = s, nil, th
		p.cat = catModels
		p.Models = LoadModelsView(s, "", skillEnv)
		p.md.selAgent = "engineer"

		sz := image.Pt(shot.width, shot.height)
		w, err := headless.NewWindow(sz.X, sz.Y)
		if err != nil {
			t.Fatalf("headless.NewWindow: %v", err)
		}
		var ops op.Ops
		for range 2 {
			ops.Reset()
			gtx := gl.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: gl.Exact(sz), Now: time.Now()}
			p.Layout(gtx, th, s, nil)
			if err := w.Frame(&ops); err != nil {
				t.Fatalf("Frame: %v", err)
			}
		}
		img := image.NewRGBA(image.Rectangle{Max: sz})
		if err := w.Screenshot(img); err != nil {
			t.Fatalf("Screenshot: %v", err)
		}
		w.Release()
		outPath := filepath.Join(outDir, "settings-models-"+shot.file+".png")
		f, err := os.Create(outPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, img); err != nil {
			f.Close()
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
