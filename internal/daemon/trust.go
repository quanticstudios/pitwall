package daemon

import (
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"slices"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/pinned"
	"github.com/quanticstudios/pitwall/internal/proto"
)

// Trusted repos (docs/designs/eng-3894/README.md, B2). The daemon records
// where each tab's request came in, from the listener and never from a
// field a client sends, and trusts only a tab the local user opened, or a
// worktree it made in a repo the local user already trusted. The commands
// this guards authorize a folder by walking Trust.Path with pinned.Open
// and comparing IDs, so no path is resolved a second time.

type originKey struct{}

// withOrigin marks ctx as a request that came in on origin's listener.
func withOrigin(ctx context.Context, origin string) context.Context {
	return context.WithValue(ctx, originKey{}, origin)
}

// originOf is ctx's origin, "" for a request no listener marked: the
// daemon's own, which gets no trust of its own.
func originOf(ctx context.Context) string {
	o, _ := ctx.Value(originKey{}).(string)
	return o
}

// webHub is chatHub for the web and phone listeners: a chat they start is
// recorded with their origin.
type webHub struct {
	chatHub
	origin string
}

func (h webHub) Do(m any) any {
	r, _ := h.d.chatRequest(withOrigin(context.Background(), h.origin), m)
	return r
}

// localCtl is ctlHub for the local socket's JSON lines.
type localCtl struct{ ctlHub }

func (h localCtl) Do(ctx context.Context, req any) error {
	return h.ctlHub.Do(withOrigin(ctx, model.OriginLocal), req)
}

func (h localCtl) NewTab(ctx context.Context, m proto.NewTab) (string, error) {
	return h.ctlHub.NewTab(withOrigin(ctx, model.OriginLocal), m)
}

type untrustedKey struct{}

// withoutTrust marks ctx as the start of an imported chat's tab, whose
// folder never gets Trust (B2), whoever asked.
func withoutTrust(ctx context.Context) context.Context {
	return context.WithValue(ctx, untrustedKey{}, true)
}

// trustNew records w's origin from ctx and gives w the Trust it gets: a
// worktree the daemon made (worktree), whoever asked for it, only when
// its repo's common dir is the git folder of a tab already trusted; else
// a local tab whose folder is a repo top. A web or phone tab gets none of
// its own, nor does an imported chat's (withoutTrust). top is repoTop of
// w's folder, read before the caller took d.mu, which it holds.
func (d *Daemon) trustNew(ctx context.Context, w *model.Workspace, worktree bool, top *pinned.Repo) {
	w.Origin, w.Trust, w.TrustLost = originOf(ctx), nil, ""
	if top == nil || ctx.Value(untrustedKey{}) != nil {
		return
	}
	if worktree && d.trustedGitDir(top.CommonDirID) || !worktree && w.Origin == model.OriginLocal {
		w.Trust = top
	}
	if worktree && w.Trust != nil {
		d.recordTree(*w.Trust) // the record web removal goes by (web_remove.go)
	}
}

// repoTop is the trusted record of path when it is the repo top git calls
// root, nil otherwise. root is git's answer (gitRoot), "" for none.
func repoTop(path, root string) *pinned.Repo {
	if path == "" || root == "" {
		return nil
	}
	r, err := pinned.Trust(path)
	if err != nil {
		return nil
	}
	if top, err := filepath.EvalSymlinks(root); err != nil || top != r.Path {
		return nil
	}
	return &r
}

// trustedGitDir reports whether a trusted tab's git folder has id. Any
// trusted tab lends, a chat's too: an imported chat's never has Trust.
func (d *Daemon) trustedGitDir(id pinned.ID) bool {
	for _, w := range d.st.Workspaces {
		if w.Trust != nil && w.Trust.GitDirID == id {
			return true
		}
	}
	return false
}

// recheckTrust walks every stored Trust.Path again, as a start does: a
// folder replaced, a file system remounted with another device number, a
// copy-up that changed an inode, all drop Trust with the reason. Tabs from
// before Trust existed are not backfilled.
func (d *Daemon) recheckTrust() {
	for i := range d.st.Workspaces {
		recheck(&d.st.Workspaces[i])
	}
}

func recheck(w *model.Workspace) {
	if w.Trust == nil {
		return
	}
	if err := w.Trust.Verify(); err != nil {
		log.Printf("tab %s: web access dropped: %v", w.ID, err)
		w.Trust, w.TrustLost = nil, err.Error()
	}
}

