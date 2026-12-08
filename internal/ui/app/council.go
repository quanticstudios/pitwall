package app

import (
	"fmt"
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
	"github.com/quanticstudios/pitwall/internal/gitstat"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/session"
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
	u.nav.panelOpen = true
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
	if p := sidebar.Reviewed(st, *ws); p != nil {
		cv.Agent = sidebar.AgentName(p.Provider)
	}
	if in.Feed != nil && len(in.Feed.Turns) > 0 {
		last := in.Feed.Turns[len(in.Feed.Turns)-1]
		reply := last.Reply // its first 600 runes; a chat has the whole reply, whose question is often last
		if p := sidebar.Reviewed(st, *ws); p != nil {
			if ch, ok := u.b.(Chatter); ok {
				if snap, ok := ch.Chat(p.ID); ok {
					if r := lastAssistantText(snap); r != "" {
						reply = r
					}
				}
			}
		}
		cv.Question, cv.From = lastQuestion(reply), cv.Agent+"'s last reply"
		cv.Context = append(cv.Context, panel.CouncilChip{Key: "chat", Label: "This chat since " + in.Feed.Turns[0].Start.Local().Format("15:04")})
	}
	if s, ok := st.Stats[ws.ID]; ok {
		cv.Context = append(cv.Context, panel.CouncilChip{Key: "diff", Label: "Branch diff", Add: s.Additions, Del: s.Deletions})
	}
	if in.Feed != nil && len(in.Feed.Turns) > 0 {
		for _, f := range editedFiles(in.Feed.Turns[len(in.Feed.Turns)-1], in.Files) {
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
		in.CouncilLive = map[string]string{}
		for _, s := range c.Seats {
			if s.State != model.SeatWriting || s.Pane == "" {
				continue
			}
			// Only the reply's rows: a seat's spinner, tools and status line are no words of its answer.
			if g, _, ok := u.b.Frame(s.Pane); ok {
				rows := agent.LiveScreen(s.Provider, g).Rows
				in.CouncilLive[s.Name] = strings.Join(rows[max(0, len(rows)-6):], " ")
			}
		}
	}
}

// seatUsage is provider's weekly usage percent, -1 when no window is
// known, and its highest window's, which sit_out_at compares.
// shortcut: reads the agent's main limits only, as the meter's label says
// "weekly"; a model-group limit (Codex spark, Antigravity) shows its
// agent's main one. Upgrade with fleet's checkUsage if that misleads.
func seatUsage(limits []flow.Limit, provider model.Provider, now time.Time) (weekly int, peak float64) {
	weekly = -1
	for _, l := range limits {
		if l.Provider != provider || l.Name != "" || l.ID != "" || l.Profile != "" {
			continue
		}
		for _, w := range l.Windows {
			// A window past its reset has no reading of the new one.
			if w.Used < 0 || !w.Resets.IsZero() && !now.Before(w.Resets) {
				continue
			}
			peak = max(peak, w.Used)
			if w.Minutes >= 7*24*60 || weekly < 0 && w.Minutes == 0 {
				weekly = max(weekly, int(w.Used+0.5))
			}
		}
	}
	return weekly, peak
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

// editedFiles are the changed files turn t edited, as paths from the
// repo root, at most three, newest first. A call names only a base name,
// so one that matches no changed file, or several, is left out.
func editedFiles(t flow.Turn, changed []gitstat.FileStat) []string {
	var out []string
	for i := len(t.Calls) - 1; i >= 0 && len(out) < 3; i-- {
		c := t.Calls[i]
		switch c.Tool {
		case "Edit", "Write", "MultiEdit", "apply_patch", "edit", "write":
		default:
			continue
		}
		name, match := strings.TrimSpace(c.Arg), ""
		for _, f := range changed {
			if path.Base(f.Path) == name {
				if match != "" {
					match = ""
					break
				}
				match = f.Path
			}
		}
		if match != "" && !slices.Contains(out, match) {
			out = append(out, match)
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
func councilNotice(c *model.Council) string {
	switch {
	case c == nil:
		return ""
	case c.Sitting() && c.Phase == model.CouncilChairing:
		return fmt.Sprintf("The council is sitting: %s is writing the verdict.", c.Chair)
	case c.Sitting():
		var done, writing []string
		for _, s := range c.Seats {
			switch s.State {
			case model.SeatDone:
				done = append(done, s.Name)
			case model.SeatWriting:
				writing = append(writing, s.Name)
			}
		}
		line := fmt.Sprintf("The council is sitting, round %d of %d", c.Round(), c.Rounds)
		if len(done) > 0 {
			line += ": " + joinAnd(done) + " answered"
			if len(writing) > 0 {
				line += ", " + joinAnd(writing) + " writing"
			}
		}
		return line + "."
	case c.Verdict != nil:
		if c.SentAt.IsZero() {
			return "The council's verdict is ready to send."
		}
		return "The council's verdict is ready and went to the agent."
	}
	return ""
}

// joinAnd is "a", "a and b", "a, b and c".
func joinAnd(s []string) string {
	if len(s) < 2 {
		return strings.Join(s, "")
	}
	return strings.Join(s[:len(s)-1], ", ") + " and " + s[len(s)-1]
}

// councilLine draws the chat's one council notice over the composer, in
// the purple of the Council chip; a click opens the Council tab.
func (u *ui) councilLine(gtx gl.Context, st *model.State, ws *model.Workspace) gl.Dimensions {
	txt := councilNotice(ws.Council)
	if txt == "" {
		return gl.Dimensions{}
	}
	th, btn := u.th, &u.panel.councilLine
	for btn.Clicked(gtx) {
		u.openCouncil(st, ws.ID)
	}
	icon := "check"
	if ws.Council.Sitting() {
		icon = "loader"
	}
	bg, fg := th.Chip(th.Purple, th.Bg)
	return gl.Inset{Left: 16, Right: 16, Bottom: 8}.Layout(gtx, func(gtx gl.Context) gl.Dimensions {
		return kit.Clickable(gtx, btn, func(gtx gl.Context) gl.Dimensions {
			w, h := gtx.Constraints.Max.X, gtx.Dp(36)
			paint.FillShape(gtx.Ops, bg, clip.UniformRRect(image.Rect(0, 0, w, h), gtx.Dp(theme.RadiusPopover)).Op(gtx.Ops))
			is, px := gtx.Dp(14), gtx.Dp(12)
			o := op.Offset(image.Pt(px, (h-is)/2)).Push(gtx.Ops)
			sidebar.Icon(gtx, icon, is, fg)
			o.Pop()
			m := op.Record(gtx.Ops)
			rd := label(gtx, th, th.UIFont, th.Sp(theme.Small), th.Muted, "Council tab")
			right := m.Stop()
			o = op.Offset(image.Pt(w-px-rd.Size.X, (h-rd.Size.Y)/2)).Push(gtx.Ops)
			right.Add(gtx.Ops)
			o.Pop()
			g := gtx
			g.Constraints = gl.Constraints{Max: image.Pt(max(0, w-2*px-is-gtx.Dp(10)-rd.Size.X-gtx.Dp(12)), h)}
			m = op.Record(gtx.Ops)
			td := label(g, th, th.UIFont, th.Sp(theme.Small), th.Fg, txt)
			call := m.Stop()
			o = op.Offset(image.Pt(px+is+gtx.Dp(10), (h-td.Size.Y)/2)).Push(gtx.Ops)
			call.Add(gtx.Ops)
			o.Pop()
			return gl.Dimensions{Size: image.Pt(w, h)}
		})
	})
}
