package theme

import (
	"image/color"
	"math"

	"gioui.org/unit"
)

// Tokens are the colors derived from a theme's palette, computed once in
// New so every surface draws hover, borders and quiet text the same way.
type Tokens struct {
	Hover, HoverElevated, Pressed color.NRGBA // a ghost control's fill under the pointer (on base and elevated surfaces) and held down
	BorderSubtle, BorderStrong    color.NRGBA // a card's ring, a floating surface's ring
	TextQuiet                     color.NRGBA // the quietest text that still reads at 4.5:1
	OnDanger                      color.NRGBA // text on a Red fill
	Scrim                         color.NRGBA // the backdrop under a dialog or overlay
	PaneVeil                      color.NRGBA // subtle veil over unfocused panes in a split
	SelectedBg                    color.NRGBA // a picked option's fill
	// Fleet and Crew state line fills derived from the theme palette.
	StateWorking, StatePROpen, StateNeedsYou, StateFailed, StateDone, StateMerged, StateIdle, StateStalled color.NRGBA
}

// Transparent is no color: a fill or ring left out.
var Transparent color.NRGBA

// ScrimAlpha is the one backdrop alpha every dialog and overlay uses.
const ScrimAlpha = 0xa6

// MinContrast is WCAG AA for body text.
const MinContrast = 4.5

// MinGraphicContrast is WCAG AA for graphical objects and state lines.
const MinGraphicContrast = 3.0

// Light reports whether c is a light color: dark text reads on it.
func Light(c color.NRGBA) bool { return luminance(c) >= 0.5 }

// IsLight reports whether the theme is a light one, by its background.
func (t *Theme) IsLight() bool { return Light(t.Bg) }

func (t *Theme) derive() {
	t.Hover = t.SurfaceElevated
	if t.IsLight() {
		// why: a light theme's floating surfaces are lighter than its
		// background, so a hover on the background darkens instead.
		t.Hover = Mix(t.Bg, t.Fg, 0.06)
	}
	t.HoverElevated = Mix(t.SurfaceElevated, t.Fg, 0.08)
	t.Pressed = Mix(t.SurfaceElevated, t.Fg, 0.12) // a step past HoverElevated, held down
	t.BorderSubtle = Mix(t.Surface, t.Fg, 0.07)
	t.BorderStrong = Mix(t.Sidebar, t.Fg, 0.14)
	t.TextQuiet = Readable(t.Fg, Mix(t.Sidebar, t.Muted, 0.7), t.Bg, t.Sidebar, t.Surface, t.SurfaceSecondary)
	t.OnDanger = color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}
	if Contrast(t.Bg, t.Red) > Contrast(t.OnDanger, t.Red) {
		t.OnDanger = t.Bg
	}
	t.Scrim = color.NRGBA{A: ScrimAlpha}
	line := func(c color.NRGBA) color.NRGBA { return readableAt(t.Fg, c, MinGraphicContrast, t.Bg) }
	// GitHub's colors, as the PR chips: an open pull request green, a merged one purple.
	t.StateMerged = line(t.Purple)
	if !t.IsLight() {
		t.PaneVeil = color.NRGBA{R: t.Bg.R, G: t.Bg.G, B: t.Bg.B, A: 0x6c}
		t.StateWorking = line(Mix(t.Bg, t.Blue, 0.55))
		t.StatePROpen = line(t.Green)
		t.StateNeedsYou = line(Mix(t.Bg, t.Yellow, 0.87))
		t.StateFailed = line(Mix(t.Bg, t.Red, 0.78))
		t.StateDone = line(Mix(t.Bg, t.Green, 0.55))
		t.StateIdle = line(Mix(t.Bg, t.Muted, 0.53))
		t.StateStalled = line(Mix(t.Bg, Mix(t.Yellow, t.Red, 0.50), 0.85))
	} else {
		// Gio blends in linear light, so a lower alpha softens light panes without washing them out.
		t.PaneVeil = color.NRGBA{R: t.SurfaceSecondary.R, G: t.SurfaceSecondary.G, B: t.SurfaceSecondary.B, A: 0x38}
		t.StateWorking = line(Mix(t.Bg, t.Blue, 0.78))
		t.StatePROpen = line(t.Green)
		t.StateNeedsYou = line(Mix(t.Bg, t.Yellow, 0.87))
		t.StateFailed = line(Mix(t.Bg, t.Red, 0.78))
		// Desaturate and lighten done toward bg and muted on light themes so it reads
		// as calm sage green distinct from the open PR's solid green while still meeting 3:1.
		t.StateDone = line(Mix(Mix(t.Bg, t.Green, 0.8), t.Muted, 0.2))
		t.StateIdle = line(Mix(t.Bg, t.Muted, 0.72))
		t.StateStalled = line(Mix(t.Bg, Mix(t.Yellow, t.Red, 0.50), 0.85))
	}
	t.SelectedBg = Mix(t.SurfaceSecondary, t.Primary, 0.15)
}

