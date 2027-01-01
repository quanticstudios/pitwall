# Changelog

Releases are `v0.2.0`, `v0.2.1`, ...: each release bumps the patch number
and becomes the latest release on GitHub, which is what the installers take.
A new minor, such as `v0.2.0`, starts only when you pass its version.
Before them came `v0.1.1` to `v0.1.15`, `v0.1.0-beta.1` to
`v0.1.0-beta.18`, `v0.1.0-alpha.1` to `v0.1.0-alpha.24`, and the `v0.0.N`
tags. A release is a git tag on `main`; `scripts/install.sh` stamps the
binary with `git describe`, and `pitwall --version` prints it.

Changes land with their notes in a file of their own under `changes/`, such
as `changes/ENG-4028.md`. To cut a release from an up-to-date, clean `main`,
run `sh scripts/release.sh`. It joins the lines under `## Unreleased`, if
there are any, and every `changes/*.md`, in name order, into a section named
for the next patch of the newest release, such as `## v0.2.1` after `v0.2.0`,
or for the version you pass. It deletes those files and opens a
`Release v0.2.N` pull request. Once that merges, `git pull --ff-only` and
run `sh scripts/release.sh --tag`. It tags the release commit on `main` and
pushes the tag once, which starts the release build. It then waits for the
GitHub release, builds the arm64 APK from the tag and attaches
`pitwall-phone.apk`. The signing key stays in the main checkout's
`dist/android/debug.keystore`, or at `PITWALL_APK_KEY`; it never goes to CI.
Without that key or the Android SDK/NDK, tagging still succeeds and prints
the retry command, `sh scripts/apk-release.sh vX.Y.Z`. Either release step
takes `--dry-run`.

## v0.6.19

- Phone app: drag a machine by the grip in Settings to reorder your machines. Every list in the app follows that order.
- Phone app: Agents lists the agents you opened, like the desktop's inbox, instead of every worker too. A worker that waits on you still gets its own card, and search finds them all.

## v0.6.18

- Crew keeps a worker after its tab closes. One that finished stays in Landed today, and a planned one that closed too early goes back to Queued and says how it ended, such as `blocked, tab closed 3m`. Before, both vanished, even while other tasks waited for them. Workers closed before this update stay out.
- In Crew, a worker that ended with DONE moves to Landed today, also when it wrote a report first. Before, it stayed in In flight as `reported`.
- In Crew and the fleet view, a queued task no longer says it waits for a task whose pull request merged.
- Crew folds planned tasks nobody has started into one line, such as `15 waiting to start`, that opens on a click. The number on the Crew tab counts only agents that work or need you.
- A worker started again on a planned task's branch takes that task over, so Crew shows its ticket and title. Before, it had only its terminal's title, and tasks went on waiting for the closed tab.
- Parliament is a second way to ask your council. The same seats take roles: separate proposals, one case against, a check of disputed facts against your files, a short debate and one Speaker's ruling, shown with the strongest objection to it. Turn it on in Settings under Council, then pick Parliament in Convene or run `pitwall council --parliament`. A run takes 7 to 18 agent turns, so it is off by default. Council works as before.

## v0.6.17

- Local web clients can read and answer the question of a fleet worker in a plain tab, list, start, reorder and remove queued tasks, and respawn a worker as another preset. This is off by default: `pitwall web token --grant fleet.act` adds the token that may, and `--revoke fleet.act` takes it away. Tokens you already have gain nothing.
- A web client that sends the same answer to a worker twice no longer answers again when the question looks as it did before, for example after a box was ticked and cleared.
- Web protocol: a fleet worker's lane now has `CISent` and `CISentAt` (how often pitwall sent it failed checks, and when last), `History` (its newest 50 state changes) and `SignOff` (a design that waits for you, with its summary and file names). A list that was cut says so.
- Web protocol: `readFleetMessages` reads one worker's newest messages, redacted.
- Web protocol: `fleetSignOff` gives a design the go or sends it back, with a comment. It needs the `fleet.act` scope, and an answer to a design that changed since is refused.
- A note you type on a design's sign-off form now reaches the next agent too when you click Build it, and the field is named Note for the agent. Before, pitwall dropped it.
- The agent of a New task chat can ask you for a secret, a link, a handoff to another agent or feedback with `pitwall request`, and a web client can show the card and answer it. A secret goes to one command and stays out of the transcript, the logs and saved state. Off until you run `pitwall web token --grant agent.requests`.
- A web client can list the files git ignores in a project and bring the ones you pick, such as `.env`, when it clones the project to another machine. The machine that gets them checks every path, follows no link and never writes over a file. Off until you run `pitwall web token --grant ignored.files`.
- A web client can list your named Claude and Codex accounts and, after `pitwall web token --grant accounts.write`, add and remove them, each with a sign-in folder of its own. You sign in with the provider's own command; pitwall never opens what is in the folder.
- A web client can show the public registry of ACP agents. pitwall installs none of them.
- An answer to an agent's request card, such as a secret, now reaches only the request you saw. Before, an agent could close a card and open another with the same ID and a different command, and the second command got the answer.
- The phone shows a /skill or /command as a purple chip, as the desktop does, while you type it and in the messages you sent.
- In the message box, a chip no longer hides the cursor right after it or inside it.
- Stage chains: each later stage's first prompt now quotes the task the first stage got. A reviewer can check the work against the ticket, and the last stage sees a rule such as "don't open a pull request". Before, it got only the previous stage's report, so it could open a pull request you had ruled out.

## v0.6.16

- The phone app draws each frame with a half to a quarter of the graphics work, so opening chats, scrolling, menus and typing run smoother.
- Opening a chat on the phone no longer stutters: its text comes in once the slide has ended, and a chat you opened before shows its text at once.
- On the phone, a letter typed right after Enter no longer lands on the line above, and quick taps on Backspace all count.
- Picking a skill from the / menu on the phone while the keyboard is still on the word now picks it, with no new line or leftover letters.
- Typing on the phone no longer loses the word you are on or puts letters in the wrong place, when you edit a long message or touch the screen while typing.

## v0.6.15

- On the phone, only agents that need you or have stopped have a ring around their icon, and it is thinner. A working agent has a small pulsing dot next to Working instead of a spinning ring, as in the desktop sidebar.
- The phone's button that shows a tab's workers sits at the right edge of the row and takes taps across the row's whole height.
- On the phone, workers, groups, Crew lanes and reports slide open and shut, and their arrows turn. Menus, the search box, the offline line, new request cards and a tab's Allow and Deny ease in, and Settings slides in like a chat.
- The phone's spinners and pulsing dots move at 60 frames a second instead of 30, and a frame of a long list takes a third less time to prepare.
- The phone app's Machines screen is now called Settings, as it also has the updates and the app's version.

## v0.6.14

- The phone app slides into a chat, a file or a terminal screen, and you can drag back out from the left edge.
- The phone app's Agents, Tabs and Usage screens have a one-row header, so the list starts higher up, and one dock at the bottom with the three tabs and a round button that starts an agent. It takes the place of the prompt box.
- A tab's row on the phone says its state in words before the branch, or the command it wants to run, with Allow and Deny under it.
- At the largest text sizes the phone's lists wrap names and grow buttons, so nothing is cut off.
- The phone's Agents list shows each command in its own box, and a ring around each icon tells working, waiting, stopped and done apart.
- Allow turns green and the card folds away at once. If the answer does not get through, the card comes back and says why.
- Swiped cards follow your finger and leave at its speed, and stopped agents have a Reply button that opens their chat.
- The phone app's chat header is one line under the title: the state, how long the turn has run and the machine. When a turn ends, its ring closes into a check.
- In a phone chat, a message you send rises into place, and tool rows slide open and shut. The row you tap stays where it is on the screen.
- Latest message is in the phone chat's menu while you are scrolled up.
- In the phone app, the message box is one row until you tap it, then it opens to show its tools.
- In the phone app, an approval, a plan or a question takes the message box's place, and a long command or plan scrolls inside its card.
- In the phone app, "Deny and tell it why" opens a field and sends your reason with the denial, for agents that read one.
- The phone app's model picker, sessions, Crew and New tab are bottom sheets you can drag, flick or tap away.
- The phone's model picker marks the model a chat runs on, also when new chats can no longer pick it.
- New tab on the phone opens over the list and keeps what you typed when you close it.
- The phone app's Usage tab warns first about a plan limit that runs out before it resets or is over 90% used, and says when it resets.
- The Usage tab lists the fullest limit first. A tick on each bar shows where even use would be by now.
- Short notes, such as "Copied the link.", sit just above the phone app's bottom controls and leave sooner.
- The phone app gives a light vibration under your finger, when touch feedback is on in Android's settings.
- The phone app stops its animations when Android's animations are off.

## v0.6.13

- Pitwall refuses a queued message, or an edit, removal or move in the queue, when it cannot save it, for example on a full disk, and says why. Before, it accepted the message and a restart lost it.
- A chat Pitwall cannot save says so in the chat, and Pitwall saves it by itself once there is space again.
- With several Codex tabs open, workers, councils and messages a Codex starts attach to its own tab, not to the Codex tab opened first. The note a Codex session gets about where it runs names its own tab too.
- A council started from a split tab gives its verdict to the agent that asked, not to the tab's first agent.
- Files a Codex agent links in its reply show as a link with the file's name, not as raw `:codex-file-citation{…}` text.
- The agent panel on the right opens and closes for each tab on its own, and every tab keeps its choice across restarts. Ctrl+Shift+L, the panel button and Crew opening by itself change only the tab you are in.
- Crew no longer keeps finished work as queued. When a commit whose subject starts with a planned task's ticket reaches the default branch, the task leaves the queue, also when no worker tab ran it.
- A long queue in Crew shows its first five tasks, with **Show N more** for the rest.
- Settings, Appearance, Sidebar has a Ports switch. Turn it off to hide dev server ports, such as `:3010`, on the tab rows.

## v0.6.12

- `/secret` in the chat composer gives Claude Code, Codex or Antigravity a password, key or token as a private file. The message carries its name and path, never the value, and the file goes when the tab closes or after 24 hours.
- Pasting a known kind of key into a chat, such as a GitHub token, keeps it out of the draft and offers **Save as secret** or **Paste as text**.
- A file link in a chat, or a Ctrl+click on a path in a pane, opens any text file over the chat at the linked line, with line numbers and syntax colors. Escape returns to the chat as it was.
- Files of a tab on another machine open too, read by the daemon there. Update pitwall on that machine first.
- The markdown reader can show a file's source, and a link with a line number opens it there.
- A page a command opens in a pane on another machine, as `gh auth login --web` or a dev server's `--open` do, opens in the browser here. The first page from a host asks, with the full URL, Allow, Deny and Remember; `[host_pages]` in config.toml and Settings, Terminal, Machines keep the answer.
- Panes on Linux and macOS get a `BROWSER` that runs `pitwall open-page`, unless you or a preset set one. On this machine, `pitwall open-page` uses the system opener.
- An automation can run a shell command first with `check = "<command>"` and start its agent only when the command exits 0 with output. `{{check}}` in the prompt holds that output, and `check_timeout` (30s by default, up to 5m) ends a slow check. `pitwall automations ls` shows when each check last ran and how it ended.
- The Android app checks connections on wake, reconnects after network changes and uses the last verified IP when DNS stalls. Machines now offers a connection log.
- Pitwall refuses to start a second daemon on the same state folder, even with a different socket. The message names the folder, process ID and socket.

## v0.6.11

- Fixed a chat that stopped partway through a long answer until the answer was done, as after a look at the terminal or once Codex drew a table. What scrolled by unread shows as "…" until the whole answer lands.
- A chat opened in the middle of a long answer now shows it as it is written.

## v0.6.10

- Fixed an empty chat for a Codex tab opened in a folder where another Codex tab already runs.
- Workers that finish one after the other now share one card in their orchestrator's chat, on the desktop and the phone: a count such as "1 Blocked, 6 Done", then a row for each worker. A click on a row opens that worker.
- A worker's report line now starts with what it did. "Status: finished and committed as ..." is skipped when the report says more.

## v0.6.9

- When a new orchestrator takes over a closed one's workers with `pitwall adopt`, it takes the fleet plan too. Before, Crew listed tasks that already had a worker as **Queued**, and they stayed after the workers closed.
- The pitwall skill tells agents to run `pitwall fleet clear` when you stop a fleet, so tasks that never started leave Crew.
- Your answers to Codex's questions show in the chat as an **Answered** line that opens to the question, instead of raw tagged JSON.
- **Done** and **PR open** in the sidebar are notifications now: they go once you open the tab, and stay gone after a restart. The pull request number stays.
- Tasks an earlier `pitwall adopt` left as **Queued** in Crew, although a worker had run them, go once the updated daemon starts.
- The phone page and the Android app drop **Done** and **PR open** from a tab once you have looked at it, as the sidebar does. Opening the chat on the phone counts, for the sidebar too.

## v0.6.8

- Add `--local` to `pitwall worktree new`, `"local": true` to a `pitwall fleet set` row and `local` to `worktreeNew`: the worker, its later stages, respawns and fix rounds are told to commit on the branch and not to push or open a pull request, and one that ends with commits reads as done. `pitwall race start` uses it for its workers (ENG-4029)
- Settings, Agent errors records the calls your hooks refused, grouped by hook and reason, for Claude Code, Codex and Gemini CLI, and has a picker for one kind of error (ENG-4030)
- A command that exits 1 because its last part, such as `grep`, `ls` or `[ -f x ]`, found nothing is marked quiet and no longer counts in the Agent errors total (ENG-4030)
- Merge when green, next to Merge PR in a tab's menu, in the palette and on the phone, merges the tab's pull request once every check on its last commit passed. It is off by default, only you can turn it on, and it waits whenever GitHub's answer is unclear, while a stage chain runs, and after a review sent the work back, until one passes. (ENG-4031)
- `[git] merge_bypass_approval`, off by default, lets Merge when green bypass a missing approval and nothing else. (ENG-4031)
- A reviewer's verdict line can have more text after it, such as `Verdict: FIX, two blocking findings` (ENG-4044)
- A reviewer that ends without a readable verdict no longer counts as SHIP: the chain stops, the tab says that the verdict is missing, and the orchestrator is told once (ENG-4044)
- The next stage gets up to 32 KiB of the report, up from 6,000 bytes. When its prompt or a fix round's cuts a report or a review, the prompt names the file with all of it. `pitwall read` keeps 200,000 characters of a reply, up from 16,000 (ENG-4044)
- Messages queued for a worker whose stage ends, or that a fix round or respawn replaces, go into the first prompt of the agent that takes over. The sender is told when one does not fit there (ENG-4044)
- `pitwall wait --until done` on a reviewer that gave no verdict exits 2, as for any blocked tab (ENG-4044)
- Only the pane pitwall started for a stage can end it, so an agent split beside a worker no longer can. That holds over a daemon restart too. When that pane is gone, a `DONE` from another agent in the tab stops the stage as `pane unknown` until you respawn it or run `pitwall fleet fix` (ENG-4044)
- A designer sign-off that a restart finds without its pane ends and keeps its design spec, so `pitwall fleet fix` can run the stage again. An agent that `tmux respawn-pane` starts in a stage's pane does not count as that stage (ENG-4044)
- Chats: a background command that Claude runs in a chat shows its output while it runs, not only the line that says it started. The call keeps the newest 64 KB. (ENG-4049)
- Chats: the last output of a background command is kept when you switch provider or the chat closes, and when another command's output file is slow to read. (ENG-4053)
- Chats: a background command you stop no longer shows as running again for a moment, and output written over the old text in the same file shows. (ENG-4053)
- Windows: a chat reads a background command's output only from a file that you own. (ENG-4053)
- Chats: a background command that finishes just as you stop it shows as completed, not stopped. (ENG-4058)
- Chats: a new command that has the call ID of an ended background command shows as running, and you can stop it. (ENG-4058)
- Phone and browser: a chat you just opened no longer misses what the agent wrote while it was opening. Before, that text could stay away until the agent's next change. (ENG-4060)
- The sidebar's port and worker count are quiet text now, with no blue pill, so tab names and statuses stand out. Both brighten under the pointer and click as before.
- Upgrading from v0.6.7 refreshes the installed pitwall agent skill again when you have not edited it.

## v0.6.7

- `pitwall fleet retro` looks back at a fleet plan: each worker's red CI commits, respawns, time to the first pull request, result and final report, closed tabs included, then at most five proposals for the next run from one headless agent without a shell. It applies none of them, and `--no-agent` prints the facts alone. (ENG-4027)
- When a finished worker's tab closes after a daemon restart, `pitwall read @<pane-id>` says its reply is gone instead of printing the terminal's text, and `pitwall wait --children --done-line` prints `no-done-line` for it. Agents without a final-message hook (Cursor CLI, Amp, Aider) keep the screen text. (ENG-4027)
- Fleet: `pitwall fleet fix <worker|ticket> --review <file|->` starts a fresh agent on a worker's branch with the task, the last report, the review, the diff stat and every approach rejected so far, also after the worker's tab closed. (ENG-4024)
- `pitwall race start|score|ls`: start two to four workers on one measurable problem from the same commit, each with its own direction, then run your check on the base and every branch in turn and see whether one clearly won. (ENG-4026)
- Web: `mergePR` with `deleteBranch: true` deletes the merged branch from the base repository on Linux, by a push that deletes it only while it is still at the merged commit, so a push made after the merge is never lost. It keeps the branch of a queued merge, a fork, the default branch and a branch other open pull requests are based on or come from, and answers `branchDeleted`, `branchKept` or `branchUnknown`. Servers that serve it list `deleteBranch` in `welcome.capabilities`. (ENG-3971)
- A web client with the git.write token can clone a repo into a chat's trusted repo top again, on Linux (`gitClone`). git clones into a private folder under pitwall's state folder, and the clone moves into place with one no-replace rename through folder handles, so an agent in the tab cannot redirect where git writes. A destination on another file system, or on another bind mount of the same one, gets a copy made through handles and renamed into place, and a copy a stopped daemon left is removed at the next start only if it is still the folder pitwall made. git runs in a session of its own, so ssh and credential helpers have no terminal to prompt on. ssh clones use your own `core.sshCommand` with `-o BatchMode=yes` added. macOS and Windows still answer `unsupported`.
- `pitwall codemode`: a script that runs the interpreter out of memory gets `MemoryLimitExceeded` as soon as the runtime reports it. The proxy used to wait for the interpreter to exit, and on Windows that exit can hang once the job's commit limit is used up, so the script waited out its whole deadline and got `Timeout`. (ENG-4005)
- Flow: a subagent's file that appears after the subagent ended counts only if it was written within the look, judged by the file's mtime rather than by when a poll ran, and a poll that catches the file created but not yet written no longer counts as its read, so its lines still show. This fixes the Windows `TestLateChildFile` flake. (ENG-4006)
- Web: `mergePR` with `deleteBranch: true` keeps the branch while another tab is on it, in the same folder or another clone, and while the tab's branch has commits past the merged head, and says why in `branchKept`. (ENG-4004)
- Web worktree removal: a removal interrupted by a restart, whose trash or tree cannot be opened, stays `removing` and is retried at the next start instead of turning `lost`. The daily size of a trashed tree counts the entries below it, not the tree itself, checks it is the tree pitwall moved, and keeps the last good measure when part of the tree cannot be read; a measure time in the future no longer postpones the next one. The removal preview no longer lists a file as changed when only its executable bit differs under `core.fileMode=false`, or when only git's line-end conversion separates it from the index. (ENG-3996)
- Web worktree removal: the removal check lists a file as changed, so removal needs force, when its raw bytes match the index but git would convert them (a filter, `ident`, `working-tree-encoding` or a line-end attribute), when it grew or was rewritten while pitwall read it, when a folder above it is now a link, and when a submodule's folder is gone, is not a folder or is not empty. (ENG-4011)
- `pitwall codemode`: on Linux, a script that fills the interpreter's memory gets `MemoryLimitExceeded` every time. About 6% of such runs died with a segmentation fault in the Go garbage collector, which keeps a failed allocation at the memory limit and writes through it, and got `InterpreterError`. (ENG-4007)
- Web worktree removal: the removal check also lists a file as changed when a folder above it turns into a link while pitwall opens it, and, on Windows, when the file was rewritten during the read with its size and modification time put back. (ENG-4014)
- Tests: the dev proxy tests bind port 0 and read the port the proxy publishes, instead of reserving a port and closing it. A fork in a parallel test could keep the closed listener alive until its exec, so the proxy's bind failed with "address already in use". (ENG-4009)
- Web: `mergePR` with `deleteBranch: true` finds a tab on the same branch in another clone by asking git in that tab's folder, not the PR cache, which starts empty after a restart. It checks for other tabs and for commits past the merged head again right before the push, and a branch GitHub already deleted answers `branchDeleted` before any keep rule. (ENG-4010)
- Web: `mergePR` with `deleteBranch: true` asks git in every other tab's folder, this tab's folder included, whether it is on the branch, and no longer trusts the cached branch or folder. A tab that has left the branch, or moved to another repository, no longer keeps it, and another tab in this folder keeps it even when its cached branch is stale. When git cannot say whether the remote has the branch, the answer is `branchUnknown`, not `branchKept`. (ENG-4016)
- Named agents: the roster ranks Opus 5.6 and Sonnet 5.6. The evidence boards are re-read for 22 December: Artificial Analysis is on v5.1, which scores lower than v5, so every model's figure there changed. Opus 5.6 leads it at 65 and takes the investigator role from Neon; Sonnet's intelligence goes from 7 to 9. The vote boards had no reading for either model, so their UI taste shows "no board, 5" until one does, and MergeReady-Bench is dropped because Sol was the only current model left on it. AA-Briefcase now covers all ten models.
- Named agents: the reviewer prefers Astra, then Neon. Astra reviews at `medium`, and Neon still reviews what Astra or Sol wrote, since a reviewer comes from another family than the author.
- Chats, the phone app and the phone page name the `opus` and `sonnet` aliases Opus 5.6 and Sonnet 5.6, and Flow prices both models.
- Web: `mergePR` with `deleteBranch: true` keeps the branch for a tab that changed folder and started a long command right away: it reads each tab's folder from the running process, not only the one cached at the last prompt. It also finds a clone whose remote spells out the HTTPS port (`https://github.com:443/o/a.git`), no longer takes a branch named `archive/refs/heads/fix` for a deleted `fix`, and answers `branchUnknown`, not `branchKept: cancelled`, when the request ends while pitwall first reads the branch from the remote. (ENG-4021)
- Chats: the folder trust card shows again for Claude Code 2.1.355, which renamed the prompt from "Accessing workspace:" to "Trust this folder?". The sidebar row had the buttons, but the chat and the phone showed no card.

- Phone: a council seat's prompt answers from Needs you without the desktop. agy's folder trust shows Trust and Don't trust, a question shows its options and a permission prompt pitwall can read shows Deny and Allow. A prompt that still needs the desktop says to start pitwall there, where it waits in its tab. (ENG-4002)
- Named agents: Gemini Helium replaces Gemini 4 Hydrogen in the roster, the Antigravity model chip and Settings. It scores 7.5 for intelligence, 6.5 for UI taste, 8.5 for writing and 9 for cost. The mechanic now needs an intelligence of at least 3, so a change in cost scores cannot hand it to Luna.
- `pitwall agents ls` and `why` print the effort the picked model runs at, so Astra shows `medium` in a working role instead of the role's own effort.
- Terminal: "repeat the last character" repeats a character of any size, not the last ASCII one. Claude Code 2.1.355 draws its rules that way, so a rule read `─2222─` and its questions showed no card in the chat or on the phone, only Open tab in the sidebar.
- Fleet: `pitwall fleet notes` keeps a repository's known quirks, and every fleet worker's first prompt carries them. `pitwall fleet claim <name>` hands out numbers that parallel branches must not share, such as a protocol level, each to one caller. (ENG-4023)
- Agents that another agent opens with `pitwall worktree new`, and automations, can no longer print secrets by accident: `env`, `printenv`, `ps aux`, `ps -ef`, `pgrep -a` and reads of `/proc/<pid>/environ` or `cmdline` get a deny that names what to run instead. Pushes still work, and a missing hook refuses nothing. It is on by default, `[agents] guard_secrets = false` turns it off, and every guarded tab has it. Run `pitwall hooks install` once for pi, omp and OpenCode. The full guard now also denies a push, merge or apply behind `env`, such as `env -u NAME git push`. (ENG-4022)
- Fleet mode: when two workers of one orchestrator have commits that would conflict on merge, the orchestrator gets one line naming both, their tickets and the files, before any pull request opens. `[fleet] conflict_exclude` leaves files out, `CHANGELOG.md` by default, and `pitwall fleet ls` lists the overlaps. (ENG-4025)
- Fleet: the fleet view and `pitwall fleet ls` read their own copy of each tab, so a tab whose title or split changes at that moment cannot give them a half-written one.
- Contributing: a pull request adds its changelog lines in a file of its own, `changes/<ticket or slug>.md`, so pull requests no longer conflict in `CHANGELOG.md`. `scripts/release.sh` joins the files into the release section. `sh scripts/preflight.sh` runs the cheap CI checks in a few seconds before a push. (ENG-4028)

## v0.6.6

