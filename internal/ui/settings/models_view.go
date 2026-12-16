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
	Doer    bool // a thinker that also plays doer roles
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
	Prefer          []string          // model ids tried first, in order, before the scores
	MinIntel        float64           // zero disables the floor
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
	Effort       string       // the effort Model launches at for this agent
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
// Callers populate it from internal/roster and internal/skills via
// LoadModelsView; when Page.Models is nil, the page shows an empty state.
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
	// Recompute fills it through Recast (backed by roster.Cast).
	Cast map[string]CastEntry

	// Recast recomputes Cast after an edit.
	Recast func(*ModelsView)

	// NoPreset reports a model with no [[agents.preset]] to start it, as the fleet skips it.
	NoPreset func(modelID string) bool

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
	edits := make([]ModelsEdit, 0, len(ModelAxes))
	for _, ax := range ModelAxes {
		if a.Weights[ax] == a.DefaultWeights[ax] {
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

// Recompute updates Cast for every agent via Recast.
func (v *ModelsView) Recompute() {
	if v.Recast != nil {
		v.Recast(v)
		return
	}
	clear(v.Cast)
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
			if a.Weights[ax] != a.DefaultWeights[ax] {
				rows = append(rows, tomlLine{
					key:     string(ax),
					val:     strconv.Itoa(a.Weights[ax]),
					comment: "# default: " + strconv.Itoa(a.DefaultWeights[ax]),
				})
			}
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
