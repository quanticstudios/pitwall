package mobile

import (
	"cmp"
	"context"
	"image"
	"image/color"
	"slices"
	"strconv"
	"strings"
	"time"

	"gioui.org/font"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/crew"
	graph "github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/phone"
	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/ui/chatin"
	uifleet "github.com/quanticstudios/pitwall/internal/ui/fleet"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// The message windows the sheet's dropdown offers, as the API names them.
var fleetWindows = [...]struct{ label, api string }{{"Off", ""}, {"Live, last 15 min", "live"}, {"Today", "today"}}

// fleetPage is how many messages one read asks for.
const fleetPage = 20

// fleetSheet is a worker's detail sheet on the Fleet screen.
type fleetSheet struct {
	lane     string
	scrim    widget.Clickable
	body     widget.Clickable
	closeBtn widget.Clickable
	list     layout.List
	// cv holds the Crew drawer's state for the worker's answers, peek,
	// message box, Open chat and Kill, which the sheet reuses.
	cv          chatView
	openBtn     widget.Clickable // Open chat, when the orchestrator's Crew lacks the worker
	askBtn      widget.Clickable // Ask for status on a silent worker
	askBusy     bool
	askFeedback string
	askErr      bool

	winBtn  widget.Clickable // the messages dropdown
	winOpen bool
	winRows [len(fleetWindows)]widget.Clickable
	win     int // index into fleetWindows; 0 is Off
	msgs    []model.FleetMessage
	next    string
	loading bool
	msgErr  string
	more    widget.Clickable
	pages   int // how far the reader paged in this window

	crewBtns map[string]*widget.Clickable
	feed     *flow.Feed
	feedPane string
}

func (s *fleetSheet) crewBtn(id string) *widget.Clickable {
	if s.crewBtns == nil {
		s.crewBtns = map[string]*widget.Clickable{}
	}
	c := s.crewBtns[id]
	if c == nil {
		c = new(widget.Clickable)
		s.crewBtns[id] = c
	}
	return c
}

// fleetFetch reads a page of workspace's messages on machine, through the
// test's fetch when set.
func (a *App) fleetFetch(machine, window, workspace, cursor string, done func(remote.FleetPage, error)) {
	if f := a.fleetUI.fetch; f != nil {
		f(machine, window, workspace, cursor, done)
		return
	}
	var page remote.FleetPage
	a.do(machine, func(ctx context.Context, c *phone.Client) error {
		var err error
		page, err = c.FleetMessages(ctx, window, workspace, cursor, fleetPage)
		return err
	}, func(err error) { done(page, err) })
}

// loadMessages reads the window's first page, or Load more's next page.
func (a *App) loadMessages(machine string, l *graph.Lane, more bool) {
	s := &a.fleetUI.sheet
	if s.win == 0 || l.Workspace == "" {
		return
	}
	if more {
		a.readFleetMessages(machine, l.Workspace, s.next, s.pages+1, 1)
	} else {
		a.readFleetMessages(machine, l.Workspace, "", 1, 1)
	}
}

// refreshFleetMessages rereads the pages the reader had opened. If the reader
// reached the end, keep paging to the new end to recover missed messages.
func (a *App) refreshFleetMessages(machine string) {
	v := &a.fleetUI
	if v.sel == "" || v.sheet.win == 0 {
		return
	}
	lm, l, _ := findLane(a.fleetSnaps, v.sel)
	if l == nil || l.Workspace == "" || (machine != "" && lm != machine) {
		return
	}
	pages := max(1, v.sheet.pages)
	if v.sheet.pages > 0 && v.sheet.next == "" {
		pages = -1
	}
	a.readFleetMessages(lm, l.Workspace, "", 1, pages)
}

func (a *App) readFleetMessages(machine, workspace, cursor string, page, remaining int) {
	v, s := &a.fleetUI, &a.fleetUI.sheet
	v.request++
	request, lane := v.request, v.sel
	s.loading, s.msgErr = true, ""
	a.fleetFetch(machine, fleetWindows[s.win].api, workspace, cursor, func(p remote.FleetPage, err error) {
		if v.sel != lane || v.request != request {
			return
		}
		s.loading = false
		if err != nil {
			s.msgErr = sentence(err.Error())
			return
		}
		for _, m := range p.Messages {
			s.add(m)
		}
		if p.Next != "" && remaining != 1 {
			a.readFleetMessages(machine, workspace, p.Next, page+1, remaining-1)
			return
		}
		s.next, s.pages = p.Next, page
	})
}

// add puts m in send order and keeps completed deliveries over queued snapshots.
func (s *fleetSheet) add(m model.FleetMessage) {
	i, found := slices.BinarySearchFunc(s.msgs, m, func(a, b model.FleetMessage) int {
		if c := a.At.Compare(b.At); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Seq, b.Seq); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	if !found {
		s.msgs = slices.Insert(s.msgs, i, m)
	} else if s.msgs[i].State != model.FleetDelivered && s.msgs[i].State != model.FleetDropped {
		s.msgs[i] = m
	}
}

// fleetMessage takes a message off machine's stream into the open sheet
// when it is about its worker and its window shows messages.
func (a *App) fleetMessage(machine string, m model.FleetMessage) {
	v := &a.fleetUI
	if v.sel == "" || v.sheet.win == 0 {
		return
	}
	lm, l, _ := findLane(a.fleetSnaps, v.sel)
	if l == nil || lm != machine || l.Workspace == "" || (m.From.Workspace != l.Workspace && m.To.Workspace != l.Workspace) {
		return
	}
	v.sheet.add(m)
}

// shownMessages are the messages the window shows at now: Live keeps the
// last 15 minutes.
func (s *fleetSheet) shownMessages(now time.Time) []model.FleetMessage {
	switch fleetWindows[s.win].api {
	case "":
		return nil
	case "live":
		first, _ := slices.BinarySearchFunc(s.msgs, now.Add(-15*time.Minute), func(m model.FleetMessage, since time.Time) int {
			return m.At.Compare(since)
		})
		return s.msgs[first:]
	default:
		return s.msgs
	}
}

// fleetFeedPane is the selected worker's pane on its paired machine.
func (a *App) fleetFeedPane() (machine, pane string) {
	if a.fleet == nil || a.fleetUI.sel == "" {
		return "", ""
	}
	machine, l, _ := findLane(a.fleetSnaps, a.fleetUI.sel)
	if l == nil || l.Workspace == "" {
		return "", ""
	}
	_, tab, _ := a.fleet.Tab(l.Workspace)
	return machine, tab.Pane
}

func (a *App) fleetCrew(gtx C, l *graph.Lane, now time.Time) []graph.Crew {
	_, pane := a.fleetFeedPane()
	s := &a.fleetUI.sheet
	if pane == "" || pane != s.feedPane || s.feed == nil {
		return l.Crew
	}
	items := crew.BuildItems(nil, s.feed, now)
	if exp := crew.NextExpiry(items, now); !exp.IsZero() {
		gtx.Execute(op.InvalidateCmd{At: exp})
	}
	out := slices.Clone(l.Crew)
	for _, it := range items {
		out = append(out, graph.Crew{ID: it.Key, Name: it.Name, State: it.State, Subagent: true})
	}
	return out
}

// fleetWorker is the open worker's Crew item and raw row in its
// orchestrator's tab, the chat env for that tab's machine, and whether
// the orchestrator's Crew has it.
func (a *App) fleetWorker(gtx C, machine string, l *graph.Lane, now time.Time) (crew.Item, chatEnv, bool) {
	s := &a.fleetUI.sheet
	lk := a.links[machine]
	_, t, ok := a.fleet.Tab(l.Owner)
	if lk == nil || !ok || l.Workspace == "" {
		return crew.Item{}, chatEnv{}, false
	}
	env := a.envFor(lk, t, true)
	if a.fleetUI.do != nil {
		env.Do = a.fleetUI.do
	}
	env.Now = gtx.Now
	if env.Now.IsZero() {
		env.Now = now
	}
	s.cv.refreshCrew(gtx, env)
	id := localID(machine, l.Workspace)
	for _, it := range s.cv.crewItems {
		if it.Worker != nil && it.Worker.ID == id {
			return it, env, true
		}
	}
	return crew.Item{}, env, false
}

// fleetSheetLayout draws the open worker's sheet over the Fleet screen.
func (a *App) fleetSheetLayout(gtx C, now time.Time) {
	th, v := a.th, &a.fleetUI
	s := &v.sheet
	machine, l, base := findLane(a.fleetSnaps, v.sel)
	if l == nil || s.scrim.Clicked(gtx) || s.closeBtn.Clicked(gtx) {
		a.closeFleetSheet()
		return
	}
	it, env, found := a.fleetWorker(gtx, machine, l, now)
	var lu *crewLaneUI
	if found {
		lu = s.cv.sheet.syncAsk(it, s.cv.rawWorker(it.Worker.ID))
		lu.open = true
		s.cv.handleCrewLaneClicks(gtx, env, it, lu)
		if it.State != model.LaneNeedsYou {
			s.cv.maybeFetchPeek(env, it, lu, now)
		}
	} else {
		s.cv.sheet.lanes = nil
		if s.openBtn.Clicked(gtx) && l.Workspace != "" {
			a.openWorker(machine, localID(machine, l.Workspace))
		}
	}
	lk := a.links[machine]
	canAsk := l.Silent && l.Workspace != "" && lk != nil && lk.online && lk.hello.AskStatus
	if s.askBtn.Clicked(gtx) && canAsk && !s.askBusy {
		s.askBusy, s.askFeedback, s.askErr = true, "Sending…", false
		laneID, tabID := l.ID, localID(machine, l.Workspace)
		call := func(ctx context.Context, api chatAPI) error { return api.AskStatus(ctx, tabID, "") }
		done := func(err error) {
			if a.fleetUI.sheet.lane != laneID {
				return
			}
			s.askBusy = false
			if err != nil {
				s.askFeedback, s.askErr = sentence(err.Error()), true
				return
			}
			s.askFeedback, s.askErr = "Asked for status", false
		}
		if a.fleetUI.do != nil {
			a.fleetUI.do(call, done)
		} else {
			a.do(machine, func(ctx context.Context, c *phone.Client) error { return call(ctx, c) }, done)
		}
	}
	if s.winBtn.Clicked(gtx) {
		s.winOpen = !s.winOpen
	}
	for i := range s.winRows {
		if s.winRows[i].Clicked(gtx) {
			s.winOpen = false
			if i != s.win {
				s.win = i
				s.msgs, s.next, s.msgErr, s.loading = nil, "", "", false
				s.pages = 0
				v.request++
				a.loadMessages(machine, l, false)
			}
		}
	}
	if s.more.Clicked(gtx) && s.next != "" && !s.loading {
		a.loadMessages(machine, l, true)
	}
	for _, c := range l.Crew {
		if !c.Subagent && s.crewBtn(c.ID).Clicked(gtx) {
			a.openWorker(machine, localID(machine, c.ID))
		}
	}

	ownCrew := a.fleetCrew(gtx, l, now)
	msgs := s.shownMessages(now)
	rows, msgAt := a.fleetSheetRows(machine, l, base, it, env, lu, found, canAsk, now, ownCrew, len(msgs))
	size := gtx.Constraints.Max
	s.scrim.Layout(gtx, func(gtx C) D {
		paint.FillShape(gtx.Ops, th.Scrim, clip.Rect{Max: size}.Op())
		return D{Size: size}
	})
	s.list.Axis = layout.Vertical
	gtx.Constraints = layout.Constraints{Min: image.Pt(size.X, 0), Max: image.Pt(size.X, size.Y*91/100)}
	m := op.Record(gtx.Ops)
	d := s.body.Layout(gtx, func(gtx C) D {
		return layout.Inset{Left: 14, Right: 14, Bottom: 12}.Layout(gtx, func(gtx C) D {
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(func(gtx C) D {
					return layout.Inset{Top: 6, Bottom: 2}.Layout(gtx, func(gtx C) D {
						gtx.Constraints.Min.X = gtx.Constraints.Max.X
						return layout.Center.Layout(gtx, func(gtx C) D {
							g := image.Pt(gtx.Dp(38), gtx.Dp(4))
							paint.FillShape(gtx.Ops, theme.Mix(th.SurfaceElevated, th.Fg, 0.25), clip.UniformRRect(image.Rectangle{Max: g}, g.Y/2).Op(gtx.Ops))
							return D{Size: g}
						})
					})
				}),
				layout.Rigid(func(gtx C) D {
					gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, gtx.Dp(crewHit))
					headFace := sidebar.FaceFor(nil, l.Agent, l.Face)
					return midFlex(gtx,
						layout.Rigid(func(gtx C) D {
							if headFace == nil {
								return D{}
							}
							return layout.Inset{Right: 10, Top: 4, Bottom: 4}.Layout(gtx, func(gtx C) D {
								return sidebar.DrawFace(gtx, th, &a.faces, machine, *headFace, l.Driver.Provider, gtx.Dp(sidebar.Face48), th.SurfaceElevated, 1)
							})
						}),
						layout.Rigid(func(gtx C) D {
							return label(gtx, th, weight(th.MonoFont, font.SemiBold), 14, th.Fg, 1, l.Ticket)
						}),
						layout.Rigid(layout.Spacer{Width: 8}.Layout),
						layout.Flexed(1, func(gtx C) D {
							return label(gtx, th, th.UIFont, 13, fleetSheetMuted(th), 1, a.machineName(machine))
						}),
						layout.Rigid(func(gtx C) D { return crewIconButton(gtx, th, &s.closeBtn, "x", 18, fleetSheetMuted(th)) }),
					)
				}),
				layout.Rigid(func(gtx C) D {
					return s.list.Layout(gtx, len(rows)+len(msgs), func(gtx C, i int) D {
						switch {
						case i < msgAt:
							return rows[i](gtx)
						case i < msgAt+len(msgs):
							return fleetMessageRow(gtx, th, msgs[i-msgAt], l.Workspace)
						default:
							return rows[i-len(msgs)](gtx)
						}
					})
				}),
			)
		})
	})
	call := m.Stop()
	defer op.Offset(image.Pt(0, size.Y-d.Size.Y)).Push(gtx.Ops).Pop()
	r := gtx.Dp(18)
	rect := image.Rectangle{Max: image.Pt(d.Size.X, d.Size.Y+r)}
	paint.FillShape(gtx.Ops, th.BorderStrong, clip.UniformRRect(rect, r).Op(gtx.Ops))
	paint.FillShape(gtx.Ops, th.SurfaceElevated, clip.UniformRRect(image.Rect(0, 1, rect.Max.X, rect.Max.Y), r).Op(gtx.Ops))
	call.Add(gtx.Ops)
}

