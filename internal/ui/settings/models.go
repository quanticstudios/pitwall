package settings

import (
	"cmp"
	"fmt"
	"image"
	"image/color"
	"math"
	"slices"
	"strings"

	"gioui.org/f32"
	"gioui.org/font"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// modelsPage holds transient UI state for Settings > Models.
type modelsPage struct {
	mainList    widget.List
	sideList    widget.List
	selAgent    string
	sliders     map[string]*modelSlider
	sourcesOpen map[string]bool
	castKeysTag int
	pageTag     int

	provDropScroll gl.Position

	skillEds     map[string]*widget.Editor
	skillPrev    map[string]string
	skillAnchors map[string]*int
	skillHitTags map[string]*int
	skillHadFoc  map[string]bool
	skillPop     string
	skillAct     int
	skillList    widget.List
	skillScroll  gl.Position
	skillAnchorS image.Point
	skBackdrop   int
	skAnchorHit  int
	skPanel      int
	skFocus      string
	skSuppress   string
	skOpenedNow  bool
}

func (m *modelsPage) closeSkillPop() {
	m.skillPop = ""
	m.skillAct = 0
}

func (m *modelsPage) slider(id string) *modelSlider {
	if m.sliders == nil {
		m.sliders = map[string]*modelSlider{}
	}
	s := m.sliders[id]
	if s == nil {
		s = &modelSlider{}
		m.sliders[id] = s
	}
	return s
}

func (m *modelsPage) skillEditor(rowID string) *widget.Editor {
	if m.skillEds == nil {
		m.skillEds = map[string]*widget.Editor{}
	}
	e := m.skillEds[rowID]
	if e == nil {
		e = &widget.Editor{SingleLine: true, Submit: true}
		m.skillEds[rowID] = e
	}
	return e
}

func (m *modelsPage) setSkillPrev(rowID, s string) {
	if m.skillPrev == nil {
		m.skillPrev = map[string]string{}
	}
	m.skillPrev[rowID] = s
}

func (m *modelsPage) skillAnchor(rowID string) *int {
	if m.skillAnchors == nil {
		m.skillAnchors = map[string]*int{}
	}
	t := m.skillAnchors[rowID]
	if t == nil {
		t = new(int)
		m.skillAnchors[rowID] = t
	}
	return t
}

func (m *modelsPage) skillHitTag(rowID string) *int {
	if m.skillHitTags == nil {
		m.skillHitTags = map[string]*int{}
	}
	t := m.skillHitTags[rowID]
	if t == nil {
		t = new(int)
		m.skillHitTags[rowID] = t
	}
	return t
}

// modelsView returns Page.Models when wired, or nil when no roster is loaded.
func (p *Page) modelsView() *ModelsView {
	if p.Models == nil {
		return nil
	}
	if len(p.Models.Cast) == 0 && len(p.Models.Agents) > 0 {
		p.Models.Recompute()
	}
	return p.Models
}

// emitModelsEdits delivers config edits to ModelsView.OnEdit, or writes them
// through p.save when a caller wired Page.Models without a custom callback.
func (p *Page) emitModelsEdits(mv *ModelsView, edits []ModelsEdit) {
	if len(edits) == 0 {
		return
	}
	if mv.OnEdit != nil {
		mv.OnEdit(edits)
		return
	}
	if p.Models != nil {
		for _, e := range edits {
			p.save(e.Table, e.Key, e.Value)
		}
	}
}

// modelsEscape handles Escape while Settings > Models has an open skill search
// popover. It returns true when it consumed Escape.
func (p *Page) modelsEscape(gtx gl.Context) bool {
	if p.cat != catModels || p.md.skillPop == "" {
		return false
	}
	rowID := p.md.skillPop
	ed := p.md.skillEditor(rowID)
	if ed.Text() != "" {
		ed.SetText("")
		p.md.setSkillPrev(rowID, "")
		p.md.skillAct = 0
		p.md.skillList.Position = gl.Position{}
	} else {
		p.md.closeSkillPop()
	}
	gtx.Execute(op.InvalidateCmd{})
	return true
}

func axisColor(ax ModelAxis) color.NRGBA {
	switch ax {
	case AxisIntel:
		return theme.Hex("#6B95F2")
	case AxisUITaste:
		return theme.Hex("#CF8A28")
	case AxisWriting:
		return theme.Hex("#C273D3")
	case AxisCost:
		return theme.Hex("#46B07C")
	}
	return theme.Hex("#6B95F2")
}

func parseHexColor(s string, fallback color.NRGBA) color.NRGBA {
	if (len(s) != 7 && len(s) != 9) || s[0] != '#' {
		return fallback
	}
	for _, c := range s[1:] {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return fallback
		}
	}
	return theme.Hex(s)
}

// modelsSearchSections feeds the global Settings search bar so queries such as
// "models", "scores", "weights", "skills", "claude" or a model name find them.
func (p *Page) modelsSearchSections() []section {
	mv := p.modelsView()
	if mv == nil {
		return nil
	}
	var provRows []row
	for _, pr := range mv.Providers {
		pr := pr
		cur := "skip"
		if pr.Use {
			cur = "use"
		}
		provRows = append(provRows, row{
			label: pr.Label,
			desc:  pr.Desc + " Skip drops its models out of every cast.",
			extra: "models provider auto cast " + pr.Family,
			control: p.dropdownOf("models:search:prov:"+pr.Family, []string{"use", "skip"}, []string{"Use", "Skip"}, cur, func(o string) {
				p.emitModelsEdits(mv, mv.SetProvider(pr.Family, o == "use"))
			}),
		})
	}
	var modelNames, agentNames []string
	for _, m := range mv.Models {
		modelNames = append(modelNames, m.ID, m.Label)
	}
	for _, a := range mv.Agents {
		agentNames = append(agentNames, a.Name)
	}
	jump := func(id string) gl.Widget {
		return func(gtx gl.Context) gl.Dimensions {
			c := p.btn("models:open:" + id)
			for c.Clicked(gtx) {
				p.cat = catModels
				p.search.SetText("")
				p.list.Position = gl.Position{}
			}
			return p.button(gtx, c, secondary, "Open Models")
		}
	}
	return []section{
		{title: "Providers", rows: provRows},
		{title: "Scores", rows: []row{{
			label:   "Model scores",
			desc:    "Tune per-axis intelligence, UI taste, writing taste and cost scores from 1 to 10.",
			extra:   "models scores boards slider intelligence ui taste writing cost " + strings.Join(modelNames, " "),
			control: jump("scores"),
		}}},
		{title: "What each agent ranks by", rows: []row{{
			label:   "Agent ranking weights",
			desc:    "Set 0 to 3 weights per axis for each named agent and see the live auto cast.",
			extra:   "models weights ranks_by auto cast why " + strings.Join(agentNames, " "),
			control: jump("weights"),
		}}},
		{title: "Skills each agent loads", rows: []row{{
			label:   "Role skills",
			desc:    "Choose which installed skills load for every agent and for each role.",
			extra:   "models skills roles installed search " + strings.Join(agentNames, " "),
			control: jump("skills"),
		}}},
	}
}

func (p *Page) modelsHeaderDesc(mv *ModelsView) string {
	n := cmp.Or(mv.BoardCount, 14)
	date := cmp.Or(mv.BoardDate, "4 December 2026")
	return fmt.Sprintf("Auto casting scores each model on four axes, and each agent weighs those axes. The scores start from %d public boards read on %s. Choose which agent CLIs auto may use, then move any score you disagree with. Changes save as you make them.", n, date)
}

// modelsContent draws Settings > Models: a full-width header over a two-column
// layout (scrolling controls left, sticky live cast/why/config.toml right), or
// stacked in one scrolling column when narrow.
func (p *Page) modelsContent(gtx gl.Context) gl.Dimensions {
	p.md.skOpenedNow = false
	mv := p.modelsView()
	if mv == nil {
		return p.modelsEmpty(gtx)
	}
	if p.md.selAgent == "" || mv.findAgent(p.md.selAgent) == nil {
		if mv.findAgent("designer") != nil {
			p.md.selAgent = "designer"
		} else if len(mv.Agents) > 0 {
			p.md.selAgent = mv.Agents[0].Name
		}
	}
	if p.md.skFocus != "" {
		ed := p.md.skillEditor(p.md.skFocus)
		p.md.skFocus = ""
		gtx.Execute(key.FocusCmd{Tag: ed})
	}

	// Handle keyboard navigation for the open skill combobox before rendering.
	p.handleSkillComboKeys(gtx, mv)
	// Handle keyboard navigation for the Auto cast agent list.
	p.handleCastKeys(gtx, mv)

	size := gtx.Constraints.Max
	wide := size.X >= gtx.Dp(900)
	padX := gtx.Dp(24)
	if size.X < gtx.Dp(640) {
		padX = gtx.Dp(16)
	}
	inner := min(gtx.Dp(1240), max(0, size.X-2*padX))
	x0 := (size.X - inner) / 2

	// Close an open provider dropdown if the Models list scrolled.
	if strings.HasPrefix(p.dd, "models:prov:") && (p.md.mainList.Position.First != p.md.provDropScroll.First || p.md.mainList.Position.Offset != p.md.provDropScroll.Offset) {
		p.dd = ""
		p.ddKit.Close(gtx)
	}
	// Close an open skill popover if the Models list scrolled.
	if p.md.skillPop != "" && (p.md.mainList.Position.First != p.md.skillScroll.First || p.md.mainList.Position.Offset != p.md.skillScroll.Offset) {
		p.md.closeSkillPop()
	}

	if !wide {
		p.modelsStacked(gtx, mv, size, inner, x0)
	} else {
		p.modelsTwoCol(gtx, mv, size, inner, x0)
	}

	// Render the floating skill search popover above clipped lists.
	if p.md.skillPop != "" {
		p.drawSkillPopover(gtx, mv, size)
	}

	// Record modelsContent's origin for Transform-based popover anchoring.
	bg := clip.Rect{Max: size}.Push(gtx.Ops)
	pass := pointer.PassOp{}.Push(gtx.Ops)
	event.Op(gtx.Ops, &p.md.pageTag)
	pass.Pop()
	bg.Pop()

	return gl.Dimensions{Size: size}
}

