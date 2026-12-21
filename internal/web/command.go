package web

// Commands (docs/web-protocol.md, Commands). Each one is the socket's Chat*
// message, which the daemon runs as it runs the socket's, so both check
// and answer alike. A command whose socket message does not exist yet
// answers unsupported from serve.

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"time"

	"github.com/quanticstudios/pitwall/internal/gitstat"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	chat "github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/session/claude"
)

// commands are the ones chatCommand runs.
var commands = []string{"listSessions", "listProviders", "read", "start", "send", "interrupt", "updateQueue", "resolveApproval", "resolveInput", "set", "fork", "rewind", "archive", "unarchive", "rename", "pin", "listProjects", "listWorktrees", "import", "setJev", "checkpoints", "checkpointDiff", "rewindPreview", "permissionModes", "listFiles"}

var listFilesInFlight = make(chan struct{}, 4)

// frame is every command's keys; each reads its own.
type frame struct {
	FakeStartFailure   string              `json:"fakeStartFailure"`
	Action             string              `json:"action"`
	MessageID          string              `json:"messageId"`
	Index              int                 `json:"index"`
	SessionID          string              `json:"sessionId"`
	TurnID             string              `json:"turnId"`
	After              int64               `json:"after"`
	Archived           bool                `json:"archived"`
	Dir                string              `json:"dir"`
	Provider           model.Provider      `json:"provider"`
	Model              string              `json:"model"`
	Effort             string              `json:"effort"`
	PermissionMode     string              `json:"permissionMode"`
	ServiceTier        string              `json:"serviceTier"`
	FastMode           *bool               `json:"fastMode"`
	Thinking           *bool               `json:"thinking"`
	ContextWindow      string              `json:"contextWindow"`
	Ultracode          *bool               `json:"ultracode"`
	CyberAccessProgram *bool               `json:"cyberAccessProgram"`
	Worktree           string              `json:"worktree"`
	Base               string              `json:"base"`
	Branch             string              `json:"branch"`
	FetchBase          bool                `json:"fetchBase"`
	PR                 int                 `json:"pr"`
	Name               string              `json:"name"`
	Prompt             string              `json:"prompt"`
	Text               string              `json:"text"`
	How                string              `json:"how"`
	Compact            bool                `json:"compact"`
	RequestID          string              `json:"requestId"`
	Decision           string              `json:"decision"`
	OptionID           string              `json:"optionId"`
	Reason             string              `json:"reason"`
	Content            json.RawMessage     `json:"content"`
	Answers            map[string][]string `json:"answers"`
	Delete             bool                `json:"delete"`
	KeepFiles          bool                `json:"keepFiles"`
	Stash              bool                `json:"stash"`
	Root               string              `json:"root"`
	Query              string              `json:"query"`
	Limit              int                 `json:"limit"`
	Title              string              `json:"title"`
	Pinned             bool                `json:"pinned"`
	CreatedAt          time.Time           `json:"createdAt"`
	UpdatedAt          time.Time           `json:"updatedAt"`
	Snapshot           json.RawMessage     `json:"snapshot"`
	Attachments        []chat.Attachment   `json:"attachments"`
	Skill              *chat.Skill         `json:"skill"`
	Profile            string              `json:"profile"`
}

func (f frame) serviceTier() string {
	if f.ServiceTier != "" {
		return f.ServiceTier
	}
	if f.FastMode != nil {
		if *f.FastMode {
			return "fast"
		}
		return "standard"
	}
	return ""
}

func (f frame) traits() *chat.Traits {
	if f.Thinking == nil && f.ContextWindow == "" && f.Ultracode == nil && f.CyberAccessProgram == nil {
		return nil
	}
	return &chat.Traits{
		Thinking:           f.Thinking,
		ContextWindow:      f.ContextWindow,
		Ultracode:          f.Ultracode,
		CyberAccessProgram: f.CyberAccessProgram,
	}
}

