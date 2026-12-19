// Package gitstat creates and removes worktrees and reports branch stats,
// all by shelling out to git.
package gitstat

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/quanticstudios/pitwall/internal/childproc"
	"github.com/quanticstudios/pitwall/internal/model"
)

type Worktree struct {
	Path   string
	Branch string
	Head   string
}

// RepoRoot returns the top-level of the repo containing path.
func RepoRoot(ctx context.Context, path string) (string, bool) {
	out, err := git(ctx, path, "rev-parse", "--show-toplevel")
	return gitPath(strings.TrimSuffix(out, "\n")), err == nil
}

type mergeTreeKey struct {
	commonDir, baseOID, headOID string
}

const maxMergeTreeCache = 4096

var mergeTreeCache = struct {
	mu sync.Mutex
	m  map[mergeTreeKey]model.MergeStatus
}{m: map[mergeTreeKey]model.MergeStatus{}}

func lookupMergeTree(k mergeTreeKey) (model.MergeStatus, bool) {
	mergeTreeCache.mu.Lock()
	defer mergeTreeCache.mu.Unlock()
	v, ok := mergeTreeCache.m[k]
	return v, ok
}

func storeMergeTree(k mergeTreeKey, v model.MergeStatus) {
	mergeTreeCache.mu.Lock()
	defer mergeTreeCache.mu.Unlock()
	if len(mergeTreeCache.m) >= maxMergeTreeCache {
		clear(mergeTreeCache.m)
	}
	mergeTreeCache.m[k] = v
}

// Stats counts the lines changed from the merge base with the default
// branch to the work tree, committed, staged and unstaged, untracked files
// left out, and how far the branch is ahead and behind.
func Stats(ctx context.Context, worktree string) (model.BranchStats, error) {
	return StatsFrom(ctx, worktree, "")
}

// StatsFrom is Stats counted against branch onto, such as a stacked pull
// request's base, origin's copy first. When onto is "" or names no branch
// here it counts against the branch pitwall made this one from
// (CreatedFrom), else the default branch.
func StatsFrom(ctx context.Context, worktree, onto string) (model.BranchStats, error) {
	var stats model.BranchStats
	r := newRunner(ctx, worktree)
	commonOut, err := r.git(ctx, worktree, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return stats, err
	}
	commonDir := strings.TrimSpace(commonOut)
	stats.DefaultBranch = originDefaultBranchWith(ctx, r, worktree)
	stats.Pushed = pushedWith(ctx, r, worktree)
	base := ontoRefWith(ctx, r, worktree, onto)
	if base == "" {
		base = ontoRefWith(ctx, r, worktree, createdFromWith(ctx, r, worktree))
	}
	if stats.DefaultBranch == "" {
		stats.DefaultBranch = localDefaultBranchWith(ctx, r, worktree, commonDir)
	}
	if base == "" {
		base, err = defaultRefWith(ctx, r, worktree)
		if err != nil || base == "" {
			return stats, err
		}
	}
	stats.Base = base
	mb, err := mergeBaseWith(ctx, r, worktree, base)
	if err != nil {
		return stats, err
	}
	files, err := numstatWith(ctx, r, worktree, mb)
	if err != nil {
		return stats, err
	}
	for _, f := range files {
		stats.Additions += f.Add
		stats.Deletions += f.Del
	}
	out, err := r.git(ctx, worktree, "rev-list", "--left-right", "--count", base+"...HEAD", "--")
	if err != nil {
		return stats, err
	}
	if _, err := fmt.Sscan(out, &stats.Behind, &stats.Ahead); err != nil {
		return stats, err
	}
	if stats.Ahead > 0 {
		stats.Compare = compareWith(ctx, r, worktree, BranchName(base))
	}
	if stats.Ahead == 0 && stats.Behind == 0 {
		stats.MergeStatus = model.MergeUpToDate
		return stats, nil
	}
	var key mergeTreeKey
	if oids, oerr := r.git(ctx, worktree, "rev-parse", base+"^{commit}", "HEAD^{commit}"); oerr == nil {
		lines := strings.Split(strings.TrimSpace(oids), "\n")
		if len(lines) == 2 && lines[0] != "" && lines[1] != "" {
			key = mergeTreeKey{commonDir: commonDir, baseOID: lines[0], headOID: lines[1]}
			if cached, ok := lookupMergeTree(key); ok {
				stats.MergeStatus = cached
				return stats, nil
			}
		}
	}
	a, b := base, "HEAD"
	if key.baseOID != "" {
		a, b = key.baseOID, key.headOID
	}
	_, err = r.git(ctx, worktree, "merge-tree", "--write-tree", a, b)
	switch {
	case err == nil:
		stats.MergeStatus = model.MergeClean
	case exitCode(err) == 1 && ctx.Err() == nil:
		stats.MergeStatus = model.MergeConflicts
	default:
		return stats, err
	}
	if key.baseOID != "" {
		storeMergeTree(key, stats.MergeStatus)
	}
	return stats, nil
}

// gitPath is a path git printed in this OS's form: Git for Windows prints
// C:/x for C:\x.
func gitPath(p string) string { return filepath.FromSlash(p) }

