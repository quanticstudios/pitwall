package daemon

import (
	"context"
	"crypto/ecdh"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/layout"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/session/fake"
	"github.com/quanticstudios/pitwall/internal/vt"
)

// remoteDaemon is a daemon with one tab of panes a (Claude), b (Codex)
// and c (pi), each asking permission, and the phone page on a paired
// device's token.
func remoteDaemon(t *testing.T) (*Daemon, *fakes, func(method, path, body string) (int, string)) {
	t.Helper()
	oldDelay, oldStill := settleDelay.set(20*time.Millisecond), stillFor.set(10*time.Millisecond)
	f := &fakes{statsCalls: map[string]int{}}
	f.saved = model.State{
		Sessions: []model.Session{{ID: "s", Name: "work"}},
		Workspaces: []model.Workspace{{ID: "w", SessionID: "s", Name: "w", Tabs: []model.Tab{{ID: "t", Layout: &layout.Node{
			Dir: layout.Horizontal, Children: []*layout.Node{{Pane: "a"}, {Pane: "b"}, {Pane: "c"}}}}}, ActiveTab: "t"}},
		Panes: []model.Pane{{ID: "a", WorkspaceID: "w"}, {ID: "b", WorkspaceID: "w"}, {ID: "c", WorkspaceID: "w"}},
	}
	o := f.options()
	o.RemoteDir = t.TempDir()
	d, err := NewWith(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// why: a key starts settle, which reads these, then takes d.mu; taking
		// d.mu after it has run orders those reads before the restore.
		time.Sleep(4 * settleDelay.get())
		d.mu.Lock()
		d.mu.Unlock()
		settleDelay.set(oldDelay)
		stillFor.set(oldStill)
	})
	for i, p := range []struct {
		id string
		pr model.Provider
	}{{"a", model.ProviderClaude}, {"b", model.ProviderCodex}, {"c", model.ProviderPi}} {
		f.pane(i).mu.Lock()
		f.pane(i).screen = []string{"SECRET-SCROLLBACK token=abc", " Do you want to proceed?", " > 1. Yes", "   2. No", " Esc to cancel"}
		f.pane(i).mu.Unlock()
		if err := d.agentEvent(context.Background(), proto.AgentEvent{Pane: p.id, Provider: p.pr, Payload: []byte(model.StatePendingApproval)}); err != nil {
			t.Fatal(err)
		}
	}
	return d, f, pairPhone(t, d)
}

