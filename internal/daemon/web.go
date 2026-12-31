package daemon

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/forge"
	"github.com/quanticstudios/pitwall/internal/logs"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/session/acp"
	"github.com/quanticstudios/pitwall/internal/session/claude"
	"github.com/quanticstudios/pitwall/internal/session/eventlog"
	"github.com/quanticstudios/pitwall/internal/web"
)

// webLoop serves the web protocol while [web] enables it.
func (d *Daemon) webLoop(ctx context.Context) {
	if d.o.Web == nil {
		return
	}
	watchListener(ctx, d.o.Web, func(s config.WebSettings) bool { return s.Enabled }, d.serveWeb)
}

// webFails keeps a web listener that cannot start to a log line a minute.
var webFails = logs.Limiter{Every: time.Minute}

// serveWeb listens on 127.0.0.1, writes web.json for clients to find it,
// and returns what stops it, or nil after a failure, which is logged once
// a minute.
func (d *Daemon) serveWeb(s config.WebSettings) (stop func()) {
	ln, err := web.Listen(s.Port)
	if err != nil {
		if ok, _ := webFails.Allow("listen", time.Now()); ok {
			log.Printf("web: %q", err)
		}
		return nil
	}
	if _, err := web.Publish(d.o.WebPath, ln.Addr(), os.Getpid()); err != nil {
		ln.Close()
		if ok, _ := webFails.Allow("publish", time.Now()); ok {
			log.Printf("web: %q", err)
		}
		return nil
	}
	token := func() (string, error) {
		f, err := web.Read(d.o.WebPath)
		return f.Token, err
	}
	gitWrite := func() (string, error) {
		f, err := web.Read(d.o.WebPath)
		return f.GitWrite, err
	}
	fleetAct := func() (string, error) {
		f, err := web.Read(d.o.WebPath)
		return f.FleetAct, err
	}
	ws := &web.Server{Version: Build, Token: token, GitWrite: gitWrite, FleetAct: fleetAct, Scopes: d.webScopes, Chats: webHub{chatHub{d}, model.OriginWeb}, Fleet: ctlHub{d}, HostCheck: ctlHub{d}, Diag: ctlHub{d}, Usage: d.o.Usage}
	if s.Bundle != "" {
		// A session lives while web.json keeps the token it started under.
		ws.Client = &web.Client{Dir: s.Bundle, Live: func(owner string) bool {
			t, err := token()
			return err == nil && t == owner
		}}
		ws.OpenPath = web.OpenPath(d.o.WebPath)
	}
	srv := &http.Server{Handler: ws.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go srv.Serve(ln)
	log.Printf("web: serving ws://%s/ws, token in %s", ln.Addr(), d.o.WebPath)
	if ws.Client != nil {
		log.Printf("web: serving the web client in %s at http://%s/", s.Bundle, ln.Addr())
	}
	return func() {
		ws.Close()
		srv.Close()
		log.Printf("web: stopped serving %s", ln.Addr())
	}
}

// usageReader reads what Settings, Usage shows: the limits as the GUI's
// meter reads them, from 8 days of Codex rollouts, and the calls in every
// agent's session files. Its scanners keep what they read, so the next
// call reads only what the agents appended since.
func usageReader() func(since time.Time) web.Usage {
	var mu sync.Mutex
	var limits flow.ProfileScanner
	var agy flow.AntigravityLimits
	var calls flow.Scanner
	return func(since time.Time) web.Usage {
		mu.Lock()
		home, _ := os.UserHomeDir()
		cfg, _ := config.Load()
		lims := limits.Read(home, config.StateDir(), cfg.Profiles, time.Now(), 8)
		recs := calls.Scan(flow.Sources(home), since)
		showCost := cfg.ShowCost
		mu.Unlock()
		lims = append(lims, agy.Read(context.Background(), false)...)
		return web.Usage{
			Limits:   lims,
			Records:  recs,
			ShowCost: showCost,
		}
	}
}

// chatHub is the chats as the web server streams them: each chat's loop
// pushes its deltas to its subscribers, and changed tells the list's.
type chatHub struct{ d *Daemon }

// Subscribe subscribes s to chat tab id, else to the pane chat of pane
// id, whose text goes through logs.Redact on its way to the browser.
func (h chatHub) Subscribe(id string, s web.Sink) error {
	if _, err := h.d.chat(id); err != nil {
		return h.d.paneSubscribe(id, s, true)
	}
	return h.on(id, func(c *chat) {
		if c.subs == nil {
			c.subs = map[web.Sink]bool{}
		}
		c.subs[s] = true
	})
}

func (h chatHub) Unsubscribe(id string, s web.Sink) {
	h.d.chatUnsubscribe(id, s)
}

// Read reads a live chat on its loop, else a pane chat, redacted, else an
// archived chat from its folder, which always answers with its snapshot.
func (h chatHub) Read(id string, after int64) (out proto.ChatDeltas, err error) {
	if _, err := h.d.chat(id); err != nil {
		if r, ok := h.d.paneChatRequest(context.Background(), proto.ChatRead{Chat: id, After: after}); ok {
			if res, failed := r.(proto.ChatResult); failed {
				return out, chatError{res.Code, res.Message}
			}
			return redactDeltas(r.(proto.ChatDeltas)), nil
		}
	}
	var rerr error
	err = h.on(id, func(c *chat) { out, rerr = c.read(proto.ChatRead{Chat: id, After: after}) })
	if err == nil {
		err = rerr
	}
	if chatCode(err) != "not-found" || h.d.o.Chats == "" {
		return out, err
	}
	_, s, seq, rerr := eventlog.ReadArchived(h.d.o.Chats, id)
	if rerr != nil {
		if !errors.Is(rerr, fs.ErrNotExist) {
			log.Printf("chat %s: read archived: %q", id, rerr)
		}
		return out, err
	}
	snap, _ := json.Marshal(s)
	return proto.ChatDeltas{Chat: id, Seq: seq, Snapshot: snap}, nil
}

// Archived lists the archived chats from their config.json alone.
func (h chatHub) Archived() []model.Chat {
	return h.archived(false)
}

func (h chatHub) archived(legacy bool) []model.Chat {
	if h.d.o.Chats == "" {
		return nil
	}
	var out []model.Chat
	for _, c := range eventlog.Archived(h.d.o.Chats) {
		if legacy && (c.UsesNewProvider || !web.IsLegacyProvider(c.Provider)) {
			continue
		}
		out = append(out, model.Chat{ID: c.ID, WorkspaceID: c.Workspace, Provider: c.Provider, Model: c.Model, Effort: c.Effort, Mode: c.Mode,
			Title: c.Title, RecentPrompt: c.RecentPrompt, Pinned: c.Pinned, State: session.StateReady, UpdatedAt: cmp.Or(c.Updated, c.Created)})
	}
	slices.SortFunc(out, func(a, b model.Chat) int { return cmp.Or(b.UpdatedAt.Compare(a.UpdatedAt), cmp.Compare(a.ID, b.ID)) })
	return out
}

// Import stores an archived chat from aide's store, unless a live chat
// has its id.
func (h chatHub) Import(cfg session.Config, s session.Snapshot) (bool, error) {
	if h.d.o.Chats == "" {
		return false, chatError{"unsupported", "this daemon keeps no chats on disk"}
	}
	if _, err := h.d.chat(cfg.ID); err == nil {
		return false, nil
	}
	cfg.UsesNewProvider = web.SnapshotUsesNewProvider(s)
	ok, err := eventlog.Import(h.d.o.Chats, cfg, s)
	if err != nil {
		return false, invalid("import %s: %v", cfg.ID, err)
	}
	return ok, nil
}

// on runs f on chat id's loop.
func (h chatHub) on(id string, f func(*chat)) error {
	c, err := h.d.chat(id)
	if err != nil {
		return err
	}
	if !c.do(func() { f(c) }) {
		return chatError{"not-found", "chat " + id + " is closed"}
	}
	return nil
}

func (h chatHub) List() []model.Chat {
	h.d.mu.Lock()
	defer h.d.mu.Unlock()
	return slices.Clone(h.d.st.Chats)
}

// LegacyList filters summary metadata without contacting chat loops.
func (h chatHub) LegacyList(archived bool) []model.Chat {
	if archived {
		return h.archived(true)
	}
	h.d.mu.Lock()
	defer h.d.mu.Unlock()
	var out []model.Chat
	for _, summary := range h.d.st.Chats {
		if h.legacyChatLocked(summary) {
			out = append(out, summary)
		}
	}
	return out
}

// legacyChatLocked uses a summary and the loaded history flag while d.mu is held.
func (h chatHub) legacyChatLocked(summary model.Chat) bool {
	c := h.d.chats[summary.ID]
	return web.IsLegacyProvider(summary.Provider) && (c == nil || !c.usesNewProvider.Load())
}

// Do runs m as the socket does. Its context is not the connection's:
// a turn a web client starts outlives the client.
func (h chatHub) Do(m any) any {
	r, _ := h.d.chatRequest(context.Background(), m)
	return r
}

// Tab is live chat id's tab folder and tab id.
func (h chatHub) Tab(id string) (dir, ws string, err error) {
	if err := h.on(id, func(c *chat) { ws = c.cfg.Workspace }); err != nil {
		return "", "", err
	}
	if dir = h.d.tabDir(ws); dir == "" {
		return "", "", chatError{"not-found", "chat " + id + " has no tab"}
	}
	return dir, ws, nil
}

// Workspaces leaves Monitor tabs out: process names and repos are more
// than a paired browser or phone sees today.
func (h chatHub) Workspaces() []model.Workspace {
	h.d.mu.Lock()
	defer h.d.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(h.d.st.Workspaces), func(w model.Workspace) bool { return w.Monitor })
}

