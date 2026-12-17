package daemon

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/gitstat"
	"github.com/quanticstudios/pitwall/internal/model"
)

// BenchmarkClaudeAutoContinue is the settings read attended() makes under
// d.mu for each Claude tab stopped at a usage limit.
func BenchmarkClaudeAutoContinue(b *testing.B) {
	path := filepath.Join(b.TempDir(), "settings.json")
	body := `{"model":"opus","effortLevel":"high","autoContinueAtUsageLimit":false,"permissions":{"allow":[` +
		strings.Repeat(`"Bash(go test:*)",`, 200) + `"Read"]}}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		if claudeAutoContinueFile(path) {
			b.Fatal("read true")
		}
	}
}

// BenchmarkRemoteWebSettings is one tick of the phone and tailscale loops'
// config reads (each loop reads Remote and Web every 2s).
func BenchmarkRemoteWebSettings(b *testing.B) {
	dir := b.TempDir()
	b.Setenv("XDG_CONFIG_HOME", dir)
	if err := os.MkdirAll(filepath.Dir(config.Path()), 0o700); err != nil {
		b.Fatal(err)
	}
	if err := os.WriteFile(config.Path(), []byte(config.Default()), 0o600); err != nil {
		b.Fatal(err)
	}
	o := Defaults()
	for b.Loop() {
		_ = o.Remote().Enabled
		_ = o.Web().Bundle
	}
}

// BenchmarkClaudeBridges is one remote-control scan of a sessions dir.
func BenchmarkClaudeBridges(b *testing.B) {
	dir := b.TempDir()
	for i := range 40 {
		body := fmt.Sprintf(`{"pid":%d,"sessionId":"%08d-0000-0000-0000-000000000000","cwd":"/work/repo","startedAt":%d,"kind":"interactive","entrypoint":"cli","bridgeSessionId":null}`, 1000+i, i, 1700000000000+i)
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%d.json", 1000+i)), []byte(body), 0o600); err != nil {
			b.Fatal(err)
		}
	}
	for b.Loop() {
		if len(claudeBridges(dir)) != 40 {
			b.Fatal("missed sessions")
		}
	}
}

// BenchmarkRadarOverlaps is one radar scan over 8 worktrees of one repo,
// each Changes taking about as long as a small git run.
func BenchmarkRadarOverlaps(b *testing.B) {
	f := &fakeRadar{changes: map[string]gitstat.Changes{}}
	var tabs []radarTab
	for i := range 8 {
		dir := fmt.Sprintf("/wt/%d", i)
		f.changes[dir] = gitstat.Changes{Uncommitted: []string{"shared.go", fmt.Sprintf("own%d.go", i)}}
		tabs = append(tabs, radarTab{id: fmt.Sprint(i), branch: fmt.Sprint("b", i), dir: dir})
	}
	d := f.daemon()
	d.o.Changes = func(ctx context.Context, dir string) (gitstat.Changes, error) {
		time.Sleep(2 * time.Millisecond)
		return f.Changes(ctx, dir)
	}
	for b.Loop() {
		got, err := d.overlaps(context.Background(), tabs)
		if err != nil || len(got) != 8 {
			b.Fatal(err, len(got))
		}
	}
}

// BenchmarkCheckPorts is one port round over 10 worktree tabs with a
// 10-port block each and one listener.
func BenchmarkCheckPorts(b *testing.B) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	p := ln.Addr().(*net.TCPAddr).Port
	d := &Daemon{o: Options{Save: func(model.State) error { return nil }}}
	for i := range 10 {
		first := 20000 + 10*i
		if i == 0 {
			first = p
		}
		d.st.Workspaces = append(d.st.Workspaces, model.Workspace{ID: fmt.Sprint(i), Ports: model.PortBlock{First: first, Last: first + 9}})
	}
	for b.Loop() {
		d.checkPorts()
		if d.st.Listening["0"][0] != p {
			b.Fatal(d.st.Listening)
		}
	}
}
