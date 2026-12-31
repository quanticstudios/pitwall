package settings

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"gioui.org/f32"
	"gioui.org/font"
	"gioui.org/io/event"
	"gioui.org/io/pointer"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/council"
	"github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// ShowCategory opens the category named name, as the nav lists it.
func (p *Page) ShowCategory(name string) {
	for i, c := range categories {
		if c.name == name {
			p.cat, p.dd, p.conflict = i, "", nil
			p.search.SetText("")
		}
	}
}

// saveSeats writes list as [council] seats, removing the key when empty.
func (p *Page) saveSeats(list []string) {
	if len(list) > config.MaxCouncilSeats {
		p.err = fmt.Sprintf("A council has at most %d seats. Remove one first.", config.MaxCouncilSeats)
		return
	}
	if len(list) == 0 {
		p.save("council", "seats", nil)
		return
	}
	q := make([]string, len(list))
	for i, s := range list {
		q[i] = config.Quote(s)
	}
	p.saveValue("council", "seats", "["+strings.Join(q, ", ")+"]")
}

// saveChair writes chair as [council] chair, clearing it when it is the
// first seat (the default).
func (p *Page) saveChair(seats []string, chair string) {
	if len(seats) == 0 || chair == "" || chair == seats[0] {
		p.save("council", "chair", nil)
		return
	}
	p.saveValue("council", "chair", config.Quote(chair))
}

// moveSeat reorders seat i by d places while keeping the chair on the
// same seat.
func (p *Page) moveSeat(seats []string, chair string, i, d int) {
	p.moveSeatTo(seats, chair, i, i+d)
}

// moveSeatTo moves seat from to index to while keeping the chair on the same seat.
func (p *Page) moveSeatTo(seats []string, chair string, from, to int) {
	if from == to || from < 0 || from >= len(seats) || to < 0 || to >= len(seats) {
		return
	}
	next := slices.Clone(seats)
	v := next[from]
	next = slices.Delete(next, from, from+1)
	next = slices.Insert(next, to, v)
	p.saveSeats(next)
	if p.err == "" {
		p.saveChair(next, chair)
	}
}

type councilDrag struct {
	active bool
	from   int
	over   int
	startY float32
	rowH   int
	pid    pointer.ID
	tags   [config.MaxCouncilSeats]int
}

// removeSeat drops seat i when more than MinCouncilSeats remain, keeping
// the chair unless it was the removed seat.
func (p *Page) removeSeat(seats []string, chair string, i int) {
	if len(seats) <= config.MinCouncilSeats || i < 0 || i >= len(seats) {
		return
	}
	removed := seats[i]
	next := slices.Delete(slices.Clone(seats), i, i+1)
	p.saveSeats(next)
	if p.err == "" {
		if chair == removed {
			p.save("council", "chair", nil)
		} else {
			p.saveChair(next, chair)
		}
	}
}

type councilSeatInfo struct {
	name       string
	found      bool
	noReadOnly bool // daemon has no read-only mode for this preset's agent
	prov       model.Provider
	sub        string // "agent, model" without CLI flags
	hasUse     bool
	usePct     int
	peak       float64
	sitsOut    bool
}

func (s councilSeatInfo) eligible() bool {
	return s.found && !s.noReadOnly && !s.sitsOut
}

// seatSubtitle is "Claude Code, opus, xhigh" without extra CLI flags.
func seatSubtitle(ps config.AgentPreset) string {
	m, e, _ := config.SplitArgs(ps.Agent, ps.Args)
	parts := []string{agentLabel(ps.Agent)}
	if m != "" {
		parts = append(parts, m)
	}
	if e != "" {
		parts = append(parts, e)
	}
	return strings.Join(parts, ", ")
}

func (p *Page) councilSeatInfos(c config.CouncilSettings, now time.Time) []councilSeatInfo {
	infos := make([]councilSeatInfo, len(c.Seats))
	for i, name := range c.Seats {
		info := councilSeatInfo{name: name}
		if ps, ok := p.s.FindPreset(name); ok {
			info.found = true
			info.prov = agent.Identify("", ps.Agent)
			info.sub = seatSubtitle(ps)
			info.noReadOnly = council.ReadOnlyFlags(ps.Agent) == nil
			if peak, known := fleet.PresetUsage(p.Limits, ps, now); known {
				info.hasUse = true
				info.peak = peak
				info.usePct = int(peak + 0.5)
			}
			info.sitsOut = c.SitOutAt > 0 && fleet.OverLimit(p.Limits, ps, c.SitOutAt, now) != ""
		}
		infos[i] = info
	}
	return infos
}

func (p *Page) council() []section {
	c := p.s.Council
	infos := p.councilSeatInfos(c, time.Now())

	chair := gl.Widget(func(gtx gl.Context) gl.Dimensions {
		return p.text(gtx, p.th.UIFont, p.th.Sp(theme.Body), p.th.Muted, "Add seats first")
	})
	if len(infos) > 0 {
		chair = p.councilChairDropdown(c, infos)
	}

	return []section{
		{rows: []row{
			{bare: true, control: func(gtx gl.Context) gl.Dimensions { return p.councilFlowCard(gtx, c, infos) }},
		}},
		{rows: []row{
			{label: "Seats",
				desc:    "Presets from Settings, Agents. Each seat answers read only, in the tab's folder.",
				extra:   "council seats preset order chair usage sit out",
				bare:    true,
				control: func(gtx gl.Context) gl.Dimensions { return p.councilSeatsCard(gtx, c, infos) }},
		}},
		{rows: []row{
			{label: "Chair",
				desc:    "Reads every round and writes the verdict. If the chair sits out or leaves, the next seat chairs.",
				extra:   "council chair verdict",
				control: chair,
				below:   p.problemsAt("council.chair")},
			{label: "Rounds",
				desc:    "A rebuttal lets each seat read the others' answers and reply once before the verdict.",
				extra:   "council rounds rebuttal answers",
				control: p.councilRoundsDropdown(c),
				below:   p.problemsAt("council.rounds")},
			{label: "Verdict",
				desc:    "Sent, it is queued for the tab's agent under a line asking it to check each point against the code first.",
				extra:   "council send_verdict verdict hand off queue hold",
				control: p.councilVerdictDropdown(c)},
			{label: "Sit out a seat at",
				desc:    "A seat whose usage window is at or past this sits out, as auto routing skips a preset. The line on each seat's bar marks it. 0 turns it off.",
				extra:   "council sit_out_at usage limit percent threshold",
				control: p.councilSitOutStepper(c),
				below:   p.problemsAt("council.sit_out_at")},
		}},
		{title: "Parliament", rows: p.parliamentRows()},
	}
}

