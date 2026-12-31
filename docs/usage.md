# Using pitwall

pitwall is a terminal multiplexer for running coding agents side by side. It
opens straight into a shell like tmux, but it is a native window: a sidebar
lists every tab and what it is doing right now, whether that is a command
running in a terminal or a coding agent working, waiting for your answer,
asking for approval, done, or failed. Terminals are drawn with real fonts
and pixels, not character cells.

A background daemon owns every terminal. Closing the window leaves tabs
running, and after a reboot they come back in the same folders with agents
resumed where they left off.

## Concepts

- **Session**: a named set of tabs and groups, like a tmux or zellij
  session. Every session keeps running in the daemon; a window shows one of
  them. Names are generated (`swift-otter`) until you rename one.
- **Tab**: one working context, a set of split panes started in a folder. Its
  title follows the work: the agent's topic or first prompt, the running
  command, or the folder the shell is in now (`~` for home). Naming a tab
  replaces the title. The command line also takes its number in `pitwall ls`.
- **Pane**: one terminal.
- **Group**: tabs you put together after the fact, for example all the tabs
  working on one repo. Tabs start ungrouped.
- **Daemon**: the background process that owns the terminals. The window and
  the `pitwall` commands talk to it.

## First run

```sh
pitwall
```

The first window shows a welcome card. It lists the agent CLIs it found on
your `PATH` (Claude Code, Codex, Gemini CLI, Antigravity CLI, OpenCode, pi, Oh My Pi,
Cursor CLI, Amp, Aider) and whether each one's hooks are installed. Start opens an agent in
a tab of its own, and Install hooks shows what it would change before it
changes it. Dismiss the card, or do anything else, and it never shows
again. With no agent on your `PATH`, you get a shell and a line with where
to install one.

Hooks let agents report their state exactly. To install them from a
terminal instead:

```sh
pitwall hooks install --dry-run   # see what would change
pitwall hooks install             # let your agents report their state
pitwall doctor                    # check every line says ok
```

