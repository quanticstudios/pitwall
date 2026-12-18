package app

import (
	"context"
	"errors"
	"image"
	"slices"
	"strings"
	"testing"
	"time"

	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/forge"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/review"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// ciFiles is a diff of two files: a.go, whose line 2 changed with line 1
// and 3 around it, and pkg/b_test.go, with one added line 9.
func ciFiles() []review.File {
	a := pairedFile()
	b := review.File{Path: "pkg/b_test.go", Hash: "b", Lines: []review.Line{{Kind: '+', New: 9, Text: "t.Fatal()"}}}
	return []review.File{a, b}
}

// TestCIPlace: an annotation hangs under the line of its file the diff
// shows at its line number, never a deleted one; a path the tool printed
// from a subfolder, such as Go's bare test file, matches by its end; the
// rest are outside the diff, in their order.
func TestCIPlace(t *testing.T) {
	anns := []forge.Annotation{
		{Check: "test", File: "b_test.go", Line: 9, Level: "failure", Message: "boom"},
		{Check: "lint", File: "a.go", Line: 2, Level: "warning", Message: "unused"},
		{Check: "lint", File: "a.go", Line: 40, Level: "failure", Message: "far away"},
		{Check: "lint", File: "c.go", Line: 1, Level: "failure", Message: "not changed"},
		{Check: "lint", File: "a.go", Line: 3, Level: "failure", Message: "on context"},
	}
	p := ciPlace(anns, ciFiles())
	want := []ciHit{{ann: 1, file: 0, line: 2}, {ann: 4, file: 0, line: 3}, {ann: 0, file: 1, line: 0}}
	if !slices.Equal(p.hits, want) {
		t.Errorf("hits %+v, want %+v", p.hits, want)
	}
	if !slices.Equal(p.out, []int{2, 3}) {
		t.Errorf("outside the diff %v, want [2 3]", p.out)
	}
	if got := p.at["a.go"][2]; !slices.Equal(got, []int{1}) {
		t.Errorf("under a.go's line 2 %v, want [1]", got)
	}
	if got := p.at["a.go"][1]; got != nil {
		t.Errorf("under a.go's deleted line %v, want none", got)
	}
	if p := ciPlace(anns, nil); len(p.hits) != 0 || len(p.out) != len(anns) {
		t.Errorf("no files: hits %v, outside %v", p.hits, p.out)
	}
}

// TestCIWatch: the view reads annotations only while the tab's pull
// request has a failed check, off the UI goroutine, and shows them from
// the next frame; a new head drops the old ones until its read is in, a
// passing CI drops them, and a failed read shows nothing.
func TestCIWatch(t *testing.T) {
	var c reviewCI
	reads := make(chan string, 8)
	fail := error(nil)
	anns := []forge.Annotation{{Check: "test", File: "a.go", Line: 2, Level: "failure", Message: "boom"}}
	c.cache.Fetch = func(_ context.Context, dir string) ([]forge.Annotation, error) {
		reads <- dir
		if fail != nil {
			return nil, fail
		}
		return anns, nil
	}
	drawn := make(chan struct{}, 8)
	invalidate := func() { drawn <- struct{}{} }
	pr := model.PR{Number: 7, Head: "abc", Checks: []model.Check{{Name: "test", State: model.CheckPass}}}
	st := model.State{PRs: map[string]model.PR{"w": pr}}
	now := time.Now()
	if c.watch(&st, "w", "/repo", now, invalidate); len(reads) != 0 || c.set != nil {
		t.Fatalf("passing CI read %d times", len(reads))
	}
	pr.Checks[0].State = model.CheckFail
	st.PRs["w"] = pr
	next := c.watch(&st, "w", "/repo", now, invalidate)
	if <-reads != "/repo" || !next.Equal(now.Add(forge.AnnotationTTL)) {
		t.Fatalf("next read at %v", next)
	}
	<-drawn
	c.watch(&st, "w", "/repo", now.Add(time.Second), invalidate)
	if c.set == nil || !slices.Equal(c.set.anns, anns) || c.set.pr != 7 || len(c.set.send) != 1 {
		t.Fatalf("after the read: %+v", c.set)
	}
	if len(reads) != 0 {
		t.Errorf("read again within %v", forge.AnnotationTTL)
	}

	pr.Head = "def"
	st.PRs["w"] = pr
	fail = errors.New("gh: not found")
	c.watch(&st, "w", "/repo", now.Add(2*time.Second), invalidate)
	if c.set != nil {
		t.Errorf("a new head kept the old head's annotations")
	}
	<-reads
	<-drawn
	if c.watch(&st, "w", "/repo", now.Add(3*time.Second), invalidate); c.set == nil || len(c.set.anns) != 0 {
		t.Errorf("a failed read shows %+v", c.set)
	}

	pr.Checks[0].State = model.CheckPass
	st.PRs["w"] = pr
	if next := c.watch(&st, "w", "/repo", now.Add(4*time.Second), invalidate); c.set != nil || !next.IsZero() {
		t.Errorf("passing CI keeps %+v, next read at %v", c.set, next)
	}
}

// TestCINext: Next goes to the first annotated line after the selected
// one, across files, selecting and scrolling to it, and wraps around.
func TestCINext(t *testing.T) {
	files := ciFiles()
	r := &reviewView{cur: -1, anchor: -1, scrollTo: -1}
	r.selectFile(files, 0)
	r.ci.set = &ciSet{anns: []forge.Annotation{
		{File: "b_test.go", Line: 9}, {File: "a.go", Line: 2},
	}}
	var went [][2]int
	for range 3 {
		r.ciNext(files)
		went = append(went, [2]int{r.sel, r.cur})
		if r.scrollTo < 0 {
			t.Errorf("no scroll to %v", went[len(went)-1])
		}
		r.scrollTo = -1
	}
	if want := [][2]int{{0, 2}, {1, 0}, {0, 2}}; !slices.Equal(went, want) {
		t.Errorf("Next went to %v, want %v", went, want)
	}
}

// TestSendCI: Send to agent queues the file:line fix note for the tab's
// agent, which the daemon gets once the agent is ready; with no agent the
// status line says so and nothing is queued.
func TestSendCI(t *testing.T) {
	b := newAgentBackend(model.StateCompleted)
	u := &ui{b: b}
	u.review.ws = "w"
	anns := []forge.Annotation{{Check: "test", File: "a.go", Line: 2, EndLine: 2, Level: "failure", Message: "boom"}}
	st := b.State()
	u.sendCI(&st, 7, anns, time.Now())
	if len(b.delivered) != 1 || b.delivered[0].Text != forge.AnnotationsPrompt(7, anns) || b.delivered[0].Pane != "p" {
		t.Fatalf("delivered %+v", b.delivered)
	}
	if !strings.Contains(b.delivered[0].Text, "a.go:2 (test, failure): boom") {
		t.Errorf("note %q", b.delivered[0].Text)
	}
	st.Panes = nil
	u.sendCI(&st, 7, anns, time.Now())
	if len(u.review.queue) != 0 || u.review.status != "The tab has no agent to send to" {
		t.Errorf("no agent: queue %d, status %q", len(u.review.queue), u.review.status)
	}
}

// TestCIDraw: a callout hangs under an annotated line only, one block per
// annotation, and the banner over the diff takes room only while there
// are annotations, more for those outside the diff.
func TestCIDraw(t *testing.T) {
	u := &ui{th: theme.Dark()}
	files := ciFiles()
	r := &u.review
	r.ws = "w"
	var ops op.Ops
	gtx := gl.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: gl.Exact(image.Pt(1200, 800))}
	st := model.State{PRs: map[string]model.PR{"w": {Number: 7}}}
	if h := u.reviewCIBanner(gtx, &st, files, 0); h != 0 {
		t.Errorf("banner %d tall with no annotations", h)
	}
	r.ci.set = &ciSet{pr: 7, anns: []forge.Annotation{
		{Check: "lint", File: "a.go", Line: 2, Level: "warning", Message: "unused"},
	}}
	r.ci.set.send = make([]widget.Clickable, 1)
	inDiff := u.reviewCIBanner(gtx, &st, files, 0)
	if inDiff == 0 {
		t.Fatal("no banner for an annotation in the diff")
	}
	one := u.ciCallout(gtx, &files[0], 2).Size.Y
	if one == 0 || u.ciCallout(gtx, &files[0], 0).Size.Y != 0 || u.ciCallout(gtx, &files[0], 1).Size.Y != 0 {
		t.Errorf("callouts: line 2 %d tall, lines 0 and 1 not empty", one)
	}
	r.ci.set = &ciSet{pr: 7, anns: append(r.ci.set.anns,
		forge.Annotation{Check: "test", File: "a.go", Line: 2, Level: "failure", Message: "boom"},
		forge.Annotation{Check: "test", File: "c.go", Line: 1, Level: "failure", Message: "elsewhere"})}
	r.ci.set.send = make([]widget.Clickable, 3)
	if h := u.reviewCIBanner(gtx, &st, files, 0); h <= inDiff {
		t.Errorf("banner %d tall with one outside the diff, %d without", h, inDiff)
	}
	if two := u.ciCallout(gtx, &files[0], 2).Size.Y; two <= one {
		t.Errorf("two callouts %d tall, one %d", two, one)
	}
}

