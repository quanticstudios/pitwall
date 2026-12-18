package panel

import (
	"regexp"

	"github.com/quanticstudios/pitwall/internal/session"
)

// destructiveCmds are commands that delete or rewrite what cannot be got
// back. A match only marks the card: it is a reading aid, not a guard
// (see internal/guard for that), so a hidden one gets through unmarked.
var destructiveCmds = []*regexp.Regexp{
	regexp.MustCompile(`(^|[\s;&|(])(sudo\s+)?rm\s+(-\S*\s+)*(-[a-zA-Z]*[rR][a-zA-Z]*|--recursive)(\s|$)`),
	regexp.MustCompile(`\bgit\b[^;&|\n]*\bpush\b[^;&|\n]*(\s--force(-with-lease)?\b|\s-[a-zA-Z]*f\b|\s\+\S)`),
	regexp.MustCompile(`\bgit\b[^;&|\n]*\breset\b[^;&|\n]*\s--hard\b`),
	regexp.MustCompile(`\bgit\b[^;&|\n]*\bclean\b[^;&|\n]*\s-[a-zA-Z]*f`),
	regexp.MustCompile(`\bgit\b[^;&|\n]*\bbranch\b[^;&|\n]*\s-D\b`),
	regexp.MustCompile(`(?i)\b(drop\s+(table|database|schema)|truncate\s+table)\b`),
	regexp.MustCompile(`\bmkfs(\.\w+)?\b`),
	regexp.MustCompile(`\bdd\b[^;&|\n]*\bof=/dev/`),
	regexp.MustCompile(`\b(terraform|tofu)\b[^;&|\n]*\sdestroy\b`),
	regexp.MustCompile(`\bkubectl\b[^;&|\n]*\sdelete\b`),
}

// destructive is whether cmd runs one of destructiveCmds.
func destructive(cmd string) bool {
	for _, re := range destructiveCmds {
		if re.MatchString(cmd) {
			return true
		}
	}
	return false
}

// approvalDanger is whether approval a asks to run a destructive command:
// its card turns red and Allow stops being the primary button.
func approvalDanger(a session.Approval) bool {
	if a.RequestType == session.RequestFileChange || a.RequestType == session.RequestFileRead || a.RequestType == session.RequestPlan {
		return false
	}
	return destructive(requestWhat(a, ""))
}