// parliamentRows are [parliament]'s settings. Its pins stay in config.toml.
func (p *Page) parliamentRows() []row {
	parl := p.s.Parliament
	on := "false"
	if parl.Enabled {
		on = "true"
	}
	rows := []row{{label: "Parliament",
		desc:    "Convene can also run a parliament. The seats take roles, one argues against, disputes are checked against the files, and a Speaker rules. It takes more agent turns than a council.",
		extra:   "parliament enabled roles debate opposition speaker ruling",
		control: p.parliamentDropdown("enabled", on, []parliamentOption{{"false", "Off", "Convene offers a council only. The default."}, {"true", "On", "Convene offers both."}})}}
	if !parl.Enabled {
		return rows
	}
	return append(rows,
		row{label: "Depth",
			desc:  "What Convene starts with. You can pick another one for each run.",
			extra: "parliament depth turns auto quick standard deep",
			control: p.parliamentDropdown("depth", parl.Depth, []parliamentOption{{"auto", "Auto", "By the question. The default."}, {"quick", "Quick", "At most 7 agent turns, 20 minutes."},
				{"standard", "Standard", "At most 12 agent turns, 40 minutes."}, {"deep", "Deep", "At most 18 agent turns, an hour."}}),
			below: p.problemsAt("parliament.depth")},
		row{label: "Never less than",
			desc:    "A floor under every run, whatever depth was picked.",
			extra:   "parliament min_depth floor policy",
			control: p.parliamentDropdown("min_depth", parl.MinDepth, []parliamentOption{{"quick", "Quick", "No floor. The default."}, {"standard", "Standard", ""}, {"deep", "Deep", ""}}),
			below:   p.problemsAt("parliament.min_depth")})
}

type parliamentOption struct{ value, label, sub string }

// parliamentDropdown picks [parliament] key; the first option is its default.
func (p *Page) parliamentDropdown(key, cur string, opts []parliamentOption) gl.Widget {
	id := "pick:parliament." + key
	sel := max(0, slices.IndexFunc(opts, func(o parliamentOption) bool { return o.value == cur }))
	return p.richDropdown(id, dropdownSpec{
		triggerW:   260,
		popW:       290,
		alignRight: true,
		trigger: func(gtx gl.Context, maxW int) gl.Dimensions {
			gtx.Constraints.Max.X = maxW
			return p.text(gtx, p.th.UIFont, p.th.Sp(theme.Body), p.th.Fg, opts[sel].label)
		},
		open: func(string) ([]kit.DropdownItem, int, func(int)) {
			var items []kit.DropdownItem
			for _, o := range opts {
				items = append(items, kit.DropdownItem{Btn: p.btn(id + ":" + o.value), Label: o.label, Sub: o.sub})
			}
			return items, sel, func(i int) { p.pickParliament(key, cur, opts, i) }
		},
	})
}

func (p *Page) pickParliament(key, cur string, opts []parliamentOption, i int) {
	switch v := opts[i].value; {
	case v == cur:
	case i == 0:
		p.save("parliament", key, nil)
	case key == "enabled":
		p.saveValue("parliament", key, v)
	default:
		p.saveValue("parliament", key, config.Quote(v))
	}
}

// councilCard draws a standalone SurfaceSecondary card matching Settings'
// row cards.
func (p *Page) councilCard(gtx gl.Context, body gl.Widget) gl.Dimensions {
	th := p.th
	w := gtx.Constraints.Max.X
	pad := image.Pt(gtx.Dp(16), gtx.Dp(12))
	m := op.Record(gtx.Ops)
	g := gtx
	g.Constraints = gl.Constraints{Min: image.Pt(w-2*pad.X, 0), Max: image.Pt(w-2*pad.X, gtx.Constraints.Max.Y)}
	d := body(g)
	call := m.Stop()
	sz := image.Pt(w, d.Size.Y+2*pad.Y)
	rad := gtx.Dp(8)
	rrect(gtx, th.Border, image.Rectangle{Max: sz}, rad)
	rrect(gtx, th.SurfaceSecondary, image.Rect(1, 1, sz.X-1, sz.Y-1), rad-1)
	o := op.Offset(pad).Push(gtx.Ops)
	call.Add(gtx.Ops)
	o.Pop()
	return gl.Dimensions{Size: sz}
}

