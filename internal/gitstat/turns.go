package gitstat

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A checkpoint is a tab's work tree as a commit object on HEAD, taken when
// its agent starts a turn and kept under refs/pitwall/turns/<tab>/<n>, so
// the review view can show what the turn changed and put it back. No
// branch, the index, the stash or HEAD changes.

// KeepTurns is how many checkpoints a tab keeps.
const KeepTurns = 20

// ErrHeadMoved is UndoTurn's and RedoTurn's refusal when HEAD is no longer
// the commit the snapshot was taken on: putting files back then would undo
// part of a commit.
var ErrHeadMoved = errors.New("HEAD moved since the turn started")

// restoring lets one UndoTurn or RedoTurn run at a time: a second one's
// snapshot could catch the first one's files half written.
var restoring sync.Mutex

// Turn is a tab's latest checkpoint.
type Turn struct {
	Rev   string // the checkpoint's commit, "" for none
	N     int    // its number
	Redo  string // the snapshot UndoTurn took before it restored, "" for none
	Moved bool   // HEAD is no longer the commit the checkpoint was taken on
}

// turnsRef is the ref folder of tab ws's checkpoints.
func turnsRef(ws string) (string, error) {
	if ws == "" || strings.ContainsFunc(ws, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_')
	}) {
		return "", fmt.Errorf("tab id %q cannot name a ref", ws)
	}
	return "refs/pitwall/turns/" + ws + "/", nil
}

type turnRef struct {
	name, rev, tree, parent string
	n                       int
}

// turns is the checkpoints under prefix in number order, and the redo
// snapshot.
func turns(ctx context.Context, root, prefix string) (list []turnRef, redo turnRef, err error) {
	return turnsWith(ctx, runner{}, root, prefix)
}

func turnsWith(ctx context.Context, r runner, root, prefix string) (list []turnRef, redo turnRef, err error) {
	out, err := r.git(ctx, root, "for-each-ref", "--format=%(refname) %(objectname) %(tree) %(parent)", prefix)
	if err != nil {
		return nil, redo, err
	}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) != 4 {
			continue
		}
		t := turnRef{name: f[0], rev: f[1], tree: f[2], parent: f[3]}
		tail := strings.TrimPrefix(t.name, prefix)
		if tail == "redo" {
			redo = t
			continue
		}
		if n, err := strconv.Atoi(tail); err == nil {
			t.n = n
			list = append(list, t)
		}
	}
	slices.SortFunc(list, func(a, b turnRef) int { return a.n - b.n })
	return list, redo, nil
}

// snapshot writes root's work tree as a tree object, untracked files
// included and ignored ones left out, through an index of its own.
func snapshot(ctx context.Context, root string) (string, error) {
	return snapshotWith(ctx, runner{}, root)
}