func (h chatHub) WatchList(s web.Sink, on bool) {
	h.d.mu.Lock()
	defer h.d.mu.Unlock()
	if !on {
		delete(h.d.listSinks, s)
		return
	}
	if h.d.listSinks == nil {
		h.d.listSinks = map[web.Sink]bool{}
	}
	h.d.listSinks[s] = true
}

var _ web.Forge = chatHub{}
var _ web.ChatStopControls = chatHub{}
var _ web.ModelCatalog = chatHub{}
var _ web.ChatSuggester = chatHub{}
var _ web.ChatSlashControls = chatHub{}
var _ web.LimitResumeControls = chatHub{}
var _ web.AttachmentUploader = chatHub{}

// UploadAttachment validates and stores an HTTP-uploaded image or document
// in the chat's private paste directory (PG-9).
func (h chatHub) UploadAttachment(ctx context.Context, sessionID, name, mime string, data []byte) (uploadID, kind, detectedMime string, err error) {
	if onErr := h.on(sessionID, func(c *chat) {
		h.d.mu.Lock()
		defer h.d.mu.Unlock()
		if err = ctx.Err(); err != nil {
			return
		}
		ws := c.cfg.Workspace
		if h.d.workspace(ws) == nil {
			err = chatError{"not-found", "chat tab has closed"}
			return
		}
		uploadID, kind, detectedMime, err = saveUpload(pasteDir(ws), data)
	}); onErr != nil {
		return "", "", "", onErr
	}
	return uploadID, kind, detectedMime, err
}

