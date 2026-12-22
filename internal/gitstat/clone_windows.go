package gitstat

import "os/exec"

// noTerminal leaves cmd as it is.
// shortcut: no CREATE_NO_WINDOW yet; gitClone is not served on Windows (clone.md's gate), so add it with the Windows row.
func noTerminal(*exec.Cmd) {}
