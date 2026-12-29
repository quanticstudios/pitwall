# Keybindings

Three presets ship. **conventional** is the default on Linux and Windows and
follows Linux terminal defaults (Ghostty, kitty, GNOME Terminal); it leaves
plain Ctrl+letters and readline's Alt+B/F/D/. to the shell. **aide** is the
Alt-key layout pitwall started with. **mac** is the default on macOS: it puts
the app's keys on Cmd, as macOS apps do, so every Ctrl key reaches the
shell. Pick one with `preset` in [config.toml](config.md) and override single
actions there; a config that names a preset keeps it on every platform. The
settings button in the sidebar footer shows the bindings in effect.

In a config, `Super` and `Cmd` are the same modifier: the Command key on
macOS, the logo key elsewhere.

Ctrl+Shift+P (Cmd+Shift+P in mac) opens the command palette: every
action, its group and the keys bound to it in your config, filtered as you
type. Enter runs the highlighted one, the same as its key would; an action
with no key, like the tab and pane mode ones while their prefix is unbound,
runs from there too. Arrows or Ctrl+J/K move, Esc closes. Rebind it with
`command_palette`. With nothing typed, the last five actions you ran from
it come first. A pane mode action that does what a window action does,
such as Split the pane below, is one row with both keys. The nine Go to
tab actions are one row, "Go to tab 1–9", until you type a digit.

