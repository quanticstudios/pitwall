package chatin

import (
	"context"
	"image"
	"image/color"
	"io"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"gioui.org/f32"
	"gioui.org/font"
	"gioui.org/gesture"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/io/transfer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/ui/anim"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// Composer is a desktop chat's send box: a card under the transcript with
// the draft, its pasted images, and a row with the permission mode, the
// model and effort, the stash, the context meter and Send or Stop. Enter
// sends, or queues while the agent works ([chat] follow_up), Ctrl+Enter
// does the other follow-up, Shift+Enter adds a line ([chat] send_key
// swaps Enter and Ctrl+Enter), Up and Down recall sent prompts, Ctrl+S
// stashes the draft, Alt+Up edits the newest queued message,
// Ctrl+Shift+Enter sends the oldest now, Shift+Tab cycles the mode,
// Escape stops the turn. Keep one per chat and its draft survives tab
// switches.
type Composer struct {
	ed    widget.Editor
	draft Draft
	// typedFor is the question the draft was last edited under, "" for
	// none: only a draft typed while a question shows answers it.
	typedFor string
	// dismissed is the suggestion Escape dismissed.
	dismissed string

	sendBtn, stopBtn  widget.Clickable // the main button, and the quiet Stop beside Queue
	attachBtn         widget.Clickable // Ledger's round + attach button
	modeBtn, modelBtn widget.Clickable
	effortBtn         widget.Clickable
	meterBtn          widget.Clickable // the context meter, for its hover card
	q                 queueState
	mention           mentionState
	slash             SlashMenu
	branch            branchChip
	rm                map[int]*widget.Clickable // per image, its remove x
	parts             map[string]*partUI        // per part's token, its card's controls
	confirm           int                       // the image whose removal asks first, 0 for none
	keepB, dropB      widget.Clickable          // the question's Keep and Remove
	comment           widget.Editor             // a quote's comment while editing is set
	editing           string                    // the quote whose comment is open, by token
	editHad           bool                      // the comment field has had the keys
	inline            bool                      // the next paste goes in as text, as Ctrl+Shift+V asks
	files             bool                      // the daemon takes pasted text as files (Env.TextFiles)
	hov               map[int]*gesture.Hover    // per image, the pointer on its thumbnail
	side              int                       // a thumbnail's side in pixels, as the last frame drew it
	items             map[string]*widget.Clickable
	menu              bool                                  // a popover is open
	which             *widget.Clickable                     // the control whose popover is open or fading out
	popT              anim.Value                            // its fade and scale in, 0 to 1
	scrim, pop        int                                   // the popover's click-outside and own tags
	anchors           map[*widget.Clickable]image.Rectangle // each picker chip's rect in the card
	barY              int                                   // the control row's top in the card
	cardSize          image.Point
	hover             map[*widget.Clickable]time.Time
	tipSeen           time.Time // the last frame a tooltip showed

	reading int            // clipboard or dropped images on their way
	reads   chan imageRead // their results, read on the UI goroutine
	note    string         // why the last image or send failed
	noteOK  bool           // note is news, not a failure: drawn quiet
	noteAt  string         // the text when an image's note went up: taking its token out is no edit that clears it
	last    *sent          // the last send, until it is answered
	rewind  *rewinding     // a rewind sent, whose prompt fills the box once it succeeds
	hist    recall         // the sent prompt Up put in the box
	qedit   queueEdit      // the queued message Alt+Up put in the box

	stash      []Stash // the chat's stashed drafts, newest first
	stashSet   bool    // SetStashes gave them
	stashDirty bool    // changed since StashChanged
	stashSel   int     // the menu's highlighted row
	stashBtn   widget.Clickable
	recapBtn   widget.Clickable // the cache line's Restart from recap

	mode, model, effort held
	bypass              bool // the chat has run in bypass permissions, so Shift+Tab may go back to it
	out                 []any
	inited              bool
}

// Env is what a chat gives its composer each frame.
type Env struct {
	Chat  string
	Snap  *session.Snapshot
	Width unit.Dp // the column the card is centered in
	// Gutter is Ledger's time and name gutter width, which the card's
	// column leaves room for beside it, as the transcript's does.
	Gutter unit.Dp
	Focus  bool // take key focus: nothing else in the window holds it
	// Images is whether the daemon takes image attachments. ReadImage
	// reads the clipboard's image off the UI goroutine, and Invalidate
	// redraws the window once it is in.
	Images     bool
	ReadImage  func(context.Context) ([]byte, error)
	Invalidate func()
	// Key, when set, offers a digit typed into the empty box, or Enter on
	// it, to the transcript's pending request; true when it took the key.
	Key func(name string) bool
	// Esc, when set, takes Escape before it stops the turn; true when it
	// closed something, as the transcript's side panel.
	Esc func() bool
	// Answer, when set, takes a sent draft as the typed answer to the
	// transcript's open question; true when a question took it.
	Answer func(text string) bool
	// Now is whether the daemon takes ChatSend How "now" (proto.ChatNowLevel);
	// Ctrl+Enter sends "steer" to one that does not.
	Now bool
	// Queue is whether the daemon takes every queue action on this chat
	// (proto.QueueLevel): without it a queued row has Edit and Remove only.
	Queue bool
	// Separate is whether it takes queue actions separate and together
	// (proto.SmartQueueLevel), and joins the queue into one prompt.
	Separate bool
	// Steers is whether Send now goes into the running turn; without it
	// the daemon stops the turn and sends the message first.
	Steers bool
	// Mentions is the chat's project's files and folders that match an @
	// word's query, best first; nil while they are listed, and Mentions
	// itself nil where the files can't be listed.
	Mentions func(query string) []string
	// Commands is whether the daemon sends the chat's slash commands
	// (proto.SlashLevel); without them the / menu says so.
	Commands bool
	// Branch is the git branch the chat's folder is on, "" outside a
	// repo; Copy puts text on the clipboard.
	Branch string
	Copy   func(string)
	// TextFiles is whether the daemon saves pasted text to a file the
	// agent reads (proto.PastedFileLevel): a big paste then goes as one.
	TextFiles bool
	// Reveal scrolls the transcript to a quote's source and flashes it;
	// false when the transcript no longer has it.
	Reveal func(Source) bool
	// History is the chat's prompts, oldest first, for Up and Down to
	// recall (Recallable picks them); nil where there are none. It runs on
	// those keys alone. Full reads a cut prompt whole, which a later
	// History holds.
	History func() []Sent
	Full    func(item string)
	// Steer is [chat] follow_up = "steer": the send key steers a working
	// agent and Ctrl+Enter queues; without it the send key queues and
	// Ctrl+Enter steers. CtrlEnter is send_key = "ctrl+enter".
	Steer, CtrlEnter bool
	// Join is whether the daemon takes ChatSend.Join (proto.JoinLevel): a
	// steer then takes the chat's queue along, ahead of the draft.
	Join bool
	// QueueEditMods are the modifiers that with Up edit the newest queued
	// message: Alt, or Alt+Shift where the window keeps Alt+Up; 0 is Alt.
	QueueEditMods key.Modifiers
	// Suggest is a predicted next prompt: the empty box shows it muted in
	// place of the placeholder, Tab fills it in and Escape dismisses it.
	Suggest string
	// Ledger draws the floating composer card and quiet status line under it.
	Ledger bool
	// CacheExpires is when a Claude Code chat's prompt cache runs out,
	// zero when unknown; CacheHour marks the one-hour cache. Recap offers
	// Restart from recap (proto.CacheRecap) once it ran out.
	CacheExpires time.Time
	CacheHour    bool
	Recap        bool
}

type imageRead struct {
	n    int // the image's number in the draft
	data []byte
	err  error
}

// sent is a send kept for a moment, to bring back if the daemon refuses
// it.
type sent struct {
	text  string
	draft Draft
	picks []string
	at    time.Time
}

// held is a pick the composer shows before the chat reports it: the
// value, the chat's value when picked, and how long it holds.
type held struct {
	v, from string
	until   time.Time
}

const holdFor = 5 * time.Second

func (h *held) show(cur string, now time.Time) string {
	if h.v != "" && (cur != h.from || now.After(h.until)) {
		*h = held{}
	}
	if h.v != "" {
		return h.v
	}
	return cur
}

// maxImages is the daemon's limit of attachments to one message.
const maxImages = 8

// Messages returns the proto messages to send since the last call:
// ChatSend, ChatInterrupt and ChatSet.
func (c *Composer) Messages() []any {
	m := c.out
	c.out = nil
	return m
}

// Text is the draft's text, tokens included.
func (c *Composer) Text() string { return unglue(c.ed.Text()) }

// Selected reports whether part of the draft is selected.
func (c *Composer) Selected() bool { return c.ed.SelectionLen() > 0 }

// Deselect drops the draft's selection, the caret where it was.
func (c *Composer) Deselect() { c.ed.ClearSelection() }

// SetText replaces the draft's text, the caret at its end.
func (c *Composer) SetText(s string) {
	c.ed.SetText(glue(s))
	c.ed.SetCaret(c.ed.Len(), c.ed.Len())
	c.draft.Sync(s)
	if s == "" {
		c.slash.ResetPicks()
	}
}

// Images is the draft's images in token order.
func (c *Composer) Images() []Image { return c.draft.Ordered(c.Text()) }

// Parts is the draft's quotes, terminal excerpts and pasted texts in
// token order.
func (c *Composer) Parts() []Part { return c.draft.ordered(c.Text()) }

// Slash is the /word the caret is in, which the / menu completes, and
// its rune index.
func (c *Composer) Slash() (int, string, bool) {
	_, end := c.ed.Selection()
	return Slash(c.Text(), end)
}

// Result is the daemon's answer to one of the window's Chat* requests:
// the request, and why it was refused, "" when it went through. Note is
// what a request that went through says, as where a rewind kept the files.
type Result struct {
	Req     any
	Message string
	Note    string
}

// rewinding is a rewind sent: its turn and the prompt it goes back to.
type rewinding struct {
	turn, text string
	atts       []session.Attachment
}

// AwaitRewind puts text and atts, the prompt and attachments a rewind to
// turn goes back to, in the box once the daemon says the rewind went
// through, under any draft, which stays; a refused one leaves the box as
// it is.
func (c *Composer) AwaitRewind(turn, text string, atts []session.Attachment) {
	c.rewind = &rewinding{turn, text, atts}
}

// Result takes the daemon's answer to a request at now. A refusal shows
// its message. A ChatSend refused within moments, with the box still
// empty, comes back into the box, a refused queue removal brings its
// row back, and a rewind that went through puts its prompt in the box.
func (c *Composer) Result(r Result, now time.Time) {
	if r.Message != "" {
		c.note, c.noteOK = r.Message, false
	}
	switch m := r.Req.(type) {
	case proto.ChatRewind:
		if w := c.rewind; w != nil && w.turn == m.Turn {
			if r.Message == "" {
				c.PullBack(session.QueuedInput{Text: w.text, Attachments: w.atts})
				if r.Note != "" {
					c.note, c.noteAt, c.noteOK = r.Note, c.Text(), true
				}
			}
			c.rewind = nil
		}
	case proto.ChatSend:
		if l := c.last; r.Message != "" && l != nil && now.Sub(l.at) < holdFor && c.ed.Len() == 0 && len(c.draft.Images) == 0 {
			c.draft = l.draft
			c.SetText(l.text)
			c.slash.picks = slices.Clone(l.picks)
		}
		if r.Message != "" { // refused: the queue stays as the chat lists it
			for _, id := range c.q.joined {
				delete(c.q.gone, id)
			}
			c.q.pending = nil
		}
		c.last, c.q.joined = nil, nil
	case proto.ChatQueue:
		if r.Message != "" {
			delete(c.q.gone, m.ID)
		}
	}
}

// AddImage puts picture b at the caret as an [Image #N] token, with its
// chip above the text, or notes why it can't.
func (c *Composer) AddImage(b []byte) {
	if c.attached() >= maxImages {
		c.note, c.noteOK = "A message takes 8 images at most", false
		return
	}
	c.ed.Insert(glue(c.draft.Add(Image{})) + " ")
	c.fill(c.draft.last, b, nil)
}

// fill gives pending image n its picture, or takes it and its token out
// with a note saying why. An image whose token went meanwhile is dropped.
func (c *Composer) fill(n int, b []byte, err error) {
	i := slices.IndexFunc(c.draft.Images, func(im Image) bool { return im.N == n })
	if i < 0 {
		return
	}
	var data []byte
	var mime string
	var thumb *image.NRGBA
	if err == nil {
		data, mime, err = Fit(b)
	}
	side := c.thumbSide()
	if err == nil {
		thumb, err = Cover(data, side)
	}
	if err != nil {
		c.RemoveImage(n)
		c.note, c.noteAt, c.noteOK = "Can't attach the image: "+err.Error(), c.Text(), false
		return
	}
	c.note, c.noteOK = "", false
	c.draft.Images[i] = Image{N: n, Data: data, Mime: mime, Thumb: paint.NewImageOp(thumb), side: side}
}

// waiting reports whether an image in the draft is still on its way.
func (c *Composer) waiting() bool {
	return slices.ContainsFunc(c.draft.Images, func(im Image) bool { return im.Data == nil })
}

// Reading puts a token for an image at the caret now and reads the
// image off the UI goroutine; a later frame fills it in. Without
// env.Images it only notes that the daemon takes no images.
func (c *Composer) Reading(env Env, read func(context.Context) ([]byte, error)) {
	if !env.Images {
		c.note, c.noteOK = "Update the daemon to send images", false
		return
	}
	if c.reads == nil {
		c.reads = make(chan imageRead, maxImages)
	}
	if c.attached() >= maxImages || c.reading >= maxImages {
		c.note, c.noteOK = "A message takes 8 images at most", false
		return
	}
	c.ed.Insert(glue(c.draft.Add(Image{})) + " ")
	n := c.draft.last
	c.reading++
	inval := env.Invalidate
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		b, err := read(ctx)
		c.reads <- imageRead{n, b, err}
		if inval != nil {
			inval()
		}
	}()
}

