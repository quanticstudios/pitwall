package chatin

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/png"
	"io"
	"math/rand/v2"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/io/transfer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

func pngOf(w, h int) []byte {
	im := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := range im.Pix {
		im.Pix[i] = 0x80
	}
	var b bytes.Buffer
	png.Encode(&b, im)
	return b.Bytes()
}

// Image tokens: numbers go up within a draft and survive removals, a
// deleted token leaves its image (only its thumbnail's x takes it out),
// the images go in token order, those with no token last, and a cleared
// draft starts at #1 again.
func TestDraftTokens(t *testing.T) {
	var d Draft
	t1, t2, t3 := d.Add(Image{Mime: "image/png"}), d.Add(Image{Mime: "image/png"}), d.Add(Image{Mime: "image/png"})
	if t1 != "[Image #1]" || t2 != "[Image #2]" || t3 != "[Image #3]" {
		t.Fatalf("tokens %q %q %q", t1, t2, t3)
	}
	text := "see " + t3 + " then " + t1 + " and " + t2 + " ok"
	if got := numbers(d.Ordered(text)); !slices.Equal(got, []int{3, 1, 2}) {
		t.Fatalf("order %v, want 3 1 2", got)
	}
	text = strings.Replace(text, t1, "", 1) // the user deleted the token
	d.Sync(text)
	if got := numbers(d.Images); !slices.Equal(got, []int{1, 2, 3}) {
		t.Fatalf("after deleting #1's token: %v", got)
	}
	if got := numbers(d.Ordered(text)); !slices.Equal(got, []int{3, 2, 1}) {
		t.Fatalf("order after deleting #1's token %v, want 3 2 1", got)
	}
	if Mentioned(text, 1) || !Mentioned(text, 2) {
		t.Fatal("Mentioned")
	}
	if tok := d.Add(Image{}); tok != "[Image #4]" {
		t.Fatalf("next token %q, want #4: numbers stay stable", tok)
	}
	if s, e := TokenSpan("ab [Image #2] cd", 2); s != 3 || e != 14 {
		t.Fatalf("span %d %d, want 3 14 with the space", s, e)
	}
	if s, _ := TokenSpan("ab", 2); s != -1 {
		t.Fatal("span of a missing token")
	}
	if got := d.TokenBefore("é [Image #2]x", 12); got != 2 {
		t.Fatalf("token before caret 12: %d", got)
	}
	if got := d.TokenBefore("é [Image #2]x", 13); got != -1 {
		t.Fatalf("token before caret 13: %d", got)
	}
	d.Clear()
	if tok := d.Add(Image{}); tok != "[Image #1]" {
		t.Fatalf("a cleared draft starts at %q", tok)
	}
	a := Attachments([]Image{{N: 2, Mime: "image/jpeg", Data: []byte("hi")}})
	if len(a) != 1 || a[0].ID != "image-2" || a[0].Kind != "image" || a[0].Name != "image-2.jpeg" || a[0].Data != base64.StdEncoding.EncodeToString([]byte("hi")) {
		t.Fatalf("attachment %+v", a)
	}
}

func numbers(ims []Image) []int {
	var n []int
	for _, im := range ims {
		n = append(n, im.N)
	}
	return n
}

// Shift+Tab's cycle: Default, Accept edits, Plan, and back; any other
// mode goes to Default. Plan shows from the interaction mode too.
func TestModes(t *testing.T) {
	for from, want := range map[string]string{ModeDefault: ModeAccept, ModeAccept: ModePlan, ModePlan: ModeDefault, ModeBypass: ModeDefault, "": ModeDefault} {
		if got := NextMode(from, false); got != want {
			t.Errorf("NextMode(%q) = %q, want %q", from, got, want)
		}
	}
	for from, want := range map[string]string{ModeDefault: ModeAccept, ModeAccept: ModePlan, ModePlan: ModeBypass, ModeBypass: ModeDefault} {
		if got := NextMode(from, true); got != want {
			t.Errorf("NextMode(%q) with bypass = %q, want %q", from, got, want)
		}
	}
	if m := ModeOf(&session.Snapshot{PermissionMode: "default", InteractionMode: "plan"}); m != ModePlan {
		t.Errorf("plan interaction shows %q", m)
	}
	if m := ModeOf(&session.Snapshot{}); m != ModeDefault {
		t.Errorf("no mode shows %q", m)
	}
}

// The meter: hidden without both numbers, a warning from 75%, danger near
// the auto-compact point, and its numbers to one decimal in k and M.
func TestMeter(t *testing.T) {
	n := func(v int64) *int64 { return &v }
	if _, _, ok := Meter(&session.Usage{ContextTokens: n(5)}); ok {
		t.Error("a meter without the window size")
	}
	if _, _, ok := Meter(nil); ok {
		t.Error("a meter without usage")
	}
	if _, _, ok := Meter(&session.Usage{MaxTokens: n(1_000_000)}); ok {
		t.Error("a meter without ContextTokens")
	}
	if w, ok := meterWindow(&session.Usage{MaxTokens: n(1_000_000)}); !ok || w != 1_000_000 {
		t.Errorf("meterWindow after unknown-post compact = %d %v, want 1M true", w, ok)
	}
	if _, ok := meterWindow(&session.Usage{ContextTokens: n(6213), MaxTokens: n(1_000_000)}); ok {
		t.Error("meterWindow with known ContextTokens should be false")
	}
	if _, ok := meterWindow(nil); ok {
		t.Error("meterWindow(nil) should be false")
	}
	if u, m, ok := Meter(&session.Usage{ContextTokens: n(62_000), MaxTokens: n(200_000)}); !ok || u != 62_000 || m != 200_000 {
		t.Errorf("meter %d %d %v", u, m, ok)
	}
	for _, c := range []struct {
		used, total int64
		pct         int
		level       MeterLevel
	}{
		{0, 200_000, 0, MeterOK},
		{40_000, 200_000, 20, MeterOK},
		{149_999, 200_000, 74, MeterOK},
		{150_000, 200_000, 75, MeterWarning},
		{173_999, 200_000, 86, MeterWarning},
		{174_000, 200_000, 87, MeterDanger},
		{199_999, 200_000, 99, MeterDanger},
		{210_000, 200_000, 100, MeterDanger},
		{840_000, 1_000_000, 84, MeterWarning},
		{5, 0, 0, MeterOK},
	} {
		if p, l := Percent(c.used, c.total), Level(c.used, c.total); p != c.pct || l != c.level {
			t.Errorf("%d of %d: %d%% level %d, want %d%% level %d", c.used, c.total, p, l, c.pct, c.level)
		}
	}
	if at := AutoCompactAt(200_000); at != 184_000 {
		t.Errorf("auto-compact at %d of 200k", at)
	}
	for v, want := range map[int64]string{950: "950", 62_400: "62.4k", 84_200: "84.2k", 200_000: "200k", 999_999: "1M", 1_000_000: "1M", 1_500_000: "1.5M"} {
		if got := Tokens(v); got != want {
			t.Errorf("Tokens(%d) = %q, want %q", v, got, want)
		}
	}
}

