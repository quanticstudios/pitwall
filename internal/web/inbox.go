package web

import (
	"cmp"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
)

const sidebarCapability = "sidebarState"

// refsCapability, with sidebarState, asks for refsChanged pushes.
const refsCapability = "refsChanged"

var sidebarCommands = []string{"setInbox", "moveSession", "moveGroup", "markRead", "listSettled", "dismissNotice", "machineLoad"}

// Sidebar is the optional live chat sidebar and host telemetry interface.
type Sidebar interface {
	SidebarState() SidebarState
	SidebarLoad() *MachineLoad
	ChangeSidebar(command string, req SidebarRequest, allProviders bool) error
}

type SidebarState struct {
	Chats      []model.Chat
	Entries    map[string]SidebarEntry // by chat ID
	Activities []model.Activity        // eligible managed chat notifications
	Notice     *SidebarNotice
	Refs       map[string]uint64 // by chat ID: advances when a ref in the chat's repo changes
}

type SidebarEntry struct {
	SettledAt        time.Time    `json:"settledAt,omitzero"`
	SnoozedUntil     time.Time    `json:"snoozedUntil,omitzero"`
	AutoSettleOptOut bool         `json:"autoSettleOptOut"`
	LastVisitedAt    time.Time    `json:"lastVisitedAt,omitzero"`
	Unread           bool         `json:"unread"`
	ReadActivityKey  string       `json:"readActivityKey,omitempty"`
	SidebarSessionID string       `json:"sidebarSessionId"`
	TabPinned        bool         `json:"tabPinned"`
	OrderKey         int          `json:"orderKey"`
	GroupID          string       `json:"groupId,omitempty"`
	GroupName        string       `json:"groupName,omitempty"`
	GroupOrder       int          `json:"groupOrder,omitempty"`
	Branch           string       `json:"branch"`
	Path             string       `json:"path"`
	Stats            *BranchStats `json:"stats,omitempty"`
	Servers          []DevServer  `json:"servers"`
}

type BranchStats struct {
	Additions   int               `json:"additions"`
	Deletions   int               `json:"deletions"`
	Ahead       int               `json:"ahead"`
	Behind      int               `json:"behind"`
	MergeStatus model.MergeStatus `json:"mergeStatus"`
}

type DevServer struct {
	Name  string `json:"name"`
	Ports []int  `json:"ports"`
	Agent bool   `json:"agent"`
	URL   string `json:"url,omitempty"`
}

type MachineLoad struct {
	CPU       int    `json:"cpu"`
	Mem       int    `json:"mem"`
	DiskFree  int    `json:"diskFree"`
	CPUPegged bool   `json:"cpuPegged"`
	Seq       uint64 `json:"seq"`
}

type SidebarNotice struct {
	Key     string `json:"key"`
	Message string `json:"message"`
}

type SidebarRequest struct {
	SessionID        string     `json:"sessionId"`
	GroupID          string     `json:"groupId"`
	Before           string     `json:"before"`
	Settled          *bool      `json:"settled"`
	SnoozedUntil     *time.Time `json:"-"`
	AutoSettleOptOut *bool      `json:"autoSettleOptOut"`
	ReadActivityKey  string     `json:"readActivityKey"`
	NoticeKey        string     `json:"noticeKey"`
}

type sidebarFrame struct {
	SidebarRequest
	Archived     bool            `json:"archived"`
	SnoozedUntil json.RawMessage `json:"snoozedUntil"`
	Limit        *int            `json:"limit"`
	Cursor       string          `json:"cursor"`
}