// fleetSection names the sheet's sections, so tests can find them.
const (
	secTitle    = "title"
	secStage    = "stage"
	secCast     = "cast"
	secWaits    = "waits"
	secQuestion = "question"
	secWorker   = "worker"
	secMessages = "messages"
	secCrew     = "crew"
	secDriver   = "driver"
	secBranch   = "branch"
	secLands    = "lands"
)

// fleetSections are the sheet's sections for l, in order.
func fleetSections(l *graph.Lane, needs, hasCrew bool) []string {
	out := []string{secTitle, secStage}
	if len(l.Stages) > 0 || l.Agent != "" || l.Face != nil {
		out = append(out, secCast)
	}
	switch {
	case l.Queued:
		out = append(out, secWaits)
	case needs:
		out = append(out, secQuestion)
	default:
		out = append(out, secWorker)
	}
	if !l.Queued {
		out = append(out, secMessages)
	}
	if hasCrew {
		out = append(out, secCrew)
	}
	return append(out, secDriver, secBranch, secLands)
}

func (a *App) fleetSheetRows(machine string, l *graph.Lane, base string, it crew.Item, env chatEnv, lu *crewLaneUI, found, canAsk bool, now time.Time, ownCrew []graph.Crew, messageCount int) (rows []layout.Widget, messageAt int) {
	th, s := a.th, &a.fleetUI.sheet
	bg := th.SurfaceElevated
	plain := func(str string) layout.Widget {
		return func(gtx C) D { return label(gtx, th, th.UIFont, 14, th.Fg, 3, str) }
	}
	quiet := func(str string) layout.Widget {
		return func(gtx C) D { return label(gtx, th, th.UIFont, 13, fleetSheetMuted(th), 3, str) }
	}
	needs := !l.Queued && fleetNeedsYou(l)
	for _, sec := range fleetSections(l, needs, len(ownCrew) > 0) {
		switch sec {
		case secTitle:
			rows = append(rows, func(gtx C) D {
				return layout.Inset{Bottom: 4}.Layout(gtx, func(gtx C) D {
					return label(gtx, th, weight(th.UIFont, font.SemiBold), 16, th.Fg, 3, l.Title)
				})
			})
		case secStage:
			if l.Queued {
				break
			}
			cur, mark := fleetStepAt(l, now)
			meter, over := fleetMeter(l, now)
			line := fleetStateAt(l, now)
			if cur >= 0 {
				line += " · step " + strconv.Itoa(cur+1) + " of " + strconv.Itoa(len(fleetSteps))
			}
			mt := ""
			if meter != "" {
				e := int(fleetElapsed(l, now).Minutes())
				mt = strconv.Itoa(e) + " min"
				if l.Timebox > 0 {
					mt = strconv.Itoa(e) + " of " + strconv.Itoa(int(l.Timebox.Minutes())) + " min"
				}
				if l.Lane != "" {
					mt += ", " + l.Lane + " lane"
				}
				if over {
					mt += ", over its timebox"
				}
			}
			rows = append(rows, func(gtx C) D {
				return layout.Inset{Top: 4, Bottom: 6}.Layout(gtx, func(gtx C) D {
					return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
						layout.Rigid(func(gtx C) D {
							return midFlex(gtx,
								layout.Rigid(func(gtx C) D { return stepper(gtx, th, cur, mark, bg) }),
								layout.Rigid(layout.Spacer{Width: 10}.Layout),
								layout.Flexed(1, func(gtx C) D {
									return label(gtx, th, weight(th.UIFont, font.Medium), 13.5, stateColorAt(th, l, now, bg), 1, line)
								}),
							)
						}),
						layout.Rigid(func(gtx C) D {
							if mt == "" {
								return D{}
							}
							col := fleetSheetMuted(th)
							if over {
								col = th.Readable(th.Yellow, bg)
							}
							return layout.Inset{Top: 4}.Layout(gtx, func(gtx C) D { return label(gtx, th, th.UIFont, 13, col, 1, mt) })
						}),
					)
				})
			})
		case secCast:
			rows = append(rows, sheetHead(th, "Cast"))
			rows = append(rows, a.fleetCastRows(machine, l)...)
		case secWaits:
			rows = append(rows, sheetHead(th, "Queued"), plain(fleetWaits(l)))
			if l.Onto != "" {
				rows = append(rows, quiet("Starts on "+l.Onto))
			}
		case secQuestion, secWorker:
			title := "Worker"
			if sec == secQuestion {
				title = "Question"
				if l.Silent && (!found || it.State != model.LaneNeedsYou) {
					title = "Silent"
				}
			}
			rows = append(rows, sheetHead(th, title))
			if l.Silent && l.Workspace != "" {
				rows = append(rows, func(gtx C) D {
					return layout.Inset{Bottom: 8}.Layout(gtx, func(gtx C) D {
						return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
							layout.Rigid(func(gtx C) D {
								return crewActionButton(gtx, th, &s.askBtn, "Ask for status", crewBtnAccent, !canAsk || s.askBusy)
							}),
							layout.Rigid(func(gtx C) D {
								if s.askFeedback == "" {
									return D{}
								}
								col := fleetSheetMuted(th)
								if s.askErr {
									col = th.Readable(th.Red, bg)
								}
								return layout.Inset{Top: 4}.Layout(gtx, func(gtx C) D { return label(gtx, th, th.UIFont, 13, col, 2, s.askFeedback) })
							}),
						)
					})
				})
			}
			if found {
				rows = append(rows, func(gtx C) D {
					return box(gtx, th.Surface, th.BorderSubtle, 12, layout.Inset{}, func(gtx C) D {
						gtx.Constraints.Min.X = gtx.Constraints.Max.X
						return s.cv.crewLaneDrawer(gtx, th, env, it, lu, now, false)
					})
				})
			} else {
				rows = append(rows, quiet("Its orchestrator's Crew does not list it. Answer in its chat."), func(gtx C) D {
					return layout.Inset{Top: 6}.Layout(gtx, func(gtx C) D {
						return crewActionButton(gtx, th, &s.openBtn, "Open chat", crewBtnPlain, false)
					})
				})
			}
		case secMessages:
			rows = append(rows, func(gtx C) D { return a.messagesHead(gtx) })
			if s.winOpen {
				for i := range fleetWindows {
					rows = append(rows, func(gtx C) D {
						return menuRow(gtx, th, &s.winRows[i], i == s.win, func(gtx C) D {
							gtx.Constraints.Min.Y = gtx.Dp(crewHit - 10)
							return layout.W.Layout(gtx, func(gtx C) D { return label(gtx, th, th.UIFont, 14, th.Fg, 1, fleetWindows[i].label) })
						})
					})
				}
			}
			messageAt = len(rows)
			rows = a.messageFooter(rows, messageCount)
		case secCrew:
			rows = append(rows, sheetHead(th, "Its crew · "+strconv.Itoa(len(ownCrew))))
			for _, c := range ownCrew {
				rows = append(rows, a.crewRow(c))
			}
		case secDriver:
			rows = append(rows, sheetHead(th, "Driver"), plain(uifleet.DriverText(l)))
			if l.Driver.Preset != "" {
				rows = append(rows, quiet("Preset "+l.Driver.Preset))
			}
			if l.Driver.Reason != "" {
				rows = append(rows, quiet("Why: "+l.Driver.Reason))
			}
			if l.Driver.PrevModel != "" || l.Driver.PrevPreset != "" {
				was := "Respawned from " + uifleet.DriverText(&graph.Lane{Driver: graph.Driver{Model: l.Driver.PrevModel, Effort: l.Driver.PrevEffort, Preset: l.Driver.PrevPreset}})
				if l.Escalated {
					was += " after repeat red checks"
				}
				rows = append(rows, quiet(was))
			}
		case secBranch:
			br := l.Branch
			if br == "" {
				br = "No branch yet"
			}
			rows = append(rows, sheetHead(th, "Branch"), func(gtx C) D { return label(gtx, th, th.MonoFont, 13, th.Fg, 2, br) })
			if l.Additions+l.Deletions > 0 {
				rows = append(rows, quiet("+"+strconv.Itoa(l.Additions)+" −"+strconv.Itoa(l.Deletions)))
			}
		case secLands:
			rows = append(rows, sheetHead(th, "Where it lands"), plain(uifleet.Lands(l, base)))
		}
	}
	return append(rows, layout.Spacer{Height: 8}.Layout), messageAt
}