// The placeholder follows the chat, and the slash hook fires only while
// the caret is in a leading /word.
func TestPlaceholderAndSlash(t *testing.T) {
	if p := Placeholder(&session.Snapshot{SessionState: session.StateReady}); p != "Reply to Claude" {
		t.Errorf("idle: %q", p)
	}
	if p := Placeholder(&session.Snapshot{SessionState: session.StateRunning}); p != "Type to queue a follow-up" {
		t.Errorf("running: %q", p)
	}
	if p := Placeholder(&session.Snapshot{SessionState: session.StateWaiting, PendingApprovals: []session.Approval{{ID: "a"}}}); p != "Answer above, or type to queue" {
		t.Errorf("pending: %q", p)
	}
	no := false
	trust := &session.Snapshot{SessionState: session.StateWaiting, PendingUserInputs: []session.InputRequest{{ID: "i", Questions: []session.Question{{ID: "trust", AllowCustomAnswer: &no}}}}}
	if p := Placeholder(trust); p != "Pick an answer above" {
		t.Errorf("a question with no typed answer: %q", p)
	}
}

func TestSlashWord(t *testing.T) {
	for _, c := range []struct {
		text  string
		caret int
		start int
		word  string
		ok    bool
	}{
		{"/co", 3, 0, "/co", true},
		{"/compact now", 9, 0, "", false},
		{"/compact now", 3, 0, "/compact", true},
		{"fix /sk", 7, 4, "/sk", true},
		{"fix /sk now", 6, 4, "/sk", true},
		{"fix\n/sk", 7, 4, "/sk", true},
		{"fix /sk now", 4, 0, "", false}, // caret before the /
		{"fix /sk now", 11, 0, "", false},
		{"/tmp/x", 4, 0, "/tmp/x", true}, // the menu itself closes a path
		{"a/b", 3, 0, "", false},
		{"and/or", 6, 0, "", false},
		{"see https://x.io/a", 18, 0, "", false},
		{"é /ü", 4, 2, "/ü", true},
		{"", 0, 0, "", false},
	} {
		c.text = strings.ReplaceAll(c.text, "\\n", "\n")
		if s, w, ok := Slash(c.text, c.caret); ok != c.ok || (ok && (s != c.start || w != c.word)) {
			t.Errorf("Slash(%q, %d) = %d %q %v, want %d %q %v", c.text, c.caret, s, w, ok, c.start, c.word, c.ok)
		}
	}
}

// Fit leaves an accepted picture as it is and re-encodes one the daemon
// would refuse as JPEG.
func TestFit(t *testing.T) {
	p := pngOf(4, 2)
	if b, mime, err := Fit(p); err != nil || mime != "image/png" || !bytes.Equal(b, p) {
		t.Fatalf("png: %s %v", mime, err)
	}
	var gif bytes.Buffer
	gif.WriteString("GIF89a")
	if _, _, err := Fit(gif.Bytes()); err == nil {
		t.Fatal("a broken GIF fit")
	}
	big := image.NewNRGBA(image.Rect(0, 0, 3000, 1000))
	rng := rand.New(rand.NewPCG(1, 2))
	for i := range big.Pix {
		big.Pix[i] = uint8(rng.Uint32()) // noise, so the PNG is big
	}
	var b bytes.Buffer
	png.Encode(&b, big)
	if b.Len() <= maxSend {
		t.Fatalf("the noise PNG is only %d bytes", b.Len())
	}
	out, mime, err := Fit(b.Bytes())
	if err != nil || mime != "image/jpeg" || http.DetectContentType(out) != "image/jpeg" || len(out) > maxSend {
		t.Fatalf("big png: %s %d %v", mime, len(out), err)
	}
	cfg, _, _ := image.DecodeConfig(bytes.NewReader(out))
	if cfg.Width != fitSide || cfg.Height != fitSide/3 {
		t.Fatalf("fit to %dx%d", cfg.Width, cfg.Height)
	}
	if th, err := Thumb(p, 96, 128); err != nil || th.Bounds().Dx() != 96 || th.Bounds().Dy() != 48 {
		t.Fatalf("thumb %v %v", th.Bounds(), err)
	}
}

// harness draws a composer through a router, so keys and pastes reach it.
type harness struct {
	t    *testing.T
	c    Composer
	r    input.Router
	ops  op.Ops
	snap session.Snapshot
	clip []byte        // the clipboard's image
	cerr error         // what reading it fails with
	gate chan struct{} // when set, a clipboard read waits for it
	now  time.Time
	key  func(string) bool // the transcript's, nil when it takes no keys
	// answer is the transcript's typed answer to its open question, nil
	// when it takes none.
	answer func(string) bool
	old    bool // the daemon predates ChatSend How "now"
	// paths are the chat's files for @ mentions; a query matches those
	// that contain it. branch and copied are the branch chip's.
	paths  []string
	branch string
	copied []string
	// separate is a daemon that joins the queue (proto.SmartQueueLevel).
	separate bool
	// files is a daemon that saves pasted text to files
	// (proto.PastedFileLevel); reveal is the transcript's Reveal.
	files  bool
	reveal func(Source) bool
	// opts, when set, changes the composer's Env each frame.
	opts func(*Env)
}

func newHarness(t *testing.T) *harness {
	slashUsed = map[string]int{} // each test starts with nothing sent
	h := &harness{t: t, snap: session.Snapshot{SessionID: "c1", SessionState: session.StateReady}, now: time.Now()}
	h.frame()
	h.frame()
	if !h.r.Source().Focused(&h.c.ed) {
		t.Fatal("the composer did not take focus")
	}
	return h
}

func (h *harness) env() Env {
	e := h.baseEnv()
	if h.opts != nil {
		h.opts(&e)
	}
	return e
}

func (h *harness) baseEnv() Env {
	return Env{Chat: "c1", Snap: &h.snap, Width: 960, Focus: true, Images: true, Key: h.key, Answer: h.answer, Now: !h.old, Queue: !h.old, Separate: h.separate, Commands: !h.old, Steers: true,
		Branch: h.branch, Copy: func(s string) { h.copied = append(h.copied, s) }, TextFiles: h.files, Reveal: h.reveal,
		Mentions: func(q string) []string {
			var out []string
			for _, p := range h.paths {
				if strings.Contains(p, q) {
					out = append(out, p)
				}
			}
			return out
		},
		ReadImage: func(context.Context) ([]byte, error) {
			if h.gate != nil {
				<-h.gate
			}
			return h.clip, h.cerr
		}}
}

func (h *harness) frame() []any {
	h.ops.Reset()
	h.now = h.now.Add(10 * time.Millisecond)
	gtx := layout.Context{Ops: &h.ops, Source: h.r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(1000, 800)), Now: h.now}
	gtx.Constraints.Min.Y = 0
	h.c.Layout(gtx, theme.Dark(), h.env())
	h.r.Frame(&h.ops)
	return h.c.Messages()
}

func (h *harness) press(k key.Name, mods key.Modifiers) []any {
	h.r.Queue(key.Event{Name: k, Modifiers: mods, State: key.Press})
	return h.frame()
}

func (h *harness) typ(s string) {
	h.c.ed.Insert(s) // as typing does at the caret
	h.frame()
}

// paste is Ctrl+V with text on the clipboard, "" for none.
func (h *harness) paste(text string) {
	h.press("V", key.ModShortcut)
	h.r.Queue(transfer.DataEvent{Type: "application/text", Open: func() io.ReadCloser { return io.NopCloser(strings.NewReader(text)) }})
	h.frame()
}

// waitImage draws frames until the clipboard's image is in.
func (h *harness) waitImage() {
	for range 200 {
		if h.c.reading == 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
		h.frame()
	}
	h.t.Fatal("the image never came")
}