// councilFlowCard is the summary strip at the top of Settings, Council.
func (p *Page) councilFlowCard(gtx gl.Context, c config.CouncilSettings, infos []councilSeatInfo) gl.Dimensions {
	th := p.th
	var live []councilSeatInfo
	var outNames, outPcts, unsupportedNames []string
	var chairNow *councilSeatInfo
	for i := range infos {
		switch {
		case !infos[i].found || infos[i].noReadOnly:
			unsupportedNames = append(unsupportedNames, infos[i].name)
		case infos[i].sitsOut:
			outNames = append(outNames, infos[i].name)
			outPcts = append(outPcts, fmt.Sprintf("%d%%", infos[i].usePct))
		default:
			live = append(live, infos[i])
			if infos[i].name == c.Chair {
				chairNow = &live[len(live)-1]
			}
		}
	}
	if chairNow == nil && len(live) > 0 {
		chairNow = &live[0]
	}

	return p.councilCard(gtx, func(gtx gl.Context) gl.Dimensions {
		w := gtx.Constraints.Max.X
		var kids []gl.FlexChild

		// Caption row: title + optional sit-out / unsupported note.
		kids = append(kids, gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			var parts []gl.FlexChild
			parts = append(parts, gl.Rigid(func(gtx gl.Context) gl.Dimensions {
				return p.text(gtx, weight(th.UIFont, font.Medium), th.Sp(theme.Small), th.Fg, "How a council runs with these settings")
			}))
			var notes []string
			if len(outNames) > 0 {
				notes = append(notes, fmt.Sprintf("%s would sit out right now (%s used).", joinAnd(outNames), strings.Join(outPcts, ", ")))
			}
			if len(unsupportedNames) > 0 {
				notes = append(notes, fmt.Sprintf("%s cannot start read only.", joinAnd(unsupportedNames)))
			}
			if len(notes) > 0 {
				parts = append(parts,
					gl.Rigid(gl.Spacer{Width: 10}.Layout),
					gl.Flexed(1, func(gtx gl.Context) gl.Dimensions {
						return p.para(gtx, th.UIFont, th.Sp(theme.Small), th.TextQuiet, strings.Join(notes, " "))
					}),
				)
			}
			return gl.Flex{Alignment: gl.Baseline}.Layout(gtx, parts...)
		}))
		kids = append(kids, gl.Rigid(gl.Spacer{Height: 12}.Layout))

		// Five steps.
		step := func(k string, dimmed bool, val gl.Widget) gl.Widget {
			return func(gtx gl.Context) gl.Dimensions {
				kc := th.TextQuiet
				if dimmed {
					kc = theme.Mix(th.SurfaceSecondary, th.TextQuiet, 0.5)
				}
				return gl.Flex{Axis: gl.Vertical}.Layout(gtx,
					gl.Rigid(func(gtx gl.Context) gl.Dimensions {
						return p.text(gtx, th.UIFont, th.Sp(theme.Small), kc, k)
					}),
					gl.Rigid(gl.Spacer{Height: 5}.Layout),
					gl.Rigid(val),
				)
			}
		}

		s1 := step("You ask", false, func(gtx gl.Context) gl.Dimensions {
			return p.para(gtx, th.UIFont, th.Sp(theme.Body), th.Fg, "A question from a tab")
		})
		s2 := step("Round 1, read only", false, func(gtx gl.Context) gl.Dimensions {
			label := fmt.Sprintf("%d answer alone", len(live))
			switch {
			case len(infos) == 0:
				label = "No seats yet"
			case len(live) == 1:
				label = "1 answers alone"
			}
			if len(infos) == 0 {
				return p.para(gtx, th.UIFont, th.Sp(theme.Body), th.TextQuiet, label)
			}
			return gl.Flex{Axis: gl.Vertical}.Layout(gtx,
				gl.Rigid(func(gtx gl.Context) gl.Dimensions { return p.councilMarkStack(gtx, infos) }),
				gl.Rigid(gl.Spacer{Height: 5}.Layout),
				gl.Rigid(func(gtx gl.Context) gl.Dimensions {
					return p.para(gtx, th.UIFont, th.Sp(theme.Body), th.Fg, label)
				}),
			)
		})
		r2Text, r2Col, r2Dim := "Each reads the others, rebuts once", th.Fg, false
		if c.Rounds != 2 {
			r2Text, r2Col, r2Dim = "No rebuttal", theme.Mix(th.SurfaceSecondary, th.TextQuiet, 0.55), true
		}
		s3 := step("Round 2", r2Dim, func(gtx gl.Context) gl.Dimensions {
			return p.para(gtx, th.UIFont, th.Sp(theme.Body), r2Col, r2Text)
		})
		s4 := step("Chair", chairNow == nil, func(gtx gl.Context) gl.Dimensions {
			if chairNow == nil {
				return p.para(gtx, th.UIFont, th.Sp(theme.Body), th.TextQuiet, "Nobody")
			}
			return gl.Flex{Alignment: gl.Start}.Layout(gtx,
				gl.Rigid(func(gtx gl.Context) gl.Dimensions {
					if !chairNow.found {
						return gl.Dimensions{}
					}
					return gl.Inset{Top: 2, Right: 6}.Layout(gtx, func(gtx gl.Context) gl.Dimensions {
						return sidebar.AgentMark(gtx, chairNow.prov, gtx.Dp(14), th.Fg)
					})
				}),
				gl.Flexed(1, func(gtx gl.Context) gl.Dimensions {
					return p.para(gtx, th.UIFont, th.Sp(theme.Body), th.Fg, chairNow.name+" writes the verdict")
				}),
			)
		})
		vText := "Queued for the tab's agent"
		if !c.SendVerdict {
			vText = "Held until you send it"
		}
		s5 := step("Verdict", false, func(gtx gl.Context) gl.Dimensions {
			return p.para(gtx, th.UIFont, th.Sp(theme.Body), th.Fg, vText)
		})

		arrow := func(gtx gl.Context) gl.Dimensions {
			return gl.Inset{Top: 22, Left: 8, Right: 8}.Layout(gtx, func(gtx gl.Context) gl.Dimensions {
				return icon(gtx, theme.Mix(th.SurfaceSecondary, th.TextQuiet, 0.75), gtx.Dp(14), arrowRightGlyph)
			})
		}

		if w >= gtx.Dp(580) {
			kids = append(kids, gl.Rigid(func(gtx gl.Context) gl.Dimensions {
				return gl.Flex{Alignment: gl.Start}.Layout(gtx,
					gl.Flexed(0.85, s1),
					gl.Rigid(arrow),
					gl.Flexed(1.1, s2),
					gl.Rigid(arrow),
					gl.Flexed(1.15, s3),
					gl.Rigid(arrow),
					gl.Flexed(1.05, s4),
					gl.Rigid(arrow),
					gl.Flexed(1.0, s5),
				)
			}))
		} else {
			for i, sw := range []gl.Widget{s1, s2, s3, s4, s5} {
				if i > 0 {
					kids = append(kids, gl.Rigid(gl.Spacer{Height: 10}.Layout))
				}
				kids = append(kids, gl.Rigid(sw))
			}
		}

		// Yellow warning when fewer than two seats could start.
		if len(live) < config.MinCouncilSeats {
			warnCol := th.Readable(th.Yellow, th.SurfaceSecondary)
			msg := fmt.Sprintf("Only %d %s could start today. A council needs two, so it would refuse. Add a seat or raise the sit-out line.",
				len(live), pluralWord(len(live), "seat", "seats"))
			if len(infos) == 0 {
				msg = "No seats yet. A council needs two seats, so add at least two below."
			}
			kids = append(kids, gl.Rigid(gl.Spacer{Height: 12}.Layout), gl.Rigid(func(gtx gl.Context) gl.Dimensions {
				return gl.Flex{Alignment: gl.Start}.Layout(gtx,
					gl.Rigid(func(gtx gl.Context) gl.Dimensions {
						return gl.Inset{Top: 2, Right: 8}.Layout(gtx, func(gtx gl.Context) gl.Dimensions {
							return icon(gtx, warnCol, gtx.Dp(14), warnGlyph)
						})
					}),
					gl.Flexed(1, func(gtx gl.Context) gl.Dimensions {
						return p.para(gtx, th.UIFont, th.Sp(theme.Small), warnCol, msg)
					}),
				)
			}))
		}
		return gl.Flex{Axis: gl.Vertical}.Layout(gtx, kids...)
	})
}

