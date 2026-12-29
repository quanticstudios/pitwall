package app

import (
	"image"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gioui.org/io/event"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/transfer"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/ui/chatin"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// A pasted key reaches no file the window writes: Ctrl+S refuses while it
// waits for a choice, and a draft stashed after it was saved has its name
// and path.
func TestSecretNotInStashFile(t *testing.T) {
	secret := "ghp" + "_" + strings.Repeat("aB3dE6gH", 5)
	u := &ui{stashes: &stashFiles{dir: t.TempDir()}}
	st := model.State{Chats: []model.Chat{{ID: "c1"}}}
	c := u.composer(&st, "c1")
	snap := session.Snapshot{SessionID: "c1", SessionState: session.StateReady, Provider: model.ProviderClaude}
	var r input.Router
	var ops op.Ops
	now := time.Now()
	var sent []any
	do := func(evs ...event.Event) {
		r.Queue(evs...)
		for range 3 {
			ops.Reset()
			now = now.Add(10 * time.Millisecond)
			gtx := gl.Context{Ops: &ops, Source: r.Source(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: gl.Constraints{Max: image.Pt(1000, 800)}, Now: now}
			c.Layout(gtx, theme.Dark(), chatin.Env{Chat: "c1", Snap: &snap, Width: 960, Focus: true, Secrets: true, TextFiles: true})
			r.Frame(&ops)
			sent = append(sent, c.Messages()...)
		}
		if list, ok := c.StashChanged(); ok {
			u.stashes.save(stashKey("c1"), list)
		}
		u.stashes.flush()
	}
	press := func(n key.Name, mods key.Modifiers) {
		do(key.Event{Name: n, Modifiers: mods, State: key.Press}, key.Event{Name: n, Modifiers: mods, State: key.Release})
	}
	onDisk := func() string {
		files, _ := filepath.Glob(filepath.Join(u.stashes.dir, "*"))
		var all strings.Builder
		for _, f := range files {
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			all.Write(b)
		}
		return all.String()
	}
	do()
	press("V", key.ModShortcut)
	do(transfer.DataEvent{Type: "application/text", Open: func() io.ReadCloser { return io.NopCloser(strings.NewReader("use " + secret)) }})
	press("S", key.ModCtrl)
	if got := onDisk(); got != "" {
		t.Fatal("a draft with an unsaved key was stashed")
	}
	press(key.NameReturn, 0) // Save as secret
	press(key.NameReturn, 0) // the form, its name filled in
	if len(sent) != 1 {
		t.Fatalf("sent %d messages, want the SecretSave", len(sent))
	}
	s := sent[0].(proto.SecretSave)
	if s.Value != secret {
		t.Fatal("saved another value")
	}
	c.SecretSaved(proto.SecretSaved{Chat: "c1", ID: s.ID, Path: "/state/secrets/c1/secret-1"})
	do()
	press("S", key.ModCtrl)
	if got := onDisk(); strings.Contains(got, secret) || !strings.Contains(got, "/state/secrets/c1/secret-1") {
		t.Fatalf("the stash file has the path %v, the key %v", strings.Contains(got, "secret-1"), strings.Contains(got, secret))
	}
}