// Enter sends and Shift+Enter adds a line; a pasted image goes in as a
// token and a chip and rides along; while a turn runs Enter queues,
// Escape stops and Shift+Tab cycles the mode.
func TestComposerKeys(t *testing.T) {
	h := newHarness(t)
	if m := h.press(key.NameReturn, 0); len(m) != 0 {
		t.Fatalf("an empty box sent %v", m)
	}
	h.typ("one")
	if m := h.press(key.NameReturn, key.ModShift); len(m) != 0 || h.c.Text() != "one\n" {
		t.Fatalf("Shift+Enter: sent %v, text %q", m, h.c.Text())
	}
	h.typ("two ")
	h.clip = pngOf(8, 6)
	h.paste("")
	h.waitImage()
	if h.c.Text() != "one\ntwo [Image #1] " || len(h.c.Images()) != 1 {
		t.Fatalf("after the image paste: %q, %d images", h.c.Text(), len(h.c.Images()))
	}
	h.paste("three")
	m := h.press(key.NameReturn, 0)
	if len(m) != 1 {
		t.Fatalf("Enter sent %v", m)
	}
	s, ok := m[0].(proto.ChatSend)
	if !ok || s.Chat != "c1" || s.Text != "one\ntwo [Image #1] three" || s.How != "" || len(s.Attachments) != 1 || s.Attachments[0].MimeType != "image/png" {
		t.Fatalf("send %+v", m[0])
	}
	if h.c.Text() != "" || len(h.c.Images()) != 0 {
		t.Fatalf("the box kept %q", h.c.Text())
	}

	// Another request's refusal shows its note and leaves the box alone.
	h.c.Result(Result{Req: proto.ChatSet{Chat: "c1", Mode: ModePlan}, Message: "unsupported"}, h.now)
	if h.c.Text() != "" || h.c.note != "unsupported" {
		t.Fatalf("a refused ChatSet filled the box: %q", h.c.Text())
	}
	// A refused send comes back into the empty box.
	h.c.Result(Result{Req: s, Message: "busy"}, h.now)
	if h.c.Text() != "one\ntwo [Image #1] three" || len(h.c.Images()) != 1 || h.c.note != "busy" {
		t.Fatalf("the refused send is not back: %q", h.c.Text())
	}
	// Backspace after the token takes it whole and leaves the image on
	// the shelf, as T3 Code's chips do; the thumbnail's x then takes it.
	h.c.SetText("look [Image #1]")
	h.frame()
	h.press(key.NameDeleteBackward, 0)
	if h.c.Text() != "look " || len(h.c.Images()) != 1 {
		t.Fatalf("Backspace left %q and %d images", h.c.Text(), len(h.c.Images()))
	}
	h.c.RemoveImage(1)
	if len(h.c.Images()) != 0 {
		t.Fatal("RemoveImage left the image")
	}
	// The chip's x takes its token.
	h.paste("")
	h.waitImage()
	h.c.RemoveImage(2)
	if h.c.Text() != "look " || len(h.c.Images()) != 0 {
		t.Fatalf("removing the chip left %q", h.c.Text())
	}

	// The token goes in where Ctrl+V was pressed, even when typing goes
	// on while the image is read; Enter waits for the image.
	h.c.SetText("a ")
	h.gate = make(chan struct{})
	h.paste("")
	h.typ("b")
	if m := h.press(key.NameReturn, 0); len(m) != 0 || h.c.note == "" {
		t.Fatalf("Enter with an image on its way sent %v", m)
	}
	close(h.gate) // a closed gate never blocks; setting it to nil would race the reader
	h.waitImage()
	if h.c.Text() != "a [Image #3] b" || len(h.c.Images()) != 1 || h.c.Images()[0].Data == nil {
		t.Fatalf("after a slow read: %q", h.c.Text())
	}
	h.c.SetText("")

	h.snap.SessionState = session.StateRunning
	h.typ("later")
	if m := h.press(key.NameReturn, 0); len(m) != 1 || m[0].(proto.ChatSend).How != "queue" {
		t.Fatalf("Enter while running sent %+v", m)
	}
	if m := h.press(key.NameEscape, 0); len(m) != 1 || m[0] != (proto.ChatInterrupt{Chat: "c1"}) {
		t.Fatalf("Escape sent %+v", m)
	}
	var modes []string
	for range 3 {
		for _, m := range h.press(key.NameTab, key.ModShift) {
			modes = append(modes, m.(proto.ChatSet).Mode)
		}
	}
	if !slices.Equal(modes, []string{ModeAccept, ModePlan, ModeDefault}) {
		t.Fatalf("Shift+Tab sent %v", modes)
	}
	h.snap.SessionState = session.StateReady
	if m := h.press(key.NameEscape, 0); len(m) != 0 {
		t.Fatalf("Escape while idle sent %v", m)
	}
}

// The main button: the arrow when idle (dim with nothing typed), Stop
// while the chat works with an empty box, and Queue once there is a
// draft, a pending request counting as work.
func TestButtonOf(t *testing.T) {
	idle := &session.Snapshot{SessionState: session.StateReady}
	running := &session.Snapshot{SessionState: session.StateRunning}
	pending := &session.Snapshot{SessionState: session.StateReady, PendingApprovals: []session.Approval{{ID: "a"}}}
	for _, c := range []struct {
		name  string
		s     *session.Snapshot
		draft bool
		want  Button
	}{
		{"idle, empty", idle, false, ButtonSendOff},
		{"idle, text", idle, true, ButtonSend},
		{"running, empty", running, false, ButtonStop},
		{"running, text", running, true, ButtonQueue},
		{"request pending, text", pending, true, ButtonQueue},
	} {
		if got := ButtonOf(c.s, c.draft); got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}
}

// Queued messages: Edit takes one out of the queue and back into the
// box after the draft, its images renumbered; the x only takes it out;
// either hides the row before the chat drops it.
func TestQueuedRows(t *testing.T) {
	h := newHarness(t)
	img := base64.StdEncoding.EncodeToString(pngOf(4, 4))
	h.snap.SessionState = session.StateRunning
	h.snap.QueuedInputs = []session.QueuedInput{
		{ID: "q1", Text: "first [Image #2] and [Image #1]", Attachments: []session.Attachment{
			{ID: "image-1", Kind: "image", MimeType: "image/png", Data: img},
			{ID: "image-2", Kind: "image", MimeType: "image/png", Data: img},
		}},
		{ID: "q2", Text: "second"},
	}
	h.c.SetText("draft [Image #1]")
	h.c.draft.Add(Image{Data: []byte{1}, Mime: "image/png"})
	h.frame()
	h.c.click("qedit:q1").Click()
	m := h.frame()
	if len(m) != 1 || !reflect.DeepEqual(m[0], proto.ChatQueue{Chat: "c1", Action: "remove", ID: "q1"}) {
		t.Fatalf("Edit sent %+v", m)
	}
	if want := "draft [Image #1]\nfirst [Image #3] and [Image #2]"; h.c.Text() != want {
		t.Fatalf("pulled back %q, want %q", h.c.Text(), want)
	}
	if got := numbers(h.c.Images()); !slices.Equal(got, []int{1, 3, 2}) {
		t.Fatalf("images %v", got)
	}
	h.c.click("qrm:q2").Click()
	if m := h.frame(); len(m) != 1 || !reflect.DeepEqual(m[0], proto.ChatQueue{Chat: "c1", Action: "remove", ID: "q2"}) {
		t.Fatalf("remove sent %+v", m)
	}
	if !h.c.q.gone["q1"] || !h.c.q.gone["q2"] {
		t.Fatal("removed rows still show")
	}
	// A refused removal brings its row back.
	h.c.Result(Result{Req: proto.ChatQueue{Chat: "c1", Action: "remove", ID: "q2"}, Message: "no queued message q2"}, h.now)
	if !h.c.q.gone["q1"] || h.c.q.gone["q2"] {
		t.Fatalf("after a refused removal: %v", h.c.q.gone)
	}
	h.snap.QueuedInputs = nil
	h.frame()
	if len(h.c.q.gone) != 0 {
		t.Fatal("rows the chat dropped are still remembered")
	}
	// Enter with a draft while running queues and never interrupts.
	m = h.press(key.NameReturn, 0)
	if len(m) != 1 || m[0].(proto.ChatSend).How != "queue" {
		t.Fatalf("Enter sent %+v", m)
	}
	// Once the send lands, a later refusal does not bring it back.
	h.c.Result(Result{Req: m[0]}, h.now)
	h.c.Result(Result{Req: proto.ChatSend{Chat: "c1"}, Message: "busy"}, h.now)
	if h.c.Text() != "" {
		t.Fatalf("a landed send came back: %q", h.c.Text())
	}
}

