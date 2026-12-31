package web

import (
	"path/filepath"
	"slices"
	"testing"

	chat "github.com/quanticstudios/pitwall/internal/session"
)

const scopeToken = "1f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"

// TestGrantScopes: each scope has a token of its own in web.json, absent
// until granted; rotate replaces it and a revoke takes only that one.
func TestGrantScopes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "web.json")
	if _, err := Rotate(path); err != nil {
		t.Fatal(err)
	}
	if f, err := Read(path); err != nil || len(f.Scopes) != 0 || f.GitWrite != "" {
		t.Fatalf("a new web.json grants %v, %q, %v", f.Scopes, f.GitWrite, err)
	}
	for _, s := range []string{GitScope, RequestsScope} {
		if _, err := GrantScope(path, s, true); err != nil {
			t.Fatal(err)
		}
	}
	a, _ := Read(path)
	if !tokenRe.MatchString(a.Scopes[RequestsScope]) || !tokenRe.MatchString(a.GitWrite) || a.Scopes[RequestsScope] == a.GitWrite || a.Scopes[RequestsScope] == a.Token {
		t.Fatalf("granted %+v", a)
	}
	b, err := Rotate(path)
	if err != nil || b.Scopes[RequestsScope] == a.Scopes[RequestsScope] || !tokenRe.MatchString(b.Scopes[RequestsScope]) {
		t.Fatalf("rotated %+v, %v", b, err)
	}
	c, err := GrantScope(path, RequestsScope, false)
	if err != nil || c.Scopes[RequestsScope] != "" || c.GitWrite != b.GitWrite {
		t.Fatalf("revoked %+v, %v", c, err)
	}
	if _, err := GrantScope(path, "everything", true); err == nil {
		t.Fatal("an unknown scope was granted")
	}
}

type fakeAnswers struct {
	*fakeGit
	got chan chat.AgentAnswer
}

func (f *fakeAnswers) AnswerRequest(_, _ string, a chat.AgentAnswer) error {
	f.got <- a
	return nil
}

// TestAnswerRequestScope: answerRequest is offered and runs only with
// agent.requests, whether its token is hello's or one of scopeTokens. The
// plain and git.write tokens gain nothing, and a wrong scope token adds
// nothing.
func TestAnswerRequestScope(t *testing.T) {
	g, s, hs := gitServer(t)
	s.GitWrite = fixed(gitToken)
	s.Scopes = func() (map[string]string, error) { return map[string]string{RequestsScope: scopeToken}, nil }
	f := &fakeAnswers{fakeGit: g, got: make(chan chat.AgentAnswer, 1)}
	s.Chats = f
	var v viewer
	for _, c := range []struct {
		name, token string
		extra       []string
		scope, git  bool
	}{
		{"plain", goodToken, nil, false, false},
		{"git.write", gitToken, nil, false, true},
		{"a wrong scope token", goodToken, []string{"nope", ""}, false, false},
		{"scope token alone", scopeToken, nil, true, false},
		{"plain and scope", goodToken, []string{scopeToken}, true, false},
		{"git and scope", gitToken, []string{scopeToken}, true, true},
		{"scope and git", scopeToken, []string{gitToken}, true, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			conn, _ := dial(t, hs, "", "")
			h := hi(c.token, Protocol)
			if c.extra != nil {
				h["scopeTokens"] = c.extra
			}
			conn.send(t, h)
			caps := conn.json(t)["capabilities"].([]any)
			for name, want := range map[string]bool{"answerRequest": c.scope, RequestsScope: c.scope, GitScope: c.git} {
				if slices.Contains(caps, any(name)) != want {
					t.Errorf("offers %s: %v, want %v", name, !want, want)
				}
			}
			conn.send(t, map[string]any{"type": "answerRequest", "id": "1", "sessionId": "chat-1", "requestId": "r", "answer": "accept", "secret": "s3cret"})
			m := expectResult(t, &v, conn, "1", c.scope)
			if !c.scope && (m["code"] != "refused" || len(f.got) != 0) {
				t.Fatalf("without the scope: %v, ran %d", m, len(f.got))
			}
			if c.scope {
				if a := <-f.got; a.Secret != "s3cret" {
					t.Fatalf("answered %+v", a)
				}
			}
		})
	}
}

// TestScopeTokensTogether: one connection can hold every scope, and
// welcome names each capability once.
func TestScopeTokensTogether(t *testing.T) {
	g, s, hs := gitServer(t)
	s.GitWrite, s.FleetAct = fixed(gitToken), fixed(actToken)
	s.Scopes = func() (map[string]string, error) { return map[string]string{RequestsScope: scopeToken}, nil }
	s.Chats, s.Fleet = &fakeAnswers{fakeGit: g}, &fakeActor{}
	conn, _ := dial(t, hs, "", "")
	h := hi(goodToken, Protocol)
	h["scopeTokens"] = []string{gitToken, actToken, scopeToken, scopeToken}
	conn.send(t, h)
	seen := map[any]int{}
	for _, c := range conn.json(t)["capabilities"].([]any) {
		if seen[c]++; seen[c] > 1 {
			t.Errorf("welcome names %v twice", c)
		}
	}
	for _, c := range []string{GitScope, FleetScope, RequestsScope} {
		if seen[c] == 0 {
			t.Errorf("no %s", c)
		}
	}
}

// A frame that does not decode answers without a word of it, since it may
// hold the secret.
func TestAnswerRequestBadFrame(t *testing.T) {
	g, s, hs := gitServer(t)
	s.Scopes = func() (map[string]string, error) { return map[string]string{RequestsScope: scopeToken}, nil }
	s.Chats = &fakeAnswers{fakeGit: g}
	var v viewer
	conn, _ := dial(t, hs, "", "")
	conn.send(t, hi(scopeToken, Protocol))
	conn.json(t)
	conn.send(t, map[string]any{"type": "answerRequest", "id": "1", "sessionId": "chat-1", "requestId": "r", "answer": "accept", "secret": 90210})
	if m := expectResult(t, &v, conn, "1", false); m["code"] != "invalid" || m["message"] != "answerRequest: a key has the wrong type" {
		t.Fatalf("%v", m)
	}
}
