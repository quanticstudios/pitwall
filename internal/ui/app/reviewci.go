package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"log"
	"slices"
	"strings"
	"sync"
	"time"

	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/forge"
	"github.com/quanticstudios/pitwall/internal/gitstat"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/review"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// ciHit is an annotation, anns[ann], shown under files[file].Lines[line].
type ciHit struct{ ann, file, line int }

// ciPlaces is where a pull request's CI annotations show in a diff.
type ciPlaces struct {
	hits []ciHit                  // by file, then line
	out  []int                    // the annotations on no line the diff shows
	at   map[string]map[int][]int // File.Key, then line index, to annotations
}

// ciPlace hangs each of anns under the line of files it is about: a line
// the new side shows at its line number, in a file of its path. A tool
// that ran in a subfolder prints a shorter path, so a path matches the end
// of a file's too, when it is the only file it ends.
func ciPlace(anns []forge.Annotation, files []review.File) ciPlaces {
	p := ciPlaces{at: map[string]map[int][]int{}}
	for k, a := range anns {
		hit := false
		of := ciFilesOf(a.File, files)
		for _, fi := range of {
			f := &files[fi]
			for li, l := range f.Lines {
				if l.Kind == '-' || l.New != a.Line {
					continue
				}
				hit = true
				p.hits = append(p.hits, ciHit{k, fi, li})
				if p.at[f.Key()] == nil {
					p.at[f.Key()] = map[int][]int{}
				}
				p.at[f.Key()][li] = append(p.at[f.Key()][li], k)
			}
		}
		if !hit {
			p.out = append(p.out, k)
		}
	}
	slices.SortStableFunc(p.hits, func(x, y ciHit) int { return cmp.Or(x.file-y.file, x.line-y.line) })
	return p
}

// ciFilesOf is the files of path: those of exactly that path, else the
// one file whose path ends with it, else none. why: Go prints a test
// file's bare name, which several packages' files can end with.
func ciFilesOf(path string, files []review.File) []int {
	var exact, ends []int
	for i := range files {
		switch {
		case files[i].Path == path:
			exact = append(exact, i)
		case strings.HasSuffix(files[i].Path, "/"+path):
			ends = append(ends, i)
		}
	}
	if len(exact) > 0 || len(ends) > 1 {
		return exact
	}
	return ends
}

// readWorktree is dir's HEAD, "" when git cannot tell, and whether it has
// uncommitted or untracked files; tests replace it.
var readWorktree = func(ctx context.Context, dir string) (string, bool) {
	head, _ := gitstat.Head(ctx, dir)
	files, err := gitstat.Status(ctx, dir)
	return head, err == nil && len(files) > 0
}

// ciPushHint is the banner's line while the worktree is not the pull
// request's head: CI numbered the lines of the head it ran on.
const ciPushHint = "Lines are from the last push; edits since can shift them."

// ciWait bounds one read of a pull request's annotations: gh asks GitHub
// once per failed job, and its log after.
const ciWait = 3 * time.Minute

// reviewCI is the CI annotations of the review's tab's pull request, read
// off the UI goroutine while its CI fails.
type reviewCI struct {
	cache forge.AnnotationCache

	mu      sync.Mutex
	got     *ciSet // the last read's
	reading bool

	// The UI goroutine's own: the folder and head of what shows, the key
	// read for last and when, and what the view shows.
	head, asked string
	at          time.Time
	set         *ciSet

	places    ciPlaces
	placedFor []review.File // the files places are of
	placedSet *ciSet        // and the read

	next, sendAll widget.Clickable
	sendTo        string // the callouts' button: Send to and the agent, as the banner found it
}

// ciSet is one read's annotations of pull request pr, and the Send to
// agent button of each. failed says the read failed in a way a later one
// may not, such as the network's.
type ciSet struct {
	key    string
	pr     int
	anns   []forge.Annotation
	send   []widget.Clickable
	failed bool
}

// watch reads the annotations of tab ws's pull request, the branch at dir,
// while its CI fails, and invalidate asks for the frame that shows a read.
// It reads once per head and set of failed checks: the annotations are
// the failed jobs', which change with nothing else. A failed read is tried
// again forge.AnnotationTTL after it started, as of now; what shows stays
// meanwhile.
func (c *reviewCI) watch(st *model.State, ws, dir string, now time.Time, invalidate func()) {
	pr, ok := st.PRs[ws]
	if !ok || pr.CI() != model.CheckFail || dir == "" {
		c.head, c.asked, c.set = "", "", nil
		return
	}
	// version is the cache's head: a check failing later on the same head
	// must not get the earlier answer.
	version := pr.Head + "\x00" + strings.Join(pr.Failed(), "\x00")
	key := dir + "\x00" + version
	if head := dir + "\x00" + pr.Head; head != c.head {
		c.head, c.set = head, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.got != nil && c.got.key == key && !c.got.failed {
		c.set = c.got
	}
	retry := c.got != nil && c.got.key == key && c.got.failed && now.Sub(c.at) >= forge.AnnotationTTL
	if c.reading || c.asked == key && !retry {
		return // a read's end asks for a frame, which reads the key then
	}
	c.reading, c.asked, c.at = true, key, now
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), ciWait)
		defer cancel()
		anns, err := c.cache.Get(ctx, dir, version)
		failed := err != nil && !errors.Is(err, forge.ErrNoGH)
		if failed {
			log.Printf("review: CI annotations of #%d: %v", pr.Number, err)
			time.AfterFunc(forge.AnnotationTTL, invalidate) // the frame that tries again
		}
		c.mu.Lock()
		c.reading = false
		c.got = &ciSet{key: key, pr: pr.Number, anns: anns, send: make([]widget.Clickable, len(anns)), failed: failed}
		c.mu.Unlock()
		invalidate()
	}()
}