func snapshotWith(ctx context.Context, r runner, root string) (string, error) {
	tmp, err := os.MkdirTemp("", "pitwall-turn-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	index := filepath.Join(tmp, "index")
	env := []string{"GIT_INDEX_FILE=" + index}
	// why: a copy of the repository's index keeps its stat data, so add -A
	// hashes only the files that changed; a new repository has none yet.
	seeded := false
	if p, err := r.git(ctx, root, "rev-parse", "--path-format=absolute", "--git-path", "index"); err == nil {
		src := strings.TrimSpace(p)
		if b, err := os.ReadFile(src); err == nil {
			seeded = os.WriteFile(index, b, 0o600) == nil
			// why: git rechecks an entry only when the index is no older than it; a fresh copy would hide a same-size edit.
			if fi, err := os.Stat(src); seeded && err == nil {
				seeded = os.Chtimes(index, fi.ModTime(), fi.ModTime()) == nil
			}
		}
	}
	if seeded {
		if err := unflagWith(ctx, r, root, env); err != nil {
			return "", err
		}
	} else if _, err := r.gitWith(ctx, root, env, "", "read-tree", "HEAD"); err != nil {
		return "", err
	}
	if err := addAllWith(ctx, r, root, env); err != nil {
		return "", err
	}
	out, err := r.gitWith(ctx, root, env, "", "write-tree")
	return strings.TrimSpace(out), err
}

// addAllWith is git add -A in the index env names, without looking inside a
// submodule.
//
// why: add -A runs git status in each submodule it finds, and no flag or config
// stops it. That git reads the submodule's own config, whose filter names the
// settings in Command cannot know, and an agent can plant a submodule. Moving
// its commit is all add -A would record about it, which is done here instead.
func addAllWith(ctx context.Context, r runner, root string, env []string) error {
	out, err := r.gitWith(ctx, root, env, "", "ls-files", "--stage", "-z")
	if err != nil {
		return err
	}
	args := []string{"add", "-A"}
	var links []string
	for _, e := range strings.Split(out, "\x00") {
		p, ok := strings.CutPrefix(e, "160000 ")
		if !ok {
			continue
		}
		_, p, _ = strings.Cut(p, "\t")
		// A submodule with no .git of its own holds nothing to look at: add -A
		// keeps it, or drops one whose folder is gone.
		if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(p), ".git")); err == nil {
			links = append(links, p)
		}
	}
	if len(links) > 0 {
		args = append(args, "--", ".")
		for _, p := range links {
			args = append(args, ":(exclude,literal)"+p)
		}
	}
	if _, err := r.gitWith(ctx, root, env, "", args...); err != nil {
		return err
	}
	var moved strings.Builder
	for _, p := range links {
		// Submodules have their own repository config; use a fresh guarded git call.
		if h, err := head(ctx, filepath.Join(root, filepath.FromSlash(p))); err == nil {
			fmt.Fprintf(&moved, "160000 %s\t%s\x00", h, p)
		}
	}
	if moved.Len() == 0 {
		return nil
	}
	_, err = r.gitWith(ctx, root, env, moved.String(), "update-index", "--add", "-z", "--index-info")
	return err
}

// unflagWith clears the assume-unchanged and skip-worktree flags in the index
// env names, which would keep add -A from reading those files.
func unflagWith(ctx context.Context, r runner, root string, env []string) error {
	out, err := r.gitWith(ctx, root, env, "", "ls-files", "-v", "-z")
	if err != nil {
		return err
	}
	var paths []string
	for _, e := range strings.Split(out, "\x00") {
		// A lowercase tag is assume-unchanged, S or s skip-worktree.
		if len(e) > 2 && (e[0] >= 'a' && e[0] <= 'z' || e[0] == 'S') {
			paths = append(paths, e[2:])
		}
	}
	if len(paths) == 0 {
		return nil
	}
	list := strings.Join(paths, "\x00") + "\x00"
	// why: given both flags in one run, git 2.56 clears only the first.
	for _, flag := range []string{"--no-assume-unchanged", "--no-skip-worktree"} {
		if _, err := r.gitWith(ctx, root, env, list, "update-index", flag, "-z", "--stdin"); err != nil {
			return err
		}
	}
	return nil
}

// head is root's HEAD commit.
func head(ctx context.Context, root string) (string, error) {
	return headWith(ctx, runner{}, root)
}

func headWith(ctx context.Context, r runner, root string) (string, error) {
	out, err := r.git(ctx, root, "rev-parse", "--verify", "HEAD")
	return strings.TrimSpace(out), err
}

// commitTree makes an unsigned commit of tree on parent, under pitwall's
// name whatever the user's config says.
func commitTree(ctx context.Context, root, parent, tree, msg string) (string, error) {
	return commitTreeWith(ctx, runner{}, root, parent, tree, msg)
}

func commitTreeWith(ctx context.Context, r runner, root, parent, tree, msg string) (string, error) {
	env := []string{"GIT_AUTHOR_NAME=pitwall", "GIT_AUTHOR_EMAIL=pitwall@localhost",
		"GIT_COMMITTER_NAME=pitwall", "GIT_COMMITTER_EMAIL=pitwall@localhost"}
	out, err := r.gitWith(ctx, root, env, "", "commit-tree", "--no-gpg-sign", "-p", parent, "-m", msg, tree)
	return strings.TrimSpace(out), err
}