func (p *Page) modelsEmpty(gtx gl.Context) gl.Dimensions {
	size := gtx.Constraints.Max
	padX := gtx.Dp(24)
	if size.X < gtx.Dp(640) {
		padX = gtx.Dp(16)
	}
	inner := min(gtx.Dp(720), max(0, size.X-2*padX))
	x0 := (size.X - inner) / 2
	topPad := gtx.Dp(24)
	g := gtx
	g.Constraints = gl.Constraints{Min: image.Pt(inner, 0), Max: image.Pt(inner, size.Y)}
	o := op.Offset(image.Pt(x0, topPad)).Push(gtx.Ops)
	gl.Flex{Axis: gl.Vertical}.Layout(g,
		gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			return p.header(gtx, "Models", "Auto casting scores, agent weights, providers and role skills.")
		}),
		gl.Rigid(gl.Spacer{Height: 20}.Layout),
		gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			return p.para(gtx, p.th.UIFont, p.th.Sp(theme.Body), p.th.Muted, "No model roster is loaded.")
		}),
	)
	o.Pop()
	return gl.Dimensions{Size: size}
}

func (p *Page) modelsTwoCol(gtx gl.Context, mv *ModelsView, size image.Point, inner, x0 int) {
	topPad := gtx.Dp(24)
	headG := gtx
	headG.Constraints = gl.Constraints{Min: image.Pt(inner, 0), Max: image.Pt(inner, size.Y)}
	ho := op.Offset(image.Pt(x0, topPad)).Push(gtx.Ops)
	hd := p.header(headG, "Models", p.modelsHeaderDesc(mv))
	ho.Pop()
	y := topPad + hd.Size.Y

	if len(p.probs) > 0 || p.err != "" {
		y += gtx.Dp(12)
		ao := op.Offset(image.Pt(x0, y)).Push(gtx.Ops)
		ad := p.alert(headG)
		ao.Pop()
		y += ad.Size.Y
	}
	y += gtx.Dp(20)

	bodyH := max(0, size.Y-y)
	gap := gtx.Dp(20)
	sideW := min(gtx.Dp(344), max(gtx.Dp(296), inner*30/100))
	mainW := max(0, inner-sideW-gap)

	if p.md.mainList.Position.First > 0 || p.md.mainList.Position.Offset > 0 {
		paint.FillShape(gtx.Ops, p.th.Border, clip.Rect{Min: image.Pt(x0, y-1), Max: image.Pt(x0+mainW, y)}.Op())
	}
	if p.md.sideList.Position.First > 0 || p.md.sideList.Position.Offset > 0 {
		sx := x0 + mainW + gap
		paint.FillShape(gtx.Ops, p.th.Border, clip.Rect{Min: image.Pt(sx, y-1), Max: image.Pt(sx+sideW, y)}.Op())
	}

	mainItems := p.modelsMainItems(mv)
	p.md.mainList.Axis = gl.Vertical
	mo := op.Offset(image.Pt(x0, y)).Push(gtx.Ops)
	mClip := clip.Rect{Max: image.Pt(mainW, bodyH)}.Push(gtx.Ops)
	mg := gtx
	mg.Constraints = gl.Exact(image.Pt(mainW, bodyH))
	p.md.mainList.Layout(mg, len(mainItems), func(gtx gl.Context, i int) gl.Dimensions {
		g := gtx
		g.Constraints = gl.Constraints{Min: image.Pt(mainW, 0), Max: image.Pt(mainW, gtx.Constraints.Max.Y)}
		return mainItems[i](g)
	})
	mClip.Pop()
	mo.Pop()

	sideItems := p.modelsSideItems(mv)
	p.md.sideList.Axis = gl.Vertical
	so := op.Offset(image.Pt(x0+mainW+gap, y)).Push(gtx.Ops)
	sClip := clip.Rect{Max: image.Pt(sideW, bodyH)}.Push(gtx.Ops)
	sg := gtx
	sg.Constraints = gl.Exact(image.Pt(sideW, bodyH))
	p.md.sideList.Layout(sg, len(sideItems), func(gtx gl.Context, i int) gl.Dimensions {
		g := gtx
		g.Constraints = gl.Constraints{Min: image.Pt(sideW, 0), Max: image.Pt(sideW, gtx.Constraints.Max.Y)}
		return sideItems[i](g)
	})
	sClip.Pop()
	so.Pop()
}

func (p *Page) modelsStacked(gtx gl.Context, mv *ModelsView, size image.Point, inner, x0 int) {
	var items []gl.Widget
	items = append(items, func(gtx gl.Context) gl.Dimensions {
		return gl.Inset{Top: 24}.Layout(gtx, func(gtx gl.Context) gl.Dimensions {
			return p.header(gtx, "Models", p.modelsHeaderDesc(mv))
		})
	})
	if len(p.probs) > 0 || p.err != "" {
		items = append(items, gl.Spacer{Height: 12}.Layout, p.alert)
	}
	items = append(items, gl.Spacer{Height: 20}.Layout)
	items = append(items, p.modelsMainItems(mv)...)
	items = append(items, p.modelsSideItems(mv)...)

	p.md.mainList.Axis = gl.Vertical
	p.md.mainList.Layout(gtx, len(items), func(gtx gl.Context, i int) gl.Dimensions {
		g := gtx
		g.Constraints = gl.Constraints{Min: image.Pt(inner, 0), Max: image.Pt(inner, gtx.Constraints.Max.Y)}
		o := op.Offset(image.Pt(x0, 0)).Push(gtx.Ops)
		d := items[i](g)
		o.Pop()
		return gl.Dimensions{Size: image.Pt(size.X, d.Size.Y)}
	})
}

func (p *Page) modelsMainItems(mv *ModelsView) []gl.Widget {
	var items []gl.Widget
	space := func(h unit.Dp) { items = append(items, gl.Spacer{Height: h}.Layout) }

	// 1. Providers card.
	for i := range mv.Providers {
		idx := i
		first, last := i == 0, i == len(mv.Providers)-1
		items = append(items, func(gtx gl.Context) gl.Dimensions {
			return p.modelsCardRow(gtx, first, last, 16, 14, func(gtx gl.Context) gl.Dimensions {
				return p.providerRow(gtx, mv, &mv.Providers[idx])
			})
		})
	}

	// 2. Scores section.
	space(24)
	items = append(items, func(gtx gl.Context) gl.Dimensions {
		return p.modelsSectionHeader(gtx,
			"Scores",
			"1 to 10, higher is better. UI taste is screens: layout, spacing, visual polish. Writing taste is prose people read: docs, changelogs, pull request bodies. Cost counts quota and price per task, so a cheaper model scores higher. A blue value is yours; the tick under its track is where the boards put it.",
			"models:reset-scores", "Reset all to boards", mv.HasScoreOverrides(),
			func() { p.emitModelsEdits(mv, mv.ResetAllScores()) },
		)
	})
	space(10)
	for i := range mv.Models {
		idx := i
		first, last := i == 0, i == len(mv.Models)-1
		items = append(items, func(gtx gl.Context) gl.Dimensions {
			return p.modelsCardRow(gtx, first, last, 16, 14, func(gtx gl.Context) gl.Dimensions {
				return p.modelScoreRow(gtx, mv, &mv.Models[idx])
			})
		})
	}

	// 3. What each agent ranks by (Weights).
	space(24)
	items = append(items, func(gtx gl.Context) gl.Dimensions {
		return p.modelsSectionHeader(gtx,
			"What each agent ranks by",
			"0 ignores an axis, 3 counts it most. A model's rank for an agent is each score times its weight, added up.",
			"models:reset-weights", "Reset weights", mv.HasWeightOverrides(),
			func() { p.emitModelsEdits(mv, mv.ResetAllWeights()) },
		)
	})
	space(10)
	for i := range mv.Agents {
		idx := i
		first, last := i == 0, i == len(mv.Agents)-1
		items = append(items, func(gtx gl.Context) gl.Dimensions {
			return p.modelsCardRow(gtx, first, last, 16, 12, func(gtx gl.Context) gl.Dimensions {
				return p.agentWeightRow(gtx, mv, &mv.Agents[idx])
			})
		})
	}

	// 4. Skills each agent loads.
	space(24)
	items = append(items, func(gtx gl.Context) gl.Dimensions {
		return p.modelsSectionHeader(gtx,
			"Skills each agent loads",
			"pitwall loads these when the worker starts, whichever model plays the role. pitwall's picks come first; add any skill installed on this machine or remove one.",
			"models:reset-skills", "Reset to pitwall's picks", mv.HasSkillOverrides(),
			func() {
				p.md.closeSkillPop()
				p.emitModelsEdits(mv, mv.ResetAllSkills())
			},
		)
	})
	space(10)
	totalSkillRows := 1 + len(mv.Agents)
	items = append(items, func(gtx gl.Context) gl.Dimensions {
		return p.modelsCardRow(gtx, true, totalSkillRows == 1, 16, 12, func(gtx gl.Context) gl.Dimensions {
			return p.skillRowWidget(gtx, mv, "all", "Every agent", "added to each role", p.th.Muted, mv.EveryAgentSkills, mv.DefaultEveryAgentSkills)
		})
	})
	for i := range mv.Agents {
		idx := i
		last := i == len(mv.Agents)-1
		items = append(items, func(gtx gl.Context) gl.Dimensions {
			return p.modelsCardRow(gtx, false, last, 16, 12, func(gtx gl.Context) gl.Dimensions {
				a := &mv.Agents[idx]
				return p.skillRowWidget(gtx, mv, a.Name, a.Name, "effort "+a.Effort, parseHexColor(a.Color, p.th.Muted), a.Skills, a.DefaultSkills)
			})
		})
	}

	space(40)
	return items
}

func (p *Page) modelsSideItems(mv *ModelsView) []gl.Widget {
	return []gl.Widget{
		func(gtx gl.Context) gl.Dimensions { return p.autoCastCard(gtx, mv) },
		gl.Spacer{Height: 12}.Layout,
		func(gtx gl.Context) gl.Dimensions { return p.whyCard(gtx, mv) },
		gl.Spacer{Height: 12}.Layout,
		func(gtx gl.Context) gl.Dimensions { return p.configTomlCard(gtx, mv) },
		gl.Spacer{Height: 24}.Layout,
	}
}

