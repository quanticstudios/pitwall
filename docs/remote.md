# Remote hosts

Agents can run on another machine, such as a build box or a cloud VM, while
the window runs on your laptop. Close the laptop and they keep working; open
it and the window reconnects.

```sh
pitwall --host me@box           # any ssh destination
pitwall --host box -s work      # session work on box
```

pitwall runs your own `ssh` with your `~/.ssh/config`, so the user, port,
key, agent and jump host are the ones `ssh box` already uses. There is no
new login, and no secret goes on a command line. It runs `pitwall
remote-start` on the host, which starts the daemon there unless one runs,
then forwards the daemon's socket to a socket in pitwall's runtime folder
here and opens the window on it. On Linux and macOS all of it goes through
one shared ssh connection (`ControlMaster`), which closes 10 minutes after
the last window on that host. Windows' ssh cannot share a connection, so
each use there is its own ssh and the forward a dedicated `ssh -N -L` on a
loopback TCP port, which exits when the window does. A new session there
opens in your home folder on the host.

To give a host a short name, list it in config.toml:

```toml
[[hosts]]
name = "box"
ssh = "me@box.example.com"
```

`pitwall --host box` then connects to `me@box.example.com`, and the window
title and the sidebar header say `box`. A name that is not listed goes to
ssh as it is, except from a pitwall pane: there `pitwall new --host` takes
only a `[[hosts]]` name, so an agent starts processes only on machines you
listed. `local` means this machine, so a `[[hosts]]` entry with that name
is reported as a config problem and ignored.

Set the host up once. A Linux host needs only pitwall-core, the build
without the window; `--core` installs it and links `pitwall` to it:

```sh
ssh box 'curl -fsSL https://raw.githubusercontent.com/quanticstudios/pitwall/main/scripts/get.sh | sh -s -- --core'
ssh box '~/.local/bin/pitwall-core hooks install'
```

On a macOS host, leave out `-s -- --core` and run `~/.local/bin/pitwall
hooks install`.

The hooks belong on the host, where the agents run: they report to the
daemon there. Hooks written through the `pitwall` link, or by the other of
pitwall and pitwall-core in the same folder, count as installed, so
`hooks install` adds no second copy and `doctor` reports them ok. pitwall
runs `pitwall-core` on the host when it finds one, else `pitwall`, so an
old `pitwall` left there does not shadow a new pitwall-core. It looks on
the host's `PATH` and in `~/.local/bin`, which a non-interactive ssh login
often leaves off the `PATH`. When neither is there, the one there is too
old for `remote-start`, or it speaks another protocol major version, the
window does not open and the error gives the command that installs
pitwall-core, pinned to this pitwall's release. pitwall never installs
anything on a host by itself. `pitwall doctor` on the host prints the
`ln -s` that makes `pitwall` run pitwall-core when that name is free, and
warns when pitwall and pitwall-core in one folder report different
versions; each one's `update` updates only itself and names the other. When the daemon running on the host
is of another major version than the pitwall installed there, the window
asks before restarting it, as after an upgrade.

On a Linux host with systemd, run `loginctl enable-linger` there once.
Without it, logging out of the host's last session, which closing the
laptop does, deletes the runtime folder that holds the daemon's socket, and
the next window can no longer reach the daemon your agents run in.
`pitwall doctor`, run on the host over ssh, says whether linger is on.

### Check a host

`pitwall host status` checks every `[[hosts]]` entry at once, and
`pitwall host status box` only box. Each line says whether ssh got in,
the host's pitwall version and protocol, whether its daemon runs, and how
long the check took. The check starts no daemon. ssh runs with
`BatchMode=yes`, so it never waits for a password, and gives up after 15
seconds. When it fails, the line carries ssh's last three lines: a host key
that changed, a key the host refused, or Tailscale SSH's "requires an
additional check" with the URL to visit. The command exits 1 when any host
failed, including a daemon that refuses the check or does not answer.
A host with no daemon is reachable and passes. The check retains at most
8 KiB from each ssh output stream, redacts known secret patterns in
diagnostics, and does not print shell startup output when the reply is
invalid. Diagnostics over that limit are omitted, since a partial secret
may no longer be recognizable. `--json` prints one object per host for scripts. `pitwall
doctor` adds the same line for each host.

