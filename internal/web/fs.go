package web

// Workspace files (docs/web-protocol.md, Workspace files;
// docs/designs/eng-3894/fs.md): list, read, search and write the files of
// a chat's trusted repo top. The daemon's WorkspaceRoot is the gate, and
// internal/workfs holds the element rules; the phone's /api/file passes
// the same two. Every command runs in its own slot goroutine, never on the
// connection's reader.

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"runtime"
	"slices"
	"sync/atomic"

	"github.com/quanticstudios/pitwall/internal/workfs"
)

// WorkspaceFiles is implemented by a Chats that lets clients reach the
// files of a chat's trusted repo top. WorkspaceRoot opens it, or answers
// why not. The caller closes it.
type WorkspaceFiles interface {
	WorkspaceRoot(sessionID string) (*workfs.Root, error)
}

var (
	fsReads  = []string{"fsListDir", "fsReadFile", "fsSearchContent", "listIgnoredFiles"}
	fsWrites = []string{"fsWriteFile"}
	// fsServed: the operating systems whose rows in fs.md's table pass in a
	// gating CI job. macOS and Windows wait on theirs.
	fsServed = runtime.GOOS == "linux"
	fsSlots  = make(chan struct{}, 8) // workspace commands at once, across connections
)

// fsBlocked, for tests, runs in the slot goroutine before WorkspaceRoot.
var fsBlocked atomic.Pointer[func()]

type fsRequest struct {
	SessionID string  `json:"sessionId"`
	Path      string  `json:"path"`
	Text      *string `json:"text"`
	Query     string  `json:"query"`
	Limit     int     `json:"limit"`
}

// withFiles is caps with the fs commands c may send.
func (s *Server) withFiles(c *conn, caps []string) []string {
	if _, ok := s.Chats.(WorkspaceFiles); !ok || !fsServed {
		return caps
	}
	caps = append(caps, fsReads...)
	if c.gitWrite {
		caps = append(caps, fsWrites...)
	}
	return caps
}

// workspaceCommand runs an fs command; false for any other command.
func (s *Server) workspaceCommand(c *conn, typ, id string, msg []byte) bool {
	wf, isWF := s.Chats.(WorkspaceFiles)
	switch {
	case !slices.Contains(fsReads, typ) && !slices.Contains(fsWrites, typ):
		return false
	case !isWF || !fsServed:
		c.reply(result(id, "unsupported", typ+" is not served on "+runtime.GOOS+" in this release: its file system checks have not passed there"))
		return true
	}
	var f fsRequest
	if err := json.Unmarshal(msg, &f); err != nil {
		c.reply(result(id, "invalid", fmt.Sprintf("%s: %v", typ, err)))
		return true
	}
	switch {
	case f.SessionID == "":
		c.reply(result(id, "invalid", typ+" needs a sessionId"))
		return true
	case slices.Contains(fsWrites, typ) && !c.gitWrite:
		c.reply(result(id, "refused", typ+" needs the git.write scope: connect with the token pitwall web token --grant git.write adds to web.json"))
		return true
	case typ == "fsWriteFile" && f.Text == nil:
		c.reply(result(id, "invalid", "fsWriteFile needs text"))
		return true
	}
	select {
	case fsSlots <- struct{}{}:
	default:
		c.reply(result(id, "busy", "8 workspace commands are running: try again when one ends"))
		return true
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		select {
		case <-c.dead: // the client left: stop, and send nothing
		case <-ctx.Done():
		}
		cancel()
	}()
	go func() {
		defer func() { <-fsSlots }()
		defer cancel()
		if hook := fsBlocked.Load(); hook != nil {
			(*hook)()
		}
		data, warning, err := fsRun(ctx, wf, id, typ, f)
		switch {
		case ctx.Err() != nil:
		case err != nil:
			c.reply(result(id, code(err), err.Error()))
		default:
			res := ok(id, "", data)
			if warning != "" {
				res["warning"] = warning // after the commit point (README B9)
			}
			c.reply(res)
		}
	}()
	return true
}

func fsRun(ctx context.Context, wf WorkspaceFiles, id, typ string, f fsRequest) (data map[string]any, warning string, err error) {
	root, err := wf.WorkspaceRoot(f.SessionID)
	if err != nil {
		return nil, "", err
	}
	defer root.Close()
	if err := ctx.Err(); err != nil {
		return nil, "", err // the client left during the gate
	}
	switch typ {
	case "fsListDir":
		l, err := root.List(ctx, f.Path, f.Limit)
		if err != nil {
			return nil, "", err
		}
		return truncated(map[string]any{"entries": l.Entries, "skipped": l.Skipped}, l.TruncatedBy), "", nil
	case "fsReadFile":
		text, err := root.Read(f.Path)
		if err != nil {
			return nil, "", err
		}
		return map[string]any{"text": text}, "", nil
	case "listIgnoredFiles":
		l, err := root.Ignored(ctx, f.Limit)
		if err != nil {
			return nil, "", err
		}
		return map[string]any{"ignoredFiles": l.Files, "skipped": l.Skipped, "truncated": l.Truncated}, "", nil
	case "fsWriteFile":
		warning, err := root.Write(ctx, f.Path, *f.Text)
		return nil, warning, err
	}
	m, err := root.Search(ctx, f.Path, f.Query, f.Limit, len(mustJSON(searchReply(id, workfs.Matches{Skipped: math.MaxInt32, TruncatedBy: "deadline"}))))
	if err != nil {
		return nil, "", err
	}
	return searchReply(id, m)["data"].(map[string]any), "", nil
}

// searchReply is fsSearchContent's result for m.
func searchReply(id string, m workfs.Matches) map[string]any {
	if m.Matches == nil {
		m.Matches = []workfs.Match{}
	}
	return ok(id, "", truncated(map[string]any{"matches": m.Matches, "skipped": m.Skipped, "untrackedSearched": m.UntrackedSearched}, m.TruncatedBy))
}

// truncated is data with truncated and, when a bound was hit, which.
func truncated(data map[string]any, by string) map[string]any {
	data["truncated"] = by != ""
	if by != "" {
		data["truncatedBy"] = by
	}
	return data
}
