// Package config reads pitwall's config.toml: keybindings, theme and fonts.
// The structs below are the single source of truth; the JSON Schema, the
// commented default file and the settings dialog's labels all come from
// them and their doc tags.
package config

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/quanticstudios/pitwall/internal/vt"
)

// Config is config.toml.
type Config struct {
	Automations []AutomationConfig `toml:"automations" doc:"Start workers on a schedule, webhook or daemon event. See docs/config.md."`

	Keys       Keys        `toml:"keys" doc:"Keybindings: a preset, then single actions overriding it. A value is a chord (\"Ctrl+Shift+T\"), an array of chords, or [] to unbind."`
	Theme      Theme       `toml:"theme" doc:"Colors."`
	Appear     Appearance  `toml:"appearance" doc:"How the window moves."`
	Font       Font        `toml:"font" doc:"Fonts: any installed family (see fc-list : family)."`
	Layout     Layout      `toml:"layout" doc:"Spacing around panes, in dp."`
	Term       Term        `toml:"terminal" doc:"How panes behave. Terminal colors are under [theme.terminal]."`
	Updates    Updates     `toml:"updates" doc:"Release and screen-detection updates."`
	Stats      Stats       `toml:"stats" doc:"Timing and agent error statistics in Settings."`
	Usage      Usage       `toml:"usage" doc:"Each agent's token use, in the side panel and a tab's hover card."`
	Agents     AgentLimits `toml:"agents" doc:"Agents started from the task queue, and agents a usage limit stopped."`
	Models     Models      `toml:"models" doc:"Model families skipped by auto casting and per-model axis score overrides."`
	Fleet      Fleet       `toml:"fleet" doc:"Fleet mode: lanes that start a preset by a task's size, a contract before every worker's brief, a timebox per lane, and what happens when a worker's CI keeps failing. See docs/usage.md."`
	Council    Council     `toml:"council" doc:"Council: the presets that answer one question from an agent tab, rebut each other once, and the chair's verdict for that tab's agent. See docs/usage.md."`
	Parliament Parliament  `toml:"parliament" doc:"Parliament: the council's second mode, where the seats take roles, one argues against, disputes are checked and a Speaker rules. See docs/usage.md."`
	Worktrees  Worktrees   `toml:"worktrees" doc:"Worktree tabs: the ports each one gets, and files to bring over from the main checkout when one is made. A repo can set the same keys in .pitwall/worktree.toml, which win over these."`
	Notify     Notify      `toml:"notifications" doc:"Desktop notifications: which states send one, a sound, agents to leave out and quiet hours."`
	Sidebar    Sidebar     `toml:"sidebar" doc:"The sidebar's tree or inbox, and when the inbox settles a tab."`
	Chat       Chat        `toml:"chat" doc:"Chats: whether starting Claude Code opens a desktop chat or its TUI, and how wide a chat tab's transcript column grows."`
	Git        Git         `toml:"git" doc:"Branches and pull requests: how Merge PR merges, whether a merged worktree tab archives itself, and the conflict radar."`
	Remote     Remote      `toml:"remote" doc:"Answer agents from your phone: a page served by pitwall's background service that a paired phone opens. Off until enabled; see docs/phone.md."`
	Web        Web         `toml:"web" doc:"Local web clients such as aide: a WebSocket on 127.0.0.1 that pitwall's background service serves. Off until enabled; see docs/web-protocol.md."`
	Browser    Browser     `toml:"browser" doc:"Browser profiles for local dev server captures."`
	DevProxy   DevProxy    `toml:"dev_proxy" doc:"Named URLs for local worktree dev servers."`
	Popups     []Popup     `toml:"popups" doc:"Commands that open in a popup over the tab, each a [[popups]] table with name, key and command, such as lazygit on a key. See docs/usage.md, Popups."`
	Hosts      []Host      `toml:"hosts" doc:"Machines that pitwall --host <name> opens a window on over ssh, each a [[hosts]] table with name, ssh and window. A name not listed here goes to ssh as it is, except from a pitwall pane. The name local means this machine and is not allowed."`
	// HostColors is each host's color in a shared session, by [[hosts]] name.
	HostColors map[string]string `toml:"host_colors" doc:"Each host's color in a shared session, a tab color such as \"teal\", keyed by its [[hosts]] name. A host with none takes one in turn. See docs/remote.md."`
	// HostClipboard is whether each host's programs may set the clipboard.
	HostClipboard map[string]string `toml:"host_clipboard" doc:"Whether programs on another machine may set this machine's clipboard with OSC 52, keyed by host name: \"allow\" or \"deny\". A host with neither asks the first time it writes. See docs/remote.md."`
	// HostPages is whether each host's commands may open pages here.
	HostPages map[string]string `toml:"host_pages" doc:"Whether commands on another machine may open pages in this machine's browser, keyed by host name: \"allow\" or \"deny\". A host with neither asks the first time. See docs/remote.md."`

	Profiles map[string]Profile `toml:"profiles" doc:"Named Claude Code and Codex accounts. See docs/config.md."`
}

// Browser holds the capture settings in [browser].
type Browser struct {
	PersistentProfile *bool `toml:"persistent_profile" doc:"Reuse a browser profile for each local tab folder. Set false for a fresh profile on each capture."`
}

// Host is one [[hosts]] entry.
type Host struct {
	Name   string `toml:"name" doc:"What pitwall --host takes, and what the window title and sidebar show"`
	SSH    string `toml:"ssh" doc:"The ssh destination as you would type it after ssh: user@box, or a Host from ~/.ssh/config, which sets the port, key and jump host. Empty means name"`
	Window bool   `toml:"window" doc:"true shows this host's sessions in every pitwall window, under its own heading below this machine's, connecting in the background. pitwall --host still opens a window on the host alone. See docs/remote.md."`
}

