package sidebar

import (
	"cmp"
	"fmt"
	"image"
	"image/color"
	"math"
	"strings"
	"time"

	"gioui.org/font"
	"gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/crew"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/anim"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

const (
	hoverDelay = 500 * time.Millisecond // resting on a row before its card opens
	hoverGrace = 150 * time.Millisecond // off every row before an open card closes
)

// groupIndent moves a grouped tab's row right of its group header, about
// one icon wide, so the tree reads at a glance.
const groupIndent unit.Dp = 12

// hoverState decides which tab's card shows from the row under the pointer
// and the clock. A card opens after its delay, or hoverDelay when zero.
// While one is open, another row takes it over at once. Off the rows it
// closes after hoverGrace. A dismissed card stays closed until the pointer
// is on another row.
type hoverState struct {
	delay       time.Duration // zero uses hoverDelay
	delaySwitch bool          // require the delay again on another row
	over        string        // the row under the pointer, "" for none
	since       time.Time     // when over last changed
	blocked     string        // the row whose card was dismissed
	shown       string        // the row whose card is open
	shownAt     time.Time     // when it opened, for the fade
}

// step moves the state to now with the pointer over row over, and returns
// when it next needs a frame (zero for no need).
func (h *hoverState) step(now time.Time, over string) time.Time {
	if over != h.over {
		h.over, h.since = over, now
		if over != h.blocked {
			h.blocked = ""
		}
	}
	switch {
	case over == "":
		if h.shown == "" {
			return time.Time{}
		}
		if at := h.since.Add(hoverGrace); now.Before(at) {
			return at
		}
		h.shown = ""
	case over == h.blocked:
		h.shown = ""
	case h.shown != "" && (over == h.shown || !h.delaySwitch):
		h.shown = over
	default:
		delay := h.delay
		if delay == 0 {
			delay = hoverDelay
		}
		if at := h.since.Add(delay); now.Before(at) {
			return at
		}
		h.shown, h.shownAt = over, now
	}
	return time.Time{}
}

// dismiss closes the card and keeps it closed while the pointer stays on
// the same row.
func (h *hoverState) dismiss() {
	h.shown, h.blocked = "", h.over
}

// HideHover closes hover cards, for a key press or the window
// losing focus.
func (s *Sidebar) HideHover() {
	s.hover.dismiss()
	s.loadHover.dismiss()
	s.loadFocusKey = ""
	s.preview.hover.dismiss()
}

// hoverFrame feeds the row under the pointer to the hover state. A drag,
// an open menu or a rename hides the card; the session switcher's preview
// never shows one.
func (s *Sidebar) hoverFrame(gtx layout.Context) {
	if s.ExpandAll || s.Touch {
		return
	}
	if s.drag.kind != 0 || s.menuOpen() || s.Editing() {
		s.hover.dismiss()
	}
	over := ""
	for _, e := range s.elems {
		if r := s.rows[e.id]; e.kind == 's' && r != nil && r.hovered() {
			over = e.id
		}
		if r := s.subs[e.id]; e.kind == 'a' && r != nil && r.hovered() {
			over = e.parent // an agent's sub-row shows its tab's card
			if e.worker {
				over = e.id
			}
		}
	}
	s.radarInput(gtx)
	s.crewScroll(gtx)
	if over == "" && s.cardHover {
		over = s.hover.shown // on to the card, for its file buttons
	}
	if wake := s.hover.step(gtx.Now, over); !wake.IsZero() {
		gtx.Execute(op.InvalidateCmd{At: wake})
	}
	s.loadHoverFrame(gtx)
	if _, ok := s.loadCardActive(); ok {
		s.hover.dismiss()
	}
}

// card is what a tab's hover card shows. Lines lists which lines, in
// order: 't' title, 'e' profile, 'k' named agent role and loaded skills,
// 'f' folder, 'b' branch, 'r' its pull request, 'c'
// the PR's checks, 'g' its buttons to the agent, 'M' its Merge when green, 'x' the conflict radar,
// 'o' the worktree's ports, 's' agent state, 'd' its detail, 'm' the
// status line pitwall status set, 'l' Claude's own limit resume, 'a' each
// agent pane, 'u' token use, 'p' pane count.
type card struct {
	title, when  string
	agent        model.Provider // its mark, or a terminal glyph for ""
	face         *model.AgentFace
	faceHost     string
	faces        *FaceCache
	faceOf       func(crew.Item) (*model.AgentFace, string)
	role, skills string // named agent role and loaded skills
	group        string // the group's name
	groupColor   string // its aide color id
	path, branch string
	ports        string // the worktree's port block, "3010-3019"
	open         string // the block's ports that accept a connection, "3010 3012"
	url          string
	portBtn      *widget.Clickable
	radar        []radarEntry
	fileBtn      func(other, path string) *widget.Clickable // a radar file's button; nil draws none
	add, del     int
	conflicts    bool              // merging the branch would conflict
	pr           *model.PR         // the branch's pull request
	autoMerge    model.AutoMerge   // the tab's Merge when green
	sendFails    *widget.Clickable // Send failures to agent; nil draws none
	sendNotes    *widget.Clickable // Send review comments to agent; nil draws none
	act          *model.Activity
	quiet        string // QuietText of the activity
	resume       string // who continues after a usage limit
	detail       string
	status       string // the tab's status line
	profile      string
	agents       []model.AgentPane // with two or more, each one
	usage        string            // UsageText of the tab's agents
	panes        int
	driver       string      // its chat's model at its effort, "Opus medium"
	crew         []crew.Item // an orchestrator's child tabs and subagents
	now          time.Time   // the crew's axis ends here
	agentOf      func(crew.Item) model.Provider
	maxH         int       // the tallest the card may be, 0 for any: the crew's lanes, else the card, scroll past it
	crewY        int       // how far the crew's lanes, or the card, are scrolled
	crewOut      *crewPort // where drawCard put what scrolls; nil for not wanted
}

// crewPort is what scrolls in a card, its crew lanes or the whole card,
// and how far.
type crewPort struct {
	r   image.Rectangle
	max int
}

func (c card) lines() string {
	out := "t"
	if c.profile != "" {
		out += "e"
	}
	if c.role != "" || c.skills != "" {
		out += "k"
	}
	if c.group != "" || c.path != "" {
		out += "f"
	}
	if c.branch != "" {
		out += "b"
	}
	if c.pr != nil {
		out += "r"
		if c.pr.State == model.PROpen && c.pr.Reason != "" {
			out += "y"
		}
		if c.pr.State == model.PROpen && len(c.pr.Checks) > 0 {
			out += "c"
		}
		if c.sendFails != nil || c.sendNotes != nil {
			out += "g"
		}
	}
	if MergeGreenText(c.autoMerge) != "" {
		out += "M"
	}
	if len(c.radar) > 0 {
		out += "x"
	}
	if c.ports != "" {
		out += "o"
	}
	if c.act != nil || c.driver != "" {
		out += "s"
		if c.detail != "" {
			out += "d"
		}
	}
	if c.status != "" {
		out += "m"
	}
	if c.resume != "" {
		out += "l"
	}
	if len(c.agents) > 1 {
		out += "a"
	}
	if c.usage != "" {
		out += "u"
	}
	if c.panes > 1 {
		out += "p"
	}
	if len(c.crew) > 0 {
		out += "w"
	}
	return out
}

// cardFor collects tab ws's card from the frame's view.
func cardFor(v *view, ws model.Workspace) card {
	c := card{title: Title(ws), when: relTime(v.now, ws.UpdatedAt), agent: v.agent[ws.ID],
		path: model.ShortPath(v.st.LivePath(ws)), branch: ws.Branch, ports: ws.Ports.String(), open: strings.Trim(fmt.Sprint(v.st.Listening[ws.ID]), "[]")}
	c.profile = ws.Profile
	c.role = ws.Lane.Agent
	c.face = FaceFor(v.st, ws.Lane.Agent, ws.Lane.Face)
	if len(ws.Lane.Skills) > 0 {
		c.skills = strings.Join(ws.Lane.Skills, ", ")
	}
	if g := v.groupOf(ws.ID); g != "" {
		for _, p := range v.st.Projects {
			if p.ID == g {
				c.group, c.groupColor = p.Name, p.Color
			}
		}
	}
	if st, ok := v.st.Stats[ws.ID]; ok && c.branch != "" {
		c.add, c.del = st.Additions, st.Deletions
		c.conflicts = st.MergeStatus == model.MergeConflicts
	}
	if aps := v.agents[ws.ID]; len(aps) > 0 {
		c.agents = make([]model.AgentPane, len(aps))
		for i, ap := range aps {
			if ap.Activity != nil {
				a := v.st.AwaitPR(*ap.Activity)
				ap.Activity = &a
			}
			c.agents[i] = ap
		}
	}
	for _, ap := range v.st.AgentPanes(ws) {
		if ap.Activity != nil && ap.Activity.AutoContinues {
			c.resume = "Claude will continue on its own"
		}
	}
	c.autoMerge = ws.AutoMerge
	if pr, ok := v.st.PRs[ws.ID]; ok && c.branch != "" {
		c.pr = &pr
	}
	if a := v.rowActivity(ws.ID); a != nil {
		c.act, c.detail, c.quiet = a, clampDetail(cmp.Or(a.Repeating, a.Detail)), QuietText(v.now, a)
		// A pill on the row may cut its option short.
		if a.State == model.StateAwaitingInput && len(a.Buttons) > 0 {
			c.detail = clampDetail(a.Detail + " " + strings.Join(a.Buttons, " / "))
		}
	}
	c.status = ws.Status
	c.radar = radarEntries(v, ws)
	for _, p := range v.st.Panes {
		if p.WorkspaceID == ws.ID && ws.Council.Seat(p.ID) == nil {
			c.panes++
		}
	}
	return c
}

// detailRunes caps the detail text before layout; the card shows at most
// three lines of it anyway.
const detailRunes = 400

// clampDetail is an agent's question or detail on one line: whitespace
// runs, newlines included, become one space, and long text is cut with an
// ellipsis. The card wraps it to at most three lines.
func clampDetail(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > detailRunes {
		s = string(r[:detailRunes-1]) + "…"
	}
	return s
}

// cardWidth is the hover card's width.
const cardWidth unit.Dp = 300

// drawCard draws c with its top left at the origin, fading in by alpha,
// and returns its size.
func drawCard(gtx layout.Context, th *theme.Theme, c card, alpha float32) image.Point {
	w := gtx.Dp(cardWidth)
	padX, padY, gap := gtx.Dp(10), gtx.Dp(8), gtx.Dp(6)
	icon, iconGap := gtx.Dp(14), gtx.Dp(8)
	textX := padX + icon + iconGap
	textW := w - textX - padX
	bg := th.SurfaceElevated
	muted := theme.Mix(bg, th.Muted, 0.9)

	// Lay the lines out first to learn the height, then paint the surface
	// under them.
	m := op.Record(gtx.Ops)
	y := padY
	line := func(ic layout.Widget, body func(gtx layout.Context) layout.Dimensions) {
		g := gtx
		g.Constraints = layout.Constraints{Max: image.Pt(textW, 1<<16)}
		o := op.Offset(image.Pt(textX, y)).Push(gtx.Ops)
		d := body(g)
		o.Pop()
		lh := max(d.Size.Y, icon)
		if ic != nil {
			// The icon centers on the first line of text.
			first := min(lh, gtx.Sp(th.Sp(theme.Body)*1.5))
			o := op.Offset(image.Pt(padX, y+(first-icon)/2)).Push(gtx.Ops)
			ig := gtx
			ig.Constraints = layout.Exact(image.Pt(icon, icon))
			ic(ig)
			o.Pop()
		}
		y += lh + gap
	}
	iconOf := func(d string, col color.NRGBA) layout.Widget {
		return func(gtx layout.Context) layout.Dimensions { return drawIcon(gtx, d, icon, col, 0) }
	}
	for _, k := range c.lines() {
		switch k {
		case 'e':
			line(nil, func(gtx layout.Context) layout.Dimensions {
				return label(gtx, th, th.UIFont, th.Sp(theme.Body), muted, "Profile: "+c.profile)
			})
		case 'k':
			text := c.role
			if c.skills != "" {
				if text != "" {
					text += " · "
				}
				text += "skills: " + c.skills
			}
			line(nil, func(gtx layout.Context) layout.Dimensions {
				return wrapLabel(gtx, th, th.UIFont, th.Sp(theme.Small), muted, text, 2)
			})
		case 't':
			mark := func(gtx layout.Context) layout.Dimensions {
				if c.face != nil {
					d := gtx.Dp(Face20)
					off := op.Offset(image.Pt((icon-d)/2, (icon-d)/2)).Push(gtx.Ops)
					DrawFace(gtx, th, c.faces, c.faceHost, *c.face, c.agent, d, bg, 1)
					off.Pop()
					return layout.Dimensions{Size: image.Pt(icon, icon)}
				}
				if c.agent != "" {
					return AgentMark(gtx, c.agent, icon, th.Fg)
				}
				return drawIcon(gtx, icTerminal, icon, th.Muted, 0)
			}
			line(mark, func(gtx layout.Context) layout.Dimensions {
				tw := gtx.Constraints.Max.X
				if c.when != "" {
					tm := op.Record(gtx.Ops)
					d := label(gtx, th, th.UIFont, th.Sp(theme.Caption), muted, c.when)
					call := tm.Stop()
					o := op.Offset(image.Pt(tw-d.Size.X, (gtx.Sp(th.Sp(theme.Body)*1.5)-d.Size.Y)/2)).Push(gtx.Ops)
					call.Add(gtx.Ops)
					o.Pop()
					tw -= d.Size.X + gtx.Dp(10)
				}
				gtx.Constraints.Max.X = tw
				return wrapLabel(gtx, th, semibold(th.UIFont), th.Sp(theme.Body), th.Fg, c.title, 3)
			})
		case 'f':
			col := muted
			if c.group != "" {
				col = th.ProjectColor(c.groupColor)
			}
			line(iconOf(icFolder, col), func(gtx layout.Context) layout.Dimensions {
				// The group's name, then the path under it, broken anywhere
				// over two lines at most.
				var rows []layout.FlexChild
				if c.group != "" {
					rows = append(rows, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return hrowFit(gtx, gtx.Sp(th.Sp(theme.Body)*1.5), 0, item{w: func(gtx layout.Context) layout.Dimensions {
							return label(gtx, th, medium(th.UIFont), th.Sp(theme.Small), th.Fg, c.group)
						}})
					}))
				}
				if c.path != "" {
					rows = append(rows, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						if c.group == "" {
							gtx.Constraints.Min.Y = gtx.Sp(th.Sp(theme.Body) * 1.5) // level with the icon
						}
						return layout.W.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
							gtx.Constraints.Min = image.Point{}
							return widget.Label{MaxLines: 2, WrapPolicy: text.WrapGraphemes}.Layout(gtx, th.Shaper, th.MonoFont, th.Sp(theme.Caption), c.path, material(gtx, muted))
						})
					}))
				}
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx, rows...)
			})
		case 'b':
			line(iconOf(icGitBranch, th.Purple), func(gtx layout.Context) layout.Dimensions {
				items := []item{{shrink: true, w: func(gtx layout.Context) layout.Dimensions {
					return label(gtx, th, th.MonoFont, th.Sp(theme.Caption), theme.Mix(bg, th.Fg, 0.85), c.branch)
				}}}
				if c.add > 0 || c.del > 0 {
					items = append(items, item{w: func(gtx layout.Context) layout.Dimensions {
						return label(gtx, th, semibold(th.UIFont), th.Sp(theme.Caption), th.Readable(th.Green, bg), fmt.Sprintf("+%d", c.add))
					}}, item{w: func(gtx layout.Context) layout.Dimensions {
						return label(gtx, th, semibold(th.UIFont), th.Sp(theme.Caption), th.Readable(th.Red, bg), fmt.Sprintf("-%d", c.del))
					}})
				}
				if c.conflicts {
					items = append(items, item{w: func(gtx layout.Context) layout.Dimensions {
						return label(gtx, th, th.UIFont, th.Sp(theme.Caption), th.Readable(th.Red, bg), "Merge conflicts")
					}})
				}
				return hrowFit(gtx, gtx.Sp(th.Sp(theme.Body)*1.5), gtx.Dp(6), items...)
			})
		case 'r':
			line(iconOf(icGitPullRequest, PRColor(th, *c.pr)), func(gtx layout.Context) layout.Dimensions {
				return hrowFit(gtx, gtx.Sp(th.Sp(theme.Body)*1.5), 0, item{shrink: true, w: func(gtx layout.Context) layout.Dimensions {
					return label(gtx, th, medium(th.UIFont), th.Sp(theme.Small), theme.Mix(bg, th.Fg, 0.85), PRSummary(*c.pr))
				}})
			})
		case 'y':
			y -= gap / 2
			col := theme.Mix(bg, th.Fg, 0.8)
			if c.pr.Reason == model.ReasonReady {
				col = th.Readable(th.Green, bg)
			}
			line(nil, func(gtx layout.Context) layout.Dimensions {
				return label(gtx, th, th.UIFont, th.Sp(theme.Small), col, ReasonText(*c.pr))
			})
		case 'M':
			icon, col := icGitMerge, th.Green
			if !c.autoMerge.On {
				icon, col = icCircleAlert, th.Red
			}
			line(iconOf(icon, col), func(gtx layout.Context) layout.Dimensions {
				return wrapLabel(gtx, th, th.UIFont, th.Sp(theme.Small), theme.Mix(bg, th.Fg, 0.85), MergeGreenText(c.autoMerge), 4)
			})
		case 'c':
			// The checks belong to the PR above them, closer together.
			checks := c.pr.Checks
			if len(checks) > maxChecks {
				checks = checks[:maxChecks-1]
			}
			for _, ch := range checks {
				y -= gap / 2
				dot := func(gtx layout.Context) layout.Dimensions {
					d := gtx.Dp(6)
					o := op.Offset(image.Pt((icon-d)/2, (icon-d)/2)).Push(gtx.Ops)
					paint.FillShape(gtx.Ops, CheckColor(th, ch.State), clip.Ellipse{Max: image.Pt(d, d)}.Op(gtx.Ops))
					o.Pop()
					return layout.Dimensions{Size: image.Pt(icon, icon)}
				}
				line(dot, func(gtx layout.Context) layout.Dimensions {
					return hrow(gtx, gtx.Sp(th.Sp(theme.Small)*1.4), gtx.Dp(8),
						item{shrink: true, w: func(gtx layout.Context) layout.Dimensions {
							return label(gtx, th, th.UIFont, th.Sp(theme.Small), theme.Mix(bg, th.Fg, 0.8), ch.Name)
						}},
						item{right: true, w: func(gtx layout.Context) layout.Dimensions {
							return label(gtx, th, th.UIFont, th.Sp(theme.Caption), CheckColor(th, ch.State), checkText(ch.State))
						}})
				})
			}
			if n := len(c.pr.Checks) - len(checks); n > 0 {
				y -= gap / 2
				line(nil, func(gtx layout.Context) layout.Dimensions {
					return label(gtx, th, th.UIFont, th.Sp(theme.Caption), muted, fmt.Sprintf("and %d more", n))
				})
			}
		case 'g':
			for _, b := range []struct {
				c          *widget.Clickable
				icon, text string
			}{{c.sendFails, icCircleAlert, "Send failures to agent"}, {c.sendNotes, icMessage, "Send review comments to agent"}} {
				if b.c == nil {
					continue
				}
				col := theme.Mix(bg, th.Fg, 0.85)
				if b.c.Hovered() {
					col = th.Fg
				}
				line(iconOf(b.icon, muted), func(gtx layout.Context) layout.Dimensions {
					return clickable(gtx, b.c, func(gtx layout.Context) layout.Dimensions {
						return hrowFit(gtx, gtx.Sp(th.Sp(theme.Body)*1.5), 0, item{shrink: true, w: func(gtx layout.Context) layout.Dimensions {
							return label(gtx, th, medium(th.UIFont), th.Sp(theme.Small), col, b.text)
						}})
					})
				})
			}
		case 'x':
			for _, e := range c.radar {
				col, _ := radarColor(th, []model.Overlap{e.o})
				line(iconOf(icTriangleAlert, col), func(gtx layout.Context) layout.Dimensions {
					return radarBody(gtx, th, bg, e, c.fileBtn)
				})
			}
		case 'o':
			line(iconOf(icPlug, muted), func(gtx layout.Context) layout.Dimensions {
				items := []item{{w: func(gtx layout.Context) layout.Dimensions {
					return label(gtx, th, th.UIFont, th.Sp(theme.Small), muted, "Ports")
				}}, {w: func(gtx layout.Context) layout.Dimensions {
					return label(gtx, th, th.MonoFont, th.Sp(theme.Caption), theme.Mix(bg, th.Fg, 0.85), c.ports)
				}}}
				if c.open != "" {
					items = append(items, item{w: func(gtx layout.Context) layout.Dimensions {
						return label(gtx, th, th.MonoFont, th.Sp(theme.Caption), th.Readable(th.Green, bg), "open "+c.open)
					}})
				}
				return hrowFit(gtx, gtx.Sp(th.Sp(theme.Body)*1.5), gtx.Dp(6), items...)
			})
			if c.url != "" {
				line(nil, func(gtx layout.Context) layout.Dimensions {
					return clickable(gtx, c.portBtn, func(gtx layout.Context) layout.Dimensions {
						return label(gtx, th, th.UIFont, th.Sp(theme.Caption), th.Readable(th.Blue, bg), strings.TrimPrefix(c.url, "http://"))
					})
				})
			}
		case 's':
			var m stateMark
			var dot layout.Widget
			if c.act != nil {
				m = markOf(th, *c.act)
				m.pulses = false // static mark in the hover card
				dot = func(gtx layout.Context) layout.Dimensions {
					d := gtx.Dp(6)
					o := op.Offset(image.Pt((icon-d)/2, (icon-d)/2)).Push(gtx.Ops)
					stateDot(gtx, m, bg, 0)
					o.Pop()
					return layout.Dimensions{Size: image.Pt(icon, icon)}
				}
			}
			line(dot, func(gtx layout.Context) layout.Dimensions {
				var items []item
				if c.act != nil {
					items = append(items, item{w: func(gtx layout.Context) layout.Dimensions {
						return label(gtx, th, semibold(th.UIFont), th.Sp(theme.Small), th.Readable(m.dot, bg), m.word)
					}})
				}
				if c.quiet != "" {
					items = append(items, item{w: func(gtx layout.Context) layout.Dimensions {
						return label(gtx, th, th.UIFont, th.Sp(theme.Small), muted, c.quiet)
					}})
				}
				if c.driver != "" {
					d := c.driver
					if len(items) > 0 {
						d = "· " + d
					}
					items = append(items, item{shrink: true, w: func(gtx layout.Context) layout.Dimensions {
						return label(gtx, th, th.UIFont, th.Sp(theme.Small), muted, d)
					}})
				}
				return hrowFit(gtx, gtx.Sp(th.Sp(theme.Body)*1.5), gtx.Dp(6), items...)
			})
		case 'd':
			y -= gap / 2 // the detail belongs to the state above it
			line(nil, func(gtx layout.Context) layout.Dimensions {
				return detailLabel(gtx, th, theme.Mix(bg, th.Fg, 0.8), c.detail)
			})
		case 'm':
			line(iconOf(icMessage, muted), func(gtx layout.Context) layout.Dimensions {
				return wrapLabel(gtx, th, th.UIFont, th.Sp(theme.Small), theme.Mix(bg, th.Fg, 0.8), c.status, 2)
			})
		case 'l':
			line(nil, func(gtx layout.Context) layout.Dimensions {
				return wrapLabel(gtx, th, th.UIFont, th.Sp(theme.Small), muted, c.resume, 2)
			})
		case 'a':
			for _, ap := range c.agents {
				mark := func(gtx layout.Context) layout.Dimensions { return AgentMark(gtx, paneAgent(ap), icon, th.Fg) }
				line(mark, func(gtx layout.Context) layout.Dimensions {
					items := []item{{shrink: true, w: func(gtx layout.Context) layout.Dimensions {
						return label(gtx, th, th.UIFont, th.Sp(theme.Small), theme.Mix(bg, th.Fg, 0.85), paneTitle(ap))
					}}}
					if a := ap.Activity; a != nil {
						m := markOf(th, *a)
						items = append(items, item{right: true, w: func(gtx layout.Context) layout.Dimensions {
							return label(gtx, th, semibold(th.UIFont), th.Sp(theme.Caption), th.Readable(m.dot, bg), m.word)
						}})
					}
					return hrow(gtx, gtx.Sp(th.Sp(theme.Body)*1.5), gtx.Dp(8), items...)
				})
			}
		case 'u':
			line(iconOf(icGauge, muted), func(gtx layout.Context) layout.Dimensions {
				return hrowFit(gtx, gtx.Sp(th.Sp(theme.Body)*1.5), 0, item{shrink: true, w: func(gtx layout.Context) layout.Dimensions {
					return label(gtx, th, th.UIFont, th.Sp(theme.Small), theme.Mix(bg, th.Fg, 0.8), c.usage)
				}})
			})
		case 'w':
			// The crew spans the card under a hairline, as in Crew.
			y += gap / 2
			paint.FillShape(gtx.Ops, th.Border, clip.Rect(image.Rect(padX, y, w-padX, y+max(1, gtx.Dp(1)))).Op())
			y += gap + gtx.Dp(1)
			g := gtx
			g.Constraints = layout.Constraints{Max: image.Pt(w-2*padX, 1<<16)}
			o := op.Offset(image.Pt(padX, y)).Push(gtx.Ops)
			d := label(g, th, th.UIFont, th.Sp(theme.Caption), muted, crewTitle(c.crew))
			o.Pop()
			y += d.Size.Y + gap/2
			// The crew is the card's last line: past maxH its lanes scroll,
			// or, with no room left for a lane, the whole card does.
			full, view := len(c.crew)*gtx.Dp(miniLaneH), len(c.crew)*gtx.Dp(miniLaneH)
			if room := c.maxH - y - padY; c.maxH > 0 && room >= gtx.Dp(miniLaneH) {
				view = min(full, room)
			}
			scroll := min(max(c.crewY, 0), full-view)
			if c.crewOut != nil {
				*c.crewOut = crewPort{r: image.Rect(padX, y, w-padX, y+view), max: full - view}
			}
			cl := clip.Rect(image.Rect(0, y, w, y+view)).Push(gtx.Ops)
			o = op.Offset(image.Pt(padX, y-scroll)).Push(gtx.Ops)
			drawMiniCrewFaces(g, th, bg, c.crew, c.agentOf, c.faces, c.faceOf, c.now)
			o.Pop()
			cl.Pop()
			y += view + gap
		case 'p':
			line(iconOf(projectIcon("layers"), muted), func(gtx layout.Context) layout.Dimensions {
				return hrowFit(gtx, gtx.Sp(th.Sp(theme.Body)*1.5), 0, item{w: func(gtx layout.Context) layout.Dimensions {
					return label(gtx, th, th.UIFont, th.Sp(theme.Small), muted, fmt.Sprintf("%d panes", c.panes))
				}})
			})
		}
	}
	body := m.Stop()
	size := image.Pt(w, y-gap+padY)
	scroll := 0
	if c.maxH > 0 && size.Y > c.maxH {
		// Taller than the window even with one crew lane: the card scrolls.
		over := size.Y - c.maxH
		scroll, size.Y = min(max(c.crewY, 0), over), c.maxH
		if c.crewOut != nil {
			*c.crewOut = crewPort{r: image.Rectangle{Max: size}, max: over}
		}
	}

	fade := paint.PushOpacity(gtx.Ops, alpha)
	rect := image.Rectangle{Max: size}
	r := gtx.Dp(theme.RadiusPopover)
	kit.Surface(gtx, rect.Inset(-1), r+1, kit.Raised, theme.Mix(th.Border, th.Fg, 0.08), bg)

	cl := clip.Rect(rect).Push(gtx.Ops)
	o := op.Offset(image.Pt(0, -scroll)).Push(gtx.Ops)
	body.Add(gtx.Ops)
	o.Pop()
	cl.Pop()
	fade.Pop()
	return size
}