// chatCommand runs a command of commands; false for any other.
func (s *Server) chatCommand(c *conn, typ, id string, msg []byte) bool {
	if !slices.Contains(commands, typ) {
		return false
	}
	var f frame
	if err := json.Unmarshal(msg, &f); err != nil {
		c.reply(result(id, "invalid", fmt.Sprintf("%s: %v", typ, err)))
		return true
	}
	switch typ {
	case "listSessions", "listProviders", "start", "listProjects", "listWorktrees", "setJev", "permissionModes":
	default:
		if f.SessionID == "" {
			c.reply(result(id, "invalid", typ+" needs a sessionId"))
			return true
		}
		if !c.allProviders && s.chatUsesNewProvider(f.SessionID) {
			c.reply(result(id, "unsupported", fmt.Sprintf("session %s requires \"allProviders\" in hello.capabilities", f.SessionID)))
			return true
		}
	}
	var m any
	switch typ {
	case "listSessions":
		chats := s.sessionList(f.Archived, c.allProviders)
		c.reply(ok(id, "", map[string]any{"chats": s.entriesFor(chats, c.richChecks)}))
		return true
	case "listProviders":
		replyProviders := func() {
			list, _ := s.Chats.Do(proto.ChatProviders{}).(proto.ChatProviderList)
			if !c.allProviders {
				list.Providers = slices.DeleteFunc(slices.Clone(list.Providers), func(p proto.ChatProvider) bool {
					return !IsLegacyProvider(p.ID)
				})
			}
			c.reply(ok(id, "", map[string]any{"providers": nonNil(list.Providers)}))
		}
		if c.lines {
			replyProviders()
		} else {
			go replyProviders()
		}
		return true
	case "import":
		c.reply(s.importChat(id, f, c.allProviders))
		return true
	case "setJev":
		c.reply(ok(id, "", nil)) // deprecated: stores nothing (docs/web-protocol.md, setJev)
		return true
	case "checkpoints", "checkpointDiff", "rewindPreview":
		c.reply(s.checkpoint(id, typ, f))
		return true
	case "read":
		if f.After < 0 {
			c.reply(result(id, "invalid", "after is 0 or more"))
			return true
		}
		d, err := s.Chats.Read(f.SessionID, f.After)
		if err != nil {
			c.reply(result(id, code(err), err.Error()))
			return true
		}
		if !c.allProviders && deltasHaveNewProvider(d.Snapshot, d.Deltas) {
			c.reply(result(id, "unsupported", fmt.Sprintf("session %s requires \"allProviders\" in hello.capabilities", f.SessionID)))
			return true
		}
		d = c.chatDeltas(d)
		data := map[string]any{"seq": d.Seq, "deltas": nonNil(rawJSON(d.Deltas))}
		if d.Snapshot != nil {
			data["snapshot"] = json.RawMessage(d.Snapshot)
		}
		c.reply(ok(id, "", data))
		return true
	case "listProjects":
		c.reply(s.listProjects(id, msg))
		return true
	case "permissionModes":
		c.reply(s.permissionModes(id, f))
		return true
	case "listFiles":
		dir, _, err := s.Chats.Tab(f.SessionID)
		if err != nil {
			c.reply(result(id, code(err), err.Error()))
			return true
		}
		limit := f.Limit
		if limit <= 0 {
			limit = 50
		}
		if limit > 500 {
			limit = 500
		}
		select {
		case listFilesInFlight <- struct{}{}:
		default:
			c.reply(result(id, "busy", "too many concurrent file listings"))
			return true
		}
		go func() {
			defer func() { <-listFilesInFlight }()
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			files, err := gitstat.ListFiles(ctx, dir, 50000)
			if err != nil {
				c.reply(result(id, "provider", err.Error()))
				return
			}
			ranked := gitstat.RankMentions(gitstat.WithFolders(files), f.Query, limit)
			c.reply(ok(id, "", map[string]any{"files": nonNil(ranked)}))
		}()
		return true
	case "listWorktrees":
		if f.Root == "" || !filepath.IsAbs(f.Root) {
			c.reply(result(id, "invalid", "listWorktrees needs a root, an absolute path"))
			return true
		}
		trees, err := gitstat.ListWorktrees(context.Background(), f.Root)
		if err != nil {
			c.reply(result(id, "invalid", fmt.Sprintf("%s: %v", f.Root, err)))
			return true
		}
		out := make([]map[string]string, len(trees))
		for i, t := range trees {
			out[i] = map[string]string{"path": t.Path, "branch": t.Branch, "head": t.Head}
		}
		c.reply(ok(id, "", map[string]any{"worktrees": out}))
		return true
	case "start", "send":
		if typ == "start" && (f.Dir == "" || f.Provider == "") {
			c.reply(result(id, "invalid", "start needs a dir and a provider"))
			return true
		}
		if typ == "start" && !c.allProviders && !IsLegacyProvider(f.Provider) {
			c.reply(result(id, "unsupported", fmt.Sprintf("provider %q requires \"allProviders\" in hello.capabilities", f.Provider)))
			return true
		}
		if f.Skill != nil && (f.Skill.Name == "" || f.Skill.ID == "") {
			c.reply(result(id, "invalid", "a skill needs a provider, an id and a name"))
			return true
		}
		if typ == "start" && f.Skill != nil && f.Skill.Provider != f.Provider {
			c.reply(result(id, "invalid", fmt.Sprintf("the skill runs with %s, not %s", f.Skill.Provider, f.Provider)))
			return true
		}
		if typ == "start" {
			m = proto.ChatNew{Dir: f.Dir, Provider: f.Provider, Model: f.Model, Effort: f.Effort, Mode: f.PermissionMode,
				ServiceTier: f.serviceTier(), Traits: f.traits(),
				FakeStartFailure: f.FakeStartFailure, Worktree: f.Worktree, Base: f.Base, Branch: f.Branch, FetchBase: f.FetchBase, PR: f.PR, Name: f.Name, Prompt: f.Prompt, Attachments: f.Attachments, Skill: f.Skill, Profile: f.Profile}
			break
		}
		send := proto.ChatSend{Chat: f.SessionID, Text: f.Text, Attachments: f.Attachments, Skill: f.Skill, How: f.How}
		if f.Compact {
			// Compaction may take longer than the WebSocket pong deadline.
			// Keep the reader free for pongs and interrupt/forceStop.
			go s.compactAndSend(c, id, send)
			return true
		}
		m = send
	case "updateQueue":
		if f.Action == "" {
			c.reply(result(id, "invalid", "updateQueue needs an action"))
			return true
		}
		m = proto.ChatQueue{Chat: f.SessionID, Action: f.Action, ID: f.MessageID, Text: f.Text, Index: f.Index, Attachments: f.Attachments, HasAttachments: f.Attachments != nil}
	case "interrupt":
		m = proto.ChatInterrupt{Chat: f.SessionID}
	case "resolveApproval":
		m = proto.ChatApprove{Chat: f.SessionID, Request: f.RequestID, Decision: f.Decision, Reason: f.Reason, Content: string(f.Content), Option: f.OptionID}
	case "resolveInput":
		m = proto.ChatAnswer{Chat: f.SessionID, Request: f.RequestID, Answers: f.Answers, Attachments: f.Attachments}
	case "set":
		if !c.allProviders && f.Provider != "" && !IsLegacyProvider(f.Provider) {
			c.reply(result(id, "unsupported", fmt.Sprintf("provider %q requires \"allProviders\" in hello.capabilities", f.Provider)))
			return true
		}
		m = proto.ChatSet{Chat: f.SessionID, Model: f.Model, Effort: f.Effort, Mode: f.PermissionMode, Provider: f.Provider, ServiceTier: f.serviceTier(), Traits: f.traits()}
	case "fork":
		m = proto.ChatFork{Chat: f.SessionID, Turn: f.TurnID, Worktree: f.Worktree}
	case "rewind":
		m = proto.ChatRewind{Chat: f.SessionID, Turn: f.TurnID, KeepFiles: f.KeepFiles, Stash: f.Stash}
	case "archive":
		m = proto.ChatArchive{Chat: f.SessionID, Delete: f.Delete}
	case "unarchive":
		m = proto.ChatUnarchive{Chat: f.SessionID}
	case "rename":
		m = proto.ChatRename{Chat: f.SessionID, Title: f.Title}
	case "pin":
		m = proto.ChatPin{Chat: f.SessionID, Pinned: f.Pinned}
	}
	s.replyChatCommand(c, typ, id, m)
	return true
}