// LimitResume schedules, cancels, or snoozes a chat's post-usage-limit
// auto-resume and reflects continuesAt on Snapshot.usageLimit (PG-13).
func (h chatHub) LimitResume(ctx context.Context, sessionID, action string, at time.Time, snoozeSeconds int) (*string, error) {
	switch action {
	case "schedule", "cancel", "snooze":
	default:
		return nil, invalid("unknown limitResume action %q: want schedule, cancel or snooze", action)
	}
	if action == "snooze" && (snoozeSeconds < 1 || snoozeSeconds > 604800) {
		return nil, invalid("snoozeSeconds must be between 1 and 604800")
	}
	var out *string
	var rerr error
	err := h.on(sessionID, func(c *chat) {
		switch action {
		case "cancel":
			h.d.mu.Lock()
			if h.d.dropResume(sessionID) {
				h.d.changed()
			}
			h.d.mu.Unlock()
			c.clearContinuesAt()
		case "schedule", "snooze":
			now := resumeNow()
			if action == "schedule" && !at.IsZero() && !at.After(now) {
				rerr = invalid("at must be in the future")
				return
			}
			if !h.d.resumeOn() {
				rerr = chatError{"conflict", "resume_after_limit is off"}
				return
			}
			if c.snap.UsageLimit == nil {
				rerr = chatError{"conflict", "chat has no active usage limit"}
				return
			}
			target := at
			if action == "snooze" {
				h.d.mu.Lock()
				r := h.d.lim.pending[sessionID]
				if r == nil {
					h.d.mu.Unlock()
					rerr = chatError{"conflict", "no usage-limit resume is scheduled"}
					return
				}
				base := now
				if r.at.After(now) {
					base = r.at
				}
				h.d.mu.Unlock()
				target = base.Add(time.Duration(snoozeSeconds) * time.Second)
			} else if target.IsZero() {
				if c.snap.UsageLimit.ResetsAt != nil {
					if parsed, err := time.Parse(time.RFC3339, *c.snap.UsageLimit.ResetsAt); err == nil {
						target = parsed.Add(resumeDelay)
					}
				}
				if target.IsZero() || target.Before(now) {
					target = now.Add(resumeDelay)
				}
			}
			h.d.mu.Lock()
			var turnAt time.Time
			if i := h.d.activityIndex(sessionID); i >= 0 {
				turnAt = h.d.st.Activities[i].UpdatedAt
			}
			h.d.dropResume(sessionID)
			h.d.armResume(sessionID, &resume{at: target, prov: c.cfg.Provider, turn: turnAt, since: turnAt}, now)
			h.d.changed()
			h.d.mu.Unlock()
			stamp := session.Stamp(target)
			out = &stamp
			lim := *c.snap.UsageLimit
			lim.ContinuesAt = &stamp
			c.commit([]session.Delta{{Type: session.DeltaLimit, Limit: &lim}}, session.Stamp(time.Now()))
		}
	})
	if err == nil {
		err = rerr
	}
	return out, err
}

