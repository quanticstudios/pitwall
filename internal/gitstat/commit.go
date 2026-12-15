package gitstat

// Git writes for the web protocol's git commands (docs/web-protocol.md, Git).
// Every one runs through Command, so no repository hook, filter or program
// runs, and none takes a flag from the caller: a branch name or a path is
// always data.

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// WorkStatus is git status of a work tree, for gitStatus.
type WorkStatus struct {
	Root     string       `json:"root"`
	Branch   string       `json:"branch"` // "" when detached or before the first commit's branch exists
	Detached bool         `json:"detached"`
	Head     string       `json:"head"`               // "" before the first commit
	Upstream string       `json:"upstream,omitempty"` // such as "origin/fix"
	Ahead    int          `json:"ahead"`
	Behind   int          `json:"behind"`
	Remote   string       `json:"remote,omitempty"`    // the remote a push goes to
	PushURL  string       `json:"remoteUrl,omitempty"` // its push URL, without user info
	Default  string       `json:"defaultBranch,omitempty"`
	Files    []StatusFile `json:"files"`
	// Hooks are the repository's hooks pitwall skips: it never runs them.
	Hooks []string `json:"hooks"`
}

// StatusFile is one path git status reports. Index and Work are git's
// porcelain letters for the index and the work tree: M, A, D, R, C, T, U,
// "." for unchanged, "?" for untracked.
type StatusFile struct {
	Path  string `json:"path"`
	From  string `json:"from,omitempty"` // a rename's or copy's old path
	Index string `json:"index"`
	Work  string `json:"worktree"`
}

// ReadStatus is worktree's WorkStatus.
func ReadStatus(ctx context.Context, worktree string) (WorkStatus, error) {
	s := WorkStatus{Files: []StatusFile{}, Hooks: []string{}}
	root, ok := RepoRoot(ctx, worktree)
	if !ok {
		return s, notRepo(ctx, worktree)
	}
	r := newRunner(ctx, root)
	out, err := r.git(ctx, root, "status", "--porcelain=v2", "--branch", "-z")
	if err != nil {
		return s, err
	}
	s.Root = root
	fields := strings.Split(out, "\x00")
	for i := 0; i < len(fields); i++ {
		f := fields[i]
		switch {
		case strings.HasPrefix(f, "# branch.oid "):
			if oid := strings.TrimPrefix(f, "# branch.oid "); oid != "(initial)" {
				s.Head = oid
			}
		case strings.HasPrefix(f, "# branch.head "):
			s.Branch = strings.TrimPrefix(f, "# branch.head ")
			if s.Branch == "(detached)" {
				s.Branch, s.Detached = "", true
			}
		case strings.HasPrefix(f, "# branch.upstream "):
			s.Upstream = strings.TrimPrefix(f, "# branch.upstream ")
		case strings.HasPrefix(f, "# branch.ab "):
			fmt.Sscanf(strings.TrimPrefix(f, "# branch.ab "), "+%d -%d", &s.Ahead, &s.Behind)
		case strings.HasPrefix(f, "? "):
			s.Files = append(s.Files, StatusFile{Path: f[2:], Index: "?", Work: "?"})
		case strings.HasPrefix(f, "1 "), strings.HasPrefix(f, "u "):
			// 1 XY sub mH mI mW hH hI path; u XY sub m1 m2 m3 mW h1 h2 h3 path
			n := 9
			if f[0] == 'u' {
				n = 11
			}
			if p := strings.SplitN(f, " ", n); len(p) == n {
				s.Files = append(s.Files, StatusFile{Path: p[n-1], Index: p[1][:1], Work: p[1][1:]})
			}
		case strings.HasPrefix(f, "2 "):
			// 2 XY sub mH mI mW hH hI Xscore path, then the old path
			if p := strings.SplitN(f, " ", 10); len(p) == 10 && i+1 < len(fields) {
				i++
				s.Files = append(s.Files, StatusFile{Path: p[9], From: fields[i], Index: p[1][:1], Work: p[1][1:]})
			}
		}
	}
	s.Remote = pushRemote(ctx, r, root, s.Branch)
	if u, err := r.git(ctx, root, "remote", "get-url", "--push", "--", s.Remote); err == nil {
		s.PushURL = RedactURL(strings.TrimSpace(u))
	}
	if ref, err := defaultRefWith(ctx, r, root); err == nil {
		s.Default = BranchName(ref)
	}
	s.Hooks = repoHooks(ctx, r, root)
	return s, nil
}

