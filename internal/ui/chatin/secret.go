package chatin

import (
	"image"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/logs"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// secretCommand opens the form that hands the agent a secret as a file.
var secretCommand = session.Command{Name: "secret", Description: "Give the agent a secret as a private file, not in the chat"}

// secretLine follows a message that names a secret.
const secretLine = "Read a secret from its file only when you need it, and never print its value."

const secretOld = "This daemon is too old to save secrets: update it, then try again"

// maxSecretName is a secret's longest name, in characters.
const maxSecretName = 64

// secretForm is the /secret form. Its value is in the value field alone
// until the daemon saved it, and closing the form drops both fields, their
// undo included.
type secretForm struct {
	open           bool
	name, value    widget.Editor
	key            string    // the pasted key's token it saves, "" for /secret
	had            bool      // a field has had the keys
	id, as         string    // the save on its way, "" for none, and its name
	at             time.Time // when it went
	saveB, cancelB widget.Clickable
}

// secretRefs is text with each saved secret's token made its name and its
// file's path, and whether there was one.
func (d *Draft) secretRefs(text string) (string, bool) {
	found := false
	out := partToken.ReplaceAllStringFunc(text, func(tok string) string {
		p := d.byToken(tok)
		if p == nil || p.Kind != PartSecret || p.Text == "" {
			return tok
		}
		found = true
		return strings.TrimSuffix(tok, "]") + ", saved at " + p.Text + "]"
	})
	return out, found
}

// freeName is name, or name_2 and so on when a secret of d has it.
func (d *Draft) freeName(name string) string {
	taken := func(n string) bool {
		has := func(p Part) bool { return p.Kind == PartSecret && p.Label == n }
		return slices.ContainsFunc(d.Parts, has) || slices.ContainsFunc(d.gone, has)
	}
	out := name
	for i := 2; taken(out); i++ {
		out = name + "_" + strconv.Itoa(i)
	}
	return out
}

// secretName is s as a secret's name: letters, digits, _, - and ., any
// other character made _.
func secretName(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < utf8.RuneSelf && (unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("_-.", r)) {
			return r
		}
		return '_'
	}, strings.TrimSpace(s))
	return s[:min(len(s), maxSecretName)]
}

// holdKeys is s, a paste, with each key in it made the token of a secret
// that still waits for the user's choice, and those tokens.
func (c *Composer) holdKeys(s string) (string, []string) {
	var b strings.Builder
	var toks []string
	seen := map[string]string{} // a key's token: one pasted twice is one secret
	cur := 0
	for _, t := range logs.FindTokens(s) {
		k := s[t.Start:t.End]
		if seen[k] == "" {
			seen[k] = c.draft.AddPart(Part{Kind: PartSecret, Label: strings.ToUpper(secretName(t.Kind)), keyKind: t.Kind})
			if c.pendingKeys == nil {
				c.pendingKeys = make(map[string]string)
			}
			c.pendingKeys[seen[k]] = strings.Clone(k)
			toks = append(toks, seen[k])
		}
		b.WriteString(s[cur:t.Start])
		b.WriteString(seen[k])
		cur = t.End
	}
	b.WriteString(s[cur:])
	return b.String(), toks
}

// syncDraft forgets discarded keys even when undo restores their labels.
func (c *Composer) syncDraft() {
	c.draft.Sync(c.Text())
	for tok := range c.pendingKeys {
		if c.partOf(tok) == nil {
			delete(c.pendingKeys, tok)
		}
	}
}

// heldKeys are the draft's pasted keys that wait for a choice, in order.
func (c *Composer) heldKeys() []Part {
	if !slices.ContainsFunc(c.draft.Parts, func(p Part) bool { return p.keyKind != "" }) {
		return nil
	}
	return slices.DeleteFunc(c.draft.ordered(c.Text()), func(p Part) bool { return p.keyKind == "" })
}

// keyHeld reports whether a pasted key still waits for a choice, which
// keeps the draft from being sent or stashed: it says so, and gives the
// question the keys.
func (c *Composer) keyHeld() bool {
	held := c.heldKeys()
	if len(held) == 0 {
		return false
	}
	c.note, c.noteOK, c.keyAsk = "Save the "+held[0].keyKind+" as a secret or paste it as text first", false, true
	return true
}

