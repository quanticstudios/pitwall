//go:build !android

package mobile

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gioui.org/gpu/headless"
	"gioui.org/io/input"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/phone"
	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

func renderChatShot(t *testing.T, th *theme.Theme, c *chatView, env chatEnv, path string) {
	t.Helper()
	const scale = 2
	size := image.Pt(360*scale, 780*scale)
	win, err := headless.NewWindow(size.X, size.Y)
	if err != nil {
		t.Skip(err)
	}
	defer win.Release()
	var r input.Router
	var ops op.Ops
	for i := range 3 {
		ops.Reset()
		gtx := layout.Context{
			Ops:         &ops,
			Source:      r.Source(),
			Now:         env.Now.Add(time.Duration(i) * time.Second), // an open sheet has arrived
			Metric:      unit.Metric{PxPerDp: scale, PxPerSp: scale},
			Constraints: layout.Exact(size),
		}
		c.layout(gtx, th, env)
		r.Frame(&ops)
	}
	if err := win.Frame(&ops); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rectangle{Max: size})
	if err := win.Screenshot(img); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}

func chatShotBase() (*chatView, chatEnv) {
	now := time.Date(2026, 12, 16, 9, 43, 0, 0, time.UTC)
	c := newChat("p1")
	c.reset(phone.Entries{
		Model: "claude-opus-5-5",
		Entries: []flow.Entry{
			{Seq: 1, Kind: flow.EntryTool, Tool: "Bash", Arg: "go test -race ./cart", Done: true, Failed: true, Out: "WARNING: DATA RACE\nFAIL"},
			{Seq: 2, Kind: flow.EntryTool, Tool: "Read", Arg: "cart.go", Done: true, Out: "package cart"},
			{Seq: 3, Kind: flow.EntryAssistant, Text: "Found it. `Add` appends to `c.items` while `Total` ranges over it, and neither takes a lock. The fix:\n\n1. Give `Cart` a `sync.Mutex`.\n2. Hold it in `Add`, `Remove` and `Total`."},
			{Seq: 4, Kind: flow.EntryUser, Text: "Run it 50 times before you push"},
			{Seq: 5, Kind: flow.EntryTool, Tool: "Bash", Arg: "go test -race -count=50 ./..."},
		},
	})
	c.work(1).open = true
	c.work(5).open = true
	env := chatEnv{
		Open:      true,
		Online:    true,
		Attach:    true,
		CanClose:  true,
		CanScreen: true,
		CanKey:    true,
		CanStop:   true,
		Host:      "box",
		Hosts:     []sidebar.HostInfo{{Up: true}, {Name: "box", Up: true}},
		Models:    remote.Models,
		Efforts:   remote.Efforts,
		Now:       now,
		Tab: remote.Tab{
			Item: remote.Item{
				Pane:    "p1",
				At:      1,
				Tab:     "Fix the checkout race",
				Session: "demo",
				Agent:   "claude",
				State:   "working",
				Label:   "Working",
			},
			ID:      "ws1",
			Branch:  "fix/checkout-race",
			Send:    true,
			Picker:  true,
			Effort:  "high",
			Mode:    "default",
			Modes:   remote.ModesOf("claude", "default"),
			Spinner: "Running go test -race -count=50 ./...",
		},
	}
	return &c, env
}