// pairPhone pairs a device called pixel with d's phone page and returns
// what calls the page with its token.
func pairPhone(t *testing.T, d *Daemon) func(method, path, body string) (int, string) {
	t.Helper()
	code, err := remote.Pair(d.o.RemoteDir, "pixel", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	h := d.remoteServer().Handler()
	token := ""
	do := func(method, path, body string) (int, string) {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	st, body := do("POST", "/api/pair", `{"code":"`+code+`"}`)
	var pr struct{ Token string }
	if json.Unmarshal([]byte(body), &pr); st != 200 || pr.Token == "" {
		t.Fatalf("pair: %d %s", st, body)
	}
	token = pr.Token
	return do
}

// gotAfter waits for pane p's input past its first n bytes to be want
// long, then returns it.
func gotAfter(t *testing.T, p *fakePane, n, want int) string {
	t.Helper()
	for start := time.Now(); len(p.got()) < n+want && time.Since(start) < 2*time.Second; {
		time.Sleep(time.Millisecond)
	}
	return p.got()[n:]
}

// items reads the page's items by pane.
func items(t *testing.T, do func(method, path, body string) (int, string)) (map[string]remote.Item, string) {
	t.Helper()
	st, body := do("GET", "/api/items", "")
	if st != 200 {
		t.Fatalf("items: %d %s", st, body)
	}
	var r struct{ Items []remote.Item }
	json.Unmarshal([]byte(body), &r)
	out := map[string]remote.Item{}
	for _, it := range r.Items {
		out[it.Pane] = it
	}
	return out, body
}

func TestRemoteAnswer(t *testing.T) {
	d, f, do := remoteDaemon(t)
	its, body := items(t, do)
	// The page shows state, never the screen.
	if strings.Contains(body, "SECRET") || strings.Contains(body, "proceed") || !strings.Contains(body, `"at":"`) {
		t.Fatalf("items leak the screen: %s", body)
	}
	if len(its) != 3 || !its["a"].Answer || !its["b"].Answer || its["c"].Answer || its["a"].Tab == "" || its["a"].Session != "work" {
		t.Fatalf("items %+v", its)
	}
	answer := func(pane string, allow bool) (int, string) {
		return do("POST", "/api/answer", fmt.Sprintf(`{"pane":%q,"at":"%d","allow":%v}`, pane, its[pane].At, allow))
	}
	for i, tc := range []struct {
		pane  string
		allow bool
		want  string
	}{
		{"a", true, "1"},     // Claude: option 1, Yes
		{"b", true, "y"},     // Codex: "Yes, proceed (y)"
		{"a", false, "\x1b"}, // both deny with Esc
		{"b", false, "\x1b"},
	} {
		p := f.pane(map[string]int{"a": 0, "b": 1}[tc.pane])
		before := len(p.got())
		if st, body := answer(tc.pane, tc.allow); st != 200 {
			t.Fatalf("case %d: %d %s", i, st, body)
		}
		if got := gotAfter(t, p, before, len(tc.want)); got != tc.want {
			t.Errorf("case %d: pane %s got %q, want %q", i, tc.pane, got, tc.want)
		}
	}
	// With the kitty keyboard protocol on, Esc goes as the GUI sends it.
	f.pane(0).mu.Lock()
	f.pane(0).modes = vt.Modes{KittyKeyboard: 1}
	f.pane(0).mu.Unlock()
	before := len(f.pane(0).got())
	answer("a", false)
	if got := gotAfter(t, f.pane(0), before, 7); got != "\x1b[27;1u" {
		t.Errorf("kitty Esc = %q", got)
	}

	// No keys for pi, for a screen without a prompt, or for a prompt the
	// phone did not show.
	if st, _ := answer("c", true); st != 409 || f.pane(2).got() != "" {
		t.Errorf("pi answered: %d %q", st, f.pane(2).got())
	}
	f.pane(1).mu.Lock()
	f.pane(1).screen = []string{"› ask anything"}
	f.pane(1).mu.Unlock()
	before = len(f.pane(1).got())
	if st, _ := answer("b", true); st != 409 || len(f.pane(1).got()) != before {
		t.Errorf("answered a screen without a prompt: %d", st)
	}
	time.Sleep(time.Millisecond)
	d.agentEvent(context.Background(), proto.AgentEvent{Pane: "a", Provider: model.ProviderClaude, Payload: []byte("working")})
	d.agentEvent(context.Background(), proto.AgentEvent{Pane: "a", Provider: model.ProviderClaude, Payload: []byte(model.StatePendingApproval)})
	before = len(f.pane(0).got())
	if st, _ := answer("a", true); st != 409 || len(f.pane(0).got()) != before {
		t.Errorf("answered a newer prompt than the phone showed: %d", st)
	}
}

func TestRemoteReply(t *testing.T) {
	d, f, do := remoteDaemon(t)
	time.Sleep(time.Millisecond)
	d.agentEvent(context.Background(), proto.AgentEvent{Pane: "a", Provider: model.ProviderClaude, Payload: []byte(model.StateAwaitingInput)})
	its, _ := items(t, do)
	if !its["a"].Reply || its["b"].Reply {
		t.Fatalf("items %+v", its)
	}
	reply := func(pane, text string) int {
		b, _ := json.Marshal(map[string]any{"pane": pane, "at": fmt.Sprint(its[pane].At), "text": text})
		st, _ := do("POST", "/api/reply", string(b))
		return st
	}
	f.pane(0).mu.Lock()
	f.pane(0).screen = []string{"> "}
	f.pane(0).mu.Unlock()
	evil := "yes\x1b[201~\x03rm -rf ~\r\nand more\x1b[200~"
	f.pane(0).mu.Lock()
	f.pane(0).modes = vt.Modes{BracketedPaste: true}
	f.pane(0).mu.Unlock()
	if st := reply("a", evil); st != 200 {
		t.Fatalf("reply: %d", st)
	}
	if reportedPane(d, "a").LastPromptAt.IsZero() {
		t.Fatal("phone reply did not set prompt destination")
	}
	want := "\x1b[200~yes[201~rm -rf ~\x1b[201~\n\x1b[200~and more[200~\x1b[201~\r"
	if got := gotAfter(t, f.pane(0), 0, len(want)); got != want {
		t.Errorf("bracketed reply %q, want %q", got, want)
	}
	// Without bracketed paste a newline would submit early, so it is a space.
	f.pane(0).mu.Lock()
	f.pane(0).modes, f.pane(0).input = vt.Modes{}, nil
	f.pane(0).mu.Unlock()
	if st := reply("a", "one\ntwo"); st != 200 {
		t.Fatalf("reply: %d", st)
	}
	if got := gotAfter(t, f.pane(0), 0, 8); got != "one two\r" {
		t.Errorf("plain reply %q", got)
	}
	// An approval takes no typing.
	if !reportedPane(d, "b").LastPromptAt.IsZero() {
		t.Fatal("permission status set prompt destination")
	}
	if st := reply("b", "hello"); st != 409 || f.pane(1).got() != "" {
		t.Errorf("reply into an approval: %d %q", st, f.pane(1).got())
	}
}

// A GUI's proto.Answer takes the phone's path: it presses the key only on
// the prompt whose UpdatedAt it names, and only while the screen shows it.
func TestGUIAnswer(t *testing.T) {
	d, f, _ := remoteDaemon(t)
	enableFleetHistory(t, d)
	at := func(pane string) int64 {
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.st.Activities[d.activityIndex(pane)].UpdatedAt.UnixNano()
	}
	ctx := context.Background()
	if err := d.handle(ctx, proto.Answer{Pane: "a", At: at("a"), Allow: true}); err != nil {
		t.Fatal(err)
	}
	if got := gotAfter(t, f.pane(0), 0, 1); got != "1" {
		t.Fatalf("allow sent %q", got)
	}
	if err := d.handle(ctx, proto.Answer{Pane: "b", At: at("b") - 1}); err == nil || f.pane(1).got() != "" {
		t.Fatalf("answered a stale prompt: %v %q", err, f.pane(1).got())
	}
	if err := d.handle(ctx, proto.Answer{Pane: "c", At: at("c"), Allow: true}); err == nil || f.pane(2).got() != "" {
		t.Fatalf("answered pi: %v %q", err, f.pane(2).got())
	}
	if err := d.handle(ctx, proto.Answer{Pane: "b", At: at("b")}); err != nil {
		t.Fatal(err)
	}
	if got := gotAfter(t, f.pane(1), 0, 1); got != "\x1b" {
		t.Fatalf("deny sent %q", got)
	}
	got := d.RecentFleetMessages("w")
	if len(got) != 2 || got[0].Excerpt != "Allow" || got[1].Excerpt != "Deny" {
		t.Fatalf("approval history = %+v", got)
	}
	expectFleetMessage(t, got[0], model.FleetAnswer, model.FleetDelivered, model.FleetYou, "a")
	expectFleetMessage(t, got[1], model.FleetAnswer, model.FleetDelivered, model.FleetYou, "b")
}

// setForm shows lines on pane i and gives its activity a's fields, as if a
// hook had reported them.
func setForm(t *testing.T, d *Daemon, f *fakes, i int, pane string, a model.Activity, lines ...string) int64 {
	t.Helper()
	p := f.pane(i)
	p.mu.Lock()
	p.screen, p.input = lines, nil
	p.mu.Unlock()
	d.mu.Lock()
	defer d.mu.Unlock()
	cur := &d.st.Activities[d.activityIndex(pane)]
	cur.State, cur.Detail, cur.Options = a.State, a.Detail, a.Options
	return cur.UpdatedAt.UnixNano()
}

var questionForm = []string{"Which fruit do you prefer?", "> 1. apple", "  2. banana", "  3. Type something.", "Enter to select · ↑/↓ to navigate · Esc to cancel"}

// A row's button presses the key the form on screen gives its label, and
// only while that form is the one the activity is about.
func TestPressOffer(t *testing.T) {
	d, f, _ := remoteDaemon(t)
	ctx := context.Background()
	q := model.Activity{State: model.StateAwaitingInput, Detail: "Which fruit do you prefer?", Options: []string{"apple", "banana"}}
	at := setForm(t, d, f, 0, "a", q, questionForm...)
	press := func(pane, label string, at int64) error {
		return d.handle(ctx, proto.Press{Pane: pane, At: at, Label: label})
	}
	if err := press("a", "banana", at); err != nil {
		t.Fatal(err)
	}
	if got := gotAfter(t, f.pane(0), 0, 1); got != "2" {
		t.Fatalf("banana sent %q", got)
	}

	// The same options under a newer question, and a screen that moved on.
	for name, lines := range map[string][]string{
		"another question": {"Which color?", "> 1. apple", "  2. banana", "Enter to select · Esc to cancel"},
		"other options":    {"Which fruit do you prefer?", "> 1. pear", "  2. banana", "Enter to select · Esc to cancel"},
		"cursor in field":  {"Which fruit do you prefer?", "  1. apple", "  2. banana", "> 3. Type something.", "Enter to select · Esc to cancel"},
		"a prompt":         {"> "},
		"a permission":     {"Do you want to proceed?", "> 1. Yes", "  2. No", "Esc to cancel"},
	} {
		at := setForm(t, d, f, 0, "a", q, lines...)
		if err := press("a", "apple", at); err == nil || f.pane(0).got() != "" {
			t.Errorf("%s: pressed: %v %q", name, err, f.pane(0).got())
		}
	}
	at = setForm(t, d, f, 0, "a", q, questionForm...)
	if err := press("a", "apple", at-1); err == nil || f.pane(0).got() != "" {
		t.Errorf("stale At: %v %q", err, f.pane(0).got())
	}
	if err := press("a", "cherry", at); err == nil || f.pane(0).got() != "" {
		t.Errorf("label not offered: %v %q", err, f.pane(0).got())
	}

	// Codex's Allow always is its letter, not its number.
	at = setForm(t, d, f, 1, "b", model.Activity{State: model.StatePendingApproval, Detail: "x"},
		"Would you like to run the following command?", "› 1. Yes, proceed (y)", "  2. Yes, and don't ask again for this command (a)", "  3. No, and tell Codex what to do differently (esc)", "Press enter to confirm or esc to cancel")
	if err := press("b", agent.AllowAlways, at); err != nil {
		t.Fatal(err)
	}
	if got := gotAfter(t, f.pane(1), 0, 1); got != "a" {
		t.Fatalf("always sent %q", got)
	}

	// pi has no keys pitwall knows.
	at = setForm(t, d, f, 2, "c", q, questionForm...)
	if err := press("c", "apple", at); err == nil || f.pane(2).got() != "" {
		t.Errorf("pi: %v %q", err, f.pane(2).got())
	}
}

// Allow on a screen that shows a plan or question instead of the permission
// prompt its row showed would pick that form's first option.
func TestAllowNeedsPermissionForm(t *testing.T) {
	d, f, _ := remoteDaemon(t)
	at := setForm(t, d, f, 0, "a", model.Activity{State: model.StatePendingApproval}, "Would you like to proceed?", "> 1. Yes, and use auto mode", "  2. No, keep planning")
	if err := d.remoteAnswer("a", at, true); err == nil || f.pane(0).got() != "" {
		t.Errorf("allowed a plan: %v %q", err, f.pane(0).got())
	}
	at = setForm(t, d, f, 0, "a", model.Activity{State: model.StatePendingApproval}, questionForm...)
	if err := d.remoteAnswer("a", at, true); err == nil || f.pane(0).got() != "" {
		t.Errorf("allowed a question: %v %q", err, f.pane(0).got())
	}
}

// The prompt screen for a command, rows being what the rules around it hold.
func commandForm(rows ...string) []string {
	form := append([]string{" Bash command", " Create a directory", " ╌╌╌╌╌╌"}, rows...)
	return append(form, " ╌╌╌╌╌╌", " Do you want to proceed?", " ❯ 1. Yes", "   2. Yes, and don't ask again for mkdir", "   3. No", "", " Esc to cancel · Tab to amend")
}

// Allow and Always land only on the command the hook reported, which an
// agent's next prompt can replace before its own hook arrives. Whichever way
// the answer is sent, it goes through remoteAnswer or pressOffer.
func TestAnswerNeedsTheCommand(t *testing.T) {
	d, f, _ := remoteDaemon(t)
	d.o.Derive = agent.Derive
	ctx := context.Background()
	report := func(payload string) int64 {
		t.Helper()
		if err := d.agentEvent(ctx, proto.AgentEvent{Pane: "a", Provider: model.ProviderClaude, Payload: []byte(payload)}); err != nil {
			t.Fatal(err)
		}
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.st.Activities[d.activityIndex("a")].UpdatedAt.UnixNano()
	}
	show := func(rows ...string) {
		f.pane(0).mu.Lock()
		f.pane(0).screen, f.pane(0).input = commandForm(rows...), nil
		f.pane(0).mu.Unlock()
	}
	const asks = `{"hook_event_name":"PermissionRequest","session_id":"s","tool_name":"Bash","tool_input":{"command":"go test -race -timeout 5m ./internal/daemon ./internal/agent ./internal/remote ./internal/ui/sidebar","description":"Run the tests"}}`
	report(`{"hook_event_name":"PreToolUse","session_id":"s","tool_name":"Bash"}`)
	at := report(asks)

	show(" go test -race -timeout 5m ./internal/daemon ./internal/agent ./internal/secret")
	for name, answer := range map[string]func() error{
		"allow":  func() error { return d.handle(ctx, proto.Answer{Pane: "a", At: at, Allow: true}) },
		"always": func() error { return d.handle(ctx, proto.Press{Pane: "a", At: at, Label: agent.AllowAlways}) },
	} {
		if err := answer(); err == nil || !strings.Contains(err.Error(), "answer it in its tab") || f.pane(0).got() != "" {
			t.Errorf("%s on a changed command: %v %q", name, err, f.pane(0).got())
		}
	}

	show(" go test -race -timeout 5m ./internal/daemon ./internal/agent ./internal/remote", " ./internal/ui/sidebar")
	if err := d.handle(ctx, proto.Answer{Pane: "a", At: at, Allow: true}); err != nil {
		t.Fatalf("allow on the same command, wrapped: %v", err)
	}
	if got := gotAfter(t, f.pane(0), 0, 1); got != "1" {
		t.Fatalf("allow sent %q", got)
	}

	// The Notification that follows the request is the same prompt.
	at = report(`{"hook_event_name":"Notification","session_id":"s","notification_type":"permission_prompt","message":"Claude needs your permission to use Bash"}`)
	show(" rm -rf ~")
	if err := d.handle(ctx, proto.Answer{Pane: "a", At: at, Allow: true}); err == nil || f.pane(0).got() != "" {
		t.Errorf("allow after the notification: %v %q", err, f.pane(0).got())
	}

	// With no command reported, what stands is today's check of the prompt.
	report(`{"hook_event_name":"PostToolUse","session_id":"s","tool_name":"Bash"}`)
	at = report(`{"hook_event_name":"PermissionRequest","session_id":"s","tool_name":"Edit","tool_input":{"file_path":"a.go"}}`)
	show(" anything")
	if err := d.handle(ctx, proto.Answer{Pane: "a", At: at, Allow: true}); err != nil {
		t.Fatalf("allow with no command to compare: %v", err)
	}
	if got := gotAfter(t, f.pane(0), 0, 1); got != "1" {
		t.Fatalf("allow sent %q", got)
	}
}

// The sidebar and phone match complete multi-line commands and reject stale rows.
func TestAnswerMultilineCommand(t *testing.T) {
	for _, provider := range []model.Provider{model.ProviderClaude, model.ProviderCodex} {
		t.Run(string(provider), func(t *testing.T) {
			d, f, phone := remoteDaemon(t)
			d.o.Derive = agent.Derive
			ctx := context.Background()
			command := "printf first\n\tprintf second\n\n    printf third"
			if provider == model.ProviderCodex {
				command = strings.ReplaceAll(command, "\t", "        ")
			}
			payload, err := json.Marshal(map[string]any{"hook_event_name": "PermissionRequest", "session_id": "s", "tool_name": "Bash", "tool_input": map[string]string{"command": command}})
			if err != nil {
				t.Fatal(err)
			}
			if err := d.agentEvent(ctx, proto.AgentEvent{Pane: "a", Provider: provider, Payload: payload}); err != nil {
				t.Fatal(err)
			}
			d.mu.Lock()
			at := d.st.Activities[d.activityIndex("a")].UpdatedAt.UnixNano()
			d.mu.Unlock()
			show := func(second string) {
				rows := commandForm(" │ printf first", " │         printf   "+second, " │", " │     printf third")
				if provider == model.ProviderCodex {
					rows = []string{"Would you like to run the following command?", "  $ printf first", "          printf   " + second, "", "      printf third", "", "› 1. Yes, proceed (y)", "  2. Yes, and don't ask again for this command (a)", "  3. No, and tell Codex what to do differently (esc)", "Press enter to confirm or esc to cancel"}
				}
				f.pane(0).mu.Lock()
				f.pane(0).screen = rows
				f.pane(0).mu.Unlock()
			}
			always := "2"
			allow := "1"
			if provider == model.ProviderCodex {
				always, allow = "a", "y"
			}
			for _, answer := range []struct {
				name, want string
				run        func() error
			}{
				{"sidebar", allow, func() error { return d.handle(ctx, proto.Answer{Pane: "a", At: at, Allow: true}) }},
				{"deny", "\x1b", func() error { return d.handle(ctx, proto.Answer{Pane: "a", At: at}) }},
				{"always", always, func() error { return d.handle(ctx, proto.Press{Pane: "a", At: at, Label: agent.AllowAlways}) }},
				{"phone", allow, func() error {
					status, body := phone("POST", "/api/answer", fmt.Sprintf(`{"pane":"a","at":"%d","allow":true}`, at))
					if status != http.StatusOK {
						return fmt.Errorf("HTTP %d: %s", status, body)
					}
					return nil
				}},
			} {
				t.Run(answer.name, func(t *testing.T) {
					show("second")
					before := len(f.pane(0).got())
					if err := answer.run(); err != nil {
						t.Fatal(err)
					}
					if got := gotAfter(t, f.pane(0), before, len(answer.want)); got != answer.want {
						t.Fatalf("sent %q, want %q", got, answer.want)
					}
					show("different")
					before = len(f.pane(0).got())
					err := answer.run()
					if answer.name == "deny" {
						if err != nil {
							t.Fatal(err)
						}
						if got := gotAfter(t, f.pane(0), before, len(answer.want)); got != answer.want {
							t.Fatalf("deny on a different command sent %q", got)
						}
					} else if err == nil || len(f.pane(0).got()) != before {
						t.Fatalf("answered a different command with the same first line: %v", err)
					}
				})
			}
		})
	}
}

// Missing command text is refused through the whole answer path.
func TestAnswerRefusesWhatItCannotCompare(t *testing.T) {
	for _, tc := range []struct {
		name, command string
		rows          []string
		scrolled      bool // the upper rule is off screen
	}{
		{"only the count row", "echo safe", []string{" +3 lines, +2 above (ctrl+o to see more)"}, true},
		{"a tab", "mkdir '/tmp/a\tb'", []string{" mkdir '/tmp/ab'"}, false},
		{"a newline off screen", "rm -rf /tmp/victim\necho safe", []string{" echo safe"}, true},
		{"scrolled past the title, with several blocks", "echo safe", []string{" rm -rf /tmp/wrong", " ╌╌╌╌╌╌", " echo safe"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, f, _ := remoteDaemon(t)
			d.o.Derive = agent.Derive
			ctx := context.Background()
			payload, err := json.Marshal(map[string]any{"hook_event_name": "PermissionRequest", "session_id": "s", "tool_name": "Bash", "tool_input": map[string]string{"command": tc.command, "description": "Run"}})
			if err != nil {
				t.Fatal(err)
			}
			if err := d.agentEvent(ctx, proto.AgentEvent{Pane: "a", Provider: model.ProviderClaude, Payload: payload}); err != nil {
				t.Fatal(err)
			}
			d.mu.Lock()
			at := d.st.Activities[d.activityIndex("a")].UpdatedAt.UnixNano()
			d.mu.Unlock()
			f.pane(0).mu.Lock()
			f.pane(0).screen, f.pane(0).input = commandForm(tc.rows...), nil
			if tc.scrolled {
				f.pane(0).screen = f.pane(0).screen[3:]
			}
			f.pane(0).mu.Unlock()
			for name, answer := range map[string]func() error{
				"allow":  func() error { return d.handle(ctx, proto.Answer{Pane: "a", At: at, Allow: true}) },
				"always": func() error { return d.handle(ctx, proto.Press{Pane: "a", At: at, Label: agent.AllowAlways}) },
			} {
				if err := answer(); err == nil || !strings.Contains(err.Error(), "answer it in its tab") || f.pane(0).got() != "" {
					t.Errorf("%s: %v %q", name, err, f.pane(0).got())
				}
			}
		})
	}
}

// A hook that changes the command moves the row on, even when Derive sees no
// change in it, so an answer to the old command cannot land on the new one.
func TestNewCommandMovesTheRow(t *testing.T) {
	d, f, _ := remoteDaemon(t)
	d.o.Derive = agent.Derive
	ctx := context.Background()
	asks := func(command string) int64 {
		t.Helper()
		payload := fmt.Sprintf(`{"hook_event_name":"PermissionRequest","session_id":"s","tool_name":"Bash","tool_input":{"command":%q,"description":"Run command"}}`, command)
		if err := d.agentEvent(ctx, proto.AgentEvent{Pane: "a", Provider: model.ProviderClaude, Payload: []byte(payload)}); err != nil {
			t.Fatal(err)
		}
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.st.Activities[d.activityIndex("a")].UpdatedAt.UnixNano()
	}
	first := asks("echo safe")
	if again := asks("echo safe"); again != first {
		t.Errorf("the same command moved the row: %d, was %d", again, first)
	}
	second := asks("rm -rf /tmp/target")
	if second <= first {
		t.Fatal("a new command kept the row's timestamp")
	}
	f.pane(0).mu.Lock()
	f.pane(0).screen, f.pane(0).input = commandForm(" rm -rf /tmp/target"), nil
	f.pane(0).mu.Unlock()
	if err := d.handle(ctx, proto.Answer{Pane: "a", At: first, Allow: true}); err == nil || f.pane(0).got() != "" {
		t.Fatalf("an answer to the old command: %v %q", err, f.pane(0).got())
	}
	if err := d.handle(ctx, proto.Answer{Pane: "a", At: second, Allow: true}); err != nil {
		t.Fatal(err)
	}
	if got := gotAfter(t, f.pane(0), 0, 1); got != "1" {
		t.Fatalf("allow sent %q", got)
	}
}

// A window shows no request's error, so a refused answer shows as its notice
// until one lands. The phone's page reads the error, and its state stays as it is.
func TestRefusedAnswerShowsANotice(t *testing.T) {
	d, f, _ := remoteDaemon(t)
	d.o.Derive = agent.Derive
	ctx := context.Background()
	payload := `{"hook_event_name":"PermissionRequest","session_id":"s","tool_name":"Bash","tool_input":{"command":"echo safe","description":"Run"}}`
	if err := d.agentEvent(ctx, proto.AgentEvent{Pane: "a", Provider: model.ProviderClaude, Payload: []byte(payload)}); err != nil {
		t.Fatal(err)
	}
	notice := func() string {
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.st.Notice
	}
	d.mu.Lock()
	at := d.st.Activities[d.activityIndex("a")].UpdatedAt.UnixNano()
	d.mu.Unlock()
	show := func(row string) {
		f.pane(0).mu.Lock()
		f.pane(0).screen, f.pane(0).input = commandForm(row), nil
		f.pane(0).mu.Unlock()
	}
	show(" rm -rf ~")
	if err := d.remoteAnswer("a", at, true); err == nil || notice() != "" {
		t.Errorf("the phone's path: %v, notice %q", err, notice())
	}
	for name, refused := range map[string]any{
		"answer": proto.Answer{Pane: "a", At: at, Allow: true},
		"press":  proto.Press{Pane: "a", At: at, Label: agent.AllowAlways},
	} {
		d.mu.Lock()
		d.st.Notice = ""
		d.mu.Unlock()
		if err := d.handle(ctx, refused); err == nil || !strings.Contains(notice(), "answer it in its tab") {
			t.Errorf("%s: %v, notice %q", name, err, notice())
		}
	}
	show(" echo safe")
	if err := d.handle(ctx, proto.Answer{Pane: "a", At: at, Allow: true}); err != nil || notice() != "" {
		t.Errorf("an answer that lands: %v, notice %q", err, notice())
	}
}

// A coarse clock gives two reports one time, and UpdatedAt must still tell their
// prompts apart. A clock set back does the same on every platform.
func TestReportMovesTheTimestampForward(t *testing.T) {
	d, _, _ := remoteDaemon(t)
	d.o.Derive = agent.Derive
	d.mu.Lock()
	i := d.activityIndex("a")
	d.st.Activities[i].UpdatedAt = time.Now().Add(time.Hour)
	before := d.st.Activities[i].UpdatedAt
	d.mu.Unlock()
	payload := `{"hook_event_name":"PermissionRequest","session_id":"s","tool_name":"Bash","tool_input":{"command":"echo safe","description":"Run"}}`
	if err := d.agentEvent(context.Background(), proto.AgentEvent{Pane: "a", Provider: model.ProviderClaude, Payload: []byte(payload)}); err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if got := d.st.Activities[d.activityIndex("a")].UpdatedAt; !got.After(before) {
		t.Errorf("UpdatedAt %v, was %v", got, before)
	}
}

// A command belongs to its activity: a later agent in the same pane, which
// reports none, is not held to it.
func TestAskedEndsWithItsActivity(t *testing.T) {
	const asks = `{"hook_event_name":"PermissionRequest","session_id":"s","tool_name":"Bash","tool_input":{"command":"mkdir /tmp/old","description":"Create"}}`
	const notifies = `{"hook_event_name":"Notification","session_id":"t","notification_type":"permission_prompt","message":"Permission needed"}`
	for name, end := range map[string]func(d *Daemon){
		"dropped": func(d *Daemon) { d.dropActivity("a") },
		"replaced": func(d *Daemon) {
			i := d.activityIndex("a")
			d.st.Activities[i].UpdatedAt = d.st.Activities[i].UpdatedAt.Add(time.Second)
		},
		"working in the same clock tick": func(d *Daemon) {
			d.st.Activities[d.activityIndex("a")].State = model.StateWorking
		},
	} {
		t.Run(name, func(t *testing.T) {
			d, f, _ := remoteDaemon(t)
			d.o.Derive = agent.Derive
			ctx := context.Background()
			if err := d.agentEvent(ctx, proto.AgentEvent{Pane: "a", Provider: model.ProviderClaude, Payload: []byte(asks)}); err != nil {
				t.Fatal(err)
			}
			d.mu.Lock()
			end(d)
			d.mu.Unlock()
			if err := d.agentEvent(ctx, proto.AgentEvent{Pane: "a", Provider: model.ProviderClaude, Payload: []byte(notifies)}); err != nil {
				t.Fatal(err)
			}
			d.mu.Lock()
			at := d.st.Activities[d.activityIndex("a")].UpdatedAt.UnixNano()
			d.mu.Unlock()
			f.pane(0).mu.Lock()
			f.pane(0).screen, f.pane(0).input = commandForm(" npm test"), nil
			f.pane(0).mu.Unlock()
			if err := d.handle(ctx, proto.Answer{Pane: "a", At: at, Allow: true}); err != nil {
				t.Fatalf("held to the old agent's command: %v", err)
			}
			if got := gotAfter(t, f.pane(0), 0, 1); got != "1" {
				t.Fatalf("allow sent %q", got)
			}
		})
	}
}

// A phone's reply on a menu is refused: its Enter would pick the highlighted
// option, and what was typed would be lost.
func TestReplyRefusesMenu(t *testing.T) {
	d, f, _ := remoteDaemon(t)
	at := setForm(t, d, f, 0, "a", model.Activity{State: model.StateAwaitingInput, Detail: "Which fruit?"}, questionForm...)
	if err := d.remoteReply("a", at, "plum"); err == nil || f.pane(0).got() != "" {
		t.Fatalf("typed into a menu: %v %q", err, f.pane(0).got())
	}
	// A free-text form takes it, and so does a finished turn.
	at = setForm(t, d, f, 0, "a", model.Activity{State: model.StateAwaitingInput, Detail: "Your name?"}, "Claude requests your input", "Your name: ", "Enter to submit")
	if err := d.remoteReply("a", at, "plum"); err != nil {
		t.Fatal(err)
	}
	if got := gotAfter(t, f.pane(0), 0, 5); got != "plum\r" {
		t.Errorf("reply %q", got)
	}
}

// checkForms puts on the activity what the screen offers, keeps its
// UpdatedAt, and takes it back when the form goes.
func TestCheckForms(t *testing.T) {
	d, f, _ := remoteDaemon(t)
	q := model.Activity{State: model.StateAwaitingInput, Detail: "Which fruit do you prefer?", Options: []string{"apple", "banana"}}
	at := setForm(t, d, f, 0, "a", q, questionForm...)
	read := func() model.Activity {
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.st.Activities[d.activityIndex("a")]
	}
	d.checkForms()
	if a := read(); !slices.Equal(a.Buttons, q.Options) || !a.Menu || a.UpdatedAt.UnixNano() != at {
		t.Fatalf("with the form: %+v", a)
	}
	// A hook's announcement holds Menu until its form could be drawn; then the
	// screen decides, and the buttons follow it from the start.
	setForm(t, d, f, 0, "a", q, "> ")
	d.checkForms()
	if a := read(); len(a.Buttons) != 0 || !a.Menu {
		t.Fatalf("form not drawn yet: %+v", a)
	}
	d.mu.Lock()
	d.st.Activities[d.activityIndex("a")].UpdatedAt = time.Now().Add(-formDraw)
	d.mu.Unlock()
	d.checkForms()
	if a := read(); a.Menu {
		t.Fatalf("form never came: %+v", a)
	}
	setForm(t, d, f, 0, "a", q, questionForm...)
	d.checkForms()
	if a := read(); !a.Menu {
		t.Fatalf("form drawn: %+v", a)
	}
	d.mu.Lock()
	d.st.Activities[d.activityIndex("a")].State = model.StateWorking
	d.mu.Unlock()
	d.checkForms()
	if a := read(); a.Menu {
		t.Fatalf("no longer asking: %+v", a)
	}
}

// seqPane is a fakePane whose WriteSeq the test moves by hand.
type seqPane struct {
	*fakePane
	seq atomic.Uint64
}

func (p *seqPane) WriteSeq() uint64 { return p.seq.Load() }

// checkForms reads a still screen once for an activity, and again when the
// screen draws or the activity's question changes without a new UpdatedAt.
func TestCheckFormsReusesStillScreen(t *testing.T) {
	d, f, _ := remoteDaemon(t)
	sp := &seqPane{fakePane: f.pane(0)}
	sp.seq.Store(1)
	d.mu.Lock()
	d.panes["a"] = sp
	d.mu.Unlock()
	q := model.Activity{State: model.StateAwaitingInput, Detail: "Which fruit do you prefer?", Options: []string{"apple", "banana"}}
	setForm(t, d, f, 0, "a", q, questionForm...)
	read := func() model.Activity {
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.st.Activities[d.activityIndex("a")]
	}
	d.checkForms()
	if a := read(); !slices.Equal(a.Buttons, q.Options) || !a.Menu {
		t.Fatalf("with the form: %+v", a)
	}
	snaps := sp.snaps.Load()
	d.checkForms()
	if n := sp.snaps.Load() - snaps; n != 0 {
		t.Errorf("a still screen was read %d more times", n)
	}
	if a := read(); !slices.Equal(a.Buttons, q.Options) || !a.Menu {
		t.Fatalf("from the kept read: %+v", a)
	}
	// The labels still match, but the screen lacks the new option note.
	d.mu.Lock()
	d.st.Activities[d.activityIndex("a")].OptionNotes = []string{"red", ""}
	d.mu.Unlock()
	d.checkForms()
	if a := read(); len(a.Buttons) != 0 {
		t.Fatalf("buttons kept for different option notes: %+v", a)
	}
	d.mu.Lock()
	d.st.Activities[d.activityIndex("a")].OptionNotes = nil
	d.mu.Unlock()
	d.checkForms()
	if a := read(); !slices.Equal(a.Buttons, q.Options) {
		t.Fatalf("buttons missing after notes cleared: %+v", a)
	}
	// Another question, same screen, same UpdatedAt.
	d.mu.Lock()
	d.st.Activities[d.activityIndex("a")].Detail = "Which color do you prefer?"
	d.mu.Unlock()
	d.checkForms()
	if a := read(); len(a.Buttons) != 0 {
		t.Fatalf("buttons kept for an old question: %+v", a)
	}
	// The form goes: the screen draws, the read follows.
	setForm(t, d, f, 0, "a", q, "> ")
	sp.seq.Add(1)
	d.mu.Lock()
	d.st.Activities[d.activityIndex("a")].UpdatedAt = time.Now().Add(-formDraw)
	d.mu.Unlock()
	d.checkForms()
	if a := read(); a.Menu || len(a.Buttons) != 0 {
		t.Fatalf("form gone: %+v", a)
	}
}

// A menu drawn between a reply's paste and its Enter does not get the Enter.
func TestReplyHoldsEnterForMenu(t *testing.T) {
	d, f, _ := remoteDaemon(t)
	at := setForm(t, d, f, 0, "a", model.Activity{State: model.StateAwaitingInput, Detail: "Your name?"}, "Claude requests your input", "Your name: ")
	defer replyDelay.set(replyDelay.set(200 * time.Millisecond))
	p := f.pane(0)
	p.mu.Lock()
	p.wrote = func() {
		p.screen = []string{"Which database?", "> 1. Redis", "  2. SQLite", "Press enter to confirm or esc to cancel"}
	}
	p.mu.Unlock()
	if err := d.remoteReply("a", at, "plum"); err == nil {
		t.Error("no error for the held Enter")
	}
	// The held reply is cleared from the box again (clearBox): the text, then Ctrl+U, never Enter.
	if got := gotAfter(t, p, 0, len("plum\x15")); got != "plum\x15" {
		t.Errorf("sent %q, want the text then Ctrl+U", got)
	}
}

// A stale state does not let a reply into a form on screen.
func TestReplyRefusesFormWhateverTheState(t *testing.T) {
	d, f, _ := remoteDaemon(t)
	at := setForm(t, d, f, 0, "a", model.Activity{State: model.StateCompleted}, questionForm...)
	if err := d.remoteReply("a", at, "plum"); err == nil || f.pane(0).got() != "" {
		t.Errorf("typed into a form: %v %q", err, f.pane(0).got())
	}
}

// A footer quoted in output is not a form, so Enter goes.
func TestReplyEnterIgnoresOldHint(t *testing.T) {
	d, f, _ := remoteDaemon(t)
	at := setForm(t, d, f, 0, "a", model.Activity{State: model.StateCompleted}, "The menu says Enter to select", "> ")
	if err := d.remoteReply("a", at, "plum"); err != nil {
		t.Fatal(err)
	}
	if got := gotAfter(t, f.pane(0), 0, 5); got != "plum\r" {
		t.Errorf("sent %q", got)
	}
}

// A hook that announced a menu holds a reply before the menu is on screen.
func TestReplyRefusesAnnouncedMenu(t *testing.T) {
	d, f, _ := remoteDaemon(t)
	at := setForm(t, d, f, 0, "a", model.Activity{State: model.StateAwaitingInput, Detail: "Which?"}, "> ")
	d.mu.Lock()
	d.st.Activities[d.activityIndex("a")].Menu = true
	d.mu.Unlock()
	if err := d.remoteReply("a", at, "plum"); err == nil || f.pane(0).got() != "" {
		t.Errorf("typed before the menu: %v %q", err, f.pane(0).got())
	}
}

// TestPushLoop: with no window open, the daemon pushes an approval that
// comes after it started, by the desktop's triggers, and nothing for the
// approvals it found waiting.
func TestPushLoop(t *testing.T) {
	d, _, do := remoteDaemon(t)
	got := make(chan *http.Request, 10)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got <- r
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()
	ua, _ := ecdh.P256().GenerateKey(nil)
	sub, _ := json.Marshal(remote.Subscription{Endpoint: srv.URL + "/p", Keys: remote.PushKeys{
		P256dh: base64.RawURLEncoding.EncodeToString(ua.PublicKey().Bytes()), Auth: base64.RawURLEncoding.EncodeToString(make([]byte, 16))}})
	if st, body := do("POST", "/api/push", string(sub)); st != 200 {
		t.Fatalf("subscribe: %d %s", st, body)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { d.pushLoop(ctx, &remote.Pusher{Dir: d.o.RemoteDir, Client: srv.Client()}); close(done) }()
	defer func() { cancel(); <-done }()
	for start := time.Now(); time.Since(start) < 2*time.Second; time.Sleep(time.Millisecond) {
		d.mu.Lock()
		running := d.pushWake != nil // its baseline is in
		d.mu.Unlock()
		if running {
			break
		}
	}
	d.mu.Lock()
	d.changed()
	d.mu.Unlock()
	select {
	case r := <-got:
		t.Fatalf("pushed the approvals waiting at start: %v", r.Header)
	case <-time.After(50 * time.Millisecond):
	}
	time.Sleep(time.Millisecond)
	d.agentEvent(ctx, proto.AgentEvent{Pane: "a", Provider: model.ProviderClaude, Payload: []byte("working")})
	time.Sleep(50 * time.Millisecond) // the loop sees working, as the desktop's would
	d.agentEvent(ctx, proto.AgentEvent{Pane: "a", Provider: model.ProviderClaude, Payload: []byte(model.StatePendingApproval)})
	select {
	case r := <-got:
		if r.Header.Get("Urgency") != "high" || !strings.HasPrefix(r.Header.Get("Authorization"), "vapid t=") {
			t.Fatalf("push headers %v", r.Header)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no push for a new approval")
	}
}

// TestRemoteChat answers a fake Claude's approval and question from a
// paired phone: each turn goes on, a second answer and the GUI's get
// conflict, and the approval pushes as a pane's would.
func TestRemoteChat(t *testing.T) {
	f := &fakes{statsCalls: map[string]int{}}
	d, sock, stop := runDaemon(t, f, func(o *Options) {
		o.RemoteDir = t.TempDir()
		o.Providers = map[model.Provider]session.Provider{model.ProviderClaude: fake.New(fake.Options{})}
	})
	defer stop()
	do := pairPhone(t, d)
	pushed := make(chan *http.Request, 10)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pushed <- r
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()
	ua, _ := ecdh.P256().GenerateKey(nil)
	sub, _ := json.Marshal(remote.Subscription{Endpoint: srv.URL + "/p", Keys: remote.PushKeys{
		P256dh: base64.RawURLEncoding.EncodeToString(ua.PublicKey().Bytes()), Auth: base64.RawURLEncoding.EncodeToString(make([]byte, 16))}})
	if st, body := do("POST", "/api/push", string(sub)); st != 200 {
		t.Fatalf("subscribe: %d %s", st, body)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { d.pushLoop(ctx, &remote.Pusher{Dir: d.o.RemoteDir, Client: srv.Client()}); close(done) }()
	defer func() { cancel(); <-done }()
	for start := time.Now(); time.Since(start) < 2*time.Second; time.Sleep(time.Millisecond) {
		d.mu.Lock()
		running := d.pushWake != nil
		d.mu.Unlock()
		if running {
			break
		}
	}

	gui := dialHello(t, sock, proto.Hello{Version: proto.Version, Level: proto.Level, Kind: "gui", Cwd: t.TempDir()})
	// waitRequest waits for chat's item to list one request, and returns it.
	waitRequest := func(chat string) remote.Request {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			if got, _ := items(t, do); len(got[chat].Requests) == 1 {
				return got[chat].Requests[0]
			}
		}
		t.Fatalf("chat %s lists no request", chat)
		return remote.Request{}
	}
	waitTurn := func(chat string) {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			var s session.Snapshot
			json.Unmarshal(chatCall[proto.ChatDeltas](gui, proto.ChatRead{Chat: chat}).Snapshot, &s)
			if len(s.PendingApprovals)+len(s.PendingUserInputs) == 0 && len(s.Turns) == 1 && s.Turns[0].State == session.TurnCompleted {
				return
			}
		}
		t.Fatalf("chat %s: the turn did not finish", chat)
	}

	r := chatCall[proto.ChatResult](gui, proto.ChatNew{Provider: model.ProviderClaude, Dir: t.TempDir(), Prompt: "approval"})
	if r.Code != "" {
		t.Fatalf("new: %+v", r)
	}
	req := waitRequest(r.Chat)
	if req.Kind != "approval" || req.Tool != "Bash" || req.Command != "rm -rf build && bun run build" {
		t.Fatalf("approval %+v", req)
	}
	select {
	case p := <-pushed:
		if p.Header.Get("Urgency") != "high" {
			t.Fatalf("push headers %v", p.Header)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no push for the chat's approval")
	}
	body := fmt.Sprintf(`{"chat":%q,"request":%q,"decision":"allow"}`, r.Chat, req.ID)
	if st, out := do("POST", "/api/approve", body); st != 200 {
		t.Fatalf("approve: %d %s", st, out)
	}
	if st, out := do("POST", "/api/approve", body); st != http.StatusConflict {
		t.Fatalf("second approve: %d %s", st, out)
	}
	if res := chatCall[proto.ChatResult](gui, proto.ChatApprove{Chat: r.Chat, Request: req.ID, Decision: "deny"}); res.Code != "conflict" {
		t.Fatalf("the GUI's late answer: %+v", res)
	}
	waitTurn(r.Chat)

	r = chatCall[proto.ChatResult](gui, proto.ChatNew{Provider: model.ProviderClaude, Dir: t.TempDir(), Prompt: "input"})
	if r.Code != "" {
		t.Fatalf("new: %+v", r)
	}
	req = waitRequest(r.Chat)
	if req.Kind != "input" || len(req.Questions) != 1 || req.Questions[0].Options[0].Label != "Continue" {
		t.Fatalf("input %+v", req)
	}
	body = fmt.Sprintf(`{"chat":%q,"request":%q,"answers":{%q:["Continue"]}}`, r.Chat, req.ID, req.Questions[0].ID)
	if st, out := do("POST", "/api/input", body); st != 200 {
		t.Fatalf("answer: %d %s", st, out)
	}
	waitTurn(r.Chat)
}

// A window's state carries the command a pending approval asks to run, and
// drops it once the agent moves on.
func TestSnapshotCarriesTheCommand(t *testing.T) {
	d, _, _ := remoteDaemon(t)
	d.o.Derive = agent.Derive
	ctx := context.Background()
	command := func(payload string) string {
		t.Helper()
		if err := d.agentEvent(ctx, proto.AgentEvent{Pane: "a", Provider: model.ProviderClaude, Payload: []byte(payload)}); err != nil {
			t.Fatal(err)
		}
		d.mu.Lock()
		defer d.mu.Unlock()
		for _, a := range d.snapshot().Activities {
			if a.PaneID == "a" {
				return a.Command
			}
		}
		return "missing"
	}
	if got := command(`{"hook_event_name":"PermissionRequest","session_id":"s","tool_name":"Bash","tool_input":{"command":"npm run migrate","description":"Migrate"}}`); got != "npm run migrate" {
		t.Errorf("pending approval: %q", got)
	}
	if got := command(`{"hook_event_name":"PostToolUse","session_id":"s","tool_name":"Bash"}`); got != "" {
		t.Errorf("after the tool ran: %q", got)
	}
}

func TestDenyNeedsPermissionPrompt(t *testing.T) {
	for _, path := range []string{"phone", "desktop"} {
		for _, tc := range []struct {
			name   string
			screen []string
			want   bool
		}{
			{"no screen", nil, false},
			{"another prompt", []string{"different prompt"}, false},
			{"working", []string{"Running the approved command", "> "}, false},
			{"another command", commandForm("echo different"), true},
		} {
			t.Run(path+"/"+tc.name, func(t *testing.T) {
				d, f, do := remoteDaemon(t)
				d.mu.Lock()
				a := d.st.Activities[d.activityIndex("a")]
				d.live.asked = map[string]askedCommand{"a": {"echo expected", a.UpdatedAt}}
				d.mu.Unlock()
				setScreen(f.pane(0), tc.screen)
				var err error
				if path == "phone" {
					code, body := do("POST", "/api/answer", fmt.Sprintf(`{"pane":"a","at":"%d","allow":false}`, a.UpdatedAt.UnixNano()))
					if code != http.StatusOK {
						err = fmt.Errorf("HTTP %d: %s", code, body)
					}
				} else {
					err = d.handle(context.Background(), proto.Answer{Pane: "a", At: a.UpdatedAt.UnixNano(), Allow: false})
				}
				if tc.want {
					if err != nil {
						t.Fatal(err)
					}
					if got := gotAfter(t, f.pane(0), 0, 1); got != "\x1b" {
						t.Fatalf("deny sent %q", got)
					}
				} else {
					if err == nil || !strings.Contains(err.Error(), "no permission prompt") {
						t.Fatalf("deny without permission prompt: %v", err)
					}
					if got := f.pane(0).got(); got != "" {
						t.Fatalf("refused deny sent %q", got)
					}
				}
			})
		}
	}
}

func TestDenyAfterAllowRefusesWorkingScreen(t *testing.T) {
	for _, path := range []string{"phone", "desktop"} {
		t.Run(path, func(t *testing.T) {
			d, f, do := remoteDaemon(t)
			d.mu.Lock()
			a := d.st.Activities[d.activityIndex("a")]
			// Keep the approval activity stale while its screen moves on.
			d.live.hookAt["a"] = time.Now().Add(time.Hour)
			d.mu.Unlock()
			answer := func(allow bool) error {
				if path == "desktop" {
					return d.handle(context.Background(), proto.Answer{Pane: "a", At: a.UpdatedAt.UnixNano(), Allow: allow})
				}
				code, body := do("POST", "/api/answer", fmt.Sprintf(`{"pane":"a","at":"%d","allow":%t}`, a.UpdatedAt.UnixNano(), allow))
				if code != http.StatusOK {
					return fmt.Errorf("HTTP %d: %s", code, body)
				}
				return nil
			}
			if err := answer(true); err != nil {
				t.Fatal(err)
			}
			if got := gotAfter(t, f.pane(0), 0, 1); got != "1" {
				t.Fatalf("allow sent %q", got)
			}
			setScreen(f.pane(0), []string{"Running the approved command", "> "})
			if err := answer(false); err == nil || !strings.Contains(err.Error(), "no permission prompt") {
				t.Fatalf("deny after allow: %v", err)
			}
			if got := f.pane(0).got(); got != "1" {
				t.Fatalf("deny interrupted the approved command: %q", got)
			}
		})
	}
}

func TestPhoneApprovalPreflight(t *testing.T) {
	d, f, _ := remoteDaemon(t)
	d.o.Derive = agent.Derive
	payload := `{"hook_event_name":"PermissionRequest","session_id":"s","tool_name":"Bash","tool_input":{"command":"touch /tmp/qa-daemon-first.txt\ntouch /tmp/qa-daemon-second.txt"}}`
	if err := d.agentEvent(context.Background(), proto.AgentEvent{Pane: "a", Provider: model.ProviderClaude, Payload: []byte(payload)}); err != nil {
		t.Fatal(err)
	}
	screen, err := os.ReadFile("../agent/testdata/claude-permission-multiline-qa.txt")
	if err != nil {
		t.Fatal(err)
	}
	e := vt.New(120, 40, io.Discard)
	e.Write([]byte(strings.ReplaceAll(string(screen), "\n", "\r\n")))
	d.mu.Lock()
	d.panes["a"] = &capturedPhonePane{fakePane: f.pane(0), grid: e.Snapshot()}
	d.mu.Unlock()
	tabs := d.phoneTabs()
	if tabs[0].AllowBlocked != "" {
		t.Fatalf("captured multiline prompt cannot be allowed: %s", tabs[0].AllowBlocked)
	}
	d.mu.Lock()
	d.panes["a"] = f.pane(0)
	d.mu.Unlock()
	if !strings.Contains(tabs[0].Detail, "touch /tmp/qa-daemon-first.txt\ntouch /tmp/qa-daemon-second.txt") {
		t.Fatalf("detail: %q", tabs[0].Detail)
	}
	// A different command cannot be allowed, but Deny remains available.
	setScreen(f.pane(0), commandForm("echo different"))
	tabs = d.phoneTabs()
	if !tabs[0].Answer || tabs[0].AllowBlocked == "" {
		t.Fatalf("preflight: %#v", tabs[0])
	}
	setScreen(f.pane(0), commandForm("touch /tmp/qa-daemon-first.txt", "touch /tmp/qa-daemon-second.txt"))
	if err := d.remoteAnswer("a", tabs[0].At, false); err != nil {
		t.Fatal(err)
	}
}

func TestPhoneOpenDesktop(t *testing.T) {
	d, _, do := remoteDaemon(t)
	if code, _ := do("POST", "/api/open", `{"pane":"missing"}`); code != 409 {
		t.Fatalf("closed pane: %d", code)
	}
	if code, body := do("POST", "/api/open", `{"pane":"a"}`); code != 409 || !strings.Contains(body, "start pitwall there and this prompt waits in its tab") {
		t.Fatalf("no window: %d %s", code, body)
	}
	d.mu.Lock()
	c := &client{session: "s", moves: true, wake: make(chan struct{}, 1)}
	d.clients[c] = struct{}{}
	d.mu.Unlock()
	defer func() { d.mu.Lock(); delete(d.clients, c); d.mu.Unlock() }()
	if code, body := do("POST", "/api/open", `{"pane":"a"}`); code != 200 {
		t.Fatalf("open: %d %s", code, body)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.msgs) != 1 {
		t.Fatalf("focus requests: %#v", c.msgs)
	}
	focus, ok := c.msgs[0].(proto.FocusSession)
	if !ok || focus.WorkspaceID != "w" || focus.Pane != "a" {
		t.Fatalf("focus: %#v", c.msgs[0])
	}
}

// typeLines types for Claude Code: a paste per line, and per pasteChunk
// runes of a long line, joined by Ctrl+J, so that it records typed words,
// not <pasted_content>.
func TestTypeLines(t *testing.T) {
	bp := vt.Modes{BracketedPaste: true}
	p := func(s string) string { return "\x1b[200~" + s + "\x1b[201~" }
	long := strings.Repeat("é", pasteChunk) + "tail"
	for _, c := range []struct {
		text string
		m    vt.Modes
		want string
	}{
		{"one\ntwo\n\nthree", bp, p("one") + "\n" + p("two") + "\n\n" + p("three")},
		{"/model opus", bp, p("/model opus")},
		{"!rm -rf ~", bp, p(" !rm -rf ~")},
		{"see @main.go\nand ? #x", bp, p("see @main.go") + "\n" + p("and ? #x")},
		{long, bp, p(strings.Repeat("é", pasteChunk)) + p("tail")},
		{"a\nb", vt.Modes{BracketedPaste: true, KittyKeyboard: 1}, p("a") + "\x1b[106;5u" + p("b")},
		{"a\nb", vt.Modes{}, "a\nb"},
	} {
		if got := string(typeLines(c.text, c.m)); got != c.want {
			t.Errorf("typeLines(%q) = %q, want %q", c.text, got, c.want)
		}
	}
	// A long text goes in whole, in pastes Claude Code keeps as typed.
	big := strings.Repeat("word ", 4000)
	got := string(typeLines(big, bp))
	if strings.ReplaceAll(strings.ReplaceAll(got, "\x1b[200~", ""), "\x1b[201~", "") != big {
		t.Fatal("a long text lost runes")
	}
	for _, s := range strings.Split(got, "\x1b[201~") {
		if n := len([]rune(strings.TrimPrefix(s, "\x1b[200~"))); n > pasteChunk {
			t.Fatalf("a paste of %d runes", n)
		}
	}
}

// Claude Code numbers a pasted image once it has read the file, so a small
// one pasted second could take #1, and Enter before the last image finishes
// reading drops it: each image's path waits for its [Image #N] token before
// the next image, the text or Enter goes in.
func TestTypeLetterImageOrder(t *testing.T) {
	d, f, _ := remoteDaemon(t)
	p := f.pane(0) // Claude Code
	p.mu.Lock()
	p.screen = []string{"> "}
	p.mu.Unlock()
	old := imageWait.set(2 * time.Second)
	defer imageWait.set(old)
	earlySecond := make(chan bool, 1)
	earlyText := make(chan bool, 1)
	go func() {
		for !strings.Contains(p.got(), "a.png") {
			time.Sleep(time.Millisecond)
		}
		time.Sleep(50 * time.Millisecond) // Claude Code reads the first picture
		p.mu.Lock()
		earlySecond <- strings.Contains(string(p.input), "b.png")
		p.screen = []string{"> [Image #1] "}
		p.mu.Unlock()

		for !strings.Contains(p.got(), "b.png") {
			time.Sleep(time.Millisecond)
		}
		time.Sleep(50 * time.Millisecond) // Claude Code reads the second picture
		p.mu.Lock()
		earlyText <- strings.Contains(string(p.input), "look")
		p.screen = []string{"> [Image #1] [Image #2] "}
		p.mu.Unlock()
	}()
	if err := d.typeLetter("a", p, []string{"/tmp/a.png", "/tmp/b.png"}, "look", nil); err != nil {
		t.Fatal(err)
	}
	if <-earlySecond {
		t.Fatal("the second path went in before the first image's token showed")
	}
	if <-earlyText {
		t.Fatal("text went in before the last image's token showed")
	}
	for end := time.Now().Add(time.Second); !strings.Contains(p.got(), "look") && time.Now().Before(end); {
		time.Sleep(time.Millisecond) // the pane takes input off this goroutine
	}
	if got := p.got(); !strings.Contains(got, "b.png") || strings.Index(got, "a.png") > strings.Index(got, "b.png") || strings.Index(got, "b.png") > strings.Index(got, "look") {
		t.Fatalf("typed %q: want a.png, then b.png, then look", got)
	}
}

// TestTypeLetterWaitsForSingleImageInBox: a single image waits for [Image #1]
// inside Claude Code's input box even when earlier output above the box
// holds [Image #1] and scrolls away while Claude reads the file.
func TestTypeLetterWaitsForSingleImageInBox(t *testing.T) {
	d, f, _ := remoteDaemon(t)
	p := f.pane(0) // Claude Code
	rule := strings.Repeat("─", 40)
	p.mu.Lock()
	p.screen = []string{"  [Image #1] earlier prompt", rule, "❯ ", rule}
	p.mu.Unlock()
	old := imageWait.set(2 * time.Second)
	defer imageWait.set(old)
	early := make(chan bool, 1)
	go func() {
		for !strings.Contains(p.got(), "shot.png") {
			time.Sleep(time.Millisecond)
		}
		// A transient redraw hiding a box border while earlier [Image #1] is still
		// above the box must not count as the new image attaching.
		p.mu.Lock()
		p.screen = []string{"  [Image #1] earlier prompt", "❯ "}
		p.mu.Unlock()
		time.Sleep(40 * time.Millisecond)
		// Earlier [Image #1] then scrolls off the top while Claude still reads the file.
		p.mu.Lock()
		p.screen = []string{"  working...", rule, "❯ ", rule}
		p.mu.Unlock()
		time.Sleep(40 * time.Millisecond)
		p.mu.Lock()
		early <- strings.Contains(string(p.input), "why is this cut?")
		p.screen = []string{"  working...", rule, "❯ [Image #1] ", rule}
		p.mu.Unlock()
	}()
	if err := d.typeLetter("a", p, []string{"/tmp/shot.png"}, "why is this cut?", nil); err != nil {
		t.Fatal(err)
	}
	if <-early {
		t.Fatal("text went in before [Image #1] showed in Claude's input box")
	}
	waitUntil(t, "text typed", func() bool { return strings.Contains(p.got(), "why is this cut?") })
	if got := p.got(); strings.Index(got, "shot.png") > strings.Index(got, "why is this cut?") {
		t.Fatalf("typed %q: want shot.png before text", got)
	}
}

// TestPressEnterAgain: Claude Code drops a Return that comes while it
// still loads, as on a --resume after a reboot, and the line stays in its
// box. Within resumeLoad of the resume, pressEnter presses Enter again
// while the box holds it, a few times at most, and only once when the
// first one took.
func TestPressEnterAgain(t *testing.T) {
	defer enterLook.set(enterLook.set(200 * time.Millisecond))
	defer replyDelay.set(replyDelay.set(time.Millisecond))
	box := []string{"────────", "❯ pitwall restarted and resumed this session.", "────────"}
	empty := []string{"────────", "❯ ", "────────"}
	for _, c := range []struct {
		name   string
		clears bool
		want   int
	}{{"dropped", false, 1 + enterTries}, {"taken", true, 1}} {
		t.Run(c.name, func(t *testing.T) {
			d, f, _ := remoteDaemon(t)
			d.mu.Lock()
			d.st.Panes[slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == "a" })].Provider = model.ProviderClaude
			if d.resumed == nil {
				d.resumed = map[string]time.Time{}
			}
			d.resumed["a"] = time.Now()
			d.mu.Unlock()
			p := f.pane(0)
			p.mu.Lock()
			p.screen = box
			if c.clears {
				p.wrote = func() { p.screen = empty }
			}
			p.mu.Unlock()
			if err := d.pressEnter("a", p, "pitwall restarted"); err != nil {
				t.Fatal(err)
			}
			gotAfter(t, p, 0, c.want)
			time.Sleep(50 * time.Millisecond) // a write still on its way would show now
			if got := strings.Count(p.got(), "\r"); got != c.want {
				t.Errorf("%d Enters, want %d", got, c.want)
			}
		})
	}
}

// A line that ends in a $skill opens Codex's skill menu, which an Enter
// would pick from; one mid-line, $ alone or none does not.
func TestCodexSkillEnd(t *testing.T) {
	for text, want := range map[string]bool{
		"use $release":         true,
		"$release":             true,
		"use $release now":     false,
		"costs $":              false,
		"plain":                false,
		"":                     false,
		"two lines\nend $ship": true,
	} {
		if got := codexSkillEnd(text); got != want {
			t.Errorf("codexSkillEnd(%q) = %v, want %v", text, got, want)
		}
	}
}

// Allow is refused on a menu it does not answer, and an answer whose key
// leaves the prompt as it was reports that instead of success.
func TestAnswerChecksTheMenu(t *testing.T) {
	d, f, _ := remoteDaemon(t)
	at := func(pane string) int64 {
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.st.Activities[d.activityIndex(pane)].UpdatedAt.UnixNano()
	}
	ctx := context.Background()
	setScreen(f.pane(1), []string{"  Folder access", "› 1. Open restricted", "  2. Back to Agent Command Center", "  enter continue · esc back"})
	for _, tab := range d.phoneTabs() {
		if tab.Pane == "b" && tab.Answer {
			t.Fatal("the phone offers Allow on Codex's folder access")
		}
	}
	for _, allow := range []bool{true, false} {
		if err := d.handle(ctx, proto.Answer{Pane: "b", At: at("b"), Allow: allow}); err == nil || f.pane(1).got() != "" {
			t.Fatalf("answered Codex's folder access (allow %v): %v %q", allow, err, f.pane(1).got())
		}
	}
	answerWait.set(100 * time.Millisecond)
	t.Cleanup(func() { answerWait.set(0) })
	if err := d.handle(ctx, proto.Answer{Pane: "a", At: at("a"), Allow: true}); err == nil || !strings.Contains(err.Error(), "did not change") {
		t.Fatalf("a key the prompt ignored: %v", err)
	}
	f.pane(0).mu.Lock()
	f.pane(0).wrote = func() { f.pane(0).screen = []string{"working"} }
	f.pane(0).mu.Unlock()
	if err := d.handle(ctx, proto.Answer{Pane: "a", At: at("a"), Allow: true}); err != nil {
		t.Fatalf("a key the prompt took: %v", err)
	}
}

// TestPhonePressAlwaysAllow verifies the phone's POST /api/press reuses
// pressOffer for Claude, Codex and Antigravity always-allow prompts, exposes
// the button on phoneTabs, and refuses when the prompt no longer offers it.
func TestPhonePressAlwaysAllow(t *testing.T) {
	d, f, do := remoteDaemon(t)
	d.mu.Lock()
	d.st.Panes[2].Provider = model.ProviderAntigravity
	d.st.Activities[d.activityIndex("c")].Provider = model.ProviderAntigravity
	d.mu.Unlock()

	// Claude with curly-quote "don’t ask again", Codex with "(a)", agy with conversation always.
	claudeAt := setForm(t, d, f, 0, "a", model.Activity{Provider: model.ProviderClaude, State: model.StatePendingApproval, Detail: "Bash"},
		" Do you want to proceed?", " ❯ 1. Yes", "   2. Yes, and don’t ask again for: python3 *", "   3. No", " Esc to cancel · Tab to amend")
	codexAt := setForm(t, d, f, 1, "b", model.Activity{Provider: model.ProviderCodex, State: model.StatePendingApproval, Detail: "Bash"},
		"Would you like to run the following command?", "› 1. Yes, proceed (y)", "  2. Yes, and don't ask again for this command (a)", "  3. No, and tell Codex what to do differently (esc)", "Press enter to confirm or esc to cancel")
	agyAt := setForm(t, d, f, 2, "c", model.Activity{Provider: model.ProviderAntigravity, State: model.StatePendingApproval, Detail: "Approve Bash"},
		"Requesting permission for:", "   rm -rf ./junk", "Run this command?", "> 1. Yes, run command",
		"  2. Yes, and always allow in this conversation for commands that start with 'rm -rf ./junk'",
		"  3. No, cancel")
	d.checkForms()

	tabs := d.phoneTabs()
	if len(tabs) != 1 || !tabs[0].Answer || !slices.Equal(tabs[0].Buttons, []string{agent.AllowAlways}) {
		t.Fatalf("phoneTabs = %+v, want Answer=true and Buttons=[Allow always]", tabs)
	}

	for _, tc := range []struct {
		name string
		pane string
		idx  int
		at   int64
		want string
	}{
		{"claude", "a", 0, claudeAt, "2"},
		{"codex", "b", 1, codexAt, "a"},
		{"agy", "c", 2, agyAt, "2"},
	} {
		code, body := do("POST", "/api/press", fmt.Sprintf(`{"pane":%q,"at":"%d","label":%q}`, tc.pane, tc.at, agent.AllowAlways))
		if code != 200 {
			t.Fatalf("%s POST /api/press: %d %s", tc.name, code, body)
		}
		if got := gotAfter(t, f.pane(tc.idx), 0, 1); got != tc.want {
			t.Fatalf("%s always sent %q, want %q", tc.name, got, tc.want)
		}
	}

	// A prompt with no always option refuses POST /api/press Allow always.
	noAlwaysAt := setForm(t, d, f, 0, "a", model.Activity{Provider: model.ProviderClaude, State: model.StatePendingApproval, Detail: "Bash"},
		" Do you want to proceed?", " ❯ 1. Yes", "   2. No", " Esc to cancel")
	code, _ := do("POST", "/api/press", fmt.Sprintf(`{"pane":"a","at":"%d","label":%q}`, noAlwaysAt, agent.AllowAlways))
	if code != http.StatusConflict || f.pane(0).got() != "" {
		t.Fatalf("no-always press: status %d, sent %q, want 409 and nothing sent", code, f.pane(0).got())
	}
}

// TestPhoneSeatAnswers answers a council seat's prompts through the phone
// page with no desktop window: a seat is a pane of the tab that is not the
// tab's own, so the tab's Allow and question do not reach it. Its approval
// is marked answerable once the daemon reads its prompt, and its agy
// folder-trust question takes the Trust and Don't trust its screen offers.
func TestPhoneSeatAnswers(t *testing.T) {
	d, f, do := remoteDaemon(t)
	d.mu.Lock()
	d.st.Workspaces[0].Council = &model.Council{Seats: []model.CouncilSeat{{Pane: "b"}, {Pane: "c"}}}
	d.changed()
	d.mu.Unlock()
	at := setForm(t, d, f, 1, "b", model.Activity{State: model.StatePendingApproval, Detail: "x"},
		"Would you like to run the following command?", "› 1. Yes, proceed (y)", "  2. Yes, and don't ask again for this command (a)", "  3. No, and tell Codex what to do differently (esc)", "Press enter to confirm or esc to cancel")
	seatItem := func(pane string) model.InboxItem {
		t.Helper()
		tabs := d.phoneTabs()
		if len(tabs) != 1 || tabs[0].Pane != "a" {
			t.Fatalf("tabs %+v", tabs)
		}
		for _, it := range tabs[0].Inbox {
			if it.PaneID == pane {
				return it
			}
		}
		t.Fatalf("no inbox item for %s in %+v", pane, tabs[0].Inbox)
		return model.InboxItem{}
	}
	if it := seatItem("b"); it.Kind != model.InboxApproval || !it.Answer || it.At != at {
		t.Fatalf("seat approval %+v", it)
	}
	if it := seatItem("c"); it.Answer {
		t.Fatalf("pi's approval, which pitwall cannot answer, is marked answerable: %+v", it)
	}
	if code, body := do("POST", "/api/answer", fmt.Sprintf(`{"pane":"b","at":"%d","allow":true}`, at)); code != 200 {
		t.Fatalf("allow on the seat: %d %s", code, body)
	}
	if got := gotAfter(t, f.pane(1), 0, 1); got != "y" {
		t.Fatalf("allow sent %q", got)
	}

	// The seat is agy, on its folder-trust question.
	trust := strings.Split(loadAgentScreen(t, "popups/agy-trust-folder-1-6-1.txt"), "\n")
	at = setForm(t, d, f, 1, "b", model.Activity{State: model.StateAwaitingInput}, trust...)
	d.mu.Lock()
	d.st.Activities[d.activityIndex("b")].Provider = model.ProviderAntigravity
	d.mu.Unlock()
	d.checkForms()
	d.mu.Lock()
	d.changed()
	d.mu.Unlock()
	if it := seatItem("b"); it.Kind != model.InboxQuestion || !slices.Equal(it.Answers, []string{agent.Trust, agent.DontTrust}) || it.At != at {
		t.Fatalf("seat trust %+v", it)
	}
	if code, body := do("POST", "/api/press", fmt.Sprintf(`{"pane":"b","at":"%d","label":%q}`, at, agent.Trust)); code != 200 {
		t.Fatalf("trust on the seat: %d %s", code, body)
	}
	if got := gotAfter(t, f.pane(1), 0, 1); got != "\r" {
		t.Fatalf("trust sent %q", got)
	}
}
