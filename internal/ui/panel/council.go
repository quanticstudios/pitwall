package panel

import (
	"fmt"
	"image"
	"image/color"
	"io"
	"strings"
	"time"

	"gioui.org/io/clipboard"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// The Council tab: Convene asks the seats a question, Deliberate shows
// their positions and rebuttals while they sit, Verdict the chair's answer
// for the tab's agent.

// CouncilSeat is one seat: a preset, with its agent's weekly usage.
type CouncilSeat struct {
	Name     string // the preset's name, "Fable"
	Provider model.Provider
	Summary  string // what it runs, "Claude Code, fable-5-2, high"
	Limit    int    // its agent's weekly usage percent, -1 when unknown
	SitsOut  bool   // at or past [council] sit_out_at: it sits this one out
}

// CouncilTurn is one seat's turn in one round.
type CouncilTurn struct {
	Seat     string
	Position string   // its stance in a few words, "" until it has one
	Text     string   // what it wrote so far
	ReplyTo  []string // the seats a rebuttal answers
	Start    time.Time
	End      time.Time // zero while it writes
}

// CouncilVote is one seat's side on a split point.
type CouncilVote struct {
	Seat string
	For  bool
	Why  string
}

// CouncilSplit is a point the seats did not agree on.
type CouncilSplit struct {
	Point string
	Votes []CouncilVote
}

// CouncilVerdict is the chair's answer.
type CouncilVerdict struct {
	Agreed  []string
	Splits  []CouncilSplit
	Handoff string // the text for the tab's agent
	Sent    bool   // it went to the tab's agent
	Tokens  int    // every seat's tokens, both rounds and the verdict
}

// Council is the tab's council, sitting or done.
type Council struct {
	Question string
	Seats    []CouncilSeat
	Chair    string
	Rounds   int
	Turns    [][]CouncilTurn // by round, in seat order
	Start    time.Time
	End      time.Time // zero while it sits
	Verdict  *CouncilVerdict
	Err      string // why it stopped short, "" when it did not
}

// Sitting reports whether c is still deliberating.
func (c *Council) Sitting() bool { return c != nil && c.End.IsZero() }

// CouncilChip is one piece of context Convene offers the seats.
type CouncilChip struct {
	Key, Label string
	Mono       bool // a file name
	Add, Del   int  // a diff's lines, both 0 for none
}

// Convene is what the Convene view starts from.
type Convene struct {
	Question string // from the agent's last reply
	From     string // where Question came from, "Claude's last reply"
	Context  []CouncilChip
	Seats    []CouncilSeat
	Rounds   int    // [council] rounds
	Blocked  string // why no council can start here, "" when one can
	Agent    string // the tab agent's name, "Claude"
}

// CouncilKind is what a CouncilAction asks for.
type CouncilKind uint8

const (
	CouncilConvene  CouncilKind = iota // Question, Context and Rounds
	CouncilStop                        // stop the sitting council
	CouncilPeek                        // show Seat's hidden pane
	CouncilSend                        // send the verdict to the tab's agent
	CouncilSettings                    // open Settings on Council
)

// CouncilAction is a Council tab button the window acts on.
type CouncilAction struct {
	Kind     CouncilKind
	Question string
	Context  []string // the keys of the chips left on
	Rounds   int
	Seat     string
}

// councilUI is the Council tab's state between frames.
type councilUI struct {
	q        widget.Editor
	seeded   string          // the question q was filled from
	off      map[string]bool // context chips turned off, by key
	rounds   int             // the pick, 0 for Convene.Rounds
	follow   bool            // Follow up: Convene over a finished council
	r1, seat bool            // Round 1's and the Seats fold are open

	chips                             map[string]*widget.Clickable
	answers, rebut, settings          widget.Clickable
	convene, stop, peek               widget.Clickable
	followB, copyB, send, r1B, seatsB widget.Clickable
	peekSeat                          map[string]*widget.Clickable
	copied                            time.Time
	tag                               int  // the tab's keyboard focus, for Space and Enter
	keys                              bool // the tab holds the keyboard
	actions                           []CouncilAction
}

// CouncilActions returns and clears the Council tab's actions this frame.
func (p *Panel) CouncilActions() []CouncilAction {
	a := p.cn.actions
	p.cn.actions = nil
	return a
}

// AskCouncil opens the Council tab on Convene with question, or with
// Convene's own when question is "".
func (p *Panel) AskCouncil(question string) {
	p.SetView(ViewCouncil)
	p.cn.follow = true
	p.cn.seeded = "\x00" // fill again on the next frame
	if question != "" {
		p.cn.q.SetText(question)
		p.cn.seeded = question
	}
}

type councilStage uint8

const (
	stageConvene councilStage = iota
	stageDeliberate
	stageVerdict
)

func (p *Panel) councilStage(in *Input) councilStage {
	c := in.Council
	switch {
	case c == nil || p.cn.follow && !c.Sitting():
		return stageConvene
	case c.Verdict == nil:
		return stageDeliberate
	}
	return stageVerdict
}

func clickOf(m *map[string]*widget.Clickable, k string) *widget.Clickable {
	if *m == nil {
		*m = map[string]*widget.Clickable{}
	}
	c := (*m)[k]
	if c == nil {
		c = new(widget.Clickable)
		(*m)[k] = c
	}
	return c
}

// councilRounds is the rounds Convene starts.
func (p *Panel) councilRounds(in *Input) int {
	if p.cn.rounds != 0 {
		return p.cn.rounds
	}
	return min(2, max(1, in.Convene.Rounds))
}

// councilUpdate takes the Council tab's clicks and keys.
func (p *Panel) councilUpdate(gtx layout.Context, in *Input) {
	cn := &p.cn
	if in.Council != nil && in.Council.Sitting() {
		cn.follow = false
	}
	cv := &in.Convene
	if cn.seeded != cv.Question && (cn.seeded == "\x00" || cn.q.Text() == cn.seeded || cn.q.Len() == 0) {
		cn.q.SetText(cv.Question)
		cn.seeded = cv.Question
	}
	for _, ch := range cv.Context {
		for clickOf(&cn.chips, ch.Key).Clicked(gtx) {
			if cn.off == nil {
				cn.off = map[string]bool{}
			}
			cn.off[ch.Key] = !cn.off[ch.Key]
		}
	}
	for cn.answers.Clicked(gtx) {
		cn.rounds = 1
	}
	for cn.rebut.Clicked(gtx) {
		cn.rounds = 2
	}
	act := func(a CouncilAction) { cn.actions = append(cn.actions, a) }
	for cn.settings.Clicked(gtx) {
		act(CouncilAction{Kind: CouncilSettings})
	}
	convene := false
	for cn.convene.Clicked(gtx) {
		convene = true
	}
	cn.q.Submit = false
	for {
		ev, ok := gtx.Event(key.Filter{Focus: &cn.q, Name: key.NameReturn, Required: key.ModShortcut},
			key.Filter{Focus: &cn.q, Name: key.NameEnter, Required: key.ModShortcut})
		if !ok {
			break
		}
		if e, ok := ev.(key.Event); ok && e.State == key.Press {
			convene = true
		}
	}
	stage := p.councilStage(in)
	if convene && stage == stageConvene && cv.Blocked == "" {
		if q := strings.TrimSpace(cn.q.Text()); q != "" {
			var ctx []string
			for _, ch := range cv.Context {
				if !cn.off[ch.Key] {
					ctx = append(ctx, ch.Key)
				}
			}
			act(CouncilAction{Kind: CouncilConvene, Question: q, Context: ctx, Rounds: p.councilRounds(in)})
			cn.follow, cn.r1, cn.seat = false, false, false
		}
	}
	for cn.stop.Clicked(gtx) {
		act(CouncilAction{Kind: CouncilStop})
	}
	for cn.peek.Clicked(gtx) {
		if s := peekTarget(in.Council); s != "" {
			act(CouncilAction{Kind: CouncilPeek, Seat: s})
		}
	}
	if in.Council != nil {
		for _, s := range in.Council.Seats {
			for clickOf(&cn.peekSeat, s.Name).Clicked(gtx) {
				act(CouncilAction{Kind: CouncilPeek, Seat: s.Name})
			}
		}
	}
	for cn.r1B.Clicked(gtx) {
		cn.r1 = !cn.r1
	}
	for cn.seatsB.Clicked(gtx) {
		cn.seat = !cn.seat
	}
	for cn.followB.Clicked(gtx) {
		cn.follow = true
		cn.q.SetText("")
		cn.seeded = ""
		gtx.Execute(key.FocusCmd{Tag: &cn.q})
	}
	if v := in.Council; v != nil && v.Verdict != nil {
		for cn.copyB.Clicked(gtx) {
			gtx.Execute(clipboard.WriteCmd{Type: "application/text", Data: io.NopCloser(strings.NewReader(verdictText(v)))})
			cn.copied = gtx.Now
		}
		for cn.send.Clicked(gtx) {
			act(CouncilAction{Kind: CouncilSend})
		}
	}
	p.editing = p.editing || gtx.Focused(&cn.q)
}

// councilFocus gives the Council tab the keyboard on a press on its
// background, and takes Space (peek a seat) and Enter (send the verdict)
// while it holds it; Esc gives it back.
func (p *Panel) councilFocus(gtx layout.Context, in *Input) {
	tag := &p.cn.tag
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: tag, Kinds: pointer.Press})
		if !ok {
			break
		}
		if _, ok := ev.(pointer.Event); ok {
			gtx.Execute(key.FocusCmd{Tag: tag})
		}
	}
	for {
		ev, ok := gtx.Event(key.FocusFilter{Target: tag}, key.Filter{Focus: tag, Name: key.NameSpace},
			key.Filter{Focus: tag, Name: key.NameReturn}, key.Filter{Focus: tag, Name: key.NameEnter},
			key.Filter{Focus: tag, Name: key.NameEscape})
		if !ok {
			break
		}
		if f, ok := ev.(key.FocusEvent); ok {
			p.cn.keys = f.Focus
			continue
		}
		e, ok := ev.(key.Event)
		if !ok || e.State != key.Press || e.Modifiers != 0 {
			continue
		}
		if e.Name == key.NameEscape {
			gtx.Execute(key.FocusCmd{Tag: nil})
			continue
		}
		switch stage := p.councilStage(in); {
		case e.Name == key.NameSpace && stage == stageDeliberate:
			if s := peekTarget(in.Council); s != "" {
				p.cn.actions = append(p.cn.actions, CouncilAction{Kind: CouncilPeek, Seat: s})
			}
		case e.Name != key.NameSpace && stage == stageVerdict:
			p.cn.actions = append(p.cn.actions, CouncilAction{Kind: CouncilSend})
		}
	}
}

