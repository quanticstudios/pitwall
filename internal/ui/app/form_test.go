package app

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

const askForm = `<form title="Release">
  <input id="tag" label="Tag" value="v1."/>
  <choice id="env"><option>staging</option><option selected>prod</option></choice>
  <button id="ship">Ship</button>
  <button cancel>Not now</button>
</form>`

// formWindow is a window on the fake backend with a frame and a key
// helper, its first tab shown.
func formWindow(t *testing.T) (*FakeBackend, *ui, func(), func(...event.Event)) {
	b := NewFakeBackend()
	u := &ui{b: b, th: theme.Dark(), panes: map[string]*paneUI{}, nav: nav{keys: conventional}}
	var r input.Router
	var ops op.Ops
	frame := func() {
		ops.Reset()
		gtx := gl.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: gl.Exact(image.Pt(1280, 800)), Now: time.Now()}
		u.layout(gtx)
		r.Frame(&ops)
	}
	queue := func(evs ...event.Event) {
		for _, e := range evs {
			r.Queue(e)
		}
		frame()
		frame()
	}
	frame()
	frame()
	return b, u, frame, queue
}

// sentOf is the messages of type T b was sent.
func sentOf[T any](b *FakeBackend) []T {
	var out []T
	for _, m := range b.Sent() {
		if v, ok := m.(T); ok {
			out = append(out, v)
		}
	}
	return out
}

// A form over the shown tab takes the keys from its panes: typing goes
// into its first field and Enter answers with that text, the choice's
// pick and the first button; the pane gets none of it.
func TestFormTakesKeysAndAnswers(t *testing.T) {
	b, u, frame, queue := formWindow(t)
	pane := u.nav.focused()
	b.AddForm(model.Form{ID: "f1", WorkspaceID: u.nav.workspace, PaneID: pane, Spec: askForm, Title: "Release", Waits: true})
	frame()
	frame()
	if !u.formHoldsKeys(new(b.State())) {
		t.Fatal("a form that asks should hold the keys")
	}
	queue(key.EditEvent{Range: key.Range{Start: 3, End: 3}, Text: "4"})
	if u.forms["f1"].edit["tag"].Text() != "v1.4" {
		t.Fatalf("typed into the field: %q", u.forms["f1"].edit["tag"].Text())
	}
	queue(key.Event{Name: key.NameReturn, State: key.Press})
	got := sentOf[proto.FormAnswer](b)
	if len(got) != 1 || got[0].ID != "f1" || got[0].Cancel || got[0].Answers != `{"button":"ship","env":"prod","tag":"v1.4"}` {
		t.Fatalf("answers %+v", got)
	}
	if in := sentOf[proto.Input](b); len(in) != 0 {
		t.Fatalf("the pane got keys meant for the form: %+v", in)
	}
	if len(b.State().Forms) != 0 || u.formHoldsKeys(new(b.State())) {
		t.Fatal("an answered form should be gone")
	}
}

// Escape cancels a form; a dashboard leaves the keys to the pane.
func TestFormEscapeAndDashboard(t *testing.T) {
	b, u, frame, queue := formWindow(t)
	pane := u.nav.focused()
	b.AddForm(model.Form{ID: "f2", WorkspaceID: u.nav.workspace, PaneID: pane, Spec: askForm, Waits: true})
	frame()
	queue(key.Event{Name: key.NameEscape, State: key.Press})
	if got := sentOf[proto.FormAnswer](b); len(got) != 1 || !got[0].Cancel || got[0].Answers != "" {
		t.Fatalf("Escape sent %+v", got)
	}

	b.AddForm(model.Form{ID: "d", WorkspaceID: u.nav.workspace, PaneID: pane, Spec: `<form title="Build"><progress label="Tests" value="3" max="4"/></form>`})
	frame()
	if u.formHoldsKeys(new(b.State())) {
		t.Fatal("a dashboard should leave the keys to the panes")
	}
	queue(key.Event{Name: "Q", State: key.Press}, key.EditEvent{Text: "q"})
	if in := sentOf[proto.Input](b); len(in) != 1 || in[0].Pane != pane || string(in[0].Data) != "q" {
		t.Fatalf("with a dashboard up the pane got %+v", in)
	}
	if u.forms["d"] == nil || u.forms["d"].f == nil {
		t.Fatal("the dashboard was not drawn")
	}
}

