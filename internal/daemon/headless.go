package daemon

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
)

// HeadlessAsk is one question for an agent that gets no shell. Claude Code
// gets no tools at all; for Codex see codexNoShell.
type HeadlessAsk struct {
	Provider      model.Provider
	Program       string // the agent's executable, "" for the provider's own
	Preset        bool   // Model and Effort apply; without it the agent's cheapest model answers
	Model, Effort string // "" is the agent's default
	Env           []string
	Prompt        string
	Wait          time.Duration
}

// codexNoShell turns off codex exec's shell, web search, app, plugin,
// browser, computer and image generation tools and the user's config with
// its MCP servers, on top of the read-only sandbox. Codex keeps a few tools,
// such as apply_patch and view_image; in our test it could neither read nor
// write a file with them.
var codexNoShell = []string{"--ignore-user-config", "--ignore-rules", "--disable", "shell_tool", "--disable", "unified_exec",
	"--disable", "apps", "--disable", "plugins", "--disable", "multi_agent", "--disable", "browser_use", "--disable", "computer_use",
	"--disable", "image_generation", "-c", `web_search="disabled"`}

// AskHeadless answers a with the same one-off run as a suggested prompt or
// an away summary, in an empty folder of its own. An agent that cannot run
// without a shell is an error.
func AskHeadless(ctx context.Context, a HeadlessAsk) (string, error) {
	if a.Provider != model.ProviderClaude && a.Provider != model.ProviderCodex {
		return "", fmt.Errorf("pitwall cannot run %s without a shell; name a Claude Code or Codex preset with --preset", cmp.Or(string(a.Provider), "this agent"))
	}
	dir, err := os.MkdirTemp("", "pitwall-ask")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	run := suggestRun{daemon: &Daemon{providerPath: readProviderSearchPath()}, prov: a.Provider, dir: dir, env: a.Env,
		busy: func() bool { return false }, wait: a.Wait}
	return runSuggest(ctx, run, a.command(run))
}

// command is run's command line with a's model and without a shell.
func (a HeadlessAsk) command(run suggestRun) suggestCmd {
	cmd := run.command(a.Prompt)
	cmd.name = cmp.Or(a.Program, cmd.name)
	if a.Provider == model.ProviderClaude { // already runs with no tools
		if a.Preset {
			cmd.args = config.WithModel("claude", cmd.args, cmp.Or(a.Model, "default"))
			if a.Effort != "" {
				cmd.args = append(cmd.args, "--effort", a.Effort)
			}
		}
		return cmd
	}
	flags := cmd.args[1 : len(cmd.args)-1] // between exec and the - that reads stdin
	if a.Preset {
		flags = config.WithModel("codex", flags, cmp.Or(a.Model, "default"))
		if a.Effort != "" {
			flags = append(flags, "-c", `model_reasoning_effort="`+a.Effort+`"`)
		}
	}
	cmd.args = append(append(append([]string{"exec"}, flags...), codexNoShell...), "-")
	return cmd
}