// peekTarget is the seat Peek a seat shows: the first still writing, else
// the first seat.
func peekTarget(c *Council) string {
	if c == nil || len(c.Seats) == 0 {
		return ""
	}
	if n := len(c.Turns); n > 0 {
		for _, t := range c.Turns[n-1] {
			if t.End.IsZero() {
				return t.Seat
			}
		}
	}
	return c.Seats[0].Name
}

// leading is the position most turns hold, the first of a tie; "" when
// none has one yet.
func leading(turns []CouncilTurn) string {
	best, n := "", 0
	for _, t := range turns {
		if t.Position == "" {
			continue
		}
		if c := holding(turns, t.Position); c > n {
			best, n = t.Position, c
		}
	}
	return best
}

func holding(turns []CouncilTurn, pos string) int {
	n := 0
	for _, t := range turns {
		if t.Position != "" && strings.EqualFold(t.Position, pos) {
			n++
		}
	}
	return n
}

// moved reports whether seat's position in round r differs from its last
// round's.
func moved(c *Council, r int, seat string) bool {
	if r == 0 {
		return false
	}
	a, b := seatTurn(c.Turns[r-1], seat), seatTurn(c.Turns[r], seat)
	return a != nil && b != nil && a.Position != "" && b.Position != "" && !strings.EqualFold(a.Position, b.Position)
}

func seatTurn(turns []CouncilTurn, seat string) *CouncilTurn {
	for i := range turns {
		if turns[i].Seat == seat {
			return &turns[i]
		}
	}
	return nil
}