// RemoveImage drops image n and its token from the draft.
func (c *Composer) RemoveImage(n int) {
	if s, e := TokenSpan(c.Text(), n); s >= 0 {
		c.ed.SetCaret(s, e)
		c.ed.Insert("")
	}
	c.draft.Images = slices.DeleteFunc(c.draft.Images, func(im Image) bool { return im.N == n })
}

// Button is what the composer's main button shows and does.
type Button uint8

const (
	ButtonSendOff Button = iota // idle and empty: a dim arrow that does nothing
	ButtonSend                  // idle with a draft: the arrow, which sends
	ButtonStop                  // working and empty: the square, which stops the turn
	ButtonQueue                 // working with a draft: Queue, with a quiet Stop beside it
	ButtonSteer                 // working with a draft the send key steers: Steer, with Stop beside it
	ButtonSave                  // editing a queued message: Save
)

// ButtonOf is the main button for a chat with s and a draft or none.
// A pending request counts as working: a message then queues.
func ButtonOf(s *session.Snapshot, draft bool) Button {
	working := s.Busy() || Pending(s)
	switch {
	case working && draft:
		return ButtonQueue
	case working:
		return ButtonStop
	case draft:
		return ButtonSend
	}
	return ButtonSendOff
}

// button is the main button now: ButtonOf, Steer where the send key
// steers, Save while a queued message is edited.
func (c *Composer) button(env Env) Button {
	b := ButtonOf(env.Snap, c.hasDraft())
	switch {
	case c.qedit.id != "":
		return ButtonSave
	case b == ButtonQueue && followUp(env, c.sendText(env, c.Text()), false) != "queue":
		return ButtonSteer
	}
	return b
}

// sendText prepends explicitly picked mid-text /skills for leading-only
// providers (Antigravity and Claude Code), using only the snapshot's own
// command list.
func (c *Composer) sendText(env Env, text string) string {
	if env.Snap == nil || len(env.Snap.Commands) == 0 {
		return text
	}
	return c.slash.Apply(env.Snap.Provider, env.Snap.Commands, singleLeadingSkill(env.Snap), text)
}

func (c *Composer) hasDraft() bool {
	return strings.TrimSpace(c.Text()) != "" || len(c.draft.Images) > 0
}

// PullBack puts queued message q back in the box, after any draft, its
// images renumbered into the draft.
func (c *Composer) PullBack(q session.QueuedInput) { c.pull(q.Text, q.Attachments, nil, "\n") }

// toggle opens b's popover, or closes it when it is the one open.
func (c *Composer) toggle(now time.Time, b *widget.Clickable) {
	open := !c.menu || c.which != b
	c.which = b
	c.setMenu(now, open)
}

// CloseMenu closes an open popover at once, as when the composer is no
// longer drawn: its tab or pane went out of view.
func (c *Composer) CloseMenu() {
	if c.menu {
		c.menu = false
		c.popT.Set(time.Now(), 0, 0)
	}
}

// setMenu opens or closes the popover: 150 ms in, 100 ms out.
func (c *Composer) setMenu(now time.Time, open bool) {
	c.menu = open
	if open {
		c.popT.Set(now, 1, anim.Dialog)
	} else {
		c.popT.Set(now, 0, anim.Fade)
	}
}

// submit sends the draft; to a working agent it queues or steers as
// followUp says, other for the other follow-up's key. A steer takes the
// queue along ahead of the draft (joins), and so does the steer key while
// idle; on an empty box the steer key sends the queue alone.
func (c *Composer) submit(env Env, at time.Time, other bool) {
	text := c.Text()
	imgs := c.draft.Ordered(text)
	if strings.TrimSpace(text) == "" && len(imgs) == 0 {
		c.steerQueue(env, at, other)
		return
	}
	if c.waiting() {
		c.note, c.noteOK = "Wait for the image to attach", false
		return
	}
	if len(imgs) == 0 && len(c.draft.Parts) == 0 && !other && env.Answer != nil && asking(env.Snap) && c.typedFor == asked(env.Snap) && !SlashCommand(text) && env.Answer(text) {
		c.note, c.noteOK = "", false
		c.ed.SetText("")
		c.draft.Clear()
		return
	}
	out := c.sendText(env, c.draft.Expand(text))
	if n := utf8.RuneCountInString(out); n > MessageLimit {
		c.note, c.noteOK = "The message is "+itoa(n)+" characters, over "+itoa(MessageLimit)+": shorten it or send it in parts", false
		return
	}
	atts := append(Attachments(imgs), c.draft.Pasted(text)...)
	if len(atts) > maxImages {
		c.note, c.noteOK = "A message takes 8 attachments at most: remove some", false
		return
	}
	m := proto.ChatSend{Chat: env.Chat, Text: out, Attachments: atts}
	working := env.Snap.Busy() || Pending(env.Snap)
	if working {
		m.How = followUp(env, out, other)
	}
	note := ""
	switch {
	case m.How == "queue" && steering(env, other) && !env.Steers:
		note = "This agent takes nothing mid-turn: queued, it goes when the turn ends"
		c.queuedNow(m, at)
	case m.How == "queue":
		c.queuedNow(m, at)
	case joins(env, out, other):
		m.Join = true
		c.takeQueue(env, at)
	}
	c.out = append(c.out, m)
	c.recordUsed(env, text)
	kept := c.draft
	kept.Images = imgs
	c.last = &sent{text: text, draft: kept, picks: slices.Clone(c.slash.picks), at: at}
	c.note, c.noteOK, c.hist = note, note != "", recall{}
	c.ed.SetText("")
	c.draft.Clear()
	c.slash.ResetPicks()
	c.editing, c.confirm = "", 0
}