- Approval cards show every option the agent's prompt offers, with the URL or file it asks about: Antigravity's six URL choices, its Persist to settings.json rows, Claude's and Codex's extra rows and ACP's options. Number keys 1 to 9 and clicks pick them.
- Codex questions asked mid-turn, held under "Queued follow-up inputs", now open and answer from the chat card.
- Tests: mock `skillshare.Default` in `internal/ui/app/main_test.go` so UI tests never invoke the real `skillshare` CLI on `PATH`.
- Tests: `TestLinesFlood` runs over `net.Pipe`, so its reply queue fills to 64 on every platform and Windows no longer skips it. Over loopback TCP under load, the socket stalled before the queue filled. `TestCwdFollowsCd` starts each Windows shell once outside the pane and times only pitwall's part, and a timeout says whether the shell exited and whether any output arrived. (ENG-3977)
- Web: `deleteChat` deletes a chat for good again, for a connection with the `git.write` scope. A preview's token is bound to the chat's generation, which every import, archive and unarchive moves, so a chat that changed after the preview is kept and the confirm answers `conflict`. A live chat with a running turn answers `busy` unless `force`. A delete stopped after its rename is finished at the next start. (ENG-3970)
- Web protocol: a client that sends `refsChanged` with `sidebarState` in `hello.capabilities` gets a `refsChanged` push for each live chat whose repo had a local or remote branch made, deleted or moved, or a checkout switched, so it can re-read the branch list instead of polling. The daemon reads each repo's refs every 2 seconds, once per repo however many chats and worktrees share it, and stops when the repo's last chat closes. A checkout switch also updates the chat's `branch` right away instead of at the next 30-second poll. (ENG-3976)
- Web protocol: `exportHandoff` is back, on Linux, for the git.write token. It gives a live chat in a trusted tab, a bundle of its branch's commits since the upstream or default branch, and its uncommitted changes as a patch of the bytes `git add -A` would store. Pitwall never runs `git add`: it reads each file through handles without following a link, applies git's end-of-line rules itself and builds the patch in an index of its own, so no filter or other program of the repo's runs. An archived or imported chat, an untrusted tab, a merge or rebase in progress and a file that changes while it is read are refused. (ENG-3975)
- At 75% context usage, pitwall prepares a recap between turns. The context meter shows when the recap is ready for a fresh thread or another agent.
- Capture to chat keeps a browser profile per local folder. Use `pitwall browser open` to sign in or connect an agent over CDP.
- Web protocol: `removeWorktree` is back on Linux, for a connection with the `git.write` scope. It removes only a worktree this pitwall made and recorded, through a chat's trusted tab, and deletes nothing at confirm time: it moves the worktree into `.worktrees/.trash` in one rename, locked so `git worktree prune` keeps it, closes the chat's tab and runs no teardown. A recovery ref keeps commits only the worktree had, and `removeBranch` deletes the branch only at the commit the preview saw. A sweeper deletes trashed files 7 days later, and a removal cut short finishes at the next start. Its git runs pinned to the folders the tab was trusted with and never runs a repo's filters. macOS and Windows still answer unsupported. (ENG-3973)
- Web protocol, on Linux: `fsListDir`, `fsReadFile` and `fsSearchContent` read a chat's files, and `fsWriteFile` (with `git.write`) writes them, when the chat's tab folder is a repo top you opened on this machine. Paths cannot pass a link, git's folder under any name, the home folder or an account folder, and a hard-linked file is refused. The phone's file viewer passes the same check, so it no longer shows files of a tab a web client or the phone made, or of a folder that is not a repo top. On macOS and Windows the phone shows no files until those platforms pass their file system checks. (ENG-3972)
- TypeScript clients can use `@pitwall/sdk` to send commands and stream the session list and chat deltas over WebSocket. (ENG-3986)
- Start guarded worktree workers on a schedule, from a local webhook, when PR checks fail or when a tab finishes. See `pitwall automations ls` and [configuration](docs/config.md#automations). (ENG-3987)
- `pitwall codemode` lets an MCP client call several stdio tools from one sandboxed JavaScript function.
- The fs commands refuse an account folder or the home folder on the walk's first look at it, so one that moves before the open is refused instead of answered `not-found`. A request whose account folder moves while the guard opens it uses the folder's last known ID instead of failing with `conflict`. The daemon stops only after a chat archived a moment before has its folder in the archive. (ENG-4000)

## v0.6.5

- The folder trust card no longer shows an "Other: type an answer" row in the window, and the phone's box no longer takes typed text as its answer. (ENG-3963)
- The phone's Usage screen has a tab per paired machine, each with that machine's own limits and model use, so two Claude accounts no longer mix. (ENG-3962)
- The folder trust prompt of Claude Code, Codex and Antigravity shows as a card in the chat, on the desktop and the phone, with the agent's own options. (ENG-3960)
- Closing a worker tab closes its finished sub-agent tabs with it, keeping their replies for `pitwall read`, and a sub-agent still working stays under the orchestrator in the sidebar and `ls --tree` instead of dropping to the bottom as a top-level tab. Close finished workers on the orchestrator takes finished sub-agents too. (ENG-3964)
- Chat: each agent's usage command shows its plan limits in the window's chat and the phone's, in the agent's own words: Claude Code's `/usage`, Codex's `/status` (its windows and named limits, as % left) and Antigravity's `/usage` or `/quota` (each quota group, what remains and when it refreshes). Nothing is typed into the agent's dialog. (ENG-3961)

## v0.6.4

- Web protocol: a refused connection (a bad token, a wrong protocol, no hello) gets its close frame and code on Windows too. The daemon now ends the stream with FIN and reads what the client still sends until it hangs up, for up to a second, instead of closing with unread input, which reset the connection and made Windows drop the close frame. (ENG-3959)
- Web protocol: `findInChat` finds text in one chat, live or archived, and `searchChats` in every chat, ranked by matches, each hit with an excerpt. Both work with any token and search the text `read` serves, so a pane chat's secrets stay redacted. `approveWorkflows` approves the workflow runs waiting on a pull request's head (a fork's or a first-time contributor's), with the git.write token, pinned to the head the client shows as `mergePR` is. (ENG-3634)
- Web protocol: six read-only commands for a client's diagnostics and settings pages. `doctor` runs `pitwall doctor` on the daemon's host, `errlog` and `timelog` read the newest lines of `errors.jsonl` and `timing.jsonl`, `keepAwake` says whether the daemon holds a sleep lock, `getConfig` answers `config.toml` over its defaults with the Tailscale auth key and every preset and ACP `env` value redacted, and `validateConfig` checks a config text without writing it. (ENG-3635)
- Git and worktrees: a prompt typed into an agent's pane keeps git writes out of its checkout until the agent's hook says it works, not for a fixed 5 s (30 s at most when no hook comes). A worktree's owner mark is never a symlink, even one inside git's folder, and never replaces a mark written at the same moment, and a Windows path of any length fits it. Forking a chat no longer saves account folders into the source chat. `gitDiff` and `gitFiles` refuse a path over 4,096 bytes or 256 KiB of paths in all, and git reads refuse a repository above the home folder, not only one at it. Repo icons and Codex's skill list stop at `GIT_CEILING_DIRECTORIES`, as git does. (ENG-3897)
- pitwall records which tabs a later web command may act on: a tab you open in a repository's top folder, and a worktree pitwall makes in a repository a tab is already trusted for. A tab the web page or the phone opens adds none, nor does an imported chat. A repository replaced at its path since pitwall last started loses it, and the tab menu's Allow web access gives it back. Git that reaches a remote now runs with only your own config's credential helpers, ssh command and other program settings, and stops when the repository's config gains a program while it runs, or can no longer be read. A repository's `core.gitProxy` no longer applies; yours does when it is for every host, and `GIT_PROXY_COMMAND` in pitwall's environment still does. No web command changes yet (ENG-3894 step 1).
- New task: "From issue" now also lists the Linear issues assigned to you when `LINEAR_API_KEY` is set, ahead of the repository's GitHub issues. It shows a spinner while loading, says why it is empty, and names the worktree with Linear's branch name. Logs redact Linear keys.
- Review: when the pull request's CI fails, each failing file:line from the check annotations, or from Go, tsc, ESLint and pytest output in the failed log, hangs in red or amber under its line in the diff with Send to agent. A banner over the diff counts them, lists the ones outside it, and has Next problem and Send all.
- Chats: the Servers panel has Capture to chat. It loads the server's page in a headless Chromium, Chrome, Brave or Edge already installed, and puts a 1280x800 screenshot in the draft with the page's console errors, uncaught exceptions and failed requests (HTTP 400 and up) as a terminal excerpt. A remote tab's server is captured through the dev proxy.
- Move a tab out of the main checkout into a new worktree with its uncommitted changes (tab menu, chat menu, palette), after a confirmation that lists the files and any other tab working in the checkout; continue a chat in a fresh thread from the context meter, or hand it off to Claude, Codex or Antigravity.
- Review: a Split button lays the diff out side by side when it is at least 900 dp wide, Commit steps through the branch's commits one at a time (`[` and `]`), changed words inside a changed line get a stronger tint, and a file marked reviewed folds its diff until it changes again.
- Chats: answering every question of a Claude Code 2.1.352 question card from pitwall submits it again. Pitwall now reads that version's review screen, which lists each answer as "Header:  answer", so it no longer stops with "stopped without guessing" after the last question. (QREVIEW)
- Phone: the Fleet row and its page are gone from the app. Its counts never matched what the page showed; agents that need you, failed or stopped show it on their own rows and still notify. The phone-only `GET /api/fleet/messages` route and the stream's `fleet-message` event are removed.
- Phone: the Fleet row and its page are gone from the app. Its counts never matched what the page showed; agents that need you, failed or stopped show it on their own rows and still notify. The phone no longer offers Ask for status on a silent worker; use `pitwall fleet ask` or the desktop. The phone-only `GET /api/fleet/messages` route and the stream's `fleet-message` event are removed.
- Terminal: panes parse agent output with about 89% fewer allocations and about 16% less CPU. Repeated characters share one string, mode switches and erases cost less, and the emulator no longer records which lines changed, which nothing read.
- Settings: new rows for whether Claude Code, Codex and Antigravity open as a chat or a terminal, the pull request merge method, archive on merge, the conflict radar, checkpoints kept, saved scrollback, terminal images, the open-path command, hint patterns and screen pattern updates.
- Settings: the category column and the narrow category menu scroll in a short window, the theme, font and Ghostty theme lists stay inside the window and take the arrow keys, Home, End and typed letters, the font list shows every installed family, quick clicks on a switch or a stepper no longer save the same value twice, - and + stop at a stepper's limits and step a line height of 1.1 to 1.15, not 1.1500000000000001, a stepper takes a typed number and fits its largest value at any text size, Esc closes the preset editor before Settings, and Dim inactive panes and Summaries are switches.
- Linux and macOS CI shards reuse Go builds from main and share downloaded modules per platform. Windows splits its slowest job into three. The sidebar answer and drag tests reuse their theme and text shaper across frames. The Tools dropdown test tries a coarser grid first to draw fewer frames. (W4-5)
- Sidebar and fleet: dragging a tab to the sidebar's edge scrolls at the same speed on any refresh rate, the group drop highlight matches the 32dp header, reduce_motion skips the lift, and the fleet's working rings breathe at 25 fps instead of 10. (UX-3B)
- Fleet, sidebar and board: an answer takes no click or y/d for 650 ms after a new ask shows, the inspector has a close button and Esc closes it first, sign-off screenshots zoom, Triage columns and the Inbox badge stop contradicting the board, an open pull request is green and a merged one purple everywhere, aide-light's menus are lighter than its background, and rows and chips grow with `font.ui_size`. (UX-3B)
- Markdown reader: `<details>` sections open and close on a click, text and code select and copy with Ctrl+C, code blocks are highlighted and have a Copy button, struck text has its line, a link under the pointer is underlined and shows its address at the bottom left, and a link the reader cannot follow says why for a few seconds. (UX-4A)
- Markdown reader: Ctrl+F or / finds text in the file, the header's outline button jumps to a heading, Forward (or Shift+Backspace) returns to a file Back left, and the header copies the file's path or opens it in its app. A click on an image or a flowchart opens it full size, where the wheel zooms and a drag pans, a flowchart can show its source, and flowcharts draw subgraphs, hyphenated node IDs such as `api-gw` and arrows back to the same node. (UX-4A)
- Window: the session switcher, agent switcher, command browser and disconnected dialog take key focus from the pane under them, and no shortcut runs behind the disconnected dialog. Dialogs close on Escape after a click on their buttons, Tab and Shift+Tab move between their controls, and delete, close, pinned, discard, undo, restart and paste dialogs open on Cancel. Ctrl+- types Ctrl+_ and other Ctrl+symbol or digit chords no longer type the bare key. A window whose daemon won't start opens anyway and retries; failed actions and updates say why; the disconnected dialog copies a login command; a narrow split on a disconnected host still says it is offline. (UX-1A)
- Window: new pane key defaults. Every preset now moves to the pane that way on arrows: Ctrl+Alt+Arrows (conventional), Cmd+Option+Arrows (mac), Alt+Left/Right and Alt+Shift+Up/Down (aide). next_pane and prev_pane lose their arrow keys, so conventional and mac have none and aide keeps Alt+L and Alt+H. mac closes a tab on Cmd+Shift+W. In a terminal pane the command palette's text size actions size the terminal text; the keys stay with the program. A double click on a split divider equalizes the split, dividers light up on hover, the fullscreen chip unzooms on a click, the restart and notice banners stack, and close buttons are easier to hit. The tab and agent switchers take clicks and the wheel, the session switcher and palette scroll over their rows, Add folder matches take clicks, Tab completes worktree branches as far as they agree, tall dialogs scroll, and rows grow with the text size.
- Session search now finds scrollback in tabs with ports and searches up to 8 panes at once, a streaming reply's screen read allocates about 70% less, and the Servers and load polls read each process's `/proc` stat with half the system calls.
- Sidebar: the Inbox view keeps its sections between frames and sorts them again only when the state, the working shelf, a snooze end or a usage-limit reset changes them, which saves about 135 KB and 216 allocations per idle frame. (ENG-3926)
- State: pane scrollback history now lives in files under `history/` next to `state.json`, written only when it changes, so a save takes about 3 ms instead of 16 ms with 20 full panes. Snapshots share these files, and a file goes once no snapshot names it. An older pitwall cannot read the new state file: after a restart `state.json.prev` keeps the previous one, and after an update `pitwall snapshots restore` brings back a recent snapshot. (ENG-3927)
- Docs: the README, site and docs pages show pitwall's current look again, with alt text to match. `docs/media/demo/README.md` has the current capture steps. (ENG-3947)
- Docs: the docs pages' screenshots show pitwall's current look too, and `docs/media/demo/docs/` has the scripts and shot tests that redraw them. (ENG-3947)
- Docs: the rest of the README images are retaken too, and each one's setup is a script under `docs/media/demo/` that runs in its own HOME, config and Codex folders. (ENG-3947)
- Rendering: a chat held still redraws its code blocks and other text from the frame before, about 6 times faster with code in view. Each window frame orders the sidebar's tabs without copying every tab three times (about 67 KB less per frame), and the fleet map lays itself out once a frame instead of twice.
- Phone: pair the Android app over built-in Tailscale (the QR code now points at the tailnet address), every control in the app takes at least 44dp to tap, inline Allow and Deny leave offline rows, web links open in the browser, and the web page offers each tab's own models, efforts and permission modes. (UX-2)
- Phone: Remove in the app and a new Unpair this phone button on the web page also unpair the phone on the computer; Settings, Phone warns when the pairing link reaches only this computer, counts the code down and asks before Revoke; Back closes Search and folds a machine first; the web page keeps a mistyped pairing code, says why it is offline with Retry, and has 44px buttons; long tool output in the app shows in full and copies; `pitwall remote pair` over Tailscale also prints the LAN link when the page listens there, and no pairing link points at a tailnet address left by a stopped daemon. (UX-2)
- Chat approvals: an edit's card shows its diff before you allow it, a destructive command (`rm -rf`, `git reset --hard`, a force push, `DROP TABLE`) gets a red card whose Allow is no longer the default button, keycaps show only on the card the number keys answer, and an answer reads Sending until the agent takes it. Esc in a Deny reason closes the field instead of denying, a question's Other field keeps the keys, and Enter while an input method composes no longer sends the prompt.
- Chat composer: Ctrl+Z brings back a deleted `[Quote #1]`, `[Terminal #1]` or `[Pasted text #1]` with its content, Ctrl+Y redoes off macOS, Delete, Left and Right take a token whole, files dropped on a chat that are not images go in as `@path` mentions, a permission mode other than the default shows its name (Bypass in red), and the model chip no longer says "· Effort" when no effort is set.
- Terminal: Find matches text a soft wrap splits, and Esc or × now leaves the pane where the search scrolled it. Double- or triple-click and drag selects by word or line, a double click takes a word the wrap splits, and Ctrl+click opens a URL split over two rows whole. The find bar no longer passes clicks to the terminal, stays up in narrow panes and keeps dim text readable on matches; copy toasts stay inside their pane.
- Terminal: the scrollbar can be dragged and clicked to jump, and gets wider and brighter under the pointer. A pill at the bottom right says how many lines up the pane is and jumps back to the live screen when clicked. `scroll_to_top` and `scroll_to_bottom` scroll to either end; both are unbound, so Shift+Home and Shift+End still reach the program. The right-click menu adds Copy, Paste, Select all and Find, plus Open link and Copy link on a link, and Enter runs nothing until an arrow key picks a row.
- Chat transcript: a scrollbar you can drag, PageUp/PageDown/Home/End, a Jump to bottom pill that turns amber as Approval needed or Answer needed, a minimap you can drag down that also marks answered questions and plans, draggable sideways bars on tool output, code blocks with line numbers and a Wrap button, and no jump when a turn ends while you read above. Find in chat also searches commands, edits, tool output and errors, opens the output or code block that hides a match, and steps with F3, Shift+F3 and Ctrl+G.

## v0.6.3

- Launching `pitwall` to raise an existing window no longer starts the system font scan when a custom `font.ui_family`, `font.mono_family` or `font.mono_fallback` is configured, preventing an early exit from truncating the font index cache. (ENG-3925)
- Phone: on the Tabs list, an orchestrator's workers fold under its row, collapsed by default. A pill on the row shows how many there are, or how many wait or work, and tapping it shows them. A search still finds a folded worker. Project group rows now count their working tabs too; the "working" pill never showed before.
- Linux: with `theme = "system"`, a desktop portal that never answers no longer stalls theme resolution. Pitwall gives up after 1 second and treats the scheme as unknown, as it does without a session bus. (ENG-3921)
- Rendering: content at full opacity (the whole window at rest, settled rows and cards) no longer draws through an offscreen GPU layer, nested fades share layer pages, styled text found in the layout cache allocates nothing, contrast checks use a lookup table, and terminal panes parse link text only on the hovered row and cap their glyph cache.
- Faster start for every pitwall command and hook: the screen patterns' self-check no longer runs at startup (about 600 MB of allocations each time). A chat that shows a reply still streaming reads the screen with about 94% fewer allocations, and reads it once per update instead of several times.
- Terminal: panes take in output faster, since a new line at the bottom now moves whole rows instead of copying every cell of the screen.
- Terminal: output that scrolls into history takes about half the time and 96% less memory churn, since each line goes straight into history instead of through a copy, and agent output allocates 60% less.
- Faster window start and Ledger chats: the window parses its fonts and reads the system font index while it connects to the daemon, the UI font is parsed once instead of once per weight, the desktop binary is about 1.2 MB smaller (only the Go fonts the fallback uses), and an idle Ledger chat redraws about a third faster with 80% fewer allocations because its rows are kept between frames. The Ledger minimap now shows prompts sent after the chat opened.
- The test suite runs faster: the release drill serves its archives uncompressed and cached, the end-to-end tests build pitwall once, and four click tests find their buttons in fewer frames.
- The test suite runs faster again: the release drill's runs, and the daemon, Git and pane tests that share no state, run in parallel.
- Release binaries are about a quarter smaller: they no longer carry debug symbols. On Linux amd64 the desktop pitwall goes from 75.6 MB to 55.8 MB and pitwall-core from 53.1 MB to 37.4 MB.
- Daemon: the once-a-second check of working agents reads each screen in one pass and skips the read while the screen has not changed, starting up asks git for each saved folder's repository once and in parallel (20 tabs over 5 repositories: 36 ms to 2.4 ms), and log redaction skips the patterns a text cannot match (plain log text about 48x faster).
- Performance: a window showing other hosts no longer re-merges every host's state on each terminal frame, a live chat with pushed updates redraws every 500 ms instead of 150 ms, and a sidebar icon whose color eases draws about 20x faster.
- Daemon: less CPU while idle. The phone and Tailscale loops parse config.toml again only after it changes, Claude's settings and session files are read again only after they change, worktree ports come from `/proc/net/tcp` on Linux instead of two dials a port, the conflict radar reads up to four worktrees at once, and a chat's update skips unchanged items without reflection.
- Daemon: a machine load tick reaches an up-to-date window as the load alone instead of the whole state (12 fewer state pushes a minute per window), saved state is compact JSON (about a sixth smaller), and the socket keeps its send and receive buffers for large pane frames instead of reallocating them on every message.
- Desktop and core binaries are smaller after dropping unused Tailscale features.

## v0.6.2

- Chat: the desktop composer's model menu now lays Model and Effort out side by side (less than half as tall), with the Effort header naming the hovered or chosen model (or "No effort settings" for models without known efforts), choosing a model keeping the menu open while choosing an effort closes it, arrow/Enter/Escape keyboard navigation, and a footer row holding the current permission mode (opening its submenu above it), any stashed drafts button, and a compact copy-branch button. (ENG-3916)
- Android chat: Send and Stop sit at the message box's right edge, whatever the model's name. The model chip's width no longer decides where they land.
- Android app: Tabs rows and Agents cards now decode and scale project favicons (PNG, SVG and ICO, including tabs on other hosts) through the sidebar's shared icon helper, with the sidebar's letter tile as fallback. (ENG-3915)
- Android app: scrolling Agents, Tabs or Machines now collapses the 32 dp large title and session chip smoothly into a 20 dp semibold title in the top bar as the sheet rises (switching without animating under `reduce_motion`), and tapping the collapsed title on Agents or Tabs opens the session switcher. (ENG-3912)

## v0.6.1

- Named agents: a thinker model can also work, at its own effort. GPT-6.3 Astra still runs the stage manager seat at that role's effort, and now builds as the frontend and engineer agents at `medium`, through their new `prefer` lists. The designer prefers Opus and the reviewer prefers Neon; every list falls back to the scores when its model's provider is off or over quota. A model with no `[[agents.preset]]` to start it is now skipped ("no preset") instead of failing the start. `pitwall agents models` shows Astra's role as "thinker, doer at medium", Settings › Models marks it "thinker, doer", and the Auto cast list shows the effort each pick launches at and follows the prefer lists.
- Fleet: a GPT model with no `[[agents.preset]]` of its own launches with another Codex preset's flags and its own model id, so the frontend and engineer cast as GPT-6.3 Astra at medium start on any machine with a Codex preset such as Sol's, without a new preset.
- Named agents: `min_intel` in an agent file sets the lowest intelligence score a model needs to be cast for it, and models under it show as "below min intel". The designer, frontend, engineer, reviewer and investigator ask for 6, so a cheap model such as Haiku no longer outranks Opus as the engineer when Claude is the only provider on. Haiku stays in the cast for the mechanic, QA and docs, and a pin still wins over the floor. `pitwall agents why` shows the floor.
- Settings › Models: the evidence boards are re-read for 15 December. Astra is now GPT-6.3 Astra (`gpt-6.3-astra`), which leads Arena WebDev and Text, Vals 2.3 and ties Fable on the AA index at a quarter of its cost per task, so it is the best-scoring thinker and takes the stage manager seat whenever Claude is off. Vals moves to v2.3, and Haiku and Luna take Artificial Analysis's own readings.
- Forms and Fleet sign-off: `<image>` screenshots and sign-off thumbnails now load over the daemon connection for tabs on another host (`[[hosts]]` with `window = true` or `--host`), downscaled and confined to the tab's folder.
- Chat: slimmed the desktop composer's control row to five controls: `+`, a 28 dp round permission mode icon (with a muted circle for Default and the mode name in its tooltip), one `Model · Effort` chip (model alone when effort is unknown) whose menu holds Model, Effort, Permissions, Copy branch and any stashed drafts, a ring-only context meter that adds its percentage from 75% up, and Send/Stop. (ENG-3907)
- Android app: Agents, Tabs and Machines now open on a 32 dp bold large title with 44 dp round icon buttons (folding Machines into the overflow menu), a rounded sheet with quiet section labels, flat tab rows with state pills and inline Allow/Deny, a floating pill box ("Start an agent" / "New tab on <machine>") that pre-fills New tab, an elevated pill on the active bottom tab, and compact machine rows with tap-to-edit rename/remove and a Check daily dropdown. (ENG-3905)
- Android chat: restyled with round header buttons (back, live state ring/dot/check, and more) over a rounded sheet, one-line tool rows with icons and red `failed` labels, Copy and Quote actions under each agent reply, a floating 28 dp composer box with `+`, permission mode, and one combined Model · Effort picker sheet, and a grouped rounded question card with descriptions and recommended star directly above the box. (ENG-3906)
- The design sign-off form draws the designer's report as markdown and shows all of it, up to 6000 characters. It used to flatten lists and tables into one line and cut the report at 1500 characters.
- Antigravity tabs paste clipboard images the way Claude Code and Codex tabs do: the window reads the image, the daemon saves it, and agy gets its path. On a tab on another host, agy used to read that host's clipboard and fail with "Can't read your clipboard over SSH".
- Chat: the composer no longer counts down the prompt cache ("cache 60m") beside the context meter. The sidebar clock and the "Cache expired" line with **Restart from recap** stay.
- Claude chat view: show `AskUserQuestion` cards again for Claude Code 2.1.339's checkbox-free `Ask` headers (`Ask · <Header>` and `Ask  <Tabs>  Submit`) and indented `│` question lines, including while a follow-up message is held in the queue.
- Window: `config.toml` writes from the sidebar, chat controls and Settings now run in order off the UI goroutine while updating on-screen state right away, so a slow `fsync` no longer freezes the window.
- On Android, the Fleet bar's **needs you** and **failed** pills now use the same live-request and failure counts as the Agents feed right below it, so CI failures never show as needing a reply and both counts stay in sync.

## v0.6.0

- Chat providers also search the login shell PATH and `~/.local/bin` when Pitwall starts from a service or desktop launcher. (ENG-3893)

- Web protocol: git for a chat's checkout. `listRefs` pages and filters branches, `gitStatus` shows branch, upstream, ahead and behind, files and the hooks pitwall skips, `refreshPR` polls the pull request now, and `prChecks` gives each check GitHub's own outcome, page, workflow and times, with the last poll's failure. With the new `git.write` scope a client can also `switchBranch`, `createBranch`, `gitStage`, `gitCommit`, `gitPush` (never forced, never to the default branch), `gitPull` (fast-forward only), `gitInit`, `createPR` and `editPR`, and give `mergePR` a `method`, `auto` and `deleteBranch`. Only the token `pitwall web token --grant git.write` adds to `web.json` carries the scope; the plain token, browser sessions and paired phones never do. Writes wait until no turn runs in the checkout, and a guarded tab's deny list still applies. (ENG-3859)
- Web protocol: git for a chat's checkout. `listRefs` pages and filters branches, `gitStatus` shows branch, upstream, ahead and behind, files and the hooks pitwall skips, `refreshPR` polls the pull request now, and `prChecks` gives each check GitHub's own outcome, page, workflow and times, with the last poll's failure. With the new `git.write` scope a client can also `switchBranch`, `createBranch`, `gitStage`, `gitCommit`, `gitPush` (never forced, never to the default branch), `gitPull` (fast-forward only), `gitInit`, `createPR` and `editPR`, and give `mergePR` a `method`, `auto` and `deleteBranch`. `mergePR` now needs the scope too: a client that merged with the plain token gets `refused` and no longer finds it in `capabilities`. Only the token `pitwall web token --grant git.write` adds to `web.json` carries the scope; the plain token, browser sessions and paired phones never do. Writes wait until no turn runs in the checkout, and a guarded tab's deny list still applies. (ENG-3859)
- Web protocol: git for a chat's checkout. `listRefs` pages and filters branches, `gitStatus` shows branch, upstream, ahead and behind, files and the hooks pitwall skips, `refreshPR` polls the pull request now, and `prChecks` gives each check GitHub's own outcome, page, workflow and times, with the last poll's failure. With the new `git.write` scope a client can also `switchBranch`, `createBranch`, `gitStage`, `gitCommit`, `gitPush` (never forced, never to the default branch), `gitPull` (fast-forward only), `gitInit`, `createPR` and `editPR`, and give `mergePR` a `method`, `auto` and `deleteBranch`. A plain `mergePR` still works with any token, as in v0.5.0; its options need the scope, pin the repository, pull request and head commit, and a frame that does not decode merges nothing. Pushes ask the remote for its default branch, and no git or gh call the web runs prompts for a password. A client can ask for each check's detail in the session list with `"capabilities": ["richChecks"]` in its hello. Only the token `pitwall web token --grant git.write` adds to `web.json` carries the scope; the plain token, browser sessions and paired phones never do. Writes wait until no turn runs in the checkout, and a guarded tab's deny list still applies. (ENG-3859)
- Web protocol: git for a chat's checkout. `listRefs` pages and filters branches, `gitStatus` shows branch, upstream, ahead and behind, files and the hooks pitwall skips, `refreshPR` polls the pull request now, and `prChecks` gives each check GitHub's own outcome, page, workflow and times, with the last poll's failure. With the new `git.write` scope a client can also `switchBranch`, `createBranch`, `gitStage`, `gitCommit`, `gitPush` (never forced, never to the default branch), `gitPull` (fast-forward only), `gitInit`, `createPR` and `editPR`, and give `mergePR` a `method`, `auto` and `deleteBranch`. A plain `mergePR` still works with any token, as in v0.5.0; its options need the scope, pin the repository, pull request and head commit, and a frame that does not decode merges nothing. Pushes ask the remote for its default branch, and no git or gh call the web runs prompts for a password. A client can ask for each check's detail in the session list with `"capabilities": ["richChecks"]` in its hello. A turn cannot start while a git write runs in its checkout: it waits in the queue. `start` takes `fetchBase`, to make the worktree from origin's base as it is now, and `pr`, to make it from a pull request. Only the token `pitwall web token --grant git.write` adds to `web.json` carries the scope; the plain token, browser sessions and paired phones never do. Writes wait until no turn runs in the checkout, and a guarded tab's deny list still applies. (ENG-3859)
- Web protocol: git for a chat's checkout. `listRefs` pages and filters branches, `gitStatus` shows branch, upstream, ahead and behind, files and the hooks pitwall skips, `refreshPR` polls the pull request now, and `prChecks` gives each check GitHub's own outcome, page, workflow and times, with the last poll's failure. With the new `git.write` scope a client can also `switchBranch`, `createBranch`, `gitStage`, `gitCommit`, `gitPush` (never forced, never to the default branch), `gitPull` (fast-forward only), `gitInit`, `createPR`, `editPR` and `mergePR`, which takes a `method`, `auto`, `deleteBranch` and `expectedHead`. `mergePR` now needs the scope in every form: a v0.5.0 client merging with the plain token gets `refused`. A merge pins the repository, pull request and head commit, deletes the branch only once GitHub says it merged, and a frame that does not decode or has a null key merges nothing. Pushes ask the remote for its default branch and refuse a remote with more than one push URL, a refused selective commit leaves the index as it was, and no git or gh call the web runs prompts for a password. A client can ask for each check's detail in the session list with `"capabilities": ["richChecks"]` in its hello. A turn cannot start while a git write runs in its checkout, in a chat or typed into an agent's pane: it waits in the queue. `start` takes `fetchBase`, to make the worktree from origin's base as it is now, and `pr`, to make it from a pull request; both give up after 2 minutes. Only the token `pitwall web token --grant git.write` adds to `web.json` carries the scope; the plain token, browser sessions and paired phones never do. Writes wait until no turn runs in the checkout, and a guarded tab's deny list still applies. (ENG-3859)
- Web protocol: git for a chat's checkout. `listRefs` pages and filters branches, `gitStatus` shows branch, upstream, ahead and behind, files and the hooks pitwall skips, `refreshPR` polls the pull request now, and `prChecks` gives each check GitHub's own outcome, page, workflow and times, with the last poll's failure. With the new `git.write` scope a client can also `switchBranch`, `createBranch`, `gitStage`, `gitCommit`, `gitPush` (never forced, never to the default branch), `gitPull` (fast-forward only), `gitInit`, `createPR`, `editPR` and `mergePR`, which takes a `method`, `auto` and `deleteBranch`. `mergePR` now needs the scope and an `expectedHead` in every form: a v0.5.0 client gets `refused` with the plain token and `invalid` with the git.write one. A merge pins the repository, pull request and that head commit, deletes the branch only once GitHub says it merged and while it is still at that commit, and a frame that does not decode or has a null key merges nothing. Pushes ask the remote for its default branch and refuse a remote with more than one push URL, a refused selective commit puts the index back through git unless something else changed it, and no git or gh call the web runs prompts for a password. A client can ask for each check's detail in the session list with `"capabilities": ["richChecks"]` in its hello. A turn cannot start while a git write runs in its checkout, in a chat or typed into an agent's pane: it waits in the queue. `start` takes `fetchBase`, to make the worktree from origin's base as it is now, and `pr`, to make it from a pull request; both give up after 2 minutes. Only the token `pitwall web token --grant git.write` adds to `web.json` carries the scope; the plain token, browser sessions and paired phones never do. Writes wait until no turn runs in the checkout, and a guarded tab's deny list still applies. (ENG-3859)
- Web protocol: git for a chat's checkout. `listRefs` pages and filters branches, `gitStatus` shows branch, upstream, ahead and behind, files and the hooks pitwall skips, `refreshPR` polls the pull request now, and `prChecks` gives each check GitHub's own outcome, page, workflow and times, with the last poll's failure. With the new `git.write` scope a client can also `switchBranch`, `createBranch`, `gitStage`, `gitCommit`, `gitPush` (never forced, never to the default branch), `gitPull` (fast-forward only), `gitInit`, `createPR`, `editPR` and `mergePR`, which takes a `method` and `auto`; `deleteBranch` answers `unsupported`. `mergePR` now needs the scope and an `expectedHead` in every form: a v0.5.0 client gets `refused` with the plain token and `invalid` with the git.write one. A merge pins the repository, pull request and that head commit, and a frame that does not decode or has a null key merges nothing. Pushes ask the remote for its default branch and refuse a remote with more than one push URL, a selective commit uses `git commit --only`, so a refused one leaves the index as it was, and no git or gh call the web runs prompts for a password. A client can ask for each check's detail in the session list with `"capabilities": ["richChecks"]` in its hello. A turn cannot start while a git write runs in its checkout, in a chat or typed into an agent's pane: it waits in the queue. `start` takes `fetchBase`, to make the worktree from origin's base as it is now, and `pr`, to make it from a pull request; both give up after 2 minutes. Only the token `pitwall web token --grant git.write` adds to `web.json` carries the scope; the plain token, browser sessions and paired phones never do. Writes wait until no turn runs in the checkout, and a guarded tab's deny list still applies. (ENG-3859)
- Web protocol: git for a chat's checkout. `listRefs` pages and filters branches, `gitStatus` shows branch, upstream, ahead and behind, files and the hooks pitwall skips, `refreshPR` polls the pull request now, and `prChecks` gives each check GitHub's own outcome, page, workflow and times, with the last poll's failure. With the new `git.write` scope a client can also `switchBranch`, `createBranch`, `gitStage`, `gitCommit`, `gitPush` (never forced, never to the default branch), `gitPull` (fast-forward only), `gitInit`, `createPR`, `editPR` and `mergePR`, which takes a `method` and `auto`; `deleteBranch` answers `unsupported`. `mergePR` now needs the scope and an `expectedHead` in every form: a v0.5.0 client gets `refused` with the plain token and `invalid` with the git.write one. A merge pins the repository, pull request and that head commit, and a frame that does not decode or has a null key merges nothing. Pushes ask the remote for its default branch and refuse a remote with more than one push URL, a selective commit takes only single files (a folder or a file a sparse checkout skips is `invalid`) and uses `git commit --only`, taking a new file's intent-to-add entry out again when git refuses the commit, so a refused commit leaves the index as it was, and no git or gh call the web runs prompts for a password. A client can ask for each check's detail in the session list with `"capabilities": ["richChecks"]` in its hello. A turn cannot start while a git write runs in its checkout, in a chat or typed into an agent's pane: it waits in the queue. `start` takes `fetchBase`, to make the worktree from origin's base as it is now, and `pr`, to make it from a pull request; both give up after 2 minutes. Only the token `pitwall web token --grant git.write` adds to `web.json` carries the scope; the plain token, browser sessions and paired phones never do. Writes wait until no turn runs in the checkout, and a guarded tab's deny list still applies. (ENG-3859)
- Web protocol: git for a chat's checkout. `listRefs` pages and filters branches, `gitStatus` shows branch, upstream, ahead and behind, files and the hooks pitwall skips, `refreshPR` polls the pull request now, and `prChecks` gives each check GitHub's own outcome, page, workflow and times, with the last poll's failure. With the new `git.write` scope a client can also `switchBranch`, `createBranch`, `gitStage`, `gitCommit`, `gitPush` (never forced, never to the default branch), `gitPull` (fast-forward only), `gitInit`, `createPR`, `editPR` and `mergePR`, which takes a `method` and `auto`; `deleteBranch` answers `unsupported`. `mergePR` now needs the scope and an `expectedHead` in every form: a v0.5.0 client gets `refused` with the plain token and `invalid` with the git.write one. A merge pins the repository, pull request and that head commit, and a frame that does not decode or has a null key merges nothing. Pushes ask the remote for its default branch and refuse a remote with more than one push URL, a selective commit takes only files git already has (a new file, a folder, a conflicted file or one a sparse checkout skips is `invalid`; stage new files first) and uses `git commit --only`, so a refused commit leaves the index as it was, and no git or gh call the web runs prompts for a password. A client can ask for each check's detail in the session list with `"capabilities": ["richChecks"]` in its hello. A turn cannot start while a git write runs in its checkout, in a chat or typed into an agent's pane: it waits in the queue. `start` takes `fetchBase`, to make the worktree from origin's base as it is now, and `pr`, to make it from a pull request; both give up after 2 minutes. Only the token `pitwall web token --grant git.write` adds to `web.json` carries the scope; the plain token, browser sessions and paired phones never do. Writes wait until no turn runs in the checkout, and a guarded tab's deny list still applies. (ENG-3859)
- Web protocol: new commands read chats' worktrees and move chats. `queryWorktree` and a read-only `listOrphanWorktrees` show what a worktree holds. `worktreeConfig` and `setWorktreeConfig` read and edit a repo's `.pitwall/worktree.toml` without leaving the repo; per-repo `[git]` settings answer unsupported. `listTranscripts` and `importTranscript` import Claude Code and Codex sessions without opening files they name or replacing a chat, and an imported chat's folder, or a fork's, never becomes a repo a web client may name. `moveWorkspace` moves a chat's tab. `removeWorktree`, `deleteChat`, `worktreeSetup`, `cancelWorktreeSetup`, `exportHandoff` and `applyHandoff` answer unsupported. A new `[worktrees] submodules` setting checks out a new worktree's submodules. Teardown commands now run without the daemon's other environment variables. (ENG-3860)
- Web: session lists filter by saved provider history without opening chats. Host checks detect newly installed CLIs immediately. (ENG-3631)
- `listProviders` reports the path, version, sign-in state, and any install or login hint for Claude Code, Codex, Antigravity (`agy`), Gemini CLI, and OpenCode. WebSocket `hostCheck` shares the 30-second CLI probe cache. Clients can start every detected provider with `allProviders` in `hello.capabilities`. (ENG-3631)
- Windows worktrees can again follow links to files and directories in the main checkout. (ENG-3633)
- Claude approvals: **allow always** now saves only the rules Claude marks for the project's `.claude/settings.local.json`, never the user-wide settings file; with no such rule it refuses and leaves the request open. (ENG-3633)
- Web protocol now waits for Codex compaction before sending a prompt, follows Codex goal changes, and offers a read-only Codex permission mode. It also forwards MCP form answers, reports ACP effort options, and rolls back worktrees when startup checks refuse a chat. Existing Arke clients can continue to validate their frames with the v0.5.0 schema. (ENG-3633)
- Web protocol approvals now keep Claude's permanent rules local to the project and report unsupported decisions on ACP and OpenCode. The paired phone web client supports bounded attachment uploads. Usage-limit schedules honor the global setting and clear when managed chats reload. File mentions outside Git skip hidden files, and Claude permission modes reflect managed policy. (ENG-3633)
- Read branch and uncommitted Git diffs, file status and line counts over the web protocol. (ENG-3858)
- Ignore whitespace in Git diffs, checkpoint diffs and the turn patch of rewind previews, while restore previews keep whitespace-only edits. (ENG-3858)
- Browse commit history and request a patch for one commit over the web protocol. (ENG-3858)
- Read bounded text ranges and binary images for diff previews. (ENG-3858)
- Configure checkpoint retention, compare turn ranges and request per-file checkpoint line counts. (ENG-3858)
- End each completed turn's diff at its saved snapshot so later edits and Git imports stay out. (ENG-3858)
- Document tool result images in the web protocol schema. (ENG-3858)
- Web protocol: `listProjects` with `details: true` adds each repo's https `remote` and its `icon`, and `start` takes a `profile` name from `config.toml`: the chat keeps that account's folders through a fork, a restart and an unarchive, even after config edits, and while config lacks a profile it needs, it does not start rather than run under the default account. aide's workspace file commands (`fsListDir`, `fsReadFile`, `fsSearchContent`, `fsWriteFile`, `gitClone`) are in the schema but not served yet: they answer `unsupported` with the reason. (ENG-3861)

- Web clients can change inbox state, reorder tabs and groups, and page through settled chats. (ENG-3862)
- Web clients can receive chat notifications, mark activity read, and dismiss daemon notices. (ENG-3862)
- The web protocol streams branch stats, dev servers, and aggregate host load. (ENG-3862)
- Web chat lists push live workspace branch and path changes. (ENG-3862)
- Desktop inbox actions preserve unrelated inbox fields, and web load pushes follow changes in aggregate metrics. (ENG-3862)

## v0.5.8

- Crew, Triage: an In flight worker takes two lines instead of three (51px, down from 70px, where List also takes 70px); its state and time now sit beside the agent and model, with a shorter timebox bar. List still shows the timebox in minutes. (ENG-3805)
- Crew and Phone: Triage now redraws at the 2-minute silence threshold so Ask for status shows on time, keeps a silent worker's time and reason after Ask for status, shows elapsed time on queued, failed-check, green PR, merged and done rows, shows managed-chat model/effort, queued model/badge and known subagent model/type, sends queued plan tasks to the phone Crew sheet (including queue-only plans), excludes queued work from List, and counts only local-today work in Landed today. (ENG-3805)
- Settings, presets: agents without effort levels, such as Gemini, now have a Model field too, and keep an explicit `--model`. (ENG-3805)
- Sidebar: a folder now sits 8dp from a loose tab both above and below it; the gap was 4dp under a folder and 12dp above one.
- Left sidebar: tabs and folders can now keep the left sidebar Open, Closed, or Same as window (default) via the **Sidebar** submenu in the tab and folder menus or the **Sidebar for this tab** command palette actions (`sidebar_tab_window`, `sidebar_tab_open`, `sidebar_tab_closed`), resolving tab, worker parent chain, folder, then window, with `toggle_sidebar` flipping the deciding setting (giving the tab its own when a parent or folder decides), temporary opening for `focus_sidebar` and tab rename changing no setting, and closed tabs and deleted folders pruned from `gui.json`. (ENG-3834)
- Council: end with no verdict when the chair fails while writing (pane exit or turn error, keeping completed rounds, showing the typed failure cause and reason on the chair's row, and offering Ask again instead of promoting another seat), count only active seats in the stopped tally and show Close on stopped or finished council footers, name sat-out seats in the chat bar in every sitting phase, share one Markdown fence parser between `internal/council` and the panel so fenced code blocks (including nested CSS `position:` lines) keep their text in `mdview.Inline` and Council replies, and keep each tab's open Council sections across tab switches. (ENG-3806)
- Chat providers: `ChatProvider` now reports `path`, `version`, `signed_in` (`yes`, `no`, or `unknown`), and `fix` for Claude Code, Codex, Antigravity (`agy`), Gemini CLI, and OpenCode using each CLI's version and status command with a 30-second cache; the web protocol now exposes `listProviders`, provider-only `hostCheck` over WebSocket, and `"allProviders"` in `hello.capabilities` so `start.provider` and chat frames support every detected provider without breaking older v1 clients. (ENG-3631)
- Web protocol: synced `docs/web-protocol.schema.json` with live snapshot and queue fields, added Codex mid-session `Set` and `collaborationMode` plan mode (surfacing plan approval and restoring the pre-plan permission mode on approval), permission mode mapping with `permissionModes` folder limits (keeping Codex `default` workspace-write for older clients), extended approvals (`cancel`, `allow-always`, permissions/MCP elicitations, dangerous-`rm` and `git push` hook metadata, child approvals), `forceStop`, `resume`, `stopBackgroundTask`, live `listModels`, `serviceTier`/`fastMode` and Claude model traits, symlink-checked `listFiles`, `suggest`, `aside`, `compact`, `setGoal` (using Codex's `thread/compact/start` and `thread/goal/*` RPCs where available), skill paths, `limitResume`, user-input metadata, GIF/PDF/document attachments (Codex PDF extraction uses optional `pdftotext`), Bearer-authenticated `POST /_pitwall/upload`, and queued-attachment edits. (ENG-3633)
- Dependencies: tailscale.com 1.106.4, golang.org/x/sys 0.51.0 and sector 0.1.10. The daemon now sends sector's new IO stall figure with each machine sample (protocol level 140).
- On phones, **Needs you** counts live tabs that need a reply. Android separates failures from requests, checks the pane before answering and refreshes failed approvals before retry. Search Agents by machine, tab or branch, tap Why? to inspect a request, or swipe left to defer it. Android and the phone page keep unsent text when switching chats. Web push settings can mute agent errors and finished turns.

## v0.5.7

- Crew: added a segmented **Triage | List** switch in the Crew header (kept per tab, opening on Triage whenever a worker needs you), grouping Triage into Needs you (with in-place numbered answers and **Ask for status** / **Open tab** for silent workers), In flight, Queued, and folded Landed today; redrew List with a six-stage hover-labeled segment bar, readable legend, no side stripe, and a timebox bar that is never red on finished rows; and showed each worker's role face with model badge, role and model words, state, time, and idle reason across both Crew views and the phone Crew sheet. (ENG-3736)
- Council: replaced the Deliberate and Verdict views with a single board-first layout (two-line question with Show all, four-step Answers/Rebuttals/Verdict/Queued progress bar, positions board showing each working seat's latest tool call or state with a seat-colored spinner or still dot under `reduce_motion` and deduplicated timer, neutral-hued position chips with yellow moved marks, sat-out/failed/stopped/skipped cells, per-position tally line, Verdict card moving above the board once ready with Copy and Queued/Send actions, and newest-first replies with inline Show all, `mdview` Markdown when opened, and the newest 16 live words with a cursor only after real text arrives); the chat's council bar now turns an animated spinner and names each seat's live state with the elapsed clock, and adds an × button to dismiss the bar once the verdict is in (reappearing on the next council). (ENG-3800)
- Council: the side panel now always lists the Council tab after Crew on every agent tab, opens Convene with the question prefilled and focused so typing and Ctrl+Enter work right away, and explains why a council cannot start in place of the Convene button (with a Set up seats button to open Settings, Council when fewer than two seats are set). (ENG-3754)
- Settings, Council: redesigned with a live summary strip at the top (showing round 1 seats with sit-out marks, rebuttal state, chair, verdict handling, and a warning when fewer than two seats can start), seat rows with agent icons, Chair and Sits out badges, per-seat usage bars marked at `sit_out_at`, a crown button to pick the chair, remove disabled at two seats with a tooltip, a searchable agent-grouped Add seat picker (hidden at five seats), dropdowns for Chair, Rounds and Verdict, and the sit-out stepper reading "Off" at 0. (ENG-3753)
- Sidebar: a folder now sits on a faint rounded tray that runs from its header to under its last tab, so you can see where it ends; a closed folder is a shaded row, and the 1px line between folders is gone. The tray is two fifths of the way from Sidebar to Surface in every theme.

## v0.5.6

- Chat: messages with several `/skill` or slash commands now send once verbatim as written instead of prepending picked mid-text skills (which made Claude Code split stacked leading skills into two prompts and run the task twice), across desktop and phone; every skill or slash command in a sent message now draws as a chip wherever it sits (start, mid-sentence or adjacent) without breaking across line wraps, while slashes inside words, paths and URLs stay plain text. (ENG-3751)
- Agent switcher: hold Ctrl and tap Tab to list every agent tab of every session and host, most recently used first, and let go of Ctrl to switch; a quick tap goes back to the agent before, and Ctrl+Shift+Tab opens it on the least recent. The background service keeps the order. Ctrl+Tab and Ctrl+Shift+Tab no longer change tabs (Ctrl+PageDown and Ctrl+PageUp still do; see docs/usage.md, Agent switcher, to bind them back). (ENG-3745)
- Claude Code tabs show when their prompt cache runs out: "cache 3m" beside the context meter, then "cache expired", and a quiet clock on the sidebar row while the agent is idle. An expired chat with a large context says what the next message re-reads and costs, with **Restart from recap**, also in the tab's … menu and the command palette (`restart_recap`): pitwall writes a recap from the transcript with no model call, sends `/clear`, then one prompt pointing at the recap. The old session stays resumable. Other agents show no timer. (ENG-3744)
- Agent panel: removed the Changes tab; the panel now shows Crew when the tab has child workers or subagents (with Timeline in the header's overflow menu) and Timeline otherwise. (ENG-3734)
- Crew, Fleet view and Phone: pending approvals whose agent prompt offers an always/session option now show **Always allow** as the third option after Allow and Deny (and stay disabled alongside Allow when `AllowBlocked` is set), sending the prompt's always option through the same press path as the sidebar. (ENG-3737)
- Fleet: fill lane titles (task, ticket, agent terminal title, then branch without ticket), idle reasons (`reported` with report line, `silent`, `unpushed`, `shell`), 2-minute silence escalation to Needs you, failed CI check names, and **Ask for status** via the daemon, `pitwall fleet ask <worker>`, the fleet view and the phone API. (ENG-3731)
- Fleet: fill lane titles (task, ticket, agent terminal title, then branch without ticket), idle reasons (`reported` with report line, `silent`, `unpushed`, `shell`), 2-minute silence escalation to Needs you, failed CI check names, and **Ask for status** via the daemon, `pitwall fleet ask <worker>`, the fleet view and the phone. (ENG-3731)
- Fleet Timeline: each lane is a block, its title row reading ticket, title and model, with the line under it; hover and selection fill the whole block, and a group opens on a header row with its count ("On their own 6") and a rule to the base branch, where the left bracket was. A working marker breathes one shared 2.4 s ring at 10 fps, only while a working marker is on screen, and holds still under reduce_motion. Working to Pushed now carries the timebox: the marker moves toward a "timebox" mark and reads "working 31m of 60m", then "over timebox". An idle worker says why: "reported 1m: Picker drawn, keys next", "stopped 3m, no report" on a dotted ring in the needs-you color, "done 4m, not pushed" with a check, or "background shell 2m". Only earlier stages hang under the line, from where that agent started, as "Engineer · Neon 5m" with a check. (ENG-3732)
- Fleet Triage: an idle worker says why it stopped, with its own glyph on the track: "reported 1m" over its last report line, "stopped 3m, no report", "done 4m, not pushed" or "background shell 2m". A worker silent for 2 minutes joins Needs you under the approvals, with Ask for status in its row and the inspector, and `n` reaches it. A CI failure names the check, as "test (ubuntu-latest) failed", and the inspector lists every failed check. The inspector says where a worker's title came from, and the status line shows `y` `d` answer. (ENG-3733)
- Council: `pitwall council [tab] "question"` puts one question from a tab's agent to the `[council]` seats, two to five `[[agents.preset]]` names. Each seat answers read only in a pane no layout shows (Claude Code in plan mode, Codex read-only, Antigravity in plan mode), then reads the others' answers and rebuts once, and the chair's verdict, parsed into agreed points, splits with each seat's vote and a next step, goes to the tab's agent under a line asking it to check each point first. A seat at `sit_out_at` (85% by default) on a usage window sits out. `--stop`, `--send` and `--json` stop a council, send a held verdict and print it. The window's Council panel follows. (ENG-3741)
- Council UI: a Council tab in the side panel, shown while a council sits or once opened, with Convene (the question from the agent's last reply, context chips, seats with their weekly limits, rounds), Deliberate (positions by round with moved seats marked, rebuttals as they stream, Stop, Peek a seat with Space) and Verdict (agreed points, splits with each seat's vote, the hand-off text, Follow up, Copy, Send). Ask the council sits in the tab's … menu under Second opinion, on a reply selection's toolbar and in the palette as `council` under `[keys]`, with no default key. A sitting council shows a Council chip on its tab's row and one line in the chat. Settings has a Council page for the seats, chair, rounds, sending the verdict and the sit-out percent. (ENG-3742)

## v0.5.5

- Fleet view: a Triage view next to the lane map, now called Timeline, behind a Triage | Timeline switch in the header (`v`). Triage lists workers in four groups: Needs you, In flight, Queued from the plan and Landed today. Each row has its ticket, role and model, a compact track to the base branch and a state line that says what to do, such as "asks to run a command" or "CI failed, sent 2/2". `y` and `d` answer an approval from the list, `b` and `s` sign off a designer's work from the inspector, `n` jumps to the next worker asking and `/` filters. The view opens on Triage when a worker needs you, else on the view the tab used last. One status line with the last event and the keys replaces the ticker.
- Fleet Timeline: a lane's header keeps only its current stage's face, the ticket and the title. Each hand-off sits under the line where it began, as a small face and "Reviewer · Opus"; finished stages are dimmed with a check, and stages still to come read "+qa" or "+2". Hand-offs too close for their labels keep their faces and a finished stage's check, and hover names them. The map fits a 560 dp pane, so the inspector no longer cuts off the base rail. A title that only repeats the branch reads as words, a lane under a minute old says "just started", and passed stations show as notches instead of white ticks. (ENG-3711)
- The bundled Geist UI font now ships upstream v1.9.2's full variable TTF (covering Latin Extended letters such as č, š, ž, ć, đ and arrows at every UI weight on desktop and phone) alongside a small Noto Sans Symbols 2 fallback subset for checkmarks, checkboxes and disclosure triangles.
- Stage chains now keep each handed-off stage pane's last reply for `pitwall read @<pane-id>` until daemon restart or closed-tab history eviction, and `pitwall wait --children` lists each finished stage's pane id on the worker's line. Pitwall also adds a stage prompt line so only the last stage (or a standalone named agent) is told to push and open the pull request unless the brief says otherwise, while earlier stages commit without pushing; `engineer` and `frontend` no longer tell themselves to open a pull request.
- The pitwall skill teaches orchestrators named agents: start a worker by role with `--as`, check picks with `pitwall agents ls` and `why`, pin a model with `pitwall fleet cast`, and leave a designer chain's sign-off form to the user. The skill also lists v0.4.0 to v0.5.2's copy as released, so installing over that copy updates it.
- Fleet view: stays open in the tab it was opened in instead of closing when you switch tabs or click Show in the inspector; switching back restores its scope, selected worker and scroll, covering views (Board, Monitor, Find, the reader and Settings) return to it when they close, opening it in another tab moves it there, and closing its tab drops it.
- Crew rows show the worker's current agent role on desktop and phone. Desktop rows also show the agent's face and the subagent type when available.
- The phone sends pictures to an Antigravity tab. It refused them with "This agent does not take pictures", though the desktop already sent them.

## v0.5.2

- Phone: a Usage tab in the bottom bar shows the plan limits and the models' tokens and cost of every paired machine, a limit several machines report shown once.

## v0.5.1

- Phone: the Since you left card steps aside while the composer has the keyboard, so a long draft and the send row stay above the keyboard instead of being cut off.

## v0.5.0

- The `aide` keymap preset binds Alt+F alongside Ctrl+Alt+F for `toggle_fleet`. The window takes `toggle_fleet` only when the session has a fleet or the fleet view is open; otherwise Alt+F passes through to the focused pane so shells keep forward-word. Settings › Shortcuts lists all chords for `toggle_fleet` and lets you rebind them.
- Named agents now show their own face (a portrait image next to the agent file when present, else the agent's glyph on its color) with the model family mark in a lower-right corner badge across the sidebar, fleet lanes, a new Company row above the fleet map, the inspector Cast section, the native and web phone views, in-window notification toasts and Linux desktop notifications, while workers without a named agent keep the regular agent mark. Portraits support PNG, WebP, JPEG and safe SVG, stay confined to the agent's folder, are cached once per face and fall back to the glyph on any error.
- The sidebar row and its hover card now derive a tab's state from one shared model function, and the hover card uses the row's state mark and label so Background, Watching, PR open and multi-pane tabs always match.
- Fleet view: each worker's head sits on the stage it reached and shows its current state and time in it, such as "working 8m", "pushed · idle 4m" or "needs you 3m", ticking live. A turn that ends without DONE or a question reads idle, and after 10 minutes idle before PR it reads stalled, with an amber ring. BLOCKED reads needs you. Each turn's outcome is saved, so this survives restarts. Done is a lighter green with a check ring, merged is solid green, and idle is the only grey. A legend under the map lists the states and symbols, and every state line meets 3:1 contrast on the built-in themes. The map centers in the window and scrolls when it doesn't fit, orchestrator pills bracket their own rows, and a repo with no remote shows its local default branch. Desktop and phone open on the focused tab's own fleet, with All orchestrators one pick away. The Crew timeline uses the same colors.
- Added named-agent stages and designer sign-off: `--as designer` opens a sign-off form above notification toasts on `DONE` with the designer's summary, spec path and worktree screenshots (`<image>` in `pitwall form`, hidden from older windows below protocol level 127), offering Build it (which casts and respawns the next stage asynchronously in the same worktree carrying forward the spec path and last report, reopening the form with the error on failure) or Send back with a note via `pitwall send`, while cancelling keeps sign-off pending for the tab's Reply button; later `hands_off_to` stages (`frontend` to `reviewer`, `reviewer` to `qa`) advance automatically on `DONE` with `reviewer` cast from another model family than the code author, a reviewer `FIX` verdict hands back to the author stage with findings, CI escalation respawns target the code-authoring stage, stage progress and in-flight hand-offs persist across daemon restarts, and `pitwall ls --json` and the fleet inspector show the current stage and chain.
- Wired named agent casting into the daemon and CLI: `pitwall worktree new <branch> --as <agent> [-- "<task>"]` casts a model from the layered roster, quota, cycle cast (`pitwall fleet cast`) and author family, resolves the matching preset at the agent's effort, checks and injects skills per CLI (slashing the first and pasting the rest on Claude, pasting all on Codex, slashing all on agy, and pasting back on Codex resume) before the contract, role brief and task, and shows the agent name and loaded skills in the fleet inspector and sidebar hover card; added `pitwall agents ls [--json]`, `pitwall agents why <agent>` and `pitwall models [--sources]`.
- Added `[models]` (`providers_off` and `[models.<id>]` score overrides for `intel`, `ui_taste`, `writing` and `cost`) and `[agents]` (`skills`, `[agents.<name>] skills` and `[agents.<name>.ranks_by]`) configuration keys for named agent casting.
- `timing.jsonl` rows and fleet outcome records accept an optional `agent` field for the named agent a worker played, and Settings, Timing and Settings, Fleet show a per-agent-and-model results table with runs, merged share, first-try merges, CI bounces, respawns and median time to pull request.
- Multi-host windows (`[[hosts]]` with `window = true`) now keep fleet plans, turn headlines and chat queues from every host and route messages naming their IDs back to the owning daemon.
- `pitwall form` now renders over its tab when `[[hosts]]` with `window = true` is configured, routes answers back to the owning daemon, accepts forms opened from managed chat tabs, and opens the tab and form when Reply is clicked on the sidebar card.
- Settings, Models: tune per-model axis scores (intelligence, UI taste, writing taste and cost), agent ranking weights, agent CLI providers (Use or Skip) and per-agent role skills with live auto-cast, stacked breakdown bars, board source disclosures and a config.toml preview.
- A message that names two skills, such as `/generate-html ... /ux-ui:ux-ui`, shows once in a Claude tab's chat. Claude Code writes a line per skill, and pitwall drew each one as its own message.
- Crew shows its expand button, and a bare F opens the fleet view, only when Crew lists a worker tab. A Crew of subagents alone no longer offers an empty map.

## v0.4.0

- Fleet view: a transit map of every worker from Claimed through Working, Pushed, PR and CI into its repository's default branch, with each agent's mark and model, group and stacked pull requests, queued tickets and what they wait for, and a hover card with the worker's crew. Workers group by repository and pull request stack, and linked worktrees share one rail. Up and Down step through the workers, and a window narrower than the map scrolls sideways. A stacked pull request takes hover and clicks beyond its ring only while its CI hatch shows. A failed worker with a recorded respawn, automatic or with Respawn as, reads "Respawned" while its own pull request's checks are red, unless it needs an answer.
- The fleet view shows one orchestrator or the whole session. `pitwall fleet choose` saves the choice for the session, and desktop windows showing that session follow it whenever it changes. With no saved choice a window starts on all orchestrators. Picking another scope in the menu holds for that window until the saved choice changes again or the window switches session. The phone always lists every lane.
- Fleet message arrows are off by default. Each sender and recipient pair gets one arrow. M switches them between Off and Live, which draws the last 15 minutes and keeps, dimmed, older arrows that touch the selected worker, back to midnight. The Messages menu also offers Today, which shows the session's messages since midnight across every retained page.
- Crew's expand button opens the fleet view over the panes and the agent panel. So do `toggle_fleet` (Ctrl+Alt+F, Cmd+Option+F in mac) and a bare F once you click Crew. Esc closes a peek first, then an open Fleet menu, then cancels a pending Respawn as, then closes the view, and the keyboard goes back to what had it. Space closes a peek too. The panes behind the view stay unseen; Find and other commands for the active pane close it and show their pane first.
- The fleet view's inspector shows the selected worker's timebox meter, its question with Crew's answer buttons, its last messages and their delivery, its own crew and subagents, its driver with why it was picked and the one it replaced, its branch and the base its pull request targets. Enter shows its tab, Space peeks at it, and approval shortcuts and palette approvals answer the worker in the inspector or the pane in the peek.
- Respawn as starts another preset on a worker's branch after you confirm. It replaces only that agent pane, and the new agent starts with a fresh CI retry count. If the start fails, the old agent keeps running with its retry count, and trying again clears the refusal.
- `pitwall fleet set`, `ls`, `choose` and `clear` manage an orchestrator's plan: tasks with their title, lane, preset, stack, base branch and what they wait for. Setting a task again replaces its plan fields and keeps its worker and outcome. Unknown lanes and presets and disabled lanes are refused, and set and clear accept the `@id` of a closed orchestrator. The plan describes the work and draws the map; it does not pick a worker's checkout or its pull request base. Pitwall checks the waits for unknown tasks and cycles, and the orchestrator still decides when to start the next task.
- `pitwall worktree new` takes `--ticket`, `--title` and `--stack` to record the work on the new tab. Started from the orchestrator's own pane on the same machine, a `--ticket` that matches a planned task binds the worker to it and takes it out of the queue. `--routing` or `--driver` with `--reason` change routing for one start, and all three need `--lane`. Local launches resolve the preset's executable and a relative contract path in the calling shell. Starting a task again returns its live tab. If that tab has closed, or the task points at a missing tab with no recorded start, the start is refused; remove and re-add the task, changing any waits on it in the same patch, to start another worker.
- Fleet config accepts ordered `fallbacks` per lane and adds `routing`, `limit_fallback_at` and `[fleet.concurrency]`. Routing defaults to `static`, so existing configs behave as before.
- Fleet workers pick their preset at launch. Auto routing skips a preset at its usage threshold, at its agent's worker cap, or cooling down after a recognized rate-limit report, and records the pick, its reason and the skipped presets on the worker. Claude and Codex usage count, and so do Antigravity's quota groups: an agy preset on the default account profile whose model is in a group with a window at the threshold is skipped, and a model in no group counts as unknown and stays eligible. A named limit such as Codex Spark's applies only to the models it covers, versioned Spark models included. Cooldowns are per account and agent, and ordinary agent replies and user tabs do not start them. A launch with no eligible preset fails with the skipped presets and, when known, the earliest time a usage-blocked preset has all its blocking windows reset.
- With `escalate = "respawn"`, a worker whose open pull request fails on a new commit after Pitwall sent it the failures of two commits gets one new agent: the lane's next preset, or the big lane's first preset when the lane has none left, or the same preset when neither exists. Each task escalates once, across daemon restarts. If the new agent fails to start, the old one keeps running and the orchestrator is told. The task keeps its original start, each attempt's timebox and the previous preset and model.
- Pitwall records each fleet task's first pull request, distinct failing commits, respawns, drivers and merge or closure. The last recorded outcome stays after the worker tab closes. While the orchestrator's tab is open, a stack's group pull request reuses a matching tab's lookup from the same repository, or else is polled in the orchestrator's repository.
- Settings, Fleet edits each lane as an ordered list of presets (add, move up or down, remove) and sets routing, the limit threshold and per-agent concurrency caps, with config errors shown under the setting they affect. Caps and the threshold take typed values as well as the plus and minus buttons, and Escalate repeat red is a dropdown that describes the whole respawn ladder. An Outcomes table shows, per preset, the current repository's first-try merges, CI bounces, respawns and median time to the first pull request over 30 days, and says when timing.jsonl no longer covers the whole window. Renaming or deleting a preset updates the lanes' lists in the same write, and a lane that names a missing preset lists it, marked, with its remove button.
- Pitwall keeps a local history of redacted fleet messages: sends, queued sends, answers, nudges and CI notices, in send order across pages and daemon restarts. Automatic review and pull request notices show Pitwall as the sender.
- The phone app has a Fleet screen: every worker grouped by repository and stack, with the ones that need you pinned on top and their machine and stack shown, a stage stepper from Claimed to Merged, the driver and a running timebox meter, and queued tickets with what they wait for. A tap opens a worker's sheet with its question and answers, its messages (Off, Live or Today) and their delivery, its own crew and subagents, driver and reason, branch and where it lands. The sheet refreshes its messages when it reopens and after a reconnect. A Fleet bar on Tabs and Agents and a button in the Crew sheet open it, Back returns to the chat and draft you came from, and Crew lanes show the driver and timebox.
- WebSocket clients can read and subscribe to fleet plans, and local scripts can read usage. Plans change only over the local socket.
- Paired phones can read fleet plans, live lane changes and the retained fleet message journal, and tell apart paired machines that share a session name. The message API pages back through an orchestrator's history after its tab closes.
- Fleet shows a branch as pushed when the observed origin branch contains the local commit, even if origin has newer commits.
- A tab whose pull request targets another branch, such as a stacked fleet worker, counts its diff against that branch instead of the default one, so the sidebar shows only its own changes. Before it has a pull request, a worker counts against its fleet task's base branch, and a worktree made with `pitwall worktree new --from` against the branch it came from.
- Hovering a tab that started workers shows its crew on the hover card: a mini lane per worker tab and subagent, drawn as Crew draws them, under a "Crew · 4 workers, 1 subagent" line. When the orchestrator is a chat, the card also names its model and effort beside its state, such as "Opus medium". Subagents show for a chat, and for a terminal agent while its tab is the one the side panel follows.
- The settings dropdowns and the board's Scope menu take the keyboard when they open: Up and Down move through the choices, Enter picks one, Esc closes the list. Settings dropdowns stay inside the window and scroll, and the mouse wheel keeps its place after arrow-key moves.
- Settings preserves the model and effort when saving agent presets that use `.exe` commands.
- Settings, Usage and the live side panel include Antigravity (agy) sessions, with per-step tokens from `transcript_full.jsonl` that stay current as a transcript grows, counting a step agy writes again once. Stop all in agy ends its pending subagent calls in the live panel. Models with an effort suffix price as their base model, so Claude models run through agy price as Claude, and models without a verified list price show their tokens and mark the cost unpriced instead of $0.
- Settings, Limits reads Antigravity's quota groups from `agy usage --json` every 5 minutes and when Usage opens, with each group's description from agy. A failed read or a missing `agy` keeps the last good result; before the first good read the row says Quota unknown. The web Usage response carries each limit's optional `description`.

## v0.3.26

- Timing gives sleeps, polling loops outside GitHub commands, and Pitwall waits their own categories. The report counts turns with unknown wait reasons. Agent errors groups no-match searches, full-command cleanup failures, and missing Python modules by cause.
- Agent popups get buttons on the desktop and the phone: folder trust for Claude Code, Codex and agy, Claude Code's auto mode questions, Codex's update, hook review and full access prompts, onboarding notes, exit and rewind confirms, pickers and sliders. pitwall reads the popup off the screen, so it works with no hook too, and a button reads the screen again before every key it sends. A Claude Code plan's "Yes, and use auto mode" gets its own button beside Approve plan. A popup with no safe button shows Open tab.
- An Antigravity `/compact` shows "Compacting conversation… 5s" in the desktop chat, as its TUI does, instead of a thought row reading "Thinking 2562047h 47m". A thinking row whose start time is unknown no longer counts from year 1.
- Table cells in the desktop chat select as text: drag over part of a cell, or across cells, as in a paragraph. Before, a table selected only as a whole. Cells in one row still copy a tab apart, so a pasted row fills a sheet's columns, and a path in a cell opens on click as it does in a paragraph.
- Codex 0.173 panes fill their desktop chat again. Codex 0.173 starts a daemon-updater that restarts the shared app-server as its child, and pitwall took that app-server's hooks for a nested agent's and dropped them, so a pane's SessionID stayed empty.
- The inbox dock over the chat composer has a dismiss button (×) on CI-failed and blocked rows. A dismissed row stays hidden until it leaves the inbox, so the same tab failing again shows again.
- Plan comments in the desktop chat: click a block of a plan waiting for approval to comment on it, as in the review view, then Send N comments sends them as one change request in plan order. It never approves. Comments stay with the plan until sent, and a line says when the plan went without them.
- A Claude Code plan prompt in a narrow pane, where "Would you like to proceed?" wraps onto two lines, now reads as a plan, so Refine and plan comments reach it instead of failing with "the pane shows no prompt to deny". Screen patterns version 2.
- Messages queued behind a running turn now say what they wait on. The line over the queue reads "After this turn (running 3m): 2 subagents, npm test" on the desktop, in Ledger and Column, and on the phone. It counts the turn's running subagents and background shell commands, and names a single command. With none, it shows only the elapsed time. The reasons a queue waits after the turn ended are unchanged.

## v0.3.25

- Phone bottom navigation bar: replaced the top Tabs and Agents segmented bar on the list screen with a bottom navigation bar (icon over label, foreground color with primary indicator when selected, muted when inactive, needs-you count badge on Agents, 60dp touch targets, top hairline and sidebar fill), shown only on the list screen and hidden while the soft keyboard is open so list and feed content scroll strictly above it.
- The working spinner on the desktop chat composer's status line turns again. It drew a fixed quarter ring that only refreshed with the elapsed time, so a working agent looked stuck. With reduce motion on, it holds still.
- Phone chat Crew button: removed the floating "Crew · N" chip row under the title pill so replies start right under the header, moved Crew to a quiet chip at the right end of the composer's tool row (people icon and lane count, with an amber dot when a worker needs you or a blue spinner while one works), and added Crew as the first item of the title pill's tab menu with its count and needs-you dot.

## v0.3.24

- Crew sections and segment durations: split Crew lanes into a `Workers` section above a `Subagents` section with sidebar-style hairline dividers and counts when both kinds are present (hiding headers when only one kind appears, while keeping the shared time axis, legend, and tab/chip counts), added desktop track hover tooltips showing each segment's state, wall-clock span, and duration (with at least a 6px hit target and hoverable idle gaps between segments), and added a quiet per-state duration summary line inside open worker lanes on both desktop and phone.
- Reply text in the desktop chat now uses the chat column's full width, as tables and code already did, instead of stopping near 72 characters. `[chat] width` (comfortable, standard or full) still sets how wide the column grows.
- Phone app polish pass across every screen: raised undersized touch targets (session picker, step pills, New messages pill, Since you left dismiss, and Check daily toggle row) to 44dp+, added clear loading spinners and empty states (connecting list, camera startup, New tab, Screen, earlier chat history, and empty transcript), fixed offline disabling and working Screen Retry, unified radii, borders, scrims, and effort labels with the desktop theme, added an Open screen shortcut for terminal menu prompts, healed streaming markdown while replies arrive, switched armed Close tab to danger red, and cleaned up Settings cards, update progress bars, and markdown reader paths.
- Phone Crew sheet polish: infer older daemons' unrecognized Moving worker chips as idle (mapping `working`, `PR open`, `ready to merge`, and `review` explicitly), show "Sent" when an older daemon returns only a message id from `/api/send`, re-send the subagent feed after mid-stream chat resets, filter stale subagents before streaming `feed`, key open worker `/api/peek` refreshes on that worker's own `At`/`State`/`Queued`, and re-open needs-you lanes while clearing stale feedback on a new prompt.
- Phone Crew sheet: replaced the Android app's Work sheet and "Work · N" chip with the Crew sheet and "Crew · N" chip showing one shared-timeline lane per child worker and running or recent subagent (reusing the desktop's lane states, history, 5-minute finished-subagent grace window, and dynamic legend), auto-opened needs-you lanes at the top with safe inline answering (approvals via `/api/answer`, menus via `/api/press`, button-only forms via `/api/form`, and replies reporting delivered or queued), and expandable worker drawers with on-demand redacted peeks (`/api/peek`), PR/CI badges, queued messages, messaging, Open chat, and Kill confirmation.
- A finished Claude subagent, such as a review, leaves the Crew tab 5 minutes after it ends instead of staying for 2 hours. Subagents of the turn that is still running stay while it runs.

## v0.3.23

- Crew tab polish: open worker peeks now show an agent pane's latest assistant text and running tool call from its pane chat (falling back to live screen reply, thought, and running command before assistant text lands, subscribing only while a drawer is open, and keeping raw non-blank screen tails only for plain shells) with two-line wrapping before an ellipsis, center legend swatches on their labels' x-height with even spacing, apply the two-hour window to unclosed turns and stale running subagents, keep old idle workers from stretching the time axis, and avoid rebuilding Crew items repeatedly each frame.
- A message or reply in the chat now shows HTML as typed, such as a pasted `<script>` tag, instead of hiding the tag and showing only the text around it. Images, `<br>` and `<details>` folds still render, and the file reader still hides tags as GitHub does.

## v0.3.22

- Crew tab polish: finished subagents drop out once older than two hours (unless finished in the current turn) so idle tabs hide Crew instead of stretching the axis to days, the Crew tab count matches the drawn lanes, lane rows give names the full column width with the full name on hover and move the "subagent" tag into the open drawer, the legend lists only states present in the drawn lanes (including done and idle) and hides when redundant, and axis ticks align to the track timeline.
- Crew lanes no longer show an idle worker as working with a spinner. A worker tab with no agent activity, or an agent between turns without a pull request, now draws a muted "idle" lane, matching the sidebar.

## v0.3.21

- The sidebar footer now shows one left-aligned row of quiet icon buttons with tooltips (settings, skillshare with its count badge when installed, detached tabs, and a new bar chart icon whose dropdown menu sets `[sidebar] machine_load` to Always, When overloaded, or Off), with the update button as a single refresh icon on the right edge only when an update is ready. Add folder moved out of the footer and stays reachable from the header "+" menu and the command palette.
- A mid-sentence `/skill` picked from the `/` menu (such as `/fleet`) in an Antigravity or Claude Code chat now prepends `/skill ` on send while keeping your text intact, so the agent runs the skill instead of ignoring it; free-text `/words` that were not picked are never rewritten, leading `/skill` prompts stay unchanged, Claude `-p` chats prepend at most one picked skill, Codex keeps `$skill` anywhere, and the composer highlights only commands and skills that will actually run.
- The right panel now opens with a Crew tab showing one live timeline lane per worker and Claude subagent, with working, CI running, PR open, needs you, failed, and merged segments on an adaptive time axis, a top "N needs you" banner, inline question answer buttons and free-text replies with delivered/queued status, inline 6-line screen peeks with PR/CI badges, queued counts, Open tab, and Kill confirmation. Flow is removed, Subagents merges into Crew, Timeline moves to the header's overflow menu, Plan becomes a compact "Plan N of M" header line, the old Workers rail beside orchestrator chats is removed, and the panel auto-opens the first time a tab starts a worker.
- The daemon now records per-worker lane state history across restarts (wire level 111) and reports per-pane send and answer delivery outcomes back to GUI clients while preserving queue order on rapid sends.
- Blocked tabs show how long they have waited. Pitwall reminds you once per unanswered approval, question or plan after 15 minutes.
- Timing breaks out approvals, questions and plans. It shows Antigravity time without measured tool durations as unattributed.
- Offline SSH hosts back off to five minutes between retries. Retry now still connects immediately.
- Pull request polling logs the failing GitHub endpoint once per consecutive failure. Slow checkpoints log the workspace, elapsed time and prompt timeout.
- Agent errors suggests how to find missing files and check executables before running them.

## v0.3.20

- Machine load rows in the sidebar footer now place each right-aligned percent value 3dp before its own graph (CPU value then trace, memory value then bar, disk value then bar) with 12dp gutters between columns, right-aligning the `cpu`, `mem` and `disk` headers over their numbers, placing `5 min` over the CPU trace, and leaving the autoscale ceiling label in the hover card so no second percentage sits beside the CPU reading.
- Machine load rows in the sidebar footer now open a hover card for every connected machine with load data (including hosts on older daemons without per-process detail, showing CPU trace, memory, disk and an update note), keep connected pre-load hosts visible with an "update pitwall for load" row while omitting offline hosts, use a compact "disk" header that fits without clipping, and autoscale the CPU trace y axis so low load stays readable with a quiet ceiling label on the row trace when the 95% warning rule is above the active scale.

## v0.3.19

- The desktop chat shows live working status once, in the composer's status line, instead of repeating a "Working for Ns" row in the transcript above it. When an agent reports no spinner row of its own, the composer status line counts elapsed time as "Working… 13s".
- `pitwall send` now prints on stderr whether the message was delivered right away or queued and why, accepts `--wait[=dur]` to block until it is typed (exit 4 when the daemon queued the message and then restarted or the connection closed, exit 1 when it closed before the daemon queued it, exit 124 on timeout noting whether the message is still queued or already being typed), and names the resolved session when run outside a pitwall pane. Agents sitting at their prompt with a background shell or subagent running count as ready for both `send` and `prompt` without being typed into during a self-started turn. Queued `send` messages persist across daemon restarts and handoffs when the pane's agent resumes, and dropped or failed deliveries surface loudly instead of vanishing silently.
- File paths in the chat open with Ctrl+click even inside a command, such as `xdg-open /path/to/page.html`, and absolute or `~/` paths in plain text are links too. Before, only a code span that held nothing but the path was a link.
- Machine load in the sidebar footer now shows a 5-minute CPU trace with memory and disk bars for each machine, and hovering or focusing a row opens a detail card with per-core load, memory, swap, disk totals and top CPU users grouped by tab or agent. Control it from Settings, Sidebar, Machine load (`always`, `warn`, `off`), by right-clicking the strip to hide it, or with Show machine load and Hide machine load in the command palette.
- Inline code in desktop chat replies and prompts now draws at the UI font's x-height in a theme-tinted purple that keeps 4.5:1 contrast on its chip, while code path links and normal links stay blue and underlined.

## v0.3.18

- A folded group of workers no longer adds a "9 working · Show all" row under its tab. The people chip on the tab row already shows the count and opens the list, and workers waiting on you still show while it is folded.
- Clear the focused pane's screen and scrollback while keeping the current prompt line, with **Clear pane** in the command palette or by binding `clear_pane` under `[keys]`. Full-screen apps on the alternate screen ignore it.
- Inactive panes in a split can now be dimmed with a subtle veil from the theme. Off by default; turn it on in Settings, Appearance, Dim inactive panes, or with `[appearance] dim_inactive_panes = "on"`. A single pane is never dimmed, and dimmed panes keep painting live output.
- Shift+click in a terminal pane extends the current selection from its anchor, keeping character, word, or line mode.
- A `/skill` message in the desktop chat keeps the skill name in a purple chip and wraps the full text across lines instead of cutting it to one line.
- Images sent with a queued message now reach Claude Code and show in the desktop and phone chats after delivery. Pitwall waits for Claude Code to attach each pasted image before pressing Enter, and reads image blocks on mid-turn queued messages from its transcript.
- With `send_failures_on_fail` (or `auto_send_failures`) on, pitwall sends the agent one short note when CI turns green after an earlier failure, and one short note when its pull request merges or closes.
- New worktrees support `sparse_checkout` patterns in `.pitwall/worktree.toml` (or `[worktrees]` in `config.toml`), running `git sparse-checkout` in cone mode when the patterns allow it before the agent starts.
- The sidebar footer shows CPU use, memory use and free disk for this machine and each connected Linux host, and warns when memory tops 90 percent, free disk drops under 5 percent, or CPU stays pegged for a minute. Warnings can be dismissed until the condition clears.
- Remote dev servers started by `--host` workers and `pitwall --host` tabs now work at `<folder>.<repo>.localhost:7778` through the existing ssh connection, and clicking a `localhost` link in a remote tab opens through that forward.

## v0.3.17

- The phone sets a Codex tab's model, effort and permissions. pitwall picks them in Codex's own /model and /permissions menus and presses s, so they hold for that session and Codex's config.toml stays as it was.

## v0.3.16

- The sidebar adopts a quieter rail layout: normal tabs sit flat on the canvas while active, blocked, plan-ready, and failed tabs elevate into 1dp-ringed cards with a full-width command drawer; Tree and Inbox move into a segmented bar with a waiting count; worker tabs connect via continuous rounded tree lines with a unified fold/count pill on line 2 and auto-fold fleets larger than four into a summary chip while keeping blocked workers visible.
- The chat no longer shows a live inset of the agent's terminal above the composer. It repeated the status line; Alt+T still shows the whole screen.
- The inbox dock under the chat, and Needs you on the phone, show only while something waits on you. The "moving" count is gone: the sidebar already shows which agents work.
- A /command or skill the agent knows, typed at the start of the chat box, shows as a purple chip, so you can tell it runs as a command.
- The Workers rail shows a working worker as the chat's status line does, with a blue spinner and "Working", instead of a gray pill.

## v0.3.15

- The phone app sends your message again when you tap Send. Since v0.3.11 the Stop check took the tap first, so nothing went out.
- A remote machine's header in the sidebar names it in the color its machine has, the one its left rule shows and its color picker sets, not always purple.

## v0.3.14

- The phone's chat reads at 15.5sp with 1.45 line spacing. A turn's tool calls fold into one line, such as "Worked 2m 14s · 6 tools · 1 failed", that you tap to open, and the files it edited show on one card under the reply, such as "Edited 2 files +18 −4".
- Worker reports show in the orchestrator's chat as cards, on the desktop and the phone. When a worker tab's turn ends, its card names the worker, its pull request and a status: Done when the reply's last line is DONE, Blocked when it is BLOCKED: and a reason, In progress otherwise. A click opens the worker's tab, or the report itself once the tab closed.
- While the agent in a pane chat works, the chat shows the last lines of its terminal screen in a card above the composer, at the right of the chat column. Open switches to the terminal; × closes the inset for that chat.
- The chat composer is quieter. The agent's status line and the queued
  messages sit at the top of the box. Drag a queued message by its grip to
  change its order. The model, effort and mode pickers are smaller and
  muted, and the placeholder names the keys on one line, such as "Enter
  queues · Ctrl+Enter steers".
- The chat's Tools menu has Headlines: each finished turn folds to one line, written by the agent's cheapest model when the turn ends, and a click opens it. The latest turn and one that asks you something stay open. Summaries off calls no model for them.
- The inbox dock: under every chat, above the box, one list of what waits on you in your other tabs and machines. Approvals have Deny and Allow, questions their answers with the recommended one starred, forms open, and failed CI and stopped agents open their tab. It folds to one line, and the phone's list shows the same items at the top as Needs you.
- The agent's reply in the chat reads at 15 sp and stops near 72 characters, in the Ledger layout too, so it stands out from the work rows around it. A report the agent writes between calls, such as Antigravity's findings, has a blue bar beside it, and short narration between calls draws smaller and muted.
- The phone's chat has a floating title pill in place of its top bar: the tab's name and its state, such as Needs you in amber or Working in blue. A tap opens the tab's menu, which now holds Screen with Restart and Close tab. The composer shows the agent's status line on top, lists queued messages with Move up and Remove, shows the model, effort and mode as quiet text, and has one hint line under it.
- A finished turn's work rolls up into one line, "Worked 2m 14s" with chips such as "6 tools", "2 files" and a red "1 test failed". Click it to see every call. Tools starts it open; Failed only, No tools and Zen start it folded, and Failed only keeps the failed calls under it. Ledger and Column both draw it.
- A turn's edit card has a bar of the lines added against removed, and its button reads Review. Ledger shows the card too.
- Sidebar tiles have no outlines. A live tab fills a shade lighter than the sidebar, a finished one has no box, the selected tab is tinted blue, and a tab that needs you is tinted amber, or red on an error. A remote machine's header names it in purple and "This machine" in gray, with a hairline to the tab count. A tab with workers shows a people icon and their count beside its time, blue while one works, in place of "3 workers · 3 working", and each worker hangs off a corner connector.
- An orchestrator's chat shows its workers in a rail at the right, grouped Needs you, Blocked, Moving and Done. Each row has a chip such as "1 for you", "CI failed" or "review", its age, and its machine. A click opens the worker's tab, and the x closes the rail. On the phone, a "Work · N" chip under the chat's title pill opens the same list as a sheet.
- The phone app has an Agents feed next to its tab tree: one card per agent across your paired machines, what needs you first (the same items as Needs you, which the feed hides) and the longest wait on top, then working, then done. Deny and Allow answer a permission prompt on its card. Swipe right to allow, or to open a question; swipe left to leave it for later. A tap opens the chat.

## v0.3.13

- An Antigravity tab's / menu lists the skills in ~/.agents/skills, the shared folder skillshare and other tools fill, as agy 1.5.18 does. A skill of the same name in ~/.gemini still wins.

## v0.3.12

- Zen mode keeps the agent's reports between tool calls: words of three lines or more, 240 characters or more, or a list, heading or table, also while the turn runs. Antigravity writes its findings mid-turn and then works on, so Zen hid them, and showed nothing at all of a running turn. Short narration such as "Let me check the tests" stays hidden.
- A sidebar tab whose agent is back at its prompt while something it started still runs (Background), or that watches its workers (Watching), draws its ring in gray, not in Working's blue. Blue now means an agent mid-turn.
- A sidebar tile's outline, and the selected tile's blue ring, is a crisp 1px line on all four sides. It was drawn across two pixels at half strength, so its top and bottom looked blurry and the window cut off its left and right halves.
- An [Image #N] chip, in a sent message and in the box while you type, centres its box and icon on the middle of the line's capitals. The box hung low, with more room under the text than over it, and the icon sat about a quarter em under the text's middle.
- A Claude Code question with option previews has no "Type something" row, and pitwall refused a typed answer to it with "is not an option and this question does not accept a custom answer". Now the desktop question card, the phone's question card and the phone page take a typed answer there: pitwall picks "Chat about this", which closes the question, and sends your text to Claude as a message.
- 1px rings look the same on all four sides at scale 1: the header's count badge, the sidebar's reply field, the keyboard cursor, drop targets, the board's cards and key hints, the chat's image thumbnails, the composer's image and quote chips and their edit field, a dialog's error ring, Skillshare's checkboxes and markdown task boxes. Each was a line centred on the edge, which blurred its top and bottom over two pixels and lost the outer half of its sides. It is now one full pixel inside the edge.
- Come back to a Claude Code, Codex or Antigravity tab after 5 minutes or more away, with its agent busy meanwhile, and pitwall says what happened: how long you were gone, the agent's state now, the files edited, the commands run, the last failed one and the test result. With Summaries on (the default, in Settings or `[chat] away_summary`), the chat's agent adds two lines on its cheapest model, once per return: where the work stands and what it needs from you. Watching the agent in its terminal, or a chat tab switched to its terminal, a card floats at the bottom of the pane without taking the keys; typing, Escape or its x closes it, and Open chat shows the chat. A phone counts as watching only in the foreground with the chat open. In the chat, on the phone and on the phone page, a marker in the log sits above the first message you missed, with the card above the box only when what you missed is taller than the view. `pitwall away [tab]` prints the cards for scripts and orchestrator agents, `pitwall away --dismiss` clears one, and `pitwall ls --json` rows carry `away`. Closing a card anywhere clears it everywhere.

## v0.3.11

- While a turn runs in a terminal tab, the line under the chat's composer shows the agent's own spinner row in place of "Working…", such as "Flibbertigibbeting… 11s · ↓ 789 tokens · thinking" for Claude Code, "Working… 5s" for Codex or "Running command… 12s" for Antigravity. That line no longer lists the Esc stop, / commands and @ files hints. An Antigravity thought no longer ends in "... 12s" in its Thinking row. A compaction's row in the transcript now shows its time and tokens too, as "Compacting conversation… 7s · ↓ 122 tokens". The Android app's chat shows the same row in place of its "Working:" line, and falls back to that line with an older daemon.
- An exited tab on the Android app has Restart under its chat, where its exit shows, and as a pill on its sidebar row, one tap each like the ⋯ menu's. A failed restart now says why; the menu's error used to land where the exited chat never showed it. The row lost the empty pill it drew for an exited tab, and the chat's "Exited 1" pill is gray, not green.
- The New tab form's folders show their name, then the path with `~` for home, cut in the middle, so repos that share a long prefix no longer look the same.
- Against an older pitwall, the app hides the Screen button, its keys, Open screen and Stop, as it already hid New tab, Close and Restart. A call that pitwall does not know says "Update pitwall on <machine> to use this" in place of "404 page not found", and a pairing address that is no pitwall page says so.
- The app's offline line and errors say what went wrong, such as "Nothing answers there: is pitwall's phone page on?", in place of Go's `Get "https://…": dial tcp …`. A machine with no tabs now shows its offline line, its name, and "No tabs are open. Tap + to start one." instead of a blank screen. A shell's chat says Terminal under its name.
- The phone page in a browser has the app's Screen view and keys, Stop, New tab, Restart and Close tab, each shown only when the computer's pitwall serves it, and Open screen where it said to answer a menu in the tab. The page no longer shows a message box on a tab that takes no messages, keeps "Offline, reconnecting" or + on the pairing screen, or names Antigravity "antigravity".
- The Screen view, in the app and on the page, returns to the list with "<tab> closed." when its tab closes, instead of reading on and showing the read's error. The page keeps a failed Stop's reason until the next Stop or the end of the turn, gives a chat's name the whole top line at 360px with the model chip under it, and keeps its pairing when a pairing link it already used is opened again.
- Every tab in the sidebar is its own tile, 4px apart: filled while it works, outlined once it is Done, Plan Ready or Parked, with a dimmer title. A working tab's dot pulses in place of the old shimmer across the row. The shown tab has a blue ring, and a tab that asks for approval or input has an amber one (red on an error), with the reason on its own line. Allow and Deny, Reply, Request changes… and an exited tab's Restart sit on a line of their own under it, so the state stays in view. Line 2 shows only the branch or folder: the +N -N diff counts left the sidebar rows, since they were often out of date, and stay in the hover card, the board and the details panel. Pills are gone: the time sits at the top of a right column and the state under it, as a dot and a word. Workers sit inside their tab's tile in 26px rows with a dot each, and every machine header reads the same: its name, its latency and its tab count, or "offline" in red.
- An Antigravity or Codex tab's chat shows the pictures sent with a prompt, as Claude Code's does. Both agents keep a prompt's pictures as files, which pitwall's readers skipped, so every such prompt showed as text alone. A Codex prompt that was only a picture did not show at all, and an Antigravity one showed as "(image)".
- The Android app has a Screen view for a terminal tab: the terminal button in the chat's header, or Open screen on the "waiting: a menu is open in the agent's terminal" line, shows the tab's screen as text, read again each second while it shows. Keys under it (Esc, Tab, Shift+Tab, Ctrl+C, Enter, the arrows and 1 to 9) press into the tab as `pitwall send-key` does, so a menu pitwall does not know, such as Claude Code's autocompact dialog, can be closed from the phone and the queued messages go in. A guarded tab refuses the keys. `daemon.log` gets a line for each key.
- While the agent works, the app's send button is Stop when the box is empty. It interrupts the turn as the window's Stop does.
- The phone app's message box has model, effort and mode dropdowns for Antigravity tabs, and a mode dropdown for Claude Code tabs. A pick goes in the way the desktop's chat sets it.
- The Android app starts tabs. The + in the sidebar's header opens New tab for the session shown: pick a folder of its tabs or type a path, an agent (Claude Code, Codex, Antigravity, a terminal or a preset), no worktree or a new one with its branch, and an optional first message. Start opens the tab on that machine, as `pitwall new` or `pitwall worktree new` would, and shows its chat. A chat's ⋯ menu closes the tab after a second tap, and restarts a tab whose command exited, resuming its agent's session when pitwall knows it. Each lands in `daemon.log`.

## v0.3.10

- Allow and Deny, on the phone and in the sidebar, answer only a menu that lists Yes first. Codex 0.172's Folder access screen, Claude Code's folder trust dialog and its model and effort pickers also end in "esc back" or "Esc to cancel", so pitwall showed Allow on them: Allow pressed a key the screen ignored, or picked the menu's first entry, and the phone said "Allowed." The phone now says to answer those in their tab.
- An answer that leaves the prompt on screen as it was reports "the prompt did not change after the key" instead of success.

## v0.3.9

- A terminal tab's chat draws the reply it streams as markdown from the start: headings, bold, italic, inline code, lists, code blocks, tables, links and quotes, read back from how Claude Code, Codex and agy style them on screen, with the lines they wrapped joined. It used to show the screen's plain text until the transcript's message landed, then jump to the markdown. A bold line stays bold, since the screen cannot tell it from a `##` heading. A Claude Code reply with a link in its first lines no longer shows twice for a moment once it lands.

## v0.3.8

- Answering a Claude question from its card works again when Claude Code 2.1.332 draws a bar down the left of the question. pitwall read the bar as part of the question and stopped with "Claude Code is on ..., not ...".
- A message with only an image goes in an Antigravity terminal pane. agy ignores Enter with no text, so pitwall types "(image)" after the picture.
- In Antigravity chats the / menu opens for a /word in the middle of the draft too, as in Claude chats: agy reads a skill named there.
- When ssh to a `[[hosts]]` machine waits on you, for a Tailscale SSH check, a password or code, or a host key, the window says so under the machine's name with the check's link, `pitwall host login <name>` and **Retry now**, instead of only "timed out". It stops retrying every 30 seconds into the prompt: it connects once `pitwall host login` opens the shared connection, or tries again after 5 minutes. `pitwall --host` and `--host` commands print what ssh said and the same fix.
- The New task prompt and the sidebar's reply sheet have the chat's / menu: every command at the start, skills and custom commands for a /word mid-draft. New task lists the picked Claude Code or Antigravity agent's commands for the picked folder; the reply sheet lists those of the agent it answers. Enter or Tab picks, Esc closes only the menu.
- Codex chats list Codex's skills. A $word anywhere in the draft opens a menu of them, and a pick writes `$name`, which Codex 0.172 reads as the skill mid-sentence; at the draft's start / lists them after the built-ins and picks them as `$name` too. A pane chat reads the skills from the project's `.agents/skills` and `.codex/skills` folders, `~/.agents/skills`, `$CODEX_HOME/skills`, the plugins' cache and Codex's own, again within about two seconds of a change; a New task chat asks Codex's app-server and follows its `skills/changed`. A message that ends in a `$skill` now reaches a Codex pane: Codex's skill menu had taken the Enter.
- The phone page and the Android app have the / menu: a /word at the start of the draft lists the chat's commands, one later in the draft lists skills (Claude Code and Antigravity), and a tap puts the command in place of the word. The daemon sends each chat's commands on the phone's stream; an older daemon sends none and the phone shows no menu.

## v0.3.7

- Closing a window no longer makes the daemon open every chat's log and keep them open until it stops. It came with v0.3.5.

## v0.3.6

- Closing the window no longer loads every chat's log. Since v0.3.5 the daemon read each chat's transcript from disk when a window went, only to drop the window from that chat's subscribers, so 200 restored chats meant 200 logs read and held open until shutdown. A chat that shuts down no longer reopens its log either.
- The chat's / menu opens for a /word anywhere in the draft, not only at its start. Mid-draft it lists skills and custom commands for Claude chats; a pick replaces only that word.
- A message's pictures show above its text, as thumbnails lined up with the text's left edge, in Ledger and Column alike. In a Claude Code pane, a pasted picture no longer turns into a grey `image-1.png` chip for good once the transcript grows: after the pane chat re-read its transcript's tail, the daemon had forgotten where older messages were and answered "gone" when the window asked for the picture. While a picture loads, its thumbnail shows an empty frame with its number. The chip now shows only when the picture really is gone, and its tooltip says why.

## v0.3.5

- Image chips in a message (`[Image #N]`) flow like words: the first one starts at the text's left edge, and a chip has the same one-space gap to the next chip as to the next word. Before, each chip had a few stray pixels in front of it, so a message started indented and two chips sat farther apart than a chip and its text.
- A chat row's hover and pressed fill has rounded corners like the buttons around it, with a 2px gap at its sides: tool calls, thinking, the work log, subagent calls, the task list and the files in a changes card. The count cells in the Skillshare view round theirs too.
- Answering a Claude Code question from the chat card no longer stops with `Claude Code is on "│ …"` when an option has a preview taller than the option list. The box then starts beside the question, and pitwall read its rows as part of the question, so the question never matched the card's.
- A pane's conversation reaches the window, the phone and web clients as it happens. The daemon keeps one reader per Claude Code, Codex or Antigravity pane and pushes what changed to everyone who has the chat open, when the pane's hooks, its screen, its OSC 7501 reports, the queue or (on Linux, through inotify on the transcript's folder) the transcript change, instead of the window reading it every 150 ms and the phone parsing the transcript again every 400 ms with a reader of its own. The phone now shows a live Claude Code or Codex pane exactly as the desktop chat does; an exited pane's transcript is still read on its own. Needs a daemon and window at protocol level 100 (`ChatSubscribe`); either one older keeps polling.

- The phone shows an Antigravity pane's conversation. It read agy's transcript with a parser for another agent's format and found nothing, so the chat stayed empty; it now shows what the desktop chat shows.
- Your own messages in the chat, and the ones other agents send into a pane with `pitwall send` or `pitwall prompt`, render as markdown the way replies do: bold, inline code, lists, quotes, fenced code blocks and links, in your text color, on the desktop (Ledger and Column) and in the phone app. A message with no markdown draws exactly as before. Image chips and thumbnails stay, Copy and Edit still take the text as you typed it, and selecting a whole message copies it as typed. A list numbered `1)` keeps its `1)` instead of turning into `1.`, in replies too.
- With the statusline installed, a Claude pane's chat and phone tab take the model, effort and context window from Claude Code's own statusLine JSON instead of reading them off the screen and estimating the window. `pitwall statusline` sends them to the daemon without delaying the status line, and the daemon falls back to the screen and the estimate when the report is for another session or the pane has worked 15 minutes without one.
- Codex and Antigravity chats from New task get the terminal view Claude chats have: Terminal in the header, or Alt+T, stops a running turn and opens `codex resume --no-daemon` or `agy --conversation` on the same conversation, in the chat's model, effort and mode. Back to chat quits the TUI, adds the turns you ran there to the chat, and continues the conversation. The daemon now runs Codex chats (`pitwall chat new --provider codex`) when `codex` is on PATH.

## v0.3.4

- The phone app lays out on the whole window again. v0.3.3 applied Android's window insets on top of a window Android already keeps clear of the bars and the keyboard, so the chat squeezed into a strip under the header with the keyboard up.
- TestManyImages skips the server's keepalive pings, so it no longer fails when a slow CI run outlasts the 30-second ping interval.
- The chat's / menu lists Claude Code's account-gated commands, such as `/remote-control` (`/rc`), `/teleport`, `/background` and `/diff`, so typing them no longer picks a skill instead.
- `pitwall split --wait` no longer fails with "cannot identify the new pane from daemon state" when the command exits before the daemon sends a state with its pane in it: the pane exit names it.
- Ledger chat layout: the text column is now exactly as wide as the composer card and shares its left and right edges, with the time and name gutter hanging to its left; on panes too narrow for that, the time and name sit above each row's text. Your own messages are ledger rows like the agent's (time, You, text) with no bubble, and Copy, Edit and Rewind show on hover at the row's bottom right.
- The / menu of Codex and Antigravity chats takes their aliases, such as Codex's `/quit` and `/btw` and agy's `/settings` and `/cs`, and lists Codex's `/apps` and agy 1.5.14's `/projects`, `/record` and `/thinking`. agy's commands use agy's own menu wording and no longer offer `/plugins`, which agy rejects. A typed alias with an argument, such as `/rc phone`, now opens the terminal as its command does.
- The desktop chat queues by default again: Enter while the agent works puts the message above the box at once, under a line that says it goes when the turn ends, so it never looks swallowed. Ctrl+Enter (Cmd+Enter on macOS) steers: it sends the message into the running turn with every queued message ahead of it, in order, as one message, and the queue empties; on an empty box it steers the queue alone, and while idle it sends with the queue first. A queued slash or `!` command keeps its place. Claude Code, Codex and Antigravity take it in pane chats and New task chats; an agent that takes nothing mid-turn (a New task Antigravity chat) queues on Ctrl+Enter too and says so, where Ctrl+Enter used to stop its turn. `[chat] follow_up = "steer"` keeps Enter steering and Ctrl+Enter queuing, the queue now going along with a steer. The placeholder names the keys. Needs a daemon at protocol level 99 (`ChatSend.Join`); with an older daemon Ctrl+Enter steers the draft alone.

## v0.3.3

- Added script- and agent-friendly CLI automation built on pitwall's JSON-lines control socket (`$PITWALL_SOCKET`, now served on Linux, macOS, and Windows): `pitwall events [--json] [--session S] [--pane P]` streams agent state, title, tab, PR state, queued-message, turn-end and exit events; `pitwall send-key <pane> <key>...` sends mode-encoded keys by name (honoring guarded tabs); `pitwall new --wait` and `pitwall split --wait` (with `--json` and `--timeout`) wait for command exit and exit with its code; `pitwall read <pane> --screen|--scrollback [--lines N] --format text|ansi|html` and `pitwall scrollback --format` export plain text, ANSI colors or self-contained themed HTML; `pitwall api` sends raw JSON-lines commands as an escape hatch; and the Claude Code and Codex `SessionStart` hook emits a short `additionalContext` line with the agent's pane id and tab.
- Multi-question and multi-select prompts in the desktop chat (Column and Ledger), phone app, and phone web page now show one question at a time with clickable pill step chips (checked as each step is answered), `←`/`→` and Back/Next navigation keeping earlier picks, option previews on hover or selection, checkboxes with Next/Enter on multi-select, and a mirrored Review/Submit step for Claude Code. For TUI pane chats (Claude Code, Codex, and Antigravity), pitwall drives the agent's question screen step by step, checks before and after every step that the TUI is on the expected question (stopping with a clear note instead of guessing on a mismatch), moves the card along when answered directly in the TUI, and closes the card if the agent withdraws the question.
- Detect Antigravity (`agy`) permission prompts, questions, folder-trust prompts and plan approvals from the pane's screen within about two seconds whenever hooks report working and OSC 7501 is missing or overwritten, extracting the command or question detail, showing sidebar/board buttons (`Always`, `Allow`, `Deny`, question options, `Trust`/`Don't trust`, `Approve plan`) and desktop chat approval/question/plan cards, sending desktop and phone notifications, and recording wait time in `timing.jsonl`; also add a 10-second `ScreenForm` safety net for every agent (Claude Code, Codex, Antigravity and others) when a hook is missed while ignoring menus the user opened in the TUI.
- TestReplyHoldsEnterForMenu waits for the pane's writes and expects the held reply to be cleared with Ctrl+U, so it no longer fails at random in CI.
- Sending a message in an Antigravity (`agy`) pane chat while it is working no longer drops the Enter key or leaves text stuck in agy's input box: screen and form checks (`FormUp`, `Choosing`, `ReadScreenOf`) now use each agent's own rules instead of treating agy's `esc to cancel` working footer as a Claude/Codex form. When a real menu or form is open in any agent's terminal, pitwall checks before typing (and clears the box if one opens mid-paste) and holds the message visibly in the chat queue with "Waiting: a menu is open in the agent's terminal" until the menu closes; other send failures return a failed row with Retry instead of dropping the message silently.
- Import Ghostty and iTerm2 (`.itermcolors`) color schemes with `pitwall theme import <file|dir|name>` or the Import theme button in Settings, Appearance. Terminal colors (the 16-color palette, background, foreground, cursor and selection) map directly, and UI surfaces, borders, muted text, primary and status colors are derived to meet WCAG AA contrast; saved themes live in `themes/<name>.toml` and show as cards in Settings.
- Follow the system's light and dark appearance with `[appearance] follow_system = true`, `theme_light` and `theme_dark` (or `[theme] name = "system"`), switching live via the XDG Desktop Portal on Linux, macOS appearance preferences and Windows registry settings. Settings, Appearance shows Light theme and Dark theme dropdown pickers when Follow system is on.
- Bundle four additional MIT-licensed themes: `catppuccin-latte`, `nord`, `gruvbox-dark` and `rose-pine-dawn`.
- Built-in Tailscale (`tsnet`) for the phone page, behind an opt-in (`pitwall remote tailscale on|off|status`, `[remote.tailscale]`, and Settings, Phone): the daemon joins your tailnet in userspace as its own device (`pitwall-<hostname>`, with isolated state under `remote/tsnet/` so it never disturbs system or userspace `tailscaled` daemons), serves the phone page over HTTPS with Tailscale's certificate, and authorizes requests by Tailscale `WhoIs` identity (the owner user by default, plus optional `allow_users` and `allow_tags`) so your phone opens the page with no `tailscale serve` and no pairing step. Paired-device tokens and the loopback listener keep working beside it, and turning it off logs the node out cleanly (`--delete-state` also deletes its saved state).
- An Antigravity pane's subagents no longer hijack the pane's session, transcript, turn state or `agy --conversation` resume command: subagent hooks leave the main conversation in charge while keeping its silence timer active, waiting main-agent Stops (`fullyIdle: false`) stay working, panes already saved with a subagent's session ID return to their main conversation on load, and Antigravity subagents now show as cards with their calls and replies in the desktop pane chat.
- Add a second desktop chat layout, **Ledger**, picked in Settings (**Chat layout**, Column | Ledger) or `[chat] layout = "ledger"`. It switches live while keeping your scroll position and shares every feature with Column: centered at any window width with a time and agent gutter beside a 768 dp text column, each tool call as its own row (following `[chat] tool_calls`), right-aligned user message bubbles, a plan and changed-files strip under the header, compact approval cards, and a floating composer card with a bottom fade and quiet status line.
- The phone page's "Open the full client" now exposes chat and usage capabilities over `/ws`, image attachment previews render under CSP (`blob:` allowed and `#attachment` styled), `/api/pair` and mutating remote endpoints enforce same-origin checks with per-IP rate limiting, and WebSocket connections enforce RFC 6455 close-frame bounds, queue buffer reuse, and periodic ping keepalives.
- Performance across the desktop UI, daemon, terminal emulator, git polling, and chat streaming is substantially faster: desktop enables sidebar view caching and caches board counts, Inbox mode caches scaled repo favicons per size, sidebar and board cull off-screen rows/columns, long chat transcripts cache layout/minimap rows (50k-item scroll ~17× faster, idle ~62× faster), tool code boxes shape in a single pass, `vt` and `gitstat` cut allocations and subprocess overhead, frame capture runs off the global daemon lock, and streaming chat deltas avoid full-history deep-equals and redundant JSON marshaling.
- Desktop and mobile UI/UX fixes: elevated popovers and toolbars have a distinct `HoverElevated` hover state, `reduce_motion` stops 10+ continuous pulse/shimmer/spinner/blink loops, the first-run no-agents banner wraps cleanly at default window width and the welcome modal traps Escape/typing, chat headers truncate titles/branches without clipping toolbar buttons, the terminal context menu supports arrow selection, the command palette and search overlays use a real text editor (paste/Unicode/cursor editing) with mouse-wheel scroll, `notify-send`/desktop alerts no longer block frame invalidation, URL opening validates schemes, worktree teardown uses safe process-group cancellation, managed session drivers bound child process trees and shutdown timeouts, and the Android phone app respects edge-to-edge system insets, shows offline error reasons, commits machine renames on Back, and fixes editor memory leaks and 120 Hz spinner burn.
- The desktop chat's context meter drops at once when a conversation compacts or clears instead of holding the pre-compaction percentage until the next reply. On Claude Code's `compact_boundary` (in pane chats, New task chats over stream-json, and the Flow panel), it uses the reported post-compaction token count when present or shows a neutral unknown state (`—`) until the next reply; Codex rollouts and app-server chats clear it on compaction and zeroed `token_count` events; and `/clear` or a new session in the same pane resets the meter immediately.
- Every clickable control in the desktop app — buttons, composer chips, menu items, links, rows, tabs, cards, chevrons and minimap marks — now shows the pointer cursor on hover, while selectable text keeps the text cursor and split dividers keep their resize cursors.
- While the agent works, Enter in the desktop chat now sends a message into the running turn, where the agent takes it at its next step, as a message typed in its terminal does; before, it waited in pitwall's queue until the turn ended, which could be many minutes. Ctrl+Enter queues it instead, and `[chat] follow_up = "queue"` brings back the old keys.
- The chat header's Tools button is now a dropdown instead of a click-to-cycle toggle: clicking it opens a menu listing All, Failed only, None and Zen with a one-line description and a check on the current choice, with Up/Down/Enter/Esc keyboard support.
- A Claude Code pane chat no longer shows a status line printed under Claude's spinner, such as "full $51.43 last $0.31 1h 32m", as the agent's reply: the reply read off the screen stops at the spinner row.
- A Claude Code pane chat shows "Compacting conversation…" while Claude compacts, from its spinner row, for a /compact as well as an automatic one, until the compaction lands.
- A pane chat ends a turn the session's end cut off, such as one running when the machine shut down: when Claude Code resumes the session, the turn shows as interrupted and its call as failed, instead of spinning with a growing "Working for" time.
- In the first minutes after pitwall resumes an agent, it presses Enter again, up to three times, when a message it typed is still in the agent's input box. Claude Code drops a Return that comes while a --resume still loads, so after a reboot pitwall's restart line stayed in the box and went out joined to the user's next message.
- TestSkillshareOpensAndCounts waits for the skillshare badge itself, so it no longer fails at random on slow Windows runners.

## v0.3.2
- A chat lists the dev servers its tab runs, as T3 Code's Servers panel does: a Servers tab in the chat's side panel, opened from the header's globe button while one runs. Each row is localhost and the port, who started it (Agent or Terminal), the process name and pid, with Open, which opens it in your browser, and Stop. Stop sends SIGTERM to the server's job; one that ignores it shows Force stop, which asks before SIGKILL. pitwall finds them from the tab's panes, their sessions and its chat's agent process and the loopback or wildcard TCP ports those processes listen on, from /proc on Linux and lsof on macOS, and never reads a process's arguments or environment. The sidebar row shows the lowest port. Works for Claude Code, Codex and Antigravity, in pane chats and New task chats; Windows lists none.
- After a turn ends, an empty chat composer can show a predicted next message in muted text, as T3 Code does: Tab fills it in, typing replaces it, Escape dismisses it. Each one is a headless run of the chat's own agent under its pane's or chat's config, on its cheapest model: Claude Code on haiku, Codex on its cheapest listed model at low effort, Antigravity on a flash model. It sees the last few prompts and replies, saves no session, and runs no tools, hooks or MCP servers. It bills the agent's plan, so it is off by default: `[chat] suggest_next`, or Suggest next prompt in Settings. It never runs while the agent works, at most once per turn, and never in a guarded tab.

- Windows CI skips TestLinesFlood, which failed at random there: Windows loopback ignores the small socket buffers it relies on. Linux and macOS still run it.
- Rewinding a desktop chat to an earlier message asks as T3 Code does: Revert and keep changes, as before, or Revert files too, which puts the folder's files back as they were when that message was sent, from the checkpoint pitwall took then. It lists every file it would change before you confirm. It refuses while another agent or chat works in the same repository, when the message has no checkpoint, when a commit was made since, and while files changed after the agent's last turn, which it offers to stash first. Before it writes a file it saves the folder in a backup commit under `refs/pitwall/backup/` and says how to get it back, `git restore --source=<commit> --worktree -- :/`. It works in Claude Code panes and in New task chats with Claude Code, Codex and Antigravity; Codex and Antigravity New task chats rewind now too. `pitwall chat rewind` takes `--stash` and `--keep-files`, and the web protocol's `rewind` takes `stash`.
- A rewind puts the message and its images back in the composer under what you were writing, instead of replacing your draft.
- Quote a reply in the desktop chat: select text within one reply and choose Cite in composer on the toolbar under it (Copy is there too). The quote goes into the composer as a chip with an optional comment, and the agent gets it as a Markdown quote with the comment after it. A click on the quote's card scrolls back to the passage and flashes it.
- Add a terminal pane's selection to the chat with Ctrl+Alt+A (Cmd+Option+A in mac, `add_to_chat`) or Add to chat in the pane's right-click menu. It goes into the tab's agent chat, or the chat you last typed in, as a chip, and the agent gets a fenced block under the command that printed it when shell integration knows it.
- A paste of 32 KiB or more, or one that would take a message past 120,000 characters, becomes a text file chip with its name, size and first line; Ctrl+Shift+V keeps it inline. The daemon saves it in the tab's paste folder and gives Claude Code, Codex or Antigravity its path to read, so a long log no longer fills the context. A window on an older daemon pastes inline as before.
- Deleting an image's chip in the composer leaves the image on the shelf and in the message, as T3 Code does; removing the thumbnail of an image your text still names asks first, then removes both.
- The desktop chat's composer takes T3 Code's keys, in Claude Code, Codex and Antigravity chats, New task or a pane's. Up in an empty box brings back the chat's earlier prompts, newest first, with their images, and Down past the newest gives the box back. Ctrl+S stashes the draft and its images; on an empty box it brings the stash back, or opens a menu of up to 20 per chat, kept across restarts. `[chat] follow_up` (Settings, Follow-up while working) makes the send key steer a working agent instead of queueing, Ctrl+Enter doing the other, and `[chat] send_key = "ctrl+enter"` sends with Ctrl+Enter and adds lines with Enter. Alt+Up at the box's start edits the newest queued message in place, its row lit until Enter saves or Esc cancels (Alt+Shift+Up in the aide preset, whose Alt+Up changes tabs), and Ctrl+Shift+Enter sends the oldest queued message into the turn now. See docs/keys.md.
- The desktop chat can hide tool calls, as T3 Code does: `[chat] tool_calls`, in Settings as Tool calls in chat and on the chat header's Tools button, is `all`, `failed` (a call shows while it runs and stays only if it fails), `none` (thinking stays) or `zen` (your messages and each turn's final reply). Errors, approvals and questions always show. It works for Claude Code, Codex and Antigravity, in pane chats and New task chats.
- A work log's line counts a failed call as failed, not done: "Ran 1 command, read 2 files, and 1 command failed". The other actions count calls, so an edit of one file twice counts twice there, as T3 Code counts them.
- A usage limit notice in the desktop chat offers Continue at, which queues `continue` for a minute after the limit resets and survives a restart, Cancel, and Snooze until then. Pane chats of Claude Code and Codex show the notice too, read from what their TUI printed. A message queued at a limit now stands in for pitwall's own limit resume, which used to type continue a second time.
- The desktop chat has a minimap at its right edge: a mark per message you sent, error and question, with "Jump to message" on hover and a jump on click. It hides in a narrow chat.
- The desktop chat's code has its own size, `[font] chat_code_size`, in Settings as Chat code size, and Settings sets the chat's width, `[chat] width`, which also bounds the composer.
- Ctrl+F in the desktop chat (Cmd+F in mac) finds in the whole conversation, as T3 Code's thread find does. The background service searches every prompt, reply, thought and plan, older turns the window has not loaded and long messages it shows cut, for a New task chat and for the chat of a Claude Code, Codex or Antigravity pane. The bar counts "3 of 12"; Enter goes to the match above and Shift+Enter to the one below. A match in older turns loads them, and one in a folded work log, thought, plan or hidden turn opens it. A plan's row in the work log now opens to the plan. Against an older background service the bar finds in what the window holds, as before. The chat's Changes panel, which had no find, and the review view find too: with the pointer on the panel, or in the review view, Ctrl+F searches every file's diff, files over 3,000 changed lines and unchanged lines folded between hunks included. Enter and Shift+Enter move between matches, a match in another file selects it and unfolds the lines around it, and Escape closes the bar.
- The desktop chat of a Claude Code, Codex or Antigravity pane shows a reply as the agent writes it, read off the agent's screen. It used to wait for the agent to write the whole message to its transcript, 5 to 9 s for a 300-word reply. The prompt you send shows at once, and Antigravity's thought and running command show as they happen. The transcript's own message replaces the screen's text in place when it lands.
- A Claude Code pane's context meter measures Claude 5 models (Opus, Sonnet and Haiku 5.5, Fable 5.2, Opus 5) against their 1M window, as Claude Code 2.1.330 reports it. It used 200K for any model but Sonnet 5.5 and `[1m]` ids, so a long Opus session read 100% in red; a session already past 200K is never measured against 200K.
- The desktop chat has its own text size, `[font] chat_size`, in Settings as Chat text size. Ctrl+= (or Ctrl++) and Ctrl+- in a chat, Claude, Codex or Antigravity, a New task chat or a pane's, step it a point and save it, Ctrl+0 goes back to the interface size (Cmd in the mac preset), and the chat header shows the size for a moment. A chat scrolled up keeps the same message at the top through a change. Messages, code, cards, the composer and the queue scale together with their spacing; the sidebar and dialogs keep the interface size. A large size or a narrow chat no longer pushes the composer's Send button or an approval card's Deny past the edge: the composer's chips give way and the card's buttons wrap.
- The desktop chat lays out a turn as T3 Code does. What an agent writes for you shows outside the folds, where it came among the calls: Claude's summaries as quiet prose, the assistant's text between calls from Claude, Codex and Antigravity, recaps and errors. Each run of calls between two of them is one quiet line with no box, "Ran 2 commands and read 1 file", its kind's icon dimmed red when a call failed; a lone call is its own row, and thinking alone is a Thought line with its first words. A finished turn opens with "Worked for 22s" over a hairline, which hides the turn's work on a click, and the reply's footer keeps its time only. A running turn ends on "Working for 12s", and its newest run says its call and how long it has run, "Bash · go test ./... · 0:12".
- A chat's queue survives a daemon restart, an update and a reboot, in order and in the same held or live state, for agent panes' chats and New task chats. A message pitwall was typing when it stopped comes back marked as maybe sent, with Retry, and never goes twice on its own. After a restart the queue waits for the resumed agent's input box, behind pitwall's own line that continues a cut turn.
- When a turn ends, everything queued goes as one prompt, a blank line between messages, with image tokens renumbered. Slash commands, `!` commands and messages marked Send separately each go alone, in their place. A line above the queue says when the next messages go as one.
- The queue never types into a question, an approval, a plan or a menu. It waits and says why above it, waits for Send after a failed turn, and at a usage limit waits until the limit resets and says when.
- Send now steers a running turn in Antigravity CLI panes, with its Alt+M, and in Claude New task chats over stream-json. Where an agent takes nothing mid-turn, Send now's tooltip says it stops the turn and sends the message.
- Queued messages stay with the agent they were written for. If that agent exits or another one starts in the pane, they wait with "The agent these were queued for left this pane" until you press Send, which gives them to the agent there now. They never go into a shell.
- Send now on one queued message sends only that message. The rest keep their places, and a held queue stays held.
- Sidebar rows and board cards show a tab's queued messages, "2 queued", or "2 held" when the queue waits for you. The phone page lists the queue and why it waits, with Send now and Remove.
- Codex 0.171 panes report again, so their state, timing and desktop chat (Alt+T) work. Codex now runs every turn in one app-server shared by all its TUIs, whose hooks name the pane that started it. pitwall dropped them as a nested agent's, or gave every pane's turns to that first pane. It now places each hook by its session, and a new session by its folder. Two Codex panes in one folder still can't tell a new session apart.
- A Claude Code, Codex or Antigravity pane shows as the desktop chat as soon as pitwall sees the agent, empty until a hook names its transcript, so the composer works from the start. A window on an older daemon still waits for the transcript.
- A Codex pane pitwall resumed shows its history at once: pitwall finds the rollout whose file name carries the session id.
- `pitwall hooks install` adds a SessionStart hook for Codex, beside any other tool's. `pitwall doctor` and Settings say when a hooks file lacks pitwall's SessionStart entry. Codex asks you to trust the changed hooks once with `/hooks`.
- Selecting text in the desktop chat works. Before, the composer took the keys back from the text on every press, so no selection showed and nothing copied. A drag now selects across paragraphs, lists, tables, code, a tool's command and output and diffs, and from one message into the next, and copies on release while `[term] copy_on_select` is on, the default, as a terminal pane does. Ctrl+C copies a selection, a right-click on it offers Copy, a double-click takes a word and a triple-click a line. A drag that starts on a row that opens something selects instead, and a click still opens it. Dragging past the top or bottom edge scrolls, and the newest line stops pulling the view while the button is held. Code copies with its tabs, a table as cells a tab apart, a line per row. Typing still goes to the composer.
- Typing `/` at the start of the desktop chat composer opens a menu of the agent's slash commands above it, placed as the `@` menu is. Each row shows the command, its argument hint, its one-line description, and where it comes from (Personal, Project or Plugin); long ones are cut with an ellipsis, and the highlighted row's whole description shows above the menu. Typing filters it: a name or alias that matches exactly first, then names that start with what you typed, a word that does, names that contain it, and from three letters on, names with its letters in order and descriptions; the commands you send most come first within each. Up and Down move, the pointer moving onto a row highlights it, Tab or Enter fills the command into the draft, Esc closes it, and a click picks a row. A command that opens a screen in the agent's terminal, such as `/config`, says "opens in the terminal". A word with a second slash, such as `/tmp/x`, is a path and opens no menu. With no command to show, the menu says why in one line, and Enter still sends what you typed.
- Every chat gets its agent's list. Claude Code's holds the skills and custom commands in its config dir (`CLAUDE_CONFIG_DIR` or `~/.claude`) and in each `.claude` folder from the repo root down to the chat's folder, the commands and skills of the plugins its settings turn on (a project's plugins in that project's folder), less skills `skillOverrides` turns off, then the built-ins of Claude Code 2.1.330. A New task chat asks Claude Code itself for its list when it starts, so it has every command `claude -p` runs, described, before the first turn. Codex's holds the built-ins of Codex 0.171, which lists nothing else in its menu. Antigravity's holds agy 1.5.13's built-ins and the skills in `~/.gemini/antigravity-cli/skills`, `~/.gemini/config/skills`, `~/.gemini/skills`, each `.agents/skills` or `.agent/skills` folder from the repo root down, and the plugins in `~/.gemini/config/plugins`, `~/.gemini/antigravity-cli/plugins` and `.agents/plugins`; an Antigravity New task chat lists what `agy acp` offers. A pane chat's list follows files added, removed or edited, and settings changed, within about two seconds, and the pane changing folders at once.
- Sending a command does what typing it in the agent's terminal does. In a Codex or Antigravity pane chat, a command that opens a screen of its own, such as `/model`, goes to the pane, which then shows its terminal. In an Antigravity pane, a slash command goes in with its Enter in one write, so agy's own menu cannot swap in its highlighted row.
- A question card answers itself: clicking an option, or pressing its number, sends the card once every question has an answer you gave, and typing in the chat box and pressing Enter answers the open question with your own text. A recommended option the card picked for you still waits for you to confirm it (Enter or Answer).
- A question card answers itself: clicking an option, or pressing its number, sends the card once every question has an answer you gave, and typing in the chat box and pressing Enter answers the open question with your own text. A recommended option the card picked for you still waits for you to confirm it (Enter or Answer). The answered line lists the answers in the card's order. A draft you wrote before the question came, a slash command, or a picture still goes out as a message.
- The phone app and the phone page work the same way: a tap that leaves no question open sends the card and shows the answer at once, the message box answers the open question, and a multi-select question takes several picks.
- An Antigravity New task chat's answers reach agy. Before, agy got the option's title where it wanted its number and reported "User Skipped"; a multi-select question now takes several picks; each question's free-text field is the question's own typed row instead of a second question that held the card open; and the card shows agy's question as the question, not "The agent has a question."
- In a Claude Code pane chat, a multi-select answer and an answer to several questions reach Claude. Before, the multi-select one landed on "Chat about this", which Claude took as declining, and several questions stopped on the "Review your answers" page.
- A question's Answered line sits where Claude asked it, and the work after the answer shows below it, so a running turn's Working for line stays at the end of the chat. Before, work after an answer folded above the line, and a chat that kept working looked stuck. This holds for answers given in Claude Code's terminal or from the phone too, and for the Allowed and Denied lines of approvals answered in the chat.
- An Answered, Allowed or Denied line opens with a click or Enter: each question with its options, the one picked or the answer typed, and the picked option's preview; or the full command or edit and the reason for a denial.

## v0.3.1

- A running turn's folded work log says what the turn is doing now after its counts: Claude's newest summary, else the running call, such as "Bash · go test ./...".
- A New task chat no longer shows a summary's text in a Thinking row while it streams. The text now arrives whole, as a Summary row.
- `pitwall report-agent --name` with a built-in agent's program name, such as `antigravity`, `agy`, `claude` or `codex`, no longer turns the pane into a self-reported agent with a plain dot for a mark. The pane stays that built-in agent, so its hooks, chat, mark and resume apply, including when the report comes before the agent is the pane's foreground. A pane saved as `agent:antigravity` loads as Antigravity.
- A window older than its daemon says so. After an update moves the daemon onto the new binary, a window still running the old one, including a window other than the one that ran the update, shows "Restart the window to finish updating" with Restart and Later. Restart, or the sidebar's Restart to finish, reopens the window on the new binary, on the same session and tab, and leaves the daemon and every pane running. Until then the window lacks the update's fixes, such as Antigravity's mark and Ctrl+Backspace in the chat composer in v0.3.0.
- Antigravity's mark is its own logo, the arch in blurred Google colors, from lobe-icons, in place of the plain blue arch drawn for pitwall. It shows wherever an agent's mark does: tab rows, tab search, the chat header, usage and limits.
- Ctrl+Backspace or Alt+Backspace right after a picked `@` mention in the chat composer deletes the whole mention, as it does an `[Image #N]` token. A quoted path with a space, such as `@"my file.txt"`, used to lose only its last word.

## v0.3.0

- Antigravity CLI (`agy`) joins the agents: its mark in the sidebar and chat header, its states through `pitwall hooks install` (a `pitwall` hook in `~/.gemini/config/hooks.json`) and the status agy reports to its terminal, Allow, Always and Deny on its permission prompts, resume with `agy --conversation` after a restart, workers whose brief goes in with `-i`, New task chats over `agy acp`, and its TUI panes as the desktop chat. `[chat] antigravity = "terminal"` keeps the TUI.
- The phone app and the phone web page leave out Allow for this session on an approval whose prompt doesn't offer it, as the desktop chat does.
- A rewind the chat refuses, as when Claude Code's rewind list shows the message like a later one, leaves the composer as it was; the prompt comes back into it only once a rewind went through.
- A TUI pane chat rewound past a compaction stays rewound after a daemon restart. When a turn had followed the compaction, the chat's older history showed the turns the rewind left behind.
- When a hook makes Claude Code ask, as a PreToolUse hook that returns ask does even under bypass, the pane chat's approval card shows the hook's reason under the command.
- A TUI pane chat's approval card shows Allow for session only when Claude Code's or Codex's prompt offers it, and 2 then denies. A prompt from a hook that asks, or a protected path under bypass, offers only Yes and No, and the button used to fail with "the pane no longer offers Allow always".
- A Codex tab's title drops the status Codex puts first, such as "[ . ] Action Required | ", and the folder it puts last; the sidebar shows both already.
- A resumed TUI pane chat no longer shows Claude Code's "No response requested." placeholder as a reply.
- The desktop and phone chats keep a reply's single line breaks, as Claude Code's TUI does, so text written one item per line no longer runs together into one paragraph.
- A Ctrl+F match in the desktop chat lands just under the find bar instead of behind it.
- Ctrl+F in a long desktop chat searches its older pages right after the chat opens; before, it said No results until you had scrolled near the top once.
- Rewind in the desktop chat takes away the Allowed, Denied and Answered lines of the turns it removes, instead of leaving them stacked at the end.
- The work log shows an ExitPlanMode call as Plan and the plan's title, without the markdown heading's #.
- The turn change card and Changes panel leave out the plan Claude Code writes under ~/.claude/plans in plan mode.
- A TUI pane chat's permission card for a call Claude Code has not written yet, as a Write often is, says what it runs or touches ("Claude wants to edit a file" and the path) instead of a generic "asks for approval" with the tool name twice.
- A denied permission's line in the desktop chat starts with an x, not a check.
- The /usage, /cost and /status cards name models as the composer does, Sonnet 5.5 rather than claude-sonnet-5-5.
- A TUI pane chat on Sonnet 5.5 meters its context out of 1M, as Claude Code's /context does, not 200K.
- The chat's Changes panel and File view highlight code as the chat's own diffs and code blocks do.
- When a background shell ends while a TUI pane chat answers the next prompt, that answer stays its turn's reply instead of folding into the work log under the notification's reply.
- Claude Code's warnings in the desktop chat, such as an unknown slash command, no longer carry an API retry's "Retrying" title.
- Shift+Tab through the modes, or a model picked and picked again, leaves one divider in the desktop chat for where it ended, not one per step.
- A TUI pane chat's model and effort chips follow a /model or /effort change again with Claude Code 2.1.329, which draws its acknowledgement with a no-break space; the chip no longer falls back to the last reply's model mid-turn.
- A TUI pane chat's model chip keeps the model through the first prompt instead of reading "Model" until Claude replies.
- Rewind on a prompt sent mid-turn rewinds to that prompt in a TUI pane chat, not to the turn's first prompt. A New task chat rewinds and forks whole turns, so it offers both only on the prompt that opened a turn.
- A TUI pane chat refuses a rewind when a later prompt reads the same in Claude Code's rewind list, as two long prompts cut to one label do, instead of rewinding the newer one. Rewind in the terminal to pick it yourself.
- Scrolling up in a TUI pane chat after a rewind no longer shows the rewound turns again, nor does a chat read again after a daemon restart.
- A long Monitor watch keeps its newest 64 KB of events instead of every event, which grew the daemon's memory with each one.
- Run in a code block types into a shell in the chat's own tab, not one in the tab the workspace shows.
- Hover a prompt in the desktop chat for Copy, Edit, Rewind to here and, in a New task chat, Fork from here. Edit puts the prompt back in the composer. Rewind asks first, then takes the chat back to before the prompt and puts it in the composer; the files stay as they are. A TUI pane chat rewinds through Claude Code's own rewind picker.
- Ctrl+F, or the search button in the chat's header, finds text in the desktop chat's prompts and replies, with a count, Enter and Shift+Enter to step, and Esc to close. It reads the chat's older pages as it searches.
- `/btw <question>` in the desktop chat's composer asks Claude a side question about the conversation. The answer shows in a card over the chat that you can copy or close; the chat's agent neither stops nor sees it.
- A TUI pane chat drops the turns a rewind left behind, also after a rewind done in the terminal with Esc Esc.
- A queued chat message has Send now, Edit, Move up, Move down and Remove under the pointer, in TUI pane chats and New task chats. More than two fold into a count, a message that could not be sent stays with Retry, and Stop holds the queue until Resume or the next send. A TUI pane chat now holds what you queue mid-turn and types it when the turn ends, instead of typing it into Claude Code at once. Needs the daemon from this release; an older one keeps Edit and Remove.
- Typing `@` in the chat composer lists the project's files and folders, fuzzy matched, and puts the one you pick in as an `@path` chip that Claude Code reads.
- The chat composer shows the repo's branch, following switches made anywhere; a click copies it.
- A pane running Codex's TUI shows as the desktop chat, as a Claude Code pane does, with Alt+T to the TUI: prompts, replies, reasoning, commands with exit codes, file changes as diffs, web searches, MCP calls, the `update_plan` checklist and the context meter, read from Codex's rollout. Only the session Codex's hooks name shows; a pane whose hooks have named none stays the TUI. The composer types into Codex, Esc stops the turn, and an approval is a card. `[chat] codex = "terminal"` keeps such panes as the TUI.
- Deny on a chat's permission card, or 3, opens a one-line field for what Claude should do instead; Enter sends the denial with it and Esc denies without one. Refine on a plan card, or 2, does the same for what to change. Claude reads the reason and carries on with the turn. In a TUI pane chat pitwall types it into Claude Code's own "No, and tell Claude what to do differently" field.
- Claude Code commands that open a screen of their own, such as `/config`, `/permissions`, `/mcp`, `/login`, `/hooks`, `/memory`, `/theme` and `/resume`, open that screen in a dialog over the chat instead of nowhere: the pane's live terminal, taking the keys. It closes when the command does, on Esc or its own exit, or on its close button, and Alt+T from it goes to the full TUI. A New task chat runs Claude Code's TUI on the same session behind the dialog and goes back to the chat when it closes; a command with arguments, such as `/config theme=dark`, still runs in the chat.
- The chat draws `/usage`, `/cost`, `/context` and `/status` as cards. `/usage` and `/cost` show the plan, each model's tokens in and out, a bar per plan limit window with what is left and when it resets, and the cost, with the token breakdown folded. `/context` shows the window as one bar by category with the tokens and share of each, and Claude's lists folded under it. `/status` is a short list of fields. In a TUI pane chat, where Claude Code opens a dialog for `/usage`, `/cost` and `/status` and writes nothing, the chat answers them itself. Output a card cannot read still shows as text.
- A work log's header counts its calls by kind where they fit, as Claude Code's TUI does: "Worked for 8s · Read 2 files, ran 4 commands", else "8 tools".
- A Monitor call's row tracks its watch as a background shell's row does: Running in background, then Finished or Stopped, and opened, the events it saw.
- A summary Claude Code tags "· summary", the server's short summary of Claude's words between calls, draws as a muted row with a Summary tag in the work log, where it came among the calls, not as a thinking row.
- Claude Code's recap draws as a quiet Recap card where it came, its text as prose, without the "(turn off recaps in /config)" hint; `/recap` shows its chip and the card instead of a cut-off line of mono output.
- The desktop chat reads more of what Claude Code's TUI prints: its recaps, from coming back to a session and from `/recap`; the server's short summaries between calls; each Monitor event and a watch's end; and a hook's `systemMessage`, which a New task chat dropped and a TUI pane chat never showed.
- A chat turn that edited files ends with a card, "Edited 2 files +5 −5": a row per file with its own counts, each file counted once over all its edits, and View changes. Resting on a row shows its first diff lines; a click opens the Changes view at that file.
- The chat has a Files and Changes panel at its right, opened from the card, the header's file button, or any path in the chat. Changes shows the turn's diff per file; File shows the file on disk, read-only, with line numbers, markdown rendered, and pictures. It reads at most 400 KB of a file and 5 MiB of a picture, refuses binary files and anything outside the chat's folder, reads again on Refresh, and closes with Esc. Open outside pitwall is a button in its header.
- Code blocks in the chat read like an editor's: keywords, strings, numbers, functions, types and tags in the terminal palette's colors, comments muted and italic. pitwall lexes Go, JS and TS, Python, Rust, shell, JSON, YAML, TOML, SQL, CSS, HTML, Markdown and diffs itself, and C-like languages with one shared lexer. Each block is lexed once, so scrolling costs what it did. Plan cards, summaries and Read, Edit and Write previews get the same colors.
- A code block over 30 lines shows its first 30 and "Show all N lines".
- A shell block (sh, bash, zsh, console, or a block whose first line has a `$ ` prompt) has Run beside Copy. Run types the command into the shell pane split beside the chat and gives it the keys, or puts it in the composer when there is none. It never presses Enter.
- A Read preview no longer ends with an extra line that holds only a number: the empty line after the file's last newline.
- Settings, Timing no longer counts an idle agent as model time. A turn that ended with a background shell still running stayed open until the next prompt, so 12 Claude turns put about 49 idle hours into "model". The timed turn now ends when the agent stops, background work or not.
- A line a full disk cut short in `daemon.log` or `gui.log` no longer runs into the next one.
- The README and the site lead with the desktop chat: a new hero shows a Claude Code chat beside the sidebar, a Desktop chat for Claude Code section shows it mid-turn and its tool views, the agents-talk image shows Claude Code as the chat, and a new page, docs/chat.md, covers where the chat shows, Alt+T, the composer's keys and `[chat]`.
- A TUI pane chat's snapshot and pages stay under 4 MB, as a New task chat's do, with older items a scroll up, and an item opened whole stays under 16 MB. A pane chat that grew large could send a reply so big that the window lost its connection to the daemon.
- A chat whose newest item is over 4 MB even once cut, such as a call with a huge nested input, shows that item instead of an empty transcript that pages forever.
- A TUI pane chat whose last turn holds thousands of calls reads its transcript once, not again on every refresh, and a slow chat read no longer holds up keys sent to the daemon after it.
- The daemon no longer crashes, closing every pane, when a TUI pane chat's transcript is rewritten shorter: the chat reads it again from the start.
- A subagent that makes hundreds of calls no longer fills the daemon's memory and a chat's event log: a subagent card keeps its newest 20 calls, and its count still says them all. A chat keeps 1 MB of recent changes at most.
- A TUI pane chat shows the permission mode Claude Code runs in, Bypass included, while Claude works too: it read the footer only while Claude waited, so a chat opened mid-turn said Default. The mode picker cycles mid-turn too.
- A message another agent or a script sent with `pitwall send` shows its sender as a quiet line at the top of its bubble, such as the Codex mark and "Codex · #6.2", instead of pitwall's raw header with its reply command. Copying the whole bubble still gives the full text, and Claude still reads the header.
- What you type in a TUI pane chat, and what `pitwall send` and `pitwall prompt` type into a Claude Code pane, reach Claude as your own words. Claude Code 2.1 recorded every paste of four lines or more, or over 800 characters, as pasted content, which Claude treats as quoted material. pitwall now pastes each line on its own, in pieces of 400 characters, joined by Ctrl+J, and puts a space before a leading `!` so it opens no bash mode. Attached text and files go in as a paste after your words, with no "Explicit evidence" line. Old prompts that went in as a paste show their words in the bubble, with image chips, and without that line.
- The desktop chat draws everything in a Claude Code conversation natively, in New task chats and TUI pane chats alike, and no markup shows as text:
  - A task list (TodoWrite, TaskCreate and TaskUpdate, Codex's plan) is a checklist card with "3 of 7" and the running task's active form. It updates in place. While a turn runs, a strip above the composer shows the task in progress; click it to see the whole list.
  - A subagent (Task, Agent, Workflow) is a card with its description, type, state, time and tool count. Its calls fold inside it, and its result shows its first lines with Show all. A background subagent stays running until it reports, and parallel ones stack.
  - Thinking is a quiet "Thought for 12s" row that opens to muted italic text. When Claude hides the thinking, the row only says how long.
  - A slash command is a chip on your side, with its output as a quiet block under it. A `!` command is the same. `/model` and `/effort` become a divider, "Switched to Opus 5.5", and so do model, effort and mode changes from the composer or the TUI's footer.
  - Pasted text is a "Pasted text · 20 lines" chip that opens. Reminders, caveats and other harness text stay hidden.
  - A stopped turn ends on an Interrupted divider. A compaction is a "Conversation compacted" divider that opens to the summary.
  - API errors, retries and plan limits with their reset time are cards in red or yellow. A hook that blocks a step or gives feedback is a quiet row naming the hook and its verdict.
  - A finished reply's footer adds the turn's tokens in and out and its cost, with each model's breakdown on hover. TUI pane chats now count their tokens too.
  - A plan renders as markdown, with Approve (1) and Refine (2). A question shows its header, checkboxes when several options may be picked, and an option's preview beside the list.
- A composer popover, such as the model picker, closes on Alt+T, on a tab switch and when another pane takes focus. A click outside it closes it and still lands where it was aimed, so clicking another pane focuses that pane.
- A chat tab shows its model and effort from the start: the ones it was started with, else the model and effortLevel in Claude Code's user settings, read only. Once Claude Code starts, the chip shows the model it runs.
- A Claude Code pane's chat shows a sent picture as a thumbnail under the prompt, as a chat tab does, instead of only its chip.
- A Claude Code pane's chat keeps a background task's reply in its own turn. When the task ended, the turn its notification started could end at once, so the reply took over the previous turn and folded that turn's answer into its work log.
- A message you send while Claude Code works shows in its pane's chat when Claude takes it into the running turn, as Claude Code 2.1.329 does, and its queued row goes then. Before, it vanished, and only Claude's answer to it showed.
- A Claude Code pane's chat shows a question as its question card, with each option on its key, when the hook that it waits comes before Claude Code writes the AskUserQuestion call. It stayed a generic approval card with Allow and Deny.
- Allow for session answers Claude Code's file edit prompt, whose second option now reads "Yes, and switch to accept edits … for this session". It failed with "the pane no longer offers Allow always".
- When the daemon refuses an answer to an approval or a question in the desktop chat, its card comes back instead of an "Allowed" line that said it went through.
- A background subagent's result shows `<` and `>` and `&` as themselves, not as `&lt;`, `&gt;` and `&amp;`.
- A long pane chat that ends on a `/compact` opens with one "Conversation compacted" divider. It showed two, and a `/compact` chip under them.
- A finished agent's line in the sidebar and its Done notice leave out the reply's markdown table rows and code fences, which showed as raw pipes and dashes.
- A click on a sent picture's thumbnail in the desktop chat shows it large, as a tool's picture does. Esc or a click closes it.
- A numbered list past 99 shows its numbers whole, "100." and on, in the desktop chat and the markdown reader. They cut to "1…".
- Pictures sent from a TUI pane chat keep their order. Claude Code numbers a pasted picture once it has read it, so a smaller second picture could become #1; pitwall now pastes each path after the one before shows its token.
- A Claude Code pane's chat shows "Unknown command: /x" as a quiet system row when you send a slash command Claude Code doesn't have.
- A pasted image in the chat composer is a crisp 64 dp square thumbnail with rounded corners, cropped to fill. Its remove x shows only under the pointer, and the `[Image #N]` chip in the text is its only label.
- Image chips in the composer wrap to the next line as one word, so a chip no longer runs off the right edge or leaves an empty box under the text.
- The composer's model, effort and mode popovers open just above their chips, left edges aligned, instead of above the whole card.
- Clicking the permission mode chip opens a picker of the modes: Default, Accept edits, Plan, and Bypass permissions in a chat that may enter it. Shift+Tab still cycles. In a Claude Code pane, a pick presses Shift+Tab until the TUI's footer shows that mode.
- A Claude Code pane's chat shows the model and effort its TUI shows, as Claude Code 2.1.328 draws them in its header and over its input box. Before the TUI shows an effort, the `effortLevel` in Claude Code's user settings stands in, read only.
- An image sent from a Claude Code pane's chat goes in as a pasted path that Claude Code numbers itself, without the composer's token or an evidence line, so the prompt no longer shows the image twice.
- Ctrl+Backspace and Ctrl+Delete delete a word in every text field, and so do Alt+Backspace and Alt+Delete. Right after an image chip in the composer, a word delete removes the whole chip.
- A chat draws inside the same rounded frame as a terminal pane, in a chat tab and in a Claude Code pane, splits included.
- A slash command sent from a Claude Code pane's chat runs as typed. Claude Code's slash menu took the Enter and ran its first match, so `/ux` could run another command starting with ux. pitwall now closes that menu with Esc first, and only when the menu is on screen. The chat also shows a skill or custom command you ran, such as `/pwprobe twice`, as your prompt.
- The chat composer's footer shows context use as a ring and a percentage, yellow from 75% and red near Claude Code's auto-compact point. Hovering shows the tokens used out of the window, such as 41.4k of 200k, the room left before auto-compact and the window size. A Claude Code pane's chat now has it too: pitwall reads the tokens from the transcript's last reply, with a 1M window for a model's 1M version.
- Alt+T flips a Claude Code pane between its chat and the TUI on the first press after a click. Coming from another pane of the split, a quick Alt+T came in before the window had picked up the new focus, and Gio dropped it.
- Ctrl+Enter sends a message while Claude works instead of queuing it, and Enter still queues. In a chat tab Claude can't take a message mid-turn, so Ctrl+Enter stops the turn and sends the message ahead of the queue. In a Claude Code pane it goes into the TUI at once, and Claude Code takes it into the running turn when it can. The send button's tooltip names the key.
- Faster CI: tests run once each, with no fixed waits where a check can be exact, across parallel shards.
- Sending from the chat composer, or a queued message going out, takes the transcript to the newest line and keeps it there, wherever you had scrolled.
- A Claude chat's reply grows as Claude writes it, a few words at a time, instead of in jumps every 150 ms: the window reads a running chat about 60 times a second, and only redraws when something arrived.
- A turn's work log, such as "Working for 2m · 14 tools", stays one line while the turn runs and after it ends, a failed call's too, and opens only when you click it. A log you opened stays open.
- A Claude Code TUI pane's chat shows a reply as soon as Claude Code writes it to its transcript, where it could wait 10 s or more after the turn ended. Claude Code writes each block whole, so a long reply in a TUI pane still appears when its block is done, not word by word.
- Chat replies draw their markdown properly. Bold is semibold, italic slants, strikethrough has its line, and inline code is mono on a pill, inside bold and links too. Links are in the accent color and open on a click, as does inline code naming a file in the chat's folder, such as `src/main.go:47`. Lists hang their bullets and numbers outside the text, nest with a disc, a ring and a square, and leave a gap between two lists. A code block inside a list item sits under its text. Code blocks never wrap: a long line scrolls the block sideways. A diff colors its added, removed and hunk lines. Block quote bars run unbroken across their paragraphs with round ends, rules sit evenly between sections, and a `<details>` block folds behind its summary, which opens and closes it like a tool row. Tables, code blocks, flowcharts and images sit in frames with the theme's 8 px corners, and a table's header and rows are clipped to them. Inline code in a table cell sits on the same pill as in a paragraph, and task boxes are pitwall's own checkbox. While a reply streams, a half-written bold, italic or code span already draws styled, with no markers flashing.
- A notice's line shows its reply's bold, italic and code instead of the raw `**` and backticks.
- A chat no longer draws a second ⋯ button over the top right of its replies, where it covered a code block's Copy; Open in aide stays in the header's menu. A reply's image that can't be shown is a panel with its alt text, and its tooltip says Image not available.
- Numbers in the UI font use tabular figures, so durations, counts and table columns keep their width. A space after an emoji is a normal space again, not a 1.25 em gap.
- The markdown reader slants italic text, draws bold at 600, frames its tables and code like the chat, and shows color emoji, which it left blank before.
- The desktop chat draws each Claude Code tool call as a row built for it, folded to one line until you click it. An edit shows its file as a chip that opens it, +N −M, and a diff with line numbers and hunk headers that scrolls sideways instead of wrapping; a new file shows Created and its first lines. A command shows its description, `$ command`, how long it ran and its exit code, keeps its output's colors, and folds once the turn moves on; a background shell shows Running in background until it ends, and reading or stopping it adds to its row. Read shows the file and its lines, Grep and Glob what they found with a clickable file list, a web search its sources, a fetch its page, MCP tools their server and tool with their arguments and result as JSON, and a skill one quiet row. Pictures a tool returns show as thumbnails that open large, a PR link in a command's output shows the PR's live state, and a failed call shows its error in red on its row.
- Old and huge Claude Code chats open at once instead of hanging on "Reading the chat…". A pane chat reads its transcript from the end, back to the last compaction or the last 200 chat lines within 4 MB, and loads older history in pages as you scroll up, keeping your place. A 300 MB transcript showed after 5 minutes at best, and never when its snapshot passed the 64 MB frame limit; now it shows in 13 ms.
- Every chat read stays small: long tool output, inputs and replies come as their head and tail with a line counting what is left out, and the whole item loads when you open it. Images come as references and load when shown.
- A chat that does not load says why, with Try again and Open terminal view, instead of waiting forever. The daemon and the window log a dropped oversized message with its size.
- Scrolling through a long chat keeps memory flat: the window drops parsed text far off screen.
- Alt+T reaches a shell or Codex pane again, so Meta-T transposes words. Since chat tabs came, the window kept Alt+T in every pane; it now takes it only in a chat tab or a Claude Code pane chat with the keys.

## v0.2.18

- A Claude chat's composer has its own effort chip next to the model, showing the effort, such as High, or a muted Effort while it is unset. Click it to pick from a small list. The model chip and its popover now show only the model.
- A Claude chat in bypass permissions shows its mode chip in red with a shield, labelled Bypass permissions, and a tooltip that says Claude runs every tool without asking. Shift+Tab reaches Bypass after Plan only in a chat that has run in bypass, so a chat that never opted in can't land in it by accident.
- Mark a parent tab's sidebar row only for a worker that asks for input: a question, an approval or a plan. A worker's finished turn, PR or work stays on the worker's own row, so the parent's accent bar no longer lingers.
- Stop desktop and phone notifications when a worker tab finishes a turn, since the tab that started it reads the result. A worker that asks for approval, asks a question or fails still notifies.
- Every pane that runs Claude Code's TUI now shows as the desktop chat, however claude started: typed in a shell (`cdang` too), `pitwall new -- claude`, a worktree worker, a preset or a restored tab. The chat and the TUI are two views of the one running claude, so its flags, bypass permissions included, stay in effect. Alt+T flips the focused pane between them, mid-turn too, with nothing stopped or restarted. The chat shows the whole conversation so far, typing goes into the composer (mid-turn, Claude Code queues it), Esc stops the turn, and approvals and questions are cards that 1, 2 and 3 answer. Each pane of a split decides for itself. When claude exits, the pane shows the shell again. `[chat] claude = "terminal"` starts these panes in the TUI instead.

## v0.2.17

- In a Claude chat, an approval card and its notice say what the tool runs, such as `Edit: main.go`, instead of its raw JSON input. Tool rows and cards show the chat's own files relative to its folder, and an approval answered mid-turn keeps its line above the reply that followed. A turn stopped with Esc ends on a quiet Stopped line instead of a red "Turn interrupted". An image paste that fails, such as on X11 without xclip, now says why under the composer instead of only taking its token back out. A sent prompt's thumbnail carries its `[Image #N]` token's number, not its position. Alt+T starts Claude Code's TUI in the chat's permission mode even when that is Default, where it started in the TUI's own default, such as auto mode. A chat tab keeps its first prompt as its name after a daemon restart instead of falling back to its folder's.
- The desktop chat tab has a composer under the transcript. Enter sends and Shift+Enter adds a line. While Claude works, Enter queues what you type and the button shows Queue, with a quiet Stop beside it. Esc stops the turn. Queued messages wait above the box, where Edit takes one back and the x drops it. Pasted or dropped images show as chips and `[Image #N]` tokens. The control row holds the permission mode (Shift+Tab cycles it), a model and effort picker, and a context meter that turns yellow at 75%. Each chat keeps its draft while you switch tabs.
- Claude Code starts as a desktop chat from the New task dialog, its presets and the welcome card, on the same folder or worktree. Alt+T (Super+Alt+T on mac) flips a chat tab to Claude Code's own TUI on the same conversation, for `/config`, `/login` and plugin menus, and back; a running turn asks first. "Claude Code (terminal)" in the New task dialog, `[chat] claude = "terminal"` and `pitwall new -- claude` still run the TUI. A chat tab has a header with the branch, a Terminal button, the agent panel and Open in aide.
- A chat tab reads like a desktop chat app. The transcript sits in a centered column, 960 dp by default (`[chat] width`: `comfortable`, `standard` or `full`), and reply prose stops near 96 characters. Your prompts are bubbles on the right with their images as thumbnails, and `[Image #N]` shows as a chip. Each turn's tool calls fold into one work log, "Worked for 48s · 4 tools", that opens while the turn runs. A tool row shows its verb, argument and result (line counts, matches, +N -M, passed or the exit code, and the time). Open, it shows the hunk with line numbers or the last 12 lines of output. A failed call opens by itself. Replies render as markdown, and all text selects with the mouse and copies with Ctrl+C. Code blocks, diffs and output have Copy buttons, and a finished reply has Copy reply and Copy as Markdown. Approvals and questions are cards where Claude stopped: keys 1, 2 and 3 answer an approval, and a question's options take their number keys and Enter. An answered request stays as one line with its time. Open in aide moved to the ⋯ menu.
- The notices at the bottom right of the window are two-line cards: a dot in the state's color, the tab, and what happened, such as "Approval needed · Bash: git push". A tab that waits on you, a worker's too, now gets one for a question, an approval, a plan or an error, and loses it once answered. While the window is in the background those also send a desktop notification. Set `sound` under `[notifications]` for a sound; there is none by default.
- Chats carry the provider's slash commands, with the ones that need Claude Code's terminal marked, and Claude chats update the context meter after each response instead of only at the end of a turn. ACP agents can now change mode, model and effort when they advertise how, report mode changes, and ask questions that the chat answers, such as claude-agent-acp's AskUserQuestion.
- A Claude tab whose turn ended with a shell still running in the background, such as a dev server, now reads Background instead of Working, and its row stops shimmering. It goes back to Working when the agent picks up again.
- `pitwall host status` says a host's pitwall is too old for the check when its help text runs past the 8 KiB output limit, instead of only that the output was too long.

## v0.2.16

- When a tab you opened finishes its turn, a notice shows at the bottom right of the window instead of a desktop notification. Click it to go to the tab, or × to dismiss it. Workers' tabs, the ones a pane started, still notify as before. The window keeps the newest four notices and drops one once you are on its tab with the window focused. A configured sound still plays, and a remote tab's notice names its host.
- The skillshare Overview has an Update all button when more than one update is available.
- A daemon started from inside Claude Code no longer turns off transcript saving in every pane. The daemon, its panes, its chats and `pitwall tmux-shim` now drop the session markers the starting agent or terminal set: Claude Code's `CLAUDECODE`, `CLAUDE_CODE_CHILD_SESSION`, `CLAUDE_CODE_SESSION_ID`, `CLAUDE_CODE_SESSION_ATTENDED`, `CLAUDE_PID`, `CLAUDE_EFFORT`, `AI_AGENT`, `CLAUDE_CODE_ENTRYPOINT` and `CLAUDE_CODE_SSE_PORT`, Codex's `CODEX_THREAD_ID`, `CODEX_SANDBOX`, `CODEX_SANDBOX_NETWORK_DISABLED` and `CODEX_CI`, and the terminal ids `TERM_SESSION_ID`, `ITERM_SESSION_ID`, `WEZTERM_PANE`, `KITTY_WINDOW_ID`, `WT_SESSION` and `GHOSTTY_SURFACE_ID`. Settings such as `CLAUDE_CONFIG_DIR`, `CLAUDE_CODE_USE_BEDROCK`, `ANTHROPIC_*` and Ghostty's resource paths still pass through, and a preset or tab can still set any of them.
- `pitwall host status [name]` checks each `[[hosts]]` machine over ssh without prompting: whether it answers, its pitwall version and protocol, whether its daemon runs, and how long the check took. When ssh fails it prints ssh's last lines with known secrets redacted, so a host-key failure or a Tailscale SSH check URL shows instead of a timeout. Broken daemon replies fail the check. Recovery commands quote host names and ssh destinations. `--json` for scripts, and `pitwall doctor` adds the same line per host. `pitwall host login <name>` runs that ssh at your terminal to finish a password, MFA or Tailscale check.
- `ls`, `read`, `send`, `prompt`, `wait`, `kill` and `session ls` take `--host <name>` and act on that machine's tabs over ssh, with no window open. `ls --host box --json` rows carry `"host"` and an `addr` such as `box:2` that the other commands take back.
- On Linux, a login with no `XDG_RUNTIME_DIR`, such as one over Tailscale SSH, finds the daemon under `/run/user/<uid>` instead of saying it is not running.
- Socket discovery checks for a listening daemon, so a stale socket file cannot hide a daemon still running in `/tmp` or keep its replacement there.

## v0.2.15

- `pitwall --host`, `[[hosts]]` and `worktree new --host` work on Windows. Its ssh cannot share a connection, so each use is its own ssh, and a dedicated `ssh -N -L` forwards the host's socket to a loopback TCP port and exits with the window. An ssh the window starts has no console, so logins there need a key or an agent, not a password.
- When the disk fills mid-write, the Agent errors and Timing logs no longer glue the next record onto the cut one. Settings, Agent errors and Timing also read back the whole record from lines a full disk already broke this way, which they used to skip.
- Agent errors shows a likely fix for seven more causes: a missing Python module or program, zsh here-documents in a read-only sandbox, GitHub's API rate limit, `gh pr view` asking for deprecated project cards, a site that refuses fetches, and `pkill -f` killing the agent's own shell with no output.
- Settings, Timing has a Waiting on CI section: the hours agents spent in `gh` and the sleeps and polls around it, their share of turn time, and the commands that took it, named by program and subcommand only, such as `gh pr checks`. Copy report includes it.
- Settings, Agent errors groups errors by the line that says what went wrong even when the output has color codes or zoxide's "detected a possible configuration issue" warning in it. An error whose output is empty, or only a path or a number, groups by its tool and exit code, such as `Bash failed with exit 144`, instead of under one `Bash failed`, `<path>` or `N` group. Errors already in the log regroup the same way when you open the page.
- A working agent that fails 5 calls in a row with the same error now shows **same error 5×** on its row in place of the time, with the error in its hover card, and `pitwall ls --json` gives the count and the error as `repeats` and `repeating`. A successful call, the end of the turn or a key you type clears it.
- Turn lines in `timing.jsonl` now name the pane's folder (`cwd`), and error lines in `errors.jsonl` carry the start of the turn they happened in (`turn`), so a script can count errors per turn and time per repo. Both fields are new and optional; older pitwall builds read the files as before.

## v0.2.14

- `pitwall adopt` runs; since v0.2.13 it printed the usage text and exited 2.
- A Claude Code tab whose turn ended now goes to Done when the Stop hook lists only Claude Code's own background work, such as an auto-mode scan, a dream or an idle teammate. Only shell commands, the Monitor tool, MCP monitors and tasks, subagents and workflows keep it Working, and while they do its card shows the turn's last reply instead of an old status line. A later SubagentStop that lists none of them left also moves the tab to Done. The full reply stays available to `pitwall read`, and a requested review is delivered when the tab reaches Done.
- A guarded tab starts only after its hook binary runs and denies a test command, and pitwall's pi, omp and OpenCode guard denies a command when `pitwall guard` cannot run. Run `pitwall hooks install` again if you use the guard with pi, omp or OpenCode.
- On Linux the daemon's socket, `$PITWALL_SOCKET`, answers the web protocol's `hello` as JSON lines, with no token; the control commands come next.
- `CGO_ENABLED=0 go build -tags nogui -o pitwall-core ./cmd/pitwall` builds pitwall-core, a static binary with the daemon and every command but the window, for servers, containers and arm64 boards.
- Releases include pitwall-core for Linux amd64 and arm64. `curl -fsSL .../get.sh | sh -s -- --core` installs it and links `pitwall` to it when that name is free, and `pitwall-core update` installs the next pitwall-core and hands the running daemon over.
- On Linux, `listTabs`, `readPane`, `scrollback` and `waitPane` on `$PITWALL_SOCKET` do what `ls --json`, `read`, `scrollback` and `wait` do, and `subscribeTabs` pushes the tab list as it changes; `docs/examples` has a Python and a shell client.
- A host with only pitwall-core works with `pitwall --host` and `new --host`; hooks written through a `pitwall` link or by the other binary count as installed; `doctor` warns when pitwall and pitwall-core in one folder differ.
- Restarting the daemon from the window hands the panes to the new version with their programs running. `pitwall update` no longer stops programs when the handoff fails: the old daemon keeps serving, and `pitwall update --restart` restarts it. A daemon started from this release refuses the handoff when systemd runs it as a service, since the unit would stop its panes. Updating from v0.2.13 or earlier with panes you want to keep: install with the install script first, then run `pitwall update`. Old daemons under systemd lack the guard: install the binary without running `update`, then restart the unit when you can stop its panes.
- `pitwall update --version vX` installs release vX, older or newer, and hands the running daemon to it.
- On Linux, programs open, split, prompt, send to and close tabs over `$PITWALL_SOCKET`, with the same guard as the CLI and `startId` retries that never open a second tab.
- On Linux, `worktreeNew`, the queue commands, `hostCheck` and `adopt` on `$PITWALL_SOCKET` match the CLI for tabs on this machine.
- A command that an older or newer daemon turns away always says so and names `pitwall update`; it sometimes printed `broken pipe`.
- The pitwall skill shows how a script drives pitwall over `$PITWALL_SOCKET` without the CLI.

## v0.2.13

- A tab started with the guard, here or with `--host`, no longer starts when pitwall's hooks are missing from the agent's config folder, and a worker that takes over after CI fails keeps the guard.
- A guarded tab starts Claude Code or Codex with pitwall's hook, or pi, omp or OpenCode 1 with the current pitwall extension or plugin. The check uses the tab's home and working folder, requires a synchronous guard, and refuses options that skip it. OpenCode 2 and unknown versions are refused. `pitwall doctor` checks the same guard files, and a guarded agent that cannot be resumed after a restart says why in the window.
- In a pitwall pane, `pitwall new --host` takes only a `[[hosts]]` name, and a `[[hosts]]` entry named `local` is a config problem and ignored, since `local` means this machine.
- Workers waiting on Claude Code background shell commands, monitors or other running tasks stay Working, keep `wait --until idle` and `done` waiting, and do not start the automatic close timer.
- A tab you open on another machine joins only the part of the session made for it there, never another session that has the same name.
- A tab an agent opens with `pitwall new --host` hangs under the agent's tab in a window that shows both machines, closes itself when done like a worker here, and `--id` retries a start that lost its connection without starting it twice.
- `pitwall ls --children`, `wait`, `read`, `send`, `prompt` and `kill` reach an agent's workers on another machine, addressed as `box:3` or `@<id>`; `wait` never exits 0 while it cannot see that machine, and `pitwall adopt` takes over workers whose parent tab is gone.
- `pitwall worktree new --host box` starts a worker in a worktree on another machine from this machine's commit, and a fleet lane can send its workers to a host.
- Starting a worker on another machine first checks the agent, pitwall's hooks, the repository, git's access to origin and `gh` there, and says what to fix.
- The agent skill explains workers on another machine, and `read`, `send`, `prompt`, `wait` and `kill` take the `#box:3` that `pitwall new --host` prints.
- `pitwall read` takes the `box:@<pane-id>` that wait prints for a closed worker on another machine, while its reply is retained.
- An unedited pitwall skill installed by v0.1.11 to v0.2.12 is updated again, as earlier releases' are.

## v0.2.12

- The skillshare popup runs on the focused tab's machine: a tab of box reads box's skills through box's daemon, which also masks MCP secrets there. The header names the machine and picks another, a Machines tab shows each connected machine's version, source and targets with Pull and sync, and the sidebar button shows skillshare's own mark. The button appears when the CLI is on the focused tab's machine, and a host whose pitwall is too old says to update it.
- Switching the skillshare popup's machine clears its previous preview and install flow, including with the sidebar hidden. Canceled install work stops on its daemon and releases its audit clone; hook commands stay off the wire, and failed machine checks show an error.

## v0.2.11

- `pitwall kill` takes `@<id>`, a tab id or a pane id, as the other commands do; it said "no tab matches" before.
- Close finished worker tabs after 10 minutes without an open PR or user activity, with a configurable delay and a parent-menu action to close them sooner.
- Skillshare: while the `skillshare` CLI is on PATH, a sidebar button, Ctrl+Alt+S and the palette open a popup that says what waits for a sync, syncs and updates, previews skills, agents and MCP servers with secrets masked, installs from a repository after an audit, and asks the focused agent to audit a skill. See [Skillshare](docs/usage.md#skillshare).

## v0.2.10

- Attach the Android APK to releases from the maintainer's computer. The Android app checks on launch, daily while open, or through Check for updates in Settings. Install downloads the APK with progress and a size check, then uses Android's installer and its required confirmation. Dismissing a version hides it until a newer one ships.
- The README, the web page and [Phone](docs/phone.md#android-app) lead with the Android app: download `pitwall-phone.apk` from the latest release and open it, and after that the app installs its own updates. The web page stays for iPhones and anyone who wants no app. New screenshots show the app's tab list and a chat.

## v0.2.9

- Keep messages sent during a Claude Code turn in the phone chat at their transcript position after reopening it.
- Keep permission requests' tool and full command or file on the phone. Deny presses Esc only while a permission prompt is on screen; unavailable Allow offers Deny and Open on desktop.
- Start Claude Code fresh after a daemon restart when its session has no transcript. Phone tabs show exited agents and their exit codes.
- Show shell commands and output inside Codex exec calls in the phone chat.
- Clear phone sidebar answer refusals when their prompt ends or after six seconds. Show why queued messages wait above the composer.
- A model or effort pick on the phone changes only that Claude Code session. pitwall used to type `/model <name>` or `/effort <level>`, which Claude Code 2.1.322 also saves as the default for every new session. It now opens Claude Code's `/model` picker or `/effort` slider, moves to the pick and presses `s`, the key for this session only, and closes the menu with Esc if the pick is not there. The chips show what the session runs: a change made on the computer replaces the phone's pick, and a pick the session never reports gives way after 5 seconds.
- The Android app draws an agent's replies as the markdown reader draws a file: tables get a grid whose columns stay at least 112dp wide and that scrolls sideways when they do not fit, code blocks scroll sideways, and task lists, quotes, headings and mermaid flowcharts look as on the desktop. A markdown path or link in a reply, and Open on a file tool's row, show the file full screen, its images too, with Back through the links it followed. The computer serves the file only from the tab's repo or folder, and refuses a file with a second hard link or a symlink to another kind of file; with an older pitwall, paths stay plain text. In the desktop reader too, a long code line or a wide table scrolls sideways instead of wrapping or running past the column. See [Phone](docs/phone.md#markdown-files).
- The phone's paste-picture button finds a picture copied as a content URI under any MIME type, in a URI list, as a URI in text or as an image in HTML, past a document or an unreadable URI before it, and says when the clipboard holds text or nothing. Images from the keyboard's clipboard, stickers and GIFs attach to the message they were inserted in, and Send waits for them; a long press on the message field offers Paste.

## v0.2.8

- Agent startup hooks clear a detected terminal command so a slow-starting agent reaches idle and accepts prompts.
- Review tests wait for canceled diff readers before restoring git hooks to prevent races between tests.
- Allow and Deny in the sidebar and phone match complete multi-line shell commands with their relative indentation, interior blank lines and wrapped rows. Claude commands may contain tabs; Codex commands with tabs and commands with missing or hidden text still require an answer in their tab.
- Answer Claude Code and Codex terminal questions inline on the phone, including multiSelect, several questions and Other. Attach or paste a picture in the Android composer or phone page and send it through the desktop image delivery path.
- Ctrl+click a markdown file a pane prints, such as `docs/plan.md`, to read it in pitwall over the panes: headings, lists, tables, code, local and web images, and mermaid flowcharts drawn as diagrams. Links to other markdown files open in the same reader with Back, and it redraws when the file changes. Esc closes it. See [Markdown reader](docs/usage.md#markdown-reader).

## v0.2.7

- The Android app's list draws a session with the same name on several machines as one, as the window's sidebar draws a shared session: each machine's tabs under a thin line with its name and latency, or offline in red, and no machine chip on any row. Tabs an agent opened hang under its tab behind a bar of their states. The gear shows the app's version and each machine's pitwall version, and `scripts/apk.sh` stamps the APK with a version from the highest release tag in its history, whose code grows with each commit, so each build installs over the last. Waiting on you folds two or more tabs into one row until tapped. Rows lead with their repo's icon, or its letter tile, as in the window's sidebar.
- Phone model and effort chips retain terminal setting changes made while the phone is closed, after the acknowledgements scroll away.
- Phone model and effort chips ignore mentions in transcript text. Esc protects a prompt Claude Code restores on interruption from queued phone and window messages.
- Terminal draft tracking rejects Kitty key codes outside the Unicode range before converting them to runes.
- The Android app pairs by scanning the QR code `pitwall remote pair` or Settings, Phone shows: Scan QR code on the pairing screen and on Add machine opens the camera, which the app asks for on that first tap. Paste and the address and code stay.
- The phone app and web page name the current Claude model families, including Fable 5.2. Versioned model ids supply their own family and version, hide date suffixes and show `[1m]` as 1M.
- The Android app loads Claude Code's current model and effort and stops retrying refused picks. Phone messages go into Claude Code and Codex during a turn, holding for drafts, forms and approvals. Focus and mouse reports, empty paste markers and cursor movement leave draft tracking alone. Return followed by a focus report still releases a submitted draft. Ctrl+A leaves an untouched Claude Code suggestion out of draft tracking, including with NO_COLOR. Delayed submission hooks release sent drafts.
- Scrolling tabs and chat in the Android app reuses GPU path buffers across frames. Long chats no longer allocate a widget closure for every entry on each frame.
- Pull request status uses one conditional REST list per GitHub repository across its worktrees. Unrelated branch pushes do not re-read each pull request. Fork checkouts retain their pull request status, and finished checks refresh conditionally to detect reruns. Branches that track a base or local branch match their own pull requests. Low REST headroom slows polling, and exhausted headroom pauses requests until GitHub resets the budget.

- An Android app, built with `sh scripts/apk.sh` and installed by hand: pitwall's sidebar as the home screen, with Waiting on you across sessions and Allow and Deny on a row, and each agent tab's chat with model, effort and send on the message box. It pairs with the link `pitwall remote pair` prints, with as many computers as you like in one sidebar, and reconnects to each on its own; see [Phone](docs/phone.md#android-app). The phone page's model list gains `opus[1m]`.
- The phone page names models as people say them, Opus 5.5 or GPT-6.1 Sol, in a chat's header, its model button and the model list, instead of ids such as opus-5-5.
- The sidebar's header has a monitor button, a chip icon between the board and new tab buttons, that shows or hides the monitor as Ctrl+Alt+M does and stays pressed while it shows.

## v0.2.6

- Queue tasks can start in a fresh worktree on each run with `queue add --worktree name` or the New task dialog's Fresh worktree each run checkbox. Cleanup removes unchanged worktrees with trusted teardown. Runs interrupted by a restart keep their worktree and tab. Closing a finished run closes its tab before cleanup and names any kept worktree in a notice.
- The review view's header has a base button, "into main", that b or a click opens: a filterable list of the default branch, the branch the worktree was made from with `pitwall worktree new --from`, the pull request's base and the other local branches. The Branch diff, its totals, Discard changes, Open in pager and Create pull request's `--base` use the picked base, so a stacked branch shows only its own commits. The pick is kept per tab; the default stays the default branch.
- Worktree dev servers have named URLs at `folder.repo.localhost:7778`, with `PITWALL_URL` in panes started while the proxy is bound and links in the port chip, hover card and Changes view. The loopback proxy supports WebSocket upgrades and can be disabled under `[dev_proxy]`.
- Park idle agents: with `park_idle_after = "1h"` under `[agents]`, or Park idle agents in Settings, pitwall ends a Claude Code or Codex agent's process after it sits idle at an empty input box that long, to free its memory, and resumes its session on the next key, `pitwall send` or `prompt`, reply, review comment or failed check, which goes in once the agent is back. It never parks a pane a window shows, an agent waiting on you, one running a turn, background subagents, any process but its stdio MCP servers (a background shell, a dev server, a watcher), or one with no session to resume. The row and hover card show Parked, and `pitwall ls --json` reports `parked`. Off by default; Linux only.
- The monitor shows in place of the panes, as the board does, without a tab: `toggle_monitor` (Ctrl+Alt+M, Cmd+Option+M in mac) or Show monitor in the command palette shows the shown tab's machine, and the key again or Esc brings the panes back with the same focus, scroll and splits. Its daemon samples only while it shows, and the window keeps one history per machine, so showing it again from any tab of that machine brings back its graphs with a gap for the time it was hidden. Monitor this machine in the palette is now Open Monitor tab (`open_monitor`) and still opens a Monitor tab; saved Monitor tabs restore as before.
- The phone page lists every tab as the sidebar orders it, by session and group, and updates over one stream instead of asking every 3 seconds. Tap a tab to read its agent's chat as it happens: prompts, replies, and each tool call, which opens to its output. Send it a message, queued while the agent works, and switch Claude Code's model and effort from the chat's header. Claude Code, Codex and pi transcripts show; a shell or an agent without hooks shows its state only.

## v0.2.5

- Monitor tabs use sector v0.1.5: the graphs show the last 2 minutes instead of 60 seconds; the memory, disk and network graphs keep only the room their axis labels need on the right, with each top number's unit on the line below it; and the Cores card numbers cores 0 up, so an Intel hybrid CPU such as the i9-13900 reads "cores 0 to 23, 8 with two threads" instead of "cores 0 to 47".

## v0.2.4

- Monitor tabs: Monitor this machine in the command palette, or `open_monitor`, opens a tab of the shown tab's machine, with its CPU by thread and by agent, cores, memory, drives, network and processes grouped by agent, repo and app, as sector draws them. That machine's daemon samples it only while the tab is on screen, at the interval and pause set in the tab. A box tab in a window of several hosts, or `pitwall --host box`, shows box. A machine that stops answering dims its graphs with "No data since" until it is back.
- A Monitor tab names each agent started in a pitwall pane after that pane's tab, in the CPU graph's legend, its tooltip and the process table, and a click on the agent's row in the process table goes to the tab. An agent started outside pitwall keeps its repo and agent name.

## v0.2.3

- Git operations and tests ignore inherited repository paths, so commands run from a Git hook or rebase use the selected repository.
- Add `pwbench` to compare window drawing and process CPU time across fixed spinner, title, terminal flood and scrollback workloads in a private display.
- Peek shows another tab's focused pane in a card over the tab you are on, at 80% of the window, without leaving your place: read it, scroll it and type into it, such as an answer to a permission prompt, then Esc or a click outside the card closes it. Alt+click a sidebar row, an agent under a row or a board card, press Space on the board's focused card, or run Peek at tab (`peek_tab`, unbound) from the command palette and pick one. `keep_peek` (Ctrl+Shift+Enter, Cmd+Enter in mac) goes to the peeked tab. The card's header names the tab, its agent and state, and its machine in a shared session, where a pane on another host works as it does in a split.
- A program on another machine, in a shared session's tab or a `pitwall --host` window, sets this machine's clipboard with OSC 52 only after you allow it. The first write from a host opens a dialog with the text, Allow, Deny and Remember for the host. A remembered answer goes to `[host_clipboard]` in config.toml, and Settings, Terminal, Machines changes it per host. Such writes went straight to the clipboard before. Writes from this machine's panes are unchanged.
- An agent's tab name no longer turns into a folder path when the agent sets its title to its folder, and pi's title spinner after its prefix no longer renames the tab.
- A Claude Code or Codex turn whose Stop hook never arrives is marked Done once its input box has sat still for `quiet_after`, instead of showing Working until the next prompt. A tool call in the main session restarts the wait. While a background subagent or workflow is still running, the turn stays Working and the automatic continue waits.

## v0.2.2

- A hovered machine header in `host_sections = "sections"` fills the whole row with rounded corners, with its + inside the fill. Its + ends 8dp from the edge, as the content of tab rows and group headers does, and so does a divider's rule when the + is hidden. The + sits in the middle of its own hover square: when an icon button's square and glyph differ by an odd number of pixels, as the header's 20dp square and 13dp + do at 100% scale, the square draws 1px smaller so the glyph has as much room on each side. It sat 1px up and left before.
- In a shared session, the tab prefix's N, and its palette entry, open the tab on the active tab's machine, in that tab's folder there, as the section's + does. They opened it on this machine before. With account profiles set, a tab opened on another machine, from these keys, a section's + or the machine picker, asks which account first, as a tab here does; it took the default account before. A machine with no part of the session yet makes one with a first tab under the default account, so an account other than Default is refused there, in the picker, until that first tab exists.

## v0.2.1

- When a window of several machines refuses a shared-session action, such as a tab on a host that is down or a kill while a host with a part is down, it says why in the notice at the top of the window instead of only in the log.
- `pitwall new --host box -d` opens the tab detached on box, as `pitwall new -d` does here; the flag was ignored before.
- A shared session's rows and groups on another host show their repo's icon from that host's daemon instead of a letter tile.
- A worker's sidebar row no longer says Working twice: the agent's own status update stays off the row, as on a pane's.
- A worker with a pull request open has its own card in the board's PR open column instead of folding into its orchestrator, which could sit in Done.
- The board shows the window's session by default; Scope, All sessions shows every session's tabs.
- A shared session's tabs sit together by machine in the sidebar's tree: this machine's first, then each host's in `[[hosts]]` order, below a line that names the machine with its latency, or "offline, retry in 7s" in red with ssh's error on hover. The row of machines under the header is gone, in the inbox too, and so is the host chip on each row and group header in the tree; a click or right-click on a host's line picks its color. The inbox, Waiting on you and the board still name a tab's host. Hover a line for a + that opens a tab on that machine without asking which. A drag stays within its machine, and Alt navigation and the tab digits follow the new order. `[appearance] host_sections = "sections"`, or Settings, Appearance, Machines, turns the lines into headers that fold their tabs away and count the tabs that need you while folded; with the sidebar focused, the arrow keys and Enter open and fold them. See docs/remote.md, Shared sessions.
- The README and site's first image and the sidebar picture show a shared session: this machine's tabs, then box's below its divider, with a box pane focused.

## v0.2.0

- Shared sessions: one session holds tabs on this machine and on `[[hosts]]` with `window = true`, so a tab on box never needs a session switch. The sidebar's + asks which machine a new tab opens on, `pitwall new --host box` opens one from a shell, and rows, group headers and a row of machines under the header say where each tab runs and how each host is. Remote panes get a tag with the host's name and a ring in the host's color; while a host is down its tabs stay dimmed and read Offline with when they were last seen, typing is off and their answers wait, on rows and on the board, which says the host is unreachable. A tab closed while its host is down closes there once it is back, also when two windows close tabs at once. Killing a shared session waits until every host with a part is up, and ends the tabs here only once each host shows its part gone, also when the window that killed it closed first; `pitwall session kill` leaves shared sessions to the window. A new task runs on the machine of the folder picked for it, takes that machine's branches and issues, and is refused when that machine's daemon is too old for its schedule or account profile. `pitwall new --host` refuses `--issue`, and `--guard` or a preset's variables on a host daemon too old to keep them. See docs/remote.md, Shared sessions.
- A new tab's folder may start with `~/`, the home folder of the machine its daemon runs on.
- The README and site open on one image of three views: the panes, the board and the review view.
- `scripts/release.sh` guesses only the next patch of the newest release: after `v0.2.0` it picks `v0.2.1`. Cut `v0.2.0`, or any new minor, with `sh scripts/release.sh v0.2.0`. The README and site show the current sidebar, the board and the palette, and list the board, confirm close, jump to last prompt and resumes that survive a restart.
- Remove the greyed-out comments button from the sidebar footer. It came from aide and never did anything.
- The board: every agent tab as a card in columns by what it needs from you (Needs you, Failed, Working, PR open, Done, Queued), opened from a button beside the inbox button or with Ctrl+Shift+M (Cmd+Shift+M on macOS). Approvals show the whole command with Allow and Deny; long commands and ones the guard denies send you to the tab. Workers fold into their orchestrator's card unless they need you. Scope it to a group, the ungrouped tabs or a host. A window needs a daemon of this version to show an approval's command.
- Ask before a GUI close stops an agent working or waiting on you mid-turn, including chats and popup agents. The dialog names the tab and agents and asks once, including for several panes. Closing a pinned tab or its last pane uses only the unpin dialog. Closing one pane in a pinned split uses the agent dialog when its agent is mid-turn. Killing a detached tab keeps its two-click confirmation. Turn the check off with `[appearance] confirm_close = false` or Settings, Appearance, Confirm close.
- Jump to the pane you last sent an agent prompt with Ctrl+Alt+U, or Cmd+Option+U on macOS, across tabs and sessions, including open popups. Only your own prompts count; messages from other panes and automatic messages keep the destination. Rebind `jump_last_prompt` in Settings. Prompt times stay in memory until the daemon restarts.
- Pane usage-limit auto-resumes keep their saved schedule across daemon restarts and saved shutdowns for the same stopped agent session, including overdue resets. Restored resumes cancel with a visible error after two minutes without a ready agent. Cancelled and consumed limits do not repeat; interrupted working turns get the normal restart message. A crash before typing can still require a manual continue. Chat resumes remain in memory and do not depend on saving pane state.
- Keep the pane's agent status and resume session when it runs another agent during a turn.
- Keep the pane's agent status and resume session when it runs another agent, such as `claude -p` from its Bash tool, even between turns. pitwall now tells the two apart by the process tree on Linux and macOS, not by session id, so a new agent in the tab is never locked out: Codex after Claude's `/exit`, a second Claude from the same script, or a new session after a turn that ended without a hook.
- Removed Jev and every decision feature: approval suggestions, risk flags, triage, turn check, check runs, stuck agents, the custom command provider, `pitwall jev` and the Decisions and Decision stats settings pages. Notifications send at once in the normal order, the jump key follows state order, and `TYPESAFE_API_KEY` does nothing. A `[decisions]` table still loads with a note and stays in your file. pitwall no longer reads `~/.local/state/pitwall/decisions.jsonl` or `~/.config/pitwall/credentials`; delete them when you like.

## v0.1.15

- Claude Code's empty-plan dialog keeps its Plan status and holds queued messages; a successful fork clears a fork failure notice.
- Allow, Deny and Always now press only if the permission prompt on screen shows the shell command the agent's hook reported, comparing as much of it as fits on screen; otherwise pitwall presses nothing and tells you to answer in the tab. A command with a line break or a tab is always refused this way. Prompts with no reported command, such as an edit or a fetch, keep the old check. A click on Allow or Deny also counts only if the row showed the same prompt from press to release.

## v0.1.14

- pitwall's own git reads the repository's config just before each command and turns off the programs it finds: fsmonitor, hooks, filter, diff and merge drivers, ssh and credential programs. A program added in the moment between the two can still run, so this reduces the risk and is not a sandbox boundary. Filters from your global config, such as git-lfs, keep working. With a filter set only in `.git/config`, such as git-crypt's, staging, discarding and undo from pitwall refuse instead of writing raw bytes, and a worktree pitwall makes runs no `post-checkout` hook; use worktree `setup` for that.
- Messages, review comments and `continue` now wait while your draft sits in Claude Code's or Codex's input box, and the row shows "Waits: your draft".
- `[terminal] open_path` opens file hints in a popup with a terminal viewer; Shift+Enter opens the path picker's highlighted file the same way, including host hints on their host.
- Run a `teardown` command before removing a worktree, with its ports, per-removal approval for repo commands, and a two-minute limit; failures keep the worktree and `worktree rm --force` skips teardown.

- Keep awake in Settings blocks sleep on Linux and idle sleep on macOS while agents work, with a configurable grace period afterward.

- A terminal Claude Code or Codex row answers more of what it asks: a question's options, Always on a permission prompt and Approve plan press their key, only while the screen still shows that form. A typed reply no longer goes into a menu of options, where its Enter picked the highlighted one.

- Fork a Claude Code or Codex terminal conversation into a new tab with `pitwall fork` or the tab menu's Fork item; `--worktree` creates a branch from the source checkout with its own ports and setup, without copying uncommitted changes. Menu forks have no parent; CLI forks inside a pane belong to the caller. Worktree deletion refuses while another tab uses the folder unless forced.

## v0.1.13

- Agent status rows no longer bring back the agent's name while it runs a command in the foreground.

## v0.1.12

- Fleet tests inspect queued messages under a delivery lock; pi/omp hook tests wait for completed delivery with a deadline. Chat snapshot tests limit allocations, and a benchmark measures load time.

- A program report from the pane's own agent, as Codex ("codex") and Claude Code ("claude-code") send, no longer repeats the agent's name: the row keeps the agent's update message and drops the name, and a report with no message is left to the agent's pill.
- Tab hover cards and row menus align with their rows when the sidebar shows hosts, sessions or waiting agents above the tabs.
- A program report that only names the pane's own agent, as Codex sends one, no longer shows as a chip such as "codex" beside the tab's name; the agent's mark and pill already say it.
- Hide the sidebar's host headings and session rows with `[sidebar] sessions = false` or Settings > Appearance > Sidebar > Sessions. Waiting agents stay visible with links to tabs on every host.

## v0.1.11

- Panes keep their most recent 2000 rows across daemon restarts and reboots, with colors and a dim restore-time divider. `[terminal] persist_scrollback` changes the limit or disables it with 0; guarded tabs and panes with `PITWALL_NO_HISTORY=1` save no history.

- Browse a pane's OSC 133 command blocks with Ctrl+Shift+J, including exit status, start time, output size and copies of the command, output or both. Prompt jumps and the browser link to shell integration docs when marks are missing (ENG-2965).

- Picture in picture keeps one pane in view over the other tabs: a live, read-only card in a corner of the pane area with the tab's name, agent and status. Turn it on from a tab's menu or the `picture_in_picture` key (unbound by default), drag it to another corner, click it to go to its tab, close it with its ×. The card shows the live screen even when its tab is scrolled back. Proto Level 55 adds `View.Live`.

- Hints mode (ENG-2962): Ctrl+Shift+G (Cmd+Shift+G in mac) labels every URL, path, git hash, `#number` and IPv4 address in the focused pane, and Ctrl+Alt+Shift+G every pane the tab shows. Type a label to copy its text, Shift and the label to open it (a URL in the browser, a path with the desktop opener, a number or hash on the tab's GitHub repo), Esc to cancel. `[terminal] hint_patterns` adds your own patterns. See docs/usage.md, Hints.

- `pitwall popup [--width P] [--height P] [--title T] [--dir D] [--wait] [tab] -- cmd` runs a command in a floating pane over the tab's splits, in the tab's folder, and closes it when the command exits (ENG-2966). Escape goes to the program; the close pane key closes the popup. `--wait` returns the command's exit code, so a script can use a picker such as fzf. `[[popups]]` in config.toml binds commands such as lazygit to keys. A tab has one popup at a time and refuses a second. The daemon never saves a popup, at proto Level 54.

- `pitwall form` shows a form or a small dashboard in a panel over the calling tab and prints the answers as JSON (ENG-2967). The markup is a small XML subset: `text`, `input` (one or several lines), `choice` (radio or `multi`), `button`, and for dashboards `progress` and `status`, which a script updates with `pitwall form --id x --update`. Exit 1 means the user cancelled, 2 a spec error with its line. While a form asks, the tab's row and the inbox show it waiting on you. The pitwall skill tells agents about it. Proto Level 53, an additive change.

- Timing classifies commands inside `rtk proxy` and shell wrappers and caps agent time at ten minutes only for interrupted or closed turns ending before the live idle cap's cutoff on October 31. Agent errors keep their tab name and branch after a tab closes. `[stats].exclude` leaves matching tab names or branches out of both pages; Timing's Leave out of stats action adds a tab's name to that list.

- Programs and scripts can report what they do (ENG-2961): pitwall reads the Program Status Protocol, OSC 7501, and `pitwall status working|blocked|done|error|idle [--app name] [--progress N] [--message text]` sends the same report from a script inside a pane. The row shows the program's name, message and a progress bar; where no agent owns the pane, its glyph, pill and inbox section follow the program, so a failed build waits in Waiting on you and a running one sits in Working. An agent's own state wins over a program's in the same pane. A working report goes when its process group exits, a done or error one when you type into the pane. Proto Level 52.

- Reply to an agent from the sidebar (ENG-2964). A row whose agent asks a question shows Reply beside its pill, and every agent row's menu has Reply…. Both open a small editor under the row: Enter sends, Shift+Enter adds a line, Escape closes it and keeps the draft for that tab, and Up brings back earlier replies. A paste of more than three lines or 800 characters stands in the draft as one block, `[Pasted text #1 · 42 lines]`, which Backspace removes whole. Ctrl+V with an image and no text on the clipboard attaches the image, saved by the daemon as a pane's pasted image is. The reply goes in the way Request changes does: pasted once the agent waits for input, images first, then Enter.
- `[sidebar] workers = "separate"`, also under Settings, Appearance, Sidebar, brings back a row of its own for each worker tab: under its agent's row behind the bar of their states in the tree, and sorted on its own in the inbox. `folded`, the compact sub-rows, stays the default. It applies without a restart.
- A tab whose workers or agent panes you folded stays folded after the window switches to another session or host and back. They used to unfold again each time.
- Ctrl+Shift+I (Cmd+Shift+I in mac) opens a path picker over the focused pane's folder: type to filter, Tab to mark several, Enter to type their paths at the cursor. Rebind it with `insert_path`.

- The review view's Staging scope stages and unstages single hunks or whole files, with s and u or a click, in Unstaged and Staged groups, so you can commit part of an agent's work. On a `pitwall --host` tab, Stage hunks in terminal runs `git add -p` on the host; `stage_terminal` gives it a key.
- Session dots in the host list show waiting agents before unseen finished turns, then work; the tab count adds how many need you or are done when there is room.
- Session dots in the host list prioritize waiting agents, unseen finished turns, then work. Counts show how many need you or are done when there is room. Hover a session to preview up to 12 tabs in urgency order. Click a tab to switch to it. Settings, Appearance, Sidebar turns the preview off or on live.
- Session dots in the host list prioritize waiting agents, unseen finished turns, then work. Counts use the session switcher's needs-you rule when there is room. Hover a session to preview up to 12 tabs in urgency order. Click a tab to switch to it. Settings, Appearance, Sidebar turns the preview off or on live.
- Open a pane's scrollback and screen in `$VISUAL`, `$EDITOR` or `vi` from its right-click menu or the unbound `edit_scrollback` action. The editor runs in a split to the right, and its temporary text file goes away when it exits. `pitwall scrollback <pane> [--lines N]` prints the same plain text with wrapped lines joined. Full-screen programs on the alternate screen give only their current screen. Editor panes close on a daemon restart or reboot.

- Tab search lists the current session's tabs first, and another session's tab names its session and host before its group, so a long group name no longer hides it.

## v0.1.10

- Tab search (ENG-2958): Ctrl+Shift+K (Cmd+K on macOS) finds any tab of any session and host by name, branch, group, folder, agent, pull request or first prompt, typos included, and reopens tabs you closed. The daemon keeps the last 200 closed tabs of the last 30 days; reopening one puts it back in its session, group and folder with its agent resumed, or in the repository when Archive removed its worktree. Delete forgets one. `tab_search` rebinds it; proto Level 50 adds `ReopenTab` and `ForgetTab`.
- `pitwall tmux-shim -- <cmd...>` maps Claude Code agent teams' tmux calls to native split panes in the lead's tab, with pane input, titles, queries, respawn and cleanup (ENG-2960).
- Worker tabs fold into their parent's row (ENG-2959). In the tree and the inbox, the tabs an agent opened list under its row as compact sub-rows, after its agent panes, with a count such as "2 agents · 3 workers · 1 approval" in place of the fleet bar. The parent's pill and accent bar show the most urgent of it and its workers, and a worker that asks for an answer keeps its sub-row while folded. In the inbox a worker has no row of its own, and its parent sorts by the most urgent of the family. Settling or snoozing a parent does the same to its workers, and a worker that asks wakes or unsettles it. Click a worker's sub-row to show it; right-click it for its tab menu.
- On Omarchy, `theme = "omarchy"` takes the colors of the Omarchy theme in force and follows a theme switch live, without a restart (ENG-2963). It is the default where Omarchy runs and the config names no theme. Programs in panes get the theme's colors from OSC 4, 10, 11 and 12 queries, and a light or dark report when they turned on mode 2031. Text and status colors too faint on the theme's background are lifted until they read.
- Hovering an agent's row in the inbox shows a settle button left of "…" and "×", one click in place of a drag or the menu; on a settled row it unsettles. It does what the menu's Settle and Unsettle do, Undo notice included. Rows with Allow and Deny or a plan's button leave it out, and the tree's rows are unchanged.
- The inbox's Active section is now called Waiting on you. Working keeps its name.
- In the inbox view, a window of several hosts lists its waiting agents under Waiting elsewhere, leaving out the current session's, which the inbox already shows; the tree view's Waiting on you list is unchanged.

## v0.1.9

- The sidebar has a second view, the inbox (ENG-2957): every agent tab of the session in one list, in sections by what it needs from you: Pinned, Active (requests and failures first), Working, Snoozed and Settled, then shells on their own. Drag a row between sections or use its menu to pin, settle, snooze (in an hour, this evening, tomorrow morning, Monday) or wake it, with an undo notice after each move. A snoozed tab wakes early on an approval, question, plan or failure; a tab settles by hand, after `settle_after_days` (3) without agent activity, or when its pull request merges. The daemon keeps settle and snooze, so they survive a restart and show in every window, at proto Level 49. The button left of + in the sidebar's header, Settings and `[sidebar] view` switch views; the tree stays the default.

## v0.1.8

- When an update's handoff fails after the panes went over, the old daemon now waits for the new one to read why, instead of closing after a second, so `pitwall update` reports the real reason rather than a broken pipe.
- On Windows, `pitwall logs -f` keeps following a log that is replaced while it opens it, instead of stopping on the error.
- Panes show images printed with the kitty graphics protocol, as `kitten icat`, `chafa` and `timg` print them: PNG, RGB and RGBA sent in the escape sequence, placed at the cursor, scrolled with the text into the history and capped at 64 MB a pane and 256 MB in all. Reading images from files or shared memory is refused. The PTY now reports its size in pixels. `graphics = "off"` under `[terminal]` turns images off. On the socket, frames carry the placements and the window asks for each image's pixels once with `Image`, at Level 48.
- Restored agents start 100 milliseconds apart, with the most recently used session first. `[agents] startup_per_agent_delay_ms` changes the gap; 0 starts all at once. Shells start immediately.
- `pitwall agent explain` explains a live pane's state or a saved screen with the matched pattern, unsuccessful checks, process detection and hook history; `--json` prints evidence for bug reports.

- Screen-detection patterns update from pitwall's repository at daemon start and daily without a binary release. Each update must pass the bundled screen fixtures; `[updates] screen_patterns = false` turns fetching off.
- One window can show this machine's sessions and those of the `[[hosts]]` that set `window = true`, each under its own heading in the sidebar, with a Waiting on you list of the agents blocked on any of them. Each host connects and reconnects in the background, and one that is down shows why in its heading while the rest keep working. The switcher, notifications and session search cover every host, and each action goes to the daemon that owns its tab or pane. `pitwall --host` still opens a window on one host.
- Agents can report their name, state and exact resume command with `pitwall report-agent`; pitwall clears the identity and resume command when the pane returns to an idle shell.
- On Linux, pitwall saves your tabs and agent sessions before the system shuts down: it holds logind's shutdown for the moment the save takes, and an agent the shutdown stops no longer closes its tab first, so every agent resumes after the reboot. It saves before the system sleeps too. A SIGHUP at the end of a login session now saves before the daemon exits, as SIGTERM does. pitwall also keeps up to 48 snapshots of your saved tabs, one every 15 minutes, in `snapshots/` next to `state.json`, plus one at each start and one before a save with no tabs replaces one with tabs. `pitwall snapshots` lists them and `pitwall snapshots restore <name>` puts one back (see docs/state.md).
- The web protocol's `import` takes `pinned`, so an imported chat keeps aide's pin (ENG-2707).
- The web protocol's `start` and `send` take a provider `skill`, which a queued message keeps: Claude runs it as its slash command and Codex as a skill input item, as aide's built-in backend did. The fake providers answer `Handled with <provider> skill <id>: <text>` (ENG-2942).
- The fake providers have a `codex commentary` script: a Codex turn whose commentary and final answer are separate items with their `phase`, so aide's commentary spec runs on the daemon (ENG-2941).
- Web clients bring an archived chat back with `unarchive`, as aide's Restore and its reopening of a closed Agent pane do (ENG-2940). The chat returns in a new tab in its folder with its id, transcript and provider session, so the next message resumes the session it had. An imported chat unarchives too. On the socket it is `ChatUnarchive` at Level 46.
- A chat started without a prompt, as aide starts one, takes its tab's name and its title from the first message it is sent, as an agent pane's tab does. It used to keep the folder's name.
- Web clients rename and pin a chat with the new `rename` and `pin` commands, as aide's task history does (ENG-2938). Rename names the chat's tab, so the chat's title follows it, and refuses with `conflict` a name another tab of the session has. Pin is the chat's own flag in its `config.json`, not the tab's pin, so a pinned chat still archives. Chat entries carry `pinned`, and both survive a daemon restart and archive. On the socket they are `ChatRename` and `ChatPin` at Level 45.
- Web clients read a chat's turn checkpoints: `checkpoints` lists the turns whose checkpoint the tab still has, `checkpointDiff` returns what one turn changed as a patch and a file list, and `rewindPreview` shows what a rewind would do to the files now. `rewind` takes `keepFiles: true` to drop the turns and leave the files alone, which aide calls a conversation-only rewind. See `docs/web-protocol.md`, checkpoints.
- Web clients switch a chat to the other provider with `set` and `provider`, between turns, as aide's model picker does: the chat's Claude or Codex process ends, the other starts a session of its own, the transcript says "Switched to Codex", and the next message carries the conversation so far (its last 24,000 characters) quoted as aide quotes it. A switch while a turn runs or waits on an answer is held, as aide holds it: the snapshot shows it as `pendingProviderSelection`, the latest choice replaces it, and it runs once the turn ends (ENG-2941). A provider that does not start leaves the chat where it was.
- Chats aide starts get aide's Jev gates in the daemon (ENG-2934). aide hands over its TypeSafe key, its per-workspace consent and its gate settings with the new `setJev` web command; the daemon keeps them in memory only and never sends the key back. No turn of such a chat starts without consent for its folder, a key, and Jev's preparation of the prompt, which adds the workspace evidence Jev chose. A refusal fails the command with code `jev` and aide's message. With aide's tool gate on, Jev allows or denies the tool approvals it is sure of before they reach the user. Chats started from pitwall itself are unchanged. `PITWALL_FAKE_PROVIDERS=1` also fakes Jev, which then answers 0.8 to every question.
- The fake providers follow the chat's permission mode as a real CLI does: `bypassPermissions` opens no command, file-change or file-read approval, and `acceptEdits` opens no file-change approval. aide's Full access spec now runs on the daemon.
- `TestReadUsage` takes the window its fake `Usage` saw over a channel, so the race detector no longer fails main's linux job on it.
- Web chats take aide's attachments on `start` and `send`: images, workspace files and pasted text. Claude and Codex get images as images and the rest quoted after the prompt as aide quotes them; the transcript and the queue show them. Over aide's limits (8 attachments, 5 MiB an image, 10 MiB of images, 256 KiB a file or paste) the command answers `invalid`. Before, any attachment answered `unsupported`.
- Web chat summaries carry recent prompts, snapshots expose queued messages and usage-limit banners, and queue commands edit, reorder, remove, resume or steer pending messages.
- Timing ends a turn you interrupted or whose pane closed at most ten minutes after the agent's last call. A Claude Code session that hung after starting `true` showed a 4.5-hour command. Old turns in `timing.jsonl` keep their numbers.
- The daemon's liveness and message timings are read atomically, so a test that shortens them no longer races timers left by the one before it (main's linux job failed on that race).
- `pitwall chat fork <chat> <turn>` opens a new chat that goes on from the end of a turn through the agent's own fork (Claude's `--fork-session` with `--resume-session-at`, Codex's `thread/fork`), beside the chat or in a new worktree with `--worktree`; the chat it forks does not change. `pitwall chat rewind <chat> <turn>` drops that turn and the ones after it, puts the files back as the turn found them, and refuses as Undo turn does when HEAD moved. An agent that cannot fork gets a text recap of the chat instead, and the transcript says so. Web clients get both as the `fork` and `rewind` commands.
- A Claude subagent's text and tool calls no longer show in the chat as if the main agent made them. They go on the Task call as `subagentTools`, which aide shows as "Explore · 2 tool calls". The fake providers gain the scenarios aide's e2e still lacked on the daemon: `three approvals` (several open at once), `empty reply`, `think-stream`, `tool kinds`, `auth error` and `usage limit <unix seconds>`. A deny with a reason now replies with it.
- A chat's snapshot says `interactionMode: "plan"` while its permission mode is `plan`, and `build` otherwise, so aide shows a web client's chat in plan mode.
- When every hook is already installed, the Install hooks dialog says why an agent may still send none: Codex needs `/hooks` once to trust them, and an agent started before the install needs a restart. Closing that dialog hides the pane notice. Before, it said only "already installed" and the notice stayed.
- Web clients see archived chats: `listSessions` with `archived: true` lists them, with the title they had when archived, and `read` returns an archived chat's transcript. A new `import` command stores an old aide session as an archived chat under its aide id. Importing again replaces an earlier import, and never touches a live chat or one pitwall archived itself.
- Web clients can read what Settings, Usage shows: `readUsage` answers with each plan limit and its reset times, and the tokens and list-price cost of every agent's session files by day and by session, plus `[usage] show_cost`. aide's usage page reads it.
- Web clients see each chat tab's pull request: its list entry carries `pr` (number, state, checks, review, why it is not ready), from the poll pitwall already runs, so aide shows checks without calling GitHub. `reviewThreads` reads the unresolved review threads and change requests, `prPrompt` returns the message Send failures or Send review comments would send, capped as they cap it, and `mergePR` merges by `[git] merge_method`. A failed `gh` answers the new code `forge`. See `docs/web-protocol.md`, Pull requests.
- `PITWALL_FAKE_PROVIDERS=1` reaches the daemon: its Claude and Codex chats run the scripted providers, so aide's e2e can run against a real daemon. Without it the daemon still starts no Claude or Codex driver.

## v0.1.7

- A chat's tool calls record when they started and ended, as aide's do, so aide's web client shows their durations. `testdata/web-protocol/` holds one conformance fixture per fake provider scenario: the events, the delta stream a web client gets and the snapshot it ends on. aide vendors them, and `go test ./internal/session/fake -run TestConformance -update` rewrites them.
- A custom theme's long name no longer runs into its "custom" tag in Settings, Appearance. The name ends in "…" instead.
- A built-in `dracula` theme.
- The phone page answers chat tabs: it shows an approval's tool and command or file, a plan's full text and an input request's questions, and sends Allow, Allow for session, Deny with a reason, Approve plan and typed or tapped answers to the chat as the GUI does. The first answer from any client wins. Push notifications cover chat tabs as they do terminal tabs.
- Web clients can drive chats, not only watch them: `start`, `send` (steer and queue included), `interrupt`, `resolveApproval`, `resolveInput`, `set`, `archive`, `read`, `listSessions`, `listProjects` and `listWorktrees` run the same chat-loop operations as `pitwall chat` and answer the same result codes. The first answer to an approval wins, and a second client gets `conflict`. Fork, rewind, unarchive, archived chats and attachments answer `unsupported` for now.
- A chat saved mid-turn loads with that turn interrupted and the line "pitwall restarted during this turn", its running tool calls failed, and its pending approvals and questions expired with a note, so nothing shows as running or answerable that the provider no longer knows. A provider that exits on its own leaves no tool call running either. Set `chat_continue_after_restart = true` under `[agents]`, or **Continue chats after a restart** in Settings, to have pitwall send "Continue where you left off" to such a chat, at most 3 times per chat in 5 minutes.
- The Claude chat driver handles approvals: it asks before a tool runs and takes allow, allow for the session, or deny with a reason Claude reads. A plan Claude submits waits for approval, and approving it takes the chat out of plan mode. Questions Claude asks wait for an answer, an interrupt stops the turn and withdraws its open asks, and the model, effort and mode change while Claude runs. Chats use it once the daemon runs the driver.
- Configure ACP v1 agents with `[[agents.acp]]` and select them with `pitwall chat new --provider acp:<name>`. `pitwall chat providers` lists configured agents over the shared socket API. Chats stream text and tools, ask for approval, support cancellation, and resume only when the agent supports session load.
- A new daemon can take over a running daemon's panes, PTYs and socket on Linux and macOS without the processes noticing, with output, queued input, scrollback and held tabs intact. A failure at any step leaves the old daemon serving. `pitwall update` does not use it yet.
- A chat tab shows its transcript instead of a placeholder: prompts, replies, one line per tool call that a click opens, reasoning folded, Allow, Allow for session and Deny on an approval it waits on, and an Open in aide button where aide is installed. The sidebar marks the tab with its agent, and the agent panel (Ctrl+Shift+L) shows the chat's plan, timeline and the changes in its folder.
- New `pitwall update` installs the latest release, then hands the running daemon's panes to the new binary on Linux and macOS, so agents, dev servers and test loops keep running with their scrollback. The Update button does the same after its install. If the handoff fails, `pitwall update` restarts the daemon as before and says why; the button shows why and leaves the restart to "Restart to finish". Windows keeps the restart.
- Chats last past a daemon restart. The first command that touches a chat resumes the agent's own session; if the agent refuses the resume, the chat starts a new session, says it resumed without history, and sends a recap of earlier turns with the next message.
- `[web] bundle` names a built aide web client, and the daemon serves it: on the local listener at `/`, which `pitwall web open` opens in the default browser, and to paired phones at `/app/` on the phone page, with the web protocol at `/ws` there. The browser gets a session cookie for a one-time code (or, on a phone, the device token) and its `hello` token from a bootstrap, so no token goes in a URL. The bundle's pages run under a strict Content-Security-Policy with no inline script.
- `pitwall chat` starts and drives chats: agents pitwall runs over their own protocol rather than in a terminal, each in a tab of its own. `chat new`, `send`, `approve`, `interrupt`, `set`, `read`, `wait` and `archive` work over the daemon's socket, and `pitwall ls` lists chats in their own section. The daemon starts no agent driver yet, so `chat new` says pitwall cannot run that agent until one is wired in.
- The Codex driver for managed chats answers command, file change and input requests, steers a deny's reason into the turn, interrupts and steers turns, and shows the turn's plan. Nothing starts it yet.
- Add an OpenCode managed-session driver with streamed text and tool calls, permission replies, questions, interrupt and session-ID resume. The daemon's provider selection is separate work.
- The daemon has a Claude Code driver for managed chats: it runs `claude -p` in stream-json mode, sends turns and maps streamed text, tool calls, usage and limits to chat events. Nothing starts it yet.
- A chat gets what an agent pane gets: an activity in the sidebar with triage, notifications and the Unseen dot, a turn checkpoint before each turn for This turn and Undo turn, its worktree's port block and `PITWALL_PANE` in its environment, and limit resume, which sends "continue" to the chat once a plan limit resets. Claude chats' plan limits show on the Usage page. A worktree's `setup` command does not run for a chat yet; `chat new` says so.
- Managed-session tests and aide e2e can use scripted Claude and Codex providers without starting agents. The daemon opts in with `PITWALL_FAKE_PROVIDERS=1` and logs a warning.
- Queue tasks for a local time with `--at HH:MM` or repeat them with `--every 24h`, also available through Start at in New task. The sidebar shows the next start, capacity limits still apply, and missed repeats run once after sleep.
- `docs/web-protocol.md` specifies the protocol aide will use to drive chats over a localhost WebSocket, with a JSON Schema (`docs/web-protocol.schema.json`) tested against aide's delta fixtures. Nothing serves it yet.
- `[web] enabled = true` serves the web protocol's handshake on `127.0.0.1` for local clients such as aide. The address and token go in `web.json` (mode 0600) in the state folder, and `pitwall web token --rotate` replaces the token. Requests from another site's page or through a rebound DNS name are refused. Commands answer `unsupported` until later releases add them.
- A new daemon can take over a running daemon's panes, PTYs and socket on Linux and macOS without the processes noticing, with output, queued input, scrollback and held tabs intact. A failure at any step leaves the old daemon serving.
- Web clients can subscribe to a chat and to the chat list. A subscription starts with a snapshot, or with the deltas missed since the seq the client sends, and then gets every delta in order. Streamed text is merged into one delta per 16 ms. A client that falls 256 messages or 4 MiB behind gets a fresh snapshot instead of the backlog, and one that stops reading for 30 s is disconnected.
- The phone page retries a port that is in use every 2 seconds. It waited for the settings to change.
- Pane exit tracking can follow transferred processes on Linux and macOS, including processes started by the previous daemon. Older Linux kernels report an unknown exit code for these processes.
- A group you made by grouping tabs shows their repo's icon in place of the folder when all its tabs are in one repo, its worktrees included. An icon you picked still wins, and the first tile in **Icon and color** brings back the repo's icon.
- A group header counts its tabs that need you, are working, or finished a turn you have not seen, each with its row's state glyph. It showed only a count of tabs with something unseen.
- Settings, Agents can send CI failures once per head commit and requested review changes once per review. Both are off by default, with one message held while an agent works. The existing `auto_send_failures` config key still works; ordinary tabs can now receive more than two failing commits, while fleet escalation keeps its limit.
- Terminal state can be saved and restored for a future daemon handoff, including scrollback and partially read escape sequences.
- New task has an editable model picker per agent, with Claude aliases and Codex cache suggestions, and remembers each agent's choice. `pitwall new` and `pitwall queue add` accept `--model`, including `default` to leave the model unset.
- Search all sessions from the command palette, or bind `search_all` to a key. Results group matching scrollback and agent transcript excerpts by tab, including detached tabs. Enter opens the tab at the scrollback line or shows the matching transcript excerpt.
- Choose named Claude Code and Codex account profiles in New task and New tab. Tabs keep their account after a restart, show its label and color, and track usage limits and limit resumes per profile.
- Usage-limit resumes defer to Claude Code's own auto-continue setting to avoid sending continue twice. The tab's hover card explains when Claude handles the wait. Codex resumes are unchanged.
- A Codex tab stopped at its folder trust dialog shows as needing you. It showed as idle.
- Drop image files onto an agent pane to paste their quoted paths. Clipboard images now use the same private save-and-paste path locally and over `--host`, with images kept under the state directory until their tab closes. A shell receives dropped paths and ignores clipboard images.

## v0.1.6

- Ctrl+V in a Claude Code or Codex pane of a `pitwall --host` window pastes an image from this machine's clipboard. The window sends it to the host, which saves it to a private file for a day, and pastes that file's path, which the agent attaches. It used to send Ctrl+V, and the agent found no clipboard on the host. A host whose pitwall predates this says so under the pane.

## v0.1.5

- Settings, Agents adds, edits and deletes presets: name, agent, model, effort, extra arguments and the guard. pitwall writes the model and effort as the agent's own flags in `config.toml`. Renaming a preset renames it in the fleet lanes; deleting one turns those lanes off.
- Settings, Fleet shows the agent, model and effort each lane runs, and has a New preset button.
- The phone page and its push notifications show PR open for a finished turn whose branch has an open pull request. They showed Done.
- Timing no longer charges a Claude Code or Codex call that sent no end, such as one another hook blocked, to its command until the turn ends. It counts for nothing once the agent moves on, and its time goes to the model, so a blocked `gh pr create` no longer shows 79 minutes. Old turns in `timing.jsonl` keep their numbers.
- A `pitwall --host` window shows each repo's favicon or logo, or its letter tile, in the sidebar, read from the repo on the host. Its rows used to show only the agent's mark. A host whose pitwall predates this gets letter tiles.
- Splitting a pane opens the new one in that pane's folder, so a `cd` in the shell carries over. It used to open in the session's folder.

## v0.1.4

- Fleet mode, off by default, in Settings, Fleet and under `[fleet]` in `config.toml`. Three lanes, small, normal and big, each name one of your presets; `pitwall worktree new <name> --lane small -- "<brief>"` starts the lane's preset on the brief, and `pitwall worktree lanes` lists them. The pitwall skill tells orchestrator agents to route each task to a lane by size.
- Fleet mode puts the contents of a worker contract file, set with `contract`, before every `--lane` brief.
- Fleet mode nudges a lane worker once when it runs past its lane's timebox with no pull request open, and tells the tab that started it once past twice the timebox.
- Fleet mode escalates a lane worker whose checks fail again after `auto_send_failures` sent them twice: it tells the parent tab, or with `escalate = "respawn"` starts the big lane in the same worktree with the diff stat, the failure and the old agent's last screen.
- A finished turn whose branch has an open pull request reads PR open, with a pull request icon, in the sidebar, `pitwall ls`, `ls --json` (`pr-open`) and the phone page. `pitwall wait --until done` and `wait --children` wait until the pull request merges or closes.

- In Claude Code and Codex panes, Ctrl+V and Ctrl+Shift+V both paste text or an image: text goes in as a paste, and with an image on the clipboard the agent gets Ctrl+V and attaches it. Codex used to answer Ctrl+V with text on the clipboard by saying it found no image.
- Pasting with only an image on the clipboard no longer stops every later paste in the window from working on Wayland.

## v0.1.3

- Settings, Agent errors shows a likely fix for known causes, such as unquoted globs in zsh or a missing command, and Copy report includes it. Ask an agent to fix these opens New task with the report as the prompt.
- Settings, Agent errors has charts: tiles for the errors, the tokens they took, errors per active day and the top cause's share, a bar per day stacked by kind, and a split by cause whose hover outlines the cause's group.
- `pitwall doctor` checks the install: that the `pitwall` on PATH is the one running, that the daemon runs the same version, each installed agent's hooks and skill, the config, and linger on a Linux host over ssh. It prints the command that fixes each failure and changes nothing.
- `pitwall wait --children --done-line` waits for each worker's last line to read `DONE` or `BLOCKED: <why>`. A worker that stops without one gets one nudge; a second miss prints `no-done-line`, and `BLOCKED` ends the wait like a blocked tab. The pitwall skill tells orchestrators to end every brief with that line.
- After a daemon restart, a resumed agent whose turn had finished still shows Done, so `pitwall wait --children` no longer waits forever on a worker that finished before the restart. One that was mid-turn is told to continue once it is back.
- `pitwall wait --children` no longer counts a worker done while a message from `pitwall send` waits to be typed into it.
- `pitwall ls` has a SINCE column and `--tree`, which puts each tab under the tab that opened it. `ls --json` adds `parent` and `since`.
- The pitwall skill checks for running workers before starting any, tells you the tab numbers it opened, asks workers for a report and a done line, and nudges workers that time out. A copy you have not edited updates on its own.
- Second opinion, in a tab's menu, the review view, the command palette and `pitwall review`, has the other agent review the tab's changes: Codex for Claude Code, Claude Code for Codex, your pick for any other agent. The reviewer opens read only in a split, and its reply goes to the tab's agent, which checks each finding before it changes anything.
- The hover card of a tab with an open pull request says why it cannot merge yet: conflicts, failed checks, changes requested (or awaiting re-review), checks still running, or no approval. A pull request ready to merge shows Ready on its chip, and `pitwall ls --json` has the reason in `pr_state`.
- A branch pushed to GitLab, Gitea, Forgejo or another host that is not GitHub has Open compare page in its tab menu, which opens the host's page for starting a pull request.
- Set `auto_send_failures = true` under `[git]` to send a pull request's failed checks to the tab's agent when CI fails, at most twice per branch and never while the agent works or GitHub still shows an older commit.
- A working agent whose screen has not changed for 20 minutes shows "quiet 20m" on its row in place of the time, and `pitwall ls --json` gives `quiet_since`. Set the minutes with `quiet_after` under `[agents]`. With `continue_when_quiet = true`, pitwall types `continue` into it once.
- `pitwall status [pane] -- text` puts a line of text, such as "CI 3/7", under a tab's row and in its hover card; without text it clears it. `pitwall ls --json` gives it as `status`.
- A Plan row has Request changes…: type what should change, and pitwall types it as your reply the next time the agent waits for input. It never answers the plan dialog for you.
- Agent presets: an `[[agents.preset]]` table in `config.toml` names an agent with its arguments, such as its model and effort, and environment. The New task dialog lists presets after the plain agents, and `pitwall new`, `pitwall worktree new` and `pitwall queue add` take `--preset NAME`. A resumed agent keeps them. Settings, Agents lists them.
- The guard: `--guard` on `pitwall new` and `pitwall worktree new`, or `guard = true` in a preset, makes Claude Code, Codex, pi, omp and OpenCode 1 refuse `git push`, `gh pr merge`, `terraform apply` and similar commands with a reason the agent reads. `guard_deny` under `[agents]` adds patterns, and `guard_workers` turns it on for every worker an agent opens with `pitwall worktree new`. It reads command text only: a seatbelt, not a sandbox. Run `pitwall hooks install` again for pi, omp and OpenCode.
- OpenCode 2 loads pitwall's plugin again, so its tabs show Working, Approval, Input, Done and Error and report failed commands. Run `pitwall hooks install` again: it adds `plugins/pitwall/tui.js` next to `plugins/pitwall.js`. OpenCode 1 needs version 1.4 or later.
- The update check reads the latest release from github.com's redirect instead of GitHub's API, so the Update button no longer goes missing when other tools on the machine use up the API's 60 requests an hour.

## v0.1.2

- Settings has a Timing category: how your agents' turns split between the model, tests, builds, CI, other tools and waiting on you, per day and per task from prompt to merge, with the slowest commands and a Copy report button. The daemon keeps it in `timing.jsonl`, redacted, with no prompts or output.
- An orchestrator's workers start folded into its row, so a fleet takes one row until you click its bar to list them.
- Settings has an Agent errors category: every failed tool call and API error from Claude Code, Codex, Cursor, Gemini CLI, OpenCode, pi and omp, kept redacted in `errors.jsonl` and grouped by cause over 7 days, 30 days or all time, by count or by tokens, with a Copy report button to hand the list to an agent to fix. Run `pitwall hooks install` again to update the OpenCode plugin and the pi and omp extension.
- After an update, pitwall offers to restart its background service whenever that service still runs the older version, not only when the protocol changed.
- The conflict radar marks a tab's row, and puts up its notice, only for an overlap with a tab whose pull request is open. Sibling worktrees still at work, like a fleet of agents, no longer mark each other's rows; the hover card still lists every overlap.
- omp tabs show Oh My Pi's own gradient π instead of a coral letter badge.
- A character the sidebar's font lacks, such as the π omp puts in its tab title, no longer draws as a box in bold and medium titles; it comes from the terminal font, as it already did in regular text.

## v0.1.1

- Oh My Pi (`omp`) works like pi: its tab shows Working, Done and Error, the side panel follows its session, and it resumes with `omp --resume <id>` after a restart. `pitwall hooks install` writes pitwall's extension to `~/.omp/agent/extensions/pitwall.ts` when omp is installed; with `$PI_CODING_AGENT_DIR` set, omp loads pi's copy, which reports as omp too.

## v0.1.0-beta.18

- A tab's cost reads `~$3.20` and says it is an estimate at API prices. The price table is checked again: Claude Sonnet 5.5's cache reads drop to $0.10, and Claude's fast mode, Opus 4.5, Sonnet 4.5 and GPT-5.6 Terra get prices.
- A worktree tab whose port block has a dev server listening shows its port as a chip, `:3010`, that opens `http://localhost:3010` in the browser. The hover card and the agent panel's Changes view list every open port of the block.
- New task can start from an open GitHub issue: **From issue** fills the prompt with the issue and names the worktree's branch `issue-<n>-<title>`. `pitwall new --issue <n>` and `pitwall queue add --issue <n>` do the same for the prompt. Ctrl+click in **Agent** picks several agents, which start one task each in their own worktree, side by side.
- The review view has a This turn scope: what changed on disk since the agent's latest turn started, from a snapshot the daemon takes when an agent with hooks gets a prompt. It opens there after a finished turn, and Undo turn puts the turn's files back, with Redo turn to bring them again.
- An agent that stops on its plan's usage limit gets `continue` typed into it a minute after the limit resets. The tab's pill shows when, and Cancel resume in the tab's menu or typing in the pane stops it. Turn it off with `resume_after_limit` under `[agents]` or in Settings.
- Send failures to agent and Send review comments to agent, in the tab menu, the command palette and the PR hover card, send a pull request's failed checks with the end of their logs, or its unresolved review comments, to the tab's agent as one prompt.
- Pinning a tab moves it to the top, after the tabs already pinned, as in a browser; unpinning puts it right after them. A grouped tab moves within its group.
- A tab an agent opens with `pitwall new` or `pitwall worktree new` joins the agent's group, so it hangs under the agent's tab even when the agent's tab is ungrouped and the repo has a group. `pitwall worktree new` no longer makes a group for the repo when run from an agent's pane.

## v0.1.0-beta.17

- Decisions get a measured rework. Triage asks two yes/no questions (blocked on you: now; nothing to do: fyi) in place of a rounded score that turned most split answers into "later", and holds out 20% of panes so `pitwall jev report` can tell whether it helps. Approvals with a risk pitwall sees show it without asking the model; the rest ask whether you asked for the call and whether it is hard to undo. New: check runs (`[decisions.check]`) catch a check that exits 0 but still shows a failure, skip or bypass, and mark the turn Check; stuck agents (`[decisions.stuck]`) flag an agent working 10 minutes on a loop as Working · stuck. The turn check is now measured by whether your next prompt reads as a correction, against a plain rule. Reading the screens of agents without hooks (`[decisions.agents]`) is removed: a config that sets it gets a note.
- An orchestrator whose turn ended while its workers still run shows Watching, a blue outline with an eye, instead of a Working pill that looked like its workers'.
- An SVG icon whose viewBox doesn't start at 0,0 draws in place, where oksvg drew it shifted and clipped. pitwall's own icon is its mark without the dark tile, which read as a black square on the sidebar.

## v0.1.0-beta.16

- A shell tab in a repo shows the repo's icon too, and a tab's icon follows the folder its first pane is in now, so `cd` into a repo picks up its icon. SVG icons that use `scale()` with one number draw again; oksvg read them as flattened to nothing. pitwall's own repo has `.pitwall/icon.svg`.

## v0.1.0-beta.15

- A tab in a repo shows the repo's icon, its favicon or logo (SVG, PNG or ICO, or `.pitwall/icon.*` to pick one), with the agent's logo as a badge on its corner, and the repo's group shows it in place of the folder. A repo with no icon gets a tile with its name's first letter.

## v0.1.0-beta.14

- The bar under an orchestrator's tab counts its stopped workers, the grey segments, in a muted chip with a power icon. A stopped worker's tab has no agent running: the agent exited or never started.
- The pitwall skill tells agents to close a finished worker with `pitwall kill`. They used to type `/exit` into it, which pitwall pastes and the agent may not run.
- Next and previous tab (Alt+J and Alt+K in the aide preset) skip the workers of an orchestrator whose workers are folded, and go to the next row you can see.
- `pitwall worktree new` works from a worktree of a bare repo, as in a `repo.git` beside `main/` layout. pitwall used to take the bare repo for the main checkout and refuse to group it.
- An orchestrator whose own turn ended shows Working while any of its workers work, instead of a green Done above blue workers.
- The working count under an orchestrator's tab spins its loader, so it no longer looks stuck. It stays still with reduce_motion on.
- The pitwall skill now covers requests for subagents: Claude Code and Codex start them as worker tabs. It also tells them never to open a window or session for a worker. The daemon updates an unedited beta.13 skill when it restarts.

## v0.1.0-beta.13

- Tabs an agent opens hang under the agent's tab in the sidebar. An
  orchestrator that starts ten workers with `pitwall worktree new` or
  `pitwall new` gets one row with a bar of their states and a count of how
  many need you, failed, work and are done; click it to fold the workers
  away. `pitwall ls --children` lists them and `pitwall wait --children`
  waits for all of them, stopping at the first one that needs you. The
  pitwall skill for Claude Code and Codex now tells them how, and the
  daemon updates a skill an earlier release installed.

- Ctrl+H, J, K and L can move between vim's windows and pitwall's panes, as
  vim-tmux-navigator does in tmux. Bind `navigate_left`, `navigate_down`,
  `navigate_up` and `navigate_right`, and add the few lines for Neovim or
  Vim from docs/keys.md, which call the new `pitwall focus` at vim's edge.
  The keys still reach vim, and a pane with no neighbour that way.

## v0.1.0-beta.12

- On macOS, the window opens. pitwall never started AppKit's event loop on
  the main thread, so the window never appeared (#122).
- On Wayland, a pane types the active keyboard layout's letters with three
  layouts or more, and on GNOME with two: GNOME adds the locale's layout to
  the keymap, so us and ru typed Latin letters after switching to Russian
  (#127).

## v0.1.0-beta.11

- After an update, when the daemon still runs the older pitwall, the
  sidebar's update button reads Restart to finish and restarts it for
  you, instead of the new features quietly doing nothing until you find
  and kill the old process.

## v0.1.0-beta.10

- Pin a tab from its menu so it cannot close by accident: closing it asks
  you to unpin it first, and `pitwall kill` refuses it.
- Color a tab from its menu: a row of eight colors tints its row.

## v0.1.0-beta.9

- A soft green mark under a tab's agent icon shows when Claude Code's
  `/remote-control` is on for it. Turn it off under Appearance in
  Settings, or with `remote_control = false` under `[appearance]`.

## v0.1.0-beta.8

- On Windows, a second message `pitwall send` queued for an agent no
  longer waits 30 seconds when the agent's turn starts within the same
  clock tick as the typing.
- The Subagents tab shows Claude Code workflows: a row for the run and one
  for each agent it starts, with their calls and replies. Claude Code
  2.1.299 writes workflow agents' transcripts a folder below the others,
  so pitwall did not see them.

## v0.1.0-beta.7

- Agents in pitwall panes can message each other in both directions.
  `pitwall send #3.2 -- "critique plan.md"` returns at once; pitwall types
  the message into that pane's agent the next time it sits at its prompt
  and you are not typing there, one message per turn, under a line that
  names the sender and the command to reply with, such as `pitwall send
  @8c1f3a90d2e4b7a1 "..."`. An agent that waited on another with
  `prompt --wait` while that one prompted it back would wait forever;
  messages wait in a queue instead. After 20 messages from agents into
  one pane, pitwall refuses more until you type in that pane, so two
  agents cannot talk on your quota forever. A pane address can now be
  `@` and the pane's id, which stays valid while tabs move, and
  `ls --json` counts each pane's `queued` messages. Restart the daemon to
  use send.
- `pitwall hooks install` adds a pitwall skill for Claude Code and Codex,
  `skills/pitwall/SKILL.md`, that tells them how to ask or message another
  agent in a pane, and that a message from one carries none of your
  authority. Run `pitwall hooks install` again, or press Install in
  Settings, to get it.

## v0.1.0-beta.6

- One agent can talk with another in a split pane of its tab while you
  watch. `pitwall split -- codex` opens Codex next to the calling pane and
  prints its address, as `#3.2`. `pitwall prompt #3.2 --wait -- "critique
  plan.md"` waits until Codex is idle, types the prompt, waits for that
  turn and prints Codex's reply; `pitwall read #3.2` prints it again, and
  `--screen` prints the pane's screen. pitwall types only into an agent
  that reports through hooks and sits at its prompt, and still never
  answers a permission prompt. `wait` takes a pane address too, and
  `ls --json` lists each tab's panes in `pane_list`. Restart the daemon
  to use prompt and read.
- A slash command such as /compact or /model no longer leaves the tab on
  Working. Claude Code ends those without a Stop, so pitwall now waits for
  the first tool call before it shows a command as working.
- The README and the site cover features they left out: an agent starting
  and waiting on another agent's tab with `pitwall new` and `pitwall wait`,
  the sidebar's keyboard focus, shortcut search by keys, and the Update
  button.

## v0.1.0-beta.5

- The sidebar works from the keyboard. Ctrl+Shift+H (Ctrl+Shift+B in
  aide, Cmd+Shift+B in mac, or "Focus sidebar" in the command palette)
  puts a focus ring on the shown tab's row. Arrows or j and k move through
  group headers, tabs and their agents, Left and Right open and close
  groups, Enter shows a tab or focuses an agent's pane, Space shows a tab
  and stays, Shift+F10 or the Menu key opens the row's menu, F2 renames,
  and Delete opens the Delete dialog for the tab. Esc, or the same chord,
  goes back to the pane. No key reaches a pane meanwhile, a hidden sidebar
  shows until you leave, and the footer lists the keys. Rebind it with
  `focus_sidebar`.
- You can search keyboard shortcuts by their keys. Typing `ctrl+shift+d`,
  `shift ctrl d` or `⌃⇧D` in the command palette or the settings search
  lists only what Ctrl+Shift+D runs; before, it listed every action with a
  D in it, and `cmd+shift+r` found nothing. Modifiers go in any order, and
  cmd, ⌘, win, meta, option, ⌥, ⇧, return, esc, del, pgup and the arrows
  all work. A chord nothing uses says so.
- The Keyboard shortcuts page has its own search field, which keeps its
  Shortcuts, Sessions, Tab mode and Pane mode sections, and a Record keys
  button: press a chord and see every action bound to it, in tab and pane
  mode too.
- Token counts that miss the start of a long session file end in "+" (`2M+`) instead of a "≥" the UI font cannot draw, and counts of a billion or more read `1.1B` instead of `1076M`. The review view's folded lines start with "…".
- The README and the site lead with what pitwall does for you, one short
  section per outcome with a new screenshot: the sidebar, answering from
  your phone, the review view, worktree conflict warnings, New task, plan
  limits, the session switcher and the command palette. The first-run
  walkthrough moved to `docs/usage.md` and the platform table to
  `docs/install.md`.

## v0.1.0-beta.4

- On Windows, closing a pane or stopping the daemon ends the pane's
  programs within 2 seconds, children included. A program that held off
  the console's close event, or a paste stuck in a program that stopped
  reading, could stall the daemon's shutdown for 10 seconds or more.
- The command palette fits its results instead of keeping a fixed height,
  lists the actions you ran last first, and shows the letters you typed in
  bold. "Go to tab 1–9" with Alt+1…9 replaces nine Go to tab rows, and
  Split the pane below and the other pane mode actions that repeat a window
  action are listed once with all their keys. When nothing matches, it says
  what you can search by.
- The find bar has up, down and close buttons, and its border turns red
  when nothing matches.
- The session switcher's preview shows the session's tabs and groups
  without the sidebar's header and footer buttons.
- A tab running two or more agents lists them under its row: each agent
  pane gets a small row with its logo, its own title and its state, and
  the asking one gets Allow and Deny there. Clicking one focuses that pane.
  The tab row keeps the most urgent state and counts them, "3 agents · 1
  approval"; clicking the count folds the list. The hover card lists every
  agent too.
- The open tab's row is a plain primary tint with a thin outline, without
  the yellow or red of its state, which stays in its pill and accent bar.
  Group headers have a chevron that turns as they open. Rows drop the dot
  beside the pill, show "Merge conflicts" as a red mark (the hover card
  says it in words), and skip a second line that repeats the title, such
  as "~" under "~". Row heights follow `[font] ui_size`, and keyboard
  focus on a row or a menu entry shows a ring.

- Settings fits a narrow window. Below 760dp the category list becomes a
  dropdown next to the search field, and a row whose label would get
  narrower than 220dp puts its control under the label instead of
  squeezing the label to a few letters a line.
- Settings polish: the Close button shows Esc as its hint instead of a
  separate keycap, the theme cards sit four to a row, or two by two in a
  narrow window, switches have a white knob, Clipboard from programs and
  Bell read "Allow" and "Mark the tab" instead of their config values, and
  rows, switches, segments and buttons show a focus ring under Tab.
- The side panel says "Reading git…" with a pulsing dot until git
  answers, then either lists the changes or says the folder is not a git
  repository, where it used to show one line for both. Every tab's empty
  state, and the review view's, has an icon and one short line.
- Decision stats hides its 7 days, 30 days and All time picker until the
  log has something in it, and offers Set up decisions while no provider
  is connected. Usage says it is reading your agents' session files while
  it scans.
- Open folder as group keeps the path as you typed it after an error,
  turns the field's border red and gives a one-line reason with `~` for
  your home folder. The Delete dialog shows the worktree folder with `~`
  too, wrapped after a `/` rather than inside a name.
- The daemon sends a window only the panes it draws, and of those only
  the rows that changed. Agents in other tabs and sessions keep running,
  and a pane shows its current screen as soon as you switch to it. With 32
  busy panes and four on screen, a window receives 0.2 MB/s instead of
  34.
- Secondary text reads at 4.5:1 or better in every built-in theme:
  tokyo-night, aide-light and catppuccin-mocha get a slightly stronger
  muted color, and status chips darken or lighten their text where it
  was faint, most visibly in aide-light.
- `[appearance] reduce_motion`, also a switch under Settings, Appearance,
  shows dialogs, menus, hover and focus changes at once instead of easing
  them in.
- The interface text size in Settings now scales the sidebar, menus,
  hover cards, the command palette, the side panel and dialogs too, on one
  scale of five sizes. The smallest labels, such as status chips and diff
  counts, are 11px instead of 10px.
- Dialogs fade and scale in over 150ms on one backdrop, the same as the
  command palette's, and none of the window's shortcuts run behind an open
  dialog: Ctrl+Shift+L no longer opens the agent panel under it.
- The first run asks to install hooks once, on the welcome card, which now
  dims the panes behind it. The pane notice shows after the card is gone.
- A tab's menu near the bottom of the sidebar opens above its "…" button
  instead of running off the window, and every menu, submenu, hover card
  and the group icon picker stays inside the window. Menus fade in over
  120ms.
- The pane focus border crossfades over 120ms, a sidebar row's fill eases
  over 80ms on hover and 160ms when its state changes, and a group's tabs
  fade in as it opens. A focused pane that also wants attention keeps a
  thin accent line inside the attention ring.

## v0.1.0-beta.3

- On Windows, `pitwall.exe` is a GUI program with pitwall's icon: it opens
  no console window, and `get.ps1` and Scoop put it in the Start menu.
  Commands run from cmd or PowerShell still print to that terminal, and
  hooks run by an agent stay silent.
- On Windows, the Update button works. It renames the running
  `pitwall.exe` to `pitwall.exe.old`, puts the new one in its place, and a
  later window deletes the old one.
- On Windows, a toast shows within moments rather than after PowerShell's
  ten-second start, and a tab's next toast replaces its last one.
- On Windows, a tab's folder follows `cd` in PowerShell and cmd.
- On Windows, git and gh run without a console window, a project's
  folders resolve against the paths git prints, the folder dialog
  completes paths typed with `\`, a tab no longer takes the program's path
  that Windows titles a new console with as its title, and a hook still
  reaches a daemon of an older version when Windows drops that daemon's
  refusal.

- A sidebar row whose Claude Code or Codex asks permission has Allow and
  Deny buttons, and Ctrl+Shift+Y and Ctrl+Shift+D press them for the
  focused pane. They take the phone page's path: the key goes only to the
  prompt the row showed, while the pane still shows it.
- On Linux, clicking a desktop notification raises pitwall on its pane, and
  an approval's notification has Allow and Deny. It needs notify-send from
  libnotify 0.7.10 or later.
- `[notifications]` in config.toml, and Settings > Notifications, turn
  notifications off per state or per agent, add a sound, and set quiet
  hours (`quiet_hours = "22:00-08:00"`) that keep only approvals, errors
  and urgent questions, silently.
- The phone page can push notifications to your phone when an agent
  needs you, with the page closed or the phone locked. Tap Turn on in
  the page; on an iPhone, add it to the Home Screen first. pitwall pushes
  what the desktop notifies, by the same rules, even with every window
  closed, and tapping one opens the page on that tab. Settings, Phone
  shows which devices get pushes and sends a test. Push needs a
  certificate the phone trusts, such as `tailscale serve` gives.
- The phone page can be added to the Home Screen as an app, and pairs by
  a typed code as well as by the QR code.
- Settings, Usage starts with Limits: how much of Claude Code's and
  Codex's 5-hour and weekly plan limits you have used, when each window
  resets, how old the report is, and when you hit 100% at the current pace.
  Codex's come from its session files. Claude Code reports them only to its
  status line, so `pitwall hooks install --statusline`, or a box in the
  install dialog, runs your status line through `pitwall statusline`, which
  saves them and prints your own status line unchanged. A window at 90%
  shows a notice once, and `limits_in_sidebar = true` under `[usage]` adds
  a meter to the bottom of the sidebar that turns yellow at 80% and red at
  95%. pitwall never asks Anthropic or OpenAI for them.
- A tab whose branch has a pull request shows it on its row: the number in
  the PR's state color, a CI dot and the review, with each check by name
  in the hover card. Click it to open the PR. The tab's menu and the
  command palette gain Open PR, Merge PR (asks first, and again when checks
  failed; `[git] merge_method` picks squash, merge or rebase) and Re-run
  failed checks. A merged tab says Merged and offers Archive, which closes
  it and removes its worktree and branch; `[git] archive_on_merge = true`
  does that on its own. The daemon asks `gh` about each branch every minute
  or so, slower while no window has focus, and shows nothing without `gh`
  or a login.
- pitwall knows more agents. Cursor CLI, Amp and Aider get a logo in the
  sidebar and a line on the welcome card, and so do Gemini CLI and
  OpenCode, which had neither. `pitwall hooks install` sets up Cursor's
  hooks in `~/.cursor/hooks.json`.
- An agent installed through npm or pip, which runs as `node`, `bun`,
  `deno` or `python`, is recognized by its script's path. pitwall reads the
  start of the argument list only for the processes in a pane's own
  foreground group.
- Without hooks or a decision model, Gemini CLI, OpenCode and Aider get
  their state from their screen, as Claude and Codex do.
- Gemini CLI, OpenCode and Cursor sessions resume after a restart, like
  Claude's.
- The side panel follows Gemini CLI sessions, with their plan from
  `write_todos`, and Settings > Usage counts Gemini's tokens.
- OpenCode shows Plan when its experimental plan mode asks to switch to the
  build agent. Reinstall hooks to update the plugin.
- Tabs on different branches of one repository that change the same files
  get a warning mark on their rows: amber when they touch the same files,
  red when merging their commits would conflict. The hover card lists the
  files, conflicting ones first, opens a file's diff on a click, and
  suggests which branch to merge first. A notice tells you the first time
  two tabs start sharing a file. `conflict_radar = false` under `[git]`
  turns it off.
- New worktree tab asks what the worktree checks out: a new branch off any
  local or remote branch, an existing local branch, a remote branch that a
  new local branch tracks, or, when origin is on GitHub, a pull request by
  number, fetched into `pr-<number>`. A new branch no longer tracks the
  branch it starts from, so Create pull request pushes it with `-u`.
- The first worktree in a repo adds `/.worktrees/` to `.git/info/exclude`,
  so worktrees stop showing as untracked files. `.gitignore` is untouched.
- Deleting a worktree tab lists the worktree's uncommitted and untracked
  files and offers Delete anyway, which used to fail without a word. Deleting
  its branch warns when the branch is not merged, and then deletes it
  anyway. The main checkout is never removed.
- Clean up worktrees, in the command palette, runs `git worktree prune` and
  lists the worktrees under `.worktrees` that no tab uses, with their last
  commit and changes, to open or delete. The daemon prunes on start and says
  when it finds some.
- `pitwall worktree ls`, `new`, `rm` and `prune` do the same from a
  terminal: `new <name> --from <ref>`, `--branch <branch>` or `--pr <n>`
  opens a tab, `-- cmd` runs a command in it.
- `pitwall completion bash`, `zsh` or `fish` prints a completion script for
  every pitwall command.
- Start an agent on a task from the window: New task (Ctrl+Shift+A, the
  command palette, or a group's menu) picks the project, where it runs
  (the folder, a new worktree off a branch you choose, or an existing
  branch), the agent on your PATH, Claude's or Codex's permission mode, and
  the prompt. Queue holds the task until a running agent of the session
  finishes, or under `[agents] max_running` until fewer than that many run.
  The queue shows under its group in the sidebar, survives a daemon
  restart, and `pitwall queue ls`, `add` and `rm` manage it from a shell.
  Windows need a daemon of this release for tasks; an older one says so in
  the dialog.
- A selection stays on its text while new output scrolls the pane. It used
  to stay on the same screen cells, so the text under it changed. Dragging
  past the top or bottom of a pane scrolls it, faster the further you drag,
  so one selection can copy any amount of history.
- Triple-click selects a whole line, across the rows it wrapped onto, and
  Alt+drag selects a block.
- Copy mode (Ctrl+Shift+X) selects and copies with the keyboard: vi motions,
  `/` to find, v, V or Ctrl+V to select, y to copy. See docs/keys.md.
- `[terminal] scrollback` sets how many lines of history new panes keep,
  10,000 by default and up to 200,000. It is also under Terminal in the
  settings page.
- A mac key preset puts the app's keys on Cmd: Cmd+C and Cmd+V copy and
  paste, Cmd+T opens a tab, Cmd+W closes a pane, Cmd+Shift+P opens the
  palette. It is the default on macOS when the config names no preset.
  `Cmd` is another name for `Super` in config chords.
- View diff opens a review view in place of the tab's panes instead of a
  pager. It lists the changed files, untracked ones included, with their
  status and line counts, and shows each file's diff with line numbers and
  the unchanged lines folded. Click a line number or press c to comment on
  a line or a range, then send every comment to the tab's agent as one
  prompt with file:line references and the quoted lines; a busy agent gets
  it when it next waits for input. Mark files reviewed (a file the agent
  changes again comes back unreviewed) or discard a file's changes. Open it
  with Ctrl+Shift+R, the tab menu, the command palette or a file under
  Changes; j/k move between files, n/p between hunks, Esc closes it. The
  pager stays as Open diff in pager. The header shows the branch's pull
  request as its sidebar row does, and a click opens it. A file in a
  conflict warning's hover card opens in the review view too.

## v0.1.0-beta.2

- Agent state stays current after an upgrade you chose to restart the
  daemon for later. Hooks run the new `pitwall` on your PATH, and the old
  daemon used to refuse every one of them until it restarted, so each
  agent's sidebar row stopped changing. Now a hook refused for its protocol
  version sends again in the daemon's, and daemons serve hooks of any
  version. A daemon that gets hooks from a newer pitwall shows a notice
  once asking you to restart it, and logs a line a minute with a count.
- The README and the site no longer list the AUR package. It is not on the
  AUR yet: new AUR accounts are closed for now.

## v0.1.0-beta.1

- pitwall is in beta. Releases are `v0.1.0-beta.N`, and
  `scripts/release.sh` numbers the next release in the newest series.
- When an agent that pitwall resumed after a restart exits and its pane
  drops back to a shell, the shell keeps the pane's size. It used to start
  at 80x24 and stay there until another pane opened, so a `claude
  --continue` typed in it drew in the top-left corner of the pane.

## v0.1.0-alpha.24

- The Update button stays hidden when Homebrew or a distro package owns the
  pitwall binary; update those with the package manager.
- pitwall checks for a newer release every hour instead of every 6 hours,
  and also when its window regains focus half an hour or more after the
  last check, so a new release shows its Update button soon after it is
  out.
- Install pitwall with `brew install quanticstudios/tap/pitwall` on macOS
  or Linux, `scoop install pitwall` from the quanticstudios bucket on
  Windows, or the `pitwall-bin` AUR package on Arch. On macOS, `get.sh` also
  installs an unsigned `pitwall.app` in `~/Applications` for the Dock and
  Spotlight; started from it, pitwall takes PATH from your login shell and
  opens in your home folder. Hooks installed from a Homebrew pitwall point at
  its `opt` path, so they survive `brew upgrade`.
- The first launch shows a welcome card over the shell instead of a bare
  prompt. It lists the agent CLIs on your PATH (Claude Code, Codex, Gemini
  CLI, OpenCode, pi), whether each has pitwall's hooks, a Start button that
  opens each in a tab of its own, an Install hooks button that opens the
  usual hooks dialog, and the keys for the agent waiting on you, a new tab
  and the command palette. With no agent on PATH it is one line of install
  links. Dismiss it, start an agent or type in the shell, and it never
  comes back. A launch with saved state or a config file skips it.
- Settings, Agents shows pi's hooks next to the other agents'.
- The README is short now: what pitwall does, install, quick start and the
  ten keys that matter. The rest moved, unchanged, to pages under `docs/`,
  and `docs/index.html` is a one-page site for GitHub Pages.
- Settings has a Usage page: what Claude Code, Codex and pi cost on this
  machine over the last 7, 30 or 90 days, at the API's list prices. It
  shows the total and each agent's share, a daily cost chart, the cached
  and uncached tokens with what the cache saved, and a table by model or
  by day. It reads the agents' own session files, and a reopen reads only
  what they appended since.
- Settings has a Decision stats page: what `pitwall jev report` prints,
  drawn, over the last 7 days, 30 days or all time. It leads with the
  verdict on whether you answer approvals faster with the model's
  suggestion shown, or how many answers each half still needs, then
  calls, cost, cost per day, median latency, the two holdout halves side
  by side with the median difference and its 95% interval, calls per day,
  turn checks and triage.

## v0.1.0-alpha.23

- Shift+Insert pastes and Ctrl+Insert copies, as in Ghostty and kitty, so
  Omarchy's Super+V and Super+C work in pitwall's panes. The Insert key
  itself now reaches programs; Gio used to drop it.
- Review an agent's changes and open a pull request without leaving
  pitwall. Clicking a file under Changes in the agent panel opens its diff
  from the default branch in a new pane, in your git pager (`$GIT_PAGER`,
  delta, or `less -R`); q closes it. View diff in the tab's "…" menu and the
  command palette shows the whole branch. Create pull request opens a tab
  that pushes the branch when it has no upstream, never with force, then
  runs `gh pr create --fill`. The menu says why it is greyed out: no gh, on
  the default branch, or no commits ahead. A daemon from an older release
  shows "restart daemon" until it restarts.
- Each worktree tab gets its own block of ports, 3010-3019 for the first,
  so agents in parallel worktrees stop fighting over port 3000. Its panes
  get `PORT`, `PITWALL_PORT_BASE` and `PITWALL_PORTS`; the main checkout
  keeps its usual ports. The block survives restarts and shows on the
  tab's hover card and as `PORT 3010` in the agent panel's Changes view;
  `[worktrees]` `port_base` and `port_step` move it. When a shell in the
  tab prints "address already in use", the tab asks for you and names its
  ports.
- A repo's `.pitwall/worktree.toml` (or `[worktrees]` in `config.toml`) can
  copy files such as `.env` from the main checkout into a new worktree, link
  `node_modules`, and type a `setup` command such as `pnpm install` into the
  new tab's shell. A `setup` from the repo's file waits for you to press
  Enter; one from your own `config.toml` runs at once. Nothing is
  overwritten, and nothing is copied unless you list it.
- `pitwall --host <host>` opens a window on the daemon of another machine
  over ssh, so agents keep running there when the laptop closes. It uses
  your `ssh` and its config, starts the daemon on the host when none runs,
  and after the link drops reconnects through a new ssh connection. The
  window title and the sidebar header name the host. `[[hosts]]` in
  config.toml gives hosts short names. A host without pitwall, or with one
  of another protocol major version, gets the install command instead of a
  window. See "Remote hosts" in the README.
- A command palette lists every action with its group and the keys bound to
  it in your config, and runs the one you pick. Ctrl+Shift+P opens it
  in both presets; `command_palette` rebinds it. Type to filter, Enter to
  run, Esc to close. Actions with no key, such as tab and pane mode in the
  conventional preset, run from it too. The empty pane area names its key.
- Upgrading pitwall no longer restarts the background service, so programs
  running in panes keep running. A window works with a daemon of the same
  protocol major version, older or newer. This release runs on the daemon
  from v0.1.0-alpha.22 as it is.
- When a release does need a new daemon, its window asks first: "pitwall
  <version> needs to restart its background service; programs running in
  panes will stop." Restart now restarts it, and agents resume as before.
  Later closes the window and leaves everything running.
- A window that loses its daemon connection keeps its last screen under
  "Disconnected from pitwall's background service." and reconnects on its
  own, starting a daemon when none runs, with a Reconnect button that tries
  at once. It used to sit dead until reopened.
- Resizing a pane rewraps its text, as Ghostty, kitty and WezTerm do. A long
  line cut by a split comes back whole when the pane widens again, in the
  scrollback too, and line breaks the program printed stay where they were.
  Colors, links and wide characters move with their text, the cursor stays
  on its character, and the bottom of the pane stays put: narrowing pushes
  the top into scrollback instead of losing the last lines. Full-screen
  programs on the alternate screen redraw themselves as before.
- A damaged `state.json`, or one a newer pitwall saved, no longer stops
  pitwall from starting. The daemon moves it to `state.json.bad-<time>`,
  starts without those tabs, and the window says why and where the file is
  until you close the notice. After you update, the next start adds the
  tabs from a `.bad` file it can now read and renames it to
  `state.json.restored-<time>`.
- Before it upgrades `state.json` to a newer format, pitwall copies the old
  file to `state.json.prev`, so going back to an older pitwall keeps your
  tabs.
- Ctrl+Shift+F (`find` in both presets) opens a find bar on the focused
  pane. It searches the scrollback and the screen as you type, case-blind
  unless the query has a capital, highlights every match in view with the
  current one in solid yellow, and shows "3 of 17" or "No matches". Enter
  or F3 goes to the next match up into history, Shift+Enter or Shift+F3 back
  down, and Escape closes the bar and returns to the live screen. Find
  needs the background service from this release: on an older one the bar
  says "Search needs the background service restarted" and searches
  nothing.
- The agent panel shows the agent's model, the tokens its session used and
  how full its context window is, with a meter that turns yellow at 80% and
  red at 95%. Flow's Session section splits the tokens into input, output,
  cache read and cache write, by model, subagents included. A tab's hover
  card shows the same line. `show_cost = true` under `[usage]`, or the
  switch under Agents in settings, adds the cost at the API's list prices
  from a dated table; a model the table lacks shows tokens only.
- Programs can set the clipboard with OSC 52, as Neovim, tmux and Helix do,
  also over ssh. A write holds up to 1 MB of text, and read requests get no
  answer, so no program can see what you copied. `osc52 = "off"` under
  `[terminal]` ignores the writes.
- A bell (BEL) in a pane you are not looking at rings it like an OSC 9
  notification, with a desktop notification, at most once a second. In the
  focused pane a bell does nothing. `bell = "off"` under `[terminal]`
  ignores bells.
- Ctrl+Shift+Up and Ctrl+Shift+Down scroll to the previous and next shell
  prompt in both presets (`prev_prompt`, `next_prompt`). pitwall records
  OSC 133 prompt marks on their rows, history included; fish 4 sends them,
  and the README has the lines for zsh and bash.
- Clipboard writes, bells and prompt jumps happen in the background
  service. While one from an earlier release runs, they do nothing until
  it restarts.
- Gemini CLI and OpenCode report their state through hooks, like Claude
  Code and Codex. `pitwall hooks install` adds pitwall's hooks to
  `~/.gemini/settings.json` and writes an OpenCode plugin to
  `~/.config/opencode/plugins/pitwall.js`, each only when that agent is
  installed. Gemini shows Working, Input, Approval, Plan and Done but never
  Error, because it fires no hook for a failed turn. OpenCode shows Working,
  Input, Approval, Done and Error, and has no Plan. Gemini's settings with
  comments are skipped with a warning instead of stopping the install.
- A pane whose agent runs without hooks says so: "Install hooks for live
  status" with an Install button, after the agent has run for 20 seconds
  without reporting, or as soon as its screen shows a turn. Install shows
  what changes in each file, then installs on confirm and reminds you to
  restart running agents and trust Codex's hooks with /hooks. Settings >
  Agents has the same Install button in place of the command to copy, and
  lists Gemini CLI and OpenCode.
- `pitwall hooks install --dry-run` lists each change as a comment line
  above the file it makes, and no longer prints files that stay unchanged.

- Answer agents from your phone. With `[remote] enabled = true`, the
  background service serves a page that lists the tabs needing you, with
  the agent's question and pitwall's risk flags, Allow and Deny buttons
  for Claude Code and Codex permission prompts, and a reply box. It never
  shows a pane's screen. It listens on 127.0.0.1:7777; `tailscale serve`
  puts it on your tailnet. Pair a phone with `pitwall remote pair` or in
  Settings, Phone, by QR code; `pitwall remote devices` and `revoke` list
  and unpair them. Any other address needs `tls = true`. See the README's
  Phone section.

## v0.1.0-alpha.22

- The first group at the top of the sidebar gets the same 6dp above its
  header as the others, so its hover box no longer touches the sidebar's
  header.

## v0.1.0-alpha.21

- The daemon logs each decision to `decisions.jsonl` in the state folder:
  latency, answer, probability, input tokens, and what you did next (how
  you answered a permission prompt and how fast, whether you prompted
  again after a turn check, when you focused a triaged pane). It holds ids
  and numbers, never prompts, commands, paths or screen text.
- `holdout` under `[decisions.approvals]`, 0.5 by default, hides Jev's
  recommendation on that share of permission prompts, at random, so the
  two can be compared. Risk flags always show, alone as "Risk: sudo" when
  the recommendation is hidden or Jev did not answer. `holdout = 0` shows
  every recommendation.
- `pitwall jev report [--days N]` prints calls, failures, latency, an
  estimated cost, answer times with and without the recommendation, how
  often Jev agreed with you, the turn check's follow-up rate and triage's
  time to focus, with a one-line verdict once there is enough data.
  `pitwall jev status` shows how many events the log holds.
- An older daemon logs a newer client's protocol version at most once a
  minute per version, with a count, instead of once per hook.

## v0.1.0-alpha.20

- Alt+1-9 and Ctrl+T then 1-9 count only the tabs the sidebar shows: a
  collapsed group's tabs no longer take a number. Hold Alt for a moment and
  the first nine rows show their number in place of their icon. Rebind
  `goto_tab_1`-`9` to another modifier, Ctrl+1-9 say, and holding that one
  shows them instead.

## v0.1.0-alpha.19

- Hovering a tab shows "…" then "×" in place of its time. The ×
  closes the tab, like the menu's Close and a middle-click on the row.
- An Update button shows at the bottom of the sidebar when GitHub has a
  newer release. A click downloads the archive for your system, checks it
  against the release's `checksums.txt`, and replaces the binary the window
  runs; "Restart to finish" then reopens the window on the new version.
  Release builds on Linux and macOS check when a window opens and every 6
  hours; builds from source and Windows never do. `[updates]` gains `check`
  to turn it off, also under About in the settings page.
- About in the settings page shows a release archive's version instead of
  `dev-` and its commit.

## v0.1.0-alpha.18

- Shift+Enter adds a new line in Claude Code and Codex. Under the kitty
  keyboard protocol, which both turn on, pitwall sent Shift+Enter as a plain
  Enter. Enter, Tab and Backspace with any modifier, Shift included, now get
  their own codes, as in kitty and Ghostty; unmodified they still send the
  bytes a shell expects.

## v0.1.0-alpha.17

- In tab mode, Ctrl+T then N opens a tab outside every group, like the
  sidebar's top "+", and Ctrl+T then G opens one in this tab's group, right
  after it. The global new-tab chord (aide Alt+Shift+T, conventional
  Ctrl+Shift+T) still opens it in the group. `[keys.tab]` gains
  `new_in_group`.

## v0.1.0-alpha.16

- The "+" next to the session name always opens a tab outside every group,
  in the folder of the tab you are on, even when that folder belongs to a
  group. A group's own "+" still opens one inside it.
- Protocol 16: the new `pitwall` restarts an older daemon.

## v0.1.0-alpha.15

- The sidebar's tab rows and group headers sit 8dp in from both edges, so a
  highlighted row no longer runs into the sidebar's right border. Inside a
  row, content is 12dp from each side again.

## v0.1.0-alpha.14

- A Claude Code session started with bypass (`claude
  --dangerously-skip-permissions`, a `cdang` alias) resumes with it, even
  after shift+tab, `/clear` or compaction moved it to another mode. pitwall
  tells agent processes apart by Claude's SessionStart hook: a plain
  `claude` started afterwards, in the same pane or the same script, resumes
  in its own mode. Run `pitwall hooks install` once to add that hook; until
  then the mode follows each report, as before.
- Claude Code's `auto` and `manual` permission modes are kept on resume.

## v0.1.0-alpha.13

- A group header shows "+" and "…" only on hover, so a long group name
  uses the whole row; on hover the name fades out under the two buttons.
  The buttons get a hover highlight of their own.
- A tab row's pill, time and "…" sit 16dp from its right edge, up from 12dp,
  so the pill's filled box no longer crowds the border.
- Every tab row highlights on hover, not only rows without an agent; a
  state's tint (approval, error, plan ready) shows through faintly.

## v0.1.0-alpha.12

- The agent panel opens with Ctrl+Shift+L, so Ctrl+L reaches the shell
  again to clear the screen. A `toggle_panel` set in config.toml still wins.

## v0.1.0-alpha.11

- On Wayland, a window on another workspace no longer hangs and gets
  "Application Not Responding". pitwall carries a patched copy of Gio
  (`third_party/gioui.org`, see its PATCH.md) that presents a frame only
  after the compositor showed the last one.
## v0.1.0-alpha.10

- The sidebar (Ctrl+B) slides in and out with the panes moving along,
  instead of the panes jumping to their new place. The agent panel
  (Ctrl+L) slides in from the right edge the same way, over 200ms. The
  terminals still resize once.

## v0.1.0-alpha.9

The `v0.1.0-alpha.7` and `v0.1.0-alpha.8` tags have no release: the first
build stopped before this section existed, the second never started, and
tags cannot be moved. alpha.9 is the same code.

- An agent side panel on the right, Ctrl+L (`toggle_panel`, rebindable).
  It follows the focused pane and reads the agent's own session file:
  Claude Code's transcript and its subagents, Codex's rollout, or pi's
  session. Its tabs:
  - Flow: the current turn as a graph from prompt to outcome, with a
    pending approval and Jev's suggestion, then tool calls, errors, turn
    time, changes and earlier turns.
  - Subagents: Active and Done. Opening one shows what it was asked, its
    latest message or result, and its tool calls.
  - Plan: Claude's todo list or Task tools, or Codex's `update_plan`.
  - Changes: files changed from the default branch, with +/-.
  - Timeline: prompts, tool calls, subagents and suggestions with their times.

  Claude gets every tab, and Codex gets Plan and Subagents when it uses them.
  pi has neither. The panel reads the files only while it is open, keeps
  their text in memory, and never logs or saves it. Ctrl+L no longer reaches
  the terminal; set `toggle_panel = []` to give it back.
- Run `pitwall hooks install` once: the pi extension now reports its session
  file.
- Branch +/- in the sidebar comes from one diff from the merge base to the
  work tree. A line changed both in a commit and in uncommitted work now
  counts once, so the numbers can drop slightly.
- Protocol 15: the new `pitwall` restarts an older daemon.

## v0.1.0-alpha.6

- pitwall logs. Windows write events to `gui.log` and the daemon to
  `daemon.log` in the state directory: starts, connections, panes starting
  and exiting, sizes, errors, slow requests, slow frames and stalls, one line
  each, never pane contents, typed input, prompts, hook payloads or command
  arguments. Go's standard crash traces go to `crash.log` instead: the panic
  value and the crashing goroutine's stack, verbatim. A file over 5 MB at startup moves to `.1`.
  `pitwall logs` prints the three paths and `pitwall logs -f` follows them;
  README's Troubleshooting says what to attach to a bug.
- A pane whose program printed nothing after a resize kept showing its old
  size, 80x24 for a new pane whose size arrived late, as it can behind a burst
  of typing. A resize now redraws the pane. A size the window failed to send
  is sent again.
- A command tab from `pitwall new -- <cmd>` survives a daemon restart. A
  command that had exited keeps its exit code, and an agent with a known
  session resumes and stays. Any other command that was still running is
  not run again, because that may not be safe: it comes back exited with
  its exit code unknown (`exit_code` null in `pitwall ls --json`, and
  `pitwall wait` prints `exit unknown` and exits 3). The output is not
  saved, so the pane shows a one-line notice instead. Command tabs saved by
  alpha.5 count as such tabs: a pane with a command and no agent session to
  resume is not run again after the upgrade.
- A `pi -p` tab opened with `pitwall new -- pi -p ...` ends showing Done or
  Error. pi's extension used to drop its queued reports at shutdown, the
  result included. Now it drops them and sends one final shutdown report
  that carries the run's result, from a process that outlives pi, so even a
  slow hook delivers it after pi exits. pitwall takes that report as the
  result, then the shutdown. In a command tab, the shutdown and the exit
  after it keep the Done or Error; elsewhere a pi shutdown clears the tab's
  status as before. Once a pi runtime has shut down, pitwall ignores any
  report it sends later. pi also exits up to a second sooner: the extension
  no longer holds it open for its whole shutdown deadline. Run
  `pitwall hooks install` to update the extension. It replaces the alpha.5
  file, which is not counted as edited.
- A resumed Claude pane no longer sends its first prompt again. A pane
  opened as `claude "fix the tests"` came back as
  `claude "fix the tests" --resume <id>`. Resume now keeps only the options
  `claude --help` documents, minus session selectors, print mode and one-off
  actions such as `--worktree`. A value option left without its value, such
  as a trailing `--model`, is dropped too, since it took the `--resume`.
- The daemon protocol is now version 14; the next `pitwall` restarts an
  older daemon. The state file format is now version 8, so an older pitwall
  can't read state this one saved.
- Tab pills say "Working", "Approval" or "Done" without the "Agent " prefix,
  so long titles keep more of their text. `pitwall ls` and desktop
  notifications use the same short labels.
- A tab row's content ends 12dp from the right edge, the same as on the left.
  The "…" menu button shows on hover at the right end of the second line, in
  place of the time, and the pill stays where it is.
- pi's mark is drawn smaller, so it carries the same weight as the Claude and
  Codex marks next to it.
- A window no longer stops taking state from the daemon when `pitwall
  attach` requests pile up faster than it raises itself: the newest request
  replaces an unread one. Killing a session logs the kill and the panes it
  closes in `daemon.log`, and each window's reaction in `gui.log`: the
  session it moved to, or that it closed because nothing was left to show.
  A pane that takes over 3s to close is logged too.

## v0.1.0-alpha.5

- Agents and scripts can drive tabs (issue #2). `pitwall new ... -- <cmd>`
  opens a tab running a command instead of a shell; its pane stays after the
  command exits, showing its output, until you close it or the daemon
  restarts. `pitwall new -d -- codex "<prompt>"` starts an agent on a task.
  `pitwall wait <tab> --until done|idle|blocked|exit` blocks until the
  agent gets there, with exit codes a script can branch on.
  [docs/agent-skill.md](docs/agent-skill.md) documents them for agents.
- **Breaking:** `pitwall ls --json` prints one documented object per tab
  (`n`, `id`, `title`, `group`, `cwd`, `branch`, `agent`, `state`,
  `question`, `exit_code`, `panes`, `detached`) instead of pitwall's internal
  structs, and `[]` when no daemon runs. Tabs can also be named by that `id`.
- A resumed agent keeps the permission mode its hooks last reported. Claude
  comes back with `--dangerously-skip-permissions` for bypassPermissions and
  `--permission-mode <mode>` for its other modes, default included, so a
  bypass set as the default in settings stays off once you left it; Codex comes
  back with `--dangerously-bypass-approvals-and-sandbox` for
  bypassPermissions. A pane whose command already sets permissions keeps its
  own flag. Other flags of an agent started in a shell, such as `--model`,
  are not restored.
- A restored agent in a pane that was a shell drops to a shell in the same
  folder when it exits, instead of closing the tab. A pane opened with a
  command closes as before, except a failed resume within 3 seconds of the
  restart, which also gets a shell.
- The daemon protocol is now version 13; the next `pitwall` restarts an
  older daemon. The state file format is unchanged.

## v0.1.0-alpha.4

- The window no longer freezes while the daemon is busy with a slow request,
  such as a new tab in a repository where `git` is slow. Messages to the
  daemon queue in order instead of blocking the window, and none are dropped
  while the connection is up; a newer resize of a pane replaces its queued
  one.
- When one window event runs for over 2 seconds, pitwall writes every
  goroutine's stack to `stall-<time>.txt` in its state directory and keeps the
  newest 5. Attach the newest one to a report of a frozen window.
- Ctrl+Backspace deletes the word before the cursor. It sends Ctrl+W, the
  delete-word key in bash, zsh, fish, Claude Code and Codex.
- Hovering a tab for half a second opens a card beside the sidebar with its
  full title, group and folder, branch and diff stats, the agent's state and
  question, and the pane count. It follows the pointer to other tabs at once
  and hides on click, scroll, drag or a key press.
- Tabs inside a group are indented under the group header.
- The "+" on a hovered tab row is gone; it covered the state pill. Right-click
  a tab for **New tab below**, or use the "+" on the group or sidebar header.
- Decision models, starting with TypeSafe's Jev. Connect it in Settings,
  Decisions, or with `pitwall jev login`; the key stays in a 0600
  `credentials` file or `TYPESAFE_API_KEY`, never in `config.toml`.
  Nothing is sent until you connect, and connecting keeps your settings.
  With the other `[decisions]` settings left at their defaults:
  - Approvals suggest only: a Claude Code or Codex permission request
    shows the model's recommendation on the tab's pill, in the switcher,
    in the hover card and on the pane, with any risk pitwall reads in the
    call ("Jev: allow 96% · sudo"). The agent's prompt is never delayed
    and pitwall never answers it. Automatic approval was left out because
    a command's text can't show what it will run, so it needs sandboxed
    execution.
  - Attention triage (on by default) sorts what needs you as fyi, later,
    soon or now for the jump-to-attention key and notifications; fyi sends
    no notification.
  - Optional: status for agent CLIs without hooks (Gemini CLI, OpenCode,
    Aider, Amp, Cursor agent, Goose, Crush) read from their screen, and a
    turn check that turns Done into Check when a turn needs review; it
    reads the agent's last message only, never the screen.
  - `provider = "command"` runs your own classifier instead. Every call
    has secrets removed before anything is cut to size, a timeout (1.5 s
    by default, 0.2 to 10 s) and a per-pane limit; any failure leaves
    pitwall as it was. See the README's Decisions section.
- A finished turn's notification shows the start of the agent's last
  message.
- The daemon protocol is now version 11; the next `pitwall` restarts an
  older daemon. The state file format is unchanged.
- pitwall supports the [pi](https://pi.dev) coding agent. A tab running `pi`
  shows pi's logo and its state, and resumes with `pi --session <id>` after
  a reboot. `pitwall hooks install` writes a pi extension,
  `~/.pi/agent/extensions/pitwall.ts`, that reports working, done, error and
  the tool in use; without it pitwall reads pi's state from the screen.

## v0.1.0-alpha.3

- Run `pitwall` as many times as you like: each run opens its own window.
  It reopens the most recent session no window shows, else starts a new
  session in the folder you ran it from. `pitwall -s <name>` still raises
  the window that shows that session.
- Copy on select: a mouse selection goes to the clipboard as soon as you make
  it (drag release or double-clicked word), with a quiet "Copied 42
  characters" notice at the bottom of the panes. The copy shortcut shows the
  notice too. Turn it off with `copy_on_select = false` under the new
  `[terminal]` table, or the switch in Settings, Terminal.
- Links in panes are underlined: web, `file://` and `www.` URLs in the text,
  and OSC 8 hyperlinks that programs print. Hold Ctrl (Cmd on macOS) over
  one to see it in the theme's link color, and click to open it in your
  browser, also inside Claude Code and Codex. Turn it off with `links = false` under
  `[terminal]`, or the switch in Settings, Terminal.

## v0.1.0-alpha.2

- Sessions, like tmux and zellij: many named sessions (`swift-otter`) run at
  once in the daemon, each with its own tabs, groups and order, and all of
  them survive restarts and reboots. Rename them any time.
- The session switcher (Ctrl+Shift+S, aide Alt+S, tab mode `s`) lists every
  session with its agents and live working and needs-you counts, beside a
  live view of the highlighted session's sidebar. Type to filter; `n`, `r`
  and `x` create, rename and kill sessions in place.
- The sidebar header and the window title show the current session.
  Ctrl+Shift+] and Ctrl+Shift+[ (aide Alt+] and Alt+[) step through
  sessions; Ctrl+Shift+N makes one.
- Several windows can be open, one per session. `pitwall` opens the last
  session you used, `pitwall -s <name>` a named one.
- `pitwall session ls / new / attach / rename / kill`. Tab commands act on
  the calling pane's session, else the last one used, or `-s <name>`.
- The jump-to-attention key crosses sessions, and notifications name the
  session.
- Saved state moves into a session called `main`. Protocol version 9, store
  format 7.

## v0.1.0-alpha.1

- Versions say alpha: `v0.1.0-alpha.N`.
- `pitwall notify <text>` rings the pane it runs in, e.g.
  `npm test && pitwall notify "tests passed"`.
- A terminal notification's desktop notification shows just its message.
- Windows: the daemon saves its state again. Syncing the state folder after
  the write is not allowed there and failed every save.
- The README opens with a short loop of the app and shows each feature with
  a short clip.

## v0.0.10

- Pane mode, like zellij's: the pane prefix (Ctrl+P in the aide preset,
  unbound in conventional) then `n` new pane, `d` split down, `r` split
  right, `x` close, `h/j/k/l` or arrows to move, `f` fullscreen, `p` or Tab
  next pane. It stays on until Esc or Enter, so keys chain. Ctrl+P twice
  sends Ctrl+P to the shell. Keys live in `[keys.pane]` and the settings page.
- First release with prebuilt Linux, macOS and Windows archives (the v0.0.9
  tag didn't start the release build).

## v0.0.9

- Install without cloning: `curl -fsSL https://raw.githubusercontent.com/quanticstudios/pitwall/main/scripts/get.sh | sh`
  on Linux and macOS, `irm https://raw.githubusercontent.com/quanticstudios/pitwall/main/scripts/get.ps1 | iex`
  on Windows. Releases carry prebuilt archives and `checksums.txt`.
- macOS and Windows builds (alpha, untested by us so far). Windows gets agent
  status from hooks only; see the README for the gaps.
- A pane that needs you and isn't in view gets a ring in its state color, and
  its sidebar row a stronger tint, accent bar and dot, until you look at it.
  Desktop notifications follow the same rule.
- `jump_attention` goes to the newest tab that needs you (Ctrl+Shift+U, aide
  Alt+U, `u` in tab mode).
- Any program can ask for attention with OSC 9, OSC 777 or kitty's OSC 99.
- MIT license. Protocol version 8.

## v0.0.8

- The tab switcher is hidden for now: no hold key, no switcher shortcuts,
  and the aide preset's Alt+J/K walk every tab across groups. The code stays
  (`config.SwitcherHidden`) for a later return. A `switcher_modifier`,
  `switcher` or `pin_switcher` line in config still loads and does nothing.
- An agent tab's second line drops the "Claude"/"Codex" name; the logo says it.

## v0.0.7

- Agent tabs show the real Claude and OpenAI logos (from Simple Icons)
  instead of drawn stand-ins. The OpenAI mark and the "Codex" label use the
  theme's text color.

## v0.0.6

- Groups and ungrouped tabs share one order: drag a group above loose tabs,
  or a tab between two groups.
- Tabs no longer get generated names. A tab shows its title (the agent's
  topic, the command, or the folder) until you name it. `pitwall ls` numbers
  tabs in sidebar order, and `attach`, `detach`, `kill` and `rename` take that
  number, a title, or a unique title prefix.
- A tab running Claude Code or Codex always shows the agent's mark and name,
  idle or working, in the sidebar and the switcher.
- Settings is a page instead of a dialog. Open it with the gear or `Ctrl+,`;
  it takes the pane area and the sidebar stays. Pick themes from previews,
  choose fonts and sizes, record shortcuts with conflict checks and swap,
  check whether the agent hooks are installed. Every change writes the one
  key to `config.toml` and keeps your comments.
- Protocol version 7, store format 6.

## v0.0.5

- A tab's branch, `+/-` stats and folder follow its shell's working
  directory, like its title, instead of the folder it started in.

## v0.0.4

- One level less: the sidebar lists **tabs**, optionally in groups. A tab
  holds its split panes; sessions are gone from the UI, the keys and the CLI.
  Saved state splits each old session's tabs into separate rows.
- Next/previous tab moves between rows (aide: Alt+J/K; conventional:
  Ctrl+Tab, Ctrl+PageDown/PageUp, Ctrl+Shift+PageDown/PageUp for groups).
  Alt+1-9 jumps to a tab. New tab opens right below the current one.
- A shell's tab title follows its working directory (`~`, `pitwall`).
- Drag and drop rebuilt: the row lifts, the others slide apart to open a gap,
  hovering a group header drops into it, Escape animates back.
- Config action names say tab (`next_tab`, `new_tab`, `goto_tab_N`); the old
  session names still load, with a note from `pitwall config check`.
- `pitwall ls` lists tabs with a label and a handle; commands accept either.
- Protocol version 6, store format 5.

## v0.0.3

- `~/.config/pitwall/config.toml` for keybindings, theme, fonts and pane
  spacing, reloaded live. `pitwall config init / check / default / path /
  schema`, with a generated JSON Schema for editor completion and checks.
- Two keybinding presets: **conventional** (the new default, Linux terminal
  conventions such as Ctrl+Shift+T, Ctrl+Tab, Ctrl+Shift+O/E) and **aide**
  (the previous Alt-key bindings). Single actions can be rebound or unbound.
- Themes: aide-dark, aide-light, tokyo-night, catppuccin-mocha, custom theme
  files, and per-color overrides. The daemon answers terminal color queries
  with the theme's palette.
- Configurable UI and terminal fonts, sizes, line height and fallback fonts.
- Tabs are listed under their session in the sidebar instead of a strip
  above the panes, with a hover "+" for a new tab.
- Sessions show the agent's topic as their name until you name them.
- Drag sessions and groups to reorder them; drop a session on a group to
  move it there.
- Hide the sidebar with Ctrl+Shift+B (Ctrl+B in the aide preset).
- Panes sit 4dp in from the window edges and 4dp apart.
- The sidebar shows the new pitwall logo.

## v0.0.2

- Claude Code's terminal titles reach the tab. Its `✳` title prefix contains
  byte 0x9C, which the terminal parser read as a string terminator, cutting
  the title to one byte and printing the rest on screen.
- Tabs are named after the agent's work: Claude's topic title, else the
  first prompt in the tab (Codex titles itself after the folder), else the
  running command. Slash commands are skipped.
- Sessions you never named carry a label that follows their busiest tab;
  the daemon keeps it current for the sidebar.
- New logo: a P whose stem is three status lights and whose bowl is a pane.
- The daemon stores session and group order and accepts reorder requests,
  ready for drag and drop in the sidebar.
- Protocol version 5: the next `pitwall` restarts an older running daemon.

## v0.0.1

The first tagged build.

- Native Gio window with an aide-style sidebar beside split terminal panes.
- Starts like tmux: straight into a shell in the folder you launch it from.
- Sessions with generated names (`swift-otter`), tabs, and splits. Exiting a
  pane closes it; the tab and session close when empty; the window closes with
  the last session.
- Ctrl+T tab mode, Alt+J/K/H/L navigation and the Alt-hold session switcher.
- Live state for every session: the command a terminal runs, and Claude Code
  or Codex working, waiting for input, asking for approval, plan ready, done,
  or failed. Exact through hooks, read from the screen without them.
- Tab titles follow the agent's terminal title; agents can name their tab with
  `pitwall tab rename`.
- Groups made after the fact, one-click grouping by folder, and git worktree
  sessions.
- Detach and attach, and `pitwall ls / new / attach / detach / kill / rename`.
- The daemon owns the PTYs: closing the window keeps sessions running, and
  after a reboot sessions come back with agents resumed.
- Desktop notifications when a session needs you.
- `pitwall hooks install` merges the hooks into Claude Code and Codex config.