// agreeLine is the positions card's foot: how many hold the leading
// position after each round, "2 of 3 after round 1. 2 of 3 so far in
// round 2, one seat still writing."
func agreeLine(c *Council) string {
	var out []string
	for r, ts := range c.Turns {
		n := holding(ts, leading(ts))
		writing := 0
		for _, t := range ts {
			if t.End.IsZero() {
				writing++
			}
		}
		switch {
		case writing == 0:
			out = append(out, fmt.Sprintf("%d of %d after round %d.", n, len(ts), r+1))
		case writing == 1:
			out = append(out, fmt.Sprintf("%d of %d so far in round %d, one seat still writing.", n, len(ts), r+1))
		default:
			out = append(out, fmt.Sprintf("%d of %d so far in round %d, %d seats still writing.", n, len(ts), r+1, writing))
		}
	}
	return strings.Join(out, " ")
}

// roundName is round r's name, 0-based: "answers", then "rebuttals".
func roundName(r int) string {
	if r == 0 {
		return "answers"
	}
	return "rebuttals"
}

// councilStatus is Deliberate's status line, "Round 2 of 2, rebuttals".
func councilStatus(c *Council) string {
	switch n := len(c.Turns); {
	case c.Err != "":
		return "Stopped: " + c.Err
	case !c.End.IsZero():
		return "Stopped"
	case n == 0:
		return "Starting the seats"
	case n == c.Rounds && roundDone(c.Turns[n-1]):
		return c.Chair + " is writing the verdict"
	default:
		return fmt.Sprintf("Round %d of %d, %s", n, c.Rounds, roundName(n-1))
	}
}

func roundDone(ts []CouncilTurn) bool {
	for _, t := range ts {
		if t.End.IsZero() {
			return false
		}
	}
	return len(ts) > 0
}

// roundTook is how long round ts took, from its first start to its last end.
func roundTook(ts []CouncilTurn) time.Duration {
	var a, b time.Time
	for _, t := range ts {
		if a.IsZero() || t.Start.Before(a) {
			a = t.Start
		}
		if t.End.After(b) {
			b = t.End
		}
	}
	if a.IsZero() || b.IsZero() {
		return 0
	}
	return b.Sub(a)
}

// seatTook is how long seat's turns took in all.
func seatTook(c *Council, seat string) time.Duration {
	var d time.Duration
	for _, ts := range c.Turns {
		if t := seatTurn(ts, seat); t != nil && !t.End.IsZero() {
			d += t.End.Sub(t.Start)
		}
	}
	return d
}

// verdictText is the verdict as Markdown, for Copy.
func verdictText(c *Council) string {
	v := c.Verdict
	var b strings.Builder
	fmt.Fprintf(&b, "Council verdict: %s\n\n", c.Question)
	for _, a := range v.Agreed {
		fmt.Fprintf(&b, "- %s\n", a)
	}
	for _, s := range v.Splits {
		fmt.Fprintf(&b, "\nSplit: %s\n", s.Point)
		for _, vt := range s.Votes {
			side := "Against"
			if vt.For {
				side = "For"
			}
			fmt.Fprintf(&b, "- %s: %s, %s\n", vt.Seat, side, vt.Why)
		}
	}
	if v.Handoff != "" {
		fmt.Fprintf(&b, "\n%s\n", v.Handoff)
	}
	return b.String()
}

func seatOf(c *Council, name string) CouncilSeat {
	for _, s := range c.Seats {
		if s.Name == name {
			return s
		}
	}
	return CouncilSeat{Name: name}
}

// --- drawing ---

// meterWarn is the usage percent from which a seat's meter turns yellow.
const meterWarn = 75

func (d *drawer) council() []layout.Widget {
	switch d.p.councilStage(d.in) {
	case stageDeliberate:
		return d.deliberate()
	case stageVerdict:
		return d.verdict()
	}
	return d.convene()
}

// councilFoot is the Council tab's footer row, under a hairline.
func (d *drawer) councilFoot(gtx layout.Context) layout.Dimensions {
	cn, th := &d.p.cn, d.th
	var left, right []layout.Widget
	switch d.p.councilStage(d.in) {
	case stageConvene:
		cv := &d.in.Convene
		if cv.Blocked != "" {
			left = append(left, d.iconLine("circle-alert", d.c.yellow, cv.Blocked))
		} else {
			left = append(left, d.pathLine(icLock, d.c.muted, "No seat edits files"))
		}
		ok := cv.Blocked == "" && strings.TrimSpace(cn.q.Text()) != ""
		right = append(right, func(gtx layout.Context) layout.Dimensions {
			return kit.ButtonHint(gtx, th, &cn.convene, kit.Primary.When(ok), kit.Medium, "Convene", "Ctrl+Enter")
		})
	case stageDeliberate:
		c := d.in.Council
		if c.Sitting() {
			left = append(left, func(gtx layout.Context) layout.Dimensions {
				return kit.Button(gtx, th, &cn.stop, kit.Ghost, kit.Medium, "Stop")
			})
		} else {
			left = append(left, func(gtx layout.Context) layout.Dimensions {
				return kit.Button(gtx, th, &cn.followB, kit.Ghost, kit.Medium, "New question")
			})
		}
		right = append(right, func(gtx layout.Context) layout.Dimensions {
			return kit.ButtonHint(gtx, th, &cn.peek, kit.Secondary, kit.Medium, "Peek a seat", "Space")
		})
	case stageVerdict:
		agent := d.in.Convene.Agent
		if agent == "" {
			agent = "agent"
		}
		left = append(left, func(gtx layout.Context) layout.Dimensions {
			return kit.Button(gtx, th, &cn.followB, kit.Ghost, kit.Medium, "Follow up")
		})
		copyLabel := "Copy"
		if !cn.copied.IsZero() && gtx.Now.Sub(cn.copied) < 1500*time.Millisecond {
			copyLabel = "Copied"
			gtx.Execute(op.InvalidateCmd{At: cn.copied.Add(1500 * time.Millisecond)})
		}
		right = append(right,
			func(gtx layout.Context) layout.Dimensions {
				return kit.ButtonHint(gtx, th, &cn.send, kit.Primary, kit.Medium, "Send to "+agent, "Enter")
			},
			func(gtx layout.Context) layout.Dimensions {
				return kit.Button(gtx, th, &cn.copyB, kit.Secondary, kit.Medium, copyLabel)
			})
	}
	w := gtx.Constraints.Max.X
	paint.FillShape(gtx.Ops, d.c.border, clip.Rect{Max: image.Pt(w, gtx.Dp(1))}.Op())
	dims := layout.Inset{Top: 12, Bottom: 12, Left: 16, Right: 16}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		var parts []part
		for i, l := range left {
			parts = append(parts, part{gap: gapIf(i > 0, gtx.Dp(8)), w: l})
		}
		parts = append(parts, part{flex: true, gap: gtx.Dp(8), w: func(gtx layout.Context) layout.Dimensions {
			return kit.Row(gtx, 8, right...)
		}})
		return rowMid(gtx, parts...)
	})
	return layout.Dimensions{Size: image.Pt(w, dims.Size.Y)}
}