// recordUsed counts the commands or skills in text that will run, so
// SlashMatches ranks them first next time.
func (c *Composer) recordUsed(env Env, text string) {
	if env.Snap == nil || len(env.Snap.Commands) == 0 {
		return
	}
	cmds := env.Snap.Commands
	p := env.Snap.Provider
	seen := map[string]bool{}
	bump := func(name string) {
		if !seen[name] {
			seen[name] = true
			slashUsed[name]++ // SlashMatches ranks by name, so an alias counts for it
		}
	}
	if _, _, tok, ok := leadingSlash(text); ok {
		if cmd, found := matchCommand(tok[1:], cmds); found && (p != model.ProviderCodex || !isSkill(cmd)) {
			bump(cmd.Name)
		}
		if p != model.ProviderCodex {
			return
		}
	}
	if p == model.ProviderCodex {
		for _, cmd := range cmds {
			if !isSkill(cmd) {
				continue
			}
			skillSpans(text, "$"+cmd.Name, func(int, int) { bump(cmd.Name) })
		}
		return
	}
	for _, name := range c.slash.ActivePicks(p, cmds, singleLeadingSkill(env.Snap), text) {
		bump(name)
	}
}

// steerQueue runs the steer key on an empty box: what is queued goes now
// as one message, into the running turn, or as a turn while idle. To an
// agent that takes nothing mid-turn it stays queued, with a note.
func (c *Composer) steerQueue(env Env, now time.Time, other bool) {
	if !steering(env, other) || !env.Join {
		return
	}
	if len(joinable(c.stripQueue(env.Snap, now))) == 0 {
		if other || env.CtrlEnter { // a plain Enter on an empty box says nothing
			c.note, c.noteOK = "Nothing queued to steer", false
		}
		return
	}
	m := proto.ChatSend{Chat: env.Chat, Join: true}
	if env.Snap.Busy() || Pending(env.Snap) {
		if m.How = followUp(env, "", other); m.How == "queue" {
			c.note, c.noteOK = "This agent takes nothing mid-turn: the queue goes when the turn ends", true
			return
		}
	}
	c.takeQueue(env, now)
	c.out = append(c.out, m)
	c.note, c.noteOK = "", false
}

// cycleMode moves the mode on from what the chat shows.
func (c *Composer) cycleMode(env Env, now time.Time) {
	if fixedSettings(env.Snap) {
		return
	}
	cur := ModeOf(env.Snap)
	next := NextModeOf(env.Snap.Provider, c.mode.show(cur, now), c.bypass)
	c.mode = held{next, cur, now.Add(holdFor)}
	c.out = append(c.out, proto.ChatSet{Chat: env.Chat, Mode: next})
}

// modeUnknown reports an Antigravity pane chat that has not read agy's
// mode from its footer yet: its chip waits rather than say Default.
func modeUnknown(s *session.Snapshot) bool {
	return s != nil && s.PaneID != "" && s.Provider == model.ProviderAntigravity && s.PermissionMode == ""
}

