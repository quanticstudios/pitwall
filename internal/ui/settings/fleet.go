package settings

import (
	"fmt"
	"image"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"gioui.org/font"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/timelog"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// fleetPage is the Fleet category's state: the two text fields and the
// outcomes, read from timing.jsonl off the UI goroutine.
type fleetPage struct {
	contract, nudge textField
	nums            map[string]*numField // the typed steppers, by table.key

	path string // timing.jsonl; tests set it
	read bool   // a read has started since the page opened
	repo string // the repository the last read was for

	mu      sync.Mutex
	gen     int // the latest read; an older one's result is dropped
	loading bool
	sum     *timelog.FleetSummary
	err     string
}

// textField is a single-line editor for a string key, saved on Enter or
// when it loses focus.
type textField struct {
	e       widget.Editor
	focused bool // e had focus last frame
}

// layout draws f for table.k, whose value is cur, at most width dp wide.
// An empty or default value removes the key.
func (f *textField) layout(p *Page, gtx gl.Context, table, k, cur, def, placeholder string, width unit.Dp) gl.Dimensions {
	e := &f.e
	e.SingleLine, e.Submit = true, true
	submit := false
	for {
		ev, ok := e.Update(gtx)
		if !ok {
			break
		}
		if _, ok := ev.(widget.SubmitEvent); ok {
			submit = true
		}
	}
	focused := gtx.Focused(e)
	switch v := strings.TrimSpace(e.Text()); {
	case (submit || f.focused && !focused) && v != cur:
		if v == "" || v == def {
			p.save(table, k, nil)
		} else {
			p.saveValue(table, k, config.Quote(v))
		}
	case !focused && e.Text() != cur:
		e.SetText(cur)
	}
	f.focused = focused
	gtx.Constraints.Max.X = min(gtx.Constraints.Max.X, gtx.Dp(width))
	return p.field(gtx, e, placeholder, false)
}

// numField is a stepper's value as an editor, saved on Enter or when it
// loses focus.
type numField struct {
	e       widget.Editor
	focused bool
	saved   string
}

func (f *numField) show(value string) {
	f.saved = value
	if f.e.Text() != f.saved {
		f.e.SetText(f.saved)
	}
}

// numStepper saves a number from lo to hi on Enter or blur. It restores
// the saved value after a button press or an invalid edit.
func (p *Page) numStepper(table, k, name string, v, lo, hi, step, def float64, whole bool) gl.Widget {
	id := table + "." + k
	if p.fl.nums == nil {
		p.fl.nums = map[string]*numField{}
	}
	f := p.fl.nums[id]
	if f == nil {
		f = &numField{}
		p.fl.nums[id] = f
	}
	format := config.Number // a fraction in the file shows as is until stepped
	set := func(n float64) {
		if n != v {
			if n == def {
				p.save(table, k, nil)
			} else {
				p.saveValue(table, k, format(n))
			}
			if p.err == "" {
				v = n
			}
		}
		f.show(format(v))
	}
	if s, ok := p.pending[id]; ok { // a write still in flight
		if n, ok := config.ParseNumber(s); ok {
			v = n
		}
	}
	return p.stepperOf(table, k, v, lo, hi, step, def, func(n float64) {
		set(min(hi, max(lo, n)))
	}, func(gtx gl.Context) gl.Dimensions {
		th, e := p.th, &f.e
		e.SingleLine, e.Submit, e.Alignment = true, true, text.Middle
		submit := false
		for {
			ev, ok := e.Update(gtx)
			if !ok {
				break
			}
			if _, ok := ev.(widget.SubmitEvent); ok {
				submit = true
			}
		}
		focused := gtx.Focused(e)
		if entered := e.Text(); (submit || f.focused && !focused) && entered != f.saved {
			n, ok := config.ParseNumber(entered)
			if !ok || !(lo <= n && n <= hi) || whole && n != math.Trunc(n) {
				p.err = numRange(name, format(lo), format(hi), whole)
				f.show(format(v))
			} else {
				p.pend(id, format(n), func() { set(n) })
			}
		} else if !focused || e.Text() == f.saved {
			f.show(format(v))
		}
		f.focused = focused
		g := gtx
		// As wide as the top value at this text size, so 10000 never shows as 1000C.
		m := op.Record(gtx.Ops)
		top := p.text(gtx, th.UIFont, th.Sp(theme.Body), th.Fg, format(hi))
		m.Stop()
		g.Constraints = gl.Exact(image.Pt(max(gtx.Dp(56), top.Size.X+gtx.Dp(16)), p.ctl(gtx, 28)))
		return gl.Center.Layout(g, func(gtx gl.Context) gl.Dimensions {
			return e.Layout(gtx, th.Shaper, th.UIFont, th.Sp(theme.Body), colorOp(gtx, th.Fg), colorOp(gtx, theme.Mix(th.SurfaceElevated, th.Primary, 0.35)))
		})
	})
}

func numRange(name, lo, hi string, whole bool) string {
	kind := "a number"
	if whole {
		kind = "a whole number"
	}
	return fmt.Sprintf("%s takes %s from %s to %s.", name, kind, lo, hi)
}

// fleetCaps are [fleet.concurrency]'s keys, their agents and names.
var fleetCaps = []struct {
	key      string
	provider model.Provider
	name     string
}{
	{"claude", model.ProviderClaude, "Claude"},
	{"codex", model.ProviderCodex, "Codex"},
	{"agy", model.ProviderAntigravity, "Antigravity"},
	{"gemini", model.ProviderGemini, "Gemini"},
	{"pi", model.ProviderPi, "Pi"},
	{"opencode", model.ProviderOpenCode, "OpenCode"},
}

func (p *Page) fleet() []section {
	f := p.s.Fleet
	lanes := []row{}
	for i, l := range f.Lanes {
		table := "fleet." + l.Name
		title := strings.ToUpper(l.Name[:1]) + l.Name[1:]
		desc := config.LaneDescs[i] + " The primary preset starts. Auto routing and escalation try the fallbacks in order. A lane without a primary is off."
		if !l.ListedPrimary && len(l.Listed) > 0 {
			desc += " This lane has fallbacks and no primary preset."
		}
		lanes = append(lanes,
			row{label: title + " lane", desc: desc,
				extra: "fleet lane preset fallbacks order " + l.Name, wide: true, control: p.laneEditor(table, l.Listed),
				below: p.problemsAt(table+".preset", table+".fallbacks")},
			row{label: title + " timebox", desc: "Minutes a " + l.Name + " worker may run with no pull request open before pitwall nudges it once. 0 turns it off.",
				extra: "fleet lane timebox nudge minutes " + l.Name, control: p.stepper(title+" timebox", table, "timebox", l.Timebox.Minutes(), 0, 1440, 5, config.DefaultTimeboxes[i]),
				below: p.problemsAt(table + ".timebox")})
	}
	lanes = append(lanes, row{label: "New preset", desc: "For a model or effort no preset runs yet. Opens the preset editor in Settings, Agents.",
		extra: "fleet lane preset new model effort", control: func(gtx gl.Context) gl.Dimensions {
			c := p.btn("fleet-new-preset")
			for c.Clicked(gtx) {
				p.cat, p.dd, p.conflict = catAgents, "", nil
				p.search.SetText("")
				p.editPreset(nil)
				gtx.Execute(op.InvalidateCmd{}) // the rows of this frame are already built
			}
			return p.button(gtx, c, secondary, "New preset")
		}})
	var caps []row
	for _, c := range fleetCaps {
		caps = append(caps, row{label: c.name, desc: "Most " + c.name + " workers running at once in auto routing. 0 is no cap.",
			extra:   "fleet concurrency cap workers " + c.key,
			control: p.numStepper("fleet.concurrency", c.key, c.name+" cap", float64(f.Concurrency[c.provider]), 0, config.MaxFleetCap(), 1, 0, true),
			below:   p.problemsAt("fleet.concurrency." + c.key)})
	}
	var known []string
	for _, c := range fleetCaps {
		known = append(known, c.key)
	}
	if other := p.problemsUnder("fleet.concurrency", known); other != nil {
		caps = append(caps, row{label: "Other keys", desc: "Settings shows caps for the keys claude, codex, agy (Antigravity), gemini, pi and opencode; config.toml has others.",
			extra: "fleet concurrency unknown key", control: func(gl.Context) gl.Dimensions { return gl.Dimensions{} }, below: other})
	}
	return []section{
		{rows: []row{
			{label: "Fleet mode", desc: "Lanes start a preset by a task's size, the worker contract goes before each brief, workers past their timebox get a nudge, and repeat red checks escalate. Off by default.",
				extra: "fleet orchestrator worker lane enabled", control: p.toggle("fleet", "enabled", f.On)},
		}},
		{title: "Routing", rows: []row{
			{label: "Routing", desc: "Static always starts a lane's first preset. Auto starts the first preset in the lane's list whose agent is under the limit threshold and its concurrency cap.",
				extra:   "fleet routing static auto driver pick",
				control: p.dropdown("fleet", "routing", []string{config.RoutingStatic, config.RoutingAuto}, []string{"Static", "Auto"}, f.Routing),
				below:   p.problemsAt("fleet.routing")},
			{label: "Limit threshold", desc: "In auto routing, skip a preset while any usage window of its agent is at or past this percent.",
				extra:   "fleet limit_fallback_at usage limit percent threshold fallback",
				control: p.numStepper("fleet", "limit_fallback_at", "Limit threshold", f.LimitFallbackAt, 1, 100, 5, config.DefaultLimitFallbackAt, false),
				below:   p.problemsAt("fleet.limit_fallback_at")},
		}},
		{title: "Lanes", desc: "Each lane lists your presets (Settings, Agents) in the order to try them. An orchestrator agent sends one worker per task, by its size; pitwall worktree lanes lists them.", rows: lanes},
		{title: "Concurrency", desc: "Caps for agents whose quota pitwall cannot read, or any agent you want to hold back.", rows: caps},
		{title: "Workers", rows: []row{
			{label: "Worker contract", desc: "A text file whose contents go before every --lane brief, such as how to commit and when to stop. Empty for none.",
				extra: "fleet contract brief file path", control: func(gtx gl.Context) gl.Dimensions {
					return p.fl.contract.layout(p, gtx, "fleet", "contract", shortPath(f.Contract), "", "~/fleet/contract.md", 260)
				}},
			{label: "Nudge", desc: "Sent once, at its prompt, to a worker past its timebox with no pull request open. Past twice the timebox, the tab that started it gets a line.",
				extra: "fleet nudge timebox message", wide: true, control: func(gtx gl.Context) gl.Dimensions {
					return p.fl.nudge.layout(p, gtx, "fleet", "nudge", f.Nudge, config.DefaultNudge, config.DefaultNudge, 800)
				}},
			{label: "Escalate repeat red", desc: escalateDesc,
				extra: "fleet escalate respawn parent ci red failures ladder", control: p.dropdownOf("pick:fleet.escalate", []string{"parent", "respawn", "off"}, []string{"Tell parent", "Respawn", "Off"}, f.Escalate,
					func(o string) {
						if o == "parent" {
							p.save("fleet", "escalate", nil)
						} else {
							p.saveValue("fleet", "escalate", config.Quote(o))
						}
					}),
				below: p.problemsAt("fleet.escalate")},
		}},
		{title: "Outcomes", desc: p.outcomesDesc(), rows: []row{
			{extra: "fleet outcomes first try merges ci bounces respawns median time pull request preset agent model runs merged share", control: p.outcomes},
		}},
	}
}

// escalateDesc is Escalate repeat red's description: Respawn's whole
// ladder, as the daemon climbs it.
const escalateDesc = "When CI fails again after pitwall sent a worker its failures twice (auto_send_failures under [git], which must be on). " +
	"Tell parent sends a line to the tab that started it. Respawn starts one fresh agent in the same worktree, once per task: " +
	"on the next preset in the worker's lane, else the big lane's first preset, else the same preset again. Off does nothing."

// moved is list with its item at i moved d places, or list as it is when
// that would leave the list.
func moved(list []string, i, d int) []string {
	j := i + d
	if i < 0 || j < 0 || i >= len(list) || j >= len(list) {
		return list
	}
	out := slices.Clone(list)
	out[i], out[j] = out[j], out[i]
	return out
}

// saveLane writes list as table's preset and fallbacks in one write.
func (p *Page) saveLane(table string, list []string) {
	path, lane, list := p.path(), strings.TrimPrefix(table, "fleet."), slices.Clone(list)
	p.writeConfig(func() error {
		return config.SetFleetLanePresets(path, lane, list)
	}, func(err error) {
		p.finishSave(err)
	})
}

// laneEditor lists table's presets in order, each with up, down and
// remove, and a dropdown that adds a preset not yet in the list.
func (p *Page) laneEditor(table string, list []string) gl.Widget {
	return p.presetList(table, list, "Off. Add a preset to turn the lane on.", func(l []string) { p.saveLane(table, l) })
}

// presetList is laneEditor for any list of presets: empty is its line
// while it has none, and save writes a new list.
func (p *Page) presetList(table string, list []string, empty string, save func([]string)) gl.Widget {
	return func(gtx gl.Context) gl.Dimensions {
		th := p.th
		if len(p.s.Presets) == 0 && len(list) == 0 {
			return p.text(gtx, th.UIFont, th.Sp(theme.Body), th.Muted, "No presets yet")
		}
		for i := range list {
			for p.btn(fmt.Sprint(table, ":up:", i)).Clicked(gtx) {
				save(moved(list, i, -1))
			}
			for p.btn(fmt.Sprint(table, ":down:", i)).Clicked(gtx) {
				save(moved(list, i, 1))
			}
			for p.btn(fmt.Sprint(table, ":rm:", i)).Clicked(gtx) {
				save(slices.Delete(slices.Clone(list), i, i+1))
			}
		}
		var add []string
		for _, ps := range p.s.Presets {
			if !slices.Contains(list, ps.Name) {
				add = append(add, ps.Name)
			}
		}
		var kids []gl.FlexChild
		for i, name := range list {
			kids = append(kids, gl.Rigid(func(gtx gl.Context) gl.Dimensions { return p.laneEntry(gtx, table, i, len(list), name) }))
		}
		if len(list) == 0 {
			kids = append(kids, gl.Rigid(func(gtx gl.Context) gl.Dimensions {
				return gl.Inset{Bottom: 8}.Layout(gtx, func(gtx gl.Context) gl.Dimensions {
					return p.text(gtx, th.UIFont, th.Sp(theme.Body), th.Muted, empty)
				})
			}))
		}
		if len(add) > 0 {
			kids = append(kids, gl.Rigid(func(gtx gl.Context) gl.Dimensions {
				return gl.Inset{Top: 4}.Layout(gtx, p.promptDropdown("pick:"+table+".add", add, add, "Add preset", func(o string) {
					save(append(slices.Clone(list), o))
				}))
			}))
		}
		return gl.Flex{Axis: gl.Vertical}.Layout(gtx, kids...)
	}
}

// laneEntry is the list's line for preset name at i of n: its place, its
// name and what it runs, and the buttons that move and remove it.
func (p *Page) laneEntry(gtx gl.Context, table string, i, n int, name string) gl.Dimensions {
	th := p.th
	summary, sc := "missing: no preset has this name", th.Red
	if ps, ok := p.s.FindPreset(name); ok {
		summary, sc = presetSummary(ps), th.Muted
	}
	slot := func(id string, shown bool, glyph func(*clip.Path, float32)) gl.Widget {
		return func(gtx gl.Context) gl.Dimensions {
			if !shown {
				return gl.Dimensions{Size: image.Pt(gtx.Dp(28), gtx.Dp(28))}
			}
			return p.iconButton(gtx, p.btn(id), glyph)
		}
	}
	f := th.UIFont
	if i == 0 {
		f = weight(f, font.Medium)
	}
	return gl.Flex{Alignment: gl.Middle}.Layout(gtx,
		gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			d := p.text(gtx, th.UIFont, th.Sp(theme.Body), th.Muted, fmt.Sprint(i+1))
			d.Size.X = max(d.Size.X, gtx.Dp(24))
			return d
		}),
		// The buttons are rigid, so Flex sizes them first; a long name
		// shortens inside what they leave.
		gl.Flexed(1, func(gtx gl.Context) gl.Dimensions {
			return fill(gtx, gl.Flex{Alignment: gl.Baseline}.Layout(gtx,
				gl.Rigid(func(gtx gl.Context) gl.Dimensions { return p.text(gtx, f, th.Sp(theme.Body), th.Fg, name) }),
				gl.Rigid(gl.Spacer{Width: 8}.Layout),
				gl.Flexed(1, func(gtx gl.Context) gl.Dimensions {
					return fill(gtx, p.text(gtx, th.UIFont, th.Sp(theme.Small), sc, summary))
				})))
		}),
		gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			return hstack(gtx, 2,
				slot(fmt.Sprint(table, ":up:", i), i > 0, upGlyph),
				slot(fmt.Sprint(table, ":down:", i), i < n-1, downGlyph),
				slot(fmt.Sprint(table, ":rm:", i), true, crossGlyph))
		}),
	)
}

