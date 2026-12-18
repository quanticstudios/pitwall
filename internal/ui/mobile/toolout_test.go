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

// TestLongToolOutput: output past 40 rows on screen, real lines or wrapped
// ones, offers Show all, which shows the rest; short output does not, and
// every opened output offers Copy output.
func TestLongToolOutput(t *testing.T) {
	long := func(n, w int) string {
		var b strings.Builder
		for i := range n {
			fmt.Fprintf(&b, "ok  pkg/%d %s\n", i, strings.Repeat("x", w))
		}
		return strings.TrimSuffix(b.String(), "\n")
	}
	for _, tc := range []struct{ name, out, more string }{
		{"lines", long(100, 0), "Show all 102 lines"},
		{"wrapped", long(20, 440), "Show all"},
		{"short", long(3, 0), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, env := chatShotBase()
			for i := range c.data.Entries {
				if e := &c.data.Entries[i]; e.Seq == 5 {
					e.Done, e.Out = true, tc.out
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
			if !slices.Contains(got, "Copy output") {
				t.Fatalf("no Copy output in %q", got)
			}
			more := slices.ContainsFunc(got, func(l string) bool { return strings.HasPrefix(l, "Show all") })
			if tc.more == "" {
				if more {
					t.Fatalf("short output offers Show all: %q", got)
				}
				return
			}
			if !slices.Contains(got, tc.more) {
				t.Fatalf("want %q in %q", tc.more, got)
			}
			c.row(5).moreOut.Click()
			frame()
			if !c.row(5).allOut || slices.Contains(labels(&r), tc.more) {
				t.Fatal("Show all did not show the rest")
			}
		})
	}
}
