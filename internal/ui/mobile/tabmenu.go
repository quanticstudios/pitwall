package mobile

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"strconv"

	"gioui.org/font"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/ui/anim"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// tabMenu is the header's menu: Latest message while scrolled up, Crew when
// the tab has lanes, Screen for a
// terminal tab, Merge when green for one with a pull request, Clear merge
// alert after pitwall turned that off, Restart for a tab whose command
// exited, and Close tab, which asks for a second tap.
type tabMenu struct {
	more, scrim, latest, crew, screen, green, clear, restart, close widget.Clickable
	open, armed                                                     bool
	gone                                                            bool // the tab closed from here: the chat leaves
	pop                                                             anim.Spring
}

// tabActions reports which of the menu's actions env's tab takes.
func tabActions(env chatEnv) (restart, close bool) {
	if !env.Open || !env.Online {
		return false, false
	}
	return env.CanRestart && env.Tab.Exited, env.CanClose
}

// mergeGreen is the open tab's Merge when green, nil when the menu has
// neither the switch nor why pitwall turned it off.
func mergeGreen(env chatEnv) *remote.AutoMerge {
	am := env.Tab.AutoMerge
	if !env.Open || !env.Online || !env.CanMergeGreen || am == nil || !am.On && !am.CanOn && am.Why == "" {
		return nil
	}
	return am
}

// hasMenu reports whether the menu has anything for env's tab.
func (c *chatView) hasMenu(env chatEnv) bool {
	restart, closes := tabActions(env)
	return restart || closes || c.list.Position.BeforeEnd || screenAction(env) || c.hasCrew(env) || mergeGreen(env) != nil
}

// setMergeGreen turns the open tab's Merge when green on or off; off also
// clears why pitwall turned it off.
func (c *chatView) setMergeGreen(env chatEnv, on bool) {
	pane, tab := c.pane, env.Tab.ID
	env.Do(func(ctx context.Context, api chatAPI) error { return api.MergeWhenGreen(ctx, tab, on) }, func(err error) {
		if c.pane == pane && err != nil {
			c.cmp.note = sentence(err.Error())
		}
	})
}

// restartTab starts the exited tab's command again, once: the band says
// Restarting… until the list shows it running, or the error.
func (c *chatView) restartTab(env chatEnv) {
	if env.Do == nil || c.restarting {
		return
	}
	pane, tp := c.pane, env.Tab.Pane
	c.restarting, c.cmp.note = true, ""
	env.Do(func(ctx context.Context, api chatAPI) error { return api.Restart(ctx, tp) }, func(err error) {
		if c.pane != pane || err == nil {
			return
		}
		c.restarting, c.cmp.note = false, sentence(err.Error())
	})
}

// toggle opens or closes the menu on a tap of the title pill; the chat
// calls it before the pill is laid out, which takes its taps.
func (m *tabMenu) toggle(gtx C) {
	if m.more.Clicked(gtx) {
		m.open, m.armed = !m.open, false
	}
}

// tabMenuTaps handles the open menu's taps.
func (c *chatView) tabMenuTaps(gtx C, env chatEnv) {
	m := &c.menu
	hasCrew := c.hasCrew(env)
	restart, closes := tabActions(env)
	screen := screenAction(env)
	green := mergeGreen(env)
	if !c.hasMenu(env) || m.scrim.Clicked(gtx) {
		m.open, m.armed = false, false
		return
	}
	latest := c.list.Position.BeforeEnd
	if latest && m.latest.Clicked(gtx) {
		m.open, m.armed = false, false
		c.toEnd()
		return
	}
	if hasCrew && m.crew.Clicked(gtx) {
		m.open, m.armed = false, false
		c.sheet.open = true
		return
	}
	if screen && m.screen.Clicked(gtx) {
		m.open, m.armed = false, false
		c.scr.show()
		return
	}
	toggles := green != nil && (green.On || green.CanOn)
	alert := green != nil && !green.On && green.Why != ""
	if toggles && m.green.Clicked(gtx) && env.Do != nil {
		m.open, m.armed = false, false
		c.setMergeGreen(env, !green.On)
		return
	}
	if alert && m.clear.Clicked(gtx) && env.Do != nil {
		m.open, m.armed = false, false
		c.setMergeGreen(env, false)
		return
	}
	if restart && m.restart.Clicked(gtx) {
		m.open = false
		c.restartTab(env)
		return
	}
	if closes && m.close.Clicked(gtx) {
		if !m.armed {
			m.armed = true
		} else {
			m.open, m.armed = false, false
			pane, id := c.pane, env.Tab.ID
			env.Do(func(ctx context.Context, api chatAPI) error { return api.CloseTab(ctx, id) }, func(err error) {
				if c.pane != pane {
					return
				}
				if err != nil {
					c.cmp.note = sentence(err.Error())
					return
				}
				c.menu.gone = true
			})
		}
	}
}

