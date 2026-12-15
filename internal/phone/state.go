package phone

import (
	"cmp"
	"net/url"
	"slices"
	"strings"
	"time"

	pwlayout "github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/remote"
)

// State is the model.State the sidebar draws for tabs, the list the
// stream sends in the sidebar's order: a session for each session name, a
// group for each group name in it, and each tab with its one pane and
// that pane's activity. Session and group ids come from their names, so
// a group stays open across lists.
//
// why: the list already holds what a row shows, redacted as the page
// redacts it, so the app needs no endpoint of its own.
func State(tabs []remote.Tab) model.State { return stateOf("", tabs) }

func sessionID(name string) string { return "s:" + name }

// stateOf is State with machine's id in every tab, pane and group id, as
// NS makes them, so two machines' tabs and panes of one id stay two, and
// so do their groups of one name. A session's id is its name alone: two
// machines' sessions of one name are one session, as a shared session is
// in the window's sidebar.
func stateOf(machine string, tabs []remote.Tab) model.State {
	var st model.State
	for _, t := range tabs {
		for _, item := range TabItems(t) {
			item.WorkspaceID = NS(machine, t.ID)
			if item.PaneID != "" {
				item.PaneID = NS(machine, item.PaneID)
			}
			st.Inbox.Items = append(st.Inbox.Items, item)
		}
		t.ID, t.Pane = NS(machine, t.ID), NS(machine, t.Pane)
		sid := sessionID(t.Session)
		s := st.Session(sid)
		if s == nil {
			st.Sessions = append(st.Sessions, model.Session{ID: sid, Name: t.Session})
			s = &st.Sessions[len(st.Sessions)-1]
		}
		top := t.ID
		gid := ""
		if t.Group != "" {
			gid = "s:" + NS(machine, "") + t.Session + "/g:" + t.Group
			top = gid
			if !slices.ContainsFunc(st.Projects, func(p model.Project) bool { return p.ID == gid }) {
				st.Projects = append(st.Projects, model.Project{ID: gid, SessionID: sid, Name: t.Group, Kind: model.ProjectGroup})
			}
		}
		if !slices.Contains(s.Order, top) {
			s.Order = append(s.Order, top)
		}
		var at time.Time
		if t.At != 0 {
			at = time.Unix(0, t.At)
		}
		prov := model.Provider(t.Agent)
		w := model.Workspace{
			ID: t.ID, SessionID: sid, ProjectID: gid, Name: t.Tab, Label: t.Tab, Branch: t.Branch, UpdatedAt: at,
			Tabs: []model.Tab{{Layout: &pwlayout.Node{Pane: t.Pane}}},
		}
		if t.Parent != "" {
			w.Parent = NS(machine, t.Parent)
		}
		if t.Chat {
			// why: the sidebar then offers no Allow or Deny, which answer a terminal's
			// prompt; a chat's approvals carry a request id, which its chat answers.
			w.Chat = t.Pane
		}
		if t.Role != "" || t.Face != nil {
			role := t.Role
			if t.Face != nil {
				role = cmp.Or(role, t.Face.Name)
				fc := *t.Face
				w.Lane.Face = &fc
				if st.Faces == nil {
					st.Faces = map[string]model.AgentFace{}
				}
				if role != "" {
					st.Faces[role] = fc
				}
			}
			w.Lane.Agent = role
		}
		pane := model.Pane{ID: t.Pane, WorkspaceID: t.ID, Provider: prov, Exited: t.Exited, ExitCode: t.ExitCode, ExitUnknown: t.ExitUnknown}
		if t.Icon != "" {
			// why: the sidebar finds a row's repo by its folder, which the list never sends.
			pane.Cwd = IconDir(machine, t.Icon, t.Repo)
			w.RepoRoot = pane.Cwd
		}
		st.Workspaces = append(st.Workspaces, w)
		st.Panes = append(st.Panes, pane)
		// why: the sidebar has no pill for "exited"; the desktop's draws an exited pane with none.
		if t.State != "" && !t.Exited {
			st.Activities = append(st.Activities, model.Activity{PaneID: t.Pane, WorkspaceID: t.ID, Provider: prov,
				State: model.AgentState(t.State), Detail: t.Detail, UpdatedAt: at})
		}
	}
	return st
}