// wrapLabel draws txt wrapped to at most lines lines, the last one cut with
// an ellipsis.
func wrapLabel(gtx layout.Context, th *theme.Theme, f font.Font, size unit.Sp, c color.NRGBA, txt string, lines int) layout.Dimensions {
	gtx.Constraints.Min = image.Point{}
	return widget.Label{MaxLines: lines, WrapPolicy: text.WrapHeuristically}.Layout(gtx, th.Shaper, f, size, txt, material(gtx, c))
}

// detailLabel is an agent's question or detail in the card: 12sp, at most
// three lines.
func detailLabel(gtx layout.Context, th *theme.Theme, c color.NRGBA, txt string) layout.Dimensions {
	return wrapLabel(gtx, th, th.UIFont, th.Sp(theme.Small), c, txt, 3)
}

// drawHover draws the open card beside the sidebar of width w, its top
// holds reports whether the pointer on card c keeps it open: it has
// something to click, a dev-server URL included, or crew to scroll.
func (c card) holds(port crewPort) bool {
	return len(c.radar) > 0 || c.sendFails != nil || c.sendNotes != nil || len(c.crew) > 0 || port.max > 0 || c.url != ""
}

// level with the hovered row (cardY) and kept inside the height h.
func (s *Sidebar) drawHover(gtx layout.Context, v *view, w, h int) {
	id := s.hover.shown
	if id == "" || s.cardAt != id {
		return
	}
	var ws *model.Workspace
	for i := range v.st.Workspaces {
		if v.st.Workspaces[i].ID == id {
			ws = &v.st.Workspaces[i]
		}
	}
	if ws == nil {
		return
	}
	alpha := anim.At(gtx, s.hover.shownAt, anim.Fade)
	// Record once to learn the height, then place it.
	m := op.Record(gtx.Ops)
	c := cardFor(v, *ws)
	c.faces = s.faceCache()
	c.faceHost = s.faceHost(ws.ID)
	c.faceOf = func(it crew.Item) (*model.AgentFace, string) {
		if it.Worker == nil {
			return nil, ""
		}
		if w := v.st.Workspace(it.Worker.ID); w != nil {
			return FaceFor(v.st, w.Lane.Agent, w.Lane.Face), s.faceHost(w.ID)
		}
		return nil, ""
	}
	c.url, c.portBtn = s.devURL(*ws), &s.cardPort
	s.cardURL = c.url
	if n := s.tabNumber(ws.ID); n != "" && s.hostOf(ws.ID) != "" {
		c.path = "tab " + n + " · " + c.path // pitwall ls on that host numbers it so
	}
	if p := s.Profiles[ws.Profile]; p.Label != "" {
		c.profile = p.Label
	}
	if s.Usage != nil {
		if u := s.Usage(ws.ID); u != nil {
			c.usage = cardUsage(*u, s.ShowCost)
		}
	}
	c.fileBtn = s.fileButton
	s.cardCrew(v, *ws, &c)
	if s.crewFor != id {
		s.crewFor, s.crewY = id, 0
	}
	var port crewPort
	c.maxH, c.crewY, c.crewOut = s.bounds().Dy()-2*gtx.Dp(8), s.crewY, &port
	if failures, review := SendBlocked(v.st, *ws, s.GH); c.pr != nil {
		if failures == "" {
			c.sendFails = &s.cardFails
		}
		if review == "" && c.pr.Review == model.ReviewChanges {
			c.sendNotes = &s.cardNotes
		}
	}
	size := drawCard(gtx, v.th, c, alpha)
	s.crewMax = port.max
	if c.holds(port) {
		// The pointer on the card keeps it open for its buttons and its
		// crew's scroll; the area passes presses on to them.
		pass := pointer.PassOp{}.Push(gtx.Ops)
		a := clip.Rect{Max: size}.Push(gtx.Ops)
		event.Op(gtx.Ops, &s.cardTag)
		a.Pop()
		if port.max > 0 {
			a = clip.Rect(port.r).Push(gtx.Ops)
			event.Op(gtx.Ops, &s.crewTag)
			a.Pop()
		}
		pass.Pop()
	}
	call := m.Stop()
	row := image.Rect(0, s.cardY, w, s.cardY+rowHeight(gtx, v.th))
	defer op.Offset(kit.Place(row, size, s.bounds(), kit.Beside, gtx.Dp(6), gtx.Dp(8))).Push(gtx.Ops).Pop()
	op.Defer(gtx.Ops, call)
}

