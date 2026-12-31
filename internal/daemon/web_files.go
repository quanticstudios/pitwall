package daemon

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/quanticstudios/pitwall/internal/pinned"
	"github.com/quanticstudios/pitwall/internal/session/eventlog"
	"github.com/quanticstudios/pitwall/internal/web"
	"github.com/quanticstudios/pitwall/internal/workfs"
)

// Workspace files (docs/designs/eng-3894/fs.md): the gate the web
// protocol's fs commands and the phone's /api/file both pass.

var _ web.WorkspaceFiles = chatHub{}

// WorkspaceRoot opens chat id's tab folder for the workspace files.
func (h chatHub) WorkspaceRoot(id string) (*workfs.Root, error) {
	_, ws, err := h.Tab(id)
	if err != nil {
		return nil, err
	}
	return h.d.workspaceRoot(ws)
}

// workspaceRoot opens tab ws's trusted repo top (webTrust: its Trust.Path
// walked with pinned.Open, matched by ID) and checks it against the home
// folder and the account folders by ID. The caller closes it.
func (d *Daemon) workspaceRoot(ws string) (*workfs.Root, error) {
	if runtime.GOOS != "linux" { // the phone's /api/file comes here too, so this is the one platform gate
		return nil, chatError{"unsupported", "pitwall serves a tab's files on Linux only in this release"}
	}
	root, repo, err := d.webTrust(ws)
	if err != nil {
		return nil, err
	}
	g, err := d.fsGuard()
	if err != nil {
		root.Close()
		return nil, err
	}
	// why: the IDs of the folders above the top, each checked as the walk went, so an account folder that holds the repo is refused by ID.
	again, chain, err := pinned.OpenChain(repo.Path)
	if err != nil {
		root.Close()
		if c := workfs.Code(err); c == "busy" || c == "unsupported" {
			return nil, err // the OS ran out, or the file system cannot: not a trust answer
		}
		return nil, chatError{"refused", "this tab is not trusted for web access: " + err.Error()}
	}
	again.Close()
	return workfs.New(root, repo, chain, g)
}

// recordHome records the home folder's ID and its ancestors' once, at
// the daemon's start (fs.md step 4), so HOME changed later moves nothing.
func (d *Daemon) recordHome() error {
	d.homeOnce.Do(func() {
		real, err := filepath.EvalSymlinks(homeDir())
		if err != nil {
			d.homeErr = chatError{"refused", "pitwall cannot find the home folder, so it serves no files: " + err.Error()}
			return
		}
		root, chain, err := pinned.OpenChain(real)
		if err != nil {
			d.homeErr = err
			return
		}
		root.Close()
		if len(chain) > 0 {
			d.home.Home, d.home.Above = chain[len(chain)-1], chain[:len(chain)-1]
		}
	})
	return d.homeErr
}

// fsGuard is the folders no root or element may be: the home folder and
// its ancestors, recorded at start, and the account folders, resolved now.
func (d *Daemon) fsGuard() (workfs.Guard, error) {
	if err := d.recordHome(); err != nil {
		return workfs.Guard{}, err
	}
	g := d.home
	for _, p := range d.accountPaths() {
		// why: following links is the safe direction here: it protects the folder the provider actually uses.
		real, err := filepath.EvalSymlinks(p)
		if err == nil {
			if accountCheck != nil {
				accountCheck(p)
			}
			var root *os.Root
			var id pinned.ID
			if root, id, err = openAccount(real); err == nil {
				root.Close()
				d.accounts.rememberID(p, id)
				g.Accounts = append(g.Accounts, id)
				continue
			}
		}
		if errors.Is(err, fs.ErrNotExist) || workfs.Code(err) == "not-found" {
			// why: a folder moved aside while this runs, at its resolve or its open, and back before the walk keeps its ID, so the last one seen still protects it.
			if id, ok := d.accounts.lastID(p); ok {
				g.Accounts = append(g.Accounts, id)
			}
			continue
		}
		if workfs.Code(err) == "conflict" {
			// why: moved between the open's check and its handle; with no last ID the request fails, never unguarded.
			if id, ok := d.accounts.lastID(p); ok {
				g.Accounts = append(g.Accounts, id)
				continue
			}
		}
		if workfs.Code(err) != "" {
			return workfs.Guard{}, err
		}
		return workfs.Guard{}, chatError{"refused", "pitwall cannot check the account folder " + p + ", so it serves no files: " + err.Error()}
	}
	return g, nil
}

