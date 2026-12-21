package daemon

import (
	"crypto/rand"
	"encoding/hex"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/quanticstudios/pitwall/internal/pinned"
)

// confirmFor is how long a destructive command's preview token lasts.
const confirmFor = 2 * time.Minute

const staleConfirm = "the confirmation is stale or for something else: send the command without confirm for a new preview"

// confirmations are the preview tokens of destructive web commands (B6),
// in the daemon's memory only, so they die with it. A token says a person
// saw the preview; it is not a second approver and authorizes nothing by
// itself. It binds the command, its target and options (key) and the IDs
// of what the preview showed, never paths or content hashes.
type confirmations struct {
	mu     sync.Mutex
	tokens map[string]confirmation
	now    func() time.Time // time.Now; a var for tests
}

type confirmation struct {
	key     string
	ids     []pinned.ID
	expires time.Time
}

func (c *confirmations) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

// issue makes a token for key and ids, and drops expired ones.
func (c *confirmations) issue(key string, ids []pinned.ID) (token string, expires time.Time) {
	b := make([]byte, 16)
	rand.Read(b)
	token = hex.EncodeToString(b)
	now := c.clock()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.tokens == nil {
		c.tokens = map[string]confirmation{}
	}
	maps.DeleteFunc(c.tokens, func(_ string, t confirmation) bool { return !now.Before(t.expires) })
	c.tokens[token] = confirmation{key, slices.Clone(ids), now.Add(confirmFor)}
	return token, now.Add(confirmFor)
}

// claim uses token, as take does, and answers the key it was bound to,
// or "" when it was not live. For a command that must use the token
// before it knows the key to check it against.
func (c *confirmations) claim(token string) string {
	c.mu.Lock()
	t, ok := c.tokens[token]
	delete(c.tokens, token)
	c.mu.Unlock()
	if !ok || !c.clock().Before(t.expires) {
		return ""
	}
	return t.key
}

// drop uses token without checking it.
func (c *confirmations) drop(token string) {
	c.mu.Lock()
	delete(c.tokens, token)
	c.mu.Unlock()
}

// take uses token: it is gone after this call, whatever the answer and
// whatever the command does next. It must be live and bound to key and
// ids, or take answers conflict.
func (c *confirmations) take(token, key string, ids []pinned.ID) error {
	c.mu.Lock()
	t, ok := c.tokens[token]
	delete(c.tokens, token)
	c.mu.Unlock()
	if !ok || !c.clock().Before(t.expires) || t.key != key || !slices.Equal(t.ids, ids) {
		return chatError{"conflict", staleConfirm}
	}
	return nil
}
