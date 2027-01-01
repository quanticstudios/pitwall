# Phone

pitwall can serve a page that puts your tabs on your phone: the list the
sidebar shows, and each agent's conversation as a chat you can read and
type into. It runs inside pitwall's background service and shows what that
service runs now, so tabs come and go on the phone as they do in the
window. There is no account and no relay, and the page needs no app: the
phone talks to your computer over your own network. On Android, the
[app](#android-app) shows the same tabs and chats, from several computers
at once; download it from the latest release.

<img src="media/phone.webp" alt="The phone page's tab list: a notifications banner, DEMO with a Ship the v1.4 release orchestrator and four worker tabs (one waiting for input, one working with 1 queued, one with CI running, one done), group api with Add rate limits asking approval and Review the PR asking a question, Fix the checkout race working and Speed up the search index done" width="300"> <img src="media/phone-chat.webp" alt="A Claude Code tab's chat mid-turn: header with Working, Opus 5.5, terminal screen and menu buttons, the user prompt, a failed go test call opened to its command and DATA RACE output, Read cart.go, a reply with inline code and a Go code block, Edit cart.go, and the message box with Queue a message, Stop and Send" width="300">

It is off until you turn it on. The easiest way to reach it from your
phone is pitwall's built-in Tailscale support, which needs neither
`tailscale serve` nor a pairing step:

```sh
pitwall remote tailscale on
```

Or turn on **Built-in Tailscale** in Settings, Phone, or in `config.toml`:

```toml
[remote.tailscale]
enabled = true
```

pitwall joins your tailnet inside its background service as its own
userspace device (`pitwall-<hostname>` by default, with isolated state
under `remote/tsnet/` in the state folder) and serves the phone page over
HTTPS with Tailscale's certificate. Because it runs in-process in
userspace, it does not touch any system or userspace `tailscaled` already
running on the machine.

On the first run, `pitwall remote tailscale on` (and Settings, Phone)
shows Tailscale's login URL. For headless setup, set
`PITWALL_TAILSCALE_AUTHKEY` (or `TS_AUTHKEY`) in the daemon's environment,
or `auth_key` under `[remote.tailscale]`. Once logged in, pitwall checks
each request's Tailscale identity (`WhoIs`): by default only the tailnet
user who logged pitwall in can open the page. To grant additional users
or tagged nodes access:

```toml
[remote.tailscale]
enabled = true
hostname = "pitwall-workstation"
allow_users = ["teammate@example.com"]
allow_tags = ["tag:phones"]
```

`pitwall remote tailscale status` (or `--json`) shows the device name,
HTTPS URL, login URL and allowed identities. `pitwall remote tailscale
off` logs the node out of your tailnet cleanly; pass `--delete-state` (or
click **Log out & delete** in Settings, Phone) to also remove its saved
state.

A browser on your tailnet needs no pairing code, but the Android app
does: it keeps a device token. With built-in Tailscale serving the page,
`pitwall remote pair` and Pair in Settings, Phone work even with
`[remote] enabled` off, and their QR code points at the tailnet's HTTPS
address (unless `url` under `[remote]` is set). The code is the same
one-time code, good for 10 minutes.

## Local listener and `tailscale serve`

You can also run the local listener alongside or instead of built-in
Tailscale. Paired-device tokens keep working on both listeners. Turn it
on in Settings, Phone, or in `config.toml`:

```toml
[remote]
enabled = true
```

By default it listens on `127.0.0.1:7777`, which only your computer can
reach. With [Tailscale](https://tailscale.com) on both devices:

```sh
tailscale serve --bg 7777
```

That prints an address such as `https://laptop.tail1234.ts.net`, with a
certificate Tailscale manages and reachable only from your own devices. Put
it in the config so the pairing code points there:

```toml
[remote]
enabled = true
url = "https://laptop.tail1234.ts.net"
```

An SSH tunnel works too: `ssh -L 7777:127.0.0.1:7777 your-computer` from a
phone SSH client, then open `http://127.0.0.1:7777`.

## Pair a phone

Run `pitwall remote pair`, or press Pair in Settings, Phone. It shows a QR
code and a URL holding a one-time code, good for 10 minutes. Scan it and the
page trades the code for a device token, which the phone keeps; pitwall keeps
only the token's SHA-256 under `remote/` in the state folder (mode 0600). A
request without a valid token gets nothing. After 10 failed codes or tokens
in a minute, every request is refused until the minute is up.

| Command                                         | Does                                                                       |
| ----------------------------------------------- | -------------------------------------------------------------------------- |
| `pitwall remote tailscale on [--hostname NAME]` | Join your tailnet inside pitwall and serve the phone page over HTTPS       |
| `pitwall remote tailscale off [--delete-state]` | Log pitwall out of your tailnet; `--delete-state` also deletes saved state |
| `pitwall remote tailscale status [--json]`      | Show built-in Tailscale state, HTTPS URL, login URL and allowed identities |
| `pitwall remote pair [name]`                    | Pair a phone; prints the QR code and URL                                   |
| `pitwall remote devices`                        | List paired devices                                                        |
| `pitwall remote revoke <name>`                  | Unpair one by name or id; its token and its push subscription stop at once |

A paired web page has **Unpair this phone** under its list; a second tap
ends its pairing on the computer and forgets the token.

## The tab list

The page lists every tab of every session in the sidebar's order, under
its session's name and its group's. Each row shows the tab's name, its
state (Working, Approval, Input, Done, Error), its agent and branch, and
what the agent asks or said last. The page highlights each tab waiting for
an approval, question, plan or form and counts that tab once in its title.
Done and PR open go once you have looked at the turn, in the window or by
opening the tab's chat here.
Errors and failed checks stay visible without adding to the count.
The count clears while offline and returns with the next list.
Open the chat to see the request. For forms and requests in another
pane, tap **Open on desktop** when the card names a pane. Otherwise,
answer in the desktop window.
Detached tabs and Monitor tabs are left out.

The page keeps one connection open to pitwall and gets the list again
whenever it changes, so a row moves as soon as the sidebar's does. When the
connection drops, a line says "Offline, reconnecting" and the page tries
again after 1 second, then 2, 4 and so on up to 15. Waking the phone
reconnects at once.

## A tab's chat

Tap a row to open its chat. pitwall reads the agent's own session file,
the one its hooks name: Claude Code's transcript, Codex's rollout or pi's
session. It follows the newest one, so the chat starts over after `/clear`,
a resume or a fork. The chat shows

- your prompts, on the right;
- the agent's last reply of each turn, at reading size, with paragraphs,
  lists, code blocks, inline code and links;
- a turn's work on one line above that reply, such as "Worked 2m 14s ·
  6 tools · 1 failed", or "Working" while the turn runs. Tap it to see
  each tool call on a line of its own, its name and what it ran or read,
  and the agent's notes between calls in smaller type. A call opens to
  the start of its output and says "failed" when it failed;
- a card under the reply when the turn changed files, such as "Edited 2
  files +18 −4", with a row per file and its lines added and removed;
- errors and interrupted turns, in red.

Thinking and the agent's own bookkeeping are left out. New entries arrive
as the agent writes them, a whole message at a time. While the agent works,
a line under the chat shows the agent's own spinner row, such as
"Flibbertigibbeting… 11s · ↓ 789 tokens · thinking" for Claude Code,
"Working… 5s" for Codex or "Running command… 12s" for Antigravity. Its time
and tokens move about once a second. Without a spinner row, or with a
daemon older than this app, the line says "Working:" and names the call
the agent runs. The chat stays at
its bottom while you are there; scrolled up, it shows a New messages button
instead of moving. Scrolling to the top loads earlier messages, as far back
as the last 8 MiB of the file.

Open a chat that neither the phone nor a desktop window had on screen for
5 minutes or more, while its agent worked, and a marker in the log sits
above the first message you missed: "Since you left · 47m". When what you
missed is taller than the screen, a card sits above the box too: how long
you were away, the agent's state now, the summary when Summaries is on,
the messages, files edited, commands and test result, and the last failed
command. **Show what you missed** scrolls to the marker. The **x** closes
it here, on the desktop and in `pitwall away`, and so does sending, and
so does scrolling up to the first missed message and back down. The phone
counts as having a chat on screen only while the app or the page is in
the foreground with the chat open: in the background, with the screen
off, or once it has said nothing for 75 seconds, it does not.
See [Since you left](chat.md#since-you-left) for what the summary sends.

An orchestrator's chat shows its workers' report cards, as the desktop
does (see [Worker reports](chat.md#worker-reports)): Done, In progress or
Blocked, the worker's name, its pull request and a line of the report. A
card sits under the newest message the app had when the card came in, and
reports that came in there together share one card with a row for each.
Tap one to open the worker's chat, or the report once the worker's tab
closed.

A tab without a session file, a shell or an agent without hooks, shows its
state and never its screen or scrollback. The page and the Android app
show a pane's screen only in its Screen view, which you open (see
[Use](#use) and [The page's other tools](#the-pages-other-tools)).

## The page's other tools

The page has the app's tools in a simpler form, each shown only when the
computer's pitwall serves it:

- **Screen.** The `>_` button in a terminal tab's chat opens its Screen
  view, with the same keys as the app's. When a menu in the agent's
  terminal holds your queued messages, or the card says the screen shows a
  menu, Open screen goes there. Back returns to the chat. If the tab
  closes while its screen shows, the page returns to the list and says so.
- **Stop** shows beside Send while the agent works. If Stop fails, the
  reason stays under the box until you press Stop again or the turn ends.
- **New tab.** The + in the list's header opens New tab: Session (when
  there are several), Folder, Agent, Worktree and First message, as in the
  app. Each folder shows its name, then its path with `~` for home, cut in
  the middle so its end shows. Start opens the tab and its chat; Back from
  there returns to the list.
- **Restart and Close tab.** An exited tab's line has Restart. The chat's
  ⋯ holds Restart for an exited tab and Close tab, which asks for a second
  tap.

A tool the computer's pitwall is too old for says "Update pitwall on this
computer to use this."

## Send a message

The phone page and Android app keep unsent text for each pane while
you switch chats. Drafts stay in memory. Reloading the page or quitting
the app clears them.

Every agent tab has a box at the bottom. Claude Code and Codex receive a
message in their input box even during a turn, then decide when to read it.
Other agents receive it once their turn ends. A draft of yours, a form or
an approval holds the message in pitwall's queue. It goes in as a paste
followed by Enter, with control characters removed, so it cannot press keys
or end the paste. The message shows as Queued while pitwall holds it, then
as Sent once it goes in, until it shows up in the chat. While a tool of
the agent's holds the terminal, the message waits.
If the agent exits before the message goes in, pitwall drops it and the
page marks it "Not sent: the agent exited"; it never goes to the shell left
behind. A shell
tab has no box: pitwall never types into a shell from here.

A chat tab (one pitwall drives with `pitwall chat` rather than in a
terminal) shows its transcript the same way, and a message starts a turn or
queues behind the running one.

Both the page and the Android app have the window's / menu. A /word at
the start of the draft lists the chat's commands that match it, ranked as
in the window; a /word later in the draft lists only skills and custom
commands, in Claude Code and Antigravity chats, since Codex names a skill
with `$`. A tap on a row puts `/name` and a space in place of that word and
leaves the rest of the draft alone; in a Codex chat a skill goes in as
`$name`, which is how Codex reads one. The phone opens no menu for a
`$word`, as the window does in Codex chats. A path such as `/tmp/x`, and a / inside
a word such as and/or or a URL, open nothing. The menu sits right above
the box, so the keyboard never covers it. Rows are 56 px tall on the page
and 56 dp in the app.
On the page, Up, Down, Enter, Tab and Esc work as in the window; in the
app, Back closes the menu until the draft changes. It lists what the
window's composer lists for that chat. A tab with no live agent has none,
and neither does any tab of a daemon of v0.3.7 or older, which sends no
commands.

An agent's usage command, sent alone, shows that agent's plan limits in
the chat, as it does in the window, and types nothing into the agent:
Claude Code's `/usage` (and `/cost`, `/status`), Codex's `/status`, and
Antigravity's `/usage` or `/quota`. Each shows what its agent reports:
Claude Code's windows as % used, Codex's as % left with its named limits,
Antigravity's quota groups with what remains and when it refreshes.
Codex's limits are the latest its rollouts recorded; Antigravity's are
the last `agy usage` read, which each `/usage` refreshes in the
background. With no limits read yet, the command goes to the agent as
before: the first `/usage` before any read reaches agy itself.

## Model, effort and mode

A Claude Code tab has a button in its header with the model its latest
turn used. It offers the models `default`, `fable`, `opus`, `opus[1m]`,
`sonnet` and `haiku`, and the effort levels `low`, `medium`, `high`, `xhigh` and `max`.
A pick changes only that tab's Claude Code session, never the default
model or effort of new sessions. Typing `/model <name>` or `/effort <level>`
would save it as that default, so pitwall types `/model` or `/effort` alone,
moves Claude Code's picker or slider to your pick, checks the screen shows
it, and presses `s`, Claude Code's key for this session only. If the picker
has no row for the pick or the menu does not move to it, pitwall closes it
with Esc, which saves nothing, and the phone says why. A pick goes in only
while Claude Code sits at its input box: not during a turn, a question or a
form, and not over a draft. One pick goes in at a time, never while a
queued message is being typed, and the buttons wait for it. If you type in
that tab on the computer while a pick is under way, or its menu closes,
pitwall stops and presses nothing more. When Claude
Code asks "Switch model?" in a conversation, pitwall answers yes, since
your pick already did. Claude Code then reads the whole conversation again
on the new model.

The buttons show what the session runs, as Claude Code's screen reports it.
Your pick shows until the session reports a change, or for 5 seconds if it
never does, so a pick that did not apply and a change made on the computer
both show as they are.

An Antigravity tab has the same model and effort buttons. Its models are
the ones `agy models` lists, which the button shows once agy answers, and
its effort levels are `low`, `medium`, `high` and `xhigh`. pitwall types
agy's own `/model <id>` and `/effort <level>`, as the desktop's chat does,
and only while agy sits at its input box.

A third button sets the permission mode. For Claude Code it offers
Default, Accept edits and Plan, and Bypass permissions in a session that
started in it. For Antigravity it offers Default, Accept edits, Auto and
Plan. pitwall presses Shift+Tab until the agent's footer shows your pick.
The phone sends the pick once the agent waits at its input box. If the
footer never reaches the mode, the phone says so. The button shows the
mode the footer reads.

While the mode button is there, the effort button shows only its bars, so
the row fits a phone. Its menu names each level.

A Codex tab has the three buttons too. Its models are the ones Codex's
`/model` lists, from the `models_cache.json` Codex keeps in `~/.codex` (or
`$CODEX_HOME`), read once when pitwall starts. Its efforts run from Low to
Ultra. pitwall opens `/model`, moves to the model and then to the effort,
and presses `s`, Codex's key for this session only: Enter would save the
pick to Codex's `config.toml`. Max and Ultra sit under More reasoning,
which pitwall opens on the way. A model pick keeps the effort the session
runs, and an effort pick keeps the model. The permission button offers
Codex's `/permissions` presets: Read only, Ask for approval, Approve for
me and Full access. pitwall picks the preset and answers yes when Codex
asks to confirm Full access, since your pick already did. Codex's screen
does not show the preset, so the button shows the last one pitwall set,
and nothing until then. The model and effort buttons read Codex's footer.
If a menu lacks the pick or does not move, pitwall backs out with Esc, which
saves nothing, and the phone says why.

An older computer sends no lists. The app then shows Claude Code's model
and effort buttons as before, with no mode button.

## Approvals and questions

When the open tab waits on you, a card above the box says what for.
Allow presses the first option of the agent's prompt, Yes: `1` for Claude
Code and `y` for Codex. Deny presses Esc. Both actions require the card to
be current and a permission prompt to be on the screen. Deny does not
compare the command on that prompt.
The card keeps the tool and its full command or file. Long commands scroll
inside the card, and expanding a tool row shows every command line.
If pitwall cannot confirm the permission prompt, the card explains why and
offers Deny and Open on desktop. Open on desktop focuses an existing
pitwall window showing that session.
When the agent's hook reported a shell command, Allow requires the prompt
to show the complete command, including its lines and indentation. Claude
commands may contain tabs; Codex commands with tabs require an answer on
the desktop. Hidden or clipped command text prevents Allow;
[Usage](usage.md) has the details. A
plain-text question takes an answer through the composer. Other terminal
forms take no typed answer through the composer, since Enter would select
an option. Claude Code and Codex terminal questions appear inline in the
chat with 48 dp option buttons. MultiSelect questions have toggles and Submit. Other
takes a typed answer. A Claude Code question with previews beside its
options has no "Type something" row: a typed answer picks "Chat about
this", which closes the question, and goes to Claude as a message. Several questions advance one page at a time, then
show the agent's review or submit page. Each answer names the current page;
a changed page refuses an older tap. Always and Approve plan remain on
the sidebar. pi has no permission prompts.

Any other popup in an agent's terminal, such as folder trust, Claude Code's
auto mode questions or an onboarding note, puts its tab in Waiting on you
with the popup's title and one button per option, as on the desktop. A tap
reads the screen again and refuses when the popup changed. Answer a popup
with no safe button, such as a text field or a multi-select, in its tab.
Folder trust also shows as a card in the tab's chat, with the agent's own
options.

A chat tab shows what its agent asks in full: the tool and its command or
file for an approval, the whole text of a plan, and each question of an
input request with its options. An approval takes Allow, Allow for session,
or Deny with an optional reason the agent reads. A plan takes Approve plan
or Keep planning. A question takes a tapped option or a typed answer. These
go to the chat as the GUI's answers do, by the request's id, so the first
answer from any client wins: one that comes later, from the phone, the GUI,
`pitwall chat approve` or aide, gets "no longer pending", and every client's
copy of the chat drops the request.

## Android app

The same tabs and chats also come as an Android app. It talks to the
phone page's API, so turn the page on and reach it as above first. What
it does:

- pairs by scanning the QR code `pitwall remote pair` shows;
- lists the tabs of several computers in one sidebar, each machine's under
  a line with its name and latency;
- leads each row with its repo's icon, and folds the tabs an agent opened
  under that agent's tab;
- puts Needs you at the top: what waits on you on every machine, with
  Allow and Deny, a question's options and Open;
- draws an agent's replies as the markdown reader does, with tables, code
  blocks and mermaid flowcharts, and opens a `.md` file full screen;
- sends a message during a turn, and answers approvals and Claude Code and
  Codex questions in the chat;
- attaches a picture from the gallery, the clipboard or the keyboard;
- changes Claude Code's model and effort for that session only, the model
  and effort of an Antigravity tab, and the permission mode of both.

<img src="media/phone-app-list.webp" alt="The Android app's Tabs screen: large Tabs title over the demo session picker and 2 waiting badge, a rounded sheet listing box at 497 ms with its api group (Add rate limits waiting for approval with Allow and Deny, Review the PR waiting for input), Fix the checkout race working, Update the README done, Port the docs site parked, and laptop at 18 ms, above a floating New tab on box bar and the Tabs, Agents and Usage bottom bar" width="300"> <img src="media/phone-app-chat.webp" alt="The Android app's chat for Fix the checkout race on box: round back, live state ring and menu buttons, a Worked 2 tools 1 failed group with a failed Bash go test call and Read cart.go, a reply with inline code, a numbered list, Copy and Quote buttons, a user follow-up bubble, a running go test call, and the floating composer with +, permission shield, combined Opus 5.5 · High picker and Stop button" width="300">

### Install the Android app

Download
[pitwall-phone.apk](https://github.com/quanticstudios/pitwall/releases/latest/download/pitwall-phone.apk)
from the latest release on the phone. It is for arm64 phones with
Android 9 or later. Open it, and when Android asks, allow your browser or
file manager to install apps. There is no store listing.

After that the app updates itself. It checks GitHub on launch and every
24 hours while open; Check daily, under Updates in its settings, turns
those checks off. Check for updates checks at once, even with Check daily
off, and says Up to date with the installed version, a failure reason, or
which version is out.

When a newer release has its APK attached, the session list and settings offer Install: the app downloads the APK over
HTTPS from GitHub with a progress bar, checks its size against the release,
and hands it to Android, which asks for one tap to confirm. The first
time, Android also asks you to allow installs from pitwall; allow it in
the screen the app opens, then return. Android checks that the update
carries the same signing key, and the app removes the downloaded file
after Android's result. Dismiss, on the session list, hides that version
until a newer one is out. An update installs over the old app and keeps
your pairings.

### Pair

Run `pitwall remote pair` on the computer, then tap Scan QR code and point
the phone at the code it shows, or at the one in Settings, Phone. The app
pairs as soon as it reads the code. It asks for the camera the first time you
tap Scan; if you say no, paste the link `pitwall remote pair` prints instead,
or tap Enter the address and code instead. A QR code that is not a pairing
link, such as a Wi-Fi code or the tailnet address's QR code without a
pairing code, leaves the camera open and says so. The camera
closes when you tap Cancel, press Back or leave the app. Against pitwall's own
certificate (`tls = true`), the app shows the certificate's SHA-256 next to
the one `pitwall remote pair` printed; They match, pair trusts that
certificate and no other. The app keeps its device token in its own
storage.

The app pairs with more than one computer. **Add machine**, in the menu or
on the **Settings** screen (under the top-right overflow button), runs the
same pairing again, and the lists then show every machine's sessions.
Sessions with the same name on several machines are one session, as a shared
session is in the window's sidebar: each machine heads its own section with
its name and latency in monospace on the right, or offline in red, in the
order Settings lists them. Messages, picks and answers go to the machine
the tab runs on.

The **Settings** screen lists each paired machine as a row with its name,
its daemon's pitwall version (a daemon of v0.2.6 or older shows none), and
its status dot, followed by **Add machine**, **Updates** (**Check daily**
as an On/Off dropdown and **Check for updates**), and the app's own version
under **App**. With more than one machine, drag a row by the grip on its
right to reorder them; every list in the app follows that order. Tap a
machine row to rename it in place or remove it. Remove
asks for a second tap, forgets the token on the phone and unpairs the phone
on the computer too. A machine that is offline then, or older than this
change, keeps the pairing until you revoke it there with **Revoke** in
Settings, Phone, or `pitwall remote revoke`. Back folds an open machine
before it leaves the screen.

### If the app loses its connection

The Android app keeps the last tab list on screen. After five seconds offline,
a banner explains the problem. When you return to the app, it waits five
seconds again before showing the banner. Check the phone's network first. For a
Tailscale address, **Open Tailscale** appears when Android sees no VPN.
If the computer is unreachable, check that it is awake and connected.
If pitwall does not answer, check the phone page on the computer.

For a direct HTTPS connection, the app saves the last IP address with the
pairing. It tries the name first. If DNS fails or takes over a second, the
app tries the saved IP with the same certificate name or pin. A successful
lookup can replace the saved address. Plain HTTP and proxies skip this
fallback.

The app checks a quiet connection after six seconds and allows three seconds
for a reply. It pauses checks and retries in the background. When you return,
it checks the open stream. A switch between Wi-Fi and mobile data also
triggers a check. Incoming data keeps the stream open even if the check
times out. If the stream is down, the default network disappears or the VPN
connects or disconnects, the app starts a fresh connection
without waiting for the next retry.

If you see **Delivery unknown**, check the tab before sending again. The
computer may have received your message, answer or key. The app keeps the
draft and does not repeat the action.

Tap the machine in **Settings**, then **Copy connection log** to copy its
last 32 connection changes since the app opened or the pairing list changed.
The log includes local times and reasons. It leaves out tokens and messages.

### Use

**Tabs** and **Agents** open on a large title with round icon buttons in the
top bar: menu on the left (sessions and machines), search and overflow on
the right (with **Settings** inside overflow). The session switcher sits as
a chip under the title beside the live waiting count, and the content sits in
one rounded sheet above a bottom navigation bar that marks the active tab
(**Tabs**, **Agents**, **Usage**) with a pill while keeping the red count
badge on **Agents**. Scrolling **Agents**, **Tabs** or **Settings** collapses
the large title and session chip smoothly into a 20 dp title in the top bar
(switching without animating under `reduce_motion`) so the sheet rises for more
room; tapping the collapsed title on **Agents** or **Tabs** still opens the
session switcher. A floating pill box over the bottom of each list
(**Start an agent** on Agents, **New tab on `<machine>`** on Tabs) opens the
New tab screen with any typed text filled in and that section's machine
pre-selected.

On **Tabs**, each machine section lists its foldable groups and tab rows
without tinted panels: each row leads with its repo icon and agent badge,
shows the title over the branch in monospace, and puts the state pill
(**Approval**, **Input**, **Working**, **Done**, **Parked**) on the right
with inline **Allow** and **Deny** pills for answerable approvals,
**Restart** for exited tabs, or the relative age. **Done** and **PR open**
go once you have looked at the turn, on either screen. Tapping a row opens its
chat. The session chip or top-left menu button opens every machine's
sessions with a red count of what waits in the others.

Workers start folded under their orchestrator on **Tabs**. Tap the pill
at the right end of its row to show or hide them. The pill shows how many workers
are waiting, then how many are working if none are waiting. Otherwise it
shows the total. While you search, matching workers appear under their
orchestrator and the pill disappears. Clearing the search restores the
previous fold state.

**Agents** groups agents across all paired machines under quiet section
labels: **Needs you** (oldest first, as borderless cards with **Deny** /
**Allow** or **Later** / **Why?** / **Open**), **Blocked** (failed checks
and stopped agents in red), **Working**, and **Done**. Use the top-right
overflow menu to toggle **Waiting only**, or the search button to filter by
tab name, branch, repo or machine.

Agents lists the agents you opened, as the desktop's inbox does, not the
workers they started. When an agent is done but its workers are not, its row
sits under **Working** or **Stopped** and says so. A worker that waits on you
still gets its own card, and a search finds every worker. **Tabs** and an
agent's Crew list them all.

Tap **Why?** for the request type, pane and last sync time. **Refresh**
asks that machine for a fresh list. Swipe right on a Needs you card to allow
a permission prompt or open the request; swipe left (or tap **Later**) to
defer it. The phone remembers that choice across restarts and leaves the tab
out of the active count. Tap **Undo** under **Later** to restore it. A new
request restores it automatically.

A prompt on a pane that is not the tab's own, such as a council seat's,
answers from its card too: agy's folder trust shows **Trust** and **Don't
trust**, a question its options, and a permission prompt **Deny** and
**Allow** once pitwall has read it on the seat's screen. Any other prompt
there reads **On desktop** and **Open** brings the tab up in the pitwall
window; with no window open, start pitwall on that computer and the prompt
waits in its tab.

<img src="media/phone-app-agents.webp" alt="The Android app's Agents screen: large Agents title over main and 2 need you, a Needs you section with arke (Later, Why?, Open) and billing (Deny and Allow), Blocked with since-you-left, Working, a floating Start an agent bar and the Tabs, Agents and Usage bottom bar" width="300">

| Where you are            | Back                                         |
| ------------------------ | -------------------------------------------- |
| Pairing                  | closes the app                               |
| Scanning a QR code       | returns to pairing                           |
| Sidebar                  | closes the app                               |
| A menu                   | closes the menu                              |
| Settings, or Add machine | returns to the sidebar                       |
| New tab                  | closes its list, then returns to the sidebar |
| Chat, keyboard up        | hides the keyboard                           |
| Screen view              | returns to the chat                          |
| Chat                     | returns to the sidebar                       |
| A markdown file          | returns to the file before, then to the chat |

When a machine's connection drops, a red line over its sessions says when
the app tries again (after 1 second, then 2, 4 and so on up to 15) and
why, such as "Nothing answers there: is pitwall's phone page on?", and
Retry tries at once; its last list stays on screen, dimmed, and the other
machines carry on. The line shows too when the machine has no tabs. Coming
back to the foreground tries every machine at once.

A chat's header has a back button, the tab's title over one status line such as `Working 3m · box` (a spinning blue ring while working, which closes into a green check when the turn ends, `Needs you` in yellow, or the agent's name when there is nothing to report), and a more button that opens the tab's menu. While you are scrolled up, that menu has **Latest message**, which goes to the end of the chat. Below it, the log sits in a rounded full-height sheet with no bottom tab bar: tool calls draw as unboxed one-line rows (icon, tool name, monospace argument, red `failed` when failed, and chevron to expand output), and each agent reply has Copy and Quote buttons under it that copy the reply or quote it into the box.

The message box floats at the bottom with 28 dp corners over the sheet: the status line and queued rows (when active) sit on top, then the text field, then a control row inside the box with `+` for pictures, the permission mode shield, one `Model · Effort` chip that opens a combined sheet holding both pickers, and send. When an agent asks a question (AskUserQuestion or a Claude Code / Codex terminal question), one grouped rounded card sits directly above the message box with radio or checkbox option rows, each option's description under it, and a star on the recommended choice; typing in the box below answers in your own words.

A terminal tab's menu has Screen, which opens the tab's Screen view: the screen as text, as `pitwall read --screen` prints
it, read again each second while the view shows. A wide screen gets a
smaller font, down to a point, then scrolls sideways. Keys under it press
into the tab as `pitwall send-key` does: Esc, Tab, Shift+Tab, Ctrl+C and
Enter, the four arrows, and 1 to 9. Use them for a menu pitwall does not
know, such as Claude Code's "Autocompact at 400k tokens?" dialog. When such
a menu holds your queued messages, the line over the box says "waiting: a
menu is open in the agent's terminal" with Open screen at its end. Once
the menu closes, the messages go in. A guarded tab refuses the keys. If
the tab closes while its Screen view shows, the app returns to the
sidebar and says "<tab> closed."

While the agent works and the box is empty, the send button is Stop, a
square. It interrupts the turn as the window's Stop does. For an agent in a
terminal that is Esc, and the queue waits until you send again.

### Crew

A chat whose tab started workers or spawned running or recent subagents shows a
"Crew · N" chip under its title pill, where N equals the drawn lanes. An amber
dot means a worker waits on you. Tap the chip to open the Crew sheet. Tap
outside the sheet, the close button, or Back to close it.

Crew draws one lane per child worker and running or recent subagent on a shared
time axis (capped to at most 3 ticks on phones) using the desktop Crew colors:
working, CI running (striped), PR open, needs you, failed, merged (green tick),
idle, and done. Finished subagents from an ended turn drop out after 5 minutes
(subagents in an active turn stay while it runs, and inactive running subagents
age out after 2 hours), and the legend lists only states present in the drawn
lanes. A lane for a fleet worker also shows its driver and its timebox
meter, yellow once the worker runs past its timebox.

When workers need you, a top banner reads "N needs you · <worker> ..." and each
needs-you lane opens automatically at the top with the question, one button per
structured answer the daemon reports, and a reply box for non-approval
questions. Approvals go through `POST /api/answer` (never typed text), TUI
menus go through `POST /api/press`, button-only waiting forms go through
`POST /api/form`, and replies or worker messages go through `POST /api/send`
and report whether the daemon delivered or queued them.

Tap any lane to expand it inline with an on-demand redacted output peek
(`GET /api/peek?tab=&pane=`, reading the worker's latest assistant text and
running tool call rather than its input box), pull request and CI status,
queued messages, a send box, Open chat, and Kill with a confirmation step
(`POST /api/close`). The event stream carries enriched optional Crew fields
(`state`, `startedAt`, `history`, `pr`, `queue`, `at`, `activityState`,
`detail`, `command`, `answer`, `allowBlocked`, `buttons`, `options`, `menu`,
`question`, `requests`, `formId`, `formTitle`, `formButtons`) inside each tab's
`workers` array and emits `feed` events for the open chat's subagents. Older
daemons without `press`, `form`, or `peek` advertised in `hello` remain
compatible: Crew infers lane state from `group` and `chip` and keeps menu or
form buttons disabled.

#### Fleet API

The `hello` event on `GET /api/stream` advertises `fleet: true` when the
daemon serves fleet snapshots. The app reads them for a fleet worker's
driver and timebox meter on its Crew lane. When the field is absent or
false, Crew shows the lanes without them.
`GET /api/fleet` returns the fleet snapshots for this machine's sessions,
leaving out sessions with neither a plan nor an orchestrator. Each snapshot
has the session, selected orchestrator, plans and graph described in the
[WebSocket protocol](web-protocol.md#fleet).

Use `GET /api/stream?fleet=1` to subscribe to fleet events. The stream
sends `fleet-plan` on connect and when a plan, its session or the
selected orchestrator changes. `fleet-lanes` reports changes to the graph.
Both events carry the full snapshot array. An empty array clears the fleet.

Snapshots carry the daemon's own IDs: its session ID, tab IDs and plan
task IDs. The phone app rewrites IDs after it reads them. It sets a
snapshot's session ID to `s:` and the session name, as the sidebar does,
so machines with the same session name share it, and it prefixes
workspace, task and pane IDs with the paired machine's ID.

The fleet read and stream use the paired device's Bearer token.
Use the existing answer and send routes for human actions. Plan and
dispatch commands are available only on the local socket.

### Start, close and restart tabs

The floating pill box at the bottom of **Agents** ("Start an agent") and
**Tabs** ("New tab on `<machine>`"), or **New tab** in the overflow menu,
opens New tab for the session shown with any text typed into the box filled
into **First message**. When the session is on several machines, Machine
picks the one to start on (defaulting to the section you last touched on
Tabs).

- **Folder** lists the folders of the session's tabs, its groups and the
  tabs closed since, or Type a path, such as `~/src/shop`. The folder must
  exist on that machine. Each shows its name, then its path with `~` for
  home, cut in the middle so the end that tells two folders apart shows.
- **Agent** lists Claude Code, Codex and Antigravity when they are on the
  machine's PATH, Terminal, then your `[[agents.preset]]` entries.
- **Worktree** is None, or New worktree with a branch name. It shows for a
  repo or a typed path.
- **First message** is optional and goes to the agent as its first turn. A
  terminal takes none, and a message cannot start with a dash.

Start opens the tab as `pitwall new` does, or `pitwall worktree new` for a
new worktree, with the same checks and the guard a preset asks for, and
shows its chat. A worktree tab with a terminal gets a shell. Configured
worktree links can point to files and directories in the main checkout,
including on Windows.

A chat's menu, under its title pill, has Close tab, which asks for a second tap and ends what
runs in the tab, and Restart for a tab whose command exited. Restart runs
the command again in its folder, or resumes its agent's session when
pitwall knows it, as a restart of pitwall would. An exited tab also has
Restart on the line under its chat, where its exit code shows, and as a
pill on its row in the sidebar; each takes one tap. A failed restart says
why on that line or over the sidebar.

A tab with an open pull request has Merge when green there too, in the app
and under ⋯ on the page, with what it waits for or why it turned off, which
stays there after the pull request closed until Clear merge alert. It is
the switch of the tab's menu on the computer
([usage](usage.md)), sent as `POST /api/merge-when-green`
with `{"tab": "<id>", "on": true}`. Turning it on takes a phone paired from
Settings, Phone or from a terminal outside pitwall.

A daemon older than the app shows neither the +, the menu, the Screen
button nor Stop. Any other call it does not know says "Update pitwall on
<machine> to use this."

`go run ./cmd/pitwall-phone` runs the app in a desktop window, and
`-demo 1` pairs it with a server of made-up tabs in the same process, and
`-demo 2` with two, as the machines box and laptop.
`-serve-demo 0.0.0.0:7792` serves that demo alone and prints its pairing
link, which an emulator reaches at `http://10.0.2.2:7792`; with `-demo 2`
it serves box's.

### Usage

Usage, the third tab of the bottom bar, shows what Settings, Usage shows
on the desktop. With two or more paired machines it has a tab per machine,
named as the Tabs list names it, since each can run its own Claude, Codex
and Antigravity accounts: a tab shows that machine's numbers alone, from
its own daemon. The app remembers the picked tab while it runs. It reads
the machines when it opens, when the window changes and on the refresh
button.

- **Limits** has a card per agent, account profile and named limit, such as
  Codex GPT-Spark. Each window has a bar, its percent used and when it
  resets, as Settings words it, and how old the reading is when it is more
  than 15 minutes old.
- **Models** lists each agent's models for Today, 7 days or 30 days, with
  tokens and cost, by cost and then tokens. A total row heads each agent,
  and a Total row ends the list. A machine with `[usage] show_cost = false`
  shows its tokens and no cost, and a model without a price reads
  Unpriced, never $0.
- A machine that is offline, or whose daemon is older than the app, says so
  in its tab in place of numbers.

The app reads `GET /api/usage?days=N`, N from 1 to 90 and 7 when left
out. It answers `showCost`, the `limits` and the `models` with their
`provider`, `model`, `priced`, `cost` and `tokens`. A daemon that serves it
says `usage: true` in the stream's `hello`. Reading the session files can
take seconds: after 20 seconds the route answers 503, and the read goes on,
so the next request answers sooner.

### Pictures

In a Claude Code or Codex terminal chat, tap the paperclip to choose a
picture, or the clipboard button to paste a picture copied by another
Android app. Android grants access to the chosen picture without a storage
permission. A hold of half a second on the message field opens Paste,
which attaches a picture from the clipboard or pastes its text. A picture,
sticker or GIF from the keyboard, such as Gboard's or Samsung Keyboard's
clipboard panel, attaches too, on Android 12 and later. Send waits while
it loads, and it stays with the chat it was inserted in: a picture that
finishes after you leave that chat is dropped. The clipboard
button reads an item's own `content://` URI whatever its type label says.
It also reads a `content://` or `file://` URI written as text, a URI list
or an `<img>` in HTML, but Android lets pitwall open those only when the
app that holds the picture is visible to it. Otherwise the composer says
"pitwall has no access to that picture". It tries the clip's URIs in
order and takes the first that holds a picture, so a document or an
unreadable URI before it does not hide it. With no picture on the
clipboard, it says whether the clipboard holds text, a link or nothing.
The composer shows a thumbnail with a remove button. Send
uploads the picture with the message; an upload or send failure keeps it
in the composer for retry. One picture fits each message.

The phone page also accepts a picture through Attach picture or a paste
into the message box. Pictures must be PNG, JPEG, GIF or WebP, up to
20 MiB. The Android preview accepts up to 40 megapixels. The authenticated
upload checks the bytes and saves a private file under `paste/<tab>/` in
the daemon's state folder. The existing desktop image delivery pastes that
file's path into the agent before the message. Closing the tab removes its
paste folder. An older daemon without uploads hides the attachment controls.

### Markdown files

An agent's reply draws as the [markdown reader](usage.md#markdown-reader)
draws a file. A table keeps each column at least 112dp wide; when its
columns do not fit the screen, swipe it sideways, or drag the bar under
it. A code block scrolls sideways the same way.

Tap a markdown path in a reply, such as `docs/plan.md`, a link to a
markdown file, or Open on the row of a tool that read or wrote one, and
the app shows that file full screen. Its images show too, and its links
to other markdown files open in its place; Back goes back through them,
then to the chat. Other links are copied, as before.

The app asks the computer for the file with `GET /api/file?tab=&path=`
and its device token. pitwall reads a relative path from the folder the
tab's agent works in, `~/` from your home folder, and opens it only
inside the tab's repo. It serves
`.md` and `.markdown` files, and PNG, JPEG, GIF, WebP and SVG images
checked by their content, up to 10 MiB each. It opens them through the
gate the web protocol's [workspace files](web-protocol.md#workspace-files)
use, on Linux only in this release: the tab must be trusted, a repo top
you opened on the machine, and each folder on the way is opened by
identity, so neither `..` nor a symlink on the path, git's folder, the
home folder or an account folder is passed. A symlink at the end must be
relative, stay inside the repo and end at a file of the same kind, so
`notes.md -> secret.txt` is refused and `CLAUDE.md -> AGENTS.md` reads
`AGENTS.md`. A file with a second hard link is refused, as that link can
be outside the repo. A refusal says why, with the web protocol's code in
an `X-Pitwall-Code` header. An SVG gets the reader's checks before it is sent: no
`<use>`, at most 64 levels deep and 20,000 elements. Images from the
web load on the phone, by the reader's rules. A computer running an older
pitwall serves no files, and the app leaves paths as plain text.

### Build it yourself

`sh scripts/apk.sh` builds `dist/pitwall-phone.apk` with
[gogio](https://gioui.org/doc/install/android) and prints its path. It
needs the Android SDK in `~/Android/Sdk` (or `ANDROID_SDK_ROOT`) with
build-tools, a platform and the NDK, and runs Java 17 through mise
(`java@temurin-17`). The APK is for arm64 phones; `ARCH=amd64` builds one
for the x86_64 emulator, and `ARCH=arm64,amd64` one for both. It is signed
with a debug key the script makes on first use, `dist/android/debug.keystore`,
which git ignores. `PITWALL_APK_KEY` selects an existing key instead. Keep
that file: Android installs an update only over an APK signed with the same
key. A self-built APK with another key cannot take the release APK as an update.

The script stamps the APK with pitwall's version: the highest stable
release tag the commit contains, and the commits since. A build 3 commits
after tag v0.2.6 gets versionName `v0.2.6` and versionCode 206003:
the tag's three numbers as two digits each after the first, then the
commit count as three. Each release and each commit after it raises the
code, so Android takes every newer build over the last. A maintenance tag
merged in later, such as v0.2.10 into v0.3.x, does not lower it. The
script refuses a shallow clone (`git fetch --unshallow --tags` first),
since it would count too few commits, a tag whose minor or patch is 100 or
more, and a build more than 999 commits after its tag. `sh scripts/apk.sh --version` prints the
three-part number, the code and the version the app shows without building.
The app shows the exact tag on a release build, or the tag plus commit count
and hash on a build after it. A build after a tag never offers that same tag
as an update.

To install your build, turn on USB debugging and run
`adb install dist/pitwall-phone.apk`, or copy the APK to the phone and
open it there. Your build carries your own key, so Android will not
install it over the release APK, or the release over it: uninstall the
other one first, which forgets its pairings.

## What pitwall logs

`daemon.log` gets a line for each pairing, each opened stream, each
answer, menu press, form answer, message and model or effort pick, with the device's name: "allow
sent to pane …", "menu option pressed in pane …", "form … answered", "message of 42 bytes queued for pane …", "/model sonnet
sent to pane …", "key esc sent to pane …", "stop sent to pane …", and for each file the app reads, its size and tab, never
its path, nor what a message, a reply, a reason or an answer said. A tab the
app opens logs its agent, folder and id, and whether it is a new worktree,
never its first message; a close or a restart logs the tab or pane.

The page loads only its own script and stylesheet, and puts agent text on
screen as text: a reply's markdown becomes paragraphs, lists and code, and
nothing in it runs. Links open in a new tab with no referrer.

A paired phone can open the full web client when `[web] bundle` names one.
The full client can upload attachments through the paired listener. See
[Web client](remote.md#web-client) and [uploadAttachments](web-protocol.md#uploadattachments).

## Notifications

The phone page can send a push for an approval, question, plan, error
or finished turn. After enabling push, open **Notifications** on the
page to turn off **Agent errors** or **Finished turns** for that browser
on that machine. Clear both boxes to receive only requests for a reply.

The desktop notification rules still apply. The phone gets only what you have
not seen in a window, at most one every 3 seconds per tab, and an approval
or an error at high urgency. The
background service decides, so pushes come with every window closed. A
device gets at most 6 a minute. Each push holds the tab's title, its
state and the line the page shows; tapping it opens that tab's chat.

Push needs HTTPS with a certificate the phone trusts, which `tailscale
serve` gives. Browsers refuse it with the certificate pitwall makes for
itself. Then open the page and tap Turn on, and allow notifications.

On an iPhone (iOS 16.4 or later), only a page added to the Home Screen
gets pushes:

1. Open the pairing link in Safari.
2. Tap Share, then Add to Home Screen.
3. Open pitwall from the Home Screen. It keeps its own storage, so it is
   not paired yet: enter the code that `pitwall remote pair` or Settings,
   Phone shows.
4. Tap Turn on, then Allow.

Settings, Phone shows under each paired device whether it gets pushes,
and Send test sends it one. pitwall signs pushes with a key it makes
once, `remote/vapid.pem` in the state folder (mode 0600), and keeps each
device's subscription next to its token. A push service such as Apple's,
Google's or Mozilla's carries each push; it sees when and how much, but
the text is encrypted for the phone. A subscription the push service
reports gone is dropped.

## Another address

To serve on your network without Tailscale, set an address other than
loopback. pitwall then requires HTTPS, with a certificate it makes for
itself:

```toml
[remote]
enabled = true
listen = "0.0.0.0:7777"
tls = true
```

The phone's browser will warn that it does not know the certificate.
`pitwall remote pair` prints the certificate's SHA-256; compare it with the
one the browser shows before you continue. A non-loopback address without
`tls = true` is a config problem, and the page stays off.
