package daemon

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/session"
)

// Codex's /status and agy's /usage or /quota, typed in the window's chat
// or the phone's, show the agent's limits in its own words as a chip and
// a card, and type nothing into the pane: Codex's of the pane's profile,
// with its named limits, and agy's quota groups.
func TestPaneChatUsage(t *testing.T) {
	d, f, call := remoteDaemon(t)
	d.mu.Lock()
	d.st.Panes[0].Provider = model.ProviderAntigravity
	d.st.Activities[d.activityIndex("a")].Provider = model.ProviderAntigravity
	d.mu.Unlock()
	d.o.Limits = func() []flow.Limit {
		return []flow.Limit{
			{Provider: model.ProviderClaude, Windows: []flow.Window{{Minutes: 300, Used: 50}}},
			{Provider: model.ProviderCodex, Profile: "work", Windows: []flow.Window{{Minutes: 300, Used: 80}}},
			{Provider: model.ProviderCodex, Windows: []flow.Window{{Minutes: 10080, Used: 1}}},
			{Provider: model.ProviderCodex, ID: "codex_spark", Name: "GPT-Spark", Windows: []flow.Window{{Minutes: 300, Used: 3}}},
		}
	}
	codexCard := "Weekly limit: 99% left\nGPT-Spark 5h limit: 97% left"
	agyCard := "Gemini Models\nFive Hour Limit Remaining: 98.28%"

	// agy's limits come from `agy usage`, which a test does not run.
	paneRead(t, d, "a", session.Snapshot{}, 0)
	d.mu.Lock()
	pc := d.paneChats["a"]
	d.mu.Unlock()
	pc.usage = func() []flow.Limit {
		return []flow.Limit{{Provider: model.ProviderAntigravity, Name: "Gemini Models", Windows: []flow.Window{{Minutes: 300, Used: 1.72}}}}
	}

	last := func(id string) (cmd, out session.Item) {
		t.Helper()
		snap, _ := paneRead(t, d, id, session.Snapshot{}, 0)
		n := len(snap.Content)
		if n < 2 {
			t.Fatalf("%s: items %+v", id, snap.Content)
		}
		return snap.Content[n-2], snap.Content[n-1]
	}
	for _, c := range []struct{ pane, cmd, want string }{{"b", "/status", codexCard}, {"a", "/quota", agyCard}, {"a", " /usage ", agyCard}} {
		time.Sleep(2 * time.Millisecond) // why: a card's id is its millisecond
		r, _ := d.chatRequest(context.Background(), proto.ChatSend{Chat: c.pane, Text: c.cmd})
		if res := r.(proto.ChatResult); res.Code != "" {
			t.Fatalf("%s %q: %+v", c.pane, c.cmd, res)
		}
		cmd, out := last(c.pane)
		if cmd.Phase != session.PhaseCommand || cmd.Text != strings.TrimSpace(c.cmd) || out.Phase != session.PhaseOutput || out.Text != c.want {
			t.Fatalf("%s %q: chip %+v card %+v", c.pane, c.cmd, cmd, out)
		}
	}

	// The phone: the same card, as the user's command and a reply of its
	// lines.
	if code, body := call("POST", "/api/send", `{"pane":"b","text":"/status"}`); code != 200 {
		t.Fatalf("phone send: %d %s", code, body)
	}
	es, _, ok := d.phoneChatEntries("b")
	if n := len(es); !ok || n < 2 || es[n-2].Kind != flow.EntryUser || es[n-2].Text != "/status" ||
		es[n-1].Kind != flow.EntryAssistant || es[n-1].Text != "Weekly limit: 99% left\n\nGPT-Spark 5h limit: 97% left" {
		t.Fatalf("phone entries %+v", es)
	}
	for i := range 2 {
		f.pane(i).mu.Lock()
		in := string(f.pane(i).input)
		f.pane(i).mu.Unlock()
		if strings.Contains(in, "/") {
			t.Fatalf("pane %d got %q typed", i, in)
		}
	}
}

// A usage command another agent has, or one with no limits read, is no
// card: it goes to the pane as before.
func TestPaneChatUsageElse(t *testing.T) {
	some := []flow.Limit{{Windows: []flow.Window{{Minutes: 300, Used: 1}}}}
	for _, c := range []struct {
		prov   model.Provider
		cmd    string
		limits []flow.Limit
	}{{model.ProviderCodex, "/usage", some}, {model.ProviderCodex, "/cost", some}, {model.ProviderAntigravity, "/status", some},
		{model.ProviderCodex, "/status", nil}, {model.ProviderAntigravity, "/usage", nil}} {
		pc := &paneChat{id: "a", path: filepath.Join(t.TempDir(), "none.jsonl"), prov: c.prov, snap: session.Snapshot{SessionID: "a"}}
		pc.tr = pc.transcript()
		pc.usage = func() []flow.Limit { return c.limits }
		if pc.dialog(paneLive{p: &fakePane{}}, c.cmd) || len(pc.snap.Content) != 0 {
			t.Errorf("%s %s with %d limits: a card %+v", c.prov, c.cmd, len(c.limits), pc.snap.Content)
		}
	}
	if !dialogCommand(proto.ChatSend{Text: "/quota"}) {
		t.Error("/quota is no dialog command")
	}
}

// A pane's own env names its account: PITWALL_PROFILE picks that
// profile's Codex limits, and a Codex home or an agy HOME that is not one
// pitwall reads limits for shows no card, so the command reaches the agent.
func TestPaneChatUsageAccount(t *testing.T) {
	d, _, _ := remoteDaemon(t)
	d.o.Limits = func() []flow.Limit {
		return []flow.Limit{
			{Provider: model.ProviderCodex, Windows: []flow.Window{{Minutes: 300, Used: 10}}},
			{Provider: model.ProviderCodex, Profile: "work", Windows: []flow.Window{{Minutes: 300, Used: 80}}},
		}
	}
	other := filepath.Join(t.TempDir(), "other")
	for _, c := range []struct {
		pane model.Pane
		want []float64 // the Used of each limit, nil for no reader
	}{
		{model.Pane{Provider: model.ProviderCodex, WorkspaceID: "w"}, []float64{10}},
		{model.Pane{Provider: model.ProviderCodex, WorkspaceID: "w", Env: []string{"PITWALL_PROFILE=work", "CODEX_HOME=" + other}}, []float64{80}},
		{model.Pane{Provider: model.ProviderCodex, WorkspaceID: "w", Env: []string{"CODEX_HOME=" + other}}, nil},
		{model.Pane{Provider: model.ProviderAntigravity, WorkspaceID: "w", Env: []string{"HOME=" + other}}, nil},
		{model.Pane{Provider: model.ProviderClaude, WorkspaceID: "w"}, nil},
	} {
		d.mu.Lock()
		read := d.usageLimits(c.pane, d.paneProfile(c.pane))
		d.mu.Unlock()
		if (read == nil) != (c.want == nil) {
			t.Fatalf("%s %q: reader %v", c.pane.Provider, c.pane.Env, read != nil)
		}
		if read == nil {
			continue
		}
		var got []float64
		for _, l := range read() {
			got = append(got, l.Windows[0].Used)
		}
		if !slices.Equal(got, c.want) {
			t.Fatalf("%s %q: %v, want %v", c.pane.Provider, c.pane.Env, got, c.want)
		}
	}
}
