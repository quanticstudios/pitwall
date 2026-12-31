package session

import (
	"strings"
	"testing"
)

func TestAgentRequestCheck(t *testing.T) {
	secret := AgentRequest{Kind: AskSecret, Title: "Deploy key", Name: "DEPLOY_KEY", Delivery: "env", Command: "./deploy"}
	with := func(f func(*AgentRequest)) AgentRequest { r := secret; f(&r); return r }
	for _, c := range []struct {
		name string
		r    AgentRequest
		ok   bool
	}{
		{"secret", secret, true},
		{"secret as a file", with(func(r *AgentRequest) { r.Delivery = "file" }), true},
		{"link", AgentRequest{Kind: AskLink, Title: "Which machine?"}, true},
		{"handoff", AgentRequest{Kind: AskHandoff, Title: "Let Codex go on", Agent: "codex"}, true},
		{"feedback", AgentRequest{Kind: AskFeedback, Title: "How is this?", Text: "A draft"}, true},
		{"no title", with(func(r *AgentRequest) { r.Title = " " }), false},
		{"unknown kind", with(func(r *AgentRequest) { r.Kind = "approval" }), false},
		{"no command", with(func(r *AgentRequest) { r.Command = "" }), false},
		{"bad delivery", with(func(r *AgentRequest) { r.Delivery = "text" }), false},
		{"bad name", with(func(r *AgentRequest) { r.Name = "A=B" }), false},
		{"long title", with(func(r *AgentRequest) { r.Title = strings.Repeat("x", 201) }), false},
		{"long text", with(func(r *AgentRequest) { r.Text = strings.Repeat("x", 8<<10+1) }), false},
		{"file url", with(func(r *AgentRequest) { r.URL = "file:///etc/passwd" }), false},
		{"url with a password", with(func(r *AgentRequest) { r.URL = "https://a:b@example.com" }), false},
		{"name on a link", AgentRequest{Kind: AskLink, Title: "x", Name: "A"}, false},
	} {
		if err := c.r.Check(); (err == nil) != c.ok {
			t.Errorf("%s: %v, want ok %v", c.name, err, c.ok)
		}
	}
}

func TestAgentAnswerCheck(t *testing.T) {
	for _, c := range []struct {
		name, kind string
		a          AgentAnswer
		ok         bool
	}{
		{"secret", AskSecret, AgentAnswer{Answer: "accept", Secret: "v"}, true},
		{"no secret", AskSecret, AgentAnswer{Answer: "accept"}, false},
		{"long secret", AskSecret, AgentAnswer{Answer: "accept", Secret: strings.Repeat("v", MaxSecret+1)}, false},
		{"NUL in a secret", AskSecret, AgentAnswer{Answer: "accept", Secret: "a\x00b"}, false},
		{"secret in the text", AskSecret, AgentAnswer{Answer: "accept", Secret: "v", Text: "it is v"}, false},
		{"secret declined", AskSecret, AgentAnswer{Answer: "decline", Text: "use staging"}, true},
		{"secret with a decline", AskSecret, AgentAnswer{Answer: "decline", Secret: "v"}, false},
		{"secret for a link", AskLink, AgentAnswer{Answer: "accept", URL: "https://example.com", Secret: "v"}, false},
		{"link", AskLink, AgentAnswer{Answer: "accept", URL: "https://example.com/x"}, true},
		{"link by name", AskLink, AgentAnswer{Answer: "accept", Text: "box"}, true},
		{"empty link", AskLink, AgentAnswer{Answer: "accept"}, false},
		{"script link", AskLink, AgentAnswer{Answer: "accept", URL: "javascript:alert(1)"}, false},
		{"handoff", AskHandoff, AgentAnswer{Answer: "accept", Agent: "codex"}, true},
		{"handoff to nobody", AskHandoff, AgentAnswer{Answer: "accept"}, false},
		{"feedback", AskFeedback, AgentAnswer{Answer: "accept"}, true},
		{"unknown answer", AskFeedback, AgentAnswer{Answer: "maybe"}, false},
	} {
		err := c.a.Check(c.kind)
		if (err == nil) != c.ok {
			t.Errorf("%s: %v, want ok %v", c.name, err, c.ok)
		}
	}
}
