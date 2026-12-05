//go:build unix

package app

import (
	"context"
	"os/exec"
	"runtime"
	"time"
)

const notifyTimeout = 2 * time.Second

// desktopCommand shows one desktop notification. A later one with the same
// group replaces it where the notification server supports that.
func desktopCommand(ctx context.Context, urgent bool, group, icon, title, body string) *exec.Cmd {
	if runtime.GOOS == "darwin" {
		// osascript's notifications take no actions or custom icons: a click opens
		// Script Editor, not pitwall, so they stay plain.
		return exec.CommandContext(ctx, "osascript", "-e", "on run argv",
			"-e", "display notification (item 2 of argv) with title (item 1 of argv)",
			"-e", "end run", "--", title, body)
	}
	return exec.CommandContext(ctx, "notify-send", notifySendArgsWithIcon(urgent, false, false, group, icon, title, body)...)
}

// preloadToasts is for Windows, where a toast needs PowerShell started.
func preloadToasts() {}

// runDesktop runs a desktopCommand.
func runDesktop(cmd *exec.Cmd) error { return cmd.Run() }