// Checkpoint snapshots worktree's files as tab ws's next checkpoint, then
// drops the checkpoints past the latest KeepTurns and the redo snapshot,
// which was the turn before's. It returns the checkpoint's commit.
func Checkpoint(ctx context.Context, worktree, ws string) (string, error) {
	return CheckpointWithRetention(ctx, worktree, ws, KeepTurns)
}

// CheckpointWithRetention snapshots a turn and retains the most recent keep
// checkpoints and their endpoints. Zero keeps every checkpoint.
func CheckpointWithRetention(ctx context.Context, worktree, ws string, keep int) (string, error) {
	prefix, err := turnsRef(ws)
	if err != nil {
		return "", err
	}
	r := newRunner(ctx, worktree)
	rootOut, err := r.git(ctx, worktree, "rev-parse", "--show-toplevel")
	if err != nil {
		if r.err != nil {
			return "", r.err
		}
		return "", fmt.Errorf("%s is not in a git repository", worktree)
	}
	root := gitPath(strings.TrimSuffix(rootOut, "\n"))
	list, redo, err := turnsWith(ctx, r, root, prefix)
	if err != nil {
		return "", err
	}
	// HEAD before the files: a commit made while they are read must not
	// pass for the one they were taken on.
	parent, err := headWith(ctx, r, root)
	if err != nil {
		return "", err
	}
	tree, err := snapshotWith(ctx, r, root)
	if err != nil {
		return "", err
	}
	n := 1
	if len(list) > 0 {
		n = list[len(list)-1].n + 1
	}
	rev, err := commitTreeWith(ctx, r, root, parent, tree, fmt.Sprintf("pitwall checkpoint: tab %s, turn %d", ws, n))
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "create %s%d %s\n", prefix, n, rev)
	for _, t := range list {
		if keep > 0 && t.n <= n-keep {
			fmt.Fprintf(&b, "delete %s\ndelete %s-end\n", t.name, t.name)
		}
	}
	if redo.name != "" {
		fmt.Fprintf(&b, "delete %s\n", redo.name)
	}
	if end, _ := endOfWith(ctx, r, root, prefix); end.rev != "" {
		fmt.Fprintf(&b, "delete %s\n", end.name) // the turn before's: this turn has not ended
	}
	if _, err := r.gitWith(ctx, root, nil, b.String(), "update-ref", "--stdin"); err != nil {
		return "", err
	}
	return rev, nil
}

// EndTurn snapshots worktree's files as tab ws's turn end, once its agent
// ends a turn, so a rewind can tell the turn's changes from those made
// after it, which no checkpoint holds. Completed turn diffs retain that
// endpoint until the associated checkpoint is dropped.
func EndTurn(ctx context.Context, worktree, ws string) (string, error) {
	return endTurn(ctx, worktree, ws, "")
}

// EndTurnAt records a turn end only while its checkpoint is still the latest.
func EndTurnAt(ctx context.Context, worktree, ws, checkpoint string) (string, error) {
	if checkpoint == "" {
		return "", nil
	}
	return endTurn(ctx, worktree, ws, checkpoint)
}

func endTurn(ctx context.Context, worktree, ws, checkpoint string) (string, error) {
	prefix, err := turnsRef(ws)
	if err != nil {
		return "", err
	}
	r := newRunner(ctx, worktree)
	rootOut, err := r.git(ctx, worktree, "rev-parse", "--show-toplevel")
	if err != nil {
		if r.err != nil {
			return "", r.err
		}
		return "", fmt.Errorf("%s is not in a git repository", worktree)
	}
	root := gitPath(strings.TrimSuffix(rootOut, "\n"))
	list, _, err := turnsWith(ctx, r, root, prefix)
	if err != nil {
		return "", err
	}
	if checkpoint != "" && (len(list) == 0 || list[len(list)-1].rev != checkpoint) {
		return "", nil
	}
	parent, err := headWith(ctx, r, root)
	if err != nil {
		return "", err
	}
	tree, err := snapshotWith(ctx, r, root)
	if err != nil {
		return "", err
	}
	rev, err := commitTreeWith(ctx, r, root, parent, tree, fmt.Sprintf("pitwall checkpoint: tab %s, turn end", ws))
	if err != nil {
		return "", err
	}
	var refs strings.Builder
	fmt.Fprintf(&refs, "update %send %s\n", prefix, rev)
	if len(list) > 0 {
		last := list[len(list)-1]
		fmt.Fprintf(&refs, "verify %s %s\nupdate %s-end %s\n", last.name, last.rev, last.name, rev)
	}
	_, err = r.gitWith(ctx, root, nil, refs.String(), "update-ref", "--stdin")
	return rev, err
}

