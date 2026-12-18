package app

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gioui.org/gpu/headless"
	"gioui.org/io/input"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/forge"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// TestReviewCIShot renders a headless PNG of the review view with CI
// annotations, two under a changed line and one outside the diff, into
// $PITWALL_CI_SHOTS; it skips when unset.
func TestReviewCIShot(t *testing.T) {
	dir := os.Getenv("PITWALL_CI_SHOTS")
	if dir == "" {
		t.Skip("PITWALL_CI_SHOTS is not set")
	}
	b := newAgentBackend(model.StateCompleted)
	b.st.PRs = map[string]model.PR{"w": {Number: 42, State: model.PROpen, Head: "abc",
		Checks: []model.Check{{Name: "test (ubuntu)", State: model.CheckFail}}}}
	u := &ui{b: b, th: theme.Dark()}
	st := b.State()
	r := &u.review
	r.on, r.ws, r.cur, r.anchor, r.scrollTo = true, "w", -1, -1, -1
	r.fileList.Axis, r.diffList.Axis = gl.Vertical, gl.Vertical
	r.loaded, r.root, r.base, r.files = true, "/repo", "refs/heads/main", ciFiles()
	r.extras = []lineExtra{u.ciCallout}
	r.localHead = "def" // not the PR's head: the push hint shows
	r.ci.set = &ciSet{pr: 42, anns: []forge.Annotation{
		{Check: "lint", File: "a.go", Line: 2, Level: "warning", Message: "ST1003: should not use underscores in Go names"},
		{Check: "test (ubuntu)", File: "a.go", Line: 2, Level: "failure", Message: "TestA: got \"b y\", want \"b x\""},
		{Check: "test (ubuntu)", File: "internal/c/c.go", Line: 31, Level: "failure", Message: "undefined: Frob"},
	}}
	r.ci.set.send = make([]widget.Clickable, 3)

	size := image.Pt(1200, 560)
	win, err := headless.NewWindow(size.X, size.Y)
	if err != nil {
		t.Skip("no headless GPU:", err)
	}
	defer win.Release()
	var rt input.Router
	var ops op.Ops
	for range 3 {
		ops.Reset()
		u.drawReview(gl.Context{Ops: &ops, Source: rt.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: gl.Exact(size), Now: time.Now()}, &st)
		rt.Frame(&ops)
	}
	if err := win.Frame(&ops); err != nil {
		t.Fatal(err)
	}
	out := image.NewRGBA(image.Rectangle{Max: size})
	if err := win.Screenshot(out); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, "review-ci.png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, out); err != nil {
		t.Fatal(err)
	}
}
