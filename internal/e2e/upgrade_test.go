//go:build unix

package e2e_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/daemon"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/store"
)

// v0326Level is proto.Level in the v0.3.26 release. Its Version was 18,
// as it is now.
const v0326Level = 113

// TestUpgradeFromV0326 starts the current daemon on a state.json that
// v0.3.26 saved: the fleet worker's tab and lane come back, its pull
// request is polled again, and v0.3.26 windows and CLIs, at the same
// Version, still get the state. A client of another Version is refused
// with the Version it should use.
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

	for _, kind := range []string{"gui", "cli"} {
		c := connectHello(t, proto.Hello{Version: proto.Version, Level: v0326Level, Kind: kind, Cwd: worker})
		if kind == "cli" {
			c.send(t, proto.Sync{})
		}
		st := waitState(t, c, func(s model.State) bool { return s.Workspace("worker") != nil && s.PRs["worker"].Number == 4 })
		w := st.Workspace("worker")
		if w.Name != "work" || w.Lane.Name != "small" || !w.Lane.Nudged || !w.Lane.Start.Equal(time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)) {
			t.Fatalf("%s: restored tab %+v", kind, *w)
		}
		if len(st.Sessions) != 1 || st.Sessions[0].Name != "work" || st.Fleet != nil {
			t.Fatalf("%s: restored state: sessions %+v, fleet %+v", kind, st.Sessions, st.Fleet)
		}
	}

	old := connectHello(t, proto.Hello{Version: proto.Version - 1, Level: v0326Level, Kind: "gui", Cwd: worker})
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
