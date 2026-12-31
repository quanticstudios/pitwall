package panel

import (
	"cmp"
	"fmt"
	"image"
	"image/color"
	"io"
	"math"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"gioui.org/font"
	"gioui.org/io/clipboard"
	gioevent "gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"
	mathfixed "golang.org/x/image/math/fixed"

	"github.com/quanticstudios/pitwall/internal/council"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/parliament"
	"github.com/quanticstudios/pitwall/internal/ui/anim"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/mdview"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// The Council tab: Convene asks the seats a question, Deliberate shows
// their positions and rebuttals while they sit, Verdict the chair's answer
// for the tab's agent.

// Council is the tab's council, sitting or the last one.
type Council = model.Council

// SeatInfo is a [council] seat as Convene shows it: a preset, with its
// agent's weekly usage.
type SeatInfo struct {
	Name     string // the preset's name, "Fable"
	Provider model.Provider
	Summary  string // what it runs, "Claude Code, fable-5-2, high"
	Limit    int    // its agent's weekly usage percent, -1 when unknown
	SitsOut  bool   // at or past [council] sit_out_at: it sits this one out
}

// roundTurn is one seat's turn in one round, as the views draw it.
type roundTurn struct {
	Seat     string
	Provider model.Provider
	Pane     string
	Round    int // 0-based round index
	Position string
	Text     string // its reply without metadata or markdown marks, or live screen text
	Raw      string // its reply with markdown kept and metadata stripped
	ReplyTo  []string
	Start    time.Time
	End      time.Time // zero while it writes
}

// councilRoundsOf is c's turns by round, 1 to Rounds, in seat order; live
// is the end of each writing seat's screen, by seat name.
func councilRoundsOf(c *Council, live map[string]string) [][]roundTurn {
	var out [][]roundTurn
	for r := 1; r <= c.Rounds; r++ {
		var ts []roundTurn
		for _, s := range c.Seats {
			for _, t := range s.Turns {
				if t.Round != r {
					continue
				}
				txt := t.Text
				if t.Ended.IsZero() && txt == "" {
					txt = live[s.Name]
				}
				ts = append(ts, roundTurn{
					Seat: s.Name, Provider: s.Provider, Pane: s.Pane, Round: r - 1,
					Position: t.Position, Text: turnText(txt), Raw: turnMarkdown(txt),
					ReplyTo: t.RepliesTo, Start: t.Started, End: t.Ended,
				})
			}
		}
		if len(ts) == 0 {
			break
		}
		out = append(out, ts)
	}
	return out
}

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
	Seats    []SeatInfo
	Rounds   int    // [council] rounds
	Blocked  string // why no council can start here, "" when one can
	Agent    string // the tab agent's name, "Claude"
	// Parliament offers a parliament beside the council; Depth and MinDepth
	// are [parliament]'s.
	Parliament      bool
	Depth, MinDepth string
}

// CouncilKind is what a CouncilAction asks for.
type CouncilKind uint8

const (
	CouncilConvene  CouncilKind = iota // Question, Context and Rounds
	CouncilStop                        // stop the sitting council
	CouncilPeek                        // show the seat pane Pane
	CouncilSend                        // send the verdict to the tab's agent
	CouncilSettings                    // open Settings on Council
)

// CouncilAction is a Council tab button the window acts on.
type CouncilAction struct {
	Kind     CouncilKind
	Question string
	Context  []string // the keys of the chips left on
	Rounds   int
	Pane     string
	// Parliament convenes one, at Depth, going on from the last ruling with
	// FollowUp.
	Parliament, FollowUp bool
	Depth                string
}

type councilDoc struct {
	src string
	doc mdview.Doc
}

type councilSaved struct {
	open        map[string]bool
	docs        map[string]*councilDoc
	seenCouncil time.Time
	seen        map[string]time.Time
	showConvene bool // Convene shown over a stopped or finished council
}

// councilUI is the Council tab's state between frames.
type councilUI struct {
	q        widget.Editor
	seeded   string          // the question q was filled from
	pinned   bool            // q is a selection Ask the council brought, which no reply replaces
	qBox     int             // the question box's tag, whose press focuses q
	wantQ    bool            // a press asked for q's focus, not yet given
	wantKeys bool            // a press asked for tag's focus, not yet given
	off      map[string]bool // context chips turned off, by key
	rounds   int             // the pick, 0 for Convene.Rounds

	parliament              bool   // Convene starts a parliament
	depth                   string // the pick, "" for Convene.Depth
	asCouncil, asParliament widget.Clickable
	depths                  map[string]*widget.Clickable

	ws    string                  // WorkspaceID whose state is loaded in councilSaved
	saved map[string]councilSaved // per-tab open/docs/seen preserved across tab switches
	councilSaved
	flashKey string
	flashAt  time.Time
	scrollTo string

	chips                         map[string]*widget.Clickable
	answers, rebut, settings      widget.Clickable
	setupSeats                    widget.Clickable
	convene, stop, peek           widget.Clickable
	closeB, askAgain, copyB, send widget.Clickable
	peekSeat                      map[string]*widget.Clickable
	cells                         map[string]*widget.Clickable
	more                          map[string]*widget.Clickable
	copied                        time.Time
	tag                           int  // the tab's keyboard focus, for Space and Enter
	keys                          bool // the tab holds the keyboard
	actions                       []CouncilAction
}

func seatCellKey(seat string, r int) string { return fmt.Sprintf("%s:%d", seat, r) }

// CouncilActions returns and clears the Council tab's actions this frame.
func (p *Panel) CouncilActions() []CouncilAction {
	a := p.cn.actions
	p.cn.actions = nil
	return a
}

// openConvene prepares Convene for typing: it asks for the question field's
// focus and lets the next update prefill it when no draft has been edited.
func (p *Panel) openConvene() {
	p.cn.wantQ, p.cn.wantKeys = true, false
	if p.cn.seeded == "" && p.cn.q.Len() == 0 {
		p.cn.seeded = "\x00"
	}
}

// AskCouncil opens the Council tab on Convene with question, or with
// Convene's own when question is "".
func (p *Panel) AskCouncil(question string) {
	p.SetView(ViewCouncil)
	p.cn.showConvene, p.cn.pinned = true, question != ""
	p.cn.seeded = "\x00" // fill again on the next frame
	p.cn.wantQ, p.cn.wantKeys = true, false
	if question != "" {
		p.cn.q.SetText(question)
		n := p.cn.q.Len()
		p.cn.q.SetCaret(n, n)
	}
}

// switchTab swaps the current councilSaved state with ws's saved state, keeping
// what is open and whether a finished council was closed in each tab's Council view.
func (cn *councilUI) switchTab(ws string) {
	if ws == cn.ws {
		return
	}
	if cn.ws != "" {
		if cn.saved == nil {
			cn.saved = map[string]councilSaved{}
		}
		cn.saved[cn.ws] = cn.councilSaved
	}
	pendingConvene := cn.ws == "" && cn.showConvene
	cn.ws = ws
	cn.councilSaved = cn.saved[ws]
	if pendingConvene {
		cn.showConvene = true
	}
	cn.flashKey, cn.flashAt, cn.scrollTo = "", time.Time{}, ""
}

// DropCouncilTab forgets the saved Council open state of a closed tab.
func (p *Panel) DropCouncilTab(ws string) {
	if ws == "" {
		return
	}
	delete(p.cn.saved, ws)
	if p.cn.ws == ws {
		p.cn.ws = ""
		p.cn.councilSaved = councilSaved{}
	}
}