// ListWorktrees lists the repo's worktrees, its main one first. A bare
// repo's own entry, which has no files to open, is left out, so with
// repo.git beside main/ and other trees, main/ comes first.
func ListWorktrees(ctx context.Context, repoRoot string) ([]Worktree, error) {
	out, err := git(ctx, repoRoot, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, err
	}
	var trees []Worktree
	var tree Worktree
	bare := false
	for _, field := range strings.Split(out, "\x00") {
		switch {
		case strings.HasPrefix(field, "worktree "):
			tree.Path = gitPath(strings.TrimPrefix(field, "worktree "))
		case strings.HasPrefix(field, "HEAD "):
			tree.Head = strings.TrimPrefix(field, "HEAD ")
		case strings.HasPrefix(field, "branch "):
			tree.Branch = strings.TrimPrefix(strings.TrimPrefix(field, "branch "), "refs/heads/")
		case field == "bare":
			bare = true
		case field == "" && tree.Path != "":
			if !bare {
				trees = append(trees, tree)
			}
			tree, bare = Worktree{}, false
		}
	}
	return trees, nil
}

// Slug is the folder name AddWorktree gives a worktree called name: name
// lowered to letters, digits and dashes.
func Slug(name string) string {
	return strings.Trim(workspaceSegment.ReplaceAllString(strings.ToLower(strings.TrimSpace(name)), "-"), "-")
}

// AddWorktree makes a worktree in <repoRoot>/.worktrees/<Slug(name)>,
// checked out as from says, and returns its path and branch. It first
// keeps .worktrees out of git status (see excludeWorktrees).
func AddWorktree(ctx context.Context, repoRoot, name string, from model.WorktreeFrom) (path, branch string, err error) {
	return AddSparseWorktree(ctx, repoRoot, name, from, nil)
}

// AddSparseWorktree is AddWorktree with optional git sparse-checkout patterns.
// When sparse is non-empty, the worktree is created without checking out the
// whole repository, configured with git sparse-checkout (cone mode when all
// patterns allow it, else no-cone mode), and then checked out.
func AddSparseWorktree(ctx context.Context, repoRoot, name string, from model.WorktreeFrom, sparse []string) (path, branch string, err error) {
	slug := Slug(name)
	if slug == "" {
		return "", "", fmt.Errorf("workspace name must contain a letter or digit")
	}
	if strings.HasPrefix(from.Ref, "-") {
		return "", "", fmt.Errorf("no branch %q", from.Ref)
	}
	path, err = filepath.Abs(filepath.Join(repoRoot, ".worktrees", slug))
	if err != nil {
		return "", "", err
	}
	// why: hasRef below would call a failed config read "no such branch".
	if _, err := Env(ctx, repoRoot, nil); err != nil {
		return "", "", err
	}
	var args []string
	record := "" // the branch a new branch starts from, recorded as fromKey
	switch from.Kind {
	case model.FromNew:
		base := from.Ref
		if q := Qualify(ctx, repoRoot, base); q != "" {
			base, record = q, q // why: a tag of the same name must not win over the branch
		}
		if base == "" {
			if base, err = defaultRef(ctx, repoRoot); err != nil {
				return "", "", err
			}
			if base == "" {
				return "", "", fmt.Errorf("repository has no default branch")
			}
		}
		// why: a branch tracking its base has an upstream, so create_pr would skip push -u.
		branch, args = slug, []string{"worktree", "add", "--no-track", "-b", slug, path, base}
	case model.FromBranch:
		if !hasRef(ctx, repoRoot, "refs/heads/"+from.Ref) {
			return "", "", fmt.Errorf("no local branch %q", from.Ref)
		}
		branch, args = from.Ref, []string{"worktree", "add", path, from.Ref}
	case model.FromRemote:
		branch = model.LocalOf(from.Ref)
		if branch == "" || !hasRef(ctx, repoRoot, "refs/remotes/"+from.Ref) {
			return "", "", fmt.Errorf("no remote branch %q", from.Ref)
		}
		args = []string{"worktree", "add", "--track", "-b", branch, path, "refs/remotes/" + from.Ref}
	case model.FromPR:
		if from.PR <= 0 {
			return "", "", fmt.Errorf("no pull request #%d", from.PR)
		}
		if !GitHub(ctx, repoRoot) {
			return "", "", errors.New("origin is not a GitHub repository")
		}
		branch = "pr-" + strconv.Itoa(from.PR)
		// Without a leading +, a pr-N with commits of its own refuses the update.
		if _, err := gitWith(ctx, repoRoot, quiet, "", "fetch", "--no-recurse-submodules", "--refmap=", "origin", fmt.Sprintf("pull/%d/head:refs/heads/%s", from.PR, branch)); err != nil {
			return "", "", err
		}
		args = []string{"worktree", "add", path, branch}
	default:
		return "", "", fmt.Errorf("unknown worktree kind %d", from.Kind)
	}
	if len(sparse) > 0 {
		args = slices.Insert(args, 2, "--no-checkout")
	}
	if err := excludeWorktrees(ctx, repoRoot); err != nil {
		return "", "", err
	}
	if _, err = git(ctx, repoRoot, args...); err != nil {
		return path, branch, err
	}
	if len(sparse) > 0 {
		if err = applySparseCheckout(ctx, path, sparse); err != nil {
			// Remove the unpopulated worktree and a fresh branch so a retry is not blocked.
			fresh := from.Kind == model.FromNew || from.Kind == model.FromRemote
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
			defer cancel()
			_ = RemoveWorktree(cleanup, repoRoot, path, fresh, true)
			return path, branch, err
		}
	}
	if record != "" {
		// why: the review view offers it as a base; a failed write only
		// leaves it out of that list, so the worktree stands.
		git(ctx, repoRoot, "config", "branch."+branch+"."+fromKey, record)
	}
	return path, branch, nil
}

