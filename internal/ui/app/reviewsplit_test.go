package app

import (
	"context"
	"image"
	"slices"
	"strings"
	"testing"
	"time"

	"gioui.org/io/input"
	"gioui.org/io/key"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/gitstat"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/review"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// pairedFile is a file whose line 1 ("-b x") became line 2 ("+b y"), with
// an unchanged line either side.
func pairedFile() review.File {
	return review.File{Path: "a.go", Hash: "1", Lines: []review.Line{
		{Kind: ' ', Old: 1, New: 1, Text: "a"},
		{Kind: '-', Old: 2, Text: "b x"},
		{Kind: '+', New: 2, Text: "b y"},
		{Kind: ' ', Old: 3, New: 3, Text: "c"},
	}}
}

// TestReviewSplitRows: Split puts the added line on its deleted partner's
// row while the diff is wide enough, and falls back to Unified when it is
// not; the selection finds the added line on that row.
func TestReviewSplitRows(t *testing.T) {
	f := pairedFile()
	r := &reviewView{cur: -1, anchor: -1, scrollTo: -1, split: true, wide: true}
	r.selectFile([]review.File{f}, 0)
	rows := r.rowsOf(&f)
	if len(rows) != 4 || rows[2].Line != 1 || rows[2].Pair != 2 { // h, a, b|b, c
		t.Fatalf("split rows %+v", rows)
	}
	if lineRow(rows, 2) != 2 || lineRow(rows, 0) != 1 {
		t.Errorf("rows of lines 2 and 0: %d %d", lineRow(rows, 2), lineRow(rows, 0))
	}
	// Down walks a changed pair's deleted line, then its added line, then
	// the next row; Up walks it back.
	var walked []int
	r.cur, r.anchor = 0, 0
	for _, d := range []int{1, 1, 1, -1, -1, -1} {
		r.moveLine(rows, d, false)
		walked = append(walked, r.cur)
	}
	if !slices.Equal(walked, []int{1, 2, 3, 2, 1, 0}) {
		t.Errorf("from line 0, Down Down Down Up Up Up walked %v", walked)
	}
	r.wide = false
	if rows := r.rowsOf(&f); len(rows) != 5 || rows[3].Line != 2 || rows[3].Pair != 0 {
		t.Errorf("a narrow diff's rows %+v", rows)
	}
}

// TestReviewWords: a paired line's changed words are worked out once and
// then read with no allocation, and an unpaired line has none.
func TestReviewWords(t *testing.T) {
	f := pairedFile()
	r := &reviewView{cur: -1, anchor: -1, scrollTo: -1}
	r.selectFile([]review.File{f}, 0)
	r.rowsOf(&f)
	if got := r.wordsAt(&f, 2); !slices.Equal(got, []review.Span{{From: 2, To: 3}}) {
		t.Fatalf("words of the added line %v", got)
	}
	if got := r.wordsAt(&f, 1); !slices.Equal(got, []review.Span{{From: 2, To: 3}}) {
		t.Errorf("words of the deleted line %v", got)
	}
	if got := r.wordsAt(&f, 0); got != nil {
		t.Errorf("an unchanged line's words %v", got)
	}
	if n := testing.AllocsPerRun(100, func() { r.wordsAt(&f, 1); r.wordsAt(&f, 2) }); n != 0 {
		t.Errorf("%v allocations a frame once worked out", n)
	}
	g := f
	g.Hash = "2"
	r.rowsOf(&g)
	if r.words != nil {
		t.Error("the words outlived their file's change")
	}
}

// TestReviewLineExtras: an extra hangs its block under every line a row
// shows, in Unified and in Split, and the row grows by it.
func TestReviewLineExtras(t *testing.T) {
	u := &ui{th: theme.Dark()}
	f := pairedFile()
	var got []int
	u.review.extras = []lineExtra{func(gtx gl.Context, _ *review.File, i int) gl.Dimensions {
		got = append(got, i)
		if i == 0 {
			return gl.Dimensions{} // nothing under line 0
		}
		return gl.Dimensions{Size: image.Pt(gtx.Constraints.Max.X, 40)}
	}}
	var ops op.Ops
	gtx := gl.Context{Ops: &ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: gl.Exact(image.Pt(1200, 800))}
	m := u.lineMetrics(gtx, &f)
	row := func(split bool, r review.Row) int {
		got = nil
		g := gtx
		g.Constraints.Min.Y = 0
		if split {
			return u.reviewSplitRow(g, &f, r, m, nil, "/repo").Size.Y
		}
		return u.reviewRow(g, &f, r, m, nil, "/repo").Size.Y
	}
	under := m.h + 40 + 6 + 6 // the line, the block and the gap above it, the row's gap
	if h := row(false, review.Row{Kind: 'l', Line: 2}); h != under || !slices.Equal(got, []int{2}) {
		t.Errorf("unified row %d tall, want %d; extras for %v", h, under, got)
	}
	if h := row(false, review.Row{Kind: 'l', Line: 0}); h != m.h || !slices.Equal(got, []int{0}) {
		t.Errorf("a row with nothing under it %d tall, want %d; extras for %v", h, m.h, got)
	}
	if h := row(true, review.Row{Kind: 'l', Line: 1, Pair: 2}); h != under+40+6 || !slices.Equal(got, []int{1, 2}) {
		t.Errorf("split row %d tall, want %d; extras for %v", h, under+40+6, got)
	}
	if h := row(true, review.Row{Kind: 'l', Line: 3}); h != under || !slices.Equal(got, []int{3}) {
		t.Errorf("split unchanged row %d tall, want %d; extras for %v", h, under, got)
	}
}

// TestReviewCommitScope: Commit shows the newest commit of the branch, ]
// and [ step to an older and back to a newer one, past the ends does
// nothing, and marks there are kept apart from the branch's.
func TestReviewCommitScope(t *testing.T) {
	oldDiff, oldCommits, oldCommit := readDiff, readCommits, readCommit
	t.Cleanup(func() { readDiff, readCommits, readCommit = oldDiff, oldCommits, oldCommit })
	file := func(name string) []byte {
		return []byte("diff --git a/" + name + " b/" + name + "\n--- a/" + name + "\n+++ b/" + name + "\n@@ -1 +1 @@\n-p\n+q\n")
	}
	readDiff = func(context.Context, string, string) (gitstat.Patch, error) {
		return gitstat.Patch{Base: "refs/heads/main", Root: "/repo", Diff: file("branch.go")}, nil
	}
	readCommits = func(context.Context, string, string) ([]gitstat.CommitSummary, error) {
		return []gitstat.CommitSummary{{SHA: "c2", ShortSHA: "c2", Subject: "Second"}, {SHA: "c1", ShortSHA: "c1", Subject: "First"}}, nil
	}
	readCommit = func(_ context.Context, _, rev string) (gitstat.Patch, error) {
		return gitstat.Patch{Root: "/repo", Diff: file(rev + ".go")}, nil
	}
	b := newAgentBackend(model.StateWorking)
	u := &ui{b: b, th: theme.Dark(), panes: map[string]*paneUI{}, nav: nav{keys: conventional}}
	st := b.State()
	u.openReview(&st, "w", "")
	cleanupReview(t, &u.review)
	r := &u.review
	shows := func(want string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			files, _, _, _, loaded := r.snapshot()
			if loaded && len(files) == 1 && files[0].Path == want {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("shows %v, want %s", files, want)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	shows("branch.go")
	r.setCommit("")
	shows("c2.go")
	if _, c := r.commitState(); c != "c2" || r.markRoot("/repo") != "/repo\x00commit" {
		t.Errorf("commit %q, marks under %q", c, r.markRoot("/repo"))
	}
	if r.stepCommit(-1) {
		t.Error("stepped past the newest commit")
	}
	if !r.stepCommit(1) {
		t.Fatal("no step to the older commit")
	}
	shows("c1.go")
	if r.stepCommit(1) {
		t.Error("stepped past the oldest commit")
	}

	// The keys step too, and the header draws with the scope on.
	var rt input.Router
	var ops op.Ops
	frame := func() {
		ops.Reset()
		gtx := gl.Context{Ops: &ops, Source: rt.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: gl.Exact(image.Pt(1280, 800)), Now: time.Now()}
		u.nav.workspace = "w"
		u.layout(gtx)
		rt.Frame(&ops)
	}
	frame()
	rt.Queue(key.Event{Name: "[", State: key.Press})
	frame()
	shows("c2.go")

	r.setScope(false, false)
	shows("branch.go")
	if _, c := r.commitState(); c != "" || r.markRoot("/repo") != "/repo" {
		t.Errorf("Branch kept commit %q", c)
	}

	// Commit from Staging leaves Staging.
	r.setScope(false, true)
	r.setCommit("")
	shows("c2.go")
}

// TestReviewViewedFolds: a file marked reviewed folds its diff, Show the
// diff opens it, and a change to the file unmarks and unfolds it.
func TestReviewViewedFolds(t *testing.T) {
	u := &ui{th: theme.Dark()}
	u.watchViewed()
	r := &u.review
	r.cur, r.anchor, r.scrollTo = -1, -1, -1
	f := pairedFile()
	files := []review.File{f}
	r.selectFile(files, 0)
	if len(r.rowsOf(&f)) == 0 {
		t.Fatal("an unmarked file folded")
	}
	u.markReviewed("", files, &f, true)
	if !r.folded(&f) || len(r.rowsOf(&f)) != 0 {
		t.Fatal("a reviewed file shows its diff")
	}
	r.openFolded(&f)
	if r.folded(&f) || len(r.rowsOf(&f)) == 0 {
		t.Error("Show the diff left it folded")
	}
	u.markReviewed("", files, &f, false)
	u.markReviewed("", files, &f, true)
	if !r.folded(&f) {
		t.Error("marking it reviewed again after Show the diff left it open")
	}
	r.openViewed = nil
	r.rowsDirty = true
	g := f
	g.Hash = "2"
	if r.folded(&g) || len(r.rowsOf(&g)) == 0 {
		t.Error("a file changed since its mark stays folded")
	}
	if !strings.Contains(u.gui.Reviewed[""]["a.go"], "1") {
		t.Errorf("marks %v", u.gui.Reviewed)
	}
}

// TestReviewShownRunes: a line cut short by its ellipsis shows one rune
// fewer than fit, so the word tints stop where its text does.
func TestReviewShownRunes(t *testing.T) {
	for _, c := range []struct {
		text      string
		cols, out int
	}{{"abc", 10, 3}, {"abcdef", 6, 6}, {"abcdefgh", 6, 5}, {"ab", 0, 0}, {"äöü", 2, 1}} {
		if got := shownRunes(c.text, c.cols); got != c.out {
			t.Errorf("shownRunes(%q, %d) = %d, want %d", c.text, c.cols, got, c.out)
		}
	}
}

// TestReviewNarrowHeader: in a window too narrow for Split, the file's
// header has no Split button, and the scope buttons stop short of the
// header's buttons on the right.
func TestReviewNarrowHeader(t *testing.T) {
	oldDiff, oldCommits, oldCommit := readDiff, readCommits, readCommit
	t.Cleanup(func() { readDiff, readCommits, readCommit = oldDiff, oldCommits, oldCommit })
	diff := []byte("diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1 +1 @@\n-p\n+q\n")
	readDiff = func(context.Context, string, string) (gitstat.Patch, error) {
		return gitstat.Patch{Base: "refs/heads/main", Root: "/repo", Diff: diff}, nil
	}
	readCommits = func(context.Context, string, string) ([]gitstat.CommitSummary, error) {
		return []gitstat.CommitSummary{{SHA: "c2", ShortSHA: "c2", Subject: "Second"}, {SHA: "c1", ShortSHA: "c1", Subject: "First"}}, nil
	}
	readCommit = func(context.Context, string, string) (gitstat.Patch, error) {
		return gitstat.Patch{Root: "/repo", Diff: diff}, nil
	}
	b := newAgentBackend(model.StateWorking)
	u := &ui{b: b, th: theme.Dark(), panes: map[string]*paneUI{}, nav: nav{keys: conventional}}
	st := b.State()
	u.openReview(&st, "w", "")
	cleanupReview(t, &u.review)
	r := &u.review
	r.setCommit("c2") // the most scope buttons: Branch, Staging, Commit, ‹ and ›
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, c := r.commitState(); c == "c2" {
			if files, _, _, _, loaded := r.snapshot(); loaded && len(files) == 1 {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("the commit never loaded")
		}
		time.Sleep(5 * time.Millisecond)
	}
	split := func(width int) bool {
		var rt input.Router
		var ops op.Ops
		gtx := gl.Context{Ops: &ops, Source: rt.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: gl.Exact(image.Pt(width, 800)), Now: time.Now()}
		u.nav.workspace = "w"
		u.layout(gtx)
		files, _, _, _, _ := r.snapshot()
		return slices.ContainsFunc(r.fileButtons(&files[0], false, false, true), func(b fileButton) bool { return b.c == &r.splitBtn })
	}
	if !split(1600) || split(900) {
		t.Errorf("Split in the header: %v at 1600 wide, %v at 900", split(1600), split(900))
	}
	for _, width := range []int{900, 700, 560} {
		var all []image.Rectangle
		var rt input.Router
		var ops op.Ops
		for range 2 {
			ops.Reset()
			gtx := gl.Context{Ops: &ops, Source: rt.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
				Constraints: gl.Exact(image.Pt(width, 800)), Now: time.Now()}
			u.layout(gtx)
			rt.Frame(&ops)
		}
		for _, n := range rt.AppendSemantics(nil) {
			// The header's row: the buttons at 16, the scopes centered on them.
			if bd := n.Desc.Bounds; n.Desc.Gestures&input.ClickGesture != 0 && bd.Min.Y >= 14 && bd.Max.Y <= 46 {
				all = append(all, bd)
			}
		}
		for i, a := range all {
			for _, b := range all[i+1:] {
				if a.Overlaps(b) && !a.In(b) && !b.In(a) {
					t.Errorf("at %d wide, buttons %v and %v overlap", width, a, b)
				}
			}
		}
	}
}