// typedSecret opens the form for a draft that is the /secret command, as
// with the menu closed, and reports whether it was: what follows the
// command may be the secret, so it never goes to the agent.
func (c *Composer) typedSecret(text string) bool {
	f := strings.Fields(text)
	if len(f) == 0 || f[0] != "/"+secretCommand.Name {
		return false
	}
	c.openSecret(nil)
	switch {
	case len(f) == 1:
		c.SetText("")
	case len(f) == 2 && len(logs.FindTokens(f[1])) == 0:
		c.secret.name.SetText(f[1])
		c.SetText("")
	default:
		c.note, c.noteOK = "Type the secret into the form: a message never takes it", false
	}
	return true
}

// openSecret opens the form, for pasted key p or, nil, a secret to type.
func (c *Composer) openSecret(p *Part) {
	c.secret = secretForm{open: true}
	f := &c.secret
	f.name.SingleLine, f.name.Submit = true, true
	f.value.Submit, f.value.Mask, f.value.InputHint = true, '•', key.HintPassword
	c.note = ""
	if p != nil {
		f.key = p.Token()
		f.name.SetText(p.Label)
		f.name.SetCaret(f.name.Len(), 0)
		f.value.SetText(c.pendingKeys[f.key])
	}
}

func (c *Composer) saveSecret(env Env, now time.Time) {
	f := &c.secret
	if f.id != "" {
		return // on its way
	}
	name, value := secretName(f.name.Text()), f.value.Text()
	c.noteOK = false
	switch {
	case !env.Secrets:
		c.note = secretOld
	case len(logs.FindTokens(f.name.Text())) > 0:
		c.note = "That name is a key: put it in the value field"
	case name == "":
		c.note = "Give the secret a name"
	case value == "":
		c.note = "Type or paste the secret's value"
	case len(value) > proto.MaxSecret:
		c.note = "The value is over 64 KiB"
	default:
		f.id, f.as, f.at = strconv.FormatInt(now.UnixNano(), 36), name, now
		c.note = ""
		c.out = append(c.out, proto.SecretSave{Chat: env.Chat, ID: f.id, Value: value})
	}
}

// SecretSaved takes the daemon's answer to a SecretSave: the secret's chip
// goes in at the cursor, or stays where its key was pasted. A failure
// leaves the form open to try again.
func (c *Composer) SecretSaved(r proto.SecretSaved) {
	f := &c.secret
	if !f.open || r.ID != f.id {
		return
	}
	f.id = ""
	if r.Err != "" {
		c.note, c.noteOK = "Can't save the secret: "+r.Err, false
		return
	}
	name, tok := f.as, f.key
	c.secret = secretForm{}
	if tok == "" {
		c.insertToken(c.draft.AddPart(Part{Kind: PartSecret, Label: name, Text: r.Path}))
		return
	}
	p := c.partOf(tok)
	if p == nil { // the user took its chip out meanwhile
		return
	}
	delete(c.pendingKeys, tok)
	p.keyKind, p.Text = "", r.Path
	if name != p.Label {
		c.draft.gone = append(c.draft.gone, *p) // under its old name, for an undo to bring back
		p.Label = c.draft.freeName(name)
		c.swapToken(tok, p.Token())
	}
}

// keyAsText puts pasted key p in the draft as the text it was, or in the
// pasted text file it came with.
func (c *Composer) keyAsText(p Part) {
	tok := p.Token()
	value := c.pendingKeys[tok]
	if slices.ContainsFunc(c.draft.Parts, func(q Part) bool { return q.Kind == PartPasted && strings.Contains(q.Text, tok) }) {
		c.RemovePart(tok)
	}
	c.swapToken(tok, value)
}

// swapToken puts s where tok stands, in the draft and its pasted texts,
// the caret staying where it is in the text.
func (c *Composer) swapToken(tok, s string) {
	for i := range c.draft.Parts {
		if q := &c.draft.Parts[i]; q.Kind == PartPasted {
			q.Text = strings.ReplaceAll(q.Text, tok, s)
		}
	}
	n, m := utf8.RuneCountInString(tok), utf8.RuneCountInString(s)
	for {
		i := strings.Index(c.Text(), tok)
		if i < 0 {
			break
		}
		start := utf8.RuneCountInString(c.Text()[:i])
		_, caret := c.ed.Selection()
		c.ed.SetCaret(start, start+n)
		c.ed.Insert(glue(s))
		if caret >= start+n {
			caret += m - n
		}
		c.ed.SetCaret(caret, caret)
	}
	c.syncDraft()
}

