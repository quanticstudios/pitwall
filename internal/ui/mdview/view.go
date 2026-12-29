package mdview

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"gioui.org/font"
	"gioui.org/gesture"
	"gioui.org/io/clipboard"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/textfile"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// MaxDocBytes is the largest file the reader opens.
const MaxDocBytes = textfile.MaxBytes

// pollEvery is how often an open file is checked for changes.
const pollEvery = 500 * time.Millisecond

// maxLoads is how many images load at once. Each may hold MaxPixels
// decoded while it loads.
const maxLoads = 2

// maxHeld is how many bytes of decoded images the reader keeps. Images of
// files read before go first, least recently shown first; an image of
// the file shown that does not fit is not shown.
var maxHeld = 256 << 20

// loadImage loads an image for the reader; tests replace it.
var loadImage = LoadImage

// loadHint is how long a file takes to come before the reader says it is
// loading, so one that comes at once does not flash.
const loadHint = 150 * time.Millisecond

// View is the reader: one file over the panes, markdown as a page and any
// other text as its numbered lines, with Back through the files its links
// opened.
type View struct {
	// Invalidate asks for a frame. The file watcher and image loads call
	// it from their goroutines.
	Invalidate func()
	// OpenURL opens a link that is not a markdown file on this machine.
	OpenURL func(string)
	// Fetch, when set, reads the files the reader shows, and their images
	// that are not on the web, in place of this machine's disk: the phone
	// reads them from the computer. It runs off the window's goroutine.
	// Paths stay as the links wrote them, ~/ too, for Fetch to resolve,
	// and no file is watched for changes.
	Fetch func(ctx context.Context, path string) ([]byte, error)
	// OpenFile, when set, opens a link in the file to one the reader does
	// not go to itself: any but markdown, and markdown at a line. Without
	// it, on the phone, there is no source view to switch to either.
	OpenFile func(Place)
	// Host is the other machine Fetch reads from, for the header.
	Host string
	// Size is the text's size; zero is the type scale's Title step.
	Size unit.Sp
	// NoteSize is the size of Mermaid fallback notes and missing-image
	// chips; zero keeps the theme's Body step.
	NoteSize unit.Sp

	on      bool
	path    string
	history []entry
	forward []entry // the files Back left, the last one first to come back
	prev    entry   // where go2 left
	scroll  int     // pixels from the top
	anchor  string  // a heading to scroll to once laid out
	mark    Lines   // the lines a link named, marked in the source
	toMark  bool    // scroll to mark once laid out
	note    string  // why the last link did not open
	moved   bool    // a link or Back changed the file or the place mid-frame

	mu     sync.Mutex
	doc    []Block
	source bool    // the file shows as its numbered lines, src
	src    *source // nil while it is on its way
	gen    int     // counts loads and reloads
	stamp  stamp
	ctx    context.Context
	stop   context.CancelFunc
	imgs   map[string]*picture
	imgGen int
	held   int       // bytes of decoded images in imgs
	visit  int       // counts the files shown, for picture.used
	queue  []loadJob // images waiting for a loader
	loads  int       // loader goroutines running
	// The file is on its way since loadAt, or failed says why it did not
	// come.
	loading bool
	loadAt  time.Time
	failed  string

	// The UI goroutine's alone.
	d         Doc
	docGen    int // the gen d shows
	heights   []int
	measured  measure
	closeBtn  widget.Clickable
	backBtn   widget.Clickable
	fwdBtn    widget.Clickable
	copyBtn   widget.Clickable // the file's path to the clipboard
	editBtn   widget.Clickable // the file in the OS's app for it
	copiedAt  time.Time
	find      finder
	box       lightbox
	toc       outline
	tocBtn    widget.Clickable
	findBtn   widget.Clickable
	srcBtn    widget.Clickable // markdown's page to its source and back
	sv        srcView
	tag       int // takes the reader's keys and presses
	focus     bool
	scr       gesture.Scroll
	bar       int    // the scrollbar's strip
	grab      int    // where on the scrollbar's thumb the pointer took it
	scratch   op.Ops // measures block heights
	viewH     int
	foldPath  string    // the file v.d's folds were toggled in
	noteShown string    // the note noteAt is for
	noteAt    time.Time // when the header first showed noteShown
}

// noteFor is how long the header shows why a link did not open.
const noteFor = 5 * time.Second

type entry struct {
	path   string
	scroll int
	source bool
	mark   Lines
}

// File is a file read for the reader, off the window's goroutine.
type File struct {
	path  string
	doc   []Block
	src   *source // in place of doc, for its numbered lines
	stamp stamp
}

// Load reads the file at path on this machine: its numbered lines for
// source, else the page of a markdown file. Its errors are textfile's.
func Load(path string, source bool) (File, error) {
	b, fi, err := textfile.Read(path, MaxDocBytes)
	if err != nil {
		return File{}, err
	}
	f, err := parseFile(path, b, source)
	f.stamp = stamp{fi.ModTime(), fi.Size()}
	return f, err
}

func parseFile(path string, b []byte, source bool) (File, error) {
	if !source {
		return File{path: path, doc: Parse(b)}, nil
	}
	if textfile.Binary(b, false) {
		return File{}, textfile.ErrBinary
	}
	return File{path: path, src: newSource(path, string(b))}, nil
}

