package web

// Subscriptions, resync and backpressure (docs/web-protocol.md). Each
// connection has one outgoing queue and one writer. A chat's loop pushes
// its numbered deltas into the queues of the connections that subscribe;
// snapshots and the session list are built when the writer reaches them,
// so a client that falls behind holds at most one of each.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	chat "github.com/quanticstudios/pitwall/internal/session"
)

// Chats is what the server streams; the daemon implements it.
type Chats interface {
	// Subscribe adds s to chat id's subscribers; Unsubscribe removes it.
	Subscribe(id string, s Sink) error
	Unsubscribe(id string, s Sink)
	// Read is ChatRead: the deltas after seq after, or a snapshot when
	// after is 0 or they are gone.
	Read(id string, after int64) (proto.ChatDeltas, error)
	// List is the live chats. WatchList(s, true) has s told when it may
	// have changed, false stops that.
	List() []model.Chat
	WatchList(s Sink, on bool)
	// Do runs a Chat* socket message as the socket does and returns its
	// proto.ChatResult.
	Do(m any) any
	// Tab is live chat id's tab folder and tab id, where its turns'
	// checkpoints are.
	Tab(id string) (dir, ws string, err error)
	// Workspaces are the daemon's tabs, for listProjects.
	Workspaces() []model.Workspace
	// Archived is the archived chats, newest first; Read reads them too.
	Archived() []model.Chat
	// Import stores an archived chat from aide's own store, false when
	// the id is taken by a chat that is not an earlier import.
	Import(cfg chat.Config, s chat.Snapshot) (bool, error)
}

// Sink is a connection's end of its subscriptions. The daemon calls it on
// a chat's loop and under its own lock, so no method blocks.
type Sink interface {
	Deltas(proto.ChatDeltas) // the deltas after Seq, as the chat numbers them
	Removed(id string)       // the chat was archived or deleted
	ListChanged()
}

// The queue limits: past either, the queued deltas and lists are dropped
// for fresh snapshots. Vars for tests.
var (
	maxQueue      = 256
	maxQueueBytes = 4 << 20
)

// The bound on frames that are never dropped: at either, the reader
// stops taking commands until the writer brings the queue under half, so
// a client that sends and does not read is held back by its own socket.
// One result over maxResultBytes is tooLarge on the lines transport.
// WebSocket permits one larger reply by itself for existing chat clients.
// Vars for tests.
var (
	maxFrames      = 64
	maxFrameBytes  = 8 << 20
	maxResultBytes = 4 << 20
)

// out is one entry of a connection's queue.
type out struct {
	frame   []byte           // result, error, removed: never dropped
	replace string           // the kind of replaceable control frame
	batch   proto.ChatDeltas // pushed deltas of batch.Chat
	size    int              // batch's bytes
	base    string           // a chat whose deltas after `after`, or snapshot, the writer reads
	after   int64
	list    bool // the session list, whole or what changed
}

func (o out) dropped() bool { return o.frame == nil }

// sub is one chat a connection subscribes to.
type sub struct {
	pending bool  // a base waits in the queue; pushes before it are in it
	sent    int64 // the seq of the last delta written
}

var _ Sink = (*conn)(nil)

