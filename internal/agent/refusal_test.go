package agent

import (
	"bytes"
	"fmt"
	"os"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
)

// TestRefusals: each agent's session file gives the calls a hook refused,
// and not a call the user declined, a rule denied, or one that failed.
func TestRefusals(t *testing.T) {
	at := func(s int) time.Time { return time.Date(2026, 12, 20, 10, 0, s, 0, time.UTC) }
	const skill = "Blocked: the github:following-github-best-practices skill has not been invoked this session.\nInvoke it, then retry."
	for _, tc := range []struct {
		provider model.Provider
		file     string
		want     []Refusal
	}{
		{model.ProviderClaude, "claude", []Refusal{
			{ID: "toolu_01", At: at(1), Hook: "skill-gate", Tool: "Bash", Command: "git commit -m 'one'", Reason: skill, Cwd: "/home/u/repo"},
			{ID: "toolu_02", At: at(3), Tool: "mcp__tracker__save_issue", Reason: "tracker-guard: this save_issue has no parent.", Cwd: "/home/u/repo"},
			{ID: "toolu_03", At: at(5), Tool: "Edit", Command: "/home/u/repo/a.go", Reason: "comment-guard: load the comments skill first", Cwd: "/home/u/repo"},
		}},
		{model.ProviderCodex, "codex", []Refusal{
			{ID: "call_1", At: at(2), Tool: "Bash", Command: "env", Reason: "Blocked by secret-guard: this command dumps the environment.\nTest one variable instead"},
			{ID: "call_2", At: at(4), Tool: "apply_patch", Command: "*** Begin Patch\n*** End Patch", Reason: "naming contract not delivered yet"},
			{ID: "call_3", At: at(6), Tool: "mcp__tracker__save_issue", Command: "text(await tools.save_issue({}))\n", Reason: "tracker-guard: no parent"},
		}},
		{model.ProviderGemini, "gemini", []Refusal{
			{ID: "run_shell_command-1", At: at(2), Tool: "run_shell_command", Command: "git push", Reason: "pushes are for the human"},
		}},
	} {
		b, err := os.ReadFile("testdata/refusals/" + tc.file + ".jsonl")
		if err != nil {
			t.Fatal(err)
		}
		var r Refusals
		var got []Refusal
		for line := range bytes.Lines(b) {
			got = append(got, r.Line(tc.provider, line)...)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s:\n got %+v\nwant %+v", tc.provider, got, tc.want)
		}
	}
	// A refusal whose call was not read still has the tool, from its text.
	var r Refusals
	got := r.Line(model.ProviderClaude, []byte(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t","is_error":true,"content":"PreToolUse:Bash hook error: [python3 /h/gate.py 2>/dev/null]: no"}]}}`))
	if len(got) != 1 || got[0] != (Refusal{ID: "t", Hook: "gate.py", Tool: "Bash", Reason: "no"}) {
		t.Errorf("lone refusal %+v", got)
	}
}

func TestSubagentTranscript(t *testing.T) {
	// Only a path that is absolute on this OS counts, which on Windows has a drive.
	main, sub := "/home/u/.claude/projects/p/s1.jsonl", "/home/u/.claude/projects/p/s1/subagents/agent-a1b2.jsonl"
	if runtime.GOOS == "windows" {
		main, sub = `C:\Users\u\.claude\projects\p\s1.jsonl`, `C:\Users\u\.claude\projects\p\s1\subagents\agent-a1b2.jsonl`
	}
	path := fmt.Sprintf(`"transcript_path":%q`, main)
	for in, want := range map[string]string{
		`{"hook_event_name":"PreToolUse","agent_id":"a1b2",` + path + `}`:           sub,
		`{"hook_event_name":"PreToolUse",` + path + `}`:                             "",
		`{"hook_event_name":"PreToolUse","agent_id":"../../x",` + path + `}`:        "",
		`{"hook_event_name":"PreToolUse","agent_id":"..\\..\\x",` + path + `}`:      "",
		`{"hook_event_name":"PreToolUse","agent_id":"a1b2","transcript_path":null}`: "",
	} {
		if got := SubagentTranscript([]byte(in)); got != want {
			t.Errorf("SubagentTranscript(%s) = %q, want %q", in, got, want)
		}
	}
}

func TestHookName(t *testing.T) {
	for in, want := range map[string]string{
		"python3 /h/gate.py":                                    "gate.py",
		"python3 /h/gate.py --config /etc/rules.json":           "gate.py",
		"python3 /h/gate.py 2> /tmp/log":                        "gate.py",
		"/h/gate.sh 2>&1 | tee /tmp/log":                        "gate.sh",
		"skill-gate --config /etc/rules.json":                   "skill-gate",
		"cd /repo && ./gate.sh":                                 "gate.sh",
		`"$CLAUDE_PROJECT_DIR"/.claude/hooks/gate.sh`:           "gate.sh",
		`"/Users/u/Application Support/x/gate.sh" -v`:           "gate.sh",
		`bash -c 'cd /r && /h/gate.sh'`:                         "gate.sh",
		"MODE=strict /usr/bin/env node --import tsx /h/gate.ts": "gate.ts",
		"uv run --python 3.12 gate.py":                          "gate.py",
		`C:\h\gate.exe`:                                         "gate.exe",
		"PreToolUse hook 2":                                     "",
		`[ -x "${D:-${HOME}/.c}/h/gate.sh" ] || exit 0; exec "${D:-${HOME}/.c}/h/gate.sh"`: "gate.sh",
		"python3": "python3",
	} {
		if got := hookName(in); got != want {
			t.Errorf("hookName(%q) = %q, want %q", in, got, want)
		}
	}
}