// endOf is the turn end EndTurn took under prefix, a zero turnRef for none.
func endOf(ctx context.Context, root, prefix string) (turnRef, error) {
	return endOfWith(ctx, runner{}, root, prefix)
}

func endOfWith(ctx context.Context, r runner, root, prefix string) (turnRef, error) {
	out, err := r.git(ctx, root, "for-each-ref", "--format=%(objectname) %(tree) %(parent)", prefix+"end")
	if f := strings.Fields(out); err == nil && len(f) == 3 {
		return turnRef{name: prefix + "end", rev: f[0], tree: f[1], parent: f[2]}, nil
	}
	return turnRef{}, err
}

// LatestTurn is tab ws's latest checkpoint in worktree's repository, a
// zero Turn for none.
func LatestTurn(ctx context.Context, worktree, ws string) (Turn, error) {
	prefix, err := turnsRef(ws)
	if err != nil {
		return Turn{}, err
	}
	list, redo, err := turns(ctx, worktree, prefix)
	if err != nil || len(list) == 0 {
		return Turn{}, err
	}
	last := list[len(list)-1]
	h, err := head(ctx, worktree)
	if err != nil {
		return Turn{}, err
	}
	return Turn{Rev: last.rev, N: last.n, Redo: redo.rev, Moved: h != last.parent}, nil
}

// TurnDiff is the change from checkpoint rev to worktree's files now, in
// Diff's format. Untracked files are in the diff, as added files, so the
// Patch lists none.
func TurnDiff(ctx context.Context, worktree, rev string) (Patch, error) {
	var p Patch
	root, ok := RepoRoot(ctx, worktree)
	if !ok {
		return p, notRepo(ctx, worktree)
	}
	tree, err := snapshot(ctx, root)
	if err != nil {
		return p, err
	}
	out, err := git(ctx, root, "-c", "core.quotePath=true", "diff", "--no-color", "--no-ext-diff", "--no-textconv",
		"--src-prefix=a/", "--dst-prefix=b/", "-M", fmt.Sprintf("--unified=%d", fullContext), rev, tree, "--")
	p.Root, p.Diff = root, []byte(out)
	return p, err
}

// Checkpoints is tab ws's checkpoint commits in worktree's repository,
// oldest first.
func Checkpoints(ctx context.Context, worktree, ws string) ([]string, error) {
	prefix, err := turnsRef(ws)
	if err != nil {
		return nil, err
	}
	root, ok := RepoRoot(ctx, worktree)
	if !ok {
		return nil, notRepo(ctx, worktree)
	}
	list, _, err := turns(ctx, root, prefix)
	revs := make([]string, len(list))
	for i, t := range list {
		revs[i] = t.rev
	}
	return revs, err
}

// nearTurn is how far a checkpoint's time may be from the prompt it was
// taken for: the prompt's hook takes it, within turnWait of the prompt,
// though a slow one finishes later.
const nearTurn = 20 * time.Second