// Keys is [keys]. Every Binding field is an action; its group tag heads
// it in the command palette.
type Keys struct {
	Preset           string  `toml:"preset" enum:"conventional,aide,mac" doc:"conventional follows Linux terminals (Ghostty, kitty, GNOME Terminal); aide is aide's Alt-key layout; mac puts the app's keys on Cmd (Super), as macOS apps do. The default is mac on macOS and conventional elsewhere."`
	SwitcherModifier *string `toml:"switcher_modifier" enum:"Alt,Super,Ctrl," doc:"Holding this modifier shows the tab switcher; \"\" for none. aide uses Alt, conventional none."`

	NextTab          Binding `toml:"next_tab" group:"Tabs" doc:"Next tab in sidebar order. With a switcher_modifier it stays in the tab's group until the switcher shows"`
	PrevTab          Binding `toml:"prev_tab" group:"Tabs" doc:"Previous tab in sidebar order. With a switcher_modifier it stays in the tab's group until the switcher shows"`
	AgentSwitcher    Binding `toml:"agent_switcher" group:"Tabs" doc:"Agent switcher: hold the modifier and tap the key to list every agent tab of every session and host, most recently used first; Tab moves down, Shift+Tab up, and letting go of the modifier shows the highlighted one. A quick tap goes back to the agent you were in before. With Shift it opens on the last, least recently used agent. Esc cancels"`
	NextGroup        Binding `toml:"next_group" group:"Tabs" doc:"First tab of the next group"`
	PrevGroup        Binding `toml:"prev_group" group:"Tabs" doc:"First tab of the previous group"`
	GotoTab1         Binding `toml:"goto_tab_1" group:"Tabs" doc:"Go to tab 1"`
	GotoTab2         Binding `toml:"goto_tab_2" group:"Tabs" doc:"Go to tab 2"`
	GotoTab3         Binding `toml:"goto_tab_3" group:"Tabs" doc:"Go to tab 3"`
	GotoTab4         Binding `toml:"goto_tab_4" group:"Tabs" doc:"Go to tab 4"`
	GotoTab5         Binding `toml:"goto_tab_5" group:"Tabs" doc:"Go to tab 5"`
	GotoTab6         Binding `toml:"goto_tab_6" group:"Tabs" doc:"Go to tab 6"`
	GotoTab7         Binding `toml:"goto_tab_7" group:"Tabs" doc:"Go to tab 7"`
	GotoTab8         Binding `toml:"goto_tab_8" group:"Tabs" doc:"Go to tab 8"`
	GotoTab9         Binding `toml:"goto_tab_9" group:"Tabs" doc:"Go to tab 9"`
	JumpLastPrompt   Binding `toml:"jump_last_prompt" group:"Agents" doc:"Jump to last prompt: focus the pane you last sent an agent prompt"`
	JumpAttention    Binding `toml:"jump_attention" group:"Agents" doc:"Go to the tab that needs you, newest first"`
	ToggleBoard      Binding `toml:"toggle_board" group:"Agents" doc:"Board: every agent tab as a card in columns by what it needs from you, to answer and open. Esc goes back to the panes"`
	ToggleFleet      Binding `toml:"toggle_fleet" group:"Agents" doc:"Fleet: every worker of the session's orchestrators as a transit map from Claimed to merged, with the selected worker's question, messages and driver beside it. F opens it too while Crew has the keys. Esc goes back. The window takes this key only when the session has a fleet or the fleet view is open"`
	Skillshare       Binding `toml:"toggle_skillshare" group:"Agents" doc:"Show skillshare: what your skillshare source needs, to sync, update, install and preview skills, agents and MCP servers. Shown only while the skillshare CLI is on PATH. Esc closes it"`
	AllowPrompt      Binding `toml:"allow_prompt" group:"Agents" doc:"Allow the permission prompt of the focused pane, else of the shown tab, as its Allow button does"`
	DenyPrompt       Binding `toml:"deny_prompt" group:"Agents" doc:"Deny the permission prompt of the focused pane, else of the shown tab, as its Deny button does"`
	NewTask          Binding `toml:"new_task" group:"Agents" doc:"New task: start an agent on a prompt in a tab of its own, now or from the queue once a running agent finishes"`
	NewTab           Binding `toml:"new_tab" group:"Tabs" doc:"New tab below this one, in its folder"`
	AddFolder        Binding `toml:"add_folder" group:"Tabs" doc:"Add folder: add a folder as a group in the sidebar"`
	CloseTab         Binding `toml:"close_tab" group:"Tabs" doc:"Close the tab and all its panes"`
	PeekTab          Binding `toml:"peek_tab" group:"Tabs" doc:"Peek at tab: pick a tab and show its focused pane over this one, to read, scroll and type into without leaving your place. Esc closes the peek. Alt+click on a sidebar row and Space on a board card peek too"`
	KeepPeek         Binding `toml:"keep_peek" group:"Tabs" doc:"Go to the peeked tab: close the peek and show its tab. The window takes this key only while a peek is open"`
	ToggleMonitor    Binding `toml:"toggle_monitor" group:"Window" doc:"Show monitor: the shown tab's machine, its CPU, memory, drives, network and processes by agent, as sector draws them, in place of the panes. Pressed again or Esc goes back to the panes"`
	OpenMonitor      Binding `toml:"open_monitor" group:"Tabs" doc:"Open Monitor tab: the monitor of the shown tab's machine in a tab of its own, which stays in the sidebar"`
	NextPane         Binding `toml:"next_pane" group:"Panes" doc:"Next pane"`
	PrevPane         Binding `toml:"prev_pane" group:"Panes" doc:"Previous pane"`
	NavigateLeft     Binding `toml:"navigate_left" group:"Panes" doc:"Navigate left: focus the pane to the left. The key goes to the pane instead when it runs vim or fzf, or has no pane that way, so Ctrl+H, J, K and L can move between vim's windows and pitwall's panes as in vim-tmux-navigator. See docs/keys.md"`
	NavigateDown     Binding `toml:"navigate_down" group:"Panes" doc:"Navigate down: focus the pane below, as navigate_left does"`
	NavigateUp       Binding `toml:"navigate_up" group:"Panes" doc:"Navigate up: focus the pane above, as navigate_left does"`
	NavigateRight    Binding `toml:"navigate_right" group:"Panes" doc:"Navigate right: focus the pane to the right, as navigate_left does"`
	SplitRight       Binding `toml:"split_right" group:"Panes" doc:"Split the pane to the right"`
	SplitDown        Binding `toml:"split_down" group:"Panes" doc:"Split the pane below"`
	EditScrollback   Binding `toml:"edit_scrollback" group:"Panes" doc:"Open scrollback in editor"`
	ClearPane        Binding `toml:"clear_pane" group:"Panes" doc:"Clear pane: clear the focused pane's screen and scrollback, keeping the prompt line"`
	ClosePane        Binding `toml:"close_pane" group:"Panes" doc:"Close the pane (the tab with its last pane)"`
	Switcher         Binding `toml:"switcher" group:"Tabs" doc:"Show or hide the tab switcher"`
	PinSwitcher      Binding `toml:"pin_switcher" group:"Tabs" doc:"Keep the switcher open after the hold modifier is released"`
	SessionSwitcher  Binding `toml:"session_switcher" group:"Sessions" doc:"Show the session switcher: every session, live, to switch to, make, rename or kill one"`
	SessionNew       Binding `toml:"session_new" group:"Sessions" doc:"New session, named in the session switcher"`
	SessionNext      Binding `toml:"session_next" group:"Sessions" doc:"Next session in the switcher's order"`
	SessionPrev      Binding `toml:"session_prev" group:"Sessions" doc:"Previous session in the switcher's order"`
	SessionRename    Binding `toml:"session_rename" group:"Sessions" doc:"Rename this session in the session switcher"`
	Copy             Binding `toml:"copy" group:"Terminal" doc:"Copy the selection"`
	CopyMode         Binding `toml:"copy_mode" group:"Terminal" doc:"Copy mode: move a cursor through the scrollback with vi keys, select with v, V or Ctrl+V and copy with y. See docs/keys.md"`
	Paste            Binding `toml:"paste" group:"Terminal" doc:"Paste"`
	ScrollPageUp     Binding `toml:"scroll_page_up" group:"Terminal" doc:"Scroll back a page"`
	ScrollPageDown   Binding `toml:"scroll_page_down" group:"Terminal" doc:"Scroll forward a page"`
	ScrollToTop      Binding `toml:"scroll_to_top" group:"Terminal" doc:"Scroll back to the oldest line of the scrollback"`
	ScrollToBottom   Binding `toml:"scroll_to_bottom" group:"Terminal" doc:"Scroll forward to the live screen"`
	Find             Binding `toml:"find" group:"Terminal" doc:"Find in the focused pane's scrollback. Enter or F3 goes to the next match up, Shift with either back down, Esc closes"`
	TabSearch        Binding `toml:"tab_search" group:"Tabs" doc:"Search tabs: find a tab of any session by its name, branch, group, folder, agent, pull request or first prompt, and reopen a closed one"`
	Hints            Binding `toml:"hints" group:"Terminal" doc:"Hints: label every URL, path, git hash, #number and IP address in the focused pane. Type a label to copy its text, with Shift to open it. Esc cancels. See docs/usage.md"`
	HintsAll         Binding `toml:"hints_all" group:"Terminal" doc:"Hints in all panes: label the matches in every pane the tab shows, as hints does in the focused one"`
	SearchAll        Binding `toml:"search_all" group:"Terminal" doc:"Search all sessions. Search every pane's scrollback and agent transcript, including detached tabs"`
	InsertPath       Binding `toml:"insert_path" group:"Terminal" doc:"Insert a path. Pick files under the focused pane's folder and type their paths at its cursor. Tab marks several"`
	PrevPrompt       Binding `toml:"prev_prompt" group:"Terminal" doc:"Scroll back to the previous shell prompt. Needs a shell that marks its prompts (OSC 133); see docs/usage.md"`
	BrowseCommands   Binding `toml:"scrollback_browser" group:"Terminal" doc:"Browse command blocks in the focused pane. Needs OSC 133 shell integration"`
	NextPrompt       Binding `toml:"next_prompt" group:"Terminal" doc:"Scroll forward to the next shell prompt (OSC 133)"`
	AddToChat        Binding `toml:"add_to_chat" group:"Terminal" doc:"Add the selection to the chat: a terminal excerpt chip in the composer of the tab's agent chat, or of the chat last shown, sent as a fenced block under its command when shell integration (OSC 133) knows it. The pane's right-click menu has it too"`
	ToggleSidebar    Binding `toml:"toggle_sidebar" group:"Window" doc:"Show or hide the sidebar. aide's Ctrl+B then never reaches the shell (readline's backward-char, the tmux prefix); set toggle_sidebar = \"Ctrl+Shift+B\" or [] to give it back"`
	FocusSidebar     Binding `toml:"focus_sidebar" group:"Window" doc:"Focus sidebar: move through its groups, tabs and agents with the arrow keys or j and k, Enter to open one, Esc to go back to the pane. See docs/keys.md"`
	SidebarTabWindow Binding `toml:"sidebar_tab_window" group:"Window" doc:"Sidebar for this tab, same as window. Follow the tab's parent, folder or window left sidebar setting"`
	SidebarTabOpen   Binding `toml:"sidebar_tab_open" group:"Window" doc:"Sidebar for this tab, open. Keep the left sidebar open whenever this tab is active"`
	SidebarTabClosed Binding `toml:"sidebar_tab_closed" group:"Window" doc:"Sidebar for this tab, closed. Keep the left sidebar closed whenever this tab is active"`
	ShowMachineLoad  Binding `toml:"show_machine_load" group:"Window" doc:"Show machine load: show CPU, memory and disk for each machine at the foot of the sidebar"`
	HideMachineLoad  Binding `toml:"hide_machine_load" group:"Window" doc:"Hide machine load: hide the sidebar footer's machine load strip and overload warnings"`
	TogglePanel      Binding `toml:"toggle_panel" group:"Agents" doc:"Show or hide the current tab's agent panel. It follows the agent in the focused pane"`
	ChatBigger       Binding `toml:"chat_text_bigger" group:"Agents" doc:"Make the desktop chat's text bigger by a point, and keep it in [font] chat_size. The window takes this key only on a chat tab or a pane showing its chat. From the command palette in a terminal pane it makes the terminal text bigger instead, kept in [font] mono_size"`
	ChatSmaller      Binding `toml:"chat_text_smaller" group:"Agents" doc:"Make the desktop chat's or terminal's text smaller by a point, as chat_text_bigger does"`
	ChatReset        Binding `toml:"chat_text_reset" group:"Agents" doc:"Reset the desktop chat's text size to follow ui_size, or the terminal's to the default"`
	ChatTerminal     Binding `toml:"chat_terminal" group:"Agents" doc:"Flip a Claude chat's tab between the chat and Claude Code's own TUI on the same conversation, for /config, /login and other screens the chat cannot draw; on a pane running Claude Code, flip it between the chat and its TUI. The window takes this key only on a chat tab or such a pane"`
	RestartRecap     Binding `toml:"restart_recap" group:"Agents" doc:"Restart from recap: when the tab's Claude Code sits idle, /clear its session and start the new one from a recap pitwall writes from the transcript, with no model call, so the next message does not re-read an expired prompt cache. The old session stays resumable"`
	MoveToWorktree   Binding `toml:"move_to_worktree" group:"Agents" doc:"Move to worktree: when the tab's agent sits idle in a repository's main checkout, make a worktree from HEAD, move the uncommitted changes into it and fork the agent there, after a confirmation that lists the files and the other tabs working in the checkout. The checkout is left clean, and a git stash entry holds the changes too"`
	FreshThread      Binding `toml:"fresh_thread" group:"Agents" doc:"Continue in fresh thread: a new chat in the tab's folder on the same agent, its first message a recap of this one that pitwall writes from the transcript with no model call, so a long context starts over small. The tab stays"`
	HandOff          Binding `toml:"hand_off" group:"Agents" doc:"Hand off: pick another agent (Claude, Codex or Antigravity) to carry on the tab's work in a new chat in the same folder, its first message a recap of this one with the branch, HEAD and the uncommitted files. The tab stays"`
	ViewDiff         Binding `toml:"view_diff" group:"Review" doc:"View diff: the review view of the tab's changes since its default branch, committed or not, where you comment on lines and send the comments to the tab's agent"`
	DiffPager        Binding `toml:"diff_pager" group:"Review" doc:"Open diff in pager: the same changes in your git pager in a new pane"`
	StageTerminal    Binding `toml:"stage_terminal" group:"Review" doc:"Stage hunks in terminal: git add -p, then git reset -p to take hunks back, in a new pane in the tab's worktree, on the host for pitwall --host"`
	CreatePR         Binding `toml:"create_pr" group:"Review" doc:"Create pull request: gh pr create --fill in a new tab in the tab's folder, after git push -u origin HEAD when the branch has no upstream"`
	OpenPR           Binding `toml:"open_pr" group:"Review" doc:"Open PR: the tab's pull request in your browser"`
	MergePR          Binding `toml:"merge_pr" group:"Review" doc:"Merge PR: gh pr merge in a new tab, by [git] merge_method, after you confirm, and again when checks failed"`
	MergeWhenGreen   Binding `toml:"merge_when_green" group:"Review" doc:"Merge when green: turn on or off merging the tab's pull request once every check on its last commit passed, by [git] merge_method"`
	RerunChecks      Binding `toml:"rerun_checks" group:"Review" doc:"Re-run failed checks: gh run rerun --failed on the branch's latest failed run, in a new tab"`
	SendFailures     Binding `toml:"send_failures" group:"Review" doc:"Send failures to agent: the failed checks of the tab's pull request, with the end of each GitHub Actions job's log, as a prompt to its agent"`
	SendReview       Binding `toml:"send_review" group:"Review" doc:"Send review comments to agent: the unresolved review threads and change requests of the tab's pull request, as a prompt to its agent"`
	SecondOpinion    Binding `toml:"second_opinion" group:"Review" doc:"Second opinion: the other agent, Codex for Claude Code and Claude Code for the rest, reviews the tab's changes read only in a split, and its reply goes to the tab's agent"`
	Council          Binding `toml:"council" group:"Review" doc:"Ask the council: the [council] seats answer a question from the tab's agent read only, rebut each other once, and the chair's verdict goes to that agent"`
	PiP              Binding `toml:"picture_in_picture" group:"Panes" doc:"Picture in picture: show the focused pane small in a corner over the other tabs, or hide it when it shows already. Drag it to another corner, click it to go to its tab"`
	CleanWorktrees   Binding `toml:"cleanup_worktrees" group:"Review" doc:"Clean up worktrees: forget deleted ones and list those under .worktrees that no tab uses, to open or delete"`
	OpenSettings     Binding `toml:"open_settings" group:"Window" doc:"Show or hide the settings page"`
	CommandPalette   Binding `toml:"command_palette" group:"Window" doc:"Show the command palette: every action with its keys, to find and run one"`
	TabPrefix        Binding `toml:"tab_prefix" group:"Tabs" doc:"Tab mode: the next key runs a [keys.tab] action. Pressed twice it sends its control character to the pane"`
	PanePrefix       Binding `toml:"pane_prefix" group:"Panes" doc:"Pane mode: [keys.pane] keys act on panes until Esc or Enter. Pressed twice it sends its control character to the pane"`

	Tab TabKeys `toml:"tab" doc:"Keys in tab mode, after the tab prefix."`

	Pane PaneKeys `toml:"pane" doc:"Keys in pane mode, after the pane prefix. The mode stays on after each one."`
}