// Tab and Shift+Tab step through the fields in the form's order.
func TestFormTab(t *testing.T) {
	b, u, frame, queue := formWindow(t)
	b.AddForm(model.Form{ID: "t", WorkspaceID: u.nav.workspace, PaneID: u.nav.focused(), Waits: true,
		Spec: `<form><input id="a"/><input id="b" lines="3"/><input id="c"/></form>`})
	frame()
	frame()
	fu := u.forms["t"]
	for _, c := range []struct {
		mods key.Modifiers
		want string
	}{{0, "b"}, {0, "c"}, {0, "a"}, {key.ModShift, "c"}} {
		queue(key.Event{Name: key.NameTab, Modifiers: c.mods, State: key.Press})
		queue(key.EditEvent{Text: "x"})
		if got := fu.edit[c.want].Text(); got == "" {
			t.Fatalf("after Tab (%v) field %s is empty: a %q b %q c %q", c.mods, c.want, fu.edit["a"].Text(), fu.edit["b"].Text(), fu.edit["c"].Text())
		}
		fu.edit[c.want].SetText("")
	}
}

// An update keeps what the user typed and picked in fields whose ids
// stay, and takes the new spec's other items.
func TestFormSyncKeepsInput(t *testing.T) {
	var fu formUI
	fu.sync(askForm)
	fu.edit["tag"].SetText("v2")
	fu.picked["env"] = map[string]bool{"staging": true}
	fu.sync(`<form><input id="tag"/><input id="note" value="hi"/><choice id="env"><option>staging</option><option selected>prod</option></choice></form>`)
	if fu.edit["tag"].Text() != "v2" || fu.edit["note"].Text() != "hi" || !fu.picked["env"]["staging"] || fu.picked["env"]["prod"] {
		t.Fatalf("after an update: tag %q note %q env %v", fu.edit["tag"].Text(), fu.edit["note"].Text(), fu.picked["env"])
	}
	fu.sync("<form><frob/></form>")
	if fu.f != nil || fu.bad == "" || len(fu.buttons()) != 1 || !fu.buttons()[0].Cancel {
		t.Fatalf("a spec that does not parse should offer Cancel alone: %+v", fu.buttons())
	}
}