// iconLine is a 14dp lucide icon and a muted 12sp line.
func (d *drawer) iconLine(ic string, col color.NRGBA, txt string) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		return rowFitMid(gtx,
			part{w: func(gtx layout.Context) layout.Dimensions { return sidebar.Icon(gtx, ic, gtx.Dp(14), col) }},
			part{gap: gtx.Dp(6), w: d.ui(12, d.c.muted, txt)})
	}
}

// pathLine is iconLine with an SVG path icon.
func (d *drawer) pathLine(path string, col color.NRGBA, txt string) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		return rowFitMid(gtx,
			part{w: func(gtx layout.Context) layout.Dimensions { return sidebar.IconPath(gtx, path, gtx.Dp(14), col) }},
			part{gap: gtx.Dp(6), w: d.ui(12, d.c.muted, txt)})
	}
}

// rowFitMid is rowFit, its parts centered on the tallest.
func rowFitMid(gtx layout.Context, parts ...part) layout.Dimensions {
	w := 0
	for _, p := range parts {
		_, dm := measure(gtx, p.w)
		w += p.gap + dm.Size.X
	}
	gtx.Constraints.Max.X = min(gtx.Constraints.Max.X, w)
	return rowMid(gtx, parts...)
}

// lbl is a field's 12sp medium label, 8dp over what it names.
func (d *drawer) lbl(txt string, right ...part) layout.Widget {
	return pad(0, 0, 8, 0, func(gtx layout.Context) layout.Dimensions {
		ps := []part{{flex: true, w: d.text(medium(d.th.UIFont), d.th.Sp(theme.Small), d.c.muted, txt, 1)}}
		return rowMid(gtx, append(ps, right...)...)
	})
}

// h3 is a view's 16sp title.
func (d *drawer) h3(txt string) layout.Widget {
	return d.text(semibold(d.th.UIFont), d.th.Sp(theme.Title), d.c.fg, txt, 1)
}

// stack lays ws top to bottom, gap apart.
func stack(gap unit.Dp, ws ...layout.Widget) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		var kids []layout.FlexChild
		for i, w := range ws {
			if i > 0 {
				kids = append(kids, layout.Rigid(layout.Spacer{Height: gap}.Layout))
			}
			kids = append(kids, layout.Rigid(w))
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx, kids...)
	}
}

// card draws w in a 12dp-radius Surface card with a hairline ring.
func (d *drawer) card(w layout.Widget) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		m := op.Record(gtx.Ops)
		dm := w(gtx)
		call := m.Stop()
		rrect(gtx, image.Rectangle{Max: dm.Size}, gtx.Dp(theme.RadiusCard), d.th.Surface, d.th.BorderSubtle)
		call.Add(gtx.Ops)
		return dm
	}
}

// hairline is a 1dp Border line the width of the constraints.
func (d *drawer) hairline(gtx layout.Context) layout.Dimensions {
	w := gtx.Constraints.Max.X
	paint.FillShape(gtx.Ops, d.c.border, clip.Rect{Max: image.Pt(w, gtx.Dp(1))}.Op())
	return layout.Dimensions{Size: image.Pt(w, gtx.Dp(1))}
}

// seatMark is a seat's agent mark, 16dp.
func (d *drawer) seatMark(p model.Provider) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		return sidebar.AgentMark(gtx, p, gtx.Dp(16), d.c.fg)
	}
}

// chipBox is a 6dp-radius chip h dp tall with w inside, 8dp in.
func chipBox(gtx layout.Context, h unit.Dp, fill, ring color.NRGBA, w layout.Widget) layout.Dimensions {
	gtx.Constraints.Min = image.Point{}
	call, dm := measure(gtx, w)
	size := image.Pt(dm.Size.X+gtx.Dp(16), gtx.Dp(h))
	rrect(gtx, image.Rectangle{Max: size}, gtx.Dp(theme.RadiusControl), fill, ring)
	o := op.Offset(image.Pt(gtx.Dp(8), (size.Y-dm.Size.Y)/2)).Push(gtx.Ops)
	call.Add(gtx.Ops)
	o.Pop()
	return layout.Dimensions{Size: size, Baseline: size.Y - (size.Y-dm.Size.Y)/2 - dm.Size.Y + dm.Baseline}
}

// tinted is a status chip in accent c: its 14% fill and readable text.
func (d *drawer) tinted(c color.NRGBA, h unit.Dp, ic string, txt string) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		bg, fg := d.th.Chip(c, d.th.Surface)
		return chipBox(gtx, h, bg, theme.Transparent, func(gtx layout.Context) layout.Dimensions {
			var ps []part
			if ic != "" {
				ps = append(ps, part{w: func(gtx layout.Context) layout.Dimensions { return sidebar.Icon(gtx, ic, gtx.Dp(13), fg) }})
			}
			ps = append(ps, part{gap: gapIf(ic != "", gtx.Dp(6)), w: d.text(medium(d.th.UIFont), d.th.Sp(theme.Small), fg, txt, 1)})
			return rowFitMid(gtx, ps...)
		})
	}
}

// --- Convene ---