// IconDir is the folder State gives a tab in a repo, in place of its real
// one: machine, the icon's hash (remote.NoIcon for none) and the repo's
// name, which the sidebar's letter tile takes as the folder's base name.
// No real folder starts "icon:/".
func IconDir(machine, hash, repo string) string {
	return "icon:/" + url.PathEscape(machine) + "/" + hash + "/" + url.PathEscape(repo)
}

// ParseIconDir is IconDir's machine and hash; ok is false for another folder.
func ParseIconDir(dir string) (machine, hash string, ok bool) {
	rest, ok := strings.CutPrefix(dir, "icon:/")
	parts := strings.Split(rest, "/")
	if !ok || len(parts) != 3 || parts[1] == "" {
		return "", "", false
	}
	machine, err := url.PathUnescape(parts[0])
	return machine, parts[1], err == nil
}

// NS is id as the fleet's State names it: with machine's id in front, or
// as it is for "".
func NS(machine, id string) string {
	if machine == "" {
		return id
	}
	return machine + "/" + id
}

// TabItems combines requests read from the live screen with the daemon's
// inbox. An older daemon sends only the tab state.
func TabItems(t remote.Tab) []model.InboxItem {
	items := t.Inbox
	if t.Exited {
		return slices.DeleteFunc(slices.Clone(items), func(it model.InboxItem) bool {
			return it.Kind.ForYou() && (it.PaneID == "" || it.PaneID == t.Pane)
		})
	}
	it := model.InboxItem{WorkspaceID: t.ID, PaneID: t.Pane, At: t.At, Tab: t.Tab}
	switch {
	case t.Question != nil:
		it.Kind, it.Text = model.InboxQuestion, t.Question.Prompt
	case t.State == string(model.StatePendingApproval):
		it.Kind = model.InboxApproval
	case t.State == string(model.StateAwaitingInput):
		it.Kind = model.InboxQuestion
	case t.State == string(model.StatePlanReady):
		it.Kind, it.Text = model.InboxPlan, "has a plan to approve"
	case len(t.Requests) > 0:
		switch t.Requests[0].Kind {
		case "approval":
			it.Kind = model.InboxApproval
		case "plan":
			it.Kind = model.InboxPlan
		default:
			it.Kind = model.InboxQuestion
		}
		it.Text = t.Requests[0].Detail
	case t.State == string(model.StateError):
		it.Kind = model.InboxBlocked
	default:
		return items
	}
	if slices.ContainsFunc(items, func(existing model.InboxItem) bool {
		return existing.Kind == it.Kind && (existing.PaneID == t.Pane || existing.PaneID == "")
	}) {
		return items
	}
	if it.Text == "" {
		it.Text = t.Detail
	}
	it.Text, _, _ = strings.Cut(strings.TrimSpace(it.Text), "\n")
	if !it.Kind.ForYou() {
		return append(slices.Clone(items), it)
	}
	return append([]model.InboxItem{it}, items...)
}

// NeedsYou counts tabs in a phone session that have at least one request.
func NeedsYou(st *model.State, session string) int {
	waiting := make(map[string]bool)
	if len(st.Inbox.Items) == 0 {
		for _, activity := range st.Activities {
			if model.AwaitingAnswer(activity.State) {
				waiting[activity.WorkspaceID] = true
			}
		}
	}
	for _, item := range st.Inbox.Items {
		if item.Kind.ForYou() {
			waiting[item.WorkspaceID] = true
		}
	}
	n := 0
	for _, w := range st.Workspaces {
		if w.SessionID == session && waiting[w.ID] {
			n++
		}
	}
	return n
}