// TestImageReadFails: a paste whose image can't be read takes its token
// out and keeps saying why, past the frame that sees the token go.
func TestImageReadFails(t *testing.T) {
	h := newHarness(t)
	h.typ("look ")
	h.cerr = errors.New("pasting an image needs xclip; install it")
	h.paste("")
	h.waitImage()
	h.frame()
	h.frame()
	if h.c.Text() != "look " || len(h.c.Images()) != 0 {
		t.Fatalf("text %q, %d images", h.c.Text(), len(h.c.Images()))
	}
	if !strings.Contains(h.c.note, "needs xclip") {
		t.Fatalf("note %q, want why the image did not attach", h.c.note)
	}
	h.typ("x")
	if h.c.note != "" {
		t.Fatalf("typing kept the note %q", h.c.note)
	}
}

// TestNoImages: a daemon too old for attachments gets a note, not a token.
func TestNoImages(t *testing.T) {
	var c Composer
	c.Reading(Env{}, func(context.Context) ([]byte, error) { return pngOf(4, 4), nil })
	if c.Text() != "" || len(c.draft.Images) != 0 || c.note == "" {
		t.Fatalf("text %q, images %d, note %q", c.Text(), len(c.draft.Images), c.note)
	}
}

// TestTranscriptKeys: a digit typed into the empty box, or Enter on it,
// goes to the transcript; one it does not take stays, and a digit after
// text is only text.
func TestTranscriptKeys(t *testing.T) {
	h := newHarness(t)
	var got []string
	h.key = func(name string) bool { got = append(got, name); return name != "5" }
	h.r.Queue(key.EditEvent{Text: "1"})
	h.frame()
	if h.c.Text() != "" {
		t.Fatalf("the box kept %q", h.c.Text())
	}
	h.press(key.NameReturn, 0)
	h.r.Queue(key.EditEvent{Text: "5"})
	h.frame()
	if h.c.Text() != "5" {
		t.Fatalf("an untaken digit left %q", h.c.Text())
	}
	h.r.Queue(key.EditEvent{Range: key.Range{Start: 1, End: 1}, Text: "2"})
	h.frame()
	if want := []string{"1", string(key.NameReturn), "5"}; !slices.Equal(got, want) || h.c.Text() != "52" {
		t.Fatalf("keys %v, text %q", got, h.c.Text())
	}
}

// TestEffortChip: model and effort share one chip ("Opus 5.6 · High", or
// the model alone when EffortsOf is nil or no effort is set), and its two-column menu holds Model
// on the left, Effort on the right, and a footer with permissions submenu,
// Copy branch (repos only) and stashed drafts button (while any exist).
func TestEffortChip(t *testing.T) {
	for e, want := range map[string]string{"": "Effort", "default": "Effort", "high": "High", "xhigh": "Extra high", "max": "Max"} {
		if got := EffortName(e); got != want {
			t.Errorf("EffortName(%q) = %q, want %q", e, got, want)
		}
	}
	for _, tc := range []struct {
		p         model.Provider
		mdl, eff  string
		wantLabel string
	}{
		{model.ProviderClaude, "claude-opus-5-6", "high", "Opus 5.6 · High"},
		{model.ProviderClaude, "claude-opus-5-6", "", "Opus 5.6"}, // no effort set: the model's default, unsaid
		{model.ProviderClaude, "claude-opus-5-6", "default", "Opus 5.6"},
		{model.ProviderClaude, "", "", "Model"},
		{model.ProviderAntigravity, "gemini-4-neon", "xhigh", "Gemini 4 Neon · Extra high"},
		{model.ProviderCodex, "gpt-6.2-sol", "high", "GPT-6.2 Sol"},
		{model.ProviderCodex, "", "", "Model"},
	} {
		if got := modelChipLabel(tc.p, tc.mdl, tc.eff); got != tc.wantLabel {
			t.Errorf("modelChipLabel(%q, %q, %q) = %q, want %q", tc.p, tc.mdl, tc.eff, got, tc.wantLabel)
		}
	}

	h := newHarness(t)
	h.snap.Provider = model.ProviderClaude
	h.branch = "ch-fix-race"
	h.c.SetStashes([]Stash{{Text: "stashed idea", At: h.now}})
	h.frame()
	h.c.modelBtn.Click()
	h.frame()
	if !h.c.menu || h.c.which != &h.c.modelBtn {
		t.Fatal("the model chip opened no two-column popover")
	}
	h.frame()
	if h.c.items["effort:max"] == nil {
		t.Fatal("the model popover omitted effort items for Claude")
	}
	if h.c.items["mode:"+ModePlan] != nil {
		t.Fatal("the permissions submenu should stay closed until its footer button is clicked")
	}

	// Pick effort from the right column: closes the menu.
	h.c.click("effort:max").Click()
	m := h.frame()
	if len(m) != 1 || !reflect.DeepEqual(m[0], proto.ChatSet{Chat: "c1", Effort: "max"}) {
		t.Fatalf("an effort pick sent %+v", m)
	}
	if h.c.menu {
		t.Fatal("the popover stayed open after an effort pick")
	}
	if got := EffortName(h.c.effort.show(deref(h.snap.Effort), h.now)); got != "Max" {
		t.Fatalf("held label %q, want Max", got)
	}
	h.snap.Effort = ptr("high")
	if got := EffortName(h.c.effort.show(deref(h.snap.Effort), h.now)); got != "High" {
		t.Fatalf("label after the chat reports %q, want High", got)
	}

	// Open permissions submenu from the footer button; bypass is omitted until allowed.
	h.c.modelBtn.Click()
	h.frame()
	h.c.menuModeBtn.Click()
	h.frame()
	if !h.c.modeSub {
		t.Fatal("footer permissions button did not open the permissions submenu")
	}
	h.frame()
	if h.c.items["mode:"+ModePlan] == nil {
		t.Fatal("the permissions submenu omitted Plan")
	}
	if h.c.items["mode:"+ModeBypass] != nil {
		t.Fatal("the permissions submenu listed bypass for a chat never in bypass")
	}
	h.c.click("mode:" + ModePlan).Click()
	m = h.frame()
	if len(m) != 1 || !reflect.DeepEqual(m[0], proto.ChatSet{Chat: "c1", Mode: ModePlan}) || h.c.menu || h.c.modeSub {
		t.Fatalf("a mode pick from the permissions submenu sent %+v, menu %v, modeSub %v", m, h.c.menu, h.c.modeSub)
	}

	// Restore a stashed draft via the footer's stashed drafts button.
	h.c.modelBtn.Click()
	h.frame()
	h.c.stashBtn.Click()
	h.frame()
	if !h.c.stashOpen() {
		t.Fatal("footer stash button did not open the stash menu")
	}
	h.frame()
	h.c.click("stash:0").Click()
	h.frame()
	if h.c.Text() != "stashed idea" || len(h.c.stash) != 0 || h.c.menu {
		t.Fatalf("stash restore from footer button: text %q, left %d, menu %v", h.c.Text(), len(h.c.stash), h.c.menu)
	}

	// Codex has no known efforts: its two-column popover omits Effort items,
	// and its footer permissions submenu still opens.
	h2 := newHarness(t)
	h2.snap.Provider = model.ProviderCodex
	h2.frame()
	h2.c.modelBtn.Click()
	h2.frame()
	h2.frame()
	for k := range h2.c.items {
		if strings.HasPrefix(k, "effort:") {
			t.Fatalf("Codex model popover listed %s", k)
		}
	}
	h2.c.menuModeBtn.Click()
	h2.frame()
	h2.frame()
	if h2.c.items["mode:"+ModePlan] == nil {
		t.Fatal("Codex permissions submenu omitted Plan")
	}
}