// CheckpointNear is tab ws's checkpoint taken nearest time at, within
// nearTurn, for a turn known by its prompt's time, as an agent pane's is;
// "" for none.
func CheckpointNear(ctx context.Context, worktree, ws string, at time.Time) (string, error) {
	prefix, err := turnsRef(ws)
	if err != nil {
		return "", err
	}
	root, ok := RepoRoot(ctx, worktree)
	if !ok {
		return "", notRepo(ctx, worktree)
	}
	out, err := git(ctx, root, "for-each-ref", "--format=%(refname) %(objectname) %(committerdate:unix)", prefix)
	if err != nil {
		return "", err
	}
	best, gap := "", nearTurn+time.Second
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) != 3 {
			continue
		}
		if _, err := strconv.Atoi(strings.TrimPrefix(f[0], prefix)); err != nil {
			continue // the redo snapshot or the turn end
		}
		sec, err := strconv.ParseInt(f[2], 10, 64)
		if err != nil {
			continue
		}
		if d := at.Sub(time.Unix(sec, 0)).Abs(); d <= nearTurn && d < gap {
			best, gap = f[1], d
		}
	}
	return best, nil
}

// Change is a file CheckpointDiff lists. Status is aide's word for git's
// letter: added, deleted, modified, renamed, copied or type-changed. From
// is a renamed or copied file's old path.
type Change struct{ Path, From, Status string }

var statuses = map[byte]string{'A': "added", 'D': "deleted", 'M': "modified", 'R': "renamed", 'C': "copied", 'T': "type-changed", 'U': "unmerged"}

// CheckpointDiff is the change from a to b in worktree's repository, each
// a checkpoint's commit or "" for the files now, as a patch with three
// lines of context and the files it changes. Renames are found; untracked
// files count as files, ignored ones do not.
func CheckpointDiff(ctx context.Context, worktree, a, b string) (patch string, files []Change, err error) {
	root, ok := RepoRoot(ctx, worktree)
	if !ok {
		return "", nil, notRepo(ctx, worktree)
	}
	if a == "" || b == "" {
		now, err := snapshot(ctx, root)
		if err != nil {
			return "", nil, err
		}
		a, b = cmp.Or(a, now), cmp.Or(b, now)
	}
	patch, err = git(ctx, root, "diff-tree", "-r", "-M", "--patch", "--no-color", "--no-ext-diff", "--no-textconv",
		"--src-prefix=a/", "--dst-prefix=b/", a, b)
	if err != nil {
		return "", nil, err
	}
	files, err = nameStatus(ctx, root, a, b)
	if err != nil {
		return "", nil, err
	}
	return patch, files, nil
}

// nameStatus is the files that differ from tree-ish a to b, renames found.
func nameStatus(ctx context.Context, root, a, b string) ([]Change, error) {
	out, err := git(ctx, root, "diff-tree", "-r", "-M", "--name-status", "-z", a, b)
	if err != nil {
		return nil, err
	}
	return parseNameStatus(out), nil
}

func parseNameStatus(out string) []Change {
	var files []Change
	f := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
	for i := 0; i+1 < len(f); i += 2 {
		if f[i] == "" {
			break
		}
		c := Change{Status: statuses[f[i][0]], Path: f[i+1]}
		if f[i][0] == 'R' || f[i][0] == 'C' {
			if i+2 >= len(f) {
				break
			}
			c.From, c.Path = c.Path, f[i+2]
			i++
		}
		files = append(files, c)
	}
	return files
}

// UndoTurn puts worktree's files back as they were at tab ws's latest
// checkpoint: files the turn added are removed, ones it changed or deleted
// written back. It snapshots them first as the redo snapshot RedoTurn puts
// back. It refuses with ErrHeadMoved once HEAD is not the checkpoint's
// parent, when the files already match the checkpoint, and as restore
// does; it never touches HEAD, the index or a commit.
func UndoTurn(ctx context.Context, worktree, ws string) error {
	return undo(ctx, worktree, ws)
}

// ErrNoCheckpoint is a rewind's refusal when its turn has no checkpoint.
var ErrNoCheckpoint = errors.New("no checkpoint to go back to")

// UnsavedError is RewindTurn's refusal when files changed after the
// agent's last turn ended, or since its latest checkpoint when no turn
// end was taken: no checkpoint holds those changes. Stashing them first
// keeps them in the backup.
type UnsavedError struct{ Files []Change }

