package daemon

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/quanticstudios/pitwall/internal/model"
)

// TestAskHeadless checks that no agent it starts gets a shell, write access
// or a session, and that a preset's model replaces the cheap one.
func TestAskHeadless(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake agents are shell scripts")
	}
	file := filepath.Join(t.TempDir(), "args")
	program := fakeAgent(t, "agent", `printf '%s\n' "$PWD" "$@" > `+file+`; cat`+"\n")
	ask := func(a HeadlessAsk) string {
		t.Helper()
		a.Program, a.Prompt, a.Env = program, "the question", []string{"CODEX_HOME=" + t.TempDir()}
		out, err := AskHeadless(context.Background(), a)
		if err != nil || out != "the question" {
			t.Fatalf("%s answered %q, %v", a.Provider, out, err)
		}
		b, _ := os.ReadFile(file)
		dir, args, _ := strings.Cut(string(b), "\n")
		if wd, _ := os.Getwd(); dir == wd || dir == "" {
			t.Errorf("%s ran in %q", a.Provider, dir)
		}
		if _, err := os.Stat(dir); err == nil {
			t.Errorf("%s left %s", a.Provider, dir)
		}
		return args
	}
	check := func(name, args string, want ...string) {
		t.Helper()
		for _, w := range want {
			if !strings.Contains("\n"+args, "\n"+w+"\n") {
				t.Errorf("%s: %q lacks %q", name, args, w)
			}
		}
	}
	check("claude", ask(HeadlessAsk{Provider: model.ProviderClaude}), "--model\nhaiku", "--tools\n", "--strict-mcp-config", "--no-session-persistence", `{"disableAllHooks":true}`)
	args := ask(HeadlessAsk{Provider: model.ProviderClaude, Preset: true, Model: "opus", Effort: "high"})
	check("claude preset", args, "--model\nopus", "--effort\nhigh", "--tools\n")
	if strings.Contains(args, "haiku") {
		t.Errorf("claude preset: %q", args)
	}
	args = ask(HeadlessAsk{Provider: model.ProviderCodex, Preset: true, Model: "sol", Effort: "high"})
	check("codex preset", args, "exec", "-m\nsol", `model_reasoning_effort="high"`, "--sandbox\nread-only", "--disable\nshell_tool", "--disable\nunified_exec", "--ignore-user-config", "--ephemeral")
	if !strings.HasPrefix(args, "exec\n") || !strings.HasSuffix(args, "\n-\n") {
		t.Errorf("codex preset: %q", args)
	}
	if _, err := AskHeadless(context.Background(), HeadlessAsk{Provider: model.ProviderAntigravity, Program: program}); err == nil || !strings.Contains(err.Error(), "without a shell") {
		t.Errorf("an agent with no way to go without a shell: %v", err)
	}
}
