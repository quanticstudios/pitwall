# pitwall

A native (Gio, pixel-drawn) terminal multiplexer for running coding agents. A
daemon owns PTYs and state; the GUI client draws an aide-style sidebar with
agent status next to split terminal panes. Sessions survive the window closing
(daemon) and a reboot (store + agent resume).

## Layout

| Package                | Owns                                                           |
| ---------------------- | -------------------------------------------------------------- |
| `internal/model`       | Shared types and aide's activity priority/tier logic           |
| `internal/layout`      | Split tree types and ops                                       |
| `internal/vt`          | `Emulator` contract and the emulator behind `New`              |
| `internal/pane`        | One process in a PTY, feeding a `vt.Emulator`                  |
| `internal/proto`       | Wire messages, gob framing, socket path                        |
| `internal/daemon`      | State owner, socket server, wiring of pane/agent/gitstat/store |
| `internal/agent`       | Claude/Codex hook payload to `model.Activity`                  |
| `internal/codemode`    | MCP proxy and JavaScript interpreter for `pitwall codemode`     |
| `internal/session`     | Chats' events, deltas, snapshots (`Reduce`, `Apply`), `Driver` |
| `internal/guard`       | The deny list a guarded tab's hooks check commands against     |
| `internal/control`     | ls --json rows, tab and pane addresses, the wait evaluator     |
| `internal/parliament`  | A parliament's run: roles, packets, evidence, docket, ruling   |
| `internal/race`        | `pitwall race`: the check runner, the winner rule, its records |
| `internal/progstatus`  | OSC 7501 (Program Status Protocol) parser and record store     |
| `internal/gitstat`     | Worktrees and branch stats via `git`                           |
| `internal/store`       | Persist state, snapshots, resume commands                      |
| `internal/filelock`    | An exclusive file lock between processes, on each OS           |
| `internal/logind`      | Hold a Linux shutdown or sleep until the daemon saves          |
| `internal/repoicon`    | Find a repo's root and its favicon or logo files               |
| `internal/logs`        | Log files, a non-blocking log writer, a rate limiter, `Redact` |
| `internal/update`      | Find a newer GitHub release, install it over the binary        |
| `internal/remote`      | The phone page: pairing, device tokens, its HTTP server        |
| `internal/workfs`      | A trusted repo top's files for /ws and the phone: rules, list, read, search, write |
| `internal/textfile`    | Read a text file: regular files only, never blocking, capped   |
| `internal/qr`          | QR codes for pairing                                           |
| `internal/web`         | The web protocol: listener, handshake, subscriptions           |
| `internal/input`       | Gio events to PTY bytes                                        |
| `internal/ui/theme`    | Colors, derived tokens, type and spacing scales, from aide     |
| `internal/ui/anim`     | Eased values, the durations, reduce_motion                     |
| `internal/ui/kit`      | The button, popover placement and elevation                    |
| `internal/ui/sidebar`  | The sidebar, and the board's drawing                           |
| `internal/ui/board`    | The board's columns, scopes, held cards, from the state        |
| `internal/ui/term`     | Grid renderer and pane input                                   |
| `internal/ui/chatin`   | The chat composer, image tokens, model names, the phone shares |
| `internal/ui/mdview`   | The markdown reader and file viewer: parse, flowcharts, images, source |
| `internal/ui/syntax`   | Code tokens for highlighting: a lexer per common language      |
| `internal/ui/app`      | Window, splits, Alt navigation, switcher                       |
| `cmd/pitwall`          | Entry point (orchestrator only)                                |

Exported signatures in each package are the contract other packages build
against. Implement them as written; if one is wrong, say so in your report
instead of changing it.

## References

- aide (look and behavior to match): `../aide` (a sibling checkout), especially
  `src/renderer/src/components/SidebarTree.tsx`, `src/shared/workspace-activity.ts`,
  `src/main/git-service.ts`, the CSS tokens under `src/renderer/src`.
- tuios (MIT, Go, read-only, git-excluded): `.ref/tuios`.
  Copy whatever code we need from it. Put `// Adapted from tuios (MIT): <path>`
  above copied code. Take the part, not the framework around it.

## Rules

- Read `CONTRIBUTING.md` before preparing a contribution. Send every change to
  `main` through a pull request; GitHub blocks direct pushes for everyone.
- Go 1.27.4 via `mise.toml`. `gofmt`, `go vet ./...` and `go test ./...` pass
  before every commit. Run the affected package tests while editing.
- A change users will notice adds `changes/<ticket or slug>.md`, such as
  `changes/ENG-4028.md`, with `- ` lines. Don't edit `CHANGELOG.md`; the
  release joins the files into it.
- Run `sh scripts/preflight.sh` before every push. It runs CI's cheap checks in
  seconds. Open the pull request as soon as it passes, so Windows CI runs
  while the local review does.
- Stdlib first. A new dependency needs a reason in the commit message.
- One runnable test per non-trivial piece of logic. No test frameworks.
- For an isolated daemon, point `HOME`, `XDG_STATE_HOME`, `XDG_CONFIG_HOME`,
  `XDG_DATA_HOME`, `XDG_CACHE_HOME` and `XDG_RUNTIME_DIR` at a private temporary
  folder. Unset `PITWALL_SOCKET`, `PITWALL_PANE` and `PITWALL_ATTACH`.
  Check that `pitwall/daemon.log` appears there. Stop the test daemon afterward.
- GUI windows only through `agent-ws` (skill `agent-desktop`): never launch a
  window on the user's desktop. `agent-ws down <name>` when done.
- Never list processes with arguments (`ps aux`, `ps -ef`, `pgrep -a`,
  `/proc/*/cmdline`) and never run bare `env`/`printenv`: the shell carries
  secrets. `pgrep -c -f <pattern>` is fine.
- Never touch `~/.claude/settings.json` or `~/.codex/config.toml`.