// placed is where the annotations shown hang in files, worked out once
// per read and diff.
func (c *reviewCI) placed(files []review.File) ciPlaces {
	same := len(files) == len(c.placedFor) && (len(files) == 0 || &files[0] == &c.placedFor[0])
	if c.places.at == nil || !same || c.placedSet != c.set {
		var anns []forge.Annotation
		if c.set != nil {
			anns = c.set.anns
		}
		c.places, c.placedFor, c.placedSet = ciPlace(anns, files), files, c.set
	}
	return c.places
}

// ciNext selects the first annotated line after the selected one, the
// first of all past the last.
func (r *reviewView) ciNext(files []review.File) {
	hits := r.ci.placed(files).hits
	if len(hits) == 0 {
		return
	}
	h := hits[0]
	for _, x := range hits {
		if x.file > r.sel || x.file == r.sel && x.line > r.cur {
			h = x
			break
		}
	}
	r.jumpTo(files, h.file, h.line)
	r.setLine(h.line, false)
}

// sendCI queues the note that asks tab's agent to fix anns, CI's on pull
// request pr, in the review's delivery, and delivers it now when the agent
// is ready.
func (u *ui) sendCI(st *model.State, pr int, anns []forge.Annotation, now time.Time) {
	r := &u.review
	ws := findWorkspace(st, r.ws)
	p := agentPane(st, ws)
	if p == nil {
		r.status = "The tab has no agent to send to"
		return
	}
	text := forge.AnnotationsPrompt(pr, anns)
	if ws.Lane.Local {
		text = forge.ForLocal(text)
	}
	r.enqueue(p.ID, text, nil)
	r.status = "Queued until " + agentName(p) + " waits for input"
	u.deliver(st, now)
}

// ciColor is the red of a failure, the amber of a warning or notice.
func ciColor(th *theme.Theme, level string) color.NRGBA {
	if level == "failure" {
		return th.Red
	}
	return th.Yellow
}

// ciShort is the first lines of a message a callout shows; Send to agent
// sends it whole.
func ciShort(msg string, lines int) string {
	parts := strings.SplitN(strings.TrimSpace(msg), "\n", lines+1)
	if len(parts) > lines {
		return strings.Join(parts[:lines], "\n") + "\n…"
	}
	return strings.Join(parts, "\n")
}

// ciSummary is the banner's count of n problems, in of them on the diff's
// lines.
func ciSummary(n, in int) string {
	problems := func(k int) string {
		if k == 1 {
			return "1 problem"
		}
		return fmt.Sprintf("%d problems", k)
	}
	switch {
	case in == n:
		return "CI: " + problems(n) + " on these lines"
	case in == 0:
		return "CI: " + problems(n) + " outside this diff"
	}
	return fmt.Sprintf("CI: %s on these lines, %d outside this diff", problems(in), n-in)
}

// ciListed is how many annotations outside the diff the banner lists.
const ciListed = 3