// councilMarkStack draws overlapping circular badges with each seat's
// agent mark, dimming and striking through seats that sit out.
func (p *Page) councilMarkStack(gtx gl.Context, infos []councilSeatInfo) gl.Dimensions {
	th := p.th
	sz := gtx.Dp(26)
	ring := gtx.Dp(2)
	step := sz - gtx.Dp(6)
	is := gtx.Dp(13)
	for i, info := range infos {
		o := op.Offset(image.Pt(i*step, 0)).Push(gtx.Ops)
		rrect(gtx, th.SurfaceSecondary, image.Rect(0, 0, sz, sz), sz/2)
		rrect(gtx, th.SurfaceElevated, image.Rect(ring, ring, sz-ring, sz-ring), (sz-2*ring)/2)
		if info.found {
			fg := th.Fg
			if !info.eligible() {
				fg = th.TextQuiet
			}
			io := op.Offset(image.Pt((sz-is)/2, (sz-is)/2)).Push(gtx.Ops)
			sidebar.AgentMark(gtx, info.prov, is, fg)
			io.Pop()
		}
		if !info.eligible() {
			// Soften colored marks too, then draw a subtle diagonal strike.
			veil := th.SurfaceElevated
			veil.A = 0xa8
			rrect(gtx, veil, image.Rect(ring, ring, sz-ring, sz-ring), (sz-2*ring)/2)
			var path clip.Path
			path.Begin(gtx.Ops)
			m := float32(gtx.Dp(5))
			path.MoveTo(f32.Pt(m, float32(sz)-m))
			path.LineTo(f32.Pt(float32(sz)-m, m))
			paint.FillShape(gtx.Ops, th.TextQuiet, clip.Stroke{Path: path.End(), Width: float32(gtx.Dp(1.5))}.Op())
		}
		o.Pop()
	}
	w := sz
	if len(infos) > 1 {
		w += (len(infos) - 1) * step
	}
	return gl.Dimensions{Size: image.Pt(w, sz)}
}

// councilSeatsCard draws the Seats card with header "N of 5", seat rows,
// usage bars, action buttons and Add seat picker.
func (p *Page) councilSeatsCard(gtx gl.Context, c config.CouncilSettings, infos []councilSeatInfo) gl.Dimensions {
	th := p.th
	return p.councilCard(gtx, func(gtx gl.Context) gl.Dimensions {
		var kids []gl.FlexChild
		kids = append(kids, gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			return gl.Flex{Alignment: gl.Baseline}.Layout(gtx,
				gl.Rigid(func(gtx gl.Context) gl.Dimensions {
					return p.text(gtx, weight(th.UIFont, font.Medium), th.Sp(theme.Body), th.Fg, "Seats")
				}),
				gl.Rigid(gl.Spacer{Width: 10}.Layout),
				gl.Rigid(func(gtx gl.Context) gl.Dimensions {
					return p.text(gtx, th.UIFont, th.Sp(theme.Small), th.TextQuiet, fmt.Sprintf("%d of %d", len(c.Seats), config.MaxCouncilSeats))
				}),
			)
		}))
		kids = append(kids, gl.Rigid(gl.Spacer{Height: 3}.Layout), gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			return p.para(gtx, th.UIFont, th.Sp(theme.Small), th.TextQuiet, "Presets from Settings, Agents. Each seat answers read only, in the tab's folder.")
		}))
		kids = append(kids, gl.Rigid(gl.Spacer{Height: 10}.Layout))

		if len(infos) == 0 {
			msg := "No seats yet. Add two to five presets to ask a council."
			if len(p.s.Presets) == 0 {
				msg = "No presets yet. Add presets in Settings, Agents."
			}
			kids = append(kids, gl.Rigid(func(gtx gl.Context) gl.Dimensions {
				return gl.Inset{Top: 4, Bottom: 6}.Layout(gtx, func(gtx gl.Context) gl.Dimensions {
					return p.para(gtx, th.UIFont, th.Sp(theme.Body), th.Muted, msg)
				})
			}))
		} else {
			for i, info := range infos {
				kids = append(kids, gl.Rigid(func(gtx gl.Context) gl.Dimensions {
					return p.councilSeatRow(gtx, c, i, info)
				}))
			}
		}

		// Footer: Add seat dropdown (hidden at 5 seats) or max-seats hint.
		kids = append(kids, gl.Rigid(gl.Spacer{Height: 10}.Layout), gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			switch {
			case len(c.Seats) >= config.MaxCouncilSeats:
				return p.text(gtx, th.UIFont, th.Sp(theme.Small), th.TextQuiet, "Five seats is the most a council takes.")
			case len(p.s.Presets) == 0:
				return gl.Dimensions{}
			default:
				return p.councilAddDropdown(c)(gtx)
			}
		}))

		if probs := p.problemsAt("council.seats"); probs != nil {
			kids = append(kids, gl.Rigid(gl.Spacer{Height: 10}.Layout), gl.Rigid(probs))
		}
		return gl.Flex{Axis: gl.Vertical}.Layout(gtx, kids...)
	})
}