// TestModelMenuPickBehavior verifies that choosing a model keeps the menu open
// (both by click and by keyboard Enter) while choosing an effort closes it.
func TestModelMenuPickBehavior(t *testing.T) {
	h := newHarness(t)
	h.snap.Provider = model.ProviderClaude
	h.snap.Model = ptr("claude-opus-5-6")
	h.snap.Effort = ptr("high")
	h.frame()

	// Mouse click on a model keeps the menu open and updates the Effort preview model.
	h.c.modelBtn.Click()
	h.frame()
	h.frame()
	h.c.click("model:sonnet").Click()
	m := h.frame()
	if len(m) != 1 || !reflect.DeepEqual(m[0], proto.ChatSet{Chat: "c1", Model: "sonnet"}) {
		t.Fatalf("model click sent %+v", m)
	}
	if !h.c.modelMenuOpen() {
		t.Fatal("model click closed the menu; want it to stay open for effort pick")
	}
	if _, name := h.c.modelMenuPreview(h.env(), h.now); name != "Sonnet 5.6" {
		t.Fatalf("Effort header preview after model click = %q, want Sonnet 5.6", name)
	}

	// Mouse click on an effort closes the menu.
	h.c.click("effort:xhigh").Click()
	m = h.frame()
	if len(m) != 1 || !reflect.DeepEqual(m[0], proto.ChatSet{Chat: "c1", Effort: "xhigh"}) {
		t.Fatalf("effort click sent %+v", m)
	}
	if h.c.menu {
		t.Fatal("effort click left the menu open")
	}
}

// TestModelMenuKeyboardNavigation tests Up/Down within a column, Left/Right
// between columns, Enter picking (model keeps open, effort closes), Codex
// staying in the Model column when no efforts exist, and Escape closing the
// permissions submenu first and the main menu second.
func TestModelMenuKeyboardNavigation(t *testing.T) {
	h := newHarness(t)
	h.snap.Provider = model.ProviderClaude
	h.snap.Model = ptr("claude-opus-5-6") // index 2 ("opus")
	h.snap.Effort = ptr("high")           // index 2 ("high")
	h.snap.PermissionMode = ModeBypass    // enables bypass in permissions submenu
	h.frame()

	// Open the model menu; initial alignment is col 0 (Model), opus (index 2).
	h.c.modelBtn.Click()
	h.frame()
	if !h.c.modelMenuOpen() || h.c.mmenu.col != 0 || h.c.mmenu.modelRow != 2 {
		t.Fatalf("after open: open=%v col=%d modelRow=%d", h.c.modelMenuOpen(), h.c.mmenu.col, h.c.mmenu.modelRow)
	}

	// Down moves within Model column: opus (2) -> opus[1m] (3) -> sonnet (4),
	// updating the Effort header preview.
	h.press(key.NameDownArrow, 0)
	h.press(key.NameDownArrow, 0)
	if h.c.mmenu.col != 0 || h.c.mmenu.modelRow != 4 {
		t.Fatalf("after 2x Down: col=%d modelRow=%d, want 0, 4", h.c.mmenu.col, h.c.mmenu.modelRow)
	}
	if _, name := h.c.modelMenuPreview(h.env(), h.now); name != "Sonnet 5.6" {
		t.Fatalf("preview model = %q, want Sonnet 5.6", name)
	}

	// Up moves back to opus[1m] (3).
	h.press(key.NameUpArrow, 0)
	if h.c.mmenu.modelRow != 3 {
		t.Fatalf("after Up: modelRow=%d, want 3", h.c.mmenu.modelRow)
	}

	// Enter in Model column picks opus[1m] and KEEPS the menu open.
	m := h.press(key.NameReturn, 0)
	if len(m) != 1 || !reflect.DeepEqual(m[0], proto.ChatSet{Chat: "c1", Model: "opus[1m]"}) {
		t.Fatalf("Enter on model sent %+v", m)
	}
	if !h.c.modelMenuOpen() {
		t.Fatal("Enter on model closed the menu; want it kept open")
	}

	// Right moves to Effort column (col 1), aligned on current effort "high" (index 2).
	h.press(key.NameRightArrow, 0)
	if h.c.mmenu.col != 1 || h.c.mmenu.effortRow != 2 {
		t.Fatalf("after Right: col=%d effortRow=%d, want 1, 2", h.c.mmenu.col, h.c.mmenu.effortRow)
	}

	// Down in Effort column moves high (2) -> xhigh (3); Left returns to Model column.
	h.press(key.NameDownArrow, 0)
	if h.c.mmenu.effortRow != 3 {
		t.Fatalf("after Down in Effort: effortRow=%d, want 3", h.c.mmenu.effortRow)
	}
	h.press(key.NameLeftArrow, 0)
	if h.c.mmenu.col != 0 || h.c.mmenu.modelRow != 3 {
		t.Fatalf("after Left: col=%d modelRow=%d, want 0, 3", h.c.mmenu.col, h.c.mmenu.modelRow)
	}

	// Right back to Effort column, Up moves to medium (1) from high (2), Enter closes menu.
	h.press(key.NameRightArrow, 0)
	h.press(key.NameUpArrow, 0)
	m = h.press(key.NameReturn, 0)
	if len(m) != 1 || !reflect.DeepEqual(m[0], proto.ChatSet{Chat: "c1", Effort: "medium"}) {
		t.Fatalf("Enter on effort sent %+v", m)
	}
	if h.c.menu {
		t.Fatal("Enter on effort left the menu open")
	}

	// Escape closes permissions submenu first, then the main menu on the second Escape.
	h.c.modelBtn.Click()
	h.frame()
	h.c.menuModeBtn.Click()
	h.frame()
	if !h.c.modelMenuOpen() || !h.c.modeSub {
		t.Fatalf("want both menu and modeSub open; got menu=%v modeSub=%v", h.c.menu, h.c.modeSub)
	}
	h.press(key.NameEscape, 0)
	if !h.c.modelMenuOpen() || h.c.modeSub {
		t.Fatalf("first Escape: menu=%v modeSub=%v; want menu open, modeSub closed", h.c.menu, h.c.modeSub)
	}
	h.press(key.NameEscape, 0)
	if h.c.menu || h.c.modeSub {
		t.Fatalf("second Escape: menu=%v modeSub=%v; want both closed", h.c.menu, h.c.modeSub)
	}

	// Shift+Tab cycles permission mode without opening the menu.
	m = h.press(key.NameTab, key.ModShift)
	if len(m) != 1 || !reflect.DeepEqual(m[0], proto.ChatSet{Chat: "c1", Mode: ModeDefault}) || h.c.menu || h.c.modeSub {
		t.Fatalf("Shift+Tab sent %+v, menu=%v modeSub=%v", m, h.c.menu, h.c.modeSub)
	}

	// Codex chat has no effort settings: Right stays in Model column (col 0).
	h2 := newHarness(t)
	h2.snap.Provider = model.ProviderCodex
	h2.snap.Model = ptr("gpt-6.2-sol")
	h2.frame()
	h2.c.modelBtn.Click()
	h2.frame()
	h2.press(key.NameRightArrow, 0)
	if h2.c.mmenu.col != 0 {
		t.Fatalf("Codex Right moved to col %d, want 0", h2.c.mmenu.col)
	}
	if _, name := h2.c.modelMenuPreview(h2.env(), h2.now); name != "GPT-6.2 Sol" {
		t.Fatalf("Codex Effort header preview = %q, want GPT-6.2 Sol", name)
	}

	// Keyboard Up/Down/Enter inside the permissions submenu picks a mode and closes both.
	h.c.modelBtn.Click()
	h.frame()
	h.c.menuModeBtn.Click()
	h.frame()
	if !h.c.modeSub {
		t.Fatal("permissions submenu did not open")
	}
	h.press(key.NameDownArrow, 0) // from Default -> Accept edits
	m = h.press(key.NameReturn, 0)
	if len(m) != 1 || !reflect.DeepEqual(m[0], proto.ChatSet{Chat: "c1", Mode: ModeAccept}) || h.c.menu || h.c.modeSub {
		t.Fatalf("Enter in permissions submenu sent %+v, menu=%v modeSub=%v", m, h.c.menu, h.c.modeSub)
	}
}