`pitwall host login box` runs ssh to box at your terminal, so you can type
a password, answer MFA or open the Tailscale check, and then checks box.
On Linux and macOS it opens the shared connection that `--host` reuses for
10 minutes. From a pitwall pane it refuses to run without a terminal on
stdin, so an agent never waits on a prompt; run it yourself in a shell.

### Several hosts in one window

To see a host's sessions in every plain `pitwall` window, next to this
machine's, set `window = true` on its entry:

```toml
[[hosts]]
name = "box"
ssh = "me@box.example.com"
window = true
```

The sidebar then lists `local` and `box` above the tabs, each with its
sessions, and a click on one shows it. Below them, Waiting on you lists the
agents on any host that wait on an approval, a question, a plan or an
error; a click goes to the tab. In the inbox view, which already shows the
session the window shows, that list is Waiting elsewhere instead: only the
agents of other sessions and hosts, and nothing when none of them waits.
The tabs below are those of the session the
window shows, and the header tags it with its host. The session switcher,
desktop notifications and session search in the palette cover every host
and name the host of a session on another machine.

Set `[sidebar] sessions = false`, or turn off Sessions in Settings >
Appearance > Sidebar, to hide the host headings, session rows and their
hover previews. Waiting on you or Waiting elsewhere stays, with links to
tabs on every host. The header keeps the session name and host tag. The
session switcher, next/previous session keys and desktop notifications
still cover every host. The setting applies live and defaults to true.

The window opens on this machine at once and connects to each host in the
background, as `pitwall --host` does, retrying with backoff from half a
second up to 30 seconds. A host that is down keeps its last sessions in the
list, dimmed, with the reason in its heading, and never blocks this
machine's sessions or another host's. Only this machine's daemon going
down covers the window, and only while it shows one of its sessions. A host
whose daemon runs another major version stays down: open `pitwall --host
box` once to restart it there.

When ssh to a host waits on you, for a Tailscale SSH check, a password, key
or code, or a host key, the sidebar shows what for under the host's name,
with the check's link, the `pitwall host login` command to run and **Retry
now**. It does so even with sessions hidden. The window does not keep
retrying into the prompt. On Linux and macOS it looks for the shared
connection every 2 seconds, without reaching the host, and connects once
`pitwall host login` has opened it. Otherwise it tries again after 5
minutes, or on **Retry now**. A `pitwall --host` window shows the link in
its disconnected dialog.