type stamp struct {
	mod  time.Time
	size int64
}

type measure struct {
	width, gen, imgGen, shape int
	th                        *theme.Theme
}

type picture struct {
	img   paint.ImageOp
	size  image.Point
	err   string
	done  bool
	url   bool
	bytes int // decoded, counted in View.held
	used  int // the View.visit it was last asked for in
}

type loadJob struct {
	ctx      context.Context
	fetch    func(context.Context, string) ([]byte, error) // View.Fetch when it was asked for
	w        Where
	svgWidth int
	p        *picture
}

// On reports whether the reader is open.
func (v *View) On() bool { return v.on }

// Path is the file the reader shows.
func (v *View) Path() string { return v.path }

// HasBack reports whether Back has a file to go back to.
func (v *View) HasBack() bool { return len(v.history) > 0 }

// HasForward reports whether Forward has a file Back left.
func (v *View) HasForward() bool { return len(v.forward) > 0 }

// Open shows the markdown file at path from its heading frag, or its
// top for "", with no history to go back through. With Fetch it opens at
// once and the file follows.
func (v *View) Open(path, frag string) error {
	if v.Fetch != nil {
		v.history, v.forward, v.note = nil, nil, ""
		v.on, v.focus = true, true
		v.fetch(entry{path: path}, frag)
		return nil
	}
	f, err := Load(path, false)
	if err != nil {
		return errors.New(plainErr(err))
	}
	v.history, v.forward, v.scroll, v.note, v.anchor = nil, nil, 0, "", frag
	v.load(f)
	v.on, v.focus = true, true
	return nil
}

// Show opens f at p. keep leaves the file shown now to go Back to.
func (v *View) Show(f File, p Place, keep bool) {
	if v.arrive(p, keep) {
		return
	}
	v.load(f)
	v.scroll, v.anchor, v.note, v.mark, v.toMark = 0, p.Frag, "", p.Lines, true
}

// OpenAt is Show for a file still to be read, through Fetch when it is
// set: the reader opens at once and the file, or why not, follows.
func (v *View) OpenAt(p Place, keep bool) {
	if !v.arrive(p, keep) {
		v.fetch(entry{path: p.Path, source: p.Source(), mark: p.Lines}, p.Frag)
		v.toMark = true
	}
}

// arrive turns the reader on for p, and reports whether p is in the file
// it already shows, now at p.
func (v *View) arrive(p Place, keep bool) bool {
	keep = keep && v.on
	if keep && v.goHere(p) {
		return true
	}
	if keep {
		v.history, v.forward = append(v.history, v.here()), nil
	} else {
		v.Close() // the images too: they may be another machine's
	}
	v.on, v.focus = true, true
	return false
}

// here is the file shown and where in it.
func (v *View) here() entry { return entry{v.path, v.scroll, v.source, v.mark} }

// goHere goes to p when the reader shows its file already, and reports
// whether it does.
func (v *View) goHere(p Place) bool {
	if p.Path != v.path || p.Source() != v.source {
		return false
	}
	v.anchor, v.mark, v.toMark, v.moved = p.Frag, p.Lines, true, true
	return true
}

// Close hides the reader and stops watching its file.
func (v *View) Close() {
	v.on, v.history, v.forward, v.note = false, nil, nil, ""
	v.find.on, v.toc.on, v.box.on = false, false, false
	v.mu.Lock()
	if v.stop != nil {
		v.stop()
	}
	v.doc, v.src, v.imgs, v.stop, v.queue, v.held = nil, nil, nil, nil, nil, 0
	v.mu.Unlock()
	v.sv.src = nil
}

// Back shows the file before this one, where it was scrolled to.
func (v *View) Back() {
	if len(v.history) == 0 {
		return
	}
	if v.go2(v.history[len(v.history)-1]) {
		v.forward = append(v.forward, v.prev)
		v.history = v.history[:len(v.history)-1]
	}
}

// Forward shows the file the last Back left, where it was scrolled to.
func (v *View) Forward() {
	if len(v.forward) == 0 {
		return
	}
	if v.go2(v.forward[len(v.forward)-1]) {
		v.history = append(v.history, v.prev)
		v.forward = v.forward[:len(v.forward)-1]
	}
}

// go2 shows h's file at its scroll, leaving the one shown before in prev;
// false, with a note, when it cannot be read.
func (v *View) go2(h entry) bool {
	v.prev, v.toMark = v.here(), false
	if v.Fetch != nil || h.source {
		v.fetch(h, "")
		return true
	}
	f, err := Load(h.path, false)
	if err != nil {
		v.note = "Cannot open " + filepath.Base(h.path) + ": " + plainErr(err)
		return false
	}
	v.load(f)
	v.scroll, v.mark, v.note = h.scroll, h.mark, ""
	return true
}

// navigate opens a markdown file a link in this one points to.
func (v *View) navigate(path, frag string) {
	if v.goHere(Place{Path: path, Frag: frag}) {
		return
	}
	if v.go2(entry{path: path}) {
		v.history, v.forward = append(v.history, v.prev), nil
		v.anchor = frag
	}
}

// load shows f, already read.
func (v *View) load(f File) {
	ctx := v.turn(f.path, f.src != nil)
	v.mu.Lock()
	v.doc, v.src, v.stamp = f.doc, f.src, f.stamp
	v.mu.Unlock()
	go v.watch(ctx, f.path)
}