// tabMenuLayout handles the menu's taps and draws it under the header at the
// right, open or on its way in or out.
func (c *chatView) tabMenuLayout(gtx C, th *theme.Theme, env chatEnv) {
	m := &c.menu
	if m.open {
		c.tabMenuTaps(gtx, env)
	}
	x := menuPop(gtx, &m.pop, m.open)
	if !m.open {
		if x == 0 {
			return
		}
		gtx = gtx.Disabled()
		defer pointer.PassOp{}.Push(gtx.Ops).Pop()
	}
	hasCrew := c.hasCrew(env)
	restart, closes := tabActions(env)
	screen := screenAction(env)
	green := mergeGreen(env)
	latest := c.list.Position.BeforeEnd
	toggles := green != nil && (green.On || green.CanOn)
	alert := green != nil && !green.On && green.Why != ""
	drawScrim(gtx, th, &m.scrim, x)
	var rows []layout.FlexChild
	if hasCrew {
		count, needs, _ := crewStatus(c.crewItems)
		rows = append(rows, layout.Rigid(func(gtx C) D {
			return crewMenuItem(gtx, th, &m.crew, count, needs)
		}))
		if latest || screen || green != nil || restart || closes {
			rows = append(rows, layout.Rigid(func(gtx C) D {
				return layout.Inset{Left: 10, Right: 10, Top: 4, Bottom: 4}.Layout(gtx, func(gtx C) D {
					sz := image.Pt(gtx.Constraints.Max.X, 1)
					paint.FillShape(gtx.Ops, th.BorderSubtle, clip.Rect{Max: sz}.Op())
					return D{Size: sz}
				})
			}))
		}
	}
	if latest {
		rows = append(rows, layout.Rigid(func(gtx C) D {
			return menuItem(gtx, th, &m.latest, 0, "latest", "Latest message", "Scroll to the end of the chat", false)
		}))
	}
	if screen {
		rows = append(rows, layout.Rigid(func(gtx C) D {
			return menuItem(gtx, th, &m.screen, 0, "screen", "Screen", "The agent's terminal as it is now", false)
		}))
	}
	if toggles {
		note := "Merge once the checks pass"
		if green.On && green.Why != "" {
			note = sentence(green.Why)
		}
		rows = append(rows, layout.Rigid(func(gtx C) D {
			return menuItem(gtx, th, &m.green, 0, "green", "Merge when green", note, green.On)
		}))
	}
	if alert {
		rows = append(rows, layout.Rigid(func(gtx C) D {
			return menuItem(gtx, th, &m.clear, 0, "clear", "Clear merge alert", sentence(green.Why), false)
		}))
	}
	if restart {
		rows = append(rows, layout.Rigid(func(gtx C) D {
			return menuItem(gtx, th, &m.restart, 0, "restart", "Restart", "Run the tab's command again", false)
		}))
	}
	if closes {
		name, note := "Close tab", "End what runs in it"
		if m.armed {
			name, note = "Tap again to close", "This ends what runs in the tab"
		}
		rows = append(rows, layout.Rigid(func(gtx C) D {
			return closeMenuItem(gtx, th, &m.close, name, note, m.armed)
		}))
	}
	rec := op.Record(gtx.Ops)
	g := gtx
	g.Constraints = layout.Exact(image.Pt(gtx.Dp(260), 0))
	g.Constraints.Max.Y = gtx.Constraints.Max.Y
	d := layout.UniformInset(6).Layout(g, func(gtx C) D {
		gtx.Constraints.Min.Y = 0
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, rows...)
	})
	call := rec.Stop()
	anchor := image.Rect(0, 0, gtx.Constraints.Max.X-gtx.Dp(8), gtx.Dp(64))
	at := kit.Place(anchor, d.Size, image.Rectangle{Max: gtx.Constraints.Max}, kit.BelowEnd, gtx.Dp(2), gtx.Dp(10))
	defer op.Offset(at).Push(gtx.Ops).Pop()
	defer popIn(gtx, x, d.Size)()
	kit.Surface(gtx, image.Rectangle{Max: d.Size}, gtx.Dp(theme.RadiusCard), kit.Floating, th.BorderStrong, th.SurfaceElevated)
	defer clip.Rect{Max: d.Size}.Push(gtx.Ops).Pop()
	// why: a tap on the panel between rows must not reach the scrim under it.
	(&widget.Clickable{}).Layout(gtx, func(gtx C) D { return D{Size: d.Size} })
	call.Add(gtx.Ops)
}

