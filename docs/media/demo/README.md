# Demo setups for the README and site images

The README and site screenshots come from throwaway pitwall setups with
made-up tabs, repos, and state files. Nothing here is a real repo, person or
session.

## Shared stubs

- `lib.sh` holds the shared shell helpers sourced by the setup scripts:
  `/tmp/pwmedia*` root guard, comm-verified PID stop, isolated `HOME`/`XDG_*`/
  `CLAUDE_CONFIG_DIR`/`CODEX_HOME` setup, daemon startup, and bounded waits.
- `claude` stands in for Claude Code in a pane. It sources `.demo-env` from
  `$PWD` if present, sends the hooks a real session sends (naming its
  transcript when `DEMO_TRANSCRIPT` is set), and draws a small TUI for Alt+T.
  `DEMO_STATE` is `done`, `working`, `approval`, `input` or `error`;
  `DEMO_ALWAYS=1` adds the "don't ask again" choice so `Always` shows on the
  row; `DEMO_MENU=1` sends a multi-select question.
- `codex` prints Codex's side of the `agents-talk.webp` exchange when
  `DEMO_STATE` is unset, or sends `pitwall hook codex` events for `done`,
  `working`, `approval`, `input` and `error` (also reading `.demo-env` if
  present).
- `gh` serves canned GitHub REST and GraphQL responses from
  `$DEMO_GH_FIXTURES` for PR chips, reviews, and check runs.
- `ssh` routes a `box` `[[hosts]]` entry (`window = true`) to a second local
  pitwall daemon under `$DEMO_BOX_DIR` using a local Unix-socket relay
  (optional `DEMO_SSH_DELAY_MS` adds a fixed round-trip delay).

## Build the binaries once

```sh
mkdir -p /tmp/pwbin
mise exec -- go build -o /tmp/pwbin/pitwall ./cmd/pitwall
mise exec -- go test -c -o /tmp/pwbin/pitwall.test ./cmd/pitwall   # takes PITWALL_TEST_SIZE
mise exec -- go build -o /tmp/pwbin/pwdemo-app ./cmd/pwdemo-app
```

Run every GUI window through `agent-ws` (never on your own desktop) with
`env -u PITWALL_SOCKET -u PITWALL_PANE -u PITWALL_ATTACH`, putting temp XDG
variables after `--`, never into `agent-ws` itself. The window draws about
once a second while hidden, so wait two seconds after a click before a shot.
Crop with Pillow or ImageMagick and save WebP at quality 90 (`method=6`).

## Hero and desktop chat (`pitwall-hero.webp`, `chat.webp`, `chat-tools.webp`, `agents-talk.webp`)

- `chat.py` writes three Claude Code transcripts stamped relative to now
  (`webhook-retry.jsonl`, `failed-page.jsonl` with an `Explore` subagent
  under `subagents/`, and `talk.jsonl`), plus the matching demo repo files.
- `run.sh <pitwall>` builds the demo repo and worktrees under `/tmp/pwmedia`,
  starts a daemon there, opens six tabs in session `acme`, and prints the
  `agent-ws` command.
- `hero.py <dir>` composites `pitwall-hero.webp` from `l1.png` (1100x800 on
  `Retry failed webhooks` with the Inbox bar collapsed), `rtop.png` (500x400
  crop of `Failed deliveries page`'s open work log), and `rbot.png` (500x400
  crop of the open `Edit` row in `Retry failed webhooks`).

```sh
env -u PITWALL_SOCKET -u PITWALL_PANE -u PITWALL_ATTACH sh docs/media/demo/run.sh /tmp/pwbin/pitwall
```

Notes:
- Set `PITWALL_TEST_SIZE` to `1600x1000` for `chat.webp`, `chat-tools.webp`,
  `rtop.png` and `rbot.png`; `1100x800` for `l1.png`; `1280x800` for
  `agents-talk.webp`.
- In `Retry failed webhooks`, expand the `Changed ...` rollup row, then click
  the `Edit` chevron (not the file path chip) to open the diff inline.
- In `Multi-currency invoices`, click `Terminal` (or press `Alt+T` in the
  Codex pane) so `codex`'s TUI appears on the right for `agents-talk.webp`.
- Cleanup: `kill "$(cat /tmp/pwmedia/daemon.pid)"; agent-ws down pwmedia`

## 30-day Settings pages and New task (`agent-errors.webp`, `timing.webp`, `usage.webp`, `queue-worktree.png`)