// turn leaves the file shown for path, its content still to be set, and
// returns what is done once path is left in turn.
func (v *View) turn(path string, source bool) context.Context {
	ctx, stop := context.WithCancel(context.Background())
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.stop != nil {
		v.stop()
	}
	v.path, v.source, v.doc, v.src, v.ctx, v.stop = path, source, nil, nil, ctx, stop
	v.loading, v.failed = false, ""
	v.gen++
	v.visit++
	v.moved = true
	for k, p := range v.imgs {
		if !p.done || p.err != "" {
			delete(v.imgs, k) // its load was cancelled, or it gets another try
		}
	}
	v.queue = nil
	return ctx
}

// fetch shows h's file, read off the window's goroutine through Fetch or
// from this machine, at h's scroll or at the heading frag once it comes.
func (v *View) fetch(h entry, frag string) {
	ctx, path, read := v.turn(h.path, h.source), h.path, v.Fetch
	v.mu.Lock()
	v.loading, v.loadAt = true, time.Now()
	v.mu.Unlock()
	v.scroll, v.anchor, v.mark, v.note = h.scroll, frag, h.mark, ""
	go func() {
		var f File
		var err error
		if read == nil {
			f, err = Load(path, h.source)
		} else {
			var b []byte
			if b, err = read(ctx, path); err == nil {
				f, err = parseFile(path, b, h.source)
			}
		}
		v.mu.Lock()
		if ctx.Err() != nil { // closed, or another file shown
			v.mu.Unlock()
			return
		}
		v.loading = false
		if err != nil {
			v.failed = plainErr(err)
		} else {
			v.doc, v.src, v.stamp = f.doc, f.src, f.stamp
			v.gen++
			if read == nil {
				go v.watch(ctx, path)
			}
		}
		v.mu.Unlock()
		if v.Invalidate != nil {
			v.Invalidate()
		}
	}()
}

func (v *View) watch(ctx context.Context, path string) {
	t := time.NewTicker(pollEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		at := time.Now()
		if v.reload(ctx, path) && v.Invalidate != nil {
			v.Invalidate()
		}
		// why: a big log that grows all the time is not read all the time.
		t.Reset(max(pollEvery, 10*time.Since(at)))
	}
}

