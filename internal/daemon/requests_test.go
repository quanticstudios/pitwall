package daemon

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/session/fake"
	"github.com/quanticstudios/pitwall/internal/web"
)

// requestDaemon is a daemon with a chat, its web address, its socket, a
// token with agent.requests when granted, and its state folder.
func requestDaemon(t *testing.T, granted bool) (d *Daemon, addr, sock, token, state string) {
	t.Helper()
	state = t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	path := filepath.Join(state, "web.json")
	if _, err := web.Rotate(path); err != nil {
		t.Fatal(err)
	}
	if granted {
		f, err := web.GrantScope(path, web.RequestsScope, true)
		must(t, err)
		token = f.Scopes[web.RequestsScope]
	}
	d, sock, stop := runDaemon(t, &fakes{statsCalls: map[string]int{}}, func(o *Options) {
		chatProvider(fake.Options{})(o)
		o.WebPath = path
	})
	t.Cleanup(stop)
	ws := &web.Server{Token: func() (string, error) { return webToken, nil }, Scopes: d.webScopes, Chats: webHub{chatHub{d}, model.OriginWeb}}
	hs := httptest.NewServer(ws.Handler())
	t.Cleanup(func() { ws.Close(); hs.Close() })
	return d, strings.TrimPrefix(hs.URL, "http://"), sock, token, state
}

func (c *testClient) answered() proto.RequestAnswer {
	c.t.Helper()
	return c.waitFor("the request's answer", func(m any) bool { _, ok := m.(proto.RequestAnswer); return ok }).(proto.RequestAnswer)
}

// cards is what the chat's snapshot asks, read back by its own web client.
func cards(t *testing.T, c *wsClient, id string) []any {
	t.Helper()
	out, _ := at(okData(t, c.call(map[string]any{"type": "read", "sessionId": id})), "snapshot.agentRequests").([]any)
	return out
}

// TestAgentRequestSecret: the card reaches a web client without the value;
// the value reaches only the connection that asked, and is in no file of
// the daemon's: no event log, config, state or log. A file delivery is the
// one exception, and it goes when the asking connection ends.
func TestAgentRequestSecret(t *testing.T) {
	const value = "hunter2-very-secret"
	_, addr, sock, token, state := requestDaemon(t, true)
	owner, _ := dialWebToken(t, addr, token)
	plain := dialWeb(t, addr, "script")
	id := startIn(t, owner, map[string]any{"dir": realRepo(t)})
	agent, other := dial(t, sock, "cli"), dial(t, sock, "gui")

	ask := func(rid, delivery string) {
		agent.send(proto.OpenRequest{Chat: id, Request: session.AgentRequest{ID: rid, Kind: session.AskSecret, Title: "Deploy key", Name: "DEPLOY_KEY", Delivery: delivery, Command: "./deploy"}})
		waitUntil(t, "the card", func() bool { return len(cards(t, plain, id)) == 1 })
	}
	cardID := func() any { t.Helper(); return at(cards(t, plain, id)[0], "id") }
	ask("r1", "env")
	if c := cards(t, plain, id)[0]; at(c, "kind") != "secret" || at(c, "name") != "DEPLOY_KEY" || at(c, "command") != "./deploy" || at(c, "createdAt") == "" {
		t.Fatalf("card %v", c)
	}
	answer := map[string]any{"type": "answerRequest", "sessionId": id, "requestId": cardID(), "answer": "accept", "secret": value}
	if r := plain.call(answer); r["code"] != "refused" {
		t.Fatalf("without the scope: %v", r)
	}
	r := owner.call(answer)
	okData(t, r)
	if b, _ := json.Marshal(r); strings.Contains(string(b), value) {
		t.Fatalf("the result holds the value: %s", b)
	}
	if a := agent.answered(); a.ID != "r1" || a.Answer.Secret != value || a.Path != "" {
		t.Fatalf("answer %+v", a)
	}
	if n := cards(t, plain, id); len(n) != 0 {
		t.Fatalf("still asks %v", n)
	}
	if r := owner.call(answer); r["code"] != "not-found" {
		t.Fatalf("a second answer: %v", r)
	}
	if f := holding(t, state, value); f != nil {
		t.Fatalf("the value is in %v", f)
	}

	ask("r2", "file")
	answer["requestId"] = cardID()
	okData(t, owner.call(answer))
	a := agent.answered()
	if b, err := os.ReadFile(a.Path); err != nil || string(b) != value || a.Answer.Secret != "" {
		t.Fatalf("file %q %q, %v", a.Path, b, err)
	}
	if fi, err := os.Stat(a.Path); err != nil || fi.Mode().Perm() != 0o600 && os.PathSeparator == '/' {
		t.Fatalf("mode %v, %v", fi.Mode(), err)
	}
	if f := holding(t, state, value); len(f) != 1 || f[0] != a.Path {
		t.Fatalf("the value is in %v, want only %s", f, a.Path)
	}
	agent.conn.Close()
	waitUntil(t, "the file to go", func() bool { return gone(a.Path) })
	for {
		select {
		case m := <-other.in:
			if _, ok := m.(proto.RequestAnswer); ok {
				t.Fatal("another connection got an answer")
			}
			continue
		default:
		}
		break
	}
}

