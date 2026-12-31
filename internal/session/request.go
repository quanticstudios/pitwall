package session

import (
	"errors"
	"net/url"
	"regexp"
	"strings"
)

// The kinds of AgentRequest.
const (
	AskSecret   = "secret"
	AskLink     = "link"
	AskHandoff  = "handoff"
	AskFeedback = "feedback"
)

// AgentRequest is a card a chat's agent shows the person with `pitwall
// request`. Every word of it is the agent's own claim. It never holds an
// answer.
type AgentRequest struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Title     string `json:"title"`
	Text      string `json:"text,omitempty"`     // why it asks, or the draft it wants feedback on
	URL       string `json:"url,omitempty"`      // where a secret comes from, or the link it suggests
	Agent     string `json:"agent,omitempty"`    // handoff: who it suggests
	Name      string `json:"name,omitempty"`     // secret: the variable Command gets
	Delivery  string `json:"delivery,omitempty"` // secret: env, or file, a path in the variable
	Command   string `json:"command,omitempty"`  // secret: the one command that gets it
	CreatedAt string `json:"createdAt"`
}

// AgentAnswer is the person's answer. Secret goes to the connection that
// asked and nowhere else: never into a delta, a log line or an error.
type AgentAnswer struct {
	Answer string `json:"answer"` // accept, decline
	Text   string `json:"text,omitempty"`
	URL    string `json:"url,omitempty"`
	Agent  string `json:"agent,omitempty"`
	Secret string `json:"-"`
}

// MaxSecret is the longest secret, in bytes.
const MaxSecret = 64 << 10

const (
	maxAskTitle = 200
	maxAskText  = 8 << 10
	maxAskURL   = 2 << 10
)

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)

// Check is why r cannot be shown, nil when it can.
func (r AgentRequest) Check() error {
	secret := r.Kind == AskSecret
	switch {
	case !secret && r.Kind != AskLink && r.Kind != AskHandoff && r.Kind != AskFeedback:
		return errors.New("a request is for a secret, a link, a handoff or feedback")
	case strings.TrimSpace(r.Title) == "" || len(r.Title) > maxAskTitle:
		return errors.New("a request needs a title of at most 200 bytes")
	case len(r.Text) > maxAskText || len(r.Command) > maxAskText:
		return errors.New("a request's text and command take at most 8 KiB each")
	case len(r.Agent) > maxAskTitle || r.Agent != "" && r.Kind != AskHandoff:
		return errors.New("only a handoff names an agent, in at most 200 bytes")
	case secret && !envName.MatchString(r.Name):
		return errors.New("a secret needs the name of an environment variable")
	case secret && r.Delivery != "env" && r.Delivery != "file":
		return errors.New("a secret goes to its command as env or file")
	case secret && r.Command == "":
		return errors.New("a secret needs the command that gets it")
	case !secret && r.Name+r.Delivery+r.Command != "":
		return errors.New("only a secret takes a name, a delivery and a command")
	}
	return checkLink(r.URL)
}

// Check is why a does not answer a request of kind, nil when it does. The
// error never holds what a says.
func (a AgentAnswer) Check(kind string) error {
	accept := a.Answer == "accept"
	switch {
	case !accept && a.Answer != "decline":
		return errors.New("an answer is accept or decline")
	case a.Secret != "" && (kind != AskSecret || !accept):
		return errors.New("only an accepted secret request takes a secret")
	case len(a.Text) > maxAskText || len(a.Agent) > maxAskTitle:
		return errors.New("an answer's text takes at most 8 KiB and its agent 200 bytes")
	case !accept:
		return checkLink(a.URL)
	case kind == AskSecret && (a.Secret == "" || len(a.Secret) > MaxSecret || strings.Contains(a.Secret, "\x00")):
		return errors.New("a secret takes 1 byte to 64 KiB, with no NUL")
	case kind == AskSecret && a.Text+a.URL+a.Agent != "":
		// why: the agent reads these; a client that put the value in one would show it.
		return errors.New("an accepted secret request takes only the secret")
	case kind == AskLink && a.URL == "" && strings.TrimSpace(a.Text) == "":
		return errors.New("an accepted link request needs a url or a text")
	case kind == AskHandoff && strings.TrimSpace(a.Agent) == "":
		return errors.New("an accepted handoff needs the agent that takes over")
	}
	return checkLink(a.URL)
}

// checkLink takes http and https links without a user or password; "" is
// none.
func checkLink(s string) error {
	if s == "" {
		return nil
	}
	u, err := url.Parse(s)
	if err != nil || len(s) > maxAskURL || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" || u.User != nil {
		return errors.New("a url is http or https, at most 2 KiB, with no user or password")
	}
	return nil
}