func fleetSheetMuted(th *theme.Theme) color.NRGBA {
	return th.Readable(th.Muted, th.SurfaceElevated)
}

func (a *App) fleetCastRows(machine string, l *graph.Lane) []layout.Widget {
	th := a.th
	type entry struct {
		face   model.AgentFace
		prov   model.Provider
		title  string
		detail string
		alpha  float32
	}
	var entries []entry
	if len(l.Stages) > 0 {
		for i, st := range l.Stages {
			sf := sidebar.FaceFor(nil, st.Agent, st.Face)
			if sf == nil {
				continue
			}
			prov := st.Provider
			if prov == "" && !l.Queued && i == l.StageIndex {
				prov = l.Driver.Provider
			}
			var parts []string
			if st.Model != "" {
				parts = append(parts, chatin.DriverLabel(st.Model, ""))
			} else if st.Driver != "" {
				parts = append(parts, st.Driver)
			} else if !l.Queued && i == l.StageIndex {
				if d := uifleet.DriverText(l); d != "" {
					parts = append(parts, d)
				}
			}
			switch {
			case !st.StartedAt.IsZero() && !st.FinishedAt.IsZero():
				parts = append(parts, st.StartedAt.Local().Format("15:04")+" to "+st.FinishedAt.Local().Format("15:04"))
			case !st.StartedAt.IsZero():
				parts = append(parts, "since "+st.StartedAt.Local().Format("15:04"))
			case l.Queued:
				parts = append(parts, "queued")
			case i > l.StageIndex:
				parts = append(parts, "next")
			}
			if !st.SignedOff.IsZero() {
				parts = append(parts, "signed off "+st.SignedOff.Local().Format("15:04"))
			}
			alpha := float32(1)
			if l.Queued || i > l.StageIndex {
				alpha = 0.6
			}
			entries = append(entries, entry{
				face:   *sf,
				prov:   prov,
				title:  cmp.Or(sf.Title, st.Agent),
				detail: strings.Join(parts, ", "),
				alpha:  alpha,
			})
		}
	} else if sf := sidebar.FaceFor(nil, l.Agent, l.Face); sf != nil {
		var parts []string
		if d := uifleet.DriverText(l); d != "" {
			parts = append(parts, d)
		}
		if !l.Start.IsZero() {
			parts = append(parts, "since "+l.Start.Local().Format("15:04"))
		} else if l.Queued {
			parts = append(parts, "queued")
		}
		alpha := float32(1)
		if l.Queued {
			alpha = 0.6
		}
		entries = append(entries, entry{
			face:   *sf,
			prov:   l.Driver.Provider,
			title:  cmp.Or(sf.Title, l.Agent),
			detail: strings.Join(parts, ", "),
			alpha:  alpha,
		})
	}
	rows := make([]layout.Widget, 0, len(entries))
	for _, e := range entries {
		e := e
		rows = append(rows, func(gtx C) D {
			return layout.Inset{Top: 4, Bottom: 4}.Layout(gtx, func(gtx C) D {
				titleCol := th.Fg
				detailCol := fleetSheetMuted(th)
				if e.alpha < 1 {
					titleCol = theme.Mix(th.SurfaceElevated, th.Fg, e.alpha)
					detailCol = theme.Mix(th.SurfaceElevated, detailCol, e.alpha)
				}
				return midFlex(gtx,
					layout.Rigid(func(gtx C) D {
						return sidebar.DrawFace(gtx, th, &a.faces, machine, e.face, e.prov, gtx.Dp(sidebar.Face32), th.SurfaceElevated, e.alpha)
					}),
					layout.Rigid(layout.Spacer{Width: 10}.Layout),
					layout.Flexed(1, func(gtx C) D {
						if e.detail == "" {
							return label(gtx, th, weight(th.UIFont, font.SemiBold), 14, titleCol, 1, e.title)
						}
						return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
							layout.Rigid(func(gtx C) D { return label(gtx, th, weight(th.UIFont, font.SemiBold), 14, titleCol, 1, e.title) }),
							layout.Rigid(func(gtx C) D {
								return layout.Inset{Top: 2}.Layout(gtx, func(gtx C) D { return label(gtx, th, th.UIFont, 12.5, detailCol, 2, e.detail) })
							}),
						)
					}),
				)
			})
		})
	}
	return rows
}