// fixedSettings reports a chat whose model, effort and mode the composer
// cannot set: a Codex pane chat's are Codex's TUI's.
func fixedSettings(s *session.Snapshot) bool {
	return s != nil && s.PaneID != "" && s.Provider == model.ProviderCodex
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func (c *Composer) click(key string) *widget.Clickable {
	if c.items == nil {
		c.items = map[string]*widget.Clickable{}
	}
	b := c.items[key]
	if b == nil {
		b = new(widget.Clickable)
		c.items[key] = b
	}
	return b
}

// events takes this frame's keys, pastes and clicks, before the editor
// sees them.
func (c *Composer) events(gtx layout.Context, env Env) {
	ed := &c.ed
	for {
		select {
		case r := <-c.reads:
			c.reading--
			c.fill(r.n, r.data, r.err)
			continue
		default:
		}
		break
	}
	for {
		// A paste: text goes in as it is; no text means an image, as in a pane.
		ev, ok := gtx.Event(transfer.TargetFilter{Target: ed, Type: "application/text"})
		if !ok {
			break
		}
		de, ok := ev.(transfer.DataEvent)
		if !ok {
			continue
		}
		rd := de.Open()
		b, _ := io.ReadAll(rd)
		rd.Close()
		switch {
		case len(b) > 0:
			c.paste(env, string(b))
		case env.ReadImage != nil:
			c.Reading(env, env.ReadImage)
		}
	}
	c.queueEditGone(env)
	c.recallWhole(env)
	c.keyEvents(gtx, env)
	c.others(gtx, env)
}

// keyEvents takes the composer's own keys. others runs it again last, so
// the keys it asks for next frame follow what the frame changed: Gio
// routes a key by the filters of the frame before.
func (c *Composer) keyEvents(gtx layout.Context, env Env) {
	ed := &c.ed
	qmods := env.QueueEditMods
	if qmods == 0 {
		qmods = key.ModAlt
	}
	for {
		start, end := ed.Selection()
		fs := []event.Filter{
			key.Filter{Focus: ed, Name: key.NameEscape},
			key.Filter{Focus: ed, Name: key.NameTab, Required: key.ModShift},
			key.Filter{Focus: ed, Name: key.NameReturn, Required: key.ModShortcut},
			key.Filter{Focus: ed, Name: key.NameEnter, Required: key.ModShortcut},
			key.Filter{Focus: ed, Name: "V", Required: key.ModShortcut | key.ModShift},
			key.Filter{Focus: ed, Name: key.NameReturn, Required: key.ModShortcut | key.ModShift},
			key.Filter{Focus: ed, Name: key.NameEnter, Required: key.ModShortcut | key.ModShift},
			key.Filter{Focus: ed, Name: "S", Required: key.ModCtrl},
		}
		if c.stashOpen() {
			for _, n := range []key.Name{key.NameUpArrow, key.NameDownArrow, key.NameReturn, key.NameEnter, key.NameDeleteForward} {
				fs = append(fs, key.Filter{Focus: ed, Name: n})
			}
			fs = append(fs, key.Filter{Focus: ed, Name: key.NameDeleteBackward, Required: key.ModCtrl})
		}
		if up, down := c.recallKeys(env); up {
			fs = append(fs, key.Filter{Focus: ed, Name: key.NameUpArrow})
			if down {
				fs = append(fs, key.Filter{Focus: ed, Name: key.NameDownArrow})
			}
		} else if down {
			fs = append(fs, key.Filter{Focus: ed, Name: key.NameDownArrow})
		}
		if start == 0 && end == 0 && c.qedit.id == "" && !c.arrowsTaken() && len(c.shownQueue(env.Snap, gtx.Now)) > 0 {
			fs = append(fs, key.Filter{Focus: ed, Name: key.NameUpArrow, Required: qmods})
		}
		// A token right before the caret goes whole on Backspace, and on a
		// word delete with only spaces after it.
		tok, word := -1, -1
		if t := []rune(c.Text()); start == end && end <= len(t) {
			tok = c.draft.TokenBefore(string(t), end)
			k := end
			for k > 0 && t[k-1] == ' ' {
				k--
			}
			if word = c.draft.TokenBefore(string(t), k); word < 0 {
				word = c.mentionBefore(string(t), k)
			}
		}
		if t := c.Text(); tok < 0 && start == end {
			tok = c.mentionBefore(t, end)
		}
		if tok >= 0 {
			fs = append(fs, key.Filter{Focus: ed, Name: key.NameDeleteBackward})
		}
		if c.suggestion(env) != "" {
			fs = append(fs, key.Filter{Focus: ed, Name: key.NameTab})
		}
		if c.mention.open() || c.slash.open() {
			for _, n := range []key.Name{key.NameUpArrow, key.NameDownArrow, key.NameTab, key.NameReturn, key.NameEnter} {
				fs = append(fs, key.Filter{Focus: ed, Name: n})
			}
		}
		if ed.Len() == 0 && len(c.draft.Images) == 0 && env.Key != nil && asked(env.Snap) != "" && !c.arrowsTaken() {
			fs = append(fs, key.Filter{Focus: ed, Name: key.NameLeftArrow}, key.Filter{Focus: ed, Name: key.NameRightArrow})
		}
		if word >= 0 {
			fs = append(fs, key.Filter{Focus: ed, Name: key.NameDeleteBackward, Required: key.ModCtrl},
				key.Filter{Focus: ed, Name: key.NameDeleteBackward, Required: key.ModAlt})
		}
		ev, ok := gtx.Event(fs...)
		if !ok {
			break
		}
		e, ok := ev.(key.Event)
		if !ok || e.State != key.Press {
			continue
		}
		if c.stashOpen() && (e.Modifiers == 0 && e.Name != key.NameDeleteBackward || e.Name == key.NameDeleteBackward && e.Modifiers == key.ModCtrl) {
			c.stashMenuKey(gtx.Now, e)
			continue
		}
		if c.slash.open() && e.Modifiers == 0 && e.Name != key.NameDeleteBackward {
			c.slash.key(gtx, &c.ed, c.Text(), e)
			continue
		}
		if c.slash.note != "" && e.Modifiers == 0 && e.Name == key.NameEscape {
			c.slash.shut, c.slash.note = c.Text(), ""
			continue
		}
		if c.mention.open() && e.Modifiers == 0 && e.Name != key.NameDeleteBackward {
			c.mentionKey(gtx, e)
			continue
		}
		switch e.Name {
		case "V":
			c.pasteInline(gtx)
		case key.NameEscape:
			switch {
			case c.confirm != 0:
				c.confirm = 0
			case c.menu:
				c.setMenu(gtx.Now, false)
			case c.qedit.id != "":
				c.cancelQueued()
			case c.recalling():
				k := c.hist.keep
				c.hist = recall{}
				c.bringBack(k)
			case c.suggestion(env) != "":
				c.dismissed = env.Suggest
			case env.Esc != nil && env.Esc(): // the transcript closed its side panel
			case env.Snap.Busy():
				c.out = append(c.out, proto.ChatInterrupt{Chat: env.Chat})
			}
		case key.NameTab:
			if sug := c.suggestion(env); e.Modifiers == 0 && sug != "" {
				ed.SetText(sug)
				n := ed.Len()
				ed.SetCaret(n, n)
				c.draft.Sync(c.Text())
				break
			}
			c.cycleMode(env, gtx.Now)
		case key.NameReturn, key.NameEnter:
			switch {
			case e.Modifiers&key.ModShift != 0: // with send_key ctrl+enter, the other follow-up: with a draft, or on an empty box when it steers the queue
				if env.CtrlEnter && c.qedit.id == "" && (c.hasDraft() || steering(env, true) && env.Join) {
					c.submit(env, gtx.Now, true)
				} else {
					c.steerOldest(env, gtx.Now)
				}
			case c.qedit.id != "":
				c.saveQueued(env)
			default:
				c.submit(env, gtx.Now, !env.CtrlEnter)
			}
		case "S":
			c.stashKey(gtx.Now)
		case key.NameUpArrow:
			if e.Modifiers != 0 {
				c.editQueued(env, gtx.Now)
			} else {
				c.recallStep(env, true)
			}
		case key.NameDownArrow:
			c.recallStep(env, false)
		case key.NameLeftArrow, key.NameRightArrow:
			if e.Modifiers == 0 && env.Key != nil {
				env.Key(string(e.Name))
			}
		case key.NameDeleteBackward:
			if e.Modifiers != 0 {
				tok = word
			}
			ed.SetCaret(tok, end)
			ed.Insert("")
			c.draft.Sync(c.Text())
		}
	}
}

// others takes the editor's events and the clicks, after the composer's
// keys, then the keys again.
func (c *Composer) others(gtx layout.Context, env Env) {
	ed := &c.ed
	empty := ed.Len() == 0 && len(c.draft.Images) == 0
	for {
		ev, ok := ed.Update(gtx)
		if !ok {
			break
		}
		switch ev.(type) {
		case widget.SubmitEvent:
			// A digit typed in the same frame goes first: 1 then Enter picks,
			// then submits, in the order they were pressed.
			if t := c.Text(); empty && env.Key != nil && len(t) == 1 && t >= "1" && t <= "9" && env.Key(t) {
				ed.SetText("")
			}
			if empty && env.Key != nil && env.Key(string(key.NameReturn)) {
				break
			}
			switch {
			case env.CtrlEnter:
				ed.Insert("\n")
			case c.qedit.id != "":
				c.saveQueued(env)
			default:
				c.submit(env, gtx.Now, false)
			}
		case widget.ChangeEvent:
			c.draft.Sync(c.Text())
			c.typedFor = asked(env.Snap)
			if !c.waiting() && c.Text() != c.noteAt {
				c.note, c.noteAt = "", ""
			}
		}
	}
	if t := c.Text(); empty && env.Key != nil && len(t) == 1 && t >= "1" && t <= "9" && env.Key(t) {
		ed.SetText("")
	}
	c.mentionClicks(gtx)
	c.mentionUpdate(gtx, env)
	c.slash.clicks(gtx, &c.ed, c.Text())
	c.slashUpdate(env)
	c.branchEvents(gtx, env)
	c.partEvents(gtx, env)
	for n, b := range c.rm {
		if b.Clicked(gtx) {
			c.askRemove(n)
		}
		if !slices.ContainsFunc(c.draft.Images, func(im Image) bool { return im.N == n }) {
			delete(c.rm, n)
		}
	}
	if c.sendBtn.Clicked(gtx) {
		switch c.button(env) {
		case ButtonStop:
			c.out = append(c.out, proto.ChatInterrupt{Chat: env.Chat})
		case ButtonSave:
			c.saveQueued(env)
		case ButtonSend, ButtonQueue, ButtonSteer:
			c.submit(env, gtx.Now, false)
		}
		gtx.Execute(key.FocusCmd{Tag: ed})
	}
	if c.stashBtn.Clicked(gtx) {
		c.stashSel = 0
		c.toggle(gtx.Now, &c.stashBtn)
		gtx.Execute(key.FocusCmd{Tag: ed})
	}
	if c.stashOpen() {
		for i := range c.stash {
			if c.click("stashrm:" + itoa(i)).Clicked(gtx) {
				c.dropStash(gtx.Now, i)
				gtx.Execute(key.FocusCmd{Tag: ed})
				break
			}
			if c.click("stash:" + itoa(i)).Clicked(gtx) {
				c.setMenu(gtx.Now, false)
				c.unstash(i)
				gtx.Execute(key.FocusCmd{Tag: ed})
				break
			}
		}
	}
	if c.stopBtn.Clicked(gtx) {
		c.out = append(c.out, proto.ChatInterrupt{Chat: env.Chat})
		gtx.Execute(key.FocusCmd{Tag: ed})
	}
	c.queueEvents(gtx, env)
	c.attachEvents(gtx, env)
	if c.modeBtn.Clicked(gtx) {
		c.toggle(gtx.Now, &c.modeBtn)
	}
	if c.modelBtn.Clicked(gtx) {
		c.toggle(gtx.Now, &c.modelBtn)
	}
	if c.effortBtn.Clicked(gtx) {
		c.toggle(gtx.Now, &c.effortBtn)
	}
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: &c.scrim, Kinds: pointer.Press})
		if !ok {
			break
		}
		// why: a press on the open popover's own chip is left to its click, which toggles it shut.
		if e, ok := ev.(pointer.Event); ok && !e.Position.Round().In(c.anchors[c.which]) {
			c.setMenu(gtx.Now, false)
		}
	}
	if c.menu && c.which == &c.modeBtn {
		cur := ModeOf(env.Snap)
		for _, m := range ModeItemsOf(env.Snap.Provider, c.bypass) {
			if c.click("mode:" + m).Clicked(gtx) {
				c.mode = held{m, cur, gtx.Now.Add(holdFor)}
				c.out = append(c.out, proto.ChatSet{Chat: env.Chat, Mode: m})
				c.setMenu(gtx.Now, false)
				gtx.Execute(key.FocusCmd{Tag: ed})
			}
		}
	}
	if c.menu && c.which == &c.modelBtn {
		for _, m := range ModelsOf(env.Snap.Provider) {
			if c.click("model:" + m).Clicked(gtx) {
				c.model = held{m, deref(env.Snap.Model), gtx.Now.Add(holdFor)}
				c.out = append(c.out, proto.ChatSet{Chat: env.Chat, Model: m})
				c.setMenu(gtx.Now, false)
			}
		}
	}
	if c.menu && c.which == &c.effortBtn {
		for _, e := range EffortsOf(env.Snap.Provider) {
			if c.click("effort:" + e).Clicked(gtx) {
				c.effort = held{e, deref(env.Snap.Effort), gtx.Now.Add(holdFor)}
				c.out = append(c.out, proto.ChatSet{Chat: env.Chat, Effort: e})
				c.setMenu(gtx.Now, false)
			}
		}
	}
	c.keyEvents(gtx, env)
}