`pitwall update` installs the latest release and hands the running
daemon's panes to it, their programs still running; see
[Updates](install.md#updates) for what it does when that fails.

The window opens on a shell in the folder you launched it from, in a
session with a generated name such as `swift-otter`. Run `claude`, `codex`,
`pi`, a dev server, anything. The tab's row in the sidebar shows what is
happening: the name of a running command, or the agent's state.

Open more tabs with **+** in the sidebar header. Each tab can be split into
panes. Typing `exit` closes a pane; an empty tab closes, and the session
ends with its last tab. Closing the window only detaches it: every session
keeps running, and `pitwall` opens the most recently used one again.

## Everyday use

### Forking terminal agents

<img src="media/fork-dark.png" alt="Fork in a terminal tab menu, dark theme" width="288"> <img src="media/fork-light.png" alt="Fork in a terminal tab menu, light theme" width="288">

Use **Fork** in a tab's menu to continue its Claude Code or Codex conversation
in a new tab. The source agent keeps running. The fork uses its live folder and saved
account profile. If the tab was opened with the agent's command, the fork
keeps the model and permission flags that a resume keeps. For an agent typed
into a shell or started by a wrapper, only the hook-reported permission mode
carries over; the original command flags are not recorded. With several agents in a tab,
the menu forks the focused agent, or the first agent in layout order.

```sh
pitwall fork                         # the calling pane
pitwall fork '#3' -n 'Second approach' # tab 3's main agent
pitwall fork '#3.2' --worktree side   # pane 2 of tab 3, in a new worktree
pitwall fork @pane-id                # a pane id from pitwall ls --json
```

The command prints the new tab's number. Menu forks and CLI forks from outside
any pane have no parent. A menu fork appears after its source and that
source's children, in the same session and group. A CLI fork run inside a
pane joins the calling pane's session and group and hangs under its tab,
like `pitwall new`. A user's menu fork does not count as an orchestrator's
child for `wait --children`.
Claude Code uses `--resume <id> --fork-session`;
Codex uses `fork <id>`. Both need a stored session id from the source pane.
The fork accepts its own id only after a hook reports one different from
the source id. Until then it cannot resume after a restart; it never resumes
the source session in place. [Claude's session docs](https://code.claude.com/docs/en/sessions#branch-a-session)
describe separate fork IDs; [its hook reference](https://code.claude.com/docs/en/hooks#sessionstart)
names `fork` as the SessionStart source.
The command names a missing session id or unsupported agent in its error;
the menu hides Fork for those panes and for daemons that lack terminal forks.
A failed menu fork shows a notice with the reason.
A successful fork clears a fork failure notice and keeps any other notice.

Codex keeps its source `--cd` selector for a same-folder fork. A new worktree
fork explicitly sets `--cd` to the new folder. The source folder selects the
repository for the worktree, including a source `--cd` selector. If the
pane's live folder is gone, the fork falls back to the source tab's folder.

`--worktree name` creates a branch and worktree under the main checkout's
`.worktrees`, starting at the source checkout's HEAD, including a detached
HEAD. It uses the same copy, link, port allocation and setup rules as
`pitwall worktree new`. Setup runs in a shell below the fork. Commands from
a repo's setup file wait for Enter, as they do for other worktree tabs.
Relative paths in other kept flags, such as `--settings` and `--add-dir`,
stay as written and resolve in the fork's folder. Use absolute paths when
those files or folders live outside the new worktree.

Uncommitted changes do not carry into a new worktree. Copying staged,
unstaged and untracked changes is deferred. Configured worktree copy and
link paths still apply. Without `--worktree`, both agents share the existing
files, including uncommitted changes.

Deleting an owned worktree tab or running `pitwall worktree rm` refuses
while another tab uses that folder or a folder inside it. The error names
the other tab. The delete dialog warns before **Delete anyway**; the CLI
requires `--force` and prints the same warning. Closing a tab alone keeps
the worktree folder.
This refusal happens before teardown. **Delete anyway** runs trusted teardown
and any repo command you approve. `worktree rm --force` skips teardown.

<img src="media/fork-delete-dark.png" alt="Shared-folder warning before deleting a worktree, dark theme" width="480"> <img src="media/fork-delete-light.png" alt="Shared-folder warning before deleting a worktree, light theme" width="480">

For a tab on a remote host, that host's daemon creates the fork and any
worktree. The window sends Fork to the daemon that owns the source pane.
Run the command on that host to use its daemon.

### Watching agents

Each sidebar row shows a tab's state:

| State    | Meaning                                                                    |
| -------- | -------------------------------------------------------------------------- |
| Working  | The agent is in a turn                                                     |
| Background | The agent ended its turn with a shell or subagent still running in the background; it picks up when that work ends |
| Input    | The agent asked you a question                                             |
| Approval | The agent wants permission to run a tool                                   |
| Plan     | The agent finished a plan and waits for approval                           |
| PR open  | As Done, and the tab's branch has an open pull request                     |
| Done     | The agent finished its turn, and you have not looked at it yet             |
| Error    | The turn failed                                                            |
| `go`     | A terminal is running that command                                         |

Done and PR open go once you open the tab: looking at the agent's pane in a
focused window, or opening its chat on the phone, marks the turn seen, and the
row then shows only its time and pull request number. The hover card still says the state.

A tab running an agent pitwall knows always shows it, idle or busy: the
agent's logo replaces the row icon. The logo goes when the agent exits back
to the shell.

In a repo, the tab shows the repo's icon with the agent's logo as a badge
on its corner, or the icon alone for a shell, and the repo's group shows it
in place of the folder. So does a group you made by grouping tabs, when
all its tabs are in one repo; a worktree counts as its repo. The icon follows the folder the tab's first pane is
in now, so a shell that changes into a repo shows that repo's icon.
pitwall looks for `.pitwall/icon.svg`, `.png` or `.ico` first, so you can
pick one by putting it there. Then it looks for `favicon.svg`,
`favicon.ico` or `favicon.png` at the top, then in `public/`, `static/`,
`app/`, `src/app/`, `assets/` and `apps/*/public/`, then `logo` and
`icon` files. It reads SVG, PNG and ICO files, and looks once per repo
while the window is open. A repo with none gets a tile with its name's
first letter, in its group's color or one picked from the name. An icon
you pick for a group in **Icon and color** wins over the repo's. The
picker's first tile is the repo's icon itself, for a group that has a
repo: pick it to go back to the repo's icon.

After its name, a group header counts its tabs by state, with the glyph
their rows show: tabs that need you (an approval, a question or a plan),
then tabs working, then tabs with a finished turn you have not seen. A
state with no tabs is left out, so an idle group shows nothing after its
name.

A tab with two or more agent panes keeps one row with its most urgent state
and a count such as "3 agents · 1 approval". Under it, each agent pane gets
a small row of its own with the agent's logo, the pane's title and its
state. Click one to show the tab with that pane focused. Click the count to
fold these rows away or bring them back; one that asks for an answer stays.
Plain shells and panes running a command get none. A tab's workers list the
same way, see [Workers](#workers).

When an agent needs you (a question, an approval, a plan, an error, a
finished turn) in a pane you are not looking at, that pane gets a ring in the
state's color and its sidebar row gets an accent bar. Not looking
means another tab, another pane of the same tab, or the window in the
background. The mark stays until you focus that pane. pitwall also sends a desktop notification
for it, except a finished turn in a tab you opened: that shows as a notice at
the bottom right of the window, which goes to the tab on click. A worker's
finished turn still sends a desktop notification. A question, an approval, a
plan or an error from any tab shows a notice too, with a desktop notification
as well while the window is in the background; answering it removes the
notice. `sound` under `[notifications]` plays with each one. Ctrl+Shift+U (Alt+U in the aide preset) jumps to the pane that most
recently started waiting; press it again for the next one. Once you have
seen them all, it walks the waiting panes by priority.

Ctrl+Alt+U, or Cmd+Option+U in mac, returns to the pane you last sent an
agent prompt. The `jump_last_prompt` action switches to that pane's tab
and session, including an open popup, even if its agent has exited.
Repeating it stays there.
If the pane closes, it uses the previous prompt's pane that is still open
and attached. With none, it shows "No prompt pane is open".

The daemon records prompt-submit hooks for text you type in the pane,
including slash commands. GUI reply submissions, including queued replies,
phone text replies and `pitwall send` with no sending pane also count.
Their later hooks do not change the destination again. Sends from another
pane, automatic CI failures, fleet notes, quiet nudges and usage-limit
resumes do not count. Tool reports, status changes and nested agents' hooks
during an active turn do not change the destination.
Prompt times stay in memory until the daemon restarts. Reopening a window
keeps them; restarting the daemon clears them. Rebind `jump_last_prompt`
in `[keys]` or Settings, or run "Jump to last prompt" from the palette.

A tab whose Claude Code or Codex asks permission shows Allow and Deny on
its sidebar row, or on the asking pane's own row when the tab lists its
agents, and Ctrl+Shift+Y and Ctrl+Shift+D press them for the
focused pane, else for the shown tab. They press the same keys the
[phone page](phone.md) does, and only while the row is current and the pane
shows a permission prompt. Deny presses Esc without comparing the command
on that prompt.

When the agent's hook reported a shell command, Allow and Always also
need the prompt to show the complete command. pitwall compares the lines,
relative indentation and interior blank lines, allowing for wrapped rows.
Claude commands may contain tabs in indentation; Codex commands with tabs
require an answer in their tab because Codex does not show the tabs.
Clipped or hidden command text, unsupported whitespace and unknown prompt
layouts prevent Allow and Always. Deny requires a permission prompt on
screen but does not compare its command. On a refusal, nothing is pressed
and a notice in the window says why, until you close it or an answer lands.

An edit, a fetch or any other prompt with no reported command gets no such
comparison, and neither does a row whose report came before a daemon restart.
A newer prompt could take that answer, so read it first. A click counts only
if the row showed the same prompt from pressing the button to releasing it.

Where the prompt offers to stop asking, such as
Claude Code's "Yes, and don't ask again" or Codex's "(a)" option, an
**Always** button comes up beside them within a second and presses that
option. A prompt with two such options gets no button.

A question from Claude Code's AskUserQuestion shows its options as buttons
on the row, and a click presses that option's number. Long labels are cut
short and the hover card has them whole; options that do not fit leave for a
**+N** button that opens the tab. The buttons need one question with a single
answer and a menu on screen that matches it in full: the whole question and
every option with its description. pitwall reads the screen right before it
presses, so if any of it changed, nothing is pressed and the buttons go within
a second. A click also counts only if the question stayed the same from
pressing the button to releasing it.

Any other popup an agent draws in its terminal makes the row wait on you,
with or without hooks: folder trust in Claude Code, Codex and Antigravity,
Claude Code's auto mode questions, Codex's update, hook review and full access
prompts, onboarding notes, exit and rewind confirms, pickers and effort
sliders. The row shows the popup's title and its options as buttons, labels as
the agent writes them, "(recommended)" included. A button reads the screen
before every key it sends: it presses the option's digit where digits pick,
or moves the highlight one row at a time with the arrows, checking that it
moved, then presses Enter. If the popup changed, the highlight did not move,
or the tab got other keys in the last 2 seconds, nothing more is pressed and a
notice says why. One button presses at a time, and a button shown for one
popup never answers another with the same title. A popup you open yourself in
the tab, by typing there in the last 3 seconds, stays yours: the row does not
change. When the popup closes, the row goes back to what it showed before.

Folder trust also opens a card in the tab's chat, on the desktop and on the
phone: the folder, and the agent's own options as answers. Picking one
presses it as the row's button does, and the card goes once the agent moves
on. A typed answer is refused and presses nothing.

A popup pitwall cannot answer with a button, such as a multi-select,
several questions at once, a text field or a pager, shows **Open tab** in
place of Reply. Enter on a menu picks the highlighted option, so a typed reply
could not go in. A question without a menu keeps **Reply**.

A Plan row has **Approve plan** where Claude Code's dialog offers "Yes,
manually approve edits". It presses that option, never one that also raises
the permission mode. The dialog's other yeses, such as "Yes, and use auto
mode", get buttons under their own labels, so the button says the mode it
switches to.
Claude Code's "Exit plan mode?" dialog for an empty plan keeps the row in
Plan and holds queued messages until you answer it in the tab.

The row's **Request changes…**, shortened to **Changes…** beside Approve plan,
is on the planning pane's or worker's own row when the tab lists them. It
opens a field on that row: type what should change and press Enter, or Esc to
cancel. pitwall queues your text and types it, as your reply, the next time
the agent waits for input, so choose No in the dialog yourself. A notice says
when the text waits.

A working agent that fails 5 calls in a row with the same error, as the
Agent errors page groups them, shows **same error 5×** on its row in place
of the time, with the count going up and the error in its hover card. It is
probably retrying something that will not work. A successful call, a
search that found nothing, the end of the turn or a key you type in the
pane clears it. Calls that a hook refused count too, as one error for each
hook and reason, whatever the commands were.

A working agent whose screen has not changed for 20 minutes shows
**quiet 20m** on its row in place of the time, and in its hover card. An
agent can hang mid-turn, and Gemini CLI never reports a failed turn, so
Working alone does not mean busy. If a hooked Claude Code or Codex turn
shows its input box without a form or busy indicator for that whole interval,
pitwall marks it Done even if its Stop hook never arrives. A Claude Code
Stop hook that reports a running shell command from Bash or the Monitor
tool, an MCP monitor or task, a subagent or a workflow keeps Working, labeled
Background and without the shimmer, with the turn's last reply on the card, until the main session resumes work, reports completion,
or a later SubagentStop lists none of those still running. Claude Code's own
background work, such as auto-mode scans, dreams, memory imports, teammates
and cloud sessions, and task types pitwall does not know never keep Working. Work hooks restart the interval; idle reminders and slash commands do not. Set the minutes with
`quiet_after` under `[agents]` in `config.toml`, or **Quiet after** in
Settings; 0 turns it off. With `continue_when_quiet = true` (**Continue when quiet**), pitwall
also types `continue` and Enter into a quiet agent, once. It does so only
for Claude Code, Codex, pi, Gemini CLI and OpenCode, whose prompts it reads
from the screen, and only while the screen shows no prompt, form or
spinner. It types again only after the agent stops working or you type in
its pane. A Stop hook that reports background work also blocks automatic
continue.

A script can put a line of text under a tab's row, such as the state of CI:

```sh
pitwall status 3 -- "CI 3/7"     # tab #3; a pane address works too
pitwall status -- "on review"    # inside a pane: its own tab
pitwall status 3                 # clear it, as --clear does
```

The hover card shows it too, and it goes when the tab closes.

On Linux, a click on a notification raises the window on its pane, as
Ctrl+Shift+U does, and an approval's notification has Allow and Deny too.
This needs notify-send from libnotify 0.7.10 or later; older ones show plain
notifications. macOS notifications from osascript take no actions, so a
click there does nothing, and Windows toasts stay plain.

The sidebar shows how long an approval, question or plan has waited.
After 15 minutes, Pitwall sends one reminder while the prompt remains
unanswered. The desktop skips the reminder while you view that tab.

<img src="media/approval-wait.png" alt="Sidebar approval card with a Waiting 22m label" width="288">

Settings > Notifications, or `[notifications]` in config.toml, picks what
notifies:

```toml
[notifications]
sound = "bell"                # or a sound file's path; "" (the default) for none
approval = true               # permission prompts and plans
input = true                  # questions, pitwall notify, bells
done = false                  # finished turns
failed = true                 # failed turns
muted_agents = ["codex"]      # claude, codex, pi, omp, gemini, opencode, terminal
quiet_hours = "22:00-08:00"   # no sound, and only approvals and errors
```

The sound plays with paplay, pw-play or afplay, whichever is installed.

<img src="media/attention.webp" alt="A Codex pane finishes in the background and rings green, the billing tab asks for approval, and Ctrl+Shift+U jumps to each in turn" width="800">

Any command can ask for your attention, no hooks needed:
`npm test && pitwall notify "tests passed"` rings the pane it runs in. Tools
that send terminal notifications ring it too: OSC 9 (iTerm2's form), OSC 777
(urxvt, foot, Ghostty) and kitty's OSC 99 in its single-chunk form. The pane
then shows as Input with the message until you focus it or the agent's state
changes. ConEmu's numeric OSC 9 forms, such as `9;4` progress, are ignored.

A bell (BEL, `printf '\a'`) rings the pane the same way, with "Bell" as the
message, when you are not looking at it. In the pane you are looking at a
bell does nothing, so a failed tab completion stays quiet. A pane rings at
most once a second however many bells arrive, and a pane whose agent already
needs you keeps that agent's state. Set `bell = "off"` under `[terminal]`
to ignore bells.

<img src="media/notify.webp" alt="A test pane runs npm test and pitwall notify, then rings amber and sends a desktop notification saying tests passed" width="800">

States are exact when the agent's hooks are installed (`pitwall hooks
install`). Without hooks, pitwall still recognizes an agent running in a
pane and, for most, reads its state from the screen, which is a little less
precise. It knows an agent by its process name, and one an interpreter runs
(`node`, `bun`, `deno` or `python`, as an npm or pip install does) by
the path of its script. For that it reads the start of the argument list of
the processes in the pane's own foreground group, and nothing else's.

| Agent      | Hooks        | States without hooks    | Resumes after a restart | Side panel and usage |
| ---------- | ------------ | ----------------------- | ----------------------- | -------------------- |
| Claude     | yes          | from the screen         | yes                     | yes                  |
| Codex      | yes          | from the screen         | yes                     | yes                  |
| pi         | an extension | from the screen         | yes                     | yes                  |
| Oh My Pi   | an extension | none (the logo only)    | yes                     | side panel only      |
| Gemini CLI | yes          | from the screen         | yes                     | yes                  |
| OpenCode   | a plugin     | from the screen         | yes                     | no                   |
| Antigravity | yes         | from the screen         | yes                     | no                   |
| Cursor CLI | yes          | none (the logo only)    | yes                     | no                   |
| Amp        | none         | none (the logo only)    | no                      | no                   |
| Aider      | none         | Working, Input and Done | no                      | no                   |

After a restart, a resumed agent whose turn had finished still shows Done if
you had not opened its tab since.
One that was in the middle of a turn gets one line typed once it is back:
pitwall restarted and resumed the session, so continue the task where it
left off and leave the uncommitted work in place.

Some states are out of reach:

- pi has no permission prompts of its own, so a pi tab shows Working, Done,
  Error or nothing, never Input, Approval or Plan; a dialog an extension
  opens with `ctx.ui.confirm` is not reported.
- Oh My Pi shows the same states as pi. It asks before a tool only when
  `tools.approvalMode` is set (the default, `yolo`, never asks), and pitwall
  does not report that prompt, so the tab stays Working.
- Gemini CLI fires no hook when a turn fails, so with hooks it never shows
  Error; a failed turn stays Working until the next prompt, and its row
  reads quiet once `quiet_after` passes.
- OpenCode 1 shows Plan only with its experimental plan mode on
  (`OPENCODE_EXPERIMENTAL_PLAN_MODE=1`), when it asks to switch to the
  build agent. OpenCode 2 never asks, so it never shows Plan.
- Cursor's prompt and approval hooks decide for the agent, so pitwall does
  not install them: a Cursor tab shows Working, Done, Error or nothing,
  never Approval.
- Antigravity CLI (`agy`) has no hook for a permission prompt or a
  question. It reports both to the terminal (OSC 7501), and pitwall shows
  them as Approval and Input, with Allow (its option 1), Always (option 2,
  for this conversation) and Deny (Esc, which interrupts the turn). Its
  plan mode never asks to approve a plan, so it never shows Plan. A turn
  that ends with background work still running reads Done.
- agy asks to trust each new folder, a worker's worktree included, and
  shows the question until you answer it. A brief given with `-i` runs
  meanwhile: in the worktree when you trusted the repo in agy before, else
  in agy's own scratch folder under `~/.gemini/antigravity-cli/scratch`.
  Trust the repo once in agy before you start agy workers on it.
- Amp and Aider have no hooks. Amp gets no state from pitwall's own rules,
  as its screen's text is not documented; turn on its notifications
  (`amp.notifications.enabled`, with `AMP_FORCE_BEL=1`) and its bell rings
  the pane. Aider shows Working while it waits for the model, Input at a
  yes/no question, and Done at its prompt.

OpenCode keeps its sessions in SQLite, which pitwall does not read, so its
side panel shows only its state.

When an agent runs in a pane without reporting, the pane shows "Install
hooks for live status" with an Install button: after the agent has run for
20 seconds without a hook, or as soon as its screen shows a turn (Codex and
Cursor send nothing until their first prompt). Install lists what would
change in each config, then installs on confirm. Settings > Agents has the
same button. Agents already running load their hooks only when restarted.

### Keep the machine awake

Turn on **Keep awake** in Settings, Agents to block Linux sleep or macOS
idle sleep while any agent is Working, including chat turns. The setting
is off by default. Agents waiting for approval or at a prompt do not count. **Keep awake grace**
keeps the inhibitor for 15 minutes after no agent works. Enter a duration
such as `10s`, `15m` or `48h`; `0s` releases at once. Press Enter or leave
the field to save. Clear the field to reset it to 15 minutes. Both settings
apply live. Turning Keep awake off releases the inhibitor without waiting.
The config keys are `[agents] keep_awake` and `keep_awake_grace = "15m"`.

Linux takes a logind `sleep` block lock, leaving idle reporting alone. The
screen can still lock and sleep. Automatic suspend requested through
logind respects the lock. Manual Suspend or the sleep key may be refused
while the lock is held. A closed lid may still suspend the machine; that
follows the machine's settings. Compositor idle daemons may also need to
honor sleep inhibitors.

Systemd 262.1's [idle-suspend path](https://github.com/systemd/systemd/blob/v262.1/src/login/logind.c#L1160)
checks sleep inhibitors. Real suspend, other `IdleAction` values and
desktop overrides remain unverified. macOS runs `caffeinate -i -w <daemon pid>`
only while the inhibitor is needed. It prevents idle sleep only; it does
not block manual sleep. Windows and other platforms do nothing.

An agent stuck in Working keeps the machine awake without a time limit,
even if its row says quiet. A failed turn that sends no hook can cause
this. The grace period starts only after no agent is Working. Turn Keep
awake off to release the lock.

### Sessions

<img src="media/sessions.webp" alt="The session switcher: three sessions with their agents and live counts on the left, the highlighted session's sidebar on the right" width="640">

A session is a separate set of tabs and groups with a name, the way tmux
and zellij work: one per project or per piece of work, each with its own
sidebar. All of them keep running in the daemon. The sidebar header shows
the session's name, the window title is `<session> · pitwall`, and the panes
fade in when the window switches, so you know where you are.

Ctrl+Shift+S (Alt+S in the aide preset), or a click on the session name in
the sidebar header, opens the session switcher. It lists every session with
its agents, how many are working and how many need you, and when it was last
active; a session with something you have not seen gets an accent bar. The
right side draws the highlighted session's tabs and groups as they are now, so you can
watch its agents before you switch. In the switcher:

| Key           | Does                                                                     |
| ------------- | ------------------------------------------------------------------------ |
| j / k, arrows | Move                                                                     |
| Enter, click  | Switch the window to the session                                         |
| 1-9           | Switch to the Nth session                                                |
| any other key | Filter by name (`/` starts a filter that may begin with j, k, n, r or x) |
| n             | New session; type a name or keep the suggested one                       |
| r             | Rename the highlighted session                                           |
| x             | Kill the highlighted session, after a y                                  |
| Esc           | Clear the filter, then close                                             |

Ctrl+Shift+] and Ctrl+Shift+[ (Alt+] and Alt+[ in aide) step through the
sessions without the switcher, and Ctrl+Shift+N makes one. Ctrl+Shift+U
crosses sessions: it switches to the session of the pane that needs you.
Ctrl+Alt+U also crosses sessions to the pane you last sent a prompt.
Desktop notifications start with the session's name.

A session can also hold tabs on other machines next to this one's, each
machine's below a line or a folding header of its own: see
[Shared sessions](remote.md#shared-sessions).

With `[[hosts]] window = true`, the host list above the tabs shows each
session's most urgent error, approval, question or plan, even while another
agent works. Otherwise its dot shows an unseen Done or PR open, then work,
or nothing. Unseen Done and PR open dots are green. Looking at a finished
agent in the focused pane of a focused window clears its unseen mark.
A finished parent whose workers still work reads Watching, without an
unseen completion. The count uses the session switcher's needs-you rule
and excludes detached tabs. Errors, approvals and questions count while
open. Plans and finished turns count while unseen. The count appears only
when it fits beside the session name.

Hover a session for 400 ms to open its tab list beside the sidebar. Tabs
follow the dot's urgency order, up to 12 rows, then `+N more`. Move into the
popover to keep it open, or click a tab to switch to it. Rows keep their
order while the pointer is inside. Their pills keep updating. Another
session opens after its own 400 ms hover delay. Leaving both the
session row and the popover closes the list. **Settings > Appearance >
Sidebar > Session preview** turns it off or on live. The setting is
`[sidebar] session_preview`, on by default. The preview uses the state the
window already has, including sessions on other hosts.

<img src="media/session-preview.webp" alt="A session preview in dark and light themes lists waiting agents, unseen finished turns and working agents, with marks and state pills" width="900">

<img src="media/session-dots.webp" alt="Host lists in dark and light themes show plans and unseen finished turns above work, and clear seen finished turns" width="576">

Each window shows one session, and you can open as many windows as you like.
Running `pitwall` again opens another window: on the most recent session no
window shows, else on a new session in the folder you ran it from.
`pitwall -s <name>` opens one on that session, making it if it does not
exist. Asking for a session another window already shows raises that window.
When a session ends, because you killed it or closed its last tab, its
windows move to the most recently used session, or close when none is left.

### Tabs and panes

Right-click a pane and choose **Open scrollback in editor** to search or copy
its history and screen in your editor. When a program owns the mouse, use
Shift-right-click. The editor runs in a normal terminal split to the right.
The daemon uses `$VISUAL`, else `$EDITOR`, else `vi`; quoted executable paths
and arguments work. The file holds plain text with wrapped lines joined.
Pitwall removes the temporary file when the editor process exits, including
when you close its pane. Use a terminal editor, or your editor's wait flag,
so the process stays open while you read the file.

The `edit_scrollback` action is unbound by default. Bind it under `[keys]`
or run **Open scrollback in editor** from the command palette. With a remote
host, the file and editor are on that host.
`pitwall scrollback <pane> [--lines N] [--format text|ansi|html]` prints the same
text to stdout (or ANSI colors, or a self-contained HTML snippet with the theme's
palette) without opening an editor; `pitwall read <pane> --screen|--scrollback [--lines N] --format text|ansi|html`
reads the visible screen or scrollback in the same formats.
Full-screen programs that use the alternate screen export only their current
screen. Editor panes close on a daemon restart or reboot.
CLI exports above 63 MiB return an error; use `--lines N` for fewer lines.
The editor action has no reply-size limit.

To clear the focused pane's screen and scrollback while keeping the current
prompt line, run **Clear pane** from the command palette or bind `clear_pane`
under `[keys]`. It is unbound by default and does nothing in a full-screen
app on the alternate screen.

<img src="media/scrollback-editor.png" alt="A pane's scrollback open in nvim in a split to its right" width="800">

<img src="media/panemode.webp" alt="Pane mode: split down, move focus right, toggle fullscreen and leave with Esc, with the PANE hint showing the keys" width="800">

The keyboard shortcuts are in [Keybindings](keys.md). With the mouse:
click a tab to switch to it, double-click it to rename it, middle-click to
close it, right-click it for **New tab below**, **Rename tab**, **Sidebar**,
**Detach tab**, **Close tab**, grouping, and more. The "+" in the sidebar header or on
a group header opens a new tab right below the one you were in, in the same
group and folder.

Each tab and folder menu has a **Sidebar** submenu with **Same as window**
(the default), **Open** and **Closed**. The first setting found wins: the
tab's own, then a worker tab's parent chain, then its folder, then the window
default. Switching tabs slides the left sidebar to match and resizes panes
once; switching between tabs that resolve to the same state moves nothing.
The command palette offers the same three choices for the current tab
(`sidebar_tab_window`, `sidebar_tab_open`, `sidebar_tab_closed`) so you can
change them while the sidebar is closed. `focus_sidebar` and renaming a tab
show a closed sidebar while they need it without changing any setting.
Settings live in `gui.json` and drop when a tab closes or a folder is deleted.

Closing a tab or pane in the GUI asks first when its agent is working or
waiting on you mid-turn: approval, input, or a plan ready. The dialog names
the tab and agents. A tab with several such agents asks once. **Cancel**
keeps the tab and panes running. Turn off **Settings > Appearance > Confirm
close**, or set `[appearance] confirm_close = false`, to skip this check.
Killing a detached tab keeps its two-click confirmation. CLI kills keep
their existing behavior. Closing the window keeps the daemon and its agents
running.

To make the focused pane stand out in a split, set **Settings > Appearance
> Dim inactive panes** to **On**, or set `[appearance] dim_inactive_panes =
"on"`. Every other pane in the visible split gets a subtle veil from the
theme while still painting live output. A single pane is never dimmed.

The same menu pins a tab and colors it. As in a browser, pinning moves the
tab to the top, after the tabs already pinned (inside its group when it
has one), and unpinning puts it right after them. A pinned tab shows a pin
after its title and does not close: middle-click, "×", Close tab, the close key and
closing its last pane ask you to unpin it first, and `pitwall kill` and
`pitwall tab close` refuse it. Archive on merge leaves it alone. Ending its
whole session still closes it. The row of dots under Pin tab tints the tab
in one of eight colors, or none.

Closing a pinned tab or its last pane uses only the unpin dialog. Closing
one pane in a pinned split uses the agent dialog when its agent is mid-turn.

A tab an agent opens from its pane, with `pitwall new` or `pitwall
worktree new`, is that agent's worker. It joins
the agent's group, or stays out of groups with an ungrouped agent, even
when its folder has a group of its own. The sidebar lists it under the
agent's row as a small row of its own (see [Workers](#workers)). When the
agent's own turn ends while a worker still works, its pill reads Watching,
a blue outline with an eye, until the last worker stops. Ctrl+Shift+U
still jumps to a folded worker that needs you. [The agent skill
page](agent-skill.md#workers) has the commands an orchestrator runs.

Rest the pointer on a tab for half a second and a card opens beside the
sidebar with what the row cuts off: the full title, the group and folder, the
branch with its diff stats, the agent's state and question, and the pane
count. Move to another tab and the card follows at once.
The card stays aligned with its tab below the host, session and waiting lists.

<img src="media/tab-hovercards.webp" alt="Tab hover cards align with the tab below two hosts and a waiting agent in dark and light themes" width="1000">

Drag a tab or a group header to reorder it: the other rows slide apart to
show where it will land, and Escape puts it back. Groups and ungrouped tabs
share one order, so a group can sit above loose tabs and a loose tab between
two groups: drop on the top half of a group header to land above the group,
on the bottom half to land first inside it. Rest on a group header for
a moment, or drop on a collapsed one, to move the tab to the end of that
group. Ctrl+click or Shift+click several tabs to drag them together. Drag the
gaps between panes to resize them.
Ctrl+Shift+B (Ctrl+B in the aide preset) hides the sidebar; pitwall
remembers that across restarts.

Ctrl+Shift+L opens the agent panel on the right, for the current tab alone.
Each tab keeps its own panel open or closed, across restarts too, and starts
with it closed; a tab that starts workers or subagents opens its own on Crew.
It follows the focused pane and
reads the agent's own session file: Crew shows the tab's child workers and
subagents as lanes; Timeline lists prompts, tool calls and subagents with their
times (in the header's "…" menu when Crew is shown, or directly when there is no
crew); the header shows token usage and the agent's todo plan progress. The
panel is 432dp wide (scaled with the display), narrows to 320dp in a small
window, then hides. Ctrl+L still reaches the shell, to clear the screen.

<img src="media/review.webp" alt="The review view: Branch, This turn and Staging scopes, three changed files on the left, the diff of rateLimit.ts on the right with two pending comments, and Second opinion and Send 2 comments to claude buttons" width="800">

To review an agent's work, press Ctrl+Shift+R (Cmd+Shift+R in mac), or pick
View diff from the tab's "…" menu or the command palette. The review
view takes the place of the tab's panes, as the settings page does, and Esc
closes it. It shows the changes from the merge base with the base, the
default branch unless you pick another, to what is on disk now: committed,
staged, unstaged and untracked. The files
are on the left with their status (M, A, D, R for a rename, ? for untracked)
and line counts; the selected file's diff is on the right, with both line
numbers and the unchanged lines between hunks folded into a row you click to
unfold. j and k move between files, n and p between hunks, the arrows
between lines, Shift+arrows select a range. Ctrl+F (Cmd+F in mac) finds
in every file's diff, folded unchanged lines and files over 3,000 changed
lines too: Enter goes to the next match and Shift+Enter to the one before,
a match in another file selects it and unfolds the lines around the match,
and Escape closes the bar, then the view. A binary file, an untracked file
over 1 MiB and a file with over 3,000 changed lines show a line about
themselves instead; the last has a button to show its diff anyway.

Staging, next to Branch and This turn in the header, is for committing
part of an agent's work. It lists the uncommitted files in two groups:
Unstaged, the work tree against the index, with untracked files at the
end, and Staged, the index against HEAD. A file staged in part shows in
both. s stages the hunk the selected line is in, or the next one below
it, so pressing s again moves down the file; u unstages a staged file's
hunk. Shift+S and Shift+U, the Stage file and Unstage file buttons, and
the checkbox in the file list do the whole file. Each hunk's header has a
Stage hunk or Unstage hunk button too. A hunk goes in through
`git apply --cached` (with `-R` to unstage) and a whole file through
`git add` or `git restore --staged`; the list reads again after each.
Untracked, added, deleted, renamed and binary files, and files over 3,000
changed lines, stage whole. A file a merge left in conflict heads Unstaged;
staging it, once you have resolved it, marks it resolved.

Commit, last in the header, shows one commit of the branch at a time,
against its parent: the newest first, then `]` and the › button step to
an older one and `[` and ‹ back. The header names the commit and where it
sits, such as "89d53bb Tune the limiter · 1 of 2". Marks made there are
kept apart from the branch's.

The Split button over a file's diff puts the old file on the left and the
new one on the right, each deleted line beside the added line it became.
It needs a diff at least 900 dp wide; a narrower one stays unified until
there is room again. In both layouts the words that changed inside a
deleted or added line get a stronger tint than the rest of the line. Lines
over 256 words keep the line tint alone.

Click a line number, or press c on the selected lines, to comment;
Shift+click a second line number to comment on the lines between. Enter
saves the comment under its last line. "Send N comments to claude" types
every pending comment into the tab's agent as one prompt: a line saying what
it is, then each comment's file:line, the lines it is on quoted with their
diff marks, and its text. It goes in as a bracketed paste followed by Enter,
the way the phone's replies do. An agent that is working, asking permission
or showing a plan gets it when it next waits for input; the comments read
Queued until then, and Sent after. Comments still queued when the agent's pane
closes go back to pending. A sent comment goes away once the agent changes its
lines.

Mark reviewed checks a file off in the list and folds its diff, with a
Show the diff button to open it again. pitwall remembers the mark per
worktree and per change, in `gui.json` in the state directory, so the mark
and the fold last across restarts, and a file the agent changes again
comes back unchecked and unfolded. Discard changes, after a dialog,
puts the file back as it is at the merge base with `git restore`, on disk
and staged, or deletes an untracked file. The header shows the branch, its
base and the totals, Create pull request, and Open in pager, which runs the
same diff through `git diff` in your pager in a new pane: `$GIT_PAGER`, else
`core.pager`, else delta when it is installed, else `less -R`. Press q to
close it. The palette's Open diff in pager does the same. With `pitwall
--host`, the worktree is on the host, so View diff opens the pager there.

The base is the button next to the branch in the header, such as "into
main". Click it or press b for the list of bases: the default branch, the
branch the worktree was made from with `pitwall worktree new --from`, the
branch the tab's pull request merges into, and the other local branches.
Type to filter it, pick with the arrows and Enter or a click, and Esc closes
it. Pick the branch a stacked branch was made from, and the view shows only
the stacked branch's own commits. The pick is per tab, kept in `gui.json`,
and the Branch scope's diff and totals, Discard changes, Open in pager and
Create pull request's `--base` all use it. Pick the default branch to go
back. A pick holds while the tab stays on the branch it was made on, and the
view drops it, with a line saying so, once that base branch is deleted. The sidebar's stats still count from the
default branch. A new branch made from another, with `pitwall worktree new
--from <branch>` or the New worktree tab dialog, records it in its git config
as `branch.<name>.pitwall-base`; that is how the list knows it.
To stage hunks there, the palette's Stage hunks in terminal runs
`git add -p` and then `git reset -p`, to take a hunk back, in a new pane in
the tab's worktree; q ends either one.
Create pull request opens a tab in the tab's folder that runs
`git push -u origin HEAD` when the branch has no upstream, then
`gh pr create --fill`, so you see both commands and answer gh's questions
there; the tab stays when gh exits, with the pull request's link. It never
force-pushes. The menu greys the entry out and says why when gh is not
installed, the tab is on the default branch, or the branch has no commits
ahead of it. Create pull request and Open diff in pager have no key by
default; set `create_pr` or `diff_pager` under `[keys]` to give them one,
and `stage_terminal` for Stage hunks in terminal.

Second opinion has another agent review the tab's changes and send its
findings to the tab's agent. The tab's "…" menu has it as Second opinion
from Codex for a Claude Code tab and from Claude Code for a Codex tab, and
offers both for any other agent. The review view's Second opinion button,
the command palette and `pitwall review [tab] [--agent claude|codex]` pick
the same reviewer, Claude Code for another agent, unless `--agent` names
one. pitwall splits the tab and starts the reviewer beside the tab's agent,
in its folder, read only: Claude Code with `--permission-mode plan`, Codex
with `-s read-only`. Its prompt is one line pointing at a file in the state
directory, `reviews/<pane>.md`, which asks it to review the branch against
its base and the uncommitted and untracked changes, to change nothing, and
to end with a summary that gives each finding a severity (blocker, major,
minor or nit), a `path:line` and a fix. When the reviewer's first turn
ends, pitwall queues that reply for the tab's agent, as `pitwall send`
does, under one line asking it to check each blocker and major against the
code before changing anything and to say which findings it dropped and
why. That is the only round: the reviewer's pane stays open for you to
read, and its later replies stay there. Close it as any pane. A reviewer
that asks permission shows Approval like any agent; pitwall never answers
it. The entry is greyed out with the reason when the tab runs no agent,
its agent reports nothing through hooks, or the reviewer's CLI is not on
PATH, and it shows only for a tab in a git repository. A daemon restart
before the reviewer finishes drops the hand-off. Second opinion has no key
by default; set `second_opinion` under `[keys]` to give it one.

When an agent with hooks gets a prompt, the daemon snapshots the tab's
files: everything on disk, untracked files included and ignored ones left
out, as a commit object under `refs/pitwall/turns/<tab>/<n>`. It builds the
snapshot with an index of its own, so your index, stash, branches and HEAD
stay as they are. A tab keeps its last 20 snapshots, and closing the tab
deletes them. Once a tab has one, the review view's header has Branch and
This turn. Branch is the diff above. This turn is what changed on disk since
the latest turn started, and the file list and totals follow it. It is read
again when you switch to it, when the agent changes state and when a new
turn starts, not every few seconds, since each read snapshots the files. The
view opens on This turn when the agent finished its turn. The prompt's hook
waits up to 2 seconds for the snapshot, so the turn's first edits stay out
of it. Agents without hooks get no snapshots, so their tabs have no This
turn.

Undo turn, in This turn, asks first, naming the file count, then puts the
files back as they were when the turn started: it deletes the files the
turn added and brings back the ones it changed or deleted. It writes files
only, never the index, HEAD or a commit. Once HEAD moved since the turn
started, for example because the agent committed, Undo turn is hidden and
the line under the header says why. Before it restores, Undo turn
snapshots the files again, so Redo turn brings the turn back. Redo turn
shows until you change a file or the next turn starts, and refuses if a
file changed since the undo. Undo turn also refuses, changing nothing, when
the turn changed a `.gitignore` and files would be deleted, since a file it
ignored before can look new, and when a file no snapshot has, such as an
ignored one, is in the way of a file it would write back. This turn has no
Discard changes; Undo turn is its way back.

Once the branch has a pull request, its row shows a chip with the number,
green while open, grey as a draft, purple once merged and red when closed.
On an open one, a dot before the number is CI: yellow while checks run,
green when they pass, red when one failed, and a check or a red diff glyph
after it is the review: approved, or changes requested. Once nothing stops
a merge, a green Ready replaces the review, and Merge PR in the menu says
ready. The hover card says why an open pull request cannot merge yet, the
first that applies: it conflicts with the base branch, checks failed (by
name), changes were requested (by whom, and "awaiting re-review" when the
review is older than the last commit), checks still run, or it is a draft,
has no approving review or is blocked by branch protection. Under that it
lists the checks by name. Click the chip to open the pull request in your
browser.
The daemon reads each GitHub repository's open pull requests through `gh api`
REST requests. Worktrees with the same base repository share one list, including
all pages past 100 pull requests. The base repository comes from `gh`'s resolved
remote, then `upstream`, then `origin`, or another GitHub remote. Each branch
matches its push repository and local branch name. With `push.default` set to
`upstream` or `tracking`, it uses the configured upstream branch name instead.
Fork checkouts made with `gh pr checkout` also match a configured
`refs/pull/<number>/head`.

The daemon schedules open branches every minute and branches without a pull
request every five minutes. An unfocused window makes these waits five times
longer. The shared list refreshes at most once a minute while a tracked pull
request has unfinished checks, or every five minutes when all tracked checks
are finished. A completed `gh` command requests an immediate list and checks
refresh for its branch.

Each URL keeps an ETag; unchanged responses return 304 and do not consume
GitHub's primary rate limit. Pull request details refresh when their timestamp,
head commit or base branch changes, or mergeability is unknown. One conditional
base-ref request per repository and base branch detects base changes without
re-reading every pull request after unrelated pushes. Finished checks revalidate
every five minutes; unfinished checks revalidate on each branch poll. Bodies
cached for an old head commit are discarded when the head changes.

Reviews refresh when the pull request's `updated_at` changes. GitHub's exact
review decision needs one small GraphQL query at that timestamp change; routine
polls reuse its answer. If GraphQL is unavailable, REST status still updates and
the aggregate review chip stays empty until the next timestamp change. A pull
request that leaves the open list gets one branch lookup for its closed or
merged state. A merged pull request waits 24 hours unless a branch change or a
completed `gh` command asks sooner.
Below 20% of the REST budget, polling intervals become five times longer.
At zero, requests pause until the reset time from GitHub's response headers.
The daemon logs each budget mode change once. It never asks you to
log in: without `gh`, or logged out, the row shows nothing. When `origin`
is not on GitHub, such as GitLab, Gitea or Forgejo, and the branch has
commits pushed there, the "…" menu has Open compare page in place of
Create pull request. It opens the host's page to compare the branch with
the default branch and open a pull request from it: `/-/compare/` on a
host whose name has `gitlab` in it, `/compare/` on any other.

The "…" menu and the command palette then have Open PR, Merge PR and, when
a check failed, Re-run failed checks in place of Create pull request.
Merge PR asks first and, with failed checks, asks again; it runs
`gh pr merge --squash` in a new tab, or `--merge` or `--rebase` per
`merge_method` under `[git]`. Re-run failed checks runs
`gh run rerun --failed` on the branch's latest failed run, in a tab too.

Merge when green, under Merge PR in the "…" menu and in the command
palette, has the daemon merge the tab's pull request once its checks pass,
with the window closed too. It is off for every new or reopened tab, and
stays on through a daemon restart. While it is on, the menu entry is
checked, the tab's row has a green merge mark, and the hover card says what
it waits for. `merge_when_green` under `[keys]` gives it a key.

It merges when all of this holds for the last commit:

- Every check has finished, none failed or was cancelled, and each check
  the base branch requires is there. A pull request with no checks waits.
- The pull request is open, not a draft, and has no conflicts and no
  requested changes.
- Review threads are resolved, when the base branch requires that.
- GitHub says the base branch's rules allow the merge.
- No review in the tab sent the work back since, and no stage of its chain
  still has to run.

When pitwall cannot read one of these, it waits. It waits too for a base
branch with a merge queue, and for a pull request with more than 100
checks, threads or reviews.

Waiting costs no GitHub requests of its own: the daemon goes by the pull
request state it already polls. Once that looks ready, it asks GitHub once
more, then runs `gh pr merge` with `merge_method` and
`--match-head-commit`, so a commit pushed in between fails the merge. If
that last answer is not settled, such as a check that started again, it asks
again after a minute, then less often, up to every 30 minutes. When GitHub's
rate limit is used up, it asks again 15 minutes later, or once the poll's own
pause ends. If the answer
is a plain no, such as an unresolved thread, it asks again when the polled
pull request or your `[git]` settings change, or a `gh` command ends in the
tab. After you resolve a
thread in the browser, turn the switch off and on to have it look at once.

A new commit keeps the switch on and waits for that commit's checks.
pitwall tries each commit once. If GitHub refuses the merge, the switch
turns off, the row shows a red mark, and the hover card has GitHub's reason.
Turning it on again is a new try. It also turns off when the pull request
closes, its base branch changes, or the tab moves to another branch.
**Clear merge alert** in the same menu removes the mark and the reason.

Nothing merges after a review sent the work back. The start of a
[fix round](#fix-rounds) with `pitwall fleet fix`, or a `FIX` verdict from a
reviewer [stage](#stages) in the tab, holds the switch: it stays on, and the
tab says "a review sent this back; waits for a review to pass". A new push does
not end the hold, and neither does a daemon restart or a review without a
readable verdict. Two things do: a reviewer stage in the same tab that ends with
`SHIP` and `DONE`, or you turning the switch off and on again. A worker without
a reviewer stage needs the second. An agent split beside the reviewer can hold
the merge but not release it. A review counts only while the switch is on,
so turning it on later starts without a hold. `pitwall fleet fix` is refused
while pitwall is merging that pull request.

In a chain of stages the switch also waits until the last one has ended with
`DONE`. If a stage is stuck, turning the switch off and on does not help: merge
the pull request by hand.

A respawn or a fix round in an open tab leaves the switch on or off, as it
was. A fix round that opens a closed tab again leaves it off, and the
row says so when it was on. A [local-only](#local-only-work) worker has no
pull request, so its switch cannot be turned on until someone opens one for
its branch.

Only you can turn it on, from a pitwall window or your phone. The daemon
refuses the CLI, and any window started from a pane, a chat or an agent, so
start the window from your desktop. A phone counts once you pair it from
Settings, Phone, or with `pitwall remote pair` in a terminal outside pitwall:
one paired from a pane, or let in by its Tailscale login alone, can only turn
it off. Anyone can turn it off. Like the guard,
this is a seatbelt and not a sandbox: an agent runs as your user, so one
that sets out to can leave its process tree or run `gh pr merge` itself.

By default it never bypasses a branch rule, so a pull request that needs an
approval waits for one. If you are the only author, nobody can give it. For
that case turn on **Merge without approval** in Settings, Agents, Pull
requests, or set `merge_bypass_approval = true` under `[git]`. It applies to
every tab whose switch is on. When a missing approval is all that blocks the
merge, pitwall adds `--admin`. It first checks every other rule of the base
branch itself, and waits at one it does not know. Then it asks GitHub about
each ruleset that wants the approval, one request each, and goes on only when
your account may bypass all of them, always or for pull requests only. A
ruleset you cannot bypass does not stop it when it wants no approval. Classic
branch protection has to let administrators bypass it. A failed, missing or
running check in that last answer is never bypassed. GitHub has no way to
bypass only the approval, so a check that restarts, or a review that asks for
changes, in the moment between that answer and the merge does not stop it.
Leave it off where someone else has to
review your code.

Two more entries hand the pull request's problems to the tab's agent.
Send failures to agent shows when a check failed. It asks `gh pr checks`
which checks failed, reads the last 150 lines of each GitHub Actions job's
failed steps with `gh run view --job <id> --log-failed`, and sends one
prompt: each failed check with its link, the end of each log, and "Fix
these and push." It names the first 20 failed checks and counts the rest.
A check from another CI, such as Jenkins, goes in by name and link only,
and a job whose log `gh` cannot read says "log unavailable" with the
reason. Logs are cut from the top, and the prompt never passes 30 KB.
Send review comments to agent asks GitHub for every unresolved review
thread and sends each one's file, line and comments, plus the text of
each reviewer's change request that still stands: a later approval lifts
it, a comment does not. It is in the menu for any open pull
request, since pitwall only learns about unresolved threads when you ask.
The hover card also shows Send failures to agent when a check failed, and
Send review comments to agent when a reviewer requested changes. Both
fetch in the background, then type the prompt into the tab's agent as the
review view sends comments: at once when the agent waits for input, else
when it next does. An agent holds one such prompt at a time: while one
waits, another is dropped and a notice says so. A notice says whether it
went or waits, and when `gh` cannot list the checks or the review, its
error shows at the top of the panes until you close it. They need
`gh` and an agent in the tab, and are off in a window opened with
`--host`. Neither has a key by default; set `send_failures` or
`send_review` under `[keys]` to give them one.
When the pull request has merged, the row says Merged and its hover buttons
add Archive, which closes the tab and, for a worktree pitwall made, removes
the worktree and deletes the branch, as Delete does with its box ticked.
Set `archive_on_merge = true` under `[git]` to archive a merged worktree
tab without the click. If another tab uses its folder or a subfolder,
archiving refuses and shows a notice naming that tab. After closing the
other tab, archive manually; closing it does not retry the automatic archive.
Teardown does not run when archiving refuses a shared folder.

In Settings, Agents, Pull requests, turn on **Send CI failures automatically**
or **Send requested changes automatically**. Both are off by default. The
config keys under `[git]` are `send_failures_on_fail` and
`send_review_on_request`. The older `auto_send_failures` key still works;
an explicit `send_failures_on_fail` takes precedence.

The daemon sends failed checks once per head commit, only once GitHub
reports the commit the tab has checked out. After an earlier failure was
sent to a pane, once every check on that pull request passes, pitwall sends
the pane one short note that CI is green. When the tab's pull request
merges or closes, pitwall sends one short note saying which, unless
`archive_on_merge` is already archiving the worktree tab. Green, merge and
close notes follow the same `send_failures_on_fail` (or `auto_send_failures`)
setting and go once per event without repeating on later polls; a green
check with no earlier failure sends nothing. Requested changes go once per
review, so pushing a new commit does not resend the same review. Failed
checks and reviews use the same fetch and prompt formatting as the manual
commands. A tab without an agent gets nothing. A busy agent holds at most
one CI failure or review prompt until it waits for input. A delivery notice
says "Sent CI failures to <agent>" or "Sent review comments to <agent>".
Failed or empty fetches can retry at the next poll. These sends also work
with the window closed. The daemon keeps its deduplication history in
memory, so a restart allows another send. A fleet worker with escalation
on gets failures for at most two distinct failing commits. After that, an
open pull request that fails on a new commit escalates it, as described
under [Fleet mode](#fleet-mode).
<img src="media/conflict.webp" alt="The hover card of the Retry failed webhooks tab: pull request #217 open with review required, build passed and test running, a red warning that it conflicts with the rate limiting tab in src/server/router.ts and which to merge first, its ports and the command it asks to run" width="600">

Agents in worktrees of one repository can edit the same files without
knowing it. When two tabs on different branches of the same repository
change a file in common, committed or not, and one of them has an open
pull request, the other's row gets a warning triangle after its diff stats
(both rows, when both have one): amber when they only touch the same files,
red when merging their commits would conflict (`git merge-tree`, which
leaves the work trees alone). Overlaps between branches with no open pull
request, such as a fleet of agents still at work, show only in the hover
card.
Uncommitted changes count as touching, never as a conflict. The hover card
lists every overlap: it names the other tab, lists the files with the
conflicting ones first in red, and suggests which branch to merge first: the
one with fewer conflicting files, else the one not behind the default
branch, else the smaller one. Click a file in the card to open that tab's
review view on it. The first time two tabs share a file while one of them has an open pull request, a notice says so, such as
"billing and acme-api both edit src/server/router.ts"; it comes back only for
a new file or a new conflict. pitwall checks when it refreshes the branch
stats, at most every 30 seconds, and only while tabs sit on two or more
branches. Set `conflict_radar = false` under `[git]` to turn it off. In
[Fleet mode](#fleet-mode), an orchestrator also hears of conflicts between
its workers before any pull request opens.

A soft green broadcast mark under a tab's agent icon means you can drive
that agent from another device: Claude Code with `/remote-control` on.
pitwall reads it from Claude Code's own session files
(`~/.claude/sessions/<pid>.json`) about once a second. Turn it off under
Appearance in Settings, or with `remote_control = false` under
`[appearance]`.

Under the tabs, a line shows the agent's model, the tokens its session used
and how full its context window is, with a small meter that turns yellow at
80% and red at 95%. Flow's Session section splits the tokens into input,
output, cache read and cache write, by model when the session used several,
subagents included. A tab's hover card shows the same line for its agents.
The counts come from the agent's session file: Claude Code's message usage,
each message counted once, Codex's token counts, pi's and Gemini CLI's
message usage, and agy's per-step tokens from `transcript_full.jsonl`.
pitwall skips agy's `transcript.jsonl` and `chunks/` copies, which repeat
the same steps. When agy writes a step again under the same
`step_index`, the live reader updates that step's tokens instead of adding
them twice. When agy's Stop all ends its subagents, the live panel
ends their pending calls too. A file over 8 MiB is read from its last 8 MiB, so its counts
end in "+". Cost in dollars is off, since a subscription does not bill per
token; set `show_cost = true` under `[usage]` or use the switch under Agents
in the settings page to add an estimate of what the tokens would cost at the
API's list prices, such as `412k tokens · ~$3.20`. The hover card adds "at
API prices", and Flow's Session section names the prices' date. pitwall
carries a dated price table for Claude and OpenAI models, Claude's fast mode
included; a model missing from it, such as Gemini or Claude Haiku 5.5, shows
tokens and no cost.

<img src="media/cost.webp" alt="Settings, Usage, Cost: the 30-day total split between Claude Code and Codex, and a daily cost chart" width="640">

Settings, Usage adds up every Claude Code, Codex, pi, Gemini CLI and Antigravity (agy)
session on the machine over the last 7, 30 or 90 days: the total cost and each agent's
share, a daily cost chart, cached and uncached input, output, what cache
reads saved against the full input price, and a table by model or by day.
It reads `~/.claude/projects`, `~/.codex/sessions`, pi's `sessions`
directory, Gemini CLI's `~/.gemini/tmp` and agy's `transcript_full.jsonl`
files under `~/.gemini/antigravity-cli`. It skips files last written more
than 36 hours before the window starts, and counts only records inside the
window. A file that is still the same file (same inode, same agent) and
whose size and modification time have not changed keeps its cached counts.
If that same file only grew, the scan reads on from where it last stopped,
except agy's: agy can rewrite earlier steps, so a changed agy transcript is
read again from the start. A replaced or truncated file is read again
whole. A call that Claude Code repeats in a
subagent's or a resumed session's file counts once. Models without a list
price show as Unpriced and add tokens but no cost. An agy model id with an
effort suffix, such as `claude-opus-5-5-high`, prices as its base model, so
Claude models run through agy price as Claude.

Above the costs, Limits shows how much of each plan limit Claude Code and
Codex last reported using: a bar per window (5-hour and weekly), when it
resets, how long ago the agent reported it, and, at the pace of the window
so far, when it would reach 100% if that is before the reset. A window
whose reset time has passed shows 0% until the agent reports again. Codex
logs its limits in its session files; pitwall reads the last 8 days of them
every minute. Claude Code reports its limits only to its status line, so
the Set up button there opens the hooks dialog with pitwall's status line
ticked (see [Hooks](hooks.md#plan-limits)). pitwall never asks Anthropic or
OpenAI for them. Antigravity's quota groups come from `agy usage --json`,
which pitwall runs every 5 minutes and when Usage opens: a row per group,
with the group's description when agy gives one, and a bar per window. A
failed read keeps the last good result, and so does a read that finds no
`agy` on `PATH`. Until one read succeeds, the Antigravity row says Quota
unknown. When a window reaches 90%, a notice at the top of the
panes says so once, such as "Claude 5-hour window at 90%, resets 16:40".
Set `limits_in_sidebar = true` under `[usage]`, or use the switch under
Limits, to show each agent's fullest window at the bottom of the sidebar,
yellow from 80% and red from 95%.

Selecting text with the mouse copies it to the clipboard, as zellij and Warp
do, and a small "Copied 42 characters" notice shows at the bottom of the panes.
Drag to select, double-click a word, triple-click a line (the whole line
the program printed, across the rows it wrapped onto), Alt+drag a block, or
hold Shift when a program owns the mouse. Shift+click extends an existing
selection from its anchor, keeping character, word or line mode. Drag past the
top or bottom of the
pane to scroll it, faster the further you go, so one selection can take any
amount of history. A selection stays on its text while new output scrolls
it, and goes when that text leaves the history or the pane is resized. Copy
mode selects with the keyboard; see [keys](keys.md). To turn copying on
select off, set `copy_on_select = false` under `[terminal]` in
config.toml or use the switch under Terminal in the settings page; Ctrl+Shift+C
still copies.

Links in panes are underlined, both URLs in the text and OSC 8 hyperlinks.
Ctrl+click one (Cmd+click on macOS) to open it in your browser, even inside
Claude Code or Codex. Paths to files are links too. Markdown files (`.md`,
`.markdown`) open in the [markdown reader](#markdown-reader) and other text
files in the [file viewer](#file-viewer). A path that is not markdown gets
its underline once you hold Ctrl over it.
Set `links = false` under `[terminal]` to turn this off.

In a pane running Claude Code, Codex or Antigravity, Ctrl+V and the paste key
(Ctrl+Shift+V, Cmd+V on macOS) both paste whatever is on the clipboard.
Text goes in as a bracketed paste. When the clipboard holds an image,
pitwall reads it with `wl-paste` on Wayland, `xclip` on X11, `osascript`
on macOS or PowerShell on Windows. On Linux, install `wl-clipboard` or
`xclip` for your display server. The daemon saves the image in a private
`paste/<tab-id>` folder under pitwall's state directory and the window
pastes its quoted path. Claude Code, Codex and Antigravity attach the file as an image,
so this works for a tab on another host, where the agent cannot read your clipboard.
Images may be up to 20 MiB and stay available until the tab closes, including
when you close and reopen the window. Closing the tab removes its saved
images. A plain shell ignores clipboard images. Ctrl+V in other programs
still reaches the program as a key, so Vim's block select and the shell's
quoted insert work as before.

Drop image files from your file manager onto a pane to paste their quoted
paths. The drop goes to the pane under the pointer, even when another pane
has keyboard focus. Spaces and quotes in file names stay part of the path.
A plain shell also receives dropped file paths. Dropped source files are
left in place when the tab closes.

In a `pitwall --host` window, clipboard images and files dropped onto an
agent pane are sent to the host and saved under its state directory, then
the agent receives the host's path. Files dropped onto a remote shell paste
the local path; transfer those files yourself before using that path on the
host. A missing clipboard tool, failed upload or old daemon shows an error
under the pane and pastes nothing.

Programs can set the clipboard with OSC 52, the way Neovim, tmux and Helix
copy, also over ssh: `printf '\e]52;c;%s\a' "$(printf hi | base64)"` puts
"hi" on it. A write may hold up to 1 MB of text. Programs can never read
the clipboard this way: pitwall leaves OSC 52 read requests unanswered, so a
program cannot see what you copied elsewhere. Set `osc52 = "off"` under
`[terminal]` to ignore the writes. A write from a pane on another machine
asks first, see [Remote hosts](remote.md).

Panes show images that programs print with the kitty graphics protocol,
such as `kitten icat`, `chafa`, `timg` and agents that preview a
screenshot. Try it with a PNG file:

```sh
printf '\e_Ga=T,f=100;%s\e\\' "$(base64 -w0 picture.png)"; echo
```

An image sits on the cells it was placed on and scrolls with them into the
history; clearing the screen (`clear`) or the program's delete command
removes it. Each pane keeps up to 64 MB of decoded images and all panes
together 256 MB; past that the oldest go. pitwall takes images sent in the
escape sequence itself, in chunks or whole, as PNG, RGB or RGBA, zlib
compressed or not. It refuses a program's request to read an image from a
file, a temporary file or shared memory, because a program in a pane must
not make the daemon read paths for it; programs that ask first, as
`kitten icat` does, then send the image in the sequence. pitwall does not
do animation, Unicode placeholders, relative placements or images under
the text (negative z-index), and images on the alt screen stay where they
were placed when the program scrolls. The web protocol carries no pane
screens, so it has no images either. Set `graphics = "off"` under
`[terminal]` to turn images off for new panes: pitwall then answers
graphics queries as a terminal without images does, so programs print
text instead.

#### Shell integration

Ctrl+Shift+Up and Ctrl+Shift+Down scroll the pane back and forward to the
previous and next shell prompt, putting it at the top of the pane; past the
last prompt the pane is back at the live screen. This needs a shell that
marks its prompts with OSC 133 (shell integration). fish 4.0 and later
mark them on their own. For zsh, add to `~/.zshrc`:

```zsh
_pitwall_precmd() { print -Pn '\e]133;D;%?\a\e]133;A\a' }
_pitwall_preexec() { print -n '\e]133;C\a' }
autoload -Uz add-zsh-hook
add-zsh-hook precmd _pitwall_precmd
add-zsh-hook preexec _pitwall_preexec
PS1+=$'%{\e]133;B\a%}'
```

For bash 4.4 or later, add to `~/.bashrc`, after anything that sets `PS1`:

```bash
PROMPT_COMMAND='printf "\e]133;D;%s\a\e]133;A\a" "$?"'${PROMPT_COMMAND:+;$PROMPT_COMMAND}
PS1+='\[\e]133;B\a\]'
PS0='\e]133;C\a'
```

Only the prompt start (`133;A`) is needed to jump; pitwall keeps the
other marks on their rows too. The keys are `prev_prompt` and
`next_prompt` in config.toml. Without prompt marks, a jump opens the
[browser's shell integration help](#command-scrollback-browser).

### Council

A council puts one question from an agent tab to several agents at once.
The seats are the `[[agents.preset]]` names in `[council] seats`, two to
five (see [config.md](config.md#council)). Each seat answers on its own,
then reads the other answers and rebuts once, and the chair writes one
verdict that goes back to the tab's agent, as Second opinion's review does.
`pitwall council [tab] "question"` convenes one; `--diff` gives the seats
the branch's changes, `--file path` a file (repeat it for more), and
`--since 30m` the tab agent's conversation from that long ago.

pitwall writes the brief to `council/<pane>.md` in the state directory:
the question, the context you picked and the rules. Seats change nothing,
start no other agents and end their reply with `Position:` and a few words
naming their answer, the same words as another seat's when they agree.
Each seat starts in its own pane of the tab, in the tab's folder, read
only: Claude Code with `--permission-mode plan`, Codex with `-s read-only`,
Antigravity with `--mode plan`. No layout shows these panes; `pitwall council [tab] --json` prints each
seat's pane id for `pitwall read @<id> --screen`. Antigravity's plan mode asks before each
file read and command, so an Antigravity seat waits on you more often than
the others; it shows Approval like any agent, and pitwall never answers
it.

When every seat's first turn has ended, pitwall writes all the answers to
`council/<pane>.round2.md` and sends each seat a line pointing at it. Each
seat starts its rebuttal with `Replying to:` and the seats it answers, and
ends with its final `Position:`. With `[council] rounds = 1` or
`--rounds 1` there is no rebuttal. Then the chair, `[council] chair` or the
first seat, reads both rounds from `council/<pane>.verdict.md` and writes
the verdict: `Agreed:` points, a `Split:` point per disagreement with each
seat's vote and reason, and `Next:` one line. pitwall parses it and keeps the
chair's whole reply; a reply in another form keeps only the text.

With `[council] send_verdict` on, the default, pitwall queues the verdict
for the tab's agent under one line naming the agreed and split counts and
asking it to check each point against the code first and say which it
drops and why. Off, the verdict waits until
`pitwall council [tab] --send` sends it. The tab's agent keeps working while
the council sits. `pitwall council [tab] --stop` stops a council that still
sits and closes the seats' panes; the last council stays readable with
`--json` until the next one on that tab.

A seat sits out when a usage window of its agent is at or past
`[council] sit_out_at`, 85% by default, the check auto routing makes, or
when its CLI is not on PATH or has no read-only mode pitwall knows. A
council needs two seats that can start, so it refuses with each seat's
reason below that, and when the tab runs no agent or a council already
sits there. A seat whose pane exits or whose turn fails leaves the council; if
the chair fails before chairing starts the next active seat chairs, and if the
chair fails (its pane exits or closes, or its turn errors) while writing the
verdict the council ends with no verdict, keeps the completed rounds, shows the
failure reason on the chair's row, and offers Ask again. A daemon restart drops
the council and its seats' panes. Council has no key by default; set `council`
under `[keys]` to give it one.

In the window, the side panel always lists the Council tab after Crew on
every agent tab, whether or not a council has sat. Clicking it opens
Convene with the question filled from the last sentence of the agent's
reply that asks something and the caret in the question field, so you can
type and press Ctrl+Enter to convene; it also lists the context chips, the
seats with each one's weekly limit, and the rounds. When a council cannot
start on that tab, Convene shows the reason in place of the Convene
button, with a Set up seats button when fewer than two seats are
configured. Once a council starts, the tab shows the question capped to two
lines (with Show all), a four-step progress bar (Answers, Rebuttals,
Verdict, Queued) with the elapsed clock, the positions board, a tally line,
the Verdict card once the chair begins, and the replies newest first; once
the verdict is in, its card moves above the board so Copy and Send stay in
view without scrolling. While a seat works, its board cell turns a spinner
in the seat's color (or a still colored dot under reduce_motion) beside
what it is doing (Reading and the base name of a file read from its session
file, Searching, Thinking, Writing, or Starting), showing a cell timer only
when it differs from the step clock; clicking a working cell peeks at its
pane, as Space does. When a seat finishes a round, its position lands as a
neutral-hued chip (with a yellow moved mark in round 2 if it changed), and
clicking that cell opens its reply and scrolls to it. Sat-out, failed, and
stopped seats stay on the board with their reason, and missed rounds say
Skipped. Collapsed replies keep one line with inline code spans and Show
all at the end, Show all renders full Markdown, and a writing seat shows
its newest words with a blinking cursor only after real text arrives. The
Verdict card streams the chair's words, renders Markdown when opened, and
holds Copy and where the verdict was queued (or Send when held, and Ask
again if the chair failed); a stopped or finished council's footer shows
Close to return to Convene, and switching tabs keeps what is open in each
tab's Council view.
The tab's "…" menu has Ask the council under Second opinion, greyed out
with the reason when no council can start, and so does a selection in a
chat reply. While a council sits, the tab's row shows a Council chip with
how many seats have answered the round, and the chat bar turns a spinner
beside each seat's current state (including sat-out seats) and the elapsed
clock; once the verdict is in, the chat bar adds an × button to dismiss it
until a new council starts on that tab.

Settings, Council picks the seats from your agent presets, the chair, the
rounds, whether the verdict goes to the agent by itself, and the usage
percent at which a seat sits out.

<img src="media/council-dark.webp" alt="The Council tab's three views, dark theme: Ask the council with the question, context chips, three seats (Fable, Astra, Neon) with their weekly limits and the rounds; Rebuttals in round 2 with the phase bar, position table showing Sol moved to Postgres row while Neon writes, and recent replies; Verdict queued for Claude with Fable's verdict card, Copy button and the final 3-of-3 board" width="900">
<img src="media/council-light.webp" alt="The same three Council views in the light theme" width="900">

<img src="media/council-sitting-dark.webp" alt="The window while a council sits: the tab's row shows a Council 0/2 chip, the chat bar lists each seat's state and elapsed time, and the Council panel shows round 1 of 2 with Sage and Quill thinking and Sol sat out" width="900">

<img src="media/council-settings-dark.webp" alt="Settings, Council: three seats in order, the chair, rounds, send the verdict and sit out at 85 percent" width="640">

### Parliament

A parliament is the council's second mode. It takes the same `[council]`
seats and gives each one a role instead of the same question. It is off
until you turn it on, in Settings under Council or with `enabled = true`
under `[parliament]` (see [config.md](config.md#parliament)). Then Convene
offers Council and Parliament, and `pitwall council --parliament "question"`
starts one. It needs seats on at least two different models. Two versions of
one model, such as two Opus presets, count as one.

A run goes through these steps:

1. The Convenor reads the question and writes down what an answer must do.
2. The openings: a Sponsor proposes, an Alternative proposes another way, the
   Opposition argues against, and a Failure analyst looks for what breaks. A
   deep run adds a Researcher and a Pragmatist. Nobody sees another opening.
3. The Clerk lists what the openings disagree on, without their names.
4. A Verifier checks a disputed fact, and pitwall reads the cited lines
   itself. A citation that does not match its file counts for nothing.
5. What is still open gets a short debate, one reply from each side a round.
6. The Speaker rules: it chooses one option, combines options, rejects them
   all, asks you a question or says there is no safe ruling. pitwall refuses
   a ruling that breaks a required point or leaves a blocking objection
   without an answer. It reads a close call a second time in another order.

| Depth      | Openings | Fact checks | Debate rounds | Agent turns | Time   |
| ---------- | -------- | ----------- | ------------- | ----------- | ------ |
| `quick`    | 2        | 0           | 0             | at most 7   | 20 min |
| `standard` | 4        | 1           | 1             | at most 12  | 40 min |
| `deep`     | 6        | 2           | 2             | at most 18  | 60 min |

`auto`, the default, picks one by how complex, costly and uncertain the
question is. Every turn is a new read-only session of a seat's agent, so a
run costs that many turns of your plans. pitwall does not know what a turn
costs in money and caps only turns, rounds and time. No role counts votes.

The Council tab shows each role's progress, and under it the question as
read, the proposals, objections, disputes and evidence. Click a working role
to see its session. The seat behind each role shows only once the run is
over. The ruling comes with the strongest objection and what became of it,
the options not chosen, and the limits of the run, such as a seat that took
two roles. `[council] send_verdict` sends or holds the ruling as it does a
verdict. A ruling that asks you something is always held: Answer it opens
Convene with the last ruling picked, and `--follow-up` does the same.

From the command line, `--depth` sets the depth, `--pin speaker=Opus` holds a
seat to a role, and `--role researcher` asks for an opening the depth leaves
out. `--stop`, `--send` and `--json` work as they do for a council.

The roles keep their work apart because their instructions say so. Each one
runs in the tab's folder with the agent's own read-only mode, and nothing
stops it from reading other files there. pitwall cannot check web pages, so a
web link stays unverified. The last run of each tab is kept in `parliament/`
in the state directory. A run survives a daemon restart, and a turn the
restart cut off starts again if turns are left.

### Picture in picture

Picture in picture keeps one pane in view while you work in another tab.
Right-click a tab and choose **Picture in picture**, or press
`picture_in_picture`, which no preset binds; the command palette lists it
too. The tab's focused pane then shows as a small card in the bottom right
corner of the pane area, live but read only: typing and scrolling still go
to the pane you are in. The card's header shows the tab's name, the pane's
agent and its status glyph, as the sidebar does.

Drag the card to move it to another corner. Click it to go to its tab,
where the pane shows in full and the card hides until you leave. The ×,
**Close picture in picture** in the tab's menu, or the key again in that
pane closes it. Pinning another pane replaces it, and closing the pane
closes the card. The card belongs to the window: it is not saved, and
another window does not show it.

The card shows the pane's live screen even when its tab is scrolled back
in history; the tab keeps its place in the scrollback for when you go back.
A pane too wide or too tall for the card shows its left part and its rows
down to the cursor or the last line of text, whichever is lower, where an
agent's prompt is.

### Peek

Peek looks at another tab without leaving yours. The tab's focused pane
shows in a card over the tab you are on, 80% of the window's width and
height, and the rest of the window dims. Unlike picture in picture, the
pane takes the keyboard and the mouse: scroll it, select in it, answer a
permission prompt or type "go on". `allow_prompt` and `deny_prompt` answer
the peeked pane. Bound window keys keep their meaning, and Esc closes the
card instead of reaching the pane.

Open a peek from:

- an Alt+click on a tab's row in the sidebar, in the inbox and Waiting on
  you included, or on an agent under a row, which peeks at that pane;
- an Alt+click on a board card, or Space on the board's focused card;
- Peek at tab in the command palette, which opens tab search and peeks
  at the tab you pick. Bind it as `peek_tab` under `[keys]`.

The card's header names the tab, its agent and state, and in a shared
session the machine its pane runs on; a pane on another host draws and
takes input as it does in a split, with its host tag. The footer lists
the keys. Esc or a click outside the card closes it. `keep_peek`
(Ctrl+Shift+Enter, Cmd+Enter in mac) goes to the peeked tab with its pane
focused, attaching it first if it was detached. One peek shows at a
time. Peeking at the tab you are on does nothing, and the card closes
when its pane or tab closes, or when you go to its tab another way.

The peeked pane takes the card's size while it shows, as a pane does when
its split changes, and its own tab's size again when you go there.

### Agent errors

Settings, Agent errors shows where your agents waste steps and tokens. From
the hooks, the daemon keeps every tool call that failed, every call a hook
refused and every turn the API ended, in `errors.jsonl` in the state folder:
its time, agent, command or file path, the end of its output, exit code,
folder and how long it ran.
An error inside a turn also carries the turn's start (`turn`), which is the
`start` of that turn's line in `timing.jsonl`. A call you stopped is marked
interrupted and gets a group of its own. Secrets in the command and output
are redacted before the line is written, and at 10 MB the file moves to
`errors.jsonl.1`.

A shell command that exited 1 because its last part looked for something
and found nothing is marked quiet, whatever the parts before it printed.
Those last parts are `grep`, `rg`, `pgrep`, `ls`, `which`, `command -v`,
`diff`, `cmp`, `lsof`, `git grep`, `git diff --quiet`, `git merge-base` and
file tests such as `[ -f x ]`. When it is unclear whether a command failed
or only found nothing, it counts as a failure: one that exits 1 with no
output and ends in no such part, one under `set -e` or `pipefail`, or one
whose part before a `&&` or `||` may have failed. A command that runs tests
is quiet only when its last part looks for failures, as in
`go test ./... | grep FAIL`, and its output shows none.

A hook refusal is a call that a hook of yours stopped before it ran. It
keeps the tool, the command, the start of the hook's reason and, for Claude
Code, the hook's file name (`hook`). No hook event reports a refusal, so on
each of the agent's hook events the daemon reads what its session file, and
its subagents' files, gained since the last one. The first look at a file
reads its last 2 MB, so older refusals in a long session are not found. A
call is kept once (`call` is its id), also when the session resumes or the
daemon restarts. A permission you declined is not a hook refusal.

What each agent reports:

| Agent       | Failed tool calls                                                   | API errors |
| ----------- | ------------------------------------------------------------------- | ---------- |
| Claude Code | every failed tool call (PostToolUseFailure)                         | StopFailure |
| Codex       | shell commands whose last line reads as an error, such as `zsh: command not found`; Codex hooks carry no exit code and fire nothing for a failed patch or MCP call | none |
| Cursor      | every failed tool call (postToolUseFailure)                         | a stop with status error |
| Gemini CLI  | a tool's error, and shell commands that exit non-zero (AfterTool)   | none: Gemini has no hook for a failed turn |
| Antigravity | a tool's error, and a command you stopped (PostToolUse); agy's hook carries no exit code, so a command that exits non-zero is not counted | a Stop that ended on an error or the token budget |
| OpenCode    | a tool that errors, and shell commands that exit non-zero (pitwall's plugin) | session errors |
| pi, omp     | every tool result marked an error (pitwall's extension)             | a run that ends in an error |

Hook refusals come from the session files of Claude Code, Codex and Gemini
CLI. Antigravity's count when agy reports one as a tool's error. For
OpenCode, pi and omp only refusals by pitwall's own guard are told apart,
and any other hook's, like Cursor's, count as failed tool calls when the
agent reports them.

The picker beside the window shows all errors or one kind: commands, tool
calls, API errors, hook refusals or quiet commands. All errors leaves the
quiet commands out, and the line under the total says how many of each kind
it counts and how many quiet ones it does not.

The page groups the errors of the last 7 days, 30 days or all time by the
line that says what went wrong, with numbers, paths and quoted text set
aside, so `zsh: no matches found: --include=*.go` and `--include=*.ts` count
as one. Color codes and zoxide's start-up warning do not count as that line.
An error with no such line, or only a path or a number, groups by its tool
and exit code, such as `Bash failed with exit 144`. Hook refusals group by
the hook and the first line of its reason, so "load the skill first" is one
group whatever the commands were, and quiet commands by the part that found
nothing. Each group names its latest error's tab when the log has its name,
even after that tab closes. Each group shows how often it happened and about
how many tokens its commands and output took, at four characters a token; Most frequent and
Most tokens sort by either. A group with a known cause shows a Likely fix
line: quote globs zsh would expand, quote words that start with `=`,
install a missing command, read a file again before editing it, check
`package.json` before `npm run`, or pick a model your plan includes. It
also knows a missing Python module, a sandbox that blocks zsh
here-documents, GitHub's API rate limit from polling `gh`, the deprecated
project cards `gh pr view` asks for, a site that refuses fetches, and
`pkill -f` killing the agent's own shell with no output. Rate limits and
overloaded APIs are marked as nothing to fix locally.

Copy report puts the top groups in the order shown, each with its latest
command, output and likely fix, on the clipboard as Markdown to paste into
an agent and ask it to fix the causes in CLAUDE.md, your shell config or a
missing tool. Ask an agent to fix these opens New task with that report as
the prompt. The prompt asks the agent to group the errors by cause, propose
the smallest fix for each with the tokens it would save, show each change
as a diff, and ask before it edits any file outside the project. You pick
the agent and folder as for any task.

Above the groups, four tiles give the errors and their causes, the tokens
they took, the errors on a day that had any, and the top cause's share.
Errors per day stacks each day's commands, tool calls, API errors and hook
refusals; hover
a day for its counts and tokens. Where errors come from splits the window by
its four most frequent causes and the rest. Hovering a cause shows its count
and tokens and outlines its group in the list below in the cause's color.

### Timing

Settings, Timing shows where your agents' time goes. A turn runs from your
prompt to the agent stopping, failing, being interrupted or its pane
closing, and the daemon writes one line per turn to `timing.jsonl` in the
state folder: its tab, branch, agent, folder (`cwd`), start and end, and how its time split
between the model, tools and waiting on you for an approval or an answer.
New turns break down waits by approval, question and plan review. The report
counts turns with any wait time whose reason is unknown. Antigravity does not report
tool durations in its completion hook, so the remaining time is
unattributed. Tool time comes from the hooks around each call, so parallel
calls count once. Commands sort into tests, builds, lint, git, CI and `gh`
(including its watch commands), sleeps and other polling, Pitwall waits,
installs and other shell. Older records can count sleeps and polling under CI. Other tools sort into reading,
editing, subagents, web and MCP. Model time is what is left. Claude Code,
Codex, Gemini CLI and OpenCode bracket every call that runs. Claude Code
and Codex send no end for a call another hook blocked, you denied or the
agent cancelled, and Codex none for a command still running when it hands
the output back. Such a call is over once the agent starts another after
some call ended, or once the turn finishes, and counts for nothing: its
time goes to the model or the calls beside it. A turn that stops without
the agent finishing it, because you interrupted it or closed its pane, ends
at most ten minutes after the agent's last call, so a session that hung
does not count the hours it sat. Cursor reports only how
long a call ran, and pi and omp only calls that failed, so their tool time
is short. Each turn keeps its five slowest commands, redacted and cut to
200 characters; prompts and output are never stored. The file also gets a
line when a tab gets its first prompt, opens a pull request, finishes CI,
merges and closes. The page shows 7 days, 30 days or all time: a stacked
bar, the time agents waited on CI and `gh` with the commands that took it
(named by program and subcommand, such as `gh pr checks`, with no
arguments), agent hours per day, the commands that took longest and each
task's time from prompt to merge. Copy report puts it on the clipboard as Markdown
to ask an agent what to speed up. At 10 MB the file moves to
`timing.jsonl.1`.

Use **Leave out of stats** on a task row to append its tab name to
`[stats].exclude` in `config.toml`. Timing and Agent errors leave out tabs
whose name or branch matches any of these globs. Both pages show
"Excluding N tabs" with the patterns when the window has matching tabs.
The logs keep every event. Remove a pattern from the config to include
those tabs again. The row action escapes glob characters in a tab name and
preserves existing patterns and comments in the list.

For turns ending before 2026-10-31 19:00:39 UTC, the summary caps agent time
at ten minutes only when the turn was interrupted or its pane closed.
Completed and failed turns, and turns ending at or after that cutoff, keep
their recorded durations. Waiting on you stays intact; model, tool and slow
command times keep their recorded proportions. This is an estimate for old
abandoned turns because those lines have no last-activity timestamp.

### Claude Code agent teams

<img src="media/tmux-dark-large.png" alt="A team lead and its researcher teammate in native split panes opened through the tmux shim" width="800">

Run this from a shell pane in pitwall:

```sh
pitwall tmux-shim -- env CLAUDE_CODE_EXPERIMENTAL_AGENT_TEAMS=1 claude
```

Each teammate opens as a native split in the lead's tab. Native splits keep
teammates in the same tmux window and use pitwall's pane input, agent detection
and process cleanup. They do not create worker tabs or worktrees.

The command gets a `tmux` link first on its `PATH`, with `TMUX` and `TMUX_PANE`
set to this daemon and pane. Each split gets its own pane id and the shim's
`PATH`. Your shell's environment and the real `tmux` stay unchanged. The link
stays in the daemon's private runtime directory so workers can outlive the
lead. The shim is off until you use this command. It requires a Unix PTY and
a daemon at protocol Level 51 or above. An older daemon returns an error;
the launcher does not restart it.

Flags after `--` belong to the command. To keep the shim active in a shell:

```sh
pitwall tmux-shim -- sh
```

The supported commands are:

| tmux command | pitwall behavior |
| --- | --- |
| `split-window` | Split the target pane, vertically or with `-h` horizontally. `-d` preserves focus, `-c` sets the directory, `-e NAME=value` sets environment variables, and `-P -F` prints the new pane. `-l 70%` or `-p 70` gives the new pane 70 percent of the split |
| `respawn-pane -k` | Replace a shim pane's process, keeping its id, title and place. One command argument runs through `/bin/sh -c`; several form an argv. An empty command repeats the pane's command |
| `send-keys` | Type text and tmux key names such as `Enter`, `C-c` and `Up`. `-l` sends literal text, `-H` sends hex bytes, and `-N` repeats |
| `list-panes`, `display-message -p` | Expand `-F` formats and print pane ids, titles, indices, sizes, directories and commands. `display-message -p '#{window_id}'` names this tab |
| `kill-pane` | Close the pane and its processes |
| `select-pane` | Focus the pane, or name it with `-T` without moving focus |
| `capture-pane -p` | Print the screen. `-S` and `-E` include history using tmux line numbers; `-` means either end |
| `has-session`, `list-sessions`, `list-windows`, `rename-window` | Query or name the caller's session and tab |
| `set-option`, `set-window-option` | Accept pane styles and border formats while pitwall keeps its own appearance. `remain-on-exit` accepts `off`, `on` and `failed` |
| `select-layout`, `resize-pane` | Accept the named layouts and `-x` or `-y` sizes used by agent teams. The native split tree keeps its layout and ratios |
| `-V` | Print `tmux 3.4` |

Targets accept `%N` pane ids, `@N` window ids and `session:0.pane` addresses.
Every query and mutation stays inside the caller's tab, including
`list-panes -a`. A target in another tab fails. `-S` must name this daemon's
socket; another server or `-L` fails.

Formats support `#{variable}`, tmux's short aliases such as `#D` and `#T`,
`##`, `#,`, `#}`, `#{?condition,yes,no}`, `#{==:a,b}` and `#{!=:a,b}`.
Unknown variables expand to empty, as in tmux. Other format expressions,
unknown commands and unknown flags fail with a message and a nonzero exit
code. Cell sizes on `split-window` produce equal halves. Command chaining,
control mode, buffers and creating or killing sessions are unsupported.

### Omarchy theme

On [Omarchy](https://omarchy.org), pitwall takes the colors of the Omarchy
theme in force when config.toml names no theme. `[theme] name = "omarchy"`
asks for it by name, and any other name keeps that theme. pitwall reads
`~/.local/state/omarchy/current/theme/colors.toml` (Omarchy 4) or
`~/.config/omarchy/current/theme/colors.toml` (Omarchy 3), resolving its keys
the way `omarchy-theme-color` does for the rest of the desktop.

Switch the Omarchy theme and the window, the panes and the daemon follow
within a fraction of a second. pitwall watches the current-theme folder with
inotify, so an unchanged theme costs nothing. Programs in panes see the new
colors the next time they query them (OSC 4, 10, 11, 12). One that turned on
mode 2031, as Claude Code does, gets `CSI ? 997 ; 1 n` when the
background turns dark and `CSI ? 997 ; 2 n` when it turns light.

Panes use the theme's terminal colors as Omarchy's own terminals do. The
window builds its grounds from the theme's background and its text from the
foreground and `muted`. The accent becomes `primary`, and red, yellow, green,
blue and magenta become the status colors. A text color below 4.5:1 on the
sidebar or a selected row, or a status color or the accent below 3:1, is
mixed toward white on a dark theme (black on a light one) in steps of 1/16
until it reads. Hackerman's `muted`, `#2d3450`, measures 1.6:1 on its
background, so pitwall draws muted text lighter than the theme asks.
`[theme.colors]` entries still override any color. Omarchy installed after
pitwall started needs a restart to be followed.

### Command scrollback browser

<img src="media/scrollback-dark-wide.png" alt="Command blocks with exit status, start time, output size and copy buttons" width="800">

Press Ctrl+Shift+J in aide or conventional, or Cmd+Shift+J in mac, to browse
commands in the focused pane. The command palette lists **Browse command
blocks in the focused pane** with its current key.

The browser takes a snapshot of commands retained in the pane's scrollback.
Each block shows the command, exit status, local start time and output size
in bytes. The preview shows the selected block's output. Start time is when
pitwall receives the command-start mark. Output size counts rendered UTF-8
text, without terminal escape sequences.

- Up/Down or k/j selects a block. Home/End selects the oldest/newest block.
- PageUp/PageDown scrolls the output preview. The mouse wheel scrolls each list.
- c copies the command, y copies its output, and Shift+Y copies both.
  The buttons do the same. Copies omit the shell prompt and preserve output
  line breaks. A command with no output copies only its command with **Both**.
- Escape or q closes the browser.

The browser needs [OSC 133 shell integration](#shell-integration), with A,
B, C and D marks for prompt start, input start, command start and command end.
Without marks, the browser says that the shell needs integration and offers
the docs link. pitwall does not guess commands from prompt-like text.
A command-start mark without an end mark shows **running**. An end mark
without an exit code shows **exit unknown**.

Only retained commands have blocks. A command whose prompt has left
scrollback has no block. The browser shows at most 16 MiB of the newest
blocks and reports when older blocks exceed that limit. Fullscreen apps
have no command blocks. Close and reopen the browser to refresh its snapshot.
The daemon keeps marks through an update handoff. Marks do not survive a
restart that starts a new shell.

### Markdown reader

Ctrl+click (Cmd+click on macOS) a markdown file a pane prints, such as
`docs/plan.md` or `~/notes/TODO.md:12`, an OSC 8 link to one, or a
`file://` URL ending in `.md` or `.markdown`, and pitwall shows it in place
of the tab's panes, as the board does. A relative path is read from the
pane's folder. In [hints mode](#hints), opening a markdown path does the
same unless `open_path` is set.

The file is drawn in a column about 72 characters wide in your theme's
fonts and colors: headings, lists, task lists, tables, block quotes,
inline and fenced code, links and rules. A code line wider than the
column, or a table whose columns would drop under 112dp, scrolls sideways:
use a sideways wheel or touchpad swipe, or drag the bar under it. Local images (PNG, JPEG, GIF's
first frame, WebP and SVG) are read relative to the file and scaled down to
the column. Images from `http` and `https` URLs are downloaded with a
10-second timeout and a 5 MiB limit, from public addresses only: never
from this machine, your local network, link-local addresses or the
tailnet (`100.64.0.0/10`, `fd7a:115c:a1e0::/48`), after redirects too.
Local ones may be up to 20 MiB. Two images load at a time, and the reader
keeps up to 256 MiB of decoded images, dropping those of files read
before first. An SVG with a `<use>` element, more than 64 levels deep,
or more than 20,000 elements is not drawn. An image that does not load shows its alt text, address and the
reason.

A ` ```mermaid ` block with a flowchart (`graph` or `flowchart`, any
direction) is drawn as a diagram: boxes, rounded boxes, stadiums, diamonds
and circles, with arrow labels and dotted or thick arrows. A subgraph is
a titled box around its nodes, an arrow from a node to itself is a loop
beside it, and `style` lines are ignored. Other diagram types,
and flowcharts of more than 200 nodes or 500 arrows, show as code with a
note saying so.

A click on a link to another file opens it in the reader, markdown drawn
and other text as its [source](#file-viewer), and the back arrow or
Backspace returns to the file before; the forward arrow or Shift+Backspace
goes to the file you came back from. A link to a line of a markdown file,
such as `plan.md#L12`, shows its source at that line, and the code button
in the header switches between the drawn file and its source. Web links
open in your browser. The reader checks the file twice a second and draws it
again when it changes, at the same scroll position.

- j/k or Down/Up scroll a little, Space and PageDown/PageUp a screen
  (Shift+Space back up), g or Home goes to the top, Shift+G or End to the
  bottom. The mouse wheel and the scrollbar scroll too.
- Ctrl+F or / opens the find bar. It highlights every match, the current
  one stronger; Enter goes to the next and Shift+Enter to the one before,
  opening a closed `<details>` to show it.
- The list button in the header shows the outline of the headings down to
  level 3; a click goes to one. The other header buttons find, copy the
  file's path and open the file in its app.
- A click on an image or a flowchart opens it in a lightbox: the wheel
  zooms and a drag pans. A flowchart's button shows its source and back.
- Escape closes the lightbox, then the outline, then the find bar, then
  the reader; the × button closes the reader, and the pane has the keys
  again. Switching tabs closes it as well.

A markdown file printed in a pane of another machine (`pitwall --host`,
or a tab of a `[[hosts]]` entry, peeked or not) is read on that machine,
and the header names it, as `docs on box`.

### File viewer

Click a file link in a chat, or Ctrl+click (Cmd+click on macOS) a path a
pane prints, and pitwall shows the file over the chat or the panes, read
only, in the terminal font with line numbers and syntax colors. Escape
closes it, and the chat is where you left it: the scroll, your draft and
the side panel.

`main.go:42`, `main.go:42:7`, `main.go#L42` and `main.go#L42-L60` scroll to
the line and mark it. A line past the end of the file says so and shows
the end.

In a pane, Ctrl+click a path with a folder and an extension, or a line
number as in `/srv/README:42`. Pitwall also recognizes bare names such as
`notes.txt` and `main.go`. It resolves relative paths from the pane's folder.
Opening a path in [hints mode](#hints) shows it here too.

Keys, find, Back and the header buttons are the
[markdown reader](#markdown-reader)'s. Drag to select, double-click for a
word, triple-click for a line, and Ctrl+C (Cmd+C on macOS) copies. The
pencil button opens the file in its own app when it is on this machine.

The viewer draws text up to 10 MiB. On this machine a folder, a binary file
or a larger one opens in your desktop's app instead. Devices, pipes and
sockets are refused, and a file that is not there says so.

A file of a tab on another machine is read there by its daemon, which needs
protocol level 161. An older one gets a message to update pitwall there. A
binary or too large file there is not opened, and the viewer says why.

With `[terminal] open_path` set, file links from chats and panes open in the
popup, including Markdown files.

### Grouping

<img src="media/drag.webp" alt="Dragging a tab into the web-app group while the other rows slide apart, then dragging the billing group above the loose tabs" width="800">

- **By folder:** right-click a tab and choose **Group tabs in `<folder>`**.
  Every ungrouped tab in that repo or folder joins one group, and new tabs you
  start inside that folder join it automatically.
- **By hand:** Ctrl+click or Shift+click to pick tabs, then right-click
  and choose **New group** or **Move to group**.
- **Ungroup** or **Remove from group** never close anything.

Tabs inside a group sit indented under its header; loose tabs stay flush.

For a Git repo group, **New worktree tab** in the group menu starts a tab in a
fresh worktree under `<repo>/.worktrees/`, so parallel agents on one repo do
not step on each other. The dialog picks what it checks out:

- **New branch**: a branch named after the tab, off a base you pick from
  the local and remote branches (the default branch unless you change it).
- **Branch**: an existing local branch.
- **Remote branch**: a new local branch of the same name that tracks it.
- **Pull request**: when origin is on GitHub, the pull request's head,
  fetched like `gh pr checkout` into the branch `pr-<number>`.

The first worktree in a repo adds `/.worktrees/` to `.git/info/exclude`, so
the worktrees never show in `git status`. Your `.gitignore` is left alone.

Deleting that tab removes the worktree it made. pitwall never deletes a
folder it did not create, nor the main checkout. When the worktree has
uncommitted or untracked files, the delete dialog lists them and its button
reads **Delete anyway**. Deleting the branch too warns when it has commits
the default branch lacks.

**Clean up worktrees** in the command palette runs `git worktree prune` in
every repo group and lists the worktrees under `.worktrees/` that no tab
uses, with their last commit and whether they have changes, to open in a
tab or delete. Their branches stay. The daemon prunes on start too, and
says when it finds such worktrees. `pitwall worktree` does the same from a
terminal (see [Command line](cli.md)).

### What a repository's git config can run

A repository's config can name programs that git runs, such as `core.fsmonitor`
or a filter in `.git/config`. An agent can write that file, and pitwall runs git
by itself: for branch stats, checkpoints and worktrees. So pitwall reads the
repository's config just before each git command it starts, and before the
daemon calls `gh`, and turns off what it finds. A program added in the moment
between the two can still run, so this reduces the risk and is not a sandbox
boundary. What it turns off:

- hooks, in `.git/hooks`, under `core.hooksPath` or from `hook.<name>.command`,
  your global ones too, so a worktree pitwall makes runs no `post-checkout`
  hook; use `setup` instead
- `core.fsmonitor` and automatic gc
- external diff and textconv drivers, pagers and editors
- filter and merge drivers, `core.sshCommand`, credential helpers, signing
  programs and upload-pack paths, when the repository's own config sets them,
  also in a file it includes under a condition that does not hold yet

A file the repository's config includes, under a condition or not, that git
cannot read or parse stops pitwall's git in that repository with an error naming
the file. Fix or remove it to go on.

The same keys from your global or system config still apply: a `filter.lfs`
that `git lfs install` wrote to `~/.gitconfig` works, even when the repository
sets its own value for it. pitwall does not look inside a submodule on status
and diff, and reports only its moved commit, so a dirty submodule does not count
as a change.

A filter set only in `.git/config`, as git-crypt and `git lfs install --local`
do, does not run for pitwall. Status and diffs read those files as they are on
disk, and a checkpoint stores a changed one's raw bytes in `.git/objects` under
`refs/pitwall/`. Stage, Discard, undo and redo from pitwall refuse in such a
repository, since they would write those raw bytes into your index or work
tree. Do those in a terminal, or set the filter in your global config.

The actions that open a pane are your own git. Open diff in pager never takes a
pager from the repository's config and turns fsmonitor off, but a diff driver or
filter in `.git/config` still runs in it, as it does for a `git diff` you type.
So do hooks on Create pull request, and what `git add -p` runs for Stage hunks in
terminal.

This does not contain an agent. One that runs without a sandbox or an approval
prompt can already run any program, as you.

### Tab search

Ctrl+Shift+K (Cmd+K in the mac preset) searches every tab of every
session, on every host the window shows, and the tabs you closed. Plain
Ctrl+K stays with the terminal, where shells and agent prompts delete to the
end of the line with it. Rebind it with `tab_search` under `[keys]`; the
command palette lists it as **Search tabs**.

Type part of a tab's name, branch, group, repo or folder, agent, pull request
(`#41`) or the first prompt of its agent or chat. Letters may be left out,
as in the palette, and a word of four letters or more may have one typo.
Open tabs come before closed ones, and the current session's tabs before
other sessions', best match first. With nothing typed, the list starts with
the tabs used most recently.

Each row shows the tab's agent and status glyph as the sidebar does, then,
for a tab of another session, that session and its host, then its group. Settled, snoozed and detached tabs say so on
the right, and a closed tab says when it closed. Enter or a click shows the
tab, switching session or host when it is elsewhere. The last row hands the
query to **Search all sessions**, which searches scrollback and transcripts
instead.

pitwall keeps the tabs that close: the last 200 of the last 30 days, in the
background service's saved state, so they survive a restart. Choosing one
opens it again as a new tab in its session, group and folder, and resumes
its agent in the session it had, as a restart does. A session or group that
ended with it comes back under its name. A tab that ran a command other than
an agent comes back as a shell in its folder, without running the command
again. When its folder is gone, as after Archive removed its worktree, the
row says so and Enter opens it in the repository instead. Delete forgets
the highlighted closed tab, and reopening one takes it off the list.

### Agent switcher

Hold Ctrl and tap Tab to switch agents the way you switch apps. A list
shows every agent tab of every session, on every host the window shows,
most recently used first: each row has the agent's mark, the tab's title,
its session and host, and its state on the right. Tab moves down, Shift+Tab
up, and letting go of Ctrl shows the highlighted tab, switching session or
host when it is elsewhere. Esc or a click outside the list cancels.

A quick tap, Ctrl+Tab and let go, goes straight back to the agent you were
in before without drawing the list, so Ctrl+Tab flips between two agents.
The list shows once Ctrl is held for a moment or Tab is pressed again.
Ctrl+Shift+Tab opens it one up from the top instead, on the least recently
used agent, and a quick tap of it goes there.

The order is when a window last showed each tab's agent focused. The
background service keeps it in its saved state, so it survives closing the
window and a restart. Detached tabs and tabs without an agent are left out.

The key is `agent_switcher` under `[keys]`, Ctrl+Tab in every preset. On
macOS too: Cmd+Tab belongs to the system's app switcher. The same key with
Shift opens the list from the bottom, unless another action takes it. Bound to a key
without a modifier, or run from the command palette, it goes straight to
the agent before. Before this, Ctrl+Tab and Ctrl+Shift+Tab were next_tab
and prev_tab; Ctrl+PageDown and Ctrl+PageUp still are, or bind them back
with `next_tab = ["Ctrl+Tab", "Ctrl+PageDown"]` and `agent_switcher = []`.

### Insert a path

Ctrl+Shift+I (Cmd+Shift+I in the mac preset) types file paths into the
focused pane without leaving the keyboard, for a prompt to an agent or a
shell command. It opens a picker in the command palette's card over the
files under the pane's folder: in a git repository, the tracked files still
in the folder and the untracked ones `.gitignore` does not hide; elsewhere, the files found
by walking the folder, skipping folders whose names start with a dot, up to
20,000 entries. A shell pane's folder follows `cd`; an agent's is where it
started. Rebind it with `insert_path` under `[keys]`; the command palette
lists it as **Insert a path**.

Type part of a path to filter, letters left out as in the palette; a match
in the file's name ranks above one only in its folder. Enter types the
highlighted path at the cursor, relative to the pane's folder, and closes
the picker. Tab or Ctrl+Space marks the highlighted file and moves down;
with files marked, Enter types all of them, separated by spaces, in the
order you marked them. A click types one file, or marks it while others are
marked. Shift+Enter opens the highlighted file with `[terminal] open_path`,
or the desktop opener when unset. Esc closes without typing.

A path with only letters, digits and `_ - . / + :` goes in as it is; any
other is single-quoted, so a space or `$` stays part of the path. A path
that starts with `-` goes in as `./-name`, so the command reads the file
instead of taking it as an option. When the
program asked for bracketed paste, as shells and agent prompts do, the
paths arrive as one paste. The picker shows the first 200 matches. It lists
this machine's files only, so a pane on a `--host` says so instead.

<img src="media/path-picker.webp" alt="The path picker shows two files and footer keys for inserting, marking and opening the highlighted path with Shift+Enter" width="800">

### Workers

The tabs an agent opened (its workers, and their workers in turn) list
under the agent's row, after its agent panes, one small row each: the
worker's agent logo, its tab's name and its state, with Allow and Deny on
one that asks for approval, each hanging off a corner line. The agent's
row shows a people icon and how many there are, agent panes and workers
together, beside its time: blue while one of them works, gray otherwise.
The chevron under its title folds them away.

The agent's row shows the most urgent state of it and its workers, so a
worker waiting on approval turns its pill and accent bar too. Allow and
Deny on the row answer the agent's own prompt; a worker answers on its own
small row.

Click the count to fold the small rows away and again to bring them back.
Folded, a worker that asks for an answer and the worker on screen keep
theirs. Each row remembers its fold, in the tree and the inbox alike and
across switches to other sessions and hosts, until the window closes. Next tab and previous tab visit a worker only while its
row is unfolded.

Click a worker's row to show its tab, Ctrl+click or Shift+click it to
select it with other tabs, and right-click it, or press the Menu key on it
with the sidebar focused, for the tab menu. A worker stays a tab
of its own everywhere else: its worktree and panes, `pitwall ls --tree`,
the switcher and goto_tab, which counts only the rows. Close the agent's
tab and its workers become rows of their own again.

#### Separate worker rows

Settings, Appearance, Sidebar, Workers, or `[sidebar] workers = "separate"`
in `config.toml`, gives each worker a row of its own instead. It applies at
once; `folded`, the small rows above, is the default.

In the tree, the agent's row grows a bar with one segment per worker in its
state's color and, under it, a count each of the workers that need you,
failed, work, have a pull request open, are done and stopped. A stopped
worker, grey in the bar, has no agent running in its tab: the agent exited
or never started. The workers start folded into the agent's row, all but
the one on screen. Click the bar, or press Right on the row with the
sidebar focused, to list them under it a step further in, and again, or
Left, to fold them. The agent's row shows its own state, and each worker
answers on its own row.

In the inbox each worker is a row like any other tab and sorts by its own
state. Settling or snoozing the agent's row still does the same to its
workers, with each worker's own snooze back on Undo, and a worker that asks
for an answer still wakes or unsettles it. Each worker row has its own
Settle and Snooze too. Next tab, previous tab, the switcher, goto_tab and
the sidebar's keyboard cursor visit the worker rows the sidebar shows.

### Programs

A long build, a test run or a deploy can tell pitwall what it is doing.
A program that writes OSC 7501, the Program Status Protocol, or a script
that runs `pitwall status working --app cargo --progress 40`, shows on its
tab's row: a line with the program's name, its message and a progress bar.
Where no agent owns the pane, the row's glyph and pill take the program's
state too, and the inbox puts a failed program in Waiting on you and a running one
in Working. An agent in the same pane keeps its own state; its build shows
on the line under it. See
[Programs and scripts](agent-report.md#programs-and-scripts) for the states
and when a report goes.

### Forms

<img src="media/form-dark.webp" alt="A form over a tab: a title, a line of text, a radio choice of environment, checkboxes of who to tell, a release note field and Deploy and Not now buttons; the tab's row in the sidebar shows it waiting on you" width="800">

`pitwall form` shows the user a form or a small dashboard in a panel over the
calling pane's tab. A script or an agent asks with it the way it would ask in
its own terminal, and the tab's row shows that it waits on you: the inbox
puts it in Waiting on you with the questions, and a snoozed tab wakes. The spec comes
from a file or stdin:

```sh
answer=$(pitwall form <<'EOF'
<form title="Deploy the release?">
  <text>Tests passed on 4 of 4 runners. Pick where it goes.</text>
  <choice id="env" label="Environment">
    <option>staging</option>
    <option selected>production</option>
  </choice>
  <choice id="notify" label="Tell" multi>
    <option selected>#releases</option>
    <option>on-call</option>
  </choice>
  <input id="note" label="Release note" lines="3" placeholder="Optional"/>
  <button>Deploy</button>
  <button cancel>Not now</button>
</form>
EOF
) || exit
echo "$answer"
# {"button":"Deploy","env":"production","note":"","notify":["#releases"]}
```

When you press a button the command prints the answers as one JSON object
and exits 0. `button` names the button you pressed (its `id`, else its
label), each `input` gives its text, a `choice` its option's `value` (else
its label), and a `multi` choice the list of them. Escape or a `cancel`
button exits 1 with nothing printed, and a spec that does not parse exits 2
with the line and the fix. Enter in a one-line field presses the first
button. A form with fields and no buttons gets Submit and Cancel.

The markup is a small XML subset in the spirit of tuios's TML. The root is
`<form title="...">`, and it holds, top to bottom:

| Element | Attributes | What it is |
| --- | --- | --- |
| `<text>` | `markdown` | A paragraph, or several split by a blank line; with `markdown="true"`, markdown drawn as the reader draws it (lists, tables, code) |
| `<input>` | `id`, `label`, `value`, `placeholder`, `lines` | A text field; `lines="3"` makes it multi-line |
| `<choice>` | `id`, `label`, `multi` | Radio buttons, or checkboxes with `multi`, one `<option>` each (`value`, `selected`) |
| `<button>` | `id`, `cancel` | A button; `cancel` makes it cancel |
| `<progress>` | `label`, `value`, `max` | A progress bar (`max` 100 unless set); its text replaces the percent |
| `<status>` | `label`, `state` | A status line with a dot: `idle`, `run`, `ok`, `warn` or `fail` |
| `<image>` | `src`, `label` | A screenshot image resolved relative to the tab's folder (fetched from the owning daemon for tabs on another host) |

A form without fields or buttons is a dashboard. It sits in the tab's top
right corner and leaves the keys to the panes, and it never marks the tab
as waiting. Give it an `--id`, run it in the background, and send it again
with `--update` as the work moves; `--close` takes it away. The `pitwall
form` that showed it exits when you close it with its x or the script
closes it.

```sh
dash() { # $1 tests done, $2 lint state
  cat <<EOF
<form title="Release 1.4">
  <progress label="Tests" value="$1" max="40">$1 of 40</progress>
  <status label="Lint" state="$2"/>
  <status label="Deploy" state="idle">waits for tests</status>
</form>
EOF
}
dash 0 run | pitwall form --id rel >/dev/null &
dash 12 ok | pitwall form --id rel --update
dash 40 ok | pitwall form --id rel --update
pitwall form --id rel --close
```

<img src="media/form-dashboard-light.webp" alt="A dashboard in the top right corner of a tab: progress bars for tests and build, and status lines for lint, integration, docs and deploy" width="600">

An update keeps what you typed or picked in fields whose `id` stays. A form
lives as long as the `pitwall form` that showed it: stop that and the form
goes. Close the tab and the form ends too, and its `pitwall form` exits 1.
Every window shows it over the tab; the first answer counts.

### Popups

A popup is a pane that floats over the tab's splits for one command, such
as a picker or lazygit, and closes when the command exits. The splits under
it keep their sizes and keep running.

```sh
pitwall popup -- lazygit
pitwall popup --width 60% --height 20 --title branches -- sh -c 'git branch | fzf'
```

It starts in the tab's folder, the live folder of its first pane, or in
`--dir`. `--width` and `--height` are a number of cells or a percentage of
the tab's area, 80% and 70% by default; a popup never grows past the area.
`--title` goes on its border, the command's name without one. Outside a pane,
name the tab as `pitwall split` does.

Every key goes to the popup's program, Escape too, so fzf and lazygit
behave as in a terminal. pitwall's own keys still work, and the close pane
key (Ctrl+Shift+W) closes the popup. Clicks on the tab outside it do
nothing. A tab has one popup at a time: a second `pitwall popup` on it
fails until the first closes. Another tab can have its own.

`--wait` blocks until the command exits and returns its exit code, or 130
when the popup closed first, so a script can ask with a picker. The command's
output stays on the popup's screen; write the answer to a file to keep it:

```sh
if pitwall popup --wait -- sh -c 'git branch --format="%(refname:short)" | fzf > /tmp/pick'; then
  git switch "$(cat /tmp/pick)"
fi
```

`[[popups]]` in config.toml puts a command on a key (see
[Configuration](config.md)); the key opens it over the shown tab. A daemon
restart drops popups, and a window older than Level 54 does not show them.

For a file tree in a popup, install yazi and add this to config.toml:

```toml
[[popups]]
name = "files"
key = "Ctrl+Alt+Y"
command = ["yazi"]
```

Ctrl+Alt+Y opens yazi in the tab's folder. Quit yazi to close the popup.

### Hints

Agents print commit hashes, file paths, URLs, pull request numbers and IP
addresses all day. Hints mode copies or opens one without the mouse, as
tmux-fingers and kitty's hints kitten do. Press Ctrl+Shift+G (Cmd+Shift+G in
mac), or run Hints from the command palette. Each match in the focused pane
gets a short label in the theme's accent color, the rest of the pane dims,
and a HINTS badge at the bottom right lists the keys.

| Keys                    | Action                                                   |
| ----------------------- | -------------------------------------------------------- |
| a label, such as `s`    | Copy the text and leave                                  |
| Shift and the label     | Open the text and leave; text that cannot open is copied |
| Backspace               | Take back the last letter typed                          |
| Esc, or the hints key   | Leave                                                    |

Ctrl+Alt+Shift+G (Cmd+Option+Shift+G in mac), Hints in all panes in the
palette, labels every pane the tab shows at once. The focused pane gets the
shortest labels, and the same text has the same label in every pane. Its key
pressed again leaves; the other hints key switches between one pane and all.

Hints mode labels:

- URLs: `https://`, `http://`, `file://` and `www.` links, which end where
  a Ctrl+click link ends.
- Paths: `/etc/hosts`, `~/notes.md`, `./run.sh`, `internal/ui/app.go`, and
  a file name with a line, `main.go:12` or `main.go:12:5`.
- Git hashes: 7 to 40 hex digits with at least one digit and one letter.
- `#123`: an issue or pull request number.
- IPv4 addresses, with a port: `10.0.0.12:8080`.
- Your own patterns from `[terminal] hint_patterns`; see
  [Configuration](config.md).

The labels use the home row first and leave out i, l and o, which read as
1, I and 0. No label starts another, so a label is done when typed. The
newest output, at the bottom, gets the shortest labels. While hints mode is
on, a label stays on its text as long as the text stays on screen, even as
other output arrives. A URL the
terminal wrapped onto the next row is one match; a line that only fills its
row is not joined to the next.

Shift and a label opens:

- a URL in your browser.
- a path in the [file viewer](#file-viewer), at its line. A relative path is
  read from the pane's folder, on the pane's machine. A path with no file on
  this machine is copied, and a notice says so.
- a `#number` or a hash on GitHub, as the tab's pull request or commit: the
  repository comes from the tab's pull request, else from its `origin`
  remote on github.com.
- anything else, such as an IP address, is copied.

To view a path in a popup, install a terminal viewer and set:

```toml
[terminal]
open_path = ["bat", "--paging=always"]
```

Shift and the path's label then runs that command in the pane's folder,
with the path as its last argument and without its `:line` or `:line:col`.
The daemon passes one absolute path without a shell, including spaces,
quotes and leading dashes. In a `--host` tab the popup runs on that host,
and `~/` means the host's home folder. The viewer must be installed there.
Path popups need daemon Level 60 or newer. Quit the viewer or use the
Close pane action to close the popup; its current key appears on the border.
Unset `open_path`, or set it to `[]`, to use the file viewer. Web links
still open in the browser.

A daemon refusal or a viewer that fails or closes immediately shows a notice.
Windows path popups refuse viewers that resolve to `.bat` or `.cmd` files
because cmd.exe can read file names as commands. Use an executable viewer.

The path picker, Ctrl+Shift+I, also opens its highlighted file with
Shift+Enter. Enter still inserts the highlighted or marked paths.

<img src="media/file-popup-dark.webp" alt="A less popup displays a file whose name contains spaces, with the close key on its border" width="800">

<img src="media/file-popup-light.webp" alt="A less popup displays a file with a leading dash in the light theme" width="800">

Hints mode reads the screen the pane shows, so scroll back first to label
older output.

### The inbox

The sidebar has a second view for when the question is "what needs me?"
rather than "where is it?". The inbox button left of + in the sidebar's
header switches to it and back. Settings, Appearance, Sidebar and
`[sidebar] view` in `config.toml` hold the same choice; the tree stays the
default.

The inbox lists every agent tab of the session in one list, groups
included, each row with its group's icon and name. A worker has no row of
its own (unless [separate](#separate-worker-rows)): it rides under its
agent's row as in the tree, and the agent's row
sorts by the most urgent of the two. Settling or snoozing that row does the
same to its workers, Undo puts back each worker's own snooze, and a worker
that asks for an answer wakes or unsettles it. An agent tab settles for
idle days only once its workers have been quiet that long too. It sorts the rows into sections:

- **Pinned**: the tabs you pinned, in their order.
- **Waiting on you**: the rest. Approvals, questions and failures come first, then
  finished turns you have not looked at, then the others.
- **Working**: tabs whose agent works now. pitwall fills it; you cannot drop
  a tab there. A pinned or settled tab stays where you put it while its
  agent works. `working_shelf = false` keeps these tabs in Waiting on you.
- **Snoozed**: tabs hidden until a time you pick, which the row shows. An
  approval, a question, a plan or a failure wakes the tab early.
- **Settled**: done tabs, still open. A tab settles when you settle it,
  after `settle_after_days` days (3) without agent activity, or when its pull
  request merges (`settle_on_merge`). Pinned tabs never settle on their own.
  A new turn or a request from its agent brings it back.
- **Shells**: tabs without an agent sit at the end, so Alt navigation and the
  switcher still reach them, without crowding the agents.

Queued tasks show below the sections.

A row shows the same status the tree does, in this order: approval, input,
working, failed or usage limit, ready. Working rows and ready rows you have
seen dim; approvals and questions never do.

Drag a row into Pinned to pin it, into Settled to settle it, or into
Waiting on you to unpin, unsettle or wake it. Its menu has the same actions, with Snooze
offering in an hour, this evening, tomorrow morning and Monday. Settling
takes one click too: hover an agent's row and a double check shows left of
"…" and "×". On a settled row an undo arrow in the same place unsettles it.
A row showing answer buttons or a plan's buttons leaves it out. A notice
with Undo follows each move for a few seconds, and Undo puts a pinned or
unpinned tab back in its old place. Snooze and settle live in the
daemon, so they survive a restart and every window sees them.

Clicking a row shows its tab, as in the tree, and next tab, previous tab,
goto_tab and the switcher follow the inbox's order while it shows.

### The board

The board shows every agent tab as a card, in columns by what it needs from
you: Needs you, Failed, Working, PR open, Done and Queued. Where the sidebar
fits one line per tab, a card shows a whole command with its folder, a
question with its options, the result of a turn, a pull request's checks,
or an orchestrator's workers. Open it with the board button right of the
inbox button in the sidebar's header, whose badge counts the cards that
wait on you, or with `toggle_board` (Ctrl+Shift+M, Cmd+Shift+M on macOS).
Esc, or showing a tab, goes back to the panes. Space or an Alt+click on a
card [peeks](#peek) at its tab over the board.

- **Needs you**: approvals, then questions, then plans, oldest first. An
  approval shows its tool, folder (with the host for a remote tab) and the
  whole command, with Allow and Deny as the sidebar draws them and
  Always… where the prompt offers it. Some approvals show Read it in the
  tab instead: a command longer than 180 characters or on more than one
  line; one the [guard](#the-guard) denies, by its own list or yours in
  `[agents] guard_deny`; and one whose command pitwall does not know, from
  a tool other than a shell command or a daemon older than the window,
  which shows the tool's description. A [chat](cli.md#chats)'s approval shows
  Open tab: you answer it in the chat. A question shows the options its
  screen offers.
- **Failed**: failed turns, with Continue, which sends "continue" when the
  agent waits for input, and agents a usage limit stopped, in grey, with
  the time pitwall types continue.
- **Working**: agents in a turn, quiet ones (see `quiet_after`) first, and
  commands that report their status ([programs](#programs)). An
  orchestrator whose own turn ended reads Watching while its workers work.
- **PR open**: finished turns whose branch has an open pull request, with
  its checks and review.
- **Done**: finished turns, the ones you have not seen above a Seen line,
  and workers whose agent is gone, as Stopped.
- **Queued**: queued tasks, with Start now and Remove.

A worker folds into its orchestrator's card, which counts its workers in
words under a bar of their states, unless it needs you, failed or has a
pull request open: then it has a card of its own that names its orchestrator. Snoozed and settled tabs
stay in the inbox; the footer counts them. Plain shells stay out unless a
command in them reports its status; Show shells adds a Shells column.

The board shows the window's session, a shared session's tabs on other
hosts included. Scope widens it to All sessions, or narrows it to one
group, the tabs in no group, or one host when the window shows several. Tabs outside a group show their folder in
place of a branch. Columns keep at least 288 points of width; when they do
not fit, the board scrolls sideways (a sideways wheel or Shift with the
wheel), and the chips under the header outline the columns out of view and
scroll to one on a click. Each column scrolls down on its own.

Cards never move under the pointer or the focus ring. A card you just
answered stays where it was without its buttons, says Answered and what
its agent does now, and moves once the pointer and the focus leave it. A
card that just arrived in Needs you, or whose ask just changed, takes no
clicks on its answers for 650 milliseconds. A card that changes column
travels there in 200 milliseconds; with `reduce_motion` it fades in at its
new place.

### Skillshare

[skillshare](https://github.com/runkids/skillshare) keeps one source of
skills, agents, MCP servers, plugins and hooks and syncs it to each agent's
folders. While its `skillshare` CLI is on the PATH of the machine that runs
the focused tab, pitwall shows skillshare's mark in the sidebar's footer,
with a badge that counts what waits for a sync or has an update. The
button, `toggle_skillshare` (Ctrl+Alt+S, Cmd+Option+S on macOS) and "Show
skillshare" in the command palette open the popup. Without the CLI there,
pitwall shows none of these. Each daemon says whether the CLI is on its
own PATH; the window does not look at its own. With an older daemon that
cannot report this, the button opens a message asking you to update pitwall.

The popup works on the focused tab's machine: this computer, or box for a
tab of box in a window of several hosts (`[[hosts]]` with `window = true`)
or in `pitwall --host box`. That machine's daemon runs every command and
reads every file, and masks MCP secrets before anything leaves it. The
header names the machine when it is not this computer or when the window
shows several; with several, the name opens a list of them. A machine
picked there stays shown until the focus moves to a tab on another
machine. A daemon from before this popup
cannot run it; the popup then says to update pitwall on that machine and
reads nothing, not even this computer in its place.
Changing the machine or folder closes an open preview or install flow.
Closing the install flow cancels its work and removes its temporary audit
clone on that machine. Ask an agent to audit is available when that agent
is on the machine shown in the popup.

The popup reads the focused pane's folder on that machine. A folder with
`.skillshare/config.yaml` or `skillshare/config.yaml` is a project, and
All, Project and Global pick what the popup shows; elsewhere, and on a
machine picked in the header, it shows the global source. It has three
tabs:

- **Overview.** Whether everything is in sync, Sync while something waits,
  the counts per kind, one line per target, then only what needs you: what
  waits to sync, what has an update (each with Update), and hook notices.
  A count shows "…" until its read lands, never 0.
- **Library.** A tab per kind, its rows grouped as Needs sync, Update
  available, In sync and Off. A row opens its preview: a skill's SKILL.md,
  an agent's file, an MCP server's settings with every env, header and
  token value masked. A preview has Update, Sync, Enable or Disable,
  Uninstall (asked once more first), and Ask <agent> to audit, which
  sends `audit this skill: <path>` to the focused pane's agent.
  Install… takes a repository, lets you pick its skills, audits them and
  installs them. When the audit blocks one, it shows the findings and
  writes nothing until you press Install anyway.
- **Machines.** A card per machine the window is connected to: this
  computer and each host that is up. Each shows the CLI's version, an
  update when `skillshare doctor` knows a newer one, a line from the
  source's remote into the source (up to date, behind, uncommitted or
  ahead, as of the source's last fetch) and one from the source into its
  targets, and doctor's errors. Pull and sync runs `skillshare pull`; when
  the source has work of its own, Sync both ways runs `skillshare push
  --pull` instead. Update to runs `skillshare upgrade --cli`. The tab row
  says when the cards were last read, every minute while the tab shows.
  A click on a machine's name shows it in Overview.

pitwall runs `skillshare ... --json` for each read on its own: `list
--all`, `diff`, `mcp list`, `plugin list`, `hooks list` and `status`, plus
`check` every 10 minutes for updates. It reads every 20 seconds while the
popup shows and every 2 minutes for the badge. Old rows stay while a read
runs, and a failed read shows its error beside the rows. Esc leaves the
install steps or a preview, then closes the popup.

Picking a side of a conflict per file when a pull stops, pushing on its
own and the CLI's `upgrade --skill` stay in `skillshare` itself.

### The monitor

The monitor shows a machine's CPU by thread and by agent, its cores,
memory, drives, network and processes grouped by coding agent, repo and
app, drawn with [sector](https://github.com/quanticstudios/sector). It
shows the machine of the tab you are on: this desktop, or box in
`pitwall --host box` or for a tab of box in a window of several hosts.

Show it with `toggle_monitor` (Ctrl+Alt+M, Cmd+Option+M on macOS), the
chip button in the sidebar's header, or Show monitor in the command palette. It takes the place of the panes, as the
board does, and the sidebar stays. Press the key again, or Esc, and the
panes come back as you left them, with the same focus, scroll and splits.
Showing another tab or the board closes it too. It opens no tab, so
nothing stays in the sidebar. The window keeps one history per machine:
showing the monitor from any tab of that machine brings back the graphs
it has, with a gap for the time it was hidden.

To keep it, Open Monitor tab in the command palette, or `open_monitor`
under `[keys]`, opens it as a Monitor tab in the window's session instead.
A session has one Monitor tab per machine, and asking again shows it.
Monitor tabs saved before are restored as before.

That machine's own pitwall daemon samples it only while the monitor or
the Monitor tab is on screen, at the interval picked in its title bar (1,
2 or 5 seconds), and not while it is paused. Hiding the monitor stops the
sampling on the same frame. The window never reads another machine's
processes itself. An agent started in a pitwall pane shows its tab's name
in the CPU graph's legend and in the process table, and a click on its row
there goes to that tab. An agent started outside pitwall keeps its repo
and agent name. When the machine stops answering, the graphs dim and say
"No data since 20:41" on that machine's clock until samples come again.

Sampling needs Linux; on another system the monitor says why instead. A
machine whose pitwall is older than the window's says it needs an update
there.

### Machine load

The daemon samples CPU use, per-core load, memory, swap, disk use and top CPU
processes every 5 seconds on Linux (from `/proc/stat`, `/proc/meminfo`,
`/proc/loadavg`, `/proc` and `statfs` on `/` and your home directory). Other
systems and older daemons report nothing and leave the footer blank.

The sidebar footer shows a compact Traces strip with one quiet header row
(`cpu, 5 min`, `mem`, `disk used`) and one row per machine for this machine
and any `[[hosts]]` machine with `window = true`. Each row shows the machine
name in its host color, a 5-minute CPU trace over the last 60 readings with
the current percent, and short bars for memory and disk used. Bars and traces
stay neutral gray below 80 percent, turn yellow from 80 percent, and turn red
at the overload limits. Offline hosts show `not connected`.

Hover or focus a machine row to open a detail card beside the sidebar with a
larger 5-minute CPU trace, per-core load tiles, memory and swap in GB, disk
used and total, and the top CPU users grouped by tab or agent when the daemon
owns the process tree. Older daemons that do not send detail show the strip
without the card.

When a machine crosses an overload limit, a warning card appears above the
strip:

- Memory use over 90 percent.
- Free disk under 5 percent.
- CPU use at 95 percent or more for at least a minute.

Click the card's `x` button to dismiss a warning until that condition clears.
If a different condition trips on the same machine, or the same one returns
after dropping below its limit, the warning shows again.

Set `[sidebar] machine_load` in `config.toml` or **Settings, Appearance,
Sidebar, Machine load** to `"always"` (default), `"warn"` (show the strip and
warning cards only while a machine is overloaded) or `"off"` (hide all load
UI). Right-click the strip for **Hide machine load**, or run **Show machine
load** and **Hide machine load** from the command palette.

### Replying from the sidebar

An agent that asks a question shows Reply beside its pill, in the inbox and
in the tree, so you can answer without opening its tab. Reply… in any
agent row's menu does the same for an agent that is working or done; the
reply then waits until the agent stops for input.

Reply opens a small editor under the row, with the agent's question above
the field:

- Enter sends. Shift+Enter starts a new line.
- Escape closes the editor and keeps what you wrote for that tab. Reply on
  the same tab brings it back. A click outside the editor does the same.
- Up on the first line brings back your earlier replies, newest first, and
  Down goes forward again. pitwall keeps the last 50 while the window is
  open.
- A paste of more than three lines or 800 characters shows as one block,
  such as `[Pasted text #1 · 42 lines]`, and goes out whole. Backspace right
  after a block removes all of it.
- Ctrl+V with an image and no text on the clipboard attaches the image as
  `[Image #1]`. pitwall reads it the way it pastes an image into a pane:
  the daemon saves it and the agent gets the file's path.

pitwall types the reply into the agent the way Request changes and the
review view's comments go in: once the agent waits for input, it pastes
each image's path, then the text as one bracketed paste, then presses
Enter. While the screen shows a form the text waits, as Enter would answer
the form, and a form that comes up after the paste does not get the Enter, so
the text stays in the agent's input. A notice under the panes says whether it
went now or waits. If you typed in that pane, it says the reply goes once the
input box is empty.

### Your draft comes first

An agent at rest is also where you write your next prompt, so nothing pitwall
types lands in text you left in the input box. That covers `pitwall send`,
second opinions, review comments, sent CI failures, Reply and the line after a
restart. They wait while you typed in the pane in the last 3 seconds, and
while Claude Code's or Codex's input box holds your text, even with the pane
scrolled up. The row shows "Waits: your draft" where the time goes. Send or
clear the draft and the message goes in by itself 3 seconds after your last
key, in queue order. Your own reply or comments from the window pass a message
that cannot go yet, so that they can answer a question it waits on.

`pitwall prompt` and a reply from the phone are refused instead, with the
reason. `continue` after a usage limit or a quiet stretch is not typed. A
placeholder or a suggested prompt does not count, as both agents draw it faint.

Text counts as your draft only if you typed in the pane since you last pressed
Return on a prompt, so a pane nobody typed in never waits. Other agents, and a
screen that shows no input box, get the 3 second pause only.

### Worktree ports and setup

Each worktree tab pitwall makes gets its own block of 10 ports, so two
agents can each run a dev server without one crashing on a taken port. The
first gets 3010-3019, the next 3020-3029, and the main checkout keeps 3000.
Every pane in the tab has:

| Variable            | Value       |
| ------------------- | ----------- |
| `PORT`              | `3010`      |
| `PITWALL_PORT_BASE` | `3010`      |
| `PITWALL_PORTS`     | `3010-3019` |

Tabs outside a pitwall worktree, the main checkout's included, get none of
them. The block is saved with the tab, so it survives a restart, and no
other tab gets it while this one exists. The tab's hover card shows the
block. When a shell
or command in the tab prints `EADDRINUSE` or "address already in use", the
tab asks for you with "Port in use: this worktree's ports are 3010-3019".

Every 3 seconds the daemon checks which ports of each block accept a
connection on localhost. When one does, the tab's row shows a chip with the
first such port, `:3010`, before the PR chip. Click it to open the tab's
named URL, such as `http://fix-login.web-app.localhost:7778`. The hover card
lists every open port and has a link to the named URL. To hide the chip on
every row, turn off Ports in Settings, Appearance, Sidebar, or set
`[sidebar] ports = false`.

<img src="media/dev-server-names.png" alt="The worktree tab's :3010 chip and hover card show its open port and named dev server URL" width="1000">

The daemon's HTTP proxy listens only on `127.0.0.1:7778`. Port 7778 is beside
the phone page's default 7777 and needs no administrator privileges.
`<folder>.<repo>.localhost:7778` forwards to the first open port in the tab's
block. `<n>.<folder>.<repo>.localhost:7778` forwards to `PITWALL_PORT_BASE + n`,
where `n` starts at 0 and must fit inside the block. For example,
`http://1.fix-login.web-app.localhost:7778` reaches the second port.
WebSocket upgrades pass through for hot module reload.

Worktree folder and repo names become lowercase DNS labels. Runs of
punctuation become a hyphen, leading and trailing hyphens disappear, and labels stop at
63 characters. A name with no ASCII letters or digits becomes `worktree`.
If two tabs produce the same name, the proxy returns 409 instead of choosing
a tab. Use direct port URLs for those tabs. Unknown `.localhost` names get
a plain 404 page listing the known names. Other Host values get 403.

Panes started while the proxy is listening also get `PITWALL_URL`, such as
`http://fix-login.web-app.localhost:7778`. The name uses the worktree folder,
so changing branches or entering detached HEAD does not change the URL.
The first-port route can take one probe interval to find a server that
just started. A tab with no open ports gets 503; a port that stops answering can return 502 until
the next probe.

[Chromium supports `.localhost` names without DNS setup](https://web.dev/articles/when-to-use-local-https).
[Firefox also resolves `.localhost` names to loopback](https://bugzilla.mozilla.org/show_bug.cgi?id=1741109).
No hosts-file changes are needed in either browser. For curl versions or
system resolvers that do not resolve these names, pass `--resolve` or a
Host header:

```sh
curl --noproxy '*' --resolve fix-login.web-app.localhost:7778:127.0.0.1 \
  http://fix-login.web-app.localhost:7778/
curl --noproxy '*' -H 'Host: fix-login.web-app.localhost:7778' \
  http://127.0.0.1:7778/
```

Configure the proxy in `config.toml`:

```toml
[dev_proxy]
enabled = true
port = 7778
```

Set `enabled = false` to keep direct port URLs and omit `PITWALL_URL`.
Restart the daemon and reopen panes after changing these settings. A port
that another process holds prevents the proxy from starting; the daemon
logs the bind error in `daemon.log` and offers direct port URLs until it
can bind. Panes started without a bound proxy get no `PITWALL_URL`; reopen
them after the proxy starts. The GUI uses the bound port reported by the
daemon, so a config edit cannot point links at another listener. Pick a
free port if the configured one stays occupied.
The proxy port must not overlap the worktree blocks.

Remote tabs and `--host` workers use the same `<folder>.<repo>.localhost:7778`
and `<n>.<folder>.<repo>.localhost:7778` URLs when the local dev proxy is
enabled. Requests go to the remote host's loopback port over the existing ssh
connection (`ssh -W`), with no extra listener on the remote host's network.
When a remote tab prints an HTTP `localhost`, `127.0.0.1`, `[::1]` or
`0.0.0.0` link, clicking it opens through that forward pinned to that host and
port: a unique worktree port in a multi-host window uses
`<n>.<folder>.<repo>.localhost:7778`, and any other port or a standalone
`pitwall --host` window uses `http://p<port>.<host>.host.localhost:7778`. The
sidebar port chip, hover card and Servers view open remote
servers the same way. If two tabs on local and remote machines share the same
`<folder>.<repo>.localhost` name, the proxy returns 409; clicking a `localhost`
link in the remote tab falls back to its `p<port>.<host>.host.localhost` URL.
If `[dev_proxy]` is disabled locally, remote tabs show no port chip or open
button.

Next.js, Create React App, Rails with Puma's default config and any app that
reads `process.env.PORT` pick up `PORT` on their own. Others need it passed:

- Vite: `server: { port: Number(process.env.PORT) || 5173, strictPort: true }`
  in `vite.config.ts`, or `vite --port $PORT --strictPort`. Without
  `strictPort`, Vite quietly moves to the next port, which may be another
  tab's.
- Astro: `astro dev --port $PORT`.
- Storybook or a second service in the same tab: count up from the base,
  `storybook dev -p $((PITWALL_PORT_BASE + 1))`, up to the end of
  `PITWALL_PORTS`.

`port_base` and `port_step` under `[worktrees]` in `config.toml` move the
blocks and size them; `port_step = 0` turns ports off.

A repo can also bring files into each new worktree and run a command there,
from `.pitwall/worktree.toml` at its root, or `[worktrees]` in `config.toml`
for every repo. Nothing is copied, linked or run without one.

```toml
# .pitwall/worktree.toml
copy = [".env", ".env.local"] # copied from the main checkout
link = ["node_modules"]       # symlinked to the main checkout's
sparse_checkout = ["apps/web", "packages/shared"] # checked out with git sparse-checkout
setup = "pnpm install"        # typed into the new tab's shell
teardown = "docker compose down" # run before removing the worktree
```

- `copy` takes files, not folders, and keeps their permissions. `.env`
  holds secrets, so pitwall copies it only when you list it.
- `link` saves an install, but a shared `node_modules` breaks when branches
  need different dependencies, and an install in one worktree changes it for
  all of them. A `.gitignore` line `node_modules/` matches only a folder, not
  the link: write `node_modules`.
- A path the worktree already has, or the main checkout lacks, is skipped.
  Nothing is overwritten, and paths must stay inside the repo.
- `sparse_checkout` checks out only matching paths in each new worktree
  with `git sparse-checkout`, before `copy`, `link`, `setup` or an agent
  starts. Plain folder paths use cone mode, which also keeps root-level
  files. Patterns with wildcards, negation (`!`) or a leading `/` use
  no-cone mode. Without it, or with an empty list, pitwall checks out the
  whole repository.
- `setup` is typed into the first pane of the new tab after `copy` and
  `link`, so you watch it run and keep the shell afterwards. A `setup` from
  your own `config.toml` runs at once. One from the repo's
  `.pitwall/worktree.toml` is typed without Enter: anyone can put a command
  in a repo you clone, so it waits on the prompt until you read it and
  press Enter. One with a line break or another control character is not
  typed at all.

Windows needs `sh` on PATH to run teardown.

`teardown` runs as a shell command in the worktree, with the same `PORT`,
`PITWALL_PORT_BASE` and `PITWALL_PORTS` that setup gets. It runs before
`pitwall worktree rm`, the UI's Delete or Archive, and `archive_on_merge`
remove the folder. Clean up worktrees uses the same rule for orphan
worktrees. `prune` only forgets missing folders and lists orphans, so it
has no teardown to run. A remote tab runs teardown on its host.

A teardown from your own `config.toml` runs as is. Anyone can put a command
in a repo you clone, so a teardown from `.pitwall/worktree.toml` needs an
explicit yes each time. The UI shows its full command and asks you to
approve it. `worktree rm` shows the full command and prompts only on the caller's foreground terminal;
`--teardown` approves the repo command for that invocation. Agent panes
and PTYs without the caller's controlling terminal do not prompt. Without approval,
including `archive_on_merge` and non-interactive calls without `--teardown`,
pitwall skips the repo command, shows what it would have run, and continues
removal.

<img src="media/worktree-teardown-dark.png" alt="The worktree delete dialog shows the full repo teardown command and an unchecked approval box" width="800">

Before teardown, pitwall checks uncommitted files unless removal is forced.
If teardown itself creates an untracked file, removal reports that the worktree
is kept. A missing folder skips teardown with a notice. Unrelated mistakes
in the repo config do not block removal. A command that cannot be resolved
from malformed config is skipped with a notice.

Teardown has a two-minute limit. A timeout kills its process group. A
successful command whose helper keeps stdout or stderr open still allows
removal after a short drain. A
failure or timeout keeps the worktree and tab, with the reason and output
tail in a notice. CLI removal prints the notice to stderr. Successful
commands also report their output tail. The notice names
`$XDG_STATE_HOME/pitwall/teardown.log`, which records the full command and
last 8 KiB of output and rotates at 1 MiB. `pitwall worktree rm <name> --force`
skips teardown and removes the worktree anyway. Port assignments are also
saved in the worktree's private git directory for cleanup after its tab is
closed. Worktrees created before this metadata exists have ports only while
their tab remains in daemon state. If a live tab holds an orphan's saved
block, teardown gets no port variables for that orphan. Teardown never
inherits port variables from the calling pane.

Keys in the repo's file win over `config.toml`. A mistake in it shows as an
error when you make the tab, and the tab is made anyway.

### Tasks and the queue

<img src="media/new-task.webp" alt="The New task dialog: project, where it runs, agent, mode, model and prompt, with Start at, Queue and Start buttons" width="480">

**New task** (Ctrl+Shift+A, the command palette, or **New task…** in a
group's menu) starts an agent on a prompt in a tab of its own, as
`pitwall new -- codex "…"` does. Pick:

- **Project**: a folder of this session's groups and tabs, the open tab's by
  default. A worktree tab counts as its main checkout.
- **Where**: the folder itself, a new worktree on a new branch (named from
  the prompt, made off the default branch unless you name another), or a
  new worktree on an existing branch. Worktrees get their ports and
  `.pitwall/worktree.toml` setup as **New worktree tab** does; setup runs
  in a shell under the agent.
- **Agent**: the agent CLIs on your PATH, then your
  [presets](#agent-presets). The dialog remembers the last one.
  Ctrl+click picks more agents, to compare their work on one prompt: each
  gets a task of its own in a new worktree, on the branch you name with the
  agent's name added, such as `issue-12-login-claude` and
  `issue-12-login-codex`. Their tabs open next to each other.
- **Mode**: for Claude Code, Accept edits or Plan (`--permission-mode`);
  for Codex, Read only or Auto (`-s` and `-a`). With several agents, each
  has its own row.
- **Model**: pick a suggestion or type a full model ID. Claude offers `opus`
  and `sonnet`; Codex offers the visible models in `~/.codex/models_cache.json`
  when present. Without a cache, type a model ID. `default` or an empty field
  passes no model flag. Each selected agent has its own field, remembered per
  agent after Start or Queue. A preset starts with its configured model; the
  field overrides it for this task. Remote windows use free text for Codex.
- **From issue**: in a GitHub repository, with `gh` installed and logged
  in, the newest 50 open issues. Type a number or words of the title and
  pick one. It fills the prompt with the issue's number, title, URL and
  body, and names the new worktree's branch `issue-<n>-<title>`. Both stay
  editable.
- **Prompt**: passed as the agent's first argument. Ctrl+Enter starts it.

**Queue** puts the task, or one per agent, in the session's queue instead, shown under its
group in the sidebar (or at the bottom), with start-now and remove on hover.
A queued task starts when a running agent of its session finishes: done,
failed or closed. With `max_running` under `[agents]` in `config.toml` (or
**Agents at once** in Settings), queued tasks start whenever fewer than that
many agents run in the session. The queue survives a daemon restart.

Choose **Start at** beside Queue to enter a local `HH:MM` time and an optional
repeat interval, then press **Queue**. The CLI accepts `--at 02:00`,
`--every 24h`, or both. A time that has passed means tomorrow; a repeat
without `--at` first runs one interval from now. Repeats use elapsed durations,
so `24h` may shift the local hour across daylight saving changes.

The sidebar and `queue ls` show the next start. The daemon checks every second;
due tasks still wait for queue capacity and respect `max_running`. A future
task does not hold up ready tasks behind it. After sleep or a restart, a missed
time runs once when capacity allows. A repeat then advances to its next future
slot, skipping missed runs. Repeats run in **This folder**, an existing
folder passed to the CLI, or a fresh worktree. Remove the queue entry to stop
future repeats.
**Start** and the sidebar's start-now button run immediately; start-now also
removes the repeat. Scheduling needs a daemon that supports it.

For a fresh worktree, choose **New worktree** and check **Fresh worktree each
run**, or pass `--worktree name` to `queue add`. Each run adds a UTC date and
unique suffix to the name for its branch and folder. This works for one-shot
tasks too. Copy, link, ports and setup use the same worktree settings as
`worktree new`. Setup from a repo file still needs your approval.

When the command exits, or you close its tab after the agent reports Done,
pitwall removes the worktree only when no commits extend beyond its starting
commit, no tracked or untracked files have changes, and no open PR exists.
The starting commit stays fixed even if the base branch moves. A failed Git
or GitHub check keeps the worktree. Repositories without a GitHub remote need
no GitHub check. Pinned tabs refuse a close. Another tab using the worktree or
another open pane prevents worktree removal. This includes the shell for setup, whose
work may still be running. Automatic cleanup leaves a kept run as an ordinary
tab for you to review and remove with `worktree rm`. An explicit close removes
the tab at once and stops its panes before the cleanup checks and teardown.
If cleanup keeps the worktree, the notice names its path; the tab stays closed.
A run interrupted by a restart keeps its worktree and tab when its exit status
is unknown. Cleanup of runs that exited before a restart can still finish.
Removal runs trusted teardown only; a repo teardown command is
skipped with a notice, as with an unchecked teardown box in `worktree rm`.
Fresh task worktrees need a daemon that supports them.

<img src="media/queue-worktree.png" alt="The New task dialog with Fresh worktree each run checked" width="800">

```sh
pitwall new --model sonnet -- claude "fix the flaky login test"
pitwall queue add --model gpt-custom -- codex "fix the flaky login test"   # in the current folder
pitwall queue add --issue 12 -- claude                  # GitHub issue 12 as the prompt
pitwall queue add --preset "Opus high" -- "fix it"       # a preset, "fix it" its prompt
pitwall queue add --at 02:00 --every 24h -- codex "run nightly checks"
pitwall queue add --every 24h --worktree triage -- codex "triage issues"
pitwall queue ls
pitwall queue rm 1
```

`pitwall new` and `pitwall queue add` accept `--model ID` before `--`.
Claude receives `--model ID`, Codex receives `-m ID`. With `--preset`, this
replaces its model for this task. `--model default` clears an explicit model;
omitting the option keeps the preset or CLI default. Other agents receive
`--model ID` and must support that option.

### Agent presets

A preset is an agent with its model, effort, arguments and environment
under a name. Add, edit and delete them in **Settings, Agents**: pick the
agent, type the model, pick the effort and add any extra arguments. Each
preset is an `[[agents.preset]]` table in `config.toml`, and the model and
effort go into `args` the way each agent's CLI takes them:

```toml
[[agents.preset]]
name = "Opus high"
agent = "claude"
args = ["--model", "opus", "--effort", "high"]

[[agents.preset]]
name = "Codex worker"
agent = "codex"
args = ["-m", "gpt-5", "-c", "model_reasoning_effort=high"]
env = ["CODEX_HOME=/home/me/.codex-work"]
guard = true
```

pi takes the effort after the model (`["--model", "anthropic/claude-opus-5-5:high"]`),
and OpenCode as a variant (`["-m", "anthropic/claude-opus-5-5#high"]`).

Settings offers the efforts each agent takes: `low` to `max` for Claude
Code, `none` to `max` for Codex and OpenCode, `low` to `xhigh` for pi. For
other agents it edits the name, model, extra arguments and guard. Extra
arguments split as a shell would, so quote a value with spaces. A
hand-written preset whose `args` don't read as a model and effort keeps
them in its extra arguments. `env` stays in `config.toml`: Settings shows
the variables' names and keeps them when you save.

The New task dialog lists presets after the plain agents, with the same
modes as their agent. `--preset NAME` starts one from `pitwall new`,
`pitwall worktree new` and `pitwall queue add`. Arguments after `--` follow
the preset's own, so `pitwall new --preset "Opus high" -- "fix the flaky
test"` passes the prompt. `guard = true` turns on the [guard](#the-guard).
Renaming a preset in Settings renames it in the fleet lanes that use it.
Deleting one turns those lanes off, and the page says which.

A preset's tab keeps its environment after a daemon restart, and a resumed
agent keeps the arguments its CLI documents as session settings: Claude
Code's `--model` and `--effort`, Codex's `-m` and `-c`, pi's `--model`.
OpenCode drops `-m` on resume, but OpenCode picks the model and variant of
the session's last message when it opens one, so the preset's model stays.

Tabs and chats start from the daemon's environment without the session
markers of whatever started the daemon, so a Claude Code in a tab is a
session of its own even when the daemon started from another Claude Code.
The list is `Markers` in `internal/agentenv`: Claude Code's `CLAUDECODE`
and `CLAUDE_CODE_CHILD_SESSION` family, Codex's `CODEX_THREAD_ID` and
sandbox flags, and terminal ids such as `TERM_SESSION_ID` and
`GHOSTTY_SURFACE_ID`. Ghostty's resource paths and shell integration
settings still pass through. A preset's or tab's `env` still sets any of
them.

### The guard

The guard stops an agent from running the commands that are yours to run:
`git push`, `gh pr merge` and `gh pr create`, `terraform` and `tofu`
`apply` and `destroy`, `kubectl apply` and `delete`, and `helm install`,
`upgrade` and `uninstall`. Turn it on for one tab with `--guard`:

```sh
pitwall new --guard -- claude "fix the flaky test"
pitwall worktree new login-fix --guard -- codex "fix the login redirect"
```

`guard = true` in a preset does the same. With `guard_workers = true` under
`[agents]` (or **Guard workers** in Settings), every tab an agent opens
with `pitwall worktree new` gets the guard, so an orchestrator's workers
can't push or merge. It is off by default. One part of the guard, the
[secrets rule](#the-secrets-rule), is on for those tabs without it.

When the agent asks to run a denied command, the hook answers with a deny
and a reason, `` pitwall guard: `git push origin fix` is for the human; stop
and ask. `` The agent reads the reason and the call never runs. Every other
call goes through as before. Add your own patterns under `[agents]`:

```toml
[agents]
guard_deny = ["npm publish *", "docker push *"]
```

`*` matches any run of characters and `?` one; a trailing ` *` also matches
the bare command. These patterns add to the list. Nothing in `config.toml`
can lift a built-in one, and a config with problems still leaves the
built-in list on.

The guard covers Claude Code and Codex through their `PreToolUse` hook,
pi and omp through pitwall's extension, and OpenCode 1 through pitwall's
plugin. A guarded tab fails closed: the daemon that starts it refuses,
with the fix, unless that agent's guard is installed in the config folder
it reads. For Claude Code and Codex that is `CLAUDE_CONFIG_DIR` or
`CODEX_HOME` as the tab, its preset or its profile sets it, else
`~/.claude` or `~/.codex`.
Before every guarded start, the daemon also runs the pitwall the hook
names as `pitwall guard` on `git push origin main`, which every guard
denies, and starts the tab only when it exits 2 within 3 seconds. A
binary that cannot start on that machine, such as a desktop build on a
server without its graphics libraries, refuses the tab with the reason.
`pitwall doctor` and the host check run the same test.
For a profile's folder, run `CLAUDE_CONFIG_DIR=<folder> pitwall hooks
install` (or `CODEX_HOME=`). This holds for a resume after a restart and
for a worker the fleet's big lane replaces, which keeps the guard of the
worker it replaces. Relative config paths resolve from the tab's working
folder, and the default config folder follows the tab's home override.
The hook must run synchronously for every tool. Guarded Claude Code
launches refuse `--bare`, `--safe-mode`, `--settings`,
`--setting-sources` without `user`, and `CLAUDE_CODE_SIMPLE`: those can
skip or override the user hooks that pitwall checks. Remove those options
to use the guard. `pitwall doctor` shows a guard line per agent. Codex
also needs `/hooks` once to trust the hooks, which pitwall cannot check. Claude Code and Codex
decide for themselves what a hook that cannot run means, and both let the
tool run, so a pitwall that breaks after a guarded tab started goes
unnoticed there until the next guarded start tests it.

pi and omp use `PI_CODING_AGENT_DIR`, else `~/.pi/agent` and
`~/.omp/agent`. pitwall installs and checks OpenCode's plugin in
`OPENCODE_CONFIG_DIR`, else `$XDG_CONFIG_HOME/opencode` or
`~/.config/opencode`. Their current,
unedited extension or plugin must be present and name a pitwall that
passes the same test. When that pitwall cannot answer later, because it
was removed, exits with another status than 0 or 2, is killed or takes
over 5 seconds, the extension or plugin denies the command with
`pitwall guard could not check this command (<why>); denied because the
tab is guarded`. Copies from v0.2.13 and earlier allowed the command
there, and copies that predate the guard have none, so neither counts;
run `pitwall hooks install` with the same directory override to update
them. Copies from v0.2.14 to v0.6.6 still count for a guarded tab but lack
the [secrets rule](#the-secrets-rule) until you update them. pi and omp launches with `--no-extensions` are refused.

OpenCode must report a version in series 1, at least 1.4. OpenCode 2 runs
plugins in one background service that every OpenCode window shares, so
pitwall can't tell a guarded tab's calls apart there and refuses it.
An unknown OpenCode version is refused too. Gemini CLI, Cursor and the
other agents have no guard.

The guard is a seatbelt, not a sandbox. It reads the command the agent
asks to run, split on `&&`, `||`, `;`, `|`, `&` and newlines, with leading
`VAR=value` dropped, and `env` with its options and assignments too, so
`env -u NAME git push` is denied like `git push`. A command that hides the
push gets through: `echo $(git push)`, `eval "git push"`, `sh -c 'git push'`
typed as one string, a script that pushes, or an alias. A deny is not an answer to a
permission prompt: the guard never allows anything, and pitwall still
never answers a prompt for you. Use it to catch an agent that forgot its
instructions, and keep credentials an agent must not use out of its
environment.

#### The secrets rule

What a command prints lands in the agent's transcript, on disk and at its
provider, and the environment of a tab often holds tokens. The secrets rule
denies the commands that print it, or that print other processes'
arguments:

- `env` with no command to run, `env -u NAME` included, and `printenv` with
  or without a name
- `ps` forms that show arguments or the environment: `aux`, `-ef`, `-f`,
  `e`, `-O`, `-o` with `args`, `cmd` or `command`, and any option without a
  dash, `-x`, `-ax` or a bare pid, unless `-o` picks other columns
- `pgrep -a`, and `pgrep` with both `-l` and `-f`
- a command that reads `/proc/<pid>/environ` or `/proc/<pid>/cmdline`,
  `/proc/self` and a loop's `$p/environ` or `$p/cmdline` included

A redirect or a pipe does not lift it. The deny names what to run instead:
`pgrep -c -f PATTERN` to count processes, `ps -p PID -o pid,stat,etime` to
look at one, `env -u NAME cmd` to run a command without a variable, and
`[ -n "$NAME" ] && echo set` to check that one is set.

The rule is on by default in every tab an agent opens with `pitwall
worktree new`, on this machine or with `--host`, and in the tabs of
[automations](config.md#automations), `guarded = false` ones too. The agent
that takes over such a tab, in a later stage or a respawn, keeps it. Turn it
off with `guard_secrets = false` under `[agents]`, or **Keep secrets out of
workers** in Settings. A guarded tab always has it.

It does not block `git push` or `gh pr create`, and unlike the guard it
never refuses a start. An agent without pitwall's hook, extension or plugin,
one that pitwall cannot guard, or a host with an older pitwall starts as
before, without the rule. pi, omp and OpenCode let a command run when
pitwall cannot check it. Codex's TUI runs hooks in a background server its
windows share, with the variables of the tab that started that server, so
start Codex workers with `--no-daemon`, or with `codex exec`, to be sure of
the rule and of the guard.

pitwall sets `PITWALL_GUARD_SECRETS=1` for it, and `PITWALL_GUARD=1` for the
guard. It reads quotes, heredocs, `$(...)`, `sh -c '...'` and wrappers such
as `sudo` and `timeout`, so `git commit -m "ban env"` runs and
`bash -lc 'env | sort'` does not. It is a seatbelt too: a script file, an
alias, a command over ssh or in a container (`docker exec c env`),
`export -p`, `echo "$TOKEN"` or a program that reads its own environment all
get through.

### Fleet mode

Fleet mode lets an orchestrator agent start workers by a task's size, and
keeps an eye on them while they run. Turn it on in **Settings, Fleet**, or
under `[fleet]` in `config.toml`. It is off by default.

```toml
[[agents.preset]]
name = "Quick"
agent = "codex"

[[agents.preset]]
name = "Standard"
agent = "agy"

[[agents.preset]]
name = "Deep"
agent = "claude"
args = ["--model", "opus", "--effort", "high"]

[fleet]
enabled = true
contract = "~/fleet/contract.md"   # goes before every --lane brief
escalate = "parent"                # or "respawn", "off"
routing = "static"                 # or "auto"
limit_fallback_at = 85             # percent used in any current limit window

[fleet.concurrency]                # running fleet workers per agent, 0 for no cap
claude = 3
codex = 4
agy = 2

[fleet.small]                      # one clear pull request, mechanical work included
preset = "Quick"
fallbacks = ["Standard", "Deep"]
timebox = 30

[fleet.normal]                     # normal work
preset = "Standard"
fallbacks = ["Deep"]
timebox = 60

[fleet.big]                        # whole features, investigations, risky changes
preset = "Deep"
timebox = 120
```

Each lane names a primary [preset](#agent-presets). Lanes ship empty, and a
lane without a primary preset is off. Use `fallbacks` to list other presets
in order. Static routing, the default, always starts the primary preset.
Auto routing starts the first preset in the list that passes three checks:
its agent's usage is under `limit_fallback_at` (85 by default), the agent
has fewer running fleet workers than its `[fleet.concurrency]` cap, and
the agent is not cooling down.

Usage means the limit windows Settings, Usage shows under Limits: Claude
Code's and Codex's windows and Antigravity's quota groups. Any window at
or past the threshold makes the preset ineligible. A Codex Spark model,
versioned or not, checks the Spark quota instead of the general Codex
window. An agy preset checks the quota group whose model list has its
model; when agy lists no models for a group, the group's name is matched
against the model's vendor, such as Claude or Gemini.
pitwall reads agy's quota with the daemon's own environment, so it applies
to presets on the default account profile only: an agy preset with another
profile has unknown usage, even when its model is in a group Settings
shows. A missing or stale report, or an agy model no group covers, leaves usage
unknown: the preset stays eligible and its route records usage as unknown.
Agents with no quota to read, such as Gemini, Pi or OpenCode, are held back
only by their cap and cooldowns. A lane worker that reports a rate-limit
error, through its usage-limit message or an API error line such as
`API Error: 429`, puts its agent on cooldown for that account profile
until the reset it names, or for 15 minutes. Ordinary replies and user
tabs start no cooldown. When no preset passes, the launch fails with each
preset's reason. When usage blocked a preset, the error adds the earliest
known time one such preset has all of its blocking windows reset. A preset
blocked by several windows counts its latest reset, and one with a
blocking window whose reset is unknown does not count. A cap or a cooldown
can still refuse a retry at that time; a cooldown's end shows in that
preset's reason. Static routing and `--driver` skip
all three checks.

**Settings, Fleet** sets the same things. Each lane lists its presets in
the order to try them, primary first: **Add preset** appends one, the
arrows move one up or down, and × removes it. A lane that names a missing
preset lists it, marked, with its × to remove it. **Routing** picks Static
or Auto, the limit threshold and caps take typed values as well as their
step buttons, each lane's timebox moves 5 minutes per step button, and **Escalate repeat red** picks Tell parent,
Respawn or Off. **New preset** opens the preset editor in Settings, Agents.
`pitwall worktree lanes` lists the lanes, and the pitwall skill tells an
orchestrator agent to route by size, one worker per task:

```sh
pitwall worktree new login-fix --lane small -- "Fix the login redirect. FEAT-123 has the steps."
```

A lane with `host = "box"`, a `[[hosts]]` name, starts its workers on box,
as `pitwall worktree new --host box` does; `--host local` keeps one here.
The worker takes this machine's timebox and `nudge` with it, and box's
daemon nudges it once past that timebox whether fleet mode is on there or
not. The line past twice the timebox does not reach the parent tab here.
This machine prepares the launch from its own lane. Box routes the worker
again with its own `[fleet]` lanes, limits and caps when fleet mode is on
there, it has the lane and its routing is auto; `--routing` or `--driver`
make box route it too, and then box needs the lane. Otherwise box runs the
command prepared here. Escalation follows box's own `[fleet]` and needs
fleet mode there. It picks from box's lane of the same name and box's
`big` lane, and with neither it retries the worker's current preset, as
long as box has a preset of that name.

The words after `--` are the brief. pitwall starts the lane's preset with
the brief as its prompt, and puts the contents of the `contract` file
before it. Run on this machine, `pitwall worktree new` sends the daemon
the absolute path your shell's `PATH` finds for each agent the lane could
pick, and resolves a relative `contract` path from your current folder. An
agent your `PATH` does not find is left to the daemon's own lookup. A contract holds what every worker should
do, for example:

```markdown
Work only in this worktree. Commit on its branch with a message that says
what changed. Run the tests before you push. Open a pull request when the
tests pass, and stop there: the orchestrator reviews and merges.
```

A worker on a lane that runs past the lane's `timebox` (minutes) with no
pull request open or merged gets one nudge, typed at its prompt as
`pitwall send` does. Set its words with `nudge`. Past twice the timebox,
still with no such pull request, the tab that started it gets a line from
pitwall. A closed pull request does not count. Each happens once per
attempt: a respawned worker starts a new timebox, with its own nudge and
line. A daemon restart keeps track of what was sent, and `timebox = 0`
turns both off for that lane. A [local-only](#local-only-work) worker gets
a nudge that doesn't ask for a pull request, and nothing once it is done.

With `send_failures_on_fail` or its older name `auto_send_failures` under
`[git]` on and `escalate` not `off`, pitwall sends a lane worker's failed
checks to its agent for at most two distinct failing commits. Once pitwall has
queued failure prompts for two, an open pull request that fails on a
commit it has not sent escalates the worker. A failed fetch or a busy pane
can leave a commit uncounted. `escalate` decides what happens:
`parent` (the default) tells the tab that started it. `respawn` picks one
preset: the next one in the worker's lane list, else the `big` lane's
primary, else the worker's current preset. It starts that preset as a
fresh agent in the same worktree, with the branch's diff stat, the failed
checks and the old agent's last screen as its brief, then closes the old
agent. The new agent gets its own two sends, and a worker that moved to
the `big` lane's preset takes the big lane's timebox. Each task escalates
once, and a daemon restart keeps that. When the new agent fails to start,
the old one keeps running and the parent tab gets the line instead. `off`
turns escalation and its two-send limit off, so a worker gets every
failing commit's checks as any tab does.

When two workers of one orchestrator have commits that would conflict on
merge, the orchestrator's agent gets a line from pitwall once its turn ends:

```text
pitwall: worker #4.1 fix-login (FEAT-12) and worker #5.1 logout (FEAT-13) would conflict in internal/proto/proto.go. Stack one branch on the other, or rebase the upper one if they are stacked already, or give one worker the file.
```

It needs no pull request. A worker belongs to the tab whose plan holds its
task, else to the tab that started it. When a worker's pull request, or its
task in the plan, has the other's branch as its base, the line says which
branch to rebase instead. Each pair and file is told once per pair of tabs,
a daemon restart included: two workers that move to new branches and
conflict in the same file again send nothing. One check that finds several
conflicts sends one line. Sharing a file that merges cleanly sends nothing, nor does
uncommitted work, which can still change, or a worker whose pull request
merged, or two workers of one [race](#races). `conflict_exclude` lists path globs to leave out, for files nearly
every branch changes; it is `["CHANGELOG.md"]` until you set it.
`pitwall fleet ls` lists every overlap between workers, uncommitted ones and
excluded files included. The line needs fleet mode, and `conflict_radar =
false` under `[git]` turns it off. An orchestrator in a chat, or on another
machine than its workers, gets no line.

When a worker starts, pitwall records the preset it picked and why, and
the presets auto routing skipped, each with its reason. Routing happens
only at launch: pitwall never switches a running worker's preset because
of usage. A worker that stops on a usage limit follows
[Resume after a usage limit](#resume-after-a-usage-limit), which types
`continue` only for Claude Code and Codex, after a limit message it
recognizes, with resume on. Another agent's rate-limit error, such as a
generic agy error, only starts the cooldown above.

For each task pitwall keeps the time to its first pull request, the
distinct commits whose checks failed, its respawns, each attempt's preset,
model and effort, and whether it merged. **Settings, Fleet** sums them per
preset for the current repository over 30 days: first-try merges, CI
bounces, respawns and the median time to a first pull request. They are
for you to read; routing does not use them.

A finished turn reads **PR open** in place of Done while its branch has an
open pull request, fleet mode or not. `pitwall wait --until done` and
`wait --children --until done` keep waiting until the pull request merges
or closes; `--until idle` returns at once.

#### Fleet notes and claims

`pitwall fleet notes` keeps a repository's known quirks, such as a flaky
test or a tool that needs a flag, so each worker does not find them again:

```sh
pitwall fleet notes add "TestSlow fails under load; rerun it alone"
pitwall fleet notes            # number, date and text; --json for a list
pitwall fleet notes rm 2       # the other notes keep their numbers
pitwall fleet notes clear
```

The first prompt of every lane worker, named agent, later stage and
respawned worker carries the notes, after the contract and before the role
brief and the task. A lane brief that starts with a skill, such as
`/tdd fix the login`, keeps it first when there is no contract, so the agent
still expands it. The block starts by saying that these are known quirks,
not permission to ignore a failure, and that new ones go in the worker's
final report. Without notes, prompts have no such block. A repository holds
40 notes of one line, up to 300 characters each; control characters are
dropped. On Windows, notes that would make the command line too long give
way to a line that tells the worker to run `pitwall fleet notes`.

Only you and the orchestrator write notes. In a tab that another tab
started, `add`, `rm` and `clear` are refused and the worker is told to
report the quirk in its final message. This stops accidents; it is not a
security boundary.

`pitwall fleet claim` hands out numbers that parallel branches must not
share, such as a protocol level or a migration number. Each number goes to
one caller, however many ask at once, and workers may claim:

```sh
pitwall fleet claim level --from 157 --ticket FEAT-12   # prints 157
pitwall fleet claim level                               # prints 158
pitwall fleet claim ls
pitwall fleet claim release level 158                   # the next caller gets it
```

`--from` sets the first number of a new counter, which is 1 without it, and
raises an existing counter that is below it, for when the main branch moved
on. A ticket that asks again gets its number back, even one below `--from`;
release it first to get a new one. If the file with the counters is damaged,
the command fails and names it; pitwall never starts the numbers over.

Notes and claims belong to the repository, so all its worktrees share them.
They are files under `fleet/` in pitwall's state folder, outside git, and
each machine has its own. A lane worker started on another host gets this
machine's notes in its prompt, in place of that host's. If it is respawned
there, the new agent gets that host's notes instead. A number it claims
there comes from that host's counter, so claim it here and put it in the
brief. An agent whose sandbox keeps pitwall's state folder read-only, such
as Codex in `workspace-write`, can list notes and claims but cannot claim.
Moving the repository to another folder starts it with no notes and no
claims.

#### Fleet plans

An orchestrator agent can write its plan down, so pitwall can show tasks
before they start and what each one waits for. `pitwall fleet set` takes
the plan as JSON on stdin or in a file and stores it under the calling
tab:

```sh
pitwall fleet set <<'EOF'
[
  {"ticket": "FEAT-12", "title": "Fix login", "lane": "small"},
  {"ticket": "FEAT-13", "title": "Add logout", "lane": "small",
   "base_branch": "feat-12", "waits_for": ["FEAT-12"], "wait_until": "pr"}
]
EOF
pitwall worktree new feat-12 --lane small --host local --ticket FEAT-12 -- "Fix the login redirect."
# once FEAT-12's pull request is open, stack FEAT-13 on its branch:
pitwall worktree new feat-13 --from feat-12 --lane small --host local --ticket FEAT-13 -- \
  "Add logout. Open the pull request with gh pr create --base feat-12."
```

The plan describes the work; it launches nothing. `pitwall worktree new`
starts each worker, and its own flags choose what runs: `--lane`,
`--routing` and `--driver` pick the preset, and `--from` the branch the
worktree starts from. A row's `lane`, `driver`, `branch` and `stack` do
not change the launch, and pitwall never sets a pull request's base: the
worker or you set it when opening the pull request, as the brief above
asks. A row's `base_branch` is the base you intend. Until the worker has a
pull request, its diff stats count against that branch when it exists, and
from then on against the base the forge reports.

`--ticket` takes a task out of the queue only when the worker starts on
this machine, from a pane of the tab that owns the plan, and that plan has
a task with the ticket. `--host local` keeps the start here when the lane
names a host. Otherwise, as for a start sent to another host or an unknown
ticket, the ticket is only recorded on the tab, and the map shows it
there. Starting a task again returns its open worker tab. Once that tab
closes, or when the task points at a missing tab with no recorded start,
starting the task again is refused: run a [fix round](#fix-rounds) to go
on with its branch, or remove the task and add it again to start another
worker. The removal must leave a valid plan, so change other
tasks' waits on it in the same `fleetSet` patch.

`waits_for` names tasks by ticket, each a string or an object such as
`{"task": "FEAT-12", "until": "ci"}` whose `until` overrides the row's
`wait_until`. `wait_until` is `pr` (its pull request is open), `ci` (its
checks pass) or `merged` (its pull request merged), the default. pitwall
checks that each named task exists and that the waits form no cycle, and
the map shows what a queued task waits for. pitwall does not hold the
launch back: the orchestrator decides when to start the next task.

A row with `"local": true` is [local-only](#local-only-work): its worker is
told not to push or open a pull request.

A row can name a `stack`, a branch several tasks land on through one group
pull request. While the orchestrator's tab is open, pitwall reuses the
pull request lookup of a tab on the stack's branch in the same repository,
when that lookup found the stack's pull request number (or, for a stack
with no number, looked it up by the stack's branch). Otherwise it polls the group pull request by number,
else by branch, in the orchestrator's repository. Closing the orchestrator
stops that polling, though the plan stays. Setting a row
again with a known ticket replaces that task's plan fields and keeps its
worker and outcome. `pitwall fleet ls` lists the plans, `pitwall fleet clear` drops one without closing its workers, `pitwall fleet ask <worker>` asks a worker (by tab address, `@pane` or ticket) for its status through the normal delivery queue, and the plan survives closing and reopening its orchestrator. A tab that takes a closed orchestrator's workers over with `pitwall adopt` takes its plan too. Plans change only over the local socket; the browser and the phone can read them.

#### Local-only work

Use `--local` for work that stays on its branch, such as a stack you push
yourself:

```sh
pitwall worktree new feat-12 --as engineer --local -- "Fix the login redirect."
```

The worker's first prompt says to commit on the branch and not to push or
open a pull request, even where another instruction says to. Each later
stage, respawn and [fix round](#fix-rounds) gets the same line, also after a
daemon restart.
Your brief and your `[fleet] contract` still go in as you wrote them.

`--local` needs `--as` or `--lane`, since pitwall doesn't write the prompt of
a command you pass yourself. On another host, the start check skips the push
checks. A plan row with `"local": true` does the same
for the worker started with its `--ticket`. Setting it on a running task
covers that worker's later stages, respawns and fix rounds, not the prompt it already
has. Once a task's worker is local-only it stays so while its tab is open,
even if a later `fleet set` leaves the field out.

A local-only worker that ends its turn with commits, or with `DONE`, reads
as done. The fleet view shows **done, local only** and doesn't list it as
unpushed, silent or missing a pull request. In a chain, each stage before
the last still needs `DONE` to hand off.

`--local` changes the prompt and how the finished worker reads. It blocks
nothing. Add `--guard` to deny pushes and merges.

#### Fix rounds

When a review sends work back, `pitwall fleet fix` starts a fresh agent on
the worker's branch instead of filling the old agent's context further:

```sh
pitwall fleet fix FEAT-12 --review review.md --rejected "Keep the redirect target in a cookie"
```

The worker is a tab address, `@pane` or ticket. Its tab may have closed, as
finished workers do after `close_done_workers`. pitwall then opens the tab
again in its worktree, which must still exist and be on the worker's branch.
pitwall keeps the newest 200 closed tabs, for 30 days; past that the
command says so and names the worktree when it finds it. The new agent gets
the worker's preset, role, skills, guard and account profile, and
`--preset` picks another preset. Another agent split beside the worker is
left alone. In a chain of [stages](#stages) the round goes to the last stage
that wrote code, and the stages after it run again. `--review -` reads the
review from stdin.

The new agent's first prompt has the contract and the role's brief, and then:

1. the original task
2. the previous agent's last report, from the reply `pitwall read` keeps or
   from the stored Claude Code or Codex session
3. the review
4. the branch's diff stat
5. the rejected approaches, a line each
6. what to do: fix the findings, say which ones it rejects and why, then
   commit, or commit and push when no later stage follows and the task
   is not [local-only](#local-only-work)

pitwall cuts the task to 24 KiB, the report to 12, the review to 32, the
diff stat to 6 and the rejected approaches to 8, and marks each cut. The marks
on the report and the review name a file with the full text. On
Windows, where a command line holds about 32,000 characters, it cuts them
further until the prompt fits. When it has no text for a part, the prompt
says so. It has no original task for a worker that got its task by a
message, or whose agent was already replaced before this command existed.

`--rejected` takes one approach and repeats. pitwall keeps them with the
task, and with the worker's tab once no plan has the task, so later rounds
list them without passing them again. Each round
restarts the lane's timebox and counts as a review round, apart from the
respawns for failed CI. The new agent gets its own two sends of failed
checks, and a task still escalates once.

A worker that is mid-turn, waits on you or has a background task running is
refused unless you pass `--force`. One waiting for a sign-off, or between
two stages, is always refused. If the new agent cannot start, the old one
keeps running, or its tab stays closed, and the command exits 1 with the
reason. Only the tab that owns the worker may run a round, or your own
shell: a pane without an agent, in a tab no other tab started. pitwall goes
by `$PITWALL_PANE`, so a command run without it counts as your shell. A
worker started without a preset needs `--preset`, and a worker on another
host needs the command run there.

#### Races

When a command can measure a problem and there are several ways to attack
it, race them: each worker takes one direction from the same commit, and
the check's numbers pick the winner.

```sh
pitwall race start parse-speed --check "sh bench/parse.sh" --lower -- \
  "Make the markdown parser faster. All tests must still pass." \
  "Cache the inline parse per block." \
  "Replace the regular expressions with a hand-written scanner."
pitwall race score parse-speed      # when every worker has committed
pitwall race ls
```

Don't race without a number. When the result is a matter of taste, when
the task has one obvious approach, or when the number is only part of what
you want, start one worker instead: a race costs two to four times as much
and answers only what its check asks. Put what must not break in the check
itself, such as `go test ./... >&2 && sh bench/parse.sh`, because a nonzero
exit disqualifies a branch.

`start` resolves `--from`, or the default branch, to one commit and starts
two to four workers from it on `<name>-1`, `<name>-2` and so on. Each one
starts as `pitwall worktree new --as --local` starts it, so the cast, the contract,
the role's skills and the guard apply. The role is `engineer` unless `--as`
names another, and `--preset` runs the engineer on a preset you name. Each
brief has your shared text, that worker's direction, the check, which way
is better, and the rule not to edit the check or what it measures. It also
tells the worker not to push, and to end with `READY TO SCORE` instead of
`DONE`, because `DONE` would hand its tab to the role's next
[stage](#stages). Wait for the workers with
`pitwall wait --children --until idle`.

**The score.** The check runs with `sh` at the top of the worktree. Its
score is the last line of its stdout that is a number and nothing else,
such as `1532`, `0.84` or `1.2e6`. `12 ms` and `NaN` don't count, and
stderr is ignored. pitwall records the command at the start and always runs
that copy. It compares each branch with the base commit and flags a branch
that changed a file the command names, also through `$PWD/` or another
folder only the shell knows. It can't see files that `make`,
`npm` or a script reads, so name the script that measures.

**The runs.** `score` runs one check at a time, the base first in every
round: base, 1, 2, base, 1, 2. A machine that slows down then slows them
all. The base runs in a temporary worktree under `.worktrees`, which
pitwall removes afterwards, also after an error or Ctrl+C. It is a plain
checkout without your `[worktrees]` setup or copied files, so let the check
install or build what it needs. Each branch runs in its own worktree at its
last commit, and `score` refuses to start while one has uncommitted files,
including files a check left behind that git doesn't ignore. A branch that
gets a commit or an edit while it is scored is disqualified. Each run gets
10 minutes; `--timeout` changes that. When a run ends, pitwall kills what
the check left running, so it can't disturb the next one. On Linux and
macOS that misses a process that moved to a session of its own, as
`setsid` does, so let the check stop those itself. On Windows the check
needs `sh` on the PATH, which Git for Windows has. Score when the machine
is quiet.

**The winner.** A branch beats the base only when both hold:

- its median is better by more than the larger of the two spreads, where
  the spread is the interquartile range (the middle half of the runs), and
- its worst run is better than the base's median.

When several branches beat the base, the same rule compares them. One that
beats all the others wins, and otherwise the best ones tie. Each side needs
at least 5 runs, since fewer don't show how much the check varies; the
default is 7. No clear winner is a normal result and exits 0.

Noise can still win now and then. These are the odds that at least one
branch that changed nothing beats the base, simulated with normally
distributed noise:

| Runs        | 1 branch | 2 branches | 4 branches |
| ----------- | -------- | ---------- | ---------- |
| 5           | 3.7%     | 6.6%       | 10.8%      |
| 7 (default) | 1.1%     | 2.1%       | 4.0%       |
| 10          | 0.2%     | 0.3%       | 0.8%       |

Use `--runs 10` for a noisy check, or when a small gain matters. Scoring
again until something wins brings the odds back up.

A branch whose check exits nonzero, times out, prints no number or leaves a
process holding its output open, or whose worktree is gone, is disqualified,
with the reason. If the base fails, there is no result. pitwall never
merges, deletes or closes anything here: it prints the `git diff` that
shows the winner's change, and the rest is up to you. The workers are
[local-only](#local-only-work), so push the winner's branch and open its pull
request yourself. The race is recorded under `races` in pitwall's state folder, so `score` works
after the tabs close, as long as the worktrees are still there.

#### Fleet retro

When a run is over, `pitwall fleet retro` shows what it repeated. Run it in
the orchestrator's pane, or name the tab with `--tab`:

```sh
pitwall fleet retro                      # facts, then proposals
pitwall fleet retro --no-agent           # facts alone, no model call
pitwall fleet retro --since 6h --preset Opus --out retro.txt
```

For each worker of the plan it prints the ticket, title, role, model,
preset, the distinct commits whose checks failed, respawns, review rounds,
time to the first pull request, how the pull request ended and the final
report. A [local-only](#local-only-work) worker reads as that, not as one
without a pull request. A worker whose tab closed is listed too. pitwall keeps reports in
memory, so after a daemon restart, or when a tab closed before its worker
was done, the line reads **report gone** with the reason. Only for an agent
without a hook that reports its final message (Cursor CLI, Amp, Aider) does
the report hold the text its screen had when the tab closed. Tickets that no
tab on this machine took, such as those of workers on another host, are
named without facts. Below the workers it lists the
[fleet notes](#fleet-notes-and-claims) of the orchestrator's repository that
a report brought up again although they were there when the worker started. A
note from a pitwall that saved only its date counts from the next day on. The
check compares words, so read it as a hint.

Then one headless agent reads those facts and proposes at most five
changes, each with the tickets that showed it:

- **code**: a change to the repository that removes the cause.
- **rule**: a line for the brief every worker gets.
- **note**: a fact worth knowing beforehand, with the
  `pitwall fleet notes add` command that records it, quoted for your shell.
  Text that no quoting makes safe, such as a backslash on Linux and macOS,
  comes without a command.
- **drop**: a note, rule or step that cost time and helped nobody.

pitwall drops a proposal that names a ticket outside the run and says so.
It applies nothing: no notes, skills, briefs or memory change until you or
the orchestrator change them.

The agent is the orchestrator's own, on its cheapest model, billed to its
plan. `--preset` picks another one. It gets the facts and final reports,
never a transcript, with secrets redacted and each report cut to 4,000
characters. It runs in an empty folder. Claude Code runs with no tools.
Codex runs in its read-only sandbox, without your `config.toml` and its MCP
servers, and with its shell, web search, app, plugin, browser, computer and
image generation tools off. It keeps a few others, such as `apply_patch` and
`view_image`; in our test it could not read or write a file with them.
pitwall cannot take the shell from other agents, so with an Antigravity
orchestrator name a Claude Code or Codex preset.

#### Named agents

Named agents let a fleet cast workers by role instead of naming a preset on every
launch. Pitwall ships built-in roles (`orchestrator`, `designer`, `frontend`,
`engineer`, `mechanic`, `reviewer`, `qa`, `docs`, `investigator`) and layers
custom or overridden Markdown agent files from `~/.config/pitwall/agents/` (or
`$XDG_CONFIG_HOME/pitwall/agents/`) and the repository's `.pitwall/agents/`.
Start one in a new worktree with `--as`:

```sh
pitwall worktree new design-card --as designer -- "Design the settings card."
```

At start, pitwall computes each model's scores from the shipped boards plus any
`[models.<id>]` overrides, filters out disabled `[models] providers_off`,
missing CLIs and models at or past the fleet quota threshold, reads any cycle
cast set on the calling tab's fleet plan with `pitwall fleet cast
<agent>=<model>...` (`--clear` empties it, and new plans start empty), and for
an `other_family` role such as `reviewer` resolves the lane's author family so
another family reviews the work. The cast resolves to the matching
`[[agents.preset]]` at the agent's effort; if no matching preset exists, the
start fails with the model and preset needed. The worker records its agent name,
loaded skills and cast reason (`pinned`, `cast`, `auto`, `other-family`,
`same-family` or `author-unknown`), shown in the fleet inspector and on the
sidebar hover card.

The first prompt always puts parts in this order: skills first (so `agy` expands
them at the start), then the `[fleet] contract`, then the repository's
[fleet notes](#fleet-notes-and-claims), then the agent file's body, then the
task after `--`. Skills come from `[agents] skills` plus the agent's
own skills. Claude Code slashes the first skill and pastes the `SKILL.md` body
of the rest, Codex pastes every `SKILL.md`, and `agy` slashes every skill.
Before starting, pitwall blocks if a user-picked skill is missing for the chosen
CLI and warns and skips if a built-in default skill is missing. When a session
resumes on a CLI that does not keep skills across resume (such as Codex),
pitwall pastes the worker's loaded skills back into its first resumed turn.

Inspect casting and scores at any time:

```sh
pitwall agents ls               # source file, pick, reason and skills (--json)
pitwall agents why engineer     # per-axis score x weight, total and exclusions
pitwall models --sources        # scores per model and axis, with boards
```

##### Stages

A named agent's `hands_off_to` field defines a multi-stage chain in one
worktree and branch. For example, starting a worker with `--as designer` sets
up the chain `designer -> frontend -> reviewer -> qa` (or the explicit
`stages` list on a matching `pitwall fleet set` task).

When `designer` ends its turn with `DONE`, pitwall opens a sign-off form over
the tab through `pitwall form` with the designer's summary, design spec path
and screenshots from the report or `design/`. Choose **Build it** to replace
the designer pane with the next stage (`frontend`), cast through the roster
with the spec path, the designer's last report and your note carried into its
first prompt, or **Send back** with a note to keep the lane on `designer` and
queue that note through `pitwall send`.

All later hand-offs follow `hands_off_to` automatically on `DONE` (`frontend`
to `reviewer`, `reviewer` to `qa`), casting `other_family` roles such as
`reviewer` from a family other than the stage that wrote the code. When a stage
has no next agent, `DONE` ends the chain and the lane reads `done`.

A `reviewer` stage needs a verdict as well as `DONE`: a line that starts with
`Verdict: SHIP` or `Verdict: FIX`, or with the bare word and punctuation, such
as `FIX, two findings`. More text may follow it. Lines in lists, code blocks
and sentences don't count, and the last verdict line wins. `FIX` hands the work
back to the stage that wrote the code. With no readable verdict, or a `FIX` no
earlier stage can take while a later one waits, the chain stops there. The tab
needs you and says why, `stage_chain` reads `reviewer ● (no verdict)`, and
pitwall tells the orchestrator once. If that reviewer later ends with
`BLOCKED: <why>`, its reason takes the place of the missing verdict. The chain goes on when the reviewer ends a
later turn with a verdict, and what it reported before goes along.

Only the pane pitwall started for a stage can end it. A `DONE` from an agent
split beside it changes nothing, also after a daemon restart. That pane can be
gone: closed, exited, a shell since its agent could not resume, or restarted
with `tmux respawn-pane`. A `DONE` from any other agent in the tab then stops the chain at `engineer ● (pane unknown)`,
whatever the stage, a worker of one stage included, and pitwall tells the
orchestrator once. The same happens to a hand-off or sign-off that a restart
finds without its pane; the sign-off ends and the stage keeps its spec. State saved by an older pitwall does not name the pane:
a tab with one agent pane uses that one, and a tab with more stops the same way.
Check the work, then use **Respawn as** in the fleet view to run the stage
again, or `pitwall fleet fix` to send it back.

The next stage's prompt quotes the task you gave the first stage, up to 24 KiB
of it, so a reviewer can check the work against it and the last stage sees a
rule such as "don't open a pull request". It also has up to 32 KiB of the
report. Both are cut shorter on Windows. A longer report is cut with a line that names the file with all of it, in
`stage-reports` under pitwall's state folder. The diff stat is cut at 6 KiB. On
Windows the hand-off fails with a notice when even a cut report does not fit. pitwall redacts secrets in those
files and deletes them after 30 days.

Messages from `pitwall send`, the chat or the phone that still wait for a stage
when it ends go at the end of the next one's first prompt, each with who sent
it. A message with an image cannot, nor one that makes the prompt longer than
120 KiB, or about 32,000 characters on Windows. pitwall tells the agent that
sent it, and shows a notice. If the next agent does not start, the messages keep
waiting for the old one. Fix rounds and respawns do the same.

Stage state
persists across daemon restarts. `pitwall ls --json` reports `stage`, `stages`
and `stage_chain`, and the fleet inspector shows the chain progress (for
example `designer ✓ → frontend ● → reviewer → qa`).

Each stage's first prompt tells it whether a later stage follows: stages with a
next stage are told to commit on the branch without pushing or opening a pull
request, while the last stage (or a named-agent worker with no next stage) is
told to push the branch and open the pull request unless its brief says
otherwise. With [`--local`](#local-only-work) no stage is told to push, and a stage with a
next stage is still told that one follows. When a stage hands off, pitwall keeps the replaced pane's last reply
for `pitwall read @<pane-id>` until the daemon restarts or closed-tab history
evicts it, and `pitwall wait --children` lists each finished stage's pane id on
the worker's line (for example `(engineer @<id>, reviewer @<id>)`) so an
orchestrator can read every stage's report.

##### Faces

Every worker cast as a named agent shows its face in place of the agent mark,
with the model family mark (Claude, Codex, Antigravity and so on) moved to a
small lower-right corner badge. Workers without a named agent keep the regular
agent mark unchanged.

Faces appear at four sizes: 16 px in the sidebar, worker sub-rows, board cards
and inspector header; 20 px on fleet lanes, working station heads, hover cards,
crew items and the fleet **Company** row; 32 px in the inspector **Cast**
section, in-window notification toasts and phone rows; and 48 px on phone sheet
headers and Linux desktop notifications (`notify-send`). When named agents are
active or have run today, the **Company** row above the fleet map counts who is
on now and who ran today, dimming roles that are off.

Each agent defaults to its glyph on its color. To give an agent a custom
portrait, place a PNG, WebP, JPEG or SVG file next to its Markdown file (for
example `designer.png` beside `designer.md`), or set `avatar:` in frontmatter to
a filename in that same folder. Pitwall only reads portraits inside the agent's
folder and never follows paths or symlinks outside it; missing, broken or unsafe
images fall back to the agent's glyph on its color.

#### Crew

Crew in the agent panel has two views behind a segmented **Triage | List**
switch in its header, kept per tab. Crew opens on **Triage** whenever any
worker needs you (asking a question, waiting on approval or silent past two
minutes without a report), and otherwise restores the tab's last choice.

- **Triage** groups workers into **Needs you**, **In flight**, **Queued** and
  **Landed today** with group counts instead of a legend. **Needs you** answers
  in place with numbered buttons (`1 Allow`, `2 Deny`, `3 Always allow` when
  offered) and shows silent workers as `stopped 6m, no report` with **Ask for
  status** and **Open tab** (redrawing when a worker crosses two minutes). **In
  flight** takes two lines a worker: the title, then agent, model, state and a
  small timebox bar. **Queued** folds into one line, such as `15 waiting to start,
  1 stopped early`, that you can click to open. The number on the Crew tab
  counts only agents that work or need you. A task leaves the queue when a tab starts it, or when a
  commit whose subject starts with its ticket reaches the default branch, which
  pitwall checks in the repos of the plan's tab and of its workers. A planned
  worker whose tab closed before it finished goes back to Queued and says how it
  ended, such as `blocked, tab closed 3m`. A worker you start again on that task's
  branch takes the task over. **Landed today** counts only work
  that landed today in local time, with the workers whose tabs closed since, and
  folds into one line you can click to open.
- **List** shows active and finished workers (excluding queued plan tasks) with
  each worker's title, ticket, six-stage segment bar (`Claimed`, `Working`,
  `Pushed`, `PR`, `CI`, `Merged`) with stage labels on hover and a readable
  legend below, role and model, state and time, and a timebox bar that is never
  red on a finished row.

Every row in both views and in the phone Crew sheet (including queued plan
tasks) shows the worker's role face with its model corner badge and words (such
as `Engineer · Opus high`), along with its state, elapsed time in state
(`working 22m`, `idle 4m`, `merged 48m · #709`, `after ENG-3744 · 7m`), and why
an idle worker stopped (`reported 1m: ...`, `stopped 3m, no report`, `done 4m,
not pushed`, or `background shell 2m`). Subagent rows show their known type,
provider and model.

#### Fleet view

The fleet view has two views behind the **Triage | Timeline** switch in its
header, and `v` switches between them. Triage lists the workers by what they
need from you; Timeline draws them as a transit map. Open it with Crew's
expand button, `toggle_fleet` (Ctrl+Alt+F, also Alt+F in aide, Cmd+Option+F
in mac) or a bare F while Crew has the keys; the [keys page](keys.md) lists
the rest. The window takes `toggle_fleet` only when the session has workers
or a fleet plan, or the fleet view is open on the shown tab; otherwise the key
goes to the focused pane so Alt+F keeps its shell word movement. Crew shows
the expand button only when it lists a worker tab, since the map draws worker
tabs and not subagents. The view belongs to the tab you opened it in and takes
the place of its panes and agent panel until you close it with Esc,
`toggle_fleet`, F or its Close button (or close that tab). Switching to
another tab shows that tab's panes, whether you switch from the sidebar, a
shortcut, the switcher, a notification, Crew's open or the inspector's
**Show**. Switching back brings the fleet view back with its scope, selected
worker and scroll kept. Opening it in another tab moves it there. Board, Monitor, Find,
the reader and Settings take over while open and return to the fleet view
when they close.

The view opens on Triage when any worker needs you, and otherwise on the
view its tab showed last (or, for a tab that never had it open, the view you
used last). Each tab keeps its own choice, and switching views keeps the
selected worker selected.

Triage groups the rows as Needs you, In flight, Queued from the plan and
Landed today, each with its count, Needs you first. In flight puts failed
workers first, then stalled ones. A row has the worker's title, ticket, role
and model, a compact track from Claim to the base branch in a fixed column,
and a state line that says what to do or what is happening: "asks to run a
command" with the command under the title, "design ready to sign off", "CI
failed, sent 2/2" (how many times `auto_send_failures` sent the failed
checks), "green, ready to merge" or "working 22m". A worker on another host
carries a chip with the host's name. A queued task says what it waits for,
such as "until ENG-3704 opens its PR", and its state column shows that
worker's live state. `y` and `d` allow or deny the selected worker's approval
from the list. A designer's sign-off shows in the inspector with its summary,
screenshots and a link to its spec; **Build it** (`b`) hands the work to the
next stage and **Send back** (`s`) returns it to the designer. `n` jumps to
the next worker that needs you, and `/` filters both views by ticket, title,
branch or role. An empty fleet shows the two commands that start one, and a
fleet whose workers all merged says so above the Landed group. A status line
at the foot of both views carries the last message and the keys.

In Timeline, each worker is a lane from Claimed through Working, Pushed, PR and CI into
its repository's default branch, read from `origin/HEAD` (the rail says
unknown when that is missing). Its station moves to Pushed only when the
remote branch holds its commit. The lane carries the agent's mark and
model, group and stacked pull requests ring their workers, and queued
tasks hang off the task they wait for. An attached tab an orchestrator
started directly shows as its worker, with a lane or without. A tab bound
to one of its plan's tasks shows too, detached or not. A worker's ticket comes from its task, else from
`--ticket`, else from a ticket id such as FEAT-12 in its tab name or
branch. Its title falls back from its task title, to its `--title` ticket
title, to the agent's own terminal title, to the branch with the ticket
split off. An idle worker records why it stopped — `reported` (with the
newest line of its report), `silent` (no report), `unpushed` (said `DONE`
with commits not yet pushed) or `shell` (a background shell still running) —
and a silent worker past two minutes joins Needs you with **Ask for status**
(also available from the CLI as `pitwall fleet ask <worker>`), which queues
`"Where are you? End with DONE, BLOCKED or what is next."` on its agent
pane. Lanes with failing CI also carry the failed check names from the
newest run. Worktrees of one repository, linked worktrees included, share one
base rail. A failed worker with red checks on its own pull request
and a recorded respawn reads Respawned; one that needs an answer reads
asks instead. Hovering a worker shows its crew.

The **Scope** menu shows one orchestrator or All orchestrators.
`pitwall fleet choose <tab>` saves a choice in the session and
`pitwall fleet choose all` clears it. Desktop windows showing that
session follow each change to its saved choice, and with no saved choice a
window starts on All orchestrators. Picking another scope in the menu
changes only that window, until the saved choice changes again or the
window switches session, which sets Scope from the new session's choice.

**Messages** draws one arrow per sender and recipient for the delivered
messages between agents, pitwall and you: Off, the default, Live for the
last 15 minutes, or Today since midnight. In Live, an arrow that touches
the selected worker stays, dimmed, when all its messages are older. The
desktop reads only today's journal rows, so those arrows reach back to
midnight at most. M switches
between Off and Live; Today is in the menu. The arrows come from a local
journal, `fleet-messages.jsonl` in pitwall's state folder, which keeps
each message's redacted excerpt, at most 240 characters, and its delivery
state: queued, delivered or dropped. It moves to `.1` past 5 MiB.

Clicking a worker opens the inspector: its timebox meter, its question
with Crew's answer buttons, its last messages and their delivery, its own
crew and subagents, its driver with why it was picked and the preset it
replaced, its branch and the base its pull request targets. **Respawn as**
asks you to confirm, then starts the preset you picked as a fresh agent on
the worker's branch in place of its agent pane. The worker keeps its lane
and timebox, and the new agent starts with a fresh count of CI sends.
When the start fails, the old agent keeps running with its retry state,
and a notice says why.

<img src="media/fleet-view.webp" alt="The fleet view on Triage: workers grouped as Needs you, In flight, Queued and Landed today, with the asking worker's inspector open" width="720">

<img src="media/fleet-timeline.webp" alt="The fleet view on Timeline: worker lanes into main, with stage hand-offs drawn below each line" width="720">

### Resume after a usage limit

When Claude Code or Codex stops because your plan's usage limit is hit,
pitwall reads the reset time from the message the agent printed ("resets
3pm" or "try again at 3:04 PM"). When the message names no time, it takes
the reset of the fullest limit window it tracks for that agent. A minute
after the reset, pitwall types `continue` and Enter into the pane, and a
desktop notification says so. Until then the tab's pill reads
**Resumes 15:04**.

Claude Code also has **Continue automatically at usage limit** in `/config`.
Its [`autoContinueAtUsageLimit` setting](https://code.claude.com/docs/en/settings-reference#autocontinueatusagelimit)
defaults to on. pitwall reads it from `~/.claude/settings.json`, or
`$CLAUDE_CONFIG_DIR/settings.json`, including a tab's environment override.
Unless that file explicitly sets it to `false`, pitwall schedules no Claude
resume and the hover card says **Claude will continue on its own**. This also
applies when the file is missing, unreadable or invalid. pitwall never changes
Claude's settings. Codex resumes are unchanged.

<img src="media/claude-auto-continue.png" alt="A Claude tab's hover card says Claude will continue on its own after a usage limit" width="320">

This is a user-settings check, not a guarantee that Claude has armed its wait.
Older Claude versions, managed settings, `--settings`, project settings and
Claude's own eligibility rules can change its behavior. If you use those
overrides, keep only one automatic continue enabled. To have pitwall handle
Claude resumes, turn Claude's option off in `/config` and check any managed
or command-line overrides too.

pitwall types it only when the pane still runs the same agent and still
sits at the turn the limit stopped. Typing anything in the pane after the
turn stopped cancels it, and so do **Cancel resume** in the tab's
right-click menu and turning the setting off. pitwall saves the schedule
with the pane. After a daemon restart or a saved shutdown, it rearms only
for the same agent session still stopped on that limit. Once the resume is
due, pitwall waits up to two minutes for the restored agent to become ready.
If the agent stays unready, pitwall cancels the resume and shows the reason
in the row's error detail. Continue manually in that pane.

Cancelled resumes stay cancelled. pitwall records the usage-limit continuation
as consumed before typing it, so that limit does not send another `continue`.
A crash between saving consumption and typing can require a manual `continue`.
If a restart interrupts a working turn, pitwall queues its normal restart
message to continue the task, including a turn the usage-limit resume started.
Chat resumes run in memory and do not survive a daemon restart.

Turn it off with `resume_after_limit = false` under `[agents]` in
`config.toml`, or **Resume after limit** in Settings.

### Park idle agents

An idle Claude Code or Codex process holds a few hundred megabytes, and the
Monitor tab shows it. With `park_idle_after = "1h"` under `[agents]` in
`config.toml`, or **Park idle agents** in Settings, pitwall ends an agent's
process once it has sat idle that long and resumes its session when you
come back. It is off by default (`0s`): parking ends a process you started,
and the resumed agent loses what lived only in that process, such as a
running shell or an MCP server's state. The setting applies within a second.

Idle means the agent sits at an empty input box after a finished turn, or
before its first turn, and its screen, its hooks and your keys have all
been still for the whole time. pitwall looks every 10 seconds, or every
quarter of the time when that is shorter. It never parks:

- a pane a window shows, the focused one included
- an agent asking for approval, a question or a plan, or showing a form
- a running turn, which covers a guarded tab's command in progress
- a turn whose Stop hook reports a running background task that wakes the
  agent, as [Watching agents](#watching-agents) lists
- a pane with work of its own still running besides the agent and its
  stdio MCP servers: a background tool's shell, a dev server, a watcher,
  or a `cmd &` that outlived the shell that started it. A stdio server is a
  child whose input and output each connect to the agent itself, by a pipe
  or a socket pair. pitwall finds work that left the agent's process tree
  by the `PITWALL_PANE` every process started in the pane inherits; it
  reads that one variable and nothing else. Anything pitwall cannot read
  counts as busy. Only Linux can tell, so macOS and Windows never park
- an agent with no session to resume, or no hook since it started
- an agent with your draft in its input box, a message waiting for it, a
  usage-limit resume pending or a notification you have not seen

A finished turn you have not looked at loses its unseen mark when it parks;
its notification went out when the turn ended.

A parked pane keeps its tab, its place in the layout and its screen, with
"Parked after 1h idle. Press Enter to resume." under it. Its row shows
Parked with a power icon, its hover card says the same, and `pitwall ls
--json` reports its state as `parked`.

Enter in a parked pane starts the agent again with the command a restart
uses, without typing the Enter. Any other key starts it too, and goes in
once the agent is back at its input box. A message from `pitwall send` or
`pitwall prompt`, the row's reply box, review comments, failed checks and
the done-line nudge of `pitwall wait` resume it the same way, then go in in
order. Claude Code counts as back after its SessionStart hook with its
input box on screen; Codex sends no hook at startup, so it gets 20 seconds
and its input box. Your keys go in first, and a message waits while they
sit in the box as a draft. If the agent is not back after two minutes,
such as at a question its resume asks, pitwall says so and keeps holding
what waited; keys you type then go straight in, so you can answer, and
the rest follows once the input box is back. If the agent exits before it
is back, the pane parks again with the exit code in its notice, and the
messages keep waiting. `pitwall wait --until done` and `--until idle`
count a parked agent as finished. A parked pane stays parked across a
daemon restart and an update's handoff, with any keys it holds.

### Detaching

<img src="media/survive.webp" alt="The window closes, pitwall ls shows every tab still running, the window comes back, and after a reboot the agents resume" width="800">

**Detach** (right-click a tab, or `pitwall detach`) hides a tab and keeps
everything in it running. The **Detached** list in the sidebar footer brings
it back, as does `pitwall attach <name>`.

### Let agents name their tab

Claude Code and Codex set a terminal title, which pitwall shows as the tab's
title with spinners stripped. pi's title is `π - <folder>`, which says
nothing about the work, so a pi tab shows its first prompt instead, or the
session name once you set one with `/name`. An agent can also name its tab explicitly:

```sh
pitwall tab rename "fix login redirects"
```

To have agents do this on their own, add to your `CLAUDE.md` or `AGENTS.md`:

```markdown
At the start of a task inside a pitwall pane, run
`pitwall tab rename "<short description of the task>"`.
```

### Scripting and automation

Scripts and orchestrator agents can drive pitwall directly from the CLI without
screen-scraping. All of these commands talk to the daemon's local JSON-lines
control protocol on `$PITWALL_SOCKET` (on Linux, macOS, and Windows wherever the
daemon socket exists):

- **`pitwall events [--json] [--session S] [--pane P]`**: streams live changes:
  agent states (`working`, `pending-approval`, `awaiting-input`, `plan-ready`,
  `done`, `error`, with `detail`), title changes, tabs opened or closed, worker
  PR state, queued messages sent, dropped or failed, turn ends, and pane exits. Prints one readable
  line per event by default, or one JSON object per line with `--json` (stable
  fields documented in [docs/web-protocol.md](web-protocol.md) and
  [docs/agent-skill.md](agent-skill.md)). Exits 0 on Ctrl+C and non-zero if the
  daemon connection drops.
- **`pitwall send [--host name] [--wait[=dur]] <pane> -- <text>`**: delivers
  a message to an agent pane or queues it for its next prompt. Always prints on
  stderr whether it delivered right away or queued and why. With
  `--wait[=dur]`, it blocks until the message is typed: exit 0 on delivery,
  exit 4 when the daemon queued the message and then restarted or the
  connection closed (queued, unconfirmed; do not resend), exit 124 on timeout (still queued or being
  typed), and exit 1 on error or drop. Queued messages persist across daemon
  restarts and handoffs when the pane's agent resumes.
- **`pitwall send-key [-s session] <pane> [--] <key>...`**: sends single keys by
  name (`enter`, `esc`, `tab`, `shift+tab`, `up`, `down`, `ctrl+c`, digits,
  letters, modifier chords) encoded with `internal/input` for the pane's active
  terminal modes. Refused on guarded tabs, matching `send` and `prompt`.
- **`pitwall new --wait` and `pitwall split --wait`**: print the new pane address
  first (`#N.1` or `#T.N`), wait for the pane's command to exit (reusing
  `pitwall wait --until exit`), and exit with the command's exit code. Add
  `--json` for a single JSON result object (`tab`, `tab_id`, `pane`, `pane_id`,
  `outcome`, `exit_code`, `signal`, `unknown`), and `--timeout` to cap the wait.
- **`pitwall read <pane> --screen|--scrollback [--lines N] --format text|ansi|html`**:
  captures a pane's visible screen or scrollback as plain text, ANSI SGR escapes,
  or a self-contained HTML `<pre>` snippet styled with the active terminal theme
  palette. `pitwall scrollback` takes the same `--format` flag.
- **`pitwall api [json...]`**: escape hatch for sending raw JSON-lines commands
  (arguments or stdin) directly to `$PITWALL_SOCKET` and printing replies on
  stdout. Performs the `hello` handshake and assigns `id` automatically unless
  supplied.
- **SessionStart hook context**: the `SessionStart` hook installed by
  `pitwall hooks install` for Claude Code and Codex emits a short
  `additionalContext` line naming the agent's pitwall pane id, tab, and session,
  and noting that `pitwall` commands work from its shell.