// TabKeys is [keys.tab].
type TabKeys struct {
	New        Binding `toml:"new" doc:"New tab outside every group, in this tab's folder"`
	NewInGroup Binding `toml:"new_in_group" doc:"New tab in this tab's group, right after it"`
	Close      Binding `toml:"close" doc:"Close the tab"`
	Rename     Binding `toml:"rename" doc:"Rename the tab"`
	Prev       Binding `toml:"prev" doc:"Previous tab"`
	Next       Binding `toml:"next" doc:"Next tab"`
	Attention  Binding `toml:"attention" doc:"Go to the tab that needs you, newest first"`
	Sessions   Binding `toml:"sessions" doc:"Show the session switcher"`
	Goto1      Binding `toml:"goto_1" doc:"Go to tab 1"`
	Goto2      Binding `toml:"goto_2" doc:"Go to tab 2"`
	Goto3      Binding `toml:"goto_3" doc:"Go to tab 3"`
	Goto4      Binding `toml:"goto_4" doc:"Go to tab 4"`
	Goto5      Binding `toml:"goto_5" doc:"Go to tab 5"`
	Goto6      Binding `toml:"goto_6" doc:"Go to tab 6"`
	Goto7      Binding `toml:"goto_7" doc:"Go to tab 7"`
	Goto8      Binding `toml:"goto_8" doc:"Go to tab 8"`
	Goto9      Binding `toml:"goto_9" doc:"Go to tab 9"`
}

// PaneKeys is [keys.pane].
type PaneKeys struct {
	New        Binding `toml:"new" doc:"New pane, split along the focused pane's longer side"`
	SplitDown  Binding `toml:"split_down" doc:"Split the pane below"`
	SplitRight Binding `toml:"split_right" doc:"Split the pane to the right"`
	Close      Binding `toml:"close" doc:"Close the pane"`
	FocusLeft  Binding `toml:"focus_left" doc:"Focus the pane to the left"`
	FocusDown  Binding `toml:"focus_down" doc:"Focus the pane below"`
	FocusUp    Binding `toml:"focus_up" doc:"Focus the pane above"`
	FocusRight Binding `toml:"focus_right" doc:"Focus the pane to the right"`
	Fullscreen Binding `toml:"fullscreen" doc:"Let the pane fill the tab, or give the others back"`
	Next       Binding `toml:"next" doc:"Next pane"`
}

// Color is "#rrggbb" or "#rrggbbaa".
type Color string

// Theme is [theme], and the whole of a themes/<name>.toml file.
type Theme struct {
	Name     string   `toml:"name" enum:"@themes" doc:"A built-in theme, omarchy for the colors of the theme Omarchy has applied (the default where Omarchy runs), or a custom one from themes/<name>.toml next to this file. In a theme file: the built-in it starts from (default aide-dark)."`
	Colors   Colors   `toml:"colors" doc:"Window colors; each replaces the theme's."`
	Terminal Terminal `toml:"terminal" doc:"Terminal colors. The daemon answers programs' color queries from them; a running daemon picks changes up on its next start."`
}

// Colors are the window's colors.
type Colors struct {
	Bg               Color `toml:"bg" doc:"Window background"`
	Sidebar          Color `toml:"sidebar" doc:"Sidebar background"`
	Surface          Color `toml:"surface" doc:"Pane canvas, dialogs, cards"`
	SurfaceSecondary Color `toml:"surface_secondary" doc:"Selected rows, active tab, fields"`
	SurfaceElevated  Color `toml:"surface_elevated" doc:"Hovered and floating surfaces, badges"`
	Border           Color `toml:"border" doc:"Hairlines"`
	Fg               Color `toml:"fg" doc:"Text"`
	Muted            Color `toml:"muted" doc:"Secondary text"`
	Primary          Color `toml:"primary" doc:"Accent: buttons, focus, the tab-mode chip"`
	OnPrimary        Color `toml:"on_primary" doc:"Text on primary buttons"`
	Red              Color `toml:"red" doc:"Errors"`
	Yellow           Color `toml:"yellow" doc:"Waiting for you"`
	Green            Color `toml:"green" doc:"Done, idle"`
	Blue             Color `toml:"blue" doc:"Working"`
	Purple           Color `toml:"purple" doc:"Plan ready"`
}