// pushRemote is the remote branch's upstream names, or origin.
func pushRemote(ctx context.Context, r runner, dir, branch string) string {
	if branch != "" {
		if out, err := r.git(ctx, dir, "config", "--get", "branch."+branch+".remote"); err == nil {
			if name := strings.TrimSpace(out); name != "" && name != "." && !strings.HasPrefix(name, "-") {
				return name
			}
		}
	}
	return "origin"
}

// RedactURL drops a URL's user info, which can hold a token.
func RedactURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.User == nil {
		return raw
	}
	u.User = nil
	return u.String()
}

// repoHooks lists the executable hooks in the repository's hooks folder.
// shortcut: reads only <common dir>/hooks, not a core.hooksPath the repository sets; read that too if a client asks.
func repoHooks(ctx context.Context, r runner, dir string) []string {
	out := []string{}
	common, err := r.git(ctx, dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return out
	}
	entries, _ := os.ReadDir(filepath.Join(strings.TrimSpace(common), "hooks"))
	for _, e := range entries {
		info, err := e.Info()
		if err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0 && !strings.HasSuffix(e.Name(), ".sample") {
			out = append(out, e.Name())
		}
	}
	return out
}

// checkBranch refuses a name git would read as a flag or that is no
// valid branch name.
func checkBranch(ctx context.Context, dir, name string) error {
	if name == "" || strings.HasPrefix(name, "-") {
		return fmt.Errorf("%q is not a branch name", name)
	}
	if _, err := git(ctx, dir, "check-ref-format", "--branch", name); err != nil {
		return fmt.Errorf("%q is not a branch name", name)
	}
	return nil
}

// expectBranch refuses when the checkout at root is not on branch.
func expectBranch(ctx context.Context, r runner, root, branch string) error {
	out, err := r.git(ctx, root, "symbolic-ref", "--quiet", "--short", "HEAD")
	if got := strings.TrimSpace(out); err != nil || got != branch {
		return fmt.Errorf("the checkout is on %q, not %q", got, branch)
	}
	return nil
}

// root is worktree's repository top level, with a repository filter
// refused when write is set: the command writes the work tree or index.
func root(ctx context.Context, worktree string, write bool) (string, error) {
	root, ok := RepoRoot(ctx, worktree)
	if !ok {
		return "", notRepo(ctx, worktree)
	}
	if write {
		if err := refuseRepoFilter(ctx, root); err != nil {
			return "", err
		}
	}
	return root, nil
}

// SwitchBranch checks out branch in worktree; with create it makes it
// first, from base, or from HEAD when base is "". git refuses when local
// changes would be lost.
func SwitchBranch(ctx context.Context, worktree, branch, base string, create bool) error {
	root, err := root(ctx, worktree, true)
	if err != nil {
		return err
	}
	if err := checkBranch(ctx, root, branch); err != nil {
		return err
	}
	if !create {
		_, err = git(ctx, root, "switch", "--no-guess", branch)
		if err != nil && hasRef(ctx, root, "refs/remotes/origin/"+branch) && !hasRef(ctx, root, "refs/heads/"+branch) {
			_, err = git(ctx, root, "switch", "--track", "origin/"+branch)
		}
		return err
	}
	args := []string{"switch", "--no-track", "-c", branch}
	if base != "" {
		if strings.HasPrefix(base, "-") || !hasRef(ctx, root, base) {
			return fmt.Errorf("no branch or commit %q", base)
		}
		args = append(args, base)
	}
	_, err = git(ctx, root, args...)
	return err
}

// CheckPaths refuses a path that is not relative and inside root, or that
// passes through a symbolic link to a folder.
func CheckPaths(root string, paths []string) error {
	for _, p := range paths {
		local := filepath.FromSlash(p)
		if p == "" || !filepath.IsLocal(local) {
			return fmt.Errorf("%q is not a path inside the repository", p)
		}
		dir := filepath.Dir(filepath.Join(root, local))
		real, err := filepath.EvalSymlinks(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue // a deleted folder's file: git stages it as gone
		}
		realRoot, rerr := filepath.EvalSymlinks(root)
		if err != nil || rerr != nil || real != realRoot && !strings.HasPrefix(real, realRoot+string(filepath.Separator)) {
			return fmt.Errorf("%q is outside the repository", p)
		}
	}
	return nil
}

// CommitPaths commits in worktree, which must be on branch: with paths,
// those paths as they are on disk and nothing else staged; without, what
// is staged. It returns the new commit.
func CommitPaths(ctx context.Context, worktree, branch, message string, paths []string) (string, error) {
	root, err := root(ctx, worktree, true)
	if err != nil {
		return "", err
	}
	r := newRunner(ctx, root)
	if err := expectBranch(ctx, r, root, branch); err != nil {
		return "", err
	}
	args := []string{"commit", "--file=-"}
	if len(paths) > 0 {
		if err := CheckPaths(root, paths); err != nil {
			return "", err
		}
		if err := StageFiles(ctx, root, paths, false); err != nil {
			return "", err
		}
		args = append([]string{"--literal-pathspecs"}, append(args, append([]string{"--only", "--"}, paths...)...)...)
	}
	if _, err := r.gitWith(ctx, root, nil, message, args...); err != nil {
		return "", err
	}
	head, err := r.git(ctx, root, "rev-parse", "HEAD")
	return strings.TrimSpace(head), err
}