// secretFocus gives the keys to the open form or, asked to, to a pasted
// key's question, and reports whether one of them has or takes them.
func (c *Composer) secretFocus(gtx layout.Context) bool {
	f := &c.secret
	switch {
	case f.open:
		has := slices.ContainsFunc([]event.Tag{&f.name, &f.value, &f.saveB, &f.cancelB}, gtx.Focused)
		if !has && !(f.had && gtx.Focused(&c.ed)) { // a click on the draft takes them there
			gtx.Execute(key.FocusCmd{Tag: &f.name})
		}
		f.had = f.had || has
		return true
	case len(c.heldKeys()) == 0:
		c.keyAsk = false
	case c.keyAsk:
		c.keyAsk = false
		gtx.Execute(key.FocusCmd{Tag: &c.keyB})
		return true
	default:
		return gtx.Focused(&c.keyB) || gtx.Focused(&c.keyTextB)
	}
	return false
}

// secretEvents takes the keys and clicks of the form and the question.
func (c *Composer) secretEvents(gtx layout.Context, env Env) {
	if c.slash.ran == secretCommand.Name {
		c.openSecret(nil)
	}
	c.slash.ran = ""
	f := &c.secret
	if !f.open {
		held := c.heldKeys()
		if len(held) == 0 {
			return
		}
		save, asText := c.keyB.Clicked(gtx), c.keyTextB.Clicked(gtx)
		if tabRing(gtx, &c.keyB, &c.keyTextB) {
			gtx.Execute(key.FocusCmd{Tag: &c.ed})
		}
		switch {
		case save && !env.Secrets:
			c.note, c.noteOK = secretOld, false
		case save:
			c.openSecret(&held[0])
		case asText:
			c.keyAsText(held[0])
			c.note = ""
			c.keyAsk = len(held) > 1 // the next one
			gtx.Execute(key.FocusCmd{Tag: &c.ed})
		}
		return
	}
	if f.id != "" {
		if end := f.at.Add(holdFor); gtx.Now.Before(end) {
			gtx.Execute(op.InvalidateCmd{At: end})
		} else {
			f.id = ""
			c.note, c.noteOK = "The daemon did not answer: save the secret again", false
		}
	}
	f.name.ReadOnly, f.value.ReadOnly = f.id != "", f.id != "" // the save has the values it was given
	save := f.saveB.Clicked(gtx)
	closed := f.cancelB.Clicked(gtx) || f.key != "" && c.partOf(f.key) == nil
	if tabRing(gtx, &f.name, &f.value, &f.saveB, &f.cancelB) || closed {
		c.secret, c.note = secretForm{}, ""
		gtx.Execute(key.FocusCmd{Tag: &c.ed})
		return
	}
	for {
		ev, ok := f.name.Update(gtx)
		if !ok {
			break
		}
		if _, ok := ev.(widget.SubmitEvent); ok {
			if save = f.value.Len() > 0; !save {
				gtx.Execute(key.FocusCmd{Tag: &f.value})
			}
		}
	}
	for {
		ev, ok := f.value.Update(gtx)
		if !ok {
			break
		}
		if _, ok := ev.(widget.SubmitEvent); ok {
			save = true
		}
	}
	if save {
		c.saveSecret(env, gtx.Now)
	}
}

// tabRing moves the keys among tags with Tab and Shift+Tab, and reports
// whether Esc was pressed on one.
func tabRing(gtx layout.Context, tags ...event.Tag) (esc bool) {
	var fs []event.Filter
	for _, t := range tags {
		fs = append(fs, key.Filter{Focus: t, Name: key.NameEscape}, key.Filter{Focus: t, Name: key.NameTab, Optional: key.ModShift})
	}
	for {
		ev, ok := gtx.Event(fs...)
		if !ok {
			return esc
		}
		e, ok := ev.(key.Event)
		if !ok || e.State != key.Press {
			continue
		}
		if e.Name == key.NameEscape {
			esc = true
			continue
		}
		step := 1
		if e.Modifiers.Contain(key.ModShift) {
			step = len(tags) - 1
		}
		gtx.Execute(key.FocusCmd{Tag: tags[(slices.IndexFunc(tags, gtx.Focused)+step)%len(tags)]})
	}
}

