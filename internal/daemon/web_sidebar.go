package daemon

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"time"

	"github.com/quanticstudios/pitwall/internal/logs"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/web"
)

var _ web.Sidebar = chatHub{}

func (h chatHub) SidebarState() web.SidebarState {
	d := h.d
	d.mu.Lock()
	defer d.mu.Unlock()

	out := web.SidebarState{
		Chats:   slices.Clone(d.st.Chats),
		Entries: make(map[string]web.SidebarEntry, len(d.st.Chats)),
	}
	out.Notice = sidebarNotice(d.st.Notice)
	if len(out.Chats) == 0 {
		return out
	}
	activities := make(map[string]model.Activity, len(out.Chats))
	for _, a := range d.st.TabShared(d.attended()) {
		activities[a.PaneID] = a
	}
	order := map[string]int{}
	groupOrder := map[string]int{}
	groupSize := map[string]int{}
	for _, session := range d.st.Sessions {
		for i, w := range d.st.Ordered(session.ID) {
			order[w.ID] = i
			if w.ProjectID != "" {
				groupSize[w.ProjectID]++
				groupOrder[w.ID] = groupSize[w.ProjectID]
			}
		}
	}
	workspaces := make(map[string]*model.Workspace, len(d.st.Workspaces))
	for i := range d.st.Workspaces {
		w := &d.st.Workspaces[i]
		workspaces[w.ID] = w
	}
	for _, ch := range out.Chats {
		w := workspaces[ch.WorkspaceID]
		if w == nil || w.Monitor {
			continue
		}
		a := activities[ch.ID]
		entry := web.SidebarEntry{
			SettledAt: w.Settled, SnoozedUntil: w.SnoozedUntil, AutoSettleOptOut: w.AutoSettleOptOut,
			LastVisitedAt: w.FocusedAt, Unread: a.Unseen, ReadActivityKey: readActivityKey(a),
			SidebarSessionID: w.SessionID, TabPinned: w.Pinned, OrderKey: order[w.ID],
			Branch: w.Branch, Path: d.st.LivePath(*w), Servers: []web.DevServer{},
		}
		if group := d.project(w.ProjectID); group != nil {
			entry.GroupID, entry.GroupName = group.ID, group.Name
			entry.GroupOrder = groupOrder[w.ID]
		}
		if stats, ok := d.st.Stats[w.ID]; ok {
			entry.Stats = &web.BranchStats{
				Additions: stats.Additions, Deletions: stats.Deletions,
				Ahead: stats.Ahead, Behind: stats.Behind, MergeStatus: stats.MergeStatus,
			}
		}
		proxyURL, proxyPort := d.sidebarDevURL(*w)
		for _, server := range d.st.Servers[w.ID] {
			e := web.DevServer{Name: server.Name, Ports: slices.Clone(server.Ports), Agent: server.Agent}
			if slices.Contains(server.Ports, proxyPort) {
				e.URL = proxyURL
			}
			entry.Servers = append(entry.Servers, e)
		}
		out.Entries[ch.ID] = entry
		if a.PaneID != "" && !w.Detached && model.ForUser(*w, a) {
			a.Detail = logs.Redact(a.Detail)
			out.Activities = append(out.Activities, a)
		}
	}
	return out
}

// sidebarDevURL returns the named loopback proxy URL and its current
// target port, if the name resolves unambiguously to this tab.
func (d *Daemon) sidebarDevURL(w model.Workspace) (string, int) {
	u := w.DevURL(d.st.DevProxyPort)
	if u != "" && len(d.st.Listening[w.ID]) > 0 {
		target, matches, _ := d.matchDevTargetLocked(w.DevHost())
		if matches == 1 && target.host == "" {
			return u, target.port
		}
	}
	return "", 0
}

func (h chatHub) SidebarLoad() *web.MachineLoad {
	h.d.mu.Lock()
	defer h.d.mu.Unlock()
	load := h.d.st.Load
	if !load.HasData() {
		return nil
	}
	return &web.MachineLoad{CPU: load.CPU, Mem: load.Mem, DiskFree: load.DiskFree, CPUPegged: load.CPUPegged, Seq: load.Seq}
}

func (h chatHub) ChangeSidebar(command string, req web.SidebarRequest, allProviders bool) error {
	d := h.d
	d.mu.Lock()
	defer d.mu.Unlock()
	switch command {
	case "dismissNotice":
		if n := sidebarNotice(d.st.Notice); n != nil && n.Key == req.NoticeKey {
			d.st.Notice = ""
			d.changed()
		}
		return nil
	case "moveGroup":
		if d.project(req.GroupID) == nil {
			return chatError{"not-found", "no group " + req.GroupID}
		}
		if err := d.moveGroupLocked(proto.MoveGroup{GroupID: req.GroupID, Before: req.Before}); err != nil {
			return invalid("%v", err)
		}
		return nil
	}

	i := slices.IndexFunc(d.st.Chats, func(ch model.Chat) bool { return ch.ID == req.SessionID })
	if i < 0 {
		return chatError{"not-found", "no live chat " + req.SessionID}
	}
	ch := d.st.Chats[i]
	if !allProviders && ch.Provider != model.ProviderClaude && ch.Provider != model.ProviderCodex {
		return chatError{"unsupported", "this chat requires allProviders in hello.capabilities"}
	}
	w := d.workspace(ch.WorkspaceID)
	if w == nil || w.Monitor {
		return chatError{"not-found", "chat has no sidebar tab"}
	}
	switch command {
	case "setInbox":
		d.updateTabInbox(w, req.Settled, req.SnoozedUntil, req.AutoSettleOptOut, time.Now())
	case "moveSession":
		if err := d.moveSessionLocked(proto.MoveSession{WorkspaceID: w.ID, GroupID: req.GroupID, Before: req.Before}); err != nil {
			return invalid("%v", err)
		}
	case "markRead":
		for _, a := range d.st.TabShared(d.attended()) {
			if a.PaneID == ch.ID && readActivityKey(a) == req.ReadActivityKey && req.ReadActivityKey != "" {
				if a.Unseen {
					d.seePaneLocked(ch.ID)
				}
				return nil
			}
		}
		return chatError{"conflict", "chat activity changed before it was marked read"}
	default:
		return chatError{"unsupported", "unknown sidebar command"}
	}
	return nil
}

func sidebarNotice(notice string) *web.SidebarNotice {
	if notice == "" {
		return nil
	}
	return &web.SidebarNotice{Key: sidebarKey(notice), Message: logs.Redact(notice)}
}

func readActivityKey(a model.Activity) string {
	if a.UpdatedAt.IsZero() || !model.NeedsYou(a.State) {
		return ""
	}
	return sidebarKey(a.PaneID + "\x00" + string(a.State) + "\x00" + a.UpdatedAt.UTC().Format(time.RFC3339Nano))
}

func sidebarKey(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}
