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

// checkKey carries WithCheck's function.
type checkKey struct{}

// WithCheck makes each write of this file run under ctx ask check first,
// with the exact command line it runs: "git" and its args. An error from
// check stops the write before git starts, and comes back as it is.
func WithCheck(ctx context.Context, check func(argv []string) error) context.Context {
	return context.WithValue(ctx, checkKey{}, check)
}

// quiet keeps a git that reaches a remote from asking anyone anything: no
// askpass program, from the environment or config, and no credential
// manager's window. The daemon has no terminal, so ssh has none to ask on.
var quiet = []string{"GIT_ASKPASS=", "SSH_ASKPASS_REQUIRE=never", "GCM_INTERACTIVE=never"}

// write runs git args in dir as a write: WithCheck's check first, with
// pathspecs read as literal names and no prompt.
func (r runner) write(ctx context.Context, dir, stdin string, args ...string) (string, error) {
	if err := allowed(ctx, args); err != nil {
		return "", err
	}
	return r.gitWith(ctx, dir, append([]string{"GIT_LITERAL_PATHSPECS=1"}, quiet...), stdin, args...)
}

// allowed is WithCheck's answer for git args under ctx, nil with no check.
func allowed(ctx context.Context, args []string) error {
	if check, _ := ctx.Value(checkKey{}).(func([]string) error); check != nil {
		return check(append([]string{"git"}, args...))
	}
	return nil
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
	r := runner{}
	if !create {
		args := []string{"switch", "--no-guess", "--end-of-options", branch}
		if !hasRef(ctx, root, "refs/heads/"+branch) && hasRef(ctx, root, "refs/remotes/origin/"+branch) {
			args = []string{"switch", "--track", "--end-of-options", "origin/" + branch}
		}
		_, err = r.write(ctx, root, "", args...)
		return err
	}
	args := []string{"switch", "--no-track", "-c", branch, "--end-of-options"}
	if base != "" {
		if strings.HasPrefix(base, "-") || !hasRef(ctx, root, base) {
			return fmt.Errorf("no branch or commit %q", base)
		}
		args = append(args, base)
	}
	_, err = r.write(ctx, root, "", args...)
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

// ErrInvalid wraps a request CommitPaths refuses before it writes
// anything: a blank message, or a path that is not one file git can commit.
var ErrInvalid = errors.New("invalid")

// CommitPaths commits in worktree, which must be on branch: with paths,
// those files as they are on disk and nothing else staged; without, what
// is staged. It returns the new commit. Each path must name one file the
// index has, outside a sparse checkout's skipped files, or one new file
// git would add. git commits them from an index of its own (--only) and
// changes the real one only once the commit is made; a new file joins the
// index first as intent-to-add, and a refused commit takes it out again.
func CommitPaths(ctx context.Context, worktree, branch, message string, paths []string) (string, error) {
	if strings.TrimSpace(message) == "" {
		return "", fmt.Errorf("%w: the commit message is empty", ErrInvalid)
	}
	root, err := root(ctx, worktree, true)
	if err != nil {
		return "", err
	}
	r := newRunner(ctx, root)
	if err := expectBranch(ctx, r, root, branch); err != nil {
		return "", err
	}
	args := []string{"commit", "--file=-"}
	var fresh []string
	if len(paths) > 0 {
		if err := CheckPaths(root, paths); err != nil {
			return "", fmt.Errorf("%w: %v", ErrInvalid, err)
		}
		args = append(append(args, "--only", "--"), paths...)
		// why: a commit the guard refuses must not mark anything first.
		if err := allowed(ctx, args); err != nil {
			return "", err
		}
		if fresh, err = newFiles(ctx, r, root, paths); err != nil {
			return "", err
		}
		if len(fresh) > 0 {
			if _, err := r.write(ctx, root, "", append([]string{"add", "--intent-to-add", "--"}, fresh...)...); err != nil {
				return "", err
			}
		}
	}
	if _, err := r.write(ctx, root, message, args...); err != nil {
		return "", unmark(ctx, r, root, fresh, err)
	}
	head, err := r.git(ctx, root, "rev-parse", "HEAD")
	return strings.TrimSpace(head), err
}

// newFiles checks that each path is one file the index has, not skipped
// by a sparse checkout, or one untracked file git would add, and returns
// the untracked ones.
func newFiles(ctx context.Context, r runner, root string, paths []string) ([]string, error) {
	literal := []string{"GIT_LITERAL_PATHSPECS=1"}
	out, err := r.gitWith(ctx, root, literal, "", append([]string{"ls-files", "-z", "-t", "--"}, paths...)...)
	if err != nil {
		return nil, err
	}
	tags := map[string][]string{}
	for _, e := range strings.Split(strings.TrimSuffix(out, "\x00"), "\x00") {
		if tag, path, ok := strings.Cut(e, " "); ok {
			tags[path] = append(tags[path], tag)
		}
	}
	others, err := r.gitWith(ctx, root, literal, "", append([]string{"ls-files", "-z", "--others", "--exclude-standard", "--"}, paths...)...)
	if err != nil {
		return nil, err
	}
	untracked := strings.Split(others, "\x00")
	var fresh []string
	for _, p := range paths {
		for path := range tags {
			if strings.HasPrefix(path, p+"/") {
				return nil, fmt.Errorf("%w: %q is a folder; name its files", ErrInvalid, p)
			}
		}
		switch t := tags[p]; {
		case len(t) > 1:
			return nil, fmt.Errorf("%w: %q has more than one index entry (a merge conflict)", ErrInvalid, p)
		case len(t) == 1 && t[0] == "S":
			return nil, fmt.Errorf("%w: %q is outside the sparse checkout", ErrInvalid, p)
		case len(t) == 1:
		case slices.Contains(untracked, p):
			fresh = append(fresh, p)
		default:
			return nil, fmt.Errorf("%w: %q is not a file git tracks or would add", ErrInvalid, p)
		}
	}
	return fresh, nil
}

// unmark takes back out of the index the new files CommitPaths marked
// intent-to-add, those still so, after the commit failed with err.
func unmark(ctx context.Context, r runner, root string, fresh []string, err error) error {
	if len(fresh) == 0 {
		return err
	}
	out, serr := r.gitWith(ctx, root, []string{"GIT_LITERAL_PATHSPECS=1"}, "", append([]string{"status", "--porcelain", "-z", "--untracked-files=no", "--"}, fresh...)...)
	if serr != nil {
		return fmt.Errorf("%w; %s stay intent-to-add: %v", err, strings.Join(fresh, ", "), serr)
	}
	var still []string
	for _, e := range strings.Split(out, "\x00") {
		if p, ok := strings.CutPrefix(e, " A "); ok && slices.Contains(fresh, p) {
			still = append(still, p)
		}
	}
	// shortcut: a git add of the same file between status and restore is undone too; a lock-held check needs git's own support.
	if len(still) > 0 {
		if _, rerr := r.write(ctx, root, "", append([]string{"restore", "--staged", "--"}, still...)...); rerr != nil {
			return fmt.Errorf("%w; %s stay intent-to-add: %v", err, strings.Join(still, ", "), rerr)
		}
	}
	return err
}

// PushOptions pin what Push pushes: the branch the checkout must be on,
// and when set the remote's push URL (as ReadStatus shows it) and HEAD.
type PushOptions struct {
	Branch, URL, Head string
}

// Push pushes worktree's branch to the branch of the same name on its
// remote, and makes that its upstream. It never forces, and refuses the
// default branch of the repository it pushes to, which it asks that
// repository for: it does not push when it cannot tell, nor to a remote
// with more than one push URL.
func Push(ctx context.Context, worktree string, o PushOptions) error {
	root, err := root(ctx, worktree, false)
	if err != nil {
		return err
	}
	r := newRunner(ctx, root)
	if err := expectBranch(ctx, r, root, o.Branch); err != nil {
		return err
	}
	remote := pushRemote(ctx, r, root, o.Branch)
	// why: branch.<name>.remote may hold a bare URL; push only to a remote gitStatus can show.
	out, err := r.git(ctx, root, "remote", "get-url", "--push", "--all", "--", remote)
	if err != nil {
		return fmt.Errorf("%s is not a remote of this repository", remote)
	}
	u := strings.TrimSpace(out)
	// why: git pushes to every push URL, and only one's default branch is checked.
	if strings.Contains(u, "\n") {
		return fmt.Errorf("remote %s has more than one push URL: pitwall pushes to one", remote)
	}
	if o.URL != "" && RedactURL(u) != o.URL {
		return fmt.Errorf("remote %s does not push to %s", remote, o.URL)
	}
	live, err := liveDefault(ctx, r, root, u)
	if err != nil {
		return fmt.Errorf("pitwall cannot tell the default branch of %s, so it does not push: %w", RedactURL(u), err)
	}
	// why: the local remote HEADs can be stale or missing; the live answer decides, they only add refusals.
	defaults := []string{"main", "master", live, OriginDefaultBranch(ctx, root)}
	if ref, err := defaultRefWith(ctx, r, root); err == nil {
		defaults = append(defaults, BranchName(ref))
	}
	if out, err := r.git(ctx, root, "symbolic-ref", "--quiet", "--short", "refs/remotes/"+remote+"/HEAD"); err == nil {
		defaults = append(defaults, strings.TrimPrefix(strings.TrimSpace(out), remote+"/"))
	}
	if slices.Contains(defaults, o.Branch) {
		return fmt.Errorf("pitwall does not push the default branch %q: push a branch and open a pull request", o.Branch)
	}
	if o.Head != "" {
		head, err := r.git(ctx, root, "rev-parse", "HEAD")
		if err != nil || strings.TrimSpace(head) != o.Head {
			return fmt.Errorf("HEAD is not %s", o.Head)
		}
	}
	// why: an explicit refspec without +, so neither push.default, a
	// remote's push refspec nor its mirror setting can force or widen it.
	_, err = r.write(ctx, root, "", "push", "--set-upstream", "--", remote, "HEAD:refs/heads/"+o.Branch)
	return err
}

// liveDefault is the branch HEAD names in the repository at url, as that
// repository answers now.
func liveDefault(ctx context.Context, r runner, dir, url string) (string, error) {
	out, err := r.gitWith(ctx, dir, quiet, "", "ls-remote", "--symref", "--", url, "HEAD")
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(out, "\n") {
		if ref, ok := strings.CutPrefix(line, "ref: refs/heads/"); ok {
			if name, ok := strings.CutSuffix(ref, "\tHEAD"); ok && name != "" {
				return name, nil
			}
		}
	}
	return "", errors.New("its HEAD names no branch")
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
	_, err = r.write(ctx, root, "", "pull", "--ff-only", "--no-rebase")
	return err
}

// Init makes dir a git repository; it refuses one inside a repository.
func Init(ctx context.Context, dir string) error {
	if root, ok := RepoRoot(ctx, dir); ok {
		return fmt.Errorf("%s is already in the repository at %s", dir, root)
	}
	_, err := runner{}.write(ctx, dir, "", "init")
	return err
}

// FetchBase fetches branch base, or origin's default branch when base is
// "" (as origin answers now), from origin into refs/remotes/origin, and
// returns that ref, for a worktree to start from. It touches no local
// branch and asks no one for a password.
func FetchBase(ctx context.Context, repoRoot, base string) (string, error) {
	r := newRunner(ctx, repoRoot)
	branch := strings.TrimPrefix(base, "origin/")
	if branch == "" {
		u, err := r.git(ctx, repoRoot, "remote", "get-url", "--", "origin")
		if err != nil {
			return "", errors.New("the repository has no origin")
		}
		if branch, err = liveDefault(ctx, r, repoRoot, strings.TrimSpace(u)); err != nil {
			return "", fmt.Errorf("origin's default branch: %w", err)
		}
	}
	if err := checkBranch(ctx, repoRoot, branch); err != nil {
		return "", err
	}
	ref := "refs/remotes/origin/" + branch
	// why: an empty --refmap keeps remote.origin.fetch from also updating what it maps the branch to.
	_, err := r.gitWith(ctx, repoRoot, quiet, "", "fetch", "--no-recurse-submodules", "--no-tags", "--refmap=", "origin", "+refs/heads/"+branch+":"+ref)
	return ref, err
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
