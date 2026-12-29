package daemon

import (
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/vt"
)

// An agent writes a message to its transcript only once the message is
// whole: Claude Code a text block when it ends, Codex its message, agy a
// step, while the TUI draws each as it streams. Measured on Claude Code
// 2.1.330, Codex 0.171 and agy 1.5.14, a 300-word reply showed on screen
// 5 to 9 s before its transcript line. So a pane chat shows what the
// screen has ahead of the transcript in its snapshot's Live, and drops
// each part once the transcript's own item for it lands.

// liveIDs are the ids of a pane chat's Live items, one of each kind.
const (
	liveReply   = "live-reply"
	liveThought = "live-thought"
	liveCall    = "live-call"
	livePrompt  = "live-prompt"
	liveStatus  = session.LiveStatus
)

// statusEvery is how often a spinner row's text changes at most while its
// verb holds, in a pane chat's Live and on the phone's tabs.
const statusEvery = time.Second

// echoFor is how long the prompt a chat sent shows before its transcript
// line, at most: a prompt the agent took as something else never lands.
const echoFor = 15 * time.Second

// liveGrace is how long a reply block shows after its turn ended while
// the transcript lacks it.
const liveGrace = 3 * time.Second

// landedReach is how many of the transcript's last items landed reads.
const landedReach = 50

// gapAfter is how long the screen has shown nothing of the reply rows read
// before until the chat goes on from it past a gap: Codex can draw its
// last rows over from further up for a moment.
const gapAfter = time.Second

// gapRow stands for the rows of a reply that scrolled by unread.
const gapRow = "…"

// foldMatch is how many folded characters of a screen's block and a
// transcript item must agree for the item to be the block's.
const foldMatch = 60

// foldPart is how many folded characters tell a part of a reply from
// others: a block's, for landedPart, or some rows', for realign.
const foldPart = 20

// liveState is what a pane chat read off its agent's screen ahead of the
// transcript (live) and the prompt it sent that the transcript lacks.
type liveState struct {
	turn   string         // the turn rows are of
	ended  time.Time      // when turn ended, zero while it runs
	rows   []string       // the reply block from its first row, as last read
	cells  [][]vt.Cell    // rows' cells
	owned  int            // prefix copied from earlier snapshots
	gap    int            // where rows go on after gapRow and its blank rows, 0 with no gap
	lost   time.Time      // since when the screen shows none of rows, zero while it does
	items  []session.Item // the screen's part of Live, as last read
	echo   *session.Item  // the prompt sent, until the transcript has it
	after  string         // the transcript's last prompt when echo was sent
	at     time.Time      // when echo was sent
	status statusGate     // the spinner row's item text as last sent
}

// statusGate holds a spinner row's text back while its verb holds, so it
// changes at most every statusEvery: its clock and token count tick many
// times a second, and each change goes out whole to every reader.
type statusGate struct {
	text string
	at   time.Time
}

// pass is the spinner row status as verb and detail, "Nesting… 9s · ↓ 232
// tokens", or the text g let through last while that is under
// statusEvery old and has the same verb; "" for none.
func (g *statusGate) pass(status string, now time.Time) string {
	verb, detail := agent.SplitStatus(status)
	if verb == "" {
		g.text = ""
		return ""
	}
	text := strings.TrimSpace(verb + " " + detail)
	switch {
	case strings.HasPrefix(g.text, verb) && now.Sub(g.at) < statusEvery:
		return g.text
	case text != g.text:
		g.text, g.at = text, now
	}
	return text
}