// modelsCardRow draws one row inside a bordered settings card: rounded top on
// first, rounded bottom on last, 1px hairline border between rows.
func (p *Page) modelsCardRow(gtx gl.Context, first, last bool, padX, padY unit.Dp, content gl.Widget) gl.Dimensions {
	th := p.th
	pad := image.Pt(gtx.Dp(padX), gtx.Dp(padY))
	w := gtx.Constraints.Max.X
	m := op.Record(gtx.Ops)
	g := gtx
	g.Constraints = gl.Constraints{Min: image.Pt(max(0, w-2*pad.X), 0), Max: image.Pt(max(0, w-2*pad.X), gtx.Constraints.Max.Y)}
	d := content(g)
	call := m.Stop()
	sz := image.Pt(w, d.Size.Y+2*pad.Y)
	rad := gtx.Dp(10)
	top, bot := 0, 0
	if first {
		top = rad
	}
	if last {
		bot = rad
	}
	paint.FillShape(gtx.Ops, th.Border, clip.RRect{Rect: image.Rectangle{Max: sz}, NW: top, NE: top, SE: bot, SW: bot}.Op(gtx.Ops))
	in := image.Rect(1, 1, sz.X-1, sz.Y)
	if last {
		in.Max.Y--
	}
	paint.FillShape(gtx.Ops, th.SurfaceSecondary, clip.RRect{Rect: in, NW: max(0, top-1), NE: max(0, top-1), SE: max(0, bot-1), SW: max(0, bot-1)}.Op(gtx.Ops))
	o := op.Offset(pad).Push(gtx.Ops)
	call.Add(gtx.Ops)
	o.Pop()
	return gl.Dimensions{Size: sz}
}

func (p *Page) modelsSectionHeader(gtx gl.Context, title, desc, btnID, btnLabel string, enabled bool, onReset func()) gl.Dimensions {
	th := p.th
	c := p.btn(btnID)
	for c.Clicked(gtx) {
		if enabled {
			onReset()
		}
	}
	return gl.Flex{Alignment: gl.Start}.Layout(gtx,
		gl.Flexed(1, func(gtx gl.Context) gl.Dimensions {
			return gl.Flex{Axis: gl.Vertical}.Layout(gtx,
				gl.Rigid(func(gtx gl.Context) gl.Dimensions {
					return p.text(gtx, weight(th.UIFont, font.SemiBold), p.sp(14.5), th.Fg, title)
				}),
				gl.Rigid(gl.Spacer{Height: 4}.Layout),
				gl.Rigid(func(gtx gl.Context) gl.Dimensions {
					return p.para(gtx, th.UIFont, th.Sp(theme.Small), th.Muted, desc)
				}),
			)
		}),
		gl.Rigid(gl.Spacer{Width: 16}.Layout),
		gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			return kit.Button(gtx, th, c, secondary.When(enabled), kit.Medium, btnLabel)
		}),
	)
}

func (p *Page) providerRow(gtx gl.Context, mv *ModelsView, pr *ModelProvider) gl.Dimensions {
	th := p.th
	cur := "skip"
	if pr.Use {
		cur = "use"
	}
	ddKey := "models:prov:" + pr.Family
	wasOpen := p.dd == ddKey
	labels := func(gtx gl.Context) gl.Dimensions {
		return gl.Flex{Axis: gl.Vertical}.Layout(gtx,
			gl.Rigid(func(gtx gl.Context) gl.Dimensions {
				return p.text(gtx, weight(th.UIFont, font.SemiBold), th.Sp(theme.Large), th.Fg, pr.Label)
			}),
			gl.Rigid(gl.Spacer{Height: 2}.Layout),
			gl.Rigid(func(gtx gl.Context) gl.Dimensions {
				return p.para(gtx, th.UIFont, th.Sp(theme.Body), th.Muted, pr.Desc+" Skip drops its models out of every cast.")
			}),
		)
	}
	ctrl := p.dropdownOf(ddKey, []string{"use", "skip"}, []string{"Use", "Skip"}, cur, func(o string) {
		p.emitModelsEdits(mv, mv.SetProvider(pr.Family, o == "use"))
	})
	d := p.rowLine(gtx, labels, func(gtx gl.Context) gl.Dimensions {
		cd := ctrl(gtx)
		if !wasOpen && p.dd == ddKey {
			p.md.provDropScroll = p.md.mainList.Position
		}
		return cd
	})
	return d
}

// modelScoreRow draws one model's identity/chips, its 4 axis score sliders,
// and its expandable "Sources, N boards" disclosure.
func (p *Page) modelScoreRow(gtx gl.Context, mv *ModelsView, m *ModelEntry) gl.Dimensions {
	th := p.th
	w := gtx.Constraints.Max.X
	use := mv.providerUse(m.Family)
	nBoards := m.boardCount()

	nameW := gtx.Dp(132)
	gap := gtx.Dp(12)
	compact := w < gtx.Dp(580)

	nameCol := func(gtx gl.Context) gl.Dimensions {
		var kids []gl.FlexChild
		kids = append(kids,
			gl.Rigid(func(gtx gl.Context) gl.Dimensions {
				return p.text(gtx, weight(th.UIFont, font.SemiBold), th.Sp(theme.Large), th.Fg, m.Label)
			}),
			gl.Rigid(func(gtx gl.Context) gl.Dimensions {
				return p.text(gtx, th.UIFont, th.Sp(theme.Small), th.Muted, mv.providerLabel(m.Family))
			}),
		)
		var chips []gl.Widget
		if m.Thinker {
			bg, fg := th.Chip(th.Purple, th.SurfaceSecondary)
			label := "thinker"
			if m.Doer {
				label = "thinker, doer"
			}
			chips = append(chips, p.modelsChip(bg, fg, label))
		}
		if nBoards == 0 {
			bg, fg := th.Chip(th.Yellow, th.SurfaceSecondary)
			chips = append(chips, p.modelsChip(bg, fg, "unranked"))
		}
		if !use {
			bg := theme.Mix(th.SurfaceSecondary, th.Fg, 0.06)
			chips = append(chips, p.modelsChip(bg, th.Muted, mv.providerLabel(m.Family)+" off"))
		}
		if len(chips) > 0 {
			kids = append(kids, gl.Rigid(gl.Spacer{Height: 6}.Layout), gl.Rigid(func(gtx gl.Context) gl.Dimensions {
				return flowWrap(gtx, gtx.Dp(4), gtx.Dp(4), chips...)
			}))
		}
		return gl.Flex{Axis: gl.Vertical}.Layout(gtx, kids...)
	}

	slidersGrid := func(gtx gl.Context) gl.Dimensions {
		return p.layoutAxisSliders(gtx, compact, gap, func(gtx gl.Context, ax ModelAxis) gl.Dimensions {
			sc := m.Scores[ax]
			sl := p.md.slider("s:" + m.ID + ":" + string(ax))
			d, next, changed := sl.layout(p, gtx, sliderSpec{
				label:   AxisLabel(ax),
				min:     1,
				max:     10,
				step:    0.5,
				value:   sc.Value,
				base:    sc.Default,
				noBoard: sc.NoBoard,
				isScore: true,
			})
			if changed {
				p.emitModelsEdits(mv, mv.SetScore(m.ID, ax, next))
			}
			return d
		})
	}

	// Main body (dimmed when the model's provider is skipped).
	y := 0
	var dimOp paint.OpacityStack
	if !use {
		dimOp = paint.PushOpacity(gtx.Ops, 0.5)
	}
	if compact {
		d1 := nameCol(gtx)
		y += d1.Size.Y + gtx.Dp(10)
		o := op.Offset(image.Pt(0, y)).Push(gtx.Ops)
		d2 := slidersGrid(gtx)
		o.Pop()
		y += d2.Size.Y
	} else {
		ng := gtx
		ng.Constraints = gl.Constraints{Min: image.Pt(nameW, 0), Max: image.Pt(nameW, gtx.Constraints.Max.Y)}
		d1 := nameCol(ng)
		sw := max(0, w-nameW-gap)
		sg := gtx
		sg.Constraints = gl.Constraints{Min: image.Pt(sw, 0), Max: image.Pt(sw, gtx.Constraints.Max.Y)}
		o := op.Offset(image.Pt(nameW+gap, 0)).Push(gtx.Ops)
		d2 := slidersGrid(sg)
		o.Pop()
		y = max(d1.Size.Y, d2.Size.Y)
	}
	if !use {
		dimOp.Pop()
	}

	// Sources disclosure toggle + expanded 4-column board list.
	y += gtx.Dp(8)
	if p.md.sourcesOpen == nil {
		p.md.sourcesOpen = map[string]bool{}
	}
	discBtn := p.btn("models:src:" + m.ID)
	for discBtn.Clicked(gtx) {
		p.md.sourcesOpen[m.ID] = !p.md.sourcesOpen[m.ID]
	}
	open := p.md.sourcesOpen[m.ID]
	boardWord := "boards"
	if nBoards == 1 {
		boardWord = "board"
	}
	so := op.Offset(image.Pt(0, y)).Push(gtx.Ops)
	dg := gtx
	dg.Constraints.Min = image.Point{}
	sd := kit.Clickable(dg, discBtn, func(gtx gl.Context) gl.Dimensions {
		fg := th.Muted
		if discBtn.Hovered() {
			fg = th.Fg
		}
		glyph := rightChevronGlyph
		if open {
			glyph = chevronGlyph
		}
		d := hstack(gtx, 5,
			func(gtx gl.Context) gl.Dimensions { return icon(gtx, fg, gtx.Dp(12), glyph) },
			func(gtx gl.Context) gl.Dimensions {
				return p.text(gtx, th.UIFont, th.Sp(theme.Small), fg, fmt.Sprintf("Sources, %d %s", nBoards, boardWord))
			},
		)
		if gtx.Focused(discBtn) {
			kit.FocusRing(gtx, th, image.Rectangle{Max: d.Size}, gtx.Dp(4))
		}
		return d
	})
	so.Pop()
	y += sd.Size.Y

	if open {
		y += gtx.Dp(8)
		indent := nameW + gap
		srcW := max(0, w-indent)
		if compact {
			indent, srcW = 0, w
		}
		bo := op.Offset(image.Pt(indent, y)).Push(gtx.Ops)
		bg := gtx
		bg.Constraints = gl.Constraints{Min: image.Pt(srcW, 0), Max: image.Pt(srcW, gtx.Constraints.Max.Y)}
		bd := p.layoutAxisSliders(bg, compact, gap, func(gtx gl.Context, ax ModelAxis) gl.Dimensions {
			srcs := m.Scores[ax].Sources
			body := "no board yet, so 5"
			if len(srcs) > 0 {
				body = strings.Join(srcs, ", ")
			}
			return gl.Flex{Axis: gl.Vertical}.Layout(gtx,
				gl.Rigid(func(gtx gl.Context) gl.Dimensions {
					return p.text(gtx, weight(th.UIFont, font.Medium), th.Sp(theme.Small), theme.Mix(th.Muted, th.Fg, 0.65), AxisLabel(ax))
				}),
				gl.Rigid(gl.Spacer{Height: 2}.Layout),
				gl.Rigid(func(gtx gl.Context) gl.Dimensions {
					return p.para(gtx, th.UIFont, th.Sp(theme.Small), th.Muted, body)
				}),
			)
		})
		bo.Pop()
		y += bd.Size.Y
	}

	return gl.Dimensions{Size: image.Pt(w, y)}
}

