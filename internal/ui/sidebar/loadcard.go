package sidebar

import (
	"cmp"
	"fmt"
	"image"
	"image/color"
	"math"
	"strconv"

	"gioui.org/f32"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/anim"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// loadCardWidth is the machine load hover card's width.
const loadCardWidth unit.Dp = 340

// loadCardData is the resolved snapshot drawn inside a machine's hover card.
type loadCardData struct {
	key        string
	name       string
	hostColor  color.NRGBA
	overloaded bool
	load       *model.MachineLoad
	history    []int
	users      []loadCardUser
}

type loadCardUser struct {
	name     string
	tag      string
	kind     model.LoadUserKind
	cpuPct   float64
	memBytes uint64
}

// loadCardFor resolves m's detail and live tab titles from all for the hover card.
func (s *Sidebar) loadCardFor(th *theme.Theme, all *model.State, m machineLoad) *loadCardData {
	if !m.hasCard() {
		return nil
	}
	pts := s.loadHistoryValues(m.key)
	if len(pts) == 0 && m.load.CPU >= 0 {
		pts = []int{m.load.CPU}
	}
	var users []loadCardUser
	if d := m.load.Detail; d != nil && len(d.TopUsers) > 0 {
		users = make([]loadCardUser, 0, len(d.TopUsers))
		for _, u := range d.TopUsers {
			name := u.Name
			if u.Kind == model.LoadUserTab && u.WorkspaceID != "" && all != nil {
				if ws := all.Workspace(u.WorkspaceID); ws != nil {
					name = Title(*ws)
				}
			}
			name = cmp.Or(name, u.Agent, "process")
			tag := ""
			switch {
			case u.Agent != "" && u.Agent != name:
				tag = u.Agent
			case u.Kind == model.LoadUserTab:
				tag = "tab"
			case u.Kind == model.LoadUserApp:
				tag = "app"
			case u.Kind == model.LoadUserSystem:
				tag = "system"
			}
			users = append(users, loadCardUser{
				name:     name,
				tag:      tag,
				kind:     u.Kind,
				cpuPct:   u.CPUPct,
				memBytes: u.MemBytes,
			})
		}
	}
	hc := th.Fg
	if m.key != "" {
		hc = HostColor(th, s.Hosts, m.key)
	}
	return &loadCardData{
		key:        m.key,
		name:       m.name,
		hostColor:  hc,
		overloaded: m.load.Alerts() != 0,
		load:       m.load,
		history:    pts,
		users:      users,
	}
}

// drawLoadCard draws the hovered or focused machine's sector-style detail card
// beside its row in the footer. Older peers without Detail open a summary card.
func (s *Sidebar) drawLoadCard(gtx layout.Context, th *theme.Theme, all *model.State, w, h int) {
	key, ok := s.loadCardActive()
	if !ok {
		return
	}
	var target *machineLoad
	for i := range s.loadLast {
		if s.loadLast[i].key == key {
			target = &s.loadLast[i]
			break
		}
	}
	if target == nil || !target.hasCard() {
		return
	}
	row, ok := s.loadRowPos[key]
	if !ok {
		return
	}
	cd := s.loadCardFor(th, all, *target)
	if cd == nil {
		return
	}
	alpha := float32(1)
	if s.loadFocusKey == "" {
		alpha = anim.At(gtx, s.loadHover.shownAt, anim.Fade)
	}
	m := op.Record(gtx.Ops)
	size := drawLoadCardBox(gtx, th, cd, alpha)
	call := m.Stop()
	anchor := image.Rect(0, row.Min.Y, w, row.Max.Y)
	defer op.Offset(kit.Place(anchor, size, s.bounds(), kit.Beside, gtx.Dp(6), gtx.Dp(8))).Push(gtx.Ops).Pop()
	op.Defer(gtx.Ops, call)
}

// drawLoadCardBox draws the sector-style hover card at the origin and returns
// its size.
func drawLoadCardBox(gtx layout.Context, th *theme.Theme, cd *loadCardData, alpha float32) image.Point {
	w := gtx.Dp(loadCardWidth)
	padX, padY := gtx.Dp(12), gtx.Dp(10)
	innerW := w - 2*padX
	bg := th.SurfaceElevated
	muted := theme.Mix(bg, th.Muted, 0.92)
	quiet := th.TextQuiet
	ruleCol := theme.Mix(bg, th.Fg, 0.08)
	trackCol := theme.Mix(bg, th.Fg, 0.08)
	d := cd.load.Detail

	m := op.Record(gtx.Ops)
	y := padY

	rule := func() {
		y += gtx.Dp(8)
		paint.FillShape(gtx.Ops, ruleCol, clip.Rect{Min: image.Pt(padX, y), Max: image.Pt(w-padX, y+1)}.Op())
		y += 1 + gtx.Dp(8)
	}

	// 1. Header: machine name, overloaded badge, load average.
	headH := gtx.Dp(18)
	nameCol := cd.hostColor
	if cd.key != "" {
		nameCol = th.Readable(nameCol, bg)
	}
	var headItems []item
	headItems = append(headItems, item{shrink: true, w: func(gtx layout.Context) layout.Dimensions {
		return label(gtx, th, semibold(th.UIFont), th.Sp(theme.Body), nameCol, cd.name)
	}})
	if cd.overloaded {
		headItems = append(headItems, item{w: func(gtx layout.Context) layout.Dimensions {
			chipBg, chipFg := th.Chip(th.Red, bg)
			return drawLoadBadge(gtx, th, chipBg, chipFg, "overloaded")
		}})
	}
	if d != nil && (d.LoadAvg[0] > 0 || d.LoadAvg[1] > 0 || d.LoadAvg[2] > 0) {
		avg := fmt.Sprintf("%.1f · %.1f · %.1f", d.LoadAvg[0], d.LoadAvg[1], d.LoadAvg[2])
		headItems = append(headItems, item{right: true, w: func(gtx layout.Context) layout.Dimensions {
			return label(gtx, th, th.MonoFont, th.Sp(theme.Caption), quiet, avg)
		}})
	}
	ho := op.Offset(image.Pt(padX, y)).Push(gtx.Ops)
	hg := gtx
	hg.Constraints = layout.Exact(image.Pt(innerW, headH))
	hrow(hg, headH, gtx.Dp(6), headItems...)
	ho.Pop()
	y += headH + gtx.Dp(8)

	// 2. Larger 5-minute CPU trace.
	cpuLblH := gtx.Dp(15)
	cpuLvl := cd.load.CPULevel()
	cpuCol := loadLevelColor(th, cpuLvl)
	cpuValCol := th.Fg
	if cpuLvl != model.LoadNormal {
		cpuValCol = th.Readable(cpuCol, bg)
	}
	cpuStr := "-"
	if cd.load.CPU >= 0 {
		cpuStr = strconv.Itoa(cd.load.CPU) + "%"
	}
	rightItems := []item{
		{right: true, w: func(gtx layout.Context) layout.Dimensions {
			return label(gtx, th, semibold(th.MonoFont), th.Sp(theme.Small), cpuValCol, cpuStr)
		}},
	}
	if d != nil && len(d.PerCore) > 0 {
		rightItems = append(rightItems, item{w: func(gtx layout.Context) layout.Dimensions {
			return label(gtx, th, th.UIFont, th.Sp(theme.Caption), quiet, fmt.Sprintf("of %d threads", len(d.PerCore)))
		}})
	}
	co := op.Offset(image.Pt(padX, y)).Push(gtx.Ops)
	cg := gtx
	cg.Constraints = layout.Exact(image.Pt(innerW, cpuLblH))
	hrow(cg, cpuLblH, gtx.Dp(5), append([]item{{w: func(gtx layout.Context) layout.Dimensions {
		return label(gtx, th, medium(th.UIFont), th.Sp(theme.Small), muted, "CPU, 5 min")
	}}}, rightItems...)...)
	co.Pop()
	y += cpuLblH + gtx.Dp(4)

	graphH := gtx.Dp(72)
	goff := op.Offset(image.Pt(padX, y)).Push(gtx.Ops)
	drawLoadCardGraph(gtx, th, cd.history, cpuLvl, innerW, graphH, bg)
	goff.Pop()
	y += graphH

	// 3. Per-core load tile grid (adapted from sector: view/cores.go).
	if d != nil && len(d.PerCore) > 0 {
		y += gtx.Dp(8)
		coreHeadH := gtx.Dp(15)
		cho := op.Offset(image.Pt(padX, y)).Push(gtx.Ops)
		chg := gtx
		chg.Constraints = layout.Exact(image.Pt(innerW, coreHeadH))
		hrow(chg, coreHeadH, gtx.Dp(6),
			item{w: func(gtx layout.Context) layout.Dimensions {
				return label(gtx, th, medium(th.UIFont), th.Sp(theme.Small), muted, "Cores")
			}},
			item{right: true, w: func(gtx layout.Context) layout.Dimensions {
				return label(gtx, th, th.MonoFont, th.Sp(theme.Caption), quiet, fmt.Sprintf("%d logical", len(d.PerCore)))
			}},
		)
		cho.Pop()
		y += coreHeadH + gtx.Dp(5)

		cgo := op.Offset(image.Pt(padX, y)).Push(gtx.Ops)
		y += drawLoadCoreGrid(gtx, th, d.PerCore, innerW, bg)
		cgo.Pop()
	}

	// 4. Memory, swap and disk bars (with GB/TB totals when Detail is available).
	hasMemTotal := d != nil && d.MemTotalBytes > 0
	hasDiskTotal := d != nil && d.DiskTotalBytes > 0
	hasMem := hasMemTotal || cd.load.Mem >= 0
	hasDisk := hasDiskTotal || cd.load.DiskUsed() >= 0
	if hasMem || hasDisk {
		rule()
		if hasMem {
			memLvl := cd.load.MemLevel()
			memCol := loadLevelColor(th, memLvl)
			if hasMemTotal {
				memShare := byteShare(d.MemUsedBytes, d.MemTotalBytes)
				memPct := cd.load.Mem
				if memPct < 0 {
					memPct = int(math.Round(memShare * 100))
				}
				y += drawLoadMeter(gtx, th, padX, y, innerW, bg, trackCol, "Memory", formatBytePair(d.MemUsedBytes, d.MemTotalBytes), strconv.Itoa(memPct)+"%", memShare, memCol, memLvl != model.LoadNormal, gtx.Dp(4))

				y += gtx.Dp(6)
				if d.SwapTotalBytes > 0 {
					swapShare := byteShare(d.SwapUsedBytes, d.SwapTotalBytes)
					swapPct := int(math.Round(swapShare * 100))
					swapLvl := model.LoadNormal
					if swapPct > model.LoadMemWarn {
						swapLvl = model.LoadCritical
					} else if swapPct >= model.LoadYellow {
						swapLvl = model.LoadCaution
					}
					y += drawLoadMeter(gtx, th, padX, y, innerW, bg, trackCol, "Swap", formatBytePair(d.SwapUsedBytes, d.SwapTotalBytes), strconv.Itoa(swapPct)+"%", swapShare, loadLevelColor(th, swapLvl), swapLvl != model.LoadNormal, gtx.Dp(3))
				} else {
					sh := gtx.Dp(14)
					so := op.Offset(image.Pt(padX, y)).Push(gtx.Ops)
					sg := gtx
					sg.Constraints = layout.Exact(image.Pt(innerW, sh))
					hrow(sg, sh, gtx.Dp(6),
						item{w: func(gtx layout.Context) layout.Dimensions {
							return label(gtx, th, th.UIFont, th.Sp(theme.Caption), quiet, "Swap")
						}},
						item{right: true, w: func(gtx layout.Context) layout.Dimensions {
							return label(gtx, th, th.MonoFont, th.Sp(theme.Caption), quiet, "off")
						}},
					)
					so.Pop()
					y += sh
				}
			} else {
				memPct := cd.load.Mem
				y += drawLoadMeter(gtx, th, padX, y, innerW, bg, trackCol, "Memory", "", strconv.Itoa(memPct)+"%", float64(memPct)/100, memCol, memLvl != model.LoadNormal, gtx.Dp(4))
			}
		}
		if hasDisk {
			if hasMem {
				y += gtx.Dp(8)
			}
			diskLvl := cd.load.DiskLevel()
			diskCol := loadLevelColor(th, diskLvl)
			if hasDiskTotal {
				diskLbl := "Disk"
				if d.DiskMount != "" && d.DiskMount != "/" {
					diskLbl = "Disk " + model.ShortPath(d.DiskMount)
				}
				diskShare := byteShare(d.DiskUsedBytes, d.DiskTotalBytes)
				diskPct := cd.load.DiskUsed()
				if diskPct < 0 {
					diskPct = int(math.Round(diskShare * 100))
				}
				y += drawLoadMeter(gtx, th, padX, y, innerW, bg, trackCol, diskLbl, formatBytePair(d.DiskUsedBytes, d.DiskTotalBytes), strconv.Itoa(diskPct)+"%", diskShare, diskCol, diskLvl != model.LoadNormal, gtx.Dp(4))
			} else {
				diskPct := cd.load.DiskUsed()
				y += drawLoadMeter(gtx, th, padX, y, innerW, bg, trackCol, "Disk", "", strconv.Itoa(diskPct)+"%", float64(diskPct)/100, diskCol, diskLvl != model.LoadNormal, gtx.Dp(4))
			}
		}
	}

	// 5. Top CPU users (adapted from sector: view/procpanel.go), or a quiet
	// update note when the host runs an older daemon without Detail.
	if len(cd.users) > 0 {
		rule()
		uh := gtx.Dp(15)
		uo := op.Offset(image.Pt(padX, y)).Push(gtx.Ops)
		ug := gtx
		ug.Constraints = layout.Exact(image.Pt(innerW, uh))
		hrow(ug, uh, gtx.Dp(6),
			item{w: func(gtx layout.Context) layout.Dimensions {
				return label(gtx, th, medium(th.UIFont), th.Sp(theme.Small), muted, "Top CPU")
			}},
			item{right: true, w: func(gtx layout.Context) layout.Dimensions {
				return label(gtx, th, th.UIFont, th.Sp(theme.Caption), quiet, "by tab & agent")
			}},
		)
		uo.Pop()
		y += uh + gtx.Dp(4)

		busiest := 0.0
		for _, u := range cd.users {
			busiest = max(busiest, u.cpuPct)
		}
		barScale := loadBarScale(busiest)
		rowH := gtx.Dp(19)
		for _, u := range cd.users {
			ro := op.Offset(image.Pt(padX, y)).Push(gtx.Ops)
			drawLoadUserRow(gtx, th, innerW, rowH, bg, trackCol, u, barScale)
			ro.Pop()
			y += rowH
		}
	} else if !cd.load.HasDetail() {
		rule()
		note := "Update pitwall on this machine for per-process detail"
		if cd.key != "" {
			note = fmt.Sprintf("Update pitwall on %s for per-process detail", cd.name)
		}
		no := op.Offset(image.Pt(padX, y)).Push(gtx.Ops)
		ng := gtx
		ng.Constraints = layout.Constraints{Max: image.Pt(innerW, gtx.Dp(40))}
		nd := wrapLabel(ng, th, th.UIFont, th.Sp(theme.Caption), quiet, note, 2)
		no.Pop()
		y += nd.Size.Y
	}

	body := m.Stop()
	size := image.Pt(w, y+padY)

	fade := paint.PushOpacity(gtx.Ops, alpha)
	rect := image.Rectangle{Max: size}
	r := gtx.Dp(theme.RadiusPopover)
	kit.Surface(gtx, rect.Inset(-1), r+1, kit.Raised, theme.Mix(th.Border, th.Fg, 0.08), bg)
	body.Add(gtx.Ops)
	fade.Pop()
	return size
}

func drawLoadBadge(gtx layout.Context, th *theme.Theme, bg, fg color.NRGBA, txt string) layout.Dimensions {
	padX, padY := gtx.Dp(5), gtx.Dp(1)
	m := op.Record(gtx.Ops)
	d := label(gtx, th, medium(th.UIFont), th.Sp(10), fg, txt)
	call := m.Stop()
	sz := image.Pt(d.Size.X+2*padX, d.Size.Y+2*padY)
	paint.FillShape(gtx.Ops, bg, clip.UniformRRect(image.Rectangle{Max: sz}, gtx.Dp(4)).Op(gtx.Ops))
	o := op.Offset(image.Pt(padX, padY)).Push(gtx.Ops)
	call.Add(gtx.Ops)
	o.Pop()
	return layout.Dimensions{Size: sz}
}

// Adapted from sector: view/cpu.go and view/lower.go

// drawLoadCardGraph draws the larger 5-minute CPU trace inside the hover card,
// with autoscaled horizontal gridlines, a 95% warning rule when inside the
// scale, right-side percent labels and bottom time labels.
func drawLoadCardGraph(gtx layout.Context, th *theme.Theme, pts []int, lvl model.LoadLevel, w, h int, bg color.NRGBA) {
	gutterW := gtx.Dp(30)
	timeH := gtx.Dp(16)
	pw := max(gtx.Dp(40), w-gutterW-gtx.Dp(4))
	ph := max(gtx.Dp(20), h-timeH)
	padTop := float32(gtx.Dp(6))
	plotH := float32(ph) - padTop - 1
	scale := loadTraceScale(pts)
	yOf := func(v int) float32 {
		return loadTraceY(v, scale, padTop, plotH)
	}
	col := loadLevelColor(th, lvl)
	gridCol := theme.Mix(bg, th.Fg, 0.06)
	axisCol := theme.Mix(bg, th.Fg, 0.14)

	// Four equal gridlines across the active y scale and bottom axis at 0%.
	for _, frac := range []float32{0.25, 0.5, 0.75, 1} {
		yy := int(math.Round(float64(padTop + (1-frac)*plotH)))
		paint.FillShape(gtx.Ops, gridCol, clip.Rect{Min: image.Pt(0, yy), Max: image.Pt(pw, yy+1)}.Op())
	}
	paint.FillShape(gtx.Ops, axisCol, clip.Rect{Min: image.Pt(0, ph-1), Max: image.Pt(pw, ph)}.Op())

	// Dashed 95% warning rule only when inside the active y scale.
	if model.LoadCPUWarn <= scale {
		limY := int(math.Round(float64(yOf(model.LoadCPUWarn))))
		dashCol := theme.Mix(bg, th.Muted, 0.28)
		if lvl == model.LoadCritical {
			dashCol = theme.Mix(bg, th.Red, 0.4)
		}
		dashOn, dashOff := max(gtx.Dp(3), 2), max(gtx.Dp(3), 2)
		for dx := 0; dx < pw; dx += dashOn + dashOff {
			paint.FillShape(gtx.Ops, dashCol, clip.Rect{Min: image.Pt(dx, limY), Max: image.Pt(min(pw, dx+dashOn), limY+1)}.Op())
		}
	}

	// Right-side percent gutter labels reflecting the active y scale.
	placeRight := func(y int, txt string) {
		m := op.Record(gtx.Ops)
		g := gtx
		g.Constraints = layout.Constraints{Max: image.Pt(gutterW, gtx.Dp(16))}
		d := label(g, th, th.MonoFont, th.Sp(9.5), th.TextQuiet, txt)
		call := m.Stop()
		ty := max(0, min(ph-d.Size.Y, y-d.Size.Y/2))
		o := op.Offset(image.Pt(w-d.Size.X, ty)).Push(gtx.Ops)
		call.Add(gtx.Ops)
		o.Pop()
	}
	placeRight(int(yOf(scale)), strconv.Itoa(scale)+"%")
	placeRight(int(yOf(scale/2)), strconv.Itoa(scale/2)+"%")
	placeRight(ph-1, "0%")

	// Trace area, stroke and endpoint dot.
	n := len(pts)
	if n > 0 {
		dotR := float32(gtx.Dp(2)) * 1.1
		maxX := float32(pw) - dotR
		fillCol := theme.Mix(bg, col, 0.18)
		if n == 1 {
			p := f32.Pt(maxX, yOf(pts[0]))
			leadX := max(float32(0), maxX-float32(gtx.Dp(16)))
			lead := []f32.Point{f32.Pt(leadX, p.Y), p}
			fillLoadArea(gtx, lead, float32(ph-1), fillCol)
			strokeLoadPolyline(gtx, lead, float32(gtx.Dp(1))*1.5, col)
			drawLoadDot(gtx, p, dotR, col)
		} else {
			fpts := make([]f32.Point, n)
			span := float32(n - 1)
			for i, v := range pts {
				fpts[i] = f32.Pt(float32(i)*maxX/span, yOf(v))
			}
			fillLoadArea(gtx, fpts, float32(ph-1), fillCol)
			strokeLoadPolyline(gtx, fpts, float32(gtx.Dp(1))*1.5, col)
			drawLoadDot(gtx, fpts[n-1], dotR, col)
		}
	}

	// Bottom time labels.
	to := op.Offset(image.Pt(0, ph+gtx.Dp(2))).Push(gtx.Ops)
	tg := gtx
	tg.Constraints = layout.Exact(image.Pt(pw, timeH-gtx.Dp(2)))
	var timeItems []item
	if spanLbl := loadSpanLabel(n); spanLbl != "" {
		timeItems = append(timeItems, item{w: func(gtx layout.Context) layout.Dimensions {
			return label(gtx, th, th.MonoFont, th.Sp(9), th.TextQuiet, spanLbl)
		}})
	}
	timeItems = append(timeItems, item{right: true, w: func(gtx layout.Context) layout.Dimensions {
		return label(gtx, th, th.MonoFont, th.Sp(9), th.TextQuiet, "now")
	}})
	hrow(tg, timeH-gtx.Dp(2), 0, timeItems...)
	to.Pop()
}

// Adapted from sector: view/cores.go and view/draw.go

// coreHeat returns sector's green-yellow-red load heat color for pct (0..100).
func coreHeat(th *theme.Theme, pct int) color.NRGBA {
	k := float64(max(0, min(100, pct))) / 100 * 2
	a, b := th.Green, th.Yellow
	if k > 1 {
		a, b, k = th.Yellow, th.Red, k-1
	}
	return theme.Mix(a, b, float32(k))
}

// drawLoadCoreGrid draws a sector-style grid of per-core load tiles and returns
// its height in px.
func drawLoadCoreGrid(gtx layout.Context, th *theme.Theme, cores []int, w int, bg color.NRGBA) int {
	n := len(cores)
	if n == 0 {
		return 0
	}
	compact := n > 32
	cols := min(8, n)
	tileH := gtx.Dp(18)
	gap := gtx.Dp(3)
	rad := gtx.Dp(3)
	if compact {
		cols = 16
		tileH = gtx.Dp(8)
		gap = gtx.Dp(2)
		rad = gtx.Dp(2)
	}
	baseTile := theme.Mix(bg, th.Bg, 0.35)
	if theme.Contrast(th.Bg, color.NRGBA{A: 0xff}) > 10 { // light theme
		baseTile = theme.Mix(bg, th.Bg, 0.55)
	}
	colX := func(i int) int { return (w + gap) * i / cols }
	rows := (n + cols - 1) / cols
	for idx, raw := range cores {
		pct := max(0, min(100, raw))
		r, c := idx/cols, idx%cols
		x0, x1 := colX(c), colX(c+1)-gap
		y0 := r * (tileH + gap)
		rect := image.Rect(x0, y0, x1, y0+tileH)
		hc := coreHeat(th, pct)
		fill := theme.Mix(baseTile, hc, float32(0.06+float64(pct)*0.0020))
		paint.FillShape(gtx.Ops, fill, clip.UniformRRect(rect, rad).Op(gtx.Ops))
		if compact {
			continue
		}
		ink := th.Muted
		if pct >= 15 {
			ink = th.Readable(hc, fill)
		}
		m := op.Record(gtx.Ops)
		lg := gtx
		lg.Constraints = layout.Constraints{Max: rect.Size()}
		d := label(lg, th, medium(th.MonoFont), th.Sp(9.5), ink, strconv.Itoa(pct))
		call := m.Stop()
		o := op.Offset(image.Pt(x0+(rect.Dx()-d.Size.X)/2, y0+(rect.Dy()-d.Size.Y)/2)).Push(gtx.Ops)
		call.Add(gtx.Ops)
		o.Pop()
	}
	return rows*tileH + max(0, rows-1)*gap
}

// drawLoadMeter draws one labeled metric row (e.g. Memory 18.4 / 32.0 GB 58%)
// with a full-width rounded bar underneath and returns its height.
func drawLoadMeter(gtx layout.Context, th *theme.Theme, x, y, w int, bg, trackCol color.NRGBA, title, pair, pctTxt string, share float64, barCol color.NRGBA, hot bool, barH int) int {
	lh := gtx.Dp(15)
	muted := theme.Mix(bg, th.Muted, 0.92)
	pctCol := th.TextQuiet
	if pair == "" {
		pctCol = th.Fg
	}
	if hot {
		pctCol = th.Readable(barCol, bg)
	}
	lo := op.Offset(image.Pt(x, y)).Push(gtx.Ops)
	lg := gtx
	lg.Constraints = layout.Exact(image.Pt(w, lh))
	items := []item{
		{shrink: true, w: func(gtx layout.Context) layout.Dimensions {
			return label(gtx, th, medium(th.UIFont), th.Sp(theme.Small), muted, title)
		}},
	}
	if pair != "" {
		items = append(items,
			item{right: true, w: func(gtx layout.Context) layout.Dimensions {
				return label(gtx, th, th.MonoFont, th.Sp(theme.Caption), th.Fg, pair)
			}},
			item{w: func(gtx layout.Context) layout.Dimensions {
				return label(gtx, th, medium(th.MonoFont), th.Sp(theme.Caption), pctCol, pctTxt)
			}},
		)
	} else {
		items = append(items, item{right: true, w: func(gtx layout.Context) layout.Dimensions {
			return label(gtx, th, medium(th.MonoFont), th.Sp(theme.Caption), pctCol, pctTxt)
		}})
	}
	hrow(lg, lh, gtx.Dp(6), items...)
	lo.Pop()

	by := y + lh + gtx.Dp(4)
	barH = max(barH, 2)
	rad := barH / 2
	track := image.Rect(x, by, x+w, by+barH)
	paint.FillShape(gtx.Ops, trackCol, clip.UniformRRect(track, rad).Op(gtx.Ops))
	if share > 0 {
		fw := min(w, max(barH, int(math.Round(float64(w)*min(1, share)))))
		fill := image.Rect(x, by, x+fw, by+barH)
		paint.FillShape(gtx.Ops, barCol, clip.UniformRRect(fill, min(rad, fw/2)).Op(gtx.Ops))
	}
	return lh + gtx.Dp(4) + barH
}

// Adapted from sector: view/procpanel.go

// loadBarScale picks a stepped ceiling (5, 10, 20, 50 or 100%) for top user CPU
// bars so relative usage stays steady across readings.
func loadBarScale(busiest float64) float64 {
	for _, m := range []float64{5, 10, 20, 50} {
		if !(busiest > m) {
			return m
		}
	}
	return 100
}

func loadUserColor(th *theme.Theme, kind model.LoadUserKind) color.NRGBA {
	switch kind {
	case model.LoadUserTab:
		return th.Blue
	case model.LoadUserAgent:
		return th.Purple
	case model.LoadUserApp:
		return th.Green
	}
	return th.Muted
}

// drawLoadUserRow draws one top CPU user row: kind dot, name + quiet tag,
// scaled CPU bar, CPU% and resident memory.
func drawLoadUserRow(gtx layout.Context, th *theme.Theme, w, h int, bg, trackCol color.NRGBA, u loadCardUser, barScale float64) {
	swatchCol := loadUserColor(th, u.kind)
	dotS := gtx.Dp(6)
	barW := gtx.Dp(34)
	barH := max(gtx.Dp(4), 2)
	cpuW := gtx.Dp(34)
	memW := gtx.Dp(46)

	items := []item{
		{w: func(gtx layout.Context) layout.Dimensions {
			paint.FillShape(gtx.Ops, swatchCol, clip.Ellipse{Max: image.Pt(dotS, dotS)}.Op(gtx.Ops))
			return layout.Dimensions{Size: image.Pt(dotS, dotS)}
		}},
		{shrink: true, w: func(gtx layout.Context) layout.Dimensions {
			return hrowFit(gtx, h, gtx.Dp(5),
				item{shrink: true, w: func(gtx layout.Context) layout.Dimensions {
					return label(gtx, th, medium(th.UIFont), th.Sp(theme.Caption), th.Fg, u.name)
				}},
				item{opt: true, w: func(gtx layout.Context) layout.Dimensions {
					if u.tag == "" {
						return layout.Dimensions{}
					}
					return label(gtx, th, th.UIFont, th.Sp(10), th.TextQuiet, u.tag)
				}},
			)
		}},
		{right: true, w: func(gtx layout.Context) layout.Dimensions {
			rad := barH / 2
			paint.FillShape(gtx.Ops, trackCol, clip.UniformRRect(image.Rect(0, 0, barW, barH), rad).Op(gtx.Ops))
			if fw := min(barW, int(math.Round(float64(barW)*u.cpuPct/barScale))); fw > 0 {
				paint.FillShape(gtx.Ops, swatchCol, clip.UniformRRect(image.Rect(0, 0, fw, barH), min(rad, fw/2)).Op(gtx.Ops))
			}
			return layout.Dimensions{Size: image.Pt(barW, barH)}
		}},
		{w: func(gtx layout.Context) layout.Dimensions {
			g := gtx
			g.Constraints = layout.Exact(image.Pt(cpuW, h))
			return hrow(g, h, 0, item{right: true, w: func(gtx layout.Context) layout.Dimensions {
				return label(gtx, th, medium(th.MonoFont), th.Sp(10), th.Fg, formatLoadPct(u.cpuPct)+"%")
			}})
		}},
	}
	if u.memBytes > 0 {
		items = append(items, item{w: func(gtx layout.Context) layout.Dimensions {
			g := gtx
			g.Constraints = layout.Exact(image.Pt(memW, h))
			return hrow(g, h, 0, item{right: true, w: func(gtx layout.Context) layout.Dimensions {
				return label(gtx, th, th.MonoFont, th.Sp(10), th.TextQuiet, formatCompactBytes(u.memBytes))
			}})
		}})
	}
	g := gtx
	g.Constraints = layout.Exact(image.Pt(w, h))
	hrow(g, h, gtx.Dp(6), items...)
}

func byteShare(used, total uint64) float64 {
	if total == 0 {
		return 0
	}
	return min(1, float64(used)/float64(total))
}

// Adapted from sector: view/format.go

// formatLoadPct formats a CPU percentage with one decimal under 10 ("3.2", "47").
func formatLoadPct(p float64) string {
	if p < 0.05 {
		p = 0
	}
	if math.Round(p*10) < 100 {
		return strconv.FormatFloat(p, 'f', 1, 64)
	}
	return strconv.FormatFloat(p, 'f', 0, 64)
}

// formatBytePair formats used and total bytes in a shared unit: GB for memory
// and sub-TB disks, TB from 1024 GiB up, MB below 1 GiB.
func formatBytePair(used, total uint64) string {
	const (
		mb = 1 << 20
		gb = 1 << 30
		tb = 1 << 40
	)
	var div float64
	var u string
	switch {
	case total >= tb:
		div, u = tb, "TB"
	case total >= gb:
		div, u = gb, "GB"
	default:
		div, u = mb, "MB"
	}
	return formatNum3(float64(used)/div) + " / " + formatNum3(float64(total)/div) + " " + u
}

func formatCompactBytes(b uint64) string {
	const (
		mb = 1 << 20
		gb = 1 << 30
	)
	if b >= gb {
		return formatNum3(float64(b)/gb) + " GB"
	}
	mib := (b + mb/2) / mb
	return strconv.FormatUint(mib, 10) + " MB"
}

func formatNum3(v float64) string {
	if v < 99.95 {
		return strconv.FormatFloat(v, 'f', 1, 64)
	}
	return strconv.FormatFloat(v, 'f', 0, 64)
}
