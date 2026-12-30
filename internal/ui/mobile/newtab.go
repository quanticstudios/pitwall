package mobile

import (
	"context"
	"errors"
	"image"
	"image/color"
	"slices"
	"strings"
	"time"

	"gioui.org/font"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/phone"
	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/ui/anim"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// newForm is the New tab sheet over the list: on a machine of the session
// shown, a folder, an agent, a worktree or none, and a first message. Start
// opens the tab there and lands in its chat. Closing it keeps what was typed.
type newForm struct {
	on       bool
	session  string   // the session's name; "" lets the machine pick
	machines []string // the machines to pick from, by id
	machine  string
	opts     remote.NewOptions
	loaded   bool
	loadErr  string
	gen      int // counts loads and starts, so a late answer finds its form gone

	folder   int // in opts.Folders; len(opts.Folders) is a typed path
	agent    int // in opts.Agents
	worktree bool

	path, branch, brief          widget.Editor
	pathBox, branchBox, briefBox widget.Clickable
	// menu is the open dropdown: "machine", "folder" or "agent"; "" for none.
	menu               string
	picks              map[string]*widget.Clickable
	selects            map[string]*widget.Clickable
	scrim, start, load widget.Clickable
	sheet              sheet
	list, menuList     layout.List
	sending            bool
	note               string
	focus              *widget.Editor // a pick asks to type here next frame
	unfocus            bool           // the list's search must not keep the keyboard
	last               newPicks
	started            bool // it started its tab, so the next one begins anew
}

// newPicks are what was picked in a form that closed before it started a tab.
type newPicks struct {
	machine, session, dir, agent string
	typed, worktree              bool
}

// keepPicks remembers what is picked, for the form to open with again.
func (f *newForm) keepPicks() {
	if !f.loaded || f.started || f.agent >= len(f.opts.Agents) {
		return
	}
	f.last = newPicks{machine: f.machine, session: f.session, agent: f.opts.Agents[f.agent].ID, typed: f.typed(), worktree: f.worktree}
	if !f.typed() {
		f.last.dir = f.opts.Folders[f.folder].Path
	}
}

// pickLast picks again what keepPicks remembers, as far as it is on offer.
func (f *newForm) pickLast() {
	p := f.last
	if p.machine != f.machine || p.session != f.session {
		return
	}
	if at := slices.IndexFunc(f.opts.Agents, func(o remote.Agent) bool { return o.ID == p.agent }); at >= 0 {
		f.agent = at
	}
	at := slices.IndexFunc(f.opts.Folders, func(o remote.Folder) bool { return o.Path == p.dir })
	if p.typed {
		at = len(f.opts.Folders)
	}
	if at >= 0 {
		f.folder, f.worktree = at, p.worktree
	}
}

func (f *newForm) btn(m map[string]*widget.Clickable, k string) (map[string]*widget.Clickable, *widget.Clickable) {
	if m == nil {
		m = map[string]*widget.Clickable{}
	}
	if m[k] == nil {
		m[k] = new(widget.Clickable)
	}
	return m, m[k]
}

func (f *newForm) pick(k string) *widget.Clickable {
	var b *widget.Clickable
	f.picks, b = f.btn(f.picks, k)
	return b
}

func (f *newForm) sel(k string) *widget.Clickable {
	var b *widget.Clickable
	f.selects, b = f.btn(f.selects, k)
	return b
}

// setOptions takes what the machine offers: its first folder, else a
// typed path, and its first agent.
func (f *newForm) setOptions(o remote.NewOptions) {
	f.opts, f.loaded, f.loadErr = o, true, ""
	f.folder, f.agent, f.worktree = 0, 0, false
}

// typed reports whether the folder is a path typed in.
func (f *newForm) typed() bool { return f.folder >= len(f.opts.Folders) }

// canWorktree reports whether the folder can take a new worktree: a repo,
// or a typed path, which the machine checks.
func (f *newForm) canWorktree() bool { return f.typed() || f.opts.Folders[f.folder].Git }

// shell reports whether the agent picked is a plain terminal, which takes
// no first message.
func (f *newForm) shell() bool {
	return f.agent < len(f.opts.Agents) && f.opts.Agents[f.agent].ID == remote.Terminal
}

// request is the tab the form describes, or what is missing.
func (f *newForm) request() (remote.NewTab, error) {
	dir := ""
	if f.typed() {
		dir = strings.TrimSpace(f.path.Text())
	} else {
		dir = f.opts.Folders[f.folder].Path
	}
	switch {
	case dir == "":
		return remote.NewTab{}, errors.New("type the folder's path")
	case f.agent >= len(f.opts.Agents):
		return remote.NewTab{}, errors.New("this machine offers no agent")
	}
	r := remote.NewTab{Session: f.session, Dir: dir, Agent: f.opts.Agents[f.agent].ID}
	if f.worktree && f.canWorktree() {
		r.Worktree, r.Branch = true, strings.TrimSpace(f.branch.Text())
		if r.Branch == "" {
			return remote.NewTab{}, errors.New("name the new worktree's branch")
		}
	}
	if !f.shell() {
		r.Brief = strings.TrimSpace(f.brief.Text())
	}
	return r, nil
}

// newLinks are the machines the New form can start a tab on: those of
// the session shown that are online and serve the form, else, with no
// session, every such machine.
func (a *App) newLinks() []*link {
	ls := a.sessionLinks()
	if len(ls) == 0 && a.fleet != nil {
		for _, m := range a.fleet.Machines {
			ls = append(ls, a.links[m.ID])
		}
	}
	var out []*link
	for _, l := range ls {
		if l != nil && l.online && l.hello.Start {
			out = append(out, l)
		}
	}
	return out
}

// openNew opens the New form on the session shown.
func (a *App) openNew() {
	a.openNewWith("", "")
}

// openNewWith opens the New form on the session shown, pre-selecting machine
// when available and filling brief into the First message field.
func (a *App) openNewWith(machine, brief string) {
	ls := a.newLinks()
	if len(ls) == 0 {
		return
	}
	f := &a.form
	if f.sending {
		f.on = true // the same start, still on its way
		return
	}
	f.keepPicks()
	path, branch, kept := f.path.Text(), f.branch.Text(), f.brief.Text()
	*f = newForm{on: true, gen: f.gen, sheet: f.sheet, last: f.last, unfocus: true}
	f.path.SetText(path)
	f.branch.SetText(branch)
	if brief == "" {
		brief = kept
	}
	if s := a.st.Session(a.session); s != nil {
		f.session = s.Name
	}
	target := ls[0].m.ID
	for _, l := range ls {
		f.machines = append(f.machines, l.m.ID)
		if l.m.ID == machine || machine == "" && l.m.ID == f.last.machine && f.session == f.last.session {
			target = l.m.ID
		}
	}
	f.path.SingleLine, f.branch.SingleLine = true, true
	setDraft(&f.brief, brief)
	f.menuList.Axis = layout.Vertical
	a.loadNew(target)
}

// loadNew asks machine what the form offers there.
func (a *App) loadNew(machine string) {
	f := &a.form
	f.machine, f.loaded, f.loadErr, f.note = machine, false, "", ""
	f.gen++
	gen, session := f.gen, f.session
	var o remote.NewOptions
	a.do(machine, func(ctx context.Context, c *phone.Client) (err error) {
		o, err = c.NewOptions(ctx, session)
		return err
	}, func(err error) {
		if f.gen != gen {
			return
		}
		if err != nil {
			f.loadErr = sentence(err.Error())
			return
		}
		f.setOptions(o)
		f.pickLast()
	})
}

// startNew sends the form's tab and, once it opens, shows its chat.
func (a *App) startNew() {
	f := &a.form
	r, err := f.request()
	if err != nil {
		f.note = sentence(err.Error())
		return
	}
	f.sending, f.note = true, ""
	f.gen++
	gen, machine := f.gen, f.machine
	var pane string
	a.do(machine, func(ctx context.Context, c *phone.Client) (err error) {
		_, pane, err = c.NewTab(ctx, r)
		return err
	}, func(err error) {
		if f.gen != gen {
			return // the tab opened anyway; the list shows it
		}
		f.sending = false
		if err != nil {
			f.note = sentence(err.Error())
			if !f.on {
				a.showToast(time.Now(), "The agent did not start. "+f.note)
			}
			return
		}
		closed := !f.on
		*f = newForm{gen: f.gen, sheet: f.sheet, session: f.session, machines: f.machines, machine: f.machine, opts: f.opts, loaded: true, folder: f.folder, agent: f.agent, started: true}
		// why: the chat may cover the list at once, with no more frames of the
		// sheet; it must not be found still closing on the way back.
		f.sheet.pos.Go(time.Now(), 0, anim.Move)
		if closed {
			return // the list shows it
		}
		if r.Session != "" {
			a.session, a.picked = "s:"+r.Session, true
		}
		if a.links[machine] != nil && pane != "" {
			a.showChat(machine, pane)
		}
	})
}

// newLayout draws the New tab sheet over the list, and its open dropdown
// over it.
func (a *App) newLayout(gtx C) {
	f, th := &a.form, a.th
	if !f.sheet.up(f.on) {
		return
	}
	if f.unfocus {
		f.unfocus = false
		gtx.Execute(key.FocusCmd{})
		gtx.Execute(key.SoftKeyboardCmd{})
	}
	was := f.on
	for f.on {
		ev, ok := gtx.Event(key.Filter{Name: key.NameBack}, key.Filter{Name: key.NameEscape})
		if !ok {
			break
		}
		if ke, ok := ev.(key.Event); ok && ke.State == key.Press {
			if f.menu != "" {
				f.menu = ""
			} else {
				f.on = false
			}
		}
	}
	if f.load.Clicked(gtx) {
		a.loadNew(f.machine)
	}
	for _, ed := range []*widget.Editor{&f.path, &f.branch, &f.brief} {
		ed.ReadOnly = f.sending
	}
	// why: apply pending IME edits before Start reads the fields or sets a note.
	for _, ed := range []*widget.Editor{&f.path, &f.branch} {
		for {
			ev, ok := ed.Update(gtx)
			if !ok {
				break
			}
			if _, ok := ev.(widget.ChangeEvent); ok {
				f.note = ""
			}
		}
	}
	for {
		if _, ok := f.brief.Update(gtx); !ok {
			break
		}
	}
	if f.start.Clicked(gtx) && f.on && f.loaded && !f.sending {
		a.startNew()
	}
	for _, ed := range []*widget.Editor{&f.path, &f.branch, &f.brief} {
		ed.ReadOnly = f.sending
	}
	for _, k := range []string{"machine", "folder", "agent"} {
		if f.sel(k).Clicked(gtx) && f.on && !f.sending {
			f.menu = k
		}
	}
	if f.sel("worktree").Clicked(gtx) && f.on && !f.sending {
		f.note = ""
		if f.worktree = !f.worktree; f.worktree {
			f.focus = &f.branch
		}
	}
	if f.focus != nil {
		gtx.Execute(key.FocusCmd{Tag: f.focus})
		gtx.Execute(key.SoftKeyboardCmd{Show: true})
		f.focus = nil
	}
	where := "On " + a.machineName(f.machine)
	if f.loaded && !f.typed() {
		where = "In " + f.opts.Folders[f.folder].Name + ", on " + a.machineName(f.machine)
	}
	f.on = f.sheet.layout(realDp(gtx), th, f.on, &f.list, sheetTitle(th, "Start an agent", where), a.newFields())
	if was && !f.on {
		f.menu = ""
		gtx.Execute(key.FocusCmd{})
		gtx.Execute(key.SoftKeyboardCmd{Show: false})
	}
	if f.menu != "" {
		a.newMenu(gtx)
	}
}

// newFields are the sheet's rows, top to bottom, in real dp.
func (a *App) newFields() []layout.Widget {
	f, th := &a.form, a.th
	var ws []layout.Widget
	add := func(top unit.Dp, w layout.Widget) {
		ws = append(ws, func(gtx C) D {
			return layout.Inset{Left: sheetPad, Right: sheetPad, Top: top}.Layout(gtx, func(gtx C) D {
				gtx.Constraints.Min.X = gtx.Constraints.Max.X
				return w(gtx)
			})
		})
	}
	if !f.shell() {
		add(4, func(gtx C) D {
			gtx.Constraints.Min.Y = gtx.Dp(112 - 26) // the field pads it by 26
			return sheetField(gtx, th, &f.brief, &f.briefBox, "What should the agent do?", th.UIFont)
		})
	}
	var chips []layout.Widget
	if f.loaded {
		agent, id := "No agent", ""
		if f.agent < len(f.opts.Agents) {
			agent, id = f.opts.Agents[f.agent].Name, f.opts.Agents[f.agent].ID
		}
		chips = append(chips, a.newChip("agent", "Agent", agent, func(gtx C) D {
			if p := model.Provider(id); slices.Contains(model.Agents, p) {
				return sidebar.AgentMark(gtx, p, gtx.Dp(16), th.Fg)
			}
			return glyph(gtx, "terminal", 17, th.Muted)
		}))
		folder := "Type a path"
		if !f.typed() {
			folder = f.opts.Folders[f.folder].Name
		}
		chips = append(chips, a.newChip("folder", "Folder", folder, func(gtx C) D { return glyph(gtx, "folder", 17, th.Muted) }))
	}
	if len(f.machines) > 1 {
		chips = append(chips, a.newChip("machine", "Machine", a.machineName(f.machine), func(gtx C) D { return glyph(gtx, "server", 17, th.Muted) }))
	}
	if f.loaded && f.canWorktree() {
		chips = append(chips, a.newChip("worktree", "", "New worktree", func(gtx C) D { return glyph(gtx, "git-branch", 17, th.Muted) }))
	}
	if len(chips) > 0 {
		add(12, func(gtx C) D { return wrap(gtx, 8, chips) })
	}
	switch {
	case f.loadErr != "":
		add(12, func(gtx C) D {
			return label(gtx, th, th.UIFont, 14, th.Readable(th.Red, th.SurfaceSecondary), 0, f.loadErr)
		})
		add(12, func(gtx C) D {
			return pillButton(gtx, th, &f.load, th.SurfaceElevated, th.Fg, "Try again", false, true)
		})
		return ws
	case !f.loaded:
		add(14, func(gtx C) D {
			return midFlex(gtx,
				layout.Rigid(func(gtx C) D { return spinner(gtx, 16, th.Readable(th.Blue, th.SurfaceSecondary)) }),
				layout.Rigid(layout.Spacer{Width: 8}.Layout),
				layout.Flexed(1, func(gtx C) D { return label(gtx, th, th.UIFont, 14, th.Muted, 1, "Loading folders and agents…") }),
			)
		})
	case f.typed():
		add(12, func(gtx C) D {
			return sheetField(gtx, th, &f.path, &f.pathBox, "~/project or /abs/path", th.MonoFont)
		})
	}
	if f.loaded && f.worktree && f.canWorktree() {
		add(12, func(gtx C) D { return sheetField(gtx, th, &f.branch, &f.branchBox, "Branch name", th.MonoFont) })
	}
	if f.note != "" {
		add(12, func(gtx C) D {
			return label(gtx, th, th.UIFont, 14, th.Readable(th.Red, th.SurfaceSecondary), 0, f.note)
		})
	}
	text := "Start"
	if f.sending {
		text = "Starting…"
	}
	add(14, func(gtx C) D {
		return pillButton(gtx, th, &f.start, th.Primary, th.OnPrimary, text, false, f.loaded && !f.sending)
	})
	return ws
}

func (a *App) machineName(id string) string {
	if l := a.links[id]; l != nil {
		return l.m.Name
	}
	return id
}

// newChip is a choice's closed face: lead, the value picked and a chevron,
// which open its menu. New worktree has no menu: a tap turns it on, which
// fills it, or off.
func (a *App) newChip(k, what, value string, lead layout.Widget) layout.Widget {
	th, c := a.th, a.form.sel(k)
	return func(gtx C) D {
		return c.Layout(gtx, func(gtx C) D {
			desc, toggle := what+": "+value, k == "worktree"
			if toggle {
				desc = value
				semantic.SelectedOp(a.form.worktree).Add(gtx.Ops)
			}
			semantic.LabelOp(desc).Add(gtx.Ops)
			pointer.CursorPointer.Add(gtx.Ops)
			quiet := toggle && !a.form.worktree
			return press(gtx, c, func(gtx C) D {
				fill, fg := th.SurfaceElevated, th.Fg
				if quiet {
					fill, fg = th.SurfaceSecondary, th.Muted
				}
				if c.Pressed() || a.form.menu == k {
					fill = th.Pressed
				}
				ring := color.NRGBA{}
				if quiet {
					ring = fieldLine
				}
				return box(gtx, fill, ring, 22, layout.Inset{Left: 14, Right: 14}, func(gtx C) D {
					gtx.Constraints.Min = image.Pt(0, gtx.Dp(44))
					tail := func(gtx C) D { return D{} }
					room := gtx.Constraints.Max.X - gtx.Dp(17+8)
					if name := map[bool]string{false: icDown, true: icCheck}[toggle]; !quiet {
						room -= gtx.Dp(8 + 14)
						tail = func(gtx C) D {
							return layout.Inset{Left: 8}.Layout(gtx, func(gtx C) D { return glyph(gtx, name, 14, th.Muted) })
						}
					}
					return midFlex(gtx,
						layout.Rigid(lead),
						layout.Rigid(layout.Spacer{Width: 8}.Layout),
						layout.Rigid(func(gtx C) D {
							gtx.Constraints.Max.X = max(room, 0)
							return label(gtx, th, weight(th.UIFont, font.Medium), 14.5, fg, 1, value)
						}),
						layout.Rigid(tail),
					)
				})
			})
		})
	}
}

// pathLabel is a folder's path in caption mono, ~ for home, cut in the
// middle to the width so the end that tells folders apart shows.
func pathLabel(gtx C, th *theme.Theme, col color.NRGBA, path, home string) D {
	size := th.Sp(theme.Caption)
	// ponytail: a monospace advance is about 0.6 em, as screenSize takes it.
	n := int(float32(gtx.Constraints.Max.X) / (float32(gtx.Sp(size)) * 0.6))
	return label(gtx, th, th.MonoFont, size, col, 1, shortDir(path, home, n))
}

// shortDir is path with ~ for home, cut in the middle to n runes: its
// start and, at twice the length, its end.
func shortDir(path, home string, n int) string {
	if home != "" && home != "/" {
		if path == home {
			path = "~"
		} else if rest, ok := strings.CutPrefix(path, home); ok && (rest[0] == '/' || rest[0] == '\\') {
			path = "~" + rest
		}
	}
	r := []rune(path)
	if n < 8 || len(r) <= n {
		return path
	}
	head := (n - 1) / 3
	return string(r[:head]) + "…" + string(r[len(r)-(n-1-head):])
}

// choice is one row of a dropdown's menu.
type choice struct {
	key, name, sub string
	path           bool // sub is a folder's path
	on             bool
	pick           func()
}

// newChoices are the open dropdown's rows.
func (a *App) newChoices() (title string, cs []choice) {
	f := &a.form
	switch f.menu {
	case "machine":
		for _, id := range f.machines {
			cs = append(cs, choice{key: id, name: a.machineName(id), on: id == f.machine, pick: func() {
				if id != f.machine {
					a.loadNew(id)
				}
			}})
		}
		return "Machine", cs
	case "folder":
		for i, fo := range f.opts.Folders {
			cs = append(cs, choice{key: fo.Path, name: fo.Name, sub: fo.Path, path: true, on: i == f.folder, pick: func() { f.folder = i }})
		}
		n := len(f.opts.Folders)
		return "Folder", append(cs, choice{key: "\x00typed", name: "Type a path", on: f.typed(), pick: func() {
			f.folder = n
			f.focus = &f.path
		}})
	}
	for i, ag := range f.opts.Agents {
		cs = append(cs, choice{key: ag.ID, name: ag.Name, on: i == f.agent, pick: func() { f.agent = i }})
	}
	return "Agent", cs
}

// newMenu draws the open dropdown's menu over a scrim, in the middle of
// the screen as Android's dialog spinners are; a tap on the scrim closes
// it.
func (a *App) newMenu(gtx C) {
	f, th := &a.form, a.th
	title, cs := a.newChoices()
	for _, c := range cs {
		if f.pick(f.menu + ":" + c.key).Clicked(gtx) {
			f.menu, f.note = "", ""
			c.pick()
			gtx.Execute(op.InvalidateCmd{})
			return
		}
	}
	if f.scrim.Clicked(gtx) {
		f.menu = ""
		return
	}
	full := gtx.Constraints.Max
	f.scrim.Layout(gtx, func(gtx C) D {
		paint.FillShape(gtx.Ops, th.Scrim, clip.Rect{Max: full}.Op())
		return D{Size: full}
	})
	w := min(full.X-2*gtx.Dp(pad), gtx.Dp(300))
	g := gtx
	g.Constraints = layout.Constraints{Min: image.Pt(w, 0), Max: image.Pt(w, full.Y*3/4)}
	m := op.Record(gtx.Ops)
	d := layout.UniformInset(4).Layout(g, func(gtx C) D {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(menuHeading(th, title)),
			layout.Rigid(func(gtx C) D {
				return f.menuList.Layout(gtx, len(cs), func(gtx C, i int) D {
					c := cs[i]
					return menuRow(gtx, th, f.pick(f.menu+":"+c.key), c.on, func(gtx C) D {
						return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
							layout.Flexed(1, func(gtx C) D {
								return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
									layout.Rigid(func(gtx C) D { return label(gtx, th, th.UIFont, th.Sp(theme.Body), th.Fg, 1, c.name) }),
									layout.Rigid(func(gtx C) D {
										if c.sub == "" {
											return D{}
										}
										if c.path {
											return pathLabel(gtx, th, th.Muted, c.sub, f.opts.Home)
										}
										return label(gtx, th, th.UIFont, th.Sp(theme.Caption), th.Muted, 1, c.sub)
									}),
								)
							}),
							layout.Rigid(func(gtx C) D {
								if !c.on {
									return D{}
								}
								return layout.Inset{Left: 8}.Layout(gtx, func(gtx C) D { return sidebar.Icon(gtx, "check", gtx.Dp(14), th.Primary) })
							}),
						)
					})
				})
			}),
		)
	})
	call := m.Stop()
	at := image.Pt((full.X-d.Size.X)/2, max(gtx.Dp(barH), (full.Y-d.Size.Y)/3))
	defer op.Offset(at).Push(gtx.Ops).Pop()
	rect := image.Rectangle{Max: d.Size}
	kit.Surface(gtx, rect, gtx.Dp(theme.RadiusPopover), kit.Floating, th.BorderStrong, th.SurfaceElevated)
	defer clip.Rect(rect).Push(gtx.Ops).Pop()
	// why: a tap on the panel between rows must not reach the scrim under it.
	(&widget.Clickable{}).Layout(gtx, func(gtx C) D { return D{Size: d.Size} })
	call.Add(gtx.Ops)
}
