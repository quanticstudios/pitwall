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
	"github.com/quanticstudios/pitwall/internal/gitstat"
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
	// Two changed files end with b_test.go: the bare name is neither's.
	two := append(ciFiles(), review.File{Path: "cmd/b_test.go", Hash: "c", Lines: []review.Line{{Kind: '+', New: 9, Text: "x"}}})
	if p := ciPlace(anns[:1], two); len(p.hits) != 0 || !slices.Equal(p.out, []int{0}) {
		t.Errorf("a bare name two files end with: hits %v, outside %v", p.hits, p.out)
	}
	if p := ciPlace([]forge.Annotation{{File: "cmd/b_test.go", Line: 9}}, two); !slices.Equal(p.hits, []ciHit{{0, 2, 0}}) {
		t.Errorf("a full path among two: hits %v", p.hits)
	}
}

// TestCIWatch: the view reads annotations only while the tab's pull
// request has a failed check, off the UI goroutine, and shows them from
// the next frame. It reads once per head and set of failed checks, however
// long the view stays open; another failed check reads again and keeps the
// old ones until the read is in. A new head drops the old ones, a passing
// CI drops them, and a failed read shows nothing.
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
	pr := model.PR{Number: 7, Head: "abc", Checks: []model.Check{{Name: "test", State: model.CheckPass}, {Name: "lint", State: model.CheckPending}}}
	st := model.State{PRs: map[string]model.PR{"w": pr}}
	now := time.Now()
	if c.watch(&st, "w", "/repo", now, invalidate); len(reads) != 0 || c.set != nil {
		t.Fatalf("passing CI read %d times", len(reads))
	}
	pr.Checks[0].State = model.CheckFail
	st.PRs["w"] = pr
	c.watch(&st, "w", "/repo", now, invalidate)
	if <-reads != "/repo" {
		t.Fatal("no read of the failed CI")
	}
	<-drawn
	for range 5 {
		c.watch(&st, "w", "/repo", now, invalidate)
	}
	if c.set == nil || !slices.Equal(c.set.anns, anns) || c.set.pr != 7 || len(c.set.send) != 1 {
		t.Fatalf("after the read: %+v", c.set)
	}
	if len(reads) != 0 {
		t.Errorf("read %d more times for the same head and failed checks", len(reads))
	}

	pr.Checks[1].State = model.CheckFail
	st.PRs["w"] = pr
	shown := c.set
	anns = append(slices.Clip(anns), forge.Annotation{Check: "lint", File: "a.go", Line: 3, Level: "failure", Message: "vet"})
	if c.watch(&st, "w", "/repo", now, invalidate); c.set != shown {
		t.Errorf("another failed check dropped the shown annotations before its read")
	}
	<-reads
	<-drawn
	if c.watch(&st, "w", "/repo", now, invalidate); c.set == nil || len(c.set.anns) != 2 {
		t.Errorf("after another check failed: %+v", c.set)
	}

	pr.Head = "def"
	st.PRs["w"] = pr
	fail = errors.New("gh: not found")
	c.watch(&st, "w", "/repo", now, invalidate)
	if c.set != nil {
		t.Errorf("a new head kept the old head's annotations")
	}
	<-reads
	<-drawn
	if c.watch(&st, "w", "/repo", now, invalidate); c.set != nil {
		t.Errorf("a failed read shows %+v", c.set)
	}

	pr.Checks[0].State, pr.Checks[1].State = model.CheckPass, model.CheckPass
	st.PRs["w"] = pr
	if c.watch(&st, "w", "/repo", now, invalidate); c.set != nil {
		t.Errorf("passing CI keeps %+v", c.set)
	}
}

// TestCIWatchWhileReading: a new head while a read runs starts no second
// read and shows nothing of the old one; the new head's read starts once
// the old one is in.
func TestCIWatchWhileReading(t *testing.T) {
	var c reviewCI
	release := make(chan []forge.Annotation)
	reads := make(chan string, 8)
	c.cache.Fetch = func(context.Context, string) ([]forge.Annotation, error) {
		reads <- ""
		return <-release, nil
	}
	drawn := make(chan struct{}, 8)
	invalidate := func() { drawn <- struct{}{} }
	pr := model.PR{Number: 7, Head: "abc", Checks: []model.Check{{Name: "test", State: model.CheckFail}}}
	st := model.State{PRs: map[string]model.PR{"w": pr}}
	now := time.Now()
	c.watch(&st, "w", "/repo", now, invalidate)
	<-reads
	pr.Head = "def"
	st.PRs["w"] = pr
	for range 5 {
		c.watch(&st, "w", "/repo", now, invalidate)
	}
	if len(reads) != 0 {
		t.Fatalf("%d reads while one ran", len(reads))
	}
	release <- []forge.Annotation{{Check: "test", File: "old.go", Line: 1}}
	<-drawn
	c.watch(&st, "w", "/repo", now, invalidate)
	if c.set != nil {
		t.Errorf("the old head's read shows %+v", c.set)
	}
	<-reads
	release <- []forge.Annotation{{Check: "test", File: "new.go", Line: 1}}
	<-drawn
	if c.watch(&st, "w", "/repo", now, invalidate); c.set == nil || len(c.set.anns) != 1 || c.set.anns[0].File != "new.go" {
		t.Errorf("the new head's read shows %+v", c.set)
	}
}