// Layout handles the frame's input and draws the card centered in
// gtx's width, at most env.Width wide, with the window's background
// around it.
func (c *Composer) Layout(gtx layout.Context, th *theme.Theme, env Env) layout.Dimensions {
	if !c.inited {
		c.inited = true
		c.ed.Submit = true
		c.popT.Set(gtx.Now, 0, 0)
	}
	c.ed.LineHeight, c.ed.LineHeightScale = th.Sp(theme.Large)*1.5, 1 // follows the UI size
	if c.menu && !env.Focus {                                         // the keys went to another pane, a dialog or a peek
		c.setMenu(gtx.Now, false)
	}
	c.files = env.TextFiles
	if env.Focus && !c.menu {
		c.takeFocus(gtx)
	}
	c.events(gtx, env)
	full := gtx.Constraints.Max.X
	w := max(0, min(full-2*gtx.Dp(theme.SpaceXL), gtx.Dp(env.Width)))
	x := (full - w) / 2
	if env.Ledger {
		x, w, _ = LedgerColumn(gtx, full, gtx.Dp(env.Gutter))
	}
	cg := gtx
	cg.Constraints = layout.Constraints{Min: image.Pt(w, 0), Max: image.Pt(w, gtx.Constraints.Max.Y)}
	m := op.Record(gtx.Ops)
	var card layout.Dimensions
	if env.Ledger {
		card = c.ledgerCard(cg, th, env)
	} else {
		card = c.card(cg, th, env)
	}
	call := m.Stop()
	top := gtx.Dp(theme.SpaceM)
	if env.Ledger {
		top = gtx.Dp(theme.SpaceXS)
	}
	bot := gtx.Dp(theme.SpaceL)
	if env.Ledger {
		bot = gtx.Dp(theme.SpaceM + theme.Space2XS) // 14 dp, mock .dock bottom padding
	}
	h := top + card.Size.Y + bot
	paint.FillShape(gtx.Ops, th.Bg, clip.Rect{Max: image.Pt(full, h)}.Op())
	off := op.Offset(image.Pt(x, top)).Push(gtx.Ops)
	call.Add(gtx.Ops)
	if t := c.popT.Get(gtx); c.menu || t > 0 {
		c.popover(gtx, th, env, t)
	}
	if c.mention.open() {
		c.mentionPop(gtx, th)
	}
	if c.slash.shown() {
		c.slash.pop(gtx, th, image.Rectangle{Max: c.cardSize}, image.Rectangle{Min: image.Pt(0, -1<<20), Max: c.cardSize})
	}
	off.Pop()
	return layout.Dimensions{Size: image.Pt(full, h)}
}

// card is the rounded box: chips, the editor, the control row.
func (c *Composer) card(gtx layout.Context, th *theme.Theme, env Env) layout.Dimensions {
	m := op.Record(gtx.Ops)
	c.barY = 0
	d := layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { d := c.head(gtx, th, env); c.barY += d.Size.Y; return d }),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { d := c.shelf(gtx, th); c.barY += d.Size.Y; return d }),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { d := c.field(gtx, th, env); c.barY += d.Size.Y; return d }),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return c.bar(gtx, th, env) }),
	)
	c.cardSize = d.Size
	call := m.Stop()
	r := gtx.Dp(theme.RadiusCard)
	rect := image.Rectangle{Max: d.Size}
	ring := th.BorderStrong
	if gtx.Focused(&c.ed) {
		ring = theme.Mix(th.Surface, th.Primary, 0.5)
	}
	paint.FillShape(gtx.Ops, ring, clip.UniformRRect(rect, r).Op(gtx.Ops))
	inner := clip.UniformRRect(rect.Inset(gtx.Dp(1)), r-gtx.Dp(1))
	paint.FillShape(gtx.Ops, th.Surface, inner.Op(gtx.Ops))
	cl := inner.Push(gtx.Ops) // the head's rows fill to the rounded edge
	call.Add(gtx.Ops)
	cl.Pop()
	if c.note != "" {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions { return d }),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Inset{Top: theme.SpaceS, Left: theme.SpaceL}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					col := th.Readable(th.Red, th.Bg)
					if c.noteOK {
						col = th.Muted
					}
					return text(gtx, th, th.UIFont, th.Sp(theme.Small), col, c.note)
				})
			}),
		)
	}
	return d
}

// thumbDp is a draft thumbnail's side.
const thumbDp unit.Dp = 64

// thumbSide is a thumbnail's side in pixels at the last frame's scale.
func (c *Composer) thumbSide() int {
	if c.side == 0 {
		return 2 * int(thumbDp)
	}
	return c.side
}

// chip is image im on the shelf: a square thumbnail, with a remove x
// while the pointer is on it; an image on its way is a blank square. The
// [Image #N] token in the text names it.
func (c *Composer) chip(gtx layout.Context, th *theme.Theme, im *Image) layout.Dimensions {
	side := c.side
	if im.Data != nil && im.side != side { // the UI size or the screen's scale changed
		if t, err := Cover(im.Data, side); err == nil {
			im.Thumb, im.side = paint.NewImageOp(t), side
		}
	}
	r := gtx.Dp(theme.RadiusPopover)
	rect := image.Rectangle{Max: image.Pt(side, side)}
	shape := clip.UniformRRect(rect, r)
	h := c.hov[im.N]
	if h == nil {
		h = new(gesture.Hover)
		c.hov[im.N] = h
	}
	cl := shape.Push(gtx.Ops)
	h.Add(gtx.Ops)
	if im.Data != nil && im.side == side {
		// why: one thumbnail pixel to one screen pixel, so nothing rescales it.
		im.Thumb.Add(gtx.Ops)
		paint.PaintOp{}.Add(gtx.Ops)
	} else {
		paint.Fill(gtx.Ops, th.SurfaceElevated)
	}
	cl.Pop()
	kit.Border(gtx, rect, r, gtx.Dp(1), th.BorderSubtle)
	b := c.rm[im.N]
	if b == nil {
		b = new(widget.Clickable)
		c.rm[im.N] = b
	}
	if !h.Update(gtx.Source) && !b.Hovered() && !gtx.Focused(b) {
		return layout.Dimensions{Size: rect.Max}
	}
	// An 18dp x, 3 in from the corner, in a 28dp hit target.
	xs, hit := gtx.Dp(18), gtx.Dp(28)
	in := (hit - xs) / 2
	at := op.Offset(image.Pt(side-gtx.Dp(3)-xs-in, gtx.Dp(3)-in)).Push(gtx.Ops)
	xg := gtx
	xg.Constraints = layout.Exact(image.Pt(hit, hit))
	kit.Clickable(xg, b, func(gtx layout.Context) layout.Dimensions {
		semantic.LabelOp("Remove image #" + itoa(im.N)).Add(gtx.Ops)
		btnRect := image.Rect(in, in, in+xs, in+xs)
		if gtx.Focused(b) {
			kit.FocusRing(gtx, th, btnRect, xs/2)
		}
		fill := withAlpha(th.Bg, 0xd9)
		switch {
		case b.Pressed():
			fill = th.Pressed
		case b.Hovered():
			fill = th.Hover
		}
		paint.FillShape(gtx.Ops, fill, clip.UniformRRect(btnRect, xs/2).Op(gtx.Ops))
		is := gtx.Dp(12)
		o := op.Offset(image.Pt((hit-is)/2, (hit-is)/2)).Push(gtx.Ops)
		sidebar.Icon(gtx, "x", is, th.Fg)
		o.Pop()
		defer clip.Rect{Max: image.Pt(hit, hit)}.Push(gtx.Ops).Pop()
		pointer.CursorPointer.Add(gtx.Ops)
		return layout.Dimensions{Size: image.Pt(hit, hit)}
	})
	at.Pop()
	return layout.Dimensions{Size: rect.Max}
}

// suggestion is env's suggested prompt while the box can take it: empty,
// the agent idle, no @ or / menu open, and Escape not having dismissed it.
func (c *Composer) suggestion(env Env) string {
	if env.Suggest == "" || env.Suggest == c.dismissed || c.ed.Len() != 0 || len(c.draft.Images) > 0 ||
		c.mention.open() || c.slash.open() || env.Snap != nil && env.Snap.Busy() {
		return ""
	}
	return env.Suggest
}

// suggestHint draws suggestion sug where the placeholder goes, cut to
// one line, and after it a Tab key cap saying how to take it.
func (c *Composer) suggestHint(gtx layout.Context, th *theme.Theme, size unit.Sp, sug string) {
	km := op.Record(gtx.Ops)
	kd := text(gtx, th, th.UIFont, th.Sp(theme.Caption), th.Muted, "Tab")
	kcall := km.Stop()
	pad := image.Pt(gtx.Dp(theme.SpaceXS), gtx.Dp(theme.Space2XS))
	box := kd.Size.Add(pad.Mul(2))
	gap := gtx.Dp(theme.SpaceS)
	tg := gtx
	tg.Constraints.Max.X = max(0, gtx.Constraints.Max.X-box.X-gap)
	d := text(tg, th, th.UIFont, size, th.Muted, sug)
	r := image.Rectangle{Min: image.Pt(d.Size.X+gap, (d.Size.Y-box.Y)/2)}
	r.Max = r.Min.Add(box)
	rad := gtx.Dp(theme.RadiusControl)
	paint.FillShape(gtx.Ops, th.Border, clip.UniformRRect(r, rad).Op(gtx.Ops))
	paint.FillShape(gtx.Ops, th.Surface, clip.UniformRRect(r.Inset(gtx.Dp(1)), max(0, rad-gtx.Dp(1))).Op(gtx.Ops))
	o := op.Offset(r.Min.Add(pad)).Push(gtx.Ops)
	kcall.Add(gtx.Ops)
	o.Pop()
}

// field is the editor: one line at rest, growing to ten, then scrolling;
// the placeholder while empty, and each image token drawn as a chip.
func (c *Composer) field(gtx layout.Context, th *theme.Theme, env Env) layout.Dimensions {
	return layout.Inset{Top: theme.SpaceM, Bottom: theme.SpaceXS, Left: theme.SpaceL, Right: theme.SpaceL}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		line := gtx.Sp(c.ed.LineHeight)
		gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, line)
		gtx.Constraints.Max.Y = 10 * line
		size := th.Sp(theme.Large)
		if c.ed.Len() == 0 {
			lg := gtx
			lg.Constraints.Min = image.Point{}
			if sug := c.suggestion(env); sug != "" {
				c.suggestHint(lg, th, size, sug)
			} else {
				text(lg, th, th.UIFont, size, th.Muted, placeholder(env))
			}
		}
		d := c.ed.Layout(gtx, th.Shaper, th.UIFont, size, colorOp(gtx, th.Fg), colorOp(gtx, theme.Mix(th.Surface, th.Primary, 0.35)))
		c.tokens(gtx, th)
		c.partTokens(gtx, th)
		c.mentionChips(gtx, th)
		c.slashChip(gtx, th, env)
		c.mentionAnchor(image.Pt(gtx.Dp(theme.SpaceL), c.barY+gtx.Dp(theme.SpaceM)))
		c.slash.anchorAt(&c.ed, image.Pt(gtx.Dp(theme.SpaceL), c.barY+gtx.Dp(theme.SpaceM)))
		return d
	})
}