// problemsAt lists the config problems about the keys at prefixes, in
// red under their row; nil when there are none.
func (p *Page) problemsAt(prefixes ...string) gl.Widget {
	var lines []string
	for _, pr := range p.probs {
		for _, k := range prefixes {
			if _, rest, ok := strings.Cut(pr, " "+k); ok && (rest == "" || rest[0] == ':' || rest[0] == '.') {
				lines = append(lines, pr)
				break
			}
		}
	}
	if len(lines) == 0 {
		return nil
	}
	return func(gtx gl.Context) gl.Dimensions {
		return p.para(gtx, p.th.UIFont, p.th.Sp(theme.Small), p.th.Red, strings.Join(lines, "\n"))
	}
}

// problemsUnder lists the config problems about keys in table other than
// known, such as a misspelled key, in red; nil when there are none.
func (p *Page) problemsUnder(table string, known []string) gl.Widget {
	var keys []string
	for _, pr := range p.probs {
		if _, rest, ok := strings.Cut(pr, " "+table+"."); ok {
			k, _, _ := strings.Cut(rest, ":")
			if !slices.Contains(known, k) && !slices.Contains(keys, k) {
				keys = append(keys, table+"."+k)
			}
		}
	}
	if len(keys) == 0 {
		return nil
	}
	return p.problemsAt(keys...)
}

