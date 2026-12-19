package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/gitstat"
)

var gitDiffCommands = []string{"gitFiles", "gitDiff", "gitCommits", "gitFileContents"}

// GitDiffReader resolves a live session's workspace for Git reads.
type GitDiffReader interface {
	GitDiffDir(sessionID string) (string, error)
}

type gitDiffRequest struct {
	SessionID        string   `json:"sessionId"`
	Scope            string   `json:"scope"`
	Base             string   `json:"base"`
	Commit           string   `json:"commit"`
	Paths            []string `json:"paths"`
	ContextLines     *int     `json:"contextLines"`
	IgnoreWhitespace bool     `json:"ignoreWhitespace"`
	Limit            *int     `json:"limit"`
	Path             string   `json:"path"`
	Ref              string   `json:"ref"`
	StartLine        *int     `json:"startLine"`
	LineCount        *int     `json:"lineCount"`
}

func (s *Server) gitDiffCommand(c *conn, typ, id string, msg []byte) bool {
	switch typ {
	case "checkpointDiff", "rewindPreview":
		var req checkpointRequest
		if err := json.Unmarshal(msg, &req); err != nil {
			c.reply(result(id, "invalid", err.Error()))
		} else {
			c.reply(s.readCheckpoint(id, typ, req))
		}
		return true
	}
	hub, ok := s.Chats.(GitDiffReader)
	if !ok || !slices.Contains(gitDiffCommands, typ) {
		return false
	}
	var req gitDiffRequest
	if err := json.Unmarshal(msg, &req); err != nil {
		c.reply(result(id, "invalid", err.Error()))
		return true
	}
	if req.SessionID == "" {
		c.reply(result(id, "invalid", typ+" needs a sessionId"))
		return true
	}
	dir, err := hub.GitDiffDir(req.SessionID)
	if err != nil {
		c.reply(result(id, code(err), err.Error()))
		return true
	}
	c.reply(readGitDiff(id, typ, dir, req))
	return true
}

