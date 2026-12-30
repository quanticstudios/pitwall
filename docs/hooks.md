# Hooks

Hooks are how Claude Code, Codex, pi, Oh My Pi, Gemini CLI, Antigravity CLI,
OpenCode and Cursor CLI tell pitwall exactly what they are doing. Amp and Aider have no hooks;
pitwall recognizes them and reads what it can from their screens (see
[Watching agents](usage.md#watching-agents)).

Agent authors can report state and a resume command through the same hook
path. See [Add pitwall support to your agent](agent-report.md).

| Agent       | What `pitwall hooks install` writes                                            | Installed when                                |
| ----------- | ------------------------------------------------------------------------------ | --------------------------------------------- |
| Claude      | hooks in `~/.claude/settings.json`, the skill                                  | always                                        |
| Codex       | hooks in `~/.codex/hooks.json`, the skill                                      | always                                        |
| Gemini CLI  | hooks in `~/.gemini/settings.json`                                             | `gemini` is on `PATH` or the dir exists       |
| Antigravity | a hook named `pitwall` in `~/.gemini/config/hooks.json`                        | `agy` is on `PATH` or the dir exists          |
| Cursor CLI  | hooks in `~/.cursor/hooks.json`                                                | `cursor-agent` is on `PATH` or the dir exists |
| pi          | an extension, `~/.pi/agent/extensions/pitwall.ts`                              | `pi` is on `PATH` or the dir exists           |
| Oh My Pi    | the same, `~/.omp/agent/extensions/pitwall.ts`                                 | `omp` is on `PATH` or the dir exists          |
| OpenCode    | a plugin, `~/.config/opencode/plugins/pitwall.js` and `plugins/pitwall/tui.js` | `opencode` is on `PATH` or the dir exists     |
| Amp, Aider  | nothing: they have no hooks                                                    |                                               |

Antigravity CLI (`agy`) runs pitwall's hook on SessionStart, PreInvocation,
PostToolUse and Stop. pitwall leaves PreToolUse alone: agy blocks a tool
call whose PreToolUse hook fails, so a moved or deleted pitwall binary
would stop every command. agy has no hook for a permission prompt or a
question; pitwall reads those from the status agy reports to the terminal
(OSC 7501). The install owns only the `pitwall` entry of `hooks.json`, and
leaves one you edited alone.

For the JSON configs (Gemini's is in `$GEMINI_CLI_HOME` when set):

- It keeps every existing setting and hook and never adds a duplicate.
- It backs each file up first as `<file>.pitwall-backup-<unix time>` and
  writes atomically. A symlinked config stays a symlink.
- Add `--dry-run` to print each change and the files it makes without
  writing.
- Gemini reads its settings with comments, which the merge cannot keep, so
  a `settings.json` that has them is skipped with a warning; add the block
  `pitwall hooks` prints by hand.

pi has no shell hooks, so for pi the same command writes a small extension,
`~/.pi/agent/extensions/pitwall.ts` (under `$PI_CODING_AGENT_DIR` when set).
Inside a pitwall pane it runs `pitwall hook pi` in the background, one at a
time, on each prompt, tool call, failed tool call, finished run and session
end. It sends a tool's name, and only for a failed call its command or file
path, exit code and the end of its error, for
[Agent errors](usage.md#agent-errors). pi waits for it only when a session
ends (exit, `/new`, `/resume`, `/reload`), and then at most a second; a hook
still running after 5 seconds is killed. A missing binary or a stopped
daemon never fails pi. pitwall skips pi when `pi` is not on your `PATH` and
its agent directory does not exist. It replaces the extension only when
nobody edited it; an edited one is left alone with a warning, and the other
agents' hooks are installed as usual.

Oh My Pi (`omp`), a fork of pi, loads the same extension from
`~/.omp/agent/extensions/pitwall.ts`, where it runs `pitwall hook omp`. omp
fires no `agent_settled`, so the extension takes a run's last `agent_end`,
the one omp sends without `willContinue`, as the finished run. omp also reads
`$PI_CODING_AGENT_DIR`; when it is set, omp and pi share that directory and
pi's extension, which knows omp by its process title and reports as omp.

OpenCode takes plugins rather than shell hooks, so for OpenCode the command
writes `~/.config/opencode/plugins/pitwall.js` (under `$XDG_CONFIG_HOME`
when set, or in `$OPENCODE_CONFIG_DIR/plugins` when that override is set),
when `opencode` is on your `PATH` or that directory exists. The
plugin works like pi's extension: inside a pitwall pane it runs `pitwall
hook opencode` in the background, one at a time, on each prompt, tool call,
permission prompt, question, and finished, failed or aborted run of the main
session, never a subagent's. It sends a tool's name, and only for a call
that failed or a shell command that exited non-zero its command or file
path, exit code and the end of its output, for Agent errors. It replaces or
removes only a file nobody edited.

The same file also goes to `~/.config/opencode/plugins/pitwall/tui.js`, for
OpenCode 2. OpenCode 2 runs `plugins/pitwall.js` in one background service
that every OpenCode window shares, where it cannot tell which pane a session
belongs to, so it does nothing there. It loads `pitwall/tui.js` into each
OpenCode window instead, and that copy reports the sessions its window shows
to its own pane. OpenCode 1 loads only `plugins/pitwall.js`; it needs
OpenCode 1.4 or later.

The skill teaches Claude Code and Codex to talk with another agent in a
pitwall pane: `pitwall send` for a conversation, `prompt --wait` for one
blocking question, and that a message under a `[pitwall: message from
...]` header comes from a peer, not from the user (see [Driving pitwall
from an agent](agent-skill.md)). It is one file, `skills/pitwall/SKILL.md`,
in `~/.claude` and in `~/.codex` (`$CODEX_HOME` when set; a `$CODEX_HOME`
that does not exist is skipped unless `codex` is on your `PATH`). As with
pi's extension, an edited copy is left alone with a warning, and
uninstall removes only an unedited one.

Cursor's `hooks.json` lists commands per event. pitwall adds its command
to the events that only report (`afterAgentThought`, `postToolUse`,
`afterShellExecution`, `afterFileEdit`, `stop`, `sessionEnd` and a few
more) and sets `"version": 1` when the file has none. It leaves out the
`before*` events: Cursor reads their hooks' output as a decision, and a
hook that printed nothing could block the action. Cursor's docs do not say
which events its CLI fires, as opposed to the editor; the editor reads the
same file, and the hooks do nothing there unless it runs inside a pitwall
pane.

Inside Codex, run `/hooks` once to trust the new hooks, and restart agent
sessions that were already running (`/reload` in pi). `pitwall hooks
uninstall` removes only the exact entries pitwall added, and pi's and
omp's extensions, OpenCode's plugin and the skill only when they are unedited. `pitwall hooks` prints the blocks and the
extension if you prefer to edit the files yourself.

The hooks do nothing outside a pitwall pane, so they are safe to keep
installed globally.

Another tool's hook for the same event stays: install adds pitwall's entry
beside it. `pitwall doctor` and Settings say when a file lacks pitwall's
SessionStart entry. Without it, a new session's chat stays empty until its
first prompt names the transcript. Codex 0.171 fires SessionStart only with
the first prompt anyway.

Codex 0.171 and later run every turn in one app-server per `CODEX_HOME`.
The first Codex TUI starts it, later ones connect to it, and it outlives
the TUI that started it. Its hooks all carry that first pane's
`PITWALL_PANE`, so pitwall places each one by its `session_id`, and a new
session by its folder: it goes to the one Codex pane running in that
folder. Two Codex panes in one folder can't be told apart that way, so a
new session started in either shows no state until it is the only one
there. Hooks from an agent the app-server runs, such as `codex exec` from a
tool shell, are dropped as nested.

The app-server's tool shells carry that first pane's `PITWALL_PANE` too. A
`pitwall` command run there looks up the pane that holds the session in
`CODEX_THREAD_ID` or `CODEX_SESSION_ID` and acts for that pane, so a worker
or council goes to the tab whose Codex started it. A script that reads
`$PITWALL_PANE` itself still sees the first pane.

## Plan limits

Claude Code reports its 5-hour and weekly plan limits only to its status
line, not to hooks or its transcript. `pitwall hooks install --statusline`,
or the "Also show Claude Code's plan limits" box in the install dialog (off
by default), sets the `statusLine` command in `~/.claude/settings.json` to
`pitwall statusline`. If you already have a status line command, pitwall
keeps it as an argument: `pitwall statusline '<your command>'`. Each time
Claude Code redraws the status line, pitwall saves the `rate_limits` from
its input to `claude-limits.json` in pitwall's state directory, then runs
your command on the same input and passes its output and exit code through
unchanged. Saving never fails the status line.

Inside a pitwall pane it also sends the daemon the session's model id and
name, effort, context window size and use, cost and transcript path from
that input, while your command runs, and gives up after 150 ms. The chat's
model chip and context meter and the phone tab use these in place of the
screen read and the window estimate. They stop counting when the report is
for another session, or the pane's agent has sent hooks for 15 minutes with
no new report, as when the statusline is no longer installed.
`pitwall hooks uninstall`
puts your command back, or removes the `statusLine` pitwall added. Codex
logs its limits in its session files, so it needs nothing.
