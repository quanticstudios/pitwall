package session

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// PushHooks describes the git pre-push hooks configured in a repository for
// a command approval that runs `git push`.
type PushHooks struct {
	Branch   string   `json:"branch,omitempty"`
	Files    []string `json:"files,omitempty"`
	Commands []string `json:"commands,omitempty"`
}

// ChildApproval surfaces a child worker chat's pending approval in its
// parent chat's snapshot.
type ChildApproval struct {
	SessionID string   `json:"sessionId"`
	Title     string   `json:"title,omitempty"`
	Approval  Approval `json:"approval"`
}

var dangerousRmRe = regexp.MustCompile(`(^|[;&|(\s])rm\s+[^\n;|&]*-[^\s]*[rR][^\s]*\s+(/(\*|\s|$)|~(/|\s|$)|\$HOME(/|\s|$)|\$\{HOME\}(/|\s|$)|\.\.(\s|$))`)

// IsDangerousRm reports whether cmd runs a recursive rm targeting root,
// home, or a parent directory.
func IsDangerousRm(cmd string) bool {
	return dangerousRmRe.MatchString(cmd)
}

var gitPushRe = regexp.MustCompile(`(^|[;&|(\s])git\s+([^;&|\n]*\s+)?push(\s|$)`)

// InspectPushHooks checks whether cmd runs `git push` inside cwd and
// returns structured branch and pre-push hook metadata when a hook is
// present. Returns nil when cmd is not a git push or no hook is found.
func InspectPushHooks(cmd, cwd string) *PushHooks {
	if cwd == "" || !gitPushRe.MatchString(cmd) {
		return nil
	}
	gitDir := resolveGitDir(cwd)
	if gitDir == "" {
		return nil
	}
	hookPath := filepath.Join(gitDir, "hooks", "pre-push")
	info, err := os.Stat(hookPath)
	if err != nil || info.IsDir() {
		return nil
	}
	ph := &PushHooks{Files: []string{hookPath}}
	if b, err := os.ReadFile(filepath.Join(gitDir, "HEAD")); err == nil {
		line := strings.TrimSpace(string(b))
		if ref, ok := strings.CutPrefix(line, "ref: refs/heads/"); ok {
			ph.Branch = ref
		}
	}
	return ph
}

// resolveGitDir finds the .git directory for cwd, following a .git file
// (as in a linked worktree).
func resolveGitDir(cwd string) string {
	dir := cwd
	for {
		p := filepath.Join(dir, ".git")
		info, err := os.Stat(p)
		if err == nil {
			if info.IsDir() {
				return p
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return ""
			}
			line := strings.TrimSpace(string(b))
			gd, ok := strings.CutPrefix(line, "gitdir:")
			if !ok {
				return ""
			}
			gd = strings.TrimSpace(gd)
			if !filepath.IsAbs(gd) {
				gd = filepath.Join(dir, gd)
			}
			return gd
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}
