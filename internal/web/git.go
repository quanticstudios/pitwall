package web

// Git (docs/web-protocol.md, Git): a session's branches, status, commits,
// pushes and pull requests. gitRequest is where they are authorized: reads
// work with any token; writes, mergePR and approveWorkflows included, need the git.write scope,
// which only the token `pitwall web token --grant git.write` adds to
// web.json carries. A browser session, a paired phone and the plain
// web.json token never get it.

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"slices"
	"strings"
)

// GitScope is the capability a connection with git writes is welcomed with.
const GitScope = "git.write"

// FleetScope is the capability a connection that may act on the fleet is
// welcomed with (fleet_act.go).
const FleetScope = "fleet.act"

// RichChecks is the capability a client sends in its hello to get each
// list entry's checks with their detail (docs/web-protocol.md, prChecks).
const RichChecks = "richChecks"

// DeleteBranch is the capability a git.write connection is welcomed with
// when mergePR serves deleteBranch (docs/web-protocol.md, mergePR).
const DeleteBranch = "deleteBranch"

// BranchDeleter is a Git that says whether its mergePR serves deleteBranch.
type BranchDeleter interface{ DeletesBranches() bool }

// Git runs the git commands of a chat's tab. A Chats that is also a Git
// serves gitReads, and gitWrites on a connection with GitScope.
type Git interface {
	// Git runs r.Type for chat r.SessionID and returns its result's data.
	Git(ctx context.Context, r GitRequest) (map[string]any, error)
}

var (
	gitReads  = []string{"listRefs", "gitStatus", "prChecks", "refreshPR"}
	gitWrites = []string{"switchBranch", "createBranch", "gitStage", "gitCommit", "gitPush", "gitPull", "gitInit", "createPR", "editPR", "mergePR", "approveWorkflows"}
)

// GitRequest is every git command's keys; each reads its own. None names
// a folder, a program or a flag: the daemon picks them from the chat.
type GitRequest struct {
	Type           string   `json:"type"`
	SessionID      string   `json:"sessionId"`
	Query          string   `json:"query"`
	Offset         int      `json:"offset"`
	Limit          int      `json:"limit"`
	Branch         string   `json:"branch"`
	Base           string   `json:"base"`
	ExpectedBranch string   `json:"expectedBranch"`
	ExpectedURL    string   `json:"expectedUrl"`
	ExpectedHead   string   `json:"expectedHead"`
	Paths          []string `json:"paths"`
	Unstage        bool     `json:"unstage"`
	Message        string   `json:"message"`
	Title          string   `json:"title"`
	Body           string   `json:"body"`
	Draft          *bool    `json:"draft"`
	Method         string   `json:"method"`
	Auto           bool     `json:"auto"`
	DeleteBranch   bool     `json:"deleteBranch"`
}

// gitWrite reports whether token is web.json's git.write token.
func (s *Server) gitWrite(token string) bool { return granted(s.GitWrite, token) }

// fleetAct reports whether token is web.json's fleet.act token.
func (s *Server) fleetAct(token string) bool { return granted(s.FleetAct, token) }

// granted reports whether token is the scope's token that read returns.
func granted(read func() (string, error), token string) bool {
	if read == nil || token == "" {
		return false
	}
	want, err := read()
	return err == nil && tokenRe.MatchString(want) && subtle.ConstantTimeCompare([]byte(token), []byte(want)) == 1
}

// withGit is caps with richChecks when there are pull requests, and the
// git commands c may send.
func (s *Server) withGit(c *conn, caps []string) []string {
	if _, ok := s.Chats.(Forge); ok {
		caps = append(caps, RichChecks)
	}
	if _, ok := s.Chats.(Git); !ok {
		return caps
	}
	if !c.gitWrite {
		return append(caps, gitReads...)
	}
	caps = slices.Concat(caps, gitReads, gitWrites, []string{GitScope})
	if d, ok := s.Chats.(BranchDeleter); ok && d.DeletesBranches() {
		caps = append(caps, DeleteBranch)
	}
	if s.cloner() != nil {
		caps = append(caps, "gitClone")
	}
	return caps
}

