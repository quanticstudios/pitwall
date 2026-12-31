package web

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/quanticstudios/pitwall/internal/session/acp"
)

// AccountsScope lets a client add and remove named accounts.
const AccountsScope = "accounts.write"

// Account is one named account of a provider: a [profiles.<name>] entry's
// folder for it. pitwall never opens a file in Dir.
type Account struct {
	Name     string `json:"name"`
	Provider string `json:"provider"` // claude, codex
	Label    string `json:"label"`
	Color    string `json:"color,omitempty"`
	Dir      string `json:"dir"`
	SignedIn string `json:"signedIn"` // yes, no, unknown
	Managed  bool   `json:"managed"`  // pitwall made Dir, so removeAccount takes it
}

// AccountKeeper is a Chats that lists and keeps named accounts
// (docs/web-protocol.md, Accounts).
type AccountKeeper interface {
	// KeepsAccounts reports whether AddAccount has a place for folders.
	KeepsAccounts() bool
	Accounts() []Account
	AddAccount(name, provider, label, color string) (Account, error)
	RemoveAccount(name, provider string) error
}

// RegistryReader is a Chats that reads the public list of ACP agents.
type RegistryReader interface {
	ReadsRegistry() bool
	AcpRegistry(ctx context.Context) ([]acp.RegistryAgent, time.Time, error)
}

var accountWrites = []string{"addAccount", "removeAccount"}

func (s *Server) accounts() AccountKeeper {
	if k, ok := s.Chats.(AccountKeeper); ok && k.KeepsAccounts() {
		return k
	}
	return nil
}

func (s *Server) registry() RegistryReader {
	if r, ok := s.Chats.(RegistryReader); ok && r.ReadsRegistry() {
		return r
	}
	return nil
}

// withAccounts is caps with the account commands c may send.
func (s *Server) withAccounts(c *conn, caps []string) []string {
	if s.accounts() != nil {
		caps = append(caps, "listAccounts")
		if c.has(AccountsScope) {
			caps = append(append(caps, AccountsScope), accountWrites...)
		}
	}
	if s.registry() != nil {
		caps = append(caps, "listAcpRegistry")
	}
	return caps
}

// accountCommand runs the account commands and listAcpRegistry; false for
// any other command.
func (s *Server) accountCommand(c *conn, typ, id string, msg []byte) bool {
	if r := s.registry(); typ == "listAcpRegistry" && r != nil {
		ctx := s.ctlOf(c).ctx
		go func() { // it may wait on the network
			agents, at, err := r.AcpRegistry(ctx)
			if err != nil {
				c.reply(result(id, code(err), err.Error()))
				return
			}
			c.reply(ok(id, "", map[string]any{"acpAgents": agents, "fetchedAt": at.UTC().Format(time.RFC3339)}))
		}()
		return true
	}
	k := s.accounts()
	if k == nil || typ != "listAccounts" && !slices.Contains(accountWrites, typ) {
		return false
	}
	if typ == "listAccounts" {
		c.reply(ok(id, "", map[string]any{"accounts": k.Accounts()}))
		return true
	}
	if !c.has(AccountsScope) {
		c.reply(needs(id, typ, AccountsScope))
		return true
	}
	var f struct{ Name, Provider, Label, Color string }
	if err := json.Unmarshal(msg, &f); err != nil {
		c.reply(result(id, "invalid", typ+": "+err.Error()))
		return true
	}
	if f.Name == "" || f.Provider == "" {
		c.reply(result(id, "invalid", typ+" needs a name and a provider"))
		return true
	}
	var data map[string]any
	var err error
	if typ == "addAccount" {
		var a Account
		a, err = k.AddAccount(f.Name, f.Provider, f.Label, f.Color)
		data = map[string]any{"account": a}
	} else {
		err = k.RemoveAccount(f.Name, f.Provider)
	}
	if err != nil {
		c.reply(result(id, code(err), err.Error()))
		return true
	}
	c.reply(ok(id, "", data))
	return true
}
