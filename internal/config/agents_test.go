package config

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestStartupPerAgentDelay(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  time.Duration
		bad   bool
	}{
		{"", 100 * time.Millisecond, false},
		{"0", 0, false},
		{"250", 250 * time.Millisecond, false},
		{"60000", time.Minute, false},
		{"-1", 100 * time.Millisecond, true},
		{"60001", 100 * time.Millisecond, true},
		{"0.5", 100 * time.Millisecond, true},
		{"nan", 100 * time.Millisecond, true},
		{`"100"`, 100 * time.Millisecond, true},
	} {
		body := "[agents]\n"
		if tc.value != "" {
			body += "startup_per_agent_delay_ms = " + tc.value + "\n"
		}
		s, problems := LoadFile(write(t, t.TempDir(), "config.toml", body))
		if s.StartupPerAgentDelay != tc.want || (len(problems) > 0) != tc.bad {
			t.Errorf("%q: gap %s, problems %v", tc.value, s.StartupPerAgentDelay, problems)
		}
	}
	if !strings.Contains(Default(), "# startup_per_agent_delay_ms = 100") || !strings.Contains(string(Schema()), `"startup_per_agent_delay_ms"`) {
		t.Fatal("startup delay missing from defaults or schema")
	}
}

func TestAgentPresets(t *testing.T) {
	p := write(t, t.TempDir(), "config.toml", `[agents]
guard_workers = true
guard_deny = ["npm publish *"]

[[agents.preset]]
name = "opus high"
agent = "claude"
args = ["--model", "opus", "--effort", "high"]
env = ["FOO=bar"]
guard = true

[[agents.preset]]
name = "opus high"
agent = "codex"

[[agents.preset]]
name = "no agent"

[[agents.preset]]
name = "bad env"
agent = "pi"
env = ["FOO"]
`)
	s, probs := LoadFile(p)
	if len(s.Presets) != 1 {
		t.Fatalf("presets = %+v", s.Presets)
	}
	got, ok := s.FindPreset("opus high")
	if !ok || got.Agent != "claude" || !slices.Equal(got.Args, []string{"--model", "opus", "--effort", "high"}) || !slices.Equal(got.Env, []string{"FOO=bar"}) || !got.Guard {
		t.Errorf("preset = %+v", got)
	}
	if _, ok := s.FindPreset("bad env"); ok {
		t.Error("a preset with a problem was kept")
	}
	if !s.GuardWorkers || !slices.Equal(s.GuardDeny, []string{"npm publish *"}) {
		t.Errorf("guard_workers %v, guard_deny %q", s.GuardWorkers, s.GuardDeny)
	}
	if !s.GuardSecrets {
		t.Error("guard_secrets is off by default")
	}
	if off, _ := LoadFile(write(t, t.TempDir(), "config.toml", "[agents]\nguard_secrets = false\n")); off.GuardSecrets {
		t.Error("guard_secrets = false left it on")
	}
	var msgs []string
	for _, pr := range probs {
		msgs = append(msgs, pr.Msg)
	}
	all := strings.Join(msgs, "\n")
	for _, want := range []string{`a second preset is named "opus high"`, `preset "no agent" needs an agent`, `preset "bad env": env takes`} {
		if !strings.Contains(all, want) {
			t.Errorf("problems %q lack %q", msgs, want)
		}
	}
}

