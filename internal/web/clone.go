package web

import (
	"context"
	"encoding/json"
	"errors"
	"runtime"
	"time"

	"github.com/quanticstudios/pitwall/internal/clone"
)

// Cloner is a Chats that serves gitClone (docs/web-protocol.md, gitClone).
type Cloner interface {
	// CanClone reports whether the daemon has its staging folder for clones.
	CanClone() bool
	// GitClone clones url into path, a new folder below chat sessionID's
	// trusted repo top, sending progress as git moves. warning, on success,
	// is what cleanup was left for the next start.
	GitClone(ctx context.Context, sessionID, url, path string, progress func(phase string, percent int)) (warning string, err error)
}

// FileCloner is a Cloner that adds the files a person picked on another
// machine to the clone, before it is published: all of them, or no clone.
type FileCloner interface {
	GitCloneFiles(ctx context.Context, sessionID, url, path string, files []clone.File, progress func(phase string, percent int)) (warning string, err error)
}

// cloneOS: gitClone is served only on an OS whose row of clone.md's table
// passes in a gating CI job. macOS and Windows wait for theirs.
var cloneOS = runtime.GOOS == "linux"

var (
	cloneTimeout = 10 * time.Minute
	clones       = make(chan struct{}, 2) // clones at once, across connections
)

// cloner is Chats as a Cloner that can clone here, nil when it cannot.
func (s *Server) cloner() Cloner {
	if cl, ok := s.Chats.(Cloner); ok && cloneOS && cl.CanClone() {
		return cl
	}
	return nil
}

// cloneCommand runs gitClone; false for any other command. It needs the
// git.write scope, and answers from a goroutine.
func (s *Server) cloneCommand(c *conn, typ, id string, msg []byte) bool {
	if typ != "gitClone" {
		return false
	}
	cl := s.cloner()
	switch {
	case cl == nil:
		c.reply(result(id, "unsupported", "gitClone is not served on "+runtime.GOOS+" in this release"))
		return true
	case !c.gitWrite:
		c.reply(result(id, "refused", "gitClone needs the git.write scope: connect with the token pitwall web token --grant git.write adds to web.json"))
		return true
	}
	var f struct {
		SessionID string `json:"sessionId"`
		URL       string `json:"url"`
		Path      string `json:"path"`
		// Files need FilesScope too.
		Files []clone.File `json:"files"`
	}
	if json.Unmarshal(msg, &f) != nil { // why: the error could quote a file's text
		c.reply(result(id, "invalid", "gitClone: a key has the wrong type"))
		return true
	}
	if f.SessionID == "" || f.URL == "" || f.Path == "" {
		c.reply(result(id, "invalid", "gitClone needs a sessionId, a url and a path"))
		return true
	}
	fc, takesFiles := cl.(FileCloner)
	if len(f.Files) > 0 {
		switch {
		case !takesFiles:
			c.reply(result(id, "unsupported", "gitClone takes no files here"))
			return true
		case !c.has(FilesScope):
			c.reply(needs(id, "gitClone with files", FilesScope))
			return true
		}
	}
	select {
	case clones <- struct{}{}:
	default:
		c.reply(result(id, "busy", "two clones are running: try again when one ends"))
		return true
	}
	go func() {
		timeout := cloneTimeout
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		go func() {
			select {
			case <-c.dead: // the client left: stop git, unless the clone is already published
				cancel()
			case <-ctx.Done():
			}
		}()
		var warning string
		var err error
		if len(f.Files) > 0 {
			warning, err = fc.GitCloneFiles(ctx, f.SessionID, f.URL, f.Path, f.Files, cloneProgress(ctx, c, id))
		} else {
			warning, err = cl.GitClone(ctx, f.SessionID, f.URL, f.Path, cloneProgress(ctx, c, id))
		}
		<-clones // why: the clone has ended; its result may wait on a slow client, but not with a slot (C2)
		switch {
		case errors.Is(ctx.Err(), context.DeadlineExceeded) && err != nil:
			c.reply(result(id, "timeout", "the clone took over "+timeout.String()))
		case err != nil:
			c.reply(result(id, code(err), err.Error()))
		default:
			r := ok(id, "", map[string]any{"path": f.Path})
			if warning != "" {
				r["warning"] = warning
			}
			c.reply(r)
		}
	}()
	return true
}

// cloneProgress sends clone id's gitCloneProgress frames on c. A full
// queue holds one only until ctx, the clone's, ends, so git's end never
// waits past the deadline on a slow client; a newer step replaces one
// still queued.
func cloneProgress(ctx context.Context, c *conn, id string) func(phase string, percent int) {
	return func(phase string, percent int) {
		frame := mustJSON(map[string]any{"type": "gitCloneProgress", "id": id, "phase": phase, "percent": percent})
		c.queueControl(ctx, frame, "gitCloneProgress\x00"+id)
	}
}