// PushOptions pin what Push pushes: the branch the checkout must be on,
// and when set the remote's push URL (as ReadStatus shows it) and HEAD.
type PushOptions struct {
	Branch, URL, Head string
}

// Push pushes worktree's branch to the branch of the same name on its
// remote, and makes that its upstream. It never forces, and refuses the
// repository's default branch.
func Push(ctx context.Context, worktree string, o PushOptions) error {
	root, err := root(ctx, worktree, false)
	if err != nil {
		return err
	}
	r := newRunner(ctx, root)
	if err := expectBranch(ctx, r, root, o.Branch); err != nil {
		return err
	}
	if ref, err := defaultRefWith(ctx, r, root); err != nil || ref == "" || BranchName(ref) == o.Branch ||
		slices.Contains([]string{"main", "master", OriginDefaultBranch(ctx, root)}, o.Branch) {
		return fmt.Errorf("pitwall does not push the default branch %q: push a branch and open a pull request", o.Branch)
	}
	remote := pushRemote(ctx, r, root, o.Branch)
	if out, err := r.git(ctx, root, "symbolic-ref", "--quiet", "--short", "refs/remotes/"+remote+"/HEAD"); err == nil && strings.TrimPrefix(strings.TrimSpace(out), remote+"/") == o.Branch {
		return fmt.Errorf("pitwall does not push %s's default branch %q: push a branch and open a pull request", remote, o.Branch)
	}
	// why: branch.<name>.remote may hold a bare URL; push only to a remote gitStatus can show.
	u, err := r.git(ctx, root, "remote", "get-url", "--push", "--", remote)
	if err != nil {
		return fmt.Errorf("%s is not a remote of this repository", remote)
	}
	if o.URL != "" && RedactURL(strings.TrimSpace(u)) != o.URL {
		return fmt.Errorf("remote %s does not push to %s", remote, o.URL)
	}
	if o.Head != "" {
		head, err := r.git(ctx, root, "rev-parse", "HEAD")
		if err != nil || strings.TrimSpace(head) != o.Head {
			return fmt.Errorf("HEAD is not %s", o.Head)
		}
	}
	// why: an explicit refspec without +, so neither push.default, a
	// remote's push refspec nor its mirror setting can force or widen it.
	_, err = r.git(ctx, root, "push", "--set-upstream", "--", remote, "HEAD:refs/heads/"+o.Branch)
	return err
}

// Pull fast-forwards worktree's branch to its upstream; it never merges or
// rebases.
func Pull(ctx context.Context, worktree, branch string) error {
	root, err := root(ctx, worktree, true)
	if err != nil {
		return err
	}
	r := newRunner(ctx, root)
	if err := expectBranch(ctx, r, root, branch); err != nil {
		return err
	}
	if _, err := r.git(ctx, root, "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{upstream}"); err != nil {
		return fmt.Errorf("%s has no upstream: push it first", branch)
	}
	_, err = r.git(ctx, root, "pull", "--ff-only", "--no-rebase")
	return err
}

// Init makes dir a git repository; it refuses one inside a repository.
func Init(ctx context.Context, dir string) error {
	if root, ok := RepoRoot(ctx, dir); ok {
		return fmt.Errorf("%s is already in the repository at %s", dir, root)
	}
	_, err := git(ctx, dir, "init")
	return err
}

// RefPage is refs filtered by query (any case) and cut to limit from
// offset, local branches first; next is the offset of the page after, -1
// for none.
func RefPage(refs Refs, query string, offset, limit int) (page []Ref, next int) {
	var all []Ref
	q := strings.ToLower(query)
	for i, list := range [][]string{refs.Local, refs.Remote} {
		for _, name := range list {
			if strings.Contains(strings.ToLower(name), q) {
				all = append(all, Ref{Name: name, Remote: i == 1})
			}
		}
	}
	if offset >= len(all) {
		return []Ref{}, -1
	}
	end := min(offset+limit, len(all))
	next = -1
	if end < len(all) {
		next = end
	}
	return all[offset:end], next
}

// Ref is a branch on a RefPage.
type Ref struct {
	Name   string `json:"name"`
	Remote bool   `json:"remote"`
}