// allowWebAccess is the tab menu's Allow web access: tab ws's current
// folder goes through the same steps as a new local tab's. It is taken
// only from the local socket.
func (d *Daemon) allowWebAccess(ctx context.Context, m proto.AllowWebAccess) error {
	if originOf(ctx) != model.OriginLocal {
		return chatError{"refused", "web access is allowed only from this machine's window"}
	}
	d.mu.Lock()
	w := d.workspace(m.WorkspaceID)
	if w == nil {
		d.mu.Unlock()
		return chatError{"not-found", "no tab " + m.WorkspaceID}
	}
	path, chatID := w.Path, w.Chat
	d.mu.Unlock()
	if chatID != "" {
		if c, err := d.chat(chatID); err != nil || d.importedCwd(c) {
			return chatError{"refused", "an imported chat's folder is not trusted for web access"}
		}
	}
	r := repoTop(path, d.gitRoot(ctx, path))
	if r == nil {
		return chatError{"refused", path + " is not the top of a git repository"}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if w = d.workspace(m.WorkspaceID); w == nil || w.Path != path {
		return chatError{"conflict", "the tab moved while pitwall checked its folder"}
	}
	w.Trust, w.TrustLost = r, ""
	d.changed()
	return nil
}

// webTrust opens the repo top tab ws gives a web client: its own Trust,
// or, for a tab with none whose folder is a trusted tab's, that tab's.
// The tab's folder is resolved once, only when its path is not its
// Trust.Path, and matched by ID, never by spelling. The walk is of
// Trust.Path and the IDs must match, so the root handed back is the
// folder the local user trusted. An imported chat's folder never
// qualifies. The caller closes the root.
func (d *Daemon) webTrust(ws string) (*os.Root, pinned.Repo, error) {
	d.mu.Lock()
	w := d.workspace(ws)
	if w == nil {
		d.mu.Unlock()
		return nil, pinned.Repo{}, chatError{"not-found", "no tab " + ws}
	}
	trust, lost, path, chatID := w.Trust, w.TrustLost, filepath.Clean(w.Path), w.Chat
	d.mu.Unlock()
	if trust == nil || trust.Path != path {
		id, err := folderID(path)
		if err != nil && lost == "" {
			var c interface{ Code() string }
			if errors.As(err, &c) && c.Code() == "unsupported" {
				return nil, pinned.Repo{}, chatError{"unsupported", err.Error()}
			}
		}
		if trust != nil && (err != nil || id != trust.ID) {
			trust = nil // a tab whose folder is now another keeps no say over the old one
		}
		if trust == nil && lost == "" && err == nil {
			d.mu.Lock()
			if i := slices.IndexFunc(d.st.Workspaces, func(o model.Workspace) bool { return o.Trust != nil && o.Trust.ID == id }); i >= 0 {
				trust = d.st.Workspaces[i].Trust
			}
			d.mu.Unlock()
		}
	}
	switch {
	case lost != "":
		return nil, pinned.Repo{}, chatError{"refused", "this tab is not trusted for web access since " + lost + ": choose Allow web access in its menu"}
	case trust == nil:
		return nil, pinned.Repo{}, chatError{"refused", "this tab is not trusted for web access: choose Allow web access in its menu"}
	}
	if chatID != "" {
		if c, err := d.chat(chatID); err != nil || d.importedCwd(c) {
			return nil, pinned.Repo{}, chatError{"refused", "an imported chat's folder is not trusted for web access"}
		}
	}
	root, err := trust.Open()
	if err != nil {
		var c interface{ Code() string }
		if errors.As(err, &c) && c.Code() != "refused" { // unsupported: a capability missing, with the reason
			return nil, pinned.Repo{}, chatError{c.Code(), err.Error()}
		}
		return nil, pinned.Repo{}, chatError{"refused", "this tab is not trusted for web access: " + err.Error()}
	}
	return root, *trust, nil
}

// folderID is the ID of the folder path names now, its links resolved:
// the one resolution webTrust makes of a tab's own path.
func folderID(path string) (pinned.ID, error) {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return pinned.ID{}, err
	}
	root, id, err := pinned.Open(real)
	if err != nil {
		return pinned.ID{}, err
	}
	root.Close()
	return id, nil
}
