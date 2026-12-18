package app

import (
	"cmp"
	"image"
	"slices"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// TestCopiedText checks the copy notice counts characters on one line and
// lines otherwise.
func TestCopiedText(t *testing.T) {
	for s, want := range map[string]string{
		"x":             "Copied 1 character",
		"héllo wörld":   "Copied 11 characters",
		"one\ntwo\nend": "Copied 3 lines",
		"a\n":           "Copied 2 lines",
	} {
		if got := copiedText(s); got != want {
			t.Errorf("copiedText(%q) = %q, want %q", s, got, want)
		}
	}
}

// TestDismissStateNotice checks a click on the notice's text leaves it up,
// and one on its close button hides it and tells the daemon.
func TestDismissStateNotice(t *testing.T) {
	const text = "Your saved tabs could not be read."
	b := NewFakeBackend()
	u := &ui{b: b, th: theme.Dark()}
	var r input.Router
	var ops op.Ops
	frame := func(notice string) {
		ops.Reset()
		gtx := gl.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: gl.Exact(image.Pt(800, 600)), Now: time.Now()}
		u.drawStateNotice(gtx, notice, 0)
		r.Frame(&ops)
	}
	click := func(at f32.Point) {
		frame(text)
		for _, k := range []pointer.Kind{pointer.Press, pointer.Release} {
			r.Queue(pointer.Event{Kind: k, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: at})
		}
		frame(text)
	}
	sent := func() bool { return slices.Contains(b.Sent(), any(proto.DismissNotice{Notice: text})) }
	// The 640dp box is centred 12dp down; its 16dp close button sits 14dp
	// in from the right, 10dp down.
	click(f32.Pt(200, 30))
	if u.dismissed != "" || sent() {
		t.Fatal("a click on the text dismissed the notice")
	}
	// 12dp right of the icon's centre: outside the 16dp icon, inside its
	// 28dp target.
	click(f32.Pt(80+640-14-8+12, 12+10+8))
	if u.dismissed != text || !sent() {
		t.Fatalf("close button: dismissed %q, sent %v", u.dismissed, b.Sent())
	}
	shown := func() bool {
		for _, n := range r.AppendSemantics(nil) {
			if strings.Contains(n.Desc.Label, text) {
				return true
			}
		}
		return false
	}
	frame(text)
	if shown() {
		t.Fatal("the dismissed notice stays visible before the daemon clears it")
	}
	frame("")
	frame(text)
	if !shown() {
		t.Fatal("an identical notice stays hidden after an empty frame")
	}
}

// TestRefusalAfterDismissedLimit checks a refusal shows in the notice box
// after the user closed the usage-limit notice, whose window has not reset.
func TestRefusalAfterDismissedLimit(t *testing.T) {
	const limit = "Claude 5-hour window at 91%, resets 16:40"
	b := NewFakeBackend()
	u := &ui{b: b, th: theme.Dark()}
	u.limits.notice = limit
	var r input.Router
	var ops op.Ops
	frame := func() {
		ops.Reset()
		gtx := gl.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: gl.Exact(image.Pt(800, 600)), Now: time.Now()}
		u.drawStateNotice(gtx, cmp.Or("", u.limits.shown(), u.sends.err), 0)
		r.Frame(&ops)
	}
	frame()
	for _, k := range []pointer.Kind{pointer.Press, pointer.Release} {
		r.Queue(pointer.Event{Kind: k, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(80+640-14-8, 12+10+8)})
	}
	frame()
	u.sendFailed("box is offline")
	frame()
	for _, n := range r.AppendSemantics(nil) {
		if strings.Contains(n.Desc.Label, "box is offline") {
			return
		}
	}
	t.Fatalf("the refusal is hidden: limit %q, dismissed %q", u.limits.shown(), u.dismissed)
}