// TestModelMenuKeyboardFromHaikuToOpusEffort reproduces QA item 1:
// starting on Haiku 4.5 (no efforts), Down highlights Opus and shows its
// efforts, then Right moves focus to the Effort column, Down/Up move within
// it, and Enter picks the focused row.
func TestModelMenuKeyboardFromHaikuToOpusEffort(t *testing.T) {
	h := newHarness(t)
	h.snap.Provider = model.ProviderClaude
	h.snap.Model = ptr("claude-haiku-4-5-20251001")
	h.frame()

	h.c.modelBtn.Click()
	h.frame()
	// Move Down until Opus 5.6 ("opus") is highlighted in the Model column.
	opusIdx := slices.Index(ModelsOf(model.ProviderClaude), "opus")
	for range len(ModelsOf(model.ProviderClaude)) {
		if h.c.mmenu.keyed && h.c.mmenu.modelRow == opusIdx {
			break
		}
		h.press(key.NameDownArrow, 0)
	}
	if !h.c.mmenu.keyed || h.c.mmenu.modelRow != opusIdx {
		t.Fatalf("could not reach opus (%d): keyed=%v row=%d", opusIdx, h.c.mmenu.keyed, h.c.mmenu.modelRow)
	}
	if id, name := h.c.modelMenuPreview(h.env(), h.now); id != "opus" || name != "Opus 5.6" {
		t.Fatalf("preview = (%q, %q), want (opus, Opus 5.6)", id, name)
	}

	// Right must move focus into the Effort column (col 1).
	h.press(key.NameRightArrow, 0)
	if h.c.mmenu.col != 1 {
		t.Fatalf("after Right from highlighted Opus: col=%d, want 1", h.c.mmenu.col)
	}
	// Effort column must still preview Opus (not revert to Haiku 4.5).
	if id, _ := h.c.modelMenuPreview(h.env(), h.now); id != "opus" {
		t.Fatalf("preview after Right = %q, want opus", id)
	}
	// Left returns to Model column keeping Opus highlighted, Right returns to Effort.
	h.press(key.NameLeftArrow, 0)
	if h.c.mmenu.col != 0 || h.c.mmenu.modelRow != opusIdx {
		t.Fatalf("after Left: col=%d modelRow=%d, want 0, %d", h.c.mmenu.col, h.c.mmenu.modelRow, opusIdx)
	}
	h.press(key.NameRightArrow, 0)
	if h.c.mmenu.col != 1 {
		t.Fatalf("after second Right: col=%d, want 1", h.c.mmenu.col)
	}
	// Down moves within the Effort column and Enter picks Opus + that effort.
	startRow := h.c.mmenu.effortRow
	h.press(key.NameDownArrow, 0)
	if h.c.mmenu.col != 1 || h.c.mmenu.effortRow == startRow {
		t.Fatalf("after Down in Effort: col=%d effortRow=%d (was %d)", h.c.mmenu.col, h.c.mmenu.effortRow, startRow)
	}
	wantEffort := EffortsFor(model.ProviderClaude, "opus")[h.c.mmenu.effortRow]
	m := h.press(key.NameReturn, 0)
	if h.c.menu {
		t.Fatal("Enter on effort left the menu open")
	}
	if len(m) != 1 || !reflect.DeepEqual(m[0], proto.ChatSet{Chat: "c1", Model: "opus", Effort: wantEffort}) {
		t.Fatalf("Enter on effort sent %+v, want ChatSet{Model:opus, Effort:%q}", m, wantEffort)
	}
}