func (p *Page) councilSeatRow(gtx gl.Context, c config.CouncilSettings, i int, info councilSeatInfo) gl.Dimensions {
	th := p.th
	w := gtx.Constraints.Max.X
	n := len(c.Seats)
	isChair := info.name == c.Chair

	chairBtn := p.btn(fmt.Sprint("council.seats:chair:", i))
	upBtn := p.btn(fmt.Sprint("council.seats:up:", i))
	downBtn := p.btn(fmt.Sprint("council.seats:down:", i))
	rmBtn := p.btn(fmt.Sprint("council.seats:rm:", i))

	for chairBtn.Clicked(gtx) {
		p.saveChair(c.Seats, info.name)
	}
	if i > 0 {
		for upBtn.Clicked(gtx) {
			p.moveSeat(c.Seats, c.Chair, i, -1)
		}
	} else {
		for upBtn.Clicked(gtx) {
		}
	}
	if i < n-1 {
		for downBtn.Clicked(gtx) {
			p.moveSeat(c.Seats, c.Chair, i, 1)
		}
	} else {
		for downBtn.Clicked(gtx) {
		}
	}
	canRemove := n > config.MinCouncilSeats
	if canRemove {
		for rmBtn.Clicked(gtx) {
			p.removeSeat(c.Seats, c.Chair, i)
		}
	} else {
		for rmBtn.Clicked(gtx) {
		}
	}

	// Process grip drag events for reordering.
	if n > 1 && i < len(p.cDrag.tags) {
		for {
			ev, ok := gtx.Event(pointer.Filter{
				Target: &p.cDrag.tags[i],
				Kinds:  pointer.Press | pointer.Drag | pointer.Release | pointer.Cancel,
			})
			if !ok {
				break
			}
			pe, ok := ev.(pointer.Event)
			if !ok {
				continue
			}
			switch pe.Kind {
			case pointer.Press:
				if pe.Buttons.Contain(pointer.ButtonPrimary) {
					p.cDrag.active = true
					p.cDrag.from = i
					p.cDrag.over = i
					p.cDrag.startY = pe.Position.Y
					p.cDrag.pid = pe.PointerID
				}
			case pointer.Drag:
				if p.cDrag.active && p.cDrag.from == i && pe.PointerID == p.cDrag.pid {
					rh := p.cDrag.rowH
					if rh <= 0 {
						rh = gtx.Dp(48)
					}
					delta := int(math.Round(float64(pe.Position.Y-p.cDrag.startY) / float64(rh)))
					p.cDrag.over = min(max(i+delta, 0), n-1)
				}
			case pointer.Release:
				if p.cDrag.active && p.cDrag.from == i && pe.PointerID == p.cDrag.pid {
					from, to := p.cDrag.from, p.cDrag.over
					p.cDrag.active = false
					if from != to {
						p.moveSeatTo(c.Seats, c.Chair, from, to)
					}
				}
			case pointer.Cancel:
				if p.cDrag.active && p.cDrag.from == i {
					p.cDrag.active = false
				}
			}
		}
	}

	rowHover := chairBtn.Hovered() || upBtn.Hovered() || downBtn.Hovered() || rmBtn.Hovered()
	padX, padY := gtx.Dp(6), gtx.Dp(6)
	m := op.Record(gtx.Ops)
	g := gtx
	g.Constraints = gl.Constraints{Min: image.Pt(max(0, w-2*padX), 0), Max: image.Pt(max(0, w-2*padX), gtx.Constraints.Max.Y)}

	compactBar := w < gtx.Dp(480)
	barW := gtx.Dp(164)
	if compactBar {
		barW = gtx.Dp(76)
	} else if w < gtx.Dp(620) {
		barW = gtx.Dp(120)
	}

	var cols []gl.FlexChild
	// Drag grip handle.
	if n > 1 && i < len(p.cDrag.tags) {
		cols = append(cols, gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			gw, gh := gtx.Dp(14), gtx.Dp(24)
			gripCol := theme.Mix(th.SurfaceSecondary, th.TextQuiet, 0.55)
			if rowHover || (p.cDrag.active && p.cDrag.from == i) {
				gripCol = th.Muted
			}
			r := max(gtx.Dp(1), 1)
			cx1, cx2 := gw/2-gtx.Dp(2.5), gw/2+gtx.Dp(2.5)
			cy0, stepY := gh/2-gtx.Dp(4.5), gtx.Dp(4.5)
			for row := range 3 {
				cy := cy0 + row*stepY
				rrect(gtx, gripCol, image.Rect(cx1-r, cy-r, cx1+r, cy+r), r)
				rrect(gtx, gripCol, image.Rect(cx2-r, cy-r, cx2+r, cy+r), r)
			}
			defer clip.Rect{Max: image.Pt(gw, gh)}.Push(gtx.Ops).Pop()
			if p.cDrag.active && p.cDrag.from == i {
				pointer.CursorGrabbing.Add(gtx.Ops)
			} else {
				pointer.CursorGrab.Add(gtx.Ops)
			}
			event.Op(gtx.Ops, &p.cDrag.tags[i])
			return gl.Dimensions{Size: image.Pt(gw, gh)}
		}), gl.Rigid(gl.Spacer{Width: 4}.Layout))
	}
	// Agent mark.
	cols = append(cols, gl.Rigid(func(gtx gl.Context) gl.Dimensions {
		box := gtx.Dp(24)
		if info.found {
			is := gtx.Dp(16)
			o := op.Offset(image.Pt((box-is)/2, (box-is)/2)).Push(gtx.Ops)
			sidebar.AgentMark(gtx, info.prov, is, th.Fg)
			o.Pop()
		}
		return gl.Dimensions{Size: image.Pt(box, box)}
	}))
	cols = append(cols, gl.Rigid(gl.Spacer{Width: 10}.Layout))

	// Preset name + badges, and quiet "agent, model" subtitle.
	cols = append(cols, gl.Flexed(1, func(gtx gl.Context) gl.Dimensions {
		return gl.Flex{Axis: gl.Vertical}.Layout(gtx,
			gl.Rigid(func(gtx gl.Context) gl.Dimensions {
				var parts []gl.FlexChild
				parts = append(parts, gl.Rigid(func(gtx gl.Context) gl.Dimensions {
					return p.text(gtx, weight(th.UIFont, font.Medium), th.Sp(theme.Body), th.Fg, info.name)
				}))
				if isChair {
					bg, fg := th.Chip(th.Primary, th.SurfaceSecondary)
					parts = append(parts, gl.Rigid(gl.Spacer{Width: 8}.Layout), gl.Rigid(func(gtx gl.Context) gl.Dimensions {
						return p.councilBadge(gtx, bg, fg, "Chair")
					}))
				}
				if info.sitsOut {
					bg, fg := th.Chip(th.Yellow, th.SurfaceSecondary)
					parts = append(parts, gl.Rigid(gl.Spacer{Width: 6}.Layout), gl.Rigid(func(gtx gl.Context) gl.Dimensions {
						return p.councilBadge(gtx, bg, fg, "Sits out")
					}))
				}
				if info.noReadOnly {
					bg, fg := th.Chip(th.Yellow, th.SurfaceSecondary)
					parts = append(parts, gl.Rigid(gl.Spacer{Width: 6}.Layout), gl.Rigid(func(gtx gl.Context) gl.Dimensions {
						return p.councilBadge(gtx, bg, fg, "No read-only")
					}))
				}
				return gl.Flex{Alignment: gl.Middle}.Layout(gtx, parts...)
			}),
			gl.Rigid(gl.Spacer{Height: 2}.Layout),
			gl.Rigid(func(gtx gl.Context) gl.Dimensions {
				sub, col := info.sub, th.TextQuiet
				if !info.found {
					sub, col = "missing: no preset has this name", th.Red
				}
				return p.text(gtx, th.UIFont, th.Sp(theme.Small), col, sub)
			}),
		)
	}))

	// Usage bar column (compact below 480dp rather than hidden).
	cols = append(cols, gl.Rigid(gl.Spacer{Width: 10}.Layout), gl.Rigid(func(gtx gl.Context) gl.Dimensions {
		return p.councilUsageBar(gtx, barW, compactBar, info, c.SitOutAt)
	}))

	// Action buttons: crown, up, down, remove.
	cols = append(cols, gl.Rigid(gl.Spacer{Width: 12}.Layout), gl.Rigid(func(gtx gl.Context) gl.Dimensions {
		chairTip := "Make chair"
		if isChair {
			chairTip = "Chairs"
		}
		rmTip := "Remove"
		if !canRemove {
			rmTip = "A council needs two seats"
		}
		return hstack(gtx, 2,
			func(gtx gl.Context) gl.Dimensions {
				return p.councilIconButton(gtx, chairBtn, crownGlyph, true, isChair, chairTip, gtx.Dp(90))
			},
			func(gtx gl.Context) gl.Dimensions {
				return p.councilIconButton(gtx, upBtn, upGlyph, i > 0, false, "Move up", gtx.Dp(60))
			},
			func(gtx gl.Context) gl.Dimensions {
				return p.councilIconButton(gtx, downBtn, downGlyph, i < n-1, false, "Move down", gtx.Dp(30))
			},
			func(gtx gl.Context) gl.Dimensions {
				return p.councilIconButton(gtx, rmBtn, crossGlyph, canRemove, false, rmTip, 0)
			},
		)
	}))

	d := gl.Flex{Alignment: gl.Middle}.Layout(g, cols...)
	call := m.Stop()
	sz := image.Pt(w, d.Size.Y+2*padY)
	p.cDrag.rowH = sz.Y
	if p.cDrag.active && p.cDrag.from == i {
		rrect(gtx, theme.Mix(th.SurfaceSecondary, th.Primary, 0.12), image.Rectangle{Max: sz}, gtx.Dp(8))
	} else if rowHover {
		rrect(gtx, theme.Mix(th.SurfaceSecondary, th.Fg, 0.04), image.Rectangle{Max: sz}, gtx.Dp(8))
	}
	o := op.Offset(image.Pt(padX, padY)).Push(gtx.Ops)
	call.Add(gtx.Ops)
	o.Pop()
	if p.cDrag.active && p.cDrag.over == i && p.cDrag.from != i {
		lh := max(gtx.Dp(2), 2)
		y := 0
		if p.cDrag.over > p.cDrag.from {
			y = sz.Y - lh
		}
		rrect(gtx, th.Primary, image.Rect(padX, y, sz.X-padX, y+lh), lh/2)
	}
	return gl.Dimensions{Size: sz}
}