// gitRequest decodes a git command and decides whether c may send it;
// false when it has answered id already. A frame that does not decode
// whole, or has a null key, is refused before anything runs.
func (s *Server) gitRequest(c *conn, typ, id string, msg []byte) (GitRequest, bool) {
	var r GitRequest
	var keys map[string]json.RawMessage
	err := json.Unmarshal(msg, &keys)
	for k, v := range keys {
		if string(v) == "null" {
			err = errors.New(k + " is null")
		}
	}
	if err == nil {
		err = json.Unmarshal(msg, &r)
	}
	if err != nil {
		c.reply(result(id, "invalid", typ+": "+err.Error()))
		return r, false
	}
	r.Type = typ
	if !slices.Contains(gitReads, typ) && !c.gitWrite {
		c.reply(result(id, "refused", typ+" needs the git.write scope: connect with the token pitwall web token --grant git.write adds to web.json"))
		return r, false
	}
	if why := r.check(); why != "" {
		c.reply(result(id, "invalid", why))
		return r, false
	}
	return r, true
}

// check is why r is malformed, "" when it is not.
func (r *GitRequest) check() string {
	if r.Limit == 0 {
		r.Limit = 100
	}
	switch {
	case r.SessionID == "":
		return r.Type + " needs a sessionId"
	case r.Offset < 0 || r.Limit < 1 || r.Limit > 500:
		return "offset is 0 or more and limit 1 to 500"
	case len(r.Paths) > 1000 || len(r.Message) > 64<<10 || len(r.Body) > 64<<10 || len(r.Title) > 256 || len(r.Query) > 256:
		return "too many paths, or a message, body, title or query too long"
	}
	switch r.Type {
	case "switchBranch", "createBranch":
		if r.Branch == "" {
			return r.Type + " needs a branch"
		}
	case "gitStage":
		if len(r.Paths) == 0 {
			return "gitStage needs paths"
		}
	case "gitCommit", "gitPush", "gitPull":
		if r.ExpectedBranch == "" {
			return r.Type + " needs the expectedBranch the client shows"
		}
		if r.Type == "gitCommit" && strings.TrimSpace(r.Message) == "" {
			return "gitCommit needs a message"
		}
	case "createPR":
		if r.Title == "" {
			return "createPR needs a title"
		}
	case "editPR":
		if r.Draft == nil {
			return "editPR needs draft"
		}
	case "mergePR", "approveWorkflows":
		if r.ExpectedHead == "" {
			return r.Type + " needs the expectedHead the client shows"
		}
		if r.Method != "" && r.Method != "merge" && r.Method != "squash" && r.Method != "rebase" {
			return `mergePR's method is "merge", "squash" or "rebase"`
		}
	}
	return ""
}

// gitCommand runs a command of gitReads or gitWrites; false for any other,
// or when Chats is no Git. Like the forge's, it answers from a goroutine.
func (s *Server) gitCommand(c *conn, typ, id string, msg []byte) bool {
	g, ok := s.Chats.(Git)
	if !ok || !slices.Contains(gitWrites, typ) && !slices.Contains(gitReads, typ) {
		return false
	}
	if r, ok := s.gitRequest(c, typ, id, msg); ok {
		s.runGit(c, g, id, r)
	}
	return true
}

// runGit answers r from a goroutine.
func (s *Server) runGit(c *conn, g Git, id string, r GitRequest) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), forgeTimeout)
		defer cancel()
		if r.DeleteBranch {
			// why: a deletion the client is gone for stops before its push (deleteBranch.md, Cancellation); the daemon keeps the merge itself running.
			go func() {
				select {
				case <-c.dead:
					cancel()
				case <-ctx.Done():
				}
			}()
		}
		data, err := g.Git(ctx, r)
		if err != nil {
			c.reply(result(id, code(err), err.Error()))
			return
		}
		r := ok(id, "", data)
		// why: a warning after the commit point is the result's own key (B9), not its data's.
		if w, _ := data["warning"].(string); w != "" {
			delete(data, "warning")
			r["warning"] = w
		}
		c.reply(r)
	}()
}