func (p *Page) outcomesPath() string {
	if p.fl.path == "" {
		p.fl.path = filepath.Join(config.StateDir(), "timing.jsonl")
	}
	return p.fl.path
}

// readOutcomes reads p.Repo's outcomes in the background. Frames poll for
// the result while it runs.
func (p *Page) readOutcomes() {
	p.fl.read, p.fl.repo = true, p.Repo
	path, repo := p.outcomesPath(), p.Repo
	p.fl.mu.Lock()
	p.fl.gen++
	gen := p.fl.gen
	p.fl.loading, p.fl.sum, p.fl.err = true, nil, ""
	p.fl.mu.Unlock()
	go func() {
		s, err := timelog.ReadFleetOutcomes(path, repo, time.Now())
		p.fl.mu.Lock()
		defer p.fl.mu.Unlock()
		if gen == p.fl.gen {
			p.fl.sum, p.fl.loading = &s, false
			if err != nil {
				p.fl.err = err.Error()
			}
		}
	}()
}

func (p *Page) outcomesDesc() string {
	where := ""
	if p.Repo != "" {
		where = " in " + model.ShortPath(p.Repo)
	}
	return "Per preset, how its fleet workers" + where + " did over the last 30 days, from timing.jsonl. Shown only; routing does not use them."
}

