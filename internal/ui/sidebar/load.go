package sidebar

import (
	"cmp"
	"fmt"
	"image"
	"image/color"
	"strconv"
	"strings"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// machineLoad is one machine's reading to draw in the sidebar footer.
type machineLoad struct {
	key   string // "" for local (or single host), else host name
	name  string // "" in a single-machine footer; "local" or host name with several
	title string // warning card heading: "This machine" or host name
	load  *model.MachineLoad
}

// machineLoads returns the connected machines that reported load data, this
// machine first. Older daemons and unsupported platforms return nil and are
// omitted.
func (s *Sidebar) machineLoads(local *model.MachineLoad) []machineLoad {
	if len(s.Hosts) >= 2 {
		var out []machineLoad
		for _, hi := range s.Hosts {
			if !hi.Up || !hi.Load.HasData() {
				continue
			}
			title := hi.Name
			if title == "" {
				title = "This machine"
			}
			out = append(out, machineLoad{key: hi.Name, name: hostName(hi.Name), title: title, load: hi.Load})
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
	return []machineLoad{{key: s.Host, title: cmp.Or(s.Host, "This machine"), load: load}}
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

// loadDismissRect returns the last drawn sidebar-relative rect of key's
// warning dismiss button, for tests.
func (s *Sidebar) loadDismissRect(key string) (image.Rectangle, bool) {
	r, ok := s.loadDismissPos[key]
	return r, ok
}

// loadSection draws any undismissed overload warning cards and the quiet per-
// machine load rows at y0 inside the footer, returning the vertical space used
// (0 when no machine reports load) and each dismiss button's footer-relative
// rect. When the sidebar is short, cards and rows cap to a third of its height
// so the tab tree and footer buttons stay reachable.
func (s *Sidebar) loadSection(gtx layout.Context, th *theme.Theme, local *model.MachineLoad, w, px, y0 int) (int, map[string]image.Rectangle) {
	loads := s.machineLoads(local)
	if len(loads) == 0 {
		s.loadShown = nil
		return 0, nil
	}
	if s.loadDismissed == nil {
		s.loadDismissed = map[string]model.LoadAlert{}
	}
	acted := false
	shown := make([]model.LoadAlert, len(loads))
	warnTotal := 0
	for i, m := range loads {
		active := m.load.Alerts()
		// Clear any dismissed condition that dropped back under threshold.
		if d := s.loadDismissed[m.key] & active; d == 0 {
			delete(s.loadDismissed, m.key)
		} else {
			s.loadDismissed[m.key] = d
		}
		if btn := s.loadDismissBtn[m.key]; btn != nil {
			for btn.Clicked(gtx) {
				// Dismiss only what the user saw on the card; a newly tripped
				// condition that arrived before the click still shows.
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
	rowH := gtx.Dp(18)
	rowX := px + gtx.Dp(8)
	rowW := max(0, w-2*rowX)
	botGap := gtx.Dp(4)
	maxH := 0
	if s.height > 0 {
		maxH = max(gtx.Dp(96), s.height/3)
	}

	var dismissRects map[string]image.Rectangle
	nextShown := map[string]model.LoadAlert{}
	cardGap := gtx.Dp(6)
	cardW := max(0, w-2*px)
	cardBudget := maxH - rowH - botGap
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
			overflowH = rowH
		}
		if maxH > 0 && warnDrawn > 0 && y+ch+cardGap+overflowH > cardBudget {
			left := warnTotal - warnDrawn
			off := op.Offset(image.Pt(rowX, y0+y)).Push(gtx.Ops)
			og := gtx
			og.Constraints = layout.Exact(image.Pt(rowW, rowH))
			hrow(og, rowH, 0, item{w: func(gtx layout.Context) layout.Dimensions {
				return label(gtx, th, th.UIFont, th.Sp(theme.Caption), th.Muted, fmt.Sprintf("+%d more %s", left, plural(left, "warning", "warnings")))
			}})
			off.Pop()
			y += rowH + gtx.Dp(2)
			break
		}
		off := op.Offset(image.Pt(px, y0+y)).Push(gtx.Ops)
		call.Add(gtx.Ops)
		off.Pop()
		if dismissRects == nil {
			dismissRects = map[string]image.Rectangle{}
		}
		dismissRects[m.key] = btnRect.Add(image.Pt(px, y0+y))
		nextShown[m.key] = shown[i]
		y += ch + cardGap
		warnDrawn++
	}
	s.loadShown = nextShown

	for i, m := range loads {
		rem := len(loads) - i - 1
		if maxH > 0 && rem > 0 && y+2*rowH+botGap > maxH {
			left := len(loads) - i
			off := op.Offset(image.Pt(rowX, y0+y)).Push(gtx.Ops)
			og := gtx
			og.Constraints = layout.Exact(image.Pt(rowW, rowH))
			hrow(og, rowH, 0, item{w: func(gtx layout.Context) layout.Dimensions {
				return label(gtx, th, th.UIFont, th.Sp(theme.Caption), th.TextQuiet, fmt.Sprintf("+%d more %s", left, plural(left, "machine", "machines")))
			}})
			off.Pop()
			y += rowH
			break
		}
		if maxH > 0 && y+rowH+botGap > maxH {
			break
		}
		off := op.Offset(image.Pt(rowX, y0+y)).Push(gtx.Ops)
		rg := gtx
		rg.Constraints = layout.Exact(image.Pt(rowW, rowH))
		s.loadRow(rg, th, m)
		off.Pop()
		y += rowH
	}
	y += botGap
	return y, dismissRects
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

// loadRow draws one quiet footer line of CPU, memory and free disk for m.
func (s *Sidebar) loadRow(gtx layout.Context, th *theme.Theme, m machineLoad) {
	h := gtx.Constraints.Max.Y
	l := m.load
	valCol := func(hot, critical bool) (color.NRGBA, bool) {
		switch {
		case critical:
			return th.Readable(th.Red, th.Sidebar), true
		case hot:
			return th.Readable(th.Yellow, th.Sidebar), true
		}
		return th.Muted, false
	}
	metric := func(name, val, suffix string, hot, critical bool) layout.Widget {
		c, bold := valCol(hot, critical)
		vf := th.MonoFont
		if bold {
			vf = semibold(vf)
		}
		return func(gtx layout.Context) layout.Dimensions {
			items := []item{
				{w: func(gtx layout.Context) layout.Dimensions {
					return label(gtx, th, th.UIFont, th.Sp(theme.Caption), th.TextQuiet, name)
				}},
				{w: func(gtx layout.Context) layout.Dimensions {
					return label(gtx, th, vf, th.Sp(theme.Caption), c, val)
				}},
			}
			if suffix != "" {
				sc := th.TextQuiet
				if hot || critical {
					sc = c
				}
				items = append(items, item{w: func(gtx layout.Context) layout.Dimensions {
					return label(gtx, th, th.UIFont, th.Sp(theme.Caption), sc, suffix)
				}})
			}
			return hrowFit(gtx, h, gtx.Dp(3), items...)
		}
	}

	var metrics []item
	if l.CPU >= 0 {
		metrics = append(metrics, item{w: metric("CPU", strconv.Itoa(l.CPU)+"%", "", l.CPUPegged, false)})
	}
	if l.Mem >= 0 {
		metrics = append(metrics, item{w: metric("Mem", strconv.Itoa(l.Mem)+"%", "", l.Mem > model.LoadMemWarn, l.Mem >= 95)})
	}
	if l.DiskFree >= 0 {
		metrics = append(metrics, item{w: metric("Disk", strconv.Itoa(l.DiskFree)+"%", "free", l.DiskFree < model.LoadDiskFreeWarn, l.DiskFree < model.LoadDiskFreeWarn)})
	}
	if m.name == "" {
		hrow(gtx, h, gtx.Dp(10), metrics...)
		return
	}
	nameC := th.Muted
	if m.key != "" {
		nameC = th.Readable(HostColor(th, s.Hosts, m.key), th.Sidebar)
	}
	items := []item{
		{shrink: true, w: func(gtx layout.Context) layout.Dimensions {
			return label(gtx, th, medium(th.UIFont), th.Sp(theme.Caption), nameC, m.name)
		}},
		{right: true, w: func(gtx layout.Context) layout.Dimensions {
			return hrowFit(gtx, h, gtx.Dp(7), metrics...)
		}},
	}
	hrow(gtx, h, gtx.Dp(6), items...)
}