// reload reads path again when its time or size changed since the last
// read, keeping the scroll position. Local images are read again too,
// and remote ones that failed get another try.
// An editor that saves by renaming leaves no file for a moment; the next
// poll finds the new one.
func (v *View) reload(ctx context.Context, path string) bool {
	fi, err := os.Stat(path)
	if err != nil {
		return false
	}
	v.mu.Lock()
	same, source := v.stamp == stamp{fi.ModTime(), fi.Size()}, v.source
	v.mu.Unlock()
	if same {
		return false
	}
	f, err := Load(path, source)
	if err != nil {
		return false
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if ctx.Err() != nil || v.path != path {
		return false
	}
	v.doc, v.src, v.stamp = f.doc, f.src, f.stamp
	v.gen++
	v.visit++ // a remote image the file no longer shows can make room
	for k, p := range v.imgs {
		if !p.url || p.err != "" {
			v.held -= p.bytes
			delete(v.imgs, k)
		}
	}
	q := v.queue[:0]
	for _, j := range v.queue {
		if v.imgs[j.w.Path+j.w.URL] == j.p {
			q = append(q, j)
		}
	}
	v.queue = q
	return true
}

// picture is the image at w, loading it the first time.
func (v *View) picture(w Where, svgWidth int) *picture {
	key := w.Path + w.URL
	v.mu.Lock()
	defer v.mu.Unlock()
	if p := v.imgs[key]; p != nil {
		p.used = v.visit
		return p
	}
	if v.imgs == nil {
		v.imgs = map[string]*picture{}
	}
	p := &picture{url: w.URL != "", used: v.visit}
	v.imgs[key] = p
	v.queue = append(v.queue, loadJob{v.ctx, v.Fetch, w, svgWidth, p})
	if v.loads < maxLoads {
		v.loads++
		go v.loader()
	}
	return p
}

// loader loads the queued images, one at a time, until none is left.
func (v *View) loader() {
	for {
		v.mu.Lock()
		if len(v.queue) == 0 {
			v.loads--
			v.mu.Unlock()
			return
		}
		j := v.queue[0]
		v.queue = v.queue[1:]
		v.mu.Unlock()
		if j.ctx.Err() != nil {
			continue // another file is shown
		}
		img, err := j.load()
		v.mu.Lock()
		if v.imgs[j.w.Path+j.w.URL] != j.p { // Close, load or reload dropped it meanwhile
			v.mu.Unlock()
			continue
		}
		p := j.p
		if err != nil {
			p.err = plainErr(err)
		} else if n := img.Bounds().Dx() * img.Bounds().Dy() * 4; !v.hold(n) {
			p.err = fmt.Sprintf("the reader keeps at most %d MiB of images", maxHeld>>20)
		} else {
			p.img, p.size, p.bytes = paint.NewImageOp(img), img.Bounds().Size(), n
		}
		p.done = true
		v.imgGen++
		v.mu.Unlock()
		if v.Invalidate != nil {
			v.Invalidate()
		}
	}
}

// load loads j's image, a local one through fetch when set.
func (j loadJob) load() (image.Image, error) {
	if j.fetch == nil || j.w.URL != "" {
		return loadImage(j.ctx, j.w, j.svgWidth)
	}
	b, err := j.fetch(j.ctx, j.w.Path)
	if err != nil {
		return nil, err
	}
	return Decode(b, j.svgWidth)
}

// hold makes room for n more bytes of images, dropping images of files
// shown before, least recently shown first, and reports whether n fits.
// v.mu is held.
func (v *View) hold(n int) bool {
	for v.held+n > maxHeld {
		old, oldest := "", v.visit
		for k, p := range v.imgs {
			if p.bytes > 0 && p.used < oldest {
				old, oldest = k, p.used
			}
		}
		if old == "" {
			return false
		}
		v.held -= v.imgs[old].bytes
		delete(v.imgs, old)
	}
	v.held += n
	return true
}

// plainErr is err without the path an os error repeats.
func plainErr(err error) string {
	if pe, ok := err.(*os.PathError); ok {
		err = pe.Err
	}
	return err.Error()
}

// Keys runs the reader's keys. The app calls it before its own
// shortcuts, as the review view's.
func (v *View) Keys(gtx gl.Context) {
	if !v.on {
		return
	}
	// why: Gio gives key focus only to a tag with a FocusFilter.
	filters := []event.Filter{key.FocusFilter{Target: &v.tag}, key.Filter{Name: key.NameEscape}}
	// The text a drag selected has the focus, for its Ctrl+C; the
	// reader's keys still scroll, Shift+arrows still select. The
	// lightbox holds every key but Escape.
	var tags []event.Tag
	if !v.box.on {
		tags = append(tags, &v.tag)
		if v.d.focused != nil {
			tags = append(tags, v.d.focused)
			// why: "/" opens the bar from its text, which goes to the
			// focus; the reader takes it from the selection first.
			filters = append(filters, key.Filter{Focus: v.d.focused, Name: "/", Optional: key.ModShift})
		}
		filters = append(filters,
			key.Filter{Focus: &v.find.ed, Name: key.NameReturn, Optional: key.ModShift},
			key.Filter{Focus: &v.find.ed, Name: key.NameEnter, Optional: key.ModShift},
			key.Filter{Focus: &v.find.ed, Name: "F", Required: key.ModShortcut})
	}
	for _, tag := range tags {
		filters = append(filters,
			key.Filter{Focus: tag, Name: "F", Required: key.ModShortcut})
		for _, n := range []key.Name{"J", "K", key.NameUpArrow, key.NameDownArrow, key.NamePageUp, key.NamePageDown, key.NameHome, key.NameEnd} {
			filters = append(filters, key.Filter{Focus: tag, Name: n})
		}
		filters = append(filters,
			key.Filter{Focus: tag, Name: key.NameSpace, Optional: key.ModShift},
			key.Filter{Focus: tag, Name: "G", Optional: key.ModShift},
			key.Filter{Focus: tag, Name: key.NameDeleteBackward, Optional: key.ModShift})
	}
	if v.sv.src != nil && !v.box.on {
		filters = append(filters, srcKeys(&v.tag)...)
	}
	line := gtx.Dp(40)
	page := max(v.viewH-gtx.Dp(48), line)
	slash := false
	for {
		ev, ok := gtx.Event(filters...)
		if !ok {
			if slash {
				v.find.open(gtx)
			}
			return
		}
		if e, ok := ev.(key.EditEvent); ok && e.Text == "/" && !v.box.on {
			// why: opened from the key press, the bar would get this
			// text too, as Wayland and X11 send it after the key; opened
			// before the caret move that follows the text, the bar would
			// get that move, so it opens once the reader has both.
			slash = true
			continue
		}
		e, ok := ev.(key.Event)
		if !ok || e.State != key.Press {
			continue
		}
		if v.srcKey(gtx, e) {
			continue
		}
		switch e.Name {
		case key.NameEscape:
			if v.box.on {
				v.box.on = false
				continue
			}
			if v.toc.on {
				v.toc.on = false
				continue
			}
			if v.find.on {
				v.find.on = false
				gtx.Execute(key.FocusCmd{Tag: &v.tag})
				continue
			}
			v.Close()
			return
		case "F":
			v.find.open(gtx)
		case "/":
			gtx.Execute(key.FocusCmd{Tag: &v.tag})
		case key.NameReturn, key.NameEnter:
			v.find.step(e.Modifiers.Contain(key.ModShift))
		case "J", key.NameDownArrow:
			v.scroll += line
		case "K", key.NameUpArrow:
			v.scroll -= line
		case key.NamePageDown:
			v.scroll += page
		case key.NamePageUp:
			v.scroll -= page
		case key.NameSpace:
			if e.Modifiers.Contain(key.ModShift) {
				v.scroll -= page
			} else {
				v.scroll += page
			}
		case key.NameHome:
			v.scroll = 0
		case key.NameEnd:
			v.scroll = math.MaxInt32
		case "G":
			v.scroll = 0
			if e.Modifiers.Contain(key.ModShift) {
				v.scroll = math.MaxInt32
			}
		case key.NameDeleteBackward:
			if e.Modifiers.Contain(key.ModShift) {
				v.Forward()
			} else {
				v.Back()
			}
		}
	}
}

// Layout draws the reader over gtx's whole area.
func (v *View) Layout(gtx gl.Context, th *theme.Theme) {
	if !v.on {
		return
	}
	size := gtx.Constraints.Max
	paint.FillShape(gtx.Ops, th.Bg, clip.Rect{Max: size}.Op())
	hh := gtx.Dp(44)
	v.d.Select = true // a mouse: a drag selects, the wheel scrolls
	if v.d.zoom == nil {
		v.d.zoom = v.box.show // once: a method value allocates
	}
	v.body(gtx, th, image.Rect(0, hh+1, size.X, size.Y))
	v.header(gtx, th, image.Rect(0, 0, size.X, hh))
	if v.box.on {
		v.box.layout(gtx, th, &v.d, image.Rectangle{Max: size}, v.boxSource())
	}
	if !v.on {
		return // the close button
	}
	if v.moved {
		v.moved = false
		gtx.Execute(op.InvalidateCmd{}) // drawn with the old file this frame
	}
	if v.focus {
		v.focus = false
		// why: a click that opened the reader came after Keys polled
		// this frame, and Gio focuses only a tag polled for focus.
		for {
			if _, ok := gtx.Event(key.FocusFilter{Target: &v.tag}); !ok {
				break
			}
		}
		gtx.Execute(key.FocusCmd{Tag: &v.tag})
	}
}

func (v *View) header(gtx gl.Context, th *theme.Theme, r image.Rectangle) {
	for v.closeBtn.Clicked(gtx) {
		v.Close()
		return
	}
	for v.backBtn.Clicked(gtx) {
		v.Back()
	}
	for v.fwdBtn.Clicked(gtx) {
		v.Forward()
	}
	for v.copyBtn.Clicked(gtx) {
		gtx.Execute(clipboard.WriteCmd{Type: "application/text", Data: io.NopCloser(strings.NewReader(v.path))})
		v.copiedAt = gtx.Now
	}
	for v.tocBtn.Clicked(gtx) {
		v.toc.on = !v.toc.on
		gtx.Execute(op.InvalidateCmd{}) // the body drew before the click
	}
	for v.findBtn.Clicked(gtx) {
		if v.find.on {
			v.find.on = false
		} else {
			v.find.open(gtx)
		}
		gtx.Execute(op.InvalidateCmd{})
	}
	for v.srcBtn.Clicked(gtx) {
		v.go2(entry{path: v.path, source: !v.source})
		v.focus = true
	}
	for v.editBtn.Clicked(gtx) {
		if v.OpenURL != nil {
			v.OpenURL(FileURL(v.path))
		}
	}
	paint.FillShape(gtx.Ops, th.Bg, clip.Rect(r).Op())
	paint.FillShape(gtx.Ops, th.Border, clip.Rect{Min: image.Pt(r.Min.X, r.Max.Y), Max: image.Pt(r.Max.X, r.Max.Y+1)}.Op())
	icon := func(name string) func(gtx gl.Context, c color.NRGBA, size int) {
		return func(gtx gl.Context, c color.NRGBA, size int) { sidebar.Icon(gtx, name, size, c) }
	}
	pad := gtx.Dp(theme.SpaceS)
	cgtx := gtx
	cgtx.Constraints = gl.Constraints{Max: r.Size()}
	// button draws c with its left edge at x, or its right edge for
	// right, centered in the row, and returns its width.
	button := func(c *widget.Clickable, x int, ic func(gtx gl.Context, c color.NRGBA, size int), right bool) int {
		m := op.Record(gtx.Ops)
		d := kit.IconButton(cgtx, th, c, kit.Ghost, kit.Medium, ic)
		call := m.Stop()
		if right {
			x -= d.Size.X
		}
		t := op.Offset(image.Pt(x, r.Min.Y+(r.Dy()-d.Size.Y)/2)).Push(gtx.Ops)
		call.Add(gtx.Ops)
		t.Pop()
		return d.Size.X
	}
	// Right to left: close, then open in the OS's app and copy the path.
	right := r.Max.X - pad
	right -= button(&v.closeBtn, right, icon("x"), true) + gtx.Dp(theme.SpaceS)
	if v.Fetch == nil && v.OpenURL != nil {
		right -= button(&v.editBtn, right, icon("pencil"), true)
	}
	copyIcon := "clipboard"
	if !v.copiedAt.IsZero() && gtx.Now.Sub(v.copiedAt) < copiedFor {
		copyIcon = "check"
		gtx.Execute(op.InvalidateCmd{At: v.copiedAt.Add(copiedFor)})
	}
	right -= button(&v.copyBtn, right, icon(copyIcon), true)
	if v.OpenFile != nil && IsMarkdown(v.path) {
		other := "code"
		if v.source {
			other = "book-open"
		}
		right -= button(&v.srcBtn, right, icon(other), true)
	}
	right -= button(&v.findBtn, right, icon("search"), true) + gtx.Dp(theme.SpaceS)
	x := r.Min.X + pad
	if !v.source {
		x += button(&v.tocBtn, x, func(gtx gl.Context, c color.NRGBA, size int) {
			sidebar.IconPath(gtx, "M3 12h.01M3 18h.01M3 6h.01M8 12h13M8 18h13M8 6h13", size, c)
		}, false)
	}
	if len(v.history) > 0 || len(v.forward) > 0 {
		x += button(&v.backBtn, x, icon("chevron-left"), false)
		x += button(&v.fwdBtn, x, icon("chevron-right"), false)
	}
	x += gtx.Dp(theme.SpaceXS)
	maxX := right
	name, dir := filepath.Base(v.path), filepath.Dir(v.path)
	if v.Host == "" {
		dir = tildeDir(dir)
	} else {
		dir += " on " + v.Host
	}
	x += label(gtx, th, image.Pt(x, r.Min.Y), r.Dy(), maxX-x, semibold(th.UIFont), th.Sp(theme.Large), th.Fg, name) + gtx.Dp(theme.SpaceS)
	if v.note != "" && v.note != v.noteShown {
		v.noteShown, v.noteAt = v.note, gtx.Now
	}
	if v.note != "" && gtx.Now.Sub(v.noteAt) >= noteFor {
		v.note, v.noteShown = "", "" // the same note again shows again
	}
	if v.note != "" {
		gtx.Execute(op.InvalidateCmd{At: v.noteAt.Add(noteFor)})
		label(gtx, th, image.Pt(x, r.Min.Y), r.Dy(), maxX-x, th.UIFont, th.Sp(theme.Body), th.Red, v.note)
	} else {
		label(gtx, th, image.Pt(x, r.Min.Y), r.Dy(), maxX-x, th.UIFont, th.Sp(theme.Body), th.TextQuiet, dir)
	}
}

// tildeDir is dir with the home folder as ~.
func tildeDir(dir string) string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if rel, err := filepath.Rel(home, dir); err == nil && !strings.HasPrefix(rel, "..") {
			if rel == "." {
				return "~"
			}
			return filepath.Join("~", rel)
		}
	}
	return dir
}