// A sign-off form renders local PNG screenshots, tolerates missing images, and
// submits "Build it" or "Send back" with the typed note.
func TestFormSignOffImageAndButtons(t *testing.T) {
	b, u, frame, _ := formWindow(t)
	dir := t.TempDir()
	shot := filepath.Join(dir, "design", "card.png")
	if err := os.MkdirAll(filepath.Dir(shot), 0o755); err != nil {
		t.Fatal(err)
	}
	img := image.NewNRGBA(image.Rect(0, 0, 16, 12))
	img.Set(0, 0, color.NRGBA{R: 200, G: 120, B: 40, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(shot, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	b.st.Workspaces[0].Path = dir
	spec := `<form title="Design sign-off">
  <status label="Spec" state="ok">design/ENG-3600.md</status>
  <text>Card ready.</text>
  <image src="design/card.png" label="design/card.png"/>
  <image src="design/missing.png" label="design/missing.png"/>
  <input id="note" label="Note for the agent" lines="3"/>
  <button id="build">Build it</button>
  <button id="send-back">Send back</button>
</form>`
	b.AddForm(model.Form{ID: "so1", WorkspaceID: u.nav.workspace, PaneID: u.nav.focused(), Spec: spec, Title: "Design sign-off", Waits: true})
	frame()
	frame()
	fu := u.forms["so1"]
	if fu == nil || fu.f == nil {
		t.Fatal("sign-off form did not render")
	}
	fi := fu.imgs[wsImageKey{path: shot}]
	if fi == nil || !fi.loaded || fi.size != image.Pt(16, 12) {
		t.Fatalf("loaded screenshot = %+v, want 16x12", fi)
	}
	miss := fu.imgs[wsImageKey{path: filepath.Join(dir, "design", "missing.png")}]
	if miss == nil || !miss.loaded || miss.err == "" {
		t.Fatalf("missing screenshot should record an error fallback: %+v", miss)
	}
	fu.edit["note"].SetText("Wider margin")
	fu.click("b1").Click() // Send back
	frame()
	got := sentOf[proto.FormAnswer](b)
	if len(got) != 1 || got[0].Cancel || got[0].Answers != `{"button":"send-back","note":"Wider margin"}` {
		t.Fatalf("Send back answers = %+v", got)
	}
}

// Item 2 (UI): sidebar OpenForm sends proto.ReopenSignOff, and a reopened form
// with a newer OpenedAt or updated Spec shows even if the prior form was sent.
func TestFormReopenSignOffAndFastErrorReopen(t *testing.T) {
	b, u, frame, _ := formWindow(t)
	st := b.State()
	u.sidebarEvent(&st, sidebar.OpenForm{WorkspaceID: u.nav.workspace})
	reopens := sentOf[proto.ReopenSignOff](b)
	if len(reopens) != 1 || reopens[0].WorkspaceID != u.nav.workspace {
		t.Fatalf("OpenForm sent %+v, want ReopenSignOff for %s", reopens, u.nav.workspace)
	}

	t0 := time.Now()
	spec1 := `<form title="Design sign-off"><text>Ready.</text><button id="build">Build it</button></form>`
	spec2 := `<form title="Design sign-off"><status label="Build failed" state="fail"/><text>no preset</text><button id="build">Build it</button></form>`
	b.AddForm(model.Form{ID: "stage-signoff-w", WorkspaceID: u.nav.workspace, PaneID: u.nav.focused(), Spec: spec1, Waits: true, OpenedAt: t0})
	frame()
	u.forms["stage-signoff-w"].click("b0").Click()
	frame()
	// Simulate daemon reopening the form with an error before the window sees an empty frame.
	b.AddForm(model.Form{ID: "stage-signoff-w", WorkspaceID: u.nav.workspace, PaneID: u.nav.focused(), Spec: spec2, Waits: true, OpenedAt: t0.Add(time.Millisecond)})
	frame()
	if !u.formHoldsKeys(new(b.State())) || u.forms["stage-signoff-w"] == nil || u.forms["stage-signoff-w"].sent {
		t.Fatalf("reopened error sign-off form stayed hidden behind stale sent flag: %+v", u.forms["stage-signoff-w"])
	}
}

// Item 8: an open sign-off form lays out above bottom-right notification toasts
// so Build it and Send back remain clickable even when a toast sits behind them.
func TestFormButtonsClickableAboveNotificationToast(t *testing.T) {
	b, u, frame, queue := formWindow(t)
	dir := t.TempDir()
	shot := filepath.Join(dir, "design", "tall.png")
	if err := os.MkdirAll(filepath.Dir(shot), 0o755); err != nil {
		t.Fatal(err)
	}
	img := image.NewNRGBA(image.Rect(0, 0, 600, 500))
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(shot, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	b.st.Workspaces[0].Path = dir
	// Make the form tall enough that its bottom-right buttons overlap the
	// bottom-right notification toast (400dp wide, 24dp above bottom edge).
	spec := `<form title="Design sign-off: ENG-3618">
  <status label="Spec" state="ok">design/ENG-3618.md</status>
  <text>Line 1 of summary.</text>
  <image src="design/tall.png" label="design/tall.png"/>
  <image src="design/tall.png" label="design/tall-2.png"/>
  <input id="note" label="Note for the agent" lines="3"/>
  <button id="build">Build it</button>
  <button id="send-back">Send back</button>
</form>`
	b.AddForm(model.Form{ID: "stage-signoff-1", WorkspaceID: u.nav.workspace, PaneID: u.nav.focused(), Spec: spec, Title: "Design sign-off", Waits: true})
	// Add a notification toast for another tab so applyDone keeps it visible.
	u.doneTabs.add(model.Activity{WorkspaceID: "other-ws", PaneID: "other-p", State: model.StateCompleted, Detail: "Finished build"}, "other-tab")
	frame()
	frame()

	fu := u.forms["stage-signoff-1"]
	if fu == nil {
		t.Fatal("sign-off form missing")
	}
	// Scan for a coordinate where Build it (b0) is hovered; if the toast were
	// painted on top, the toast would intercept the hover/press instead.
	buildClick := fu.click("b0")
	var btnPos f32.Point
	found := false
	for y := 700; y < 790 && !found; y += 6 {
		for x := 650; x < 1260 && !found; x += 10 {
			p := f32.Pt(float32(x), float32(y))
			queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: p})
			if buildClick.Hovered() {
				btnPos = p
				found = true
			}
		}
	}
	if !found {
		t.Fatal("Build it button could not be hovered (likely covered by notification toast)")
	}
	queue(
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: btnPos},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: btnPos},
	)
	got := sentOf[proto.FormAnswer](b)
	if len(got) != 1 || got[0].Cancel || got[0].Answers != `{"button":"build","note":""}` {
		t.Fatalf("clicking Build it over toast sent %+v, want build answer", got)
	}
	if len(u.doneTabs.items) != 1 {
		t.Fatalf("notification toast was clicked through the open form: items=%d", len(u.doneTabs.items))
	}
}

