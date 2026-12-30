// Package settings is the settings page. It fills the pane area like a tab,
// as Warp's settings do: categories and a search field on the left, rows of
// label and control on the right. Every change goes straight to
// config.toml through config.SetKey, so the file stays the one source of
// truth and keeps the user's comments.
package settings

import (
	"cmp"
	"fmt"
	"image"
	"image/color"
	"io"
	"maps"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"gioui.org/font"
	"gioui.org/io/clipboard"
	"gioui.org/io/event"
	"gioui.org/io/key"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// Result is what the window should do after a frame of the page.
type Result int

const (
	None              Result = iota
	Closed                   // back to the terminal
	Saved                    // config.toml changed; reload it now
	InstallHooks             // open the Install hooks dialog
	InstallStatusline        // open it with pitwall statusline ticked
	AskAgent                 // open the New task dialog with TaskPrompt
)

const (
	catAppearance = iota
	catKeys
	catTerminal
	catAgents
	catModels
	catFleet
	catCouncil
	catNotify
	catUsage
	catErrors
	catTiming
	catPhone
	catAbout
)

var categories = []struct{ name, desc string }{
	{"Appearance", "Theme, fonts and spacing. Changes apply as you make them."},
	{"Keyboard shortcuts", "Click a shortcut to record a new one."},
	{"Terminal", "How every pane behaves."},
	{"Agents", "The sidebar learns what each agent is doing from hooks in its config."},
	{"Models", "Auto casting scores, agent weights, providers and role skills."},
	{"Fleet", "An orchestrator agent starts workers in lanes by task size; pitwall times them and escalates CI that keeps failing."},
	{"Council", "Seats answer a question from an agent tab, read each other, and the chair writes one verdict for that tab's agent."},
	{"Notifications", "Desktop notifications for a pane that needs you while you are looking elsewhere."},
	{"Usage", "Your plan limits and what your coding agents cost, from their own files."},
	{"Agent errors", "Commands, tool calls and turns of your agents that failed, and calls a hook refused, grouped so the ones that repeat stand out. Copy the report into an agent to fix the causes."},
	{"Timing", "Where your agents' time goes: the model, tests, builds, CI and waiting on you, per day and per task. Copy the report into an agent to ask what to speed up."},
	{"Phone", "See which agents need you and answer them from your phone, over your own network."},
	{"About", "Version, config file and documentation."},
}

const repo = "https://github.com/quanticstudios/pitwall"

// Page is the settings page's state. The zero value is hidden.
type Page struct {
	// Version is main's version. "" reads the build info instead, which
	// has no -ldflags in a release archive: those are built with -trimpath.
	Version string
	// Limits are the agents' plan limits for Usage, nil before the window
	// first read them.
	Limits []flow.Limit
	// RefreshLimits is called once when Settings > Usage opens, to trigger an
	// out-of-band limit refresh (such as `agy usage --json`).
	RefreshLimits func()
	// Skillshare shows skillshare's key: the window sets it while the CLI
	// is on the focused tab's machine.
	Skillshare bool
	// Repo is the repository of the tab the page opened over, whose fleet
	// outcomes Fleet shows; "" for none.
	Repo string
	// Models is the view model for Settings > Models. When nil, the page shows
	// an empty state.
	Models *ModelsView
	// Enqueue runs a config write off the UI goroutine in order and calls done
	// with its error once finished. When nil, writes run inline.
	Enqueue func(fn func() error, done func(error))
	// Invalidate wakes the window after a background write completes.
	Invalidate func()

	doneMu   sync.Mutex
	done     []func()          // callbacks queued by Enqueue, drained on the UI goroutine
	inflight int               // async config writes not yet finished on the UI goroutine
	pending  map[string]string // optimistic segmented-control picks while writes are in flight

	shown  bool
	cat    int
	th     *theme.Theme
	s      config.Settings
	probs  []string
	err    string // the last save that failed
	result Result
	prompt string // the prompt AskAgent opens New task with

	search      widget.Editor
	focusSearch bool
	list        widget.List
	cats        [catAbout + 1]widget.Clickable
	clicks      map[string]*widget.Clickable
	lists       map[string]*textField // the string-array keys' fields (lists.go)
	navList     gl.List               // the category column, which scrolls in a short window
	navBar      kit.Scrollbar         // its overlay scrollbar
	catList     gl.List               // the narrow page's category dropdown
	catBar      kit.Scrollbar

	rec      slot // the chord being recorded, when rec.action is set
	recTag   int
	recFocus bool // move key focus to recTag this frame
	recHad   bool // recTag has had focus since recording started
	conflict *pending

	keySearch widget.Editor // Keyboard shortcuts' own search (keysearch.go)
	keyChord  config.Chord  // the chord Record put in keySearch
	keyRec    bool          // Record is on: the recorder fills keySearch
	focusKeys bool

	dd           string // the open font dropdown's config key
	ddFilter     widget.Editor
	ddTag        int
	ddKit        kit.Dropdown // the open fixed-value dropdown's list
	ddPanel      int
	ddInvalidate bool       // a dropdown's items are still loading: draw again soon
	ddAt         dropAnchor // where a dropdown trigger sits on the page

	themes   []config.NamedTheme
	im       themeImport
	hooks    []hookFile
	ver      string
	copied   string
	copiedAt time.Time

	er           errorsPage
	tm           timingPage
	ph           phonePage
	nt           notifyPage
	aw           durationField
	park         durationField
	closeWorkers durationField
	fl           fleetPage
	md           modelsPage
	pr           presetsPage
	us           usagePage
	ch           charts      // hover and focus in the Timing and Agent errors charts
	cDrag        councilDrag // drag-to-reorder state for Council seats
}

// pending is a recorded chord another action already has.
type pending struct {
	slot
	chord config.Chord
	other string
}

// Shown reports whether the page is open.
func (p *Page) Shown() bool { return p.shown }

// Show opens the page and reads what it shows from disk: themes, hooks.
func (p *Page) Show(configPath string) {
	p.drainDone()
	p.shown, p.err, p.result = true, "", None
	p.focusKeys = p.cat == catKeys
	p.focusSearch = !p.focusKeys
	p.themes = config.AllThemes(filepath.Join(filepath.Dir(configPath), "themes"))
	p.im.open, p.im.err, p.im.note = false, "", ""
	p.im.ghostty = config.ListGhosttyThemes()
	home, _ := os.UserHomeDir()
	p.hooks = hookStatus(home)
	p.ver = p.Version
	if p.ver == "" {
		p.ver = version()
	}
	p.s.Path = configPath
	p.readDevices()
	p.pr.found = findPresetAgents()
	p.us.gen++
	// Agent errors and Timing read their logs again when they show.
	p.er.read = false
	p.tm.read = false
	p.fl.read = false
	families(nil) // start the font scan
}

// ReloadThemes reads built-in and custom themes from disk again.
func (p *Page) ReloadThemes() {
	p.themes = config.AllThemes(filepath.Join(filepath.Dir(p.path()), "themes"))
}

// ReloadHooks reads the agents' hook configs again, after an install.
func (p *Page) ReloadHooks() {
	home, _ := os.UserHomeDir()
	p.hooks = hookStatus(home)
}

// Hide closes the page, dropping a recording or open dropdown.
func (p *Page) Hide() {
	p.shown, p.rec, p.keyRec, p.conflict, p.dd, p.pr.open, p.im.open = false, slot{}, false, nil, "", false, false
	p.md.closeSkillPop()
}

// TaskPrompt is the prompt for the New task dialog after AskAgent.
func (p *Page) TaskPrompt() string { return p.prompt }

// take returns the frame's result. After a save it asks for another
// frame, which draws the reloaded config.
func (p *Page) take(gtx gl.Context) Result {
	r := p.result
	p.result = None
	if r != None {
		gtx.Execute(op.InvalidateCmd{})
	}
	return r
}

func (p *Page) btn(id string) *widget.Clickable {
	if p.clicks == nil {
		p.clicks = map[string]*widget.Clickable{}
	}
	c := p.clicks[id]
	if c == nil {
		c = new(widget.Clickable)
		p.clicks[id] = c
	}
	return c
}

func modifier(k key.Name) bool {
	switch k {
	case key.NameCtrl, key.NameShift, key.NameAlt, key.NameSuper, key.NameCommand:
		return true
	}
	return false
}

// Keys takes the keys the page owns. The window calls it before polling
// its own shortcuts, so a chord being recorded never runs its action, and
// Escape closes the page (or what is open on it).
func (p *Page) Keys(gtx gl.Context) Result {
	if !p.shown {
		return None
	}
	p.drainDone()
	if p.rec.action != "" || p.keyRec {
		for {
			ev, ok := gtx.Event(p.recFilters()...)
			if !ok {
				break
			}
			switch e := ev.(type) {
			case key.FocusEvent:
				if e.Focus {
					p.recHad = true
				} else if p.recHad && !p.recFocus {
					p.rec, p.keyRec = slot{}, false // focus went elsewhere, like the search field
				}
			case key.Event:
				if e.State == key.Press && !modifier(e.Name) && (p.rec.action != "" || p.keyRec) {
					p.recorded(config.Unshift(config.Chord{Mods: e.Modifiers, Name: e.Name}))
					gtx.Execute(op.InvalidateCmd{}) // X11 may send nothing more to draw it
				}
			}
		}
		return p.take(gtx)
	}
	for {
		ev, ok := gtx.Event(key.Filter{Name: key.NameEscape})
		if !ok {
			break
		}
		if e, ok := ev.(key.Event); ok && e.State == key.Press {
			switch {
			case p.dd != "":
				p.dd = ""
				p.ddKit.Close(gtx)
			case p.modelsEscape(gtx):
			case p.im.open:
				p.im.open = false
			case p.pr.open: // as Cancel does, leaving the rest of Settings open
				p.pr.open = false
			case p.conflict != nil:
				p.conflict = nil
			case p.search.Text() != "":
				p.search.SetText("")
			case p.cat == catKeys && p.keySearch.Text() != "":
				p.keySearch.SetText("")
				p.keyChord = config.Chord{}
			default:
				p.result = Closed
			}
		}
	}
	return p.take(gtx)
}

// recFilters are every key, for the recorder. Gio routes a key only to
// filters polled in the frame before it, so they are polled from the
// frame recording starts in.
func (p *Page) recFilters() []event.Filter {
	all := key.ModAlt | key.ModShift | key.ModCtrl | key.ModSuper | key.ModCommand
	return []event.Filter{
		key.FocusFilter{Target: &p.recTag},
		key.Filter{Focus: &p.recTag, Optional: all},
		key.Filter{Focus: &p.recTag, Name: key.NameTab, Optional: all},
		key.Filter{Focus: &p.recTag, Name: key.NameEscape, Optional: all},
	}
}

// recorded handles one key pressed while recording.
func (p *Page) recorded(c config.Chord) {
	if p.keyRec {
		p.keyRecorded(c)
		return
	}
	s := p.rec
	p.rec = slot{}
	switch {
	case c.Mods == 0 && c.Name == key.NameEscape:
	case c.Mods == 0 && c.Name == key.NameDeleteBackward:
		p.write(edit{s.action, s.table, replaceChord(chordsOf(p.s.Keys, s.action, s.table), s.index, nil)})
	case owner(p.s.Keys, s, c) != "":
		p.conflict = &pending{s, c, owner(p.s.Keys, s, c)}
	default:
		p.write(record(p.s.Keys, s, c, false)...)
	}
}

func (p *Page) startRecord(s slot) {
	p.rec, p.recFocus, p.recHad, p.conflict, p.dd, p.keyRec = s, true, false, nil, "", false
}

func (p *Page) write(es ...edit) {
	for _, e := range es {
		p.save(e.table, e.action, e.value(p.s.Keys.Preset))
	}
}

// path is config.toml's path.
func (p *Page) path() string {
	if p.s.Path != "" {
		return p.s.Path
	}
	return config.Path()
}

// SetError sets or clears the page's save error banner (used by callbacks such
// as ModelsView.OnEdit).
func (p *Page) SetError(err error) {
	if err == nil {
		p.err = ""
		return
	}
	p.err = err.Error()
}

// Post schedules fn to run on the UI goroutine on the next frame, or runs it
// immediately when Enqueue is nil.
func (p *Page) Post(fn func()) {
	if p.Enqueue == nil {
		fn()
		return
	}
	p.doneMu.Lock()
	p.done = append(p.done, fn)
	p.doneMu.Unlock()
	if p.Invalidate != nil {
		p.Invalidate()
	}
}

func (p *Page) drainDone() {
	p.doneMu.Lock()
	fns := p.done
	p.done = nil
	p.doneMu.Unlock()
	for _, fn := range fns {
		fn()
	}
}

// writeConfig runs work through Enqueue (off the UI goroutine, in order) when
// set, else inline, and delivers finish on the UI goroutine.
func (p *Page) writeConfig(work func() error, finish func(error)) {
	if p.Enqueue == nil {
		finish(work())
		return
	}
	p.inflight++
	p.Enqueue(work, func(err error) {
		p.Post(func() {
			p.inflight--
			if p.inflight == 0 {
				clear(p.pending)
			}
			finish(err)
		})
	})
}

// finishSave records a config write's outcome on the UI goroutine and reports
// whether it succeeded.
func (p *Page) finishSave(err error) bool {
	if err != nil {
		p.err = err.Error()
		return false
	}
	p.err, p.result = "", Saved
	return true
}

// save sets table.key to the TOML literal v, or removes it for nil.
func (p *Page) save(table, k string, v *string) {
	path := p.path()
	var val string
	hasVal := v != nil
	if hasVal {
		val = *v
	}
	p.writeConfig(func() error {
		if !hasVal {
			return config.RemoveKey(path, table, k)
		}
		return config.SetKey(path, table, k, val)
	}, func(err error) {
		p.finishSave(err)
	})
}

func (p *Page) saveValue(table, k, v string) { p.save(table, k, &v) }

func (p *Page) copy(gtx gl.Context, id, s string) {
	gtx.Execute(clipboard.WriteCmd{Type: "application/text", Data: io.NopCloser(strings.NewReader(s))})
	p.copied, p.copiedAt = id, gtx.Now
}

func open(target string) {
	cmd := exec.Command("xdg-open", target)
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", target)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", target)
	}
	if cmd.Start() == nil {
		go cmd.Wait()
	}
}