// layoutAxisSliders lays out the 4 axes in 4 columns (or 2x2 when compact).
func (p *Page) layoutAxisSliders(gtx gl.Context, compact bool, gap int, draw func(gl.Context, ModelAxis) gl.Dimensions) gl.Dimensions {
	w := gtx.Constraints.Max.X
	cols := 4
	if compact {
		cols = 2
	}
	cw := max(0, (w-gap*(cols-1))/cols)
	y, rowH := 0, 0
	for i, ax := range ModelAxes {
		if i > 0 && i%cols == 0 {
			y += rowH + gtx.Dp(12)
			rowH = 0
		}
		x := (i % cols) * (cw + gap)
		o := op.Offset(image.Pt(x, y)).Push(gtx.Ops)
		g := gtx
		g.Constraints = gl.Constraints{Min: image.Pt(cw, 0), Max: image.Pt(cw, gtx.Constraints.Max.Y)}
		d := draw(g, ax)
		o.Pop()
		rowH = max(rowH, d.Size.Y)
	}
	return gl.Dimensions{Size: image.Pt(w, y+rowH)}
}

func (p *Page) modelsChip(bg, fg color.NRGBA, label string) gl.Widget {
	return func(gtx gl.Context) gl.Dimensions {
		th := p.th
		return boxed(gtx, bg, bg, gtx.Dp(5), image.Pt(gtx.Dp(7), gtx.Dp(3)), func(gtx gl.Context) gl.Dimensions {
			return p.text(gtx, weight(th.UIFont, font.Medium), th.Sp(theme.Small), fg, label)
		})
	}
}

// agentWeightRow draws one agent's row in "What each agent ranks by".
func (p *Page) agentWeightRow(gtx gl.Context, mv *ModelsView, a *ModelAgent) gl.Dimensions {
	th := p.th
	w := gtx.Constraints.Max.X
	nameW := gtx.Dp(132)
	gap := gtx.Dp(12)
	compact := w < gtx.Dp(580)

	head := func(gtx gl.Context) gl.Dimensions {
		return p.agentNameLabel(gtx, parseHexColor(a.Color, th.Muted), a.Name, "effort "+a.Effort)
	}

	var right gl.Widget
	if a.Pinned != "" || a.Weights == nil {
		pinLabel := mv.modelLabel(a.Pinned)
		famName := "Claude"
		if pm := mv.findModel(a.Pinned); pm != nil {
			famName = strings.Split(mv.providerLabel(pm.Family), " ")[0]
		}
		msg := fmt.Sprintf("Pinned to %s and ranks nothing. With %s off it falls back to the best thinker you have.", pinLabel, famName)
		right = func(gtx gl.Context) gl.Dimensions {
			return p.para(gtx, th.UIFont, th.Sp(theme.Body), th.Muted, msg)
		}
	} else {
		right = func(gtx gl.Context) gl.Dimensions {
			return p.layoutAxisSliders(gtx, compact, gap, func(gtx gl.Context, ax ModelAxis) gl.Dimensions {
				sl := p.md.slider("w:" + a.Name + ":" + string(ax))
				d, next, changed := sl.layout(p, gtx, sliderSpec{
					label:   AxisLabel(ax),
					min:     0,
					max:     3,
					step:    1,
					value:   float64(a.Weights[ax]),
					base:    float64(a.DefaultWeights[ax]),
					isScore: false,
				})
				if changed {
					p.emitModelsEdits(mv, mv.SetWeight(a.Name, ax, int(math.Round(next))))
				}
				return d
			})
		}
	}

	if compact {
		d1 := head(gtx)
		y := d1.Size.Y + gtx.Dp(10)
		o := op.Offset(image.Pt(0, y)).Push(gtx.Ops)
		d2 := right(gtx)
		o.Pop()
		return gl.Dimensions{Size: image.Pt(w, y+d2.Size.Y)}
	}
	ng := gtx
	ng.Constraints = gl.Constraints{Min: image.Pt(nameW, 0), Max: image.Pt(nameW, gtx.Constraints.Max.Y)}
	m1 := op.Record(gtx.Ops)
	d1 := head(ng)
	c1 := m1.Stop()

	rw := max(0, w-nameW-gap)
	rg := gtx
	rg.Constraints = gl.Constraints{Min: image.Pt(rw, 0), Max: image.Pt(rw, gtx.Constraints.Max.Y)}
	m2 := op.Record(gtx.Ops)
	d2 := right(rg)
	c2 := m2.Stop()

	h := max(d1.Size.Y, d2.Size.Y)
	o1 := op.Offset(image.Pt(0, (h-d1.Size.Y)/2)).Push(gtx.Ops)
	c1.Add(gtx.Ops)
	o1.Pop()
	o2 := op.Offset(image.Pt(nameW+gap, (h-d2.Size.Y)/2)).Push(gtx.Ops)
	c2.Add(gtx.Ops)
	o2.Pop()
	return gl.Dimensions{Size: image.Pt(w, h)}
}

func (p *Page) agentSwatch(gtx gl.Context, swatch color.NRGBA, sz, rad int) gl.Dimensions {
	if theme.Contrast(swatch, p.th.SurfaceSecondary) < 1.6 {
		rrect(gtx, p.th.BorderStrong, image.Rect(0, 0, sz, sz), rad)
		rrect(gtx, swatch, image.Rect(1, 1, sz-1, sz-1), max(0, rad-1))
	} else {
		rrect(gtx, swatch, image.Rect(0, 0, sz, sz), rad)
	}
	return gl.Dimensions{Size: image.Pt(sz, sz)}
}

func (p *Page) agentNameLabel(gtx gl.Context, swatch color.NRGBA, name, sub string) gl.Dimensions {
	th := p.th
	gtx.Constraints.Min = image.Point{}
	return hstack(gtx, 9,
		func(gtx gl.Context) gl.Dimensions {
			return p.agentSwatch(gtx, swatch, gtx.Dp(10), gtx.Dp(3))
		},
		func(gtx gl.Context) gl.Dimensions {
			return gl.Flex{Axis: gl.Vertical}.Layout(gtx,
				gl.Rigid(func(gtx gl.Context) gl.Dimensions {
					return p.text(gtx, weight(th.UIFont, font.SemiBold), th.Sp(theme.Large), th.Fg, name)
				}),
				gl.Rigid(func(gtx gl.Context) gl.Dimensions {
					return p.text(gtx, th.UIFont, th.Sp(theme.Small), th.Muted, sub)
				}),
			)
		},
	)
}