// sheetHead is a section's small title.
func sheetHead(th *theme.Theme, s string) layout.Widget {
	return func(gtx C) D {
		return layout.Inset{Top: 14, Bottom: 6}.Layout(gtx, func(gtx C) D {
			return label(gtx, th, weight(th.UIFont, font.SemiBold), 12.5, fleetSheetMuted(th), 1, s)
		})
	}
}

// messagesHead is the Messages title with its window dropdown.
func (a *App) messagesHead(gtx C) D {
	th, s := a.th, &a.fleetUI.sheet
	return layout.Inset{Top: 8}.Layout(gtx, func(gtx C) D {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		return midFlex(gtx,
			layout.Flexed(1, func(gtx C) D { return sheetHead(th, "Messages")(gtx) }),
			layout.Rigid(func(gtx C) D {
				return s.winBtn.Layout(gtx, func(gtx C) D {
					pointer.CursorPointer.Add(gtx.Ops)
					fill := th.Surface
					if s.winBtn.Pressed() {
						fill = th.Pressed
					}
					return box(gtx, fill, th.BorderStrong, 10, layout.Inset{Left: 12, Right: 8}, func(gtx C) D {
						gtx.Constraints.Min.Y = gtx.Dp(crewHit)
						return midFlex(gtx,
							layout.Rigid(func(gtx C) D {
								return label(gtx, th, weight(th.UIFont, font.Medium), 13.5, th.Fg, 1, fleetWindows[s.win].label)
							}),
							layout.Rigid(layout.Spacer{Width: 4}.Layout),
							layout.Rigid(func(gtx C) D { return glyph(gtx, icDown, 15, th.Muted) }),
						)
					})
				})
			}),
		)
	})
}