// Layout draws the page into the constraints (the pane area) and returns
// what the window should do.
func (p *Page) Layout(gtx gl.Context, th *theme.Theme, s config.Settings, probs []string) Result {
	if !slices.Equal(p.s.Stats.Exclude, s.Stats.Exclude) {
		p.tm.read, p.er.read = false, false
	}
	p.th, p.s, p.probs = th, s, probs
	if p.s.Keys == nil {
		p.s.Keys = config.Preset(config.DefaultPreset)
	}
	p.drainDone()
	size := gtx.Constraints.Max
	defer clip.Rect{Max: size}.Push(gtx.Ops).Pop()
	event.Op(gtx.Ops, &p.recTag)
	paint.FillShape(gtx.Ops, th.Surface, clip.Rect{Max: size}.Op())

	for {
		ev, ok := p.search.Update(gtx)
		if !ok {
			break
		}
		if _, ok := ev.(widget.ChangeEvent); ok {
			p.list.Position = gl.Position{}
		}
	}
	p.search.SingleLine = true
	q := strings.TrimSpace(p.search.Text())

	p.ddAt.page = size
	p.columns(gtx, q)
	p.ddAt.layer(gtx)

	if p.focusSearch {
		p.focusSearch = false
		gtx.Execute(key.FocusCmd{Tag: &p.search})
	}
	if p.recFocus {
		// A click starts recording after Keys polled this frame.
		for {
			if _, ok := gtx.Event(p.recFilters()...); !ok {
				break
			}
		}
		p.recFocus = false
		gtx.Execute(key.FocusCmd{Tag: &p.recTag})
	}
	if p.copied != "" {
		if left := 1500*time.Millisecond - gtx.Now.Sub(p.copiedAt); left > 0 {
			gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(left)})
		} else {
			p.copied = ""
		}
	}
	return p.take(gtx)
}

// nav is the left column: title, search field, categories. It scrolls
// when the window is too short for all of them.
func (p *Page) nav(gtx gl.Context, q string) gl.Dimensions {
	th := p.th
	counts := p.counts(q)
	kids := []gl.Widget{
		func(gtx gl.Context) gl.Dimensions {
			return gl.Inset{Left: 8, Top: 4, Bottom: 4}.Layout(gtx, func(gtx gl.Context) gl.Dimensions {
				return p.text(gtx, weight(th.UIFont, font.SemiBold), p.th.Sp(theme.Large), th.Fg, "Settings")
			})
		},
		gl.Spacer{Height: 12}.Layout,
		p.searchField,
		gl.Spacer{Height: 16}.Layout,
	}
	for i := range categories {
		kids = append(kids, func(gtx gl.Context) gl.Dimensions {
			return gl.Inset{Bottom: 2}.Layout(gtx, func(gtx gl.Context) gl.Dimensions { return p.catRow(gtx, i, q, counts) })
		})
	}
	area := image.Rectangle{Max: gtx.Constraints.Max}
	p.navList.Axis = gl.Vertical
	d := gl.UniformInset(16).Layout(gtx, func(gtx gl.Context) gl.Dimensions {
		return p.navList.Layout(gtx, len(kids), func(gtx gl.Context, i int) gl.Dimensions { return kids[i](gtx) })
	})
	p.navBar.List(gtx, th, area, &p.navList, len(kids))
	return d
}

// field draws a single-line editor in aide's h-8 input with a placeholder.
func (p *Page) field(gtx gl.Context, e *widget.Editor, placeholder string, glyph bool) gl.Dimensions {
	th := p.th
	w, h := gtx.Constraints.Max.X, p.ctl(gtx, 32)
	border := th.Border
	if gtx.Focused(e) {
		border = theme.Mix(th.SurfaceElevated, th.Primary, 0.6)
	}
	rrect(gtx, border, image.Rect(0, 0, w, h), gtx.Dp(6))
	rrect(gtx, th.SurfaceElevated, image.Rect(1, 1, w-1, h-1), gtx.Dp(6)-1)
	x := gtx.Dp(10)
	if glyph {
		is := gtx.Dp(14)
		o := op.Offset(image.Pt(gtx.Dp(9), (h-is)/2)).Push(gtx.Ops)
		icon(gtx, th.Muted, is, searchGlyph)
		o.Pop()
		x = gtx.Dp(30)
	}
	eg := gtx
	eg.Constraints = gl.Exact(image.Pt(max(0, w-x-gtx.Dp(8)), h))
	o := op.Offset(image.Pt(x, 0)).Push(gtx.Ops)
	if e.Len() == 0 {
		gl.W.Layout(eg, func(gtx gl.Context) gl.Dimensions {
			return p.text(gtx, th.UIFont, p.th.Sp(theme.Body), th.Muted, placeholder)
		})
	}
	gl.W.Layout(eg, func(gtx gl.Context) gl.Dimensions {
		gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, 0)
		return e.Layout(gtx, th.Shaper, th.UIFont, p.th.Sp(theme.Body), colorOp(gtx, th.Fg), colorOp(gtx, theme.Mix(th.SurfaceElevated, th.Primary, 0.35)))
	})
	o.Pop()
	return gl.Dimensions{Size: image.Pt(w, h)}
}