// Aside answers a side question (/btw) using the daemon's chatAside runner (PG-10).
func (h chatHub) Aside(ctx context.Context, sessionID, reqID, question string) (answer, errCode, errMsg string) {
	r := h.d.chatAside(ctx, proto.ChatAside{Chat: sessionID, ID: reqID, Question: question})
	if r.Err != "" {
		return "", "provider", r.Err
	}
	return r.Answer, "", ""
}

type compacter interface {
	Compact(ctx context.Context, instructions string) error
}

// Compact compacts the chat's conversation context via the provider's native
// RPC when available, or /compact on Claude (PG-10).
func (h chatHub) Compact(ctx context.Context, sessionID, instructions string) (turnID, message string, err error) {
	instructions = strings.TrimSpace(instructions)
	var rerr error
	var native compacter
	err = h.on(sessionID, func(c *chat) {
		if c.compacting {
			rerr = chatError{"busy", "chat is already compacting"}
			return
		}
		if c.drv == nil {
			if err := h.d.chatStart(c); err != nil {
				rerr = chatError{chatCode(err), err.Error()}
				return
			}
		}
		if comp, ok := c.drv.(compacter); ok {
			c.compacting, native = true, comp
			h.d.chatChanged(c)
			return
		}
		if c.cfg.Provider != model.ProviderClaude {
			rerr = chatError{"unsupported", fmt.Sprintf("%s does not support compact", c.cfg.Provider)}
			return
		}
		text := "/compact"
		if instructions != "" {
			text += " " + instructions
		}
		turnID, message, rerr = h.d.chatSend(ctx, c, session.Message{ID: newUUID(), Text: text}, "")
		if rerr != nil {
			rerr = chatError{chatCode(rerr), rerr.Error()}
		}
		c.save()
		h.d.chatChanged(c)
	})
	if native != nil {
		// Keep the chat loop free for provider events and forceStop.
		if err := native.Compact(ctx, instructions); err != nil {
			rerr = chatError{chatCode(err), err.Error()}
		}
		_ = h.on(sessionID, func(c *chat) {
			c.compacting = false
			h.d.chatHeld(c)
			h.d.chatNext(context.Background(), c)
			h.d.chatChanged(c)
		})
	}
	if err == nil {
		err = rerr
	}
	return turnID, message, err
}

type goalSetter interface {
	SetGoal(ctx context.Context, goal string) error
}