// Terminal is the terminal palette.
type Terminal struct {
	Foreground          Color   `toml:"foreground" doc:"Default text"`
	Background          Color   `toml:"background" doc:"Default background"`
	Cursor              Color   `toml:"cursor" doc:"Cursor"`
	SelectionBackground Color   `toml:"selection_background" empty:"ok" doc:"Selected text background; empty blends 16% toward white or black"`
	SelectionForeground Color   `toml:"selection_foreground" empty:"ok" doc:"Selected text foreground; empty keeps each cell's color"`
	ANSI                []Color `toml:"ansi" doc:"The 16 ANSI colors: black, red, green, yellow, blue, magenta, cyan, white, then the bright ones"`
}

// Font is [font].
type Font struct {
	UIFamily     string   `toml:"ui_family" doc:"Sidebar and dialog text. Geist is the copy bundled with pitwall"`
	UISize       float64  `toml:"ui_size" min:"6" max:"48" doc:"UI text size"`
	ChatSize     float64  `toml:"chat_size" min:"0" max:"48" doc:"Desktop chat text size: messages, tool rows and the composer, with the space around them, and code until chat_code_size is set. 0 follows ui_size. Ctrl+= and Ctrl+- step it in a chat, Ctrl+0 resets it"`
	ChatCodeSize float64  `toml:"chat_code_size" min:"0" max:"48" doc:"Desktop chat code size: code blocks, diffs, commands and tool output. 0 follows chat_size"`
	MonoFamily   string   `toml:"mono_family" doc:"Terminal font"`
	MonoSize     float64  `toml:"mono_size" min:"6" max:"48" doc:"Terminal text size"`
	LineHeight   float64  `toml:"line_height" min:"0.8" max:"3" doc:"Terminal line height as a multiple of the font's"`
	MonoFallback []string `toml:"mono_fallback" doc:"Families tried, in order, for characters the terminal font lacks, before any monospace font and color emoji"`
}

// Appearance is [appearance].
type Appearance struct {
	FollowSystem     *bool  `toml:"follow_system" doc:"Switch between theme_light and theme_dark to match the system light or dark appearance"`
	ThemeLight       string `toml:"theme_light" enum:"@themes" doc:"Theme used when follow_system is on and the system is in light mode (default aide-light)"`
	ThemeDark        string `toml:"theme_dark" enum:"@themes" doc:"Theme used when follow_system is on and the system is in dark mode (default aide-dark)"`
	ConfirmClose     *bool  `toml:"confirm_close" doc:"Ask before closing a tab or pane with an agent mid-turn. Pinned tabs always ask to unpin first. On by default"`
	ReduceMotion     *bool  `toml:"reduce_motion" doc:"Show dialogs, menus, hover and focus changes at once instead of easing them in"`
	RemoteControl    *bool  `toml:"remote_control" doc:"Mark a tab in the sidebar, under its agent's icon, while its agent can be driven from another device: Claude Code with /remote-control on"`
	HostSections     string `toml:"host_sections" enum:"divider,sections" doc:"How the sidebar splits a shared session's tabs by machine. divider puts a thin labelled line above each machine's tabs; sections gives each machine a header that collapses. Both show the host's latency or why it is offline. See docs/remote.md"`
	DimInactivePanes string `toml:"dim_inactive_panes" enum:"off,on" doc:"Dim every pane in a split except the focused one with a subtle veil from the theme. Off by default. A single pane is never dimmed"`
}

// Layout is [layout].
type Layout struct {
	PaneGap    *float64 `toml:"pane_gap" min:"0" max:"64" doc:"Space between split panes"`
	PaneMargin *float64 `toml:"pane_margin" min:"0" max:"64" doc:"Space between the panes and the window edges and sidebar"`
}

// Term is [terminal].
type Term struct {
	CopyOnSelect *bool    `toml:"copy_on_select" doc:"Copy text to the clipboard as soon as you select it with the mouse, as zellij and Warp do. The copy key works either way"`
	Links        *bool    `toml:"links" doc:"Underline web and file links in panes, plain URLs and OSC 8 hyperlinks alike, and open them with Ctrl+click"`
	OSC52        string   `toml:"osc52" enum:"write,off" doc:"write lets programs (Neovim, tmux, anything over ssh) set the clipboard with OSC 52, up to 1 MB; off ignores them. Programs can never read the clipboard this way"`
	Bell         string   `toml:"bell" enum:"attention,off" doc:"attention: a bell (BEL) in a pane you are not looking at rings the pane and marks its tab, with a desktop notification, as an agent waiting for you does; off ignores bells"`
	PersistLines *float64 `toml:"persist_scrollback" min:"0" max:"200000" doc:"Recent lines of scrollback and screen saved per pane across restarts, 2000 by default; 0 saves none. Guarded tabs and panes with PITWALL_NO_HISTORY=1 save none"`
	Scrollback   *float64 `toml:"scrollback" min:"1000" max:"200000" doc:"Lines of history each new pane keeps. Every 10,000 lines of agent output take about 2 MB per pane"`
	HintPatterns []string `toml:"hint_patterns" doc:"More patterns for hints mode, as Go regular expressions, such as 'ENG-\\d+'. A pattern with a group labels the first group's text. They win over the built-in patterns"`
	OpenPath     []string `toml:"open_path" doc:"Command and arguments for opening a path in a popup, such as [\"bat\", \"--paging=always\"]. The path is its last argument. Empty uses the desktop opener"`
	Graphics     string   `toml:"graphics" enum:"kitty,off" doc:"kitty shows images programs print with the kitty graphics protocol (kitten icat, chafa, timg); off answers their queries as a terminal without images does, so they print text instead. New panes take the change"`
}

// Updates is [updates].
type Updates struct {
	Check          *bool `toml:"check" doc:"Check GitHub for a newer release at start, every hour, and on regaining focus half an hour after the last check, and offer it with an Update button at the bottom of the sidebar. Release builds on Linux and macOS only"`
	ScreenPatterns *bool `toml:"screen_patterns" doc:"Fetch screen-detection patterns from pitwall's GitHub repository at daemon start and daily. Cached patterns still apply when fetching is off"`
}

// Usage is [usage].
type Usage struct {
	ShowCost        *bool `toml:"show_cost" doc:"Show what the tokens would cost at the API's list prices next to them. Off by default: a subscription does not bill per token. Models pitwall has no price for show tokens only"`
	LimitsInSidebar *bool `toml:"limits_in_sidebar" doc:"Show the fullest plan-limit window of Claude Code and Codex at the bottom of the sidebar, yellow from 80% and red from 95%"`
}

// DefaultPersistScrollback is the number of recent rows saved per pane.
const DefaultPersistScrollback = 2000

// Font defaults.
const (
	DefaultUIFamily   = "Geist"
	DefaultMonoFamily = "JetBrainsMono Nerd Font"
	DefaultUISize     = 13
	DefaultMonoSize   = 13
	DefaultPaneGap    = 4
	DefaultPaneMargin = 4
	DefaultScrollback = 10000
	MaxScrollback     = 200000
)

