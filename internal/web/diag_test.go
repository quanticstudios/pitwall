package web

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/errlog"
	"github.com/quanticstudios/pitwall/internal/timelog"
)

type fakeDiag struct {
	path      string
	release   chan struct{} // Doctor waits on it when set
	doctorErr error         // Doctor's error when set
	mu        sync.Mutex
	calls     []string
	since     []time.Time
	errs      []errlog.Event
	timing    []timelog.Event
}

func (f *fakeDiag) called(what string) {
	f.mu.Lock()
	f.calls = append(f.calls, what)
	f.mu.Unlock()
}

func (f *fakeDiag) Doctor(ctx context.Context) ([]DoctorCheck, error) {
	f.called("doctor")
	if f.release != nil {
		select {
		case <-f.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if f.doctorErr != nil {
		return nil, f.doctorErr
	}
	return []DoctorCheck{{Status: "ok", Text: "daemon: v1"}, {Status: "fail", Text: "hooks: ~/.claude/settings.json needs: added Stop", Fix: "pitwall hooks install"}}, nil
}

func (f *fakeDiag) ErrorLog(since time.Time) ([]errlog.Event, error) {
	f.called("errlog")
	f.mu.Lock()
	f.since = append(f.since, since)
	f.mu.Unlock()
	return slices.Clone(f.errs), nil
}

func (f *fakeDiag) TimeLog(since time.Time) ([]timelog.Event, error) {
	f.called("timelog")
	return slices.Clone(f.timing), nil
}

func (f *fakeDiag) KeepAwake() KeepAwake {
	f.called("keepAwake")
	return KeepAwake{Enabled: true, GraceSeconds: 900, Holding: true, Available: true}
}

func (f *fakeDiag) ConfigPath() string { f.called("config"); return f.path }

func (f *fakeDiag) sinceAt(i int) time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.since[i]
}

func (f *fakeDiag) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// diagClient is a connection to a server with fd, past welcome.
func diagClient(t *testing.T, fd *fakeDiag) (*client, []any) {
	t.Helper()
	s, hs := newServer(t, fixed(goodToken))
	s.Diag = fd
	c, _ := dial(t, hs, "", "")
	c.send(t, hi(goodToken, Protocol))
	w := c.json(t)
	return c, w["capabilities"].([]any)
}

// ask sends frame and returns its result, checked against the schema.
func (c *client) ask(t *testing.T, root schema, frame map[string]any) map[string]any {
	t.Helper()
	c.send(t, frame)
	r := c.json(t)
	b, _ := json.Marshal(r)
	var v any
	json.Unmarshal(b, &v)
	for _, e := range validate(root, root, v, frame["type"].(string)+" result") {
		t.Error(e)
	}
	return r
}

func TestDiagnosticsReads(t *testing.T) {
	root := loadSchema(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte("[remote.tailscale]\nauth_key = \"tskey-auth-kSECRET123-ABC\"\n\n[[agents.preset]]\nname = \"p\"\nagent = \"claude\"\nenv = [\"ANTHROPIC_API_KEY=very-secret\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	fd := &fakeDiag{path: path}
	for i := range 5 {
		fd.errs = append(fd.errs, errlog.Event{V: 1, T: now.Add(time.Duration(i) * time.Second), Kind: errlog.Command, Command: "go test", Output: "FAIL", Exit: i + 1})
	}
	fd.timing = []timelog.Event{{V: 1, T: now, Kind: "turn", Pane: "p1", Ms: 1200, Model: 1000, Tools: map[string]int64{"test": 200}}}
	c, caps := diagClient(t, fd)
	for _, cmd := range diagCommands {
		if !slices.Contains(caps, any(cmd)) {
			t.Errorf("welcome capabilities lack %s: %v", cmd, caps)
		}
	}

	r := c.ask(t, root, map[string]any{"type": "doctor", "id": "1"})
	d := r["data"].(map[string]any)
	if r["ok"] != true || d["failed"] != true || len(d["checks"].([]any)) != 2 {
		t.Fatalf("doctor: %v", r)
	}

	r = c.ask(t, root, map[string]any{"type": "errlog", "id": "2", "limit": 2, "since": now.Add(-time.Hour).Format(time.RFC3339)})
	d = r["data"].(map[string]any)
	evs := d["errors"].([]any)
	if r["ok"] != true || len(evs) != 2 || d["truncated"] != true || evs[1].(map[string]any)["exit"] != float64(5) {
		t.Fatalf("errlog: %v", r)
	}
	if got := fd.sinceAt(0); !got.Equal(now.Add(-time.Hour).Truncate(time.Second)) {
		t.Errorf("errlog since %v", got)
	}
	r = c.ask(t, root, map[string]any{"type": "errlog", "id": "2b"})
	if d := r["data"].(map[string]any); len(d["errors"].([]any)) != 5 || d["truncated"] != false || time.Since(fd.sinceAt(1)) < 23*time.Hour {
		t.Fatalf("errlog default: %v since %v", r, fd.sinceAt(1))
	}

	r = c.ask(t, root, map[string]any{"type": "timelog", "id": "3"})
	if evs := r["data"].(map[string]any)["timing"].([]any); r["ok"] != true || len(evs) != 1 {
		t.Fatalf("timelog: %v", r)
	}

	r = c.ask(t, root, map[string]any{"type": "keepAwake", "id": "4"})
	if ka := r["data"].(map[string]any)["keepAwake"].(map[string]any); ka["holding"] != true || ka["graceSeconds"] != float64(900) {
		t.Fatalf("keepAwake: %v", r)
	}

	r = c.ask(t, root, map[string]any{"type": "getConfig", "id": "5"})
	b, _ := json.Marshal(r)
	if r["ok"] != true || strings.Contains(string(b), "kSECRET123") || strings.Contains(string(b), "very-secret") {
		t.Fatalf("getConfig leaks a secret: %s", b)
	}
	d = r["data"].(map[string]any)
	if d["path"] != path || !strings.Contains(string(b), `"ANTHROPIC_API_KEY=[redacted]"`) || len(d["configCheck"].(map[string]any)["problems"].([]any)) != 0 {
		t.Fatalf("getConfig: %s", b)
	}

	r = c.ask(t, root, map[string]any{"type": "validateConfig", "id": "6", "text": "[agents]\nmax_runing = 2\n"})
	probs := r["data"].(map[string]any)["configCheck"].(map[string]any)["problems"].([]any)
	if r["ok"] != true || len(probs) != 1 || probs[0].(map[string]any)["line"] != float64(2) {
		t.Fatalf("validateConfig: %v", r)
	}
	r = c.ask(t, root, map[string]any{"type": "validateConfig", "id": "7", "text": "[agents]\nmax_running = 2\n"})
	if probs := r["data"].(map[string]any)["configCheck"].(map[string]any)["problems"].([]any); r["ok"] != true || len(probs) != 0 {
		t.Fatalf("validateConfig good text: %v", r)
	}
	if data, _ := os.ReadFile(path); !strings.Contains(string(data), "kSECRET123") {
		t.Errorf("validateConfig changed config.toml: %q", data)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("validateConfig wrote files: %v", entries)
	}

	// Refusals.
	for _, f := range []map[string]any{
		{"type": "errlog", "id": "8", "limit": 0},
		{"type": "errlog", "id": "8", "limit": 1001},
		{"type": "timelog", "id": "8", "since": "yesterday"},
		{"type": "validateConfig", "id": "8"},
		{"type": "validateConfig", "id": "8", "text": 3},
	} {
		c.send(t, f)
		if r := c.json(t); r["ok"] != false || r["code"] != "invalid" {
			t.Errorf("%v: %v", f, r)
		}
	}
}

// TestDoctorErrors: the daemon's one-at-a-time guard answers busy, and a
// doctor that failed to run answers its error, never checks.
func TestDoctorErrors(t *testing.T) {
	root := loadSchema(t)
	for _, tc := range []struct {
		err  error
		code string
	}{
		{ErrDoctorBusy, "busy"},
		{errors.New("pitwall doctor: exit status 2"), "conflict"},
		{context.DeadlineExceeded, "timeout"},
	} {
		c, _ := diagClient(t, &fakeDiag{doctorErr: tc.err})
		if r := c.ask(t, root, map[string]any{"type": "doctor", "id": "1"}); r["ok"] != false || r["code"] != tc.code || r["data"] != nil {
			t.Errorf("doctor failing with %v: %v, want %s", tc.err, r, tc.code)
		}
	}
}

// TestDiagnosticsNeedToken: a bad token is closed before any read runs,
// and a server without Diag offers none of them.
func TestDiagnosticsNeedToken(t *testing.T) {
	fd := &fakeDiag{path: filepath.Join(t.TempDir(), "config.toml")}
	s, hs := newServer(t, fixed(goodToken))
	s.Diag = fd
	c, _ := dial(t, hs, "", "")
	c.send(t, hi("not-the-token", Protocol))
	c.send(t, map[string]any{"type": "getConfig", "id": "1"})
	if code, _ := c.closed(t); code != 4001 {
		t.Fatalf("close %d, want 4001", code)
	}
	if got := fd.seen(); len(got) != 0 {
		t.Fatalf("a bad token reached %v", got)
	}

	_, hs = newServer(t, fixed(goodToken))
	c, _ = dial(t, hs, "", "")
	c.send(t, hi(goodToken, Protocol))
	for _, cap := range c.json(t)["capabilities"].([]any) {
		if slices.Contains(diagCommands, cap.(string)) {
			t.Errorf("a server without Diag offers %v", cap)
		}
	}
	c.send(t, map[string]any{"type": "getConfig", "id": "2"})
	if r := c.json(t); r["code"] != "unsupported" {
		t.Errorf("getConfig without Diag: %v", r)
	}
}