// Readable is c moved toward toward, in 5% steps, until it reaches
// MinContrast on every one of bgs; toward itself when no step does.
func Readable(toward, c color.NRGBA, bgs ...color.NRGBA) color.NRGBA {
	return readableAt(toward, c, MinContrast, bgs...)
}

func readableAt(toward, c color.NRGBA, floor float64, bgs ...color.NRGBA) color.NRGBA {
	for i := 0; i <= 20; i++ {
		m := Mix(c, toward, float32(i)/20)
		ok := true
		for _, bg := range bgs {
			ok = ok && Contrast(m, bg) >= floor
		}
		if ok {
			return m
		}
	}
	return toward
}

// Readable is c moved toward the theme's Fg until it reads on bg.
func (t *Theme) Readable(c, bg color.NRGBA) color.NRGBA { return Readable(t.Fg, c, bg) }

// Chip is a status chip's fill and text for accent c over base: the
// accent at 14% and the accent text, darkened or lightened to read.
func (t *Theme) Chip(c, base color.NRGBA) (bg, fg color.NRGBA) {
	bg = Mix(base, c, 0.14)
	return bg, t.Readable(c, bg)
}

// Contrast is the WCAG contrast ratio of two opaque colors, 1 to 21.
func Contrast(a, b color.NRGBA) float64 {
	la, lb := luminance(a), luminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

func luminance(c color.NRGBA) float64 {
	return 0.2126*linear[c.R] + 0.7152*linear[c.G] + 0.0722*linear[c.B]
}

// linear is each sRGB channel value in linear light, for luminance.
// Readable runs it per color per frame; math.Pow was most of its time.
var linear = func() (t [256]float64) {
	for v := range t {
		s := float64(v) / 255
		if s <= 0.04045 {
			t[v] = s / 12.92
		} else {
			t[v] = math.Pow((s+0.055)/1.055, 2.4)
		}
	}
	return t
}()

// Step is a step of the type scale, named by its size at the default 13px
// UI text.
type Step float32

// The type scale.
const (
	Caption Step = 11
	Small   Step = 12
	Body    Step = 13
	Large   Step = 14
	Title   Step = 16
)

// Sp is step s scaled by the configured UI text size.
func (t *Theme) Sp(s Step) unit.Sp { return t.TextSize * unit.Sp(float32(s)/13) }

// Dp is dp in px, grown or shrunk with font.ui_size from its default 13,
// for a row, chip or bar that holds text and must keep fitting it.
func (t *Theme) Dp(m unit.Metric, dp unit.Dp) int {
	return m.Sp(t.TextSize * unit.Sp(float32(dp)/13))
}

// The spacing scale.
const (
	Space2XS unit.Dp = 2
	SpaceXS  unit.Dp = 4
	SpaceS   unit.Dp = 8
	SpaceM   unit.Dp = 12
	SpaceL   unit.Dp = 16
	SpaceXL  unit.Dp = 24
	Space2XL unit.Dp = 32
)

// Corner radii: dialogs and overlays, popovers and menus, controls.
const (
	RadiusCard    unit.Dp = 12
	RadiusPopover unit.Dp = 8
	RadiusControl unit.Dp = 6
)

// ChipRows are an inline chip's box rows and its 1 em icon's top on a text
// line with baseline base, centred on the capitals' middle (0.35 em above
// the baseline), which the eye lines a chip up against; pad is the room
// above and below the em.
func ChipRows(base, em, pad int) (top, bottom, iconY int) {
	mid := base - em*35/100
	return mid - em/2 - pad, mid + em - em/2 + pad, mid - em/2
}