func (d *drawer) convene() []layout.Widget {
	cn, cv, th := &d.p.cn, &d.in.Convene, d.th
	from := cv.From
	if from == "" {
		from = "the chat"
	}
	question := stack(0, d.lbl("Question"), func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		px, py := gtx.Dp(12), gtx.Dp(10)
		inner := gtx
		inner.Constraints = layout.Constraints{Min: image.Pt(gtx.Constraints.Max.X-2*px, 0), Max: image.Pt(gtx.Constraints.Max.X-2*px, gtx.Dp(200))}
		m := op.Record(gtx.Ops)
		dm := stack(8, func(gtx layout.Context) layout.Dimensions {
			e := &cn.q
			e.SingleLine = false
			ed := e.Layout(gtx, th.Shaper, th.UIFont, th.Sp(theme.Body), material(gtx, d.c.fg), material(gtx, theme.Mix(th.Surface, d.c.primary, 0.35)))
			if e.Len() == 0 {
				label(gtx, th, th.UIFont, th.Sp(theme.Body), d.c.quiet, "What should the seats answer?", 0)
			}
			return ed
		}, d.ui(12, th.TextQuiet, "From "+from+". Edit it before you convene."))(inner)
		call := m.Stop()
		size := image.Pt(gtx.Constraints.Max.X, dm.Size.Y+2*py)
		ring := d.c.border2
		if gtx.Focused(&cn.q) {
			ring = d.c.primary
		}
		rrect(gtx, image.Rectangle{Max: size}, gtx.Dp(theme.RadiusPopover), th.Surface, ring)
		o := op.Offset(image.Pt(px, py)).Push(gtx.Ops)
		call.Add(gtx.Ops)
		o.Pop()
		return layout.Dimensions{Size: size}
	})
	out := []layout.Widget{d.h3("Ask the council"), question}
	if len(cv.Context) > 0 {
		out = append(out, stack(0, d.lbl("Context the seats get"), func(gtx layout.Context) layout.Dimensions {
			var ws []layout.Widget
			for _, ch := range cv.Context {
				ws = append(ws, d.contextChip(ch))
			}
			return wrapRow(gtx, gtx.Dp(6), ws...)
		}))
	}
	settings := part{w: func(gtx layout.Context) layout.Dimensions {
		col := d.c.muted
		if cn.settings.Hovered() {
			col = d.c.fg
		}
		return clickable(gtx, &cn.settings, d.text(medium(th.UIFont), th.Sp(theme.Small), col, "Settings", 1))
	}}
	out = append(out, stack(0, d.lbl("Seats, with each one's weekly limit", settings), d.seatsCard(cv.Seats)))
	rounds := d.p.councilRounds(d.in)
	out = append(out, stack(0, d.lbl("Rounds"), func(gtx layout.Context) layout.Dimensions {
		gap := gtx.Dp(6)
		w := (gtx.Constraints.Max.X - gap) / 2
		a := fixed(w, d.segButton(&cn.answers, "Answers only", rounds == 1))
		b := fixed(w, d.segButton(&cn.rebut, "Answer, then rebut", rounds == 2))
		return row(gtx, part{w: a}, part{gap: gap, w: b})
	}))
	return []layout.Widget{stack(14, out...)}
}

func (d *drawer) contextChip(ch CouncilChip) layout.Widget {
	cn, th := &d.p.cn, d.th
	btn := clickOf(&cn.chips, ch.Key)
	on := !cn.off[ch.Key]
	return func(gtx layout.Context) layout.Dimensions {
		fill, ring, fg, ic := th.SurfaceSecondary, theme.Transparent, d.c.fg, "check"
		icCol := d.c.green
		if !on {
			fill, ring, fg, ic, icCol = theme.Transparent, d.c.border2, d.c.muted, "plus", d.c.muted
		}
		if btn.Hovered() {
			fill = theme.Mix(fill, th.Fg, 0.05)
		}
		return clickable(gtx, btn, func(gtx layout.Context) layout.Dimensions {
			return chipBox(gtx, 24, fill, ring, func(gtx layout.Context) layout.Dimensions {
				f := th.UIFont
				if ch.Mono {
					f = th.MonoFont
				}
				ps := []part{
					{w: func(gtx layout.Context) layout.Dimensions { return sidebar.Icon(gtx, ic, gtx.Dp(13), icCol) }},
					{gap: gtx.Dp(6), w: d.text(f, th.Sp(theme.Small), fg, ch.Label, 1)},
				}
				if ch.Add != 0 || ch.Del != 0 {
					ps = append(ps,
						part{gap: gtx.Dp(4), w: d.text(th.UIFont, th.Sp(theme.Small), d.c.green, fmt.Sprintf("+%d", ch.Add), 1)},
						part{gap: gtx.Dp(4), w: d.text(th.UIFont, th.Sp(theme.Small), d.c.red, fmt.Sprintf("-%d", ch.Del), 1)})
				}
				return rowFitMid(gtx, ps...)
			})
		})
	}
}

// segButton is one of a segmented pair: Primary when on.
func (d *drawer) segButton(c *widget.Clickable, txt string, on bool) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		th := d.th
		size := image.Pt(gtx.Constraints.Max.X, gtx.Dp(30))
		fill, ring, fg := th.Surface, d.c.border2, d.c.fg
		if on {
			fill, ring, fg = th.Primary, theme.Transparent, th.OnPrimary
		} else if c.Hovered() {
			fill = th.Hover
		}
		return clickable(gtx, c, func(gtx layout.Context) layout.Dimensions {
			rrect(gtx, image.Rectangle{Max: size}, gtx.Dp(theme.RadiusControl), fill, ring)
			call, dm := measure(gtx, d.text(semibold(th.UIFont), th.Sp(theme.Body), fg, txt, 1))
			o := op.Offset(size.Sub(dm.Size).Div(2)).Push(gtx.Ops)
			call.Add(gtx.Ops)
			o.Pop()
			return layout.Dimensions{Size: size}
		})
	}
}

// seatsCard lists the seats with their weekly limit meters.
func (d *drawer) seatsCard(seats []CouncilSeat) layout.Widget {
	th := d.th
	if len(seats) == 0 {
		return d.card(pad(12, 12, 12, 12, d.ui(12.5, d.c.muted, "No seats yet. Pick two to five presets in Settings, Council.")))
	}
	return d.card(func(gtx layout.Context) layout.Dimensions {
		var ws []layout.Widget
		for i, s := range seats {
			if i > 0 {
				ws = append(ws, d.hairline)
			}
			ws = append(ws, func(gtx layout.Context) layout.Dimensions {
				gtx.Constraints.Min.Y = gtx.Dp(44)
				return layout.Inset{Top: 10, Bottom: 10, Left: 12, Right: 12}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					gtx.Constraints.Min.Y = 0
					name := th.Fg
					if s.SitsOut {
						name = d.c.muted
					}
					return rowMid(gtx,
						part{w: d.seatMark(s.Provider)},
						part{gap: gtx.Dp(10), w: d.text(semibold(th.UIFont), th.Sp(theme.Body), name, s.Name, 1)},
						part{gap: gtx.Dp(10), flex: true, w: d.text(th.UIFont, th.Sp(theme.Small), d.c.muted, s.Summary, 1)},
						part{gap: gtx.Dp(10), w: d.seatMeter(s)},
					)
				})
			})
		}
		return stack(0, ws...)(gtx)
	})
}

