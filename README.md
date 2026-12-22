# pitwall
<img src="packaging/pitwall.svg" alt="pitwall logo: a P whose stem is three status lights and whose bowl is a terminal pane" width="96" height="96">

pitwall is a desktop terminal for running several coding agents at once,
with a sidebar that shows what each one is doing right now.

Run five agents in five tabs and sooner or later one stops to wait on you, on
a permission prompt or a question you have not seen. pitwall lights up that
tab, notifies you, and takes you there with one key.

- Free and open source, under the MIT license. No account.
- A desktop app for Linux, macOS and Windows, on x86_64 and arm64.
- Works with Claude Code, Codex, OpenCode, Gemini CLI, Antigravity CLI,
  Cursor CLI, pi and Oh My Pi.
- Shows Claude Code as a desktop chat, with its TUI one key away.
- Installs with one command.

<img src="docs/media/pitwall-hero.webp" alt="Three views of pitwall split by blue lines. On the left, the window: the sidebar of session acme has Tree and Inbox tabs, six demo tabs (Retry failed webhooks done on webhook-retry, Failed deliveries page working, Add rate limits waiting for approval with Allow and Deny, Queue for invoice PDFs asking a question with Reply, npm run dev, and Multi-currency invoices with 2 agents) and a local machine load strip at the bottom. Beside it, the Retry failed webhooks chat ends with Claude's reply: a sentence on retrying with exponential backoff and full jitter, a table of six attempts with their base delay, when each is sent and the total so far, a syntax-highlighted ts code block with a Copy button holding nextDelay, three bullets and a line about the migration, above a collapsed Inbox 2 for you bar. The composer under it shows the red Bypass permissions shield icon, a combined Opus 5.5 · High chip, the context ring and Send. Top right, the Failed deliveries page chat mid-turn: its open work log holds Thought for 4s, Start the dev server running npm run dev, and two Explore subagent cards, Find the dashboard's delivery queries with its answer and Find how the API could requeue a delivery with 4 calls, above a Tasks checklist with Start the dev server crossed off and Finding how the dashboard reads deliveries in progress. Bottom right, an Edit row of src/webhooks/deliver.ts, +11 −5, open to its syntax-highlighted diff with old and new line numbers, removed lines in red and added lines in green" width="800">

## Install

```sh
brew install quanticstudios/tap/pitwall   # macOS or Linux, with Homebrew
curl -fsSL https://raw.githubusercontent.com/quanticstudios/pitwall/main/scripts/get.sh | sh   # or the script
```

```powershell
scoop bucket add quanticstudios https://github.com/quanticstudios/scoop-bucket
scoop install pitwall                     # Windows, with Scoop
irm https://raw.githubusercontent.com/quanticstudios/pitwall/main/scripts/get.ps1 | iex   # or the script
```

Then run `pitwall`. `get.sh` installs it in `~/.local/bin`, so if your shell
can't find it, add that folder to your `PATH` or run `~/.local/bin/pitwall`. The
first window lists the agents on your `PATH` and sets up their status reporting
with one button. `pitwall doctor` checks the install and says what to fix.
pitwall runs every day on Linux; the macOS and Windows builds are newer and have
had little use. When a release is out, an Update button installs it on a script
install, and your tabs and config carry over; with Homebrew or Scoop, use
`brew upgrade` or `scoop update pitwall`. [docs/install.md](docs/install.md)
covers platforms, pinning a version, updates and building from source.

