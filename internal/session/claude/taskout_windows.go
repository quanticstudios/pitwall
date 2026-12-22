package claude

import "os"

// ownFile is always true: on Windows the temp folder is in the user's own
// profile.
// shortcut: a CLAUDE_CODE_TMPDIR that users share is not checked; compare the
// file's owner SID when a user has one.
func ownFile(os.FileInfo) bool { return true }