func (c *conn) push(o out) {
	if c.overloaded {
		return
	}
	if o.frame != nil && !c.room(len(o.frame)) {
		// Sink callbacks run under the daemon's lock and cannot wait.
		// Close outside that lock and c.mu; reconnecting clients resync.
		c.overloaded = true
		go c.close(1008, "client too slow")
		return
	}
	c.q = append(c.q, o)
	if o.batch.Chat != "" {
		c.held++
		c.bytes += o.size
	}
	if o.frame != nil {
		c.frames++
		c.fbytes += len(o.frame)
	}
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

func (c *conn) reply(v any) {
	if data := c.replyFrame(v); data != nil && c.lockFrame(len(data)) {
		c.push(out{frame: data})
		c.mu.Unlock()
	}
}

// replyFrame applies the lines result limit to replies and subscription
// acknowledgements alike. nil means the connection had to close.
func (c *conn) replyFrame(v any) []byte {
	data, _ := json.Marshal(v)
	if c.lines && len(data) > maxResultBytes {
		m, _ := v.(map[string]any)
		id, _ := m["id"].(string)
		data = mustJSON(result(id, "tooLarge", fmt.Sprintf("the result is %d bytes, over the socket's %d", len(data), maxResultBytes)))
		if len(data) > maxResultBytes {
			// The id itself cannot fit in even an error result.
			c.close(1009, "result id over the socket's result limit")
			return nil
		}
	}
	return data
}

// lockFrame waits for capacity without holding mu while the writer drains.
// A true result leaves mu locked so admission and push stay atomic.
func (c *conn) lockFrame(size int) bool {
	c.mu.Lock()
	for !c.overloaded && !c.room(size) {
		drained := c.drained
		c.mu.Unlock()
		select {
		case <-drained:
		case <-c.dead:
			return false
		}
		c.mu.Lock()
	}
	if c.overloaded {
		c.mu.Unlock()
		return false
	}
	return true
}

// room checks admission with the frame's actual size. Callers hold mu.
// Existing WebSocket clients can read large chat replies: one such frame
// may exceed the byte limit, with no other never-dropped frame queued.
func (c *conn) room(size int) bool {
	return c.frames < maxFrames && (c.fbytes+size <= maxFrameBytes || !c.lines && c.frames == 0)
}

func (c *conn) Deltas(d proto.ChatDeltas) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s := c.subs[d.Chat]; s == nil || s.pending {
		return
	}
	size := 0
	for _, b := range d.Deltas {
		size += len(b)
	}
	if c.held+1 > maxQueue || c.bytes+size > maxQueueBytes {
		c.overflow()
		return
	}
	c.push(out{batch: d, size: size})
}

// wait pauses reading at either queue limit until both are under half;
// false when the writer stopped first. reply separately admits frames by
// their actual sizes, since the next command's reply may not fit yet.
func (c *conn) wait() bool {
	c.mu.Lock()
	full := c.frames >= maxFrames || c.fbytes >= maxFrameBytes
	for full {
		drained := c.drained
		c.mu.Unlock()
		select {
		case <-drained:
		case <-c.dead:
			return false
		}
		c.mu.Lock()
		full = c.frames > maxFrames/2 || c.fbytes > maxFrameBytes/2
	}
	ok := !c.overloaded
	c.mu.Unlock()
	return ok
}

// signalDrained wakes every admission waiter, including asynchronous
// waits and subscriptions. Callers hold c.mu. A single buffered notice
// can be consumed by the reader while other producers remain asleep.
func (c *conn) signalDrained() {
	close(c.drained)
	c.drained = make(chan struct{})
}

// overflow drops every queued delta and list for one snapshot per chat
// and the whole list. Callers hold c.mu.
func (c *conn) overflow() {
	c.q = slices.DeleteFunc(c.q, out.dropped)
	c.held, c.bytes = 0, 0
	for id, s := range c.subs {
		s.pending = true
		c.push(out{base: id})
	}
	if c.list {
		c.listFull = true
		c.push(out{list: true})
	}
}

func (c *conn) Removed(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.subs[id] == nil {
		return
	}
	delete(c.subs, id)
	data, _ := json.Marshal(map[string]string{"type": "removed", "sessionId": id})
	c.push(out{frame: data})
}

func (c *conn) ListChanged() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.list && !slices.ContainsFunc(c.q, func(o out) bool { return o.list }) {
		c.push(out{list: true})
	}
}

// LoadChanged refreshes only opted-in list subscriptions on telemetry ticks.
func (c *conn) LoadChanged() {
	if c.sidebar {
		c.ListChanged()
	}
}

