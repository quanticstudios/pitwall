package daemon

import (
	"context"
	"log"

	"github.com/quanticstudios/pitwall/internal/clone"
)

// gitClone (docs/designs/eng-3894/clone.md). The clone stages in
// Options.Clones, under the daemon's state folder, and lands in the repo
// top a chat's tab is trusted with (B2), through webTrust's handle.

// openClones opens Options.Clones and removes what a killed daemon's
// clones left there. A failure only logs: gitClone is then not served.
func (d *Daemon) openClones() {
	if d.o.Clones == "" {
		return
	}
	s, err := clone.Open(d.o.Clones)
	if err != nil {
		log.Printf("gitClone not served: %v", err)
		return
	}
	d.clones = s
}

// CanClone reports whether gitClone has its staging folder.
func (h chatHub) CanClone() bool { return h.d.clones != nil }

// GitClone clones url into path below chat sessionID's trusted repo top.
func (h chatHub) GitClone(ctx context.Context, sessionID, url, path string, progress func(string, int)) (string, error) {
	return h.GitCloneFiles(ctx, sessionID, url, path, nil, progress)
}

// GitCloneFiles is GitClone with files added to the clone.
func (h chatHub) GitCloneFiles(ctx context.Context, sessionID, url, path string, files []clone.File, progress func(string, int)) (string, error) {
	_, ws, err := h.Tab(sessionID)
	if err != nil {
		return "", err
	}
	root, trust, err := h.d.webTrust(ws)
	if err != nil {
		return "", err
	}
	defer root.Close()
	return h.d.clones.RunFiles(ctx, trust.Path, root, path, url, files, progress)
}