// TestModelMenuMouseClickEffort reproduces QA item 2: clicking an effort row
// with real pointer events must apply that effort (and the previewed model
// when navigated via keyboard from a model without efforts) and close the menu.
func TestModelMenuMouseClickEffort(t *testing.T) {
	clickHigh := func(h *harness) []any {
		t.Helper()
		b := h.c.items["effort:high"]
		if b == nil {
			t.Fatal("effort:high clickable not laid out")
		}
		tr, ok := h.r.Source().Transform(b)
		if !ok {
			t.Fatal("effort:high has no pointer transform")
		}
		pos := tr.Transform(f32.Pt(20, 14))
		h.r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: pos})
		h.frame()
		h.r.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: pos})
		mPress := h.frame()
		h.r.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: pos})
		mRel := h.frame()
		return append(mPress, mRel...)
	}

	// Case 1: already on Opus 5.6, clicking High applies Effort: high and closes.
	h := newHarness(t)
	h.snap.Provider = model.ProviderClaude
	h.snap.Model = ptr("claude-opus-5-6")
	h.snap.Effort = ptr("medium")
	h.frame()
	h.c.modelBtn.Click()
	for range 20 {
		h.now = h.now.Add(20 * time.Millisecond)
		h.frame()
	}
	all := clickHigh(h)
	if h.c.menu {
		t.Fatal("menu stayed open after clicking High")
	}
	if len(all) != 1 || !reflect.DeepEqual(all[0], proto.ChatSet{Chat: "c1", Effort: "high"}) {
		t.Fatalf("real mouse click on High sent %+v, want ChatSet{Effort:high}", all)
	}

	// Case 2: starting on Haiku 4.5, Down highlights Opus showing its efforts,
	// then clicking High applies Opus + High and closes the menu.
	h2 := newHarness(t)
	h2.snap.Provider = model.ProviderClaude
	h2.snap.Model = ptr("claude-haiku-4-5-20251001")
	h2.frame()
	h2.c.modelBtn.Click()
	for range 20 {
		h2.now = h2.now.Add(20 * time.Millisecond)
		h2.frame()
	}
	opusIdx := slices.Index(ModelsOf(model.ProviderClaude), "opus")
	for range len(ModelsOf(model.ProviderClaude)) {
		if h2.c.mmenu.keyed && h2.c.mmenu.modelRow == opusIdx {
			break
		}
		h2.press(key.NameDownArrow, 0)
	}
	all = clickHigh(h2)
	if h2.c.menu {
		t.Fatal("menu stayed open after clicking High from previewed Opus")
	}
	if len(all) != 1 || !reflect.DeepEqual(all[0], proto.ChatSet{Chat: "c1", Model: "opus", Effort: "high"}) {
		t.Fatalf("click High from previewed Opus sent %+v, want ChatSet{Model:opus, Effort:high}", all)
	}
}

// TestManagedCodexOpensModelMenu reproduces QA item 3: a managed Codex chat
// (which has both PaneID and Managed set by the daemon) must show the model
// picker chip and open the two-column menu with "No effort settings" on the
// right in both Column and Ledger layouts.
func TestManagedCodexOpensModelMenu(t *testing.T) {
	for _, ledger := range []bool{false, true} {
		h := newHarness(t)
		h.opts = func(e *Env) { e.Ledger = ledger }
		h.snap.Provider = model.ProviderCodex
		h.snap.PaneID = "c1"
		h.snap.Managed = true
		h.snap.Model = ptr("gpt-6.2-sol")
		h.frame()

		if fixedSettings(&h.snap) {
			t.Fatalf("ledger=%v: managed Codex chat reported fixedSettings=true", ledger)
		}
		if r := h.c.anchors[&h.c.modelBtn]; r.Empty() {
			t.Fatalf("ledger=%v: managed Codex chat drew no model chip anchor (fell back to plain label)", ledger)
		}
		h.c.modelBtn.Click()
		h.frame()
		h.frame()
		if !h.c.modelMenuOpen() {
			t.Fatalf("ledger=%v: clicking model chip on managed Codex chat did not open model menu", ledger)
		}
		if EffortsFor(model.ProviderCodex, "gpt-6.2-sol") != nil {
			t.Fatalf("ledger=%v: Codex should have no effort settings", ledger)
		}
		for k := range h.c.items {
			if strings.HasPrefix(k, "effort:") {
				t.Fatalf("ledger=%v: Codex model menu rendered effort row %q", ledger, k)
			}
		}
		if h.c.items["model:"+ModelsOf(model.ProviderCodex)[0]] == nil {
			t.Fatalf("ledger=%v: Codex model menu rendered no model rows", ledger)
		}
		// Right arrow stays in Model column since there are no efforts.
		h.press(key.NameRightArrow, 0)
		if h.c.mmenu.col != 0 {
			t.Fatalf("ledger=%v: Codex Right moved to col %d, want 0", ledger, h.c.mmenu.col)
		}
	}
}

func ptr[T any](v T) *T { return &v }

// TestBypassMode: bypass reads red with a shield and its warning, default
// uses a muted circle, each mode puts its name in the tooltip, and
// Shift+Tab reaches bypass only in a chat that has run in it.
func TestBypassMode(t *testing.T) {
	th := theme.Dark()
	if ModeName(ModeBypass) != "Bypass permissions" {
		t.Errorf("label %q", ModeName(ModeBypass))
	}
	col, icon, tip := modeLook(th, ModeBypass)
	if col != th.Readable(th.Red, th.Surface) || icon != "shield" || !strings.HasPrefix(tip, "Bypass permissions: ") {
		t.Errorf("bypass looks %v %q %q", col, icon, tip)
	}
	if col, icon, tip := modeLook(th, ModeDefault); col != pickFg(th) || icon != "circle" || !strings.HasPrefix(tip, "Default ") {
		t.Errorf("default looks %v %q %q", col, icon, tip)
	}
	if col, icon, tip := modeLook(th, ModeAccept); col != th.Purple || icon != "pencil" || !strings.HasPrefix(tip, "Accept edits ") {
		t.Errorf("accept looks %v %q %q", col, icon, tip)
	}
	if col, icon, tip := modeLook(th, ModePlan); col != th.Green || icon != "map" || !strings.HasPrefix(tip, "Plan ") {
		t.Errorf("plan looks %v %q %q", col, icon, tip)
	}
	cycle := func(h *harness, n int) []string {
		var got []string
		for range n {
			m := h.press(key.NameTab, key.ModShift)
			got = append(got, m[0].(proto.ChatSet).Mode)
		}
		return got
	}
	h := newHarness(t)
	if got := cycle(h, 4); !slices.Equal(got, []string{ModeAccept, ModePlan, ModeDefault, ModeAccept}) {
		t.Fatalf("a chat never in bypass cycles %v", got)
	}
	h = newHarness(t)
	h.snap.PermissionMode = ModeBypass
	h.frame()
	if got := cycle(h, 5); !slices.Equal(got, []string{ModeDefault, ModeAccept, ModePlan, ModeBypass, ModeDefault}) {
		t.Fatalf("a chat started in bypass cycles %v", got)
	}
}

// TestTranscriptKeysOneFrame: a digit and Enter that reach the empty box
// in one frame, as when the window was idle, go to the transcript in the
// order they were pressed.
func TestTranscriptKeysOneFrame(t *testing.T) {
	h := newHarness(t)
	var got []string
	h.key = func(name string) bool { got = append(got, name); return true }
	h.r.Queue(key.EditEvent{Text: "3"}, key.Event{Name: key.NameReturn, State: key.Press})
	h.frame()
	if want := []string{"3", string(key.NameReturn)}; !slices.Equal(got, want) || h.c.Text() != "" {
		t.Fatalf("keys %v, text %q: want 3 then Enter", got, h.c.Text())
	}
}

// TestAgyChoices: an Antigravity chat's chips offer agy's models, efforts
// and modes, in the names its TUI and ACP options take.
func TestAgyChoices(t *testing.T) {
	agy := model.ProviderAntigravity
	if m := ModelsOf(agy); !slices.Contains(m, "gemini-4-neon") || slices.Contains(m, "opus") {
		t.Errorf("models %v", m)
	}
	if e := EffortsOf(agy); !slices.Equal(e, []string{"low", "medium", "high", "xhigh"}) || EffortsOf(model.ProviderCodex) != nil {
		t.Errorf("efforts %v", e)
	}
	if got := NextModeOf(agy, "plan", false); got != ModeDefault {
		t.Errorf("after plan: %q", got)
	}
	if got := NextModeOf(agy, "accept-edits", true); got != "auto" {
		t.Errorf("after accept-edits: %q", got)
	}
	for id, want := range map[string]string{"gemini-4-neon": "Gemini 4 Neon", "gemini-3.8-flash": "Gemini 3.8 Flash", "gemini-helium": "Gemini Helium", "claude-opus-5-6": "Opus 5.6"} {
		if got := ModelName(id); got != want {
			t.Errorf("ModelName(%q) = %q, want %q", id, got, want)
		}
	}
	if ModeName("accept-edits") != "Accept edits" {
		t.Error("accept-edits' label")
	}
}

