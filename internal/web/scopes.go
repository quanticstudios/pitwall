package web

// Scopes past git.write (docs/web-protocol.md, Other scopes). Each has a
// token of its own in web.json, made by `pitwall web token --grant` and by
// nothing else, so a client that holds one gains nothing of the others.

import (
	"crypto/subtle"
	"fmt"
	"slices"
)

// RequestsScope lets a client answer what a chat's agent asks for.
const RequestsScope = "agent.requests"

// FilesScope lets a client add files to a clone (gitClone's files).
const FilesScope = "ignored.files"

// Scopes are the scopes --grant takes, git.write first.
var Scopes = []string{GitScope, RequestsScope, FilesScope, AccountsScope}

// GrantScope gives web.json a new token for scope; on, false, takes it
// away. The daemon reads it on every hello, as it does Token.
func GrantScope(path, scope string, on bool) (File, error) {
	if scope == GitScope {
		return Grant(path, on)
	}
	if !slices.Contains(Scopes, scope) {
		return File{}, fmt.Errorf("no scope %q", scope)
	}
	f, _ := Read(path)
	delete(f.Scopes, scope)
	if on {
		if f.Scopes == nil {
			f.Scopes = map[string]string{}
		}
		f.Scopes[scope] = newToken()
	}
	return f, write(path, f)
}

// scoped is the scopes token carries, nil for none.
func (s *Server) scoped(token string) (out []string) {
	if s.Scopes == nil || token == "" {
		return nil
	}
	granted, err := s.Scopes()
	if err != nil {
		return nil
	}
	for _, scope := range Scopes {
		if want := granted[scope]; tokenRe.MatchString(want) && subtle.ConstantTimeCompare([]byte(token), []byte(want)) == 1 {
			out = append(out, scope)
		}
	}
	return out
}

func (c *conn) has(scope string) bool { return slices.Contains(c.scopes, scope) }

// needs answers a command c may not send.
func needs(id, typ, scope string) map[string]any {
	return result(id, "refused", typ+" needs the "+scope+" scope: connect with the token pitwall web token --grant "+scope+" adds to web.json")
}