// Settings is a loaded config with every value filled in.
type Settings struct {
	Automations []Automation
	Profiles    map[string]Profile
	Path        string
	Keys        *Bindings
	ThemeName   string
	Theme       Theme  // every color set
	ThemeFile   string // the custom theme file, "" for a built-in
	// OmarchyTheme is the name of the Omarchy theme the omarchy theme
	// read, such as "Tokyo Night"; "" for any other theme.
	OmarchyTheme string
	// FollowSystem switches between ThemeLight and ThemeDark as the system
	// appearance changes.
	FollowSystem bool
	ThemeLight   string
	ThemeDark    string
	SystemScheme ColorScheme
	Font         Font // every field but MonoFallback set
	PaneGap      float64
	PaneMargin   float64
	// CopyOnSelect copies a mouse selection when it is made.
	CopyOnSelect bool
	// Links underlines links in panes and opens them on Ctrl+click.
	Links bool
	// OSC52 lets programs write the clipboard.
	OSC52 bool
	// Bell lets a bell raise its pane's attention.
	Bell bool
	// HintPatterns is [terminal] hint_patterns, without the ones that do
	// not compile.
	HintPatterns []*regexp.Regexp
	// OpenPath opens a path in a popup; empty uses the desktop opener.
	OpenPath []string
	// Scrollback is the lines of history a new pane keeps.
	Scrollback int
	// PersistScrollback is the most recent lines saved across restarts; 0 disables it.
	PersistScrollback int
	// Graphics shows kitty graphics protocol images in new panes.
	Graphics bool
	// CheckUpdates looks for a newer release on GitHub.
	CheckUpdates bool
	// UpdateScreenPatterns fetches screen-detection patterns at start and daily.
	UpdateScreenPatterns bool
	// Stats is [stats]: tabs left out of Timing and Agent errors.
	Stats Stats
	// ShowCost shows token use in dollars next to the tokens.
	ShowCost bool
	// ReduceMotion turns the window's transitions off.
	ReduceMotion bool
	// ConfirmClose asks before a GUI close stops an agent mid-turn.
	ConfirmClose bool
	// LimitsInSidebar shows the plan limits' meter in the sidebar.
	LimitsInSidebar bool
	// RemoteControl marks tabs whose agent is under remote control.
	RemoteControl bool
	// HostSections is [appearance] host_sections = "sections": a shared
	// session's machines get collapsible headers, not divider lines.
	HostSections bool
	// DimInactivePanes is [appearance] dim_inactive_panes = "on": veil every
	// pane in a visible split except the focused one.
	DimInactivePanes bool
	// MaxRunning is [agents] max_running: 0 for no limit.
	MaxRunning int
	// KeepAwake blocks Linux sleep or macOS idle sleep during work and for KeepAwakeGrace afterward.
	KeepAwake      bool
	KeepAwakeGrace time.Duration
	// StartupPerAgentDelay is the gap between restored agent launches.
	StartupPerAgentDelay time.Duration
	// ParkIdleAfter is [agents] park_idle_after: how long an agent sits
	// idle before the daemon parks it, 0 for never.
	ParkIdleAfter time.Duration
	// CloseDoneWorkers closes finished worker tabs after this delay; 0 disables it.
	CloseDoneWorkers time.Duration
	// ResumeAfterLimit types continue into an agent its usage limit
	// stopped, once the limit resets.
	ResumeAfterLimit bool
	// QuietAfter is [agents] quiet_after: how long a working agent's screen
	// stays still before its row says quiet, 0 for never.
	QuietAfter time.Duration
	// ContinueWhenQuiet types continue once into a quiet agent.
	ContinueWhenQuiet bool
	// ChatContinue is [agents] chat_continue_after_restart: continue a
	// chat turn a daemon restart cut off.
	ChatContinue bool
	// Presets is [[agents.preset]] without the ones with problems.
	Presets []AgentPreset
	// ACPAgents is [[agents.acp]] without the entries with problems.
	ACPAgents []ACPAgent
	// GuardWorkers turns the guard on in worktree tabs agents open.
	GuardWorkers bool
	// GuardSecrets turns on only the guard's secrets rule in those tabs.
	GuardSecrets bool
	// GuardDeny is [agents] guard_deny: patterns the guard denies too.
	GuardDeny []string
	// AgentSkills is [agents] skills: skills loaded for every company agent.
	AgentSkills []string
	// AgentSkillsSet reports whether [agents] skills was explicitly written in config.toml.
	AgentSkillsSet bool
	// AgentOverrides is [agents.<name>] resolved: per-agent skills and ranks_by overrides.
	AgentOverrides map[string]AgentOverrideSettings
	// Models is [models] resolved: disabled families and per-model score overrides.
	Models ModelsSettings
	// Fleet is [fleet] resolved.
	Fleet FleetSettings
	// Council is [council] resolved.
	Council CouncilSettings
	// Parliament is [parliament] resolved.
	Parliament ParliamentSettings
	// Worktrees is [worktrees] resolved.
	Worktrees WorktreeSettings
	// Remote is [remote] resolved.
	Remote RemoteSettings
	// Web is [web] resolved.
	Web WebSettings
	// BrowserPersistentProfile enables per-folder profiles for local captures.
	BrowserPersistentProfile bool
	// DevProxy is [dev_proxy] resolved.
	DevProxy DevProxySettings
	// Notifications is [notifications] resolved.
	Notifications NotifySettings
	// Sidebar is [sidebar] resolved.
	Sidebar SidebarSettings
	// Chat is [chat] resolved.
	Chat ChatSettings
	// MergeMethod is [git] merge_method: squash, merge or rebase.
	MergeMethod string
	// KeepTurns is how many file checkpoints to retain per tab, 0 for all.
	KeepTurns int
	// MergeBypassApproval lets Merge when green bypass a missing approval.
	MergeBypassApproval bool
	// ArchiveOnMerge archives a merged worktree tab without a click.
	ArchiveOnMerge bool
	// AutoSendFailures sends a branch's failed checks to its agent.
	AutoSendFailures bool
	// SendReviewOnRequest sends requested review changes once per review.
	SendReviewOnRequest bool
	// ConflictRadar marks tabs whose branches change the same files.
	ConflictRadar bool
	// Hosts is [[hosts]] as written, without one named local.
	Hosts      []Host
	HostColors map[string]string
	// HostClipboard is [host_clipboard] without values other than
	// "allow" and "deny".
	HostClipboard map[string]string
	// HostPages is [host_pages], as HostClipboard.
	HostPages map[string]string
	// Popups is [[popups]] without the entries with problems.
	Popups []Popup
	// Notes are things that work but should change, like an action under
	// its old name. They are not problems: the GUI stays quiet about them.
	Notes []Problem
}

// Problem is one thing wrong with a config or theme file. The entry it is
// about falls back to its default.
type Problem struct {
	File string // as shown: "config.toml", "themes/x.toml"
	Line int    // 0 when unknown
	Msg  string
}

func (p Problem) String() string {
	if p.Line > 0 {
		return fmt.Sprintf("%s:%d: %s", p.File, p.Line, p.Msg)
	}
	return p.File + ": " + p.Msg
}

type issue struct{ path, msg string }

// Dir is $XDG_CONFIG_HOME/pitwall, ~/.config/pitwall without it, and
// %APPDATA%\pitwall on Windows.
func Dir() string {
	return filepath.Join(baseDir("XDG_CONFIG_HOME", ".config", os.UserConfigDir), "pitwall")
}

// StateDir is $XDG_STATE_HOME/pitwall, ~/.local/state/pitwall without it,
// and %LOCALAPPDATA%\pitwall on Windows.
func StateDir() string {
	return filepath.Join(baseDir("XDG_STATE_HOME", filepath.Join(".local", "state"), os.UserCacheDir), "pitwall")
}

// baseDir is $name, else the Windows folder win names, else ~/rel. macOS
// keeps the XDG layout, like the agent CLIs pitwall runs.
func baseDir(name, rel string, win func() (string, error)) string {
	if d := os.Getenv(name); d != "" {
		return d
	}
	if runtime.GOOS == "windows" {
		if d, err := win(); err == nil {
			return d
		}
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, rel)
}

// Path is config.toml in Dir.
func Path() string { return filepath.Join(Dir(), "config.toml") }

// SchemaPath is where the GUI and `config init` keep the schema.
func SchemaPath() string { return filepath.Join(Dir(), "schema.json") }

// ThemeSchemaPath is the schema for custom theme files.
func ThemeSchemaPath() string { return filepath.Join(Dir(), "theme.schema.json") }

// Load reads Path. A missing file is the defaults.
func Load() (Settings, []Problem) { return LoadFile(Path()) }

// LoadFile reads the config at path and the custom theme it names.
func LoadFile(path string) (Settings, []Problem) {
	data, err := os.ReadFile(path)
	s, probs, _ := load(path, data, err)
	return s, probs
}

