package daemon

import (
	"context"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/gitstat"
	"github.com/quanticstudios/pitwall/internal/web"
)

var _ web.GitDiffReader = chatHub{}

func (h chatHub) GitDiffDir(sessionID string) (string, error) {
	var dir, ws string
	if err := h.on(sessionID, func(c *chat) { dir, ws = c.cfg.Cwd, c.cfg.Workspace }); err != nil {
		return "", err
	}
	if dir == "" || h.d.tabDir(ws) == "" {
		return "", chatError{"not-found", "chat " + sessionID + " has no workspace"}
	}
	return dir, nil
}

func configuredCheckpoint(ctx context.Context, dir, ws string) (string, error) {
	settings, _ := config.Load()
	return gitstat.CheckpointWithRetention(ctx, dir, ws, settings.KeepTurns)
}
