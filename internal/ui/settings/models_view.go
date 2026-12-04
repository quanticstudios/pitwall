package settings

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/quanticstudios/pitwall/internal/config"
)

// ModelAxis is one of the four ranking axes: intel, ui_taste, writing, cost.
type ModelAxis string

const (
	AxisIntel   ModelAxis = "intel"
	AxisUITaste ModelAxis = "ui_taste"
	AxisWriting ModelAxis = "writing"
	AxisCost    ModelAxis = "cost"
)

// ModelAxes are the four ranking axes in display order.
var ModelAxes = []ModelAxis{AxisIntel, AxisUITaste, AxisWriting, AxisCost}

// AxisLabel is the human label for an axis; never bare "taste".
func AxisLabel(a ModelAxis) string {
	switch a {
	case AxisIntel:
		return "Intelligence"
	case AxisUITaste:
		return "UI taste"
	case AxisWriting:
		return "Writing taste"
	case AxisCost:
		return "Cost"
	}
	return string(a)
}

// ModelProvider is one agent CLI family in Settings > Models.
type ModelProvider struct {
	Family string // "claude", "gpt", "gemini"
	Label  string // "Claude Code", "Codex", "Antigravity"
	Desc   string // shown under the label; "Skip drops its models out of every cast." is appended
	Use    bool   // true = Use, false = Skip
}

// ModelScore is one model's score on one axis.
type ModelScore struct {
	Value   float64  // current score (1..10, step 0.5)
	Default float64  // board default score
	Sources []string // names of the boards behind Default
	NoBoard bool     // true when no board covers this model on this axis
}

// ModelEntry is one model row in the Scores card.
type ModelEntry struct {
	ID      string // "opus", "fable", ...
	Label   string // "Opus 5.5"
	Short   string // short name in cast and why panels, e.g. "Sol"; falls back to Label
	Family  string // "claude", "gpt", "gemini"
	Thinker bool
	Scores  map[ModelAxis]ModelScore
}

// shortName is the compact display label used in Auto cast and Why.
func (m ModelEntry) shortName() string {
	if m.Short != "" {
		return m.Short
	}
	return m.Label
}

// boardCount is the number of distinct boards covering m across all four axes.
func (m ModelEntry) boardCount() int {
	seen := map[string]struct{}{}
	for _, ax := range ModelAxes {
		for _, src := range m.Scores[ax].Sources {
			seen[src] = struct{}{}
		}
	}
	return len(seen)
}

// ModelAgent is one named agent row in Weights, Skills and Auto cast.
type ModelAgent struct {
	Name            string            // "orchestrator", "designer", ...
	Color           string            // hex swatch color, e.g. "#CF8A28"
	Effort          string            // "high", "medium", "xhigh"
	Pinned          string            // pinned model id ("fable"), empty when ranked
	Thinks          bool              // ranks thinkers only (orchestrator)
	OtherFamily     bool              // prefers a family other than author's (reviewer)
	AuthorAgent     string            // whose pick supplies the preview author (default "engineer")
	Weights         map[ModelAxis]int // current weights (0..3); nil when Pinned != ""
	DefaultWeights  map[ModelAxis]int // built-in default weights; nil when Pinned != ""
	FallbackWeights map[ModelAxis]int // weights used if Pinned's provider is off
	Skills          []string          // current skill names
	DefaultSkills   []string          // pitwall's default picks
}

// InstalledSkill is one skill offered by the "Add skill" search box.
type InstalledSkill struct {
	Name   string
	Source string // display source, e.g. "skillshare", "~/.agents/skills", "Plugins"
	Desc   string
}

// CastRanked is one candidate or excluded model in an agent's "Why" panel.
type CastRanked struct {
	Model string                // model id
	Total float64               // sum of weight * score
	Parts map[ModelAxis]float64 // weight * score per axis
	Out   string                // non-empty when excluded, with the reason
}

// CastEntry is the auto-cast result for one agent in the right column.
type CastEntry struct {
	Agent        string
	Model        string       // picked model id, empty when no provider is on
	Reason       string       // "pinned", "pin-fallback", "cast", "auto", "other-family", "same-family"
	Author       string       // author model id, for OtherFamily agents
	DefaultModel string       // boards-alone pick (current providers, default scores and weights)
	DefaultTotal float64      // DefaultModel's total under current scores and weights
	PickTotal    float64      // Model's total under current scores and weights
	Ranked       []CastRanked // ranked models descending, followed by excluded models (Out != "")
}

// ModelsEdit is one config.toml key change emitted by Settings > Models.
// Value nil removes the key so it returns to its default.
type ModelsEdit struct {
	Table string
	Key   string
	Value *string
}