func (s *Server) compactAndSend(c *conn, id string, send proto.ChatSend) {
	if sl, ok := s.Chats.(ChatSlashControls); ok {
		if _, _, err := sl.Compact(context.Background(), send.Chat, ""); err != nil {
			c.reply(result(id, code(err), err.Error()))
			return
		}
	} else if r, _ := s.Chats.Do(proto.ChatSend{Chat: send.Chat, Text: "/compact"}).(proto.ChatResult); r.Code != "" {
		c.reply(result(id, r.Code, r.Message))
		return
	}
	// Claude queues /compact as its own turn when the chat is busy.
	send.How = "queue"
	s.replyChatCommand(c, "send", id, send)
}

func (s *Server) replyChatCommand(c *conn, typ, id string, m any) {
	r, _ := s.Chats.Do(m).(proto.ChatResult)
	if r.Code != "" {
		frame := result(id, r.Code, r.Message)
		if typ == "start" && r.Chat != "" {
			frame["data"] = map[string]any{"sessionId": r.Chat}
		}
		c.reply(frame)
		return
	}
	var data map[string]any
	switch {
	case typ == "start" || typ == "fork" || typ == "unarchive":
		data = map[string]any{"sessionId": r.Chat}
		chats := s.Chats.List()
		if i := slices.IndexFunc(chats, func(ch model.Chat) bool { return ch.ID == r.Chat }); i >= 0 {
			data["workspaceId"] = chats[i].WorkspaceID
		}
	case r.Turn != "":
		data = map[string]any{"turnId": r.Turn}
	}
	c.reply(ok(id, r.Message, data))
}