// command runs a streaming command; false for any other.
func (s *Server) command(c *conn, typ, id string, msg []byte) bool {
	var m struct {
		SessionID string `json:"sessionId"`
		After     int64  `json:"after"`
	}
	switch typ {
	case "subscribe", "unsubscribe":
		if json.Unmarshal(msg, &m) != nil || m.SessionID == "" || m.After < 0 {
			c.reply(result(id, "invalid", "want a sessionId and an after of 0 or more"))
			return true
		}
	case "subscribeSessions", "unsubscribeSessions":
	default:
		return false
	}
	switch typ {
	case "subscribe":
		if !c.allProviders && s.chatUsesNewProvider(m.SessionID) {
			c.reply(result(id, "unsupported", fmt.Sprintf("session %s requires \"allProviders\" in hello.capabilities", m.SessionID)))
			return true
		}
		if err := s.Chats.Subscribe(m.SessionID, c); err != nil {
			c.reply(result(id, code(err), err.Error()))
			return true
		}
		frame := c.replyFrame(result(id, "", ""))
		if frame == nil || !c.lockFrame(len(frame)) {
			s.Chats.Unsubscribe(m.SessionID, c)
			return true
		}
		su := c.subs[m.SessionID]
		if su == nil {
			su = &sub{}
			c.subs[m.SessionID] = su
		}
		su.pending = true
		c.q = slices.DeleteFunc(c.q, func(o out) bool { return o.base == m.SessionID })
		c.push(out{frame: frame})
		c.push(out{base: m.SessionID, after: m.After})
		c.mu.Unlock()
		return true
	case "unsubscribe":
		s.Chats.Unsubscribe(m.SessionID, c)
		c.mu.Lock()
		delete(c.subs, m.SessionID)
		c.mu.Unlock()
	case "subscribeSessions":
		s.Chats.WatchList(c, true)
		frame := c.replyFrame(result(id, "", ""))
		if frame == nil || !c.lockFrame(len(frame)) {
			return true
		}
		c.list, c.listFull = true, true
		c.listEpoch++
		c.push(out{frame: frame})
		c.push(out{list: true})
		c.mu.Unlock()
		return true
	case "unsubscribeSessions":
		s.Chats.WatchList(c, false)
		c.mu.Lock()
		c.list = false
		c.mu.Unlock()
	}
	c.reply(result(id, "", ""))
	return true
}

// unsubscribeAll ends c's subscriptions when it closes.
func (s *Server) unsubscribeAll(c *conn) {
	c.mu.Lock()
	ids := slices.Collect(maps.Keys(c.subs))
	c.mu.Unlock()
	for _, id := range ids {
		s.Chats.Unsubscribe(id, c)
	}
	s.Chats.WatchList(c, false)
}

// writer writes c's queue until done closes and it is empty, or a write
// fails.
func (s *Server) writer(c *conn, done <-chan struct{}) error {
	var sent map[string]listed // the list as the client has it
	sidebar := sidebarFeed{refsOn: c.refs}
	var sidebarEpoch uint64
	defer sidebar.schedule(time.Time{})
	for {
		c.mu.Lock()
		for len(c.q) == 0 {
			c.mu.Unlock()
			select {
			case <-c.wake:
			case <-sidebar.tick:
				sidebar.tick = nil
				c.ListChanged()
			case <-done:
				c.mu.Lock()
				if len(c.q) == 0 { // else what the last commands queued goes out first
					c.mu.Unlock()
					return nil
				}
				continue
			}
			c.mu.Lock()
		}
		o := c.q[0]
		c.q[0] = out{} // release the frame when it leaves the queue
		if len(c.q) == 1 {
			c.q = c.q[:0]
		} else {
			c.q = c.q[1:]
		}
		if o.batch.Chat != "" {
			c.held--
			c.bytes -= o.size
		}
		if o.frame != nil {
			c.frames--
			c.fbytes -= len(o.frame)
			c.signalDrained()
		}
		var frame []byte
		var sidebarFrames [][]byte
		var unsub string
		switch {
		case o.frame != nil:
			frame = o.frame
		case o.batch.Chat != "":
			frame, unsub = c.batch(o.batch)
		case o.base != "":
			c.mu.Unlock()
			frame = s.base(c, o.base, o.after)
			c.mu.Lock()
		case o.list:
			full, on, epoch := c.listFull, c.list, c.listEpoch
			c.listFull = false
			if !on {
				break
			}
			c.mu.Unlock()
			if source, ok := s.Chats.(Sidebar); ok && c.sidebar {
				state := source.SidebarState()
				chats := s.sidebarChats(state.Chats, c.allProviders)
				frame = sessionList(&sent, full, s.sidebarEntries(chats, state.Entries, c.richChecks))
				sidebarFrames = sidebar.frames(state, source.SidebarLoad(), chats, epoch != sidebarEpoch)
				sidebarEpoch = epoch
			} else {
				frame = s.list(&sent, full, c.allProviders, c.richChecks)
			}
			c.mu.Lock()
		}
		c.mu.Unlock()
		if unsub != "" {
			s.Chats.Unsubscribe(unsub, c)
		}
		if frame != nil {
			if err := c.write(opText, frame); err != nil {
				return err
			}
		}
		for _, frame := range sidebarFrames {
			if err := c.write(opText, frame); err != nil {
				return err
			}
		}
	}
}