func (p *Page) councilBadge(gtx gl.Context, bg, fg color.NRGBA, label string) gl.Dimensions {
	th := p.th
	m := op.Record(gtx.Ops)
	td := p.text(gtx, weight(th.UIFont, font.Medium), th.Sp(theme.Caption), fg, label)
	call := m.Stop()
	px, py := gtx.Dp(6), gtx.Dp(2)
	sz := image.Pt(td.Size.X+2*px, td.Size.Y+2*py)
	rrect(gtx, bg, image.Rectangle{Max: sz}, gtx.Dp(4))
	o := op.Offset(image.Pt(px, py)).Push(gtx.Ops)
	call.Add(gtx.Ops)
	o.Pop()
	return gl.Dimensions{Size: sz}
}

func (p *Page) councilUsageBar(gtx gl.Context, barW int, compact bool, info councilSeatInfo, sitOutAt float64) gl.Dimensions {
	th := p.th
	if !info.hasUse {
		g := gtx
		g.Constraints = gl.Constraints{Min: image.Pt(barW, 0), Max: image.Pt(barW, gtx.Constraints.Max.Y)}
		empty := "No usage read"
		if compact {
			empty = "No data"
		}
		return p.text(g, th.UIFont, th.Sp(theme.Small), th.TextQuiet, empty)
	}
	labelCol, fillCol := th.TextQuiet, th.Muted
	if info.sitsOut {
		labelCol = th.Readable(th.Yellow, th.SurfaceSecondary)
		fillCol = labelCol
	}
	label := fmt.Sprintf("%d%% of its usage window", info.usePct)
	if compact {
		label = fmt.Sprintf("%d%% used", info.usePct)
	}
	g := gtx
	g.Constraints = gl.Constraints{Min: image.Pt(barW, 0), Max: image.Pt(barW, gtx.Constraints.Max.Y)}
	return gl.Flex{Axis: gl.Vertical}.Layout(g,
		gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			return p.text(gtx, th.UIFont, th.Sp(theme.Small), labelCol, label)
		}),
		gl.Rigid(gl.Spacer{Height: 4}.Layout),
		gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			barH := gtx.Dp(5)
			tickExt := gtx.Dp(3)
			totalH := barH + 2*tickExt
			track := theme.Mix(th.SurfaceSecondary, th.Fg, 0.14)
			rrect(gtx, track, image.Rect(0, tickExt, barW, tickExt+barH), barH/2)
			if pct := min(100, max(0, info.usePct)); pct > 0 {
				fw := barW * pct / 100
				if fw < barH {
					fw = barH
				}
				rrect(gtx, fillCol, image.Rect(0, tickExt, fw, tickExt+barH), barH/2)
			}
			if sitOutAt > 0 && sitOutAt <= 100 {
				tw := max(gtx.Dp(1.5), 1)
				tx := int(float64(barW)*sitOutAt/100+0.5) - tw/2
				tx = min(max(tx, 0), barW-tw)
				rrect(gtx, th.Fg, image.Rect(tx, 0, tx+tw, totalH), 0)
			}
			return gl.Dimensions{Size: image.Pt(barW, totalH)}
		}),
	)
}