// ResetCouncil drops the Convene draft: the question, the context left
// out and the rounds picked, as for another tab. Each tab's open sections
// and closed-council flag stay in saved state for when you return to that tab.
func (p *Panel) ResetCouncil() {
	cn := &p.cn
	if cn.ws != "" {
		if cn.saved == nil {
			cn.saved = map[string]councilSaved{}
		}
		cn.saved[cn.ws] = cn.councilSaved
	}
	cn.ws = ""
	cn.councilSaved = councilSaved{}
	cn.q.SetText("")
	cn.seeded, cn.pinned, cn.off, cn.rounds, cn.keys, cn.wantQ, cn.wantKeys = "\x00", false, nil, 0, false, false, false
	cn.parliament, cn.depth = false, ""
	cn.flashKey, cn.flashAt, cn.scrollTo = "", time.Time{}, ""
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
	case c == nil || p.cn.showConvene && !c.Sitting():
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
	cn.switchTab(in.WorkspaceID)
	// The editor takes its clicks and keys now, before focus and its text
	// are read: the chat, drawn before the panel, takes the keys back from a
	// field the panel only reports as edited next frame.
	for {
		if _, ok := cn.q.Update(gtx); !ok {
			break
		}
	}
	if in.Council != nil && in.Council.Sitting() {
		cn.showConvene = false
	}
	cv := &in.Convene
	if !cn.pinned && cn.seeded != cv.Question && (cn.seeded == "\x00" || cn.q.Text() == cn.seeded || cn.q.Len() == 0) {
		cn.q.SetText(cv.Question)
		n := cn.q.Len()
		cn.q.SetCaret(n, n)
		cn.seeded = cv.Question
	}
	for _, ch := range p.conveneChips(in) {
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
	for cn.asCouncil.Clicked(gtx) {
		cn.parliament = false
	}
	for cn.asParliament.Clicked(gtx) {
		cn.parliament = true
	}
	for _, x := range parliamentDepths {
		for clickOf(&cn.depths, x.key).Clicked(gtx) {
			cn.depth = x.key
		}
	}
	act := func(a CouncilAction) { cn.actions = append(cn.actions, a) }
	for cn.settings.Clicked(gtx) {
		act(CouncilAction{Kind: CouncilSettings})
	}
	for cn.setupSeats.Clicked(gtx) {
		act(CouncilAction{Kind: CouncilSettings})
	}
	convene := false
	for cn.convene.Clicked(gtx) {
		convene = true
	}
	cn.q.Submit = false
	filters := []gioevent.Filter{
		key.Filter{Focus: &cn.q, Name: key.NameReturn, Required: key.ModShortcut},
		key.Filter{Focus: &cn.q, Name: key.NameEnter, Required: key.ModShortcut},
	}
	if key.ModCtrl != key.ModShortcut {
		filters = append(filters,
			key.Filter{Focus: &cn.q, Name: key.NameReturn, Required: key.ModCtrl},
			key.Filter{Focus: &cn.q, Name: key.NameEnter, Required: key.ModCtrl},
		)
	}
	for {
		ev, ok := gtx.Event(filters...)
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
			a := CouncilAction{Kind: CouncilConvene, Question: q, Rounds: p.councilRounds(in)}
			for _, ch := range p.conveneChips(in) {
				switch {
				case !cn.chipOn(ch.Key):
				case ch.Key == followUpChip:
					a.FollowUp = true
				default:
					a.Context = append(a.Context, ch.Key)
				}
			}
			if p.parliamentOn(in) {
				a.Parliament, a.Rounds, a.Depth = true, 0, cn.depth
			}
			act(a)
			cn.showConvene, cn.pinned = false, false
		}
	}
	if c := in.Council; c != nil && !cn.seenCouncil.Equal(c.Started) {
		keepConvene := cn.showConvene && (cn.seenCouncil.IsZero() || cn.wantQ)
		cn.councilSaved = councilSaved{seenCouncil: c.Started, seen: map[string]time.Time{}, showConvene: keepConvene}
		cn.flashKey, cn.flashAt, cn.scrollTo = "", time.Time{}, ""
		for _, s := range c.Seats {
			for _, t := range s.Turns {
				if t.Round >= 1 && t.Round <= c.Rounds && !t.Ended.IsZero() {
					k := seatCellKey(s.Name, t.Round-1)
					cn.seen["p:"+k] = time.Time{}
					cn.seen["f:"+k] = time.Time{}
				}
			}
		}
	}
	for cn.stop.Clicked(gtx) {
		act(CouncilAction{Kind: CouncilStop})
	}
	for cn.peek.Clicked(gtx) {
		if s := peekTarget(in.Council); s != "" {
			act(CouncilAction{Kind: CouncilPeek, Pane: s})
		}
	}
	if c := in.Council; c != nil {
		for _, s := range c.Seats {
			for clickOf(&cn.peekSeat, s.Name).Clicked(gtx) {
				if s.Pane != "" {
					act(CouncilAction{Kind: CouncilPeek, Pane: s.Pane})
				}
			}
			for r := 0; r < c.Rounds; r++ {
				k := seatCellKey(s.Name, r)
				for clickOf(&cn.cells, k).Clicked(gtx) {
					t := seatRoundTurn(s, r+1)
					switch {
					case t != nil && !t.Ended.IsZero():
						if cn.open == nil {
							cn.open = map[string]bool{}
						}
						cn.open[k] = true
						cn.flashKey, cn.flashAt, cn.scrollTo = k, gtx.Now, k
					case s.Pane != "" && c.Sitting() && s.State == model.SeatWriting:
						act(CouncilAction{Kind: CouncilPeek, Pane: s.Pane})
					}
				}
			}
		}
		for k, btn := range cn.more {
			for btn.Clicked(gtx) {
				if cn.open == nil {
					cn.open = map[string]bool{}
				}
				cn.open[k] = !cn.open[k]
			}
		}
	}
	for cn.closeB.Clicked(gtx) {
		// Close dismisses a stopped or finished council board and returns to a blank Convene form.
		cn.showConvene, cn.pinned = true, true
		cn.q.SetText("")
		cn.wantQ, cn.wantKeys = true, false
		if asksYou(in.Council) { // the answer goes on from the ruling that asked
			cn.parliament = true
			if cn.off == nil {
				cn.off = map[string]bool{}
			}
			cn.off[followUpChip] = true
		}
	}
	for cn.askAgain.Clicked(gtx) {
		cn.showConvene, cn.pinned = true, true
		q := ""
		if in.Council != nil {
			q = in.Council.Question
		}
		cn.q.SetText(q)
		n := cn.q.Len()
		cn.q.SetCaret(n, n)
		cn.wantQ, cn.wantKeys = true, false
	}
	if v := in.Council; v != nil && v.Verdict != nil {
		for cn.copyB.Clicked(gtx) {
			gtx.Execute(clipboard.WriteCmd{Type: "application/text", Data: io.NopCloser(strings.NewReader(councilHandoff(v)))})
			cn.copied = gtx.Now
		}
		for cn.send.Clicked(gtx) {
			if v.SentAt.IsZero() {
				act(CouncilAction{Kind: CouncilSend})
			}
		}
	}
	for {
		if _, ok := gtx.Event(pointer.Filter{Target: &cn.qBox, Kinds: pointer.Press}); !ok {
			break
		}
		cn.wantQ, cn.wantKeys = true, false // the background under the box saw the press too
	}
	inConvene := p.councilStage(in) == stageConvene
	if !inConvene {
		cn.wantQ = false
	}
	if cn.wantQ {
		// Kept until the field holds the keyboard: the chat's composer
		// takes focus back before the panel reports it is editing.
		if gtx.Focused(&cn.q) {
			cn.wantQ = false
		} else {
			gtx.Execute(key.FocusCmd{Tag: &cn.q})
		}
	}
	p.editing = inConvene && (cn.wantQ || gtx.Focused(&cn.q))
	// The writing seats' screens keep coming, for their words so far.
	p.openPanes = p.openPanes[:0]
	if c := in.Council; c.Sitting() {
		for _, s := range c.Seats {
			if s.State == model.SeatWriting && s.Pane != "" {
				p.openPanes = append(p.openPanes, s.Pane)
			}
		}
	}
}

// councilHandoff is c's message for the tab's agent.
func councilHandoff(c *Council) string {
	if c.Run != nil {
		return parliament.Handoff(c.Run)
	}
	return c.Handoff()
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
			p.cn.wantKeys = true
		}
	}
	if p.cn.wantKeys {
		// Kept until the tag holds the keyboard, as Crew's: the chat's
		// composer takes focus back before the FocusEvent arrives.
		if !gtx.Focused(tag) {
			gtx.Execute(key.FocusCmd{Tag: tag})
		}
		p.cn.keys = true
	}
	for {
		ev, ok := gtx.Event(key.FocusFilter{Target: tag}, key.Filter{Focus: tag, Name: key.NameSpace},
			key.Filter{Focus: tag, Name: key.NameReturn}, key.Filter{Focus: tag, Name: key.NameEnter},
			key.Filter{Focus: tag, Name: key.NameEscape})
		if !ok {
			break
		}
		if f, ok := ev.(key.FocusEvent); ok {
			if f.Focus || !p.cn.wantKeys {
				p.cn.keys = f.Focus
			}
			if f.Focus {
				p.cn.wantKeys = false
			}
			continue
		}
		e, ok := ev.(key.Event)
		if !ok || e.State != key.Press || e.Modifiers != 0 {
			continue
		}
		if e.Name == key.NameEscape {
			p.cn.keys, p.cn.wantKeys = false, false
			gtx.Execute(key.FocusCmd{Tag: nil})
			continue
		}
		switch stage := p.councilStage(in); {
		case e.Name == key.NameSpace && stage != stageConvene:
			if s := peekTarget(in.Council); s != "" {
				p.cn.actions = append(p.cn.actions, CouncilAction{Kind: CouncilPeek, Pane: s})
			}
		case e.Name != key.NameSpace && stage == stageVerdict && in.Council.SentAt.IsZero():
			p.cn.actions = append(p.cn.actions, CouncilAction{Kind: CouncilSend})
		}
	}
}

// peekTarget is the pane Peek a seat shows: the first seat still
// writing's, else the first seat's that has one. Stopped councils closed
// all seat panes, so none.
func peekTarget(c *Council) string {
	if c == nil || c.Phase == model.CouncilStopped {
		return ""
	}
	for _, s := range c.Seats {
		if s.Pane != "" && s.State == model.SeatWriting {
			return s.Pane
		}
	}
	for _, s := range c.Seats {
		if s.Pane != "" {
			return s.Pane
		}
	}
	return ""
}