// tokens covers each image token in the editor with a small blue chip
// whose label, at the text's size, sits on the line's baseline.
func (c *Composer) tokens(gtx layout.Context, th *theme.Theme) {
	txt := c.Text()
	bg, fg := th.Chip(th.Blue, th.Surface)
	size := th.Sp(theme.Large)
	var regions []widget.Region
	for _, im := range c.draft.Images {
		s, _ := TokenSpan(txt, im.N)
		if s < 0 {
			continue
		}
		e := s + len([]rune(Token(im.N)))
		// why: the no-break space keeps a token on one line; should it still
		// split, on a line narrower than the token, the chip covers its start.
		regions = c.ed.Regions(s, e, regions[:0])
		for _, rg := range regions[:min(1, len(regions))] {
			lm := op.Record(gtx.Ops)
			ld := text(gtx, th, th.UIFont, size, fg, "Image #"+itoa(im.N))
			label := lm.Stop()
			base := rg.Bounds.Max.Y - rg.Baseline // the line's baseline
			ly := base - (ld.Size.Y - ld.Baseline)
			em, gap, padX, padY := gtx.Sp(size), gtx.Dp(theme.SpaceXS), gtx.Dp(6), gtx.Dp(theme.Space2XS)
			w := ld.Size.X + 2*padX
			withIcon := w+em+gap <= rg.Bounds.Dx()+2*padX
			if withIcon {
				w += em + gap
			}
			x := rg.Bounds.Min.X + (rg.Bounds.Dx()-w)/2
			top, bottom, iconY := theme.ChipRows(base, em, padY)
			r := image.Rect(x, top, x+w, bottom)
			paint.FillShape(gtx.Ops, bg, clip.UniformRRect(r, gtx.Dp(5)).Op(gtx.Ops))
			lx := x + padX
			if withIcon {
				o := op.Offset(image.Pt(lx, iconY)).Push(gtx.Ops)
				sidebar.Icon(gtx, "image", em, fg)
				o.Pop()
				lx += em + gap
			}
			o := op.Offset(image.Pt(lx, ly)).Push(gtx.Ops)
			label.Add(gtx.Ops)
			o.Pop()
		}
	}
}

// bar is the control row: the mode, the model, then the meter and Send.
func (c *Composer) bar(gtx layout.Context, th *theme.Theme, env Env) layout.Dimensions {
	now := gtx.Now
	if ModeOf(env.Snap) == ModeBypass {
		// why: the snapshot doesn't say whether Claude may enter bypass; one it ran in was started with it.
		c.bypass = true
	}
	mode := c.mode.show(ModeOf(env.Snap), now)
	modeCol, modeIcon, modeTip := modeLook(th, mode)
	mdl := c.model.show(deref(env.Snap.Model), now)
	eff := EffortName(c.effort.show(deref(env.Snap.Effort), now))
	effCol := pickFg(th)
	if eff == EffortName("") {
		effCol = th.Muted
	}
	label := "Model"
	if mdl != "" {
		label = ModelName(mdl)
	}
	used, total, metered := Meter(env.Snap.Usage)
	// The row says a fixedSettings chat's model and effort, with no picker.
	fixed := fixedSettings(env.Snap)
	if c.anchors == nil {
		c.anchors = map[*widget.Clickable]image.Rectangle{}
	}
	rowH := gtx.Dp(36)
	x := gtx.Dp(theme.SpaceS)
	// anchor notes chip b, size big, at x along the row, and moves x past it and gap.
	anchor := func(b *widget.Clickable, size image.Point, gap int) {
		y := c.barY + (rowH-size.Y)/2
		c.anchors[b] = image.Rectangle{Min: image.Pt(x, y), Max: image.Pt(x+size.X, y+size.Y)}
		x += size.X + gap
	}
	return layout.Inset{Left: theme.SpaceS, Right: theme.SpaceS, Bottom: theme.SpaceXS}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, rowH)
		left := []layout.FlexChild{
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				if fixed || modeUnknown(env.Snap) {
					return layout.Dimensions{}
				}
				d := c.pick(gtx, th, &c.modeBtn, modeIcon, ModeName(mode), modeCol, true)
				c.tip(gtx, th, &c.modeBtn, d.Size, modeTip, false)
				anchor(&c.modeBtn, d.Size, gtx.Dp(theme.SpaceXS))
				return d
			}),
			layout.Rigid(layout.Spacer{Width: theme.SpaceXS}.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				if fixed {
					if mdl == "" {
						return layout.Dimensions{}
					}
					s := ModelName(mdl)
					if e := deref(env.Snap.Effort); e != "" {
						s += " · " + EffortName(e)
					}
					return layout.Inset{Left: theme.SpaceXS}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
						return text(gtx, th, medium(th.UIFont), th.Sp(theme.Small), th.Muted, s)
					})
				}
				d := c.pick(gtx, th, &c.modelBtn, "", label, pickFg(th), true)
				c.tip(gtx, th, &c.modelBtn, d.Size, "Model", false)
				anchor(&c.modelBtn, d.Size, gtx.Dp(theme.SpaceXS))
				return d
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				// shortcut: only Claude's and Antigravity's efforts are known (EffortsOf); the snapshot says nothing of other providers'.
				if EffortsOf(env.Snap.Provider) == nil {
					return layout.Dimensions{}
				}
				return layout.Inset{Left: theme.SpaceXS}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					d := c.pick(gtx, th, &c.effortBtn, "", eff, effCol, true)
					c.tip(gtx, th, &c.effortBtn, d.Size, "Effort", false)
					anchor(&c.effortBtn, d.Size, 0)
					return d
				})
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions { return c.branchLayout(gtx, th, env) }),
		}
		// The stash's chip ends the row, while drafts are stashed; its
		// popover's anchor is the row's end less its width.
		var stashSize image.Point
		if len(c.stash) > 0 {
			left = append(left, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Inset{Left: theme.SpaceXS}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					d := c.pick(gtx, th, &c.stashBtn, "archive", itoa(len(c.stash)), pickFg(th), false)
					c.tip(gtx, th, &c.stashBtn, d.Size, StashTip(len(c.stash)), false)
					stashSize = d.Size
					return d
				})
			}))
		}
		// The chips take what the buttons leave, cut at its edge, so Send
		// stays in a narrow or large-text chat.
		chips := func(gtx layout.Context) layout.Dimensions {
			defer clip.Rect{Max: gtx.Constraints.Max}.Push(gtx.Ops).Pop()
			gtx.Constraints.Min.X = 0
			d := layout.Flex{Alignment: layout.Middle}.Layout(gtx, left...)
			if stashSize != (image.Point{}) {
				x0, y := gtx.Dp(theme.SpaceS)+d.Size.X-stashSize.X, c.barY+(rowH-stashSize.Y)/2
				c.anchors[&c.stashBtn] = image.Rectangle{Min: image.Pt(x0, y), Max: image.Pt(x0+stashSize.X, y+stashSize.Y)}
			}
			return layout.Dimensions{Size: image.Pt(gtx.Constraints.Max.X, d.Size.Y)}
		}
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			layout.Flexed(1, chips),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions { return c.cacheLeft(gtx, th, env) }),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				if metered {
					return c.meter(gtx, th, used, total)
				}
				if win, ok := meterWindow(env.Snap.Usage); ok {
					return c.meterUnknown(gtx, th, win)
				}
				return layout.Dimensions{}
			}),
			layout.Rigid(layout.Spacer{Width: theme.SpaceXS}.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				if b := c.button(env); b != ButtonQueue && b != ButtonSteer {
					return layout.Dimensions{}
				}
				return layout.Inset{Right: theme.SpaceXS}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					d := c.ghostStop(gtx, th)
					c.tip(gtx, th, &c.stopBtn, d.Size, "Stop (Esc)", true)
					return d
				})
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				b := c.button(env)
				d := c.send(gtx, th, b)
				c.tip(gtx, th, &c.sendBtn, d.Size, sendTip(env, b), true)
				return d
			}),
		)
	})
}

func pickFg(th *theme.Theme) color.NRGBA { return th.Muted }

// modeLook is the mode chip's color, icon and tooltip for mode m. Bypass
// is red with a shield, as Claude Code's TUI shows it in red.
func modeLook(th *theme.Theme, m string) (color.NRGBA, string, string) {
	switch m {
	case ModeAccept, "accept-edits":
		return th.Purple, "pencil", "Permission mode (Shift+Tab)"
	case ModePlan:
		return th.Green, "map", "Permission mode (Shift+Tab)"
	case ModeBypass:
		return th.Readable(th.Red, th.Surface), "shield", "Bypass permissions: Claude runs every tool without asking (Shift+Tab)"
	}
	return pickFg(th), "", "Permission mode (Shift+Tab)"
}