// outcomes is the table of p.Repo's outcomes per preset, or a line on
// why there is none.
func (p *Page) outcomes(gtx gl.Context) gl.Dimensions {
	th := p.th
	if p.Repo == "" {
		return p.para(gtx, th.UIFont, th.Sp(theme.Body), th.Muted, "Open Settings over a tab in a repository to see its outcomes.")
	}
	if !p.fl.read || p.fl.repo != p.Repo {
		p.readOutcomes()
	}
	p.fl.mu.Lock()
	sum, loading, err := p.fl.sum, p.fl.loading, p.fl.err
	p.fl.mu.Unlock()
	if loading {
		gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(100 * time.Millisecond)})
	}
	switch {
	case err != "":
		return p.para(gtx, th.UIFont, th.Sp(theme.Small), th.Red, err)
	case sum == nil:
		return p.para(gtx, th.UIFont, th.Sp(theme.Body), th.Muted, timingLoading)
	}
	var kids []gl.FlexChild
	if note := partialNote(*sum); note != "" {
		kids = append(kids, gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			return gl.Inset{Bottom: 12}.Layout(gtx, func(gtx gl.Context) gl.Dimensions {
				return p.para(gtx, th.UIFont, th.Sp(theme.Small), th.Yellow, note)
			})
		}))
	}
	if len(sum.Presets) == 0 && len(sum.Agents) == 0 {
		if sum.ObservedFrom.IsZero() {
			return gl.Flex{Axis: gl.Vertical}.Layout(gtx, kids...) // the note says there is no history
		}
		kids = append(kids, gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			return p.para(gtx, th.UIFont, th.Sp(theme.Body), th.Muted, outcomesEmpty)
		}))
		return gl.Flex{Axis: gl.Vertical}.Layout(gtx, kids...)
	}
	if len(sum.Presets) > 0 {
		narrow := gtx.Constraints.Max.X < gtx.Dp(outcomeColumns)
		if !narrow {
			kids = append(kids, gl.Rigid(func(gtx gl.Context) gl.Dimensions {
				return p.outcomeLine(gtx, true, outcomeHead)
			}))
		}
		for i, o := range sum.Presets {
			cells := outcomeCells(o)
			if i > 0 || !narrow {
				kids = append(kids, gl.Rigid(gl.Spacer{Height: 8}.Layout))
			}
			kids = append(kids, gl.Rigid(func(gtx gl.Context) gl.Dimensions {
				if narrow {
					return p.outcomeStack(gtx, cells)
				}
				return p.outcomeLine(gtx, false, cells)
			}))
		}
		kids = append(kids, gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			w := gtx.Constraints.Max.X
			y := gtx.Dp(14)
			paint.FillShape(gtx.Ops, th.Border, clip.Rect{Min: image.Pt(0, y), Max: image.Pt(w, y+1)}.Op())
			return gl.Dimensions{Size: image.Pt(w, 2*y+1)}
		}))
	}
	kids = append(kids, gl.Rigid(func(gtx gl.Context) gl.Dimensions {
		return gl.Inset{Bottom: 8}.Layout(gtx, func(gtx gl.Context) gl.Dimensions {
			return p.text(gtx, weight(th.UIFont, font.Medium), th.Sp(theme.Small), th.Muted, "Per agent and model")
		})
	}))
	kids = append(kids, gl.Rigid(func(gtx gl.Context) gl.Dimensions {
		return p.agentOutcomeTable(gtx, sum.Agents)
	}))
	return gl.Flex{Axis: gl.Vertical}.Layout(gtx, kids...)
}