// load is LoadFile for data, read from path with err, and the paths of
// the config.toml keys it rejected after parsing.
func load(path string, data []byte, err error) (Settings, []Problem, []string) {
	var c Config
	var probs []Problem
	var bad []string
	at := func(is []issue) []Problem {
		for _, i := range is {
			bad = append(bad, i.path)
		}
		return locate("config.toml", data, is)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		probs = append(probs, Problem{File: filepath.Base(path), Msg: err.Error()})
	}
	s := Settings{Path: path}
	var renamed []issue
	probs = append(probs, parse("config.toml", data, &c, &renamed)...)
	s.Notes = locate("config.toml", data, renamed)
	sort.SliceStable(s.Notes, func(i, j int) bool { return s.Notes[i].Line < s.Notes[j].Line })
	var issues []issue
	s.Keys, issues = resolveKeys(c.Keys)
	probs = append(probs, at(issues)...)
	s.Popups, issues = resolvePopups(c.Popups, s.Keys)
	probs = append(probs, at(issues)...)

	themesDir := filepath.Join(filepath.Dir(path), "themes")
	themeExists := func(name string) bool {
		if _, ok := builtins[name]; ok || name == OmarchyName {
			return true
		}
		if name == "" || strings.ContainsAny(name, `/\`) {
			return false
		}
		_, err := os.Stat(filepath.Join(themesDir, name+".toml"))
		return err == nil
	}
	s.ThemeLight, s.ThemeDark = "aide-light", "aide-dark"
	for _, slot := range []struct {
		dst      *string
		raw, key string
	}{
		{&s.ThemeLight, c.Appear.ThemeLight, "appearance.theme_light"},
		{&s.ThemeDark, c.Appear.ThemeDark, "appearance.theme_dark"},
	} {
		if slot.raw == "" {
			continue
		}
		if slot.raw == SystemThemeName || !themeExists(slot.raw) {
			f := filepath.Join(themesDir, slot.raw+".toml")
			probs = append(probs, at([]issue{{slot.key,
				fmt.Sprintf("no theme %q: not built in (%s) and no %s%s", slot.raw, strings.Join(Themes, ", "), f, suggest(slot.raw, append(slices.Clone(Themes), customThemes(themesDir)...)))}})...)
			continue
		}
		*slot.dst = slot.raw
	}
	s.FollowSystem = (c.Appear.FollowSystem != nil && *c.Appear.FollowSystem) || c.Theme.Name == SystemThemeName
	themeKey := "theme.name"
	if s.FollowSystem {
		s.SystemScheme = SystemColorScheme()
		if s.SystemScheme == SchemeLight {
			s.ThemeName, themeKey = s.ThemeLight, "appearance.theme_light"
		} else {
			s.ThemeName, themeKey = s.ThemeDark, "appearance.theme_dark"
		}
	} else {
		s.ThemeName = c.Theme.Name
		if s.ThemeName == "" {
			s.ThemeName = "aide-dark"
			if OmarchyInstalled() {
				s.ThemeName = OmarchyName // no choice made: match the desktop
			}
		}
	}
	base, ok := builtins[s.ThemeName]
	if s.ThemeName == OmarchyName {
		t, name, err := LoadOmarchy()
		switch {
		case err == nil:
			base, ok, s.OmarchyTheme = t, true, name
		case c.Theme.Name == OmarchyName || s.FollowSystem:
			probs = append(probs, at([]issue{{themeKey, "omarchy: " + err.Error() + "; using aide-dark"}})...)
			fallthrough
		default:
			s.ThemeName, base, ok = "aide-dark", builtins["aide-dark"], true
		}
	}
	if !ok {
		base = builtins["aide-dark"]
		f := filepath.Join(themesDir, s.ThemeName+".toml")
		td, err := os.ReadFile(f)
		switch {
		case errors.Is(err, os.ErrNotExist) || strings.ContainsAny(s.ThemeName, `/\`):
			probs = append(probs, at([]issue{{themeKey,
				fmt.Sprintf("no theme %q: not built in (%s) and no %s%s", s.ThemeName, strings.Join(Themes, ", "), f, suggest(s.ThemeName, append(slices.Clone(Themes), customThemes(themesDir)...)))}})...)
			s.ThemeName = "aide-dark"
		case err != nil:
			probs = append(probs, Problem{File: "themes/" + s.ThemeName + ".toml", Msg: err.Error()})
		default:
			s.ThemeFile = f
			name := "themes/" + s.ThemeName + ".toml"
			var t Theme
			probs = append(probs, parse(name, td, &t, nil)...)
			if t.Name != "" {
				if b, ok := builtins[t.Name]; ok {
					base = b
				} else {
					probs = append(probs, locate(name, td, []issue{{"name", fmt.Sprintf("%q is not a built-in theme%s", t.Name, suggest(t.Name, Themes))}})...)
				}
			}
			var ti []issue
			base, ti = overlay(base, t, "")
			probs = append(probs, locate(name, td, ti)...)
		}
	}
	var ti []issue
	s.Theme, ti = overlay(base, c.Theme, "theme.")
	probs = append(probs, at(ti)...)

	s.Font = c.Font
	var fi []issue
	for _, f := range []struct {
		v      *float64
		name   string
		def    float64
		lo, hi float64
	}{
		{&s.Font.UISize, "font.ui_size", DefaultUISize, 6, 48},
		{&s.Font.ChatSize, "font.chat_size", 0, 6, 48},
		{&s.Font.ChatCodeSize, "font.chat_code_size", 0, 6, 48},
		{&s.Font.MonoSize, "font.mono_size", DefaultMonoSize, 6, 48},
		{&s.Font.LineHeight, "font.line_height", 1, 0.8, 3},
		{or(c.Layout.PaneGap, &s.PaneGap), "layout.pane_gap", DefaultPaneGap, 0, 64},
		{or(c.Layout.PaneMargin, &s.PaneMargin), "layout.pane_margin", DefaultPaneMargin, 0, 64},
	} {
		unset := *f.v == 0 && !strings.HasPrefix(f.name, "layout.")
		if f.name == "layout.pane_gap" && c.Layout.PaneGap == nil || f.name == "layout.pane_margin" && c.Layout.PaneMargin == nil {
			unset = true
		}
		if !unset && (*f.v < f.lo || *f.v > f.hi) {
			fi = append(fi, issue{f.name, fmt.Sprintf("%g is outside %g-%g", *f.v, f.lo, f.hi)})
			unset = true
		}
		if unset {
			*f.v = f.def
		}
	}
	if s.Font.ChatSize == 0 {
		s.Font.ChatSize = s.Font.UISize
	}
	s.PaneGap, s.PaneMargin = *or(c.Layout.PaneGap, &s.PaneGap), *or(c.Layout.PaneMargin, &s.PaneMargin)
	s.CopyOnSelect = c.Term.CopyOnSelect == nil || *c.Term.CopyOnSelect
	s.Links = c.Term.Links == nil || *c.Term.Links
	s.OpenPath = c.Term.OpenPath
	if len(s.OpenPath) > 0 && strings.TrimSpace(s.OpenPath[0]) == "" {
		fi = append(fi, issue{"terminal.open_path", "a path popup needs a command"})
		s.OpenPath = nil
	}
	s.OSC52, s.Bell, s.Graphics = true, true, true
	for _, o := range []struct {
		v             *bool
		name, val, on string
	}{
		{&s.OSC52, "terminal.osc52", c.Term.OSC52, "write"},
		{&s.Bell, "terminal.bell", c.Term.Bell, "attention"},
		{&s.Graphics, "terminal.graphics", c.Term.Graphics, "kitty"},
	} {
		switch o.val {
		case "", o.on:
		case "off":
			*o.v = false
		default:
			fi = append(fi, issue{o.name, fmt.Sprintf("%q is not %s or off; using %s", o.val, o.on, o.on)})
		}
	}
	for i, p := range c.Term.HintPatterns {
		re, err := regexp.Compile(p)
		if err != nil {
			fi = append(fi, issue{fmt.Sprintf("terminal.hint_patterns[%d]", i), fmt.Sprintf("%q does not compile: %v", p, err)})
			continue
		}
		s.HintPatterns = append(s.HintPatterns, re)
	}
	s.Scrollback = DefaultScrollback
	if p := c.Term.Scrollback; p != nil {
		if *p < 1000 || *p > MaxScrollback || *p != float64(int(*p)) {
			fi = append(fi, issue{"terminal.scrollback", fmt.Sprintf("%g is not a whole number from 1000 to %d", *p, MaxScrollback)})
		} else {
			s.Scrollback = int(*p)
		}
	}
	s.PersistScrollback = DefaultPersistScrollback
	if p := c.Term.PersistLines; p != nil {
		if *p < 0 || *p > MaxScrollback || *p != float64(int(*p)) {
			fi = append(fi, issue{"terminal.persist_scrollback", fmt.Sprintf("%g is not a whole number from 0 to %d", *p, MaxScrollback)})
		} else {
			s.PersistScrollback = int(*p)
		}
	}
	s.CheckUpdates = c.Updates.Check == nil || *c.Updates.Check
	s.UpdateScreenPatterns = c.Updates.ScreenPatterns == nil || *c.Updates.ScreenPatterns
	s.ShowCost = c.Usage.ShowCost != nil && *c.Usage.ShowCost
	s.ReduceMotion = c.Appear.ReduceMotion != nil && *c.Appear.ReduceMotion
	s.ConfirmClose = c.Appear.ConfirmClose == nil || *c.Appear.ConfirmClose
	s.RemoteControl = c.Appear.RemoteControl == nil || *c.Appear.RemoteControl
	switch c.Appear.HostSections {
	case "", "divider":
	case "sections":
		s.HostSections = true
	default:
		fi = append(fi, issue{"appearance.host_sections", fmt.Sprintf("%q is not divider or sections; using divider", c.Appear.HostSections)})
	}
	switch c.Appear.DimInactivePanes {
	case "", "off":
	case "on":
		s.DimInactivePanes = true
	default:
		fi = append(fi, issue{"appearance.dim_inactive_panes", fmt.Sprintf("%q is not off or on; using off", c.Appear.DimInactivePanes)})
	}
	s.LimitsInSidebar = c.Usage.LimitsInSidebar != nil && *c.Usage.LimitsInSidebar
	for i, h := range c.Hosts {
		if h.Name == "local" {
			fi = append(fi, issue{fmt.Sprintf("hosts[%d].name", i), "the name local means this machine; rename this entry"})
			continue
		}
		s.Hosts = append(s.Hosts, h)
	}
	s.HostColors = c.HostColors
	answers := func(table string, in map[string]string) (out map[string]string) {
		for h, v := range in {
			if v != "allow" && v != "deny" {
				fi = append(fi, issue{table + "." + h, fmt.Sprintf("%q is not allow or deny; asking", v)})
				continue
			}
			if out == nil {
				out = map[string]string{}
			}
			out[h] = v
		}
		return out
	}
	s.HostClipboard = answers("host_clipboard", c.HostClipboard)
	s.HostPages = answers("host_pages", c.HostPages)
	var pi []issue
	s.Profiles, pi = resolveProfiles(c.Profiles)
	fi = append(fi, pi...)
	var ri []issue
	s.Stats, ri = resolveStats(c.Stats)
	fi = append(fi, ri...)
	s.Remote, ri = resolveRemote(c.Remote)
	fi = append(fi, ri...)
	s.Web, ri = resolveWeb(c.Web)
	fi = append(fi, ri...)
	s.BrowserPersistentProfile = c.Browser.PersistentProfile == nil || *c.Browser.PersistentProfile
	s.DevProxy, ri = resolveDevProxy(c.DevProxy)
	fi = append(fi, ri...)
	s.Notifications, ri = resolveNotifications(c.Notify)
	fi = append(fi, ri...)
	fi = append(fi, resolveGit(c.Git, &s)...)
	s.Sidebar, ri = resolveSidebar(c.Sidebar)
	fi = append(fi, ri...)
	s.Chat, ri = resolveChat(c.Chat)
	fi = append(fi, ri...)
	var ai []issue
	s.MaxRunning, s.Presets, ai = resolveAgents(c.Agents)
	fi = append(fi, ai...)
	s.ACPAgents, ai = resolveACP(c.Agents.ACP)
	s.ResumeAfterLimit = c.Agents.ResumeAfterLimit == nil || *c.Agents.ResumeAfterLimit
	s.KeepAwake = c.Agents.KeepAwake != nil && *c.Agents.KeepAwake
	s.KeepAwakeGrace, ri = resolveKeepAwakeGrace(c.Agents)
	fi = append(fi, ri...)
	s.StartupPerAgentDelay, ri = resolveStartupDelay(c.Agents)
	fi = append(fi, ri...)
	s.CloseDoneWorkers, ri = resolveCloseDoneWorkers(c.Agents)
	fi = append(fi, ri...)
	s.ParkIdleAfter, ri = resolveParkIdle(c.Agents)
	fi = append(fi, ri...)
	s.GuardWorkers = c.Agents.GuardWorkers != nil && *c.Agents.GuardWorkers
	s.GuardSecrets = c.Agents.GuardSecrets == nil || *c.Agents.GuardSecrets
	s.GuardDeny = c.Agents.GuardDeny
	fi = append(fi, ai...)
	s.QuietAfter, ai = resolveQuiet(c.Agents)
	s.ContinueWhenQuiet = c.Agents.ContinueWhenQuiet != nil && *c.Agents.ContinueWhenQuiet
	s.ChatContinue = c.Agents.ChatContinue != nil && *c.Agents.ChatContinue
	fi = append(fi, ai...)
	s.AgentSkills, ai = resolveAgentSkills(c.Agents.Skills)
	s.AgentSkillsSet = c.Agents.Skills != nil
	fi = append(fi, ai...)
	s.AgentOverrides, ai = resolveAgentOverrides(c.Agents.Overrides)
	fi = append(fi, ai...)
	s.Models, ai = resolveModels(c.Models)
	fi = append(fi, ai...)
	s.Automations, ai = resolveAutomations(c.Automations, s)
	fi = append(fi, ai...)
	s.Fleet, ai = resolveFleet(c.Fleet, s.Presets)
	fi = append(fi, ai...)
	s.Council, ai = resolveCouncil(c.Council, s.Presets)
	fi = append(fi, ai...)
	s.Parliament, ai = resolveParliament(c.Parliament, s.Council.Seats)
	fi = append(fi, ai...)
	var wi []issue
	s.Worktrees, wi = resolveWorktrees(c.Worktrees, WorktreeSettings{PortBase: DefaultPortBase, PortStep: DefaultPortStep}, "worktrees.")
	fi = append(fi, wi...)
	sort.SliceStable(s.Notes, func(i, j int) bool { return s.Notes[i].Line < s.Notes[j].Line })
	if s.Font.UIFamily == "" {
		s.Font.UIFamily = DefaultUIFamily
	}
	if s.Font.MonoFamily == "" {
		s.Font.MonoFamily = DefaultMonoFamily
	}
	probs = append(probs, at(fi)...)
	sort.SliceStable(probs, func(i, j int) bool {
		if probs[i].File != probs[j].File {
			return probs[i].File == "config.toml"
		}
		return probs[i].Line < probs[j].Line
	})
	return s, probs, bad
}

// or is p, or def when p is nil.
func or(p, def *float64) *float64 {
	if p != nil {
		return p
	}
	return def
}

func mapKeys[V any](m map[string]V) func(func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

func customThemes(dir string) []string {
	var out []string
	es, _ := os.ReadDir(dir)
	for _, e := range es {
		if n, ok := strings.CutSuffix(e.Name(), ".toml"); ok {
			out = append(out, n)
		}
	}
	return out
}

// Palette is the terminal palette of the config at Path, for the daemon.
// Problems are the GUI's to report.
func Palette() vt.Palette {
	s, _ := Load()
	return s.Theme.Palette()
}

// Palette converts the terminal colors, which must all be set.
func (t Theme) Palette() vt.Palette {
	p := vt.Palette{Fg: rgb(t.Terminal.Foreground), Bg: rgb(t.Terminal.Background), Cursor: rgb(t.Terminal.Cursor)}
	for i, c := range t.Terminal.ANSI {
		if i < len(p.ANSI) {
			p.ANSI[i] = rgb(c)
		}
	}
	return p
}

// HexColor reports whether s is a color the config takes.
func HexColor(s string) bool { return hexRe.MatchString(s) }

var hexRe = regexp.MustCompile(`^#[0-9A-Fa-f]{6}([0-9A-Fa-f]{2})?$`)

func rgb(c Color) uint32 {
	var v uint32
	fmt.Sscanf(string(c)[1:7], "%06x", &v)
	return v
}

// overlay sets every color o sets on base, skipping (and reporting) bad ones.
func overlay(base, o Theme, path string) (Theme, []issue) {
	var issues []issue
	ok := func(p string, c Color) bool {
		if c == "" {
			return false
		}
		if !hexRe.MatchString(string(c)) {
			issues = append(issues, issue{path + p, fmt.Sprintf("%q is not a #rrggbb color", c)})
			return false
		}
		return true
	}
	bv, ov := reflect.ValueOf(&base.Colors).Elem(), reflect.ValueOf(o.Colors)
	for _, f := range fields(bv.Type()) {
		if c := ov.Field(f.index).Interface().(Color); ok("colors."+f.name, c) {
			bv.Field(f.index).Set(reflect.ValueOf(c))
		}
	}
	for _, f := range []struct {
		dst *Color
		src Color
		n   string
	}{
		{&base.Terminal.Foreground, o.Terminal.Foreground, "foreground"},
		{&base.Terminal.Background, o.Terminal.Background, "background"},
		{&base.Terminal.Cursor, o.Terminal.Cursor, "cursor"},
		{&base.Terminal.SelectionBackground, o.Terminal.SelectionBackground, "selection_background"},
		{&base.Terminal.SelectionForeground, o.Terminal.SelectionForeground, "selection_foreground"},
	} {
		if ok("terminal."+f.n, f.src) {
			*f.dst = f.src
		}
	}
	if o.Terminal.ANSI != nil {
		if len(o.Terminal.ANSI) != 16 {
			issues = append(issues, issue{path + "terminal.ansi", fmt.Sprintf("has %d colors, want 16", len(o.Terminal.ANSI))})
		} else {
			ansi := slices.Clone(base.Terminal.ANSI)
			for i, c := range o.Terminal.ANSI {
				if ok("terminal.ansi", c) {
					ansi[i] = c
				}
			}
			base.Terminal.ANSI = ansi
		}
	}
	base.Name = ""
	return base, issues
}

// parse decodes TOML data into the struct v points to. Syntax errors keep
// all defaults; unknown keys and wrong types drop only their entry. With
// renamed set, [keys] entries under an old action name count as the new
// name, and renamed gets a note for each.
func parse(file string, data []byte, v any, renamed *[]issue) []Problem {
	if len(data) == 0 {
		return nil
	}
	var m map[string]any
	if _, err := toml.Decode(string(data), &m); err != nil {
		var pe toml.ParseError
		if errors.As(err, &pe) {
			return []Problem{{File: file, Line: pe.Position.Line, Msg: pe.Message}}
		}
		return []Problem{{File: file, Msg: err.Error()}}
	}
	if _, ok := m["decisions"]; ok && renamed != nil {
		delete(m, "decisions")
		*renamed = append(*renamed, issue{"decisions", "no longer supported: pitwall has no decision models; this table is ignored"})
	}
	if keys, ok := m["keys"].(map[string]any); ok && renamed != nil {
		for _, old := range slices.Sorted(mapKeys(keys)) {
			now, ok := Renamed[old]
			if !ok {
				continue
			}
			if _, set := keys[now]; set {
				*renamed = append(*renamed, issue{"keys." + old, fmt.Sprintf("renamed to %s, which is also set; this line is ignored", now)})
			} else {
				keys[now] = keys[old]
				*renamed = append(*renamed, issue{"keys." + old, fmt.Sprintf("renamed to %s; the old name still works for now", now)})
			}
			delete(keys, old)
		}
	}
	var issues []issue
	if _, configFile := v.(*Config); configFile {
		if one, ok := m["automations"].(map[string]any); ok {
			m["automations"] = []map[string]any{one}
		}
	}
	decode(m, reflect.ValueOf(v).Elem(), "", &issues)
	// A malformed enabled flag must never default to an unattended start.
	if c, ok := v.(*Config); ok {
		for _, i := range issues {
			if strings.HasPrefix(i.path, "automations.") {
				c.Automations = nil
			}
		}
	}
	return locate(file, data, issues)
}

var (
	bindingType = reflect.TypeFor[Binding]()
	colorType   = reflect.TypeFor[Color]()
	colorsType  = reflect.TypeFor[[]Color]()
	stringsType = reflect.TypeFor[[]string]()
)

type field struct {
	name, doc string
	index     int
	typ       reflect.Type
	tag       reflect.StructTag
}

// fields are t's TOML fields in declaration order.
func fields(t reflect.Type) []field {
	var out []field
	for i := range t.NumField() {
		f := t.Field(i)
		if n := f.Tag.Get("toml"); n != "" && n != "-" && n != ",remain" {
			out = append(out, field{n, f.Tag.Get("doc"), i, f.Type, f.Tag})
		}
	}
	return out
}

func remainField(t reflect.Type) (field, bool) {
	for i := range t.NumField() {
		f := t.Field(i)
		if f.Tag.Get("toml") == ",remain" {
			return field{"", f.Tag.Get("doc"), i, f.Type, f.Tag}, true
		}
	}
	return field{}, false
}

func decode(m map[string]any, v reflect.Value, path string, issues *[]issue) {
	fs := fields(v.Type())
	rf, hasRemain := remainField(v.Type())
	var names []string
	for _, f := range fs {
		names = append(names, f.name)
	}
	for _, k := range slices.Sorted(mapKeys(m)) {
		p := path + k
		i := slices.Index(names, k)
		if i < 0 {
			if hasRemain && rf.typ.Kind() == reflect.Map {
				if _, isTable := m[k].(map[string]any); isTable {
					dst := v.Field(rf.index)
					if dst.IsNil() {
						dst.Set(reflect.MakeMap(rf.typ))
					}
					entry := reflect.New(rf.typ.Elem()).Elem()
					if msg := set(entry, m[k], p, issues); msg != "" {
						*issues = append(*issues, issue{p, msg})
						continue
					}
					dst.SetMapIndex(reflect.ValueOf(k), entry)
					continue
				}
			}
			where := "[" + strings.TrimSuffix(path, ".") + "]"
			if path == "" {
				where = "the top level"
			}
			*issues = append(*issues, issue{p, fmt.Sprintf("unknown key %q in %s%s", k, where, suggest(k, names))})
			continue
		}
		if msg := set(v.Field(fs[i].index), m[k], p, issues); msg != "" {
			*issues = append(*issues, issue{p, msg})
		}
	}
}

func strs(val any) ([]string, bool) {
	a, ok := val.([]any)
	if !ok {
		return nil, false
	}
	out := []string{}
	for _, x := range a {
		s, ok := x.(string)
		if !ok {
			return nil, false
		}
		out = append(out, s)
	}
	return out, true
}

func set(f reflect.Value, val any, path string, issues *[]issue) string {
	switch f.Type() {
	case bindingType:
		if s, ok := val.(string); ok {
			f.Set(reflect.ValueOf(Binding{s}))
		} else if ss, ok := strs(val); ok {
			f.Set(reflect.ValueOf(Binding(ss)))
		} else {
			return "want a chord string or an array of them"
		}
		return ""
	case stringsType:
		ss, ok := strs(val)
		if !ok {
			return "want an array of strings"
		}
		f.Set(reflect.ValueOf(ss))
		return ""
	case colorsType:
		ss, ok := strs(val)
		if !ok {
			return "want an array of 16 colors"
		}
		cs := make([]Color, len(ss))
		for i, s := range ss {
			cs[i] = Color(s)
		}
		f.Set(reflect.ValueOf(cs))
		return ""
	}
	switch f.Kind() {
	case reflect.Map:
		t, ok := val.(map[string]any)
		if !ok {
			return "want a table"
		}
		out := reflect.MakeMap(f.Type())
		for _, name := range slices.Sorted(mapKeys(t)) {
			entry := reflect.New(f.Type().Elem()).Elem()
			if msg := set(entry, t[name], path+"."+name, issues); msg != "" {
				*issues = append(*issues, issue{path + "." + name, msg})
				continue
			}
			out.SetMapIndex(reflect.ValueOf(name), entry)
		}
		f.Set(out)
	case reflect.Struct:
		t, ok := val.(map[string]any)
		if !ok {
			return "want a table"
		}
		decode(t, f, path+".", issues)
	case reflect.String:
		s, ok := val.(string)
		if !ok {
			return "want a string"
		}
		f.SetString(s)
	case reflect.Pointer:
		p := reflect.New(f.Type().Elem())
		if msg := set(p.Elem(), val, path, issues); msg != "" {
			return msg
		}
		f.Set(p)
	case reflect.Slice:
		// An array of tables, [[hosts]]; other slices have their own case.
		ts, ok := val.([]map[string]any)
		if a, inline := val.([]any); inline { // hosts = [] or [{...}]
			ok = true
			for _, x := range a {
				t, table := x.(map[string]any)
				ts, ok = append(ts, t), ok && table
			}
		}
		if !ok {
			return "want an array of tables"
		}
		out := reflect.MakeSlice(f.Type(), len(ts), len(ts))
		for i, t := range ts {
			decode(t, out.Index(i), path+".", issues)
		}
		f.Set(out)
	case reflect.Bool:
		b, ok := val.(bool)
		if !ok {
			return "want true or false"
		}
		f.SetBool(b)
	case reflect.Int:
		n, ok := val.(int64)
		if !ok || f.OverflowInt(n) {
			return "want a whole number"
		}
		f.SetInt(n)
	case reflect.Float64:
		switch n := val.(type) {
		case float64:
			if math.IsNaN(n) || math.IsInf(n, 0) { // TOML's nan and inf: no setting takes one
				return "want a finite number"
			}
			f.SetFloat(n)
		case int64:
			f.SetFloat(float64(n))
		default:
			return "want a number"
		}
	}
	return ""
}

// locate turns dotted paths into problems with the line that sets them.
func locate(file string, data []byte, issues []issue) []Problem {
	lines := keyLines(string(data))
	var out []Problem
	for _, is := range issues {
		p := Problem{File: file, Msg: is.path + ": " + is.msg}
		for k := is.path; k != ""; {
			if l, ok := lines[k]; ok {
				p.Line = l
				break
			}
			i := strings.LastIndex(k, ".")
			if i < 0 {
				break
			}
			k = k[:i]
		}
		out = append(out, p)
	}
	return out
}

var (
	tableRe = regexp.MustCompile(`^\s*\[\s*([^\]\[]+?)\s*\]`)
	// keyRe takes a dotted key whose parts are bare or quoted, so a quoted
	// host such as "alice@box" or "2001:db8::1" is a key too.
	keyRe = regexp.MustCompile(`^\s*(` + keyPart + `(?:\s*\.\s*` + keyPart + `)*)\s*=`)
)

// keyPart is one part of a TOML key: bare, "basic" or 'literal'.
const keyPart = `(?:[A-Za-z0-9_-]+|"(?:[^"\\]|\\.)*"|'[^']*')`

// keyLines maps each dotted key and table the file sets to its first line.
// Multi-line values and inline tables are not followed: their keys resolve
// to the line that starts them.
func keyLines(s string) map[string]int {
	out := map[string]int{}
	table := ""
	for i, line := range strings.Split(s, "\n") {
		if m := tableRe.FindStringSubmatch(line); m != nil {
			table = clean(m[1])
			if _, ok := out[table]; !ok {
				out[table] = i + 1
			}
			continue
		}
		if m := keyRe.FindStringSubmatch(line); m != nil {
			k := clean(m[1])
			if table != "" {
				k = table + "." + k
			}
			if _, ok := out[k]; !ok {
				out[k] = i + 1
			}
		}
	}
	return out
}

func clean(k string) string {
	parts := strings.Split(k, ".")
	for i, p := range parts {
		parts[i] = strings.Trim(strings.TrimSpace(p), `"'`)
	}
	return strings.Join(parts, ".")
}

// suggest is ` (did you mean "x"?)` for the closest of names, or "".
func suggest(s string, names []string) string {
	best, bd := "", 1<<30
	for _, n := range names {
		if d := distance(strings.ToLower(s), strings.ToLower(n)); d < bd {
			best, bd = n, d
		}
	}
	if best == "" || bd > max(2, len(s)/3) {
		return ""
	}
	return fmt.Sprintf(" (did you mean %q?)", best)
}

// distance is the Levenshtein edit distance.
func distance(a, b string) int {
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(b)]
}