func readGitDiff(id, typ, dir string, req gitDiffRequest) map[string]any {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	switch typ {
	case "gitCommits":
		limit := 50
		if req.Limit != nil {
			limit = *req.Limit
		}
		if limit < 1 || limit > 200 {
			return result(id, "invalid", "limit must be between 1 and 200")
		}
		commits, truncated, err := gitstat.GitCommits(ctx, dir, limit)
		if err != nil {
			return gitReadError(id, err)
		}
		return ok(id, "", map[string]any{typ: map[string]any{"commits": commits, "truncated": truncated}})
	case "gitFileContents":
		if !gitstat.ValidDiffPath(req.Path) {
			return result(id, "invalid", "path must be a repository-relative file")
		}
		startLine, lineCount := 0, 0
		if req.StartLine != nil || req.LineCount != nil {
			startLine, lineCount = 1, 200
			if req.StartLine != nil {
				startLine = *req.StartLine
			}
			if req.LineCount != nil {
				lineCount = *req.LineCount
			}
			if startLine < 1 || lineCount < 1 || lineCount > 1000 {
				return result(id, "invalid", "startLine must be positive, and lineCount must be between 1 and 1000")
			}
		}
		contents, err := gitstat.ReadGitFile(ctx, dir, req.Path, req.Ref, startLine, lineCount)
		if errors.Is(err, fs.ErrNotExist) {
			return result(id, "not-found", "no regular file at that path")
		}
		if err != nil {
			return gitReadError(id, err)
		}
		return ok(id, "", map[string]any{typ: contents})
	}

	opts := gitstat.DiffOptions{Scope: req.Scope, Base: req.Base, Commit: req.Commit, Paths: req.Paths,
		IgnoreWhitespace: req.IgnoreWhitespace, ContextLines: 3}
	if req.ContextLines != nil {
		opts.ContextLines = *req.ContextLines
	}
	if opts.ContextLines < 0 || opts.ContextLines > 10000 {
		return result(id, "invalid", "contextLines must be between 0 and 10000")
	}
	switch opts.Scope {
	case "branch":
		if opts.Commit != "" {
			return result(id, "invalid", "commit needs commit scope")
		}
	case "uncommitted":
		if opts.Base != "" || opts.Commit != "" {
			return result(id, "invalid", "uncommitted scope takes no base or commit")
		}
	case "commit":
		if opts.Base != "" || len(opts.Commit) < 4 || len(opts.Commit) > 64 || strings.Trim(opts.Commit, "0123456789abcdefABCDEF") != "" {
			return result(id, "invalid", "commit scope needs a commit SHA and takes no base")
		}
	default:
		return result(id, "invalid", "scope must be branch, uncommitted or commit")
	}
	if len(opts.Paths) > 1000 {
		return result(id, "invalid", "paths accepts at most 1000 entries")
	}
	total := 0
	for _, path := range opts.Paths {
		if total += len(path); len(path) > maxDiffPath || total > maxDiffPaths {
			return result(id, "invalid", fmt.Sprintf("a path is at most %d bytes, and all of them %d", maxDiffPath, maxDiffPaths))
		}
		if !gitstat.ValidDiffPath(path) {
			return result(id, "invalid", "paths must be repository-relative")
		}
	}
	metadata := typ == "gitFiles"
	read, err := gitstat.ReadGitComparison(ctx, dir, opts, metadata)
	if err != nil {
		return gitReadError(id, err)
	}
	data := map[string]any{}
	switch {
	case metadata:
		data["untracked"] = untrackedFiles(read.Untracked)
		if opts.Scope == "uncommitted" {
			data["staged"], data["unstaged"] = diffMetadata(read.Staged), diffMetadata(read.Unstaged)
		} else {
			data["files"] = diffMetadata(read.Files)
		}
	case opts.Scope == "uncommitted":
		data["stagedPatch"], data["unstagedPatch"] = read.StagedPatch, read.UnstagedPatch
	default:
		data["patch"] = read.Patch
	}
	if !metadata {
		data["untracked"] = nonNil(read.Contents)
	}
	if read.Base != "" {
		data["base"] = read.Base
	}
	reply := ok(id, "", map[string]any{typ: data})
	if len(mustJSON(reply)) > maxMessage {
		return result(id, "tooLarge", "git result is too large; request fewer paths")
	}
	return reply
}

// maxDiffPath is Linux's PATH_MAX, so no real path is longer, and
// maxDiffPaths bounds them all, well under the 2 MiB the kernel allows
// git's arguments (E2BIG).
const maxDiffPath, maxDiffPaths = 4096, 256 << 10

func untrackedFiles(paths []string) []map[string]string {
	out := make([]map[string]string, 0, len(paths))
	for _, path := range paths {
		out = append(out, map[string]string{"path": path, "status": "untracked"})
	}
	return out
}

func diffMetadata(files []gitstat.DiffFile) []map[string]any {
	out := make([]map[string]any, 0, len(files))
	for _, f := range files {
		m := map[string]any{"path": f.Path, "status": f.Status, "add": f.Add, "del": f.Del}
		if f.From != "" {
			m["from"] = f.From
		}
		out = append(out, m)
	}
	return out
}

func gitReadError(id string, err error) map[string]any {
	switch {
	case errors.Is(err, gitstat.ErrReadTooLarge):
		return result(id, "tooLarge", err.Error())
	case errors.Is(err, context.DeadlineExceeded):
		return result(id, "timeout", "git read timed out")
	case errors.Is(err, gitstat.ErrRevisionNotFound), errors.Is(err, fs.ErrNotExist):
		return result(id, "not-found", err.Error())
	case errors.Is(err, gitstat.ErrNotText):
		return result(id, "unsupported", err.Error())
	default:
		return result(id, "conflict", err.Error())
	}
}
