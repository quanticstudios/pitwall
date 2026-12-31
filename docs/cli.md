# Command line

Run these from any terminal. Tab commands act on the current session: the
calling pane's session inside a pitwall pane, else the most recently used
one; `-s <session>` picks another. Inside a pane, commands that take an
optional name act on the pane's own tab.

| Command                               | Does                                                          |
| ------------------------------------- | ------------------------------------------------------------- |
| `pitwall`                             | Open a window on the most recently used session (starts the daemon if needed) |
| `pitwall -s <name>`                   | Open a window on a session, made if missing                   |
| `pitwall session ls [--json]`         | List sessions: tabs, agents working and needing you, windows, last used; `*` marks the current one |
| `pitwall session new [name] [-d] [dir]` | Make a session with a shell in dir and open a window on it; `-d` does not |
| `pitwall session attach <name>`       | Open a window on a session, or raise the one showing it       |
| `pitwall session rename [old] <new>`  | Rename a session, the current one without old                 |
| `pitwall session kill [-f] <name>`    | End a session and close its processes; a [shared](remote.md#shared-sessions) session is killed from a window instead |
| `pitwall ls [--json] [--children] [--tree]` | List the session's tabs in sidebar order: #, name, state, since when, folder, group; `--children` lists only the tabs this pane's tab opened, here and on [other machines](remote.md#workers-on-another-machine), where a row reads `box:3` (in JSON `"host": "box"`, `"addr": "box:3"` and `"n": 0`; a worker on a host out of reach has `"state": "unknown"` and `"stale": true`); `--tree` puts each tab under the tab that opened it |
| `pitwall ls --orphans [--json]` | List the session's workers here and on other machines whose parent tab here is gone, and the tabs of a part on a `[[hosts]]` machine made for a session this machine no longer has |
| `pitwall adopt @<id>... \| --all` | Make this pane's tab the parent of those orphans; a part of a gone session joins this session, when this session has no part on that host yet |
| `pitwall new [-n name] [-d] [--host name [--id id]] [--issue n] [--preset name] [--model model] [--guard] [dir] [-- cmd...]` | Open a tab and print its #; `--host box` opens it on box in the session's [shared](remote.md#shared-sessions) part there, with dir a folder on box and cmd found on box's PATH, and prints `#box:N`, refusing `--issue` and refusing `--guard` or a preset's variables when box's daemon is too old to keep them or to check the guard's hooks, and, run in a pane, a host that is not a `[[hosts]]` name or whose daemon is too old to keep this session's part apart from a session of the same name or to keep the tab's id and parent; before box starts cmd, its daemon checks that cmd is on its PATH, that a guarded cmd has pitwall's hooks there, and warns when an agent's hooks or login are missing; a problem prints its fix on box and starts nothing; `--id` is the id of the tab on box, given when a start lost its connection, to finish that start without opening a second tab; `-d` leaves it detached, on box too; with `-- cmd` the tab runs cmd instead of a shell; `--issue n` adds GitHub issue n to cmd as its last argument, the prompt; `--preset` runs an [agent preset](usage.md#agent-presets) with cmd's args after its own; `--model` selects a model for this task, overriding a preset; `default` clears the model flag; `--guard` turns on [the guard](usage.md#the-guard), and the tab starts only when cmd is a supported guarded agent with its current pitwall hook, extension or plugin in its config folder. Run in a pane, the tab hangs under that pane's tab |
| `pitwall fork [tab\|pane] [--worktree name] [-n name]` | Fork a Claude Code or Codex terminal conversation into a new tab and print its #. Use the live source folder and saved account; keep model and permission flags when the tab was opened with the agent command, or the hook-reported permission mode for shell-started agents; `--worktree` creates a branch and worktree from the source checkout's HEAD, with the usual ports and setup. Uncommitted changes stay in the source checkout. Inside a pane, the fork hangs under the caller's tab; outside a pane, it has no parent. See [Forking terminal agents](usage.md#forking-terminal-agents) |
| `pitwall wait <tab> --until done\|idle\|blocked\|exit` | Block until the tab's agent gets there (`--timeout 10m` to give up); `--children` in place of the tab waits for every tab this pane's tab opened, here and on other machines, and `--done-line` with it wants each worker's last line to be `DONE` or `BLOCKED: <why>`; it exits 1 when a host with a worker stays out of reach 5 minutes or a worker there is lost |
| `pitwall split [--down] [tab] [-- cmd...]` | Open a pane right of the tab's last pane, or below with `--down`, and print its address, as `#3.2` |
| `pitwall popup [--width P] [--height P] [--title T] [--dir D] [--wait] [tab] [-- cmd...]` | Run cmd, else a shell, in a [popup](usage.md#popups) over the tab's splits; it closes when cmd exits. `--wait` returns cmd's exit code, or 130 when the popup closed first |
| `pitwall prompt <pane> [--wait] -- text` | Type a prompt into an idle agent and press Enter, refused while your draft sits in its input box; `--wait` prints its reply when the turn ends |
| `pitwall send [--host name] [--wait[=dur]] <pane> -- text` | Deliver a message to the pane's agent or queue it for the next prompt (never into your draft), printing on stderr whether it delivered or queued and why; `--wait[=dur]` blocks until typed (exit 0 delivered, 4 queued/unconfirmed on restart or dropped connection, 124 timeout, 1 error) |
| `pitwall form [--id id] [file]` / `--id id --update [file]` / `--id id --close` | Show a form or a dashboard (the file, or stdin) over this pane's tab and print the answers as JSON; exit 1 on cancel or close, 2 on an error. `--update` changes an open form, `--close` ends it (see [Forms](usage.md#forms)) |
| `pitwall request secret NAME --title t [--text t] [--url u] [--file] -- cmd...` / `request link\|handoff\|feedback --title t [--text t] [--url u] [--agent name]` | From a New task chat, ask the person at its web client for a secret, a link, a handoff or feedback, and wait. A secret runs cmd with the value in the variable NAME, or the path of a private file with `--file`, masks it in the output and exits with cmd's code, 125 when cmd did not run. The others print the answer as JSON; exit 1 on a decline, 2 on an error. Off until `pitwall web token --grant agent.requests` (see [What an agent can ask you for](chat.md#what-an-agent-can-ask-you-for)) |
| `pitwall scrollback <pane> [--lines N]` | Print history and screen as plain text with wrapped lines joined; `--lines N` keeps the last N logical lines, 0 means all; alternate-screen programs give only their current screen; exports above 63 MiB return an error |
| `pitwall read <pane> [--screen]`      | Print the last reply of the pane's agent, or with `--screen` the text on its screen |
| `pitwall away [tab\|@pane] [--json]` | Print the [Since you left](chat.md#since-you-left) cards: for each tab whose agent worked while you were away, how long, its state now, the two summary lines and the facts; all of the session's with no tab. `--json` prints one object per card: `addr`, `tab`, `title`, `now`, `for` and the card's fields. Reading keeps a card; `pitwall ls --json` rows carry it as `away` |
| `pitwall away --dismiss <tab\|@pane>` | Clear a tab's or pane's card in every window, the phone and `pitwall away` |
| `pitwall agent explain <pane> [--provider name] [--json]` | Explain the daemon's agent state, screen rules, foreground process and last hook; `--file path` instead of a pane reads a saved screen locally |
| `pitwall review [tab] [--agent claude\|codex]` | Second opinion: open the other agent read only beside the tab's agent to review its changes, and print its address; its first reply goes to the tab's agent |
| `pitwall council [tab] [--rounds 1\|2] [--diff] [--file path]... [--since dur] "question"` | Put the question to the `[council]` seats: each answers read only, rebuts the others once, and the chair's verdict goes to the tab's agent (see [Council](usage.md#council)). `--stop` stops it and closes the seats, `--send` sends a verdict `send_verdict = false` held, `--json` prints the council: seats, panes, turns and verdict. `--parliament` gives the seats roles instead (see [Parliament](usage.md#parliament)), with `--depth auto\|quick\|standard\|deep`, `--pin role=seat`, `--role role` and `--follow-up` |
| `pitwall attach [name]`               | Show a tab in the window, opening the window if needed        |
| `pitwall detach [name]`               | Hide a tab; its processes keep running                        |
| `pitwall rename [old] <new>`          | Rename a tab                                                  |
| `pitwall kill [-f] <name>`            | Close a tab and its processes; files are never touched        |
| `pitwall tab new`                     | Open a tab next to this pane's tab, in its folder             |
| `pitwall tab rename [name...]`        | Name this pane's tab; no name goes back to the automatic one  |
| `pitwall tab close`                   | Close this pane's tab                                         |
| `pitwall focus left\|right\|up\|down` | Focus the pane next to this one, in the windows that show this pane focused; vim runs it at its edge (see [Moving between vim and panes](keys.md#moving-between-vim-and-panes)) |
| `pitwall worktree ls [--all]`         | List this repo's worktrees: tab, branch, changed files, commits ahead of and behind the default branch; `--all` covers every repo pitwall has a group for |
| `pitwall worktree new <name> [--from <ref> \| --branch <branch> \| --pr <n>] [--as agent] [--preset name \| --lane lane] [--guard] [--local] [--ticket id] [--title text] [--stack name] [--routing static\|auto] [--driver preset --reason text] [--host name [--repo path] [--id id]] [-- cmd...]` | Open a tab in a new worktree, `<repo>/.worktrees/<name>`, and print its #: a new branch off ref (the default branch without `--from`), an existing local or remote branch, or a GitHub pull request; with `-- cmd` the tab runs cmd. `--as` starts a [named agent](usage.md#named-agents): it loads the roster from built-ins, `~/.config/pitwall/agents/` and `.pitwall/agents/`, casts a model from enabled providers, cycle cast, quota and (for `other_family` roles) the lane's author, resolves the matching preset at the agent's effort, checks skills (blocking on missing user-picked skills and warning on missing built-in defaults), and sends skills, the fleet contract, the role brief and the optional task after `--` in that order. `--preset` and `--guard` work as for `new`. `--local`, with `--as` or `--lane`, tells the worker, its later stages, respawns and fix rounds to commit on the branch and not to push or open a pull request (see [Local-only work](usage.md#local-only-work)). `--lane` (fleet mode) starts the lane's preset with the words after `--` as one brief and the worker contract before it. `--routing`, `--driver` and `--reason` need `--lane` (`--driver` with `--reason` also works with `--as`). `--routing` overrides `[fleet] routing` for this one start. `--driver` starts that preset instead of the lane's pick and needs a nonblank `--reason`, recorded as why; the fleet view and its inspector show both. A preset named with `--driver` skips the usage, worker cap and cooldown checks. When auto routing finds no eligible preset, nothing starts and the error lists each preset's rejection and, when pitwall knows it, the earliest time a usage-blocked preset has all its blocking windows reset (see [Fleet mode](usage.md#fleet-mode)). `--ticket` binds the tab to the task with that ticket in the calling tab's fleet plan, so the task leaves the queue. That needs a start on this machine from a pane of the tab that owns the plan, and a task with that ticket; on a lane with a `host`, add `--host local`. Otherwise, as for any start sent to another host, the worker only records the ticket, which the fleet map shows. `--title` and `--stack` are recorded with it; the map takes the title from the plan's task, `--title`, the agent's own terminal title, the branch with the ticket split off, or the tab name. The plan supplies named stack groups, and the map also stacks workers by the actual bases of their pull requests (see [Fleet plans](usage.md#fleet-plans)). Run in a pane, the tab hangs under that pane's tab, in its group, guarded when `guard_workers` is on. `--host box` starts it on box, as `new --host` does: in the repository at the same path under box's home folder, or at `--repo` (relative to that home unless it starts with `/` or `~/`), on a new branch from this machine's commit, which pitwall pushes to box as `refs/pitwall/base/<id>` over the shared ssh connection first; it prints `#box:N`, refuses `--branch`, and checks the start there first, as `new --host` does, plus that the repository is there, that git can read origin and attempt a dry-run push (with the worker's environment, `GIT_TERMINAL_PROMPT=0` and ssh's `BatchMode`, 10 seconds each; a successful dry run warns that write permission remains unverified), and, for a GitHub origin, that `gh` there can push to it (`--local` skips both push checks); a problem prints its fix, such as the `git clone` command when box lacks the repository, and nothing is pushed or started. A lane with a `host` starts its workers there; `--host local` keeps one here. `--id` is as for `new` |
| `pitwall worktree lanes` | List the fleet lanes: small, normal and big, each with its preset and timebox (see [Fleet mode](usage.md#fleet-mode)) |
| `pitwall worktree rm <name> [--force] [--teardown]` | Remove a worktree and close its tab; with changes it lists them and stops unless `--force`. It also refuses while another tab uses the folder or a subfolder. Runs teardown first; a repo command needs confirmation on the caller's foreground terminal or `--teardown`, otherwise it is skipped with a notice. Failure keeps the worktree. `--force` prints the shared-folder warning and skips teardown. The branch stays |
| `pitwall worktree prune`              | Forget worktrees whose folder is gone, and list the ones under `.worktrees` that no tab uses |
| `pitwall fleet set [--session name] [--tab tab] [file\|-]` | Add or update tasks in a fleet plan from a JSON fleet map in file or on stdin: a list of ticket objects, one ticket object, or an object keyed by ticket. A row takes `ticket` (required, except in an object keyed by ticket), `title`, `stack`, `branch`, `base_branch`, `lane`, `driver`, `waits_for` (tickets, or objects with `Task` and an `Until` that overrides the row's) and `wait_until` (`pr`, `ci` or `merged`, the default). `"local": true` makes the task [local-only](usage.md#local-only-work). A row for an existing ticket replaces that task's plan fields and keeps its tab and outcome. An unknown preset, or a lane that is off or has no preset, is refused, as are waits on unknown tickets and cycles. The plan describes the work and does not launch it. `worktree new` does: `--lane` requests a lane, `--driver` with `--reason` optionally overrides its pick, and `--from` is needed only when the default base is wrong. Set a pull request's base in the forge. The plan belongs to the calling tab without `--tab`, which is required outside a pane (see [Fleet plans](usage.md#fleet-plans)) |
| `pitwall fleet ls [--session name] [--json]` | List the session's fleet plans: each orchestrator, its stacks, and its tasks with their stack, branch, base, lane, driver, `yes` under LOCAL for a local-only task, tab (or `queued`), what they wait for and title. The first line is the fleet view's scope, `all` or one `@tab`. Under **Overlaps** it lists each two workers of one orchestrator whose branches change the same files, committed or not: the files that would conflict on merge, then the ones they only share. `--json` has them in `overlaps`, a list of `owner`, `workers` (two of `tab`, `name`, `ticket`, `branch`), `files` and the `conflicts` among them. `[git] conflict_radar = false` leaves the list empty |
| `pitwall fleet choose [--session name] <tab>\|all` | Save which orchestrator the session's fleet view shows, or `all` for every one. Desktop windows showing that session switch their Scope menu to it whenever the saved choice changes; with no saved choice a window starts on All orchestrators. A pick in a window's menu holds there until the saved choice changes or the window switches session. The phone lists every lane |
| `pitwall fleet cast [--session name] [--tab tab] <agent>=<model>... \| --clear` | Set this cycle's model cast on the fleet plan (the calling tab's without `--tab`), or empty it with `--clear`; new plans start with an empty cast. Rejects unknown agents, unknown models and thinker mismatches |
| `pitwall fleet clear [--session name] [--tab tab]` | Drop a plan without closing its workers; the calling tab's without `--tab`. `set` and `clear` also take the `@id` of a closed orchestrator. Starting a task whose worker is open returns that tab. One whose worker tab closed is a conflict, and so is one bound to a missing tab with no recorded start. To go on with its branch, run `pitwall fleet fix`. To start it again, remove the task with a `fleetSet` carrying `RemoveTasks` through `pitwall api`, then add it back; the patch must leave a valid plan, so change any waits on that task in the same patch (see [fleetSet](web-protocol.md#fleetset-fleetchoose-and-fleetclear)) |
| `pitwall fleet ask [--session name] <worker>` | Ask a worker (by tab address, `@pane` or ticket) for its status by queuing `Where are you? End with DONE, BLOCKED or what is next.` on its agent pane through the normal delivery queue |
| `pitwall fleet fix [--session name] <worker> --review <file>\|- [--rejected text]... [--preset name] [--force]` | Start a fresh agent on a worker's worktree and branch for a review round, and print its tab's #. The worker is a tab address, `@pane` or ticket, and its tab may have closed. The first prompt has the original task, the last agent's report, the review, the diff stat and every approach rejected so far (see [Fix rounds](usage.md#fix-rounds)). `--preset` replaces the worker's own preset. Refuses a worker that is mid-turn without `--force`, a closed worker whose worktree is on another branch now, and a caller that does not own the worker. When the new agent cannot start, exits 1 and leaves the old one running |
| `pitwall fleet notes [ls] [--json]` | List the notes of the current folder's repository: number, date and text; `--json` adds `time`, the UTC time a note was added, unless an older pitwall added it. Every fleet worker's first prompt carries them (see [Fleet notes and claims](usage.md#fleet-notes-and-claims)) |
| `pitwall fleet notes add "<text>"` | Add a note: one line, at most 300 characters, 40 per repository. Refused in a fleet worker's pane, as are `rm` and `clear` |
| `pitwall fleet notes rm <number>` | Remove one note; the others keep their numbers |
| `pitwall fleet notes clear` | Remove every note |
| `pitwall fleet claim <name> [--from <n>] [--ticket <ID>] [--json]` | Take the next number of the repository's counter name and print it. Each number goes to one caller. `--from` sets a new counter's first number (1 without it) and raises a counter that is below n. The same `--ticket` asking again gets its number back |
| `pitwall fleet claim ls [--json]` | List the claimed numbers with their date and ticket |
| `pitwall fleet claim release <name> <number>` | Free a number for the next caller |
| `pitwall fleet retro [--session name] [--tab tab] [--since dur] [--no-agent] [--preset name] [--out file] [--json]` | Look back at the workers of a fleet plan, the calling tab's without `--tab`: role, model, preset, result, time to the first pull request, red CI commits, respawns, review rounds and the final report, secrets redacted and cut to 4,000 characters. Then one headless run of the orchestrator's agent on its cheapest model proposes at most five changes for the next run. `--preset` runs that preset's agent, model, effort and environment instead, without its other flags; only Claude Code and Codex can run without a shell. `--no-agent` prints the facts alone. `--since 6h` leaves out workers that started earlier. `--out` writes the result to a file, replacing it. It applies nothing. When the agent fails, the facts still print with the reason and the exit code is 0; it is 1 when pitwall could not collect the facts, an argument is wrong or the file cannot be written (see [Fleet retro](usage.md#fleet-retro)) |
| `pitwall race start <name> --check "<command>" (--lower\|--higher) [--runs 7] [--from ref] [--preset name \| --as agent] -- "<shared brief>" "<direction 1>" "<direction 2>" ["<3>" ["<4>"]]` | Start a worker per direction on branches `<name>-1`, `<name>-2`, ..., all from the one commit `--from` names (the default branch's without it), through `worktree new --as`. `--as` names the role, `engineer` by default; `--preset` runs the engineer on that preset. The check's score is the last line of its stdout that is only a number, and `--lower` or `--higher` says which way is better. Prints each worker's tab, branch and direction. When one can't start, the others still do; it lists the ones that started, deletes nothing and exits 1 (see [Races](usage.md#races)) |
| `pitwall race score <name> [--runs N] [--timeout 10m] [--json]` | Run the check recorded at the start on the base and each branch in turn, `N` times each (the start's `--runs` without it), and print the median, the spread, the change against the base and a verdict per branch. A win takes at least 5 runs each; use 10 for a noisy check. No winner exits 0. Exits 1 when a branch's worktree has uncommitted files, another race is being scored on the machine, or the base fails the check. `--timeout` limits each run |
| `pitwall race ls [--json]` | List this repository's races: name, which way is better, runs, base commit, branches, start and check |
| `pitwall agents ls [--json]` | List each named agent with its source file, cast pick, effort, reason and loaded skills (see [Named agents](usage.md#named-agents)) |
| `pitwall agents why <agent> [--author model]` | Print the full model ranking for `agent`: each model's per-axis score multiplied by weight, total score, the chosen pick and why each left-out model was excluded |
| `pitwall models [--sources]` | Print every shipped model's scores per axis (`intel`, `ui_taste`, `writing`, `cost`), marking user overrides and disabled families; `--sources` also prints the evidence boards behind each score |
| `pitwall completion bash` / `zsh` / `fish` | Print a completion script for pitwall's commands, e.g. `source <(pitwall completion bash)` or `pitwall completion fish \| source` |
| `pitwall queue ls` / `add [--issue n] [--preset name] [--model model] [--at HH:MM] [--every duration] [dir] -- cmd...` / `rm <n>` | List, add to or take from the session's task queue (see [Tasks](usage.md#tasks-and-the-queue)) |
| `pitwall chat new [--provider ID] [--model M] [--effort E] [--mode M] [--dir D \| --worktree NAME [--base B] \| --branch B] [--name N] [-- prompt]` | Open a [chat](#chats) in a tab of its own, send the prompt, and print the chat's id |
| `pitwall chat providers [--json]` | List the daemon's managed providers, including [configured ACP agents](acp.md) |
| `pitwall chat ls [--json]`            | List the session's chats: tab #, id, provider, state, pending answers, title |
| `pitwall chat send <chat> [--steer\|--queue] -- text` | Start a turn, or queue the text behind the running one; `--steer` adds it to the running turn where the agent can, `--queue` always queues |
| `pitwall chat approve <chat> [<request>] allow\|allow-session\|deny [--reason R]` | Answer a pending approval, the only one without a request id; refused inside a pitwall pane |
| `pitwall chat interrupt <chat>`       | Stop the running turn; queued messages wait for the next send |
| `pitwall chat set <chat> [--model M] [--effort E] [--mode M]` | Change the chat's model, effort or permission mode |
| `pitwall chat read <chat> [--json]`   | Print the transcript: prompts, replies, a line per tool call, and pending approvals with their ids; `--json` prints the snapshot |
| `pitwall chat wait <chat> [--until done\|blocked] [--timeout D]` | Block until the chat's turn ends or it waits on an answer; exit codes as `pitwall wait` |
| `pitwall chat fork <chat> <turn> [--worktree NAME]` | Open a new chat that continues from the end of a turn (its id, or its number from 1), through the agent's own fork, beside the chat or in a new worktree made from its branch; print the new chat's id. The chat does not change |
| `pitwall chat rewind <chat> <turn> [--keep-files \| --stash]` | Drop the turn and every turn after it: the files go back to the turn's checkpoint, and the agent continues from the turn before. It refuses as Undo turn refuses (HEAD moved, a file in the way), while another agent works in the repository, and while files changed after the agent's last turn; `--stash` keeps those in the backup commit the rewind names, `--keep-files` leaves the files alone |
| `pitwall chat archive <chat>`         | Close the chat and its tab, as `pitwall kill` does |
| `pitwall hooks install` / `uninstall` | Add or remove agent hooks (`--dry-run` to preview; `install --statusline`, see [Hooks](hooks.md#plan-limits)) |
| `pitwall report-agent --name LABEL [--state working\|blocked\|done\|idle] [--message TEXT] [--no-resume\|--release] [-- cmd...]` | Report this pane's agent identity, state and resume command; see [Add pitwall support to your agent](agent-report.md) |
| `pitwall doctor`                      | Check that the `pitwall` on PATH is this one, the daemon runs this version, each installed agent's hooks and skill are in place, the installed guarded agents have their hook, extension or plugin, and the config loads, with an `info` line for an installed Claude Code or Codex that is not on PATH or has no login, and one that says whether the [secrets rule](usage.md#the-secrets-rule) is on; prints `ok`, `FAIL` or `info` per check, with the fix under each FAIL, and exits 1 on a FAIL. It changes nothing |
| `pitwall status working\|blocked\|done\|error\|idle [--app NAME] [--progress N] [--message TEXT]` | Report a script's or build's state to its pane, as OSC 7501 does; see [Programs and scripts](agent-report.md#programs-and-scripts) |
| `pitwall statusline [cmd]`            | Claude Code's status line: save its plan limits, then run `cmd` |
| `pitwall logs [-f]`                   | Print the log paths; `-f` follows both logs (see [Logs](troubleshooting.md#logs)) |
| `pitwall snapshots [restore <name>]`  | List the snapshots of your saved tabs, or stop the daemon and put one back (see [Snapshots](state.md#snapshots)) |
| `pitwall remote pair` / `devices` / `revoke` / `tailscale on\|off\|status` | Pair a phone, list or unpair paired phones, or manage built-in Tailscale (tsnet) for the phone page (see [Phone](phone.md)) |
| `pitwall browser <cmd>`               | Check, open, import bookmarks into or reset a [browser profile](#browser-profiles) |
| `pitwall open-page <url>`             | Open a page in the browser of the machine whose window shows this pane, else with this machine's opener, whose exit code it returns. Panes on Linux and macOS run it as `BROWSER`; see [remote](remote.md) |
| `pitwall web open`                    | Open the web client (`[web] bundle`) in the default browser, with a link that works once, within a minute (see [Web client](remote.md#web-client)) |
| `pitwall web token --rotate`          | Give local web clients a new token in `web.json`; the old one stops working at once (see [Web protocol](web-protocol.md#connection)) |
| `pitwall web token --grant git.write` / `--revoke git.write` | Add a second token to `web.json` that may also commit, push and open pull requests, or take it away (see [Git](web-protocol.md#git)) |
| `pitwall web token --grant fleet.act` / `--revoke fleet.act` | Add another token to `web.json` that may also answer workers, start, move and remove queued tasks, and respawn a worker as another preset, or take it away (see [Acting on the fleet](web-protocol.md#fleet-act)) |
| `pitwall web token --grant ignored.files` / `--revoke ignored.files` | Add a token to `web.json` that, together with the git.write one, may add files to a repo it clones, or take it away (see [Files git ignores](web-protocol.md#clone-files)) |
| `pitwall web token --grant accounts.write` / `--revoke accounts.write` | Add a token to `web.json` that may add and remove named accounts, or take it away (see [Accounts](web-protocol.md#accounts)) |
| `pitwall web token --grant agent.requests` / `--revoke agent.requests` | Add a token to `web.json` that may answer what a chat's agent asks for, secrets included, or take it away (see [Other scopes](web-protocol.md#scopes)) |
| `pitwall codemode --config FILE [--timeout 30s]` | [Run Code Mode](#code-mode) as an MCP server on stdio |
| `pitwall tmux-shim -- <cmd...>` | Run a command with tmux calls mapped to split panes in its tab; see [Claude Code agent teams](usage.md#claude-code-agent-teams) |
| `pitwall --version`                   | Print the version                                             |

`new --model ID` and `queue add --model ID` pass `--model ID` to the agent,
or `-m ID` to Codex. Put the option before `--`. Omit it to keep the agent's
or preset's model; use `--model default` to pass no model flag.

A name is a tab's `#` from `pitwall ls` (`3` or `#3`), its `id` from
`pitwall ls --json`, else its title. A
title matches exactly first, then by a unique prefix, so
`pitwall attach fix` finds the tab titled `fix login redirects`. Numbers
count within the session, and detached tabs come after the ones the sidebar
shows. A session is named in full or by a unique prefix. A pane is
`TAB.N`, the tab's Nth pane in layout order (`3.2`, `#3.2`,
`review.2`), or `@` and its `id` from `pitwall ls --json`, which stays
valid while tabs move; a tab alone is its main pane. In a pane, `read`,
`send`, `prompt`, `wait` and `kill` also take `box:3`, or `#box:3` as `new
--host` prints it, for tab 3 of the session's part on box, and look up an
`@id` this machine lacks on the session's hosts (see
[Workers on another machine](remote.md#workers-on-another-machine)).

```sh
pitwall session new billing -d ~/src/billing   # a background session
pitwall new -s billing -n api -d               # a tab in it
pitwall ls -s billing
pitwall session attach billing                 # open a window on it
```

## Explaining agent detection

```sh
pitwall agent explain '#3.2'
pitwall agent explain -s main @pane-id --json
pitwall agent explain --file screen.txt --provider codex --json
```

The live command reads the running daemon without sending input or changing
the pane. Its top-level provider, state and rule describe the daemon's
decision. `screen` gives the screen classification separately, since hooks
can own the state even when the screen matches another state. Screen-driven
decisions keep the trace from the poll that chose the state. Hook-driven
decisions evaluate the current screen for comparison. `process` gives the
foreground process group, command name and detected provider, without
arguments. `hook` gives the last state a hook reported and its age, including
after the agent leaves the foreground. Hook history starts with this daemon
and does not survive a restart.

`--file` needs no daemon. The dump can contain plain text or terminal escape
sequences. Pitwall infers the provider from a file name such as
`codex-working.txt`; pass `--provider` when the name does not identify one.
Providers are `claude`, `codex`, `pi`, `omp`, `gemini`, `opencode`,
`cursor`, `amp`, `aider` and `antigravity`. A live `--provider` supplies only a missing
screen provider; it does not override the daemon's decision.

Each screen trace names the deciding pattern and its matched line, then
lists the checks reached by the detector, including unsuccessful checks.
Checks stop where the detector stops. Detection reads the last 12 non-empty
screen rows. `no-screen-match` means that no checked rule matches;
`no-screen-rules` means that the provider has no screen rules. A blank state
prints as `none` in text. A live rule such as `hook`, `screen-moving`,
`screen-still` or `settle-still` explains a decision beyond one screen
pattern. `daemon-activity` means another activity source owns the state,
or the daemon has no saved detection evidence for it.

`--json` returns an object with `schema_version: 1` and these stable fields:

| Field                               | Value                                                                                                                    |
| ----------------------------------- | ------------------------------------------------------------------------------------------------------------------------ |
| `pane`                              | Pane id, or `""` for a file                                                                                              |
| `provider`, `state`, `rule`         | Final decision; an empty state is `""`                                                                                   |
| `screen`                            | `provider`, `state`, `rule`, `matched` and `checks`                                                                      |
| `screen.checks[]`, `screen.matched` | `name`, `pattern`, `matched` and `line`; an unmatched check has an empty line; `matched` is null when no pattern decides |
| `process`                           | `foreground`, `provider`, `comm`, or null for a file or an unavailable process reader                                    |
| `hook`                              | `provider`, `state`, `at` as an RFC 3339 timestamp, and `age_ms`, or null when no state hook is known                    |

Review matched lines for private text before sharing a bug report.

## Driving tabs from agents and scripts

`new -- cmd`, `wait` and `ls --json` let an agent or a shell script start an
agent or a command in a tab you can watch and take over, then wait for it.
`split`, `prompt`, `send` and `read` let one agent open another next to
it and discuss a plan, in turns it drives or with messages both ways.
`review` has the other agent review a tab's changes and send its findings
back.
[docs/agent-skill.md](agent-skill.md) is a page to hand an agent: the
states, exit codes and recipes. On Linux a program can do the same without
the CLI, in JSON lines over `$PITWALL_SOCKET`: see
[Scripts without the CLI](agent-skill.md#scripts-without-the-cli).

```sh
tab=$(pitwall new -n review -d -- codex "review origin/main..HEAD; write SHIP or HOLD to review.txt")
pitwall wait "$tab" --until done --timeout 20m   # 0 done, 2 blocked, 3 exited, 124 timed out
pitwall ls --json | jq '.[] | {n, title, state, question}'
```

Give the agent its whole task as the prompt argument, or prompt it once it
runs: `prompt` types only into an agent that reports through hooks and is
idle or done, and never answers a permission prompt. A command tab's pane, and its exit code, last until you
close it, across daemon restarts too. A restart keeps the exit code but not
the output, resumes an agent with a known session, and does not run any
other unfinished command again: its exit code shows as unknown. Any process running as you can reach the
daemon's socket, so these commands give nothing a local process did not
already have.

## Chats

A chat is an agent that pitwall drives over the agent's own protocol (Claude
Code's stream-json, Codex's app-server) instead of a terminal. Each chat has
a tab of its own with no panes, which the window draws as
[the desktop chat](chat.md). `pitwall ls` lists chat tabs in a section after
the other tabs. A chat is named by its id, a unique prefix of it, or its
tab (`#N` or its title).

```sh
id=$(pitwall chat new --provider codex -- "fix the failing test")
pitwall chat wait "$id" --timeout 20m   # 0 done, 2 waiting on an approval, 124 timed out
pitwall chat read "$id"
pitwall chat approve "$id" allow        # the only pending approval
```

For now chats live in the daemon's memory: a daemon restart closes them and
their tabs. An older window or CLI, from before chats, does not see chat tabs.
[managed-sessions.md](managed-sessions.md) is the design.

## Browser profiles

Run these commands in the tab's folder or pass that folder as `dir`.
Each folder, including each worktree, gets a separate Chromium profile.
Paths that resolve to the same folder share a profile. Pitwall stores it
under `browser/<SHA-256 of the absolute folder path>` in its state directory
with permissions `0700` on Unix.

- `pitwall browser status [dir]` prints the profile path, size in bytes
  and the live DevTools WebSocket URL or `stopped`.
- `pitwall browser open [dir] [url]` opens an HTTP or HTTPS page or a blank
  tab and prints the WebSocket URL. Run it again to open a foreground tab
  in the same browser. Sign in here for [Capture to chat](chat.md#servers).
  The debugging port listens on `127.0.0.1`. Local clients can control this
  browser and read its pages. Pitwall bypasses the desktop keyring for
  these profiles. If a development build saved cookies with the keyring,
  sign in again. Use test accounts and close the browser when finished.
- `pitwall browser import --from chrome|chromium|brave|edge|firefox [dir]`
  seeds a new profile with bookmarks. Run it before the first capture or
  open. For Chromium browsers it reads the default profile's Bookmarks file.
  For Firefox, save a JSON backup from the bookmarks library as
  `~/Downloads/bookmarks.json`. Pitwall places its HTTP and HTTPS links on
  the bookmarks bar without their folders. The backup limit is 16 MiB.
  Import leaves the source alone, skips passwords and cookies, and refuses to replace an existing profile.
- `pitwall browser reset [dir]` deletes all browser data for that folder.
  Close the project browser first. Reset cannot be undone.

Concurrent captures for the same folder wait for one another. The
`[browser]` setting `persistent_profile = false` affects captures only.
It leaves saved profiles and explicit browser commands available.

## Code Mode

Run `pitwall codemode --config /work/upstreams.json` to expose one MCP tool,
`execute`. Pitwall starts each command in the file, reads its tool schemas
and includes TypeScript-style signatures in the tool description. Use a
separate file for upstream servers. Including the proxy itself starts a
recursive chain of processes.

For example, if your issue tracker provides a stdio server, put its command
and arguments in `/work/upstreams.json`.

```json
{"mcpServers":{"issues":{"command":"/work/bin/issue-server","args":["stdio"]}}}
```

Register the proxy in the client you use. For Claude Code, add this entry
to the project's `.mcp.json`.

```json
{"mcpServers":{"codemode":{"command":"pitwall","args":["codemode","--config","/work/upstreams.json"]}}}
```

For Codex, add this table to the trusted project's `.codex/config.toml`.

```toml
[mcp_servers.codemode]
command = "pitwall"
args = ["codemode", "--config", "/work/upstreams.json"]
```

For Antigravity CLI, register the same command with `agy`.

```sh
agy mcp add codemode -- pitwall codemode --config /work/upstreams.json
```

Pass a JavaScript function body as `execute`'s `code` string. Calls run
synchronously and return the server's `structuredContent` or its `content`
array. For a server whose `list` returns an `items` array, a script could be

```js
const open = mcp.issues.list({}).items.filter(item => item.open)
return open.slice(0, 5).map(item => mcp.issues.get({id: item.id}))
```

Each script gets a fresh interpreter without filesystem, network or
process APIs. **Only configure trusted commands.** Upstream commands inherit
your environment and permissions. A script can use every tool they expose.
The proxy enforces 50 calls, 65,536 bytes of JSON output, 256 MiB of
interpreter heap and 64 MiB of interpreter stack per script. On Linux and
Windows the operating system also refuses the interpreter more than 512 MiB
beyond its start, so one large allocation fails at once. The interpreter
starts with an empty environment. Use `--timeout 10s` to change the
30-second deadline.

A failed script returns `isError: true` and JSON text with `error` and
`message` fields. A `tools/call` that is not `execute` with a `code` string
gets JSON-RPC error `-32602` instead. A tool call that fails, including a
server that cannot be restarted after it exits, throws an error the script
can catch. A server that fails to start is logged on stderr and left out of
the catalog; the other servers still work.