type remoteImageFake struct {
	hostFake
	calls   []proto.WorkspaceImage
	replies map[wsImageKey]proto.WorkspaceImageResult
}

func (f *remoteImageFake) WorkspaceImage(ws, path string, maxWidth int, modTime int64) (proto.WorkspaceImageResult, bool) {
	f.calls = append(f.calls, proto.WorkspaceImage{Workspace: ws, Path: path, MaxWidth: maxWidth, ModTime: modTime})
	r, ok := f.replies[wsImageKey{remote: true, ws: ws, path: path}]
	if !ok {
		return proto.WorkspaceImageResult{}, false
	}
	if modTime != 0 && r.Err == "" && r.ModTime != 0 && modTime == r.ModTime {
		return proto.WorkspaceImageResult{Workspace: ws, Path: path, MaxWidth: maxWidth, ModTime: r.ModTime, Unchanged: true}, true
	}
	return r, true
}

// A form on a remote host's workspace fetches images via WorkspaceImage instead
// of reading local disk, shows a loading state until replied, decodes and caches
// the picture, and records errors for missing files.
func TestFormRemoteWorkspaceImage(t *testing.T) {
	t.Cleanup(func() { shownHost = "" })
	fb := NewFakeBackend()
	rf := &remoteImageFake{hostFake: hostFake{fb}, replies: map[wsImageKey]proto.WorkspaceImageResult{}}
	u := &ui{b: rf, th: theme.Dark(), panes: map[string]*paneUI{}, nav: nav{keys: conventional}}
	var r input.Router
	var ops op.Ops
	frame := func() {
		ops.Reset()
		gtx := gl.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: gl.Exact(image.Pt(1280, 800)), Now: time.Now()}
		u.layout(gtx)
		r.Frame(&ops)
	}
	st := fb.State()
	u.nav.switchSession(&st, "s2") // calm-heron on box; first workspace is w9
	frame()
	if u.hostOf(u.nav.workspace) != "box" {
		t.Fatalf("workspace %q host = %q, want box", u.nav.workspace, u.hostOf(u.nav.workspace))
	}
	wsID := u.nav.workspace
	spec := `<form title="Design sign-off">
  <image src="design/card.png" label="design/card.png"/>
  <image src="design/missing.png" label="design/missing.png"/>
  <button id="build">Build it</button>
</form>`
	fb.AddForm(model.Form{ID: "so-remote", WorkspaceID: wsID, PaneID: u.nav.focused(), Spec: spec, Title: "Design sign-off", Waits: true})

	// Frame 1: replies pending -> images stay loading and request WorkspaceImage.
	frame()
	fu := u.forms["so-remote"]
	if fu == nil || fu.f == nil {
		t.Fatal("remote sign-off form did not render")
	}
	if len(rf.calls) != 2 {
		t.Fatalf("expected 2 WorkspaceImage calls, got %+v", rf.calls)
	}
	for _, c := range rf.calls {
		if c.Workspace != wsID || c.MaxWidth != 1280 {
			t.Fatalf("unexpected request %+v", c)
		}
	}
	cardKey := wsImageKey{remote: true, ws: wsID, path: "design/card.png"}
	missKey := wsImageKey{remote: true, ws: wsID, path: "design/missing.png"}
	if fi := fu.imgs[cardKey]; fi == nil || fi.loaded {
		t.Fatalf("card.png before reply = %+v, want loading", fi)
	}

	// Deliver replies: valid PNG for card.png and an error for missing.png.
	img := image.NewNRGBA(image.Rect(0, 0, 16, 12))
	img.Set(0, 0, color.NRGBA{R: 120, G: 200, B: 80, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	rf.replies[cardKey] = proto.WorkspaceImageResult{Workspace: wsID, Path: "design/card.png", MaxWidth: 1280, Data: buf.Bytes(), ModTime: 100}
	rf.replies[missKey] = proto.WorkspaceImageResult{Workspace: wsID, Path: "design/missing.png", MaxWidth: 1280, Err: "image not found"}

	// Frame 2: decodes card.png and records error on missing.png.
	frame()
	if fi := fu.imgs[cardKey]; fi == nil || !fi.loaded || fi.err != "" || fi.size != image.Pt(16, 12) {
		t.Fatalf("card.png after reply = %+v, want 16x12", fi)
	}
	if fi := fu.imgs[missKey]; fi == nil || !fi.loaded || fi.err != "image not found" {
		t.Fatalf("missing.png after reply = %+v, want error", fi)
	}

	// Frame 3: cached in fu.imgs, so no additional backend requests are made.
	before := len(rf.calls)
	frame()
	if len(rf.calls) != before {
		t.Fatalf("cached remote form images re-requested: before=%d after=%d", before, len(rf.calls))
	}
}

// An older asynchronous decode finishing after a newer decode or a newer remote
// error must not overwrite the newer image state or fire onLoaded.
func TestFormImgOutOfOrderAsyncDecode(t *testing.T) {
	u := &ui{invalidate: func() {}}
	fi := &formImg{}

	// Case 1: older decode finishes after a newer decode already stored 30x20.
	oldStarted := make(chan struct{})
	releaseOld := make(chan struct{})
	oldLoaded := make(chan struct{}, 1)
	u.loadFormImg(fi, func() (image.Image, error) {
		close(oldStarted)
		<-releaseOld
		return image.NewNRGBA(image.Rect(0, 0, 10, 10)), nil
	}, func() { oldLoaded <- struct{}{} })
	<-oldStarted

	newLoaded := make(chan struct{}, 1)
	u.loadFormImg(fi, func() (image.Image, error) {
		return image.NewNRGBA(image.Rect(0, 0, 30, 20)), nil
	}, func() { newLoaded <- struct{}{} })
	select {
	case <-newLoaded:
	case <-time.After(2 * time.Second):
		t.Fatal("newer decode did not finish")
	}

	close(releaseOld)
	select {
	case <-oldLoaded:
		t.Fatal("stale decode fired onLoaded after newer decode finished")
	case <-time.After(50 * time.Millisecond):
	}
	fi.mu.Lock()
	gotSize, gotErr := fi.size, fi.err
	fi.mu.Unlock()
	if gotSize != image.Pt(30, 20) || gotErr != "" {
		t.Fatalf("after stale decode: size=%v err=%q, want 30x20 and empty error", gotSize, gotErr)
	}

	// Case 2: older decode finishes after a newer remote error cleared the image.
	old2Started := make(chan struct{})
	releaseOld2 := make(chan struct{})
	old2Loaded := make(chan struct{}, 1)
	u.loadFormImg(fi, func() (image.Image, error) {
		close(old2Started)
		<-releaseOld2
		return image.NewNRGBA(image.Rect(0, 0, 12, 12)), nil
	}, func() { old2Loaded <- struct{}{} })
	<-old2Started

	errNotified := false
	u.applyRemoteImage(fi, proto.WorkspaceImageResult{Err: "image not found"}, 480, func() { errNotified = true })
	if !errNotified {
		t.Fatal("applyRemoteImage error did not call onLoaded")
	}

	close(releaseOld2)
	select {
	case <-old2Loaded:
		t.Fatal("stale decode fired onLoaded after newer error")
	case <-time.After(50 * time.Millisecond):
	}
	fi.mu.Lock()
	gotSize, gotErr = fi.size, fi.err
	fi.mu.Unlock()
	if gotSize != (image.Point{}) || gotErr != "image not found" {
		t.Fatalf("after stale decode over error: size=%v err=%q, want zero and %q", gotSize, gotErr, "image not found")
	}
}