// pick is a 28dp ghost control: an icon, a label, a chevron.
func (c *Composer) pick(gtx layout.Context, th *theme.Theme, b *widget.Clickable, icon, label string, col color.NRGBA, chevron bool) layout.Dimensions {
	gtx.Constraints.Min = image.Point{}
	return kit.Clickable(gtx, b, func(gtx layout.Context) layout.Dimensions {
		semantic.LabelOp(label).Add(gtx.Ops)
		h, pad := gtx.Dp(24), gtx.Dp(theme.SpaceS)
		m := op.Record(gtx.Ops)
		var ws []layout.Widget
		if icon != "" {
			ws = append(ws, func(gtx layout.Context) layout.Dimensions { return sidebar.Icon(gtx, icon, gtx.Dp(12), col) })
		}
		ws = append(ws, func(gtx layout.Context) layout.Dimensions {
			return text(gtx, th, medium(th.UIFont), th.Sp(theme.Small), col, label)
		})
		if chevron {
			ws = append(ws, func(gtx layout.Context) layout.Dimensions {
				return sidebar.Icon(gtx, "chevron-down", gtx.Dp(12), th.Muted)
			})
		}
		g := gtx
		g.Constraints.Max.X -= 2 * pad
		d := row(g, gtx.Dp(6), h, ws...)
		call := m.Stop()
		size := image.Pt(d.Size.X+2*pad, h)
		rect := image.Rectangle{Max: size}
		r := gtx.Dp(theme.RadiusControl)
		if gtx.Focused(b) {
			kit.FocusRing(gtx, th, rect, r)
		}
		fill := theme.Transparent
		switch {
		case b.Pressed():
			fill = th.Pressed
		case b.Hovered() || b == c.which && c.menu:
			fill = th.Hover
		}
		paint.FillShape(gtx.Ops, fill, clip.UniformRRect(rect, r).Op(gtx.Ops))
		o := op.Offset(image.Pt(pad, 0)).Push(gtx.Ops)
		call.Add(gtx.Ops)
		o.Pop()
		defer clip.Rect(rect).Push(gtx.Ops).Pop()
		pointer.CursorPointer.Add(gtx.Ops)
		return layout.Dimensions{Size: size}
	})
}

// meter is the context meter: a ring that fills with the context used and
// the percentage beside it, yellow from 75% and red near the auto-compact
// point. Under the pointer it shows the tokens, the room left before
// auto-compact and the window.
func (c *Composer) meter(gtx layout.Context, th *theme.Theme, used, total int64) layout.Dimensions {
	col := th.Muted
	switch Level(used, total) {
	case MeterWarning:
		col = th.Readable(th.Yellow, th.Surface)
	case MeterDanger:
		col = th.Readable(th.Red, th.Surface)
	}
	pct := Percent(used, total)
	gtx.Constraints.Min = image.Point{}
	d := kit.Clickable(gtx, &c.meterBtn, func(gtx layout.Context) layout.Dimensions {
		semantic.LabelOp("Context " + itoa(pct) + "% used").Add(gtx.Ops)
		h, pad := gtx.Dp(28), gtx.Dp(theme.SpaceS)
		m := op.Record(gtx.Ops)
		rd := row(gtx, gtx.Dp(6), h,
			func(gtx layout.Context) layout.Dimensions {
				return ring(gtx, gtx.Dp(14), float32(min(used, total))/float32(total), th.BorderStrong, col)
			},
			func(gtx layout.Context) layout.Dimensions {
				// why: tabular figures keep each digit's width, but 8% to 80% adds one; a slot as wide as 100% keeps the ring still.
				f, sz := medium(th.UIFont), th.Sp(theme.Small)
				m := op.Record(gtx.Ops)
				slot := text(gtx, th, f, sz, col, "100%").Size.X
				m.Stop()
				m = op.Record(gtx.Ops)
				d := text(gtx, th, f, sz, col, itoa(pct)+"%")
				call := m.Stop()
				w := max(slot, d.Size.X)
				o := op.Offset(image.Pt(w-d.Size.X, 0)).Push(gtx.Ops)
				call.Add(gtx.Ops)
				o.Pop()
				return layout.Dimensions{Size: image.Pt(w, d.Size.Y), Baseline: d.Baseline}
			})
		call := m.Stop()
		size := image.Pt(rd.Size.X+2*pad, h)
		rect := image.Rectangle{Max: size}
		if gtx.Focused(&c.meterBtn) {
			kit.FocusRing(gtx, th, rect, gtx.Dp(theme.RadiusControl))
		}
		ghostFill(gtx, th, &c.meterBtn, size)
		o := op.Offset(image.Pt(pad, 0)).Push(gtx.Ops)
		call.Add(gtx.Ops)
		o.Pop()
		defer clip.Rect(rect).Push(gtx.Ops).Pop()
		pointer.CursorPointer.Add(gtx.Ops)
		return layout.Dimensions{Size: size}
	})
	c.hoverCard(gtx, th, &c.meterBtn, d.Size, true, func(gtx layout.Context) layout.Dimensions {
		left := AutoCompactAt(total) - used
		room := Tokens(left) + " left before auto-compact"
		if left <= 0 {
			room = "At the auto-compact point"
		}
		line := func(f font.Font, size unit.Sp, col color.NRGBA, s string) layout.FlexChild {
			return layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Inset{Bottom: theme.Space2XS}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					return text(gtx, th, f, size, col, s)
				})
			})
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			line(medium(th.UIFont), th.Sp(theme.Small), th.Muted, "Context"),
			line(th.UIFont, th.Sp(theme.Body), th.Fg, Tokens(used)+" of "+Tokens(total)+" tokens, "+itoa(pct)+"%"),
			line(th.UIFont, th.Sp(theme.Small), th.Muted, room),
			line(th.UIFont, th.Sp(theme.Small), th.Muted, Tokens(total)+" window"),
		)
	})
	return d
}

// meterUnknown is the context meter when the window is known but the
// current context usage is unknown, as right after a compaction that did
// not report post-compaction tokens: an empty ring and a muted dash in the
// same slot, never a stale percentage.
func (c *Composer) meterUnknown(gtx layout.Context, th *theme.Theme, total int64) layout.Dimensions {
	col := th.Muted
	gtx.Constraints.Min = image.Point{}
	d := c.meterBtn.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		semantic.LabelOp("Context unknown").Add(gtx.Ops)
		h, pad := gtx.Dp(28), gtx.Dp(theme.SpaceS)
		m := op.Record(gtx.Ops)
		rd := row(gtx, gtx.Dp(6), h,
			func(gtx layout.Context) layout.Dimensions {
				track := th.BorderStrong
				if c.meterBtn.Hovered() || c.meterBtn.Pressed() {
					track = theme.Mix(th.Hover, th.Muted, 0.45)
				}
				return ring(gtx, gtx.Dp(14), 0, track, col)
			},
			func(gtx layout.Context) layout.Dimensions {
				f, sz := medium(th.UIFont), th.Sp(theme.Small)
				m := op.Record(gtx.Ops)
				slot := text(gtx, th, f, sz, col, "100%").Size.X
				m.Stop()
				m = op.Record(gtx.Ops)
				d := text(gtx, th, f, sz, col, "—")
				call := m.Stop()
				w := max(slot, d.Size.X)
				o := op.Offset(image.Pt(w-d.Size.X, 0)).Push(gtx.Ops)
				call.Add(gtx.Ops)
				o.Pop()
				return layout.Dimensions{Size: image.Pt(w, d.Size.Y), Baseline: d.Baseline}
			})
		call := m.Stop()
		size := image.Pt(rd.Size.X+2*pad, h)
		ghostFill(gtx, th, &c.meterBtn, size)
		o := op.Offset(image.Pt(pad, 0)).Push(gtx.Ops)
		call.Add(gtx.Ops)
		o.Pop()
		return layout.Dimensions{Size: size}
	})
	c.hoverCard(gtx, th, &c.meterBtn, d.Size, true, func(gtx layout.Context) layout.Dimensions {
		line := func(f font.Font, size unit.Sp, col color.NRGBA, s string) layout.FlexChild {
			return layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Inset{Bottom: theme.Space2XS}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					return text(gtx, th, f, size, col, s)
				})
			})
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			line(medium(th.UIFont), th.Sp(theme.Small), th.Muted, "Context"),
			line(th.UIFont, th.Sp(theme.Body), th.Fg, "Updated on next reply"),
			line(th.UIFont, th.Sp(theme.Small), th.Muted, Tokens(total)+" window"),
		)
	})
	return d
}

// ring is a size by size ring, track colored, with frac of it from the
// top, clockwise, in col.
func ring(gtx layout.Context, size int, frac float32, track, col color.NRGBA) layout.Dimensions {
	w := float32(gtx.Dp(2))
	in := gtx.Dp(1)
	paint.FillShape(gtx.Ops, track, clip.Stroke{Path: clip.Ellipse(image.Rect(in, in, size-in, size-in)).Path(gtx.Ops), Width: w}.Op())
	if frac = min(frac, 0.999); frac > 0 {
		r := float32(size)/2 - float32(in)
		ctr := f32.Pt(float32(size)/2, float32(size)/2)
		var p clip.Path
		p.Begin(gtx.Ops)
		p.MoveTo(f32.Pt(ctr.X, ctr.Y-r))
		p.ArcTo(ctr, ctr, 2*math.Pi*frac)
		paint.FillShape(gtx.Ops, col, clip.Stroke{Path: p.End(), Width: w}.Op())
	}
	return layout.Dimensions{Size: image.Pt(size, size)}
}