// ModelsView is the view model owned by Settings > Models.
// Callers (tests or ENG-3617's roster wiring) populate it directly; when
// Page.Models is nil, the page falls back to DemoModelsView.
type ModelsView struct {
	BoardCount int    // e.g. 14, for the header description
	BoardDate  string // e.g. "4 December 2026"

	Providers []ModelProvider
	Models    []ModelEntry
	Agents    []ModelAgent

	// EveryAgentSkills is [agents] skills, loaded for every agent.
	EveryAgentSkills        []string
	DefaultEveryAgentSkills []string

	// InstalledSkills are the skills offered by the "Add skill" search box.
	InstalledSkills []InstalledSkill

	// Cast holds the auto-cast result per agent, keyed by agent name.
	// Recompute fills it from Providers, Models and Agents when Recast is nil.
	Cast map[string]CastEntry

	// Recast, when set, replaces the built-in cast computation after an edit.
	Recast func(*ModelsView)

	// OnEdit receives config.toml edits whenever a control changes.
	OnEdit func([]ModelsEdit)
}

// ApplyModelsEdits writes edits to the TOML config file at path.
func ApplyModelsEdits(path string, edits []ModelsEdit) error {
	for _, e := range edits {
		var err error
		if e.Value == nil {
			err = config.RemoveKey(path, e.Table, e.Key)
		} else {
			err = config.SetKey(path, e.Table, e.Key, *e.Value)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// snapScore clamps v to [1, 10] and snaps to 0.5 increments.
func snapScore(v float64) float64 {
	v = math.Round(v*2) / 2
	return min(10, max(1, v))
}

// clampWeight clamps v to [0, 3].
func clampWeight(v int) int { return min(3, max(0, v)) }

// fmtScore formats a score or weighted total as an integer when whole, else
// with one decimal digit.
func fmtScore(v float64) string {
	if math.Abs(v-math.Round(v)) < 1e-6 {
		return strconv.FormatInt(int64(math.Round(v)), 10)
	}
	return fmt.Sprintf("%.1f", v)
}

func strPtr(s string) *string { return &s }

func tomlStringArray(xs []string) string {
	parts := make([]string, len(xs))
	for i, x := range xs {
		parts[i] = config.Quote(x)
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

func (v *ModelsView) findProvider(family string) *ModelProvider {
	for i := range v.Providers {
		if v.Providers[i].Family == family {
			return &v.Providers[i]
		}
	}
	return nil
}

func (v *ModelsView) findModel(id string) *ModelEntry {
	for i := range v.Models {
		if v.Models[i].ID == id {
			return &v.Models[i]
		}
	}
	return nil
}

func (v *ModelsView) findAgent(name string) *ModelAgent {
	for i := range v.Agents {
		if v.Agents[i].Name == name {
			return &v.Agents[i]
		}
	}
	return nil
}

func (v *ModelsView) providerUse(family string) bool {
	if p := v.findProvider(family); p != nil {
		return p.Use
	}
	return true
}

func (v *ModelsView) providerLabel(family string) string {
	if p := v.findProvider(family); p != nil && p.Label != "" {
		return p.Label
	}
	return family
}

func (v *ModelsView) modelShort(id string) string {
	if m := v.findModel(id); m != nil {
		return m.shortName()
	}
	return id
}

func (v *ModelsView) modelLabel(id string) string {
	if m := v.findModel(id); m != nil && m.Label != "" {
		return m.Label
	}
	return id
}

// SetProvider toggles a provider family between Use (true) and Skip (false)
// and returns the config edits for [models] providers_off.
func (v *ModelsView) SetProvider(family string, use bool) []ModelsEdit {
	pr := v.findProvider(family)
	if pr == nil || pr.Use == use {
		return nil
	}
	pr.Use = use
	v.Recompute()
	var off []string
	for _, p := range v.Providers {
		if !p.Use {
			off = append(off, p.Family)
		}
	}
	if len(off) == 0 {
		return []ModelsEdit{{Table: "models", Key: "providers_off", Value: nil}}
	}
	return []ModelsEdit{{Table: "models", Key: "providers_off", Value: strPtr(tomlStringArray(off))}}
}

// SetScore updates modelID's score on axis (clamped to 1..10, step 0.5) and
// returns the config edit for [models.<id>] <axis>. Returning to Default emits
// a removal (Value == nil).
func (v *ModelsView) SetScore(modelID string, axis ModelAxis, val float64) []ModelsEdit {
	m := v.findModel(modelID)
	if m == nil {
		return nil
	}
	val = snapScore(val)
	if m.Scores == nil {
		m.Scores = map[ModelAxis]ModelScore{}
	}
	sc := m.Scores[axis]
	if sc.Value == val {
		return nil
	}
	sc.Value = val
	m.Scores[axis] = sc
	v.Recompute()
	if val == sc.Default {
		return []ModelsEdit{{Table: "models." + m.ID, Key: string(axis), Value: nil}}
	}
	return []ModelsEdit{{Table: "models." + m.ID, Key: string(axis), Value: strPtr(config.Number(val))}}
}

// ResetScore restores modelID's score on axis to its board default.
func (v *ModelsView) ResetScore(modelID string, axis ModelAxis) []ModelsEdit {
	m := v.findModel(modelID)
	if m == nil {
		return nil
	}
	return v.SetScore(modelID, axis, m.Scores[axis].Default)
}

// ResetAllScores restores every overridden model score to its board default.
func (v *ModelsView) ResetAllScores() []ModelsEdit {
	var edits []ModelsEdit
	for i := range v.Models {
		m := &v.Models[i]
		for _, ax := range ModelAxes {
			sc := m.Scores[ax]
			if sc.Value != sc.Default {
				sc.Value = sc.Default
				m.Scores[ax] = sc
				edits = append(edits, ModelsEdit{Table: "models." + m.ID, Key: string(ax), Value: nil})
			}
		}
	}
	if len(edits) > 0 {
		v.Recompute()
	}
	return edits
}

// HasScoreOverrides reports whether any model score differs from its board default.
func (v *ModelsView) HasScoreOverrides() bool {
	for _, m := range v.Models {
		for _, ax := range ModelAxes {
			sc := m.Scores[ax]
			if sc.Value != sc.Default {
				return true
			}
		}
	}
	return false
}

// SetWeight updates a ranked agent's weight on axis (clamped to 0..3) and
// returns the config edits for [agents.<name>.ranks_by].
func (v *ModelsView) SetWeight(agentName string, axis ModelAxis, val int) []ModelsEdit {
	a := v.findAgent(agentName)
	if a == nil || a.Pinned != "" || a.Weights == nil {
		return nil
	}
	val = clampWeight(val)
	if a.Weights[axis] == val {
		return nil
	}
	a.Weights[axis] = val
	v.Recompute()
	return weightEdits(a)
}

// ResetWeight restores one axis weight for an agent to its default.
func (v *ModelsView) ResetWeight(agentName string, axis ModelAxis) []ModelsEdit {
	a := v.findAgent(agentName)
	if a == nil || a.Pinned != "" || a.Weights == nil {
		return nil
	}
	return v.SetWeight(agentName, axis, a.DefaultWeights[axis])
}

// ResetAllWeights restores every ranked agent's weights to defaults.
func (v *ModelsView) ResetAllWeights() []ModelsEdit {
	var edits []ModelsEdit
	for i := range v.Agents {
		a := &v.Agents[i]
		if a.Pinned != "" || a.Weights == nil || !agentWeightsChanged(a) {
			continue
		}
		for _, ax := range ModelAxes {
			a.Weights[ax] = a.DefaultWeights[ax]
		}
		edits = append(edits, weightEdits(a)...)
	}
	if len(edits) > 0 {
		v.Recompute()
	}
	return edits
}

// HasWeightOverrides reports whether any ranked agent's weights differ from defaults.
func (v *ModelsView) HasWeightOverrides() bool {
	for i := range v.Agents {
		if agentWeightsChanged(&v.Agents[i]) {
			return true
		}
	}
	return false
}

func agentWeightsChanged(a *ModelAgent) bool {
	if a.Pinned != "" || a.Weights == nil {
		return false
	}
	for _, ax := range ModelAxes {
		if a.Weights[ax] != a.DefaultWeights[ax] {
			return true
		}
	}
	return false
}

func weightEdits(a *ModelAgent) []ModelsEdit {
	table := "agents." + a.Name + ".ranks_by"
	changed := agentWeightsChanged(a)
	edits := make([]ModelsEdit, 0, len(ModelAxes))
	for _, ax := range ModelAxes {
		if !changed {
			edits = append(edits, ModelsEdit{Table: table, Key: string(ax), Value: nil})
		} else {
			edits = append(edits, ModelsEdit{Table: table, Key: string(ax), Value: strPtr(strconv.Itoa(a.Weights[ax]))})
		}
	}
	return edits
}

// skillRow returns the table, current list pointer, and defaults for rowID
// ("all" for Every agent, or an agent name).
func (v *ModelsView) skillRow(rowID string) (table string, cur *[]string, def []string, ok bool) {
	if rowID == "all" {
		return "agents", &v.EveryAgentSkills, v.DefaultEveryAgentSkills, true
	}
	if a := v.findAgent(rowID); a != nil {
		return "agents." + a.Name, &a.Skills, a.DefaultSkills, true
	}
	return "", nil, nil, false
}

// SkillsOf returns the current skills for rowID ("all" or an agent name).
func (v *ModelsView) SkillsOf(rowID string) []string {
	_, cur, _, ok := v.skillRow(rowID)
	if !ok {
		return nil
	}
	return *cur
}

// AddSkill appends skill name to rowID ("all" or an agent name) if not already
// present and returns the config edit for [agents] skills or [agents.<name>] skills.
func (v *ModelsView) AddSkill(rowID, name string) []ModelsEdit {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil
	}
	table, cur, def, ok := v.skillRow(rowID)
	if !ok || slices.Contains(*cur, name) {
		return nil
	}
	*cur = append(*cur, name)
	return skillEdit(table, *cur, def)
}

// RemoveSkill removes skill name from rowID and returns its config edit.
func (v *ModelsView) RemoveSkill(rowID, name string) []ModelsEdit {
	table, cur, def, ok := v.skillRow(rowID)
	if !ok {
		return nil
	}
	i := slices.Index(*cur, name)
	if i < 0 {
		return nil
	}
	*cur = slices.Delete(slices.Clone(*cur), i, i+1)
	return skillEdit(table, *cur, def)
}

// ResetAllSkills restores EveryAgentSkills and every agent's skills to pitwall's picks.
func (v *ModelsView) ResetAllSkills() []ModelsEdit {
	var edits []ModelsEdit
	if !slices.Equal(v.EveryAgentSkills, v.DefaultEveryAgentSkills) {
		v.EveryAgentSkills = slices.Clone(v.DefaultEveryAgentSkills)
		edits = append(edits, ModelsEdit{Table: "agents", Key: "skills", Value: nil})
	}
	for i := range v.Agents {
		a := &v.Agents[i]
		if !slices.Equal(a.Skills, a.DefaultSkills) {
			a.Skills = slices.Clone(a.DefaultSkills)
			edits = append(edits, ModelsEdit{Table: "agents." + a.Name, Key: "skills", Value: nil})
		}
	}
	return edits
}

// HasSkillOverrides reports whether any skill list differs from pitwall's picks.
func (v *ModelsView) HasSkillOverrides() bool {
	if !slices.Equal(v.EveryAgentSkills, v.DefaultEveryAgentSkills) {
		return true
	}
	for _, a := range v.Agents {
		if !slices.Equal(a.Skills, a.DefaultSkills) {
			return true
		}
	}
	return false
}

func skillEdit(table string, cur, def []string) []ModelsEdit {
	if slices.Equal(cur, def) {
		return []ModelsEdit{{Table: table, Key: "skills", Value: nil}}
	}
	return []ModelsEdit{{Table: table, Key: "skills", Value: strPtr(tomlStringArray(cur))}}
}

// FindInstalledSkill looks up an installed skill by exact name.
func (v *ModelsView) FindInstalledSkill(name string) (InstalledSkill, bool) {
	for _, s := range v.InstalledSkills {
		if s.Name == name {
			return s, true
		}
	}
	return InstalledSkill{}, false
}

// SearchSkills filters InstalledSkills for rowID, excluding skills already
// assigned to rowID. Matches are ordered by: name prefix, name contains,
// description contains, then alphabetically by name.
func (v *ModelsView) SearchSkills(rowID, query string) []InstalledSkill {
	have := v.SkillsOf(rowID)
	q := strings.ToLower(strings.TrimSpace(query))
	type scored struct {
		rank int
		sk   InstalledSkill
	}
	var hits []scored
	for _, s := range v.InstalledSkills {
		if slices.Contains(have, s.Name) {
			continue
		}
		if q == "" {
			hits = append(hits, scored{3, s})
			continue
		}
		ln := strings.ToLower(s.Name)
		switch {
		case strings.HasPrefix(ln, q):
			hits = append(hits, scored{0, s})
		case strings.Contains(ln, q):
			hits = append(hits, scored{1, s})
		case strings.Contains(strings.ToLower(s.Desc), q):
			hits = append(hits, scored{2, s})
		}
	}
	slices.SortFunc(hits, func(a, b scored) int {
		if c := cmp.Compare(a.rank, b.rank); c != 0 {
			return c
		}
		if c := strings.Compare(strings.ToLower(a.sk.Name), strings.ToLower(b.sk.Name)); c != 0 {
			return c
		}
		return strings.Compare(a.sk.Name, b.sk.Name)
	})
	out := make([]InstalledSkill, len(hits))
	for i, h := range hits {
		out[i] = h.sk
	}
	return out
}

// Recompute updates Cast for every agent from Providers, Models and Agents.
// When Recast is set, Recompute delegates to it instead.
func (v *ModelsView) Recompute() {
	if v.Recast != nil {
		v.Recast(v)
		return
	}
	if v.Cast == nil {
		v.Cast = make(map[string]CastEntry, len(v.Agents))
	}
	clear(v.Cast)
	for i := range v.Agents {
		a := &v.Agents[i]
		v.Cast[a.Name] = v.computeCast(a)
	}
}

func (v *ModelsView) misfit(a *ModelAgent, m *ModelEntry) string {
	if m.Thinker == a.Thinks {
		return ""
	}
	if m.Thinker {
		return "thinker, decides only"
	}
	return "not a thinker"
}

func (v *ModelsView) agentWeights(a *ModelAgent, own bool) map[ModelAxis]int {
	if a.Pinned != "" {
		if len(a.FallbackWeights) > 0 {
			return a.FallbackWeights
		}
		return map[ModelAxis]int{AxisIntel: 3, AxisUITaste: 1}
	}
	if own {
		return a.Weights
	}
	return a.DefaultWeights
}

func (v *ModelsView) scoreVal(m *ModelEntry, ax ModelAxis, own bool) float64 {
	sc := m.Scores[ax]
	if own {
		return sc.Value
	}
	return sc.Default
}

func (v *ModelsView) totalScore(a *ModelAgent, m *ModelEntry, own bool) (float64, map[ModelAxis]float64) {
	w := v.agentWeights(a, own)
	parts := make(map[ModelAxis]float64, len(ModelAxes))
	var sum float64
	for _, ax := range ModelAxes {
		if wt := w[ax]; wt > 0 {
			p := float64(wt) * v.scoreVal(m, ax, own)
			parts[ax] = p
			sum += p
		}
	}
	return sum, parts
}

func (v *ModelsView) rankedModels(a *ModelAgent, own bool, excludeFamily string) []CastRanked {
	type cand struct {
		idx int
		r   CastRanked
	}
	var pool []cand
	for i := range v.Models {
		m := &v.Models[i]
		if !v.providerUse(m.Family) || v.misfit(a, m) != "" {
			continue
		}
		if excludeFamily != "" && m.Family == excludeFamily {
			continue
		}
		tot, parts := v.totalScore(a, m, own)
		pool = append(pool, cand{idx: i, r: CastRanked{Model: m.ID, Total: tot, Parts: parts}})
	}
	slices.SortStableFunc(pool, func(x, y cand) int {
		if x.r.Total != y.r.Total {
			return cmp.Compare(y.r.Total, x.r.Total)
		}
		return cmp.Compare(x.idx, y.idx)
	})
	out := make([]CastRanked, len(pool))
	for i, c := range pool {
		out[i] = c.r
	}
	return out
}

type simplePick struct {
	model, reason, author string
}

func (v *ModelsView) pickAgent(a *ModelAgent, own bool, depth int) simplePick {
	if a.Pinned != "" {
		if pm := v.findModel(a.Pinned); pm != nil && v.providerUse(pm.Family) {
			return simplePick{model: pm.ID, reason: "pinned"}
		}
		if r := v.rankedModels(a, own, ""); len(r) > 0 {
			return simplePick{model: r[0].Model, reason: "pin-fallback"}
		}
		return simplePick{reason: "pin-fallback"}
	}
	if a.OtherFamily && depth < 4 {
		authorName := cmp.Or(a.AuthorAgent, "engineer")
		var auth simplePick
		if aa := v.findAgent(authorName); aa != nil && aa.Name != a.Name {
			auth = v.pickAgent(aa, own, depth+1)
		}
		if auth.model != "" {
			authorFam := ""
			if am := v.findModel(auth.model); am != nil {
				authorFam = am.Family
			}
			if r := v.rankedModels(a, own, authorFam); len(r) > 0 {
				return simplePick{model: r[0].Model, reason: "other-family", author: auth.model}
			}
			if r := v.rankedModels(a, own, ""); len(r) > 0 {
				return simplePick{model: r[0].Model, reason: "same-family", author: auth.model}
			}
			return simplePick{author: auth.model}
		}
	}
	if r := v.rankedModels(a, own, ""); len(r) > 0 {
		return simplePick{model: r[0].Model, reason: "auto"}
	}
	return simplePick{}
}

func (v *ModelsView) computeCast(a *ModelAgent) CastEntry {
	cur := v.pickAgent(a, true, 0)
	def := v.pickAgent(a, false, 0)
	e := CastEntry{
		Agent:        a.Name,
		Model:        cur.model,
		Reason:       cur.reason,
		Author:       cur.author,
		DefaultModel: def.model,
	}
	if a.Pinned != "" {
		return e
	}
	if cur.model != "" {
		if cm := v.findModel(cur.model); cm != nil {
			e.PickTotal, _ = v.totalScore(a, cm, true)
		}
	}
	if def.model != "" {
		if dm := v.findModel(def.model); dm != nil {
			e.DefaultTotal, _ = v.totalScore(a, dm, true)
		}
	}
	excludeFam := ""
	if a.OtherFamily && cur.author != "" && cur.reason == "other-family" {
		if am := v.findModel(cur.author); am != nil {
			excludeFam = am.Family
		}
	}
	ranked := v.rankedModels(a, true, excludeFam)
	inPool := make(map[string]bool, len(ranked))
	for _, r := range ranked {
		inPool[r.Model] = true
	}
	for i := range v.Models {
		m := &v.Models[i]
		if inPool[m.ID] {
			continue
		}
		reason := v.misfit(a, m)
		if reason == "" {
			if !v.providerUse(m.Family) {
				reason = v.providerLabel(m.Family) + " off"
			} else {
				reason = "author's family"
			}
		}
		ranked = append(ranked, CastRanked{Model: m.ID, Out: reason})
	}
	e.Ranked = ranked
	return e
}

// tomlLine is one line in the config.toml preview card.
type tomlLine struct {
	header  string // non-empty for [header]
	key     string // key name before " = "
	val     string // literal value
	isStr   bool   // color val in green (string or array of strings)
	comment string // trailing "# ..." comment, or full comment line when header==key==""
}

// configPreviewLines builds the TOML preview matching the changed settings.
func (v *ModelsView) configPreviewLines() [][]tomlLine {
	var blocks [][]tomlLine
	var off []string
	for _, p := range v.Providers {
		if !p.Use {
			off = append(off, p.Family)
		}
	}
	if len(off) > 0 {
		blocks = append(blocks, []tomlLine{
			{header: "models"},
			{key: "providers_off", val: tomlStringArray(off), isStr: true},
		})
	}
	for _, m := range v.Models {
		var rows []tomlLine
		for _, ax := range ModelAxes {
			sc := m.Scores[ax]
			if sc.Value != sc.Default {
				rows = append(rows, tomlLine{
					key:     string(ax),
					val:     fmtScore(sc.Value),
					comment: "# boards: " + fmtScore(sc.Default),
				})
			}
		}
		if len(rows) > 0 {
			blocks = append(blocks, append([]tomlLine{{header: "models." + m.ID}}, rows...))
		}
	}
	for i := range v.Agents {
		a := &v.Agents[i]
		if !agentWeightsChanged(a) {
			continue
		}
		rows := []tomlLine{{header: "agents." + a.Name + ".ranks_by"}}
		for _, ax := range ModelAxes {
			rows = append(rows, tomlLine{key: string(ax), val: strconv.Itoa(a.Weights[ax])})
		}
		blocks = append(blocks, rows)
	}
	if !slices.Equal(v.EveryAgentSkills, v.DefaultEveryAgentSkills) {
		blocks = append(blocks, []tomlLine{
			{header: "agents"},
			{key: "skills", val: tomlStringArray(v.EveryAgentSkills), isStr: true, comment: "# pitwall's: " + strings.Join(v.DefaultEveryAgentSkills, ", ")},
		})
	}
	for _, a := range v.Agents {
		if !slices.Equal(a.Skills, a.DefaultSkills) {
			blocks = append(blocks, []tomlLine{
				{header: "agents." + a.Name},
				{key: "skills", val: tomlStringArray(a.Skills), isStr: true, comment: "# pitwall's: " + strings.Join(a.DefaultSkills, ", ")},
			})
		}
	}
	return blocks
}

// ConfigPreview returns the plain-text TOML snippet that current changes write.
func (v *ModelsView) ConfigPreview() string {
	blocks := v.configPreviewLines()
	if len(blocks) == 0 {
		return "# Nothing changed. Auto uses the board scores."
	}
	var b strings.Builder
	for bi, blk := range blocks {
		if bi > 0 {
			b.WriteString("\n\n")
		}
		for li, ln := range blk {
			if li > 0 {
				b.WriteByte('\n')
			}
			switch {
			case ln.header != "":
				b.WriteByte('[')
				b.WriteString(ln.header)
				b.WriteByte(']')
			case ln.key != "":
				b.WriteString(ln.key)
				b.WriteString(" = ")
				b.WriteString(ln.val)
				if ln.comment != "" {
					b.WriteString("  ")
					b.WriteString(ln.comment)
				}
			default:
				b.WriteString(ln.comment)
			}
		}
	}
	return b.String()
}

// DemoModelsView returns a ModelsView populated with fake data matching the
// approved Settings > Models design, for tests and until ENG-3617 wires
// internal/roster in.
func DemoModelsView() *ModelsView {
	type boardDef struct {
		name   string
		models []string
	}
	boards := map[ModelAxis][]boardDef{
		AxisIntel: {
			{"AA index", []string{"opus", "fable", "sonnet", "haiku", "sol", "astra", "luna", "neon", "carbon", "hydrogen"}},
			{"AA coding agent", []string{"opus", "fable", "sol", "neon", "carbon"}},
			{"Vals index", []string{"opus", "fable", "sonnet", "sol", "neon", "carbon"}},
			{"Epoch ECI", []string{"opus", "fable", "sonnet", "sol", "neon"}},
			{"MergeReady", []string{"opus", "sonnet", "sol"}},
		},
		AxisUITaste: {
			{"Arena WebDev", []string{"opus", "fable", "sonnet", "haiku", "sol", "astra", "neon", "carbon", "hydrogen"}},
			{"Design Arena web", []string{"opus", "fable", "sol", "neon"}},
			{"Design Arena HII", []string{"opus", "fable", "sonnet"}},
		},
		AxisWriting: {
			{"Arena Text", []string{"opus", "fable", "sol", "astra", "neon", "carbon"}},
			{"AA-Briefcase", []string{"neon", "sonnet"}},
			{"Your verdict", []string{"opus", "fable", "sonnet", "neon"}},
		},
		AxisCost: {
			{"Your plan", []string{"opus", "fable"}},
			{"AA $ per task", []string{"opus", "fable", "sonnet", "haiku", "sol", "astra", "luna", "neon", "carbon", "hydrogen"}},
			{"Vals $ per test", []string{"opus", "fable", "sonnet", "sol", "neon"}},
			{"List price", []string{"opus", "fable", "sonnet", "haiku", "sol", "astra", "luna", "neon", "carbon", "hydrogen"}},
		},
	}
	scoresFor := func(id string, intel, taste, write, cost float64) map[ModelAxis]ModelScore {
		vals := map[ModelAxis]float64{
			AxisIntel: intel, AxisUITaste: taste, AxisWriting: write, AxisCost: cost,
		}
		out := make(map[ModelAxis]ModelScore, len(ModelAxes))
		for _, ax := range ModelAxes {
			var srcs []string
			for _, bd := range boards[ax] {
				if slices.Contains(bd.models, id) {
					srcs = append(srcs, bd.name)
				}
			}
			out[ax] = ModelScore{
				Value:   vals[ax],
				Default: vals[ax],
				Sources: srcs,
				NoBoard: len(srcs) == 0,
			}
		}
		return out
	}
	weights := func(intel, taste, write, cost int) map[ModelAxis]int {
		return map[ModelAxis]int{
			AxisIntel: intel, AxisUITaste: taste, AxisWriting: write, AxisCost: cost,
		}
	}

	mv := &ModelsView{
		BoardCount: 14,
		BoardDate:  "4 December 2026",
		Providers: []ModelProvider{
			{Family: "claude", Label: "Claude Code", Desc: "Opus, Fable, Sonnet and Haiku, through your Claude plan.", Use: true},
			{Family: "gpt", Label: "Codex", Desc: "Sol, Astra and Luna, through your ChatGPT plan.", Use: true},
			{Family: "gemini", Label: "Antigravity", Desc: "Neon, Carbon and Hydrogen, through your Google plan.", Use: true},
		},
		Models: []ModelEntry{
			{ID: "opus", Label: "Opus 5.5", Short: "Opus 5.5", Family: "claude", Scores: scoresFor("opus", 9.5, 9.5, 5, 6)},
			{ID: "fable", Label: "Fable 5.2", Short: "Fable 5.2", Family: "claude", Thinker: true, Scores: scoresFor("fable", 10, 10, 5, 1.5)},
			{ID: "sonnet", Label: "Sonnet 5.5", Short: "Sonnet 5.5", Family: "claude", Scores: scoresFor("sonnet", 6.5, 8, 5, 6.5)},
			{ID: "haiku", Label: "Haiku 5.5", Short: "Haiku 5.5", Family: "claude", Scores: scoresFor("haiku", 3, 4.5, 5, 10)},
			{ID: "sol", Label: "GPT-6.2 Sol", Short: "Sol", Family: "gpt", Scores: scoresFor("sol", 8, 9, 8, 9)},
			{ID: "astra", Label: "GPT-6.2 Astra", Short: "Astra", Family: "gpt", Thinker: true, Scores: scoresFor("astra", 9, 8.5, 8.5, 5)},
			{ID: "luna", Label: "GPT-6 Luna", Short: "Luna", Family: "gpt", Scores: scoresFor("luna", 1, 5, 5, 10)},
			{ID: "neon", Label: "Gemini 4 Neon", Short: "Neon", Family: "gemini", Scores: scoresFor("neon", 9.5, 9, 10, 7.5)},
			{ID: "carbon", Label: "Gemini 4 Carbon", Short: "Carbon", Family: "gemini", Thinker: true, Scores: scoresFor("carbon", 9, 8.5, 10, 6.5)},
			{ID: "hydrogen", Label: "Gemini 4 Hydrogen", Short: "Hydrogen", Family: "gemini", Scores: scoresFor("hydrogen", 6.5, 7, 5, 8.5)},
		},
		Agents: []ModelAgent{
			{Name: "orchestrator", Color: "#efe6d4", Effort: "high", Pinned: "fable", Thinks: true, FallbackWeights: weights(3, 1, 0, 0), Skills: []string{"fleet"}, DefaultSkills: []string{"fleet"}},
			{Name: "designer", Color: "#CF8A28", Effort: "high", Weights: weights(1, 3, 0, 1), DefaultWeights: weights(1, 3, 0, 1), Skills: []string{"ux-ui", "agent-desktop"}, DefaultSkills: []string{"ux-ui", "agent-desktop"}},
			{Name: "frontend", Color: "#2BB3B1", Effort: "high", Weights: weights(1, 2, 0, 2), DefaultWeights: weights(1, 2, 0, 2), Skills: []string{"modern-web-guidance", "agent-desktop"}, DefaultSkills: []string{"modern-web-guidance", "agent-desktop"}},
			{Name: "engineer", Color: "#6B95F2", Effort: "high", Weights: weights(2, 0, 0, 3), DefaultWeights: weights(2, 0, 0, 3), Skills: []string{"tdd"}, DefaultSkills: []string{"tdd"}},
			{Name: "mechanic", Color: "#8FA626", Effort: "medium", Weights: weights(0, 0, 0, 3), DefaultWeights: weights(0, 0, 0, 3), Skills: []string{"surgical-patch"}, DefaultSkills: []string{"surgical-patch"}},
			{Name: "reviewer", Color: "#C273D3", Effort: "high", OtherFamily: true, AuthorAgent: "engineer", Weights: weights(2, 1, 0, 1), DefaultWeights: weights(2, 1, 0, 1), Skills: []string{"code-review"}, DefaultSkills: []string{"code-review"}},
			{Name: "qa", Color: "#46B07C", Effort: "medium", Weights: weights(1, 0, 0, 2), DefaultWeights: weights(1, 0, 0, 2), Skills: []string{"agent-desktop", "verify-and-stop"}, DefaultSkills: []string{"agent-desktop", "verify-and-stop"}},
			{Name: "docs", Color: "#EA6A67", Effort: "medium", Weights: weights(1, 0, 3, 1), DefaultWeights: weights(1, 0, 3, 1), Skills: []string{"unslop"}, DefaultSkills: []string{"unslop"}},
			{Name: "investigator", Color: "#9A86F7", Effort: "xhigh", Weights: weights(3, 0, 0, 1), DefaultWeights: weights(3, 0, 0, 1), Skills: []string{"investigate-first", "diagnosing-bugs"}, DefaultSkills: []string{"investigate-first", "diagnosing-bugs"}},
		},
		EveryAgentSkills:        []string{"pitwall"},
		DefaultEveryAgentSkills: []string{"pitwall"},
		InstalledSkills: []InstalledSkill{
			{Name: "agent-desktop", Source: "skillshare", Desc: "Run, see, and drive GUI apps on a private display without touching the main workspace."},
			{Name: "archify", Source: "skillshare", Desc: "Create validated architecture, workflow, sequence, and state diagrams."},
			{Name: "code-review", Source: "skillshare", Desc: "Review changes since a base commit along coding standards and specification axes."},
			{Name: "codebase-design", Source: "skillshare", Desc: "Shared vocabulary for designing deep modules with clean seams."},
			{Name: "contract-first", Source: "skillshare", Desc: "Draft and lock a short scope contract before implementing a non-trivial change."},
			{Name: "diagnosing-bugs", Source: "skillshare", Desc: "Diagnosis loop for hard bugs and performance regressions."},
			{Name: "domain-modeling", Source: "skillshare", Desc: "Build and sharpen a project's domain model, glossary, and ADRs."},
			{Name: "fleet", Source: "skillshare", Desc: "Run a batch of tickets in parallel worktrees and stack related pull requests."},
			{Name: "grilling", Source: "skillshare", Desc: "Stress-test a plan, decision, or idea with focused questions."},
			{Name: "impeccable", Source: "skillshare", Desc: "Design, critique, audit, and polish frontend interfaces and design systems."},
			{Name: "investigate-first", Source: "~/.agents/skills", Desc: "Diagnose ambiguous failures before editing, ranking hypotheses by evidence."},
			{Name: "lean-build", Source: "~/.agents/skills", Desc: "Build feature slices with strict scope and repository reuse."},
			{Name: "migration", Source: "~/.agents/skills", Desc: "Implement reversible compatibility-safe schema, data, or API transitions."},
			{Name: "modern-web-guidance", Source: "Plugins", Desc: "Look up modern web platform patterns and browser compatibility guidance."},
			{Name: "pitwall", Source: "skillshare", Desc: "Message other coding agents in pitwall panes or start workers in worktrees."},
			{Name: "pr", Source: "skillshare", Desc: "Write a clear pull request summary with verification evidence."},
			{Name: "pro-design", Source: "skillshare", Desc: "Design and implement responsive interfaces with spacing, type, and contrast discipline."},
			{Name: "prototype", Source: "skillshare", Desc: "Build a throwaway prototype to answer a design or state-model question."},
			{Name: "research", Source: "skillshare", Desc: "Investigate a question against primary sources and capture findings in Markdown."},
			{Name: "reviewing-design", Source: "skillshare", Desc: "Review visual design across typography, hierarchy, spacing, contrast, and polish."},
			{Name: "safe-refactor", Source: "~/.agents/skills", Desc: "Restructure code while preserving behavior with bracketing verification."},
			{Name: "surgical-patch", Source: "~/.agents/skills", Desc: "Fix bugs and small behavior changes at the narrowest responsible layer."},
			{Name: "tdd", Source: "skillshare", Desc: "Test-driven development: failing test first, minimal fix, then refactor."},
			{Name: "unslop", Source: "skillshare", Desc: "Cut filler and formulaic phrasing from user-facing writing."},
			{Name: "ux-ui", Source: "skillshare", Desc: "Frontend design workflow covering visual direction, layout craft, and polish."},
			{Name: "verify-and-stop", Source: "~/.agents/skills", Desc: "Prove existing work meets acceptance conditions without expanding scope."},
			{Name: "web-perf", Source: "skillshare", Desc: "Audit and optimize loading performance, layout shift, and interaction latency."},
			{Name: "wizard", Source: "skillshare", Desc: "Generate an interactive bash wizard for steps only a human can perform."},
			{Name: "writing-for-agents", Source: "skillshare", Desc: "Write concise instructions and reference skills for coding agents."},
		},
	}
	mv.Recompute()
	return mv
}