// skillRowWidget draws one row in "Skills each agent loads": agent swatch +
// name, wrapped skill chips with remove buttons, and the "Add skill" combobox.
func (p *Page) skillRowWidget(gtx gl.Context, mv *ModelsView, rowID, label, note string, swatch color.NRGBA, have, rec []string) gl.Dimensions {
	th := p.th
	w := gtx.Constraints.Max.X
	nameW := gtx.Dp(142)
	comboW := gtx.Dp(188)
	gap := gtx.Dp(16)
	compact := w < gtx.Dp(600)

	head := func(gtx gl.Context) gl.Dimensions {
		return p.agentNameLabel(gtx, swatch, label, note)
	}

	chipsWidget := func(gtx gl.Context) gl.Dimensions {
		if len(have) == 0 {
			return p.text(gtx, th.UIFont, th.Sp(theme.Body), th.Muted, "No skills")
		}
		ws := make([]gl.Widget, 0, len(have))
		for _, sk := range have {
			sk := sk
			isRec := slices.Contains(rec, sk)
			_, installed := mv.FindInstalledSkill(sk)
			rmBtn := p.btn("models:skrm:" + rowID + ":" + sk)
			for rmBtn.Clicked(gtx) {
				p.md.closeSkillPop()
				p.md.skSuppress = rowID
				p.md.skFocus = rowID
				p.emitModelsEdits(mv, mv.RemoveSkill(rowID, sk))
			}
			ws = append(ws, func(gtx gl.Context) gl.Dimensions {
				ring := th.Border
				if isRec {
					ring = th.BorderStrong
				}
				return boxed(gtx, th.SurfaceElevated, ring, gtx.Dp(6), image.Pt(gtx.Dp(4), gtx.Dp(3)), func(gtx gl.Context) gl.Dimensions {
					var parts []gl.Widget
					parts = append(parts, func(gtx gl.Context) gl.Dimensions {
						return gl.Inset{Left: 5}.Layout(gtx, func(gtx gl.Context) gl.Dimensions {
							return p.text(gtx, th.UIFont, th.Sp(theme.Body), th.Fg, sk)
						})
					})
					if !installed {
						parts = append(parts, func(gtx gl.Context) gl.Dimensions {
							return p.text(gtx, th.UIFont, th.Sp(theme.Small), th.Muted, "not installed")
						})
					}
					parts = append(parts, func(gtx gl.Context) gl.Dimensions {
						return kit.Clickable(gtx, rmBtn, func(gtx gl.Context) gl.Dimensions {
							sz := gtx.Dp(20)
							fg := th.Muted
							if rmBtn.Hovered() {
								rrect(gtx, th.HoverElevated, image.Rect(0, 0, sz, sz), gtx.Dp(4))
								fg = th.Fg
							}
							if gtx.Focused(rmBtn) {
								kit.FocusRing(gtx, th, image.Rect(0, 0, sz, sz), gtx.Dp(4))
							}
							is := gtx.Dp(11)
							o := op.Offset(image.Pt((sz-is)/2, (sz-is)/2)).Push(gtx.Ops)
							icon(gtx, fg, is, crossGlyph)
							o.Pop()
							return gl.Dimensions{Size: image.Pt(sz, sz)}
						})
					})
					return hstack(gtx, 4, parts...)
				})
			})
		}
		return flowWrap(gtx, gtx.Dp(6), gtx.Dp(6), ws...)
	}

	comboWidget := func(gtx gl.Context) gl.Dimensions {
		return p.skillCombo(gtx, mv, rowID)
	}

	if compact {
		d1 := head(gtx)
		y := d1.Size.Y + gtx.Dp(8)
		o := op.Offset(image.Pt(0, y)).Push(gtx.Ops)
		d2 := chipsWidget(gtx)
		o.Pop()
		y += d2.Size.Y + gtx.Dp(8)
		cg := gtx
		cg.Constraints = gl.Constraints{Min: image.Pt(min(w, gtx.Dp(240)), 0), Max: image.Pt(min(w, gtx.Dp(240)), gtx.Constraints.Max.Y)}
		o = op.Offset(image.Pt(0, y)).Push(gtx.Ops)
		d3 := comboWidget(cg)
		o.Pop()
		return gl.Dimensions{Size: image.Pt(w, y+d3.Size.Y)}
	}

	chipsW := max(0, w-nameW-comboW-2*gap)
	m1 := op.Record(gtx.Ops)
	ng := gtx
	ng.Constraints = gl.Constraints{Min: image.Pt(nameW, 0), Max: image.Pt(nameW, gtx.Constraints.Max.Y)}
	d1 := head(ng)
	c1 := m1.Stop()

	m2 := op.Record(gtx.Ops)
	lg := gtx
	lg.Constraints = gl.Constraints{Min: image.Pt(chipsW, 0), Max: image.Pt(chipsW, gtx.Constraints.Max.Y)}
	d2 := chipsWidget(lg)
	c2 := m2.Stop()

	m3 := op.Record(gtx.Ops)
	cg := gtx
	cg.Constraints = gl.Constraints{Min: image.Pt(comboW, 0), Max: image.Pt(comboW, gtx.Constraints.Max.Y)}
	d3 := comboWidget(cg)
	c3 := m3.Stop()

	h := max(d1.Size.Y, max(d2.Size.Y, d3.Size.Y))
	o1 := op.Offset(image.Pt(0, (h-d1.Size.Y)/2)).Push(gtx.Ops)
	c1.Add(gtx.Ops)
	o1.Pop()
	o2 := op.Offset(image.Pt(nameW+gap, (h-d2.Size.Y)/2)).Push(gtx.Ops)
	c2.Add(gtx.Ops)
	o2.Pop()
	o3 := op.Offset(image.Pt(w-comboW, (h-d3.Size.Y)/2)).Push(gtx.Ops)
	c3.Add(gtx.Ops)
	o3.Pop()
	return gl.Dimensions{Size: image.Pt(w, h)}
}

func (p *Page) skillCombo(gtx gl.Context, mv *ModelsView, rowID string) gl.Dimensions {
	ed := p.md.skillEditor(rowID)
	ed.SingleLine, ed.Submit = true, true

	// Poll click on the input to open the popover even when already focused.
	hitTag := p.md.skillHitTag(rowID)
	clicked := false
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: hitTag, Kinds: pointer.Press})
		if !ok {
			break
		}
		if _, ok := ev.(pointer.Event); ok {
			clicked = true
		}
	}

	// Process editor events (change/submit).
	submitted := false
	for {
		ev, ok := ed.Update(gtx)
		if !ok {
			break
		}
		if _, ok := ev.(widget.SubmitEvent); ok {
			submitted = true
		}
	}
	curText := ed.Text()
	changed := curText != p.md.skillPrev[rowID]
	p.md.setSkillPrev(rowID, curText)

	if p.md.skillHadFoc == nil {
		p.md.skillHadFoc = map[string]bool{}
	}
	focused := gtx.Focused(ed)
	wasFocused := p.md.skillHadFoc[rowID]
	p.md.skillHadFoc[rowID] = focused

	openNow := func() {
		p.md.skillPop = rowID
		p.md.skillAct = 0
		p.md.skillList.Position = gl.Position{}
		p.md.skillScroll = p.md.mainList.Position
		p.md.skOpenedNow = true
	}

	if clicked {
		p.md.skSuppress = ""
		if p.md.skillPop != rowID {
			openNow()
		}
	} else if focused && !wasFocused {
		if p.md.skSuppress == rowID {
			p.md.skSuppress = ""
		} else {
			openNow()
		}
	} else if changed {
		p.md.skSuppress = ""
		if p.md.skillPop != rowID {
			openNow()
		} else {
			p.md.skillAct = 0
			p.md.skillList.Position = gl.Position{}
		}
	}

	if submitted && p.md.skillPop == rowID {
		hits := mv.SearchSkills(rowID, ed.Text())
		if len(hits) > 0 && p.md.skillAct >= 0 && p.md.skillAct < len(hits) {
			p.pickSkill(mv, rowID, hits[p.md.skillAct].Name)
		}
	}

	d := p.field(gtx, ed, "Add skill", true)
	if p.md.skillPop == rowID {
		p.md.skillAnchorS = d.Size
	}
	// Register anchor transform + pass-through click observer on the input rect.
	area := clip.Rect{Max: d.Size}.Push(gtx.Ops)
	pass := pointer.PassOp{}.Push(gtx.Ops)
	event.Op(gtx.Ops, p.md.skillAnchor(rowID))
	event.Op(gtx.Ops, hitTag)
	pass.Pop()
	area.Pop()
	return d
}

func (p *Page) pickSkill(mv *ModelsView, rowID, name string) {
	ed := p.md.skillEditor(rowID)
	ed.SetText("")
	p.md.setSkillPrev(rowID, "")
	p.md.closeSkillPop()
	p.md.skSuppress = rowID
	p.md.skFocus = rowID
	p.emitModelsEdits(mv, mv.AddSkill(rowID, name))
}

// handleSkillComboKeys polls Up/Down/Return/Enter while the skill combobox
// popover is open, ahead of the editor's own event drain.
func (p *Page) handleSkillComboKeys(gtx gl.Context, mv *ModelsView) {
	rowID := p.md.skillPop
	if rowID == "" {
		return
	}
	ed := p.md.skillEditor(rowID)
	hits := mv.SearchSkills(rowID, ed.Text())
	for {
		ev, ok := gtx.Event(
			key.Filter{Focus: ed, Name: key.NameUpArrow},
			key.Filter{Focus: ed, Name: key.NameDownArrow},
			key.Filter{Focus: ed, Name: key.NameReturn},
			key.Filter{Focus: ed, Name: key.NameEnter},
		)
		if !ok {
			break
		}
		e, ok := ev.(key.Event)
		if !ok || e.State != key.Press {
			continue
		}
		switch e.Name {
		case key.NameUpArrow:
			if len(hits) > 0 {
				p.md.skillAct = (p.md.skillAct + len(hits) - 1) % len(hits)
				p.ensureSkillVisible(p.md.skillAct)
			}
		case key.NameDownArrow:
			if len(hits) > 0 {
				p.md.skillAct = (p.md.skillAct + 1) % len(hits)
				p.ensureSkillVisible(p.md.skillAct)
			}
		case key.NameReturn, key.NameEnter:
			if len(hits) > 0 && p.md.skillAct >= 0 && p.md.skillAct < len(hits) {
				p.pickSkill(mv, rowID, hits[p.md.skillAct].Name)
				return
			}
		}
	}
}

func (p *Page) ensureSkillVisible(idx int) {
	pos := p.md.skillList.Position
	if pos.Count == 0 || idx < pos.First || idx >= pos.First+pos.Count {
		p.md.skillList.ScrollTo(idx)
	}
}