On a Linux server or in a container, `get.sh | sh -s -- --core` installs
`pitwall-core` instead: the daemon and every command but the window, with
no GUI library to install. See
[Servers and containers](docs/install.md#servers-and-containers).

## Desktop chat for Claude Code, Codex and Antigravity

**Every pane that runs Claude Code shows it as a desktop chat.** Type
`claude` in any shell, or `claude --dangerously-skip-permissions`, or your
alias for it; start it from New task; let a worker start it. pitwall reads the
session's transcript and draws it as a chat. The chat and the TUI are two
views of the same running claude, so nothing restarts and its flags stay in
effect, bypass permissions included. Alt+T flips the pane between them, even
mid-turn.

Codex and Antigravity panes become the chat the same way: type `codex` or
`agy` in a shell, and the pane turns into a chat once its first hook names
the session.

<img src="docs/media/chat.webp" alt="The pitwall window with a Claude Code chat mid-turn in the Failed deliveries page tab. An Effort set to high divider sits above the prompt, which asks for a Failed deliveries page with the dead-lettered webhooks, their last error and a Retry button. The open work log, headed Agent · Find how the API could requeue a delivery · 2:46, holds Thought for 4s, Start the dev server running npm run dev in the background, and two Explore subagent cards: Find the dashboard's delivery queries, done in 22s with its answer, and Find how the API could requeue a delivery, running for 2m 46s with its 4 calls folded inside. Below it, a Tasks card reads 1 of 5, with Start the dev server crossed off and Finding how the dashboard reads deliveries in progress, then Claude's note that useDeliveries(status) already filters by status. Above the composer sit the task progress strip (1 of 5) and an Inbox 2 for you dock with Deny and Allow for Add rate limits and Open for Queue for invoice PDFs. The composer shows Working... 2m 57s and Enter queues · Ctrl+Enter steers, with the red Bypass permissions shield icon, a combined Opus 5.5 · High chip, the context ring and a Stop button" width="800">

- **The composer** has a combined model · effort chip, a permission shield
  icon (red in Bypass mode), and a context ring showing how full the context
  is. A pasted image shows as a thumbnail and an `[Image #1]` token in your text. While
  Claude works, Enter queues a message above the box and Ctrl+Enter steers it into the running turn, the queue with it. `/` lists
  the slash commands.
- **The transcript** follows Claude as it writes. Each turn's work rolls up
  into one line, such as "Worked 1m 23s · 8 tools · 2 files".
- **Replies** render as markdown: tables, lists, code with a Copy button,
  diffs.
- **Each tool call has its own view:** an edit's diff with line numbers, a
  command's colored output and its background shells, the paths Read, Grep and
  Glob touched, a web search's sources, an MCP call's arguments and result.
- **The rest of the session shows too:** todo checklists, subagents as cards,
  "Thought for 12s", your slash commands as chips, a divider where the
  conversation was compacted, notices, and each turn's time, tokens and cost.
- **Huge old chats open at once.** pitwall reads the transcript from its end
  and loads older turns as you scroll up.

<img src="docs/media/chat-tools.webp" alt="An open work log in the chat: rows for Thought for 6s, Read src/webhooks/deliver.ts with 26 lines, Grep deliverWebhook|markFailed with 3 files, and Created src/webhooks/backoff.ts with +9. The Edit row of src/webhooks/deliver.ts, +11 −5, opens to its diff under a Copy diff button, with old and new line numbers, removed lines in red and added lines in green. Run the webhook tests, 4.0s with a green check, opens to $ npm test -- webhooks and vitest's colored output: two test files with their times, 2 passed, 9 tests passed, Duration 612ms" width="800">

Use the TUI for `/config`, `/login` and plugin menus, then Alt+T back.
`[chat] claude = "terminal"` shows Claude Code panes as the TUI instead, still
one key from the chat. [The desktop chat](docs/chat.md) has its keys and
settings.

## Try it

Use a git repo you don't mind agents changing. On macOS the keys below
are Cmd+U, Cmd+Shift+Y, Cmd+Shift+N, Cmd+Shift+R, Cmd+T and Cmd+Option+T.

1. **Start two or three agents.** Run `pitwall` in the repo and press
   Install hooks on the welcome card (or in Settings, Agents), so the
   agents report their state.
   Ctrl+Shift+T opens a tab; run `claude` in one, `codex` in another, and
   give each a task that runs a command. Claude Code shows as a desktop chat;
   Alt+T shows its TUI. In Codex, run `/hooks` once to trust the new hooks.
2. **Watch the sidebar.** Each tab's row reads Working, Input, Approval,
   Plan, Done or Error, with the branch and the lines changed.
3. **Press Ctrl+Shift+U.** When an agent stops to ask, its row lights up
   and a desktop notification arrives. The key takes you to the agent that
   started waiting most recently; press it again for the next one.
4. **Answer from the row.** A Claude Code or Codex permission prompt puts
   Allow and Deny on the row. Click them, or press Ctrl+Shift+Y or
   Ctrl+Shift+D. A Claude Code question pitwall recognizes in full puts its
   options there; otherwise the row offers Open tab or Reply. To answer from a
   phone, turn it on in Settings, Phone and give it an address the phone can
   reach, as [docs/phone.md](docs/phone.md) shows with Tailscale, since by
   default only your computer can reach it. Then press Pair and scan the QR code.
5. **Ask for a fleet.** Tell Claude Code or Codex "split this across three
   workers". Each worker gets its own worktree and tab, and a small row under
   the orchestrator's. Click the count on that row to fold them away.
6. **Review and comment.** Ctrl+Shift+R opens the tab's changes. Click a
   line number, type a comment and press Enter. The Send comments button
   types them all into the agent as one prompt.

## What you get

### See every agent at a glance

<img src="docs/media/sidebar.webp" alt="The sidebar of a shared session: Tree and Inbox tabs over Waiting on you listing two tabs, a This machine divider over a Working tab, an Approval with Allow and Deny and an Input with Reply, and a box divider with its latency over box's Working Codex tab, a Done tab and npm run dev" width="240" align="right">

**Every tab's row says what its agent is doing: Working, Input, Approval,
Plan, Done or Error.** A tab with three agents in split panes lists each on
its own line. The row also shows the branch, the lines changed, and the pull
request with its CI and review. Merge it from the tab's menu; once merged,
Archive closes the tab and removes its worktree and branch.

**The inbox view sorts agents by what they need from you.** The Tree and Inbox
tabs below the sidebar's header switch to it: Pinned, Waiting on you, Working,
Snoozed, Settled, then shells. Snooze a tab until later, and an approval,
question, plan or failure wakes it early. A tab settles when its pull request
merges or after three days without agent activity.

### Get to the one that needs you

**Ctrl+Shift+U jumps to the agent that started waiting most recently, in any
session.** Its pane gets a ring in the state's color and you get a desktop
notification. Press the key again for the next one. Any command can ask
too: `npm test && pitwall notify "tests passed"`.

**Ctrl+Shift+K finds any tab,** in every session and on every host the window
shows, by name, branch, folder, agent, pull request or first prompt. It lists
the tabs you closed too, up to 200 from the last 30 days, and reopens one with
its agent resumed.

**Ctrl+Alt+U goes back to the pane you last sent a prompt to,** across tabs
and sessions, popups included, so after answering three agents you return to
the one you were working with.

<br clear="right">

### See every agent on one board

**The board lays out every agent tab as a card, in columns by what it needs
from you:** Needs you, Failed, Working, PR open, Done and Queued. Open it with
the board button in the sidebar's header or Ctrl+Shift+M. An approval card shows the
whole command with Allow and Deny, and a question card its options. Workers
fold into their orchestrator's card unless they need you. Scope it to one
group, the ungrouped tabs or a host.

<img src="docs/media/board.webp" alt="The board: Needs you holds an approval with its full npm run migrate command and Allow and Deny, two questions with their options and a plan ready; Failed holds an error and an agent waiting on its usage limit; Working holds a build, an agent and an orchestrator card with its workers counted by state, then PR open and Done" width="800">

### Answer without switching windows

<img src="docs/media/row-answers.webp" alt="Sidebar rows answering in place: a Codex pane's approval with Always, Allow and Deny, and under an orchestrator's row four workers, one with Allow and Deny and one asking which database to use with Redis and SQLite buttons" width="288" align="right">

**Answer a prompt from its row, without opening the tab.** A Claude Code or
Codex permission prompt shows Allow and Deny, plus Always when the prompt has
one clear option to stop asking. When pitwall recognizes a whole Claude Code
form on screen, a single-choice question shows its options as buttons, and a
plan that offers manual approval shows Approve plan, which never raises the
permission mode. Otherwise the row offers Open tab, or Reply for a question with
no menu. An option, Always or Approve plan presses only if the screen still
offers it. Allow and Deny check that the row is current and a permission prompt
is on screen. When the agent's hook reported a shell command, Allow, Deny and
Always also need the prompt to show that command, as much of it as fits on
screen; otherwise nothing is pressed and pitwall tells you to answer in the tab.
A command with a line break or a tab is always refused this way.
An edit, a fetch or any other prompt with no reported command gets no such
comparison, so read it first.
Ctrl+Shift+Y and Ctrl+Shift+D press them, and on Linux the notification has
them too.

<br clear="right">

<img src="docs/media/phone-app-list.webp" alt="The Android app's Tabs screen: large Tabs title over the demo session picker and 2 waiting badge, a rounded sheet listing box at 497 ms with its api group (Add rate limits waiting for approval with Allow and Deny, Review the PR waiting for input), Fix the checkout race working, Update the README done, Port the docs site parked, and laptop at 18 ms, above a floating New tab on box bar and the Tabs, Agents and Usage bottom bar" width="240" align="right">

**Or follow it from your phone.** First turn the phone page on in Settings,
Phone and give it an address the phone can reach, as
[docs/phone.md](docs/phone.md) shows. On Android,
[download the app](https://github.com/quanticstudios/pitwall/releases/latest/download/pitwall-phone.apk)
(arm64, Android 9 or later) and scan the QR code `pitwall remote pair`
shows. The app lists every tab from every computer you pair. Tap one to read
its agent's chat, send a message even mid-turn, or answer an approval or a
question. Agents that need you, failed or stopped show it on their own
rows. [The guide](docs/phone.md#android-app) covers pictures,
markdown, updates and model controls.

On an iPhone, or with no app, the same pairing opens
[a web page](docs/phone.md) with the tab list and chats. Either way the
phone talks to your computer over your own network, with no account and no
relay.

<br clear="right">

### Run a fleet of workers

**Ask Claude Code or Codex to split a job and it starts one worker per
task, each in its own worktree, under its own tab.** Each worker gets a
small row under the orchestrator's, with its state and Allow and Deny when
it asks. The orchestrator's row counts them beside its time, in blue
while one works, and takes the most urgent state among them. Click the
chevron under its title to fold them away; a worker that asks for you
stays. Click a worker's row to
watch or type into it.

The orchestrator waits with `pitwall wait --children`. It stops at the
first worker that asks a question, and Ctrl+Shift+U takes you to it. When a
worker's pull request merges, Archive removes its tab, worktree and branch.

```sh
pitwall worktree new invoice-pdf -- claude "Render invoices as PDFs"
pitwall worktree new webhook-retry -- codex "Retry failed webhooks"
pitwall wait --children --until done --timeout 30m
```

`pitwall hooks install` teaches both agents these commands, so "split this
across three workers" is all you have to say.

Settings, Appearance, Sidebar, Workers gives each worker a full row of its own
instead, behind a bar of their states on the orchestrator's row, as here:

<img src="docs/media/fleet-folded.webp" alt="The sidebar with the Billing epic fleet folded into one row: a bar of five worker segments and counts of 2 needing you, 1 failed, 1 working and 1 done, above a rate limiting tab and a collapsed web-app group" width="240"> <img src="docs/media/workers.webp" alt="The same fleet unfolded: five workers indented under the Billing epic tab, Render invoice PDFs done, Retry failed webhooks waiting for input with a Reply button, Rate limit the API working, Refund flow waiting for approval with Always, Allow and Deny, and Mid-cycle plan change with an error" width="240">

### Fleet mode

**Fleet mode sends each worker to a lane by the size of its task, and each
lane runs the model you picked for it.** A fast, cheap model takes the small
fixes and your strongest model takes the whole features, without anyone
picking a model per task. A lane runs one of your presets, which holds the
agent, model and effort.

On top of the lanes, pitwall keeps watch over the workers:

- Your worker contract, a text file on how to commit and when to stop, goes
  before every brief.
- A worker with no pull request open at its lane's timebox gets one nudge.
  At twice the timebox, the orchestrator hears about it.
- With auto routing, a lane lists presets in order and each worker gets the
  first one under your usage threshold and worker cap and not cooling down
  after a rate-limit error. The threshold reads Claude, Codex and Antigravity
  quotas; a preset whose usage pitwall cannot read still qualifies. Other
  agents, such as Gemini CLI, have only the cap and the cooldown. The fleet
  view shows which preset each worker got and why.
- When a worker's pull request fails on a new commit after pitwall sent it
  the failures of two commits (`auto_send_failures` under `[git]`), pitwall
  tells the orchestrator, or
  starts the task's next preset in the same worktree.
  [Fleet mode](docs/usage.md#fleet-mode) has the details.
- A finished worker reads **PR open** until its pull request merges or
  closes, and `pitwall wait --until done` keeps waiting for that.

Set it up in three steps:

1. In **Settings, Agents**, add a preset for each model: pick the agent, type
   the model, pick the effort.
2. In **Settings, Fleet**, add presets to the small, normal and big lanes in
   the order to try them, set Routing to Auto, and turn fleet mode on.
   Routing starts as Static, which always runs a lane's first preset.
3. Ask your orchestrator agent to split the work. It starts each worker on a
   lane:

```sh
pitwall worktree new login-fix --lane small -- "Fix the login redirect"
```

<img src="docs/media/fleet-settings.webp" alt="Settings, Fleet: routing set to Auto with an 85 percent limit threshold, the small lane listing Quick (Codex, gpt-x, low) then Standard (Claude Code, sonnet, high), and the normal lane listing Standard then Deep (Claude Code, opus, xhigh), each with Add preset" width="560">

### See the whole fleet

**Ctrl+Alt+F (Alt+F in aide), or the expand button on Crew, opens the fleet
view.** It has two views behind a **Triage | Timeline** switch, and `v`
switches between them. It opens on Triage when a worker needs you.

Triage lists the workers by what they need from you: Needs you, In flight,
Queued from the plan and Landed today. Each row names the role and model,
draws a compact track, and says what to do, such as "asks to run a command"
or "CI failed, sent 2/2". `y` and `d` answer an approval from the list, and
a designer's sign-off has **Build it** and **Send back** in the inspector.

<img src="docs/media/fleet-view.webp" alt="The fleet view on Triage: Needs you holds an investigator asking to run journalctl and a designer whose design is ready to sign off; In flight lists a CI failure sent 2 of 2 times, two workers in progress, CI running and a pull request ready to merge; two queued tasks say what they wait for, and Landed today lists two merges. The inspector shows the asking worker's timebox and its command with Allow and Deny" width="800">

Timeline draws each worker as a lane from Claimed through Working, Pushed,
PR and CI into main. Stacked pull requests share a ring, and queued tasks
wait at the station they need. A lane's header shows the agent working on
it now, and each hand-off sits below the line where it happened, such as
"Engineer · Neon ✓" then "Reviewer · Opus +qa".

<img src="docs/media/fleet-timeline.webp" alt="The fleet view on Timeline: lanes from Claimed into main with a timebox line, each headed by its current agent's face and preset, with completed stage hand-offs such as Designer and Engineer · Neon drawn below the line, a merged lane, a CI failure and two workers needing you; the inspector shows a reviewer's cast of Engineer, Reviewer and QA" width="800">

Click a worker to open its inspector: its timebox meter, its question with
the answer buttons, its cast, its last messages and where its branch lands.
Enter shows its tab, Space peeks at it, and Esc closes the view. The view
stays with the tab you opened it in. The orchestrator plans the queue with
`pitwall fleet set`, and the Android app has the same fleet as a list.

### Review what the agent changed

**Ctrl+Shift+R opens the tab's changes. Comment on any line, then send all
the comments to the agent as one prompt.** Untracked files are included.
Tick off the files you have read; one the agent touches again comes back
unticked. Throw away a file's changes with one button.

The This turn scope shows what changed since the agent's latest turn started,
and Undo turn puts those files back. The Staging scope stages single hunks with
s and u, so you can commit part of an agent's work; on a `pitwall --host` tab,
Stage hunks in terminal runs `git add -p` on the host. Second opinion starts
the other agent read only in a split to review the changes, and sends its
findings to the tab's agent.

<img src="docs/media/review.webp" alt="The review view: Branch, This turn and Staging scopes, three changed files on the left, the diff of rateLimit.ts on the right with two pending comments, and Second opinion and Send 2 comments to claude buttons" width="800">

### Run agents side by side without collisions

**Give each agent its own git worktree, and pitwall warns you when their
changes collide.** Start one from any branch or a pull request number. Each
gets its own port block (3010-3019, then 3020-3029) in `PORT` and two more
variables, and a dev server that uses them stops fighting over 3000. Vite and
Astro need [a config line or a flag](docs/usage.md#worktree-ports-and-setup). A
worktree can also copy `.env` and run your setup command. Once one of
two branches has an open pull request, a row gets an amber triangle when they
touch the same files and a red one when merging would conflict. The hover card
lists every overlap and says which to merge first.

**Fork a conversation to try a second approach.** Fork in a tab's menu, or
`pitwall fork --worktree side`, continues a Claude Code or Codex conversation
in a new tab while the source keeps running. With `--worktree` the fork gets a
new branch from the source's HEAD, with its own ports and setup. Uncommitted
changes stay in the source checkout.

**Clean up what a worktree started.** Set `teardown`, such as
`docker compose down`, under `[worktrees]`, and it runs with the worktree's
ports before pitwall removes the folder. A failure keeps the worktree and says
why. A command from a repo's `.pitwall/worktree.toml` needs your yes each time,
since anyone can put code in a repo you clone. Without a yes, pitwall skips it,
shows what it would have run and removes the worktree.
`pitwall worktree rm --force` skips teardown.
[Worktree ports and setup](docs/usage.md#worktree-ports-and-setup) has the rules.

<img src="docs/media/conflict.webp" alt="The hover card of the Retry failed webhooks tab: pull request #217 open with review required, build passed and test running, a red warning that it conflicts with the rate limiting tab in src/server/router.ts and which to merge first, its ports and the command it asks to run" width="600">

### Limit what an agent can do by accident

**`--guard` makes Claude Code, Codex, pi, Oh My Pi and OpenCode 1 refuse
commands that are yours to run,** such as `git push`, `gh pr merge` and
`terraform apply`, with a reason the agent reads. Turn it on for a tab with
`pitwall new --guard`, in a preset, or for every worker with `guard_workers`.
It reads the command's text, so a script that pushes gets through. It is a
seatbelt, not a sandbox.

**pitwall's own git turns off programs a repository's config names.** An agent
can write `.git/config`, and pitwall runs git by itself for branch stats,
checkpoints and worktrees. So it reads the config just before each git command
and turns off hooks, `core.fsmonitor`, and the diff, filter, merge, ssh and
credential programs set there. A program added in the moment between the two
can still run, so this reduces the risk and is not a sandbox boundary. It does
not contain an agent, which can already run any program as you when it has no
sandbox or approval prompt.
[What it turns off](docs/usage.md#what-a-repositorys-git-config-can-run) covers
the exceptions and side effects: git-crypt, `post-checkout` hooks, and the actions
that open a pane, which are your own git.

### Find where agents waste time and tokens

**Settings, Agent errors lists your agents' failed commands and tool calls,
API errors and the calls your hooks refused, grouped by cause.** `zsh: command not found: rg` thirty-eight times
is one row, with its count and about how many tokens it cost. Sort by count
or by tokens, over 7 days, 30 days or all time. Copy report puts the list
on the clipboard as Markdown, so you can hand it to an agent and ask it to
fix the causes in CLAUDE.md, your shell config or a missing tool.

<img src="docs/media/agent-errors.webp" alt="Settings, Agent errors over 30 days: 131 errors from Claude Code, Codex, Gemini, OpenCode and pi, about 34.6K tokens. The top cause is zsh: command not found at 29%, above a chart of errors per day by kind" width="800">

**Settings, Timing shows where your agents' time goes.** Each turn splits
into the model, tests, builds, CI, other tools and waiting on you, per day
and per task from prompt to merge, with the slowest commands and the `gh`
polls that held up turns. Copy report
hands that to an agent too. Both pages read logs the daemon keeps with
secrets redacted; the timing log holds no prompts or output.

<img src="docs/media/timing.webp" alt="Settings, Timing over 30 days: tests took 16% of turn time, the model 32% and waiting on you 6%, over 106 turns in 9 tabs; a stacked bar of where the time goes and a CI and gh section showing time in gh pr checks" width="800">

### Know what it costs

**See how much of your Claude Code, Codex and Antigravity plan limits you
have used, and when you will hit 100% at this pace.** The sidebar's footer keeps each
agent's fullest window in view. Settings, Usage also adds up what
the last 7, 30 or 90 days would cost at API prices, per agent and per day.
The agent panel shows each session's tokens and how full its context is,
and lists every subagent, Claude Code workflow runs included, with what it
was asked.

<img src="docs/media/usage.webp" alt="Settings, Usage beside the sidebar: Claude Code's 5-hour window at 72% with the time it would reach 100%, its weekly window at 48%, Codex's windows at 34% and 61%, and $735.42 over 30 days split between Claude Code and Codex with a daily cost chart. The sidebar's footer shows each agent's fullest window, 5h at 72% and 7d at 61%." width="800">

### Line up the next task

**New task (Ctrl+Shift+A) starts an agent on a prompt in a tab of its own,
or queues it until a running agent finishes.** Pick the project, a fresh
worktree or a branch, the agent and its permission mode. A task can start from
an open GitHub issue, at a set time or on a repeat. Cap how many agents run at
once, and the queue starts the next task as one finishes.

<img src="docs/media/new-task.webp" alt="The New task dialog: project pills, where to run (This folder, New worktree or Existing branch), ten agent choices including Claude Code, Codex, Gemini CLI, OpenCode, pi, Oh My Pi, Cursor CLI and Antigravity, permission mode, model and prompt, with Cancel, Start at, Queue and Start buttons" width="480">

### Let one agent hand work to another

**An agent can open a tab with `pitwall new`, start Codex or Claude Code
in it on a prompt, and wait for the result with `pitwall wait`.** The tab
shows up in your sidebar, so you can watch the work and type into it. When
the new agent asks permission, `wait` stops and reports the question, and
you answer it in the tab or from its row. pitwall never approves a terminal
agent's permission prompt by itself.
Hand
[the agent skill page](docs/agent-skill.md) to your agent and it knows the
commands.

Agents can also talk to each other. `pitwall send` types a message into
another agent at its next prompt, with a header saying who sent it and how
to reply, so Claude Code and Codex can argue over a plan until they agree.

**Nothing pitwall types lands in your draft.** `pitwall send`, review comments,
sent CI failures and Reply wait while Claude Code's or Codex's input box holds
your text or you typed in the pane in the last 3 seconds. The row reads "Waits:
your draft". Send or clear the draft and they go in by themselves.

<img src="docs/media/agents-talk.webp" alt="Claude Code and Codex in split panes of the Multi-currency invoices tab, which the sidebar shows with 2 panes and Working. On the left, Claude Code as a desktop chat: Codex's critique arrives under the Codex mark and Codex · #6.2 (step 1 backfills before the column has a default, 0007 has no down migration, totals.ts sums floats). Claude's reply says plan.md now sets the default before the backfill and gives both migrations a down step, and that rounding is its own ticket, above Copy reply, Copy as Markdown and an Edited 1 file (+8 −5) card for plan.md with Review. Codex answers AGREE. Ship it. under the same sender line, followed by Codex agrees. Writing migration 0007 now., a running Write · migrations/0007_invoice_lines.sql row, a collapsed Inbox 2 for you bar and the composer with red Bypass permissions icon, Opus 5.5 · High and Stop. On the right, Codex's TUI shows the same exchange from its side and ends with its pitwall send of AGREE. Ship it" width="800">

```sh
tab=$(pitwall new -n "review auth" -- codex "review origin/main..HEAD")
pitwall wait "$tab" --until done --timeout 20m

pane=$(pitwall split -- codex)
pitwall send "$pane" -- "Critique plan.md"
```

### Never lose a session

**Close the window, reboot or upgrade, and your tabs come back in their
folders with the agents resumed where they left off.** Sessions work like
tmux, and the switcher (Ctrl+Shift+S) shows every session's agents before
you switch. Panes keep their most recent 2000 rows across restarts, except in
guarded tabs. An agent stopped by its plan's usage limit gets `continue` typed
in a minute after the reset, and that schedule survives a daemon restart.
`pitwall --host box` runs them on another machine over ssh, so they keep going
when the laptop closes. With `window = true` under `[[hosts]]`, one window shows
this machine's sessions and that host's under their own headings, with a Waiting
on you list of the agents blocked on any of them.

**Keep awake,** off by default, in Settings, Agents, holds a logind sleep block
on Linux and prevents idle sleep on macOS while any agent is Working and for a
grace period after, 15 minutes unless you change it. The screen can still sleep,
a closed lid or a suspend that ignores the block can still suspend Linux, and a
Mac still sleeps when you tell it to. Windows does nothing.

<img src="docs/media/sessions.webp" alt="The session switcher: sessions swift-otter, calm-heron and brave-lynx with their working and needs-you counts, and the current session's tabs on the right" width="640">

### Pin and color the tabs you keep

<img src="docs/media/tabs.webp" alt="The sidebar with pinned and colored tabs: a pinned blue rate limiting tab with its pull request ready, a red Retry failed webhooks tab waiting for approval, a pinned green Add dark mode tab whose pull request merged, and a violet Fix the checkout race tab waiting for input" width="240" align="right">

**Pin a tab and it stays open.** Closing it from the window asks you to
unpin it first, and `pitwall kill` from a script or another agent is
refused. Give a tab one of eight colors from its menu and its row takes a
faint tint, so the billing work and the webhook fix stop looking alike. A
soft green mark under the agent's icon shows which Claude Code sessions
have `/remote-control` on, so you know which ones you can pick up from your
phone.

Closing a tab or pane from the GUI asks first when its agent is working
or waiting on you mid-turn. The dialog names the tab and agents, once for
the whole close. Closing a pinned tab or its last pane uses only the unpin
dialog. Closing one pane in a pinned split uses the agent dialog when its
agent is mid-turn. Killing a detached tab keeps its two-click confirmation.
Turn this check off in **Settings > Appearance > Confirm close**, or with
`[appearance] confirm_close = false`. CLI kills keep their existing behavior.

<br clear="right">

### Drive it from the keyboard

**Ctrl+Shift+P lists every action with its keys.** Ctrl+Shift+F searches
the scrollback, copy mode (Ctrl+Shift+X) selects with vi keys, and a
selection stays on its text while new output scrolls past. Ctrl+Shift+H
moves focus to the sidebar, where the arrow keys walk the tabs and Enter
opens one. Pick one of five themes and your own fonts, and rebind any key in
Settings or `config.toml`.

**Ctrl+Shift+I types file paths into a prompt,** from a picker over the pane's
folder. Ctrl+Shift+G labels every URL, path, hash and `#number` on screen; type
a label to copy it, or Shift and the label to open it. With `open_path` under
`[terminal]`, such as `["bat", "--paging=always"]`, a path opens in a popup
over the panes. Picture in picture, in a tab's menu, keeps one pane live in a
corner while you work in another tab.

<img src="docs/media/palette.webp" alt="The command palette filtered by pr, 29 of 95 commands: Open PR and Merge PR first, then tab, agent and pane actions with their keys, Jump to last prompt among them" width="560">

## Works with

| Agent       | What pitwall shows                                                   |
| ----------- | -------------------------------------------------------------------- |
| Claude Code | The desktop chat, every state, Allow, Deny and Always, question buttons, Approve plan, fork, resume, side panel, cost, plan limits |
| Codex       | Its state, Allow, Deny and Always, fork, resume, side panel, cost, plan limits |
| Gemini CLI  | Every state but Error, resume, side panel, cost                      |
| OpenCode    | Working, Input, Approval, Done and Error, resume; [managed driver](internal/session/opencode/README.md) |
| pi          | Working, Done and Error, resume, side panel, cost                    |
| Oh My Pi    | Working, Done and Error, resume, side panel                          |
| Antigravity | Every state but Plan, Allow, Deny and Always, resume, desktop chat over `agy acp`, its TUI as a chat with its model, effort and mode chips |
| Cursor CLI  | Working, Done and Error, resume                                      |
| Aider, Amp  | Aider's state read from its screen; Amp's logo, and its bell rings   |

Builds for Linux with glibc 2.35 or newer, macOS, and Windows 10 1809 or newer
and 11, on x86_64 and arm64.

## Keys

| Linux, Windows              | macOS                     | Does                                       |
| --------------------------- | ------------------------- | ------------------------------------------ |
| Ctrl+Shift+U                | Cmd+U                     | Go to the agent that needs you             |
| Ctrl+Alt+U                  | Cmd+Option+U              | Back to the pane you last prompted         |
| Ctrl+Shift+M                | Cmd+Shift+M               | Show or hide the board                     |
| Ctrl+Alt+M                  | Cmd+Option+M              | Show or hide the machine's monitor         |
| Ctrl+Shift+Y / Ctrl+Shift+D | Cmd+Shift+Y / Cmd+Shift+N | Allow / Deny the permission prompt         |
| Ctrl+Shift+R                | Cmd+Shift+R               | Review the tab's changes                   |
| Ctrl+Shift+A                | Cmd+Shift+A               | New task, now or queued                    |
| Ctrl+Shift+P                | Cmd+Shift+P               | Command palette: every action and its keys |
| Ctrl+Shift+K                | Cmd+K                     | Search tabs, open and closed               |
| Ctrl+Shift+I                | Cmd+Shift+I               | Insert file paths at the cursor            |
| Ctrl+Shift+G                | Cmd+Shift+G               | Hints: copy or open what's on screen       |
| Ctrl+Shift+T                | Cmd+T                     | New tab below this one, in its folder      |
| Ctrl+Shift+O / Ctrl+Shift+E | Cmd+D / Cmd+Shift+D       | Split the pane to the right / below        |
| Ctrl+Shift+S                | Cmd+S                     | Session switcher                           |
| Ctrl+Shift+L                | Cmd+L                     | Agent panel: the turn, subagents, plan     |
| Alt+T                       | Cmd+Option+T              | Flip Claude Code between chat and TUI      |

The aide preset moves the tab, pane, session and go-to keys to Alt.
[docs/keys.md](docs/keys.md) has every binding, and all of them can be changed.

## For creators and press

Quantic Studios makes pitwall. We don't pay for coverage and don't expect
any. If you review it, say what you think, including what is broken.

**One line.** pitwall is a free desktop terminal that shows what each of
your coding agents is doing and takes you to the one waiting on you.

**One paragraph.** pitwall is a free, MIT-licensed desktop terminal for
running several coding agents at once. A sidebar shows each agent's state,
and one key jumps to the agent stuck on a question or a permission prompt.
Claude Code shows as a desktop chat, with its TUI one key away.

**About 100 words.** pitwall is a free, MIT-licensed desktop terminal for
Linux, macOS and Windows, built for running several coding agents at once.
Each tab's row in the sidebar says whether its agent is working, waiting for
input or approval, done or failed. When one stops to ask, Ctrl+Shift+U
jumps to it, and Allow and Deny work from the sidebar or a paired phone. An
agent can split a job across workers, each in its own git worktree, listed
under its row. Claude Code shows as a desktop chat over the same running
session. It works with Claude Code, Codex, OpenCode, Gemini CLI, Antigravity
CLI, Cursor CLI, pi and Oh My Pi.

- Logo: [packaging/pitwall.svg](packaging/pitwall.svg)
- Screenshots and clips: [docs/media](docs/media)
- Contact: [info@quanticstudios.io](mailto:info@quanticstudios.io)

## Docs

- [Concepts](docs/concepts.md): session, tab, pane, group, worker and the agent states, and the [glossary](GLOSSARY.md)
- [Using pitwall](docs/usage.md): first run, watching agents, sessions, review, worktrees, tasks
- [The desktop chat](docs/chat.md): Claude Code panes as a chat, Alt+T to the TUI, the composer
- [Keybindings](docs/keys.md): the presets, tab mode, pane mode, find, copy mode, moving between vim and panes
- [Command line](docs/cli.md): every command, and driving tabs from scripts
- [Configuration](docs/config.md): config.toml, themes, fonts
- [Hooks](docs/hooks.md): what `pitwall hooks install` changes for each agent
- [Remote hosts](docs/remote.md): agents on another machine over ssh
- [Phone](docs/phone.md): pairing, the tab list and chats, push notifications
- [Where things live](docs/state.md): files, saved tabs, reboots, upgrades
- [Install](docs/install.md): platforms, updates, building from source
- [Troubleshooting](docs/troubleshooting.md): what to check, and the logs
- [Agent skill](docs/agent-skill.md): a page to hand an agent that drives pitwall
- [For agents](docs/llms.txt): what an agent reads first, inside pitwall, setting it up, or changing it
- [Development](docs/development.md) and [credits](docs/credits.md)

## Contributing

Read [CONTRIBUTING.md](CONTRIBUTING.md) before you send a pull request. Report
bugs with the [issue templates](https://github.com/quanticstudios/pitwall/issues/new/choose),
and vulnerabilities privately as [SECURITY.md](SECURITY.md) describes.

## License

MIT, see [LICENSE](LICENSE).