// seatMeter is a seat's 36x4 weekly usage bar and its percent.
func (d *drawer) seatMeter(s CouncilSeat) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		if s.Limit < 0 {
			return d.ui(12, d.c.quiet, "no limit read")(gtx)
		}
		col := d.c.green
		switch {
		case s.SitsOut:
			col = d.c.red
		case s.Limit >= meterWarn:
			col = d.c.yellow
		}
		txt := fmt.Sprintf("%d%%", s.Limit)
		if s.SitsOut {
			txt += " sits out"
		}
		bar := func(gtx layout.Context) layout.Dimensions {
			w, h := gtx.Dp(36), gtx.Dp(4)
			rrect(gtx, image.Rect(0, 0, w, h), gtx.Dp(2), d.th.SurfaceElevated, theme.Transparent)
			if f := w * min(100, s.Limit) / 100; f > 0 {
				rrect(gtx, image.Rect(0, 0, f, h), gtx.Dp(2), col, theme.Transparent)
			}
			return layout.Dimensions{Size: image.Pt(w, h)}
		}
		return rowFitMid(gtx, part{w: bar}, part{gap: gtx.Dp(6), w: d.text(d.th.UIFont, d.th.Sp(theme.Small), d.c.muted, txt, 1)})
	}
}

// --- Deliberate ---

func (d *drawer) deliberate() []layout.Widget {
	c, cn, th := d.in.Council, &d.p.cn, d.th
	status := councilStatus(c)
	head := stack(8, d.text(th.UIFont, th.Sp(theme.Body), d.c.fg, c.Question, 0), func(gtx layout.Context) layout.Dimensions {
		col := d.c.blue
		lead := func(gtx layout.Context) layout.Dimensions {
			d.p.live = true
			return spinner(gtx, gtx.Dp(14), d.c.bg, col, d.t)
		}
		if !c.Sitting() {
			col = d.c.muted
			if c.Err != "" {
				col = d.c.red
			}
			lead = func(gtx layout.Context) layout.Dimensions { return sidebar.Icon(gtx, "circle-alert", gtx.Dp(14), col) }
		}
		end := c.End
		if end.IsZero() {
			end = d.in.Now
			d.p.tick = true
		}
		return rowFitMid(gtx,
			part{w: lead},
			part{gap: gtx.Dp(8), w: d.text(medium(th.UIFont), th.Sp(theme.Small), col, status, 1)},
			part{gap: gtx.Dp(8), w: d.ui(12, d.c.muted, "·")},
			part{gap: gtx.Dp(8), w: d.ui(12, d.c.muted, duration(end.Sub(c.Start)))})
	})
	out := []layout.Widget{head}
	if len(c.Turns) > 0 {
		out = append(out, d.positions(c))
		last := len(c.Turns) - 1
		out = append(out, d.text(medium(th.UIFont), th.Sp(theme.Small), d.c.muted, fmt.Sprintf("Round %d, %s", last+1, roundName(last)), 1))
		for _, t := range c.Turns[last] {
			out = append(out, d.turn(c, t))
		}
		for r := last - 1; r >= 0; r-- {
			ts := c.Turns[r]
			out = append(out, d.fold(&cn.r1B, cn.r1, fmt.Sprintf("Round %d, %s", r+1, roundName(r)), fmt.Sprintf("%d done · %s", len(ts), duration(roundTook(ts)))))
			if cn.r1 {
				for _, t := range ts {
					out = append(out, d.turn(c, t))
				}
			}
		}
	}
	return []layout.Widget{stack(14, out...)}
}

// positions is the seats-by-rounds grid of stances.
func (d *drawer) positions(c *Council) layout.Widget {
	th := d.th
	return d.card(func(gtx layout.Context) layout.Dimensions {
		first := gtx.Dp(92)
		colW := (gtx.Constraints.Max.X - first) / max(1, c.Rounds)
		cell := func(w int, minH unit.Dp, top, bottom unit.Dp, wd layout.Widget) layout.Widget {
			return fixed(w, func(gtx layout.Context) layout.Dimensions {
				gtx.Constraints.Min.Y = gtx.Dp(minH)
				return layout.Inset{Top: top, Bottom: bottom, Left: 12, Right: 12}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					gtx.Constraints.Min.Y = max(0, gtx.Constraints.Min.Y-gtx.Dp(top+bottom))
					return layout.W.Layout(gtx, wd)
				})
			})
		}
		hd := []part{{w: cell(first, 32, 10, 4, func(gtx layout.Context) layout.Dimensions { return layout.Dimensions{} })}}
		for r := 0; r < c.Rounds; r++ {
			hd = append(hd, part{w: cell(colW, 32, 10, 4, d.text(medium(th.UIFont), th.Sp(theme.Small), d.c.muted, fmt.Sprintf("Round %d", r+1), 1))})
		}
		rows := []layout.Widget{func(gtx layout.Context) layout.Dimensions { return row(gtx, hd...) }}
		for _, s := range c.Seats {
			btn := clickOf(&d.p.cn.peekSeat, s.Name)
			ps := []part{{w: cell(first, 38, 8, 8, func(gtx layout.Context) layout.Dimensions {
				return clickable(gtx, btn, func(gtx layout.Context) layout.Dimensions {
					col := d.c.fg
					if btn.Hovered() {
						col = d.c.primary
					}
					return rowFitMid(gtx, part{w: d.seatMark(s.Provider)}, part{gap: gtx.Dp(6), w: d.text(semibold(th.UIFont), th.Sp(theme.Body), col, s.Name, 1)})
				})
			})}}
			for r := 0; r < c.Rounds; r++ {
				ps = append(ps, part{w: cell(colW, 38, 8, 8, d.stance(c, r, s.Name))})
			}
			rows = append(rows, d.hairline, func(gtx layout.Context) layout.Dimensions { return rowMid(gtx, ps...) })
		}
		rows = append(rows, d.hairline, pad(8, 12, 8, 12, d.text(th.UIFont, th.Sp(theme.Small), d.c.muted, agreeLine(c), 0)))
		return stack(0, rows...)(gtx)
	})
}