// crewScroll scrolls the open card's crew lanes, or the whole card, by
// the wheel, within what the last frame could not fit.
func (s *Sidebar) crewScroll(gtx layout.Context) {
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: &s.crewTag, Kinds: pointer.Scroll,
			ScrollY: pointer.ScrollRange{Min: -s.crewY, Max: s.crewMax - s.crewY}})
		if !ok {
			return
		}
		if e, ok := ev.(pointer.Event); ok {
			s.crewY = min(max(s.crewY+int(math.Round(float64(e.Scroll.Y))), 0), s.crewMax)
		}
	}
}

// cardCrew fills an orchestrator's crew and its chat's model into c:
// the tabs ws started, and the subagents of the feed CrewFeed gives. A
// tab that started none gets neither.
func (s *Sidebar) cardCrew(v *view, ws model.Workspace, c *card) {
	if len(v.st.WorkRail(ws.ID, nil)) == 0 {
		return // not an orchestrator: read no feed for it
	}
	var feed *flow.Feed
	if s.CrewFeed != nil {
		feed = s.CrewFeed(ws.ID)
	}
	if c.crew = crewOf(v.st, ws, feed, v.now); len(c.crew) == 0 {
		return
	}
	c.now = v.now
	c.agentOf = func(it crew.Item) model.Provider {
		if it.Worker == nil {
			return "" // a subagent: its state's dot
		}
		return v.agent[it.Worker.ID]
	}
	id, effort := "", ""
	for _, ch := range v.st.Chats {
		if ws.Chat != "" && ch.ID == ws.Chat && ch.Model != "" {
			id, effort = ch.Model, ch.Effort
		}
	}
	if id == "" && feed != nil {
		id = feed.Usage.Model // a terminal orchestrator: its transcript's latest
	}
	c.driver = id
	if id != "" && s.DriverLabel != nil {
		c.driver = s.DriverLabel(id, effort)
	}
}

// HoverTimer is a tab row's hover card timing for other views' cards:
// open after resting on a target, switch at once while open, close after
// a grace off every target.
type HoverTimer struct{ h hoverState }

// Step moves the timer to now with the pointer over target ("" for none)
// and returns when it next needs a frame (zero for no need).
func (t *HoverTimer) Step(now time.Time, over string) time.Time { return t.h.step(now, over) }

// Shown is the target whose card is open, "" for none.
func (t *HoverTimer) Shown() string { return t.h.shown }

// Dismiss closes the card until the pointer moves to another target.
func (t *HoverTimer) Dismiss() { t.h.dismiss() }