// TestModeUnknown: an agy pane chat shows no mode chip until it has read
// agy's footer; other chats always show theirs.
func TestModeUnknown(t *testing.T) {
	for _, c := range []struct {
		s    session.Snapshot
		want bool
	}{
		{session.Snapshot{PaneID: "p", Provider: model.ProviderAntigravity}, true},
		{session.Snapshot{PaneID: "p", Provider: model.ProviderAntigravity, PermissionMode: "auto"}, false},
		{session.Snapshot{Provider: model.ProviderAntigravity}, false},
		{session.Snapshot{PaneID: "p", Provider: model.ProviderClaude}, false},
	} {
		if got := modeUnknown(&c.s); got != c.want {
			t.Errorf("%+v: %v", c.s, got)
		}
	}
}

// TestComposerAnswers: a draft typed while a question waits answers it on
// Enter. A draft written before the question came is queued as the
// message it was meant to be, never eaten as an answer, until an edit
// after the card came; so are a slash command, an image, Ctrl+Enter, and
// any draft while an approval waits as well.
func TestComposerAnswers(t *testing.T) {
	h := newHarness(t)
	var got []string
	h.answer = func(s string) bool { got = append(got, s); return true }
	h.key = func(string) bool { return false }
	ask := func(id string) {
		h.snap.SessionState = session.StateWaiting
		h.snap.PendingUserInputs = []session.InputRequest{{ID: id, Questions: []session.Question{{ID: "q", Options: []session.PromptOption{{Label: "Yes"}}}}}}
		h.frame()
	}
	queued := func(text string, m []any) {
		t.Helper()
		if len(m) != 1 || m[0].(proto.ChatSend).Text != text || m[0].(proto.ChatSend).How == "" {
			t.Fatalf("want %q queued, got %v (answers %q)", text, m, got)
		}
	}

	h.typ("follow up on the tests")
	ask("i1")
	if Placeholder(&h.snap) != "Pick an answer above, or type your own" || h.c.Text() != "follow up on the tests" {
		t.Fatalf("placeholder %q, box %q", Placeholder(&h.snap), h.c.Text())
	}
	queued("follow up on the tests", h.press(key.NameReturn, 0))

	h.typ("Medium")
	if m := h.press(key.NameReturn, 0); len(m) != 0 || !slices.Equal(got, []string{"Medium"}) || h.c.Text() != "" {
		t.Fatalf("typed answer: sent %v, answers %q, box %q", m, got, h.c.Text())
	}

	ask("i2") // a second card while the first one's draft is gone
	h.typ("/usr/local/bin")
	h.press(key.NameReturn, 0)
	h.typ("/compact")
	queued("/compact", h.press(key.NameReturn, 0))
	h.typ("steer it")
	if m := h.press(key.NameReturn, key.ModShortcut); len(m) != 1 || m[0].(proto.ChatSend).How != "now" {
		t.Fatalf("Ctrl+Enter: %v", m)
	}
	h.snap.PendingApprovals = []session.Approval{{ID: "a1", RequestType: session.RequestCommand}}
	h.typ("both wait")
	queued("both wait", h.press(key.NameReturn, 0))
	h.snap.PendingApprovals = nil
	h.typ("look ")
	h.clip = pngOf(4, 4)
	h.paste("")
	h.waitImage()
	if m := h.press(key.NameReturn, 0); len(m) != 1 || len(m[0].(proto.ChatSend).Attachments) != 1 {
		t.Fatalf("a draft with an image: %v", m)
	}
	if want := []string{"Medium", "/usr/local/bin"}; !slices.Equal(got, want) {
		t.Fatalf("answers %q, want %q", got, want)
	}

	// An earlier card's draft does not answer a newer card.
	h.typ("for the old one")
	ask("i3")
	queued("for the old one", h.press(key.NameReturn, 0))
	// A question that refuses the text (already sent) leaves a queued send.
	h.answer = func(string) bool { return false }
	h.typ("late")
	queued("late", h.press(key.NameReturn, 0))

	// A daemon from before ChatSend How "now" and the queue: ChatAnswer is
	// older than both, so the typed answer still goes as one.
	got, h.old = nil, true
	h.answer = func(s string) bool { got = append(got, s); return true }
	ask("i4")
	h.typ("Old daemon")
	if m := h.press(key.NameReturn, 0); len(m) != 0 || !slices.Equal(got, []string{"Old daemon"}) {
		t.Fatalf("older daemon: sent %v, answers %q", m, got)
	}
}

// TestModelMenuHoverThenEffort covers QA item 4: on a Haiku 4.5 chat, hovering
// Opus keeps Opus's efforts after the pointer leaves its row, Right enters them,
// and clicking High applies Opus with High.
func TestModelMenuHoverThenEffort(t *testing.T) {
	open := func() *harness {
		h := newHarness(t)
		h.snap.Provider = model.ProviderClaude
		h.snap.Model = ptr("claude-haiku-4-5-20251001")
		h.frame()
		h.c.modelBtn.Click()
		for range 20 {
			h.now = h.now.Add(20 * time.Millisecond)
			h.frame()
		}
		return h
	}
	move := func(h *harness, item string) f32.Point {
		t.Helper()
		b := h.c.items[item]
		if b == nil {
			t.Fatalf("%s not laid out", item)
		}
		tr, ok := h.r.Source().Transform(b)
		if !ok {
			t.Fatalf("%s has no pointer transform", item)
		}
		pos := tr.Transform(f32.Pt(20, 14))
		h.r.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: pos})
		h.frame()
		h.frame()
		return pos
	}

	h := open()
	move(h, "model:opus")
	h.press(key.NameRightArrow, 0)
	if h.c.mmenu.col != 1 {
		t.Fatalf("Right after hovering Opus: col=%d, want 1", h.c.mmenu.col)
	}

	h = open()
	move(h, "model:opus")
	pos := move(h, "effort:high")
	if id, _ := h.c.modelMenuPreview(h.env(), h.now); id != "opus" {
		t.Fatalf("preview after leaving Opus = %q, want opus", id)
	}
	h.r.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: pos})
	m := h.frame()
	h.r.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: pos})
	m = append(m, h.frame()...)
	if h.c.menu {
		t.Fatal("menu stayed open after clicking High")
	}
	if len(m) != 1 || !reflect.DeepEqual(m[0], proto.ChatSet{Chat: "c1", Model: "opus", Effort: "high"}) {
		t.Fatalf("click on High sent %+v, want ChatSet{Model:opus, Effort:high}", m)
	}
}

// TestModeLabel: a permission mode other than the default says its name
// beside its icon, Bypass above all; the default says nothing.
func TestModeLabel(t *testing.T) {
	for m, want := range map[string]string{ModeDefault: "", "": "", ModeBypass: "Bypass", ModePlan: "Plan", ModeAccept: "Accept edits"} {
		if got := modeLabel(m); got != want {
			t.Errorf("modeLabel(%q) = %q, want %q", m, got, want)
		}
	}
}