func TestPresetArgs(t *testing.T) {
	for _, tc := range []struct {
		agent, model, effort string
		rest, args           []string
	}{
		{"claude", "opus", "high", []string{"--verbose"}, []string{"--model", "opus", "--effort", "high", "--verbose"}},
		{"codex", "gpt-x", "xhigh", nil, []string{"-m", "gpt-x", "-c", "model_reasoning_effort=xhigh"}},
		{"codex.exe", "gpt-x", "high", nil, []string{"-m", "gpt-x", "-c", "model_reasoning_effort=high"}},
		{"pi", "anthropic/claude-x", "high", nil, []string{"--model", "anthropic/claude-x:high"}},
		{"opencode", "openai/gpt-x", "low", []string{"--port", "4096"}, []string{"--model", "openai/gpt-x#low", "--port", "4096"}},
		{"opencode", "openai/gpt-x", "", nil, []string{"--model", "openai/gpt-x"}},
		{"opencode.exe", "openai/gpt-x", "low", nil, []string{"--model", "openai/gpt-x#low"}},
		{"claude", "", "max", nil, []string{"--effort", "max"}},
		{"gemini", "", "", []string{"-m", "x"}, []string{"-m", "x"}},
		{"gemini", "gemini-2.5-pro", "", []string{"--sandbox"}, []string{"--model", "gemini-2.5-pro", "--sandbox"}},
	} {
		args := PresetArgs(tc.agent, tc.model, tc.effort, tc.rest)
		if !slices.Equal(args, tc.args) {
			t.Errorf("%s args %q, want %q", tc.agent, args, tc.args)
		}
		m, e, rest := SplitArgs(tc.agent, args)
		if m != tc.model || e != tc.effort || !slices.Equal(rest, tc.rest) {
			t.Errorf("%s split %q: %q %q %q", tc.agent, args, m, e, rest)
		}
	}
	// Hand-written args: other spellings parse, and what does not stays in rest.
	for _, tc := range []struct {
		agent         string
		args          []string
		model, effort string
		rest          []string
	}{
		{"codex", []string{"--model", "gpt-x", "-c", `model_reasoning_effort="high"`, "-c", "x=1"}, "gpt-x", "high", []string{"-c", "x=1"}},
		{"/usr/bin/claude", []string{"--effort", "huge", "--model", "opus"}, "opus", "", []string{"--effort", "huge"}},
		{"pi", []string{"--model", "openai/gpt-x:turbo"}, "openai/gpt-x:turbo", "", nil},
		{"opencode", []string{"-m", "a/b#max"}, "a/b", "max", nil},
		{"codex.exe", []string{"-m=gpt-x", "-c", "model_reasoning_effort=high"}, "gpt-x", "high", nil},
		{"agy", []string{"--model=gemini-4-neon", "--effort=xhigh"}, "gemini-4-neon", "xhigh", nil},
		{"gemini", []string{"--model=gemini-2.5-pro", "--sandbox"}, "gemini-2.5-pro", "", []string{"--sandbox"}},
		{"claude", []string{"--", "--model", "part-of-the-prompt"}, "", "", []string{"--", "--model", "part-of-the-prompt"}},
	} {
		m, e, rest := SplitArgs(tc.agent, tc.args)
		if m != tc.model || e != tc.effort || !slices.Equal(rest, tc.rest) {
			t.Errorf("%s split %q: %q %q %q", tc.agent, tc.args, m, e, rest)
		}
	}
}

func TestSplitShell(t *testing.T) {
	for in, want := range map[string][]string{
		``:                         nil,
		`a  b`:                     {"a", "b"},
		`--x 'a b' "c \"d\"" e\ f`: {"--x", "a b", `c "d"`, "e f"},
		`'' "a\b"`:                 {"", `a\b`},
	} {
		got, err := SplitShell(in)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("SplitShell(%q) = %q, %v", in, got, err)
		}
		if back, _ := SplitShell(JoinShell(got)); !slices.Equal(back, got) {
			t.Errorf("JoinShell(%q) = %q reads back as %q", got, JoinShell(got), back)
		}
	}
	if _, err := SplitShell(`a "b`); err == nil {
		t.Error("an open quote splits")
	}
}

func TestACPAgents(t *testing.T) {
	p := write(t, t.TempDir(), "config.toml", `[[agents.acp]]
name = "grok"
command = "grok-agent"
args = ["--acp", "argument with spaces"]
env = ["API_TOKEN=synthetic"]
[[agents.acp]]
name = "grok"
command = "other"
[[agents.acp]]
name = "bad name"
command = "bad"
[[agents.acp]]
name = "no-command"
[[agents.acp]]
name = "bad-env"
command = "agent"
env = ["missing-equals"]
`)
	s, problems := LoadFile(p)
	if len(s.ACPAgents) != 1 || len(problems) != 4 {
		t.Fatalf("agents %+v; problems %+v", s.ACPAgents, problems)
	}
	a := s.ACPAgents[0]
	if a.Name != "grok" || a.Command != "grok-agent" || !slices.Equal(a.Args, []string{"--acp", "argument with spaces"}) || !slices.Equal(a.Env, []string{"API_TOKEN=synthetic"}) {
		t.Fatalf("agent: %+v", a)
	}
	for _, a := range []ACPAgent{{Name: "bad", Command: "a\x00b"}, {Name: "bad", Command: "a", Args: []string{"\x00"}}, {Name: "bad", Command: "a", Env: []string{"=value"}}, {Name: "bad", Command: "a", Env: []string{"X=\x00"}}} {
		got, issues := resolveACP([]ACPAgent{a})
		if len(got) != 0 || len(issues) != 1 {
			t.Fatalf("invalid ACP agent accepted: %+v", a)
		}
	}
	if !strings.Contains(string(Schema()), `"acp"`) || !strings.Contains(Default(), "[[agents.acp]]") {
		t.Fatal("ACP is absent from generated config documentation")
	}
}

func TestEffortsAndPromptArgsTakeExe(t *testing.T) {
	if Efforts("codex.exe") == nil || !slices.Equal(Efforts("codex.exe"), Efforts("codex")) {
		t.Fatalf("Efforts(codex.exe) = %v, want %v", Efforts("codex.exe"), Efforts("codex"))
	}
	if got := PromptArgs("agy.exe", "go"); !slices.Equal(got, []string{"-i", "go"}) {
		t.Fatalf("PromptArgs(agy.exe) = %v", got)
	}
}