// label draws one line of s at x, centered in a row h high, cut to maxW;
// it returns its width.
func label(gtx gl.Context, th *theme.Theme, at image.Point, h, maxW int, f font.Font, size unit.Sp, c color.NRGBA, s string) int {
	if maxW <= 0 {
		return 0
	}
	lg := gtx
	lg.Constraints = gl.Constraints{Max: image.Pt(maxW, h)}
	m := op.Record(gtx.Ops)
	d := widget.Label{MaxLines: 1, Truncator: "…"}.Layout(lg, th.Shaper, f, size, s, colorCall(gtx, c))
	call := m.Stop()
	t := op.Offset(image.Pt(at.X, at.Y+(h-d.Size.Y)/2)).Push(gtx.Ops)
	call.Add(gtx.Ops)
	t.Pop()
	return d.Size.X
}

func semibold(f font.Font) font.Font { f.Weight = font.SemiBold; return f }

func colorCall(gtx gl.Context, c color.NRGBA) op.CallOp {
	m := op.Record(gtx.Ops)
	paint.ColorOp{Color: c}.Add(gtx.Ops)
	return m.Stop()
}

// Body draws the file over gtx's whole area without the reader's
// header, for the phone, which draws its own.
func (v *View) Body(gtx gl.Context, th *theme.Theme) {
	if !v.on {
		return
	}
	size := gtx.Constraints.Max
	paint.FillShape(gtx.Ops, th.Bg, clip.Rect{Max: size}.Op())
	v.d.Select, v.d.zoom = false, nil // a phone: a drag scrolls
	v.body(gtx, th, image.Rectangle{Max: size})
	if v.moved {
		v.moved = false
		gtx.Execute(op.InvalidateCmd{})
	}
}