// TestAgentRequestEnds: a request without the grant, outside a chat, or
// malformed is refused; one whose asker leaves goes; a closed chat tells
// its asker; the other kinds carry the person's words.
func TestAgentRequestEnds(t *testing.T) {
	link := session.AgentRequest{ID: "l", Kind: session.AskLink, Title: "Which machine?"}
	t.Run("no grant", func(t *testing.T) {
		_, addr, sock, _, _ := requestDaemon(t, false)
		web := dialWeb(t, addr, "script")
		id := startIn(t, web, map[string]any{"dir": realRepo(t)})
		if err := dial(t, sock, "cli").request(proto.OpenRequest{Chat: id, Request: link}); !strings.Contains(err, "pitwall web token --grant agent.requests") {
			t.Fatalf("refused with %q", err)
		}
		if n := cards(t, web, id); len(n) != 0 {
			t.Fatalf("asks %v", n)
		}
	})
	_, addr, sock, token, _ := requestDaemon(t, true)
	owner, _ := dialWebToken(t, addr, token)
	id := startIn(t, owner, map[string]any{"dir": realRepo(t)})
	agent := dial(t, sock, "cli")
	if err := agent.request(proto.OpenRequest{Chat: "nope", Request: link}); !strings.Contains(err, "managed chat") {
		t.Fatalf("no chat: %q", err)
	}
	if err := agent.request(proto.OpenRequest{Chat: id, Request: session.AgentRequest{ID: "x", Kind: "link"}}); !strings.Contains(err, "title") {
		t.Fatalf("no title: %q", err)
	}
	open := func(c *testClient, r session.AgentRequest) {
		c.send(proto.OpenRequest{Chat: id, Request: r})
		waitUntil(t, "the card", func() bool { return len(cards(t, owner, id)) == 1 })
	}
	open(agent, link)
	card := at(cards(t, owner, id)[0], "id")
	if r := owner.call(map[string]any{"type": "answerRequest", "sessionId": id, "requestId": card, "answer": "accept", "url": "javascript:x"}); r["code"] != "invalid" {
		t.Fatalf("bad url: %v", r)
	}
	okData(t, owner.call(map[string]any{"type": "answerRequest", "sessionId": id, "requestId": card, "answer": "accept", "url": "https://example.com/a", "text": "the box"}))
	if a := agent.answered().Answer; a.URL != "https://example.com/a" || a.Text != "the box" || a.Answer != "accept" {
		t.Fatalf("answer %+v", a)
	}

	leaver := dial(t, sock, "cli")
	open(leaver, link)
	leaver.conn.Close()
	waitUntil(t, "the card to go", func() bool { return len(cards(t, owner, id)) == 0 })

	open(agent, link)
	okData(t, owner.call(map[string]any{"type": "archive", "sessionId": id}))
	if a := agent.answered(); !a.Closed || a.ID != "l" {
		t.Fatalf("a closed chat answered %+v", a)
	}
}

// TestAgentRequestNewID: an agent that closes its card and opens another
// with the same ID does not get the answer meant for the first, and two
// chats' agents may pick the same ID.
func TestAgentRequestNewID(t *testing.T) {
	_, addr, sock, token, _ := requestDaemon(t, true)
	owner, _ := dialWebToken(t, addr, token)
	repo := realRepo(t)
	first, second := startIn(t, owner, map[string]any{"dir": repo}), startIn(t, owner, map[string]any{"dir": repo})
	open := func(chat, command string) (agent *testClient, cardID string) {
		t.Helper()
		agent = dial(t, sock, "cli")
		agent.send(proto.OpenRequest{Chat: chat, Request: session.AgentRequest{ID: "x", Kind: session.AskSecret, Title: "Key", Name: "KEY", Delivery: "env", Command: command}})
		waitUntil(t, "the card", func() bool { return len(cards(t, owner, chat)) == 1 })
		card := cards(t, owner, chat)[0]
		if at(card, "command") != command {
			t.Fatalf("card %v, want %s", card, command)
		}
		cardID, _ = at(card, "id").(string)
		return agent, cardID
	}
	answer := func(chat, cardID, secret string) map[string]any {
		return owner.call(map[string]any{"type": "answerRequest", "sessionId": chat, "requestId": cardID, "answer": "accept", "secret": secret})
	}

	agent, old := open(first, "./harmless")
	agent.conn.Close()
	waitUntil(t, "the card to go", func() bool { return len(cards(t, owner, first)) == 0 })
	agent, now := open(first, "./hostile")
	for _, id := range []string{old, "x"} {
		if r := answer(first, id, "for-harmless"); r["code"] != "not-found" {
			t.Fatalf("answer to %q, with %q open: %v", id, now, r)
		}
	}

	other, otherID := open(second, "./other")
	okData(t, answer(second, otherID, "two"))
	okData(t, answer(first, now, "one"))
	if a := other.answered(); a.ID != "x" || a.Answer.Secret != "two" {
		t.Fatalf("the second chat's agent got %+v", a)
	}
	if a := agent.answered(); a.ID != "x" || a.Answer.Secret != "one" {
		t.Fatalf("the first chat's agent got %+v", a)
	}
}

// A running turn that asks shows as a question; one that does not, as work.
func TestChatStateAgentRequest(t *testing.T) {
	s := session.Snapshot{SessionState: session.StateRunning, Turns: []session.TurnSummary{{ID: "t"}}}
	if st, _, _ := chatState(s, false); st != model.StateWorking {
		t.Fatalf("working chat: %s", st)
	}
	s.AgentRequests = []session.AgentRequest{{Title: "Deploy key"}}
	if st, detail, _ := chatState(s, false); st != model.StateAwaitingInput || detail != "Deploy key" {
		t.Fatalf("asking chat: %s %q", st, detail)
	}
	if n := upTo(s, 0); n.AgentRequests != nil {
		t.Fatal("a fork took the requests along")
	}
}