// TestChatShots renders the phone chat screens at 360x780 dp dark to
// PITWALL_SHOTS for visual review against the mobile layout proposal.
func TestChatShots(t *testing.T) {
	dir := os.Getenv("PITWALL_SHOTS")
	if dir == "" {
		t.Skip("set PITWALL_SHOTS to render the phone chat PNGs")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	th := theme.Dark()

	// 1. Chat working (matches proposal Chat frame).
	c, env := chatShotBase()
	renderChatShot(t, th, c, env, filepath.Join(dir, "chat-working.png"))

	// 2. Chat done (green check in the header, idle composer).
	c, env = chatShotBase()
	env.Tab.State, env.Tab.Label, env.Tab.Spinner = "completed", "Done", ""
	c.data.Entries[4].Done = true
	renderChatShot(t, th, c, env, filepath.Join(dir, "chat-done.png"))

	// 3. Question card (AskUserQuestion / chat input request, matches proposal Question frame).
	c, env = chatShotBase()
	c.reset(phone.Entries{
		Model: "claude-opus-5-5",
		Entries: []flow.Entry{
			{Seq: 1, Kind: flow.EntryTool, Tool: "Read", Arg: "review/1.4.md", Done: true},
			{Seq: 2, Kind: flow.EntryAssistant, Text: "Two findings need a call before I post the review."},
		},
	})
	c.work(1).open = true
	env.Tab.Tab = "Review the PR"
	env.Tab.State, env.Tab.Label, env.Tab.Spinner = "awaiting-input", "Input", ""
	env.Tab.Requests = []remote.Request{{
		ID:   "req-1",
		Kind: "input",
		Questions: []session.Question{{
			ID:     "sev",
			Header: "Severity",
			Prompt: "How should the retry loop finding be filed?",
			Options: []session.PromptOption{
				{ID: "blocking", Label: "Blocking (Recommended)", Description: "The PR waits for a fix"},
				{ID: "comment", Label: "Comment only", Description: "Merge goes ahead"},
				{ID: "ticket", Label: "Follow-up ticket", Description: "Filed after merge"},
			},
		}},
	}}
	renderChatShot(t, th, c, env, filepath.Join(dir, "chat-question.png"))

	// 4. Terminal question card (Codex/Claude TUI question).
	c, env = chatShotBase()
	c.reset(phone.Entries{
		Model: "gpt-6.1-sol",
		Entries: []flow.Entry{
			{Seq: 1, Kind: flow.EntryAssistant, Text: "Two ways to handle the retry loop."},
		},
	})
	env.Tab.Tab = "Review the PR"
	env.Tab.Agent = "codex"
	env.Tab.State, env.Tab.Label, env.Tab.Spinner = "awaiting-input", "Input", ""
	env.Tab.Question = &agent.Question{
		ID:     "tq-1",
		Prompt: "How should the retry loop finding be filed?",
		Other:  true,
		Options: []agent.QuestionOption{
			{Label: "Blocking (Recommended)", Description: "The PR waits for a fix", Selected: true},
			{Label: "Comment only", Description: "Merge goes ahead"},
			{Label: "Follow-up ticket", Description: "Filed after merge"},
		},
	}
	renderChatShot(t, th, c, env, filepath.Join(dir, "chat-terminal-question.png"))

	// 5. Approval card (kept working).
	c, env = chatShotBase()
	env.Tab.State, env.Tab.Label, env.Tab.Spinner = "pending-approval", "Approval", ""
	env.Tab.Answer = true
	env.Tab.Detail = "go test -race -count=50 ./..."
	renderChatShot(t, th, c, env, filepath.Join(dir, "chat-approval.png"))

	// 6. Model & effort picker sheet open.
	c, env = chatShotBase()
	env.Tab.State, env.Tab.Label, env.Tab.Spinner = "completed", "Done", ""
	c.cmp.menu = "model"
	renderChatShot(t, th, c, env, filepath.Join(dir, "chat-model-sheet.png"))

	// 7. Reply quoted into the floating composer box.
	c, env = chatShotBase()
	env.Tab.State, env.Tab.Label, env.Tab.Spinner = "completed", "Done", ""
	c.data.Entries[4].Done = true
	c.addQuote(C{}, 3, "Found it. Add appends to c.items while Total ranges over it, and neither takes a lock.")
	c.cmp.ed.Insert("Should we also lock Len?")
	renderChatShot(t, th, c, env, filepath.Join(dir, "chat-quoted.png"))
}