// SetGoal updates or clears the chat's structured /goal objective via the
// provider driver, returning unsupported when the provider has no goal RPC (PG-10).
func (h chatHub) SetGoal(ctx context.Context, sessionID, goal string) error {
	goal = strings.TrimSpace(goal)
	var rerr error
	err := h.on(sessionID, func(c *chat) {
		if c.drv == nil {
			if err := h.d.chatStart(c); err != nil {
				rerr = chatError{chatCode(err), err.Error()}
				return
			}
		}
		setter, ok := c.drv.(goalSetter)
		if !ok {
			rerr = chatError{"unsupported", fmt.Sprintf("%s does not support structured goals", c.cfg.Provider)}
			return
		}
		if err := setter.SetGoal(ctx, goal); err != nil {
			rerr = chatError{chatCode(err), err.Error()}
			return
		}
		c.cfg.Goal = goal
		c.reduce(session.Event{Type: session.EventGoal, Goal: goal})
	})
	if err == nil {
		err = rerr
	}
	return err
}

// Suggest predicts the next user prompt for sessionID after turnID,
// reusing the daemon's cached headless ChatSuggest runner (PG-12).
func (h chatHub) Suggest(ctx context.Context, sessionID, turnID string) (text, errCode, errMsg string) {
	r := h.d.chatSuggest(ctx, proto.ChatSuggest{Chat: sessionID, Turn: turnID})
	return r.Text, r.Code, r.Err
}

type claudeModelLister interface {
	Models() []claude.ModelInfo
}

func convertClaudeModels(raw []claude.ModelInfo) []web.ModelInfo {
	out := make([]web.ModelInfo, 0, len(raw))
	for _, m := range raw {
		out = append(out, web.ModelInfo{
			ID:            m.ID,
			Name:          cmp.Or(m.Name, m.ID),
			Efforts:       slices.Clone(m.Efforts),
			DefaultEffort: m.DefaultEffort,
			Capabilities: web.ModelCapabilities{
				FastMode:      m.FastMode,
				Thinking:      m.Thinking,
				ContextWindow: m.ContextWindow,
			},
		})
	}
	return out
}