// live reads what pane l's screen shows of the running turn that the
// transcript lacks, and puts it with the prompt the chat sent in the
// snapshot's Live. Callers hold pc.mu.
func (pc *paneChat) live(l paneLive, g vt.Grid) {
	pc.lv.items = nil
	turn, run := runningTurn(pc.snap), ""
	switch {
	case turn != "" && pc.tr.Running():
		run = turn
		if turn != pc.lv.turn {
			pc.lv.rows, pc.lv.cells, pc.lv.gap, pc.lv.lost = nil, nil, 0, time.Time{}
		}
		pc.lv.turn, pc.lv.ended = turn, time.Time{}
	case pc.lv.turn != "" && len(pc.lv.rows) > 0:
		// why: Claude Code ends a turn on its Stop hook before it writes the turn's last text block.
		if pc.lv.ended.IsZero() {
			pc.lv.ended = time.Now()
		}
		if time.Since(pc.lv.ended) < liveGrace {
			turn = pc.lv.turn
		}
	}
	var lv agent.Live
	if l.p != nil {
		lv = agent.LiveScreen(pc.prov, g)
	}
	if turn != "" && l.p != nil {
		// why: Codex can draw its reply's last rows over again from further up; the rows read so far stay until the screen catches up.
		rows, cells, prefix := stitch(pc.lv.rows, pc.lv.cells, lv)
		switch {
		case rows != nil:
			pc.lv.lost = time.Time{}
			if prefix < pc.lv.gap {
				pc.lv.gap = 0
			}
		case run == "" || len(lv.Rows) == 0 || waits(l.act.State): // no reply on screen to go on from
			pc.lv.lost = time.Time{}
		case pc.lv.lost.IsZero():
			pc.lv.lost = time.Now()
		case time.Since(pc.lv.lost) >= gapAfter:
			// why: the chat reads the screen only while a window shows it, so a reply can move on by more than a screen between two reads.
			if text := agent.LiveMarkdown(pc.prov, pc.lv.cells, lv.Width); pc.landed(session.KindAssistantText, text) {
				pc.lv.rows, pc.lv.cells, pc.lv.gap = nil, nil, 0 // an earlier message, not this one's start
			}
			rows, cells, prefix = pc.lv.skip(lv)
		}
		if rows != nil {
			// Copy newly scrolled-off rows once so each one doesn't retain a whole screen.
			for i := pc.lv.owned; i < prefix; i++ {
				cells[i] = slices.Clone(cells[i])
			}
			pc.lv.owned = prefix
			pc.lv.rows, pc.lv.cells = rows, cells
		}
		pc.lv.items = pc.liveItems(turn, lv)
	} else {
		pc.lv.rows, pc.lv.cells, pc.lv.turn, pc.lv.gap, pc.lv.lost = nil, nil, "", 0, time.Time{}
	}
	if it, ok := pc.statusItem(run, lv.Status, time.Now()); ok {
		pc.lv.items = append(pc.lv.items, it)
	}
	if e := pc.lv.echo; e != nil && (lastPrompt(pc.snap) != pc.lv.after || time.Since(pc.lv.at) > echoFor) {
		pc.lv.echo = nil
	}
	pc.setLive()
}

// statusItem is the Live item of the agent's spinner row status, its verb
// and detail as "Nesting… 9s · ↓ 232 tokens": in turn, whose running line
// draws it, or with no turn for a compaction, which shows as a row of its
// own. False for no row, or one outside a turn that is no compaction.
// While its verb holds, its text changes at most every statusEvery.
// Callers hold pc.mu.
func (pc *paneChat) statusItem(turn, status string, now time.Time) (session.Item, bool) {
	// why: a compaction writes nothing to the transcript until it ends, and a /compact runs no turn; the TUI's spinner row is the only sign.
	if verb, _ := agent.SplitStatus(status); turn == "" && !strings.HasPrefix(verb, "Compacting") {
		status = ""
	}
	text := pc.lv.status.pass(status, now)
	if text == "" {
		return session.Item{}, false
	}
	p := pc.prov
	it := session.Item{ID: liveStatus, Kind: session.KindSystem, Text: text, Provider: &p}
	if turn != "" {
		it.TurnID = &turn
	}
	return it, true
}

// liveItems are the parts of lv, read off the screen in turn, that the
// transcript does not have yet: the reply block, and agy's running
// command and thought. Callers hold pc.mu.
func (pc *paneChat) liveItems(turn string, lv agent.Live) []session.Item {
	var out []session.Item
	add := func(id string, kind session.ItemKind, text string, tool *session.ToolCall) {
		p := pc.prov
		out = append(out, session.Item{ID: id, Kind: kind, Text: text, Tool: tool, TurnID: &turn, Provider: &p})
	}
	// The reply's markdown, read back off the screen, draws as the
	// transcript's will and folds as it does for landed.
	text := agent.LiveMarkdown(pc.prov, pc.lv.cells, lv.Width)
	landed := pc.landed
	if pc.lv.gap == 3 { // skip had no rows before the gap: the reply's start was never read
		landed = pc.landedPart
	}
	if text != "" && !landed(session.KindAssistantText, text) {
		add(liveReply, session.KindAssistantText, text, nil)
	}
	if c := lv.Command; c != "" && !pc.called(turn, c) {
		in, _ := json.Marshal(map[string]string{"command": c})
		add(liveCall, session.KindToolCall, "", &session.ToolCall{CallID: liveCall, ToolName: "Bash", Command: c, Input: in, Status: "running"})
	}
	if t := lv.Thinking; t != "" && !pc.landed(session.KindReasoningText, t) {
		add(liveThought, session.KindReasoningText, t, nil)
	}
	return out
}

