package config

import "fmt"

// Git is [git]: what pitwall does with tabs' branches and pull requests.
type Git struct {
	KeepTurns           *int   `toml:"keep_turns" min:"0" doc:"File checkpoints to keep per tab. The default is 20. Set to 0 to keep all turns until the tab closes"`
	MergeMethod         string `toml:"merge_method" enum:"squash,merge,rebase" doc:"How Merge PR and Merge when green merge a tab's pull request: gh pr merge --squash, --merge or --rebase"`
	MergeBypassApproval *bool  `toml:"merge_bypass_approval" doc:"Let Merge when green merge a pull request that lacks a required approval, with your administrator rights (gh pr merge --admin). It bypasses the approval and nothing else: a failed, missing or running check, a requested change, an unresolved thread or any other branch rule still stops the merge. Turn it on only where nobody else has to review your code. Off by default"`
	ArchiveOnMerge      *bool  `toml:"archive_on_merge" doc:"Archive a worktree tab pitwall made once its pull request merges: close its panes, remove the worktree and delete the branch, as Archive does. Off by default: Archive waits for a click"`
	AutoSendFailures    *bool  `toml:"auto_send_failures" doc:"Send a branch's failed checks to its tab's agent, as Send failures to agent does, when CI fails on a commit pitwall has not sent for. Once per head commit, only once GitHub reports the commit checked out. Also sends one short note when checks turn green after an earlier failure, or when the pull request merges or closes. A busy agent holds one message until it waits at its prompt. Off by default"`
	SendFailuresOnFail  *bool  `toml:"send_failures_on_fail" doc:"Send CI failures automatically, once per head commit, plus one short note when checks turn green after a failure or when the pull request merges or closes. Overrides auto_send_failures when set. Off by default"`
	SendReviewOnRequest *bool  `toml:"send_review_on_request" doc:"Send review comments automatically when changes are requested, once per review. A busy agent holds one message until it waits at its prompt. Off by default"`
	ConflictRadar       *bool  `toml:"conflict_radar" doc:"Warn when tabs on different branches of one repository change the same files: an amber mark on both rows, red when merging their commits would conflict, the files in the hover card, and a notice the first time. Checked with the branch stats, every 30 seconds at most"`
}

// DefaultMergeMethod is [git] merge_method's default.
const DefaultMergeMethod = "squash"

// DefaultKeepTurns is the number of file checkpoints retained per tab.
const DefaultKeepTurns = 20

func defaultGit() Git {
	off, on := false, true
	keep := DefaultKeepTurns
	return Git{KeepTurns: &keep, MergeMethod: DefaultMergeMethod, MergeBypassApproval: &off, ArchiveOnMerge: &off, AutoSendFailures: &off, SendFailuresOnFail: &off, SendReviewOnRequest: &off, ConflictRadar: &on}
}

// resolveGit fills in s's [git] values from c.
func resolveGit(c Git, s *Settings) []issue {
	s.MergeMethod, s.ArchiveOnMerge = DefaultMergeMethod, c.ArchiveOnMerge != nil && *c.ArchiveOnMerge
	s.MergeBypassApproval = c.MergeBypassApproval != nil && *c.MergeBypassApproval
	s.AutoSendFailures = c.AutoSendFailures != nil && *c.AutoSendFailures
	if c.SendFailuresOnFail != nil {
		s.AutoSendFailures = *c.SendFailuresOnFail
	}
	s.SendReviewOnRequest = c.SendReviewOnRequest != nil && *c.SendReviewOnRequest
	s.ConflictRadar = c.ConflictRadar == nil || *c.ConflictRadar
	s.KeepTurns = DefaultKeepTurns
	var issues []issue
	if c.KeepTurns != nil {
		if *c.KeepTurns < 0 {
			issues = append(issues, issue{"git.keep_turns", "use a non-negative number of turns"})
		} else {
			s.KeepTurns = *c.KeepTurns
		}
	}
	switch c.MergeMethod {
	case "":
	case "squash", "merge", "rebase":
		s.MergeMethod = c.MergeMethod
	default:
		issues = append(issues, issue{"git.merge_method", fmt.Sprintf("%q is not squash, merge or rebase; using squash", c.MergeMethod)})
	}
	return issues
}