// sparseConeMode reports whether every pattern can use git sparse-checkout's
// cone mode: plain folder paths with no leading slash, negation, wildcards or
// backslash escapes.
func sparseConeMode(patterns []string) bool {
	for _, p := range patterns {
		if strings.HasPrefix(p, "/") || strings.HasPrefix(p, "!") || strings.ContainsAny(p, "*?[]\\") {
			return false
		}
	}
	return true
}

func applySparseCheckout(ctx context.Context, worktree string, patterns []string) error {
	mode := "--no-cone"
	if sparseConeMode(patterns) {
		mode = "--cone"
	}
	args := append([]string{"sparse-checkout", "set", mode, "--"}, patterns...)
	if _, err := git(ctx, worktree, args...); err != nil {
		return err
	}
	if _, err := git(ctx, worktree, "checkout"); err != nil {
		return err
	}
	return nil
}

// excludeWorktrees adds /.worktrees/ to the repo's .git/info/exclude
// unless git ignores .worktrees already, so worktrees never show as
// untracked files. .gitignore is the user's and stays as it is.
func excludeWorktrees(ctx context.Context, repoRoot string) error {
	if _, err := git(ctx, repoRoot, "check-ignore", "-q", ".worktrees/"); err == nil {
		return nil
	} else if exitCode(err) != 1 || ctx.Err() != nil {
		return err
	}
	out, err := git(ctx, repoRoot, "rev-parse", "--git-path", "info/exclude")
	if err != nil {
		return err
	}
	path := strings.TrimSpace(out)
	if !filepath.IsAbs(path) {
		path = filepath.Join(repoRoot, path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	old, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	line := "/.worktrees/\n"
	if len(old) > 0 && old[len(old)-1] != '\n' {
		line = "\n" + line
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o644)
	if err != nil {
		return err
	}
	_, err = f.WriteString(line)
	return errors.Join(err, f.Close())
}

// hasRef reports whether ref, such as "refs/heads/main", exists.
func hasRef(ctx context.Context, dir, ref string) bool {
	_, err := git(ctx, dir, "rev-parse", "--verify", "--quiet", "--end-of-options", ref)
	return err == nil
}

// GitHub reports whether the repo's origin is on GitHub, so a pull request
// can be fetched from it. It reads the configured URL, before any
// url.<base>.insteadOf rewrite.
func GitHub(ctx context.Context, repoRoot string) bool {
	out, err := git(ctx, repoRoot, "config", "--get", "remote.origin.url")
	return err == nil && strings.Contains(strings.ToLower(out), "github.com")
}

// Refs is what a new worktree of a repo can start from.
type Refs struct {
	Default string   // the default branch, such as "origin/main"; "" for none
	Local   []string // local branches
	Remote  []string // remote branches, such as "origin/fix"
	GitHub  bool     // see GitHub
}

// ListRefs returns the repo's branches, in git's order.
func ListRefs(ctx context.Context, repoRoot string) (Refs, error) {
	var r Refs
	def, err := defaultRef(ctx, repoRoot)
	if err != nil {
		return r, err
	}
	r.Default = strings.TrimPrefix(strings.TrimPrefix(def, "refs/remotes/"), "refs/heads/")
	out, err := git(ctx, repoRoot, "for-each-ref", "--format=%(refname)", "refs/heads", "refs/remotes")
	if err != nil {
		return r, err
	}
	for _, ref := range strings.Fields(out) {
		if name, ok := strings.CutPrefix(ref, "refs/heads/"); ok {
			r.Local = append(r.Local, name)
		} else if name, ok := strings.CutPrefix(ref, "refs/remotes/"); ok && !strings.HasSuffix(name, "/HEAD") {
			r.Remote = append(r.Remote, name)
		}
	}
	r.GitHub = GitHub(ctx, repoRoot)
	return r, nil
}

// Status lists what git status shows in worktree: changed, staged and
// untracked paths, an untracked folder as one "dir/".
func Status(ctx context.Context, worktree string) ([]string, error) {
	out, err := gitWith(ctx, worktree, noLocks, "", "status", "--porcelain", "-z")
	if err != nil {
		return nil, err
	}
	var files []string
	fields := strings.Split(out, "\x00")
	for i := 0; i < len(fields); i++ {
		f := fields[i]
		if len(f) < 4 {
			continue
		}
		files = append(files, f[3:])
		if f[0] == 'R' || f[0] == 'C' { // the old path follows
			i++
		}
	}
	return files, nil
}

// Merged reports whether every commit of local branch is on the default
// branch, so git branch -d deletes it without losing work. Without a
// default branch nothing counts as merged.
func Merged(ctx context.Context, repoRoot, branch string) (bool, error) {
	base, err := defaultRef(ctx, repoRoot)
	if err != nil || base == "" {
		return false, err
	}
	_, err = git(ctx, repoRoot, "merge-base", "--is-ancestor", "refs/heads/"+branch, base)
	if err == nil {
		return true, nil
	}
	if exitCode(err) == 1 && ctx.Err() == nil {
		return false, nil
	}
	return false, err
}

// Prune drops git's records of worktrees whose folder is gone.
func Prune(ctx context.Context, repoRoot string) error {
	_, err := git(ctx, repoRoot, "worktree", "prune")
	return err
}

// Orphans lists the worktrees under <repoRoot>/.worktrees/ that used
// says no tab uses, with their last commit and whether they have changes.
func Orphans(ctx context.Context, repoRoot string, used func(path string) bool) ([]model.Orphan, error) {
	trees, err := ListWorktrees(ctx, repoRoot)
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(repoRoot, ".worktrees")
	var out []model.Orphan
	for _, t := range trees {
		if filepath.Dir(filepath.Clean(t.Path)) != dir || used(t.Path) {
			continue
		}
		o := model.Orphan{Root: repoRoot, Path: t.Path, Branch: t.Branch}
		if s, err := git(ctx, t.Path, "log", "-1", "--format=%ct"); err == nil {
			if sec, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64); err == nil {
				o.Committed = time.Unix(sec, 0)
			}
		}
		changed, err := Status(ctx, t.Path)
		o.Dirty = err != nil || len(changed) > 0 // unreadable counts as changed: delete asks to force
		out = append(out, o)
	}
	return out, nil
}

// ErrBranchKept wraps the error of a RemoveWorktree that removed the worktree
// but could not delete its branch, such as an unmerged one.
var ErrBranchKept = errors.New("worktree removed, branch kept")

// RemoveWorktree removes the worktree at path, and its branch when
// deleteBranch is set. Git refuses a worktree with changes, and an
// unmerged branch, unless force is set. Git never removes the main worktree.
func RemoveWorktree(ctx context.Context, repoRoot, path string, deleteBranch, force bool) error {
	if !filepath.IsAbs(path) {
		path = filepath.Join(repoRoot, path)
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	var branch string
	if deleteBranch {
		trees, err := ListWorktrees(ctx, repoRoot)
		if err != nil {
			return err
		}
		at, _ := os.Stat(path)
		for _, tree := range trees {
			// why: Git names a folder by its long name, path may hold an 8.3 short one.
			if fi, err := os.Stat(tree.Path); err == nil && at != nil && os.SameFile(fi, at) {
				branch = tree.Branch
				break
			}
		}
	}
	args := []string{"worktree", "remove"}
	if force {
		args = append(args, "--force")
	}
	args = append(args, "--", path)
	cmd := Command(ctx, repoRoot, args...)
	// why: without force git checks the folder with a git status run there, which
	// also reads that worktree's own config. A folder that is gone has none.
	if _, err := os.Stat(path); !force && !errors.Is(err, os.ErrNotExist) {
		env, err := Env(ctx, path, cmd.Env)
		if err != nil {
			return err
		}
		cmd.Env = env
	}
	if _, err := output(ctx, cmd, args); err != nil {
		return err
	}
	if branch != "" {
		del := "-d"
		if force {
			del = "-D"
		}
		if _, err := git(ctx, repoRoot, "branch", del, "--", branch); err != nil {
			return fmt.Errorf("%w: %w", ErrBranchKept, err)
		}
	}
	return nil
}

// compare is the web page to open a pull request against base for the
// branch at dir, when it is pushed to origin and origin is not on GitHub,
// where gh opens one; "" otherwise.
func compareWith(ctx context.Context, r runner, dir, base string) string {
	remote, err := r.git(ctx, dir, "config", "--get", "remote.origin.url")
	if remote = strings.TrimSpace(remote); err != nil || strings.Contains(strings.ToLower(remote), "github.com") {
		return ""
	}
	up, err := r.git(ctx, dir, "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{upstream}")
	head, ok := strings.CutPrefix(strings.TrimSpace(up), "origin/")
	if err != nil || !ok {
		return ""
	}
	return compareURL(remote, base, head)
}

// Adapted from forge (MIT): internal/land/land.go (compareURL)

// compareURL is the page comparing head with base on the host of remote,
// an http, ssh or scp-like URL: GitLab's /-/compare/, else the /compare/
// of GitHub-like hosts such as Gitea and Forgejo. A remote with no host,
// such as a path, has none.
func compareURL(remote, base, head string) string {
	s := strings.TrimSuffix(strings.TrimSuffix(remote, "/"), ".git")
	scheme, host, path := "https", "", ""
	if u, err := url.Parse(s); err == nil && u.Host != "" {
		host, path = u.Hostname(), u.Path // an ssh port is no web port
		if u.Scheme == "http" || u.Scheme == "https" {
			scheme, host = u.Scheme, u.Host
		}
	} else if h, p, ok := strings.Cut(s[strings.Index(s, "@")+1:], ":"); ok && len(h) > 1 && !strings.ContainsAny(h, `/\`) {
		host, path = h, "/"+strings.TrimPrefix(p, "/")
	}
	if host == "" {
		return ""
	}
	sep := "/compare/"
	if strings.Contains(strings.ToLower(host), "gitlab") {
		sep = "/-/compare/"
	}
	return scheme + "://" + host + path + sep + base + "..." + head
}

// BranchName is the branch a base ref names: "main" for
// "refs/remotes/origin/main" or "refs/heads/main".
func BranchName(ref string) string {
	return strings.TrimPrefix(strings.TrimPrefix(ref, "refs/remotes/origin/"), "refs/heads/")
}

var workspaceSegment = regexp.MustCompile(`[^a-z0-9]+`)

// defaultRef prefers origin's default branch, then main/master, then the current branch.
// Comparison uses the remote ref when available, as aide does.
func defaultRef(ctx context.Context, dir string) (string, error) {
	return defaultRefWith(ctx, runner{}, dir)
}

// ontoRefWith is the ref of branch onto, origin's before the local one, or
// "" when onto is "" or no such branch exists. onto may be qualified, as
// "origin/stack" or a full ref.
func ontoRefWith(ctx context.Context, r runner, dir, onto string) string {
	if onto == "" || strings.HasPrefix(onto, "-") {
		return ""
	}
	cands := []string{"refs/remotes/origin/" + onto, "refs/heads/" + onto, "refs/remotes/" + onto}
	if strings.HasPrefix(onto, "refs/") {
		cands = []string{onto}
	}
	for _, ref := range cands {
		if _, err := r.git(ctx, dir, "rev-parse", "--verify", "--quiet", ref); err == nil {
			return ref
		}
	}
	return ""
}

// OriginDefaultBranch returns the branch named by origin/HEAD, or "" if unknown.
func OriginDefaultBranch(ctx context.Context, dir string) string {
	return originDefaultBranchWith(ctx, runner{}, dir)
}

func originDefaultBranchWith(ctx context.Context, r runner, dir string) string {
	out, err := r.git(ctx, dir, "symbolic-ref", "--quiet", "--no-recurse", "refs/remotes/origin/HEAD")
	branch, ok := strings.CutPrefix(strings.TrimSpace(out), "refs/remotes/origin/")
	if err != nil || !ok || branch == "HEAD" {
		return ""
	}
	return branch
}

// Pushed reports whether the last observed origin branch contains local HEAD.
func Pushed(ctx context.Context, dir string) bool {
	return pushedWith(ctx, newRunner(ctx, dir), dir)
}

func pushedWith(ctx context.Context, r runner, dir string) bool {
	out, err := r.git(ctx, dir, "symbolic-ref", "--quiet", "HEAD")
	branch, ok := strings.CutPrefix(strings.TrimSpace(out), "refs/heads/")
	if err != nil || !ok || branch == "" || branch == "HEAD" {
		return false
	}
	_, err = r.git(ctx, dir, "merge-base", "--is-ancestor", "--", "HEAD", "refs/remotes/origin/"+branch)
	return err == nil
}

// localDefaultBranchWith resolves the repository's local default branch when
// origin/HEAD is absent: main or master first, then init.defaultBranch from
// git config when that branch exists, then commonDir's HEAD only for bare
// repositories. Returns "" when none apply so callers show "unknown".
func localDefaultBranchWith(ctx context.Context, r runner, dir, commonDir string) string {
	branchExists := func(name string) (bool, bool) {
		for _, ref := range []string{"refs/remotes/origin/" + name, "refs/heads/" + name} {
			if _, err := r.git(ctx, dir, "rev-parse", "--verify", "--quiet", ref); err == nil {
				return true, true
			} else if exitCode(err) != 1 || ctx.Err() != nil {
				return false, false
			}
		}
		return false, true
	}
	for _, name := range []string{"main", "master"} {
		found, ok := branchExists(name)
		if !ok {
			return ""
		}
		if found {
			return name
		}
	}
	if out, err := r.git(ctx, dir, "config", "--get", "init.defaultBranch"); err == nil {
		name := strings.TrimSpace(out)
		if name != "" && name != "HEAD" && !strings.HasPrefix(name, "-") {
			if found, ok := branchExists(name); ok && found {
				return name
			}
		}
	}
	if commonDir != "" {
		if bare, err := r.git(ctx, dir, "--git-dir="+commonDir, "rev-parse", "--is-bare-repository"); err == nil && strings.TrimSpace(bare) == "true" {
			out, err := r.git(ctx, dir, "--git-dir="+commonDir, "symbolic-ref", "--quiet", "HEAD")
			if err == nil {
				if ref := strings.TrimSpace(out); strings.HasPrefix(ref, "refs/heads/") {
					if _, verr := r.git(ctx, dir, "rev-parse", "--verify", "--quiet", ref); verr == nil {
						return BranchName(ref)
					}
				}
			}
		}
	}
	return ""
}

func defaultRefWith(ctx context.Context, r runner, dir string) (string, error) {
	out, err := r.git(ctx, dir, "symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD")
	if err != nil && (exitCode(err) != 1 || ctx.Err() != nil) {
		return "", err
	}
	names := []string{strings.TrimPrefix(strings.TrimSpace(out), "origin/"), "main", "master"}
	for _, name := range names {
		if name == "" {
			continue
		}
		for _, ref := range []string{"refs/remotes/origin/" + name, "refs/heads/" + name} {
			if _, err := r.git(ctx, dir, "rev-parse", "--verify", "--quiet", ref); err == nil {
				return ref, nil
			} else if exitCode(err) != 1 || ctx.Err() != nil {
				return "", err
			}
		}
	}
	out, err = r.git(ctx, dir, "symbolic-ref", "--quiet", "HEAD")
	if err != nil {
		if exitCode(err) == 1 && ctx.Err() == nil {
			return "", nil
		}
		return "", err
	}
	ref := strings.TrimSpace(out)
	if _, err := r.git(ctx, dir, "rev-parse", "--verify", "--quiet", ref); err != nil {
		if exitCode(err) == 1 && ctx.Err() == nil {
			return "", nil
		}
		return "", err
	}
	return ref, nil
}

// baseRef is base, or the default branch's ref when base is "".
func baseRef(ctx context.Context, dir, base string) (string, error) {
	if base != "" {
		if strings.HasPrefix(base, "-") {
			return "", fmt.Errorf("no branch %q", base)
		}
		return base, nil
	}
	return defaultRef(ctx, dir)
}

// ErrRevisionNotFound means Git could not resolve a revision to a commit.
var ErrRevisionNotFound = errors.New("no commit")

// Commit is the commit ref names in the repository at dir, the default
// branch's when ref is "".
func Commit(ctx context.Context, dir, ref string) (string, error) {
	base, err := baseRef(ctx, dir, ref)
	if err != nil {
		return "", err
	}
	if base == "" {
		return "", errors.New("repository has no default branch")
	}
	if q := Qualify(ctx, dir, base); q != "" {
		base = q // the same branch preference as AddWorktree, ahead of tags
	}
	out, err := git(ctx, dir, "rev-parse", "--verify", "--quiet", base+"^{commit}")
	if err != nil {
		if exitCode(err) == 1 {
			return "", fmt.Errorf("%w %q", ErrRevisionNotFound, ref)
		}
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// BaseRef is the ref worktree new --host pushes the commit of tab id's
// worktree to on the other machine.
func BaseRef(id string) string { return "refs/pitwall/base/" + id }

// DeleteRef deletes ref in the repository at dir, when it has it.
func DeleteRef(ctx context.Context, dir, ref string) error {
	_, err := git(ctx, dir, "update-ref", "-d", ref)
	return err
}

// Qualify is the full ref of the branch name names in the repository at
// dir: refs/heads/<name>, else refs/remotes/<name> for a remote branch
// such as "origin/fix", or name when it is a full ref already; "" when no
// branch has that name, as for a tag or a commit.
func Qualify(ctx context.Context, dir, name string) string {
	if name == "" || strings.HasPrefix(name, "-") {
		return ""
	}
	cands := []string{"refs/heads/" + name, "refs/remotes/" + name}
	if strings.HasPrefix(name, "refs/heads/") || strings.HasPrefix(name, "refs/remotes/") {
		cands = []string{name}
	}
	for _, ref := range cands {
		if hasRef(ctx, dir, ref) {
			return ref
		}
	}
	return ""
}

// CommonDir is the git common directory of the repository at dir, which
// all its worktrees share; "" outside a repository.
func CommonDir(ctx context.Context, dir string) string {
	out, err := git(ctx, dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// fromKey is the git config key under branch.<name> that AddWorktree
// records a new branch's --from in.
const fromKey = "pitwall-base"

// CreatedFrom is the full ref of the branch worktree's current branch was
// made from by pitwall worktree new --from, "" when pitwall did not record
// one or that branch is gone.
func CreatedFrom(ctx context.Context, worktree string) string {
	return Qualify(ctx, worktree, createdFromWith(ctx, runner{}, worktree))
}

// createdFromWith is the branch name pitwall recorded worktree's branch was
// made from, unresolved; "" for none.
func createdFromWith(ctx context.Context, r runner, worktree string) string {
	b, err := r.git(ctx, worktree, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		return ""
	}
	out, _ := r.git(ctx, worktree, "config", "--get", "branch."+strings.TrimSpace(b)+"."+fromKey)
	return strings.TrimSpace(out)
}

func git(ctx context.Context, dir string, args ...string) (string, error) {
	return (runner{}).git(ctx, dir, args...)
}

// gitWith is git with env added to the environment and stdin as input.
func gitWith(ctx context.Context, dir string, env []string, stdin string, args ...string) (string, error) {
	return (runner{}).gitWith(ctx, dir, env, stdin, args...)
}

// output is cmd's stdout, and its stderr in the error of a failed git args.
// It starts cmd with childproc.Start, so on Windows a cancel also ends the
// ssh or credential helper git started (B8).
func output(ctx context.Context, cmd *exec.Cmd, args []string) (string, error) {
	var out, stderr bytes.Buffer
	cmd.Stdout = &out
	if cmd.Stderr == nil {
		cmd.Stderr = &stderr
	}
	release, err := childproc.Start(cmd)
	if err == nil {
		err = cmd.Wait()
		release()
	}
	if err != nil {
		if ctx.Err() != nil {
			return out.String(), ctx.Err()
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			exit.Stderr = stderr.Bytes()
			return out.String(), fmt.Errorf("git %s: %s: %w", strings.Join(args, " "), strings.TrimSpace(stderr.String()), err)
		}
	}
	return out.String(), err
}

func exitCode(err error) int {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode()
	}
	return -1
}

// FileStat is one file's change from the default branch's merge base,
// counting commits and uncommitted work, like Stats.
type FileStat struct {
	Path     string // relative to the repo root
	Add, Del int    // both 0 for a binary file
	Status   byte   // 'A' added, 'M' modified, 'D' deleted, 'R' renamed, '?' untracked
}

// Files returns the per-file changes behind Stats' totals, and the base
// ref they are against, as Stats' Base. Untracked files come last, Status '?',
// with Add their line count when the file is regular (not followed through
// a symlink), not binary and at most 1 MiB, else 0; Stats leaves them out,
// so the other files' totals are Stats'.
func Files(ctx context.Context, worktree string) (base string, files []FileStat, err error) {
	base, err = defaultRef(ctx, worktree)
	if err != nil || base == "" {
		return "", nil, err
	}
	root, ok := RepoRoot(ctx, worktree)
	if !ok {
		return "", nil, notRepo(ctx, worktree)
	}
	mb, err := mergeBase(ctx, root, base)
	if err != nil {
		return "", nil, err
	}
	if files, err = numstat(ctx, root, mb); err != nil {
		return "", nil, err
	}
	out, err := git(ctx, root, "diff", "--name-status", "-z", mb, "--")
	if err != nil {
		return "", nil, err
	}
	status := map[string]byte{}
	fields := strings.Split(out, "\x00")
	for i := 0; i+1 < len(fields); i += 2 {
		st := fields[i]
		if st == "" {
			break
		}
		if st[0] == 'R' || st[0] == 'C' { // old path, then new path
			i++
		}
		if i+1 < len(fields) {
			status[fields[i+1]] = st[0]
		}
	}
	for i := range files {
		switch st := status[files[i].Path]; st {
		case 'A', 'D', 'R':
			files[i].Status = st
		default:
			files[i].Status = 'M'
		}
	}
	out, err = git(ctx, root, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return "", nil, err
	}
	for _, path := range strings.Split(out, "\x00") {
		if path == "" {
			continue
		}
		if err := ctx.Err(); err != nil {
			return "", nil, err
		}
		files = append(files, FileStat{Path: path, Add: countLines(filepath.Join(root, path)), Status: '?'})
	}
	return base, files, nil
}

func mergeBase(ctx context.Context, dir, ref string) (string, error) {
	return mergeBaseWith(ctx, runner{}, dir, ref)
}

func mergeBaseWith(ctx context.Context, r runner, dir, ref string) (string, error) {
	out, err := r.git(ctx, dir, "merge-base", ref, "HEAD")
	return strings.TrimSpace(out), err
}

// numstat is the line counts per file from rev to the work tree, by final
// path, in path order. A binary file counts 0.
func numstat(ctx context.Context, dir, rev string) ([]FileStat, error) {
	return numstatWith(ctx, runner{}, dir, rev)
}

func numstatWith(ctx context.Context, r runner, dir, rev string) ([]FileStat, error) {
	out, err := r.git(ctx, dir, "diff", "--numstat", "-z", rev, "--")
	if err != nil {
		return nil, err
	}
	return parseNumstat(out)
}

func parseNumstat(out string) ([]FileStat, error) {
	var files []FileStat
	var err error
	fields := strings.Split(out, "\x00")
	for i := 0; i < len(fields); i++ {
		counts := strings.SplitN(fields[i], "\t", 3)
		if len(counts) < 3 {
			continue
		}
		f := FileStat{Path: counts[2]}
		if f.Path == "" && i+2 < len(fields) { // a rename: old and new path follow
			f.Path = fields[i+2]
			i += 2
		}
		if counts[0] != "-" {
			if f.Add, err = strconv.Atoi(counts[0]); err != nil {
				return nil, err
			}
			if f.Del, err = strconv.Atoi(counts[1]); err != nil {
				return nil, err
			}
		}
		files = append(files, f)
	}
	slices.SortFunc(files, func(a, b FileStat) int { return strings.Compare(a.Path, b.Path) })
	return files, nil
}

// maxCount is the largest untracked file whose lines Files counts.
const maxCount = 1 << 20

// countLines is the line count of a regular text file of at most maxCount
// bytes, not followed through a symlink; 0 for anything else.
func countLines(path string) int {
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > maxCount {
		return 0
	}
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxCount+1))
	if err != nil || len(b) == 0 || len(b) > maxCount || bytes.IndexByte(b, 0) >= 0 {
		return 0
	}
	n := bytes.Count(b, []byte("\n"))
	if b[len(b)-1] != '\n' {
		n++
	}
	return n
}

// Changes is what a worktree's branch changed since its merge base with the
// default branch, by final path relative to the repo root, for the conflict
// radar.
type Changes struct {
	Common      string   // the git directory the repository's worktrees share
	Root        string   // the worktree's top level
	Head        string   // HEAD's commit
	Committed   []string // from the merge base to HEAD
	Uncommitted []string // from HEAD to the work tree: staged, unstaged and untracked
}

// Changed returns worktree's Changes. A repository without a default
// branch has Common, Root and Head but no files.
func Changed(ctx context.Context, worktree string) (Changes, error) {
	var c Changes
	r := newRunner(ctx, worktree)
	out, err := r.git(ctx, worktree, "rev-parse", "--path-format=absolute", "--git-common-dir", "--show-toplevel", "HEAD")
	if err != nil {
		return c, err
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != 3 {
		return c, fmt.Errorf("git rev-parse: unexpected output %q", out)
	}
	c.Common, c.Root, c.Head = lines[0], lines[1], lines[2]
	base, err := defaultRefWith(ctx, r, c.Root)
	if err != nil || base == "" {
		return c, err
	}
	mb, err := mergeBaseWith(ctx, r, c.Root, base)
	if err != nil {
		return c, err
	}
	if c.Committed, err = namesWith(ctx, r, c.Root, "diff", "--name-only", "-z", mb, "HEAD", "--"); err != nil {
		return c, err
	}
	if c.Uncommitted, err = namesWith(ctx, r, c.Root, "diff", "--name-only", "-z", "HEAD", "--"); err != nil {
		return c, err
	}
	untracked, err := namesWith(ctx, r, c.Root, "ls-files", "--others", "--exclude-standard", "-z")
	c.Uncommitted = append(c.Uncommitted, untracked...)
	return c, err
}

// names is the NUL-separated paths git prints for args.
func names(ctx context.Context, dir string, args ...string) ([]string, error) {
	return namesWith(ctx, runner{}, dir, args...)
}

func namesWith(ctx context.Context, r runner, dir string, args ...string) ([]string, error) {
	out, err := r.git(ctx, dir, args...)
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, p := range strings.Split(out, "\x00") {
		if p != "" {
			paths = append(paths, p)
		}
	}
	return paths, nil
}

// Conflicts is the files that merging commits a and b of the repository at
// dir would leave in conflict, none when they merge cleanly. Nothing is
// written to the work tree or the index.
func Conflicts(ctx context.Context, dir, a, b string) ([]string, error) {
	out, err := git(ctx, dir, "merge-tree", "--write-tree", "--name-only", "--no-messages", "-z", a, b)
	switch {
	case err == nil:
		return nil, nil
	case exitCode(err) != 1 || ctx.Err() != nil:
		return nil, err
	}
	// The merged tree, then each conflicted path once, then an empty field.
	fields := strings.Split(out, "\x00")
	var files []string
	for _, f := range fields[1:] {
		if f == "" {
			break
		}
		if !slices.Contains(files, f) {
			files = append(files, f)
		}
	}
	return files, nil
}

// Patch is the change Files lists, as text: the diff from the merge base
// with Base to the work tree, and the untracked files, which a diff leaves
// out, by path.
type Patch struct {
	Base, Root string // the default branch's ref and the repository's top level
	Diff       []byte // git diff with a/ and b/ prefixes, renames found, every line as context
	Untracked  []string
}

// fullContext is the context Diff asks for: enough to have every
// unchanged line of a file in one hunk, so the review view can unfold it.
const fullContext = 100000

// Diff returns worktree's Patch from its merge base with base, the
// default branch when base is "". The user's config cannot change its
// format: no color, external diff or textconv, the usual prefixes.
func Diff(ctx context.Context, worktree, base string) (Patch, error) {
	var p Patch
	base, err := baseRef(ctx, worktree, base)
	if err != nil || base == "" {
		return p, err
	}
	root, ok := RepoRoot(ctx, worktree)
	if !ok {
		return p, notRepo(ctx, worktree)
	}
	mb, err := mergeBase(ctx, root, base)
	if err != nil {
		return p, err
	}
	out, err := git(ctx, root, "-c", "core.quotePath=true", "diff", "--no-color", "--no-ext-diff", "--no-textconv",
		"--src-prefix=a/", "--dst-prefix=b/", "-M", fmt.Sprintf("--unified=%d", fullContext), mb, "--")
	if err != nil {
		return p, err
	}
	p.Base, p.Root, p.Diff = base, root, []byte(out)
	p.Untracked, err = untracked(ctx, root)
	return p, err
}

// ReadUntracked is the content of the untracked file path under root, and
// false when it is not a regular file of at most 1 MiB, the limit Files
// counts lines up to.
func ReadUntracked(root, path string) ([]byte, bool) {
	full := filepath.Join(root, path)
	fi, err := os.Lstat(full)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > maxCount {
		return nil, false
	}
	b, err := os.ReadFile(full)
	return b, err == nil && len(b) <= maxCount
}

// Discard puts paths in worktree back as they are at the merge base with
// base, the default branch when base is "", in the index and the work
// tree, which removes a file the merge base does not have. Untracked paths
// are deleted instead.
func Discard(ctx context.Context, worktree, base string, paths []string, untracked bool) error {
	root, ok := RepoRoot(ctx, worktree)
	if !ok {
		return notRepo(ctx, worktree)
	}
	if untracked {
		for _, p := range paths {
			if !filepath.IsLocal(p) {
				return fmt.Errorf("%q is outside the repository", p)
			}
			if err := os.Remove(filepath.Join(root, p)); err != nil {
				return err
			}
		}
		return nil
	}
	if err := refuseRepoFilter(ctx, root); err != nil {
		return err
	}
	base, err := baseRef(ctx, root, base)
	if err != nil {
		return err
	}
	if base == "" {
		return errors.New("repository has no default branch")
	}
	mb, err := mergeBase(ctx, root, base)
	if err != nil {
		return err
	}
	_, err = git(ctx, root, append([]string{"restore", "--source=" + mb, "--staged", "--worktree", "--"}, paths...)...)
	return err
}
