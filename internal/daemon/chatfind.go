package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/session/eventlog"
	"github.com/quanticstudios/pitwall/internal/web"
)

var _ web.ChatSearcher = chatHub{}

// maxFindHits is the most matches a ChatFindResult carries: the newest
// items', so a one-letter query in a long chat stays a small reply.
const maxFindHits = 5000

// chatFind answers m with its query's matches in all of chat m.Chat: a
// chat tab's every item, a pane chat's transcript back to its start.
func (d *Daemon) chatFind(m proto.ChatFind) proto.ChatFindResult {
	out := proto.ChatFindResult{Chat: m.Chat, Query: m.Query}
	q := session.Fold(strings.TrimSpace(m.Query))
	if len(q) == 0 {
		return out
	}
	var err error
	if pc, l, ok := d.paneChatOf(m.Chat); ok {
		out.Hits, out.More, err = pc.find(l, q, maxFindHits)
	} else if c, e := d.chat(m.Chat); e != nil {
		err = e
	} else {
		// A snapshot's items are never changed in place (session.Apply
		// copies), so the search runs off the chat's loop and holds up
		// none of its updates.
		var items []session.Item
		if c.do(func() { items = c.snap.Content }) {
			out.Hits, out.More = session.Find(items, q, maxFindHits)
		} else {
			err = chatError{"not-found", "chat " + m.Chat + " is closed"}
		}
	}
	if err != nil {
		out.Hits, out.More, out.Err = nil, false, err.Error()
	}
	return out
}

// find is q's matches in the whole transcript, at most about limit, the
// newest kept: the tail a snapshot holds, then each page before it, the
// pages a window reads, so each hit names an item the window gets to by
// reading pages.
func (pc *paneChat) find(l paneLive, q []rune, limit int) ([]session.FindHit, bool, error) {
	var hits []session.FindHit
	more, err := pc.findPages(l, limit, func(items []session.Item, room int) (int, bool) {
		h, m := session.Find(items, q, room)
		hits = append(h, hits...)
		return session.Matches(h), m
	})
	if err != nil {
		return nil, false, err
	}
	return hits, more, nil
}

// findPages runs find on the transcript's tail, then on each page before
// it, newest first, until it has limit matches or reports more; find
// says how many it found and whether it left some out.
//
// shortcut: each find reads the transcript before the tail again; keep
// each page's text by its offsets if finds in huge transcripts get slow.
func (pc *paneChat) findPages(l paneLive, limit int, find func(items []session.Item, room int) (int, bool)) (bool, error) {
	pc.mu.Lock()
	if err := pc.catchUp(l); err != nil && pc.off == 0 {
		pc.mu.Unlock()
		return false, fmt.Errorf("Pitwall could not read the agent's transcript: %w", err)
	}
	from, older := paneWindow(pc.snap.Content, pc.at, pc.start)
	n, more := find(pc.snap.Content[from:], limit)
	pc.mu.Unlock()
	for before := older; before > 0 && !more; {
		if n >= limit {
			return true, nil
		}
		s, next, err := pc.page(before)
		if err != nil {
			return false, err
		}
		m, mm := find(s.Content, limit-n)
		n, more = n+m, mm
		if next >= before {
			break
		}
		before = next
	}
	return more, nil
}

// FindInChat is web.ChatSearcher's: query's matches in chat id over the
// text read serves it, so a pane chat's is redacted, as a phone or
// browser reads it, and a find cannot test for a secret read hides.
func (h chatHub) FindInChat(ctx context.Context, id, query string, limit int) ([]web.ChatHit, bool, error) {
	q := session.Fold(strings.TrimSpace(query))
	if len(q) == 0 {
		return nil, false, nil
	}
	var hits []web.ChatHit
	find := func(redact bool) func([]session.Item, int) (int, bool) {
		return func(items []session.Item, room int) (int, bool) {
			h, n, more := webHits(items, q, room, redact)
			hits = append(h, hits...)
			return n, more
		}
	}
	if pc, l, ok := h.d.paneChatOf(id); ok {
		more, err := pc.findPages(l, limit, find(true))
		return hits, more, err
	}
	if c, err := h.d.chat(id); err == nil {
		var items []session.Item
		if !c.do(func() { items = c.snap.Content }) {
			return nil, false, chatError{"not-found", "chat " + id + " is closed"}
		}
		_, more := find(false)(items, limit)
		return hits, more, nil
	}
	if h.d.o.Chats != "" && ctx.Err() == nil {
		if _, s, _, err := eventlog.ReadArchived(h.d.o.Chats, id); err == nil {
			_, more := find(false)(s.Content, limit)
			return hits, more, nil
		}
	}
	return nil, false, chatError{"not-found", "no chat " + id}
}

// webHits is q's matches in items, at most about limit, the newest kept,
// oldest first, each item's with the line around its first match; items
// are redacted first when redact is set. n counts the matches.
func webHits(items []session.Item, q []rune, limit int, redact bool) (out []web.ChatHit, n int, more bool) {
	if redact {
		items = slices.Clone(items)
		for i := range items {
			if b, err := json.Marshal(items[i]); err == nil {
				var it session.Item
				if json.Unmarshal(redactJSON(b), &it) == nil {
					items[i] = it
				}
			}
		}
	}
	found, more := session.Find(items, q, limit)
	byID := make(map[string]*session.Item, len(items))
	for i := range items {
		byID[items[i].ID] = &items[i]
	}
	for _, f := range found {
		text := []rune(session.FindText(byID[f.Item]))
		at := f.At[0]
		from, to := at, at+len(q)
		for from > 0 && at-from < excerptBefore && text[from-1] != '\n' {
			from--
		}
		for to < len(text) && to-at < excerptAfter && text[to] != '\n' {
			to++
		}
		out = append(out, web.ChatHit{ItemID: f.Item, Matches: len(f.At), Excerpt: string(text[from:to]), ExcerptAt: at - from})
		n += len(f.At)
	}
	return out, n, more
}

// An excerpt's runes before its match, and from its match's start on.
const excerptBefore, excerptAfter = 60, 140
