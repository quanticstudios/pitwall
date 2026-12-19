package web

// Transcript search (docs/web-protocol.md, findInChat and searchChats):
// findInChat finds a query in one chat, searchChats in every chat this
// connection may list, live and archived, ranked by how often it matches.
// Both need what read needs and nothing more: any token, and allProviders
// for a chat outside claude and codex.

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/quanticstudios/pitwall/internal/model"
)

// ChatSearcher is implemented by a Chats that finds text in transcripts.
type ChatSearcher interface {
	// FindInChat is query's matches in chat id, live or archived, over the
	// text read serves: at most about limit matches, the newest kept,
	// oldest first; more when it left some out.
	FindInChat(ctx context.Context, id, query string, limit int) (hits []ChatHit, more bool, err error)
}

// ChatHit is the matches in one item of a chat.
type ChatHit struct {
	ItemID  string `json:"itemId"`
	Matches int    `json:"matches"`
	// Excerpt is the text around the item's first match, a line of it,
	// and ExcerptAt that match's offset in it, in runes.
	Excerpt   string `json:"excerpt"`
	ExcerptAt int    `json:"excerptAt"`
}

// The bounds: findInChat's limit counts matches, searchChats' chats.
const (
	maxQueryRunes   = 256
	findDefault     = 200
	findMax         = 5000
	searchDefault   = 20
	searchMax       = 100
	searchPerChat   = 100 // matches counted per chat, for its rank
	searchHits      = 3   // the newest hits a result shows
	searchTimeout   = 30 * time.Second
	searchInFlightN = 2
)

var searchInFlight = make(chan struct{}, searchInFlightN)

var searchCommands = []string{"findInChat", "searchChats"}

func (s *Server) searchCapabilities() []string {
	if _, ok := s.Chats.(ChatSearcher); ok {
		return searchCommands
	}
	return nil
}

// searchCommand runs findInChat or searchChats; false for any other, or
// when Chats searches no transcripts. It answers from a goroutine.
func (s *Server) searchCommand(c *conn, typ, id string, msg []byte) bool {
	cs, isCS := s.Chats.(ChatSearcher)
	if !isCS || !slices.Contains(searchCommands, typ) {
		return false
	}
	var f struct {
		SessionID string `json:"sessionId"`
		Query     string `json:"query"`
		Limit     int    `json:"limit"`
	}
	if err := json.Unmarshal(msg, &f); err != nil {
		c.reply(result(id, "invalid", fmt.Sprintf("%s: %v", typ, err)))
		return true
	}
	f.Query = strings.TrimSpace(f.Query)
	hi, def := findMax, findDefault
	if typ == "searchChats" {
		hi, def = searchMax, searchDefault
	}
	f.Limit = cmp.Or(f.Limit, def)
	switch {
	case f.Query == "" || utf8.RuneCountInString(f.Query) > maxQueryRunes:
		c.reply(result(id, "invalid", fmt.Sprintf("%s needs a query of 1 to %d characters", typ, maxQueryRunes)))
		return true
	case f.Limit < 1 || f.Limit > hi:
		c.reply(result(id, "invalid", fmt.Sprintf("%s's limit is 1 to %d", typ, hi)))
		return true
	case typ == "findInChat" && f.SessionID == "":
		c.reply(result(id, "invalid", "findInChat needs a sessionId"))
		return true
	case typ == "findInChat" && !c.allProviders && s.chatUsesNewProvider(f.SessionID):
		c.reply(result(id, "unsupported", fmt.Sprintf("session %s requires \"allProviders\" in hello.capabilities", f.SessionID)))
		return true
	}
	if typ == "findInChat" {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), searchTimeout)
			defer cancel()
			hits, more, err := cs.FindInChat(ctx, f.SessionID, f.Query, f.Limit)
			if err != nil {
				c.reply(result(id, code(err), err.Error()))
				return
			}
			c.reply(ok(id, "", map[string]any{"hits": nonNil(hits), "truncated": more}))
		}()
		return true
	}
	select {
	case searchInFlight <- struct{}{}:
	default:
		c.reply(result(id, "busy", "other searches are running; try again"))
		return true
	}
	live, archived := s.sessionList(false, c.allProviders), s.sessionList(true, c.allProviders)
	go func() {
		defer func() { <-searchInFlight }()
		ctx, cancel := context.WithTimeout(context.Background(), searchTimeout)
		defer cancel()
		res, more := searchChats(ctx, cs, live, archived, f.Query, f.Limit)
		c.reply(ok(id, "", map[string]any{"results": res, "truncated": more}))
	}()
	return true
}

// chatResult is one chat searchChats found the query in.
type chatResult struct {
	SessionID string    `json:"sessionId"`
	Title     string    `json:"title"`
	Archived  bool      `json:"archived"`
	UpdatedAt time.Time `json:"updatedAt"`
	Matches   int       `json:"matches"`
	More      bool      `json:"more"`
	Hits      []ChatHit `json:"hits"`
}

// searchChats is the limit chats the query matches most often in, then
// the most recently updated; more when some were left out, or the time
// ran out before every chat was read.
func searchChats(ctx context.Context, cs ChatSearcher, live, archived []model.Chat, query string, limit int) ([]chatResult, bool) {
	out := []chatResult{}
	more := false
	for i, ch := range slices.Concat(live, archived) {
		if ctx.Err() != nil {
			more = true
			break
		}
		hits, m, err := cs.FindInChat(ctx, ch.ID, query, searchPerChat)
		if err != nil || len(hits) == 0 {
			continue // a chat closed or moved on since the list: skip it
		}
		n := 0
		for _, h := range hits {
			n += h.Matches
		}
		out = append(out, chatResult{SessionID: ch.ID, Title: ch.Title, Archived: i >= len(live), UpdatedAt: ch.UpdatedAt,
			Matches: n, More: m, Hits: hits[max(0, len(hits)-searchHits):]})
	}
	slices.SortStableFunc(out, func(a, b chatResult) int {
		return cmp.Or(cmp.Compare(b.Matches, a.Matches), b.UpdatedAt.Compare(a.UpdatedAt))
	})
	if len(out) > limit {
		out, more = out[:limit], true
	}
	return out, more
}