// batch is the frame for pushed deltas, less those the client has, or nil.
// A gap, as a pane chat's new session pushes, gets a base. Callers hold c.mu.
func (c *conn) batch(d proto.ChatDeltas) ([]byte, string) {
	su := c.subs[d.Chat]
	if su == nil || su.pending {
		return nil, ""
	}
	skip := su.sent - d.Seq
	if skip >= int64(len(d.Deltas)) {
		return nil, ""
	}
	if skip < 0 {
		su.pending = true
		c.push(out{base: d.Chat, after: su.sent})
		return nil, ""
	}
	deltas := d.Deltas[skip:]
	if !c.allProviders && deltasHaveNewProvider(nil, deltas) {
		delete(c.subs, d.Chat)
		return mustJSON(map[string]string{"type": "removed", "sessionId": d.Chat}), d.Chat
	}
	su.sent = d.Seq + int64(len(d.Deltas))
	d.Deltas = deltas
	d = c.chatDeltas(d)
	return deltasFrame(d.Chat, nil, 0, d.Deltas), ""
}

// base reads chat id after `after` for a subscription, and is the frame
// for it, or nil when there is nothing to send.
func (s *Server) base(c *conn, id string, after int64) []byte {
	c.mu.Lock()
	su := c.subs[id]
	if su != nil {
		su.pending = false
	}
	c.mu.Unlock()
	if su == nil {
		return nil
	}
	d, err := s.Chats.Read(id, after)
	if err != nil {
		return nil // the chat is gone: Removed says so
	}
	c.mu.Lock()
	if c.subs[id] != su || su.pending { // unsubscribed, or another base is on its way
		c.mu.Unlock()
		return nil
	}
	if !c.allProviders && deltasHaveNewProvider(d.Snapshot, d.Deltas) {
		delete(c.subs, id)
		c.mu.Unlock()
		s.Chats.Unsubscribe(id, c) // takes the daemon's lock, which producers hold before c.mu
		return mustJSON(map[string]string{"type": "removed", "sessionId": id})
	}
	defer c.mu.Unlock()
	su.sent = d.Seq + int64(len(d.Deltas))
	if d.Snapshot == nil && len(d.Deltas) == 0 {
		return nil
	}
	d = c.chatDeltas(d)
	return deltasFrame(id, d.Snapshot, d.Seq, d.Deltas)
}

func (s *Server) list(sent *map[string]listed, full, allProviders, rich bool) []byte {
	chats := s.entriesFor(s.sessionList(false, allProviders), rich)
	return sessionList(sent, full, chats)
}

// sessionList is the frame that brings the client's list, *sent, up to date: the
// whole list when full or the client has none, else what changed, or nil.
// A change of Seq alone is not one: it moves with every delta.
func sessionList(sent *map[string]listed, full bool, chats []listed) []byte {
	old := *sent
	*sent = make(map[string]listed, len(chats))
	for _, ch := range chats {
		(*sent)[ch.ID] = ch
	}
	if full || old == nil {
		return mustJSON(map[string]any{"type": "sessions", "chats": nonNil(chats)})
	}
	changed, removed := []listed{}, []string{}
	for _, ch := range chats {
		if was, ok := old[ch.ID]; !ok || !same(was, ch) {
			changed = append(changed, ch)
		}
	}
	for id := range old {
		if _, ok := (*sent)[id]; !ok {
			removed = append(removed, id)
		}
	}
	if len(changed) == 0 && len(removed) == 0 {
		*sent = old // keep the Seq the client has, so a later change still shows
		return nil
	}
	slices.Sort(removed)
	return mustJSON(map[string]any{"type": "sessionsChanged", "changed": changed, "removed": removed})
}

func deltasFrame(id string, snapshot []byte, seq int64, deltas [][]byte) []byte {
	f := map[string]any{"type": "deltas", "sessionId": id, "deltas": []json.RawMessage{}}
	if snapshot != nil {
		f["seq"], f["snapshot"] = seq, json.RawMessage(snapshot)
	}
	for _, d := range deltas {
		f["deltas"] = append(f["deltas"].([]json.RawMessage), d)
	}
	return mustJSON(f)
}