// TestCIWatchRetry: a read that fails, as on a network error, is tried
// again forge.AnnotationTTL after it started, not before, and the cache
// does not answer the retry with the failure; a missing gh is not retried.
func TestCIWatchRetry(t *testing.T) {
	var c reviewCI
	reads := make(chan struct{}, 8)
	fail := errors.New("dial tcp: i/o timeout")
	anns := []forge.Annotation{{Check: "test", File: "a.go", Line: 2, Level: "failure", Message: "boom"}}
	c.cache.Fetch = func(context.Context, string) ([]forge.Annotation, error) {
		reads <- struct{}{}
		if fail != nil {
			return nil, fail
		}
		return anns, nil
	}
	drawn := make(chan struct{}, 8)
	invalidate := func() {
		select {
		case drawn <- struct{}{}:
		default:
		}
	}
	pr := model.PR{Number: 7, Head: "abc", Checks: []model.Check{{Name: "test", State: model.CheckFail}}}
	st := model.State{PRs: map[string]model.PR{"w": pr}}
	now := time.Now()
	c.watch(&st, "w", "/repo", now, invalidate)
	<-reads
	<-drawn
	if c.watch(&st, "w", "/repo", now.Add(forge.AnnotationTTL/2), invalidate); len(reads) != 0 || c.set != nil {
		t.Fatalf("within the TTL: %d reads, shows %+v", len(reads), c.set)
	}
	fail = nil
	c.watch(&st, "w", "/repo", now.Add(forge.AnnotationTTL), invalidate)
	<-reads
	<-drawn
	if c.watch(&st, "w", "/repo", now.Add(forge.AnnotationTTL+time.Second), invalidate); c.set == nil || len(c.set.anns) != 1 {
		t.Errorf("the retry shows %+v", c.set)
	}

	pr.Head, fail = "def", forge.ErrNoGH
	st.PRs["w"] = pr
	c.watch(&st, "w", "/repo", now, invalidate)
	<-reads
	<-drawn
	if c.watch(&st, "w", "/repo", now.Add(2*forge.AnnotationTTL), invalidate); len(reads) != 0 {
		t.Errorf("a missing gh was read again")
	}
}

// TestCIBannerPushHint: the banner says the lines are from the last push
// while the worktree's HEAD is not the pull request's head or it has
// uncommitted files, and not once they match.
func TestCIBannerPushHint(t *testing.T) {
	u := &ui{th: theme.Dark()}
	r := &u.review
	r.ws = "w"
	r.ci.set = &ciSet{pr: 7, anns: []forge.Annotation{{Check: "lint", File: "a.go", Line: 2, Level: "warning", Message: "unused"}}}
	r.ci.set.send = make([]widget.Clickable, 1)
	var ops op.Ops
	gtx := gl.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: gl.Exact(image.Pt(1200, 800))}
	st := model.State{PRs: map[string]model.PR{"w": {Number: 7, Head: "abc"}}}
	height := func(head string, dirty bool) int {
		r.localHead, r.dirty = head, dirty
		return u.reviewCIBanner(gtx, &st, ciFiles(), 0)
	}
	same := height("abc", false)
	if h := height("def", false); h <= same {
		t.Errorf("another HEAD: banner %d tall, %d at the PR's head", h, same)
	}
	if h := height("abc", true); h <= same {
		t.Errorf("uncommitted files: banner %d tall, %d clean", h, same)
	}
	if h := height("", false); h != same {
		t.Errorf("HEAD unknown and clean: banner %d tall, want %d", h, same)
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

// TestCINextOpensReviewed: Next into a file marked reviewed opens its
// folded diff and scrolls to the line.
func TestCINextOpensReviewed(t *testing.T) {
	files := ciFiles()
	r := &reviewView{cur: -1, anchor: -1, scrollTo: -1}
	r.viewed = func(f *review.File) bool { return f.Path == "a.go" }
	r.selectFile(files, 1)
	r.ci.set = &ciSet{anns: []forge.Annotation{{File: "a.go", Line: 2}}}
	r.ciNext(files)
	if r.sel != 0 || r.cur != 2 || r.scrollTo < 0 || r.folded(&files[0]) {
		t.Errorf("Next into a reviewed file: file %d line %d, scroll to %d, folded %v", r.sel, r.cur, r.scrollTo, r.folded(&files[0]))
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
	st.Workspaces[0].Lane.Local = true
	u.sendCI(&st, 7, anns, time.Now())
	if len(b.delivered) != 2 || !strings.Contains(b.delivered[1].Text, "Don't push") || strings.Contains(b.delivered[1].Text, "and push") {
		t.Errorf("a local-only worker got %+v", b.delivered[1:])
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
	// A read that comes back empty: no banner, and no callout from the
	// last read's places.
	r.ci.set = &ciSet{pr: 7}
	if h := u.reviewCIBanner(gtx, &st, files, 0); h != 0 {
		t.Errorf("banner %d tall after an empty read", h)
	}
	if h := u.ciCallout(gtx, &files[0], 2).Size.Y; h != 0 {
		t.Errorf("callout %d tall after an empty read", h)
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

// TestReviewReadsWorktree: the review's reader keeps the worktree's HEAD
// and whether it is dirty, which the banner's hint reads.
func TestReviewReadsWorktree(t *testing.T) {
	oldDiff, oldWT := readDiff, readWorktree
	t.Cleanup(func() { readDiff, readWorktree = oldDiff, oldWT })
	readDiff = func(context.Context, string, string) (gitstat.Patch, error) {
		return gitstat.Patch{Base: "refs/heads/main", Root: "/repo"}, nil
	}
	readWorktree = func(context.Context, string) (string, bool) { return "def", true }
	u := &ui{}
	u.review.show("w", t.TempDir(), "", false, func() {})
	cleanupReview(t, &u.review)
	deadline := time.Now().Add(5 * time.Second)
	for {
		u.review.mu.Lock()
		head, dirty := u.review.localHead, u.review.dirty
		u.review.mu.Unlock()
		if head == "def" && dirty {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("worktree read as %q, dirty %v", head, dirty)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