// councilIconButton is a 28dp ghost icon button with disabled styling,
// active accent state (for the chair crown), and a hover tooltip kept
// inside rightRoom pixels to the right of the button.
func (p *Page) councilIconButton(gtx gl.Context, c *widget.Clickable, glyph func(*clip.Path, float32), enabled, active bool, tip string, rightRoom int) gl.Dimensions {
	th := p.th
	sz := gtx.Dp(28)
	draw := func(gtx gl.Context) gl.Dimensions {
		fg := th.Muted
		switch {
		case !enabled:
			fg = theme.Mix(th.SurfaceSecondary, th.Muted, 0.35)
		case active:
			fg = th.Readable(th.Primary, th.SurfaceSecondary)
			if c.Hovered() {
				rrect(gtx, th.SurfaceElevated, image.Rect(0, 0, sz, sz), gtx.Dp(6))
			}
		case c.Hovered():
			rrect(gtx, th.SurfaceElevated, image.Rect(0, 0, sz, sz), gtx.Dp(6))
			fg = th.Fg
		}
		if enabled && gtx.Focused(c) {
			kit.FocusRing(gtx, th, image.Rect(0, 0, sz, sz), gtx.Dp(theme.RadiusControl))
		}
		is := gtx.Dp(15)
		o := op.Offset(image.Pt((sz-is)/2, (sz-is)/2)).Push(gtx.Ops)
		icon(gtx, fg, is, glyph)
		o.Pop()
		return gl.Dimensions{Size: image.Pt(sz, sz)}
	}
	var d gl.Dimensions
	if enabled {
		d = kit.Clickable(gtx, c, draw)
	} else {
		// Still track hover so a disabled button's tooltip shows without a
		// pointer cursor or click action.
		d = c.Layout(gtx, func(gtx gl.Context) gl.Dimensions {
			res := draw(gtx)
			defer clip.Rect{Max: res.Size}.Push(gtx.Ops).Pop()
			pointer.CursorDefault.Add(gtx.Ops)
			return res
		})
	}
	if tip != "" && c.Hovered() && (enabled || !enabled) {
		// Only show tooltip on disabled buttons that explain why, or on enabled buttons.
		if enabled || tip == "A council needs two seats" {
			p.councilTip(gtx, image.Rectangle{Max: image.Pt(sz, sz)}, rightRoom, tip)
		}
	}
	return d
}

// councilTip draws a single-line tooltip above anchor, clamped so it
// does not overflow rightRoom pixels past anchor.Max.X.
func (p *Page) councilTip(gtx gl.Context, anchor image.Rectangle, rightRoom int, line string) {
	th := p.th
	m := op.Record(gtx.Ops)
	g := gtx
	g.Constraints = gl.Constraints{Max: image.Pt(gtx.Dp(260), gtx.Constraints.Max.Y)}
	d := p.text(g, th.UIFont, th.Sp(theme.Small), th.Fg, line)
	content := m.Stop()
	pad := image.Pt(gtx.Dp(8), gtx.Dp(5))
	size := d.Size.Add(pad.Mul(2))
	bounds := image.Rect(-gtx.Dp(400), -1<<20, anchor.Max.X+rightRoom, 1<<20)
	at := kit.Place(anchor, size, bounds, kit.Above, gtx.Dp(6), 0)
	m = op.Record(gtx.Ops)
	o := op.Offset(at).Push(gtx.Ops)
	kit.Surface(gtx, image.Rectangle{Max: size}, gtx.Dp(6), kit.Floating, th.BorderStrong, th.SurfaceElevated)
	o2 := op.Offset(pad).Push(gtx.Ops)
	content.Add(gtx.Ops)
	o2.Pop()
	o.Pop()
	op.Defer(gtx.Ops, m.Stop())
}

// councilAddDropdown is the searchable, agent-grouped preset picker for
// adding a seat to the council.
func (p *Page) councilAddDropdown(c config.CouncilSettings) gl.Widget {
	th := p.th
	return p.richDropdown("pick:council.seats.add", dropdownSpec{
		popW:        340,
		search:      true,
		placeholder: "Search models…",
		empty:       "No preset matches. Add one in Settings, Agents.",
		maxHeight:   340,
		trigger: func(gtx gl.Context, maxW int) gl.Dimensions {
			return hstack(gtx, 6,
				func(gtx gl.Context) gl.Dimensions { return icon(gtx, th.Fg, gtx.Dp(14), plusGlyph) },
				func(gtx gl.Context) gl.Dimensions {
					return p.text(gtx, th.UIFont, th.Sp(theme.Body), th.Fg, "Add seat")
				},
			)
		},
		open: func(q string) ([]kit.DropdownItem, int, func(int)) {
			items, names := p.councilAddItems(c.Seats, q)
			return items, -1, func(i int) {
				if i < 0 || i >= len(names) || names[i] == "" {
					return
				}
				p.saveSeats(append(slices.Clone(c.Seats), names[i]))
			}
		},
	})
}

// councilAddItems builds the grouped, filtered DropdownItem list for Add
// seat alongside a parallel slice of preset names ("" for headers/disabled).
func (p *Page) councilAddItems(seated []string, query string) ([]kit.DropdownItem, []string) {
	th := p.th
	q := strings.ToLower(strings.TrimSpace(query))

	// Group presets by agent command, in presetAgents order then any others.
	var order []string
	byAgent := map[string][]config.AgentPreset{}
	for _, a := range presetAgents {
		order = append(order, a.cmd)
	}
	for _, ps := range p.s.Presets {
		if _, ok := byAgent[ps.Agent]; !ok && !slices.Contains(order, ps.Agent) {
			order = append(order, ps.Agent)
		}
		byAgent[ps.Agent] = append(byAgent[ps.Agent], ps)
	}

	var items []kit.DropdownItem
	var names []string
	for _, cmd := range order {
		group := byAgent[cmd]
		if len(group) == 0 {
			continue
		}
		grpLabel := agentLabel(cmd)
		prov := agent.Identify("", cmd)
		var matched []config.AgentPreset
		for _, ps := range group {
			sub := seatSubtitle(ps)
			if q == "" || strings.Contains(strings.ToLower(ps.Name+" "+sub+" "+grpLabel+" "+cmd), q) {
				matched = append(matched, ps)
			}
		}
		if len(matched) == 0 {
			continue
		}
		mark := func(gtx gl.Context, size int) gl.Dimensions {
			return sidebar.AgentMark(gtx, prov, size, th.Fg)
		}
		items = append(items, kit.DropdownItem{
			Header: true,
			Label:  grpLabel,
			Icon:   mark,
		})
		names = append(names, "")
		for _, ps := range matched {
			isSeated := slices.Contains(seated, ps.Name)
			detail := ""
			if isSeated {
				detail = "Seated"
			}
			items = append(items, kit.DropdownItem{
				Btn:      p.btn("pick:council.seats.add:" + ps.Name),
				Label:    ps.Name,
				Sub:      seatSubtitle(ps),
				Detail:   detail,
				Icon:     mark,
				Disabled: isSeated,
			})
			if isSeated {
				names = append(names, "")
			} else {
				names = append(names, ps.Name)
			}
		}
	}
	return items, names
}