func fleetMessageRow(gtx C, th *theme.Theme, m model.FleetMessage, workspace string) D {
	head, excerpt := fleetMessageText(m, workspace)
	var delivery string
	switch m.State {
	case model.FleetQueued:
		delivery = "Queued"
	case model.FleetDropped:
		delivery = "Dropped"
	}
	muted := fleetSheetMuted(th)
	return layout.Inset{Bottom: 8}.Layout(gtx, func(gtx C) D {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx C) D { return label(gtx, th, th.MonoFont, 12, muted, 2, head) }),
			layout.Rigid(func(gtx C) D {
				if delivery == "" {
					return D{}
				}
				return label(gtx, th, th.UIFont, 12, muted, 1, delivery)
			}),
			layout.Rigid(func(gtx C) D {
				if excerpt == "" {
					return D{}
				}
				return label(gtx, th, th.UIFont, 13.5, th.Fg, 3, excerpt)
			}),
		)
	})
}

func (a *App) messageFooter(rows []layout.Widget, count int) []layout.Widget {
	th, s := a.th, &a.fleetUI.sheet
	if s.win == 0 {
		return rows
	}
	muted := fleetSheetMuted(th)
	switch {
	case s.msgErr != "":
		rows = append(rows, func(gtx C) D {
			return label(gtx, th, th.UIFont, 13, th.Readable(th.Red, th.SurfaceElevated), 2, s.msgErr)
		})
	case s.loading:
		rows = append(rows, func(gtx C) D { return label(gtx, th, th.UIFont, 13, muted, 1, "Loading…") })
	case count == 0 && fleetWindows[s.win].api == "live":
		rows = append(rows, func(gtx C) D { return label(gtx, th, th.UIFont, 13, muted, 1, "No messages in the last 15 min.") })
	case count == 0:
		rows = append(rows, func(gtx C) D { return label(gtx, th, th.UIFont, 13, muted, 1, "No messages today.") })
	}
	if s.next != "" && !s.loading {
		rows = append(rows, func(gtx C) D { return crewActionButton(gtx, th, &s.more, "Load more", crewBtnPlain, false) })
	}
	return rows
}