func (p *Page) searchField(gtx gl.Context) gl.Dimensions {
	return p.field(gtx, &p.search, "Search settings", true)
}

// row is one setting: a label, a line about it, and its control on the
// right (or under it, when wide).
type row struct {
	label, desc string
	extra       string         // more text the search matches
	keys        []config.Chord // a shortcut's chords, which a search by keys finds
	wide        bool
	control     gl.Widget
	below       gl.Widget // a prompt under the row, like a shortcut conflict
	bare        bool      // control draws its own frame, as the Timing panels do
}

type section struct {
	title, desc string
	rows        []row
	anchor      bool // the page scrolls to it when the preset editor opens
}

// filterRows is the rows q matches: by words, or for keys such as
// "ctrl+shift+d", the rows bound to that chord.
func filterRows(rs []row, q string) []row {
	c, chord := config.KeyQuery(q)
	var out []row
	for _, r := range rs {
		if chord && slices.Contains(r.keys, c) || !chord && matches(q, r.label, r.desc, r.extra) {
			out = append(out, r)
		}
	}
	return out
}

// searchSections is category i's sections cut to the rows that match q.
// An open preset editor keeps its sections whole, so a search never hides
// its buttons or its form.
func (p *Page) searchSections(i int, q string) []section {
	var secs []section
	for _, sec := range p.sections(i) {
		if p.pr.open && sec.anchor {
			secs = append(secs, sec)
		} else if rs := filterRows(sec.rows, q); len(rs) > 0 {
			secs = append(secs, section{title: sec.title, rows: rs})
		}
	}
	return secs
}

// content is the scrolling right side: the category (or every match of
// the search) as cards of rows, at most 800dp wide.
func (p *Page) content(gtx gl.Context, q string) gl.Dimensions {
	th := p.th
	var items []gl.Widget
	space := func(h unit.Dp) { items = append(items, gl.Spacer{Height: h}.Layout) }
	title, desc := categories[p.cat].name, categories[p.cat].desc
	if q != "" {
		title, desc = "Search", "Settings matching “"+q+"”."
	}
	items = append(items, func(gtx gl.Context) gl.Dimensions { return p.header(gtx, title, desc) })
	if len(p.probs) > 0 || p.err != "" {
		space(16)
		items = append(items, p.alert)
	}
	addSections := func(secs []section) {
		for _, sec := range secs {
			space(24)
			if sec.anchor && p.pr.scroll {
				p.pr.scroll = false
				p.list.Position = gl.Position{First: len(items)}
			}
			if sec.title != "" {
				items = append(items, func(gtx gl.Context) gl.Dimensions {
					return gl.Flex{Axis: gl.Vertical}.Layout(gtx,
						gl.Rigid(func(gtx gl.Context) gl.Dimensions {
							return p.text(gtx, weight(th.UIFont, font.Medium), p.th.Sp(theme.Body), th.Fg, sec.title)
						}),
						gl.Rigid(func(gtx gl.Context) gl.Dimensions {
							if sec.desc == "" {
								return gl.Dimensions{}
							}
							return gl.Inset{Top: 2}.Layout(gtx, func(gtx gl.Context) gl.Dimensions {
								return p.para(gtx, th.UIFont, p.th.Sp(theme.Small), th.Muted, sec.desc)
							})
						}),
					)
				})
				space(10)
			}
			for i, r := range sec.rows {
				first, last := i == 0, i == len(sec.rows)-1
				items = append(items, func(gtx gl.Context) gl.Dimensions { return p.card(gtx, r, first, last) })
			}
		}
	}
	if p.cat != catUsage && p.cat != catCouncil {
		p.us.mu.Lock()
		p.us.limitsGen = 0
		p.us.mu.Unlock()
	} else if q == "" {
		p.refreshLimits()
	}
	if q == "" && p.cat == catModels {
		return p.modelsContent(gtx)
	}
	if q == "" && p.cat == catKeys {
		space(24)
		items = append(items, p.keyBar)
		secs, msg := p.keyResults()
		addSections(secs)
		if len(secs) == 0 {
			space(24)
			items = append(items, func(gtx gl.Context) gl.Dimensions {
				return p.para(gtx, th.UIFont, p.th.Sp(theme.Body), th.Muted, msg)
			})
		}
	} else if q == "" {
		addSections(p.sections(p.cat))
	} else {
		found := false
		for i, c := range categories {
			secs := p.searchSections(i, q)
			if len(secs) == 0 {
				continue
			}
			found = true
			if secs[0].title == "" {
				secs[0].title = c.name
			} else {
				secs[0].title = c.name + " · " + secs[0].title
			}
			addSections(secs)
		}
		if !found {
			space(24)
			msg := noMatch(q, config.Chord{}, "No settings match. Search looks at names, descriptions and shortcuts.")
			items = append(items, func(gtx gl.Context) gl.Dimensions {
				return p.para(gtx, th.UIFont, p.th.Sp(theme.Body), th.Muted, msg)
			})
		}
	}
	space(40)

	p.list.Axis = gl.Vertical
	return p.list.Layout(gtx, len(items), func(gtx gl.Context, i int) gl.Dimensions {
		w := gtx.Constraints.Max.X
		inner := min(gtx.Dp(800), w-2*gtx.Dp(32))
		x := (w - inner) / 2
		top := 0
		if i == 0 {
			top = gtx.Dp(40)
		}
		g := gtx
		g.Constraints = gl.Constraints{Min: image.Pt(inner, 0), Max: image.Pt(inner, gtx.Constraints.Max.Y)}
		o := op.Offset(image.Pt(x, top)).Push(gtx.Ops)
		d := items[i](g)
		o.Pop()
		return gl.Dimensions{Size: image.Pt(w, d.Size.Y+top)}
	})
}

func (p *Page) header(gtx gl.Context, title, desc string) gl.Dimensions {
	th := p.th
	return gl.Flex{Alignment: gl.Start}.Layout(gtx,
		gl.Flexed(1, func(gtx gl.Context) gl.Dimensions {
			return gl.Flex{Axis: gl.Vertical}.Layout(gtx,
				gl.Rigid(func(gtx gl.Context) gl.Dimensions {
					return p.text(gtx, weight(th.UIFont, font.Medium), p.sp(20), th.Fg, title)
				}),
				gl.Rigid(gl.Spacer{Height: 4}.Layout),
				gl.Rigid(func(gtx gl.Context) gl.Dimensions {
					return p.para(gtx, th.UIFont, p.th.Sp(theme.Body), th.Muted, desc)
				}),
			)
		}),
		gl.Rigid(gl.Spacer{Width: 16}.Layout),
		gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			c := p.btn("close")
			for c.Clicked(gtx) {
				p.result = Closed
			}
			return kit.ButtonHint(gtx, th, c, secondary, kit.Medium, "Close", "Esc")
		}),
	)
}

// alert lists config problems and a failed save, like aide's danger box.
func (p *Page) alert(gtx gl.Context) gl.Dimensions {
	th := p.th
	gtx.Constraints.Min.X = gtx.Constraints.Max.X
	return boxed(gtx, theme.Mix(th.Surface, th.Red, 0.08), theme.Mix(th.Surface, th.Red, 0.35), gtx.Dp(6), image.Pt(gtx.Dp(12), gtx.Dp(10)), func(gtx gl.Context) gl.Dimensions {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		var kids []gl.FlexChild
		line := func(f font.Font, size unit.Sp, c, s string) {
			kids = append(kids, gl.Rigid(func(gtx gl.Context) gl.Dimensions {
				col := th.Red
				if c == "fg" {
					col = th.Fg
				}
				return p.para(gtx, f, size, col, s)
			}))
		}
		if p.err != "" {
			line(weight(th.UIFont, font.Medium), p.th.Sp(theme.Body), "red", "Could not save: "+p.err)
		}
		if len(p.probs) > 0 {
			if p.err != "" {
				kids = append(kids, gl.Rigid(gl.Spacer{Height: 8}.Layout))
			}
			line(weight(th.UIFont, font.Medium), p.th.Sp(theme.Body), "red", "config.toml has problems. These entries use their defaults until fixed; changes here still save.")
			kids = append(kids, gl.Rigid(gl.Spacer{Height: 4}.Layout))
			for i, pr := range p.probs {
				if i == 8 {
					line(th.UIFont, p.th.Sp(theme.Small), "fg", fmt.Sprintf("and %d more (pitwall config check)", len(p.probs)-8))
					break
				}
				line(th.MonoFont, p.th.Sp(theme.Small), "fg", pr)
			}
		}
		return gl.Flex{Axis: gl.Vertical}.Layout(gtx, kids...)
	})
}