// importChat stores f's snapshot as an archived chat (docs/web-protocol.md,
// import), so aide's history outlives its own store.
func (s *Server) importChat(id string, f frame, allProviders bool) map[string]any {
	var snap chat.Snapshot
	if f.Dir == "" || f.Provider == "" || len(f.Snapshot) == 0 {
		return result(id, "invalid", "import needs a dir, a provider and a snapshot")
	}
	if !allProviders && (!IsLegacyProvider(f.Provider) || snapshotHasNewProvider(f.Snapshot)) {
		return result(id, "unsupported", fmt.Sprintf("provider %q requires \"allProviders\" in hello.capabilities", f.Provider))
	}
	if err := json.Unmarshal(f.Snapshot, &snap); err != nil {
		return result(id, "invalid", fmt.Sprintf("import: snapshot: %v", err))
	}
	if snap.SessionID != f.SessionID {
		return result(id, "invalid", fmt.Sprintf("import: the snapshot is session %q, not %q", snap.SessionID, f.SessionID))
	}
	cfg := chat.Config{Format: 1, ID: f.SessionID, Provider: f.Provider, Workspace: snap.WorkspaceID, Cwd: f.Dir,
		Model: f.Model, Effort: f.Effort, Mode: f.PermissionMode, Created: f.CreatedAt, Title: f.Title, Pinned: f.Pinned, Updated: f.UpdatedAt}
	imported, err := s.Chats.Import(cfg, snap)
	if err != nil {
		return result(id, code(err), err.Error())
	}
	return ok(id, "", map[string]any{"imported": imported})
}

// permissionModes returns per-provider supported permission modes and any
// folder-level disables for dir or sessionId (PG-2).
func (s *Server) permissionModes(id string, f frame) map[string]any {
	dir := f.Dir
	if f.SessionID != "" {
		d, _, err := s.Chats.Tab(f.SessionID)
		if err != nil {
			return result(id, code(err), err.Error())
		}
		dir = d
	} else if dir != "" && !filepath.IsAbs(dir) {
		return result(id, "invalid", "permissionModes dir must be an absolute path")
	}
	all := map[string]map[string]any{
		string(model.ProviderClaude): {
			"supported": []string{"default", "acceptEdits", "auto", "plan", "bypassPermissions", "dontAsk"},
			"disabled":  claude.ModeLimits(claude.ConfigDir(nil, dir), dir),
		},
		string(model.ProviderCodex): {
			"supported": []string{"default", "readOnly", "acceptEdits", "auto", "plan", "bypassPermissions"},
			"disabled":  map[string]string{},
		},
	}
	if f.Provider != "" {
		info, ok := all[string(f.Provider)]
		if !ok {
			return result(id, "invalid", fmt.Sprintf("unknown provider %q", f.Provider))
		}
		all = map[string]map[string]any{string(f.Provider): info}
	}
	return ok(id, "", map[string]any{"providers": all})
}

// projects groups the tabs by repo root, in the order the first of each
// comes.
func projects(ws []model.Workspace) []map[string]any {
	out := []map[string]any{}
	at := map[string]int{}
	for _, w := range ws {
		root := w.RepoRoot
		if root == "" {
			root = w.Path
		}
		i, seen := at[root]
		if !seen {
			i, at[root] = len(out), len(out)
			out = append(out, map[string]any{"root": root, "name": filepath.Base(root), "workspaces": []map[string]any{}})
		}
		out[i]["workspaces"] = append(out[i]["workspaces"].([]map[string]any), map[string]any{
			"id": w.ID, "label": w.Label, "branch": w.Branch, "path": w.Path,
			"worktree": w.WorktreeRoot != "", "pinned": w.Pinned, "chat": w.Chat,
		})
	}
	return out
}

func ok(id, message string, data map[string]any) map[string]any {
	r := result(id, "", "")
	if message != "" {
		r["message"] = message
	}
	if data != nil {
		r["data"] = data
	}
	return r
}

func rawJSON(bs [][]byte) []json.RawMessage {
	out := make([]json.RawMessage, len(bs))
	for i, b := range bs {
		out[i] = b
	}
	return out
}
