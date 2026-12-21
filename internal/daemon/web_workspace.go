package daemon

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
)

// chatProfileEnv is what account profile name sets in a chat's provider,
// nil for "". Only the name comes from a client: the folders are config's.
func (d *Daemon) chatProfileEnv(name string) ([]string, error) {
	if name == "" {
		return nil, nil
	}
	s := config.Settings{}
	if d.o.Profiles != nil {
		s.Profiles = d.o.Profiles()
	}
	env, err := s.ProfileEnv(name, nil)
	if err != nil {
		return nil, invalid("%v", err)
	}
	return env, nil
}

// chatEnv is what chat c's provider gets on top of the daemon's
// environment, rebuilt from its tab w on every start: the tab's ports and
// URL, the account profile c started under, and c's id. Callers hold d.mu.
func (d *Daemon) chatEnv(w model.Workspace, c *chat) []string {
	return append(append(d.worktreeEnv(w), c.cfg.ProfileEnv...), "PITWALL_PANE="+c.id)
}

// restoreAccount sets the account chat c resumes under as a restart or an
// unarchive loads it into tab w: the profile it saved, or for a chat saved
// before chats kept it, w's, with the folders it saved or, when it saved
// none, the ones config has for that profile now. A profile config lacks
// leaves the folders empty, and chatAccount then refuses to start the chat
// rather than run it under the default account. Callers hold d.mu.
func (d *Daemon) restoreAccount(c *chat, w *model.Workspace) {
	if c.cfg.Profile == "" {
		c.cfg.Profile, _ = config.EnvProfile(c.cfg.ProfileEnv)
	}
	c.cfg.Profile = cmp.Or(c.cfg.Profile, w.Profile)
	w.Profile = c.cfg.Profile
	if c.cfg.Profile != "" && len(c.cfg.ProfileEnv) == 0 {
		c.cfg.ProfileEnv, _ = d.chatProfileEnv(c.cfg.Profile)
	}
	d.noteAccount(c.id, c.cfg.ProfileEnv)
	c.cfg.Env = d.chatEnv(*w, c)
}

// accountEnv is chat c's profile folders: those it saved, or config's
// now, an error when config lacks the profile. Runs on c's loop.
func (d *Daemon) accountEnv(c *chat) ([]string, error) {
	if c.cfg.Profile == "" || len(c.cfg.ProfileEnv) > 0 {
		return slices.Clone(c.cfg.ProfileEnv), nil
	}
	env, err := d.chatProfileEnv(c.cfg.Profile)
	if err != nil || len(env) == 0 {
		return nil, chatError{"invalid", fmt.Sprintf("the chat's account profile %q is not in config.toml: add it back to resume the chat", c.cfg.Profile)}
	}
	return env, nil
}

// chatAccount is nil when chat c may start its provider, in the chat or
// the terminal view: it has no profile, or its profile's folders, saved
// or, when it has none yet, from config now, which it then keeps. A
// profile config lacks is an error, never the default account. Runs on
// c's loop.
func (d *Daemon) chatAccount(c *chat) error {
	if c.cfg.Profile == "" || len(c.cfg.ProfileEnv) > 0 {
		return nil
	}
	env, err := d.accountEnv(c)
	if err != nil {
		return err
	}
	d.mu.Lock()
	w := d.workspace(c.cfg.Workspace)
	if w != nil {
		c.cfg.ProfileEnv = env
		c.cfg.Env = d.chatEnv(*w, c)
		d.noteAccount(c.id, env)
	}
	d.mu.Unlock()
	if w == nil {
		return chatError{"not-found", "chat " + c.id + " has no tab"}
	}
	// Kept with the chat's next save, not now: a provider switch calls this
	// with its new provider staged, which only a started switch may save.
	c.cfgDirty = true
	return nil
}