// ListModels returns available models with per-model efforts, defaults,
// and capability flags for each provider (PG-7).
func (h chatHub) ListModels(ctx context.Context, provider, sessionID string) (map[string][]web.ModelInfo, error) {
	home, _ := os.UserHomeDir()
	var claudeLive []claude.ModelInfo
	var claudeCwd string
	var sessProv string
	var extra []web.ModelInfo
	if sessionID != "" {
		if err := h.on(sessionID, func(c *chat) {
			sessProv = string(c.cfg.Provider)
			if c.cfg.Provider == model.ProviderClaude {
				claudeCwd = c.cfg.Cwd
				if lister, ok := c.drv.(claudeModelLister); ok {
					claudeLive = lister.Models()
				}
			}
			if lister, ok := c.drv.(interface{ ModelCatalog() []acp.ModelInfo }); ok {
				for _, m := range lister.ModelCatalog() {
					extra = append(extra, web.ModelInfo{ID: m.ID, Name: cmp.Or(m.Name, m.ID), Description: m.Description,
						Efforts: m.Efforts, CurrentEffort: m.CurrentEffort, Capabilities: web.ModelCapabilities{Thinking: len(m.Efforts) > 0}})
				}
			} else if lister, ok := c.drv.(interface{ ModelOptions() [][2]string }); ok {
				for _, opt := range lister.ModelOptions() {
					extra = append(extra, web.ModelInfo{ID: opt[0], Name: cmp.Or(opt[1], opt[0])})
				}
			}
		}); err != nil {
			return nil, err
		}
	} else {
		// Reuse the live initialize catalog from any running Claude chat when available.
		h.d.mu.Lock()
		var liveIDs []string
		for _, ch := range h.d.st.Chats {
			if ch.Provider == model.ProviderClaude {
				liveIDs = append(liveIDs, ch.ID)
			}
		}
		h.d.mu.Unlock()
		for _, id := range liveIDs {
			_ = h.on(id, func(c *chat) {
				if c.cfg.Provider != model.ProviderClaude {
					return
				}
				if lister, ok := c.drv.(claudeModelLister); ok {
					if ms := lister.Models(); len(ms) > 0 {
						claudeLive = ms
						claudeCwd = c.cfg.Cwd
					}
				}
			})
			if len(claudeLive) > 0 {
				break
			}
		}
	}
	var claudeModels []web.ModelInfo
	if len(claudeLive) > 0 {
		claudeModels = convertClaudeModels(claudeLive)
	} else {
		claudeModels = make([]web.ModelInfo, 0, len(remote.Models))
		for _, id := range remote.Models {
			cw := 200000
			if id == "opus[1m]" {
				cw = 1000000
			}
			claudeModels = append(claudeModels, web.ModelInfo{
				ID:            id,
				Name:          id,
				Efforts:       slices.Clone(remote.Efforts),
				DefaultEffort: "high",
				Capabilities: web.ModelCapabilities{
					FastMode:      id != "haiku",
					Thinking:      true,
					ContextWindow: cw,
				},
			})
		}
	}
	// Merge custom models configured in Claude settings (model, availableModels, ANTHROPIC_MODEL).
	seenClaude := map[string]bool{}
	for _, m := range claudeModels {
		seenClaude[m.ID] = true
	}
	for _, m := range convertClaudeModels(claude.SettingsModels(claude.ConfigDir(nil, claudeCwd), claudeCwd)) {
		if !seenClaude[m.ID] {
			seenClaude[m.ID] = true
			claudeModels = append(claudeModels, m)
		}
	}
	codexRaw := agent.CodexModelCatalog(agent.CodexDir(home))
	codexModels := make([]web.ModelInfo, 0, len(codexRaw))
	for _, m := range codexRaw {
		efforts := m.Efforts
		if len(efforts) == 0 {
			efforts = slices.Clone(agent.CodexEfforts)
		}
		codexModels = append(codexModels, web.ModelInfo{
			ID:            m.ID,
			Name:          m.Name,
			Efforts:       efforts,
			DefaultEffort: m.DefaultEffort,
			Capabilities: web.ModelCapabilities{
				FastMode:      true,
				Thinking:      len(efforts) > 0,
				ContextWindow: m.ContextWindow,
			},
		})
	}
	all := map[string][]web.ModelInfo{
		string(model.ProviderClaude): claudeModels,
		string(model.ProviderCodex):  codexModels,
	}
	if len(extra) > 0 && sessProv != "" {
		all[sessProv] = extra
	}
	if provider == "" && sessProv != "" {
		provider = sessProv
	}
	if provider != "" {
		list, ok := all[provider]
		if !ok {
			return nil, invalid("unknown provider %q", provider)
		}
		return map[string][]web.ModelInfo{provider: list}, nil
	}
	return all, nil
}

// ForceStop kills the chat's provider process without archiving the chat
// and marks any running turn interrupted (PG-6).
func (h chatHub) ForceStop(ctx context.Context, id string) error {
	return h.on(id, func(c *chat) {
		c.cfg.Held = true
		c.stop("force-stop")
		for _, a := range slices.Clone(c.snap.PendingApprovals) {
			c.reduce(session.Event{Type: session.EventRequestResolved, RequestID: a.ID})
		}
		for _, in := range slices.Clone(c.snap.PendingUserInputs) {
			c.reduce(session.Event{Type: session.EventInputResolved, RequestID: in.ID})
		}
		for _, t := range c.snap.Turns {
			if t.State == session.TurnRunning {
				c.reduce(session.Event{Type: session.EventTurnCompleted, TurnID: t.ID, State: session.TurnInterrupted})
			}
		}
		c.reduce(session.Event{Type: session.EventState, State: session.StateStopped, Detail: "Force stopped"})
		c.save()
		h.d.chatChanged(c)
	})
}

// Resume releases a held queue or continues a stopped/interrupted idle chat
// without requiring a new prompt (PG-6).
func (h chatHub) Resume(ctx context.Context, id string) (turnID, message string, err error) {
	var rerr error
	err = h.on(id, func(c *chat) {
		switch {
		case c.snap.Busy():
			rerr = chatError{"conflict", "chat is already running"}
			return
		case c.cfg.Held && len(c.cfg.Queue) > 0:
			turnID, message, rerr = h.d.chatQueue(ctx, c, proto.ChatQueue{Chat: id, Action: "resume"})
		default:
			turnID, message, rerr = h.d.chatSend(ctx, c, session.Message{ID: newUUID(), Text: "Continue where you left off"}, "")
		}
		c.save()
		h.d.chatChanged(c)
	})
	if err == nil {
		err = rerr
	}
	return turnID, message, err
}