// leading is the position most turns hold, the first of a tie; "" when
// none has one yet.
func leading(turns []roundTurn) string {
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

func holding(turns []roundTurn, pos string) int {
	n := 0
	for _, t := range turns {
		if t.Position != "" && samePosition(t.Position, pos) {
			n++
		}
	}
	return n
}

// moved reports whether seat's position in round r differs from its last
// round's.
func moved(rs [][]roundTurn, r int, seat string) bool {
	if r == 0 || r >= len(rs) {
		return false
	}
	a, b := seatTurn(rs[r-1], seat), seatTurn(rs[r], seat)
	return a != nil && b != nil && a.Position != "" && b.Position != "" && !samePosition(a.Position, b.Position)
}

// turnMarkdown drops a seat's Replying to: and Position: lines outside code
// blocks, keeping Markdown (including CSS "position:" lines) intact for mdview.
func turnMarkdown(t string) string {
	lines := strings.Split(t, "\n")
	kinds := council.ClassifyLines(t)
	var keep []string
	for i, ln := range lines {
		if kinds[i] == council.LineProse {
			l := strings.ToLower(strings.TrimLeft(ln, " *_"))
			if strings.HasPrefix(l, "replying to:") || strings.HasPrefix(l, "position:") {
				continue
			}
		}
		keep = append(keep, ln)
	}
	return strings.TrimSpace(strings.Join(keep, "\n"))
}

// turnText is a seat's reply without its Replying to: and Position: lines
// and without Markdown's bold and code marks.
func turnText(t string) string {
	return strings.TrimSpace(plainMarks(turnMarkdown(t)))
}

// plainBody flattens markdown into one paragraph for a 1-line collapsed reply
// or 3-line verdict preview: heading lines and code fence delimiters drop,
// code block lines stay wrapped as inline code so mdview.Inline keeps them
// literal, list bullets drop outside code blocks, and inline bold and code
// marks stay for mdview.Inline.
func plainBody(src string) string {
	clean := turnMarkdown(src)
	rawLines := strings.Split(clean, "\n")
	kinds := council.ClassifyLines(clean)
	var lines []string
	var code []string
	var heading string
	quoted := false
	flushCode := func() {
		if len(code) == 0 {
			return
		}
		// A lone backtick in the prose before would pair with the code.
		if before := strings.Join(lines, " "); strings.Count(before, "`")%2 == 1 {
			j := strings.LastIndex(before, "`")
			lines = []string{before[:j] + before[j+1:]}
		}
		lines = append(lines, inlineCodeSpan(strings.Join(code, " ")))
		code = nil
	}
	for i, ln := range rawLines {
		if kinds[i] == council.LineFence {
			flushCode()
			quoted = strings.HasPrefix(strings.TrimSpace(ln), ">")
			continue
		}
		s := strings.TrimSpace(ln)
		if quoted && kinds[i] == council.LineCode {
			s = strings.TrimLeft(s, "> ")
		}
		if s == "" {
			continue
		}
		if kinds[i] == council.LineCode {
			code = append(code, s)
			continue
		}
		flushCode()
		if strings.HasPrefix(s, "#") {
			if heading == "" {
				heading = strings.TrimSpace(strings.TrimLeft(s, "#"))
			}
			continue
		}
		s = strings.TrimPrefix(s, "- ")
		s = strings.TrimPrefix(s, "* ")
		lines = append(lines, s)
	}
	flushCode()
	if len(lines) == 0 {
		return heading
	}
	return strings.Join(lines, " ")
}

// inlineCodeSpan wraps s in a Markdown code span whose delimiter is longer
// than any backtick run inside s, padding with spaces when s starts or ends
// with a backtick so goldmark renders s literally.
func inlineCodeSpan(s string) string {
	maxRun, run := 0, 0
	for i := 0; i < len(s); i++ {
		if s[i] == '`' {
			run++
			if run > maxRun {
				maxRun = run
			}
		} else {
			run = 0
		}
	}
	ticks := strings.Repeat("`", maxRun+1)
	if strings.HasPrefix(s, "`") || strings.HasSuffix(s, "`") {
		return ticks + " " + s + " " + ticks
	}
	return ticks + s + ticks
}

// tailWords keeps at most the newest n words of a writing seat's live text,
// without metadata or Markdown marks; ell reports whether earlier words were
// dropped. Empty live text returns ("", false).
func tailWords(src string, n int) (string, bool) {
	clean := plainMarks(plainBody(src))
	words := strings.Fields(clean)
	if len(words) == 0 {
		return "", false
	}
	if n > 0 && len(words) > n {
		return strings.Join(words[len(words)-n:], " "), true
	}
	return strings.Join(words, " "), false
}

// plainMarks drops Markdown's bold and code marks, which a chip or live
// stream would show as they are.
var plainMarks = strings.NewReplacer("**", "", "__", "", "`", "").Replace

// positionHead is a Position: line's claim, the words before its first
// bracket, comma, semicolon or stop: "Queue due retries in Postgres on
// the delivery row (claimed with …), not in a Redis stream" is "Queue due
// retries in Postgres on the delivery row".
// shortcut: seats word one claim freely; samePosition matches a claim one
// head holds in the other's words. Upgrade when the brief asks for short
// positions in a shared wording, or to the chair's parsed votes.
func positionHead(p string) string {
	if i := strings.IndexAny(p, "(,;."); i > 0 {
		p = p[:i]
	}
	return strings.TrimSpace(p)
}

// samePosition reports whether a and b make the same claim: one's head
// holds the other's as whole words, so "Postgres" and "Queue due retries
// in Postgres on the delivery row" agree. A head that starts with a "not"
// or "no" only matches another that does.
func samePosition(a, b string) bool {
	x := " " + strings.ToLower(strings.Join(strings.Fields(positionHead(a)), " ")) + " "
	y := " " + strings.ToLower(strings.Join(strings.Fields(positionHead(b)), " ")) + " "
	if x == "  " || y == "  " {
		return false
	}
	neg := func(h string) bool { return strings.HasPrefix(h, " not ") || strings.HasPrefix(h, " no ") }
	if neg(x) != neg(y) {
		return false
	}
	return strings.Contains(x, y) || strings.Contains(y, x)
}

func seatTurn(turns []roundTurn, seat string) *roundTurn {
	for i := range turns {
		if turns[i].Seat == seat {
			return &turns[i]
		}
	}
	return nil
}

// seatRoundTurn returns seat s's turn for 1-based round r, or nil.
func seatRoundTurn(s model.CouncilSeat, r int) *model.CouncilTurn {
	for i := range s.Turns {
		if s.Turns[i].Round == r {
			return &s.Turns[i]
		}
	}
	return nil
}

// seatVerdictTurn returns the chair's verdict turn (Round > c.Rounds), or nil.
func seatVerdictTurn(c *Council) *model.CouncilTurn {
	chair := seatOf(c, c.Chair)
	for i := range chair.Turns {
		if chair.Turns[i].Round > c.Rounds {
			return &chair.Turns[i]
		}
	}
	return nil
}

type cellKind uint8

const (
	cellQueued cellKind = iota
	cellWorking
	cellDone
	cellFailed
	cellSkipped
	cellStopped
)

type cellState struct {
	kind  cellKind
	label string // board cell label: "Starting", "Reading schema.sql", "Searching", "Thinking", "Writing", "Skipped", "Stopped", position, or failure reason
	word  string // lowercase state word for chat bar: "starting", "reading", "searching", "thinking", "writing", "done", "failed", "skipped", "stopped"
	tip   string // full hover tooltip, "" when label is complete
	dur   time.Duration
}

// callFresh is how long a finished tool call stays on the board before the
// seat reads as Thinking (Read/Grep often complete between 500 ms polls).
const callFresh = 6 * time.Second

// startWindow is how long a new round-1 seat with no tool call or live text
// yet reads as Starting.
const startWindow = 5 * time.Second

// workingCell turns a working seat's live text, latest tool call and elapsed
// time into the board cell's label, the chat bar's lowercase word, and hover
// tooltip.
func workingCell(r int, live string, call flow.Call, elapsed time.Duration, now time.Time) (lbl, word, tip string) {
	if body, _ := tailWords(live, 16); body != "" {
		return "Writing", "writing", ""
	}
	if call.Tool != "" && (call.Running || call.Time.IsZero() || now.IsZero() || now.Sub(call.Time) < callFresh) {
		full := strings.TrimSpace(call.Tool + " " + call.Arg)
		switch call.Tool {
		case "Grep", "Glob", "grep", "glob", "find", "search_file_content", "grep_search",
			"WebSearch", "web_search", "google_web_search":
			return "Searching", "searching", full
		case "Read", "read", "read_file", "view_file":
			arg := strings.TrimSpace(call.Arg)
			if arg == "" {
				return "Reading", "reading", full
			}
			if strings.Contains(arg, " ") && !strings.ContainsAny(arg, `/\`) {
				arg = strings.TrimPrefix(arg, "round 1 ")
				arg = strings.TrimPrefix(arg, "round 2 ")
				return "Reading the " + arg, "reading", full
			}
			return "Reading " + path.Base(strings.ReplaceAll(arg, `\`, "/")), "reading", full
		case "Bash", "bash", "exec", "exec_command", "shell", "shell_command", "run_shell_command", "run_command":
			if f := strings.Fields(call.Arg); len(f) > 0 {
				switch f[0] {
				case "rg", "grep", "ag", "ack", "fd", "find":
					return "Searching", "searching", full
				case "cat", "head", "tail", "nl", "bat":
					for _, a := range f[1:] {
						if _, err := strconv.Atoi(a); err != nil && !strings.HasPrefix(a, "-") { // head -c 4000 file
							return "Reading " + path.Base(strings.ReplaceAll(a, `\`, "/")), "reading", full
						}
					}
				}
			}
			return "Thinking", "thinking", full
		default:
			return "Thinking", "thinking", full
		}
	}
	if r == 0 && elapsed < startWindow {
		return "Starting", "starting", ""
	}
	return "Thinking", "thinking", ""
}

// chairFailed reports whether the council failed while the chair was writing
// the verdict (after the rounds completed, with no verdict produced).
func chairFailed(c *Council) bool {
	if c == nil || c.Phase != model.CouncilFailed || c.Verdict != nil {
		return false
	}
	chair := seatOf(c, c.Chair)
	if chair.State != model.SeatFailed {
		return false
	}
	if vt := seatVerdictTurn(c); vt != nil && vt.Ended.IsZero() {
		return true
	}
	// Also true when the chair already finished its last round turn before failing.
	t := seatRoundTurn(chair, c.Rounds)
	return t != nil && !t.Ended.IsZero()
}

// phaseStart returns when 0-based round r began, for deciding whether a cell's
// own timer matches the step clock.
func phaseStart(c *Council, r int) time.Time {
	if r == 0 {
		return c.Started
	}
	var earliest time.Time
	for _, s := range c.Seats {
		if t := seatRoundTurn(s, r+1); t != nil && !t.Started.IsZero() {
			if earliest.IsZero() || t.Started.Before(earliest) {
				earliest = t.Started
			}
		}
	}
	if !earliest.IsZero() {
		return earliest
	}
	return c.Started
}

// seatFailRound is the 0-based round where a failed seat shows its failure
// cell: the first round in 0..c.Rounds-1 without a finished turn, or c.Rounds
// when the seat failed while chairing or after finishing every round.
func seatFailRound(c *Council, s model.CouncilSeat) int {
	rounds := max(1, c.Rounds)
	for _, t := range s.Turns {
		if t.Round > rounds && t.Ended.IsZero() {
			return rounds
		}
	}
	for r := 0; r < rounds; r++ {
		t := seatRoundTurn(s, r+1)
		if t == nil || t.Ended.IsZero() {
			return r
		}
	}
	return rounds
}

// seatFailReason is a failed seat's non-empty display reason.
func seatFailReason(s model.CouncilSeat) string {
	if r := strings.TrimSpace(s.Reason); r != "" {
		return r
	}
	return "Failed"
}

// cellStateFor computes what seat s's cell in 0-based round r shows.
func cellStateFor(c *Council, s model.CouncilSeat, r int, live string, call flow.Call, now time.Time) cellState {
	t := seatRoundTurn(s, r+1)
	if t != nil && !t.Ended.IsZero() {
		lbl := positionHead(t.Position)
		if lbl == "" {
			lbl = "No position"
		}
		return cellState{kind: cellDone, label: lbl, word: "done", tip: strings.TrimSpace(t.Position), dur: t.Duration()}
	}
	if s.State == model.SeatFailed {
		if r == seatFailRound(c, s) {
			reason := seatFailReason(s)
			return cellState{kind: cellFailed, label: reason, word: "failed", tip: reason}
		}
		return cellState{kind: cellSkipped, label: "Skipped", word: "skipped"}
	}
	if c.Phase == model.CouncilStopped {
		if t != nil {
			return cellState{kind: cellStopped, label: "Stopped", word: "stopped"}
		}
		return cellState{kind: cellSkipped, label: "Skipped", word: "skipped"}
	}
	if t == nil {
		return cellState{kind: cellQueued}
	}
	if !c.Sitting() {
		return cellState{kind: cellQueued}
	}
	elapsed := max(0, now.Sub(t.Started))
	lbl, word, tip := workingCell(r, live, call, elapsed, now)
	return cellState{kind: cellWorking, label: lbl, word: word, tip: tip, dur: elapsed}
}

// positionHues assigns each distinct position (by samePosition) a neutral hue
// index 0..2 (blue, violet, sand) in order of first appearance across rounds.
func positionHues(rs [][]roundTurn) []string {
	var seen []string
	for _, ts := range rs {
		for _, t := range ts {
			if t.End.IsZero() || t.Position == "" {
				continue
			}
			if !slices.ContainsFunc(seen, func(p string) bool { return samePosition(p, t.Position) }) {
				seen = append(seen, t.Position)
			}
		}
	}
	return seen
}

func hueIndex(seen []string, pos string) int {
	for i, p := range seen {
		if samePosition(p, pos) {
			return i % 3
		}
	}
	return 0
}

type posCount struct {
	label string
	n     int
}

func countPositions(turns []roundTurn) []posCount {
	var out []posCount
	for _, t := range turns {
		if t.End.IsZero() || t.Position == "" {
			continue
		}
		idx := slices.IndexFunc(out, func(pc posCount) bool { return samePosition(pc.label, t.Position) })
		if idx < 0 {
			out = append(out, posCount{label: positionHead(t.Position), n: 1})
		} else {
			out[idx].n++
		}
	}
	slices.SortStableFunc(out, func(a, b posCount) int { return cmp.Compare(b.n, a.n) })
	return out
}

func formatCounts(pcs []posCount) string {
	parts := make([]string, len(pcs))
	for i, pc := range pcs {
		parts[i] = fmt.Sprintf("%d for %s", pc.n, pc.label)
	}
	return strings.Join(parts, ", ")
}

func joinAnd(s []string) string {
	if len(s) < 2 {
		return strings.Join(s, "")
	}
	return strings.Join(s[:len(s)-1], ", ") + " and " + s[len(s)-1]
}

// councilTally formats the one-line summary under the positions board.
func councilTally(c *Council, rs [][]roundTurn) string {
	chFailed := chairFailed(c)
	var active []model.CouncilSeat
	var fails []string
	for _, s := range c.Seats {
		switch {
		case s.State == model.SeatSatOut:
		case s.State == model.SeatFailed && !(chFailed && s.Name == c.Chair):
			fails = append(fails, s.Name)
		default:
			active = append(active, s)
		}
	}
	activeSet := make(map[string]bool, len(active))
	for _, s := range active {
		activeSet[s.Name] = true
	}
	roundDone := func(ri int) ([]roundTurn, int) {
		var done []roundTurn
		if ri < len(rs) {
			for _, t := range rs[ri] {
				if !t.End.IsZero() && activeSet[t.Seat] {
					done = append(done, t)
				}
			}
		}
		return done, len(active)
	}
	r1Done, n := roundDone(0)
	var tally string
	switch {
	case c.Phase == model.CouncilStopped:
		if len(r1Done) == 0 {
			tally = fmt.Sprintf("Stopped with 0 of %d answers.", n)
		} else if pcs := countPositions(r1Done); len(pcs) > 0 {
			tally = fmt.Sprintf("Stopped with %d of %d answers: %s.", len(r1Done), n, formatCounts(pcs))
		} else {
			tally = fmt.Sprintf("Stopped with %d of %d answers.", len(r1Done), n)
		}
	case c.Phase == model.CouncilAnswers || (c.Rounds == 1 && len(r1Done) < n):
		if len(r1Done) == 0 {
			tally = "No answers yet. Each cell shows what that seat is doing."
		} else {
			tally = fmt.Sprintf("%d of %d answered so far: %s.", len(r1Done), n, formatCounts(countPositions(r1Done)))
		}
	case c.Rounds == 1:
		pcs := countPositions(r1Done)
		if len(r1Done) > 1 && len(pcs) == 1 {
			tally = fmt.Sprintf("After round 1: all %d for %s.", len(r1Done), pcs[0].label)
		} else if len(pcs) > 0 {
			tally = fmt.Sprintf("After round 1: %s.", formatCounts(pcs))
		} else {
			tally = "No answers yet. Each cell shows what that seat is doing."
		}
	default:
		r2Done, _ := roundDone(1)
		if len(rs) < 2 && c.Phase != model.CouncilRebuttals {
			if pcs := countPositions(r1Done); len(pcs) > 0 {
				tally = fmt.Sprintf("After round 1: %s.", formatCounts(pcs))
			} else {
				tally = "No answers yet. Each cell shows what that seat is doing."
			}
		} else if c.Phase == model.CouncilRebuttals || len(r2Done) < n {
			tally = fmt.Sprintf("After round 1: %s. %d of %d rebuttals in.", formatCounts(countPositions(r1Done)), len(r2Done), n)
		} else {
			pcs := countPositions(r2Done)
			var movedSeats []string
			for _, s := range active {
				if moved(rs, 1, s.Name) {
					movedSeats = append(movedSeats, s.Name)
				}
			}
			var sum string
			if len(r2Done) > 1 && len(pcs) == 1 {
				sum = fmt.Sprintf("all %d for %s", len(r2Done), pcs[0].label)
			} else {
				sum = formatCounts(pcs)
			}
			tally = fmt.Sprintf("After round 2: %s.", sum)
			if len(movedSeats) > 0 {
				tally += " " + joinAnd(movedSeats) + " moved."
			}
		}
	}
	if len(fails) > 0 {
		tally += " " + strings.Join(fails, ", ") + " left the council."
	}
	return tally
}

// CouncilNotice formats the chat bar's one-line summary for council c using
// the board's own state words, and reports whether c is still sitting.
func CouncilNotice(c *Council, agent string, live map[string]string, calls map[string]flow.Call, now time.Time) (string, bool) {
	if c == nil {
		return "", false
	}
	if c.Run != nil {
		return parliamentNotice(c, agent, now)
	}
	if c.Verdict != nil {
		who := cmp.Or(agent, "agent")
		rs := councilRoundsOf(c, nil)
		summary := ""
		if k := len(rs); k > 0 {
			var done []roundTurn
			for _, t := range rs[k-1] {
				if !t.End.IsZero() {
					done = append(done, t)
				}
			}
			if n := len(done); n > 0 {
				agree := holding(done, leading(done))
				if n > 1 && agree == n {
					summary = fmt.Sprintf(" · all %d agree", n)
				} else if agree > 0 {
					summary = fmt.Sprintf(" · %d of %d agree", agree, n)
				}
			}
		}
		if !c.SentAt.IsZero() {
			return fmt.Sprintf("Verdict queued for %s%s", who, summary), false
		}
		return fmt.Sprintf("Verdict ready for %s%s", who, summary), false
	}
	if !c.Sitting() {
		return "", false
	}
	el := clock(c.Elapsed(now))
	if c.Phase == model.CouncilChairing {
		chair := cmp.Or(c.Chair, "Chair")
		var turnEl time.Duration
		if vt := seatVerdictTurn(c); vt != nil && !vt.Started.IsZero() {
			turnEl = max(0, now.Sub(vt.Started))
		}
		_, word, _ := workingCell(c.Rounds, live[chair], calls[chair], turnEl, now)
		parts := []string{fmt.Sprintf("%s is %s", chair, word)}
		for _, s := range c.Seats {
			if s.State == model.SeatSatOut {
				parts = append(parts, s.Name+" sat out")
			}
		}
		return fmt.Sprintf("Verdict · %s · %s", strings.Join(parts, ", "), el), true
	}
	r := c.Round() - 1
	phase := "Answers"
	if r > 0 {
		phase = "Rebuttals"
	}
	var parts []string
	for _, s := range c.Seats {
		if s.State == model.SeatSatOut {
			parts = append(parts, s.Name+" sat out")
			continue
		}
		st := cellStateFor(c, s, r, live[s.Name], calls[s.Name], now)
		word := st.word
		if word == "" {
			word = "waiting"
		}
		parts = append(parts, s.Name+" "+word)
	}
	if len(parts) == 0 {
		return fmt.Sprintf("%s · %s", phase, el), true
	}
	return fmt.Sprintf("%s · %s · %s", phase, strings.Join(parts, ", "), el), true
}

// verdictMarkdown returns the markdown body for the Verdict card, falling back
// to structured fields when Raw is empty.
func verdictMarkdown(v *model.CouncilVerdict) string {
	if v == nil {
		return ""
	}
	if s := strings.TrimSpace(v.Raw); s != "" {
		return s
	}
	var b strings.Builder
	if len(v.Agreed) > 0 {
		b.WriteString("## Points\n\n")
		for _, a := range v.Agreed {
			b.WriteString("- " + a + "\n")
		}
	}
	for _, sp := range v.Splits {
		b.WriteString("\n## " + sp.Point + "\n\n")
		for _, vt := range sp.Votes {
			side := "Against"
			if vt.For {
				side = "For"
			}
			line := fmt.Sprintf("- **%s** (%s)", vt.Seat, side)
			if vt.Reason != "" {
				line += ": " + vt.Reason
			}
			b.WriteString(line + "\n")
		}
	}
	if v.Next != "" {
		b.WriteString("\n## Check against the code\n\n- " + v.Next + "\n")
	}
	return strings.TrimSpace(b.String())
}

// seatTook is how long seat's turns took in all, and their tokens.
func seatTook(s model.CouncilSeat) (time.Duration, int64) {
	var d time.Duration
	var n int64
	for _, t := range s.Turns {
		d += t.Duration()
		n += t.Tokens
	}
	return d, n
}

// SeatSummary is what a seat runs, "Claude Code, fable-5-2, high".
func SeatSummary(p model.Provider, modelName, effort string) string {
	name := sidebar.AgentName(p)
	if p == model.ProviderClaude {
		name = "Claude Code"
	}
	parts := []string{name}
	for _, p := range []string{modelName, effort} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, ", ")
}

func seatOf(c *Council, name string) model.CouncilSeat {
	for _, s := range c.Seats {
		if s.Name == name {
			return s
		}
	}
	return model.CouncilSeat{Name: name}
}

// --- drawing ---

// meterWarn is the usage percent from which a seat's meter turns yellow.
const meterWarn = 75

func (d *drawer) council() []layout.Widget {
	if d.p.councilStage(d.in) == stageConvene {
		return d.convene()
	}
	if c := d.in.Council; c.Run != nil {
		return d.parliamentView(c)
	}
	return d.boardView()
}

// councilBlockedText turns councilBlocked's short menu reason into plain words
// for Convene's footer; an unknown reason passes through as is.
func councilBlockedText(why string) string {
	switch why {
	case "no seats set":
		return "A council needs at least two seats."
	case "no hooks":
		return "This agent has no pitwall hooks."
	case "daemon too old":
		return "Restart the pitwall daemon to convene a council."
	case "a council sits":
		return "A council is already sitting on this tab."
	case "no agent":
		return "No live agent is running in this tab."
	case "no tab":
		return "No tab is open."
	}
	return why
}

// councilFootLeftLabel is the footer's left button label for a council board.
func councilFootLeftLabel(c *Council) string {
	if c.Sitting() {
		return "Stop"
	}
	if asksYou(c) {
		return "Answer it"
	}
	return "Close"
}

// councilFoot is the Council tab's footer row, under a hairline.
func (d *drawer) councilFoot(gtx layout.Context) layout.Dimensions {
	cn, th := &d.p.cn, d.th
	stage := d.p.councilStage(d.in)
	if stage == stageConvene && d.in.Convene.Blocked != "" {
		cv := &d.in.Convene
		ps := []part{
			{w: func(gtx layout.Context) layout.Dimensions {
				return sidebar.Icon(gtx, "circle-alert", gtx.Dp(14), d.c.yellow)
			}},
			{flex: true, gap: gtx.Dp(6), w: d.text(th.UIFont, th.Sp(theme.Small), d.c.muted, councilBlockedText(cv.Blocked), 0)},
		}
		if cv.Blocked == "no seats set" {
			ps = append(ps, part{gap: gtx.Dp(10), w: func(gtx layout.Context) layout.Dimensions {
				return kit.Button(gtx, th, &cn.setupSeats, kit.Primary, kit.Medium, "Set up seats")
			}})
		}
		w := gtx.Constraints.Max.X
		paint.FillShape(gtx.Ops, d.c.border, clip.Rect{Max: image.Pt(w, gtx.Dp(1))}.Op())
		dims := layout.Inset{Top: 12, Bottom: 12, Left: 16, Right: 16}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints.Min.Y = gtx.Dp(28)
			return layout.W.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return rowMid(gtx, ps...)
			})
		})
		return layout.Dimensions{Size: image.Pt(w, dims.Size.Y)}
	}
	var left, right []layout.Widget
	switch stage {
	case stageConvene:
		left = append(left, d.pathLine(icLock, d.c.muted, "No seat edits files"))
		ok := strings.TrimSpace(cn.q.Text()) != ""
		right = append(right, func(gtx layout.Context) layout.Dimensions {
			return kit.ButtonHint(gtx, th, &cn.convene, kit.Primary.When(ok), kit.Medium, "Convene", "Ctrl+Enter")
		})
	case stageDeliberate, stageVerdict:
		c := d.in.Council
		lbl := councilFootLeftLabel(c)
		if c.Sitting() {
			left = append(left, func(gtx layout.Context) layout.Dimensions {
				return kit.Button(gtx, th, &cn.stop, kit.Ghost, kit.Medium, lbl)
			})
		} else {
			left = append(left, func(gtx layout.Context) layout.Dimensions {
				return kit.Button(gtx, th, &cn.closeB, kit.Ghost, kit.Medium, lbl)
			})
		}
		if peekTarget(c) != "" {
			right = append(right, func(gtx layout.Context) layout.Dimensions {
				return kit.ButtonHint(gtx, th, &cn.peek, kit.Secondary, kit.Medium, "Peek a seat", "Space")
			})
		}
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

// pathLine is a 14dp SVG path icon and a muted 12sp line.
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
		dm.Size.X = max(dm.Size.X, gtx.Constraints.Min.X)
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
	inner := gtx
	inner.Constraints.Max.X = max(0, gtx.Constraints.Max.X-gtx.Dp(16)) // a long label ends in an ellipsis inside the chip
	call, dm := measure(inner, w)
	size := image.Pt(dm.Size.X+gtx.Dp(16), gtx.Dp(h))
	rrect(gtx, image.Rectangle{Max: size}, gtx.Dp(theme.RadiusControl), fill, ring)
	o := op.Offset(image.Pt(gtx.Dp(8), (size.Y-dm.Size.Y)/2)).Push(gtx.Ops)
	call.Add(gtx.Ops)
	o.Pop()
	return layout.Dimensions{Size: size, Baseline: size.Y - (size.Y-dm.Size.Y)/2 - dm.Size.Y + dm.Baseline}
}

// --- Convene ---

func (d *drawer) convene() []layout.Widget {
	cn, cv, th := &d.p.cn, &d.in.Convene, d.th
	from := cv.From
	if from == "" {
		from = "the chat"
	}
	hint := "From " + from + ". Edit it before you convene."
	if cv.Question == "" {
		hint = "No question in " + from + ". Write the one the seats answer."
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
		}, d.ui(12, th.TextQuiet, hint))(inner)
		call := m.Stop()
		size := image.Pt(gtx.Constraints.Max.X, dm.Size.Y+2*py)
		ring := d.c.border2
		if gtx.Focused(&cn.q) {
			ring = d.c.primary
		}
		rrect(gtx, image.Rectangle{Max: size}, gtx.Dp(theme.RadiusPopover), th.Surface, ring)
		// A press anywhere in the box, the editor's lines too, edits the question.
		area := clip.Rect{Max: size}.Push(gtx.Ops)
		gioevent.Op(gtx.Ops, &cn.qBox)
		pointer.CursorText.Add(gtx.Ops)
		o := op.Offset(image.Pt(px, py)).Push(gtx.Ops)
		call.Add(gtx.Ops)
		o.Pop()
		area.Pop()
		return layout.Dimensions{Size: size}
	})
	title := "Ask the council"
	if d.p.parliamentOn(d.in) {
		title = "Ask the parliament"
	}
	out := []layout.Widget{d.h3(title)}
	if cv.Parliament {
		out = append(out, d.parliamentPick())
	}
	out = append(out, question)
	if chips := d.p.conveneChips(d.in); len(chips) > 0 {
		out = append(out, stack(0, d.lbl("Context the seats get"), func(gtx layout.Context) layout.Dimensions {
			var ws []layout.Widget
			for _, ch := range chips {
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
	if d.p.parliamentOn(d.in) {
		return []layout.Widget{stack(14, append(out, d.depthPick())...)}
	}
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
	on := cn.chipOn(ch.Key)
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
func (d *drawer) seatsCard(seats []SeatInfo) layout.Widget {
	th := d.th
	if len(seats) == 0 {
		return d.card(pad(12, 12, 12, 12, d.text(th.UIFont, 12.5, d.c.muted, "No seats yet. Pick two to five presets in Settings, Council.", 0)))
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
func (d *drawer) seatMeter(s SeatInfo) layout.Widget {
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

// --- Board-first Deliberate & Verdict ---

// sandHue is the warm neutral sand accent for the third distinct position.
var sandHue = color.NRGBA{R: 0xd4, G: 0x9b, B: 0x6a, A: 0xff}

func (d *drawer) boardView() []layout.Widget {
	c, cn := d.in.Council, &d.p.cn
	if c.Sitting() {
		d.p.tick = true
	}
	rs := councilRoundsOf(c, d.in.CouncilLive)
	hues := positionHues(rs)
	showVerdict := c.Phase == model.CouncilChairing || c.Verdict != nil || chairFailed(c)
	verdictFirst := c.Verdict != nil
	boardIdx := 3
	if verdictFirst {
		boardIdx = 4
	}

	items := []layout.Widget{
		pad(0, 0, 12, 0, d.councilQuestion(c)),
		pad(0, 0, 12, 0, d.councilSteps(c)),
	}
	if verdictFirst {
		items = append(items, pad(0, 0, 16, 0, d.verdictCard(c)))
	}
	items = append(items,
		pad(0, 0, 6, 0, d.councilBoard(c, rs, hues, boardIdx)),
		pad(0, 2, 14, 2, d.prose(d.th.UIFont, d.th.Sp(theme.Small), d.c.muted, councilTally(c, rs), 0)),
	)
	if showVerdict && !verdictFirst {
		items = append(items, pad(0, 0, 16, 0, d.verdictCard(c)))
	}
	items = append(items, pad(4, 0, 8, 0, d.ui(d.th.Sp(theme.Small), d.c.quiet, "Replies, newest first")))

	replies := d.councilReplies(c, rs)
	if len(replies) == 0 {
		items = append(items, pad(4, 2, 4, 2, d.ui(d.th.Sp(theme.Small), d.c.quiet, "Replies show here as seats finish.")))
	} else {
		for i, t := range replies {
			k := seatCellKey(t.Seat, t.Round)
			if cn.scrollTo == k {
				// +1 accounts for the leading space(16) in Panel.items().
				d.p.list(string(ViewCouncil)).Position = layout.Position{First: len(items) + 1, Offset: 0, BeforeEnd: true}
				cn.scrollTo = ""
			}
			items = append(items, d.replyItem(c, t, i > 0))
		}
	}
	return items
}

// prose draws body text with a 1.42 line height and ellipsis truncation.
func (d *drawer) prose(f font.Font, size unit.Sp, col color.NRGBA, txt string, lines int) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Min = image.Point{}
		l := widget.Label{MaxLines: lines, LineHeightScale: 1.42, Truncator: "…"}
		return l.Layout(gtx, d.th.Shaper, f, size, txt, material(gtx, col))
	}
}

// inlineProse draws one-paragraph markdown (code spans and bold preserved)
// capped to lines lines.
func (d *drawer) inlineProse(size unit.Sp, col color.NRGBA, src string, lines int) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Min = image.Point{}
		txt, styles := mdview.Inline(d.th, d.th.UIFont, src)
		l := widget.Label{MaxLines: lines, LineHeightScale: 1.42, Truncator: "…", Styles: styles}
		return l.Layout(gtx, d.th.Shaper, d.th.UIFont, size, txt, material(gtx, col))
	}
}

// moreLink draws the "Show all" / "Show less" text button.
func (d *drawer) moreLink(key string, open bool) layout.Widget {
	return pad(3, 0, 0, 0, d.moreLinkInline(key, open))
}

func (d *drawer) moreLinkInline(key string, open bool) layout.Widget {
	btn := clickOf(&d.p.cn.more, key)
	txt := "Show all"
	if open {
		txt = "Show less"
	}
	return func(gtx layout.Context) layout.Dimensions {
		col := d.th.Readable(d.c.primary, d.c.bg)
		if btn.Hovered() {
			col = theme.Mix(col, d.c.fg, 0.25)
		}
		return clickable(gtx, btn, d.ui(d.th.Sp(theme.Small), col, txt))
	}
}

// councilQuestion draws the council's question, capped to 2 lines until
// expanded with Show all.
func (d *drawer) councilQuestion(c *Council) layout.Widget {
	cn, th := &d.p.cn, d.th
	return func(gtx layout.Context) layout.Dimensions {
		q := strings.TrimSpace(c.Question)
		if q == "" {
			return layout.Dimensions{}
		}
		paras := splitParas(q)
		flat := strings.Join(strings.Fields(q), " ")
		size := th.Sp(theme.Large)
		open := cn.open["q"]
		overflow := len(paras) > 1
		if !overflow {
			_, capD := measure(gtx, d.prose(th.UIFont, size, d.c.fg, flat, 2))
			_, fullD := measure(gtx, d.prose(th.UIFont, size, d.c.fg, flat, 0))
			overflow = fullD.Size.Y > capD.Size.Y
		}
		if open {
			var ws []layout.Widget
			for i, p := range paras {
				col := d.c.fg
				if i > 0 {
					col = theme.Mix(d.c.muted, d.c.fg, 0.84)
				}
				ws = append(ws, d.prose(th.UIFont, size, col, p, 0))
			}
			if overflow {
				ws = append(ws, d.moreLink("q", true))
			}
			return stack(6, ws...)(gtx)
		}
		ws := []layout.Widget{d.prose(th.UIFont, size, d.c.fg, flat, 2)}
		if overflow {
			ws = append(ws, d.moreLink("q", false))
		}
		return stack(0, ws...)(gtx)
	}
}

func splitParas(s string) []string {
	var out []string
	for _, ln := range strings.Split(s, "\n") {
		if t := strings.TrimSpace(ln); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// councilStepInfo returns the step labels, how many leading steps are done,
// the active 0-based step (-1 when stopped or failed), and the descriptive
// line for the current phase.
func councilStepInfo(c *Council, agent string, now time.Time) (labels []string, doneCount, active int, nowText string, emphasis bool) {
	if c.Run != nil {
		return parliamentStepInfo(c, agent, now)
	}
	if c.Rounds == 1 {
		labels = []string{"Answers", "Verdict", "Queued"}
	} else {
		labels = []string{"Answers", "Rebuttals", "Verdict", "Queued"}
	}
	who := cmp.Or(agent, "the agent")
	chair := cmp.Or(c.Chair, "Chair")
	switch c.Phase {
	case model.CouncilAnswers:
		return labels, 0, 0, "Each seat answers on its own. None sees the others yet.", false
	case model.CouncilRebuttals:
		return labels, 1, min(1, len(labels)-1), "Each seat reads the others' answers and replies once.", false
	case model.CouncilChairing:
		idx := len(labels) - 2
		return labels, completedRounds(c), idx, chair + " reads every round and writes one verdict.", false
	case model.CouncilDone:
		if !c.SentAt.IsZero() {
			return labels, len(labels), -1, fmt.Sprintf("Queued for %s, the tab's agent, to check against the code.", who), false
		}
		idx := len(labels) - 1
		return labels, idx, idx, fmt.Sprintf("Held. It goes to %s when you send it.", who), false
	case model.CouncilStopped:
		done := completedRounds(c)
		return labels, done, -1, fmt.Sprintf("You stopped the council at %s. The seats' panes closed.", clock(c.Elapsed(now))), true
	case model.CouncilFailed:
		if chairFailed(c) {
			seat := seatOf(c, c.Chair)
			var msg string
			switch seat.FailCause {
			case model.FailPaneExited:
				msg = fmt.Sprintf("No verdict: %s's pane exited while chairing.", chair)
			case model.FailPaneClosed:
				msg = fmt.Sprintf("No verdict: %s's pane closed while chairing.", chair)
			case model.FailTurnError:
				detail := strings.TrimRight(strings.TrimPrefix(strings.TrimSpace(seat.Reason), "its turn failed: "), ".")
				if detail != "" {
					msg = fmt.Sprintf("No verdict: %s's turn failed while chairing: %s.", chair, detail)
				} else {
					msg = fmt.Sprintf("No verdict: %s's turn failed while chairing.", chair)
				}
			default:
				if r := strings.TrimRight(strings.TrimSpace(seat.Reason), "."); r != "" {
					msg = fmt.Sprintf("No verdict: %s failed while chairing: %s.", chair, r)
				} else {
					msg = fmt.Sprintf("No verdict: %s failed while chairing.", chair)
				}
			}
			return labels, completedRounds(c), -1, msg, true
		}
		msg := "Failed before the verdict."
		if n := len(c.Errors); n > 0 {
			msg = "Failed: " + c.Errors[n-1]
		}
		return labels, completedRounds(c), -1, msg, true
	}
	return labels, 0, 0, "Starting the seats.", false
}

// completedRounds counts how many rounds (1..c.Rounds) completed: at least one
// seat finished the round and no non-failed, non-sat-out seat remained unfinished.
func completedRounds(c *Council) int {
	done := 0
	for r := 1; r <= c.Rounds; r++ {
		have, allDone := false, true
		for _, s := range c.Seats {
			if s.State == model.SeatSatOut {
				continue
			}
			t := seatRoundTurn(s, r)
			if t != nil && !t.Ended.IsZero() {
				have = true
				continue
			}
			if s.State != model.SeatFailed {
				allDone = false
				break
			}
		}
		if have && allDone {
			done++
		} else {
			break
		}
	}
	return done
}

// councilSteps draws the 4-step progress strip and the current-step summary
// line with elapsed clock.
func (d *drawer) councilSteps(c *Council) layout.Widget {
	th := d.th
	return func(gtx layout.Context) layout.Dimensions {
		labels, doneCount, active, nowText, emphasis := councilStepInfo(c, d.in.Convene.Agent, d.in.Now)
		gap := gtx.Dp(4)
		n := len(labels)
		colW := (gtx.Constraints.Max.X - gap*(n-1)) / max(1, n)
		var cols []part
		for i, lbl := range labels {
			w := colW
			if i == n-1 {
				w = gtx.Constraints.Max.X - colW*(n-1) - gap*(n-1)
			}
			barCol, txtCol := d.c.border2, d.c.quiet
			switch {
			case i < doneCount:
				barCol, txtCol = d.c.green, d.c.muted
			case i == active:
				barCol, txtCol = d.c.primary, d.c.fg
			}
			bar := func(gtx layout.Context) layout.Dimensions {
				sz := image.Pt(w, gtx.Dp(3))
				rrect(gtx, image.Rectangle{Max: sz}, gtx.Dp(2), barCol, theme.Transparent)
				return layout.Dimensions{Size: sz}
			}
			cols = append(cols, part{
				gap: gapIf(i > 0, gap),
				w:   fixed(w, stack(6, bar, d.text(th.UIFont, th.Sp(theme.Small), txtCol, lbl, 1))),
			})
		}
		nowCol := d.c.muted
		if emphasis {
			nowCol = d.c.fg
		}
		nowRow := func(gtx layout.Context) layout.Dimensions {
			return row(gtx,
				part{flex: true, w: d.prose(th.UIFont, th.Sp(theme.Small), nowCol, nowText, 0)},
				part{gap: gtx.Dp(10), w: d.text(th.MonoFont, th.Sp(theme.Small), d.c.quiet, clock(c.Elapsed(d.in.Now)), 1)},
			)
		}
		return stack(8, func(gtx layout.Context) layout.Dimensions { return row(gtx, cols...) }, nowRow)(gtx)
	}
}

// boardHue returns the neutral chip (bg, fg) for hue index 0..2: blue, violet, sand.
func (d *drawer) boardHue(idx int) (bg, fg color.NRGBA) {
	var accent color.NRGBA
	switch idx % 3 {
	case 0:
		accent = theme.Mix(d.c.blue, d.c.primary, 0.5)
	case 1:
		accent = d.c.purple
	default:
		accent = sandHue
	}
	return d.th.Chip(accent, d.th.Surface)
}

// settle tracks first appearance of key k and returns (progress 0..1, risePx).
func (d *drawer) settle(gtx layout.Context, k string) (float32, int) {
	cn := &d.p.cn
	if cn.seen == nil {
		cn.seen = map[string]time.Time{}
	}
	at, ok := cn.seen[k]
	if !ok {
		at = gtx.Now
		cn.seen[k] = at
	}
	if at.IsZero() {
		return 1, 0
	}
	t := anim.At(gtx, at, anim.Long)
	return t, int(float32(gtx.Dp(4)) * (1 - t))
}

// councilBoard draws the seats-by-rounds status and positions table.
func (d *drawer) councilBoard(c *Council, rs [][]roundTurn, hues []string, listIdx int) layout.Widget {
	th := d.th
	return d.card(func(gtx layout.Context) layout.Dimensions {
		totalW := gtx.Constraints.Max.X
		first := gtx.Dp(94)
		rounds := max(1, c.Rounds)
		colW := (totalW - first) / rounds
		colWidth := func(r int) int {
			if r == rounds-1 {
				return totalW - first - colW*(rounds-1)
			}
			return colW
		}

		var rows []layout.Widget
		// Header row: Seat | Round 1 | Round 2
		hd := []part{{w: fixed(first, pad(8, 6, 8, 10, d.text(th.UIFont, th.Sp(theme.Small), d.c.quiet, "Seat", 1)))}}
		for r := 0; r < rounds; r++ {
			hd = append(hd, part{w: fixed(colWidth(r), pad(8, 8, 8, 8, d.text(th.UIFont, th.Sp(theme.Small), d.c.quiet, fmt.Sprintf("Round %d", r+1), 1)))})
		}
		rows = append(rows, func(gtx layout.Context) layout.Dimensions { return row(gtx, hd...) })

		rowY := gtx.Dp(32)
		for _, s := range c.Seats {
			seat := s
			rows = append(rows, d.hairline)
			curRowY := rowY
			rows = append(rows, func(gtx layout.Context) layout.Dimensions {
				satOut := seat.State == model.SeatSatOut
				whoCell := fixed(first, func(gtx layout.Context) layout.Dimensions {
					gtx.Constraints.Min.Y = gtx.Dp(44)
					return layout.Inset{Top: 6, Bottom: 6, Left: 10, Right: 6}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
						gtx.Constraints.Min.Y = max(0, gtx.Constraints.Min.Y-gtx.Dp(12))
						return layout.W.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
							mark := func(gtx layout.Context) layout.Dimensions {
								fg := d.c.fg
								if satOut {
									fg = d.c.quiet
								}
								dm := sidebar.AgentMark(gtx, seat.Provider, gtx.Dp(16), fg)
								if satOut {
									veil := d.th.Surface
									veil.A = 0x8c
									paint.FillShape(gtx.Ops, veil, clip.Rect{Max: dm.Size}.Op())
								}
								return dm
							}
							nameFont := semibold(th.UIFont)
							nameCol := d.c.fg
							if satOut {
								nameFont = th.UIFont
								nameCol = d.c.quiet
							}
							btn := clickOf(&d.p.cn.peekSeat, seat.Name)
							canPeek := !satOut && seat.Pane != "" && c.Phase != model.CouncilStopped
							if canPeek && btn.Hovered() {
								nameCol = d.c.primary
							}
							nm := d.text(nameFont, th.Sp(theme.Body), nameCol, seat.Name, 1)
							if seat.Name == c.Chair {
								nm = stack(0, nm, d.text(th.UIFont, th.Sp(theme.Caption), d.c.quiet, "chair", 1))
							}
							content := func(gtx layout.Context) layout.Dimensions {
								return rowFitMid(gtx, part{w: mark}, part{gap: gtx.Dp(7), w: nm})
							}
							if canPeek {
								return clickable(gtx, btn, content)
							}
							return content(gtx)
						})
					})
				})

				if satOut {
					spanW := totalW - first
					reason := "Sat out"
					if seat.Reason != "" {
						reason = "Sat out: " + seat.Reason
					}
					outCell := fixed(spanW, func(gtx layout.Context) layout.Dimensions {
						gtx.Constraints.Min.Y = gtx.Dp(44)
						return layout.Inset{Top: 6, Bottom: 6, Left: 10, Right: 10}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
							gtx.Constraints.Min.Y = max(0, gtx.Constraints.Min.Y-gtx.Dp(12))
							return layout.W.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
								return rowMid(gtx,
									part{w: func(gtx layout.Context) layout.Dimensions {
										return sidebar.Icon(gtx, "gauge", gtx.Dp(13), d.c.quiet)
									}},
									part{gap: gtx.Dp(6), flex: true, w: d.text(th.UIFont, th.Sp(theme.Small), d.c.quiet, reason, 1)},
								)
							})
						})
					})
					return rowMid(gtx, part{w: whoCell}, part{w: outCell})
				}

				ps := []part{{w: whoCell}}
				cellX := first
				for r := 0; r < rounds; r++ {
					w := colWidth(r)
					x0 := cellX
					cellX += w
					ps = append(ps, part{w: fixed(w, d.boardCell(c, rs, hues, seat, r, x0, curRowY, listIdx))})
				}
				mainRow := func(gtx layout.Context) layout.Dimensions { return rowMid(gtx, ps...) }
				// When a seat failed after finishing every round (such as the chair
				// exiting while writing the verdict), keep its round chips and show
				// the failure reason on its row under the round columns.
				if seat.State == model.SeatFailed && seatFailRound(c, seat) >= rounds {
					reason := seatFailReason(seat)
					note := func(gtx layout.Context) layout.Dimensions {
						return layout.Inset{Top: 0, Bottom: 8, Left: unit.Dp(94 + 8), Right: 10}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
							return rowMid(gtx,
								part{w: func(gtx layout.Context) layout.Dimensions {
									return sidebar.Icon(gtx, "circle-alert", gtx.Dp(13), d.c.red)
								}},
								part{gap: gtx.Dp(5), flex: true, w: d.text(th.UIFont, th.Sp(theme.Small), d.c.red, reason, 1)},
							)
						})
					}
					return stack(0, mainRow, note)(gtx)
				}
				return mainRow(gtx)
			})
			rowY += gtx.Dp(45)
		}
		return stack(0, rows...)(gtx)
	})
}

// boardCell draws one seat's cell in 0-based round r.
func (d *drawer) boardCell(c *Council, rs [][]roundTurn, hues []string, s model.CouncilSeat, r, cellX, cellY, listIdx int) layout.Widget {
	th := d.th
	return func(gtx layout.Context) layout.Dimensions {
		k := seatCellKey(s.Name, r)
		st := cellStateFor(c, s, r, d.in.CouncilLive[s.Name], d.in.CouncilCalls[s.Name], d.in.Now)
		w := gtx.Constraints.Max.X
		btn := clickOf(&d.p.cn.cells, k)

		inner := func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints.Min.Y = gtx.Dp(44)
			return layout.Inset{Top: 6, Bottom: 6, Left: 8, Right: 8}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				gtx.Constraints.Min.Y = max(0, gtx.Constraints.Min.Y-gtx.Dp(12))
				return layout.W.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					switch st.kind {
					case cellQueued:
						sz := image.Pt(gtx.Dp(14), gtx.Dp(2))
						rrect(gtx, image.Rectangle{Max: sz}, gtx.Dp(1), d.c.border2, theme.Transparent)
						return layout.Dimensions{Size: sz}
					case cellSkipped:
						return d.text(th.UIFont, th.Sp(theme.Small), d.c.quiet, st.label, 1)(gtx)
					case cellStopped:
						return rowMid(gtx,
							part{w: func(gtx layout.Context) layout.Dimensions {
								sz := image.Pt(gtx.Dp(9), gtx.Dp(9))
								rrect(gtx, image.Rectangle{Max: sz}, gtx.Dp(2), d.c.quiet, theme.Transparent)
								return layout.Dimensions{Size: sz}
							}},
							part{gap: gtx.Dp(5), flex: true, w: d.text(th.UIFont, th.Sp(theme.Small), d.c.muted, st.label, 1)},
						)
					case cellFailed:
						return rowMid(gtx,
							part{w: func(gtx layout.Context) layout.Dimensions {
								return sidebar.Icon(gtx, "circle-alert", gtx.Dp(13), d.c.red)
							}},
							part{gap: gtx.Dp(5), flex: true, w: d.text(th.UIFont, th.Sp(theme.Small), d.c.red, st.label, 1)},
						)
					case cellWorking:
						d.p.live = true
						sc := sidebar.AgentColor(s.Provider, d.c.fg)
						ps := []part{
							{w: func(gtx layout.Context) layout.Dimensions {
								return Spinner(gtx, gtx.Dp(13), d.th.Surface, sc, d.t)
							}},
							{gap: gtx.Dp(5), flex: true, w: d.text(th.UIFont, th.Sp(theme.Small), d.c.muted, st.label, 1)},
						}
						// Hide the cell's timer when it equals the current phase's clock.
						stepEl := max(0, d.in.Now.Sub(phaseStart(c, r)))
						diff := stepEl - st.dur
						if diff < 0 {
							diff = -diff
						}
						if diff >= 1500*time.Millisecond {
							ps = append(ps, part{gap: gtx.Dp(4), w: d.text(th.MonoFont, th.Sp(theme.Small), d.c.quiet, clock(st.dur), 1)})
						}
						return rowMid(gtx, ps...)
					default: // cellDone
						prog, dy := d.settle(gtx, "p:"+k)
						var chip layout.Widget
						t := seatRoundTurn(s, r+1)
						if t == nil || t.Position == "" {
							chip = d.ui(th.Sp(theme.Small), theme.Mix(d.th.Surface, d.c.quiet, prog), "No position")
						} else {
							bg, fg := d.boardHue(hueIndex(hues, t.Position))
							bg = theme.Mix(d.th.Surface, bg, prog)
							fg = theme.Mix(d.th.Surface, fg, prog)
							chip = func(gtx layout.Context) layout.Dimensions {
								return chipBox(gtx, 22, bg, theme.Transparent, d.text(medium(th.UIFont), th.Sp(theme.Small), fg, st.label, 1))
							}
						}
						ws := []layout.Widget{chip}
						if r > 0 && moved(rs, r, s.Name) {
							mc := theme.Mix(d.th.Surface, d.c.yellow, prog)
							ws = append(ws, func(gtx layout.Context) layout.Dimensions {
								return rowFitMid(gtx,
									part{w: func(gtx layout.Context) layout.Dimensions {
										return sidebar.IconPath(gtx, icArrowRight, gtx.Dp(12), mc)
									}},
									part{gap: gtx.Dp(3), w: d.text(th.UIFont, th.Sp(theme.Small), mc, "moved", 1)},
								)
							})
						}
						o := op.Offset(image.Pt(0, dy)).Push(gtx.Ops)
						dm := stack(3, ws...)(gtx)
						o.Pop()
						return dm
					}
				})
			})
		}

		isClickable := st.kind == cellDone || (st.kind == cellWorking && s.Pane != "")
		if !isClickable {
			dm := inner(gtx)
			return dm
		}
		return clickable(gtx, btn, func(gtx layout.Context) layout.Dimensions {
			m := op.Record(gtx.Ops)
			dm := inner(gtx)
			call := m.Stop()
			dm.Size.X = max(dm.Size.X, w)
			if btn.Hovered() {
				paint.FillShape(gtx.Ops, theme.Mix(d.th.Surface, d.th.Fg, 0.04), clip.Rect{Max: dm.Size}.Op())
				if st.tip != "" && st.tip != st.label {
					d.armCrewTip(gtx, "council:"+k, st.tip, tipDelay, listIdx, image.Rect(cellX, cellY, cellX+dm.Size.X, cellY+dm.Size.Y), kit.AboveStart)
				}
			}
			call.Add(gtx.Ops)
			return dm
		})
	}
}

// verdictCard draws the Verdict card while the chair writes and once the
// verdict is ready.
func (d *drawer) verdictCard(c *Council) layout.Widget {
	cn, th := &d.p.cn, d.th
	chairName := cmp.Or(c.Chair, "Chair")
	if c.Verdict != nil && c.Verdict.Chair != "" {
		chairName = c.Verdict.Chair
	}
	chair := seatOf(c, chairName)
	chairCol := sidebar.AgentColor(chair.Provider, d.c.fg)
	vt := seatVerdictTurn(c)
	title, by := "Verdict", chairName+", chair"
	if c.Run != nil {
		title, by, vt = "Ruling", parliament.Verdict(c.Run), nil
		for i, j := range c.Run.Jobs { // seats follow the jobs
			if j.Role == "speaker" && i < len(c.Seats) {
				chair = c.Seats[i]
			}
		}
	}

	return d.card(func(gtx layout.Context) layout.Dimensions {
		return layout.Inset{Top: 10, Bottom: 10, Left: 12, Right: 12}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			var right layout.Widget
			var body layout.Widget

			if chairFailed(c) {
				reason := strings.TrimSpace(chair.Reason)
				if reason == "" {
					reason = "Failed"
				}
				right = func(gtx layout.Context) layout.Dimensions {
					return rowFitMid(gtx,
						part{w: func(gtx layout.Context) layout.Dimensions {
							return sidebar.Icon(gtx, "circle-alert", gtx.Dp(13), d.c.red)
						}},
						part{gap: gtx.Dp(6), w: d.text(th.UIFont, th.Sp(theme.Small), d.c.red, reason, 1)},
					)
				}
				askBtn := func(gtx layout.Context) layout.Dimensions {
					return clickable(gtx, &cn.askAgain, func(gtx layout.Context) layout.Dimensions {
						fill := th.SurfaceSecondary
						if cn.askAgain.Hovered() {
							fill = th.Hover
						}
						return chipBox(gtx, 28, fill, d.c.border2, d.text(medium(th.UIFont), th.Sp(theme.Small), d.c.fg, "Ask again", 1))
					})
				}
				body = pad(6, 0, 0, 0, stack(10,
					d.prose(th.UIFont, th.Sp(theme.Body), d.c.muted, "The rounds are kept. Ask again to seat a new chair, or copy the replies.", 0),
					askBtn,
				))
			} else if c.Verdict != nil {
				var dur time.Duration
				if vt != nil && !vt.Ended.IsZero() {
					dur = vt.Duration()
				} else {
					dur = c.Elapsed(d.in.Now)
				}
				right = func(gtx layout.Context) layout.Dimensions {
					return rowFitMid(gtx,
						part{w: func(gtx layout.Context) layout.Dimensions {
							return sidebar.Icon(gtx, "check", gtx.Dp(13), d.c.green)
						}},
						part{gap: gtx.Dp(6), w: d.text(th.UIFont, th.Sp(theme.Small), d.c.muted, "took ", 1)},
						part{w: d.text(th.MonoFont, th.Sp(theme.Small), d.c.muted, clock(dur), 1)},
					)
				}
				src := verdictMarkdown(c.Verdict)
				open := cn.open["V"]
				var content layout.Widget
				if open {
					content = d.markdown("V", src)
				} else {
					content = d.inlineProse(th.Sp(theme.Body), theme.Mix(d.c.muted, d.c.fg, 0.8), plainBody(src), 3)
				}
				copyLabel := "Copy"
				if !cn.copied.IsZero() && gtx.Now.Sub(cn.copied) < 1500*time.Millisecond {
					copyLabel = "Copied"
					gtx.Execute(op.InvalidateCmd{At: cn.copied.Add(1500 * time.Millisecond)})
				}
				agent := cmp.Or(d.in.Convene.Agent, "agent")
				copyBtn := func(gtx layout.Context) layout.Dimensions {
					return clickable(gtx, &cn.copyB, func(gtx layout.Context) layout.Dimensions {
						fill := th.SurfaceSecondary
						if cn.copyB.Hovered() {
							fill = th.Hover
						}
						return chipBox(gtx, 28, fill, d.c.border2, func(gtx layout.Context) layout.Dimensions {
							return rowFitMid(gtx,
								part{w: func(gtx layout.Context) layout.Dimensions {
									return sidebar.IconPath(gtx, icCopy, gtx.Dp(13), d.c.fg)
								}},
								part{gap: gtx.Dp(6), w: d.text(medium(th.UIFont), th.Sp(theme.Small), d.c.fg, copyLabel, 1)},
							)
						})
					})
				}
				var actRow layout.Widget
				if !c.SentAt.IsZero() {
					at := c.SentAt.Local().Format("15:04")
					if !c.Started.IsZero() && !c.SentAt.Before(c.Started) {
						at = clock(c.SentAt.Sub(c.Started))
					}
					statusPart := func(gtx layout.Context) layout.Dimensions {
						return rowFitMid(gtx,
							part{w: func(gtx layout.Context) layout.Dimensions {
								return sidebar.Icon(gtx, "check", gtx.Dp(13), d.c.green)
							}},
							part{gap: gtx.Dp(6), w: d.text(th.UIFont, th.Sp(theme.Small), d.c.muted, fmt.Sprintf("Queued for %s at %s", agent, at), 1)},
						)
					}
					actRow = pad(10, 0, 0, 0, func(gtx layout.Context) layout.Dimensions {
						return rowFitMid(gtx, part{w: copyBtn}, part{gap: gtx.Dp(8), w: statusPart})
					})
				} else {
					sendBtn := func(gtx layout.Context) layout.Dimensions {
						return kit.Button(gtx, th, &cn.send, kit.Primary, kit.Small, "Send to "+agent)
					}
					actRow = pad(10, 0, 0, 0, func(gtx layout.Context) layout.Dimensions {
						return rowFitMid(gtx,
							part{w: sendBtn},
							part{gap: gtx.Dp(8), w: copyBtn},
							part{gap: gtx.Dp(8), w: d.text(th.UIFont, th.Sp(theme.Small), d.c.muted, "Held until you send it", 1)},
						)
					})
				}
				body = pad(6, 0, 0, 0, stack(0, content, d.moreLink("V", open), actRow))
			} else {
				d.p.live = true
				var el time.Duration
				if vt != nil && !vt.Started.IsZero() {
					el = max(0, d.in.Now.Sub(vt.Started))
				}
				liveTxt := d.in.CouncilLive[chairName]
				call := d.in.CouncilCalls[chairName]
				lbl, word, _ := workingCell(c.Rounds, liveTxt, call, el, d.in.Now)
				if word == "reading" {
					lbl = "Reading the rebuttals"
					if c.Rounds == 1 {
						lbl = "Reading round 1"
					}
				}
				right = func(gtx layout.Context) layout.Dimensions {
					return rowFitMid(gtx,
						part{w: func(gtx layout.Context) layout.Dimensions {
							return Spinner(gtx, gtx.Dp(13), d.th.Surface, chairCol, d.t)
						}},
						part{gap: gtx.Dp(6), w: d.text(th.UIFont, th.Sp(theme.Small), d.c.muted, lbl, 1)},
					)
				}
				if tail, _ := tailWords(liveTxt, 16); tail != "" {
					body = pad(6, 0, 0, 0, d.liveTail(liveTxt, chairCol, 0))
				}
			}

			top := func(gtx layout.Context) layout.Dimensions {
				return rowMid(gtx,
					part{w: func(gtx layout.Context) layout.Dimensions {
						return sidebar.AgentMark(gtx, chair.Provider, gtx.Dp(15), d.c.fg)
					}},
					part{gap: gtx.Dp(8), w: d.text(semibold(th.UIFont), th.Sp(theme.Body), d.c.fg, title, 1)},
					part{gap: gtx.Dp(8), w: d.text(th.UIFont, th.Sp(theme.Small), d.c.quiet, by, 1)},
					part{flex: true, gap: gtx.Dp(8), w: func(gtx layout.Context) layout.Dimensions {
						gtx.Constraints.Min.X = gtx.Constraints.Max.X
						return layout.E.Layout(gtx, right)
					}},
				)
			}
			if body == nil {
				return top(gtx)
			}
			return stack(0, top, body)(gtx)
		})
	})
}

// councilReplies returns the turns shown in the Replies list: writing turns
// that already have real words first, then finished turns newest first.
func (d *drawer) councilReplies(c *Council, rs [][]roundTurn) []roundTurn {
	var out []roundTurn
	for r := len(rs) - 1; r >= 0; r-- {
		for _, t := range rs[r] {
			if !t.End.IsZero() {
				out = append(out, t)
				continue
			}
			if c.Sitting() {
				if body, _ := tailWords(t.Raw, 16); body != "" {
					out = append(out, t)
				}
			}
		}
	}
	slices.SortStableFunc(out, func(a, b roundTurn) int {
		aw, bw := a.End.IsZero(), b.End.IsZero()
		if aw != bw {
			if aw {
				return -1
			}
			return 1
		}
		if !aw {
			if cmpEnd := b.End.Compare(a.End); cmpEnd != 0 {
				return cmpEnd
			}
		}
		return cmp.Compare(b.Round, a.Round)
	})
	return out
}

// replyItem draws one row of the Replies list.
func (d *drawer) replyItem(c *Council, t roundTurn, sep bool) layout.Widget {
	cn, th := &d.p.cn, d.th
	s := seatOf(c, t.Seat)
	k := seatCellKey(t.Seat, t.Round)
	writing := t.End.IsZero() && c.Sitting()
	seatCol := sidebar.AgentColor(s.Provider, d.c.fg)

	return func(gtx layout.Context) layout.Dimensions {
		prog, dy := float32(1), 0
		if !writing {
			prog, dy = d.settle(gtx, "f:"+k)
		}
		var flashProg float32
		if cn.flashKey == k && !cn.flashAt.IsZero() {
			const flashDur = 600 * time.Millisecond
			if anim.Reduced() {
				cn.flashKey = ""
			} else if el := gtx.Now.Sub(cn.flashAt); el < flashDur {
				flashProg = 1 - anim.Ease(float32(el)/float32(flashDur))
				gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(time.Second / 30)})
			} else {
				cn.flashKey = ""
			}
		}

		if sep {
			paint.FillShape(gtx.Ops, theme.Mix(d.c.bg, d.c.border, 0.7), clip.Rect{Max: image.Pt(gtx.Constraints.Max.X, gtx.Dp(1))}.Op())
		}

		inner := func(gtx layout.Context) layout.Dimensions {
			to := fmt.Sprintf("Round %d", t.Round+1)
			if len(t.ReplyTo) > 0 {
				to += ", to " + strings.Join(t.ReplyTo, ", ")
			}
			var right layout.Widget
			if writing {
				d.p.live = true
				right = func(gtx layout.Context) layout.Dimensions {
					return rowFitMid(gtx,
						part{w: d.text(th.UIFont, th.Sp(theme.Small), d.c.quiet, to+" · ", 1)},
						part{w: func(gtx layout.Context) layout.Dimensions {
							return Spinner(gtx, gtx.Dp(12), d.c.bg, seatCol, d.t)
						}},
						part{gap: gtx.Dp(5), w: d.text(th.UIFont, th.Sp(theme.Small), d.c.quiet, "writing", 1)},
					)
				}
			} else {
				mc := theme.Mix(d.c.bg, d.c.quiet, prog)
				right = func(gtx layout.Context) layout.Dimensions {
					return rowFitMid(gtx,
						part{w: d.text(th.UIFont, th.Sp(theme.Small), mc, to+" · took ", 1)},
						part{w: d.text(th.MonoFont, th.Sp(theme.Small), mc, clock(t.End.Sub(t.Start)), 1)},
					)
				}
			}

			nameCol := theme.Mix(d.c.bg, d.c.fg, prog)
			head := func(gtx layout.Context) layout.Dimensions {
				return rowMid(gtx,
					part{w: func(gtx layout.Context) layout.Dimensions {
						return sidebar.AgentMark(gtx, s.Provider, gtx.Dp(14), nameCol)
					}},
					part{gap: gtx.Dp(7), w: d.text(semibold(th.UIFont), th.Sp(theme.Body), nameCol, t.Seat, 1)},
					part{flex: true, gap: gtx.Dp(8), w: func(gtx layout.Context) layout.Dimensions {
						gtx.Constraints.Min.X = gtx.Constraints.Max.X
						return layout.E.Layout(gtx, right)
					}},
				)
			}

			var body layout.Widget
			if writing {
				body = pad(3, 0, 0, 21, d.liveTail(t.Raw, seatCol, 2))
			} else {
				open := cn.open[k]
				bodyCol := theme.Mix(d.c.bg, theme.Mix(d.c.muted, d.c.fg, 0.8), prog)
				if open {
					body = pad(3, 0, 0, 21, stack(0, d.markdown(k, t.Raw), d.moreLink(k, true)))
				} else {
					body = pad(3, 0, 0, 21, func(gtx layout.Context) layout.Dimensions {
						return rowMid(gtx,
							part{flex: true, w: d.inlineProse(th.Sp(theme.Body), bodyCol, plainBody(t.Raw), 1)},
							part{gap: gtx.Dp(8), w: d.moreLinkInline(k, false)},
						)
					})
				}
			}

			o := op.Offset(image.Pt(0, dy)).Push(gtx.Ops)
			dm := layout.Inset{Top: 8, Bottom: 8, Left: 2, Right: 2}.Layout(gtx, stack(0, head, body))
			o.Pop()
			return dm
		}

		if flashProg <= 0 {
			return inner(gtx)
		}
		m := op.Record(gtx.Ops)
		dm := inner(gtx)
		call := m.Stop()
		rrect(gtx, image.Rectangle{Max: image.Pt(gtx.Constraints.Max.X, dm.Size.Y)}, gtx.Dp(theme.RadiusPopover),
			theme.Mix(d.c.bg, d.c.primary, 0.16*flashProg), theme.Transparent)
		call.Add(gtx.Ops)
		return dm
	}
}

// liveTail renders a writing seat's newest words (up to 16) with a leading
// ellipsis when earlier words were dropped and a blinking block cursor in
// seatCol after the last glyph. It renders nothing before real words arrive.
func (d *drawer) liveTail(src string, seatCol color.NRGBA, maxLines int) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		body, ell := tailWords(src, 16)
		if body == "" {
			return layout.Dimensions{}
		}
		display := body
		if ell {
			display = "… " + body
		}
		th := d.th
		size := th.Sp(theme.Body)
		col := theme.Mix(d.c.muted, d.c.fg, 0.8)
		l := widget.Label{MaxLines: maxLines, LineHeightScale: 1.42, Truncator: "…"}
		gtx.Constraints.Min = image.Point{}
		dm := l.Layout(gtx, th.Shaper, th.UIFont, size, display, material(gtx, col))

		// Caret sits right after the last shaped glyph, blinking unless reduce_motion is on.
		visible := true
		if !anim.Reduced() {
			d.p.live = true
			visible = math.Mod(d.t, 1.1) < 0.55
		}
		if visible {
			caretW, caretH := gtx.Dp(7), gtx.Dp(13)
			x := dm.Size.X + gtx.Dp(2)
			if gx, ok := lastGlyphX(gtx, th, th.UIFont, size, 1.42, maxLines, display); ok {
				x = gx + gtx.Dp(2)
			}
			y := max(0, dm.Size.Y-caretH-gtx.Dp(3))
			if x+caretW > gtx.Constraints.Max.X {
				x = max(0, gtx.Constraints.Max.X-caretW)
			}
			rrect(gtx, image.Rect(x, y, x+caretW, y+caretH), gtx.Dp(1), seatCol, theme.Transparent)
		}
		return dm
	}
}

func lastGlyphX(gtx layout.Context, th *theme.Theme, f font.Font, size unit.Sp, lineScale float32, maxLines int, s string) (int, bool) {
	th.Shaper.LayoutString(text.Parameters{
		Font: f, PxPerEm: mathfixed.I(gtx.Sp(size)), MaxWidth: gtx.Constraints.Max.X,
		MaxLines: maxLines, Truncator: "…", LineHeightScale: lineScale, Locale: gtx.Locale,
	}, s)
	var last text.Glyph
	ok := false
	for {
		g, more := th.Shaper.NextGlyph()
		if !more {
			break
		}
		last, ok = g, true
	}
	if !ok {
		return 0, false
	}
	return (last.X + last.Advance).Ceil(), true
}

// markdown renders src with a cached mdview.Doc, clamping headings to compact
// card-sized level 4 so they fit the side panel.
func (d *drawer) markdown(key, src string) layout.Widget {
	cn, th := &d.p.cn, d.th
	if cn.docs == nil {
		cn.docs = map[string]*councilDoc{}
	}
	cd := cn.docs[key]
	if cd == nil || cd.src != src {
		blocks := mdview.Parse([]byte(src))
		for i := range blocks {
			if blocks[i].Kind == mdview.Heading && blocks[i].Level < 4 {
				blocks[i].Level = 4
			}
		}
		cd = &councilDoc{
			src: src,
			doc: mdview.Doc{
				Size:     th.Sp(theme.Body),
				Code:     d.c.fg,
				CodeFill: th.SurfaceElevated,
				Leading:  1.35,
			},
		}
		cd.doc.Set(blocks)
		cn.docs[key] = cd
	} else {
		cd.doc.Size = th.Sp(theme.Body)
		cd.doc.Code = d.c.fg
		cd.doc.CodeFill = th.SurfaceElevated
	}
	return func(gtx layout.Context) layout.Dimensions {
		return cd.doc.Layout(gtx, th)
	}
}

// Lucide paths the sidebar's icon set lacks.
const (
	icLock       = "M5 11h14a2 2 0 0 1 2 2v7a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-7a2 2 0 0 1 2-2zM7 11V7a5 5 0 0 1 10 0v4"
	icArrowRight = "M5 12h14M12 5l7 7-7 7"
	icCopy       = "M9 9h11a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2H9a2 2 0 0 1-2-2v-9a2 2 0 0 1 2-2zM5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1"
)
