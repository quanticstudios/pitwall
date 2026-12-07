package app

import (
	gl "gioui.org/layout"
	"gioui.org/op"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
)

// toggleBoard opens the board in place of the panes, or closes it.
func (u *ui) toggleBoard() {
	if u.boardOn {
		u.boardOn = false
		return
	}
	u.settings.Hide()
	u.review.hide()
	u.reader.Close()
	u.mon.on = false
	u.nav.peek = ""
	u.boardOn, u.boardWS = true, u.nav.workspace
	u.sidebar.BoardFocus()
}

// layoutBoard draws the board, or the panes again once another tab is
// shown (from the keyboard, say).
func (u *ui) layoutBoard(gtx gl.Context, st *model.State) {
	if u.nav.workspace != u.boardWS {
		u.boardOn = false
		u.layoutUnderlying(gtx, st)
		return
	}
	o := sidebar.BoardOptions{Hosts: u.boardHosts(st), GuardDeny: u.cfg.GuardDeny, AllowKey: u.chordName("allow_prompt"), DenyKey: u.chordName("deny_prompt")}
	for _, ev := range u.sidebar.Board(gtx, u.th, st, o) {
		u.sidebarPointer(st, ev)
	}
	if !u.boardOn {
		gtx.Execute(op.InvalidateCmd{})
	}
}

// boardShown reports whether the pane area shows the board.
func (u *ui) boardShown() bool {
	return u.boardOn && u.nav.workspace == u.boardWS && !u.settings.Shown() && !u.reader.On() && !u.review.on
}

// boardHosts is each session's machine by session id, and each tab's of
// a shared session by tab id, for a window that shows more than one; nil
// otherwise.
func (u *ui) boardHosts(st *model.State) map[string]string {
	h, ok := u.b.(Hoster)
	if !ok {
		return nil
	}
	out := map[string]string{}
	for _, hi := range h.Hosts() {
		for _, s := range hi.Sessions {
			if hi.Name != "" {
				out[s] = hi.Name
			}
		}
	}
	for _, w := range st.Workspaces {
		if host := h.HostOf(w.ID); host != "" && out[w.SessionID] == "" {
			out[w.ID] = host // a shared session's tab on another host
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// chordName is action's first key as the settings write it, "" when it
// has none.
func (u *ui) chordName(action string) string {
	if cs := u.nav.bind().Global[action]; len(cs) > 0 {
		return cs[0].String()
	}
	return ""
}
