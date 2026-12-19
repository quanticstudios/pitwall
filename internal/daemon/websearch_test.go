package daemon

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/quanticstudios/pitwall/internal/logs"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/session/fake"
)

// TestWebSearch: findInChat answers each item the query is in, with the
// item's id in the chat's snapshot and the line around its first match;
// it still finds the chat once archived, and searchChats ranks it, marked
// archived, above a live chat with fewer matches and leaves out one with
// none.
func TestWebSearch(t *testing.T) {
	root := t.TempDir()
	d, _, stop := runDaemon(t, &fakes{statsCalls: map[string]int{}}, func(o *Options) {
		o.Chats = root
		chatProvider(fake.Options{})(o)
	})
	t.Cleanup(stop)
	c := dialWeb(t, webOn(t, d), "search")
	start := func(prompt string) string {
		t.Helper()
		r := c.call(map[string]any{"type": "start", "dir": t.TempDir(), "provider": "claude", "prompt": prompt})
		id, _ := at(r, "data.sessionId").(string)
		if id == "" {
			t.Fatalf("start: %v", r)
		}
		waitTurns(t, chatHub{d}, id, 1)
		return id
	}
	a := start("the Flaky resize test is flaky")
	b := start("one flaky line")
	start("nothing here")

	r := c.call(map[string]any{"type": "findInChat", "sessionId": a, "query": "FLAKY"})
	hits, _ := at(r, "data.hits").([]any)
	if r["ok"] != true || len(hits) != 2 || at(r, "data.truncated") != false {
		t.Fatalf("findInChat: %v", r)
	}
	content := at(c.call(map[string]any{"type": "read", "sessionId": a}), "data.snapshot.content").([]any)
	for i, h := range hits {
		ex, _ := at(h, "excerpt").(string)
		off := int(at(h, "excerptAt").(float64))
		if at(h, "matches") != float64(2) || strings.ToLower(string([]rune(ex)[off:off+5])) != "flaky" {
			t.Errorf("hit %d: %v", i, h)
		}
		found := false
		for _, it := range content {
			found = found || at(it, "id") == at(h, "itemId")
		}
		if !found {
			t.Errorf("hit %d names no item read serves: %v", i, h)
		}
	}
	if r := c.call(map[string]any{"type": "findInChat", "sessionId": "nope", "query": "flaky"}); r["code"] != "not-found" {
		t.Fatalf("findInChat in no chat: %v", r)
	}

	if r := c.call(map[string]any{"type": "archive", "sessionId": a}); r["ok"] != true {
		t.Fatalf("archive: %v", r)
	}
	waitUntil(t, "a find in the archived chat", func() bool {
		hits, _ := at(c.call(map[string]any{"type": "findInChat", "sessionId": a, "query": "flaky"}), "data.hits").([]any)
		return len(hits) == 2
	})
	r = c.call(map[string]any{"type": "searchChats", "query": "flaky"})
	res, _ := at(r, "data.results").([]any)
	if len(res) != 2 || at(res[0], "sessionId") != a || at(res[0], "archived") != true || at(res[0], "matches") != float64(4) ||
		at(res[1], "sessionId") != b || at(res[1], "archived") != false || at(res[1], "matches") != float64(2) {
		t.Fatalf("searchChats: %v", r)
	}
}

// TestFindInPaneChatRedacts: a pane chat's find runs over the redacted
// text read serves it, so it cannot tell a client what a secret is.
func TestFindInPaneChatRedacts(t *testing.T) {
	const secret = "ghp_0123456789abcdefghijklmnopqrstuvwxyzAB"
	if !strings.Contains(logs.Redact("token "+secret), logs.Redacted) {
		t.Fatal("logs.Redact keeps the test's secret: pick another")
	}
	d, _, _ := remoteDaemon(t)
	path := filepath.Join(t.TempDir(), "s.jsonl")
	line := `{"type":"user","uuid":"p1","timestamp":"2026-11-18T10:00:00Z","message":{"role":"user","content":"the flaky test uses ` + secret + `"}}` + "\n"
	if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	d.st.Panes[0].Transcript, d.st.Panes[0].Provider = path, model.ProviderClaude
	d.mu.Unlock()
	h := chatHub{d}
	ctx := context.Background()
	if hits, _, err := h.FindInChat(ctx, "a", "ghp_0123", 10); err != nil || len(hits) != 0 {
		t.Fatalf("a find for the secret: %+v, %v", hits, err)
	}
	hits, _, err := h.FindInChat(ctx, "a", "flaky", 10)
	if err != nil || len(hits) != 1 || hits[0].ItemID != "p1" || strings.Contains(hits[0].Excerpt, "ghp_") || !strings.Contains(hits[0].Excerpt, logs.Redacted) {
		t.Fatalf("find: %+v, %v", hits, err)
	}
	// The GUI's own find still sees the text as stored.
	if got := d.chatFind(proto.ChatFind{Chat: "a", Query: "ghp_0123"}); len(got.Hits) != 1 {
		t.Fatalf("chatFind: %+v", got)
	}
}