// sidebarCommand handles opted-in commands and enriches the existing live
// listSessions reply. Older and archived list requests use chatCommand.
func (s *Server) sidebarCommand(c *conn, typ, id string, msg []byte) bool {
	sidebar, okSidebar := s.Chats.(Sidebar)
	if !okSidebar || !c.sidebar || (typ != "listSessions" && !slices.Contains(sidebarCommands, typ)) {
		return false
	}
	var f sidebarFrame
	if err := json.Unmarshal(msg, &f); err != nil {
		c.reply(result(id, "invalid", fmt.Sprintf("%s: %v", typ, err)))
		return true
	}
	switch typ {
	case "listSessions", "listSettled":
		if typ == "listSessions" && f.Archived {
			return false
		}
		s.sidebarList(c, sidebar, typ, id, f)
	case "machineLoad":
		load := sidebar.SidebarLoad()
		if load == nil {
			c.reply(result(id, "unsupported", "machine load is unavailable on this host"))
		} else {
			c.reply(ok(id, "", map[string]any{"load": load}))
		}
	default:
		if err := f.validate(typ); err != nil {
			c.reply(result(id, "invalid", err.Error()))
		} else if err := sidebar.ChangeSidebar(typ, f.SidebarRequest, c.allProviders); err != nil {
			c.reply(result(id, code(err), err.Error()))
		} else {
			c.reply(result(id, "", ""))
		}
	}
	return true
}

func (f *sidebarFrame) validate(typ string) error {
	switch typ {
	case "setInbox", "moveSession", "markRead":
		if f.SessionID == "" {
			return fmt.Errorf("%s needs a sessionId", typ)
		}
	}
	switch typ {
	case "moveGroup":
		if f.GroupID == "" {
			return fmt.Errorf("moveGroup needs a groupId")
		}
	case "markRead":
		if f.ReadActivityKey == "" {
			return fmt.Errorf("markRead needs a readActivityKey")
		}
	case "dismissNotice":
		if f.NoticeKey == "" {
			return fmt.Errorf("dismissNotice needs a noticeKey")
		}
	case "setInbox":
		if f.SnoozedUntil != nil {
			var until time.Time
			if err := json.Unmarshal(f.SnoozedUntil, &until); err != nil {
				return fmt.Errorf("snoozedUntil must be an RFC 3339 timestamp or null")
			}
			f.SidebarRequest.SnoozedUntil = &until
		}
		if f.Settled == nil && f.SidebarRequest.SnoozedUntil == nil && f.AutoSettleOptOut == nil {
			return fmt.Errorf("setInbox needs at least one inbox field")
		}
	}
	return nil
}

func (s *Server) sidebarList(c *conn, sidebar Sidebar, typ, id string, f sidebarFrame) {
	var cursor settledCursor
	limit := 50
	if typ == "listSettled" {
		if f.Limit != nil {
			limit = *f.Limit
		}
		if limit < 1 || limit > 200 {
			c.reply(result(id, "invalid", "listSettled limit must be from 1 to 200"))
			return
		}
		if f.Cursor != "" {
			if len(f.Cursor) > 512 {
				c.reply(result(id, "invalid", "bad settled cursor"))
				return
			}
			raw, err := base64.RawURLEncoding.DecodeString(f.Cursor)
			if err != nil || json.Unmarshal(raw, &cursor) != nil || cursor.At.IsZero() || cursor.ID == "" {
				c.reply(result(id, "invalid", "bad settled cursor"))
				return
			}
		}
	}

	state := sidebar.SidebarState()
	chats := s.sidebarChats(state.Chats, c.allProviders)
	data := map[string]any{}
	if typ == "listSettled" {
		chats = slices.DeleteFunc(chats, func(ch model.Chat) bool {
			key := settledCursor{state.Entries[ch.ID].SettledAt, ch.ID}
			return key.At.IsZero() || f.Cursor != "" && key.compare(cursor) <= 0
		})
		slices.SortFunc(chats, func(a, b model.Chat) int {
			return (settledCursor{state.Entries[a.ID].SettledAt, a.ID}).compare(settledCursor{state.Entries[b.ID].SettledAt, b.ID})
		})
		if len(chats) > limit {
			chats = chats[:limit]
			last := chats[limit-1]
			data["nextCursor"] = base64.RawURLEncoding.EncodeToString(mustJSON(settledCursor{state.Entries[last.ID].SettledAt, last.ID}))
		}
	}
	data["chats"] = s.sidebarEntries(chats, state.Entries, c.richChecks)
	c.reply(ok(id, "", data))
}

