package daemon

import (
	"context"
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

const secretTTL = 24 * time.Hour

// secretsDir holds the secrets given to chat's agent, a file each; "" is
// the folder of them all.
func secretsDir(chat string) string {
	return filepath.Join(config.StateDir(), "secrets", chat)
}

// saveSecret writes m's value to a new file only the user can read and
// answers with its path. No error names the value.
func (d *Daemon) saveSecret(m proto.SecretSave) proto.SecretSaved {
	r := proto.SecretSaved{Chat: m.Chat, ID: m.ID}
	if m.Value == "" || len(m.Value) > proto.MaxSecret {
		r.Err = "a secret takes 1 byte to 64 KiB"
		return r
	}
	// Serialize saving with the tab's close, as pasteImage does, and take
	// the folder's name from the state, never from the message.
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.takesSecrets(m.Chat) {
		r.Err = "the chat has closed, or its tab runs no agent"
		return r
	}
	path, err := writeSecret(secretsDir(m.Chat), m.Value)
	if err != nil {
		log.Printf("chat %s: save a secret: %v", m.Chat, err)
		r.Err = err.Error()
	}
	r.Path = path
	return r
}

// takesSecrets reports whether id is a chat or an agent's pane. Callers
// hold d.mu.
func (d *Daemon) takesSecrets(id string) bool {
	return id != "" && (d.chats[id] != nil ||
		slices.ContainsFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == id && model.IsAgent(p.Provider) }))
}

func writeSecret(dir, value string) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	// why: MkdirAll leaves the mode of a folder that already exists.
	for _, p := range []string{filepath.Dir(dir), dir} {
		if err := os.Chmod(p, 0o700); err != nil {
			return "", err
		}
	}
	// Keep the save time across restarts even if the agent edits the file.
	f, err := os.CreateTemp(dir, "secret-"+strconv.FormatInt(time.Now().UnixNano(), 10)+"-*") // mode 0600
	if err != nil {
		return "", err
	}
	_, err = f.WriteString(value)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// dropSecrets deletes the secrets of a chat or pane that closed.
func dropSecrets(chat string) {
	if chat == "" { // the folder of them all
		return
	}
	if err := os.RemoveAll(secretsDir(chat)); err != nil {
		log.Printf("chat %s: remove its secrets: %v", chat, err)
	}
}

// haveSecrets refuses a message that names a secret of chat whose file is
// gone, so the agent is not sent to read nothing.
func haveSecrets(chat, text string) error {
	prefix := secretsDir(chat) + string(filepath.Separator)
	for {
		_, rest, ok := strings.Cut(text, prefix)
		if !ok {
			return nil
		}
		name := rest[:len(rest)-len(strings.TrimLeft(rest, "abcdefghijklmnopqrstuvwxyz-0123456789"))]
		if _, err := os.Lstat(prefix + name); name != "" && errors.Is(err, fs.ErrNotExist) {
			return invalid("a secret in this message has expired; remove it and save it again")
		}
		text = rest
	}
}

// Check queued files and new saves at least once a minute. Wake sooner
// when a file reaches its deadline between checks.
func (d *Daemon) secretLoop(ctx context.Context) {
	for ctx.Err() == nil {
		next := d.sweepSecrets(time.Now())
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Until(next)):
		}
	}
}

// sweepSecrets deletes the secrets saved secretTTL ago, and those of chats
// and panes that are gone, as after a crash. A file a queued message names
// stays until the first sweep after the message leaves the queue.
func (d *Daemon) sweepSecrets(now time.Time) time.Time {
	next := now.Add(time.Minute)
	entries, _ := os.ReadDir(secretsDir(""))
	for _, e := range entries {
		id := e.Name()
		var paths []string
		paths, next = oldSecrets(id, now, next)
		d.mu.Lock()
		c := d.chats[id]
		if !d.takesSecrets(id) && !slices.ContainsFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == id }) {
			dropSecrets(id)
			d.mu.Unlock()
			continue
		}
		if c == nil {
			queued := d.paneQueued(id)
			for _, path := range paths {
				if !queued(path) {
					logExpiryError(os.Remove(path))
				}
			}
		}
		d.mu.Unlock()
		if c != nil {
			for _, path := range paths {
				logExpiryError(c.expireSecret(path))
			}
		}
	}
	return next
}

func (c *chat) expireSecret(path string) error {
	c.secretMu.Lock()
	defer c.secretMu.Unlock()
	for _, text := range c.queuedTexts {
		if strings.Contains(text, path) {
			return nil
		}
	}
	return os.Remove(path)
}

// Copy only the text. The chat loop edits queue rows in place.
func (c *chat) publishQueuedTexts() []string {
	texts := make([]string, len(c.cfg.Queue))
	for i, q := range c.cfg.Queue {
		texts[i] = q.Text
	}
	return c.swapQueuedTexts(texts)
}

func (c *chat) swapQueuedTexts(texts []string) []string {
	c.secretMu.Lock()
	defer c.secretMu.Unlock()
	before := c.queuedTexts
	c.queuedTexts = texts
	return before
}

// paneQueued reports whether a message waiting for pane id names path.
// Callers hold d.mu.
func (d *Daemon) paneQueued(id string) func(path string) bool {
	return func(path string) bool {
		if slices.ContainsFunc(d.mail.queue[id], func(l letter) bool { return strings.Contains(l.text, path) }) {
			return true
		}
		q := d.mail.chat[id]
		names := func(r chatRow) bool { return strings.Contains(r.in.Text, path) }
		return q != nil && (slices.ContainsFunc(q.rows, names) || slices.ContainsFunc(q.sending, names))
	}
}

// oldSecrets returns expired paths and advances the next check to any earlier deadline.
func oldSecrets(chat string, now, next time.Time) ([]string, time.Time) {
	entries, _ := os.ReadDir(secretsDir(chat))
	var out []string
	for _, e := range entries {
		stamp, _, ok := strings.Cut(strings.TrimPrefix(e.Name(), "secret-"), "-")
		ns, err := strconv.ParseInt(stamp, 10, 64)
		saved := time.Unix(0, ns)
		if !ok || err != nil {
			// Files named secret-<random> have only a modification time.
			fi, err := e.Info()
			if err != nil {
				continue
			}
			saved = fi.ModTime()
		}
		deadline := saved.Add(secretTTL)
		if !now.Before(deadline) {
			out = append(out, filepath.Join(secretsDir(chat), e.Name()))
		} else if deadline.Before(next) {
			next = deadline
		}
	}
	return out, next
}

func logExpiryError(err error) {
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		log.Printf("remove an expired secret: %v", err)
	}
}