// spinPeriod is how long the working spinner takes for one turn.
const spinPeriod = 800 * time.Millisecond

// spinRing is ring's lit quarter turning once every spinPeriod, held still
// under reduce_motion.
func spinRing(gtx layout.Context, size int, track, col color.NRGBA) layout.Dimensions {
	if anim.Reduced() || gtx.Now.IsZero() {
		return ring(gtx, size, 0.25, track, col)
	}
	turn := float32(gtx.Now.UnixNano()%int64(spinPeriod)) / float32(spinPeriod)
	ctr := f32.Pt(float32(size)/2, float32(size)/2)
	defer op.Affine(f32.Affine2D{}.Rotate(ctr, turn*2*math.Pi)).Push(gtx.Ops).Pop()
	gtx.Execute(op.InvalidateCmd{})
	return ring(gtx, size, 0.25, track, col)
}

// send is the 28dp main button for b: the arrow, dim while the box is
// empty; the square Stop; or Queue.
func (c *Composer) send(gtx layout.Context, th *theme.Theme, b Button) layout.Dimensions {
	gtx.Constraints.Min = image.Point{}
	live := b != ButtonSendOff
	body := func(gtx layout.Context) layout.Dimensions {
		s := gtx.Dp(28)
		rect := image.Rectangle{Max: image.Pt(s, s)}
		fill, fg := th.SurfaceElevated, th.Muted
		switch b {
		case ButtonStop:
			fill, fg = th.Fg, th.Bg
			semantic.LabelOp("Stop").Add(gtx.Ops)
		case ButtonQueue:
			fill, fg = th.Primary, th.OnPrimary
			semantic.LabelOp("Queue").Add(gtx.Ops)
		case ButtonSteer:
			fill, fg = th.Primary, th.OnPrimary
			semantic.LabelOp("Steer").Add(gtx.Ops)
		case ButtonSave:
			fill, fg = th.Primary, th.OnPrimary
			semantic.LabelOp("Save").Add(gtx.Ops)
		case ButtonSend:
			fill, fg = th.Primary, th.OnPrimary
			semantic.LabelOp("Send").Add(gtx.Ops)
		default:
			semantic.LabelOp("Send").Add(gtx.Ops)
			semantic.EnabledOp(false).Add(gtx.Ops)
		}
		if live && gtx.Focused(&c.sendBtn) {
			kit.FocusRing(gtx, th, rect, gtx.Dp(7))
		}
		switch {
		case c.sendBtn.Pressed() && live:
			fill = theme.Mix(fill, th.Bg, 0.2)
		case c.sendBtn.Hovered() && live:
			fill = theme.Mix(fill, th.Fg, 0.12)
		}
		paint.FillShape(gtx.Ops, fill, clip.UniformRRect(rect, gtx.Dp(7)).Op(gtx.Ops))
		is := gtx.Dp(14)
		o := op.Offset(image.Pt((s-is)/2, (s-is)/2)).Push(gtx.Ops)
		switch b {
		case ButtonStop:
			stopSquare(gtx, is, fg)
		case ButtonQueue:
			sidebar.Icon(gtx, "list-plus", is, fg)
		case ButtonSave:
			sidebar.Icon(gtx, "check", is, fg)
		default:
			sidebar.Icon(gtx, "arrow-up", is, fg)
		}
		o.Pop()
		if live {
			defer clip.Rect(rect).Push(gtx.Ops).Pop()
			pointer.CursorPointer.Add(gtx.Ops)
		}
		return layout.Dimensions{Size: rect.Max}
	}
	if !live {
		return c.sendBtn.Layout(gtx, body)
	}
	return kit.Clickable(gtx, &c.sendBtn, body)
}

// stopSquare is Stop's 10dp square, centered in a size box.
func stopSquare(gtx layout.Context, size int, col color.NRGBA) {
	q := gtx.Dp(10)
	o := (size - q) / 2
	paint.FillShape(gtx.Ops, col, clip.UniformRRect(image.Rect(o, o, o+q, o+q), gtx.Dp(2)).Op(gtx.Ops))
}

// ghostStop is the quiet 28dp Stop beside Queue.
func (c *Composer) ghostStop(gtx layout.Context, th *theme.Theme) layout.Dimensions {
	gtx.Constraints.Min = image.Point{}
	return kit.Clickable(gtx, &c.stopBtn, func(gtx layout.Context) layout.Dimensions {
		semantic.LabelOp("Stop").Add(gtx.Ops)
		s := gtx.Dp(28)
		rect := image.Rectangle{Max: image.Pt(s, s)}
		r := gtx.Dp(theme.RadiusControl)
		if gtx.Focused(&c.stopBtn) {
			kit.FocusRing(gtx, th, rect, r)
		}
		fill, fg := theme.Transparent, th.Muted
		switch {
		case c.stopBtn.Pressed():
			fill, fg = th.Pressed, th.Fg
		case c.stopBtn.Hovered():
			fill, fg = th.Hover, th.Fg
		}
		paint.FillShape(gtx.Ops, fill, clip.UniformRRect(rect, r).Op(gtx.Ops))
		is := gtx.Dp(14)
		o := op.Offset(image.Pt((s-is)/2, (s-is)/2)).Push(gtx.Ops)
		stopSquare(gtx, is, fg)
		o.Pop()
		defer clip.Rect(rect).Push(gtx.Ops).Pop()
		pointer.CursorPointer.Add(gtx.Ops)
		return layout.Dimensions{Size: rect.Max}
	})
}

// popover is the model or effort picker over the transcript, above its
// control. A press outside closes it. Its origin is the card's top left.
func (c *Composer) popover(gtx layout.Context, th *theme.Theme, env Env, t float32) {
	m := op.Record(gtx.Ops)
	if c.menu {
		big := 1 << 15
		area := clip.Rect{Min: image.Pt(-big, -big), Max: image.Pt(big, big)}.Push(gtx.Ops)
		// why: a press outside closes the popover and still reaches what it lands on, another pane included.
		pass := pointer.PassOp{}.Push(gtx.Ops)
		event.Op(gtx.Ops, &c.scrim)
		pass.Pop()
		area.Pop()
	}
	now := gtx.Now
	curModel := ModelName(c.model.show(deref(env.Snap.Model), now))
	curEffort := c.effort.show(deref(env.Snap.Effort), now)
	curMode := c.mode.show(ModeOf(env.Snap), now)
	pw := gtx.Dp(288)
	switch c.which {
	case &c.attachBtn:
		pw = gtx.Dp(220)
	case &c.effortBtn:
		pw = gtx.Dp(160)
	case &c.modeBtn:
		pw = gtx.Dp(220)
	case &c.stashBtn:
		pw = min(gtx.Dp(400), c.cardSize.X)
	}
	pg := gtx
	pg.Constraints = layout.Constraints{Min: image.Pt(pw, 0), Max: image.Pt(pw, gtx.Constraints.Max.Y)}
	rec := op.Record(gtx.Ops)
	d := layout.UniformInset(theme.SpaceXS).Layout(pg, func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		var kids []layout.FlexChild
		if c.which == &c.attachBtn {
			return c.attachMenu(gtx, th, env)
		}
		if c.which == &c.modeBtn {
			for _, m := range ModeItemsOf(env.Snap.Provider, c.bypass) {
				col, icon, _ := modeLook(th, m)
				if m != ModeBypass {
					col = th.Fg
				}
				kids = append(kids, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return iconMenuRow(gtx, th, c.click("mode:"+m), icon, ModeName(m), col, m == curMode)
				}))
			}
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx, kids...)
		}
		if c.which == &c.effortBtn {
			for _, e := range EffortsOf(env.Snap.Provider) {
				kids = append(kids, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return menuRow(gtx, th, c.click("effort:"+e), EffortName(e), e == curEffort)
				}))
			}
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx, kids...)
		}
		if c.which == &c.stashBtn {
			return c.stashMenu(gtx, th)
		}
		kids = append(kids, layout.Rigid(heading(th, "Model")))
		for _, v := range ModelsOf(env.Snap.Provider) {
			on := v != "default" && ModelName(v) == curModel
			kids = append(kids, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return menuRow(gtx, th, c.click("model:"+v), ModelName(v), on)
			}))
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, kids...)
	})
	body := rec.Stop()
	// Above its chip, left edges aligned, kept inside the card's width.
	bounds := image.Rectangle{Min: image.Pt(0, -1<<20), Max: c.cardSize}
	p := kit.Place(c.anchors[c.which], d.Size, bounds, kit.AboveStart, gtx.Dp(theme.SpaceXS), 0)
	o := op.Offset(p).Push(gtx.Ops)
	rect := image.Rectangle{Max: d.Size}
	// Fade and scale from 0.97 out of its bottom left corner, by the trigger.
	fade := paint.PushOpacity(gtx.Ops, t)
	sc := 0.97 + 0.03*t
	grow := op.Affine(f32.AffineId().Scale(f32.Pt(0, float32(d.Size.Y)), f32.Pt(sc, sc))).Push(gtx.Ops)
	kit.Surface(gtx, rect, gtx.Dp(theme.RadiusPopover), kit.Floating, th.BorderStrong, th.SurfaceElevated)
	// why: the popover swallows presses so they don't reach the scrim.
	cl := clip.Rect(rect).Push(gtx.Ops)
	event.Op(gtx.Ops, &c.pop)
	cl.Pop()
	body.Add(gtx.Ops)
	grow.Pop()
	fade.Pop()
	o.Pop()
	op.Defer(gtx.Ops, m.Stop())
}
