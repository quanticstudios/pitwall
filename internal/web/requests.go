package web

import (
	"encoding/json"

	chat "github.com/quanticstudios/pitwall/internal/session"
)

// RequestAnswerer is a Chats whose agents ask the person for things
// (docs/web-protocol.md, answerRequest). The cards are the snapshot's
// agentRequests.
type RequestAnswerer interface {
	AnswerRequest(sessionID, requestID string, a chat.AgentAnswer) error
}

// requestCommand runs answerRequest; false for any other command.
func (s *Server) requestCommand(c *conn, typ, id string, msg []byte) bool {
	h, served := s.Chats.(RequestAnswerer)
	if typ != "answerRequest" || !served {
		return false
	}
	if !c.has(RequestsScope) {
		c.reply(needs(id, typ, RequestsScope))
		return true
	}
	var f struct {
		SessionID string `json:"sessionId"`
		RequestID string `json:"requestId"`
		Secret    string `json:"secret"`
		chat.AgentAnswer
	}
	if json.Unmarshal(msg, &f) != nil {
		// why: the decoder's words can quote a value, and one is the secret.
		c.reply(result(id, "invalid", "answerRequest: a key has the wrong type"))
		return true
	}
	if f.SessionID == "" || f.RequestID == "" {
		c.reply(result(id, "invalid", "answerRequest needs a sessionId and a requestId"))
		return true
	}
	f.AgentAnswer.Secret = f.Secret
	if err := h.AnswerRequest(f.SessionID, f.RequestID, f.AgentAnswer); err != nil {
		c.reply(result(id, code(err), err.Error()))
		return true
	}
	c.reply(ok(id, "", nil))
	return true
}

// withScopes is caps with the scopes c has and the commands they allow.
func (s *Server) withScopes(c *conn, caps []string) []string {
	if _, ok := s.Chats.(RequestAnswerer); ok && c.has(RequestsScope) {
		caps = append(caps, RequestsScope, "answerRequest")
	}
	if _, ok := s.cloner().(FileCloner); ok && c.gitWrite && c.has(FilesScope) {
		caps = append(caps, FilesScope, "cloneFiles")
	}
	return caps
}