func (p *Page) drawSkillPopover(gtx gl.Context, mv *ModelsView, size image.Point) {
	th := p.th
	rowID := p.md.skillPop
	ed := p.md.skillEditor(rowID)
	q := strings.TrimSpace(ed.Text())
	hits := mv.SearchSkills(rowID, q)
	if len(hits) == 0 {
		p.md.skillAct = 0
	} else if p.md.skillAct >= len(hits) {
		p.md.skillAct = len(hits) - 1
	}

	// Poll clicks on backdrop, input anchor, panel, and option rows.
	backdropPressed, anchorPressed, panelPressed := false, false, false
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: &p.md.skBackdrop, Kinds: pointer.Press})
		if !ok {
			break
		}
		if _, ok := ev.(pointer.Event); ok {
			backdropPressed = true
		}
	}
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: &p.md.skAnchorHit, Kinds: pointer.Press})
		if !ok {
			break
		}
		if _, ok := ev.(pointer.Event); ok {
			anchorPressed = true
		}
	}
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: &p.md.skPanel, Kinds: pointer.Press})
		if !ok {
			break
		}
		if _, ok := ev.(pointer.Event); ok {
			panelPressed = true
		}
	}
	for i, sk := range hits {
		btn := p.btn("models:skopt:" + sk.Name)
		for btn.Clicked(gtx) {
			p.pickSkill(mv, rowID, sk.Name)
			return
		}
		if btn.Hovered() {
			p.md.skillAct = i
		}
	}
	if backdropPressed && !anchorPressed && !panelPressed && !p.md.skOpenedNow {
		p.md.closeSkillPop()
		return
	}

	// Locate the input box relative to modelsContent.
	pageT, ok1 := gtx.Source.Transform(&p.md.pageTag)
	trigT, ok2 := gtx.Source.Transform(p.md.skillAnchor(rowID))
	var anchor image.Rectangle
	if ok1 && ok2 {
		origin := pageT.Invert().Transform(trigT.Transform(f32.Point{})).Round()
		sz := p.md.skillAnchorS
		if sz.X == 0 {
			sz = image.Pt(gtx.Dp(188), gtx.Dp(32))
		}
		anchor = image.Rectangle{Min: origin, Max: origin.Add(sz)}
	} else {
		// Wait one frame for transforms to populate; keep a fallback anchor for single-frame tests.
		gtx.Execute(op.InvalidateCmd{})
		anchor = image.Rect(max(0, size.X-gtx.Dp(220)), gtx.Dp(120), max(gtx.Dp(188), size.X-gtx.Dp(32)), gtx.Dp(152))
	}

	pad := gtx.Dp(4)
	rowH := gtx.Dp(46)
	popW := min(gtx.Dp(380), max(gtx.Dp(220), size.X-2*gtx.Dp(12)))
	listH := gtx.Dp(38)
	if len(hits) > 0 {
		listH = min(gtx.Dp(332), len(hits)*rowH)
	}
	popSz := image.Pt(popW, listH+2*pad)
	at := kit.Place(anchor, popSz, image.Rectangle{Max: size}, kit.BelowEnd, gtx.Dp(6), gtx.Dp(8))

	m := op.Record(gtx.Ops)
	// Backdrop closes the popover on outside click while letting the click pass through.
	bg := clip.Rect{Min: image.Pt(-1<<14, -1<<14), Max: image.Pt(1<<14, 1<<14)}.Push(gtx.Ops)
	pass := pointer.PassOp{}.Push(gtx.Ops)
	event.Op(gtx.Ops, &p.md.skBackdrop)
	pass.Pop()
	bg.Pop()

	// Clicking the input box keeps the popover open and still reaches the editor.
	ar := clip.Rect(anchor).Push(gtx.Ops)
	apass := pointer.PassOp{}.Push(gtx.Ops)
	event.Op(gtx.Ops, &p.md.skAnchorHit)
	apass.Pop()
	ar.Pop()

	// Floating popover panel.
	po := op.Offset(at).Push(gtx.Ops)
	panel := image.Rectangle{Max: popSz}
	kit.Surface(gtx, panel, gtx.Dp(theme.RadiusPopover), kit.Floating, th.BorderStrong, th.SurfaceElevated)
	pa := clip.Rect(panel).Push(gtx.Ops)
	event.Op(gtx.Ops, &p.md.skPanel)
	pa.Pop()

	in := image.Rect(pad, pad, popSz.X-pad, popSz.Y-pad)
	io := op.Offset(in.Min).Push(gtx.Ops)
	icl := clip.Rect{Max: in.Size()}.Push(gtx.Ops)
	if len(hits) == 0 {
		lg := gtx
		lg.Constraints = gl.Exact(in.Size())
		gl.W.Layout(lg, func(gtx gl.Context) gl.Dimensions {
			return gl.Inset{Left: 10, Right: 10}.Layout(gtx, func(gtx gl.Context) gl.Dimensions {
				return p.text(gtx, th.UIFont, th.Sp(theme.Body), th.Muted, fmt.Sprintf("No installed skill matches %q.", q))
			})
		})
	} else {
		p.md.skillList.Axis = gl.Vertical
		lg := gtx
		lg.Constraints = gl.Exact(in.Size())
		descQ := ""
		if len(q) > 1 {
			descQ = q
		}
		p.md.skillList.Layout(lg, len(hits), func(gtx gl.Context, i int) gl.Dimensions {
			sk := hits[i]
			btn := p.btn("models:skopt:" + sk.Name)
			g := gtx
			g.Constraints = gl.Exact(image.Pt(in.Dx(), rowH))
			return kit.Clickable(g, btn, func(gtx gl.Context) gl.Dimensions {
				sz := g.Constraints.Max
				if i == p.md.skillAct {
					rrect(gtx, th.HoverElevated, image.Rectangle{Max: sz}, gtx.Dp(5))
				}
				ix := gtx.Dp(10)
				innerW := max(0, sz.X-2*ix)
				// Line 1: skill name (left, match highlighted) + source (right, muted).
				sm := op.Record(gtx.Ops)
				sd := p.text(gtx, th.UIFont, th.Sp(theme.Small), th.Muted, sk.Source)
				sc := sm.Stop()

				ng := gtx
				ng.Constraints = gl.Constraints{Max: image.Pt(max(0, innerW-sd.Size.X-gtx.Dp(10)), rowH)}
				nm := op.Record(gtx.Ops)
				nd := p.highlightText(ng, weight(th.UIFont, font.Medium), th.Sp(theme.Body), th.Fg, th.Primary, sk.Name, q)
				nc := nm.Stop()

				// Line 2: truncated description with match highlight.
				dg := gtx
				dg.Constraints = gl.Constraints{Max: image.Pt(innerW, rowH)}
				dm := op.Record(gtx.Ops)
				dd := p.highlightText(dg, th.UIFont, th.Sp(theme.Small), theme.Mix(th.Muted, th.Fg, 0.65), th.Primary, sk.Desc, descQ)
				dc := dm.Stop()

				totalH := nd.Size.Y + gtx.Dp(2) + dd.Size.Y
				y0 := max(0, (sz.Y-totalH)/2)
				o := op.Offset(image.Pt(ix, y0)).Push(gtx.Ops)
				nc.Add(gtx.Ops)
				o.Pop()
				o = op.Offset(image.Pt(sz.X-ix-sd.Size.X, y0+(nd.Size.Y-sd.Size.Y)/2)).Push(gtx.Ops)
				sc.Add(gtx.Ops)
				o.Pop()
				o = op.Offset(image.Pt(ix, y0+nd.Size.Y+gtx.Dp(2))).Push(gtx.Ops)
				dc.Add(gtx.Ops)
				o.Pop()
				return gl.Dimensions{Size: sz}
			})
		})
	}
	icl.Pop()
	io.Pop()
	po.Pop()
	op.Defer(gtx.Ops, m.Stop())
}

// highlightText draws a single line of text with the first case-insensitive
// match of query drawn in hiCol.
func (p *Page) highlightText(gtx gl.Context, f font.Font, size unit.Sp, baseCol, hiCol color.NRGBA, s, query string) gl.Dimensions {
	if query == "" {
		return p.text(gtx, f, size, baseCol, s)
	}
	ls, lq := strings.ToLower(s), strings.ToLower(query)
	idx := strings.Index(ls, lq)
	if idx < 0 || len(ls) != len(s) {
		return p.text(gtx, f, size, baseCol, s)
	}
	end := idx + len(lq)
	if end > len(s) {
		return p.text(gtx, f, size, baseCol, s)
	}
	parts := []struct {
		s   string
		col color.NRGBA
	}{
		{s[:idx], baseCol},
		{s[idx:end], hiCol},
		{s[end:], baseCol},
	}
	maxW := gtx.Constraints.Max.X
	x, h := 0, 0
	for _, pt := range parts {
		if pt.s == "" || x >= maxW {
			continue
		}
		g := gtx
		g.Constraints = gl.Constraints{Max: image.Pt(max(0, maxW-x), gtx.Constraints.Max.Y)}
		o := op.Offset(image.Pt(x, 0)).Push(gtx.Ops)
		d := widget.Label{MaxLines: 1, WrapPolicy: text.WrapGraphemes}.Layout(g, p.th.Shaper, f, size, pt.s, colorOp(g, pt.col))
		o.Pop()
		x += d.Size.X
		h = max(h, d.Size.Y)
	}
	return gl.Dimensions{Size: image.Pt(min(x, maxW), h)}
}

// handleCastKeys moves the selected agent in "Auto cast now" with Up/Down.
func (p *Page) handleCastKeys(gtx gl.Context, mv *ModelsView) {
	if len(mv.Agents) == 0 {
		return
	}
	for {
		ev, ok := gtx.Event(
			key.FocusFilter{Target: &p.md.castKeysTag},
			key.Filter{Focus: &p.md.castKeysTag, Name: key.NameUpArrow},
			key.Filter{Focus: &p.md.castKeysTag, Name: key.NameDownArrow},
		)
		if !ok {
			break
		}
		e, ok := ev.(key.Event)
		if !ok || e.State != key.Press {
			continue
		}
		cur := 0
		for i, a := range mv.Agents {
			if a.Name == p.md.selAgent {
				cur = i
				break
			}
		}
		switch e.Name {
		case key.NameUpArrow:
			if cur > 0 {
				p.md.selAgent = mv.Agents[cur-1].Name
			}
		case key.NameDownArrow:
			if cur+1 < len(mv.Agents) {
				p.md.selAgent = mv.Agents[cur+1].Name
			}
		}
	}
}