// landed reports whether the transcript has text's item: one of kind,
// among its last landedReach items, whose folded start is text's. A turn
// just begun still has the last turn's reply on screen until the TUI
// draws the prompt, so the items before the running turn count too.
func (pc *paneChat) landed(kind session.ItemKind, text string) bool {
	f := agent.Fold(text, foldMatch)
	c := pc.snap.Content
	for i := len(c) - 1; i >= max(0, len(c)-landedReach); i-- {
		if c[i].Kind != kind {
			continue
		}
		g := agent.Fold(c[i].Text, foldMatch)
		if n := min(len(f), len(g)); n > 0 && f[:n] == g[:n] {
			return true
		}
	}
	return false
}

// landedPart is landed for a text whose start is unknown: one of its
// blocks, long enough to tell, is somewhere in the item. A text with no
// such block counts as landed: nothing could drop it once it lands.
func (pc *paneChat) landedPart(kind session.ItemKind, text string) bool {
	var parts []string
	for _, b := range strings.Split(text, "\n\n") {
		if f := agent.Fold(b, foldMatch); len(f) >= foldPart {
			parts = append(parts, f)
		}
	}
	if len(parts) == 0 {
		return true
	}
	c := pc.snap.Content
	for i := len(c) - 1; i >= max(0, len(c)-landedReach); i-- {
		if c[i].Kind != kind {
			continue
		}
		whole := agent.Fold(c[i].Text, len(c[i].Text))
		if slices.ContainsFunc(parts, func(p string) bool { return strings.Contains(whole, p) }) {
			return true
		}
	}
	return false
}

// called reports whether the transcript's last item in turn is a call of
// command: agy writes a call once it ends, as its screen moves on.
func (pc *paneChat) called(turn, command string) bool {
	c := pc.snap.Content
	if len(c) == 0 {
		return false
	}
	it := c[len(c)-1]
	return it.Tool != nil && it.Tool.Command == command && it.TurnID != nil && *it.TurnID == turn
}

// stitch is the reply block lv shows, from its first row, as rows and
// their cells: lv's when they start there, else rows and cells, the block
// as read before, up to where lv's rows overlap it by two text rows or
// more, then lv's. Blank rows
// do not count toward the overlap: Codex draws the blank row between two
// paragraphs only once the second has rows of its own. With no such
// overlap it is what realign finds. It is nil for a
// screen with no block and for one whose block starts off the screen and
// overlaps nothing read before, which the chat cannot place.
// The third result counts the rows retained from the previous screen.
func stitch(rows []string, cells [][]vt.Cell, lv agent.Live) ([]string, [][]vt.Cell, int) {
	if lv.Top || len(lv.Rows) == 0 {
		return lv.Rows, lv.Cells, 0
	}
	if len(rows) == 0 {
		return nil, nil, 0
	}
	known, seen := texts(rows), texts(lv.Rows)
	same := func(a, b int) bool {
		if a == len(rows)-1 { // the row the agent was writing may have grown since
			return strings.HasPrefix(lv.Rows[b], rows[a])
		}
		return rows[a] == lv.Rows[b]
	}
	for i := range known {
		n := len(known) - i
		if n < 2 || n > len(seen) {
			continue
		}
		if slices.EqualFunc(known[i:], seen[:n], same) {
			return append(slices.Clone(rows[:known[i]]), lv.Rows[seen[0]:]...), append(slices.Clone(cells[:known[i]]), lv.Cells[seen[0]:]...), known[i]
		}
	}
	return realign(rows, cells, lv, known, seen)
}