type backgroundTaskStopper interface {
	StopBackgroundTask(ctx context.Context, taskID string) error
}

type backgroundTaskResolver interface {
	ResolveBackgroundTask(taskID string) string
}

// StopBackgroundTask stops a running background shell or subagent tool call
// in the chat's active turn (PG-6).
func (h chatHub) StopBackgroundTask(ctx context.Context, id, taskID string) error {
	var rerr error
	err := h.on(id, func(c *chat) {
		matchID := taskID
		if matchID != "" {
			if r, ok := c.drv.(backgroundTaskResolver); ok {
				matchID = r.ResolveBackgroundTask(matchID)
			}
		}
		var matches []session.ToolCall
		for _, it := range c.snap.Content {
			t := it.Tool
			if t == nil {
				continue
			}
			running := t.Background == "running" || (t.Status == "running" && (t.ToolName == "Task" || t.ToolName == "Agent"))
			if !running {
				continue
			}
			if taskID == "" || t.CallID == taskID || t.CallID == matchID {
				matches = append(matches, *t)
			}
		}
		if len(matches) == 0 {
			rerr = chatError{"not-found", "no matching running background task"}
			return
		}
		if taskID == "" && len(matches) > 1 {
			rerr = invalid("%d background tasks are running: pass taskId", len(matches))
			return
		}
		target := matches[0]
		stopper, ok := c.drv.(backgroundTaskStopper)
		if !ok {
			rerr = chatError{"unsupported", fmt.Sprintf("%s cannot stop background tasks", c.cfg.Provider)}
			return
		}
		if err := stopper.StopBackgroundTask(ctx, target.CallID); err != nil {
			rerr = err
			return
		}
		if target.Background == "running" {
			target.Background = "killed"
		}
		if target.Status == "running" {
			target.Status = "failed"
		}
		c.reduce(session.Event{Type: session.EventContent, ItemID: target.CallID, Kind: session.KindToolCall, Tool: &target})
		h.d.chatChanged(c)
	})
	if err == nil {
		err = rerr
	}
	return err
}

func (h chatHub) PRs() map[string]model.PR {
	h.d.mu.Lock()
	defer h.d.mu.Unlock()
	return maps.Clone(h.d.st.PRs)
}

// pr is the folder and pull request of tab ws, or why there is none.
func (h chatHub) pr(ws string) (string, model.PR, error) {
	h.d.mu.Lock()
	defer h.d.mu.Unlock()
	w := h.d.workspace(ws)
	pr, ok := h.d.st.PRs[ws]
	if w == nil || !ok {
		return "", model.PR{}, chatError{"not-found", "this tab's branch has no pull request"}
	}
	return h.d.st.LivePath(*w), pr, nil
}

func (h chatHub) Reviews(ctx context.Context, ws string) ([]forge.Thread, []forge.Comment, error) {
	if h.d.o.Reviews == nil {
		return nil, nil, chatError{"unsupported", "this pitwall cannot read reviews"}
	}
	dir, pr, err := h.pr(ws)
	if err != nil {
		return nil, nil, err
	}
	threads, changes, err := h.d.o.Reviews(ctx, dir, pr.Number)
	return threads, changes, forgeError(err)
}

func (h chatHub) Prompt(ctx context.Context, ws, what string) (string, error) {
	if h.d.o.Reviews == nil || h.d.o.Failures == nil {
		return "", chatError{"unsupported", "this pitwall cannot read checks or reviews"}
	}
	dir, pr, err := h.pr(ws)
	if err != nil {
		return "", err
	}
	act := "send_review"
	if what == "failures" {
		act = "send_failures"
	}
	text, err := forge.SendPrompt(ctx, dir, pr.Number, act, h.d.o.Failures, h.d.o.Reviews)
	h.d.mu.Lock()
	w := h.d.workspace(ws)
	local := w != nil && w.Lane.Local
	h.d.mu.Unlock()
	return forge.ForLocal(text, local), forgeError(err)
}

// forgeError is a failed gh call as the web answers it: code forge, with
// gh's words.
func forgeError(err error) error {
	if err == nil {
		return nil
	}
	return chatError{"forge", err.Error()}
}