// closeMenuItem draws Close tab, switching to danger red once armed for a
// second tap instead of looking like a selected radio option.
func closeMenuItem(gtx C, th *theme.Theme, b *widget.Clickable, name, note string, armed bool) D {
	return b.Layout(gtx, func(gtx C) D {
		bg, red := th.Chip(th.Red, th.SurfaceElevated)
		titleCol := th.Fg
		if armed {
			titleCol = red
		}
		m := op.Record(gtx.Ops)
		d := layout.Inset{Left: 12, Right: 12}.Layout(gtx, func(gtx C) D {
			gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, gtx.Dp(52))
			return midFlex(gtx,
				layout.Flexed(1, func(gtx C) D {
					return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
						layout.Rigid(func(gtx C) D { return label(gtx, th, th.UIFont, 16.5, titleCol, 1, name) }),
						layout.Rigid(func(gtx C) D { return label(gtx, th, th.UIFont, 13.5, th.Muted, 1, note) }),
					)
				}),
				layout.Rigid(func(gtx C) D {
					if !armed {
						return D{}
					}
					return layout.Inset{Left: 8}.Layout(gtx, func(gtx C) D { return glyph(gtx, icAlert, 18, red) })
				}),
			)
		})
		call := m.Stop()
		fill := color.NRGBA{}
		switch {
		case b.Pressed():
			fill = theme.Mix(th.SurfaceElevated, th.Fg, 0.08)
		case armed:
			fill = bg
		}
		if fill.A > 0 {
			paint.FillShape(gtx.Ops, fill, clip.UniformRRect(image.Rectangle{Max: d.Size}, gtx.Dp(theme.RadiusPopover)).Op(gtx.Ops))
		}
		call.Add(gtx.Ops)
		return d
	})
}

// crewMenuItem draws Crew as the first item of the tab menu, with its lane
// count and an amber dot when a worker needs you.
func crewMenuItem(gtx C, th *theme.Theme, b *widget.Clickable, count, needs int) D {
	return b.Layout(gtx, func(gtx C) D {
		semantic.LabelOp(fmt.Sprintf("Crew, %d", count)).Add(gtx.Ops)
		m := op.Record(gtx.Ops)
		d := layout.Inset{Left: 12, Right: 12}.Layout(gtx, func(gtx C) D {
			gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, gtx.Dp(52))
			note := "Workers and subagents"
			noteCol := th.Muted
			if needs > 0 {
				note = fmt.Sprintf("%d needs you", needs)
				noteCol = th.Readable(th.Yellow, th.SurfaceElevated)
			}
			return midFlex(gtx,
				layout.Rigid(func(gtx C) D {
					if needs == 0 {
						return D{}
					}
					return layout.Inset{Right: 10}.Layout(gtx, func(gtx C) D { return circle(gtx, th.Yellow, 8) })
				}),
				layout.Flexed(1, func(gtx C) D {
					return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
						layout.Rigid(func(gtx C) D { return label(gtx, th, th.UIFont, 16.5, th.Fg, 1, "Crew") }),
						layout.Rigid(func(gtx C) D { return label(gtx, th, th.UIFont, 13.5, noteCol, 1, note) }),
					)
				}),
				layout.Rigid(func(gtx C) D {
					return layout.Inset{Left: 8}.Layout(gtx, func(gtx C) D {
						return label(gtx, th, weight(th.UIFont, font.Medium), 14, th.Muted, 1, strconv.Itoa(count))
					})
				}),
			)
		})
		call := m.Stop()
		if b.Pressed() {
			paint.FillShape(gtx.Ops, theme.Mix(th.SurfaceElevated, th.Fg, 0.08), clip.UniformRRect(image.Rectangle{Max: d.Size}, gtx.Dp(theme.RadiusPopover)).Op(gtx.Ops))
		}
		call.Add(gtx.Ops)
		return d
	})
}
