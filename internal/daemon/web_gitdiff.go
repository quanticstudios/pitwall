package daemon

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/gitstat"
	"github.com/quanticstudios/pitwall/internal/web"
)

var _ web.GitDiffReader = chatHub{}

func (h chatHub) GitDiffDir(sessionID string) (string, error) {
	dir, ws, err := h.Tab(sessionID)
	if err != nil {
		return "", err
	}
	h.d.mu.Lock()
	var start string
	if w := h.d.workspace(ws); w != nil {
		start = w.Path
	}
	h.d.mu.Unlock()
	if start == "" {
		return "", chatError{"not-found", "the chat has no workspace folder"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	root, ok := gitstat.RepoRoot(ctx, dir)
	if !ok {
		return "", chatError{"not-found", "the tab has no Git repository"}
	}
	startRoot, ok := gitstat.RepoRoot(ctx, start)
	if !ok || root != startRoot {
		return "", chatError{"refused", "the tab's live folder is outside its original Git repository"}
	}
	if home, err := os.UserHomeDir(); err == nil && holdsHome(root, home) {
		return "", chatError{"refused", "Git reads are unavailable for a home-directory repository"}
	}
	return root, nil
}

// holdsHome reports whether root is home or a folder above it, as a
// dotfiles repo at $HOME, /home or / is.
func holdsHome(root, home string) bool {
	ri, err := os.Stat(root)
	if err != nil {
		return false
	}
	for d := filepath.Clean(home); ; d = filepath.Dir(d) {
		if fi, err := os.Stat(d); err == nil && os.SameFile(fi, ri) {
			return true
		}
		if filepath.Dir(d) == d {
			return false
		}
	}
}

func configuredCheckpoint(ctx context.Context, dir, ws string) (string, error) {
	settings, _ := config.Load()
	return gitstat.CheckpointWithRetention(ctx, dir, ws, settings.KeepTurns)
}