[The monitor](usage.md#the-monitor) of a host's tab, or its Monitor tab, shows that host, sampled
by its own daemon over the same connection, and dims with "No data since"
while the host is down. Each connected Linux host also reports a 5-minute CPU trace, memory and disk
bars, overload warnings and a hover detail card in the sidebar footer
([Machine load](usage.md#machine-load)). Offline hosts show `not connected`,
older daemons without detail show the strip without the card, and pre-load
daemons show nothing there.

Every action goes to the daemon that owns the tab, pane or session it
names. A new session or tab opens on the host of the session the window
shows, or in a [shared session](#shared-sessions) on the machine you pick. `pitwall --host box` still opens a window on that host alone, and
`pitwall ls`, `new` and the other commands still talk to the daemon of the
machine they run on, except for `--host` and an agent's
[workers on another machine](#workers-on-another-machine).

### Tabs on another machine

`ls`, `read`, `send`, `prompt`, `wait`, `kill` and `session ls` take
`--host <name>` and then run against that host's daemon, with no window
open, over the same ssh connection `pitwall --host` uses. It starts the
daemon there when none runs, and a version mismatch fails with the same
message as `pitwall --host`. `-s <session>` picks a session there; without
it the command acts on the session used last there.

```sh
pitwall session ls --host box
pitwall ls --host box -s work --json    # rows carry "host": "box", "addr": "box:2"
pitwall read --host box box:2
pitwall send --host box box:2 -- "rebase on main"
pitwall wait --host box 2 --until done
```

`box:2`, `#box:2` and `box:@<id>` mean box's own tab 2 or id, as do `2`
and `@<id>` with `--host box`. From a pitwall pane `--host` takes only a
`[[hosts]]` name and ssh never prompts, as for `new --host`. `ls
--children`, `ls --orphans` and `wait --children` follow the calling
pane's tab here and refuse `--host`.

On Linux, when a login sets no `XDG_RUNTIME_DIR`, as Tailscale SSH and
some other logins without PAM do, pitwall looks for the daemon's socket
in `/run/user/<uid>/pitwall` when that folder belongs to you, so it finds
the daemon a desktop login started there. A daemon already listening in
`/tmp/pitwall-<uid>` keeps that folder until it stops. Stale socket files
do not hide a running daemon or keep a replacement in `/tmp`. An explicit
`XDG_RUNTIME_DIR` keeps its existing behavior and always picks that folder.

### Shared sessions

A session can hold tabs from this machine and from the hosts with
`window = true` at once, so a tab on box is one click away and never in
another session. The sidebar header's + asks which machine the new tab opens on:
this machine and each host, with the current tab's machine picked, a
latency beside each host and a down host greyed out with why. Ctrl+Shift+T
opens on the current tab's machine without asking, a group's + opens in
that group's folder on its machine, and from a shell:

```sh
pitwall new --host box                    # a shell in box's home folder
pitwall new --host box '~/evals' -- codex # quote ~ so it means box's home
pitwall new --host box -d -- codex        # detached on box, as new -d here
```

With `--host`, box finds the command on its own PATH, so `codex` needs to
be installed there, not here. `--host` refuses `--issue`, which reads the
issue from a checkout here, and refuses `--guard` and presets with
variables while box's daemon is too old to keep them or to check the
guard's hooks. Box's daemon starts a guarded tab only when pitwall's hooks
are installed in the agent's config folder there (see
[the guard](usage.md#the-guard)).

Run in an agent's pane, `pitwall new --host box` opens a worker of that
agent's tab, as `pitwall new` does here. This machine records the worker
before box starts it. In a window that shows both machines, the worker
hangs under the agent's tab, with box's name on its row, and box closes it
when it is done, as `[agents] close_done_workers` in box's config says.
When the connection drops during the start, the command retries 3 times;
if box stays out of reach it prints the tab's id. Run the same command
with `--id <id>` to finish that start: box opens no second tab for an id it
already has. From a pane, ssh never asks for a password or passphrase
(`BatchMode=yes`): open the connection once from a shell or a window
first, or let your ssh agent answer. When `box` has no `window = true`,
the command says that the sidebar will not show the worker. When the window
will not open a tab or task on a host, or kill, group or move a shared
session's tabs, such as while the host is down, it says why in the notice
at the top of the window. A task started from
the New task dialog runs on the machine of the folder you pick, in that
machine's part of the session.

Each tab and its splits stay on one machine, and a group holds tabs of one
machine: a project checked out here and on box is two groups. The sidebar's
tree lists each machine's tabs and groups together, this machine first,
then the hosts in `[[hosts]]` order, each below a line that names the
machine and says how it is: "This machine", a host's latency, or "offline,
retry in 7s" in red with ssh's error on hover. Rows and group headers carry
no host mark, since the line above them says where they run. A drag
reorders tabs and groups within their machine and never moves one to
another machine. Alt navigation and the tab digits count the tabs in the
same order. Hover a line for a + that opens a tab on that machine without
asking. Click a host's line, or right-click it, to give the host one of the
tab colors, which goes to `[host_colors]` in config.toml; until then hosts
take colors in turn. A session with tabs on one machine only shows no
lines.

The line has two styles, set with `[appearance] host_sections` or
Settings, Appearance, Machines. `divider`, the default, is a thin labelled
rule above each machine's tabs. `sections` gives each machine a header with
a dot, its health and its tab count, and a rule in the host's color down
the left of a host's tabs. A click on a header folds its tabs away, and a
folded header counts the tabs that need you. Each window remembers the
folds per session until it closes, and a section opens again when the
active tab moves into it. While the sidebar has the keyboard the cursor
stops on the headers too: Right or Enter opens one, Left or Enter folds it.

In the inbox, Waiting on you and on the board, where tabs of several
machines mix, a tab still names its host. The inbox has no machine lines,
so there a host's health shows on its panes' tags.

A pane on another host has a tag with the host's name hanging from its top
border, and a ring in the host's color when it has focus. Hover the tag
for the ssh destination, the pane's folder and the latency. The tag needs
a row and a half more room above the terminal, so a remote pane is that
much shorter; this machine's panes look as they always did. The window
title names the host of the focused pane, and a tab's hover card gives
its number on its host, such as `tab box:3`: each host numbers its own
tabs, as `pitwall ls` there does. A paste of several lines into a pane
on another host, within 15 seconds of focus moving there from a pane on
another machine, asks first.

When a host goes down its tabs stay where they are with their last
screen, dimmed, and its tag and ring turn red. Their rows and board cards
read Offline and say when they were last seen, and the board says above
its columns that the host is unreachable. Typing into them is off,
never queued: the focused pane says "Typing is off until box reconnects.
Screen from 14:02." with Retry now. Allow and Deny leave their rows and
cards, which say "Answer when box is back". This machine's tabs carry on as
before. You can close a down host's tab: the window forgets it at once,
and the next window to reach the host closes it there, unpinning it first
if you said Unpin and close. Until box's state shows the tab gone, this
machine keeps asking.

This machine keeps the shared session: its name, the order of its tabs
and groups across machines, and for each host the session there that
holds its tabs. That session is an ordinary one on the host, named after
the shared one, so `pitwall --host box`, the phone page and `pitwall ls`
on box show those tabs as a session of their own. The host records which
machine's session each part was made for. A session there that already has
the name and belongs to another machine's session is never joined: the new
part gets the name with `-2`, `-3` added. When you open the first tab on
box from the window or a shell, a session of the same name that belongs to
no other machine joins; `pitwall new --host` run in a pane never joins a
session by name and makes a part of its own, so it refuses a daemon on box
from before parts recorded their session. A part joined before hosts
recorded this takes the session of the first window or `pitwall new --host`
that reaches it, and
leaves the shared sessions of every other machine. A session on another
host becomes shared when you open a tab on this machine from it, unless it
is already another machine's part. A window
must list the host in `[[hosts]]` with `window = true` to show its part.
Renaming the shared session renames each part; killing it from the window
kills them, and waits while a host with a part is down, so nothing keeps
running there unseen. The tabs here close only once each host's state
shows its part gone; until then the window sends the kill again, also
after a reconnect or from the next window, and the session stays in the
sidebar. `pitwall session kill` refuses a shared session,
since it reaches only this machine's daemon. Create PR, Merge PR and Rerun
checks run on the machine of the tab they start from.

### Workers on another machine

An agent in a pane here can start workers on box, so their builds and
tests use box's CPU, memory and disk:

```sh
pitwall worktree new login-fix --host box -- claude "Fix the login redirect."
pitwall new --host box -n evals '~/evals' -- codex "Run the eval suite."
```

Each prints the worker as `#box:3`. `worktree new --host` resolves
`--from`, else the default branch, to a commit here and pushes it to the
repository on box as `refs/pitwall/base/<id>` over the shared ssh
connection, so commits not pushed anywhere reach the worker. Uncommitted
changes stay here. The repository on box is at the same path under box's
home folder, `~/Work/app` for `~/Work/app` here, or at `--repo`. Box makes
the worktree from that commit. Removing the worktree while its tab is
still open, with `worktree rm` on box or the window's close-and-remove,
also deletes the ref. Closing the tab alone keeps its worktree, branch
and base ref. `--host` refuses `--branch`, since the branch can differ
on the two machines; `--from <branch>` starts a new branch off it.
In [fleet mode](usage.md#fleet-mode), `host = "box"` under
`[fleet.small]`, `[fleet.normal]` or `[fleet.big]` sends that lane's
workers to box, and `--host local` keeps one here. The worker carries this
machine's timebox and nudge for its lane, and box nudges it past that
timebox whether fleet mode is on there or not.

Before anything is pushed or started, box's daemon checks the start with
its own PATH and environment:

| Check                                              | When                    | A problem               |
| -------------------------------------------------- | ----------------------- | ----------------------- |
| the command is on the daemon's PATH                | always                  | stops the start         |
| a guarded agent has pitwall's hooks                | `--guard`               | stops the start         |
| the agent has pitwall's hooks and a login          | Claude Code or Codex    | warns                   |
| the repository is a git work tree                  | `worktree new`          | stops, prints `git clone` |
| `git ls-remote origin HEAD`                        | `worktree new`          | stops the start         |
| `git push --dry-run` to origin                     | `worktree new`, not `--local` | stops the start   |
| `gh api repos/<repo>` grants push                  | a GitHub origin, not `--local` | stops the start  |

git runs with `GIT_TERMINAL_PROMPT=0` and ssh's `BatchMode`, 10 seconds
per call. A problem prints under `box cannot start this worker; nothing
was started:` with fixes in the problem text or under `fix on box:`.
A dry run that succeeds still warns that origin may refuse the real push.
A host whose daemon predates
the check gets none, and retries of an existing `--id` skip it. A command
or config folder supplied by the new worktree can be checked only after
setup; guarded agents still need their hooks before they start.

A worker on box hangs under the agent's tab, as described above, and the
agent reaches it from its own pane:

```sh
pitwall ls --children --json        # box's rows: "host": "box", "addr": "box:3", "n": 0
pitwall read box:3                  # or @<id>, a tab or pane id on any machine of the session
pitwall send box:3 -- "rebase on main"
pitwall prompt box:3 --wait -- "status?"
pitwall wait box:3 --until done
pitwall wait --children --until done
pitwall kill -f box:3
```

`#3` is always this machine's tab 3, and `box:3`, or `#box:3` as `new
--host` prints it, box's own tab 3, as `pitwall ls` on box numbers it. A title names a tab here only. Each call
dials box over the shared ssh connection and drops it when it ends.

`wait --children` counts a worker on box only while it watches box's
daemon on a live connection. When box drops, it prints `box unreachable:`
and the reason, dials again with the window's backoff, and does not exit
0 until box is back, even for a worker box showed as done before. After 5
minutes out of reach it exits 1 naming the host. A worker box has no tab
for 2 minutes after its start prints `box:@<id> lost:`, and one that
closed before it finished, or whose result box lost in a restart, prints
`result lost` with its branch; either makes the exit 1.

When the agent's tab is gone for good, a new agent takes its workers over:
`pitwall ls --orphans` lists them, here and in parts on `[[hosts]]`
machines made for a session this machine no longer has, and `pitwall
adopt @<id>` (or `--all`) makes the calling tab their parent. A part made
by another machine never shows.

pitwall's fleet notes about a worker on box, such as one past twice its
lane's timebox or one whose CI failed again, reach no pane here, so the
agent watches its `state` in `pitwall ls --children --json`. Box's own
config decides whether CI failures go to the worker and when it closes.
Results come back through git: a worker pushes its branch and opens its
pull request from box, and you review, merge and release here as usual.
The [agent skill](agent-skill.md#workers-on-another-machine) has the same
in an agent's words.

### Keep the daemon running across reboots

A window starts the host's daemon when none runs, so after the host reboots
your tabs come back only once you connect. To have them back before that,
let systemd start the daemon at boot. pitwall installs no unit itself; write
this one to `~/.config/systemd/user/pitwall.service` on the host:

```ini
[Unit]
Description=pitwall daemon

[Service]
ExecStart=%h/.local/bin/pitwall daemon
Restart=on-failure

[Install]
WantedBy=default.target
```

Then, on the host:

```sh
loginctl enable-linger
systemctl --user daemon-reload
systemctl --user enable --now pitwall
systemctl --user status pitwall   # active (running)
```

Stop any daemon that is not under systemd first: it holds the socket, and
the unit's daemon exits as soon as it sees one running. Change `ExecStart`
if pitwall lives somewhere other than `~/.local/bin`, as with Homebrew.
Panes start with the unit's environment, so a command such as `pitwall new
-- claude` finds only what is on systemd's `PATH`. Add
`Environment=PATH=%h/.local/bin:/usr/local/bin:/usr/bin:/bin` under
`[Service]`, with your own folders, when an agent lives elsewhere.

Whether started by systemd or a terminal, the daemon drops the starting
agent's and terminal's session markers before starting panes and chats.
User settings and resource paths still pass through, and a preset's or
tab's explicit `env` takes precedence. See [agent presets](usage.md#agent-presets).

Crash traces go to `journalctl --user -u pitwall`; the daemon's own log
stays in `daemon.log`.

`systemctl --user stop pitwall` stops the daemon and every program in its
panes. Daemons started from this release refuse the update handoff: once
the daemon exited, systemd would stop the unit and kill every process left
in it, which is every pane. `pitwall update` then installs, keeps the old
daemon serving and exits 1 with the reason. To move onto the new binary, run
`systemctl --user restart pitwall` when you can stop the programs in panes;
agents resume. `pitwall update --restart` and the window's Restart run the
new daemon outside the unit until the next boot instead, and
`systemctl --user status` shows the unit inactive until then.

Daemons from v0.2.13 or earlier have no systemd refusal guard. They can
accept a handoff even from the new updater, and systemd then kills their
panes. For the first upgrade of such a service, install the binary with
the [install script](install.md#updates), leave `pitwall update` and the
window's Update button alone, and restart the unit when you can stop the
programs in panes.

To remove the unit:

```sh
systemctl --user disable --now pitwall
rm ~/.config/systemd/user/pitwall.service
```

When the link drops, the window keeps its last screen under "Disconnected
from pitwall's background service." and reconnects as described under
[Upgrades](state.md#upgrades). Each try runs ssh again, which opens a new connection
when the old one died, and forwards the socket again. The daemon on the host
does not notice, and its agents keep running.

Some things stay on the machine they belong to:

- Notifications come from the state the daemon sends, so they show on the
  laptop as usual.
- The sidebar's repo icons come from the repo on the host, which the
  daemon there reads, also for a host's tabs in a shared session. With an
  older pitwall on the host, each repo gets its letter tile.
- Ctrl+V in a Claude Code or Codex pane pastes text or an image from the
  clipboard here. The host keeps a pasted image in a file only you can
  read, under its state directory, until the tab closes, and the agent gets that
  file's path. With an older pitwall on the host, text still pastes, and
  an image paste says under the pane that the host's pitwall is too old.
- A [secret](chat.md#secrets) you give a chat on the host is saved to a
  file there, not here. An older pitwall on the host saves none, and the
  composer says so.
- Ctrl+click opens a web link here. An HTTP `localhost` link from a remote
  pane or chat opens through the local dev proxy over the existing ssh
  connection (`<folder>.<repo>.localhost:7778` for a worktree port, or
  `p<port>.<host>.host.localhost:7778` for other ports; see
  [worktree ports and setup](usage.md#worktree-ports-and-setup)). A file link
  opens in the [file viewer](usage.md#file-viewer): the daemon on the host
  reads the file, with your account's rights there. That needs protocol level
  161; with an older pitwall on the host, the viewer says to update it.
- A program on the host can set the clipboard here with OSC 52, as Neovim
  and tmux do, but only after you allow it, so a program there cannot
  silently change what you paste here. The first write from a host
  opens a dialog, "box wants to set your clipboard", with the text,
  Allow, Deny and Remember for box. Allow puts the text on the
  clipboard; Deny, Escape or a click outside drops it. Enter does
  neither, so typing into a pane as the dialog opens answers nothing.
  Remember keeps the answer in config.toml, and later writes from that
  host follow it without asking:

  ```toml
  [host_clipboard]
  box = "allow"
  "gpu.example.com" = "deny"
  ```

  Settings, Terminal, Machines has Ask, Allow and Deny for each host in
  `[[hosts]]` and each host with an answer. Ask removes the host's line.
  Writes from this machine's panes never ask, and `[terminal] osc52 =
  "off"` ignores every write.
- A page a command on the host opens, as `gh auth login --web`, a device
  login or a dev server's `--open` do, opens in the browser here when this
  window shows the command's pane. The first page from a host opens a
  dialog, "box wants to open a page", with the whole URL, Allow, Deny and
  Remember for box. Control, right-to-left and other non-ASCII characters
  in the URL show as codes such as `\u202e`. Enter answers nothing;
  Escape and a click outside deny. Remember keeps the answer in
  config.toml, and Settings, Terminal, Machines has it for each host:

  ```toml
  [host_pages]
  box = "allow"
  "gpu.example.com" = "deny"
  ```

  How it works, and where it stops:

  - Panes on Linux and macOS get a `BROWSER` that runs
    [`pitwall open-page`](cli.md). A `BROWSER` you set for pitwall's
    daemon, in your shell's startup files or in a preset's `env` stays,
    and then pages open as that one does. Panes opened before the host's
    pitwall was updated have none.
  - On macOS, when pitwall sets `BROWSER`, Vite can open a new Chrome
    tab even if the development server is already open in another tab.
  - With several windows on the pane, the one you last focused or typed
    in decides. When that window is on the host itself, or no window shows
    the pane, the host's own opener runs (`xdg-open`, or `open` on macOS)
    and its exit code comes back. With no browser there, the command
    prints the URL and fails, so `gh` and others go on to their own
    instructions. After Deny, or two minutes without an answer, it does
    the same.
  - Only `http` and `https` URLs of up to 4096 bytes open here. A host
    opens at most one page every 3 seconds, and one page waits for an
    answer at a time; the rest fail at once.
  - An HTTP `localhost` page opens through the dev proxy, as a clicked
    link does.
  - The URL can hold a login code. pitwall keeps it out of its logs, its
    saved state and config.toml.
  - A login that sends the browser back to a `localhost` port on the host
    does not finish: that port is not forwarded. Use the tool's device
    login instead, such as `gh auth login --web`.
  - Programs that do not read `BROWSER` open pages on the host as before.
    So does `xdg-open` on a host with a desktop session, which asks the
    desktop first.
  - Windows hosts, and commands that a chat runs instead of a pane, are
    not covered. With an older pitwall here or on the host, pages open on
    the host as before.
- Open folder as group takes the folder's full path on the host, without
  completion.
- The agent panel shows the agent's state, but not its transcript, which is on
  the host.
- `pitwall ls`, `new`, `wait` and the other commands talk to the daemon of
  the machine they run on, unless you add `--host` (see
  [Tabs on another machine](#tabs-on-another-machine)), start a tab there
  with `new --host` or reach an agent's
  [workers on another machine](#workers-on-another-machine).
- On Windows a remote tab's ssh has no console, so it cannot ask for a
  password or passphrase: logins there need a key, an agent or another
  passwordless method.
- On Windows the forward listens on a loopback TCP port, not a socket
  file only you can open. While a window or command is connected, any
  program on that Windows machine, another user's included, can reach the
  host's daemon through that port.

## Web client

pitwall's background service can serve a built aide web client, the
bundle, to a browser on this machine and to paired phones. Point it at
the bundle's folder:

```toml
[web]
enabled = true
bundle = "~/src/aide/out/web"
```

Then `pitwall web open` opens it in your default browser. The local
listener serves it at `/` on `127.0.0.1`, next to the web protocol at
`/ws` ([web-protocol.md](web-protocol.md)). With `[remote]` on too, the
phone page shows Open the full client to a paired phone, which serves the
same bundle at `/app/` and the web protocol at `/ws` on the phone page's
address, such as the one `tailscale serve` gives. The phone page's own
approvals stay at `/`.

pitwall serves the folder's files and nothing else: a folder's
`index.html` but no listing, no dotfile, nothing outside the folder, a
symlink out of it included. The bundle loads its files with relative
URLs (Vite's `base: './'`), since it sits at `/app/` on the phone.

### Sessions and the bootstrap

No token goes in a URL, a log line or the browser's history:

1. `pitwall web open` writes a one-time code's SHA-256 to `web-open.json`
   in the state folder (mode 0600) and opens
   `http://127.0.0.1:<port>/_pitwall/open?code=<code>`. The code is not the
   token. It works once, within a minute.
2. The listener deletes the code, sets a session cookie (HttpOnly,
   SameSite=Strict, named for the listener's port) and answers 303 to `/`,
   so the page the browser shows has no code in its URL. A history entry
   for the open link holds only a used code.
3. On a phone, the phone page sends its device token in the
   `Authorization` header to `POST /api/web`, which sets the cookie the
   same way. The device token stays in the phone page.
4. The bundle fetches `/_pitwall/bootstrap` with the cookie and gets
   `{"url": "/ws", "token": "<64 hex digits>", "protocol": 1}`. It keeps
   the token in memory and sends it in `hello`. The token is the
   session's own: neither `web.json`'s token nor a device token reaches the
   browser. `url` is relative, so it is right behind `tailscale serve`.

Every file the bundle loads needs the cookie, and so does the bootstrap.
A session lasts 24 hours at most and ends with the listener, a daemon
restart, `pitwall web token --rotate` (the local listener's sessions) or
`pitwall remote revoke` (that phone's sessions): run `pitwall web open`
again, or tap Open the full client again. `daemon.log` says when a
session starts, never the code or a token.

The bundle's pages get this Content-Security-Policy: scripts, styles,
images, fonts and workers from the page's own origin only, no inline
script or style, no `eval`, connections only to its own origin and its
WebSocket, no frames, forms or `<base>`. The local listener still refuses
a request whose `Host` or `Origin` is not its own; the phone page refuses
a `/ws` upgrade whose `Origin` is another site's.
