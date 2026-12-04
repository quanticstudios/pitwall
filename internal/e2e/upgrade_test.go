//go:build unix

package e2e_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/daemon"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/store"
)

// TestUpgradeFromV0326 starts the current daemon on a state.json that
// v0.3.26 saved. The tagged wire schema reads the restored state as both
// GUI and CLI. The GUI can also read the resumed pane's terminal frame.
func TestUpgradeFromV0326(t *testing.T) {
	isolate(t)
	t.Setenv("HOME", t.TempDir())
	fakeAgents(t) // the held Claude pane resumes into the fake
	worker := t.TempDir()
	saved, err := os.ReadFile(filepath.Join("..", "store", "testdata", "state-v0.3.26.json"))
	if err != nil {
		t.Fatal(err)
	}
	saved = []byte(strings.ReplaceAll(string(saved), "/repo/worker", worker))
	if err := os.MkdirAll(filepath.Dir(store.Path()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.Path(), saved, 0o600); err != nil {
		t.Fatal(err)
	}
	o := daemon.Defaults()
	o.DevProxy.Enabled = false
	o.UpdateScreenPatterns = nil
	o.PRTick = 50 * time.Millisecond
	o.PR = func(_ context.Context, dir string) (*model.PR, error) {
		if dir != worker {
			return nil, nil
		}
		return &model.PR{Number: 4, State: model.PROpen, Head: "abc", Base: "main"}, nil
	}
	o.PRs = nil
	o.PRWait = nil
	o.Branch = func(context.Context, string) (string, bool) { return "worker", true }
	startDaemonWith(t, o)

	c := connectIn(t, "gui", worker)
	var st model.State
	ready := frameContains("pane", "fake-claude ready")
	var hasFrame bool
	c.waitFor(t, timeout, func(msg any) bool {
		if m, ok := msg.(proto.StateMsg); ok && m.State.PRs["worker"].Number == 4 {
			st = m.State
		}
		hasFrame = hasFrame || ready(msg)
		return hasFrame && st.PRs["worker"].Number == 4
	})
	// The tagged PR schema has no Base field.
	if pr := st.PRs["worker"]; pr.Base != "main" || st.Fleet != nil {
		t.Fatalf("current state after restore: PR %+v, fleet %+v", pr, st.Fleet)
	}
	path, err := proto.SocketPath()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), buildTimeout)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "go", "run", "./testdata/v0326", path, worker).CombinedOutput(); err != nil {
		t.Fatalf("tagged wire client: %v\n%s", err, out)
	}

	old := connectHello(t, proto.Hello{Version: 17, Level: 113, Kind: "gui", Cwd: worker})
	select {
	case msg := <-old.msgs:
		e, ok := msg.(proto.Error)
		if v, refused := proto.RefusedVersion(e); !ok || !refused || v != proto.Version {
			t.Fatalf("an older Version got %#v", msg)
		}
	case <-time.After(timeout):
		t.Fatal("an older Version got no reply")
	}
}