func (v *View) body(gtx gl.Context, th *theme.Theme, area image.Rectangle) {
	v.mu.Lock()
	doc, src, gen, imgGen, loading, failed, loadAt := v.doc, v.src, v.gen, v.imgGen, v.loading, v.failed, v.loadAt
	v.mu.Unlock()
	if v.docGen != gen || v.d.Picture == nil {
		if v.foldPath == v.path {
			v.d.Update(doc)
		} else {
			v.d.Set(doc)
		}
		v.d.Follow, v.d.Picture, v.docGen, v.foldPath = v.follow, v.pic, gen, v.path
	}
	v.d.Size, v.d.NoteSize = v.Size, v.NoteSize
	v.d.prep(gtx, th)
	body := gtx.Sp(v.d.size(th))
	side := gtx.Dp(theme.SpaceXL)
	col := min(area.Dx()-2*side, body*36) // about 72 characters
	if col < gtx.Dp(120) {
		return
	}
	x0 := area.Min.X + (area.Dx()-col)/2
	top, bottom := gtx.Dp(theme.SpaceXL), gtx.Dp(64)
	if loading || failed != "" {
		// why: the scroll stays as Back set it until the file comes.
		s := "Loading " + filepath.Base(v.path) + "…"
		if wait := loadHint - time.Since(loadAt); loading && wait > 0 {
			gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(wait)})
			s = ""
		}
		if failed != "" {
			s = "Cannot open " + filepath.Base(v.path) + ": " + failed
		}
		lg := gtx
		lg.Constraints = gl.Constraints{Max: image.Pt(col, area.Dy())}
		t := op.Offset(image.Pt(x0, area.Min.Y+top)).Push(gtx.Ops)
		widget.Label{}.Layout(lg, th.Shaper, th.UIFont, v.d.size(th), s, colorCall(gtx, th.TextQuiet))
		t.Pop()
		return
	}
	if v.sv.src != src || v.sv.gen != gen {
		v.sv.reset(src, gen)
	}
	if src != nil {
		v.sourceBody(gtx, th, area)
		return
	}
	if m := (measure{col, gen, imgGen, v.d.shape, th}); m != v.measured || len(v.heights) != len(doc) {
		v.measured = m
		v.heights = v.heights[:0]
		mgtx := gtx.Disabled()
		for i := range doc {
			v.scratch.Reset()
			mgtx.Ops = &v.scratch
			mgtx.Constraints = gl.Constraints{Max: image.Pt(col, 1<<24)}
			v.heights = append(v.heights, v.d.Block(mgtx, th, i).Size.Y)
		}
	}
	if v.anchor != "" {
		found := false
		for i := range doc {
			if doc[i].Kind == Heading && doc[i].Slug == strings.ToLower(v.anchor) {
				v.d.reveal(i)
				found = true
				break
			}
		}
		if !found {
			v.note, v.anchor = "No heading #"+v.anchor+" in "+filepath.Base(v.path), ""
		}
	}
	jumpTo, jumpLine := -1, 0
	if v.find.on {
		v.find.update(gen, func(q string) []hit { return findAll(doc, q) })
	}
	v.find.marks(&v.d)
	if v.find.on && v.find.jump && len(v.find.hits) > 0 {
		h := v.find.hits[v.find.cur]
		jumpTo = h.key.Block
		v.d.reveal(jumpTo)
		if h.key.N == -1 { // in a code block: down to its line
			lines := strings.Count(string([]rune(Detab(doc[jumpTo].Text))[:h.lo]), "\n")
			jumpLine = gtx.Dp(theme.SpaceM) + int(float32(lines*gtx.Sp(v.d.size(th)*0.875))*1.4)
		}
	}
	v.find.jump = false
	shown := v.d.shown()
	ys := make([]int, len(doc)+1) // each shown block's top in the document
	y := top
	for k, i := range shown {
		next := -1
		if k+1 < len(shown) {
			next = shown[k+1]
		}
		ys[i] = y
		y += v.heights[i] + gap(doc, i, next, body)
	}
	total := y + bottom
	v.viewH = area.Dy()
	maxScroll := max(total-area.Dy(), 0)
	if jumpTo >= 0 {
		v.scroll = ys[jumpTo] + jumpLine - area.Dy()/3
	}
	if v.anchor != "" {
		for _, i := range shown {
			if doc[i].Kind == Heading && doc[i].Slug == strings.ToLower(v.anchor) {
				v.scroll = ys[i] - top
				break
			}
		}
		v.anchor = ""
	}

	defer clip.Rect(area).Push(gtx.Ops).Pop()
	v.scroll = min(max(v.scroll, 0), maxScroll)
	d := v.scr.Update(gtx.Metric, gtx.Source, gtx.Now, gesture.Vertical, pointer.ScrollRange{}, pointer.ScrollRange{Min: -v.scroll, Max: maxScroll - v.scroll})
	v.scroll = min(max(v.scroll+d, 0), maxScroll)
	v.scr.Add(gtx.Ops)
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: &v.tag, Kinds: pointer.Press})
		if !ok {
			break
		}
		if _, ok := ev.(pointer.Event); ok {
			gtx.Execute(key.FocusCmd{Tag: &v.tag})
		}
	}
	event.Op(gtx.Ops, &v.tag)

	had := v.d.focused
	v.d.focused, v.d.hover = nil, ""
	for k, i := range shown {
		y := area.Min.Y + ys[i] - v.scroll
		ni, next := -1, area.Min.Y+total-bottom-v.scroll
		if k+1 < len(shown) {
			ni = shown[k+1]
			next = area.Min.Y + ys[ni] - v.scroll
		}
		if next < area.Min.Y || y > area.Max.Y {
			continue
		}
		v.d.bars(gtx, th, i, ni, image.Pt(x0, y), v.heights[i], next-y)
		v.d.below = area.Max.Y - y
		t := op.Offset(image.Pt(x0, y)).Push(gtx.Ops)
		bgtx := gtx
		bgtx.Constraints = gl.Constraints{Max: image.Pt(col, 1<<24)}
		v.d.Block(bgtx, th, i)
		t.Pop()
	}
	if had != nil && v.d.focused == nil && (gtx.Focused(had) || gtx.Focused(nil)) {
		// why: the text that had the focus scrolled away; the reader
		// takes it back so its keys keep working, but never from another
		// widget that took it.
		gtx.Execute(key.FocusCmd{Tag: &v.tag})
	}
	if len(doc) == 0 {
		label(gtx, th, image.Pt(x0, area.Min.Y+top), body*2, col, th.UIFont, v.d.size(th), th.TextQuiet, "This file is empty.")
	}
	v.scrollbar(gtx, th, area, total, maxScroll)
	v.linkBar(gtx, th, area)
	if v.d.Select { // the desktop's: the phone has no keys for it
		v.find.bar(gtx, th, area)
		if slug := v.toc.layout(gtx, th, area, doc, gen); slug != "" {
			v.anchor, v.moved = slug, true
		}
	}
}

