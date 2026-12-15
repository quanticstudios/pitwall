package daemon

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/quanticstudios/pitwall/internal/session"
)

// confirmFor is how long a destructive command's preview token lasts.
const confirmFor = 2 * time.Minute

// confirmation is what a preview token confirms: key names the command,
// its exact target and options, and a hash of the target's state, so any
// change since the preview makes the token fail. Any client may send the
// token back, the one that asked included: it confirms that a person saw
// the preview, it is not a second approver.
type confirmation struct {
	key     string
	expires time.Time
}

// preview is a destructive command's answer without confirm: what it
// would lose, in preview, with a new token bound to key.
func (d *Daemon) preview(key string, preview map[string]any) map[string]any {
	b := make([]byte, 16)
	rand.Read(b)
	token := hex.EncodeToString(b)
	now := time.Now()
	d.wt.mu.Lock()
	if d.wt.tokens == nil {
		d.wt.tokens = map[string]confirmation{}
	}
	maps.DeleteFunc(d.wt.tokens, func(_ string, c confirmation) bool { return now.After(c.expires) })
	d.wt.tokens[token] = confirmation{key, now.Add(confirmFor)}
	d.wt.mu.Unlock()
	preview["token"], preview["expiresAt"] = token, session.Stamp(now.Add(confirmFor))
	return map[string]any{"confirm": preview}
}

// confirmed takes token, which must be a live token for key. A token works
// once.
func (d *Daemon) confirmed(token, key string) error {
	d.wt.mu.Lock()
	c, ok := d.wt.tokens[token]
	delete(d.wt.tokens, token)
	d.wt.mu.Unlock()
	if !ok || time.Now().After(c.expires) || c.key != key {
		return chatError{"conflict", "the confirmation is stale or for something else: send the command without confirm for a new preview"}
	}
	return nil
}

// folderStamp hashes the names, modes and contents of everything under
// dir: it changes when any file there does, whatever its size and time.
func folderStamp(dir string) string {
	h := sha256.New()
	filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			fmt.Fprintf(h, "%s\x00error\x00", p)
			return nil
		}
		fmt.Fprintf(h, "%s\x00%v\x00", p, e.Type())
		if e.Type().IsRegular() {
			// O_NONBLOCK and the type check: a FIFO swapped in must not hold this.
			if f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NONBLOCK, 0); err == nil {
				if fi, err := f.Stat(); err == nil && fi.Mode().IsRegular() {
					io.Copy(h, f)
				}
				f.Close()
			}
			fmt.Fprint(h, "\x00")
		}
		return nil
	})
	return hex.EncodeToString(h.Sum(nil))
}