const outcomesEmpty = "No fleet worker in this repository opened a pull request, merged or was respawned in the last 30 days."

var outcomeHead = [5]string{"Preset", "First-try merges", "CI bounces", "Respawns", "Median to first PR"}

// outcomesNone is the note for a timing.jsonl with no line that can hold
// an outcome: an empty log, or one written only by an older pitwall.
const outcomesNone = "No outcome history yet: timing.jsonl has no lines from a pitwall that records fleet outcomes."

// partialNote says how much of the 30 days timing.jsonl still holds, ""
// when it holds them all.
func partialNote(s timelog.FleetSummary) string {
	switch {
	case !s.Partial:
		return ""
	case s.ObservedFrom.IsZero():
		return outcomesNone
	}
	return "timing.jsonl reaches back only to " + s.ObservedFrom.Local().Format("Jan 2") + ", so these counts cover part of the 30 days."
}

// outcomeCells is o's line of the table.
func outcomeCells(o timelog.PresetOutcome) [5]string {
	median := "no PR yet"
	if o.FirstPRs > 0 {
		median = fmtSpan(o.MedianFirstPR)
	}
	return [5]string{o.Preset, fmt.Sprint(o.FirstTryMerges), fmt.Sprint(o.CIBounces), fmt.Sprint(o.Respawns), median}
}

