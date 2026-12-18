package app

import (
	"fmt"
	"image"
	"image/color"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"gioui.org/f32"
	"gioui.org/font"
	"gioui.org/io/event"
	"gioui.org/io/key"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/gitstat"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/review"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/panel"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// maxLineRunes is how much of a long line the view shapes; the rest is
// past the right edge anyway.
const maxLineRunes = 400

// drawReview draws the review view into the constraints (the pane area):
// a header, the changed files on the left, the selected file's diff on the
// right.
func (u *ui) drawReview(gtx gl.Context, st *model.State) {
	th, r := u.th, &u.review
	size := gtx.Constraints.Max
	defer clip.Rect{Max: size}.Push(gtx.Ops).Pop()
	paint.FillShape(gtx.Ops, th.Surface, clip.Rect{Max: size}.Op())
	event.Op(gtx.Ops, &r.tag)
	files, base, root, errText, loaded := r.snapshot()
	r.follow(files)
	if r.find.update(gtx, files) {
		r.focus = true // the keys back to the view
	}
	r.findJump(files)

	headH := u.reviewHeader(gtx, st, files, base, root)
	headH += u.reviewCIBanner(gtx, st, files, headH)
	paint.FillShape(gtx.Ops, th.Border, clip.Rect{Min: image.Pt(0, headH), Max: image.Pt(size.X, headH+1)}.Op())
	body := image.Rect(0, headH+1, size.X, size.Y)
	state, line := reviewBlank(errText, loaded, len(files), base)
	if turn, in, _ := r.turnState(); state == reviewEmpty && in {
		line = fmt.Sprintf("No changes since turn %d started.", turn.N)
	}
	if state == reviewEmpty && r.staged() {
		line = "No uncommitted changes."
	}
	if cs, _ := r.commitState(); state == reviewEmpty && r.commitScope {
		line = "No changes in this commit."
		if len(cs) == 0 {
			line = "No commits since " + gitstat.BranchName(base) + "."
		}
	}
	switch state {
	case reviewFailed:
		u.reviewMessage(gtx, body, th.Red, line)
		return
	case reviewReading, reviewEmpty:
		g := gtx
		g.Constraints = gl.Constraints{Max: image.Pt(body.Dx(), body.Dy())}
		defer op.Offset(image.Pt(0, body.Min.Y+gtx.Dp(theme.Space2XL)*2)).Push(gtx.Ops).Pop()
		if state == reviewReading {
			kit.Loading(g, th, line)
			return
		}
		kit.Empty(g, th, func(gtx gl.Context, size int, col color.NRGBA) gl.Dimensions {
			return sidebar.Icon(gtx, "check", size, col)
		}, line, nil)
		return
	}
	listW := min(gtx.Dp(300), size.X/3)
	paint.FillShape(gtx.Ops, th.Bg, clip.Rect{Min: body.Min, Max: image.Pt(listW, body.Max.Y)}.Op())
	paint.FillShape(gtx.Ops, th.Border, clip.Rect{Min: image.Pt(listW, body.Min.Y), Max: image.Pt(listW+1, body.Max.Y)}.Op())
	o := op.Offset(body.Min).Push(gtx.Ops)
	lg := gtx
	lg.Constraints = gl.Exact(image.Pt(listW, body.Dy()))
	u.reviewFiles(lg, files, r.markRoot(root))
	o.Pop()

	o = op.Offset(image.Pt(listW+1, body.Min.Y)).Push(gtx.Ops)
	dg := gtx
	dg.Constraints = gl.Exact(image.Pt(size.X-listW-1, body.Dy()))
	if f := r.file(files); f != nil {
		u.reviewDiff(dg, files, f, root)
	}
	o.Pop()
	// The find bar over the diff's rows, under the file's header.
	top := body.Min.Y + gtx.Dp(48) + 1
	o = op.Offset(image.Pt(listW+1, top)).Push(gtx.Ops)
	r.find.bar.Layout(gtx, th, image.Pt(size.X-listW-1, max(0, size.Y-top)), "Find in diff", r.find.count())
	o.Pop()
}

// What the review body shows instead of the files.
const (
	reviewFiles   = iota // the files, nothing instead
	reviewFailed         // the diff failed: the error in red
	reviewReading        // a loading line
	reviewEmpty          // no changes from the base
)

// reviewBlank is what the review body shows, and its line, for a diff
// that failed with errText, has loaded or not, and has files files
// against base.
func reviewBlank(errText string, loaded bool, files int, base string) (int, string) {
	switch {
	case errText != "" && files == 0:
		return reviewFailed, errText
	case !loaded:
		return reviewReading, "Reading the diff…"
	case files == 0:
		return reviewEmpty, "No changes from " + gitstat.BranchName(base) + "."
	}
	return reviewFiles, ""
}

func (u *ui) reviewMessage(gtx gl.Context, r image.Rectangle, c color.NRGBA, s string) {
	g := gtx
	g.Constraints = gl.Constraints{Max: image.Pt(r.Dx()-gtx.Dp(48), r.Dy())}
	defer op.Offset(r.Min.Add(image.Pt(gtx.Dp(24), gtx.Dp(24)))).Push(gtx.Ops).Pop()
	para(g, u.th, u.th.UIFont, u.th.Sp(theme.Large), c, s)
}

// reviewHeader draws the branch, its base and the totals on the left and
// the view's buttons on the right, with the status line under them, and
// returns its height.
func (u *ui) reviewHeader(gtx gl.Context, st *model.State, files []review.File, base, root string) int {
	th, r := u.th, &u.review
	w := gtx.Constraints.Max.X
	pad, rowH := gtx.Dp(16), gtx.Dp(28)
	ws := findWorkspace(st, r.ws)
	branch := ""
	if ws != nil {
		branch = ws.Branch
	}
	add, del := 0, 0
	for _, f := range files {
		add, del = add+f.Add, del+f.Del
	}
	turn, inTurn, failed := r.turnState()
	_, _, _, _, loaded := r.snapshot()

	// The buttons, right to left.
	x := w - pad
	place := func(wd gl.Widget) {
		m := op.Record(gtx.Ops)
		g := gtx
		g.Constraints.Min = image.Point{}
		d := wd(g)
		call := m.Stop()
		x -= d.Size.X
		o := op.Offset(image.Pt(x, pad)).Push(gtx.Ops)
		call.Add(gtx.Ops)
		o.Pop()
		x -= gtx.Dp(8)
	}
	pane := agentPane(st, ws)
	pending := len(r.pending(root))
	var sendOff, sendText string // why the send button is off, and its label
	switch {
	case pane == nil:
		sendOff, sendText = "no agent in this tab", "Send to agent"
	case pending == 0:
		sendOff, sendText = "no comments", "Send to "+agentName(pane)
	case pending == 1:
		sendText = "Send 1 comment to " + agentName(pane)
	default:
		sendText = fmt.Sprintf("Send %d comments to %s", pending, agentName(pane))
	}
	for r.send.Clicked(gtx) {
		if sendOff == "" {
			u.sendNotes(st, root, gtx.Now)
		}
	}
	place(func(gtx gl.Context) gl.Dimensions { return u.reviewButton(gtx, &r.send, sendText, sendOff == "", true) })
	prOff := "no tab"
	if ws != nil {
		_, prOff = sidebar.ReviewBlocked(st, *ws, ghInstalled())
	}
	for r.pr.Clicked(gtx) {
		if m := u.nav.review(st, r.ws, "create_pr"); m != nil {
			u.send(m)
		}
	}
	if _, has := st.PRs[r.ws]; !has { // else the PR chip opens it
		place(func(gtx gl.Context) gl.Dimensions {
			return u.reviewButton(gtx, &r.pr, "Create pull request", prOff == "", false)
		})
	}
	for r.pager.Clicked(gtx) {
		if m := u.nav.review(st, r.ws, "diff_pager"); m != nil {
			r.hide()
			u.send(m)
		}
	}
	place(func(gtx gl.Context) gl.Dimensions { return u.reviewButton(gtx, &r.pager, "Open in pager", true, false) })
	for r.opinion.Clicked(gtx) {
		u.secondOpinion(st, r.ws, "")
	}
	opinionOff := opinionBlocked(st, ws, "")
	place(func(gtx gl.Context) gl.Dimensions {
		return u.reviewButton(gtx, &r.opinion, "Second opinion", opinionOff == "", false)
	})
	// Undo puts the turn's files back; Redo, while nothing changed since,
	// brings them again. A commit since the turn started hides both.
	if inTurn && loaded && !turn.Moved {
		for r.undo.Clicked(gtx) {
			if !r.restoring() {
				r.undoFiles = len(files)
				u.modal.open(modalUndoTurn, r.ws)
			}
		}
		for r.redo.Clicked(gtx) {
			u.undoTurnFiles(true)
		}
		idle := !r.restoring()
		switch {
		case len(files) > 0:
			place(func(gtx gl.Context) gl.Dimensions { return u.reviewButton(gtx, &r.undo, "Undo turn", idle, false) })
		case turn.Redo != "":
			place(func(gtx gl.Context) gl.Dimensions { return u.reviewButton(gtx, &r.redo, "Redo turn", idle, false) })
		}
	}
	// The pull request's status goes here, left of the buttons.
	place(func(gtx gl.Context) gl.Dimensions { return u.reviewPRStatus(gtx, st) })

	// The title, the branch and the totals, cut short of the buttons.
	g := gtx
	g.Constraints.Max.X = max(0, x-pad)
	left := pad
	call, sz := textCall(g, th, semibold(th.UIFont), th.Sp(theme.Title), th.Fg, "Review")
	o := op.Offset(image.Pt(left, pad+(rowH-sz.Y)/2)).Push(gtx.Ops)
	call.Add(gtx.Ops)
	o.Pop()
	left += sz.X + gtx.Dp(12)
	// Branch, This turn when there is one, and Staging.
	for r.branchScope.Clicked(gtx) {
		r.setScope(false, false)
	}
	for r.thisTurn.Clicked(gtx) {
		r.setScope(true, false)
	}
	for r.staging.Clicked(gtx) {
		r.setScope(false, true)
	}
	for r.commitBtn.Clicked(gtx) {
		r.setCommit("")
	}
	for r.olderCommit.Clicked(gtx) {
		r.stepCommit(1)
	}
	for r.newerCommit.Clicked(gtx) {
		r.stepCommit(-1)
	}
	commits, inCommit := r.commitState()
	type scope struct {
		c     *widget.Clickable
		label string
		on    bool
	}
	commitOn := r.commitScope && !r.stageScope
	scopes := []scope{{&r.branchScope, "Branch", !r.stageScope && !commitOn && !(r.turnScope && turn.Rev != "")}}
	if turn.Rev != "" {
		scopes = append(scopes, scope{&r.thisTurn, "This turn", r.turnScope && !r.stageScope && !commitOn})
	}
	scopes = append(scopes, scope{&r.staging, "Staging", r.stageScope}, scope{&r.commitBtn, "Commit", commitOn})
	if at := slices.IndexFunc(commits, func(c gitstat.CommitSummary) bool { return c.SHA == inCommit }); commitOn && at >= 0 {
		// ‹ steps to a newer commit, › to an older one, as [ and ] do.
		scopes = append(scopes, scope{&r.newerCommit, "‹", at > 0}, scope{&r.olderCommit, "›", at+1 < len(commits)})
	}
	for _, b := range scopes {
		m := op.Record(gtx.Ops)
		gg := gtx
		gg.Constraints.Min = image.Point{}
		kind := map[bool]kit.Kind{true: kit.Primary, false: kit.Secondary}[b.on]
		if b.c == &r.newerCommit || b.c == &r.olderCommit {
			kind = kit.Ghost.When(b.on)
		}
		d := kit.Button(gg, th, b.c, kind, kit.Small, b.label)
		call := m.Stop()
		if left+d.Size.X > x-pad { // no room left of the buttons
			break
		}
		o := op.Offset(image.Pt(left, pad+(rowH-d.Size.Y)/2)).Push(gtx.Ops)
		call.Add(gtx.Ops)
		o.Pop()
		left += d.Size.X + gtx.Dp(4)
	}
	left += gtx.Dp(8)
	type part struct {
		c    color.NRGBA
		s    string
		base bool // the base button, s its label
	}
	parts := []part{{th.Muted, branch, false}}
	for r.baseBtn.Clicked(gtx) {
		if r.bases.open {
			r.bases.open, r.focus = false, true
		} else {
			u.openBases(st)
		}
	}
	b := gitstat.BranchName(base)
	if pick := r.picked(); pick != "" {
		b = refLabel(pick)
	}
	if b != "" && (b != branch || r.picked() != "") && !inTurn && !r.staged() {
		parts = append(parts, part{th.Muted, "into " + b, true})
	}
	if at := slices.IndexFunc(commits, func(c gitstat.CommitSummary) bool { return c.SHA == inCommit }); at >= 0 {
		c := commits[at]
		parts = append(parts, part{th.Fg, fmt.Sprintf("%s %s · %d of %d", c.ShortSHA, c.Subject, at+1, len(commits)), false})
	}
	if loaded {
		n := fmt.Sprintf("%d files", len(files))
		if len(files) == 1 {
			n = "1 file"
		}
		parts = append(parts, part{th.Green, fmt.Sprintf("+%d", add), false}, part{th.Red, fmt.Sprintf("−%d", del), false}, part{th.Muted, n, false})
	}
	for _, part := range parts {
		if part.s == "" || left >= x-pad {
			continue
		}
		g.Constraints.Max.X = max(0, x-pad-left)
		if part.base {
			m := op.Record(gtx.Ops)
			d := kit.ButtonHint(g, th, &r.baseBtn, kit.Ghost, kit.Small, part.s, "b")
			call := m.Stop()
			y := pad + (rowH-d.Size.Y)/2
			o := op.Offset(image.Pt(left-gtx.Dp(6), y)).Push(gtx.Ops)
			call.Add(gtx.Ops)
			o.Pop()
			r.bases.anchor = image.Rect(left-gtx.Dp(6), y, left-gtx.Dp(6)+d.Size.X, y+d.Size.Y)
			left += d.Size.X + gtx.Dp(4)
			continue
		}
		call, sz := textCall(g, th, th.UIFont, th.Sp(theme.Body), part.c, part.s)
		o := op.Offset(image.Pt(left, pad+(rowH-sz.Y)/2)).Push(gtx.Ops)
		call.Add(gtx.Ops)
		o.Pop()
		left += sz.X + gtx.Dp(10)
	}

	h := pad + rowH + gtx.Dp(8)
	status, col := r.status, th.Muted
	if _, _, _, errText, _ := r.snapshot(); errText != "" {
		status, col = errText, th.Red
	} else if failed != "" {
		status, col = failed, th.Red
	}
	if status == "" && inTurn && turn.Moved {
		status = "Undo is off: HEAD moved since the turn started, and undo never touches commits."
	}
	if status == "" && inCommit != "" {
		status = "[ newer commit · ] older commit · j/k file · n/p hunk · ↑/↓ line · c comments · Esc closes"
	}
	if status == "" && r.staged() {
		status = "s stages the hunk, u unstages it, Shift for the whole file · j/k file · n/p hunk · ↑/↓ line · Esc closes"
	}
	if status == "" {
		status = "j/k file · n/p hunk · ↑/↓ line, Shift for a range · c or a line number comments · b base · Esc closes"
	}
	g = gtx
	g.Constraints.Max.X = w - 2*pad
	call, sz = textCall(g, th, th.UIFont, th.Sp(theme.Small), col, status)
	o = op.Offset(image.Pt(pad, h)).Push(gtx.Ops)
	call.Add(gtx.Ops)
	o.Pop()
	return h + sz.Y + gtx.Dp(10)
}

// reviewPRStatus is the branch's pull request in the header, as the
// sidebar row shows it, with its state and review in words; a click opens
// it. Nothing without one.
func (u *ui) reviewPRStatus(gtx gl.Context, st *model.State) gl.Dimensions {
	th, r := u.th, &u.review
	pr, ok := st.PRs[r.ws]
	if !ok {
		return gl.Dimensions{}
	}
	for r.prChip.Clicked(gtx) {
		u.prAction(st, r.ws, "open_pr")
	}
	h := gtx.Dp(28) // the buttons' height
	text := strings.TrimPrefix(sidebar.PRSummary(pr), fmt.Sprintf("#%d ", pr.Number))
	return kit.Clickable(gtx, &r.prChip, func(gtx gl.Context) gl.Dimensions {
		m := op.Record(gtx.Ops)
		chip := sidebar.PRChip(gtx, th, pr, th.Surface)
		chipCall := m.Stop()
		call, sz := textCall(gtx, th, th.UIFont, th.Sp(theme.Small), th.Muted, text)
		o := op.Offset(image.Pt(0, (h-chip.Size.Y)/2)).Push(gtx.Ops)
		chipCall.Add(gtx.Ops)
		o.Pop()
		o = op.Offset(image.Pt(chip.Size.X+gtx.Dp(6), (h-sz.Y)/2)).Push(gtx.Ops)
		call.Add(gtx.Ops)
		o.Pop()
		size := image.Pt(chip.Size.X+gtx.Dp(6)+sz.X, h)
		return gl.Dimensions{Size: size}
	})
}

// reviewButton is a medium button, primary or secondary; an off one is
// half opacity and takes no clicks.
func (u *ui) reviewButton(gtx gl.Context, c *widget.Clickable, label string, on, primary bool) gl.Dimensions {
	k := kit.Secondary
	if primary {
		k = kit.Primary
	}
	return kit.Button(gtx, u.th, c, k.When(on), kit.Medium, label)
}

// statusColor is a file status's letter color.
func (u *ui) statusColor(s byte) color.NRGBA {
	switch s {
	case 'A', '?':
		return u.th.Green
	case 'D', 'U':
		return u.th.Red
	case 'R':
		return u.th.Blue
	}
	return u.th.Yellow
}

// reviewFiles is the file list: a reviewed checkbox, the status, the path
// and the counts of each file. In Staging the files sit under Unstaged and
// Staged headings, and the checkbox says staged and stages or unstages the
// file.
func (u *ui) reviewFiles(gtx gl.Context, files []review.File, root string) {
	th, r := u.th, &u.review
	if r.fileClick == nil {
		r.fileClick, r.checkClick = map[string]*widget.Clickable{}, map[string]*widget.Clickable{}
	}
	rowH := gtx.Dp(30)
	w := gtx.Constraints.Max.X
	stage := r.staged()
	items := stageItems(files, stage)
	gl.UniformInset(8).Layout(gtx, func(gtx gl.Context) gl.Dimensions {
		w = gtx.Constraints.Max.X
		return r.fileList.Layout(gtx, len(items), func(gtx gl.Context, item int) gl.Dimensions {
			i := items[item]
			if i < 0 {
				label, n := "Unstaged", stageCount(files, false)
				if i == stagedHeading {
					label, n = "Staged", stageCount(files, true)
				}
				sz := image.Pt(w, gtx.Dp(26))
				x := gtx.Dp(8)
				x += drawMid(gtx, th, image.Pt(x, sz.Y), medium(th.UIFont), th.Sp(theme.Small), th.Muted, label, w) + gtx.Dp(6)
				drawMid(gtx, th, image.Pt(x, sz.Y), th.UIFont, th.Sp(theme.Small), th.Muted, fmt.Sprint(n), w)
				return gl.Dimensions{Size: sz}
			}
			f := &files[i]
			c, chk := r.fileClick[f.Key()], r.checkClick[f.Key()]
			if c == nil {
				c, chk = new(widget.Clickable), new(widget.Clickable)
				r.fileClick[f.Key()], r.checkClick[f.Key()] = c, chk
			}
			done := u.reviewed(root, f)
			if stage {
				done = f.Staged
			}
			for chk.Clicked(gtx) {
				if stage {
					u.stageHunk(f, f.Staged, true)
					continue
				}
				u.markReviewed(root, files, f, !done)
				done = !done
			}
			for c.Clicked(gtx) {
				r.selectFile(files, i)
				r.focus = true
			}
			return kit.Clickable(gtx, c, func(gtx gl.Context) gl.Dimensions {
				sz := image.Pt(w, rowH)
				switch {
				case i == r.sel:
					paint.FillShape(gtx.Ops, theme.Mix(th.SurfaceElevated, th.Fg, 0.04), clip.UniformRRect(image.Rectangle{Max: sz}, gtx.Dp(6)).Op(gtx.Ops))
				case c.Hovered():
					paint.FillShape(gtx.Ops, th.SurfaceElevated, clip.UniformRRect(image.Rectangle{Max: sz}, gtx.Dp(6)).Op(gtx.Ops))
				}
				x := gtx.Dp(8)
				box := gtx.Dp(14)
				o := op.Offset(image.Pt(x, (rowH-box)/2)).Push(gtx.Ops)
				kit.Clickable(gtx, chk, func(gtx gl.Context) gl.Dimensions {
					drawCheck(gtx, th, box, done)
					return gl.Dimensions{Size: image.Pt(box, box)}
				})
				o.Pop()
				x += box + gtx.Dp(10)
				x += drawMid(gtx, th, image.Pt(x, rowH), medium(th.MonoFont), th.Sp(theme.Small), u.statusColor(f.Status), string(rune(f.Status)), w) + gtx.Dp(8)
				counts := ""
				if f.Binary {
					counts = "bin"
				}
				right := w - gtx.Dp(8)
				if !f.Binary {
					right -= drawRight(gtx, th, image.Pt(right, rowH), th.UIFont, th.Sp(theme.Small), th.Red, fmt.Sprintf("−%d", f.Del)) + gtx.Dp(6)
					right -= drawRight(gtx, th, image.Pt(right, rowH), th.UIFont, th.Sp(theme.Small), th.Green, fmt.Sprintf("+%d", f.Add))
				} else {
					right -= drawRight(gtx, th, image.Pt(right, rowH), th.UIFont, th.Sp(theme.Small), th.Muted, counts)
				}
				dir, name := path.Split(f.Path)
				fg := th.Fg
				if done && !stage { // a staged file is not done with
					fg = th.Muted
				}
				g := gtx
				g.Constraints.Max.X = max(0, right-gtx.Dp(8))
				x += drawMid(g, th, image.Pt(x, rowH), th.UIFont, th.Sp(theme.Body), fg, name, g.Constraints.Max.X)
				if dir != "" {
					drawMid(g, th, image.Pt(x+gtx.Dp(6), rowH), th.UIFont, th.Sp(theme.Small), th.Muted, strings.TrimSuffix(dir, "/"), g.Constraints.Max.X)
				}
				return gl.Dimensions{Size: sz}
			})
		})
	})
}

// The headings stageItems puts among the file indexes.
const (
	unstagedHeading = -1
	stagedHeading   = -2
)

// stageItems is the file list's rows: the file indexes, and in Staging a
// heading over the unstaged files and one over the staged ones, which
// stagedFiles puts last.
func stageItems(files []review.File, stage bool) []int {
	items := make([]int, 0, len(files)+2)
	for i, f := range files {
		if stage && i == 0 && !f.Staged {
			items = append(items, unstagedHeading)
		}
		if stage && f.Staged && (i == 0 || !files[i-1].Staged) {
			items = append(items, stagedHeading)
		}
		items = append(items, i)
	}
	return items
}

// stageCount is how many of files are staged, or with staged false not.
func stageCount(files []review.File, staged bool) int {
	n := 0
	for _, f := range files {
		if f.Staged == staged {
			n++
		}
	}
	return n
}

// drawMid draws s left-aligned at at.X, centered in a row at.Y tall, cut
// at maxX, and returns its width.
func drawMid(gtx gl.Context, th *theme.Theme, at image.Point, f font.Font, size unit.Sp, c color.NRGBA, s string, maxX int) int {
	g := gtx
	g.Constraints.Max.X = max(0, maxX-at.X)
	call, sz := textCall(g, th, f, size, c, s)
	defer op.Offset(image.Pt(at.X, (at.Y-sz.Y)/2)).Push(gtx.Ops).Pop()
	call.Add(gtx.Ops)
	return sz.X
}

// drawRight draws s right-aligned to at.X, centered in a row at.Y tall,
// and returns its width.
func drawRight(gtx gl.Context, th *theme.Theme, at image.Point, f font.Font, size unit.Sp, c color.NRGBA, s string) int {
	call, sz := textCall(gtx, th, f, size, c, s)
	defer op.Offset(image.Pt(at.X-sz.X, (at.Y-sz.Y)/2)).Push(gtx.Ops).Pop()
	call.Add(gtx.Ops)
	return sz.X
}

// drawCheck draws the reviewed checkbox, size px square.
func drawCheck(gtx gl.Context, th *theme.Theme, size int, on bool) {
	rect := image.Rect(0, 0, size, size)
	rad := gtx.Dp(3)
	if !on {
		paint.FillShape(gtx.Ops, theme.Mix(th.Surface, th.Fg, 0.25), clip.UniformRRect(rect, rad).Op(gtx.Ops))
		paint.FillShape(gtx.Ops, th.Bg, clip.UniformRRect(rect.Inset(1), rad-1).Op(gtx.Ops))
		return
	}
	paint.FillShape(gtx.Ops, th.Primary, clip.UniformRRect(rect, rad).Op(gtx.Ops))
	var p clip.Path
	p.Begin(gtx.Ops)
	s := float32(size) / 16
	p.MoveTo(f32.Pt(4*s, 8.5*s))
	p.LineTo(f32.Pt(7*s, 11.5*s))
	p.LineTo(f32.Pt(12*s, 5*s))
	paint.FillShape(gtx.Ops, th.OnPrimary, clip.Stroke{Path: p.End(), Width: 2 * s}.Op())
}

// statusWord names a file status for the diff's header.
func statusWord(f *review.File) string {
	switch f.Status {
	case 'A':
		return "Added"
	case 'D':
		return "Deleted"
	case 'R':
		return "Renamed from " + f.OldPath
	case '?':
		return "Untracked"
	case 'U':
		return "Unmerged"
	}
	return "Modified"
}

// fileButton is a button in a file's header.
type fileButton struct {
	c     *widget.Clickable
	label string
}

// fileButtons is f's header buttons, right to left: Discard changes but
// in This turn and Commit (undo stays This turn's way back), Mark
// reviewed, Stage file in Staging, and Split while the diff is wide
// enough for it.
func (r *reviewView) fileButtons(f *review.File, done, stage, past bool) []fileButton {
	var bs []fileButton
	if !stage && !past {
		bs = append(bs, fileButton{&r.discard, "Discard changes"})
	}
	bs = append(bs, fileButton{&r.mark, map[bool]string{false: "Mark reviewed", true: "Reviewed"}[done]})
	if stage {
		bs = append(bs, fileButton{&r.stageFile, map[bool]string{false: "Stage file", true: "Unstage file"}[f.Staged]})
	}
	if r.wide {
		bs = append(bs, fileButton{&r.splitBtn, map[bool]string{false: "Split", true: "Unified"}[r.split]})
	}
	return bs
}

// reviewDiff draws the selected file: its header with Mark reviewed and
// Discard changes, or in Staging Stage file or Unstage file, then its
// rows, laid out only as far as they show.
func (u *ui) reviewDiff(gtx gl.Context, files []review.File, f *review.File, root string) {
	th, r := u.th, &u.review
	w := gtx.Constraints.Max.X
	pad := gtx.Dp(16)
	headH := gtx.Dp(48)

	mark := r.markRoot(root)
	done := u.reviewed(mark, f)
	for r.mark.Clicked(gtx) {
		u.markReviewed(mark, files, f, !done)
		done = !done
		gtx.Execute(op.InvalidateCmd{}) // the file list drew before this click
	}
	_, inTurn, _ := r.turnState()
	_, inCommit := r.commitState()
	stage := r.staged()
	r.wide = w >= gtx.Dp(splitMinWidth)
	for r.splitBtn.Clicked(gtx) {
		r.split = !r.split
	}
	for r.discard.Clicked(gtx) {
		r.askDiscard(f)
		u.modal.open(modalDiscard, r.ws)
	}
	for r.stageFile.Clicked(gtx) {
		u.stageHunk(f, f.Staged, true)
	}
	paint.FillShape(gtx.Ops, th.SurfaceSecondary, clip.Rect{Max: image.Pt(w, headH)}.Op())
	paint.FillShape(gtx.Ops, th.Border, clip.Rect{Min: image.Pt(0, headH), Max: image.Pt(w, headH+1)}.Op())
	x := w - pad
	for _, b := range r.fileButtons(f, done, stage, inTurn || inCommit != "") {
		m := op.Record(gtx.Ops)
		d := u.reviewButton(gtx, b.c, b.label, true, false)
		call := m.Stop()
		x -= d.Size.X
		o := op.Offset(image.Pt(x, (headH-d.Size.Y)/2)).Push(gtx.Ops)
		call.Add(gtx.Ops)
		o.Pop()
		x -= gtx.Dp(8)
	}
	g := gtx
	g.Constraints.Max.X = max(0, x-pad)
	nx := pad + drawMid(g, th, image.Pt(pad, headH), medium(th.MonoFont), th.Sp(theme.Body), th.Fg, f.Path, g.Constraints.Max.X)
	drawMid(g, th, image.Pt(nx+gtx.Dp(10), headH), th.UIFont, th.Sp(theme.Small), th.Muted, statusWord(f), g.Constraints.Max.X)

	top := headH + 1
	notes := notesAt(r.notes[root], f)
	if lost := notes[-1]; len(lost) > 0 {
		for _, n := range lost {
			o := op.Offset(image.Pt(pad, top+gtx.Dp(8))).Push(gtx.Ops)
			ng := gtx
			ng.Constraints = gl.Constraints{Max: image.Pt(w-2*pad, gtx.Constraints.Max.Y)}
			d := u.reviewNote(ng, root, n, true)
			o.Pop()
			top += d.Size.Y + gtx.Dp(8)
		}
		top += gtx.Dp(8)
	}
	body := image.Rect(0, top, w, gtx.Constraints.Max.Y)
	if r.folded(f) {
		u.reviewMessage(gtx, body, th.Muted, "Reviewed. The diff stays folded until the file changes again.")
		for r.showViewed.Clicked(gtx) {
			r.openFolded(f)
		}
		o := op.Offset(body.Min.Add(image.Pt(gtx.Dp(24), gtx.Dp(56)))).Push(gtx.Ops)
		u.reviewButton(gtx, &r.showViewed, "Show the diff", true, false)
		o.Pop()
		return
	}
	if f.Binary || r.huge(f) || f.Status == 'U' {
		msg := "Binary file, not shown."
		switch {
		case f.Status == 'U':
			msg = "A merge left this file in conflict. Resolve it in the file, then Stage file marks it resolved."
		case f.Status == '?' && f.Binary:
			msg = "Binary, or larger than 1 MiB: not shown."
		case !f.Binary:
			msg = fmt.Sprintf("%d changed lines.", f.Add+f.Del)
		}
		u.reviewMessage(gtx, body, th.Muted, msg)
		if !f.Binary && f.Status != 'U' {
			for r.showHuge.Clicked(gtx) {
				if r.shownHuge == nil {
					r.shownHuge = map[string]bool{}
				}
				r.shownHuge[f.Path], r.rowsDirty = true, true
			}
			o := op.Offset(body.Min.Add(image.Pt(gtx.Dp(24), gtx.Dp(56)))).Push(gtx.Ops)
			u.reviewButton(gtx, &r.showHuge, "Show the diff", true, false)
			o.Pop()
		}
		return
	}
	rows := r.rowsOf(f)
	if r.scrollTo >= 0 {
		p := &r.diffList.Position
		if r.scrollTo < p.First || r.scrollTo >= p.First+max(p.Count-1, 1) {
			p.First, p.Offset = max(0, r.scrollTo-4), 0
		}
		r.scrollTo = -1
	}
	u.reviewEditor(gtx, f, root)
	o := op.Offset(body.Min).Push(gtx.Ops)
	lg := gtx
	lg.Constraints = gl.Exact(body.Size())
	m := u.lineMetrics(lg, f)
	split := r.rowsSplit
	r.diffList.Layout(lg, len(rows), func(gtx gl.Context, i int) gl.Dimensions {
		if split && rows[i].Kind == 'l' {
			return u.reviewSplitRow(gtx, f, rows[i], m, notes, root)
		}
		return u.reviewRow(gtx, f, rows[i], m, notes, root)
	})
	o.Pop()
}

// lineMetrics is the diff's row height and its number columns' width.
type lineMetrics struct {
	h, num, mark int
	cw           int // a mono rune's width
}

func (u *ui) lineMetrics(gtx gl.Context, f *review.File) lineMetrics {
	last := 0
	if n := len(f.Lines); n > 0 {
		last = max(f.Lines[n-1].Old, f.Lines[n-1].New)
	}
	digits := max(len(fmt.Sprint(last)), 3)
	_, sz := textCall(gtx, u.th, u.th.MonoFont, u.monoSize(), u.th.Fg, strings.Repeat("0", digits))
	return lineMetrics{h: sz.Y + gtx.Dp(4), num: sz.X + gtx.Dp(16), mark: sz.X/digits + gtx.Dp(8), cw: sz.X / digits}
}

func (u *ui) monoSize() unit.Sp { return u.th.MonoSize * 0.9 }

// reviewRow draws one row of the diff, and under a line the comments on
// it and the comment field when it is open there.
func (u *ui) reviewRow(gtx gl.Context, f *review.File, row review.Row, m lineMetrics, notes map[int][]*note, root string) gl.Dimensions {
	th, r := u.th, &u.review
	w := gtx.Constraints.Max.X
	gutter := 2 * m.num
	switch row.Kind {
	case 'h':
		sz := image.Pt(w, m.h+gtx.Dp(6))
		stage := r.staged() && f.Status == 'M'
		if stage {
			sz.Y = max(sz.Y, gtx.Dp(30)) // room for the Small button
		}
		paint.FillShape(gtx.Ops, theme.Mix(th.Surface, th.Blue, 0.08), clip.Rect{Max: sz}.Op())
		drawMid(gtx, th, image.Pt(gutter+m.mark, sz.Y), th.MonoFont, u.monoSize(), th.Muted, row.Text, w)
		if stage {
			u.hunkButton(gtx, f, row.Line, sz)
		}
		return gl.Dimensions{Size: sz}
	case 'f':
		c := r.foldClick[row.Line]
		if c == nil {
			if r.foldClick == nil {
				r.foldClick = map[int]*widget.Clickable{}
			}
			c = new(widget.Clickable)
			r.foldClick[row.Line] = c
		}
		for c.Clicked(gtx) {
			r.openFold(f.Key(), row.Line)
		}
		return kit.Clickable(gtx, c, func(gtx gl.Context) gl.Dimensions {
			sz := image.Pt(w, m.h+gtx.Dp(6))
			bg := th.SurfaceSecondary
			if c.Hovered() {
				bg = th.SurfaceElevated
			}
			paint.FillShape(gtx.Ops, bg, clip.Rect{Max: sz}.Op())
			s := fmt.Sprintf("…  %d unchanged lines", row.N)
			if row.N == 1 {
				s = "…  1 unchanged line"
			}
			drawMid(gtx, th, image.Pt(gutter+m.mark, sz.Y), th.UIFont, th.Sp(theme.Small), th.Muted, s, w)
			return gl.Dimensions{Size: sz}
		})
	}
	i := row.Line
	gc, lc := r.lineClicks(gtx, i)
	h := m.h
	u.reviewLine(gtx, f, i, image.Rect(0, 0, w, h), m, sideBoth)
	clickArea(gtx, gc, image.Rect(0, 0, gutter, h))
	clickArea(gtx, lc, image.Rect(gutter, 0, w, h))
	y := u.underLines(gtx, f, []int{i}, gutter, h, notes, root)
	return gl.Dimensions{Size: image.Pt(w, y)}
}

// reviewSplitRow draws an 'l' row of the Split layout: the old file's
// line on the left, the new file's on the right, an unchanged line on
// both, and under it what hangs under its lines.
func (u *ui) reviewSplitRow(gtx gl.Context, f *review.File, row review.Row, m lineMetrics, notes map[int][]*note, root string) gl.Dimensions {
	th := u.th
	w, h := gtx.Constraints.Max.X, m.h
	half := w / 2
	left, right := row.Line, row.Line
	switch f.Lines[row.Line].Kind {
	case '-':
		right = -1
		if row.Pair > 0 {
			right = row.Pair
		}
	case '+':
		left = -1
	}
	lr, rr := image.Rect(0, 0, half, h), image.Rect(half+1, 0, w, h)
	paint.FillShape(gtx.Ops, th.Border, clip.Rect{Min: image.Pt(half, 0), Max: image.Pt(half+1, h)}.Op())
	for _, side := range []struct {
		i    int
		rect image.Rectangle
		side byte
	}{{left, lr, sideOld}, {right, rr, sideNew}} {
		if side.i < 0 {
			paint.FillShape(gtx.Ops, theme.Mix(th.Surface, th.Fg, 0.03), clip.Rect(side.rect).Op())
			continue
		}
		u.reviewLine(gtx, f, side.i, side.rect, m, side.side)
	}
	if left == right { // unchanged: the left gutter comments, the rest of the row selects
		gc, lc := u.review.lineClicks(gtx, left)
		clickArea(gtx, gc, image.Rect(0, 0, m.num, h))
		clickArea(gtx, lc, image.Rect(m.num, 0, w, h))
		y := u.underLines(gtx, f, []int{left}, m.num, h, notes, root)
		return gl.Dimensions{Size: image.Pt(w, y)}
	}
	lines := make([]int, 0, 2)
	for _, side := range []struct {
		i    int
		rect image.Rectangle
	}{{left, lr}, {right, rr}} {
		if side.i < 0 {
			continue
		}
		gc, lc := u.review.lineClicks(gtx, side.i)
		gutter := side.rect.Min.X + m.num
		clickArea(gtx, gc, image.Rect(side.rect.Min.X, 0, gutter, h))
		clickArea(gtx, lc, image.Rect(gutter, 0, side.rect.Max.X, h))
		lines = append(lines, side.i)
	}
	y := u.underLines(gtx, f, lines, m.num, h, notes, root)
	return gl.Dimensions{Size: image.Pt(w, y)}
}

// lineClicks is line i's gutter and line clickables, after taking their
// clicks: the gutter's selects the line and opens the comment field, the
// line's selects it; Shift extends the selection.
func (r *reviewView) lineClicks(gtx gl.Context, i int) (gc, lc *widget.Clickable) {
	gc, lc = r.gutterClick[i], r.lineClick[i]
	if gc == nil {
		if r.gutterClick == nil {
			r.gutterClick, r.lineClick = map[int]*widget.Clickable{}, map[int]*widget.Clickable{}
		}
		gc, lc = new(widget.Clickable), new(widget.Clickable)
		r.gutterClick[i], r.lineClick[i] = gc, lc
	}
	for {
		c, ok := gc.Update(gtx)
		if !ok {
			break
		}
		r.setLine(i, c.Modifiers.Contain(key.ModShift))
		r.startComment()
		r.focus = true
	}
	for {
		c, ok := lc.Update(gtx)
		if !ok {
			break
		}
		r.setLine(i, c.Modifiers.Contain(key.ModShift))
		r.editing, r.focus = false, true
	}
	return gc, lc
}

// clickArea lays c out over rect.
func clickArea(gtx gl.Context, c *widget.Clickable, rect image.Rectangle) {
	defer op.Offset(rect.Min).Push(gtx.Ops).Pop()
	g := gtx
	g.Constraints = gl.Exact(rect.Size())
	kit.Clickable(g, c, func(gtx gl.Context) gl.Dimensions { return gl.Dimensions{Size: rect.Size()} })
}

// The number columns reviewLine draws.
const (
	sideBoth = iota // Unified: the old and the new number
	sideOld         // Split's left half: the old number
	sideNew         // Split's right half: the new number
)

// reviewLine draws line i of f into rect: its tint, its number columns as
// side says, its mark, its changed words, find's matches and its text.
func (u *ui) reviewLine(gtx gl.Context, f *review.File, i int, rect image.Rectangle, m lineMetrics, side byte) {
	th, r := u.th, &u.review
	l := f.Lines[i]
	defer clip.Rect(rect).Push(gtx.Ops).Pop()
	defer op.Offset(rect.Min).Push(gtx.Ops).Pop()
	w, h := rect.Dx(), rect.Dy()
	gutter := m.num
	if side == sideBoth {
		gutter = 2 * m.num
	}
	bg, numBg, markC, word := th.Surface, th.Surface, th.Muted, th.Surface
	switch l.Kind {
	case '+':
		bg, numBg, markC, word = theme.Mix(th.Surface, th.Green, 0.10), theme.Mix(th.Surface, th.Green, 0.16), th.Green, theme.Mix(th.Surface, th.Green, 0.30)
	case '-':
		bg, numBg, markC, word = theme.Mix(th.Surface, th.Red, 0.10), theme.Mix(th.Surface, th.Red, 0.16), th.Red, theme.Mix(th.Surface, th.Red, 0.30)
	}
	if lo, hi := r.span(); r.cur >= 0 && i >= lo && i <= hi {
		bg, numBg, word = theme.Mix(bg, th.Primary, 0.16), theme.Mix(numBg, th.Primary, 0.3), theme.Mix(word, th.Primary, 0.16)
	}
	paint.FillShape(gtx.Ops, bg, clip.Rect{Max: image.Pt(w, h)}.Op())
	paint.FillShape(gtx.Ops, numBg, clip.Rect{Max: image.Pt(gutter, h)}.Op())
	num := func(n, right int) {
		if n > 0 {
			drawRight(gtx, th, image.Pt(right, h), th.MonoFont, u.monoSize(), th.Muted, fmt.Sprint(n))
		}
	}
	switch side {
	case sideBoth:
		num(l.Old, m.num-gtx.Dp(8))
		num(l.New, 2*m.num-gtx.Dp(8))
	case sideOld:
		num(l.Old, m.num-gtx.Dp(8))
	default:
		num(l.New, m.num-gtx.Dp(8))
	}
	if l.Kind != ' ' {
		drawMid(gtx, th, image.Pt(gutter+gtx.Dp(6), h), th.MonoFont, u.monoSize(), markC, string(rune(l.Kind)), w)
	}
	x := gutter + m.mark
	text := reviewText(l)
	if utf8.RuneCountInString(text) > maxLineRunes {
		text = string([]rune(text)[:maxLineRunes])
	}
	shown := shownRunes(text, (w-x)/max(1, m.cw))
	for _, s := range r.wordsAt(f, i) {
		if s.From >= shown {
			break
		}
		paint.FillShape(gtx.Ops, word, clip.UniformRRect(image.Rect(x+s.From*m.cw, gtx.Dp(1), x+min(s.To, shown)*m.cw, h-gtx.Dp(1)), gtx.Dp(2)).Op(gtx.Ops))
	}
	if rf := &r.find; len(rf.q) > 0 {
		panel.Mark(gtx, th, text, rf.q, rf.current(r.sel, i), x, gtx.Dp(1), m.cw, h-2*gtx.Dp(1))
	}
	drawMid(gtx, th, image.Pt(x, h), th.MonoFont, u.monoSize(), th.Fg, text, w)
}

// shownRunes is how many of text's runes drawMid shows in cols monospace
// columns: all that fit, or one fewer when the rest give way to its
// ellipsis.
func shownRunes(text string, cols int) int {
	n := utf8.RuneCountInString(text)
	if n <= cols {
		return n
	}
	return max(0, cols-1)
}

// lineExtra draws a block under line i of f, as wide as gtx allows at
// most, and returns its size, zero for nothing. It is how a feature hangs
// something under a diff line, such as a CI annotation: append one to
// reviewView.extras. underLines calls each for every line a row shows, in
// Unified and in Split, after the line's comments and before the comment
// field.
type lineExtra func(gtx gl.Context, f *review.File, i int) gl.Dimensions

// underLines draws what hangs under a row showing lines, from x on and
// from y down: each line's comments, the extras, and the comment field
// when it is open there. It returns the row's height with them.
func (u *ui) underLines(gtx gl.Context, f *review.File, lines []int, x, y int, notes map[int][]*note, root string) int {
	r := &u.review
	h := y
	ng := gtx
	ng.Constraints = gl.Constraints{Max: image.Pt(max(0, min(gtx.Constraints.Max.X-x-gtx.Dp(24), gtx.Dp(720))), gtx.Constraints.Max.Y)}
	put := func(draw func(gtx gl.Context) gl.Dimensions) {
		o := op.Offset(image.Pt(x+gtx.Dp(12), y+gtx.Dp(6))).Push(gtx.Ops)
		d := draw(ng)
		o.Pop()
		if d.Size.Y > 0 {
			y += d.Size.Y + gtx.Dp(6)
		}
	}
	for _, i := range lines {
		for _, n := range notes[i] {
			put(func(gtx gl.Context) gl.Dimensions { return u.reviewNote(gtx, root, n, false) })
		}
		for _, extra := range r.extras {
			put(func(gtx gl.Context) gl.Dimensions { return extra(gtx, f, i) })
		}
		if r.editing && i == r.editTo {
			put(func(gtx gl.Context) gl.Dimensions { return u.reviewField(gtx, f) })
		}
	}
	if y > h {
		y += gtx.Dp(6)
	}
	return y
}

// hunkButton is Stage hunk, or Unstage hunk for a staged file, at the
// right of the header row of the hunk whose first line is first, sz big.
func (u *ui) hunkButton(gtx gl.Context, f *review.File, first int, sz image.Point) {
	r := &u.review
	c := r.hunkClick[first]
	if c == nil {
		if r.hunkClick == nil {
			r.hunkClick = map[int]*widget.Clickable{}
		}
		c = new(widget.Clickable)
		r.hunkClick[first] = c
	}
	for c.Clicked(gtx) {
		r.setLine(first, false)
		u.stageHunk(f, f.Staged, false)
	}
	label := "Stage hunk"
	if f.Staged {
		label = "Unstage hunk"
	}
	m := op.Record(gtx.Ops)
	g := gtx
	g.Constraints.Min = image.Point{}
	d := kit.Button(g, u.th, c, kit.Ghost.When(!r.restoring()), kit.Small, label)
	call := m.Stop()
	defer op.Offset(image.Pt(sz.X-d.Size.X-gtx.Dp(8), (sz.Y-d.Size.Y)/2)).Push(gtx.Ops).Pop()
	call.Add(gtx.Ops)
}

// reviewEditor handles the comment field's submit.
func (u *ui) reviewEditor(gtx gl.Context, f *review.File, root string) {
	r := &u.review
	for {
		ev, ok := r.edit.Update(gtx)
		if !ok {
			break
		}
		if _, ok := ev.(widget.SubmitEvent); ok && r.editing {
			r.addComment(f, root)
		}
	}
}

// reviewField is the comment field, with the lines it comments on.
func (u *ui) reviewField(gtx gl.Context, f *review.File) gl.Dimensions {
	th, r := u.th, &u.review
	ref := review.Comment{Path: f.Path, Lines: f.Lines[r.editFrom : r.editTo+1]}.Ref()
	return kit.Boxed(gtx, th.SurfaceElevated, theme.Mix(th.SurfaceElevated, th.Primary, 0.6), func(gtx gl.Context) gl.Dimensions {
		return gl.Flex{Axis: gl.Vertical}.Layout(gtx,
			gl.Rigid(func(gtx gl.Context) gl.Dimensions {
				return para(gtx, th, th.UIFont, th.Sp(theme.Small), th.Muted, "Comment on "+ref+" · Enter saves · Esc cancels")
			}),
			gl.Rigid(gl.Spacer{Height: 6}.Layout),
			gl.Rigid(func(gtx gl.Context) gl.Dimensions {
				gtx.Constraints.Min.X = gtx.Constraints.Max.X
				return r.edit.Layout(gtx, th.Shaper, th.UIFont, th.Sp(theme.Body), colorCall(gtx, th.Fg), colorCall(gtx, theme.Mix(th.SurfaceElevated, th.Primary, 0.35)))
			}),
		)
	})
}

// reviewNote draws one comment: where it is, whether it went to the
// agent, its text, and Delete while it is pending.
func (u *ui) reviewNote(gtx gl.Context, root string, n *note, lost bool) gl.Dimensions {
	th, r := u.th, &u.review
	for n.del.Clicked(gtx) {
		if n.state == notePending {
			ns := r.notes[root]
			for i := range ns {
				if ns[i] == n {
					r.notes[root] = append(ns[:i:i], ns[i+1:]...)
					break
				}
			}
		}
	}
	state, col := "Pending", th.Yellow
	switch n.state {
	case noteQueued:
		state, col = "Queued", th.Blue
	case noteSent:
		state, col = "Sent", th.Green
	}
	label := state
	if lost {
		label += " · " + n.Ref() + ", no longer in the diff"
	} else if len(n.Lines) > 1 {
		label += " · " + n.Ref()
	}
	fill := th.SurfaceElevated
	if n.state == noteSent {
		fill = th.SurfaceSecondary
	}
	return kit.Boxed(gtx, fill, theme.Mix(fill, th.Fg, 0.1), func(gtx gl.Context) gl.Dimensions {
		return gl.Flex{Axis: gl.Vertical}.Layout(gtx,
			gl.Rigid(func(gtx gl.Context) gl.Dimensions {
				gtx.Constraints.Min.X = gtx.Constraints.Max.X
				w := gtx.Constraints.Max.X
				call, sz := textCall(gtx, th, medium(th.UIFont), th.Sp(theme.Small), col, label)
				call.Add(gtx.Ops)
				if n.state == notePending {
					c := th.Muted
					if n.del.Hovered() {
						c = th.Red
					}
					dc, dsz := textCall(gtx, th, th.UIFont, th.Sp(theme.Small), c, "Delete")
					o := op.Offset(image.Pt(w-dsz.X, 0)).Push(gtx.Ops)
					kit.Clickable(gtx, &n.del, func(gtx gl.Context) gl.Dimensions {
						dc.Add(gtx.Ops)
						return gl.Dimensions{Size: dsz}
					})
					o.Pop()
				}
				return gl.Dimensions{Size: image.Pt(w, sz.Y)}
			}),
			gl.Rigid(gl.Spacer{Height: 4}.Layout),
			gl.Rigid(func(gtx gl.Context) gl.Dimensions {
				c := th.Fg
				if n.state == noteSent {
					c = th.Muted
				}
				return para(gtx, th, th.UIFont, th.Sp(theme.Body), c, n.Text)
			}),
		)
	})
}

// undoTurnBody is the dialog that confirms Undo turn.
func (u *ui) undoTurnBody(gtx gl.Context) gl.Dimensions {
	th, n := u.th, u.review.undoFiles
	files := fmt.Sprintf("%d files", n)
	if n == 1 {
		files = "1 file"
	}
	what := "Puts " + files + " back as they were when the turn started: files the turn added are deleted, " +
		"files it changed or deleted come back. Commits, the index and HEAD stay as they are. " +
		"Redo turn brings the turn's files back until you change one or the next turn starts."
	return gl.Flex{Axis: gl.Vertical}.Layout(gtx,
		gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			return para(gtx, th, semibold(th.UIFont), th.Sp(theme.Title), th.Fg, "Undo this turn?")
		}),
		gl.Rigid(gl.Spacer{Height: 12}.Layout),
		gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			return para(gtx, th, th.UIFont, th.Sp(theme.Large), th.Muted, what)
		}),
		gl.Rigid(gl.Spacer{Height: 24}.Layout),
		gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			return u.buttons(gtx, "Cancel", "Undo "+files, kit.Danger)
		}),
	)
}

