package web

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/gitstat"
	"github.com/quanticstudios/pitwall/internal/repoicon"
)

// workspaceCommands are aide's workspace file commands, which pitwall does
// not serve yet: it cannot yet tie a git check of a chat's folder to the
// folder it would open, so a client could reach files outside a repo.
var workspaceCommands = []string{"fsListDir", "fsReadFile", "fsSearchContent", "fsWriteFile", "gitClone"}

// workspaceCommand answers a workspace file command unsupported, with why.
func (s *Server) workspaceCommand(c *conn, typ, id string, _ []byte) bool {
	if !slices.Contains(workspaceCommands, typ) {
		return false
	}
	c.reply(result(id, "unsupported", typ+" is not served in this release: pitwall cannot yet check that a chat's folder is safe to open"))
	return true
}

// listProjects is the listProjects command; with details set each project
// that is a repo also gets its remote and its icon.
func (s *Server) listProjects(id string, msg []byte) map[string]any {
	var f struct {
		Details bool `json:"details"`
	}
	if err := json.Unmarshal(msg, &f); err != nil {
		return result(id, "invalid", fmt.Sprintf("listProjects: %v", err))
	}
	ps := projects(s.Chats.Workspaces())
	if f.Details {
		projectDetails(ps)
	}
	return ok(id, "", map[string]any{"projects": ps})
}

// Bounds of listProjects' details: an icon's bytes, and all icons'.
const (
	maxIconBytes  = 64 << 10
	maxIconsBytes = 1 << 20
)

var iconTypes = map[string]string{".svg": "image/svg+xml", ".png": "image/png", ".ico": "image/x-icon"}

func projectDetails(ps []map[string]any) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	budget := maxIconsBytes
	for _, p := range ps {
		root, _ := p["root"].(string)
		if ctx.Err() != nil || repoicon.Root(root) != root {
			continue
		}
		if remote := gitstat.RemoteURL(ctx, root); remote != "" {
			p["remote"] = remote
		}
		for _, file := range repoicon.Files(root) {
			mime := iconTypes[strings.ToLower(filepath.Ext(file))]
			b, err := repoicon.Read(root, file)
			if mime == "" || err != nil || len(b) > min(maxIconBytes, budget) {
				continue
			}
			rel, _ := filepath.Rel(root, file)
			p["icon"] = map[string]any{"name": filepath.ToSlash(rel), "mimeType": mime, "data": b}
			budget -= len(b)
			break
		}
	}
}