func (p *Page) autoCastCard(gtx gl.Context, mv *ModelsView) gl.Dimensions {
	th := p.th
	return p.modelsCardRow(gtx, true, true, 16, 12, func(gtx gl.Context) gl.Dimensions {
		w := gtx.Constraints.Max.X
		var kids []gl.FlexChild
		kids = append(kids,
			gl.Rigid(func(gtx gl.Context) gl.Dimensions {
				return p.text(gtx, weight(th.UIFont, font.SemiBold), th.Sp(theme.Large), th.Fg, "Auto cast now")
			}),
			gl.Rigid(gl.Spacer{Height: 2}.Layout),
			gl.Rigid(func(gtx gl.Context) gl.Dimensions {
				return p.para(gtx, th.UIFont, th.Sp(theme.Small), th.Muted, "Who auto starts for each agent with these numbers. Pick one to see why.")
			}),
			gl.Rigid(gl.Spacer{Height: 10}.Layout),
		)
		for i := range mv.Agents {
			a := &mv.Agents[i]
			cast := mv.Cast[a.Name]
			btn := p.btn("models:cast:" + a.Name)
			for btn.Clicked(gtx) {
				p.md.selAgent = a.Name
				gtx.Execute(key.FocusCmd{Tag: &p.md.castKeysTag})
			}
			selected := a.Name == p.md.selAgent
			kids = append(kids, gl.Rigid(func(gtx gl.Context) gl.Dimensions {
				return kit.Clickable(gtx, btn, func(gtx gl.Context) gl.Dimensions {
					note := castRowNote(mv, a, cast)
					showDiff := a.Pinned == "" && cast.Model != "" && cast.DefaultModel != "" && cast.Model != cast.DefaultModel
					padX, padY := gtx.Dp(8), gtx.Dp(4)
					m := op.Record(gtx.Ops)
					iw := max(0, w-2*padX)
					// Top line: swatch + agent name + note (left), pick + effort (right).
					rm := op.Record(gtx.Ops)
					rg := gtx
					rg.Constraints = gl.Constraints{Max: image.Pt(iw, gtx.Constraints.Max.Y)}
					var rightD gl.Dimensions
					if cast.Model != "" {
						rightD = hstack(rg, 4,
							func(gtx gl.Context) gl.Dimensions {
								return p.text(gtx, weight(th.UIFont, font.Medium), th.Sp(theme.Body), th.Fg, mv.modelShort(cast.Model))
							},
							func(gtx gl.Context) gl.Dimensions {
								return p.text(gtx, th.UIFont, th.Sp(theme.Body), th.Muted, cast.Effort)
							},
						)
					} else {
						rightD = p.text(rg, th.UIFont, th.Sp(theme.Body), th.Muted, "no provider on")
					}
					rc := rm.Stop()

					lm := op.Record(gtx.Ops)
					lg := gtx
					lg.Constraints = gl.Constraints{Max: image.Pt(max(0, iw-rightD.Size.X-gtx.Dp(8)), gtx.Constraints.Max.Y)}
					var leftParts []gl.Widget
					leftParts = append(leftParts,
						func(gtx gl.Context) gl.Dimensions {
							return p.agentSwatch(gtx, parseHexColor(a.Color, th.Muted), gtx.Dp(8), gtx.Dp(2))
						},
						func(gtx gl.Context) gl.Dimensions {
							return p.text(gtx, th.UIFont, th.Sp(theme.Body), th.Fg, a.Name)
						},
					)
					if note != "" {
						leftParts = append(leftParts, func(gtx gl.Context) gl.Dimensions {
							return p.text(gtx, th.UIFont, th.Sp(theme.Small), th.Muted, note)
						})
					}
					leftD := hstack(lg, 6, leftParts...)
					lc := lm.Stop()

					topH := max(leftD.Size.Y, rightD.Size.Y)
					lo := op.Offset(image.Pt(0, (topH-leftD.Size.Y)/2)).Push(gtx.Ops)
					lc.Add(gtx.Ops)
					lo.Pop()
					ro := op.Offset(image.Pt(max(0, iw-rightD.Size.X), (topH-rightD.Size.Y)/2)).Push(gtx.Ops)
					rc.Add(gtx.Ops)
					ro.Pop()

					rowH := topH
					if showDiff {
						rowH += gtx.Dp(2)
						indent := gtx.Dp(14)
						dg := gtx
						dg.Constraints = gl.Constraints{Max: image.Pt(max(0, iw-indent), gtx.Constraints.Max.Y)}
						do := op.Offset(image.Pt(indent, rowH)).Push(gtx.Ops)
						diffLine := fmt.Sprintf("Boards alone: %s, now %s against %s.", mv.modelShort(cast.DefaultModel), fmtScore(cast.DefaultTotal), fmtScore(cast.PickTotal))
						dd := p.para(dg, th.UIFont, th.Sp(theme.Small), th.Readable(th.Yellow, th.SurfaceSecondary), diffLine)
						do.Pop()
						rowH += dd.Size.Y
					}
					call := m.Stop()

					sz := image.Pt(w, rowH+2*padY)
					if selected {
						rrect(gtx, th.SelectedBg, image.Rectangle{Max: sz}, gtx.Dp(6))
					} else if btn.Hovered() {
						rrect(gtx, theme.Mix(th.SurfaceSecondary, th.Fg, 0.06), image.Rectangle{Max: sz}, gtx.Dp(6))
					}
					if gtx.Focused(btn) {
						kit.FocusRing(gtx, th, image.Rectangle{Max: sz}, gtx.Dp(6))
					}
					co := op.Offset(image.Pt(padX, padY)).Push(gtx.Ops)
					call.Add(gtx.Ops)
					co.Pop()
					return gl.Dimensions{Size: sz}
				})
			}))
		}
		d := gl.Flex{Axis: gl.Vertical}.Layout(gtx, kids...)
		area := clip.Rect{Max: d.Size}.Push(gtx.Ops)
		pass := pointer.PassOp{}.Push(gtx.Ops)
		event.Op(gtx.Ops, &p.md.castKeysTag)
		pass.Pop()
		area.Pop()
		return d
	})
}

func castRowNote(mv *ModelsView, a *ModelAgent, c CastEntry) string {
	switch c.Reason {
	case "pinned":
		return "pinned"
	case "pin-fallback", "fallback":
		short := strings.Split(mv.modelShort(a.Pinned), " ")[0]
		if short == "" {
			short = a.Pinned
		}
		return short + " off"
	case "other-family", "family":
		if c.Author != "" {
			return "checks " + mv.modelShort(c.Author)
		}
		return "other family"
	case "same-family", "same":
		return "fresh session"
	case "cast":
		return "cast"
	}
	return ""
}

func (p *Page) whyCard(gtx gl.Context, mv *ModelsView) gl.Dimensions {
	th := p.th
	a := mv.findAgent(p.md.selAgent)
	if a == nil && len(mv.Agents) > 0 {
		a = &mv.Agents[0]
	}
	if a == nil {
		return gl.Dimensions{}
	}
	cast := mv.Cast[a.Name]

	return p.modelsCardRow(gtx, true, true, 16, 12, func(gtx gl.Context) gl.Dimensions {
		w := gtx.Constraints.Max.X
		var kids []gl.FlexChild

		// Pinned agent (e.g. orchestrator).
		if a.Pinned != "" || a.Weights == nil {
			pinLabel := mv.modelLabel(a.Pinned)
			famLabel := "its provider"
			if pm := mv.findModel(a.Pinned); pm != nil {
				famLabel = mv.providerLabel(pm.Family)
			}
			var desc string
			if cast.Reason == "pin-fallback" || cast.Reason == "fallback" || cast.Model == "" {
				if cast.Model != "" {
					desc = fmt.Sprintf("Pinned to %s, but %s is off, so it takes the best thinker you have: %s. It plans and decides; workers do the rest.", pinLabel, famLabel, mv.modelShort(cast.Model))
				} else {
					desc = fmt.Sprintf("Pinned to %s, and no provider with a thinker is on. It plans and decides; workers do the rest.", pinLabel)
				}
			} else {
				desc = fmt.Sprintf("Pinned to %s, so no ranking runs. It plans and decides; workers do the rest.", pinLabel)
			}
			kids = append(kids,
				gl.Rigid(func(gtx gl.Context) gl.Dimensions {
					return p.text(gtx, weight(th.UIFont, font.SemiBold), th.Sp(theme.Large), th.Fg, "Why "+a.Name)
				}),
				gl.Rigid(gl.Spacer{Height: 4}.Layout),
				gl.Rigid(func(gtx gl.Context) gl.Dimensions {
					return p.para(gtx, th.UIFont, th.Sp(theme.Small), th.Muted, desc)
				}),
			)
			return gl.Flex{Axis: gl.Vertical}.Layout(gtx, kids...)
		}

		// Ranked agent.
		title := "Why " + a.Name
		if a.OtherFamily && cast.Author != "" {
			title += ", checking " + mv.modelShort(cast.Author) + "'s work"
		}
		kids = append(kids,
			gl.Rigid(func(gtx gl.Context) gl.Dimensions {
				return p.para(gtx, weight(th.UIFont, font.SemiBold), th.Sp(theme.Large), th.Fg, title)
			}),
			gl.Rigid(gl.Spacer{Height: 2}.Layout),
			gl.Rigid(func(gtx gl.Context) gl.Dimensions {
				return p.para(gtx, th.UIFont, th.Sp(theme.Small), th.Muted, "Score times weight per axis, top four. Bars share one scale.")
			}),
			gl.Rigid(gl.Spacer{Height: 8}.Layout),
		)

		var eligible, excluded []CastRanked
		for _, r := range cast.Ranked {
			if r.Out == "" {
				eligible = append(eligible, r)
			} else {
				excluded = append(excluded, r)
			}
		}
		top := eligible
		if len(top) > 4 {
			top = top[:4]
		}
		maxTot := 1.0
		for _, r := range top {
			if r.Total > maxTot {
				maxTot = r.Total
			}
		}

		nameW, totW, barGap := gtx.Dp(76), gtx.Dp(36), gtx.Dp(8)
		barMaxW := max(0, w-nameW-totW-2*barGap)
		barH := gtx.Dp(12)
		segGap := gtx.Dp(2)
		fg2 := theme.Mix(th.Muted, th.Fg, 0.72)

		for i, cand := range top {
			cand := cand
			isWin := i == 0
			kids = append(kids, gl.Rigid(func(gtx gl.Context) gl.Dimensions {
				return gl.Inset{Top: 3, Bottom: 3}.Layout(gtx, func(gtx gl.Context) gl.Dimensions {
					nc := fg2
					if isWin {
						nc = th.Fg
					}
					ng := gtx
					ng.Constraints = gl.Constraints{Max: image.Pt(nameW, gtx.Constraints.Max.Y)}
					nm := op.Record(gtx.Ops)
					nd := p.text(ng, weight(th.UIFont, font.Medium), th.Sp(theme.Small), nc, mv.modelShort(cand.Model))
					ncall := nm.Stop()

					tm := op.Record(gtx.Ops)
					td := p.text(gtx, th.MonoFont, th.Sp(theme.Small), fg2, fmtScore(cand.Total))
					tcall := tm.Stop()

					rowH := max(barH, max(nd.Size.Y, td.Size.Y))
					no := op.Offset(image.Pt(0, (rowH-nd.Size.Y)/2)).Push(gtx.Ops)
					ncall.Add(gtx.Ops)
					no.Pop()

					// Stacked segments.
					barW := int(math.Round(float64(barMaxW) * cand.Total / maxTot))
					var active []ModelAxis
					for _, ax := range ModelAxes {
						if cand.Parts[ax] > 0 {
							active = append(active, ax)
						}
					}
					if barW > 0 && len(active) > 0 {
						avail := max(0, barW-segGap*(len(active)-1))
						sx := nameW + barGap
						by := (rowH - barH) / 2
						used := 0
						for si, ax := range active {
							var sw int
							if si == len(active)-1 {
								sw = max(1, avail-used)
							} else {
								sw = max(1, int(math.Round(float64(avail)*cand.Parts[ax]/cand.Total)))
								used += sw
							}
							rL, rR := gtx.Dp(2), gtx.Dp(2)
							if si == len(active)-1 {
								rR = gtx.Dp(4)
							}
							paint.FillShape(gtx.Ops, axisColor(ax), clip.RRect{
								Rect: image.Rect(sx, by, sx+sw, by+barH),
								NW:   rL, SW: rL, NE: rR, SE: rR,
							}.Op(gtx.Ops))
							sx += sw + segGap
						}
					}

					to := op.Offset(image.Pt(max(0, w-td.Size.X), (rowH-td.Size.Y)/2)).Push(gtx.Ops)
					tcall.Add(gtx.Ops)
					to.Pop()
					return gl.Dimensions{Size: image.Pt(w, rowH)}
				})
			}))
		}

		// Axis legend.
		var legItems []gl.Widget
		for _, ax := range ModelAxes {
			wt := a.Weights[ax]
			if wt <= 0 {
				continue
			}
			ax, wt := ax, wt
			legItems = append(legItems, func(gtx gl.Context) gl.Dimensions {
				return hstack(gtx, 5,
					func(gtx gl.Context) gl.Dimensions {
						s := gtx.Dp(9)
						rrect(gtx, axisColor(ax), image.Rect(0, 0, s, s), gtx.Dp(2))
						return gl.Dimensions{Size: image.Pt(s, s)}
					},
					func(gtx gl.Context) gl.Dimensions {
						return p.text(gtx, th.UIFont, th.Sp(theme.Small), th.Muted, fmt.Sprintf("%s \u00d7%d", AxisLabel(ax), wt))
					},
				)
			})
		}
		if len(legItems) > 0 {
			kids = append(kids, gl.Rigid(gl.Spacer{Height: 6}.Layout), gl.Rigid(func(gtx gl.Context) gl.Dimensions {
				return flowWrap(gtx, gtx.Dp(12), gtx.Dp(4), legItems...)
			}))
		}

		// Winner formula line.
		if len(top) > 0 {
			win := top[0]
			var terms []string
			if wm := mv.findModel(win.Model); wm != nil {
				for _, ax := range ModelAxes {
					if wt := a.Weights[ax]; wt > 0 {
						terms = append(terms, fmt.Sprintf("%d\u00d7%s", wt, fmtScore(wm.Scores[ax].Value)))
					}
				}
			}
			line := fmt.Sprintf("%s = %s = %s", mv.modelShort(win.Model), strings.Join(terms, " + "), fmtScore(win.Total))
			kids = append(kids, gl.Rigid(gl.Spacer{Height: 8}.Layout), gl.Rigid(func(gtx gl.Context) gl.Dimensions {
				return p.para(gtx, th.MonoFont, th.Sp(theme.Small), fg2, line)
			}))
		} else {
			kids = append(kids, gl.Rigid(gl.Spacer{Height: 4}.Layout), gl.Rigid(func(gtx gl.Context) gl.Dimensions {
				return p.para(gtx, th.UIFont, th.Sp(theme.Small), th.Muted, "No eligible models with the current providers.")
			}))
		}

		// Tie notice.
		if len(top) >= 2 && top[1].Total == top[0].Total {
			var tied []string
			for _, r := range top[1:] {
				if r.Total == top[0].Total {
					tied = append(tied, mv.modelShort(r.Model))
				}
			}
			tieMsg := fmt.Sprintf("Tied with %s, so the model listed first wins. Move a score to break the tie.", strings.Join(tied, " and "))
			kids = append(kids, gl.Rigid(gl.Spacer{Height: 8}.Layout), gl.Rigid(func(gtx gl.Context) gl.Dimensions {
				return p.para(gtx, th.UIFont, th.Sp(theme.Small), th.Muted, tieMsg)
			}))
		}

		// Excluded models list.
		if len(excluded) > 0 {
			out := make([]string, len(excluded))
			for i, r := range excluded {
				out[i] = fmt.Sprintf("%s (%s)", mv.modelShort(r.Model), r.Out)
			}
			kids = append(kids, gl.Rigid(gl.Spacer{Height: 8}.Layout), gl.Rigid(func(gtx gl.Context) gl.Dimensions {
				return p.para(gtx, th.UIFont, th.Sp(theme.Small), th.Muted, "Not ranked: "+strings.Join(out, ", ")+".")
			}))
		}

		return gl.Flex{Axis: gl.Vertical}.Layout(gtx, kids...)
	})
}