// reviewCIBanner draws, from y down across the view, the pull request's
// CI problems: their count, Next problem, Send all to the agent, and the
// first few outside the diff. It returns its height, zero with none. It
// takes the clicks of every callout's Send to agent too.
func (u *ui) reviewCIBanner(gtx gl.Context, st *model.State, files []review.File, y int) int {
	th, r := u.th, &u.review
	c := &r.ci
	set := c.set
	if set == nil || len(set.anns) == 0 {
		return 0
	}
	if _, commit := r.commitState(); commit != "" {
		files = nil // a commit's line numbers are not the head's
	}
	p := c.placed(files)
	for k := range set.send {
		for set.send[k].Clicked(gtx) {
			u.sendCI(st, set.pr, set.anns[k:k+1], gtx.Now)
		}
	}
	for c.sendAll.Clicked(gtx) {
		u.sendCI(st, set.pr, set.anns, gtx.Now)
	}
	for c.next.Clicked(gtx) {
		r.ciNext(files)
		r.focus = true
	}

	w := gtx.Constraints.Max.X
	pad, rowH := gtx.Dp(16), gtx.Dp(28)
	m := op.Record(gtx.Ops)
	x := w - pad
	place := func(btn *widget.Clickable, k kit.Kind, label string) {
		mm := op.Record(gtx.Ops)
		g := gtx
		g.Constraints.Min = image.Point{}
		d := kit.Button(g, th, btn, k, kit.Small, label)
		call := mm.Stop()
		x -= d.Size.X
		o := op.Offset(image.Pt(x, gtx.Dp(8)+(rowH-d.Size.Y)/2)).Push(gtx.Ops)
		call.Add(gtx.Ops)
		o.Pop()
		x -= gtx.Dp(8)
	}
	c.sendTo = "Send to agent"
	pane := agentPane(st, findWorkspace(st, r.ws))
	if pane != nil {
		c.sendTo = "Send to " + agentName(pane)
	}
	place(&c.sendAll, kit.Secondary.When(pane != nil), strings.Replace(c.sendTo, "Send", "Send all", 1))
	if len(p.hits) > 0 {
		place(&c.next, kit.Ghost, "Next problem")
	}
	at := image.Pt(pad, gtx.Dp(8)+rowH)
	drawMid(gtx, th, image.Pt(pad, gtx.Dp(8)*2+rowH), medium(th.UIFont), th.Sp(theme.Body), th.Red,
		ciSummary(len(set.anns), len(set.anns)-len(p.out)), x-gtx.Dp(8))
	at.Y += gtx.Dp(4)
	for n, k := range p.out {
		if n == ciListed {
			at.Y += drawText(gtx, th, at, th.UIFont, th.Sp(theme.Small), th.Muted,
				fmt.Sprintf("%d more outside this diff; Send all includes them", len(p.out)-n))
			break
		}
		a := set.anns[k]
		line := fmt.Sprintf("%s:%d · %s: %s", a.File, a.Line, a.Check, ciShort(a.Message, 1))
		g := gtx
		g.Constraints.Max.X = w - 2*pad
		at.Y += drawText(g, th, at, th.MonoFont, th.Sp(theme.Small), ciColor(th, a.Level), strings.ReplaceAll(line, "\n", " "))
	}
	r.mu.Lock()
	moved := r.dirty || r.localHead != "" && r.localHead != st.PRs[r.ws].Head
	r.mu.Unlock()
	if moved {
		at.Y += drawText(gtx, th, at, th.UIFont, th.Sp(theme.Small), th.Muted, ciPushHint)
	}
	call := m.Stop()
	h := at.Y + gtx.Dp(8)
	defer op.Offset(image.Pt(0, y)).Push(gtx.Ops).Pop()
	paint.FillShape(gtx.Ops, theme.Mix(th.Surface, th.Red, 0.08), clip.Rect{Max: image.Pt(w, h)}.Op())
	paint.FillShape(gtx.Ops, th.Border, clip.Rect{Max: image.Pt(w, 1)}.Op())
	call.Add(gtx.Ops)
	return h
}

// ciCallout is the review's lineExtra for CI: under line i of f, a block
// per annotation on it, with its check, its level, its message and Send
// to agent.
func (u *ui) ciCallout(gtx gl.Context, f *review.File, i int) gl.Dimensions {
	th, c := u.th, &u.review.ci
	if c.set == nil || c.placedSet != c.set { // places are another read's
		return gl.Dimensions{}
	}
	y := 0
	for n, k := range c.places.at[f.Key()][i] {
		a := c.set.anns[k]
		if n > 0 {
			y += gtx.Dp(6)
		}
		col := ciColor(th, a.Level)
		fill := theme.Mix(th.SurfaceElevated, col, 0.12)
		o := op.Offset(image.Pt(0, y)).Push(gtx.Ops)
		d := kit.Boxed(gtx, fill, theme.Mix(fill, col, 0.5), func(gtx gl.Context) gl.Dimensions {
			return gl.Flex{Axis: gl.Vertical}.Layout(gtx,
				gl.Rigid(func(gtx gl.Context) gl.Dimensions {
					w := gtx.Constraints.Max.X
					m := op.Record(gtx.Ops)
					g := gtx
					g.Constraints.Min = image.Point{}
					bd := kit.Button(g, th, &c.set.send[k], kit.Ghost, kit.Small, c.sendTo)
					bcall := m.Stop()
					g.Constraints.Max.X = max(0, w-bd.Size.X-gtx.Dp(8))
					call, sz := textCall(g, th, medium(th.UIFont), th.Sp(theme.Small), col, a.Check+" · "+a.Level)
					h := max(sz.Y, bd.Size.Y)
					oo := op.Offset(image.Pt(0, (h-sz.Y)/2)).Push(gtx.Ops)
					call.Add(gtx.Ops)
					oo.Pop()
					oo = op.Offset(image.Pt(w-bd.Size.X, (h-bd.Size.Y)/2)).Push(gtx.Ops)
					bcall.Add(gtx.Ops)
					oo.Pop()
					return gl.Dimensions{Size: image.Pt(w, h)}
				}),
				gl.Rigid(gl.Spacer{Height: 4}.Layout),
				gl.Rigid(func(gtx gl.Context) gl.Dimensions {
					return para(gtx, th, th.MonoFont, th.Sp(theme.Small), th.Fg, ciShort(a.Message, 8))
				}),
			)
		})
		o.Pop()
		y += d.Size.Y
	}
	if y == 0 {
		return gl.Dimensions{}
	}
	return gl.Dimensions{Size: image.Pt(gtx.Constraints.Max.X, y)}
}