// keyRow asks what to do with the first pasted key that waits.
func (c *Composer) keyRow(gtx layout.Context, th *theme.Theme) layout.Dimensions {
	held := c.heldKeys()
	if len(held) == 0 || c.secret.open {
		return layout.Dimensions{}
	}
	msg := "Your paste holds a key: " + held[0].keyKind
	if len(held) > 1 {
		msg += ", and " + itoa(len(held)-1) + " more"
	}
	return layout.Inset{Top: theme.SpaceS}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				return text(gtx, th, th.UIFont, th.Sp(theme.Small), th.Fg, msg)
			}),
			layout.Rigid(layout.Spacer{Width: theme.SpaceM}.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return kit.Button(gtx, th, &c.keyB, kit.Primary, kit.Small, "Save as secret")
			}),
			layout.Rigid(layout.Spacer{Width: theme.SpaceXS}.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions { return textButton(gtx, th, &c.keyTextB, "Paste as text") }),
		)
	})
}

// secretRow is the open form: the name, the masked value, Save and Cancel.
func (c *Composer) secretRow(gtx layout.Context, th *theme.Theme) layout.Dimensions {
	f := &c.secret
	if !f.open {
		return layout.Dimensions{}
	}
	hint := "The agent gets a file with the value. The file goes when the tab closes, or after 24 hours."
	if f.id != "" {
		hint = "Saving…"
	}
	return layout.Inset{Top: theme.SpaceS}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Flexed(0.4, func(gtx layout.Context) layout.Dimensions {
						return secretField(gtx, th, &f.name, "Name, as API_KEY")
					}),
					layout.Rigid(layout.Spacer{Width: theme.SpaceS}.Layout),
					layout.Flexed(0.6, func(gtx layout.Context) layout.Dimensions { return secretField(gtx, th, &f.value, "Value") }),
					layout.Rigid(layout.Spacer{Width: theme.SpaceS}.Layout),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return kit.Button(gtx, th, &f.saveB, kit.Primary, kit.Small, "Save")
					}),
					layout.Rigid(layout.Spacer{Width: theme.SpaceXS}.Layout),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions { return textButton(gtx, th, &f.cancelB, "Cancel") }),
				)
			}),
			layout.Rigid(layout.Spacer{Height: theme.SpaceXS}.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return text(gtx, th, th.UIFont, th.Sp(theme.Caption), th.Muted, hint)
			}),
		)
	})
}

// secretField is one of the form's fields, a line high.
func secretField(gtx layout.Context, th *theme.Theme, ed *widget.Editor, hint string) layout.Dimensions {
	size := image.Pt(gtx.Constraints.Max.X, gtx.Dp(32))
	box, rad := image.Rectangle{Max: size}, gtx.Dp(theme.RadiusControl)
	ring := th.BorderSubtle
	if gtx.Focused(ed) {
		ring = theme.Mix(th.Surface, th.Primary, 0.5)
	}
	paint.FillShape(gtx.Ops, th.Bg, clip.UniformRRect(box, rad).Op(gtx.Ops))
	kit.Border(gtx, box, rad, gtx.Dp(1), ring)
	fs := th.Sp(theme.Body)
	ed.LineHeight, ed.LineHeightScale = fs*1.5, 1
	pad, line := gtx.Dp(theme.SpaceS), gtx.Sp(fs*1.5)
	defer op.Offset(image.Pt(pad, (size.Y-line)/2)).Push(gtx.Ops).Pop()
	g := gtx
	g.Constraints = layout.Exact(image.Pt(max(0, size.X-2*pad), line)) // a key of several lines scrolls
	if ed.Len() == 0 {
		lg := g
		lg.Constraints.Min = image.Point{}
		text(lg, th, th.UIFont, fs, th.Muted, hint)
	}
	ed.Layout(g, th.Shaper, th.UIFont, fs, colorOp(gtx, th.Fg), colorOp(gtx, theme.Mix(th.Surface, th.Primary, 0.35)))
	return layout.Dimensions{Size: size}
}