func (p *Page) configTomlCard(gtx gl.Context, mv *ModelsView) gl.Dimensions {
	th := p.th
	return p.modelsCardRow(gtx, true, true, 16, 12, func(gtx gl.Context) gl.Dimensions {
		var kids []gl.FlexChild
		kids = append(kids,
			gl.Rigid(func(gtx gl.Context) gl.Dimensions {
				return p.text(gtx, weight(th.UIFont, font.SemiBold), th.Sp(theme.Large), th.Fg, "config.toml")
			}),
			gl.Rigid(gl.Spacer{Height: 2}.Layout),
			gl.Rigid(func(gtx gl.Context) gl.Dimensions {
				return p.para(gtx, th.UIFont, th.Sp(theme.Small), th.Muted, "What these settings write. Only the numbers you changed are saved, so a newer board still updates the rest.")
			}),
			gl.Rigid(gl.Spacer{Height: 10}.Layout),
		)

		blocks := mv.configPreviewLines()
		if len(blocks) == 0 {
			kids = append(kids, gl.Rigid(func(gtx gl.Context) gl.Dimensions {
				return p.para(gtx, th.MonoFont, th.Sp(theme.Small), th.Muted, "# Nothing changed. Auto uses the board scores.")
			}))
			return gl.Flex{Axis: gl.Vertical}.Layout(gtx, kids...)
		}

		fg2 := theme.Mix(th.Muted, th.Fg, 0.75)
		keyCol := th.Readable(th.Primary, th.SurfaceSecondary)
		strCol := th.Readable(th.Green, th.SurfaceSecondary)
		for bi, blk := range blocks {
			if bi > 0 {
				kids = append(kids, gl.Rigid(gl.Spacer{Height: 8}.Layout))
			}
			for _, ln := range blk {
				ln := ln
				kids = append(kids, gl.Rigid(func(gtx gl.Context) gl.Dimensions {
					return p.drawTomlLine(gtx, ln, fg2, keyCol, strCol)
				}))
			}
		}
		return gl.Flex{Axis: gl.Vertical}.Layout(gtx, kids...)
	})
}

func (p *Page) drawTomlLine(gtx gl.Context, ln tomlLine, fg2, keyCol, strCol color.NRGBA) gl.Dimensions {
	th := p.th
	sz := th.Sp(theme.Small)
	if ln.header != "" {
		return p.inlineMono(gtx, sz,
			monoSpan{"[", fg2},
			monoSpan{ln.header, keyCol},
			monoSpan{"]", fg2},
		)
	}
	valCol := fg2
	if ln.isStr {
		valCol = strCol
	}
	spans := []monoSpan{
		{ln.key + " = ", fg2},
		{ln.val, valCol},
	}
	if ln.comment != "" {
		spans = append(spans, monoSpan{"  " + ln.comment, th.Muted})
	}
	// If the full line overflows the card width, wrap the value and put any
	// trailing comment on its own muted line so syntax colors stay readable.
	m := op.Record(gtx.Ops)
	d := p.inlineMono(gtx, sz, spans...)
	call := m.Stop()
	if d.Size.X < gtx.Constraints.Max.X {
		call.Add(gtx.Ops)
		return d
	}
	var kids []gl.FlexChild
	valText := ln.key + " = " + ln.val
	if ln.isStr {
		// Try key = val on one line with green val; else wrap in valCol.
		vm := op.Record(gtx.Ops)
		vd := p.inlineMono(gtx, sz, monoSpan{ln.key + " = ", fg2}, monoSpan{ln.val, valCol})
		vc := vm.Stop()
		if vd.Size.X < gtx.Constraints.Max.X {
			kids = append(kids, gl.Rigid(func(gl.Context) gl.Dimensions {
				vc.Add(gtx.Ops)
				return vd
			}))
		} else {
			kids = append(kids, gl.Rigid(func(gtx gl.Context) gl.Dimensions {
				return p.para(gtx, th.MonoFont, sz, valCol, valText)
			}))
		}
	} else {
		kids = append(kids, gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			return p.para(gtx, th.MonoFont, sz, fg2, valText)
		}))
	}
	if ln.comment != "" {
		kids = append(kids, gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			return p.para(gtx, th.MonoFont, sz, th.Muted, ln.comment)
		}))
	}
	return gl.Flex{Axis: gl.Vertical}.Layout(gtx, kids...)
}

type monoSpan struct {
	s   string
	col color.NRGBA
}

func (p *Page) inlineMono(gtx gl.Context, size unit.Sp, spans ...monoSpan) gl.Dimensions {
	maxW := gtx.Constraints.Max.X
	x, h := 0, 0
	for _, sp := range spans {
		if sp.s == "" || x >= maxW {
			continue
		}
		g := gtx
		g.Constraints = gl.Constraints{Max: image.Pt(max(0, maxW-x), gtx.Constraints.Max.Y)}
		o := op.Offset(image.Pt(x, 0)).Push(gtx.Ops)
		d := p.text(g, p.th.MonoFont, size, sp.col, sp.s)
		o.Pop()
		x += d.Size.X
		h = max(h, d.Size.Y)
	}
	return gl.Dimensions{Size: image.Pt(min(x, maxW), h)}
}

// flowWrap lays widgets left-to-right, wrapping onto the next line when they
// exceed gtx.Constraints.Max.X.
func flowWrap(gtx gl.Context, hGap, vGap int, ws ...gl.Widget) gl.Dimensions {
	maxW := gtx.Constraints.Max.X
	x, y, rowH := 0, 0, 0
	for _, w := range ws {
		m := op.Record(gtx.Ops)
		g := gtx
		g.Constraints = gl.Constraints{Max: image.Pt(maxW, gtx.Constraints.Max.Y)}
		d := w(g)
		call := m.Stop()
		if x > 0 && x+d.Size.X > maxW {
			x = 0
			y += rowH + vGap
			rowH = 0
		}
		o := op.Offset(image.Pt(x, y)).Push(gtx.Ops)
		call.Add(gtx.Ops)
		o.Pop()
		x += d.Size.X + hGap
		rowH = max(rowH, d.Size.Y)
	}
	return gl.Dimensions{Size: image.Pt(maxW, y+rowH)}
}