// discardBody is the discard dialog for the review view's file.
func (u *ui) discardBody(gtx gl.Context) gl.Dimensions {
	th, f := u.th, &u.review.discarding
	base := refLabel(gitstat.BranchName(u.review.discardBase))
	what := "Puts it back as it is at the merge base with " + base + ", on disk and staged. " +
		"Commits on the branch stay, so the undo shows as an uncommitted change. Uncommitted edits to it are lost."
	switch f.Status {
	case '?':
		what = "Deletes the untracked file. It cannot be brought back."
	case 'R':
		what = "Puts " + f.OldPath + " back and removes " + f.Path + ", on disk and staged, as at the merge base with " + base +
			". Commits on the branch stay, so the undo shows as an uncommitted change. Uncommitted edits to it are lost."
	}
	return gl.Flex{Axis: gl.Vertical}.Layout(gtx,
		gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			return para(gtx, th, semibold(th.UIFont), th.Sp(theme.Title), th.Fg, "Discard changes to "+path.Base(f.Path)+"?")
		}),
		gl.Rigid(gl.Spacer{Height: 12}.Layout),
		gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			return para(gtx, th, th.MonoFont, th.Sp(theme.Small), th.Muted, f.Path)
		}),
		gl.Rigid(gl.Spacer{Height: 8}.Layout),
		gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			return para(gtx, th, th.UIFont, th.Sp(theme.Large), th.Muted, what)
		}),
		gl.Rigid(gl.Spacer{Height: 24}.Layout),
		gl.Rigid(func(gtx gl.Context) gl.Dimensions {
			return u.buttons(gtx, "Cancel", "Discard", kit.Danger)
		}),
	)
}