// fmtSpan is d to the minute: "under 1m", "42m", "3h", "3h 5m".
func fmtSpan(d time.Duration) string {
	m := int(d / time.Minute)
	switch {
	case m < 1:
		return "under 1m"
	case m < 60:
		return fmt.Sprint(m, "m")
	case m%60 == 0:
		return fmt.Sprint(m/60, "h")
	}
	return fmt.Sprintf("%dh %dm", m/60, m%60)
}

// outcomeColumns is the narrowest the outcomes table keeps its five
// columns; narrower, each preset stacks its counts under its name.
const outcomeColumns unit.Dp = 560

// outcomeStack is a preset's outcomes for a narrow page: its name, then
// its counts as a line that wraps.
func (p *Page) outcomeStack(gtx gl.Context, cells [5]string) gl.Dimensions {
	th := p.th
	var parts []string
	for i, c := range cells[1:] {
		parts = append(parts, outcomeHead[i+1]+" "+c)
	}
	return gl.Flex{Axis: gl.Vertical}.Layout(gtx,
		gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			return p.text(gtx, weight(th.UIFont, font.Medium), th.Sp(theme.Body), th.Fg, cells[0])
		}),
		gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			return p.para(gtx, th.UIFont, th.Sp(theme.Small), th.Muted, strings.Join(parts, " · "))
		}))
}

func (p *Page) outcomeLine(gtx gl.Context, head bool, cells [5]string) gl.Dimensions {
	th := p.th
	fg, size := th.Fg, th.Sp(theme.Body)
	if head {
		fg, size = th.Muted, th.Sp(theme.Small)
	}
	var kids []gl.FlexChild
	for i, c := range cells {
		w := float32(1)
		if i == 0 {
			w = 1.6
		}
		kids = append(kids, gl.Flexed(w, func(gtx gl.Context) gl.Dimensions {
			return fill(gtx, p.text(gtx, th.UIFont, size, fg, c))
		}))
	}
	return gl.Flex{Alignment: gl.Baseline}.Layout(gtx, kids...)
}

// fill is d as wide as a Flexed child's share, which Flex places by the
// size it reports.
func fill(gtx gl.Context, d gl.Dimensions) gl.Dimensions {
	d.Size.X = gtx.Constraints.Max.X
	return d
}