func (e *UnsavedError) Error() string {
	names := make([]string, len(e.Files))
	for i, c := range e.Files {
		names[i] = c.Path
	}
	return fmt.Sprintf("%d %s changed after the agent's last turn, and no checkpoint holds %s: %s",
		len(e.Files), plural(len(e.Files), "file", "files"), plural(len(e.Files), "it", "them"), strings.Join(names, ", "))
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// RewindPlan is what RewindTurn would do now: Files, each with what the
// rewind does to it (Status is the change from the files now to the
// checkpoint, so a file the turns added is "deleted"), and Unsaved, the
// files changed since the agent's last turn ended, which it stashes first.
type RewindPlan struct {
	Files, Unsaved []Change
}

// PlanRewind is what RewindTurn to tab ws's checkpoint rev would change,
// and refuses as RewindTurn does, short of the unsaved files, without
// touching a file or a ref.
func PlanRewind(ctx context.Context, worktree, ws, rev string) (RewindPlan, error) {
	r, err := rewindAt(ctx, worktree, ws, rev)
	if err != nil {
		return RewindPlan{}, err
	}
	return r.plan, nil
}

// rewind is a rewind looked at and checked: the checkpoints, rev's index
// in them, the files now as a tree, and the plan.
type rewind struct {
	root, prefix string
	list         []turnRef
	i            int
	now          string
	plan         RewindPlan
}

// rewindAt reads and checks a rewind of tab ws to checkpoint rev.
func rewindAt(ctx context.Context, worktree, ws, rev string) (rewind, error) {
	r := rewind{}
	if rev == "" {
		return r, ErrNoCheckpoint
	}
	var err error
	if r.prefix, err = turnsRef(ws); err != nil {
		return r, err
	}
	var ok bool
	if r.root, ok = RepoRoot(ctx, worktree); !ok {
		return r, notRepo(ctx, worktree)
	}
	if err := refuseRepoFilter(ctx, r.root); err != nil {
		return r, err
	}
	if r.list, _, err = turns(ctx, r.root, r.prefix); err != nil {
		return r, err
	}
	if r.i = slices.IndexFunc(r.list, func(t turnRef) bool { return t.rev == rev }); r.i < 0 {
		return r, errors.New("the turn's checkpoint is gone")
	}
	if err := onHead(ctx, r.root, r.list[r.i].parent); err != nil {
		return r, err
	}
	if r.now, err = snapshot(ctx, r.root); err != nil {
		return r, err
	}
	if r.now == r.list[r.i].tree {
		return r, nil
	}
	if err := check(ctx, r.root, r.now, rev); err != nil {
		return r, err
	}
	if r.plan.Files, err = nameStatus(ctx, r.root, r.now, rev); err != nil {
		return r, err
	}
	// The latest turn's changes end at its turn end; without one, at its
	// checkpoint, which counts the turn's own edits as unsaved: safe, not exact.
	base := r.list[len(r.list)-1].tree
	end, err := endOf(ctx, r.root, r.prefix)
	if err != nil {
		return r, err
	}
	if end.rev != "" {
		base = end.tree
	}
	if base != r.now {
		if r.plan.Unsaved, err = nameStatus(ctx, r.root, base, r.now); err != nil {
			return r, err
		}
	}
	return r, nil
}

// BackupRef is the ref folder of the snapshots RewindTurn keeps of a
// tab's files before it puts them back; no checkpoint pruning or tab
// close drops them.
const BackupRef = "refs/pitwall/backup/"

// RewindTurn is UndoTurn to tab ws's checkpoint rev, which need not be the
// latest, for a chat's rewind: the checkpoints after rev go, so rev's is
// the latest and RedoTurn puts back what the rewind replaced. It refuses
// as PlanRewind does, and with an UnsavedError unless stash. Before it
// writes a file it keeps the files as a commit under BackupRef, and it
// returns that commit, "" when the files already match rev, which is no
// refusal.
func RewindTurn(ctx context.Context, worktree, ws, rev string, stash bool) (string, error) {
	restoring.Lock()
	defer restoring.Unlock()
	r, err := rewindAt(ctx, worktree, ws, rev)
	if err != nil {
		return "", err
	}
	last := r.list[r.i]
	var refs strings.Builder
	fmt.Fprintf(&refs, "delete %s-end\n", last.name)
	for _, t := range r.list[r.i+1:] {
		fmt.Fprintf(&refs, "delete %s\ndelete %s-end\n", t.name, t.name)
	}
	if end, _ := endOf(ctx, r.root, r.prefix); end.rev != "" {
		fmt.Fprintf(&refs, "delete %s\n", end.name) // rev's turn starts over
	}
	if r.now == last.tree {
		if refs.Len() == 0 {
			return "", nil
		}
		_, err := gitWith(ctx, r.root, nil, refs.String(), "update-ref", "--stdin")
		return "", err
	}
	if len(r.plan.Unsaved) > 0 && !stash {
		return "", &UnsavedError{Files: r.plan.Unsaved}
	}
	backup, err := commitTree(ctx, r.root, last.parent, r.now, fmt.Sprintf("pitwall backup: tab %s, before rewinding to turn %d", ws, last.n))
	if err != nil {
		return "", err
	}
	fmt.Fprintf(&refs, "update %sredo %s\n", r.prefix, backup)
	fmt.Fprintf(&refs, "create %s%s/%d %s\n", BackupRef, ws, time.Now().UnixNano(), backup)
	if _, err := gitWith(ctx, r.root, nil, refs.String(), "update-ref", "--stdin"); err != nil {
		return "", err
	}
	return backup, restore(ctx, r.root, r.now, last.rev)
}

// undo is UndoTurn: the files back to tab ws's latest checkpoint.
func undo(ctx context.Context, worktree, ws string) error {
	restoring.Lock()
	defer restoring.Unlock()
	prefix, err := turnsRef(ws)
	if err != nil {
		return err
	}
	root, ok := RepoRoot(ctx, worktree)
	if !ok {
		return notRepo(ctx, worktree)
	}
	if err := refuseRepoFilter(ctx, root); err != nil {
		return err
	}
	list, _, err := turns(ctx, root, prefix)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		return ErrNoCheckpoint
	}
	last := list[len(list)-1]
	if err := onHead(ctx, root, last.parent); err != nil {
		return err
	}
	now, err := snapshot(ctx, root)
	if err != nil {
		return err
	}
	if now == last.tree {
		// why: a second undo would replace the redo snapshot with these.
		return errors.New("the files are already as the turn started")
	}
	if err := check(ctx, root, now, last.rev); err != nil {
		return err
	}
	redo, err := commitTree(ctx, root, last.parent, now, fmt.Sprintf("pitwall checkpoint: tab %s, before undoing turn %d", ws, last.n))
	if err != nil {
		return err
	}
	if _, err := git(ctx, root, "update-ref", prefix+"redo", redo); err != nil {
		return err
	}
	return restore(ctx, root, now, last.rev)
}