// TestCIBannerClicks: a callout's Send to agent sends its one annotation
// and Send all sends every one, both taken by the banner's frame.
func TestCIBannerClicks(t *testing.T) {
	b := newAgentBackend(model.StateCompleted)
	u := &ui{b: b, th: theme.Dark()}
	u.review.ws = "w"
	st := b.State()
	anns := []forge.Annotation{
		{Check: "test", File: "a.go", Line: 2, EndLine: 2, Level: "failure", Message: "boom"},
		{Check: "test", File: "c.go", Line: 1, EndLine: 1, Level: "failure", Message: "elsewhere"},
	}
	u.review.ci.set = &ciSet{pr: 7, anns: anns, send: make([]widget.Clickable, 2)}
	var ops op.Ops
	gtx := gl.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: gl.Exact(image.Pt(1200, 800)), Now: time.Now()}
	u.review.ci.set.send[1].Click()
	u.reviewCIBanner(gtx, &st, ciFiles(), 0)
	u.review.ci.sendAll.Click()
	u.reviewCIBanner(gtx, &st, ciFiles(), 0)
	if len(b.delivered) != 2 || b.delivered[0].Text != forge.AnnotationsPrompt(7, anns[1:]) || b.delivered[1].Text != forge.AnnotationsPrompt(7, anns) {
		t.Errorf("delivered %+v", b.delivered)
	}
}
