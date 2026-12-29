package app

import (
	"cmp"
	"context"
	"errors"
	"image"
	"io/fs"
	"log"
	"path/filepath"
	"sync/atomic"

	gl "gioui.org/layout"
	"gioui.org/op"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/textfile"
	"github.com/quanticstudios/pitwall/internal/ui/mdview"
)

// fileLoad is a file link on its way into the reader.
type fileLoad struct {
	ws    string // the tab it was clicked in, or over
	id    string // the pane or tab whose machine has the file
	host  string // that machine, "" for this one
	place mdview.Place
	keep  bool            // from a link in the reader, which Back returns to
	r     image.Rectangle // where a notice shows
	// Once done:
	done atomic.Bool
	file mdview.File
	err  error
}

// openReader opens link, clicked in pane or given by a hint, over the panes
// when it names a file, and reports whether it does. The pane's own host
// has the file, not the shown tab's: a peeked pane may be on another. A
// notice at r says why a file did not open.
func (u *ui) openReader(st *model.State, pane, link string, r image.Rectangle) bool {
	p, ok := mdview.FileLink(link)
	if !ok {
		return false
	}
	ws, cwd := "", ""
	if pn := findPane(st, pane); pn != nil {
		ws, cwd = pn.WorkspaceID, pn.Cwd
	}
	if !u.filePopup(ws, cwd, p.Path) {
		u.openFile(pane, cwd, p, r, false)
	}
	return true
}

// filePopup opens path, read from dir, in tab ws' open_path popup, and
// reports whether there is one.
func (u *ui) filePopup(ws, dir, path string) bool {
	if len(u.cfg.OpenPath) == 0 || ws == "" || u.link().Level < proto.PopupPathLevel {
		return false
	}
	// The popup resolves relative names against dir on the daemon.
	if cmp.Or(u.hostOf(ws), Host) == "" && filepath.IsAbs(path) {
		path = filepath.Clean(path)
	}
	return u.send(proto.OpenPopup{WorkspaceID: ws, Cmd: u.cfg.OpenPath, Dir: dir, Path: path})
}

// openFile opens p, read from dir on the machine that owns id, in the
// reader. A file here is read off the window's goroutine first, as one
// that is not text opens in the desktop's app instead; takeFile does the
// rest. A newer link takes the place of one still on its way.
func (u *ui) openFile(id, dir string, p mdview.Place, r image.Rectangle, keep bool) {
	host := cmp.Or(u.hostOf(id), Host)
	p = p.From(dir, host == "")
	l := &fileLoad{ws: u.nav.workspace, id: id, host: host, place: p, keep: keep, r: r}
	u.fileLink = l
	var rooted bool
	if host != "" {
		rooted = mdview.RemoteRooted(p.Path)
	} else {
		rooted = filepath.IsAbs(p.Path)
	}
	if !rooted {
		l.err = errors.New("the tab's folder is unknown")
	}
	if !rooted || host != "" {
		l.done.Store(true)
		return
	}
	go func() {
		l.file, l.err = mdview.Load(p.Path, p.Source())
		l.done.Store(true)
		if u.invalidate != nil {
			u.invalidate()
		}
	}()
}

// readerFile opens a link in the reader's file to one the reader does not
// go to itself, with Back to where it was.
func (u *ui) readerFile(p mdview.Place) {
	u.openFile(u.readerID, "", p, image.Rectangle{}, true)
}

// takeFile shows the file openFile read, or says why there is none. One
// for a tab or a reader the user has left since is dropped.
func (u *ui) takeFile(gtx gl.Context) {
	l := u.fileLink
	if l == nil || !l.done.Load() {
		return
	}
	u.fileLink = nil
	if l.ws != u.nav.workspace || l.keep && !u.reader.On() {
		return
	}
	if l.r.Empty() {
		l.r = image.Rectangle{Max: gtx.Constraints.Max}
	}
	name := filepath.Base(l.place.Path)
	err := l.err
	reader, ok := u.b.(FileReader)
	if err == nil && l.host != "" && !ok {
		err = errors.New("it is on " + l.host + ", and this window cannot read files there")
	}
	if errors.Is(err, textfile.ErrBinary) || errors.Is(err, textfile.ErrTooLarge) || errors.Is(err, textfile.ErrDir) {
		if err = hintOpen(fileURL(l.place.Path)); err == nil {
			u.showNotice(gtx, "Opened "+name+" in its app", l.r)
			return
		}
	}
	if err != nil {
		log.Printf("open file: %v", err)
		var pe *fs.PathError
		if errors.As(err, &pe) {
			err = pe.Err // the notice has the name
		}
		u.showError(gtx, "Cannot open "+name+": "+err.Error(), l.r)
		return
	}
	if !l.keep {
		u.reader.Close() // before Fetch changes: it may be another machine's
	}
	u.reader.Host, u.reader.Fetch = l.host, nil
	if l.host == "" {
		u.reader.Show(l.file, l.place, l.keep)
	} else {
		u.reader.Fetch = func(ctx context.Context, path string) ([]byte, error) { return reader.ReadFile(ctx, l.id, path) }
		u.reader.OpenAt(l.place, l.keep)
	}
	u.readerWS, u.readerID = l.ws, l.id
	u.settings.Hide()
	u.review.hide()
	u.boardOn, u.mon.on = false, false
	u.nav.peek = ""
	gtx.Execute(op.InvalidateCmd{})
}

// layoutReader draws the reader, or the panes again once another tab is
// shown.
func (u *ui) layoutReader(gtx gl.Context, st *model.State) {
	if u.nav.workspace != u.readerWS {
		u.reader.Close()
		u.layoutUnderlying(gtx, st)
		return
	}
	u.reader.Layout(gtx, u.th)
	if !u.reader.On() {
		gtx.Execute(op.InvalidateCmd{}) // the panes, next frame
	}
}