- `settings.py` seeds 30 days of relative-timestamped `errors.jsonl`,
  `timing.jsonl`, `claude-limits.json`, Claude projects JSONL, and Codex
  rollouts (with rate limits) under `/tmp/pwmedia-settings`, plus a
  `config.toml` with `[usage] limits_in_sidebar = true`,
  `[sidebar] machine_load = "off"`, and `[notifications]` disabled (so
  `pwdemo-app`'s ticking fake backend never pops a toast over the dialog).
- `settings.sh` runs `settings.py` and prints the `agent-ws` `pwdemo-app`
  command.

```sh
env -u PITWALL_SOCKET -u PITWALL_PANE -u PITWALL_ATTACH sh docs/media/demo/settings.sh
```

- `agent-errors.webp`: `-size 1280x800`, Settings > Agent errors > `30 days`.
- `timing.webp`: `-size 1280x800`, Settings > Timing > `30 days`.
- `usage.webp`: `-size 1280x992`, Settings > Usage (scroll down slightly so
  the daily cost chart's bottom axis fits).
- `queue-worktree.png`: `-size 1600x1000`, `Ctrl+Shift+A` (New task), click
  `New worktree`, check `Fresh worktree each run`, type `Triage issues` into
  Prompt (which auto-fills `triage-issues` in New branch).
- Cleanup: `agent-ws down pwsettings`

## Review view (`review.webp`)

- `review.sh <pitwall>` builds a demo `acme-api` repo on branch `rate-limit`
  with added `src/middleware/rateLimit.ts`, modified `src/server/router.ts`,
  and untracked `test/rateLimit.test.ts`, plus fake `claude`/`codex`/`gh`.

```sh
env -u PITWALL_SOCKET -u PITWALL_PANE -u PITWALL_ATTACH sh docs/media/demo/review.sh /tmp/pwbin/pitwall
```

- Open at `1280x780`, press `Ctrl+Shift+R`, switch to `Branch`, click line
  numbers 5 and 16 to add the two pending comments, and crop `x=288..1280`
  (992x780).
- Cleanup: `kill "$(cat /tmp/pwmedia-review/daemon.pid)"; agent-ws down pwreview`

## Fleet workers (`fleet-folded.webp`, `workers.webp`)

- `workers.sh <pitwall>` starts a daemon with `[sidebar] workers = "separate"`
  and opens `Billing epic` with five workers (Done, Input, Working, Approval
  with Always, Error) plus `Add rate limiting to the public API` under
  `acme-api` and a collapsed `web-app` group.

```sh
env -u PITWALL_SOCKET -u PITWALL_PANE -u PITWALL_ATTACH sh docs/media/demo/workers.sh /tmp/pwbin/pitwall
```

- Open at `900x800` (`Billing epic` starts folded and `web-app` collapsed):
  crop `288x340` for `fleet-folded.webp`, then click the chevron left of
  `Billing epic`'s worker bar to unfold all five workers and crop `288x800` for
  `workers.webp`.
- Cleanup: `kill "$(cat /tmp/pwmedia-workers/daemon.pid)"; agent-ws down pwworkers`

## Pinned/colored tabs and conflict hover card (`tabs.webp`, `conflict.webp`)

- `tabs.sh [--conflict] <pitwall>` creates two `acme-api` worktrees touching
  the same lines of `src/server/router.ts` (so pitwall's conflict radar flags
  a real merge conflict), serves PRs `#214` (Ready), `#217` (Open, review
  required, `build` passed, `test` running) and `#88` (Merged) via `gh`, adds
  `Ship the billing API` with three workers, and populates `web-app`. Default
  mode pins and colors the tabs (`sky`, `red`, `green`, `violet`);
  `--conflict` leaves them uncolored.

```sh
env -u PITWALL_SOCKET -u PITWALL_PANE -u PITWALL_ATTACH sh docs/media/demo/tabs.sh /tmp/pwbin/pitwall
env -u PITWALL_SOCKET -u PITWALL_PANE -u PITWALL_ATTACH sh docs/media/demo/tabs.sh --conflict /tmp/pwbin/pitwall
```

- `tabs.webp`: open at `900x800`, fold `Ship the billing API`, expand
  `web-app`, wait ~5s for PR polling and conflict radar, crop `288x728`.
- `conflict.webp`: run with `--conflict`, open at `900x700`, dismiss the top
  conflict banner, press `Alt+T` for TUI background, hover `Retry failed
  webhooks` (move twice, 1px apart, wait 3s), crop `0,95,600,550` (600x455).
- Cleanup: `kill "$(cat /tmp/pwmedia-tabs/daemon.pid)"; agent-ws down pwtabs`

## Shared-session sidebar (`sidebar.webp`)

- `sidebar.sh <pitwall>` starts two local daemons (`local` and `box`), links
  their `acme` sessions into one shared session over the fake `ssh` relay, and
  populates `This machine` (Working, Approval, Input) and `box` (Codex
  Working, Done, `npm run dev`).

```sh
env -u PITWALL_SOCKET -u PITWALL_PANE -u PITWALL_ATTACH sh docs/media/demo/sidebar.sh /tmp/pwbin/pitwall
```

- Open at `900x760`, wait ~5s for `box` to connect, select `Ship the billing
  API`, and crop `288x700`.
- Cleanup: `kill "$(cat /tmp/pwmedia-sidebar/local/daemon.pid)" "$(cat /tmp/pwmedia-sidebar/box/daemon.pid)" "$(cat /tmp/pwmedia-sidebar/box/relay.pid)"; agent-ws down pwsidebar`