type settledCursor struct {
	At time.Time `json:"at"`
	ID string    `json:"id"`
}

func (c settledCursor) compare(other settledCursor) int {
	return cmp.Or(other.At.Compare(c.At), cmp.Compare(c.ID, other.ID))
}

func (s *Server) sidebarChats(chats []model.Chat, allProviders bool) []model.Chat {
	if !allProviders {
		if index, ok := s.Chats.(legacyChatIndex); ok {
			return index.LegacyList(false)
		}
	}
	return filterChats(chats, allProviders)
}

func (s *Server) sidebarEntries(chats []model.Chat, metadata map[string]SidebarEntry, rich bool) []listed {
	entries := s.entriesFor(chats, rich)
	for i := range entries {
		if e, ok := metadata[entries[i].ID]; ok {
			entries[i].SidebarEntry = &e
		}
	}
	return entries
}

// sidebarFeed holds the last notice and load sent, and the per-connection
// activity notification history. Only the writer uses it.
type sidebarFeed struct {
	refsOn        bool              // the client asked for refsChanged
	refs          map[string]uint64 // by visible chat ID, the Refs last seen
	notice        *SidebarNotice
	load          *MachineLoad
	notifications model.Notifications
	timer         *time.Timer
	tick          <-chan time.Time
}

func (f *sidebarFeed) frames(state SidebarState, load *MachineLoad, visible []model.Chat, full bool) [][]byte {
	var frames [][]byte
	if full || !sameValue(f.notice, state.Notice) {
		f.notice = state.Notice
		frames = append(frames, mustJSON(map[string]any{"type": "notice", "notice": f.notice}))
	}
	if full || !sameLoad(f.load, load) {
		f.load = load
		frames = append(frames, mustJSON(map[string]any{"type": "machineLoadChanged", "load": f.load}))
	}
	if full {
		f.notifications = model.Notifications{}
		f.refs = nil
	}
	ids := make(map[string]bool, len(visible))
	refs := make(map[string]uint64, len(visible))
	for _, ch := range visible {
		ids[ch.ID] = true
		refs[ch.ID] = state.Refs[ch.ID]
		// A chat new to this client has nothing to re-read yet.
		if last, seen := f.refs[ch.ID]; f.refsOn && seen && last != refs[ch.ID] {
			frames = append(frames, mustJSON(map[string]any{"type": "refsChanged", "sessionId": ch.ID, "workspaceId": ch.WorkspaceID}))
		}
	}
	f.refs = refs
	activities := slices.DeleteFunc(state.Activities, func(a model.Activity) bool { return !ids[a.PaneID] })
	var notifications []model.Activity
	f.notifications, notifications = model.DecideNotifications(f.notifications, activities, false, "", time.Now())
	for _, a := range notifications {
		frames = append(frames, mustJSON(map[string]any{
			"type": "notification", "sessionId": a.PaneID, "workspaceId": a.WorkspaceID,
			"state": a.State, "message": a.Detail, "urgent": model.Urgent(a),
			"readActivityKey": state.Entries[a.PaneID].ReadActivityKey,
		}))
	}
	f.schedule(f.notifications.Next())
	return frames
}

func (f *sidebarFeed) schedule(due time.Time) {
	if f.timer != nil {
		f.timer.Stop()
	}
	f.tick = nil
	if !due.IsZero() {
		if f.timer == nil {
			f.timer = time.NewTimer(time.Until(due))
		} else {
			f.timer.Reset(time.Until(due))
		}
		f.tick = f.timer.C
	}
}

func sameValue[T comparable](a, b *T) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// sameLoad ignores the sampler sequence, which advances even on an idle host.
func sameLoad(a, b *MachineLoad) bool {
	if a == nil || b == nil {
		return a == b
	}
	left, right := *a, *b
	left.Seq, right.Seq = 0, 0
	return left == right
}
