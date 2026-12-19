package web

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
)

// fakeSearch is fakeChats with archived chats and a find: each chat is one
// item, text[id], and asked keeps the finds it ran.
type fakeSearch struct {
	*fakeChats
	archived []model.Chat
	text     map[string]string
	smu      sync.Mutex
	asked    []string
}

func (f *fakeSearch) Archived() []model.Chat { return f.archived }

func (f *fakeSearch) FindInChat(_ context.Context, id, q string, limit int) ([]ChatHit, bool, error) {
	f.smu.Lock()
	f.asked = append(f.asked, fmt.Sprintf("%s %d", id, limit))
	f.smu.Unlock()
	txt, ok := f.text[id]
	if !ok {
		return nil, false, codeErr{"not-found"}
	}
	n := strings.Count(strings.ToLower(txt), strings.ToLower(q))
	if n == 0 {
		return nil, false, nil
	}
	return []ChatHit{{ItemID: id + "-1", Matches: min(n, limit), Excerpt: txt, ExcerptAt: strings.Index(strings.ToLower(txt), strings.ToLower(q))}}, n > limit, nil
}

// TestSearchCommands: findInChat and searchChats over a fake searcher.
// searchChats ranks live and archived chats by matches, then by update; a
// client without allProviders sees no chat outside claude and codex, in
// either; each limit and query bound answers invalid, and runs nothing; a
// token that is not web.json's is closed at hello; and a server that
// searches nothing offers neither, as before.
func TestSearchCommands(t *testing.T) {
	root := loadSchema(t)
	now := time.Now().UTC()
	fc := newFakeChats(t)
	fc.chats = []model.Chat{
		{ID: "a", Title: "Fix the flake", Provider: model.ProviderClaude, State: "ready", UpdatedAt: now},
		{ID: "g", Title: "Gemini", Provider: model.ProviderGemini, State: "ready", UpdatedAt: now},
		{ID: "quiet", Title: "No match", Provider: model.ProviderCodex, State: "ready", UpdatedAt: now},
	}
	f := &fakeSearch{fakeChats: fc,
		archived: []model.Chat{{ID: "old", Title: "Old", Provider: model.ProviderClaude, UpdatedAt: now.Add(-time.Hour)},
			{ID: "old2", Title: "Older", Provider: model.ProviderClaude, UpdatedAt: now.Add(-2 * time.Hour)}},
		text: map[string]string{"a": "a flaky test", "g": "flaky flaky flaky flaky", "quiet": "nothing", "old": "flaky, flaky", "old2": "flaky? flaky"}}
	s, hs := newServer(t, fixed(goodToken))
	s.Chats = f
	var v viewer
	n := 0
	call := func(c *client, frame map[string]any, ok bool) map[string]any {
		t.Helper()
		n++
		id := fmt.Sprint(n)
		frame["id"] = id
		var decoded any // the validator reads JSON's numbers
		b, _ := json.Marshal(frame)
		json.Unmarshal(b, &decoded)
		if errs := validate(root, root, decoded, "command"); len(errs) > 0 {
			t.Fatalf("schema rejects %v: %v", frame, errs)
		}
		c.send(t, frame)
		m := expectResult(t, &v, c, id, ok)
		if errs := validate(root, root, m, "result"); len(errs) > 0 {
			t.Fatalf("schema rejects %v: %v", m, errs)
		}
		return m
	}
	ids := func(m map[string]any) []string {
		var out []string
		for _, r := range m["data"].(map[string]any)["results"].([]any) {
			r := r.(map[string]any)
			out = append(out, fmt.Sprint(r["sessionId"], " ", r["matches"], " ", r["archived"]))
		}
		return out
	}

	old, _ := dial(t, hs, "", "")
	old.send(t, hi(goodToken, Protocol))
	if caps := old.json(t)["capabilities"].([]any); !slices.Contains(caps, any("findInChat")) || !slices.Contains(caps, any("searchChats")) {
		t.Fatalf("capabilities %v", caps)
	}
	m := call(old, map[string]any{"type": "searchChats", "query": " FLAKY "}, true)
	if got, want := ids(m), []string{"old 2 true", "old2 2 true", "a 1 false"}; !slices.Equal(got, want) || m["data"].(map[string]any)["truncated"] != false {
		t.Fatalf("searchChats without allProviders: %v, want %v", m, want)
	}
	hit := m["data"].(map[string]any)["results"].([]any)[2].(map[string]any)["hits"].([]any)[0].(map[string]any)
	if hit["itemId"] != "a-1" || hit["excerpt"] != "a flaky test" || hit["excerptAt"] != float64(2) {
		t.Fatalf("hit %v", hit)
	}
	if m := call(old, map[string]any{"type": "searchChats", "query": "flaky", "limit": 1}, true); !slices.Equal(ids(m), []string{"old 2 true"}) || m["data"].(map[string]any)["truncated"] != true {
		t.Fatalf("searchChats limit 1: %v", m)
	}
	if m := call(old, map[string]any{"type": "findInChat", "sessionId": "g", "query": "flaky"}, false); m["code"] != "unsupported" {
		t.Fatalf("findInChat in a gemini chat without allProviders: %v", m)
	}
	m = call(old, map[string]any{"type": "findInChat", "sessionId": "old", "query": "flaky"}, true)
	if d := m["data"].(map[string]any); d["truncated"] != false || len(d["hits"].([]any)) != 1 {
		t.Fatalf("findInChat in an archived chat: %v", m)
	}
	if m := call(old, map[string]any{"type": "findInChat", "sessionId": "quiet", "query": "flaky"}, true); len(m["data"].(map[string]any)["hits"].([]any)) != 0 {
		t.Fatalf("findInChat with no match: %v", m)
	}
	if m := call(old, map[string]any{"type": "findInChat", "sessionId": "nope", "query": "flaky"}, false); m["code"] != "not-found" {
		t.Fatalf("findInChat in no chat: %v", m)
	}
	f.smu.Lock()
	asked := slices.Clone(f.asked)
	f.asked = nil
	f.smu.Unlock()
	if slices.ContainsFunc(asked, func(a string) bool { return strings.HasPrefix(a, "g ") }) || !slices.Contains(asked, "a 100") || !slices.Contains(asked, "old 200") {
		t.Fatalf("finds %q", asked)
	}

	for _, bad := range []map[string]any{
		{"type": "findInChat", "query": "flaky"},
		{"type": "findInChat", "sessionId": "a", "query": "  "},
		{"type": "findInChat", "sessionId": "a", "query": strings.Repeat("é", 257)},
		{"type": "findInChat", "sessionId": "a", "query": "flaky", "limit": -1},
		{"type": "findInChat", "sessionId": "a", "query": "flaky", "limit": 5001},
		{"type": "searchChats", "query": "flaky", "limit": 101},
		{"type": "searchChats", "query": ""},
	} {
		n++
		bad["id"] = fmt.Sprint(n)
		old.send(t, bad)
		if m := expectResult(t, &v, old, fmt.Sprint(n), false); m["code"] != "invalid" {
			t.Fatalf("%v: %v", bad, m)
		}
	}
	if len(f.asked) != 0 {
		t.Fatalf("an invalid frame ran finds %q", f.asked)
	}

	all, _ := dial(t, hs, "", "")
	h := hi(goodToken, Protocol)
	h["capabilities"] = []string{"allProviders"}
	all.send(t, h)
	all.json(t)
	if got := ids(call(all, map[string]any{"type": "searchChats", "query": "flaky"}, true)); !slices.Equal(got, []string{"g 4 false", "old 2 true", "old2 2 true", "a 1 false"}) {
		t.Fatalf("searchChats with allProviders: %v", got)
	}

	bad, _ := dial(t, hs, "", "")
	bad.send(t, hi(gitToken, Protocol))
	if code, _ := bad.closed(t); code != 4001 {
		t.Fatalf("a token that is not web.json's: close %d, want 4001", code)
	}

	// A server whose chats search nothing: no capability, unsupported.
	plain, phs := newServer(t, fixed(goodToken))
	plain.Chats = newFakeChats(t)
	c, _ := dial(t, phs, "", "")
	c.send(t, hi(goodToken, Protocol))
	if caps := c.json(t)["capabilities"].([]any); slices.Contains(caps, any("findInChat")) || slices.Contains(caps, any("searchChats")) {
		t.Fatalf("capabilities without a searcher %v", caps)
	}
	c.send(t, map[string]any{"type": "searchChats", "id": "x", "query": "flaky"})
	if m := expectResult(t, &v, c, "x", false); m["code"] != "unsupported" {
		t.Fatalf("searchChats without a searcher: %v", m)
	}
}
