package sidebar

import (
	"cmp"
	"fmt"
	"image"
	"image/color"
	"math"
	"strconv"
	"strings"
	"time"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

const (
	loadHoverDelay  = 250 * time.Millisecond
	loadSampleEvery = 5 * time.Second
)

// machineLoad is one machine's reading to draw in the sidebar footer.
type machineLoad struct {
	key   string // "" for local (or single host), else host name
	name  string // "local" or host name
	title string // warning card heading: "This machine" or host name
	load  *model.MachineLoad
}

// hasCard reports whether m has load data and can open a hover card.
func (m machineLoad) hasCard() bool {
	return m.load.HasData()
}

// loadHistory keeps one machine's 60-sample CPU ring and dedup metadata.
type loadHistory struct {
	ring    model.LoadRing
	lastSeq uint64
	lastCPU int
	lastAt  time.Time
}

// loadRects holds footer-relative rects collected during loadSection so footer
// can translate them to sidebar coordinates once the footer height is known.
type loadRects struct {
	dismiss map[string]image.Rectangle
	rows    map[string]image.Rectangle
	strip   image.Rectangle
}

// loadMode returns the normalized [sidebar] machine_load setting ("always",
// "warn" or "off"), treating empty as "always".
func (s *Sidebar) loadMode() string {
	switch s.MachineLoad {
	case config.MachineLoadWarn, config.MachineLoadOff:
		return s.MachineLoad
	}
	return config.MachineLoadAlways
}

// machineLoads returns the connected machines for the Traces strip, this
// machine first. The strip appears only when at least one connected machine
// has load data. Offline remote hosts are omitted; connected older daemons
// (< Level 107) with nil Load appear as "update pitwall for load".
func (s *Sidebar) machineLoads(local *model.MachineLoad) []machineLoad {
	if len(s.Hosts) >= 2 {
		anyData := false
		for _, hi := range s.Hosts {
			if hi.Up && hi.Load.HasData() {
				anyData = true
				break
			}
		}
		if !anyData {
			return nil
		}
		var out []machineLoad
		for _, hi := range s.Hosts {
			if !hi.Up {
				continue
			}
			title := cmp.Or(hi.Name, "This machine")
			var load *model.MachineLoad
			if hi.Load.HasData() {
				load = hi.Load
			}
			out = append(out, machineLoad{key: hi.Name, name: hostName(hi.Name), title: title, load: load})
		}
		return out
	}
	load := local
	if load == nil && len(s.Hosts) == 1 && s.Hosts[0].Up {
		load = s.Hosts[0].Load
	}
	if !load.HasData() {
		return nil
	}
	return []machineLoad{{key: s.Host, name: hostName(s.Host), title: cmp.Or(s.Host, "This machine"), load: load}}
}

// recordLoadHistory updates each machine's 60-sample CPU ring buffer. It runs
// even while "warn" hides the strip so the trace is already filled if a machine
// becomes overloaded.
func (s *Sidebar) recordLoadHistory(loads []machineLoad, now time.Time) {
	if s.loadHist == nil {
		s.loadHist = map[string]*loadHistory{}
	}
	for _, m := range loads {
		h := s.loadHist[m.key]
		if m.load == nil || m.load.CPU < 0 {
			continue
		}
		if h == nil {
			h = &loadHistory{lastCPU: -1}
			s.loadHist[m.key] = h
		}
		push := false
		switch {
		case h.ring.Len() == 0:
			push = true
		case m.load.Seq != 0:
			push = m.load.Seq != h.lastSeq
		default:
			push = m.load.CPU != h.lastCPU || (!now.IsZero() && !h.lastAt.IsZero() && now.Sub(h.lastAt) >= loadSampleEvery)
		}
		if push {
			h.ring.Push(m.load.CPU)
			h.lastSeq = m.load.Seq
			h.lastCPU = m.load.CPU
			h.lastAt = now
		}
	}
}

// loadHistoryValues returns key's stored CPU readings, oldest first.
func (s *Sidebar) loadHistoryValues(key string) []int {
	h := s.loadHist[key]
	if h == nil {
		return nil
	}
	return h.ring.Values(nil)
}

// seedLoadHistory fills key's 60-sample ring for tests.
func (s *Sidebar) seedLoadHistory(key string, cpus []int, seq uint64, at time.Time) {
	if s.loadHist == nil {
		s.loadHist = map[string]*loadHistory{}
	}
	h := &loadHistory{lastSeq: seq, lastCPU: -1, lastAt: at}
	for _, c := range cpus {
		h.ring.Push(c)
		h.lastCPU = c
	}
	s.loadHist[key] = h
}

func (s *Sidebar) loadDismissButton(key string) *widget.Clickable {
	if s.loadDismissBtn == nil {
		s.loadDismissBtn = map[string]*widget.Clickable{}
	}
	c := s.loadDismissBtn[key]
	if c == nil {
		c = new(widget.Clickable)
		s.loadDismissBtn[key] = c
	}
	return c
}

func (s *Sidebar) loadRowButton(key string) *widget.Clickable {
	if s.loadRowBtn == nil {
		s.loadRowBtn = map[string]*widget.Clickable{}
	}
	c := s.loadRowBtn[key]
	if c == nil {
		c = new(widget.Clickable)
		s.loadRowBtn[key] = c
	}
	return c
}

// loadDismissRect returns the last drawn sidebar-relative rect of key's
// warning dismiss button, for tests.
func (s *Sidebar) loadDismissRect(key string) (image.Rectangle, bool) {
	r, ok := s.loadDismissPos[key]
	return r, ok
}

// loadRowRect returns the last drawn sidebar-relative rect of key's machine
// row, for tests.
func (s *Sidebar) loadRowRect(key string) (image.Rectangle, bool) {
	r, ok := s.loadRowPos[key]
	return r, ok
}

func (s *Sidebar) setLoadRects(r loadRects, shift image.Point) {
	if len(r.dismiss) > 0 {
		s.loadDismissPos = make(map[string]image.Rectangle, len(r.dismiss))
		for k, rect := range r.dismiss {
			s.loadDismissPos[k] = rect.Add(shift)
		}
	} else {
		s.loadDismissPos = nil
	}
	if len(r.rows) > 0 {
		s.loadRowPos = make(map[string]image.Rectangle, len(r.rows))
		for k, rect := range r.rows {
			s.loadRowPos[k] = rect.Add(shift)
		}
	} else {
		s.loadRowPos = nil
	}
	if !r.strip.Empty() {
		s.loadStripPos = r.strip.Add(shift)
	} else {
		s.loadStripPos = image.Rectangle{}
	}
}

// loadRowToken prefixes a machine key so local ("") is non-empty in hoverState
// and loadFocusKey, where "" means none.
func loadRowToken(key string) string { return "m:" + key }

// updateLoadInput handles right-clicks on the Traces strip, "Hide machine load"
// menu clicks, and clicks on machine rows to toggle focus.
func (s *Sidebar) updateLoadInput(gtx layout.Context, press func(event.Tag) (right, middle bool)) {
	if right, _ := press(&s.loadCtxTag); right {
		open := !s.loadMenuOpen
		s.closeMenus()
		s.loadHover.dismiss()
		s.loadFocusKey = ""
		s.loadMenuOpen = open
	}
	if s.loadMenuOpen {
		for s.loadHideBtn.Clicked(gtx) {
			s.loadMenuOpen = false
			s.loadHover.dismiss()
			s.loadFocusKey = ""
			s.events = append(s.events, SetMachineLoad{Mode: config.MachineLoadOff})
		}
	}
	for k, c := range s.loadRowBtn {
		for c.Clicked(gtx) {
			canCard := false
			for _, m := range s.loadLast {
				if m.key == k && m.hasCard() {
					canCard = true
					break
				}
			}
			tok := loadRowToken(k)
			if !canCard || s.loadFocusKey == tok {
				s.loadFocusKey = ""
				s.loadWasFocused = false
			} else {
				s.loadFocusKey = tok
				s.loadWasFocused = false
				gtx.Execute(key.FocusCmd{Tag: c})
			}
		}
	}
}

// loadHoverFrame tracks hover and keyboard focus on machine load rows.
func (s *Sidebar) loadHoverFrame(gtx layout.Context) {
	if s.ExpandAll || s.Touch || s.loadMode() == config.MachineLoadOff {
		s.loadHover.dismiss()
		s.loadFocusKey, s.loadWasFocused = "", false
		return
	}
	if s.drag.kind != 0 || s.menuOpen() || s.Editing() || len(s.events) > 0 {
		s.loadHover.dismiss()
		s.loadFocusKey, s.loadWasFocused = "", false
		return
	}
	s.loadHover.delay = loadHoverDelay
	over := ""
	focused := ""
	for _, m := range s.loadLast {
		if !m.hasCard() {
			continue
		}
		c := s.loadRowBtn[m.key]
		if c == nil {
			continue
		}
		tok := loadRowToken(m.key)
		if gtx.Focused(c) {
			focused = tok
		}
		if c.Hovered() {
			over = tok
		}
	}
	if focused != "" && (s.loadWasFocused || s.loadFocusKey == "" || focused == s.loadFocusKey) {
		s.loadFocusKey, s.loadWasFocused = focused, true
	} else if s.loadWasFocused {
		s.loadFocusKey, s.loadWasFocused = "", false
	} else if s.loadFocusKey != "" {
		// Keep pending click focus until Gio delivers it, while the machine still has data.
		keep := false
		for _, m := range s.loadLast {
			if loadRowToken(m.key) == s.loadFocusKey && m.hasCard() {
				keep = true
				break
			}
		}
		if !keep {
			s.loadFocusKey = ""
		}
	}
	if wake := s.loadHover.step(gtx.Now, over); !wake.IsZero() {
		gtx.Execute(op.InvalidateCmd{At: wake})
	}
}

// loadCardActive returns the machine key whose hover card should show now.
func (s *Sidebar) loadCardActive() (string, bool) {
	tok := s.loadFocusKey
	if tok == "" {
		tok = s.loadHover.shown
	}
	return strings.CutPrefix(tok, "m:")
}

// loadAlertText formats the active, undismissed overload conditions in l.
func loadAlertText(l *model.MachineLoad, shown model.LoadAlert) string {
	var parts []string
	compact := shown == model.LoadAlertCPU|model.LoadAlertMem|model.LoadAlertDisk
	if shown&model.LoadAlertCPU != 0 {
		if compact {
			parts = append(parts, fmt.Sprintf("CPU %d%%", l.CPU))
		} else {
			parts = append(parts, fmt.Sprintf("CPU pegged (%d%%)", l.CPU))
		}
	}
	if shown&model.LoadAlertMem != 0 {
		if compact {
			parts = append(parts, fmt.Sprintf("Mem %d%%", l.Mem))
		} else {
			parts = append(parts, fmt.Sprintf("Memory %d%%", l.Mem))
		}
	}
	if shown&model.LoadAlertDisk != 0 {
		parts = append(parts, fmt.Sprintf("Disk %d%% free", l.DiskFree))
	}
	return strings.Join(parts, " · ")
}

// loadAlertAccent picks red for critical disk or memory pressure, yellow
// otherwise.
func loadAlertAccent(th *theme.Theme, l *model.MachineLoad, shown model.LoadAlert) color.NRGBA {
	if shown&model.LoadAlertDisk != 0 || (shown&model.LoadAlertMem != 0 && l.Mem >= 95) {
		return th.Red
	}
	return th.Yellow
}

// loadNeutralColor is the neutral bar and sparkline color below 80%.
func loadNeutralColor(th *theme.Theme) color.NRGBA {
	return theme.Mix(th.Sidebar, th.Muted, 0.88)
}

// loadLevelColor maps a LoadLevel to its bar/stroke color.
func loadLevelColor(th *theme.Theme, lvl model.LoadLevel) color.NRGBA {
	switch lvl {
	case model.LoadCritical:
		return th.Red
	case model.LoadCaution:
		return th.Yellow
	}
	return loadNeutralColor(th)
}

// loadSection draws any undismissed overload warning cards and the Traces strip
// at y0 inside the footer, returning the vertical space used (0 when hidden or
// unknown) and footer-relative rects for dismiss buttons, machine rows and the
// strip itself.
func (s *Sidebar) loadSection(gtx layout.Context, th *theme.Theme, local *model.MachineLoad, w, px, y0 int) (int, loadRects) {
	mode := s.loadMode()
	if mode == config.MachineLoadOff {
		s.loadShown = nil
		s.loadLast = nil
		s.loadMenuOpen = false
		s.loadHover.dismiss()
		s.loadFocusKey = ""
		return 0, loadRects{}
	}
	for _, hi := range s.Hosts {
		if !hi.Up {
			if h := s.loadHist[hi.Name]; h != nil {
				h.ring.Reset()
				h.lastSeq = 0
			}
			delete(s.loadDismissed, hi.Name)
		}
	}
	loads := s.machineLoads(local)
	if len(loads) == 0 {
		s.loadShown = nil
		s.loadLast = nil
		s.loadMenuOpen = false
		s.loadHover.dismiss()
		s.loadFocusKey = ""
		return 0, loadRects{}
	}
	s.recordLoadHistory(loads, gtx.Now)

	anyOverloaded := false
	for _, m := range loads {
		if m.load.Alerts() != 0 {
			anyOverloaded = true
			break
		}
	}
	if mode == config.MachineLoadWarn && !anyOverloaded {
		s.loadShown = nil
		s.loadLast = nil
		s.loadMenuOpen = false
		s.loadHover.dismiss()
		s.loadFocusKey = ""
		return 0, loadRects{}
	}
	if !gtx.Now.IsZero() {
		var wake time.Time
		for _, m := range loads {
			if m.load == nil || m.load.Seq != 0 {
				continue
			}
			if h := s.loadHist[m.key]; h != nil && !h.lastAt.IsZero() {
				at := h.lastAt.Add(loadSampleEvery)
				if at.After(gtx.Now) && (wake.IsZero() || at.Before(wake)) {
					wake = at
				}
			}
		}
		if !wake.IsZero() {
			gtx.Execute(op.InvalidateCmd{At: wake})
		}
	}
	s.loadLast = loads

	if s.loadDismissed == nil {
		s.loadDismissed = map[string]model.LoadAlert{}
	}
	acted := false
	shown := make([]model.LoadAlert, len(loads))
	warnTotal := 0
	for i, m := range loads {
		active := m.load.Alerts()
		if d := s.loadDismissed[m.key] & active; d == 0 {
			delete(s.loadDismissed, m.key)
		} else {
			s.loadDismissed[m.key] = d
		}
		if btn := s.loadDismissBtn[m.key]; btn != nil {
			for btn.Clicked(gtx) {
				seen := s.loadShown[m.key]
				if seen == 0 {
					seen = active
				}
				if mask := active & seen; mask != 0 {
					s.loadDismissed[m.key] |= mask
					acted = true
				}
			}
		}
		shown[i] = active &^ s.loadDismissed[m.key]
		if shown[i] != 0 {
			warnTotal++
		}
	}
	if acted {
		gtx.Execute(op.InvalidateCmd{})
	}

	y := 0
	headH := gtx.Dp(12)
	headGap := gtx.Dp(2)
	rowH := gtx.Dp(24)
	rowX := px + gtx.Dp(4)
	rowW := max(0, w-2*rowX)
	botGap := gtx.Dp(4)
	maxH := 0
	if s.height > 0 {
		maxH = max(gtx.Dp(110), s.height/3)
	}

	var rects loadRects
	nextShown := map[string]model.LoadAlert{}
	cardGap := gtx.Dp(6)
	cardW := max(0, w-2*px)
	cardBudget := maxH - headH - headGap - rowH - botGap
	warnDrawn := 0
	for i, m := range loads {
		if shown[i] == 0 {
			continue
		}
		rem := warnTotal - warnDrawn - 1
		cm := op.Record(gtx.Ops)
		cg := gtx
		cg.Constraints = layout.Constraints{Max: image.Pt(cardW, gtx.Constraints.Max.Y)}
		ch, btnRect := s.loadWarningCard(cg, th, m, shown[i])
		call := cm.Stop()
		overflowH := 0
		if rem > 0 {
			overflowH = gtx.Dp(18)
		}
		if maxH > 0 && warnDrawn > 0 && y+ch+cardGap+overflowH > cardBudget {
			left := warnTotal - warnDrawn
			oh := gtx.Dp(18)
			off := op.Offset(image.Pt(rowX, y0+y)).Push(gtx.Ops)
			og := gtx
			og.Constraints = layout.Exact(image.Pt(rowW, oh))
			hrow(og, oh, 0, item{w: func(gtx layout.Context) layout.Dimensions {
				return label(gtx, th, th.UIFont, th.Sp(theme.Caption), th.Muted, fmt.Sprintf("+%d more %s", left, plural(left, "warning", "warnings")))
			}})
			off.Pop()
			y += oh + gtx.Dp(2)
			break
		}
		off := op.Offset(image.Pt(px, y0+y)).Push(gtx.Ops)
		call.Add(gtx.Ops)
		off.Pop()
		if rects.dismiss == nil {
			rects.dismiss = map[string]image.Rectangle{}
		}
		rects.dismiss[m.key] = btnRect.Add(image.Pt(px, y0+y))
		nextShown[m.key] = shown[i]
		y += ch + cardGap
		warnDrawn++
	}
	s.loadShown = nextShown

	stripTop := y
	rowPad := gtx.Dp(4)
	stripX := px
	stripW := max(0, w-2*px)
	cols := loadColumns(gtx, max(0, stripW-2*rowPad))

	// Record the strip so we can wrap its exact bounding rect in the right-click tag.
	sm := op.Record(gtx.Ops)
	sy := 0
	// Quiet header row naming the columns once.
	ho := op.Offset(image.Pt(rowPad, sy)).Push(gtx.Ops)
	s.loadHeaderRow(gtx, th, cols, headH)
	ho.Pop()
	sy += headH + headGap

	for i, m := range loads {
		rem := len(loads) - i - 1
		if maxH > 0 && rem > 0 && stripTop+sy+2*rowH+botGap > maxH {
			left := len(loads) - i
			oh := gtx.Dp(18)
			off := op.Offset(image.Pt(rowPad, sy)).Push(gtx.Ops)
			og := gtx
			og.Constraints = layout.Exact(image.Pt(max(0, stripW-2*rowPad), oh))
			hrow(og, oh, 0, item{w: func(gtx layout.Context) layout.Dimensions {
				return label(gtx, th, th.UIFont, th.Sp(theme.Caption), th.TextQuiet, fmt.Sprintf("+%d more %s", left, plural(left, "machine", "machines")))
			}})
			off.Pop()
			sy += oh
			break
		}
		if maxH > 0 && stripTop+sy+rowH+botGap > maxH {
			break
		}
		off := op.Offset(image.Pt(0, sy)).Push(gtx.Ops)
		rg := gtx
		rg.Constraints = layout.Exact(image.Pt(stripW, rowH))
		s.loadTraceRow(rg, th, cols, rowPad, m)
		off.Pop()
		if rects.rows == nil {
			rects.rows = map[string]image.Rectangle{}
		}
		rects.rows[m.key] = image.Rect(stripX, y0+stripTop+sy, stripX+stripW, y0+stripTop+sy+rowH)
		sy += rowH
	}
	stripCall := sm.Stop()

	stripRect := image.Rect(stripX, y0+stripTop, stripX+stripW, y0+stripTop+sy)
	rects.strip = stripRect
	so := op.Offset(stripRect.Min).Push(gtx.Ops)
	area := clip.Rect{Max: stripRect.Size()}.Push(gtx.Ops)
	event.Op(gtx.Ops, &s.loadCtxTag)
	stripCall.Add(gtx.Ops)
	area.Pop()
	so.Pop()

	y = stripTop + sy + botGap
	return y, rects
}

// loadPair holds pixel offsets and widths for a metric column: a right-aligned
// value box followed by its graph (CPU trace or memory/disk bar) after pairGap.
type loadPair struct {
	valX, valW     int
	graphX, graphW int
}

// loadCols holds pixel column offsets and widths for the Traces strip.
type loadCols struct {
	nameW, cpuX, cpuW, memX, memW, diskX, diskW, gap, pairGap int
	cpu, mem, disk                                            loadPair
}

func loadPairLayout(x, w, valW, pairGap int) loadPair {
	valW = min(valW, max(0, w))
	graphX := x + valW + pairGap
	graphW := max(0, x+w-graphX)
	return loadPair{valX: x, valW: valW, graphX: graphX, graphW: graphW}
}

func loadColumns(gtx layout.Context, w int) loadCols {
	gap := gtx.Dp(12)
	pairGap := gtx.Dp(3)
	nameW := gtx.Dp(38)
	cpuValW := gtx.Dp(26)
	barValW := gtx.Dp(25)
	memW := gtx.Dp(54)
	diskW := gtx.Dp(54)
	cpuW := max(gtx.Dp(36), w-nameW-memW-diskW-3*gap)
	cpuX := nameW + gap
	memX := cpuX + cpuW + gap
	diskX := memX + memW + gap
	return loadCols{
		nameW:   nameW,
		cpuX:    cpuX,
		cpuW:    cpuW,
		memX:    memX,
		memW:    memW,
		diskX:   diskX,
		diskW:   diskW,
		gap:     gap,
		pairGap: pairGap,
		cpu:     loadPairLayout(cpuX, cpuW, cpuValW, pairGap),
		mem:     loadPairLayout(memX, memW, barValW, pairGap),
		disk:    loadPairLayout(diskX, diskW, barValW, pairGap),
	}
}

// loadHeaderRow draws the quiet column names above the machine rows: each
// metric label right-aligns to its value box to line up with the numbers below,
// and "5 min" left-aligns over the CPU trace.
func (s *Sidebar) loadHeaderRow(gtx layout.Context, th *theme.Theme, c loadCols, h int) {
	f := medium(th.MonoFont)
	sz := th.Sp(9)
	col := th.TextQuiet
	draw := func(x, w int, right bool, txt string) {
		if w <= 0 {
			return
		}
		o := op.Offset(image.Pt(x, 0)).Push(gtx.Ops)
		g := gtx
		g.Constraints = layout.Exact(image.Pt(w, h))
		hrow(g, h, 0, item{shrink: !right, right: right, w: func(gtx layout.Context) layout.Dimensions {
			return label(gtx, th, f, sz, col, txt)
		}})
		o.Pop()
	}
	draw(c.cpu.valX, c.cpu.valW, true, "cpu")
	draw(c.cpu.graphX, c.cpu.graphW, false, "5 min")
	draw(c.mem.valX, c.mem.valW, true, "mem")
	draw(c.disk.valX, c.disk.valW, true, "disk")
}

// loadTraceRow draws one machine row: host-tinted name, 5-minute CPU trace and
// value, and short memory and disk bars. Connected hosts without load data show
// "update pitwall for load".
func (s *Sidebar) loadTraceRow(gtx layout.Context, th *theme.Theme, c loadCols, padX int, m machineLoad) {
	w, h := gtx.Constraints.Max.X, gtx.Constraints.Max.Y
	innerW := max(0, w-2*padX)
	size := image.Pt(w, h)
	rad := gtx.Dp(4)

	btn := s.loadRowButton(m.key)
	hasCard := m.hasCard()
	hovered := hasCard && btn.Hovered()
	focused := hasCard && (gtx.Focused(btn) || s.loadFocusKey == loadRowToken(m.key))
	rowBg := th.Sidebar
	if hovered || focused {
		rowBg = theme.Mix(th.Sidebar, th.Fg, 0.05)
	}

	content := func(gtx layout.Context) layout.Dimensions {
		if rowBg != th.Sidebar {
			paint.FillShape(gtx.Ops, rowBg, clip.UniformRRect(image.Rectangle{Max: size}, rad).Op(gtx.Ops))
		}
		if focused {
			kit.Border(gtx, image.Rectangle{Max: size}, rad, max(gtx.Dp(1), 1), theme.Mix(rowBg, th.Primary, 0.65))
		}

		// Column 1: machine name in its host tint.
		nameCol := th.Muted
		nameFont := medium(th.UIFont)
		if m.key != "" {
			nameCol = th.Readable(HostColor(th, s.Hosts, m.key), rowBg)
		}
		in := op.Offset(image.Pt(padX, 0)).Push(gtx.Ops)
		defer in.Pop()

		no := op.Offset(image.Pt(0, 0)).Push(gtx.Ops)
		ng := gtx
		ng.Constraints = layout.Exact(image.Pt(c.nameW, h))
		hrow(ng, h, 0, item{shrink: true, w: func(gtx layout.Context) layout.Dimensions {
			return label(gtx, th, nameFont, th.Sp(theme.Caption), nameCol, m.name)
		}})
		no.Pop()

		if !m.load.HasData() {
			oo := op.Offset(image.Pt(c.cpuX, 0)).Push(gtx.Ops)
			og := gtx
			og.Constraints = layout.Exact(image.Pt(max(0, innerW-c.cpuX), h))
			hrow(og, h, 0, item{shrink: true, w: func(gtx layout.Context) layout.Dimensions {
				return label(gtx, th, th.UIFont, th.Sp(10.5), th.TextQuiet, "update pitwall for load")
			}})
			oo.Pop()
			return layout.Dimensions{Size: size}
		}

		// Column 2: current CPU value, then its 5-minute trace.
		l := m.load
		cpuLvl := l.CPULevel()
		cpuTxt := "-"
		if l.CPU >= 0 {
			cpuTxt = strconv.Itoa(l.CPU) + "%"
		}
		cpuTxtCol := th.Fg
		if cpuLvl != model.LoadNormal {
			cpuTxtCol = th.Readable(loadLevelColor(th, cpuLvl), rowBg)
		}
		if c.cpu.valW > 0 {
			vo := op.Offset(image.Pt(c.cpu.valX, 0)).Push(gtx.Ops)
			vg := gtx
			vg.Constraints = layout.Exact(image.Pt(c.cpu.valW, h))
			hrow(vg, h, 0, item{right: true, w: func(gtx layout.Context) layout.Dimensions {
				return label(gtx, th, medium(th.MonoFont), th.Sp(10), cpuTxtCol, cpuTxt)
			}})
			vo.Pop()
		}
		sparkH := gtx.Dp(18)
		if c.cpu.graphW > 0 {
			pts := s.loadHistoryValues(m.key)
			if len(pts) == 0 && l.CPU >= 0 {
				pts = []int{l.CPU}
			}
			so := op.Offset(image.Pt(c.cpu.graphX, (h-sparkH)/2)).Push(gtx.Ops)
			drawLoadSpark(gtx, th, pts, cpuLvl, c.cpu.graphW, sparkH, rowBg)
			so.Pop()
		}

		// Column 3: memory percent, then its bar.
		drawLoadMiniBar(gtx, th, c.mem, h, l.Mem, l.MemLevel(), rowBg)
		// Column 4: disk used percent, then its bar.
		drawLoadMiniBar(gtx, th, c.disk, h, l.DiskUsed(), l.DiskLevel(), rowBg)

		return layout.Dimensions{Size: size}
	}

	if !hasCard {
		content(gtx)
		return
	}
	clickable(gtx, btn, content)
}

// drawLoadMiniBar draws one right-aligned percent value followed by its short
// rounded horizontal bar.
func drawLoadMiniBar(gtx layout.Context, th *theme.Theme, p loadPair, h, pct int, lvl model.LoadLevel, rowBg color.NRGBA) {
	if p.valW <= 0 && p.graphW <= 0 {
		return
	}
	col := loadLevelColor(th, lvl)
	txt := "-"
	if pct >= 0 {
		txt = strconv.Itoa(pct) + "%"
	}
	txtCol := th.Muted
	if lvl != model.LoadNormal {
		txtCol = th.Readable(col, rowBg)
	}
	if p.valW > 0 {
		vo := op.Offset(image.Pt(p.valX, 0)).Push(gtx.Ops)
		vg := gtx
		vg.Constraints = layout.Exact(image.Pt(p.valW, h))
		hrow(vg, h, 0, item{right: true, w: func(gtx layout.Context) layout.Dimensions {
			return label(gtx, th, medium(th.MonoFont), th.Sp(9.5), txtCol, txt)
		}})
		vo.Pop()
	}

	if p.graphW > 0 {
		barH := max(gtx.Dp(4), 2)
		rad := barH / 2
		by := (h - barH) / 2
		track := image.Rect(p.graphX, by, p.graphX+p.graphW, by+barH)
		paint.FillShape(gtx.Ops, th.SurfaceSecondary, clip.UniformRRect(track, rad).Op(gtx.Ops))
		if pct > 0 {
			fw := min(p.graphW, max(barH/2, int(math.Round(float64(p.graphW)*float64(min(100, pct))/100))))
			fill := image.Rect(p.graphX, by, p.graphX+fw, by+barH)
			paint.FillShape(gtx.Ops, col, clip.UniformRRect(fill, min(rad, fw/2)).Op(gtx.Ops))
		}
	}
}

// Adapted from sector: view/draw.go

// loadTraceScale picks a stepped y-axis ceiling (10, 20, 50 or 100%) for CPU
// trace readings so low load has visible shape with headroom above peaks.
func loadTraceScale(pts []int) int {
	peak := 0
	for _, v := range pts {
		peak = max(peak, min(100, v))
	}
	switch {
	case peak <= 7:
		return 10
	case peak <= 15:
		return 20
	case peak <= 40:
		return 50
	default:
		return 100
	}
}

// loadTraceY maps a CPU percent v (0..100) onto a pixel y coordinate inside
// [padTop, padTop+plotH] for an axis capped at scale.
func loadTraceY(v, scale int, padTop, plotH float32) float32 {
	if scale <= 0 {
		scale = 100
	}
	c := float32(max(0, min(scale, v))) / float32(scale)
	return padTop + (1-c)*plotH
}

// loadSpanLabel formats the left time-axis label for n 5-second CPU readings.
func loadSpanLabel(n int) string {
	if n <= 1 {
		return ""
	}
	if n >= model.LoadHistoryLen {
		return "5m ago"
	}
	secs := (n - 1) * int(loadSampleEvery/time.Second)
	if secs < 60 {
		return strconv.Itoa(secs) + "s ago"
	}
	mins, rem := secs/60, secs%60
	if rem == 0 {
		return strconv.Itoa(mins) + "m ago"
	}
	return fmt.Sprintf("%dm %ds ago", mins, rem)
}

// loadSparkPoints maps pts onto a right-aligned 5-minute timeline inside
// [minX, maxX] and [padY, padY+plotH].
func loadSparkPoints(pts []int, minX, maxX float32, scale int, padY, plotH float32) []f32.Point {
	if len(pts) > model.LoadHistoryLen {
		pts = pts[len(pts)-model.LoadHistoryLen:]
	}
	n := len(pts)
	fpts := make([]f32.Point, n)
	span := float32(model.LoadHistoryLen - 1)
	offset := float32(model.LoadHistoryLen - n)
	plotW := max(float32(0), maxX-minX)
	for i, v := range pts {
		x := minX + (offset+float32(i))*plotW/span
		fpts[i] = f32.Pt(x, loadTraceY(v, scale, padY, plotH))
	}
	return fpts
}

// drawLoadSpark draws the 5-minute CPU trace in a w by h box: a subtle
// baseline, a dashed 95% warning rule when inside the autoscaled y axis (or a
// tiny quiet max label at the top left otherwise), tinted area fill, crisp
// stroke and current-value dot.
func drawLoadSpark(gtx layout.Context, th *theme.Theme, pts []int, lvl model.LoadLevel, w, h int, rowBg color.NRGBA) {
	if w <= 2 || h <= 2 {
		return
	}
	col := loadLevelColor(th, lvl)
	padY := float32(max(gtx.Dp(2), 2))
	plotH := float32(h) - 2*padY
	scale := loadTraceScale(pts)
	yOf := func(v int) float32 {
		return loadTraceY(v, scale, padY, plotH)
	}
	botY := padY + plotH

	n := len(pts)
	minX := float32(0)
	if model.LoadCPUWarn <= scale {
		// Dashed warning line at LoadCPUWarn (95%) when inside the y scale.
		limY := int(math.Round(float64(yOf(model.LoadCPUWarn))))
		dashCol := theme.Mix(rowBg, th.Muted, 0.25)
		dashOn, dashOff := max(gtx.Dp(2), 2), max(gtx.Dp(2), 2)
		for dx := 0; dx < w; dx += dashOn + dashOff {
			paint.FillShape(gtx.Ops, dashCol, clip.Rect{Min: image.Pt(dx, limY), Max: image.Pt(min(w, dx+dashOn), limY+1)}.Op())
		}
	} else if n > 0 {
		// Tiny quiet ceiling label at the top left when autoscale hides the 95% rule.
		m := op.Record(gtx.Ops)
		lg := gtx
		lg.Constraints = layout.Constraints{Max: image.Pt(w, h)}
		d := label(lg, th, th.MonoFont, th.Sp(8), th.TextQuiet, strconv.Itoa(scale)+"%")
		call := m.Stop()
		gap := gtx.Dp(2)
		if d.Size.X+gap+gtx.Dp(16) <= w {
			call.Add(gtx.Ops)
			minX = float32(d.Size.X + gap)
		}
	}

	// Subtle baseline so low-load traces sit anchored across the plot width.
	baseY := min(h-1, int(math.Round(float64(botY))))
	paint.FillShape(gtx.Ops, theme.Mix(rowBg, th.Muted, 0.16), clip.Rect{Min: image.Pt(int(minX), baseY), Max: image.Pt(w, baseY+1)}.Op())

	if n == 0 {
		return
	}
	dotR := float32(gtx.Dp(2)) * 0.85
	maxX := float32(w) - dotR
	fillCol := theme.Mix(rowBg, col, 0.16)
	if n == 1 {
		p := f32.Pt(maxX, yOf(pts[0]))
		// Short flat lead-in so a single reading still reads as a trace.
		leadX := max(minX, maxX-float32(gtx.Dp(5)))
		lead := []f32.Point{f32.Pt(leadX, p.Y), p}
		fillLoadArea(gtx, lead, botY, fillCol)
		strokeLoadPolyline(gtx, lead, float32(gtx.Dp(1))*1.25, col)
		drawLoadDot(gtx, p, dotR, col)
		return
	}
	fpts := loadSparkPoints(pts, minX, maxX, scale, padY, plotH)
	// Tinted area fill under the trace, flattened against rowBg so Gio's linear
	// alpha blending does not overshoot.
	fillLoadArea(gtx, fpts, botY, fillCol)
	strokeLoadPolyline(gtx, fpts, float32(gtx.Dp(1))*1.25, col)
	drawLoadDot(gtx, fpts[len(fpts)-1], dotR, col)
}

func fillLoadArea(gtx layout.Context, pts []f32.Point, baseY float32, c color.NRGBA) {
	if len(pts) < 2 {
		return
	}
	var p clip.Path
	p.Begin(gtx.Ops)
	p.MoveTo(pts[0])
	for _, q := range pts[1:] {
		p.LineTo(q)
	}
	p.LineTo(f32.Pt(pts[len(pts)-1].X, baseY))
	p.LineTo(f32.Pt(pts[0].X, baseY))
	p.Close()
	paint.FillShape(gtx.Ops, c, clip.Outline{Path: p.End()}.Op())
}

func strokeLoadPolyline(gtx layout.Context, pts []f32.Point, width float32, c color.NRGBA) {
	if len(pts) < 2 {
		return
	}
	if width < 1 {
		width = 1
	}
	var p clip.Path
	p.Begin(gtx.Ops)
	p.MoveTo(pts[0])
	for _, q := range pts[1:] {
		p.LineTo(q)
	}
	paint.FillShape(gtx.Ops, c, clip.Stroke{Path: p.End(), Width: width}.Op())
}

func drawLoadDot(gtx layout.Context, center f32.Point, r float32, c color.NRGBA) {
	if r < 1 {
		r = 1
	}
	box := image.Rect(
		int(math.Round(float64(center.X-r))),
		int(math.Round(float64(center.Y-r))),
		int(math.Round(float64(center.X+r))),
		int(math.Round(float64(center.Y+r))),
	)
	if box.Dx() < 2 {
		box.Max.X = box.Min.X + 2
	}
	if box.Dy() < 2 {
		box.Max.Y = box.Min.Y + 2
	}
	paint.FillShape(gtx.Ops, c, clip.Ellipse(box).Op(gtx.Ops))
}

// drawLoadMenu draws the right-click context menu ("Hide machine load") above
// the Traces strip when open.
func (s *Sidebar) drawLoadMenu(gtx layout.Context, th *theme.Theme) {
	if !s.loadMenuOpen || s.loadStripPos.Empty() {
		return
	}
	m := op.Record(gtx.Ops)
	s.catcher(gtx)
	pad, rowH := gtx.Dp(4), gtx.Dp(32)
	w := gtx.Dp(188)
	size := image.Pt(w, 2*pad+rowH)
	at := kit.Place(s.loadStripPos, size, s.bounds(), kit.Above, gtx.Dp(6), gtx.Dp(8))
	o := op.Offset(at).Push(gtx.Ops)
	pop := s.popIn(gtx, s.menuAt, size)
	floatingSurface(gtx, th, size)
	s.blockClicks(gtx, size)
	s.menuRow(gtx, th, &s.loadHideBtn, image.Pt(pad, pad), image.Pt(w-2*pad, rowH), icEyeOff, th.Muted, "Hide machine load", th.Fg, "", false)
	pop()
	o.Pop()
	op.Defer(gtx.Ops, m.Stop())
}

// loadWarningCard draws one machine's overload warning card and returns its
// height and the dismiss button's card-relative rect.
func (s *Sidebar) loadWarningCard(gtx layout.Context, th *theme.Theme, m machineLoad, shown model.LoadAlert) (int, image.Rectangle) {
	w := gtx.Constraints.Max.X
	padX, padY := gtx.Dp(8), gtx.Dp(6)
	headH := gtx.Dp(16)
	iconS := gtx.Dp(12)
	gap := gtx.Dp(6)
	btnS := gtx.Dp(18)
	accent := loadAlertAccent(th, m.load, shown)
	cardBg := theme.Mix(th.Sidebar, accent, 0.12)
	cardRing := theme.Mix(th.Sidebar, accent, 0.34)
	iconCol := th.Readable(accent, cardBg)
	detail := loadAlertText(m.load, shown)

	// Measure the detail line so the card height fits 1 or 2 lines cleanly.
	detailX := padX + iconS + gap
	detailW := max(0, w-detailX-padX)
	dm := op.Record(gtx.Ops)
	dg := gtx
	dg.Constraints = layout.Constraints{Max: image.Pt(detailW, gtx.Dp(80))}
	dd := para(dg, th, th.UIFont, th.Sp(theme.Caption), th.Fg, detail, 2)
	detailCall := dm.Stop()

	cardH := padY + headH + gtx.Dp(2) + dd.Size.Y + padY
	rect := image.Rect(0, 0, w, cardH)
	rad := gtx.Dp(theme.RadiusControl)
	paint.FillShape(gtx.Ops, cardBg, clip.UniformRRect(rect, rad).Op(gtx.Ops))
	kit.Border(gtx, rect, rad, max(gtx.Dp(1), 1), cardRing)

	// Top row: alert icon, machine name, dismiss button.
	ho := op.Offset(image.Pt(padX, padY)).Push(gtx.Ops)
	hg := gtx
	hg.Constraints = layout.Exact(image.Pt(max(0, w-2*padX-btnS-gtx.Dp(2)), headH))
	hrow(hg, headH, gap,
		item{w: func(gtx layout.Context) layout.Dimensions {
			return drawIcon(gtx, icCircleAlert, iconS, iconCol, 0)
		}},
		item{shrink: true, w: func(gtx layout.Context) layout.Dimensions {
			return label(gtx, th, semibold(th.UIFont), th.Sp(theme.Caption), th.Fg, m.title)
		}},
	)
	ho.Pop()

	bx := w - padX - btnS
	by := padY + (headH-btnS)/2
	btn := s.loadDismissButton(m.key)
	bo := op.Offset(image.Pt(bx, by)).Push(gtx.Ops)
	bg := gtx
	bg.Constraints = layout.Exact(image.Pt(btnS, btnS))
	glyph := gtx.Dp(11)
	box := iconBox(btnS, glyph)
	clickable(bg, btn, func(gtx layout.Context) layout.Dimensions {
		col := th.Muted
		if btn.Hovered() {
			paint.FillShape(gtx.Ops, theme.Mix(cardBg, th.Fg, 0.1), clip.UniformRRect(image.Rect(0, 0, box, box), gtx.Dp(4)).Op(gtx.Ops))
			col = th.Fg
		}
		drawCentered(gtx, box, func(gtx layout.Context) layout.Dimensions {
			return drawIcon(gtx, icX, glyph, col, 0)
		})
		return layout.Dimensions{Size: image.Pt(btnS, btnS)}
	})
	bo.Pop()

	do := op.Offset(image.Pt(detailX, padY+headH+gtx.Dp(2))).Push(gtx.Ops)
	detailCall.Add(gtx.Ops)
	do.Pop()

	return cardH, image.Rect(bx, by, bx+btnS, by+btnS)
}