// RedoTurn puts back the files UndoTurn replaced, and drops the redo
// snapshot. It refuses when the files changed since the undo, which it
// would overwrite, and like UndoTurn with ErrHeadMoved.
func RedoTurn(ctx context.Context, worktree, ws string) error {
	restoring.Lock()
	defer restoring.Unlock()
	prefix, err := turnsRef(ws)
	if err != nil {
		return err
	}
	root, ok := RepoRoot(ctx, worktree)
	if !ok {
		return notRepo(ctx, worktree)
	}
	if err := refuseRepoFilter(ctx, root); err != nil {
		return err
	}
	list, redo, err := turns(ctx, root, prefix)
	if err != nil {
		return err
	}
	if redo.name == "" || len(list) == 0 {
		return errors.New("nothing to redo")
	}
	if err := onHead(ctx, root, redo.parent); err != nil {
		return err
	}
	now, err := snapshot(ctx, root)
	if err != nil {
		return err
	}
	if now != list[len(list)-1].tree {
		return errors.New("files changed since the undo; redo would overwrite them")
	}
	if err := check(ctx, root, now, redo.rev); err != nil {
		return err
	}
	if err := restore(ctx, root, now, redo.rev); err != nil {
		return err
	}
	_, err = git(ctx, root, "update-ref", "-d", redo.name)
	return err
}