// linkBar shows the link under the pointer at the area's bottom left, as
// a browser's status bar does.
func (v *View) linkBar(gtx gl.Context, th *theme.Theme, area image.Rectangle) {
	if v.d.hover == "" {
		return
	}
	pad := image.Pt(gtx.Dp(theme.SpaceS), gtx.Dp(theme.SpaceXS))
	maxW := area.Dx()*2/3 - 2*pad.X
	if maxW <= 0 {
		return
	}
	lg := gtx
	lg.Constraints = gl.Constraints{Max: image.Pt(maxW, 1<<20)}
	m := op.Record(gtx.Ops)
	dl := widget.Label{MaxLines: 1, Truncator: "…"}.Layout(lg, th.Shaper, th.UIFont, th.Sp(theme.Small), v.d.hover, colorCall(gtx, th.TextQuiet))
	call := m.Stop()
	box := dl.Size.Add(pad.Mul(2))
	in := gtx.Dp(theme.SpaceXS)
	t := op.Offset(image.Pt(area.Min.X+in, area.Max.Y-in-box.Y)).Push(gtx.Ops)
	kit.Surface(gtx, image.Rectangle{Max: box}, gtx.Dp(theme.RadiusControl), kit.Floating, th.BorderStrong, th.SurfaceElevated)
	lt := op.Offset(pad).Push(gtx.Ops)
	call.Add(gtx.Ops)
	lt.Pop()
	t.Pop()
}