// crewRow is one of the worker's own crew: a child tab opens on a tap, a
// subagent only shows.
func (a *App) crewRow(c graph.Crew) layout.Widget {
	th := a.th
	draw := func(gtx C) D {
		gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, gtx.Dp(crewHit))
		return midFlex(gtx,
			layout.Rigid(func(gtx C) D {
				if face := sidebar.FaceFor(nil, c.Agent, c.Face); face != nil {
					return sidebar.DrawFace(gtx, th, &a.faces, "", *face, c.Provider, gtx.Dp(sidebar.Face20), th.SurfaceElevated, 1)
				}
				if c.State == model.LaneDone {
					return circleCheckIcon(gtx, 11, th.Readable(th.StateDone, th.SurfaceElevated))
				}
				return circle(gtx, crewLaneColor(th, c.State), 8)
			}),
			layout.Rigid(layout.Spacer{Width: 10}.Layout),
			layout.Flexed(1, func(gtx C) D { return label(gtx, th, th.UIFont, 14, th.Fg, 1, c.Name) }),
			layout.Rigid(func(gtx C) D {
				st := string(c.State)
				if c.Subagent {
					st = "subagent · " + st
				}
				return label(gtx, th, th.UIFont, 12.5, fleetSheetMuted(th), 1, st)
			}),
			layout.Rigid(func(gtx C) D {
				if c.Subagent {
					return D{}
				}
				return layout.Inset{Left: 6}.Layout(gtx, func(gtx C) D { return glyph(gtx, icRight, 14, fleetSheetMuted(th)) })
			}),
		)
	}
	if c.Subagent {
		return draw
	}
	btn := a.fleetUI.sheet.crewBtn(c.ID)
	return func(gtx C) D {
		return btn.Layout(gtx, func(gtx C) D {
			pointer.CursorPointer.Add(gtx.Ops)
			return draw(gtx)
		})
	}
}