func (p *Page) councilChairDropdown(c config.CouncilSettings, infos []councilSeatInfo) gl.Widget {
	th := p.th
	sel := 0
	for i, info := range infos {
		if info.name == c.Chair {
			sel = i
			break
		}
	}
	cur := infos[sel]
	isFirst := sel == 0

	return p.richDropdown("pick:council.chair", dropdownSpec{
		triggerW:   260,
		popW:       290,
		alignRight: true,
		trigger: func(gtx gl.Context, maxW int) gl.Dimensions {
			var parts []gl.FlexChild
			if cur.found {
				parts = append(parts,
					gl.Rigid(func(gtx gl.Context) gl.Dimensions {
						return sidebar.AgentMark(gtx, cur.prov, gtx.Dp(15), th.Fg)
					}),
					gl.Rigid(gl.Spacer{Width: 8}.Layout),
				)
			}
			parts = append(parts, gl.Rigid(func(gtx gl.Context) gl.Dimensions {
				return p.text(gtx, th.UIFont, th.Sp(theme.Body), th.Fg, cur.name)
			}))
			if isFirst {
				parts = append(parts,
					gl.Rigid(gl.Spacer{Width: 6}.Layout),
					gl.Rigid(func(gtx gl.Context) gl.Dimensions {
						return p.text(gtx, th.UIFont, th.Sp(theme.Small), th.TextQuiet, "first seat")
					}),
				)
			}
			g := gtx
			g.Constraints.Max.X = maxW
			return gl.Flex{Alignment: gl.Middle}.Layout(g, parts...)
		},
		open: func(string) ([]kit.DropdownItem, int, func(int)) {
			items := make([]kit.DropdownItem, len(infos))
			for i, info := range infos {
				detail := ""
				if info.sitsOut {
					detail = "sits out"
				}
				var ic func(gl.Context, int) gl.Dimensions
				if info.found {
					prov := info.prov
					ic = func(gtx gl.Context, size int) gl.Dimensions {
						return sidebar.AgentMark(gtx, prov, size, th.Fg)
					}
				}
				items[i] = kit.DropdownItem{
					Btn:    p.btn("pick:council.chair:" + info.name),
					Label:  info.name,
					Sub:    info.sub,
					Detail: detail,
					Icon:   ic,
				}
			}
			return items, sel, func(i int) {
				if i >= 0 && i < len(infos) && infos[i].name != c.Chair {
					p.saveChair(c.Seats, infos[i].name)
				}
			}
		},
	})
}

func (p *Page) councilRoundsDropdown(c config.CouncilSettings) gl.Widget {
	th := p.th
	cur := "Answers, then a rebuttal"
	sel := 0
	if c.Rounds == 1 {
		cur, sel = "Answers only", 1
	}
	return p.richDropdown("pick:council.rounds", dropdownSpec{
		triggerW:   260,
		popW:       290,
		alignRight: true,
		trigger: func(gtx gl.Context, maxW int) gl.Dimensions {
			g := gtx
			g.Constraints.Max.X = maxW
			return p.text(g, th.UIFont, th.Sp(theme.Body), th.Fg, cur)
		},
		open: func(string) ([]kit.DropdownItem, int, func(int)) {
			items := []kit.DropdownItem{
				{Btn: p.btn("pick:council.rounds:2"), Label: "Answers, then a rebuttal", Sub: "Two rounds. The default."},
				{Btn: p.btn("pick:council.rounds:1"), Label: "Answers only", Sub: "One round. Faster, no replies."},
			}
			return items, sel, func(i int) {
				switch i {
				case 0:
					if c.Rounds != 2 {
						p.save("council", "rounds", nil)
					}
				case 1:
					if c.Rounds != 1 {
						p.saveValue("council", "rounds", "1")
					}
				}
			}
		},
	})
}

func (p *Page) councilVerdictDropdown(c config.CouncilSettings) gl.Widget {
	th := p.th
	cur := "Send to the tab's agent"
	sel := 0
	if !c.SendVerdict {
		cur, sel = "Hold until I send it", 1
	}
	return p.richDropdown("pick:council.send_verdict", dropdownSpec{
		triggerW:   260,
		popW:       330,
		alignRight: true,
		trigger: func(gtx gl.Context, maxW int) gl.Dimensions {
			g := gtx
			g.Constraints.Max.X = maxW
			return p.text(g, th.UIFont, th.Sp(theme.Body), th.Fg, cur)
		},
		open: func(string) ([]kit.DropdownItem, int, func(int)) {
			items := []kit.DropdownItem{
				{Btn: p.btn("pick:council.send_verdict:true"), Label: "Send to the tab's agent", Sub: "Queued as pitwall send does. The default."},
				{Btn: p.btn("pick:council.send_verdict:false"), Label: "Hold until I send it", Sub: "Send it later from the Council tab or with --send."},
			}
			return items, sel, func(i int) {
				switch i {
				case 0:
					if !c.SendVerdict {
						p.saveValue("council", "send_verdict", "true")
					}
				case 1:
					if c.SendVerdict {
						p.saveValue("council", "send_verdict", "false")
					}
				}
			}
		},
	})
}

func (p *Page) councilSitOutStepper(c config.CouncilSettings) gl.Widget {
	v := c.SitOutAt
	return p.stepperOf("council", "sit_out_at", v, 0, 100, 5, config.DefaultCouncilSitOutAt, func(n float64) {
		n = math.Round(min(100, max(0, n)))
		if n == config.DefaultCouncilSitOutAt {
			p.save("council", "sit_out_at", nil)
		} else if n != v {
			p.saveValue("council", "sit_out_at", strconv.Itoa(int(n)))
		}
	}, func(gtx gl.Context) gl.Dimensions {
		th := p.th
		label := "Off"
		if v > 0 {
			label = fmt.Sprintf("%.0f%%", v)
		}
		w := gtx.Dp(56)
		m := op.Record(gtx.Ops)
		d := p.text(gtx, th.UIFont, th.Sp(theme.Body), th.Fg, label)
		call := m.Stop()
		o := op.Offset(image.Pt((w-d.Size.X)/2, 0)).Push(gtx.Ops)
		call.Add(gtx.Ops)
		o.Pop()
		return gl.Dimensions{Size: image.Pt(w, d.Size.Y)}
	})
}

func joinAnd(names []string) string {
	switch len(names) {
	case 0:
		return ""
	case 1:
		return names[0]
	default:
		return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
	}
}

func pluralWord(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
