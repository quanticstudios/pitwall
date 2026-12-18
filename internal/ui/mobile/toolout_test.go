//go:build !android

package mobile

import (
	"fmt"
	"image"
	"slices"
	"strings"
	"testing"

	"gioui.org/io/input"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
)

// TestLongToolOutput: output past 40 lines offers Show all, which shows
// the rest, and every opened output offers Copy output.
func TestLongToolOutput(t *testing.T) {
	c, env := chatShotBase()
	for i := range c.data.Entries {
		if e := &c.data.Entries[i]; e.Seq == 5 {
			var b strings.Builder
			for n := range 100 {
				fmt.Fprintf(&b, "ok  pkg/%d\n", n)
			}
			e.Done, e.Out = true, strings.TrimSuffix(b.String(), "\n")
		}
	}
	c.row(5).open = true
	var r input.Router
	var ops op.Ops
	frame := func() {
		for range 2 {
			ops.Reset()
			gtx := layout.Context{Ops: &ops, Source: r.Source(), Now: env.Now, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(360, 780))}
			c.layout(gtx, Theme(), env)
			r.Frame(&ops)
		}
	}
	frame()
	got := labels(&r)
	if !slices.Contains(got, "Show all 102 lines") || !slices.Contains(got, "Copy output") {
		t.Fatalf("labels %q", got)
	}
	c.row(5).moreOut.Click()
	frame()
	if !c.row(5).allOut || slices.Contains(labels(&r), "Show all 102 lines") {
		t.Fatal("Show all did not show the rest")
	}
}