// card draws one row as part of a bordered card: rounded on top for the
// first, at the bottom for the last, a hairline between rows.
func (p *Page) card(gtx gl.Context, r row, first, last bool) gl.Dimensions {
	if r.bare {
		return r.control(gtx)
	}
	th := p.th
	pad := image.Pt(gtx.Dp(16), gtx.Dp(12))
	w := gtx.Constraints.Max.X
	m := op.Record(gtx.Ops)
	g := gtx
	g.Constraints = gl.Constraints{Max: image.Pt(w-2*pad.X, gtx.Constraints.Max.Y)}
	g.Constraints.Min.X = g.Constraints.Max.X
	d := p.rowContent(g, r)
	call := m.Stop()
	sz := image.Pt(w, d.Size.Y+2*pad.Y)
	rad := gtx.Dp(8)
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

func (p *Page) rowContent(gtx gl.Context, r row) gl.Dimensions {
	th := p.th
	if r.label == "" {
		return r.control(gtx) // a control that is the whole card
	}
	labels := func(gtx gl.Context) gl.Dimensions {
		return gl.Flex{Axis: gl.Vertical}.Layout(gtx,
			gl.Rigid(func(gtx gl.Context) gl.Dimensions {
				return p.para(gtx, weight(th.UIFont, font.Medium), p.th.Sp(theme.Body), th.Fg, r.label)
			}),
			gl.Rigid(func(gtx gl.Context) gl.Dimensions {
				if r.desc == "" {
					return gl.Dimensions{}
				}
				return gl.Inset{Top: 2}.Layout(gtx, func(gtx gl.Context) gl.Dimensions {
					return p.para(gtx, th.UIFont, p.th.Sp(theme.Small), th.Muted, r.desc)
				})
			}),
		)
	}
	var kids []gl.FlexChild
	if r.wide {
		kids = append(kids, gl.Rigid(labels), gl.Rigid(gl.Spacer{Height: 12}.Layout), gl.Rigid(r.control))
	} else {
		kids = append(kids, gl.Rigid(func(gtx gl.Context) gl.Dimensions { return p.rowLine(gtx, labels, r.control) }))
	}
	if r.below != nil {
		kids = append(kids, gl.Rigid(gl.Spacer{Height: 10}.Layout), gl.Rigid(r.below))
	}
	return gl.Flex{Axis: gl.Vertical}.Layout(gtx, kids...)
}

// sections are a category's rows.
func (p *Page) sections(cat int) []section {
	switch cat {
	case catAppearance:
		return p.appearance()
	case catKeys:
		return p.shortcuts()
	case catTerminal:
		return p.terminal()
	case catAgents:
		return p.agents()
	case catModels:
		return p.modelsSearchSections()
	case catFleet:
		return p.fleet()
	case catCouncil:
		return p.council()
	case catNotify:
		return p.notifications()
	case catUsage:
		return p.usage()
	case catErrors:
		return p.agentErrors()
	case catTiming:
		return p.timing()
	case catPhone:
		return p.phone()
	case catAbout:
		return p.about()
	}
	return nil
}

func (p *Page) appearance() []section {
	f := p.s.Font
	var names []string
	for _, t := range p.themes {
		names = append(names, t.Name)
	}
	themeRows := []row{
		{label: "Theme", desc: "Window and terminal colors. Custom themes are themes/<name>.toml next to config.toml.",
			extra: "color colour dark light " + strings.Join(names, " "), wide: true, control: p.themeCards},
		{label: "Import theme", desc: "Import a Ghostty theme, an iTerm2 .itermcolors file, a folder of themes, or an installed Ghostty theme by name.",
			extra:   "import ghostty iterm iterm2 itermcolors scheme palette custom",
			control: p.importThemeControl, below: p.importThemeBelowWidget()},
		{label: "Follow system", desc: "Switch between a light and a dark theme to match your system appearance.",
			extra:   "follow_system system light dark auto appearance",
			control: p.followSystemToggle()},
	}
	if p.s.FollowSystem {
		themeRows = append(themeRows,
			row{label: "Light theme", desc: "Theme used when the system is in light mode.",
				extra:   "theme_light light system appearance " + strings.Join(names, " "),
				control: p.themePicker("theme_light", p.s.ThemeLight, "aide-light")},
			row{label: "Dark theme", desc: "Theme used when the system is in dark mode.",
				extra:   "theme_dark dark system appearance " + strings.Join(names, " "),
				control: p.themePicker("theme_dark", p.s.ThemeDark, "aide-dark")},
		)
	}
	return []section{
		{rows: themeRows},
		{title: "Text", rows: []row{
			{label: "Interface font", desc: "Sidebar, dialogs and this page. Geist ships with pitwall.", extra: "ui family typeface",
				control: p.fontPicker("ui_family", f.UIFamily, config.DefaultUIFamily)},
			{label: "Interface text size", extra: "ui font", control: p.stepper("Interface text size", "font", "ui_size", f.UISize, 6, 48, 1, config.DefaultUISize)},
			{label: "Chat text size", desc: "Messages and the composer in the desktop chat, and its code until you set the chat code size. Follows the interface text size until you change it.",
				extra: "chat_size font zoom bigger smaller", control: p.stepper("Chat text size", "font", "chat_size", f.ChatSize, 6, 48, 1, f.UISize)},
			{label: "Chat code size", desc: "Code blocks, diffs, commands and tool output in the desktop chat. Follows the chat text size until you change it.",
				extra: "chat_code_size font mono code", control: p.stepper("Chat code size", "font", "chat_code_size", cmp.Or(f.ChatCodeSize, f.ChatSize), 6, 48, 1, f.ChatSize)},
			{label: "Terminal font", desc: "Any installed family. Characters it lacks come from mono_fallback, then any monospace font.", extra: "mono family typeface",
				control: p.fontPicker("mono_family", f.MonoFamily, config.DefaultMonoFamily)},
			{label: "Terminal text size", extra: "mono font", control: p.stepper("Terminal text size", "font", "mono_size", f.MonoSize, 6, 48, 1, config.DefaultMonoSize)},
			{label: "Line height", desc: "Terminal rows as a multiple of the font's height.", extra: "spacing",
				control: p.stepper("Line height", "font", "line_height", f.LineHeight, 0.8, 3, 0.05, 1)},
		}},
		{title: "Chat", rows: []row{
			{label: "Claude Code", desc: "Chat starts Claude Code as a desktop chat and shows its terminal panes as that chat. Terminal runs and shows the TUI. Either way the other is one key away.",
				extra: "chat claude terminal tui mode desktop", control: p.choice("chat", "claude", []string{"chat", "terminal"}, []string{"Chat", "Terminal"}, p.s.Chat.Claude)},
			{label: "Codex", desc: "Chat shows a pane running Codex's TUI as a desktop chat once its hooks name the session. Terminal shows the TUI.",
				extra: "chat codex terminal tui mode desktop", control: p.choice("chat", "codex", []string{"chat", "terminal"}, []string{"Chat", "Terminal"}, p.s.Chat.Codex)},
			{label: "Antigravity", desc: "Chat starts agy from New task as a desktop chat and shows its TUI panes as chats. Terminal runs and shows the TUI.",
				extra: "chat antigravity agy terminal tui mode desktop", control: p.choice("chat", "antigravity", []string{"chat", "terminal"}, []string{"Chat", "Terminal"}, p.s.Chat.Antigravity)},
			{label: "Chat layout", desc: "Column folds each turn's tool calls into one work log. Ledger adds a time and agent gutter beside a 768 dp text column, lists each tool call as its own row, puts the plan in a strip under the header, and docks a floating composer card.",
				extra: "layout column ledger view chat_layout", control: p.labeled("chat.layout", []string{config.ChatColumn, config.ChatLedger}, []string{"Column", "Ledger"}, cmp.Or(p.s.Chat.Layout, config.ChatColumn), func(o string) {
					if o == config.ChatColumn {
						p.save("chat", "layout", nil)
					} else {
						p.saveValue("chat", "layout", config.Quote(o))
					}
				})},
			{label: "Chat width", desc: "How wide the desktop chat's messages and composer grow. Comfortable is 736 dp, standard 960 dp, full the whole tab.",
				extra: "width column reading comfortable standard full", control: p.labeled("chat.width", []string{"comfortable", "standard", "full"}, []string{"Comfortable", "Standard", "Full"}, chatWidthName(p.s.Chat.Width), func(o string) {
					if o == "standard" {
						p.save("chat", "width", nil)
					} else {
						p.saveValue("chat", "width", config.Quote(o))
					}
				})},
			{label: "Tool calls in chat", desc: "Failed only hides a call once it succeeds. None hides every call and shows thinking while the agent works. Zen shows only your messages and each turn's final reply. Errors, approvals and questions always show. The chat header's Tools menu picks these.",
				extra: "tool_calls tools hide zen failed calls commands headlines", control: p.labeled("chat.tool_calls", config.ToolModes, []string{"All", "Failed only", "None", "Zen", "Headlines"}, cmp.Or(p.s.Chat.ToolCalls, config.ToolsAll), func(o string) {
					if o == config.ToolsAll {
						p.save("chat", "tool_calls", nil)
					} else {
						p.saveValue("chat", "tool_calls", config.Quote(o))
					}
				})},
		}},
		{title: "Panes", rows: []row{
			{label: "Dim inactive panes", desc: "Veil every pane in a split except the focused one. A single pane is never dimmed.",
				extra:   "dim_inactive_panes dim panes unfocused inactive split veil focus",
				control: p.onOff("appearance", "dim_inactive_panes", p.s.DimInactivePanes)},
			{label: "Confirm close", desc: "Ask before closing a tab or pane with an agent working or waiting on you mid-turn. Pinned tabs always ask to unpin first.",
				extra: "confirm_close stop kill agent tab", control: p.toggle("appearance", "confirm_close", p.s.ConfirmClose)},
			{label: "Pane gap", desc: "Space between split panes, in dp.", extra: "spacing split",
				control: p.stepper("Pane gap", "layout", "pane_gap", p.s.PaneGap, 0, 64, 1, config.DefaultPaneGap)},
			{label: "Pane margin", desc: "Space between the panes and the window edges and sidebar, in dp.", extra: "spacing padding",
				control: p.stepper("Pane margin", "layout", "pane_margin", p.s.PaneMargin, 0, 64, 1, config.DefaultPaneMargin)},
		}},
		{title: "Motion", rows: []row{
			{label: "Reduce motion", desc: "Show dialogs, menus, hover and focus changes at once instead of easing them in.",
				extra: "animation reduce_motion", control: p.toggle("appearance", "reduce_motion", p.s.ReduceMotion)},
		}},
		{title: "Sidebar", rows: []row{
			{label: "Machine load", desc: "CPU, memory and disk for each machine, at the foot of the sidebar.",
				extra: "machine_load cpu memory disk load strip traces overload", control: p.dropdown("sidebar", "machine_load",
					[]string{config.MachineLoadAlways, config.MachineLoadWarn, config.MachineLoadOff},
					[]string{"Always", "When overloaded", "Off"},
					cmp.Or(p.s.Sidebar.MachineLoad, config.MachineLoadAlways))},
			{label: "View", desc: "The tree lists tabs under their groups. The inbox lists every agent tab by what it needs from you. The button left of + in the sidebar's header switches too.",
				extra: "inbox tree list view sections", control: p.choice("sidebar", "view", []string{"tree", "inbox"}, []string{"Tree", "Inbox"}, !p.s.Sidebar.Inbox)},
			{label: "Workers", desc: "The tabs an agent opened. Folded lists them as small rows under its tab's row. Separate gives each a row of its own: under its tab behind a bar of their states in the tree, sorted on its own in the inbox.",
				extra: "workers fleet fold folded separate subagents", control: p.choice("sidebar", "workers", []string{"folded", "separate"}, []string{"Folded", "Separate"}, !p.s.Sidebar.SeparateWorkers)},
			{label: "Machines", desc: "How a shared session splits its tabs by machine. Divider draws a thin labelled line above each machine's tabs. Sections gives each machine a header that collapses and counts what needs you.",
				extra: "host hosts machine machines shared divider sections host_sections", control: p.choice("appearance", "host_sections", []string{"divider", "sections"}, []string{"Divider", "Sections"}, !p.s.HostSections)},
			{label: "Working section", desc: "In the inbox, move tabs whose agent works now out of Waiting on you into a section of their own.",
				extra: "inbox working shelf working_shelf", control: p.toggle("sidebar", "working_shelf", p.s.Sidebar.WorkingShelf)},
			{label: "Sessions", desc: "Show host headings and sessions above the tabs in a window with several hosts. Waiting agents stay visible when off.",
				extra: "host list sessions", control: p.toggle("sidebar", "sessions", p.s.Sidebar.Sessions)},
			{label: "Session preview", desc: "Hover a session in the host list to see its tabs, most urgent first.",
				extra: "host hover tabs session_preview", control: p.toggle("sidebar", "session_preview", p.s.Sidebar.SessionPreview)},
			{label: "Ports", desc: "Show the port of a tab's dev server on its row, such as :3010. Click it to open the page. When off, a worktree's ports are still in its hover card, and a chat's servers in its side panel.",
				extra: "port dev server localhost url ports", control: p.toggle("sidebar", "ports", p.s.Sidebar.Ports)},
			{label: "Settle after days", desc: "Move a tab to the inbox's Settled section after this many days without agent activity. 0 never does. Pinned and snoozed tabs stay.",
				extra: "inbox settle idle settle_after_days", control: p.stepper("Settle after days", "sidebar", "settle_after_days", float64(p.s.Sidebar.SettleAfterDays), 0, 365, 1, config.DefaultSettleAfterDays)},
			{label: "Settle on merge", desc: "Move a tab to Settled once its pull request merges. Pinned tabs stay.",
				extra: "inbox settle merged pull request settle_on_merge", control: p.toggle("sidebar", "settle_on_merge", p.s.Sidebar.SettleOnMerge)},
			{label: "Remote control", desc: "Mark a tab under its agent's icon while you can drive the agent from another device: Claude Code with /remote-control on.",
				extra: "remote_control rc phone claude.ai", control: p.toggle("appearance", "remote_control", p.s.RemoteControl)},
		}},
	}
}

// chatWidthName is [chat] width's value for a resolved width in dp.
func chatWidthName(dp int) string {
	switch dp {
	case config.ChatComfortable:
		return "comfortable"
	case 0:
		return "full"
	}
	return "standard"
}

// stepper is aide-styled − value + with a reset arrow once the value is
// not the default. The default is written by removing the key.
// name is the row's label, which an out-of-range error names.
func (p *Page) stepper(name, table, k string, v, lo, hi, step, def float64) gl.Widget {
	whole := step == math.Trunc(step) && lo == math.Trunc(lo) && hi == math.Trunc(hi)
	return p.numStepper(table, k, name, v, lo, hi, step, def, whole)
}

// stepperOf lays out the buttons and the value they change: - is off at
// lo and + at hi. A nil value widget displays the current number as text.
// A write still in flight shows as the value, so a quick second click
// steps on from it.
func (p *Page) stepperOf(table, k string, v, lo, hi, step, def float64, set func(float64), value gl.Widget) gl.Widget {
	id := table + "." + k
	if s, ok := p.pending[id]; ok {
		if n, ok := config.ParseNumber(s); ok {
			v = n
		}
	}
	return func(gtx gl.Context) gl.Dimensions {
		th := p.th
		to := func(n float64) {
			n = min(hi, max(lo, n))
			p.pend(id, config.Number(n), func() { set(n) })
			v = n
		}
		for p.btn(id + "-").Clicked(gtx) {
			if v > lo {
				to(stepped(v, step, false))
			}
		}
		for p.btn(id + "+").Clicked(gtx) {
			if v < hi {
				to(stepped(v, step, true))
			}
		}
		for p.btn(id + "reset").Clicked(gtx) {
			to(def)
		}
		return hstack(gtx, 4,
			p.resetSlot(id+"reset", v != def),
			func(gtx gl.Context) gl.Dimensions {
				return boxed(gtx, th.SurfaceElevated, th.Border, gtx.Dp(6), image.Point{}, func(gtx gl.Context) gl.Dimensions {
					return hstack(gtx, 0,
						func(gtx gl.Context) gl.Dimensions { return p.iconButtonWhen(gtx, p.btn(id+"-"), minusGlyph, v > lo) },
						func(gtx gl.Context) gl.Dimensions {
							if value != nil {
								return value(gtx)
							}
							w := gtx.Dp(52)
							m := op.Record(gtx.Ops)
							d := p.text(gtx, th.UIFont, p.th.Sp(theme.Body), th.Fg, config.Number(v))
							call := m.Stop()
							o := op.Offset(image.Pt((w-d.Size.X)/2, 0)).Push(gtx.Ops)
							call.Add(gtx.Ops)
							o.Pop()
							return gl.Dimensions{Size: image.Pt(w, d.Size.Y)}
						},
						func(gtx gl.Context) gl.Dimensions { return p.iconButtonWhen(gtx, p.btn(id+"+"), plusGlyph, v < hi) },
					)
				})
			},
		)
	}
}

// stepped is v one step up or down, rounded to the step's decimals so
// 1.1 + 0.05 is 1.15, not 1.1500000000000001. A v finer than the step's
// decimals, as ui_size = 13.5 is for a step of 1, moves to the nearest
// such number that way.
func stepped(v, step float64, up bool) float64 {
	_, frac, _ := strings.Cut(strconv.FormatFloat(step, 'f', -1, 64), ".")
	scale := math.Pow10(len(frac))
	x := v * scale
	switch r := math.Round(x); {
	case math.Abs(x-r) > 1e-6 && up:
		return math.Ceil(x) / scale
	case math.Abs(x-r) > 1e-6:
		return math.Floor(x) / scale
	case up:
		return (r + math.Round(step*scale)) / scale
	default:
		return (r - math.Round(step*scale)) / scale
	}
}

// pend runs write, which saves v for the control id. While the write is
// in flight off the UI goroutine, p.pending[id] keeps v for the control
// to show, and to step on from, until the config reloads.
func (p *Page) pend(id, v string, write func()) {
	before := p.inflight
	write()
	if p.inflight > before {
		if p.pending == nil {
			p.pending = map[string]string{}
		}
		p.pending[id] = v
	}
}

// resetSlot is the reset arrow when shown, else the space it takes, so
// controls line up.
func (p *Page) resetSlot(id string, shown bool) gl.Widget {
	return func(gtx gl.Context) gl.Dimensions {
		if !shown {
			return gl.Dimensions{Size: image.Pt(p.ctl(gtx, 28), p.ctl(gtx, 28))}
		}
		return p.iconButton(gtx, p.btn(id), resetGlyph)
	}
}

// toggle is a switch for a bool key, primary when on. A click writes the
// other value.
func (p *Page) toggle(table, k string, on bool) gl.Widget {
	return p.toggleAs(table, k, on, func(b bool) string { return fmt.Sprint(b) })
}

// onOff is a switch for a string key that reads "on" or "off".
func (p *Page) onOff(table, k string, on bool) gl.Widget {
	return p.toggleAs(table, k, on, func(b bool) string { return config.Quote(map[bool]string{true: "on", false: "off"}[b]) })
}

// toggleAs is a switch for table.k that saves enc of the new state. A
// write still in flight shows as the state, so a quick second click turns
// it back.
func (p *Page) toggleAs(table, k string, on bool, enc func(bool) string) gl.Widget {
	id := table + "." + k
	if v, ok := p.pending[id]; ok {
		on = v == enc(true)
	}
	return p.switchOf(id, on, func() {
		on = !on
		v := enc(on)
		p.pend(id, v, func() { p.saveValue(table, k, v) })
	})
}

// switchOf is a switch with button id that runs flip on a click.
func (p *Page) switchOf(id string, on bool, flip func()) gl.Widget {
	return func(gtx gl.Context) gl.Dimensions {
		th := p.th
		c := p.btn(id)
		for c.Clicked(gtx) {
			flip()
			on = !on
		}
		return kit.Switch(gtx, th, c, on)
	}
}

// segmented is a row of options with the current one raised.
// choice is a two-way segmented control for an on-or-off string setting:
// opts[0] is on, opts[1] off.
// labels are what the options read as, in the same order.
func (p *Page) choice(table, k string, opts, labels []string, on bool) gl.Widget {
	cur := opts[1]
	if on {
		cur = opts[0]
	}
	return p.labeled(table+"."+k, opts, labels, cur, func(o string) { p.saveValue(table, k, config.Quote(o)) })
}

func (p *Page) segmented(id string, opts []string, cur string, pick func(string)) gl.Widget {
	return p.labeled(id, opts, nil, cur, pick)
}

// labeled is segmented with labels for the options, nil to show them as
// they are.
func (p *Page) labeled(id string, opts, labels []string, cur string, pick func(string)) gl.Widget {
	return func(gtx gl.Context) gl.Dimensions {
		th := p.th
		if v, ok := p.pending[id]; ok {
			cur = v
		}
		for _, o := range opts {
			for p.btn(id + ":" + o).Clicked(gtx) {
				if o != cur {
					p.pend(id, o, func() { pick(o) })
					if _, ok := p.pending[id]; ok {
						cur = o
					}
				}
			}
		}
		return boxed(gtx, th.SurfaceElevated, th.Border, gtx.Dp(6), image.Pt(gtx.Dp(2), gtx.Dp(2)), func(gtx gl.Context) gl.Dimensions {
			var ws []gl.Widget
			for i, o := range opts {
				c := p.btn(id + ":" + o)
				ws = append(ws, func(gtx gl.Context) gl.Dimensions {
					return kit.Clickable(gtx, c, func(gtx gl.Context) gl.Dimensions {
						label := o
						if labels != nil {
							label = labels[i]
						} else if label == "" {
							label = "None"
						}
						fg, f := th.Muted, th.UIFont
						m := op.Record(gtx.Ops)
						if o == cur {
							fg, f = th.Fg, weight(f, font.Medium)
						} else if c.Hovered() {
							fg = th.Fg
						}
						d := p.text(gtx, f, p.th.Sp(theme.Body), fg, label)
						call := m.Stop()
						sz := image.Pt(d.Size.X+2*gtx.Dp(10), p.ctl(gtx, 24))
						if o == cur {
							rrect(gtx, theme.Mix(th.SurfaceElevated, th.Fg, 0.1), image.Rectangle{Max: sz}, gtx.Dp(4))
						}
						if gtx.Focused(c) {
							kit.FocusRing(gtx, th, image.Rectangle{Max: sz}, gtx.Dp(4))
						}
						oo := op.Offset(sz.Sub(d.Size).Div(2)).Push(gtx.Ops)
						call.Add(gtx.Ops)
						oo.Pop()
						return gl.Dimensions{Size: sz}
					})
				})
			}
			return hstack(gtx, 2, ws...)
		})
	}
}

func (p *Page) shortcuts() []section {
	b := p.s.Keys
	preset := config.Preset(b.Preset)
	holdName := func(m key.Modifiers) string {
		if m == 0 {
			return ""
		}
		return strings.TrimSuffix(config.Chord{Mods: m}.String(), "+")
	}
	general := section{rows: []row{
		{label: "Preset", desc: "conventional follows Linux terminals (Ghostty, kitty, GNOME Terminal); aide is aide's Alt-key layout; mac puts the keys on Cmd, as macOS apps do. Shortcuts you changed stay changed.",
			extra: "keys layout conventional aide mac macos cmd command super", control: p.segmented("preset", config.Presets, b.Preset, func(o string) {
				p.saveValue("keys", "preset", config.Quote(o))
			})},
	}}
	if !config.SwitcherHidden {
		general.rows = append(general.rows, row{label: "Switcher hold key", desc: "Holding it shows every tab; the tab keys then walk them all.", extra: "modifier alt super ctrl switcher",
			control: p.segmented("hold", []string{"", "Alt", "Super", "Ctrl"}, holdName(b.Hold), func(o string) {
				if o == holdName(preset.Hold) {
					p.save("keys", "switcher_modifier", nil)
				} else {
					p.saveValue("keys", "switcher_modifier", config.Quote(o))
				}
			})})
	}
	var global, sessions, tab, pane []row
	for _, a := range config.Actions() {
		if a.Name == "toggle_skillshare" && !p.Skillshare {
			continue // nothing about skillshare shows without it
		}
		cs := chordsOf(b, a.Name, tableOf(a))
		var names []string
		for _, c := range cs {
			names = append(names, c.String())
		}
		r := row{label: firstSentence(a.Doc), desc: a.Name, extra: a.Doc + " " + strings.Join(names, " "), keys: cs,
			control: p.chords(a), below: p.below(a)}
		if a.Tab {
			r.label = "Tab mode: " + strings.ToLower(r.label[:1]) + r.label[1:]
			tab = append(tab, r)
		} else if a.Pane {
			r.label = "Pane mode: " + strings.ToLower(r.label[:1]) + r.label[1:]
			pane = append(pane, r)
		} else if strings.HasPrefix(a.Name, "session_") {
			sessions = append(sessions, r)
		} else {
			global = append(global, r)
		}
	}
	tabDesc := "Off: give tab_prefix a shortcut above to use these."
	if cs := b.Global["tab_prefix"]; len(cs) > 0 {
		tabDesc = "After " + cs[0].String() + ", one key runs one of these."
	}
	paneDesc := "Off: give pane_prefix a shortcut above to use these."
	if cs := b.Global["pane_prefix"]; len(cs) > 0 {
		paneDesc = "After " + cs[0].String() + ", these keys act on panes until Esc or Enter."
	}
	return []section{general, {title: "Shortcuts", rows: global},
		{title: "Sessions", desc: "A session is a set of tabs and groups with a name, like a tmux session. The switcher shows them all, live.", rows: sessions},
		{title: "Tab mode", desc: tabDesc, rows: tab}, {title: "Pane mode", desc: paneDesc, rows: pane}}
}

// chords is an action's control: a keycap per chord (click to record), +
// to add one, and a reset arrow when it differs from the preset.
func (p *Page) chords(a config.Action) gl.Widget {
	return func(gtx gl.Context) gl.Dimensions {
		th := p.th
		b := p.s.Keys
		cs := chordsOf(b, a.Name, tableOf(a))
		id := fmt.Sprint("k:", tableOf(a), ":", a.Name)
		recording := p.rec.action == a.Name && p.rec.table == tableOf(a)
		var ws []gl.Widget
		cap := func(i int, label string) {
			c := p.btn(fmt.Sprint(id, ":", i))
			for c.Clicked(gtx) {
				p.startRecord(slot{a.Name, tableOf(a), i})
			}
			hot := recording && p.rec.index == i
			if hot {
				label = "Press keys…"
			}
			ws = append(ws, func(gtx gl.Context) gl.Dimensions {
				return kit.Clickable(gtx, c, func(gtx gl.Context) gl.Dimensions {
					d := p.keycap(gtx, label, hot, c.Hovered())
					if gtx.Focused(c) {
						kit.FocusRing(gtx, th, image.Rectangle{Max: d.Size}, gtx.Dp(4))
					}
					return d
				})
			})
		}
		for i, c := range cs {
			cap(i, c.String())
		}
		if recording && p.rec.index < 0 {
			cap(-1, "")
		}
		if len(ws) == 0 {
			ws = append(ws, func(gtx gl.Context) gl.Dimensions {
				return p.text(gtx, th.UIFont, p.th.Sp(theme.Small), th.Muted, "Unbound")
			})
		}
		add := p.btn(id + ":add")
		for add.Clicked(gtx) {
			p.startRecord(slot{a.Name, tableOf(a), -1})
		}
		ws = append(ws, func(gtx gl.Context) gl.Dimensions { return p.iconButton(gtx, add, plusGlyph) })
		def := presetChords(b.Preset, a.Name, tableOf(a))
		for p.btn(id + ":reset").Clicked(gtx) {
			p.write(edit{a.Name, tableOf(a), def})
		}
		ws = append(ws, p.resetSlot(id+":reset", !slices.Equal(cs, def)))
		return hstack(gtx, 6, ws...)
	}
}

func (p *Page) actionLabel(name, table string) string {
	for _, a := range config.Actions() {
		if a.Name == name && tableOf(a) == table {
			return firstSentence(a.Doc)
		}
	}
	return name
}

// below is the recording hint or the conflict prompt under an action.
func (p *Page) below(a config.Action) gl.Widget {
	th := p.th
	if p.rec.action == a.Name && p.rec.table == tableOf(a) {
		return func(gtx gl.Context) gl.Dimensions {
			return p.para(gtx, th.UIFont, p.th.Sp(theme.Small), th.Primary, "Press the new shortcut. Esc cancels, Backspace removes this one.")
		}
	}
	c := p.conflict
	if c == nil || c.action != a.Name || c.table != tableOf(a) {
		return nil
	}
	return func(gtx gl.Context) gl.Dimensions {
		for p.btn("swap").Clicked(gtx) {
			p.write(record(p.s.Keys, c.slot, c.chord, true)...)
			p.conflict = nil
		}
		for p.btn("nope").Clicked(gtx) {
			p.conflict = nil
		}
		other := p.actionLabel(c.other, c.table)
		msg := c.chord.String() + " already runs “" + other + "”. "
		if cur := chordsOf(p.s.Keys, c.action, c.table); c.index >= 0 && c.index < len(cur) {
			msg += "Swap gives it " + cur[c.index].String() + "."
		} else {
			msg += "Swap takes it from there."
		}
		return boxed(gtx, theme.Mix(th.SurfaceSecondary, th.Yellow, 0.08), theme.Mix(th.SurfaceSecondary, th.Yellow, 0.35), gtx.Dp(6), image.Pt(gtx.Dp(10), gtx.Dp(6)), func(gtx gl.Context) gl.Dimensions {
			gtx.Constraints.Min.X = gtx.Constraints.Max.X
			return gl.Flex{Alignment: gl.Middle}.Layout(gtx,
				gl.Flexed(1, func(gtx gl.Context) gl.Dimensions {
					return p.para(gtx, th.UIFont, p.th.Sp(theme.Small), th.Fg, msg)
				}),
				gl.Rigid(gl.Spacer{Width: 12}.Layout),
				gl.Rigid(func(gtx gl.Context) gl.Dimensions {
					return hstack(gtx, 6,
						func(gtx gl.Context) gl.Dimensions { return p.button(gtx, p.btn("nope"), ghost, "Cancel") },
						func(gtx gl.Context) gl.Dimensions { return p.button(gtx, p.btn("swap"), primary, "Swap") },
					)
				}),
			)
		})
	}
}

func (p *Page) terminal() []section {
	return append([]section{{rows: []row{
		{label: "Copy on select", desc: "Selecting text with the mouse copies it to the clipboard. The copy shortcut works either way.", extra: "clipboard selection mouse copy_on_select",
			control: p.toggle("terminal", "copy_on_select", p.s.CopyOnSelect)},
		{label: "Links", desc: "Underline web and file links in panes. Ctrl+click opens one in your browser, even inside Claude Code or Codex.", extra: "url hyperlink browser open ctrl click links",
			control: p.toggle("terminal", "links", p.s.Links)},
		{label: "Clipboard from programs", desc: "Programs such as Neovim and tmux, also over ssh, can set the clipboard with OSC 52. They can never read it.", extra: "osc52 osc 52 clipboard copy yank ssh tmux neovim",
			control: p.choice("terminal", "osc52", []string{"write", "off"}, []string{"Allow", "Off"}, p.s.OSC52)},
		{label: "Bell", desc: "A bell in a pane you are not looking at rings the pane and marks its tab, as an agent waiting for you does.", extra: "bel beep alert attention notification",
			control: p.choice("terminal", "bell", []string{"attention", "off"}, []string{"Mark the tab", "Off"}, p.s.Bell)},
		{label: "Scrollback", desc: "Lines of history each new pane keeps, up to 200,000. Every 10,000 lines of agent output take about 2 MB per pane.", extra: "history lines buffer memory",
			control: p.stepper("Scrollback", "terminal", "scrollback", float64(p.s.Scrollback), 1000, config.MaxScrollback, 10000, config.DefaultScrollback)},
		{label: "Saved scrollback", desc: "Recent lines each pane keeps across restarts, up to 200,000; 0 saves none. Guarded tabs save none.", extra: "persist_scrollback restart history restore",
			control: p.stepper("Saved scrollback", "terminal", "persist_scrollback", float64(p.s.PersistScrollback), 0, 200000, 1000, config.DefaultPersistScrollback)},
		{label: "Images", desc: "Show images programs print with the kitty graphics protocol, such as kitten icat, chafa or timg. Off makes them print text. New panes take the change.", extra: "graphics kitty icat chafa timg picture",
			control: p.choice("terminal", "graphics", []string{"kitty", "off"}, []string{"Show", "Off"}, p.s.Graphics)},
		{label: "Open paths with", desc: "The command that opens a path in a popup, such as bat --paging=always; the path goes last. Empty uses the desktop opener.", extra: "open_path popup viewer pager bat",
			control: p.listField("terminal", "open_path", p.s.OpenPath, false, nil, "Desktop opener", 260)},
		{label: "Hint patterns", desc: "More patterns for hints mode, as Go regular expressions separated by spaces; write a space in one as \\s. A group labels its text. They win over the built-in ones.", extra: "hint_patterns hints regex regexp ticket",
			control: p.hintPatterns()},
		{label: "Colors", desc: "From the theme. Set them under [theme.terminal] in config.toml, or in a custom theme.", extra: "palette ansi colour",
			control: p.palette},
	}}}, p.machines()...)
}

// machines is two rows per host, [[hosts]] first, for whether programs
// there may set this machine's clipboard and open pages in its browser:
// Ask, the default, Allow or Deny. None without hosts.
func (p *Page) machines() []section {
	var hosts []string
	for _, h := range p.s.Hosts {
		if h.Name != "" && !slices.Contains(hosts, h.Name) {
			hosts = append(hosts, h.Name)
		}
	}
	for _, answers := range []map[string]string{p.s.HostClipboard, p.s.HostPages} {
		for _, h := range slices.Sorted(maps.Keys(answers)) {
			if !slices.Contains(hosts, h) {
				hosts = append(hosts, h)
			}
		}
	}
	if len(hosts) == 0 {
		return nil
	}
	sec := section{title: "Machines", desc: "Programs on another machine can set this machine's clipboard with OSC 52, as programs here can. Commands there can open pages in this machine's browser. Ask shows a dialog the first time."}
	answer := func(table string, answers map[string]string, h string) func(gl.Context) gl.Dimensions {
		return p.labeled(table+"."+h, []string{"ask", "allow", "deny"}, []string{"Ask", "Allow", "Deny"}, cmp.Or(answers[h], "ask"), func(o string) {
			if o == "ask" {
				p.save(table, config.Key(h), nil)
			} else {
				p.saveValue(table, config.Key(h), config.Quote(o))
			}
		})
	}
	for _, h := range hosts {
		sec.rows = append(sec.rows, row{label: "Clipboard from " + h, desc: "Whether programs on " + h + " may set your clipboard.",
			extra:   "osc52 osc 52 clipboard host hosts machine machines remote ssh host_clipboard",
			control: answer("host_clipboard", p.s.HostClipboard, h)})
		sec.rows = append(sec.rows, row{label: "Pages from " + h, desc: "Whether commands on " + h + ", such as gh auth login, may open pages in your browser.",
			extra:   "browser open url link login host hosts machine machines remote ssh host_pages",
			control: answer("host_pages", p.s.HostPages, h)})
	}
	return []section{sec}
}

// palette shows the terminal's background and the normal ANSI colors over
// its foreground and the bright ones.
func (p *Page) palette(gtx gl.Context) gl.Dimensions {
	th := p.th
	s := gtx.Dp(14)
	g := gtx.Dp(3)
	cell := func(i int) image.Rectangle {
		x, y := i%9, i/9
		return image.Rect(x*(s+g), y*(s+g), x*(s+g)+s, y*(s+g)+s)
	}
	cols := append([]color.NRGBA{th.TermBg}, th.ANSI[:8]...)
	cols = append(append(cols, th.TermFg), th.ANSI[8:]...)
	for i, c := range cols {
		r := cell(i)
		rrect(gtx, th.Border, r, gtx.Dp(3))
		rrect(gtx, c, r.Inset(1), gtx.Dp(3)-1)
	}
	return gl.Dimensions{Size: image.Pt(9*(s+g)-g, 2*(s+g)-g)}
}

func (p *Page) agents() []section {
	th := p.th
	var rows []row
	for _, h := range p.hooks {
		status, col := "Not installed", th.Muted
		switch {
		case h.Edited:
			status, col = "Edited", th.Yellow
		case h.Err != "":
			status, col = "Unreadable", th.Red
		case h.Have > 0 && h.Have == h.Want:
			status, col = "Installed", th.Green
		case h.Have > 0:
			status, col = fmt.Sprintf("Partly (%d of %d events)", h.Have, h.Want), th.Yellow
		}
		desc := shortPath(h.Path)
		if h.Err != "" {
			desc += ": " + h.Err
		}
		if h.NoStart && h.Have > 0 {
			desc += ". No SessionStart hook of pitwall's: a new session's chat stays empty until its first prompt. Install adds it beside other tools' hooks."
		}
		if h.Agent == "Codex" {
			desc += ". Codex asks you to trust them once with /hooks."
		}
		rows = append(rows, row{label: h.Agent + " hooks", desc: desc, extra: "hooks status install agent",
			control: func(gtx gl.Context) gl.Dimensions {
				return hstack(gtx, 8,
					func(gtx gl.Context) gl.Dimensions {
						d := gtx.Dp(8)
						rrect(gtx, col, image.Rect(0, 0, d, d), d/2)
						return gl.Dimensions{Size: image.Pt(d, d)}
					},
					func(gtx gl.Context) gl.Dimensions { return p.text(gtx, th.UIFont, p.th.Sp(theme.Body), th.Fg, status) },
				)
			}})
	}
	rows = append(rows, row{label: "Install or update", desc: "Shows what changes in each agent's config, then adds pitwall's hooks and keeps a backup of every file. Same as pitwall hooks install.",
		extra: "hooks command install", control: func(gtx gl.Context) gl.Dimensions {
			c := p.btn("install-hooks")
			for c.Clicked(gtx) {
				p.result = InstallHooks
			}
			return p.button(gtx, c, primary, "Install")
		}})
	rows = append(rows, row{label: "Agents at once", desc: "How many agents may run in a session before queued tasks wait for one to finish. 0 sets no limit: a queued task then waits for any agent of its session to finish.",
		extra: "queue tasks max_running limit", control: p.stepper("Agents at once", "agents", "max_running", float64(p.s.MaxRunning), 0, 100, 1, 0)})
	rows = append(rows, row{label: "Keep awake", desc: "Linux blocks sleep; macOS blocks only idle sleep. Screens can lock and sleep. Linux may refuse Suspend or the sleep key; a closed lid may suspend.",
		extra: "sleep inhibit keep_awake", control: p.toggle("agents", "keep_awake", p.s.KeepAwake)})
	rows = append(rows, p.keepAwakeGraceRow())
	rows = append(rows, p.parkIdleRow())
	rows = append(rows, p.closeDoneWorkersRow())
	rows = append(rows, row{label: "Resume after limit", desc: "When Claude Code or Codex stops on its plan's usage limit, types continue into it a minute after the limit resets. Defers to Claude's own auto-continue unless its user settings explicitly turn it off; managed or command-line overrides can differ, so keep only one enabled. The tab's pill shows when; typing in the pane or Cancel resume in the tab's menu drops it. A daemon restart drops it too.",
		extra: "usage limit reset continue resume_after_limit", control: p.toggle("agents", "resume_after_limit", p.s.ResumeAfterLimit)})
	rows = append(rows, row{label: "Quiet after", desc: "Minutes a working agent's screen may stay still before its row shows quiet 20m in place of the time. 0 turns it off.",
		extra: "quiet stuck silent minutes quiet_after", control: p.stepper("Quiet after", "agents", "quiet_after", p.s.QuietAfter.Minutes(), 0, 1440, 5, config.DefaultQuietAfter)})
	rows = append(rows, row{label: "Continue when quiet", desc: "Types continue once into a working agent whose screen has stayed still that long. Only for agents whose prompts pitwall reads from the screen, and never while one shows; typing in the pane lets it type again.",
		extra: "quiet continue nudge continue_when_quiet", control: p.toggle("agents", "continue_when_quiet", p.s.ContinueWhenQuiet)})
	rows = append(rows, row{label: "Continue chats after a restart", desc: "When a chat loads with a turn that a daemon restart cut off, resumes its provider and sends \"Continue where you left off\". At most 3 times per chat in 5 minutes.",
		extra: "chat restart continue resume interrupted chat_continue_after_restart", control: p.toggle("agents", "chat_continue_after_restart", p.s.ChatContinue)})
	rows = append(rows, row{label: "Follow-up while working", desc: "What the send key does in a chat while its agent works. Queue (the default) holds the message above the box until the turn ends; Steer sends it into the running turn, with everything queued ahead of it as one message, and queues a slash command. Ctrl+Enter does the other one. An agent that takes nothing mid-turn queues either way.",
		extra: "chat composer queue steer follow_up enter", control: p.choice("chat", "follow_up", []string{"queue", "steer"}, []string{"Queue", "Steer"}, !p.s.Chat.Steer)})
	rows = append(rows, row{label: "Send key", desc: "The chat composer's send key. With Enter, Shift+Enter adds a line. With Ctrl+Enter, Enter adds a line and Ctrl+Shift+Enter does the other follow-up. Cmd on macOS.",
		extra: "chat composer send enter ctrl newline send_key", control: p.choice("chat", "send_key", []string{"enter", "ctrl+enter"}, []string{"Enter", "Ctrl+Enter"}, !p.s.Chat.CtrlEnter)})
	rows = append(rows, row{label: "Suggest next prompt", desc: "After a turn ends, an empty chat composer shows a predicted next message; Tab fills it in, Escape dismisses it. Each suggestion is one extra request to the chat's agent on its cheapest model, billed to the agent's plan, so it uses some of your usage. Never while the agent works, at most once per turn, never in a guarded tab.",
		extra: "chat suggest_next suggestion predict prediction autocomplete next prompt tab plan usage", control: p.toggle("chat", "suggest_next", p.s.Chat.SuggestNext)})
	rows = append(rows, row{label: "Summaries", desc: "When you come back to a chat after 5 minutes or more and its agent worked meanwhile, a Since you left card above the box says how long you were away and what the log shows. On adds two lines from the chat's agent on its cheapest model, once per return: the state of the work and what it needs from you. It sends your last message and the agent's replies since you left, capped, with secrets redacted. Off shows the facts alone.",
		extra: "chat away since you left summary summaries recap return away_summary", control: p.onOff("chat", "away_summary", p.s.Chat.AwaySummary)})
	rows = append(rows, row{label: "Show cost", desc: "Next to each agent's tokens, what they would cost at the API's list prices. A subscription does not bill per token, so this is off by default.",
		extra: "usage tokens cost price dollars show_cost", control: p.toggle("usage", "show_cost", p.s.ShowCost)})
	rows = append(rows, row{label: "Guard workers", desc: "Turns the guard on in tabs an agent opens with pitwall worktree new: it denies their agents git push, gh pr merge, terraform apply and the like. A seatbelt, not a sandbox; see docs/usage.md.",
		extra: "guard deny push merge worker guard_workers", control: p.toggle("agents", "guard_workers", p.s.GuardWorkers)})
	rows = append(rows, row{label: "Keep secrets out of workers", desc: "Denies env, printenv, ps aux, pgrep -a and reads of /proc/*/environ to agents in tabs an agent opens with pitwall worktree new, since the output lands in their transcript. Pushes still work. A guarded tab always has it. A seatbelt, not a sandbox; see docs/usage.md.",
		extra: "guard deny secrets env printenv ps environment token transcript worker guard_secrets", control: p.toggle("agents", "guard_secrets", p.s.GuardSecrets)})
	return []section{{rows: rows}, p.presets(), {title: "Pull requests", rows: []row{
		{label: "Send CI failures automatically", desc: "Send failed checks once per head commit, and a short note when checks turn green after a failure or the pull request merges or closes. A busy agent holds one message until its turn ends. Fleet workers escalate after two failed commits.", extra: "git auto_send_failures send_failures_on_fail", control: p.toggle("git", "send_failures_on_fail", p.s.AutoSendFailures)},
		{label: "Send requested changes automatically", desc: "Send review comments when changes are requested, once per review. A busy agent holds one message until its turn ends.", extra: "git send_review_on_request", control: p.toggle("git", "send_review_on_request", p.s.SendReviewOnRequest)},
		{label: "Merge method", desc: "How Merge PR and Merge when green merge a tab's pull request.", extra: "git merge_method squash rebase gh pr merge",
			control: p.dropdown("git", "merge_method", []string{"squash", "merge", "rebase"}, []string{"Squash", "Merge", "Rebase"}, cmp.Or(p.s.MergeMethod, "squash"))},
		{label: "Merge without approval", desc: "Lets Merge when green merge a pull request that lacks a required approval, with your administrator rights. It bypasses the approval and nothing else: a failed, missing or running check still stops the merge. Leave it off where someone else has to review your code.", extra: "git merge_bypass_approval merge when green bypass admin approval review required",
			control: p.toggle("git", "merge_bypass_approval", p.s.MergeBypassApproval)},
		{label: "Archive on merge", desc: "Once a worktree tab's pull request merges, close its panes, remove the worktree and delete the branch, as Archive does.", extra: "git archive_on_merge worktree cleanup branch",
			control: p.toggle("git", "archive_on_merge", p.s.ArchiveOnMerge)},
		{label: "Conflict radar", desc: "Mark tabs on different branches of one repository that change the same files: amber, or red when merging them would conflict.", extra: "git conflict_radar overlap files branches",
			control: p.toggle("git", "conflict_radar", p.s.ConflictRadar)},
		{label: "Checkpoints kept", desc: "File checkpoints each tab keeps for rewinding; 0 keeps every turn until the tab closes.", extra: "git keep_turns rewind checkpoint undo",
			control: p.stepper("Checkpoints kept", "git", "keep_turns", float64(p.s.KeepTurns), 0, 1_000_000, 5, config.DefaultKeepTurns)},
	}}}
}

func (p *Page) copyLabel(id, label string) string {
	if p.copied == id {
		return "Copied"
	}
	return label
}

func (p *Page) about() []section {
	th := p.th
	path := p.s.Path
	if path == "" {
		path = config.Path()
	}
	link := func(id, label, url string) gl.Widget {
		return func(gtx gl.Context) gl.Dimensions {
			c := p.btn(id)
			for c.Clicked(gtx) {
				open(url)
			}
			return p.button(gtx, c, secondary, label)
		}
	}
	return []section{{rows: []row{
		{label: "Version", extra: "release build", control: func(gtx gl.Context) gl.Dimensions {
			return p.text(gtx, th.MonoFont, p.th.Sp(theme.Body), th.Fg, p.ver)
		}},
		{label: "Config file", desc: shortPath(path), extra: "config.toml path editor", control: func(gtx gl.Context) gl.Dimensions {
			c := p.btn("copy-path")
			for c.Clicked(gtx) {
				p.copy(gtx, "copy-path", path)
			}
			return hstack(gtx, 8,
				link("edit", "Open in editor", path),
				func(gtx gl.Context) gl.Dimensions {
					return p.button(gtx, c, secondary, p.copyLabel("copy-path", "Copy path"))
				},
			)
		}},
		{label: "Check for updates", desc: "Look for a newer release on GitHub at start, every hour, and on regaining focus half an hour after the last check, and show an Update button at the bottom of the sidebar. Release builds on Linux and macOS only.", extra: "updates check upgrade release github",
			control: p.toggle("updates", "check", p.s.CheckUpdates)},
		{label: "Screen patterns", desc: "Fetch the patterns that read agents' screens from pitwall's repository at start and daily. Cached patterns still apply when this is off.",
			extra: "updates screen_patterns detection download fetch", control: p.toggle("updates", "screen_patterns", p.s.UpdateScreenPatterns)},
		{label: "Documentation", desc: "The README links a page on every option; the changelog lists what each release changed.", extra: "readme changelog help docs github",
			control: func(gtx gl.Context) gl.Dimensions {
				return hstack(gtx, 8, link("readme", "README", repo+"#readme"), link("changelog", "Changelog", repo+"/blob/main/CHANGELOG.md"))
			}},
	}}}
}

func shortPath(p string) string {
	if home, err := os.UserHomeDir(); err == nil && home != "" && strings.HasPrefix(p, home+"/") {
		return "~" + p[len(home):]
	}
	return p
}