func result(id, code, message string) map[string]any {
	r := map[string]any{"type": "result", "id": id, "ok": code == ""}
	if code != "" {
		r["code"], r["message"] = code, message
	}
	return r
}

// code is err's result code: the daemon's errors carry one.
func code(err error) string {
	var c interface{ Code() string }
	if errors.As(err, &c) {
		return c.Code()
	}
	return "provider"
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func mustJSON(v any) []byte {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return data
}

// IsLegacyProvider reports which chat providers are available without allProviders.
func IsLegacyProvider(p model.Provider) bool {
	return p == model.ProviderClaude || p == model.ProviderCodex || p == model.ProviderAntigravity
}

type legacyChatIndex interface {
	LegacyList(archived bool) []model.Chat
}

// sessionList uses summary metadata when available. Listing never reads a transcript.
func (s *Server) sessionList(archived, allProviders bool) []model.Chat {
	if !allProviders {
		if index, ok := s.Chats.(legacyChatIndex); ok {
			return index.LegacyList(archived)
		}
	}
	var chats []model.Chat
	if archived {
		chats = s.Chats.Archived()
	} else {
		chats = s.Chats.List()
	}
	return filterChats(chats, allProviders)
}

func filterChats(chats []model.Chat, allProviders bool) []model.Chat {
	if allProviders {
		return chats
	}
	out := make([]model.Chat, 0, len(chats))
	for _, ch := range chats {
		if IsLegacyProvider(ch.Provider) {
			out = append(out, ch)
		}
	}
	return out
}

func (s *Server) chatUsesNewProvider(id string) bool {
	for _, list := range [][]model.Chat{s.Chats.List(), s.Chats.Archived()} {
		for _, ch := range list {
			if ch.ID == id {
				return !IsLegacyProvider(ch.Provider)
			}
		}
	}
	return false
}

type wireProvider struct {
	Provider model.Provider `json:"provider"`
}

func (p wireProvider) isNew() bool {
	return p.Provider != "" && !IsLegacyProvider(p.Provider)
}

func (p wireProvider) isNewUsageReport() bool {
	// The pinned schema allows Jev in usage reports, but not Antigravity.
	return p.Provider != "" && p.Provider != model.ProviderClaude && p.Provider != model.ProviderCodex && p.Provider != "jev"
}

// wireProviders reads only the provider references in snapshots and deltas.
// A session.patch set may hold the same fields as a snapshot.
type wireProviders struct {
	wireProvider
	Content                  []wireProvider `json:"content"`
	Live                     []wireProvider `json:"live"`
	Turns                    []wireProvider `json:"turns"`
	UsageLimit               wireProvider   `json:"usageLimit"`
	UsageReports             []wireProvider `json:"usageReports"`
	PendingProviderSelection struct {
		Mode model.Provider `json:"mode"`
	} `json:"pendingProviderSelection"`
}

func (p wireProviders) hasNewProvider() bool {
	pending := wireProvider{Provider: p.PendingProviderSelection.Mode}
	return p.isNew() || pending.isNew() || p.UsageLimit.isNew() ||
		slices.ContainsFunc(p.Content, wireProvider.isNew) ||
		slices.ContainsFunc(p.Live, wireProvider.isNew) ||
		slices.ContainsFunc(p.Turns, wireProvider.isNew) ||
		slices.ContainsFunc(p.UsageReports, wireProvider.isNewUsageReport)
}

// onlyLegacyProviders skips decoding raw JSON when each provider key holds
// an unambiguous legacy value. Escaped keys and pending provider selections
// need the full decoder.
func onlyLegacyProviders(raw []byte) bool {
	var antigravity, usageReports bool
	for {
		start := bytes.IndexByte(raw, '"')
		if start < 0 {
			return true
		}
		raw = raw[start+1:]
		end := bytes.IndexAny(raw, "\"\\")
		escaped := end >= 0 && raw[end] == '\\'
		for end >= 0 && raw[end] == '\\' {
			if end+2 >= len(raw) {
				return false
			}
			next := bytes.IndexAny(raw[end+2:], "\"\\")
			if next < 0 {
				return false
			}
			end += 2 + next
		}
		if end < 0 {
			return false
		}
		name := raw[:end]
		raw = bytes.TrimLeft(raw[end+1:], " \t\r\n")
		if len(raw) == 0 || raw[0] != ':' {
			continue
		}
		if escaped || bytes.EqualFold(name, []byte("pendingProviderSelection")) {
			return false
		}
		value := bytes.TrimLeft(raw[1:], " \t\r\n")
		switch {
		case bytes.EqualFold(name, []byte("usageReports")):
			usageReports = usageReports || bytes.HasPrefix(value, []byte("["))
		case bytes.EqualFold(name, []byte("provider")):
			switch {
			case bytes.HasPrefix(value, []byte(`"antigravity"`)):
				antigravity = true
			case bytes.HasPrefix(value, []byte(`""`)), bytes.HasPrefix(value, []byte(`"claude"`)),
				bytes.HasPrefix(value, []byte(`"codex"`)), bytes.HasPrefix(value, []byte(`null`)):
			default:
				return false
			}
		}
		if antigravity && usageReports {
			return false // usage reports have a different provider allowlist
		}
	}
}

func itemUsesNewProvider(it chat.Item) bool {
	return it.Provider != nil && (wireProvider{*it.Provider}).isNew()
}

func usageReportUsesNewProvider(report chat.UsageReport) bool {
	return (wireProvider{model.Provider(report.Provider)}).isNewUsageReport()
}

// SnapshotUsesNewProvider checks a snapshot already loaded by the daemon.
func SnapshotUsesNewProvider(s chat.Snapshot) bool {
	if (wireProvider{s.Provider}).isNew() ||
		slices.ContainsFunc(s.Content, itemUsesNewProvider) ||
		slices.ContainsFunc(s.Live, itemUsesNewProvider) ||
		slices.ContainsFunc(s.Turns, func(turn chat.TurnSummary) bool { return (wireProvider{turn.Provider}).isNew() }) ||
		slices.ContainsFunc(s.UsageReports, usageReportUsesNewProvider) ||
		s.UsageLimit != nil && (wireProvider{s.UsageLimit.Provider}).isNew() {
		return true
	}
	var pending struct {
		Mode model.Provider `json:"mode"`
	}
	raw := s.Extra["pendingProviderSelection"]
	return len(raw) > 0 && json.Unmarshal(raw, &pending) == nil && (wireProvider{pending.Mode}).isNew()
}

// DeltaUsesNewProvider checks a delta before publishing it.
func DeltaUsesNewProvider(d chat.Delta) bool {
	return d.Snapshot != nil && SnapshotUsesNewProvider(*d.Snapshot) ||
		d.Item != nil && itemUsesNewProvider(*d.Item) ||
		d.Turn != nil && (wireProvider{d.Turn.Provider}).isNew() ||
		d.Limit != nil && (wireProvider{d.Limit.Provider}).isNew() ||
		slices.ContainsFunc(d.Live, itemUsesNewProvider) ||
		slices.ContainsFunc(d.UsageReports, usageReportUsesNewProvider) ||
		snapshotHasNewProvider(d.Set) || snapshotHasNewProvider(d.Patch)
}

func snapshotHasNewProvider(raw []byte) bool {
	if onlyLegacyProviders(raw) {
		return false
	}
	var p wireProviders
	return json.Unmarshal(raw, &p) == nil && p.hasNewProvider()
}

func deltaHasNewProvider(raw []byte) bool {
	if onlyLegacyProviders(raw) {
		return false
	}

	var d struct {
		wireProviders
		Snapshot wireProviders `json:"snapshot"`
		Set      wireProviders `json:"set"`
		Item     wireProvider  `json:"item"`
		Patch    wireProvider  `json:"patch"`
		Turn     wireProvider  `json:"turn"`
		Limit    wireProvider  `json:"limit"`
	}
	return json.Unmarshal(raw, &d) == nil &&
		(d.hasNewProvider() || d.Item.isNew() || d.Patch.isNew() || d.Turn.isNew() || d.Limit.isNew() ||
			d.Snapshot.hasNewProvider() || d.Set.hasNewProvider())
}

func deltasHaveNewProvider(snapshot []byte, deltas [][]byte) bool {
	if snapshotHasNewProvider(snapshot) {
		return true
	}
	for _, raw := range deltas {
		if deltaHasNewProvider(raw) {
			return true
		}
	}
	return false
}