// stance is seat's position chip in round r: green with the leading
// position, red against it, "writing" with a spinner, and "moved" after
// one that changed since the last round.
func (d *drawer) stance(c *Council, r int, seat string) layout.Widget {
	th := d.th
	return func(gtx layout.Context) layout.Dimensions {
		if r >= len(c.Turns) {
			return layout.Dimensions{}
		}
		t := seatTurn(c.Turns[r], seat)
		switch {
		case t == nil:
			return layout.Dimensions{}
		case t.Position == "" && t.End.IsZero() && c.Sitting():
			d.p.live = true
			return rowFitMid(gtx,
				part{w: func(gtx layout.Context) layout.Dimensions {
					return spinner(gtx, gtx.Dp(12), d.c.bg, sidebar.AgentColor(seatOf(c, seat).Provider, d.c.fg), d.t)
				}},
				part{gap: gtx.Dp(6), w: d.ui(12, d.c.muted, "writing")})
		case t.Position == "":
			return d.ui(12, d.c.quiet, "no position")(gtx)
		}
		accent := d.c.red
		if strings.EqualFold(t.Position, leading(c.Turns[r])) {
			accent = d.c.green
		}
		ws := []layout.Widget{d.tinted(accent, 22, "", t.Position)}
		if moved(c, r, seat) {
			ws = append(ws, pad(4, 0, 4, 0, func(gtx layout.Context) layout.Dimensions {
				return rowFitMid(gtx,
					part{w: func(gtx layout.Context) layout.Dimensions {
						return sidebar.IconPath(gtx, icArrowRight, gtx.Dp(14), d.c.yellow)
					}},
					part{gap: gtx.Dp(4), w: d.text(th.UIFont, th.Sp(theme.Small), d.c.yellow, "moved", 1)})
			}))
		}
		return wrapRow(gtx, gtx.Dp(4), ws...)
	}
}

// turn is one seat's message: who, whom it answers, how long it took or
// "writing", and its text indented under the mark.
func (d *drawer) turn(c *Council, t CouncilTurn) layout.Widget {
	th := d.th
	s := seatOf(c, t.Seat)
	return func(gtx layout.Context) layout.Dimensions {
		writing := t.End.IsZero() && c.Sitting()
		top := []part{{w: d.seatMark(s.Provider)}, {gap: gtx.Dp(8), w: d.text(semibold(th.UIFont), th.Sp(theme.Body), d.c.fg, t.Seat, 1)}}
		if len(t.ReplyTo) > 0 {
			top = append(top, part{gap: gtx.Dp(8), w: func(gtx layout.Context) layout.Dimensions {
				return rowFitMid(gtx,
					part{w: func(gtx layout.Context) layout.Dimensions {
						return sidebar.IconPath(gtx, icReply, gtx.Dp(14), d.c.muted)
					}},
					part{gap: gtx.Dp(4), w: d.ui(12, d.c.muted, strings.Join(t.ReplyTo, ", "))})
			}})
		}
		var right layout.Widget
		switch {
		case writing:
			right = d.ui(12, d.c.muted, "writing")
		case !t.End.IsZero():
			right = func(gtx layout.Context) layout.Dimensions {
				return rowFitMid(gtx,
					part{w: func(gtx layout.Context) layout.Dimensions { return sidebar.Icon(gtx, "check", gtx.Dp(14), d.c.green) }},
					part{gap: gtx.Dp(6), w: d.ui(12, d.c.muted, duration(t.End.Sub(t.Start)))})
			}
		}
		if right != nil {
			top = append(top, part{flex: true, gap: gtx.Dp(8), w: func(gtx layout.Context) layout.Dimensions {
				gtx.Constraints.Min.X = gtx.Constraints.Max.X
				return layout.E.Layout(gtx, right)
			}})
		}
		text := t.Text
		if text == "" && writing {
			text = "…"
		}
		body := pad(0, 0, 0, 24, func(gtx layout.Context) layout.Dimensions {
			call, dm := measure(gtx, d.text(th.UIFont, th.Sp(theme.Body), theme.Mix(d.c.muted, d.c.fg, 0.75), text, 0))
			call.Add(gtx.Ops)
			if writing {
				// The mock's block caret after the last word: under it, at
				// the text's end corner.
				d.p.live = true
				h := gtx.Dp(14)
				x, y := dm.Size.X+gtx.Dp(2), dm.Size.Y-h-gtx.Dp(2)
				if x+gtx.Dp(7) > gtx.Constraints.Max.X {
					x, y = 0, dm.Size.Y+gtx.Dp(2)
				}
				col := sidebar.AgentColor(s.Provider, d.c.fg)
				col.A = uint8(float32(col.A) * pulse(d.t))
				rrect(gtx, image.Rect(x, max(0, y), x+gtx.Dp(7), max(0, y)+h), gtx.Dp(1), col, theme.Transparent)
			}
			return dm
		})
		return stack(4, func(gtx layout.Context) layout.Dimensions { return rowMid(gtx, top...) }, body)(gtx)
	}
}

// fold is a folded section's 36dp card row: a chevron, a title and a
// quiet summary at the right.
func (d *drawer) fold(c *widget.Clickable, open bool, title, summary string) layout.Widget {
	th := d.th
	return func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		return clickable(gtx, c, d.card(func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints.Min.Y = gtx.Dp(36)
			return layout.Inset{Left: 12, Right: 12}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				ic := "chevron-right"
				if open {
					ic = "chevron-down"
				}
				col := d.c.muted
				if c.Hovered() {
					col = d.c.fg
				}
				return layout.W.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					return rowMid(gtx,
						part{w: func(gtx layout.Context) layout.Dimensions { return sidebar.Icon(gtx, ic, gtx.Dp(14), col) }},
						part{gap: gtx.Dp(8), w: d.text(semibold(th.UIFont), th.Sp(theme.Body), d.c.fg, title, 1)},
						part{gap: gtx.Dp(8), flex: true, w: func(gtx layout.Context) layout.Dimensions {
							gtx.Constraints.Min.X = gtx.Constraints.Max.X
							return layout.E.Layout(gtx, d.ui(12, d.c.muted, summary))
						}})
				})
			})
		}))
	}
}

// --- Verdict ---