// realign is stitch for a screen that no longer goes on from rows' end but
// shows some rows further up: Codex draws a table over at new widths as
// its rows come in. It goes on from the topmost rows both have, two text
// rows or more with foldPart letters. A screen with no row but known ones
// is one from further up, and changes nothing. known and seen are the
// text rows of rows and lv.Rows.
func realign(rows []string, cells [][]vt.Cell, lv agent.Live, known, seen []int) ([]string, [][]vt.Cell, int) {
	for j := range seen {
		at, best := 0, 1
		for i := range known {
			n := 0
			for i+n < len(known) && j+n < len(seen) && rows[known[i+n]] == lv.Rows[seen[j+n]] {
				n++
			}
			if n >= best && n >= 2 {
				at, best = i, n
			}
		}
		if best < 2 || len(agent.Fold(strings.Join(rows[known[at]:known[at+best-1]+1], ""), foldPart)) < foldPart {
			continue
		}
		if j+best == len(seen) {
			return rows, cells, len(rows)
		}
		return append(slices.Clone(rows[:known[at]]), lv.Rows[seen[j]:]...), append(slices.Clone(cells[:known[at]]), lv.Cells[seen[j]:]...), known[at]
	}
	return nil, nil, 0
}

// skip is the reply as read before its first gap, gapRow, then lv's rows,
// as stitch gives them.
func (s *liveState) skip(lv agent.Live) ([]string, [][]vt.Cell, int) {
	head := len(s.rows)
	if s.gap > 0 {
		head = s.gap - 3 // gapRow and the blank row on each side
	}
	rows := append(slices.Clone(s.rows[:head]), "", gapRow, "")
	cells := append(slices.Clone(s.cells[:head]), nil, []vt.Cell{{Content: gapRow, Width: 1}}, nil)
	s.gap, s.owned, s.lost = head+3, min(s.owned, head), time.Time{}
	return append(rows, lv.Rows...), append(cells, lv.Cells...), s.gap
}

// texts are the indexes of rows that are not blank.
func texts(rows []string) []int {
	var out []int
	for i, r := range rows {
		if strings.TrimSpace(r) != "" {
			out = append(out, i)
		}
	}
	return out
}

// runningTurn is the id of s's running turn, "" for none.
func runningTurn(s session.Snapshot) string {
	for i := len(s.Turns) - 1; i >= 0; i-- {
		if s.Turns[i].State == session.TurnRunning {
			return s.Turns[i].ID
		}
	}
	return ""
}

// lastPrompt is the id of s's last user prompt, "" for none.
func lastPrompt(s session.Snapshot) string {
	for i := len(s.Content) - 1; i >= 0; i-- {
		if s.Content[i].Kind == session.KindUserPrompt {
			return s.Content[i].ID
		}
	}
	return ""
}

// echoPrompt shows text, a prompt the chat types into the pane, in Live
// until the transcript's line for it lands. A command or a shell line
// writes no prompt line, so it shows none. Callers hold pc.mu.
func (pc *paneChat) echoPrompt(text string) {
	text = strings.TrimSpace(text)
	if text == "" || strings.HasPrefix(text, "/") || strings.HasPrefix(text, "!") {
		return
	}
	p := pc.prov
	pc.lv.echo = &session.Item{ID: livePrompt, Kind: session.KindUserPrompt, Text: text, Provider: &p, CreatedAt: session.Stamp(time.Now())}
	pc.lv.after, pc.lv.at = lastPrompt(pc.snap), time.Now()
	pc.setLive()
}

// unecho drops the prompt echoPrompt showed, as when typing it failed.
// Callers hold pc.mu.
func (pc *paneChat) unecho() {
	pc.lv.echo = nil
	pc.setLive()
}

// setLive puts the screen's part and the prompt sent in the snapshot's
// Live when they changed. Callers hold pc.mu.
func (pc *paneChat) setLive() {
	items := slices.Clone(pc.lv.items)
	if e := pc.lv.echo; e != nil {
		items = append(items, *e)
	}
	if slices.EqualFunc(items, pc.snap.Live, sameLive) {
		return
	}
	pc.commit([]session.Delta{{Type: session.DeltaLive, Live: items}}, session.Stamp(time.Now()))
}

// sameLive reports whether two Live items show the same.
func sameLive(a, b session.Item) bool {
	if a.ID != b.ID || a.Text != b.Text || (a.Tool == nil) != (b.Tool == nil) || a.TurnID == nil != (b.TurnID == nil) {
		return false
	}
	return (a.Tool == nil || a.Tool.Command == b.Tool.Command) && (a.TurnID == nil || *a.TurnID == *b.TurnID)
}