// accountCheck, for tests, runs between an account folder's resolve and
// its open.
var accountCheck func(p string)

// openAccount opens an account folder; tests swap it.
var openAccount = pinned.Open

func (a *accountSet) rememberID(p string, id pinned.ID) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.seen == nil {
		a.seen = map[string]pinned.ID{}
	}
	a.seen[p] = id
}

func (a *accountSet) lastID(p string) (pinned.ID, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	id, ok := a.seen[p]
	return id, ok
}

// accountSet is the account folders every chat was given, live or
// archived, fed by the goroutine that sets a chat's folders, never read
// from its config. A chat's folders stay while the daemon runs, so a
// request between an archive and its provider's close is still refused.
type accountSet struct {
	mu     sync.Mutex
	loaded bool
	chats  map[string][]string
	seen   map[string]pinned.ID // each account path's last ID
}

// noteAccount records env's account folders for chat id.
func (d *Daemon) noteAccount(id string, env []string) {
	dirs := accountDirs(env)
	if len(dirs) == 0 {
		return
	}
	a := &d.accounts
	a.mu.Lock()
	if a.chats == nil {
		a.chats = map[string][]string{}
	}
	var added []string
	for _, p := range dirs {
		if !slices.Contains(a.chats[id], p) {
			a.chats[id] = append(a.chats[id], p)
			added = append(added, p)
		}
	}
	a.mu.Unlock()
	// why: its ID now, while it is where the chat was told, so a folder moved aside before the next request still has a last ID.
	for _, p := range added {
		if real, err := filepath.EvalSymlinks(p); err == nil {
			if root, id, err := pinned.Open(real); err == nil {
				root.Close()
				a.rememberID(filepath.Clean(p), id)
			}
		}
	}
}

// accountPaths is every account folder: each provider's default, each
// profile in config, and each chat's, archived chats' included.
func (d *Daemon) accountPaths() []string {
	home := homeDir()
	out := []string{filepath.Join(home, ".claude"), filepath.Join(home, ".codex"), filepath.Join(home, ".gemini"), filepath.Join(home, ".config", "pitwall")}
	if cfg, err := os.UserConfigDir(); err == nil {
		out = append(out, filepath.Join(cfg, "pitwall")) // web.json's tokens live here
	}
	out = append(out, d.o.Accounts) // a removed account's folder is still a sign-in
	if d.o.Profiles != nil {
		for _, p := range d.o.Profiles() {
			out = append(out, expandHome(p.ClaudeConfigDir), expandHome(p.CodexHome))
		}
	}
	a := &d.accounts
	if !d.accountsLoaded() && d.o.Chats != "" {
		for _, c := range eventlog.Archived(d.o.Chats) {
			d.noteAccount(c.ID, c.ProfileEnv)
		}
	}
	a.mu.Lock()
	a.loaded = true
	for _, dirs := range a.chats {
		out = append(out, dirs...)
	}
	a.mu.Unlock()
	clean := out[:0]
	for _, p := range out {
		if p != "" && filepath.IsAbs(p) {
			clean = append(clean, filepath.Clean(p))
		}
	}
	return clean
}

func (d *Daemon) accountsLoaded() bool {
	d.accounts.mu.Lock()
	defer d.accounts.mu.Unlock()
	return d.accounts.loaded
}

// accountDirs is the account folders env, a chat's ProfileEnv, sets.
func accountDirs(env []string) []string {
	var out []string
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		if (k == "CLAUDE_CONFIG_DIR" || k == "CODEX_HOME") && v != "" {
			out = append(out, expandHome(v))
		}
	}
	return out
}

func expandHome(p string) string {
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		return filepath.Join(homeDir(), rest)
	}
	return p
}