Choose **Search all sessions** in the palette to search every pane's scrollback
and the agent transcripts the side panel supports, including detached tabs.
Results arrive grouped by tab as you type. Enter focuses the tab and scrolls
to a terminal match, or shows the matching transcript excerpt in that tab.
History retained behind a fullscreen app is searchable too; Enter shows its
excerpt without interrupting the app.
Transcript times come from the agent's file. Scrollback times say when it was
captured, since terminal lines have no timestamps. Broad queries show up to 100
matches per pane and source, 10,000 total; narrow the query when more exist.
`search_all` is unbound in every preset. Bind it under `[keys]` if wanted.
`picture_in_picture`, which keeps the focused pane in a corner over the
other tabs, is unbound too; see [Picture in picture](usage.md#picture-in-picture).
So is `peek_tab`, which picks a tab to show over yours; see [Peek](usage.md#peek).

Ctrl+Shift+K (Cmd+K in mac) opens tab search in the same card: every tab of
every session and host, and the tabs you closed, by name, branch, group,
folder, agent, pull request or first prompt. Enter shows or reopens the
highlighted tab, Delete forgets a closed one, and the last row searches all
sessions for the query instead. Plain Ctrl+K reaches the terminal. See
[Tab search](usage.md#tab-search).

`edit_scrollback` opens the focused pane's history and screen in an editor
split. It is unbound in every preset. For example:

```toml
[keys]
edit_scrollback = "Ctrl+Shift+F12"
```

Choose a chord that is free in your preset. See [Tabs and panes](usage.md#tabs-and-panes)
for editor selection and the right-click menu.

`clear_pane` clears the focused pane's screen and scrollback while keeping the
current prompt line at the top of the screen. In a full-screen app on the
alternate screen, such as vim or an agent TUI, it does nothing. It is unbound
in every preset; bind it under `[keys]` or run **Clear pane** from the command
palette.

`scroll_to_top` and `scroll_to_bottom` scroll the focused pane to the oldest
line of its scrollback or back to the live screen. Both are unbound in every
preset, so Shift+Home and Shift+End keep reaching the program; bind them under
`[keys]`, for example `scroll_to_top = "Shift+Home"`.

`show_machine_load` and `hide_machine_load` set `[sidebar] machine_load` to
`"always"` or `"off"`. Both are unbound in every preset; bind them under
`[keys]` or run **Show machine load** and **Hide machine load** from the
command palette.

`sidebar_tab_window`, `sidebar_tab_open` and `sidebar_tab_closed` set the left
sidebar for the current tab to **Same as window**, **Open** or **Closed**. All
three are unbound in every preset; bind them under `[keys]` or run them from
the command palette while the sidebar is closed. `toggle_sidebar` flips the
setting that decides the current tab: the tab's own when set, a new tab
override when a parent tab or folder decides, or the window's default
otherwise.

To find what a key does, type it: in the palette, the settings search or the
search field on the Keyboard shortcuts page, `ctrl+shift+d`, `shift ctrl d`
and `⌃⇧D` all list only the actions bound to Ctrl+Shift+D. `+`, `-` and
spaces separate keys, modifiers go in any order, and cmd, command, ⌘, super,
win and meta all mean Super (Cmd in mac), ctrl, control and ^ mean Ctrl,
alt, option, opt and ⌥ mean Alt, and ⇧ means Shift. Return, esc, del, pgup
and the arrows ↑ ↓ ← → work too. A query that is not a whole chord, like
`split` or `command`, matches names as before. On the Keyboard shortcuts page, **Record keys**
finds the next chord you press instead, in every table: window, sessions,
tab mode and pane mode. It says "Nothing uses Ctrl+Shift+J" when nothing
does. Esc or a second click stops it. Keys your desktop takes for itself
never reach pitwall, so type those.

conventional:

| Keys                                    | Action                                                    |
| --------------------------------------- | --------------------------------------------------------- |
| Ctrl+Shift+T                            | New tab below this one, in its folder                     |
| Ctrl+Shift+W                            | Close the pane (the tab with its last one), or the tab's [popup](usage.md#popups) |
| Ctrl+Tab / Ctrl+Shift+Tab               | [Agent switcher](usage.md#agent-switcher): agent tabs of every session and host, most recently used first; a quick Ctrl+Tab goes back to the agent before, Ctrl+Shift+Tab opens it on the last |
| Ctrl+PageDown / Ctrl+PageUp             | Next / previous tab, across groups                        |
| Ctrl+Shift+PageDown / Ctrl+Shift+PageUp | First tab of the next / previous group                    |
| Alt+1-9                                 | Go to the Nth tab the sidebar shows; hold Alt to number them |
| Ctrl+Shift+O                            | Split the pane to the right                               |
| Ctrl+Shift+E                            | Split the pane below                                      |
| Ctrl+Alt+Arrows                         | Focus the pane that way; with none that way the key goes to the pane |
| Ctrl+Shift+B                            | Show or hide the sidebar                                  |
| Ctrl+Shift+H                            | Move the keyboard into the sidebar, or back to the pane   |
| Ctrl+Shift+L                            | Show or hide the agent panel                              |
| Alt+T                                   | On a chat tab or a pane running Claude Code: flip between the chat and the TUI |
| Ctrl+= / Ctrl+- / Ctrl+0                | In a chat: text a point bigger (Ctrl++ too) / smaller / back to the interface size |
| Ctrl+Shift+R                            | Review the tab's changes: comment, then send to its agent |
| Ctrl+Shift+U                            | Go to the tab that needs you, newest first, in any session |
| Ctrl+Alt+U                             | Jump to the pane you last sent an agent prompt, across sessions |
| Ctrl+Shift+M                            | Show or hide the board: every agent tab as a card, by what it needs |
| Ctrl+Alt+F                              | Show or hide the fleet view: workers by what they need, or as a transit map, with an inspector |
| Ctrl+Alt+M                              | Show or hide the monitor: the machine's CPU, memory, drives, network and processes |
| Ctrl+Alt+S                              | Show or hide skillshare, while its CLI is on PATH         |
| Ctrl+Shift+Y / Ctrl+Shift+D             | Allow / Deny the permission prompt of the focused pane, else of the shown tab |
| Ctrl+Shift+A                            | New task: an agent on a prompt, started now or queued     |
| Ctrl+Shift+S                            | Session switcher                                          |
| Ctrl+Shift+] / Ctrl+Shift+[             | Next / previous session                                   |
| Ctrl+Shift+N                            | New session                                               |
| Ctrl+Shift+P                            | Command palette: every action and its keys                |
| Ctrl+Shift+K                            | Search tabs, open and closed, in every session            |
| Ctrl+Shift+C / Ctrl+Shift+V             | Copy selection / paste (also Ctrl+Insert / Shift+Insert)  |
| Ctrl+V in Claude Code or Codex          | Paste text or an image                                    |
| Ctrl+Shift+X                            | Copy mode: select and copy with the keyboard              |
| Ctrl+Backspace                          | Delete the word before the cursor (sends Ctrl+W)          |
| Shift+PageUp / Shift+PageDown           | Scroll back / forward one page                            |
| Ctrl+Shift+F                            | Find in the pane's scrollback                             |
| Ctrl+Shift+I                            | Insert file paths at the cursor                           |
| Ctrl+Shift+G                            | Hints: label URLs, paths, hashes, #numbers and IPs to copy or open |
| Ctrl+Alt+Shift+G                        | Hints in every pane the tab shows                         |
| Ctrl+Shift+Up / Ctrl+Shift+Down         | Scroll back / forward to the previous / next shell prompt |
| Ctrl+Shift+J                            | Browse command blocks in the focused pane                 |
| Ctrl+Alt+A                              | Add the selection to the chat as a terminal excerpt       |
| Escape                                  | Close a dialog or settings, cancel a drag                 |

conventional leaves tab mode and pane mode unbound so Ctrl+T and Ctrl+P
reach the shell. Give `tab_prefix` or `pane_prefix` a chord in config.toml
or the settings page to use them; their keys are the ones in the aide table.
The command palette runs their actions either way.

In a chat tab's terminal view, and in any pane running Claude Code, Alt+T
(aide and conventional; Cmd+Option+T in mac) flips to the chat and back, so
Claude Code's own Alt+T toggle never reaches its TUI. Rebind `chat_terminal`
to keep it. The chat's own keys are under [The desktop chat](#the-desktop-chat).

aide:

| Keys                              | Action                                         |
| --------------------------------- | ---------------------------------------------- |
| Alt+J / Alt+K                     | Next / previous tab, across groups             |
| Ctrl+Tab / Ctrl+Shift+Tab         | [Agent switcher](usage.md#agent-switcher)      |
| Alt+H / Alt+L                     | Previous / next pane                           |
| Alt+Up / Alt+Down                 | Same as K / J                                  |
| Alt+Left / Alt+Right              | Focus the pane that way; with none that way the key goes to the pane |
| Alt+Shift+Up / Alt+Shift+Down     | Focus the pane above / below; with none, nothing |
| Alt+1-9                           | Go to the Nth tab the sidebar shows; hold Alt to number them |
| Alt+Shift+T                       | New tab below this one, in its folder          |
| Alt+N                             | Split the pane to the right                    |
| Alt+Shift+N                       | Split the pane below                           |
| Alt+Shift+W                       | Close the pane                                 |
| Ctrl+B                            | Show or hide the sidebar (the shell no longer gets Ctrl+B) |
| Ctrl+Shift+B                      | Move the keyboard into the sidebar, or back to the pane |
| Ctrl+Shift+L                      | Show or hide the agent panel                   |
| Alt+T                             | On a chat tab or a pane running Claude Code: flip between the chat and the TUI |
| Ctrl+= / Ctrl+- / Ctrl+0          | In a chat: text a point bigger (Ctrl++ too) / smaller / back to the interface size |
| Ctrl+Shift+R                      | Review the tab's changes and comment on them   |
| Alt+U                             | Go to the tab that needs you, newest first, in any session |
| Ctrl+Alt+U                             | Jump to the pane you last sent an agent prompt, across sessions |
| Ctrl+Shift+M                      | Show or hide the board                         |
| Ctrl+Alt+F, Alt+F                 | Show or hide the fleet view when the session has a fleet (otherwise passes to the pane) |
| Ctrl+Alt+M                        | Show or hide the monitor                       |
| Ctrl+Alt+S                        | Show or hide skillshare                        |
| Ctrl+Shift+Y / Ctrl+Shift+D       | Allow / Deny the permission prompt of the focused pane, else of the shown tab |
| Ctrl+Shift+A                      | New task: an agent on a prompt, started now or queued |
| Alt+S                             | Session switcher                               |
| Alt+] / Alt+[                     | Next / previous session                        |
| Ctrl+Shift+P                      | Command palette: every action and its keys     |
| Ctrl+Shift+K                      | Search tabs, open and closed, in every session |
| Ctrl+T then n                     | New tab outside every group                    |
| Ctrl+T then g                     | New tab in this tab's group                    |
| Ctrl+T then x                     | Close the tab                                  |
| Ctrl+T then r                     | Rename the tab                                 |
| Ctrl+T then h / l or Left / Right | Previous / next tab in the group               |
| Ctrl+T then 1-9                   | Go to the Nth tab the sidebar shows            |
| Ctrl+T then u                     | Go to the tab that needs you, newest first     |
| Ctrl+T then s                     | Session switcher                               |
| Ctrl+T twice                      | Send Ctrl+T to the terminal                    |
| Ctrl+P then n                     | New pane, split along its longer side          |
| Ctrl+P then d / r                 | Split the pane down / right                    |
| Ctrl+P then x                     | Close the pane                                 |
| Ctrl+P then h / j / k / l or Arrows | Focus the pane left / below / above / right  |
| Ctrl+P then f                     | Fullscreen the pane, or end it                 |
| Ctrl+P then p or Tab              | Next pane                                      |
| Ctrl+P then Esc or Enter          | Leave pane mode                                |
| Ctrl+P twice                      | Send Ctrl+P to the terminal                    |
| Ctrl+Shift+C / Ctrl+Shift+V       | Copy / paste (also Ctrl+Insert / Shift+Insert) |
| Ctrl+V in Claude Code or Codex    | Paste text or an image                         |
| Ctrl+Shift+X                      | Copy mode                                      |
| Ctrl+Backspace                    | Delete the word before the cursor (sends Ctrl+W) |
| Shift+PageUp / Shift+PageDown     | Scroll back / forward one page                 |
| Ctrl+Shift+F                      | Find in the pane's scrollback                  |
| Ctrl+Shift+I                      | Insert file paths at the cursor                |
| Ctrl+Shift+G                      | Hints in the focused pane                      |
| Ctrl+Alt+Shift+G                  | Hints in every pane the tab shows              |
| Ctrl+Shift+Up / Ctrl+Shift+Down   | Scroll back / forward to the previous / next shell prompt |
| Ctrl+Shift+J                      | Browse command blocks in the focused pane       |
| Ctrl+Alt+A                        | Add the selection to the chat                   |
| Escape                            | Close a dialog or settings, cancel a drag      |

mac:

| Keys                                    | Action                                                    |
| --------------------------------------- | --------------------------------------------------------- |
| Cmd+T                                   | New tab below this one, in its folder                     |
| Cmd+W                                   | Close the pane (the tab with its last one)                |
| Cmd+Shift+W                             | Close the tab and all its panes                           |
| Cmd+Shift+] / Cmd+Shift+[               | Next / previous tab                                       |
| Ctrl+Tab / Ctrl+Shift+Tab               | [Agent switcher](usage.md#agent-switcher), as in conventional; Cmd+Tab is macOS's own |
| Cmd+Shift+PageDown / Cmd+Shift+PageUp   | First tab of the next / previous group                    |
| Cmd+1-9                                 | Go to the Nth tab the sidebar shows                       |
| Cmd+D / Cmd+Shift+D                     | Split the pane to the right / below                       |
| Cmd+Option+Arrows                       | Focus the pane that way; with none that way the key goes to the pane |
| Cmd+B                                   | Show or hide the sidebar                                  |
| Cmd+Shift+B                             | Move the keyboard into the sidebar, or back to the pane   |
| Cmd+L                                   | Show or hide the agent panel                              |
| Cmd+Option+T                            | On a chat tab or a pane running Claude Code: flip between the chat and the TUI |
| Cmd+= / Cmd+- / Cmd+0                   | In a chat: text a point bigger (Cmd++ too) / smaller / back to the interface size |
| Cmd+Shift+R                             | Review the tab's changes: comment, then send to its agent |
| Cmd+U                                   | Go to the tab that needs you, newest first, in any session |
| Cmd+Option+U                           | Jump to the pane you last sent an agent prompt, across sessions |
| Cmd+Shift+M                             | Show or hide the board: every agent tab as a card, by what it needs |
| Cmd+Shift+Y / Cmd+Shift+N               | Allow / Deny the permission prompt of the focused pane, else of the shown tab |
| Cmd+Shift+A                             | New task: an agent on a prompt, started now or queued     |
| Cmd+S                                   | Session switcher                                          |
| Cmd+] / Cmd+[                           | Next / previous session                                   |
| Cmd+N                                   | New session                                               |
| Cmd+Shift+P                             | Command palette: every action and its keys                |
| Cmd+K                                   | Search tabs, open and closed, in every session            |
| Cmd+,                                   | Settings                                                  |
| Cmd+C / Cmd+V                           | Copy selection / paste                                    |
| Ctrl+V in Claude Code or Codex          | Paste text or an image, as Cmd+V does there               |
| Cmd+Shift+X                             | Copy mode                                                 |
| Shift+PageUp / Shift+PageDown           | Scroll back / forward one page                            |
| Cmd+F                                   | Find in the pane's scrollback                             |
| Cmd+Shift+I                             | Insert file paths at the cursor                           |
| Cmd+Shift+G                             | Hints in the focused pane                                 |
| Cmd+Option+Shift+G                      | Hints in every pane the tab shows                         |
| Cmd+Up / Cmd+Down                       | Scroll back / forward to the previous / next shell prompt |
| Cmd+Shift+J                             | Browse command blocks in the focused pane                 |
| Cmd+Option+A                            | Add the selection to the chat                             |

Like conventional, mac leaves tab mode and pane mode unbound.

Tab mode runs one key and ends. Pane mode stays on, zellij style, so
Ctrl+P d j x splits, moves down and closes in one go; it ends on Esc, Enter,
Ctrl+P or any key it does not know. A pill at the bottom left shows the
mode and its keys. A fullscreen pane ends when focus leaves it or it closes.

next_tab and prev_tab (Ctrl+PageDown and Ctrl+PageUp, Alt+J and Alt+K in
aide), agent_switcher (Ctrl+Tab, and Ctrl+Shift+Tab to start from the last, in every preset), Alt+1-9 and the jump key change tabs without leaving the pane. To
reach the rest of the sidebar from the keyboard, press focus_sidebar:
Ctrl+Shift+H in conventional, Ctrl+Shift+B in aide, Cmd+Shift+B in mac.
"Focus sidebar" in the command palette does the same. A ring marks one
row, starting on the shown tab, or on the agent in it that asks you
something, and every key goes to the sidebar until you leave; none
reaches a pane. A hidden sidebar shows until then. The footer lists the
keys.

| Keys                       | Action                                                        |
| -------------------------- | ------------------------------------------------------------- |
| Up / Down, k / j           | Previous / next row: group headers, tabs, their agents and workers |
| Home / End                 | First / last row                                              |
| PageUp / PageDown          | A page up / down                                              |
| Right, l                   | Open a closed group or a tab's folded agents and workers, else go into it |
| Left, h                    | Close an open group or fold a tab's agents and workers, else go up a level |
| Enter                      | Show the tab or worker, or focus the agent's pane, and go back to it; on a group, open or close it |
| Space                      | Show the tab and stay in the sidebar                          |
| Shift+F10, Menu            | The row's menu; Up / Down, Enter, Right into Move to group, Esc |
| F2                         | Rename the tab or group                                       |
| Delete                     | The Delete dialog: it closes the tab, and removes a worktree pitwall made |
| allow_prompt / deny_prompt | Answer the permission prompt of the row's agent               |
| Esc, focus_sidebar again   | Back to the shown tab's pane                                  |

An agent's row acts for its tab with F2, Delete and the menu. Other
bound keys work as usual. A click in a pane, a dialog, the palette or a
switcher also ends it.

The reply editor under a row (Reply, or Reply… in the row's menu, see
usage.md, Replying from the sidebar) takes these keys:

| Keys        | Action                                                       |
| ----------- | ------------------------------------------------------------ |
| Enter       | Send the reply                                               |
| Shift+Enter | New line                                                     |
| Esc         | Close and keep the draft for the tab                         |
| Up / Down   | On the first / last line: earlier / later replies            |
| Backspace   | Right after a pasted block: remove the whole block           |
| Ctrl+V      | Paste; with an image and no text on the clipboard, attach it |

Ctrl+Shift+F (Cmd+F in mac) opens a find bar at the top right of the focused pane. It
searches the pane's history (10,000 lines unless `scrollback` says otherwise) and screen as you type,
ignoring case unless the query has a capital letter. Enter or F3 goes to the
next match up, Shift+Enter or Shift+F3 back down, and the bar shows "3 of 17".
The up, down and × buttons at the bar's right edge do the same, and its
border turns red when nothing matches. Escape closes it and returns to the
live screen. A line that wrapped matches
only within each of its rows. While the background service runs a pitwall
from before find, the bar says "Search needs the background service
restarted" and searches nothing; it searches once the service restarts.

Ctrl+Shift+I (Cmd+Shift+I in mac) opens the path picker on the focused
pane: the files under its folder, filtered as you type, in the palette's
card. Enter types the highlighted file's path at the cursor, Tab or
Ctrl+Space marks several for one Enter, Shift+Enter opens the highlighted
file with `[terminal] open_path` or the desktop opener, and Esc closes. See
[Insert a path](usage.md#insert-a-path).

Copy mode (Ctrl+Shift+X, Cmd+Shift+X in mac) selects and copies with the
keyboard, as in tmux. A block cursor starts on the terminal's cursor and a
badge at the bottom right of the pane names the mode. While it is on, no key
reaches the program.

| Keys                          | Action                                                  |
| ----------------------------- | ------------------------------------------------------- |
| h j k l, Arrows               | Move a cell or a line                                   |
| w / b                         | Next / previous word                                    |
| 0 / $, Home / End             | Start / end of the line                                 |
| g / G                         | Oldest line in history / the last line                  |
| Ctrl+U / Ctrl+D               | Half a page up / down                                   |
| PageUp / PageDown             | A page up / down                                        |
| / or ?                        | Open the find bar; its current match moves the cursor   |
| v / V / Ctrl+V                | Select characters / lines / a block from the cursor     |
| y or Enter                    | Copy the selection and leave                            |
| Esc or q                      | Leave without copying                                   |

`jump_last_prompt` returns to the pane you last sent an agent prompt.
Its default is Ctrl+Alt+U in conventional and aide, Cmd+Option+U in mac.
Rebind it under `[keys]` or in Settings. It also appears as "Jump to last
prompt" in the command palette. See [prompt tracking](usage.md#watching-agents).

`toggle_monitor` shows [the monitor](usage.md#the-monitor) of the shown
tab's machine in place of the panes, or hides it. Esc hides it too, and the
panes come back as they were. Its default is Ctrl+Alt+M in conventional and
aide, Cmd+Option+M in mac: M as in the board's Ctrl+Shift+M, with the
modifier `jump_last_prompt` uses beside `jump_attention`. It appears as
"Show monitor" in the command palette.

`toggle_skillshare` opens [skillshare](usage.md#skillshare) over the
window, or closes it. Esc closes it too. Its default is Ctrl+Alt+S in
conventional and aide, Cmd+Option+S in mac. It shows in Settings and in the
command palette, as "Show skillshare", only while the `skillshare` CLI is
on PATH.

`open_monitor` opens the monitor as a Monitor tab of the shown tab's
machine, which stays in the sidebar, or shows the one the session has. It
has no default key and appears as "Open Monitor tab" in the command palette.

`toggle_board` shows the board in place of the panes, or hides it. Its
default is Ctrl+Shift+M in conventional and aide, Cmd+Shift+M in mac. On
the board (see [the board](usage.md#the-board)):

| Keys                       | Action                                                        |
| -------------------------- | ------------------------------------------------------------- |
| Up / Down                  | The card above / below in its column                          |
| Left / Right               | The nearest card in the next column to the left / right       |
| Enter                      | Show the card's tab                                           |
| Space                      | Peek at the card's tab                                        |
| allow_prompt / deny_prompt | Allow / Deny the focused card's approval, when it shows Allow |
| Esc                        | Close the scope menu, then go back to All tabs, then to the panes |

Allow and Deny act on the card with the focus ring, never on a pane behind
the board.

`toggle_fleet` shows the fleet view in place of the panes and the agent
panel, or closes it. Its default is Ctrl+Alt+F in conventional, Ctrl+Alt+F
and Alt+F in aide, and Cmd+Option+F in mac. The window takes `toggle_fleet`
only when the session has a fleet (workers or a fleet plan) or the fleet
view is open on the shown tab; otherwise the key goes to the focused pane
unchanged, so Alt+F keeps moving forward a word in the shell. Crew's expand
button opens it too, and so does a bare F while Crew has the keys (click Crew
first). Both need a worker tab in Crew: a Crew of subagents alone has no
expand button. Find keeps Ctrl+Shift+F. In the fleet view:

| Keys             | Action                                                                                                                      |
| ---------------- | --------------------------------------------------------------------------------------------------------------------------- |
| J / K, Down / Up | The next / previous worker: in the list's order in Triage, queued tasks included; on the map in Timeline                    |
| V                | Switch between Triage and Timeline, keeping the selected worker                                                             |
| N                | Jump to the next worker that needs you                                                                                      |
| Enter            | Show the selected worker's tab, keeping the fleet view open in its tab                                                      |
| Space            | Peek at the selected worker's tab over the view; Space again closes the peek                                                |
| Y / D            | Allow / Deny the selected worker's approval: from its row in Triage, while the inspector shows it in Timeline               |
| B / S            | Build it / Send back on the selected designer's sign-off                                                                    |
| /                | Filter by ticket, title, branch or role; Enter keeps the filter, Esc clears it                                              |
| M                | Messages from Off to Live, or from any other mode to Off                                                                    |
| F                | Close the fleet view                                                                                                        |
| Esc              | Close the peek first, then an open Fleet menu, then cancel a pending Respawn as, then clear the filter, then close the view |

M never picks Today; choose it in the Messages menu. From Today, M turns
messages off and a second M turns on Live.

The fleet view stays open in the tab it was opened in: switching to another
tab shows that tab's panes and routes keys there, and switching back returns
to the fleet view as it was left. Pressing `toggle_fleet` in another tab moves
the fleet view to that tab, and closing its tab drops it. Board, Monitor,
Find, the reader and Settings take over while open and return to the fleet
view when they close.

Allow and Deny, and their palette entries, answer the worker in the
inspector while its answer buttons show, or the peeked pane while a peek is
open. Other commands that act on the active pane (split, clear, close,
popups) close the fleet view first when it is shown, so you see the pane they
act on. The panes behind the fleet view stay unseen until you go back to
them. Closing the fleet view gives the keys back to what had them before.

Peek shows another tab's focused pane in a card over the tab you are on.
Alt+click a sidebar row, an agent under a row or a board card, press Space
on the board's focused card, or choose Peek at tab in the command palette
(`peek_tab`, unbound in every preset) and pick a tab. While the card is
open, typed keys go to the peeked pane; bound window keys keep their
meaning. Esc or a click outside the card closes it, and `keep_peek`
(Ctrl+Shift+Enter in conventional and aide, Cmd+Enter in mac) goes to its
tab. The window takes `keep_peek` only while a peek is open, so the key
reaches the pane otherwise. See [Peek](usage.md#peek).

Every action, with its config name, is listed by `pitwall config default`.
The session-era names `next_session`, `prev_session`, `new_session` and
`jump_session_1`-`9` still work as `next_tab`, `prev_tab`, `new_tab` and
`goto_tab_1`-`9`; `pitwall config check` notes each one to rename.

## Moving between vim and panes

Bind the four navigate actions and Ctrl+H, J, K and L move between pitwall's
panes the way [vim-tmux-navigator](https://github.com/christoomey/vim-tmux-navigator)
moves between tmux panes:

```toml
[keys]
navigate_left = "Ctrl+H"
navigate_down = "Ctrl+J"
navigate_up = "Ctrl+K"
navigate_right = "Ctrl+L"
```

Every preset binds them to arrows instead (Ctrl+Alt+Arrows in conventional,
Cmd+Option+Arrows in mac, Alt+Left, Alt+Right and Alt+Shift+Up and Down in
aide), because shells use Ctrl+H to L: Ctrl+L clears the screen and Ctrl+H
deletes a character. Bound, a key still goes to
the pane (except aide's Alt+Shift+Up and Down, whose Alt+Up and Down are the
window's tab keys) when the pane has no neighbour that way (focus never wraps around),
fills the tab, or runs vim, Neovim, vi, view, vimdiff or fzf. So Ctrl+L
still clears a shell in a lone pane or at the right edge.

Inside vim the keys move between vim's windows. To carry on into the next
pitwall pane at the edge of vim's windows, put this in Neovim's `init.lua`:

```lua
if vim.env.PITWALL_PANE then
  for key, dir in pairs({ h = "left", j = "down", k = "up", l = "right" }) do
    vim.keymap.set("n", "<C-" .. key .. ">", function()
      local win = vim.api.nvim_get_current_win()
      vim.cmd.wincmd(key)
      if vim.api.nvim_get_current_win() == win then
        vim.fn.jobstart({ "pitwall", "focus", dir })
      end
    end)
  end
end
```

Or in Vim's `.vimrc`:

```vim
if !empty($PITWALL_PANE)
  function! s:PitwallNavigate(key, dir) abort
    let l:win = winnr()
    execute 'wincmd ' . a:key
    if winnr() == l:win
      call system('pitwall focus ' . a:dir)
    endif
  endfunction
  nnoremap <silent> <C-h> :call <SID>PitwallNavigate('h', 'left')<CR>
  nnoremap <silent> <C-j> :call <SID>PitwallNavigate('j', 'down')<CR>
  nnoremap <silent> <C-k> :call <SID>PitwallNavigate('k', 'up')<CR>
  nnoremap <silent> <C-l> :call <SID>PitwallNavigate('l', 'right')<CR>
endif
```

`pitwall focus left|right|up|down` focuses the pane next to the one it runs
in, in the windows that show that pane focused. The background service
checks what each pane runs once a second, so a key pressed in the first
second after vim starts can move focus instead of reaching vim. While the
background service runs a pitwall from before `pitwall focus`, the command
fails and focus stays in vim until the service restarts.

### Command scrollback browser

`scrollback_browser` opens a snapshot of the focused pane's OSC 133 command
blocks. Up/Down or k/j moves between blocks. Home/End goes to the oldest or
newest block. PageUp/PageDown scrolls the output. c copies the command, y
copies the output, and Shift+Y copies both.
Escape or q closes. See [shell integration](usage.md#shell-integration) for
shell setup and [the browser](usage.md#command-scrollback-browser) for limits.

### The desktop chat

In [the desktop chat](chat.md)'s composer:

| Keys                    | Action                                                         |
| ----------------------- | -------------------------------------------------------------- |
| Enter                   | Send; while the agent works, queue it above the box until the turn ends, or steer with `[chat] follow_up = "steer"` |
| Ctrl+Enter              | Steer: send the message into the running turn now, with every queued message ahead of it, as one message; on an empty box, the queue alone; idle, send with the queue first. With follow_up steer it queues instead (Cmd+Enter on macOS) |
| Shift+Enter             | New line                                                       |
| Up / Down               | In an empty box, the chat's earlier prompts, newest first, with their images; Down past the newest gives the box back |
| Ctrl+S                  | Stash the draft and its images; on an empty box, bring back the stashed draft, or open the stash menu when there are several |
| Alt+Up                  | At the start of the box, edit the newest queued message (Alt+Shift+Up in the aide preset) |
| Ctrl+Shift+Enter        | Send the oldest queued message into the running turn now, leaving the draft (Cmd+Shift+Enter on macOS) |
| Shift+Tab               | Next permission mode: Default, Accept edits, Plan, and Bypass permissions in a chat that runs in bypass |
| Esc                     | Close a menu, end a recall or a queue edit, then stop the turn |
| 1, 2, 3                 | Answer an approval card; a question's options take their numbers and Enter |
| /                       | Slash commands, as the first character                         |
| Ctrl+Backspace          | Delete the word, or the image chip, before the cursor          |
| Ctrl+V                  | Paste text or an image (Cmd+V on macOS); 32 KiB or more goes as a text file |
| Ctrl+Shift+V            | Paste text inline, however long (Cmd+Shift+V on macOS)         |
| Alt+T                   | Flip to Claude Code's TUI and back (Cmd+Option+T in mac)       |
| Ctrl+= / Ctrl+-         | Chat text a point bigger (Ctrl++ too) / smaller, saved as `[font] chat_size` (Cmd in mac) |
| Ctrl+0                  | Chat text back to the interface size (Cmd+0 in mac)            |
| Ctrl+F                  | Find in the whole chat, or with the pointer on the Changes panel in its diff (Cmd+F in mac); Enter and Shift+Enter move, Esc closes |

`[chat] follow_up = "steer"` swaps the two: Enter steers, the queue
going along, and Ctrl+Enter queues. `[chat] send_key = "ctrl+enter"`
swaps the send key: Ctrl+Enter sends, Enter and Shift+Enter add a line,
and Ctrl+Shift+Enter does the other follow-up (on an empty box it steers
the queue when it is the steer key, else sends the oldest queued message).
A steer takes along every queued message but a slash or `!` command,
which keeps its place, and a slash or `!` command typed in the box never
steers on the send key. Claude Code takes a steer once its running tool
returns, Codex at once, Antigravity CLI through its Alt+M, in a pane chat
or a New task chat alike. An agent that takes nothing mid-turn, as a New
task Antigravity chat over ACP, queues on both keys and says so; nothing
stops its turn. The box's placeholder names the keys.

Prompt history. Up recalls only from an empty box. While the box shows a
recalled prompt unedited, Up steps further back from the caret's first
line and Down forward from its last, wrapped lines counting; an edit makes
it an ordinary draft, and Esc gives the box back. The history is the
prompts the chat's transcript holds, Claude Code's, Codex's and
Antigravity's alike, in a New task chat or a pane's. Messages another
pane, an agent or a script sent through pitwall are left out, and a prompt
sent twice in a row is one step. A long prompt the transcript cut is read
whole and fills the box once it comes, unless you edited it first.

Stash. Ctrl+S saves the draft, its images and chips (quotes, terminal
excerpts, pasted texts) included, and empties the box.
Each chat keeps its 20 newest stashes across restarts, in
`~/.local/state/pitwall/stash/`. Stashed drafts appear at the bottom of the
model · effort menu (and `Ctrl+S` on an empty box opens the stash menu when
several are saved): newest first, a preview line, the image count, how long
ago. Up and Down move, Enter or a click restores, Delete
or Ctrl+Backspace or the x removes, Esc closes. A restore goes after any
draft in the box and leaves the stash. On macOS it is Ctrl+S too, since
the mac preset's Cmd+S opens the session switcher. In a pane chat the
composer has the keys, so Ctrl+S never reaches the terminal as XOFF; on
the TUI it is the terminal's.

Queued messages. Alt+Up at the box's start loads the newest queued
message, its row lit until you save with the send key or cancel with Esc,
and the draft you had comes back after. Saved with the images it had, it
keeps its place; with an image removed or added it goes to the end of the
queue. Should it go meanwhile, sent or removed, a changed edit stays in an
empty box and is dropped over a draft. The aide preset's Alt+Up goes to
the previous tab, so there Alt+Shift+Up edits; any preset that binds
Alt+Up gets the same. Ctrl+Shift+Enter needs a running turn and an agent
that takes a message mid-turn; keep_peek's Ctrl+Shift+Enter is the
window's only while a peek shows.

### Markdown reader

The [markdown reader](usage.md#markdown-reader) opens from a Ctrl+click on a
markdown file in a pane. j/k or Down/Up scroll a little, Space and
PageDown/PageUp a screen, Shift+Space and PageUp back. g or Home goes to the
top, Shift+G or End to the bottom. Backspace returns to the file a link came
from, Shift+Backspace goes forward again. Drag over text to select it, and
Ctrl+C (Cmd+C in mac) copies the selection. Ctrl+F (Cmd+F in mac) or /
opens the find bar; Enter goes to the next match, Shift+Enter to the one
before. Escape closes the lightbox, the outline or the find bar, whichever is
open, and then the reader.

The [file viewer](usage.md#file-viewer), which a click on a file in a chat or
a Ctrl+click on a path in a pane opens, has the same keys. Left and Right
scroll a line wider than the window, and Ctrl+A (Cmd+A in mac) selects the
whole file. Tab reaches the header's buttons: find, copy the path, open the
file in its app, and for markdown switch between the drawn file and its
source.
