package daemon

import (
	"cmp"
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/session/acp"
	"github.com/quanticstudios/pitwall/internal/web"
)

// Named accounts over the web protocol: [profiles.*] in config.toml, each
// with a sign-in folder per provider. The provider's own CLI signs in to
// the folder; pitwall makes it, and looks only at whether the sign-in's
// file is there.

type accountKey struct {
	provider model.Provider
	key      string
	dir      func(config.Profile) string
}

// accountKeys is the [profiles.*] key that names each provider's folder.
var accountKeys = []accountKey{
	{model.ProviderClaude, "claude_config_dir", func(p config.Profile) string { return p.ClaudeConfigDir }},
	{model.ProviderCodex, "codex_home", func(p config.Profile) string { return p.CodexHome }},
}

func (h chatHub) KeepsAccounts() bool { return h.d.o.Accounts != "" && h.d.o.Profiles != nil }

// managed is the folder pitwall makes for an account.
func (d *Daemon) managed(name string, provider model.Provider) string {
	return filepath.Join(d.o.Accounts, name, string(provider))
}

func (h chatHub) account(name string, p config.Profile, provider model.Provider, dir string) web.Account {
	dir = expandHome(dir)
	signedIn := signedInYes
	switch {
	case provider == model.ProviderClaude && runtime.GOOS == "darwin":
		signedIn = signedInUnknown // it is in the Keychain
	case agent.LoggedIn(provider, dir, func(string) string { return "" }) != nil:
		signedIn = signedInNo
	}
	return web.Account{Name: name, Provider: string(provider), Label: cmp.Or(p.Label, name), Color: string(p.Color),
		Dir: dir, SignedIn: string(signedIn), Managed: filepath.Clean(dir) == h.d.managed(name, provider)}
}

// Accounts is every named account, by name.
func (h chatHub) Accounts() []web.Account {
	out := []web.Account{}
	for name, p := range h.d.o.Profiles() {
		for _, k := range accountKeys {
			if dir := k.dir(p); dir != "" {
				out = append(out, h.account(name, p, k.provider, dir))
			}
		}
	}
	slices.SortFunc(out, func(a, b web.Account) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.Provider, b.Provider))
	})
	return out
}

// AddAccount makes an empty sign-in folder, or takes back the one an
// earlier RemoveAccount left, and names it in config.toml.
func (h chatHub) AddAccount(name, provider, label, color string) (web.Account, error) {
	none := web.Account{}
	i := slices.IndexFunc(accountKeys, func(k accountKey) bool { return string(k.provider) == provider })
	switch {
	case i < 0:
		return none, invalid("an account's provider is claude or codex")
	case !config.ProfileName(name):
		return none, invalid("an account name is up to 64 letters, digits, - and _, starting with a letter or digit")
	case len(label) > 100 || strings.ContainsFunc(label, unicode.IsControl):
		return none, invalid("a label is one line of at most 100 bytes")
	case color != "" && !config.HexColor(color):
		return none, invalid("a color is #rrggbb or #rrggbbaa")
	}
	h.d.accountsMu.Lock()
	defer h.d.accountsMu.Unlock()
	k, profiles := accountKeys[i], h.d.o.Profiles()
	p, exists := profiles[name]
	if exists && k.dir(p) != "" {
		return none, chatError{"conflict", "there already is a " + provider + " account named " + name}
	}
	if exists && (label != "" || color != "") {
		return none, chatError{"conflict", "the account " + name + " has its label and color already: leave both out to add " + provider + " to it"}
	}
	dir := h.d.managed(name, k.provider)
	if err := accountFolder(h.d.o.Accounts, dir); err != nil {
		log.Printf("addAccount: %v", err)
		return none, errors.New("could not make the account's folder")
	}
	made, err := os.Stat(dir)
	if err != nil {
		return none, errors.New("could not make the account's folder")
	}
	// Names that differ only in case are one folder on some systems.
	for other, q := range profiles {
		if fi, err := os.Stat(expandHome(k.dir(q))); err == nil && os.SameFile(fi, made) {
			return none, chatError{"conflict", "the account " + other + " uses that folder"}
		}
	}
	if err := config.AddProfileDir(config.Path(), name, k.key, dir, label, color); err != nil {
		return none, err
	}
	p = h.d.o.Profiles()[name]
	if k.dir(p) != dir {
		return none, errors.New("config.toml did not take the account")
	}
	return h.account(name, p, k.provider, dir), nil
}

// accountFolder makes dir, two levels below base, private to the user. A
// link or a file in the way is an error.
func accountFolder(base, dir string) error {
	if err := os.MkdirAll(base, 0o700); err != nil {
		return err
	}
	for _, p := range []string{filepath.Dir(dir), dir} {
		if err := os.Mkdir(p, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		fi, err := os.Lstat(p)
		if err != nil {
			return err
		}
		if !fi.IsDir() {
			return errors.New(p + " is not a folder")
		}
	}
	return nil
}

// RemoveAccount takes an account pitwall made out of config.toml. Its
// folder stays, with the sign-in in it.
func (h chatHub) RemoveAccount(name, provider string) error {
	h.d.accountsMu.Lock()
	defer h.d.accountsMu.Unlock()
	p, ok := h.d.o.Profiles()[name]
	for _, k := range accountKeys {
		if string(k.provider) != provider || !ok || k.dir(p) == "" {
			continue
		}
		if filepath.Clean(expandHome(k.dir(p))) != h.d.managed(name, k.provider) {
			return chatError{"refused", "the account " + name + " was written into config.toml by hand: remove it there"}
		}
		return config.RemoveProfileDir(config.Path(), name, k.key)
	}
	return chatError{"not-found", "no " + provider + " account named " + name}
}

func (h chatHub) ReadsRegistry() bool { return h.d.o.AcpRegistry != nil }

// AcpRegistry is the public list of ACP agents, for a person to read.
func (h chatHub) AcpRegistry(ctx context.Context) ([]acp.RegistryAgent, time.Time, error) {
	return h.d.o.AcpRegistry(ctx)
}