func (d *drawer) verdict() []layout.Widget {
	c, cn, th := d.in.Council, &d.p.cn, d.th
	v := c.Verdict
	n := len(c.Seats)
	agree := n
	if k := len(c.Turns); k > 0 {
		agree = holding(c.Turns[k-1], leading(c.Turns[k-1]))
	}
	chips := []part{{w: d.h3("Verdict")}}
	chips = append(chips, part{w: pad(0, 0, 0, 10, d.tinted(d.c.green, 22, "check", fmt.Sprintf("%d of %d agree", agree, n)))})
	if k := len(v.Splits); k > 0 {
		chips = append(chips, part{w: pad(0, 0, 0, 10, d.tinted(d.c.yellow, 22, "", plural(k, "split")))})
	}
	from := "from round 1"
	if len(c.Turns) > 1 {
		from = "from both rounds"
	}
	head := stack(4, func(gtx layout.Context) layout.Dimensions { return rowFitMid(gtx, chips...) },
		d.ui(12, d.c.muted, fmt.Sprintf("%s chaired, %s · %s", c.Chair, from, duration(c.End.Sub(c.Start)))))
	out := []layout.Widget{head}
	if len(v.Agreed) > 0 {
		var pts []layout.Widget
		for _, a := range v.Agreed {
			pts = append(pts, func(gtx layout.Context) layout.Dimensions {
				return row(gtx,
					part{w: pad(2, 0, 0, 0, func(gtx layout.Context) layout.Dimensions { return sidebar.Icon(gtx, "check", gtx.Dp(14), d.c.green) })},
					part{gap: gtx.Dp(10), flex: true, w: d.text(th.UIFont, th.Sp(theme.Body), theme.Mix(d.c.muted, d.c.fg, 0.75), a, 0)})
			})
		}
		out = append(out, stack(8, pts...))
	}
	for _, s := range v.Splits {
		out = append(out, d.splitCard(c, s))
	}
	agent := d.in.Convene.Agent
	if agent == "" {
		agent = "the agent"
	}
	if v.Handoff != "" {
		lbl := "For " + agent
		if v.Sent {
			lbl = "Sent to " + agent
		}
		chair := seatOf(c, c.Chair)
		out = append(out, stack(0, d.lbl(lbl), func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints.Min.X = gtx.Constraints.Max.X
			return boxed(gtx, layout.Inset{Top: 10, Bottom: 10, Left: 12, Right: 12}, stack(4,
				func(gtx layout.Context) layout.Dimensions {
					return rowFitMid(gtx, part{w: d.seatMark(chair.Provider)}, part{gap: gtx.Dp(6), w: d.text(th.MonoFont, th.Sp(theme.Small), d.c.muted, "council → "+agent, 1)})
				},
				d.text(th.UIFont, th.Sp(theme.Small), theme.Mix(d.c.muted, d.c.fg, 0.75), v.Handoff, 0)),
				func(sz image.Point) {
					rrect(gtx, image.Rectangle{Max: image.Pt(gtx.Constraints.Max.X, sz.Y)}, gtx.Dp(theme.RadiusPopover), th.SurfaceSecondary, theme.Transparent)
				})
		}))
	}
	var times []string
	for _, s := range c.Seats {
		times = append(times, duration(seatTook(c, s.Name)))
	}
	if v.Tokens > 0 {
		times = append(times, tokens(int64(v.Tokens)))
	}
	out = append(out, d.fold(&cn.seatsB, cn.seat, "Seats", strings.Join(times, " · ")))
	if cn.seat {
		for _, s := range c.Seats {
			var per []string
			for r, ts := range c.Turns {
				if t := seatTurn(ts, s.Name); t != nil && !t.End.IsZero() {
					per = append(per, fmt.Sprintf("round %d %s", r+1, duration(t.End.Sub(t.Start))))
				}
			}
			out = append(out, pad(0, 12, 0, 12, func(gtx layout.Context) layout.Dimensions {
				return rowMid(gtx,
					part{w: d.seatMark(s.Provider)},
					part{gap: gtx.Dp(8), w: d.text(semibold(th.UIFont), th.Sp(theme.Small), d.c.fg, s.Name, 1)},
					part{gap: gtx.Dp(8), flex: true, w: d.ui(12, d.c.muted, s.Summary)},
					part{gap: gtx.Dp(8), w: d.ui(12, d.c.muted, strings.Join(per, " · "))})
			}))
		}
	}
	return []layout.Widget{stack(14, out...)}
}

// splitCard is one split point and each seat's vote.
func (d *drawer) splitCard(c *Council, s CouncilSplit) layout.Widget {
	th := d.th
	return d.card(func(gtx layout.Context) layout.Dimensions {
		ws := []layout.Widget{pad(10, 12, 4, 12, d.text(semibold(th.UIFont), th.Sp(theme.Body), d.c.fg, s.Point, 0))}
		for i, v := range s.Votes {
			seat := seatOf(c, v.Seat)
			bottom := unit.Dp(6)
			if i == len(s.Votes)-1 {
				bottom = 12
			}
			side, col := "Against", d.c.red
			if v.For {
				side, col = "For", d.c.green
			}
			ws = append(ws, pad(6, 12, bottom, 12, func(gtx layout.Context) layout.Dimensions {
				return rowMid(gtx,
					part{w: fixed(gtx.Dp(72), func(gtx layout.Context) layout.Dimensions {
						return rowFitMid(gtx, part{w: d.seatMark(seat.Provider)}, part{gap: gtx.Dp(6), w: d.text(semibold(th.UIFont), th.Sp(theme.Small), d.c.fg, v.Seat, 1)})
					})},
					part{gap: gtx.Dp(8), w: fixed(gtx.Dp(64), d.text(th.UIFont, th.Sp(theme.Small), col, side, 1))},
					part{gap: gtx.Dp(8), flex: true, w: d.ui(12, d.c.muted, v.Why)})
			}))
		}
		return stack(0, ws...)(gtx)
	})
}

// Lucide paths the sidebar's icon set lacks.
const (
	icLock       = "M5 11h14a2 2 0 0 1 2 2v7a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-7a2 2 0 0 1 2-2zM7 11V7a5 5 0 0 1 10 0v4"
	icArrowRight = "M5 12h14M12 5l7 7-7 7"
	icReply      = "M9 17l-5-5 5-5M20 18v-2a4 4 0 0 0-4-4H4"
)
