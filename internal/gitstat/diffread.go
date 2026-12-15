package gitstat

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// ErrReadTooLarge means a git result exceeded its output budget.
var ErrReadTooLarge = errors.New("git output is too large; request fewer paths or lines")

const maxDiffOutput = 1 << 20

// DiffOptions selects a comparison and the literal repository-relative files
// to include. ContextLines is the number of unchanged lines beside each hunk.
type DiffOptions struct {
	Scope, Base, Commit string
	Paths               []string
	ContextLines        int
	IgnoreWhitespace    bool
}

// DiffFile is one changed file and its numstat totals.
type DiffFile struct {
	Change
	Add, Del int
}

// GitComparison contains either a branch or commit comparison, or two
// separate uncommitted comparisons (HEAD to index, index to worktree).
type GitComparison struct {
	Base                              string
	Patch, StagedPatch, UnstagedPatch string
	Files, Staged, Unstaged           []DiffFile
	Untracked                         []string
	Contents                          []UntrackedContent
}

// UntrackedContent is a path and its optional inline content.
type UntrackedContent struct {
	Path string `json:"path"`
	*FileContents
}

// ValidDiffPath accepts literal Git paths, including spaces, tabs and glob
// characters. Internal Git metadata and Windows path aliases are excluded.
func ValidDiffPath(path string) bool {
	if !filepath.IsLocal(filepath.FromSlash(path)) || strings.ContainsRune(path, 0) ||
		filepath.Separator == '\\' && strings.ContainsAny(path, "\\:") {
		return false
	}
	for part := range strings.SplitSeq(path, "/") {
		switch strings.ToLower(part) {
		case "", ".", "..", ".git", "git~1":
			return false
		}
		if filepath.Separator == '\\' && strings.TrimRight(part, ". ") != part {
			return false
		}
	}
	return true
}

// ReadGitComparison reads a worktree comparison. Metadata mode leaves patch
// text and untracked file bodies unread.
func ReadGitComparison(ctx context.Context, dir string, opts DiffOptions, metadata bool) (GitComparison, error) {
	var out GitComparison
	root, ok := RepoRoot(ctx, dir)
	if !ok {
		return out, notRepo(ctx, dir)
	}
	for _, path := range opts.Paths {
		if !ValidDiffPath(path) {
			return out, fmt.Errorf("invalid git path %q", path)
		}
	}
	r := newRunner(ctx, root)
	var err error
	switch opts.Scope {
	case "commit":
		opts.Commit, err = Commit(ctx, root, opts.Commit)
		if err != nil {
			return out, err
		}
		args := []string{"diff-tree", "-r", "--root", "-m", "--first-parent", "--no-commit-id"}
		out.Patch, out.Files, err = readComparison(ctx, r, root, opts, metadata, args, opts.Commit)
		return out, err
	case "branch":
		out.Base, err = baseRef(ctx, root, opts.Base)
		if err != nil {
			return out, err
		}
		base, err := Commit(ctx, root, out.Base)
		if err != nil {
			return out, err
		}
		mb, err := mergeBaseWith(ctx, r, root, base)
		if err != nil {
			return out, err
		}
		out.Patch, out.Files, err = readComparison(ctx, r, root, opts, metadata, []string{"diff"}, mb)
	case "uncommitted":
		out.StagedPatch, out.Staged, err = readComparison(ctx, r, root, opts, metadata, []string{"diff", "--cached"})
		if err == nil {
			out.UnstagedPatch, out.Unstaged, err = readComparison(ctx, r, root, opts, metadata, []string{"diff"})
		}
	default:
		return out, fmt.Errorf("unknown git diff scope %q", opts.Scope)
	}
	if err != nil {
		return out, err
	}
	args := []string{"--literal-pathspecs", "ls-files", "--others", "--exclude-standard", "-z", "--"}
	list, err := boundedGit(ctx, r, root, maxDiffOutput, append(args, opts.Paths...)...)
	if err != nil {
		return out, err
	}
	out.Untracked = strings.FieldsFunc(list, func(r rune) bool { return r == 0 })
	if !metadata {
		out.Contents, err = readUntrackedContents(ctx, root, out.Untracked)
	}
	return out, err
}

func readComparison(ctx context.Context, r runner, root string, opts DiffOptions, metadata bool, command []string, revisions ...string) (string, []DiffFile, error) {
	args := append([]string{"--no-optional-locks", "--literal-pathspecs", "-c", "core.quotePath=true"}, command...)
	args = append(args, "--no-color", "--no-ext-diff", "--no-textconv", "--no-relative", "--submodule=short",
		"--src-prefix=a/", "--dst-prefix=b/", "-M")
	if opts.IgnoreWhitespace {
		args = append(args, "-w")
	}
	run := func(flags ...string) (string, error) {
		cmd := append([]string{}, args...)
		cmd = append(cmd, flags...)
		cmd = append(cmd, revisions...)
		cmd = append(cmd, "--")
		cmd = append(cmd, opts.Paths...)
		return boundedGit(ctx, r, root, maxDiffOutput, cmd...)
	}
	if !metadata {
		patch, err := run("--patch", "--unified="+strconv.Itoa(opts.ContextLines))
		return patch, nil, err
	}
	stat, err := run("--numstat", "-z")
	if err != nil {
		return "", nil, err
	}
	status, err := run("--name-status", "-z")
	if err != nil {
		return "", nil, err
	}
	files, err := diffFiles(stat, status, opts.IgnoreWhitespace)
	return "", files, err
}

func diffFiles(stat, status string, ignoreWhitespace bool) ([]DiffFile, error) {
	counts, err := parseNumstat(stat)
	if err != nil {
		return nil, err
	}
	byPath := make(map[string]FileStat, len(counts))
	for _, count := range counts {
		byPath[count.Path] = count
	}
	files := make([]DiffFile, 0, len(counts))
	for _, change := range parseNameStatus(status) {
		count, present := byPath[change.Path]
		// With -w, name-status can still list paths omitted by numstat.
		// Keep zero-count entries from numstat for binary and mode changes.
		if present || !ignoreWhitespace {
			files = append(files, DiffFile{Change: change, Add: count.Add, Del: count.Del})
		}
	}
	return files, nil
}

// boundedGit closes the output pipe once git exceeds the read limit.
func boundedGit(ctx context.Context, r runner, root string, limit int, args ...string) (string, error) {
	cmd := commandWithEnv(ctx, root, r.env, r.err, args...)
	stdout := limitedOutput{remaining: limit}
	stderr := limitedOutput{remaining: 8192}
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	switch {
	case ctx.Err() != nil:
		return "", ctx.Err()
	case stdout.exceeded:
		return stdout.data.String(), ErrReadTooLarge
	case err != nil:
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return "", fmt.Errorf("git: %s: %w", strings.TrimSpace(stderr.data.String()), err)
		}
		return "", err
	default:
		return stdout.data.String(), nil
	}
}

type limitedOutput struct {
	data      bytes.Buffer
	remaining int
	exceeded  bool
}

func (w *limitedOutput) Write(p []byte) (int, error) {
	if len(p) > w.remaining {
		w.exceeded = true
		n, _ := w.data.Write(p[:w.remaining])
		w.remaining = 0
		return n, ErrReadTooLarge
	}
	w.remaining -= len(p)
	return w.data.Write(p)
}
