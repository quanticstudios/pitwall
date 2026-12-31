package app

import (
	"image"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/ui/anim"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/panel"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// councilBlocked is why no council can start on tab ws, "" when one can,
// in a few words for a menu's right edge.
func (u *ui) councilBlocked(st *model.State, ws *model.Workspace) string {
	if ws == nil {
		return "no tab"
	}
	p := sidebar.Reviewed(st, *ws)
	switch {
	case p == nil:
		return "no agent"
	case !agent.HooksFor(p.Provider) || p.HooksMissing:
		return "no hooks"
	case u.link().Level < proto.CouncilLevel:
		return "daemon too old"
	case ws.Council.Sitting():
		return "a council sits"
	case len(u.cfg.Council.Seats) < config.MinCouncilSeats:
		return "no seats set"
	}
	return ""
}

// askCouncil opens tab ws's Council tab on Convene with question, ""
// for the one from its agent's last reply. The panel takes it once it
// shows ws, after it has put that tab's own view back.
func (u *ui) askCouncil(st *model.State, ws, question string) {
	u.openCouncil(st, ws)
	u.panel.ask = &councilAsk{ws: ws, question: question, convene: true}
}

// openCouncil shows tab ws's Council tab as it stands.
func (u *ui) openCouncil(st *model.State, ws string) {
	if ws != u.nav.workspace {
		u.nav.selectWorkspace(st, ws, "")
	}
	u.nav.setPanel(true)
	u.panel.ask = &councilAsk{ws: ws}
	if u.invalidate != nil {
		u.invalidate()
	}
}

// councilAsk is an Ask the council for tab ws that waits for the panel to
// show ws; convene opens Convene with question, else Council as it stands.
type councilAsk struct {
	ws, question string
	convene      bool
}

// councilInput fills in's Council, Convene and CouncilLive for tab ws.
func (u *ui) councilInput(st *model.State, ws *model.Workspace, in *panel.Input) {
	in.Council = ws.Council
	cv := &in.Convene
	cv.Blocked = u.councilBlocked(st, ws)
	cv.Rounds = u.cfg.Council.Rounds
	cv.Parliament = u.cfg.Parliament.Enabled && u.link().Level >= proto.ParliamentLevel
	cv.Depth, cv.MinDepth = u.cfg.Parliament.Depth, u.cfg.Parliament.MinDepth
	if p := sidebar.Reviewed(st, *ws); p != nil {
		cv.Agent = sidebar.AgentName(p.Provider)
	}
	var snap *session.Snapshot // the tab agent's chat, nil for a terminal agent
	if p := sidebar.Reviewed(st, *ws); p != nil {
		if ch, ok := u.b.(Chatter); ok {
			if s, ok := ch.Chat(p.ID); ok {
				snap = &s
			}
		}
	}
	if in.Feed != nil && len(in.Feed.Turns) > 0 {
		last := in.Feed.Turns[len(in.Feed.Turns)-1]
		reply := last.Reply // its first 600 runes; a chat has the whole reply, whose question is often last
		if snap != nil {
			if r := lastAssistantText(*snap); r != "" {
				reply = r
			}
		}
		cv.Question = lastQuestion(reply)
		if cv.Agent != "" {
			cv.From = cv.Agent + "'s last reply"
		}
		cv.Context = append(cv.Context, panel.CouncilChip{Key: "chat", Label: "This chat since " + in.Feed.Turns[0].Start.Local().Format("15:04")})
	}
	if s, ok := st.Stats[ws.ID]; ok {
		cv.Context = append(cv.Context, panel.CouncilChip{Key: "diff", Label: "Branch diff", Add: s.Additions, Del: s.Deletions})
	}
	if snap != nil {
		for _, f := range editedFiles(*snap) {
			cv.Context = append(cv.Context, panel.CouncilChip{Key: "file:" + f, Label: path.Base(f), Mono: true})
		}
	}
	limits := u.limits.get()
	now := time.Now()
	for _, name := range u.cfg.Council.Seats {
		ps, ok := u.cfg.FindPreset(name)
		if !ok {
			continue
		}
		prov := agent.Identify("", ps.Agent)
		m, e, _ := config.SplitArgs(ps.Agent, ps.Args)
		used, peak := seatUsage(limits, prov, now)
		cv.Seats = append(cv.Seats, panel.SeatInfo{Name: name, Provider: prov, Summary: panel.SeatSummary(prov, m, e), Limit: used,
			SitsOut: u.cfg.Council.SitOutAt > 0 && peak >= u.cfg.Council.SitOutAt})
	}
	if c := ws.Council; c.Sitting() {
		in.CouncilLive = u.councilLive(c)
		in.CouncilCalls = u.councilCalls(st, c)
	}
}

// councilLive reads the end of each writing seat's terminal screen.
func (u *ui) councilLive(c *model.Council) map[string]string {
	if !c.Sitting() {
		return nil
	}
	live := map[string]string{}
	for _, s := range c.Seats {
		if s.State != model.SeatWriting || s.Pane == "" {
			continue
		}
		// Only the reply's rows: a seat's spinner, tools and status line are no words of its answer.
		if g, _, ok := u.b.Frame(s.Pane); ok {
			rows := agent.LiveScreen(s.Provider, g).Rows
			live[s.Name] = strings.Join(rows[max(0, len(rows)-6):], " ")
		}
	}
	return live
}

// councilCalls reads each writing seat's latest tool call from its session file
// without blocking the frame; seats whose file has not been found are omitted.
func (u *ui) councilCalls(st *model.State, c *model.Council) map[string]flow.Call {
	if !c.Sitting() || curHost() != "" {
		return nil
	}
	invalidate := u.invalidate
	if invalidate == nil {
		invalidate = func() {}
	}
	var calls map[string]flow.Call
	for _, s := range c.Seats {
		if s.State != model.SeatWriting || s.Pane == "" {
			continue
		}
		p := findPane(st, s.Pane)
		if p == nil {
			continue
		}
		f := u.usage.paneFeed(p, invalidate)
		var since time.Time
		if n := len(s.Turns); n > 0 && s.Turns[n-1].Ended.IsZero() {
			since = s.Turns[n-1].Started
		}
		if call, ok := latestSeatCall(f, since); ok {
			if calls == nil {
				calls = map[string]flow.Call{}
			}
			calls[s.Name] = call
		}
	}
	return calls
}

// latestSeatCall returns the newest tool call from feed f's active turn,
// ignoring calls from turns that ended or started before since.
func latestSeatCall(f *flow.Feed, since time.Time) (flow.Call, bool) {
	if f == nil || len(f.Turns) == 0 {
		return flow.Call{}, false
	}
	t := f.Turns[len(f.Turns)-1]
	if !t.End.IsZero() || len(t.Calls) == 0 {
		return flow.Call{}, false
	}
	for i := len(t.Calls) - 1; i >= 0; i-- {
		c := t.Calls[i]
		if !since.IsZero() && !c.Time.IsZero() && c.Time.Before(since.Add(-2*time.Second)) {
			break
		}
		if c.Tool != "" {
			return c, true
		}
	}
	return flow.Call{}, false
}

// seatUsage is provider's weekly usage percent, -1 when no window is
// known, and its highest window's, which sit_out_at compares.
func seatUsage(limits []flow.Limit, provider model.Provider, now time.Time) (weekly int, peak float64) {
	return flow.SeatUsage(limits, provider, now)
}

// lastAssistantText is the text of snap's last reply, "" for none.
func lastAssistantText(snap session.Snapshot) string {
	for i := len(snap.Content) - 1; i >= 0; i-- {
		switch it := snap.Content[i]; it.Kind {
		case session.KindAssistantText:
			return it.Text
		case session.KindUserPrompt:
			return ""
		}
	}
	return ""
}

// lastQuestion is the last sentence of reply that asks something, "" for
// none.
func lastQuestion(reply string) string {
	reply = strings.Join(strings.Fields(reply), " ")
	end := strings.LastIndexByte(reply, '?')
	if end < 0 {
		return ""
	}
	// A sentence ends at a stop and a space, so config.go stays whole.
	start := 0
	for i := end - 1; i > 0; i-- {
		if reply[i] == ' ' && strings.ContainsRune(".!?:", rune(reply[i-1])) {
			start = i + 1
			break
		}
	}
	q := strings.TrimSpace(reply[start : end+1])
	return strings.Trim(q, "*_ ")
}

// editedFiles are the files the chat's last turn changed, as its tool
// calls name them (absolute, or from the tab's folder), at most three,
// newest first. A terminal agent's calls name only a base name, so its tab
// gets none.
func editedFiles(snap session.Snapshot) []string {
	var out []string
	for i := len(snap.Content) - 1; i >= 0 && len(out) < 3; i-- {
		it := snap.Content[i]
		if it.Kind == session.KindUserPrompt {
			break
		}
		if it.Kind != session.KindToolCall || it.Tool == nil {
			continue
		}
		for j := len(it.Tool.Files) - 1; j >= 0 && len(out) < 3; j-- {
			if f := it.Tool.Files[j].Path; f != "" && !slices.Contains(out, f) {
				out = append(out, f)
			}
		}
	}
	return out
}

// councilAction does what a Council tab button asked, on the shown tab.
func (u *ui) councilAction(st *model.State, a panel.CouncilAction) {
	ws := findWorkspace(st, u.nav.workspace)
	if ws == nil {
		return
	}
	switch a.Kind {
	case panel.CouncilConvene:
		p := sidebar.Reviewed(st, *ws)
		if p == nil || u.councilBlocked(st, ws) != "" {
			return
		}
		msg := proto.CouncilStart{Pane: p.ID, Question: a.Question, Rounds: a.Rounds, Programs: u.seatPrograms()}
		if a.Parliament {
			msg.Mode, msg.Depth, msg.FollowUp = model.ModeParliament, a.Depth, a.FollowUp
		}
		for _, k := range a.Context {
			switch {
			case k == "chat":
				msg.Context.ChatSince = u.chatSince()
			case k == "diff":
				msg.Context.Diff = true
			case strings.HasPrefix(k, "file:"):
				msg.Context.Files = append(msg.Context.Files, strings.TrimPrefix(k, "file:"))
			}
		}
		if !u.send(msg) {
			u.sendFailed("Council: the pitwall daemon running is older than this window. It works once the daemon restarts.")
		}
	case panel.CouncilStop:
		u.send(proto.CouncilStop{WorkspaceID: ws.ID})
	case panel.CouncilSend:
		u.send(proto.CouncilSend{WorkspaceID: ws.ID})
	case panel.CouncilPeek:
		u.nav.peek = a.Pane
	case panel.CouncilSettings:
		u.openSettings()
		u.settings.ShowCategory("Council")
	}
}

// chatSince is when the shown chat began, as the panel's feed has it;
// zero when it has none.
func (u *ui) chatSince() time.Time {
	u.panel.mu.Lock()
	defer u.panel.mu.Unlock()
	if f := u.panel.feed; f != nil && len(f.Turns) > 0 {
		return f.Turns[0].Start
	}
	return time.Time{}
}

// seatPrograms are the seats' commands on this window's PATH, absolute,
// by command name; none on a Host, whose daemon looks them up.
func (u *ui) seatPrograms() map[string]string {
	if curHost() != "" {
		return nil
	}
	out := map[string]string{}
	for _, name := range u.cfg.Council.Seats {
		ps, ok := u.cfg.FindPreset(name)
		if !ok || out[ps.Agent] != "" {
			continue
		}
		if found, err := exec.LookPath(ps.Agent); err == nil {
			// why: the daemon runs it with its own PATH, as pitwall new does.
			out[ps.Agent], _ = filepath.Abs(found)
		}
	}
	return out
}

// councilNotice is the chat's one line about tab ws's council: while it
// sits, and once its verdict is in; "" for none.
func councilNotice(c *model.Council, agent string, live map[string]string, calls map[string]flow.Call, now time.Time) string {
	txt, _ := panel.CouncilNotice(c, agent, live, calls, now)
	return txt
}

type councilBarKey struct {
	ws      string
	started time.Time
}

// councilLine draws the chat's one council notice over the composer, in
// the purple of the Council chip; a click opens the Council tab. Once the
// verdict is in, an × at the right end dismisses the bar for that council.
func (u *ui) councilLine(gtx gl.Context, st *model.State, ws *model.Workspace) gl.Dimensions {
	if ws.Council == nil {
		return gl.Dimensions{}
	}
	var agentName string
	if p := sidebar.Reviewed(st, *ws); p != nil {
		agentName = sidebar.AgentName(p.Provider)
	}
	var live map[string]string
	var calls map[string]flow.Call
	if ws.Council.Sitting() {
		live = u.councilLive(ws.Council)
		calls = u.councilCalls(st, ws.Council)
	}
	txt, sitting := panel.CouncilNotice(ws.Council, agentName, live, calls, gtx.Now)
	if txt == "" {
		return gl.Dimensions{}
	}
	dismissable := !sitting && ws.Council.Verdict != nil
	key := councilBarKey{ws: ws.ID, started: ws.Council.Started}
	if dismissable && u.panel.councilDismissed[key] {
		return gl.Dimensions{}
	}
	th, btn, xBtn := u.th, &u.panel.councilLine, &u.panel.councilDismiss
	if dismissable {
		for xBtn.Clicked(gtx) {
			if u.panel.councilDismissed == nil {
				u.panel.councilDismissed = map[councilBarKey]bool{}
			}
			u.panel.councilDismissed[key] = true
			return gl.Dimensions{}
		}
	}
	for btn.Clicked(gtx) {
		u.openCouncil(st, ws.ID)
	}
	bg, fg := th.Chip(th.Purple, th.Bg)
	if sitting {
		if anim.Reduced() {
			gtx.Execute(op.InvalidateCmd{At: gtx.Now.Truncate(time.Second).Add(time.Second)})
		} else {
			gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(time.Second / 30)})
		}
	}
	return gl.Inset{Left: 16, Right: 16, Bottom: 8}.Layout(gtx, func(gtx gl.Context) gl.Dimensions {
		w, h := gtx.Constraints.Max.X, gtx.Dp(36)
		paint.FillShape(gtx.Ops, bg, clip.UniformRRect(image.Rect(0, 0, w, h), gtx.Dp(theme.RadiusPopover)).Op(gtx.Ops))
		is, px := gtx.Dp(14), gtx.Dp(12)
		xPad := gtx.Dp(6)
		xBox := gtx.Dp(24)
		mainW := w
		if dismissable {
			mainW = max(0, w-xBox-xPad)
		}

		// Main clickable area: icon, status text, and "Council tab".
		mg := gtx
		mg.Constraints = gl.Exact(image.Pt(mainW, h))
		kit.Clickable(mg, btn, func(gtx gl.Context) gl.Dimensions {
			o := op.Offset(image.Pt(px, (h-is)/2)).Push(gtx.Ops)
			if sitting {
				sec := float64(gtx.Now.UnixMilli()%3_600_000) / 1000
				if anim.Reduced() {
					sec = 0
				}
				panel.Spinner(gtx, is, bg, fg, sec)
			} else {
				sidebar.Icon(gtx, "check", is, th.Readable(th.Green, bg))
			}
			o.Pop()
			m := op.Record(gtx.Ops)
			rd := label(gtx, th, th.UIFont, th.Sp(theme.Small), th.Muted, "Council tab")
			right := m.Stop()
			rightPad := px
			if dismissable {
				rightPad = gtx.Dp(6)
			}
			o = op.Offset(image.Pt(max(0, mainW-rightPad-rd.Size.X), (h-rd.Size.Y)/2)).Push(gtx.Ops)
			right.Add(gtx.Ops)
			o.Pop()
			g := gtx
			g.Constraints = gl.Constraints{Max: image.Pt(max(0, mainW-px-is-gtx.Dp(10)-rd.Size.X-rightPad-gtx.Dp(12)), h)}
			m = op.Record(gtx.Ops)
			td := label(g, th, th.UIFont, th.Sp(theme.Small), th.Fg, txt)
			call := m.Stop()
			o = op.Offset(image.Pt(px+is+gtx.Dp(10), (h-td.Size.Y)/2)).Push(gtx.Ops)
			call.Add(gtx.Ops)
			o.Pop()
			return gl.Dimensions{Size: image.Pt(mainW, h)}
		})

		if dismissable {
			xOff := image.Pt(w-xPad-xBox, (h-xBox)/2)
			xo := op.Offset(xOff).Push(gtx.Ops)
			xg := gtx
			xg.Constraints = gl.Exact(image.Pt(xBox, xBox))
			kit.Clickable(xg, xBtn, func(gtx gl.Context) gl.Dimensions {
				col := th.Muted
				if xBtn.Hovered() {
					col = th.Fg
				}
				xis := gtx.Dp(13)
				io := op.Offset(image.Pt((xBox-xis)/2, (xBox-xis)/2)).Push(gtx.Ops)
				sidebar.Icon(gtx, "x", xis, col)
				io.Pop()
				return gl.Dimensions{Size: image.Pt(xBox, xBox)}
			})
			if xBtn.Hovered() {
				if u.panel.councilDismissTip.IsZero() {
					u.panel.councilDismissTip = gtx.Now
				}
				if gtx.Now.Sub(u.panel.councilDismissTip) >= tipDelay {
					call, sz := textCall(gtx, th, th.UIFont, th.Sp(theme.Small), th.Fg, "Dismiss")
					tp := image.Pt(gtx.Dp(theme.SpaceS), gtx.Dp(theme.SpaceXS))
					box := sz.Add(tp.Mul(2))
					at := image.Pt(xBox-box.X, -box.Y-gtx.Dp(theme.SpaceXS))
					m := op.Record(gtx.Ops)
					to := op.Offset(at).Push(gtx.Ops)
					kit.Surface(gtx, image.Rectangle{Max: box}, gtx.Dp(theme.RadiusControl), kit.Floating, th.BorderStrong, th.SurfaceElevated)
					tpo := op.Offset(tp).Push(gtx.Ops)
					call.Add(gtx.Ops)
					tpo.Pop()
					to.Pop()
					op.Defer(gtx.Ops, m.Stop())
				} else {
					gtx.Execute(op.InvalidateCmd{At: u.panel.councilDismissTip.Add(tipDelay)})
				}
			} else {
				u.panel.councilDismissTip = time.Time{}
			}
			xo.Pop()
		} else {
			u.panel.councilDismissTip = time.Time{}
		}
		return gl.Dimensions{Size: image.Pt(w, h)}
	})
}