func (v *View) scrollbar(gtx gl.Context, th *theme.Theme, area image.Rectangle, total, maxScroll int) {
	if maxScroll <= 0 {
		return
	}
	w, in := gtx.Dp(6), gtx.Dp(3)
	track := area.Dy() - 2*in
	thumb := min(track, max(gtx.Dp(32), track*area.Dy()/total))
	free := max(track-thumb, 1)
	strip := image.Rect(area.Max.X-gtx.Dp(14), area.Min.Y, area.Max.X, area.Max.Y)
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: &v.bar, Kinds: pointer.Press | pointer.Drag})
		if !ok {
			break
		}
		if e, ok := ev.(pointer.Event); ok {
			py := int(e.Position.Y) - area.Min.Y - in
			if e.Kind == pointer.Press {
				// as Sideways: a press on the thumb keeps its place under the pointer
				v.grab = thumb / 2
				if at := py - free*v.scroll/maxScroll; at >= 0 && at < thumb {
					v.grab = at
				}
			}
			v.scroll = min(max((py-v.grab)*maxScroll/free, 0), maxScroll)
		}
	}
	top := area.Min.Y + in + free*v.scroll/maxScroll
	r := image.Rect(area.Max.X-in-w, top, area.Max.X-in, top+thumb)
	paint.FillShape(gtx.Ops, theme.Mix(th.Bg, th.Fg, 0.22), clip.UniformRRect(r, w/2).Op(gtx.Ops))
	cl := clip.Rect(strip).Push(gtx.Ops)
	event.Op(gtx.Ops, &v.bar)
	pointer.CursorDefault.Add(gtx.Ops)
	cl.Pop()
}

// follow opens a link clicked in the file: a heading in it, another
// markdown file in the reader, anything else as a pane's link opens.
func (v *View) follow(link string) {
	if frag, ok := strings.CutPrefix(link, "#"); ok {
		v.anchor, v.moved = frag, true
		return
	}
	home := v.Fetch == nil
	if p, ok := FileLink(link); ok {
		p = p.From(filepath.Dir(v.path), home)
		switch {
		case IsMarkdown(p.Path) && (v.OpenFile == nil || !p.Source()):
			v.navigate(p.Path, p.Frag)
			return
		case v.OpenFile != nil:
			v.OpenFile(p)
			return
		case strings.HasPrefix(strings.ToLower(link), "file:"):
		case !home:
			v.note = filepath.Base(p.Path) + " is on the computer; only markdown files open here"
			return
		default:
			link = FileURL(p.Path)
		}
	}
	if !openable(link) {
		scheme, _, _ := strings.Cut(link, ":")
		v.note = "The reader does not open " + scheme + ": links"
		return
	}
	if v.OpenURL != nil {
		v.OpenURL(link)
	}
}

// boxSource is where the lightbox's image comes from, for its Copy
// button: its URL, or its path on this machine.
func (v *View) boxSource() string {
	if v.box.n < 0 || v.box.block >= len(v.d.blocks) || v.box.n >= len(v.d.blocks[v.box.block].Imgs) {
		return ""
	}
	im := v.d.blocks[v.box.block].Imgs[v.box.n]
	w, err := resolveImage(im.Src, filepath.Dir(v.path), v.Fetch == nil)
	if err != nil {
		return im.Src
	}
	if w.URL != "" {
		return w.URL
	}
	return w.Path
}

// pic is what image im shows, for a block width pixels wide, loading it
// the first time.
func (v *View) pic(im Img, width int) Pic {
	where, err := resolveImage(im.Src, filepath.Dir(v.path), v.Fetch == nil)
	if err != nil {
		return Pic{Note: "Image not available: " + plainErr(err)}
	}
	p := v.picture(where, width)
	v.mu.Lock()
	defer v.mu.Unlock()
	switch {
	case p.done && p.err == "":
		return Pic{Img: p.img, Size: p.size}
	case p.done:
		return Pic{Note: fmt.Sprintf("Image not available (%s): %s", im.Src, p.err)}
	}
	return Pic{Note: "Loading…"}
}