// DropTurns deletes tab ws's checkpoints from the repository at dir.
func DropTurns(ctx context.Context, dir, ws string) error {
	prefix, err := turnsRef(ws)
	if err != nil {
		return err
	}
	out, err := git(ctx, dir, "for-each-ref", "--format=%(refname)", prefix)
	if err != nil {
		return err
	}
	var b strings.Builder
	for _, name := range strings.Fields(out) {
		fmt.Fprintf(&b, "delete %s\n", name)
	}
	if b.Len() == 0 {
		return nil
	}
	_, err = gitWith(ctx, dir, nil, b.String(), "update-ref", "--stdin")
	return err
}

func onHead(ctx context.Context, root, rev string) error {
	h, err := head(ctx, root)
	if err != nil {
		return err
	}
	if h != rev {
		return ErrHeadMoved
	}
	return nil
}

// changes is what restore does to make tree now commit rev: the paths to
// remove and the paths to write from rev.
func changes(ctx context.Context, root, now, rev string) (remove, write []string, err error) {
	out, err := git(ctx, root, "diff-tree", "-r", "--no-renames", "--name-status", "-z", now, rev)
	if err != nil {
		return nil, nil, err
	}
	f := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
	for i := 0; i+1 < len(f); i += 2 {
		if f[i] == "D" {
			remove = append(remove, f[i+1])
		} else {
			write = append(write, f[i+1])
		}
	}
	return remove, write, nil
}

// check refuses a restore that could lose a file no snapshot has:
//   - a .gitignore changed while files are to be removed, since a file
//     ignored before may then look added though nothing made it;
//   - a path to write is a folder holding a file not being removed, or
//     sits under a file not being removed, which git restore would delete
//     though it may be ignored.
func check(ctx context.Context, root, now, rev string) error {
	remove, write, err := changes(ctx, root, now, rev)
	if err != nil {
		return err
	}
	gone := map[string]bool{}
	for _, p := range remove {
		gone[p] = true
	}
	if len(remove) > 0 {
		for _, p := range append(remove, write...) {
			if path.Base(p) == ".gitignore" {
				return fmt.Errorf("%s changed, so files it ignored before may look new; nothing was changed", p)
			}
		}
	}
	for _, p := range write {
		full := filepath.Join(root, filepath.FromSlash(p))
		if fi, err := os.Lstat(full); err == nil && fi.IsDir() {
			err := filepath.WalkDir(full, func(q string, d fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				rel, _ := filepath.Rel(root, q)
				if !d.IsDir() && !gone[filepath.ToSlash(rel)] {
					return fmt.Errorf("%s is in the way of %s, and no snapshot has it; nothing was changed", filepath.ToSlash(rel), p)
				}
				return nil
			})
			if err != nil {
				return err
			}
		}
		for d := path.Dir(p); d != "."; d = path.Dir(d) {
			if fi, err := os.Lstat(filepath.Join(root, filepath.FromSlash(d))); err == nil && !fi.IsDir() && !gone[d] {
				return fmt.Errorf("%s is in the way of %s, and no snapshot has it; nothing was changed", d, p)
			}
		}
	}
	return nil
}

// restore makes root's files those of commit rev, where tree now is a
// snapshot of them: a file rev lacks is removed, with the folders that
// leaves empty, and the others are written from rev by git restore, which
// leaves the index alone. check runs first.
func restore(ctx context.Context, root, now, rev string) error {
	remove, write, err := changes(ctx, root, now, rev)
	if err != nil {
		return err
	}
	for _, p := range remove {
		if err := os.Remove(filepath.Join(root, filepath.FromSlash(p))); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		for d := path.Dir(p); d != "."; d = path.Dir(d) {
			if os.Remove(filepath.Join(root, filepath.FromSlash(d))) != nil {
				break // not empty
			}
		}
	}
	if len(write) == 0 {
		return nil
	}
	_, err = gitWith(ctx, root, nil, strings.Join(write, "\x00"),
		"--literal-pathspecs", "restore", "--source="+rev, "--worktree", "--pathspec-from-file=-", "--pathspec-file-nul")
	return err
}
