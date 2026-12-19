package daemon

import (
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/pinned"
)

// TestTokenSingleUse: a preview token works once. The first confirm uses
// it whatever its outcome, so a confirm that fails needs a new preview; a
// used token and an expired one answer conflict with the stale text.
func TestTokenSingleUse(t *testing.T) {
	now := time.Unix(1000, 0)
	var c confirmations
	c.now = func() time.Time { return now }
	target := []pinned.ID{{Dev: 1, Ino: [2]uint64{2}, Birth: 3}}
	stale := func(err error) bool {
		ce, ok := err.(chatError)
		return ok && ce.code == "conflict" && ce.msg == staleConfirm
	}

	token, expires := c.issue("removeWorktree s1", target)
	if !expires.Equal(now.Add(2 * time.Minute)) {
		t.Fatalf("expires %v, want two minutes on", expires)
	}
	if err := c.take(token, "removeWorktree s1", []pinned.ID{{Dev: 1, Ino: [2]uint64{2}, Birth: 4}}); !stale(err) {
		t.Fatalf("confirm of another object = %v, want stale", err)
	}
	if err := c.take(token, "removeWorktree s1", target); !stale(err) {
		t.Fatalf("second confirm after a failed one = %v, want stale", err)
	}

	token, _ = c.issue("removeWorktree s1", target)
	if err := c.take(token, "removeWorktree s2", target); !stale(err) {
		t.Fatalf("confirm for another command = %v, want stale", err)
	}
	token, _ = c.issue("removeWorktree s1", target)
	if err := c.take(token, "removeWorktree s1", target); err != nil {
		t.Fatalf("confirm = %v", err)
	}
	if err := c.take(token, "removeWorktree s1", target); !stale(err) {
		t.Fatalf("second confirm = %v, want stale", err)
	}

	// A token is dead at its expiry, not a moment after.
	token, _ = c.issue("removeWorktree s1", target)
	now = now.Add(2 * time.Minute)
	if err := c.take(token, "removeWorktree s1", target); !stale(err) {
		t.Fatalf("confirm at the expiry = %v, want stale", err)
	}
	if len(c.tokens) != 0 {
		t.Fatalf("%d tokens kept after use and expiry", len(c.tokens))
	}
}
