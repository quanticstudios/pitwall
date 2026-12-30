// Package agentenv removes the session markers an agent or a terminal sets
// for its own children, so an agent pitwall starts runs as a session of its
// own instead of a child of whatever started the daemon.
package agentenv

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Markers name one session each, never a setting. Claude Code sets the
// first seven on every command it runs and strips them itself before it
// starts a new session; CLAUDE_CODE_CHILD_SESSION turns off transcript
// saving. CLAUDE_CODE_ENTRYPOINT says how the parent was started and
// CLAUDE_CODE_SSE_PORT points at the parent's IDE connection. Codex sets
// its six on the commands it runs. The rest are terminal session ids.
var Markers = []string{
	"CLAUDECODE", "CLAUDE_CODE_SESSION_ID", "CLAUDE_CODE_CHILD_SESSION", "CLAUDE_CODE_SESSION_ATTENDED", "CLAUDE_PID", "CLAUDE_EFFORT", "AI_AGENT",
	"CLAUDE_CODE_ENTRYPOINT", "CLAUDE_CODE_SSE_PORT",
	"CODEX_THREAD_ID", "CODEX_SESSION_ID", "CODEX_TOOL_CALL_ID", "CODEX_SANDBOX", "CODEX_SANDBOX_NETWORK_DISABLED", "CODEX_CI",
	"TERM_SESSION_ID", "ITERM_SESSION_ID", "WEZTERM_PANE", "KITTY_WINDOW_ID", "WT_SESSION", "GHOSTTY_SURFACE_ID",
}

// Marker reports whether name is in Markers. Ghostty's resource paths and
// shell integration settings are not session ids; only GHOSTTY_SURFACE_ID is.
// See https://ghostty.org/docs/install/release-notes/1-4-0.
// Windows names are case-insensitive, so the match is too.
func Marker(name string) bool {
	name = strings.ToUpper(name)
	return slices.Contains(Markers, name)
}

// Clean copies env without the markers.
func Clean(env []string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return Marker(name)
	})
}

// Launcher is the file name of the command pitwall gives panes as BROWSER.
const Launcher = "pitwall-browser.js"

// Opening is set for the opener that command runs, so that the command
// refuses to run again under it.
const Opening = "PITWALL_OPENING_PAGE"

// UnsetBrowser removes pitwall's own BROWSER from this process's
// environment, which has it when it was started from a pane, and keeps one
// the user set.
func UnsetBrowser() {
	if filepath.Base(os.Getenv("BROWSER")) == Launcher {
		os.Unsetenv("BROWSER")
	}
	os.Unsetenv(Opening)
}

// Unset removes the markers and pitwall's own BROWSER from this process's
// environment, so every child it starts from then on goes without them.
func Unset() {
	UnsetBrowser()
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); Marker(name) {
			os.Unsetenv(name)
		}
	}
}
