package gitstat

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/quanticstudios/pitwall/internal/logs"
	"github.com/quanticstudios/pitwall/internal/pinned"
)

// Handoff is the git half of a chat that moves to another machine
// (threads PG-13, docs/designs/eng-3894/handoff.md): the commits its
// folder has over Base, as a git bundle, and what is not committed, as a
// binary patch against Head holding the bytes git add would store.
// Ignored files stay behind.
type Handoff struct {
	Format       int    `json:"format"`
	ObjectFormat string `json:"objectFormat"`
	// Capture is "per-file": each file is read once, whole, but two files
	// one save changed can land on either side of the export.
	Capture string `json:"capture"`
	Branch  string `json:"branch,omitempty"`
	Head    string `json:"head"`
	Base    string `json:"base,omitempty"`
	Bundle  []byte `json:"bundle,omitempty"`
	Patch   []byte `json:"patch,omitempty"`
	// Skipped are names left out, keeping HEAD's entry: not valid UTF-8,
	// or an untracked repo inside the work tree, named with a final slash.
	Skipped []string `json:"skipped,omitempty"`
	// Submodules keep HEAD's gitlinks; their own changes are not carried.
	Submodules []string `json:"submodules,omitempty"`
}

// HandoffFormat is the format ExportHandoff writes. A handoff without one
// is v0.5's and means the same.
const HandoffFormat = 1

// ErrHandoffSize means the bundle and patch together pass the limit.
var ErrHandoffSize = errors.New("the commits and changes are over the handoff limit")

// exportError is a refusal with the web protocol's code.
type exportError struct{ code, msg string }

func (e *exportError) Error() string { return e.msg }

// Code is the web protocol's code for e.
func (e *exportError) Code() string { return e.code }

func refuse(code, format string, a ...any) error {
	return &exportError{code, fmt.Sprintf(format, a...)}
}

// exportStep, when set, runs at each step of an export, so tests can
// change the repo in between: "bundle" before bundle create, "open"
// before a name's open, "read" after each read of a file, "attributes"
// once they are read, "tree" once the private index is made.
var exportStep func(step, name string)

func stepped(step, name string) {
	if exportStep != nil {
		exportStep(step, name)
	}
}

// ExportHandoff reads the Handoff of the repo top root holds, r's
// (pinned.Repo.Open): its commits since the merge base with its upstream,
// else its default branch, and its tracked and untracked changes. Every git
// runs through PinnedGit, and pitwall never runs add: it reads each file
// through handles, without following a link, applies git's end-of-line
// rules itself, and builds the patch's tree in a private index, so no
// filter or other program of the repo's runs. Git reads a copy of the
// index and writes objects to a private folder, so the export writes
// nothing in the repo. Bundle and Patch together stay within limit bytes.
func ExportHandoff(ctx context.Context, root *os.Root, r pinned.Repo, limit int) (Handoff, error) {
	x := &exporter{ctx: ctx, root: root, r: r, dirs: map[string]*os.Root{}}
	defer x.close()
	tmp, err := os.MkdirTemp("", "pitwall-handoff-")
	if err != nil {
		return Handoff{}, err
	}
	defer removeTemp(tmp)
	if err := os.Mkdir(filepath.Join(tmp, "objects"), 0o700); err != nil {
		return Handoff{}, err
	}
	// why: git writes objects through the repo's objects folder by path, which an agent can point elsewhere; reads go through it as an alternate.
	x.tmp, x.env = tmp, []string{
		"GIT_INDEX_FILE=" + filepath.Join(tmp, "index.real"),
		"GIT_OBJECT_DIRECTORY=" + filepath.Join(tmp, "objects"),
		"GIT_ALTERNATE_OBJECT_DIRECTORIES=" + quoteAlternate(filepath.Join(r.CommonDir, "objects")),
	}
	h, err := x.export(limit)
	if err != nil && ctx.Err() != nil {
		return Handoff{}, ctx.Err()
	}
	return h, err
}

// headEntry is a path's entry in HEAD's tree.
type headEntry struct {
	mode, oid string
	size      int64
}

// change is a path whose entry in the patch's tree differs from HEAD's:
// data and mode, or a deletion.
type change struct {
	name, mode, oid string
	data            []byte
	deleted         bool
	convert         bool // a regular file whose end-of-line rules apply
	head            headEntry
	inHead          bool
}

type exporter struct {
	ctx  context.Context
	root *os.Root
	r    pinned.Repo
	dirs map[string]*os.Root // folders opened, by slash path; nil for one that is not there
	tmp  string              // the private folder: index copy, private index, objects
	env  []string            // added to every git: the index copy and the private objects
	of   string              // object format
	room int                 // bytes of changed files still to read

	autocrlf           string
	filemode, symlinks bool
}

func (x *exporter) close() {
	for _, d := range x.dirs {
		if d != nil {
			d.Close()
		}
	}
}

func (x *exporter) export(limit int) (Handoff, error) {
	h := Handoff{Format: HandoffFormat, Capture: "per-file"}
	// why: before any git, which would read the files checkState refuses.
	if err := x.r.Check(x.root); err != nil {
		return h, err
	}
	if err := x.checkState(); err != nil {
		return h, err
	}
	head, err := x.out(nil, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	if err != nil {
		if exitCode(err) == 1 && x.ctx.Err() == nil {
			return h, refuse("invalid", "the repo has no commits")
		}
		return h, err
	}
	h.Head = head
	if h.ObjectFormat, err = x.out(nil, "rev-parse", "--show-object-format"); err != nil {
		return h, err
	}
	if x.of = h.ObjectFormat; x.of != "sha1" && x.of != "sha256" {
		return h, refuse("unsupported", "pitwall does not export a repo with object format %s", x.of)
	}
	if err := x.copyIndex(head); err != nil {
		return h, err
	}
	if u, err := x.out(nil, "ls-files", "-u", "-z"); err != nil {
		return h, err
	} else if u != "" {
		return h, refuse("unsupported", "the index has unmerged files: finish the merge first")
	}
	branchRef, err := x.out(nil, "symbolic-ref", "--quiet", "HEAD")
	if err != nil && (exitCode(err) != 1 || x.ctx.Err() != nil) {
		return h, err
	}
	h.Branch = strings.TrimPrefix(branchRef, "refs/heads/")
	if base, err := x.base(branchRef); err != nil {
		return h, err
	} else if base != "" {
		if mb, err := x.out(nil, "merge-base", head, base); err == nil {
			h.Base = mb
		}
	}
	if h.Base == "" {
		if shallow, err := x.out(nil, "rev-parse", "--is-shallow-repository"); err != nil {
			return h, err
		} else if shallow == "true" {
			return h, refuse("unsupported", "the repo is shallow and its branch has no base here: push the branch first")
		}
	}
	stepped("bundle", "")
	if h.Head != h.Base {
		args := []string{"bundle", "create", "--quiet", "-", "HEAD"}
		if h.Base != "" {
			args = append(args, "^"+h.Base)
		}
		h.Bundle, err = x.stream(limit, nil, args...)
		if errors.Is(err, ErrHandoffSize) && h.Base == "" {
			return h, fmt.Errorf("%w: the branch has no upstream or default branch to start from, so its whole history is in the bundle; push the branch first", ErrHandoffSize)
		}
		if err != nil {
			return h, err
		}
		// why: bundle create reads HEAD itself; a move and a move back before the last check would bundle another commit.
		if bundleHead(h.Bundle) != head {
			return h, refuse("conflict", "HEAD moved during the export: export again once the chat is idle")
		}
	}
	x.room = limit - len(h.Bundle)
	if err := x.readConfig(); err != nil {
		return h, err
	}
	tree, err := x.headTree(head, &h)
	if err != nil {
		return h, err
	}
	changes, err := x.changes(tree, &h)
	if err != nil {
		return h, err
	}
	t, err := x.writeTree(head, changes)
	if err != nil {
		return h, err
	}
	// why: with an index entry that looks clean, diff reads the work tree's file by path in place of HEAD's blob; no index, no such entry.
	noIndex := []string{"GIT_INDEX_FILE=" + filepath.Join(x.tmp, "no-index")}
	if h.Patch, err = x.stream(limit-len(h.Bundle), noIndex, "diff-tree", "-p", "--binary", "--full-index", "--no-ext-diff", "--no-textconv", "--no-color", "--no-renames", head, t); err != nil {
		return h, err
	}
	if now, err := x.out(nil, "rev-parse", "--verify", "--quiet", "HEAD^{commit}"); err != nil {
		return h, err
	} else if now != head {
		return h, refuse("conflict", "HEAD moved during the export: export again once the chat is idle")
	}
	return h, x.ctx.Err()
}

// checkState refuses a merge, rebase, cherry-pick, revert or bisect in
// progress, looked up through the git folder's handle, and an index that
// is not a regular file, which git would follow or block on.
func (x *exporter) checkState() error {
	gd, _, err := pinned.Open(x.r.GitDir)
	if err != nil {
		return err
	}
	defer gd.Close()
	for _, s := range []struct{ name, op string }{
		{"MERGE_HEAD", "merge"}, {"rebase-merge", "rebase"}, {"rebase-apply", "rebase"},
		{"CHERRY_PICK_HEAD", "cherry-pick"}, {"REVERT_HEAD", "revert"}, {"BISECT_LOG", "bisect"},
	} {
		if _, err := gd.Lstat(s.name); err == nil {
			return refuse("unsupported", "a %s is in progress: finish the %s first", s.op, s.op)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	cd, _, err := pinned.Open(x.r.CommonDir)
	if err != nil {
		return err
	}
	defer cd.Close()
	// why: git reads alternates wherever a link there leads and quotes its lines; the agent can write the file.
	if _, err := cd.Lstat(filepath.Join("objects", "info", "alternates")); err == nil {
		return refuse("unsupported", "the repo borrows objects from another (objects/info/alternates): pitwall does not export it")
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// maxIndex bounds the copy of the repo's index.
var maxIndex int64 = 1 << 30

// copyIndex copies .git/index, read through the git folder's handle without
// following a link or waiting on a FIFO, to the private folder, where every
// git reads it: git opens the index by path. An index that is not a
// regular file is left out and HEAD stands for it.
func (x *exporter) copyIndex(head string) error {
	gd, _, err := pinned.Open(x.r.GitDir)
	if err != nil {
		return err
	}
	defer gd.Close()
	src, _, _, err := pinned.OpenFile(gd, "index")
	var pe *pinned.Error
	switch {
	case errors.Is(err, fs.ErrNotExist), errors.As(err, &pe) && pe.Code() == "invalid":
		return x.run(x.ctx, nil, nil, io.Discard, "read-tree", head)
	case err != nil:
		return refuse("conflict", "the repo's index changed while pitwall read it")
	}
	defer src.Close()
	dst, err := os.OpenFile(filepath.Join(x.tmp, "index.real"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	n, err := io.Copy(dst, io.LimitReader(src, maxIndex+1))
	if err = errors.Join(err, dst.Close()); err != nil {
		return err
	}
	if n > maxIndex {
		return refuse("tooLarge", "the repo's index is over %d MiB", maxIndex>>20)
	}
	return nil
}

// quoteAlternate quotes p as git reads an entry of
// GIT_ALTERNATE_OBJECT_DIRECTORIES, so a colon in it splits nothing.
func quoteAlternate(p string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(p) + `"`
}

// bundleHead is the object ID of the one ref, HEAD, a bundle of HEAD
// names in its header; "" for any other header.
func bundleHead(b []byte) string {
	header, _, ok := bytes.Cut(b, []byte("\n\n"))
	if !ok {
		return ""
	}
	var refs []string
	for _, line := range strings.Split(string(header), "\n")[1:] {
		if !strings.HasPrefix(line, "@") && !strings.HasPrefix(line, "-") {
			refs = append(refs, line)
		}
	}
	if len(refs) != 1 {
		return ""
	}
	oid, name, _ := strings.Cut(refs[0], " ")
	if name != "HEAD" {
		return ""
	}
	return oid
}

// base is the ref the bundle starts from, a remote's, which the receiving
// side can fetch: the branch's upstream, else origin's default branch,
// then its main or master. "" for none.
func (x *exporter) base(branchRef string) (string, error) {
	if branchRef != "" {
		if up, err := x.out(nil, "rev-parse", "--verify", "--quiet", "--symbolic-full-name", "@{upstream}"); err == nil && strings.HasPrefix(up, "refs/remotes/") {
			return up, nil
		}
	}
	def, err := x.out(nil, "symbolic-ref", "--quiet", "refs/remotes/origin/HEAD")
	if err != nil && (exitCode(err) != 1 || x.ctx.Err() != nil) {
		return "", err
	}
	names := []string{strings.TrimPrefix(def, "refs/remotes/origin/"), "main", "master"}
	for _, name := range names {
		if name == "" {
			continue
		}
		ref := "refs/remotes/origin/" + name
		if _, err := x.out(nil, "rev-parse", "--verify", "--quiet", ref); err == nil {
			return ref, nil
		} else if exitCode(err) != 1 || x.ctx.Err() != nil {
			return "", err
		}
	}
	return "", nil
}

// readConfig reads core.autocrlf, core.filemode and core.symlinks, as git
// add would see them.
func (x *exporter) readConfig() error {
	out, err := x.outBytes(nil, nil, "config", "-z", "--get-regexp", coreConfigKeys)
	if err != nil && exitCode(err) != 1 {
		return err
	}
	x.autocrlf, x.filemode, x.symlinks = parseCoreConfig(out)
	return nil
}

// coreConfigKeys is the config --get-regexp pattern parseCoreConfig reads.
const coreConfigKeys = `^core\.(autocrlf|filemode|symlinks)$`

// parseCoreConfig reads config -z --get-regexp coreConfigKeys: autocrlf
// as false, input or true, and git's defaults for the keys not set.
func parseCoreConfig(out []byte) (autocrlf string, filemode, symlinks bool) {
	autocrlf, filemode, symlinks = "false", true, true
	for _, kv := range bytes.Split(out, []byte{0}) {
		if len(kv) == 0 {
			continue
		}
		key, value, hasValue := strings.Cut(string(kv), "\n")
		if !hasValue {
			value = "true"
		}
		value = strings.ToLower(value)
		switch key {
		case "core.autocrlf":
			autocrlf = "false"
			if value == "input" {
				autocrlf = "input"
			} else if gitBool(value) {
				autocrlf = "true"
			}
		case "core.filemode":
			filemode = gitBool(value)
		case "core.symlinks":
			symlinks = gitBool(value)
		}
	}
	return autocrlf, filemode, symlinks
}

func gitBool(v string) bool {
	switch v {
	case "true", "yes", "on":
		return true
	}
	n, err := strconv.Atoi(v)
	return err == nil && n != 0
}

// headTree is HEAD's entries by path, its gitlinks listed in h.
func (x *exporter) headTree(head string, h *Handoff) (map[string]headEntry, error) {
	out, err := x.outBytes(nil, nil, "ls-tree", "-r", "-z", "-l", "--full-tree", head)
	if err != nil {
		return nil, err
	}
	tree := map[string]headEntry{}
	for _, rec := range bytes.Split(out, []byte{0}) {
		meta, name, ok := strings.Cut(string(rec), "\t")
		f := strings.Fields(meta)
		if !ok || len(f) != 4 {
			continue
		}
		size, _ := strconv.ParseInt(f[3], 10, 64)
		tree[name] = headEntry{mode: f[0], oid: f[2], size: size}
		if f[0] == "160000" {
			h.Submodules = append(h.Submodules, name)
		}
	}
	return tree, nil
}

// changes reads every name git lists, tracked and untracked, and answers
// the paths whose entry differs from HEAD's.
func (x *exporter) changes(tree map[string]headEntry, h *Handoff) ([]change, error) {
	out, err := x.outBytes(nil, nil, "ls-files", "-z", "-t", "--cached", "--others", "--exclude-standard")
	if err != nil {
		return nil, err
	}
	var changes []change
	listed := map[string]bool{}
	ids := map[pinned.ID]string{}
	for _, rec := range bytes.Split(out, []byte{0}) {
		tag, name, ok := strings.Cut(string(rec), " ")
		if !ok || listed[name] {
			continue
		}
		listed[name] = true
		he, inHead := tree[name]
		switch {
		case he.mode == "160000", tag == "S" && inHead:
			continue // a gitlink, or a sparse checkout's file: HEAD's entry stays
		case !utf8.ValidString(name), strings.HasSuffix(name, "/"):
			h.Skipped = append(h.Skipped, name) // a bad name, or an untracked repo inside, which git add would make a gitlink
			continue
		}
		if err := x.ctx.Err(); err != nil {
			return nil, err
		}
		c, err := x.read(name, he, inHead, ids)
		if err != nil {
			return nil, err
		}
		if c != nil {
			changes = append(changes, *c)
		}
	}
	for name := range tree {
		if !listed[name] && tree[name].mode != "160000" { // a gitlink keeps HEAD's entry, staged removal included
			changes = append(changes, change{name: name, deleted: true, head: tree[name], inHead: true})
		}
	}
	return x.convert(changes)
}

// read is name's change, nil when it has none.
func (x *exporter) read(name string, he headEntry, inHead bool, ids map[pinned.ID]string) (*change, error) {
	gone := func() (*change, error) {
		if !inHead {
			return nil, nil
		}
		return &change{name: name, deleted: true, head: he, inHead: true}, nil
	}
	dir, base, err := x.parent(name)
	if err != nil {
		return nil, err
	}
	if dir == nil {
		return gone() // a folder on the way is missing, a file or a link: git add drops the name
	}
	fi, err := dir.Lstat(base)
	if errors.Is(err, fs.ErrNotExist) {
		return gone()
	} else if err != nil {
		return nil, err
	}
	c := &change{name: name, head: he, inHead: inHead}
	stepped("open", name)
	switch fi.Mode().Type() {
	case fs.ModeSymlink:
		target, err := dir.Readlink(base)
		if err != nil {
			return nil, refuse("conflict", "%s changed while pitwall read it", name)
		}
		c.mode, c.data = "120000", []byte(filepath.ToSlash(target))
		if err := x.charge(len(c.data)); err != nil {
			return nil, err
		}
	case 0:
		f, id, links, err := pinned.OpenFile(dir, base)
		if err != nil {
			return nil, refuse("conflict", "%s changed while pitwall read it", name)
		}
		defer f.Close()
		// why: the file Lstat saw can be swapped before the open; mode and size are the opened file's.
		if fi, err = f.Stat(); err != nil {
			return nil, err
		}
		if other, ok := ids[id]; ok {
			return nil, refuse("unsupported", "%s and %s are one file, which cannot carry two contents", other, name)
		}
		ids[id] = name
		asLink := !x.symlinks && he.mode == "120000"
		switch {
		case asLink:
			c.mode = "120000" // git checked the link out as a file holding its target
		case x.filemode && fi.Mode()&0o100 != 0:
			c.mode = "100755"
		case x.filemode:
			c.mode = "100644"
		case inHead && (he.mode == "100644" || he.mode == "100755"):
			c.mode = he.mode
		default:
			c.mode = "100644"
		}
		if inHead && he.mode == c.mode && he.size == fi.Size() {
			var oid string
			err := x.stable(f, name, func(r io.Reader) error {
				var err error
				oid, err = hashReader(x.of, r, fi.Size())
				return err
			})
			if err != nil {
				return nil, err
			}
			if oid == he.oid {
				return nil, nil // the bytes HEAD has, so git add would store them unchanged
			}
		}
		// why: a second name could be a file the agent may not read, linked in (README A6).
		if links > 1 {
			return nil, refuse("refused", "%s has more than one link; pitwall does not export such files", name)
		}
		err = x.stable(f, name, func(r io.Reader) error {
			var err error
			c.data, err = io.ReadAll(io.LimitReader(r, int64(x.room)+1))
			return err
		})
		if err != nil {
			return nil, err
		}
		if err := x.charge(len(c.data)); err != nil {
			return nil, err
		}
		c.convert = !asLink
	default:
		return gone() // a folder where HEAD had a file: git add lists the files in it on their own
	}
	return c, nil
}

// charge counts n bytes of changed files against the limit.
func (x *exporter) charge(n int) error {
	if n > x.room {
		return ErrHandoffSize
	}
	x.room -= n
	return nil
}

// stable reads f from its start with read, and again if its size or
// modification time moved meanwhile; a second move is conflict: a file is
// never sent torn.
func (x *exporter) stable(f *os.File, name string, read func(io.Reader) error) error {
	for try := 0; ; try++ {
		before, err := f.Stat()
		if err != nil {
			return err
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return err
		}
		if err := read(f); err != nil {
			return err
		}
		stepped("read", name)
		after, err := f.Stat()
		if err != nil {
			return err
		}
		if after.Size() == before.Size() && after.ModTime().Equal(before.ModTime()) {
			return nil
		}
		if try == 1 {
			return refuse("conflict", "%s changed while pitwall read it: export again once the chat is idle", name)
		}
	}
}

// parent opens the folder that holds name, a slash path, through handles
// from the top, and answers it with name's last element: nil when a
// folder on the way is missing or is not exactly a folder.
func (x *exporter) parent(name string) (*os.Root, string, error) {
	dir, base := path.Split(name)
	dir = strings.TrimSuffix(dir, "/")
	if dir == "" {
		return x.root, base, nil
	}
	if d, ok := x.dirs[dir]; ok {
		return d, base, nil
	}
	up, last, err := x.parent(dir)
	if err != nil || up == nil {
		return nil, base, err
	}
	d, err := pinned.OpenDir(up, last)
	var pe *pinned.Error
	switch {
	case errors.As(err, &pe) && pe.Code() == "conflict":
		return nil, base, refuse("conflict", "%s changed while pitwall read it", dir)
	case err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.As(err, &pe):
		return nil, base, err
	}
	x.dirs[dir] = d // nil for a name that is not a folder
	return d, base, nil
}

// convert reads the attributes of the changed regular files once, refuses
// the conversions pitwall does not run, applies git's end-of-line rules,
// and drops the files whose blob is HEAD's after all.
func (x *exporter) convert(changes []change) ([]change, error) {
	var in bytes.Buffer
	for _, c := range changes {
		if c.convert {
			in.WriteString(c.name)
			in.WriteByte(0)
		}
	}
	attrs := map[string]map[string]string{}
	if in.Len() > 0 {
		out, err := x.outBytes(nil, &in, "check-attr", "-z", "--stdin", "text", "eol", "crlf", "filter", "ident", "working-tree-encoding")
		if err != nil {
			return nil, err
		}
		f := bytes.Split(out, []byte{0})
		for i := 0; i+2 < len(f); i += 3 {
			name := string(f[i])
			if attrs[name] == nil {
				attrs[name] = map[string]string{}
			}
			attrs[name][string(f[i+1])] = string(f[i+2])
		}
	}
	stepped("attributes", "")
	var converted []string
	for _, c := range changes {
		a := attrs[c.name]
		if c.convert && (set(a["filter"]) || set(a["ident"]) || set(a["working-tree-encoding"])) {
			converted = append(converted, c.name)
		}
	}
	if len(converted) > 0 {
		return nil, refuse("unsupported", "git would convert these files with a program or an encoding pitwall does not run: %s", strings.Join(converted, ", "))
	}
	out := changes[:0]
	for _, c := range changes {
		if c.convert {
			a := attrs[c.name]
			data, err := toGit(crlfAction(a["text"], a["crlf"], a["eol"], x.autocrlf), c.data, func() (bool, error) { return x.headHasCRLF(c) })
			if err != nil {
				return nil, err
			}
			x.room += len(c.data) - len(data)
			c.data = data
		}
		if !c.deleted {
			c.oid = blobID(x.of, c.data)
			if c.inHead && c.oid == c.head.oid && c.mode == c.head.mode {
				x.room += len(c.data)
				continue
			}
		}
		out = append(out, c)
	}
	return out, nil
}

// set reports whether a check-attr value asks for something.
func set(v string) bool { return v != "" && v != "unspecified" && v != "unset" }

// headHasCRLF is git's has_crlf_in_index for c, with HEAD as the index:
// HEAD's blob is text holding a CRLF.
func (x *exporter) headHasCRLF(c change) (bool, error) {
	if !c.inHead || c.head.mode == "120000" || c.head.mode == "160000" {
		return false, nil
	}
	var s textStat
	if err := x.run(x.ctx, nil, nil, &s, "cat-file", "blob", c.head.oid); err != nil {
		return false, err
	}
	s.end()
	return !s.binary() && s.crlf > 0, nil
}

// writeTree writes the changed blobs to the private objects and builds
// the patch's tree in a private index, both under the temp folder, which
// ExportHandoff removes through its parent's handle.
func (x *exporter) writeTree(head string, changes []change) (string, error) {
	env := []string{"GIT_INDEX_FILE=" + filepath.Join(x.tmp, "index")}
	if err := x.run(x.ctx, env, nil, io.Discard, "read-tree", head); err != nil {
		return "", err
	}
	stepped("tree", "")
	zero := strings.Repeat("0", len(head))
	var info bytes.Buffer
	for _, c := range changes {
		if c.deleted {
			fmt.Fprintf(&info, "0 %s\t%s\x00", zero, c.name)
		}
	}
	for _, c := range changes {
		if c.deleted {
			continue
		}
		oid, err := x.out(bytes.NewReader(c.data), "hash-object", "-w", "--no-filters", "--stdin")
		if err != nil {
			return "", err
		}
		if oid != c.oid {
			return "", fmt.Errorf("git stored %s as %s, pitwall hashed %s", c.name, oid, c.oid)
		}
		fmt.Fprintf(&info, "%s %s\t%s\x00", c.mode, c.oid, c.name)
	}
	if info.Len() > 0 {
		if err := x.run(x.ctx, env, &info, io.Discard, "update-index", "-z", "--add", "--replace", "--index-info"); err != nil {
			return "", err
		}
	}
	var t bytes.Buffer
	if err := x.run(x.ctx, env, nil, &t, "write-tree"); err != nil {
		return "", err
	}
	return strings.TrimSpace(t.String()), nil
}

// removeTemp removes the private folder tmp through its parent's handle,
// which follows no link.
func removeTemp(tmp string) {
	parent, err := os.OpenRoot(filepath.Dir(tmp))
	if err != nil {
		return
	}
	defer parent.Close()
	parent.RemoveAll(filepath.Base(tmp))
}

// exportEnv is added to every git the export starts: no lock files, and
// no lazy fetch, which a promisor remote the agent added after the
// runner's config scan would answer with a program of its own.
var exportEnv = []string{"GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1"}

// run runs git with args through PinnedGit, env added, in and out its
// standard input and output. What git prints on a failure goes to the
// daemon's log, not to the client: it can quote files git read.
func (x *exporter) run(ctx context.Context, env []string, in io.Reader, out io.Writer, args ...string) error {
	cmd := PinnedGit(ctx, x.root, x.r, args...)
	cmd.Env = append(append(append(cmd.Env, exportEnv...), x.env...), env...) // exec keeps a variable's last copy, so env overrides x.env
	var stderr bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = in, out, &limited{w: &stderr, n: 4 << 10}
	err := cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		if msg := strings.TrimSpace(stderr.String()); msg != "" && ctx.Err() == nil {
			log.Printf("handoff: git %s: %s", args[0], logs.Redact(msg))
		}
		return fmt.Errorf("git %s failed: %w", args[0], err)
	}
	return err
}

// out is git's standard output, trimmed; in feeds its input.
func (x *exporter) out(in io.Reader, args ...string) (string, error) {
	b, err := x.outBytes(nil, in, args...)
	return strings.TrimSpace(string(b)), err
}

// maxListing bounds what one git's standard output may hold: the names
// of a repo and their attributes take memory the 8 MiB limit does not
// count.
var maxListing = 64 << 20

func (x *exporter) outBytes(env []string, in io.Reader, args ...string) ([]byte, error) {
	return x.capture(maxListing, refuse("tooLarge", "git %s lists more than %d MiB, more names than pitwall exports", args[0], maxListing>>20), env, in, args...)
}

// stream is git's standard output, at most limit bytes: past them it
// stops git and answers ErrHandoffSize.
func (x *exporter) stream(limit int, env []string, args ...string) ([]byte, error) {
	return x.capture(limit, ErrHandoffSize, env, nil, args...)
}

// capture is git's standard output, at most limit bytes: past them it
// stops git and answers over.
func (x *exporter) capture(limit int, over error, env []string, in io.Reader, args ...string) ([]byte, error) {
	ctx, cancel := context.WithCancel(x.ctx)
	defer cancel()
	w := &capped{limit: limit, cancel: cancel}
	err := x.run(ctx, env, in, w, args...)
	if w.full {
		return nil, over
	}
	return w.buf, err
}

// capped holds at most limit bytes. It embeds no buffer, so io.Copy has
// no ReadFrom to go around Write with.
type capped struct {
	buf    []byte
	limit  int
	full   bool
	cancel func()
}

func (c *capped) Write(p []byte) (int, error) {
	if len(p) > c.limit-len(c.buf) {
		c.full = true
		if c.cancel != nil {
			c.cancel()
		}
		return 0, ErrHandoffSize
	}
	c.buf = append(c.buf, p...)
	return len(p), nil
}

// limited keeps the first n bytes written and drops the rest.
type limited struct {
	w io.Writer
	n int
}

func (l *limited) Write(p []byte) (int, error) {
	if k := min(len(p), l.n); k > 0 {
		l.w.Write(p[:k])
		l.n -= k
	}
	return len(p), nil
}

func newHash(of string) hash.Hash {
	if of == "sha256" {
		return sha256.New()
	}
	return sha1.New()
}

// blobID is the object ID git gives data as a blob.
func blobID(of string, data []byte) string {
	h := newHash(of)
	fmt.Fprintf(h, "blob %d\x00", len(data))
	h.Write(data)
	return hex.EncodeToString(h.Sum(nil))
}

// hashReader is blobID of size bytes read from r; a different length is
// an error.
func hashReader(of string, r io.Reader, size int64) (string, error) {
	h := newHash(of)
	fmt.Fprintf(h, "blob %d\x00", size)
	n, err := io.Copy(h, io.LimitReader(r, size+1))
	if err != nil {
		return "", err
	}
	if n != size {
		return "", nil // the file moved; stable reads it again
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// End-of-line conversion on the way into git, as git's convert.c does it
// (convert_attrs, crlf_to_git, gather_stats).

type crlfMode int

const (
	crlfUndefined crlfMode = iota
	crlfBinary
	crlfText
	crlfTextInput
	crlfTextCRLF
	crlfAuto
	crlfAutoInput
	crlfAutoCRLF
)

// checkCRLF is git_path_check_crlf for a check-attr value.
func checkCRLF(v string) crlfMode {
	switch v {
	case "set":
		return crlfText
	case "unset":
		return crlfBinary
	case "input":
		return crlfTextInput
	case "auto":
		return crlfAuto
	}
	return crlfUndefined
}

// crlfAction is convert_attrs's decision for a path with these values of
// the text, crlf and eol attributes, under core.autocrlf.
func crlfAction(text, crlf, eol, autocrlf string) crlfMode {
	a := checkCRLF(text)
	if a == crlfUndefined {
		a = checkCRLF(crlf)
	}
	if a != crlfBinary {
		switch {
		case a == crlfAuto && eol == "lf":
			a = crlfAutoInput
		case a == crlfAuto && eol == "crlf":
			a = crlfAutoCRLF
		case eol == "lf":
			a = crlfTextInput
		case eol == "crlf":
			a = crlfTextCRLF
		}
	}
	if a == crlfText {
		a = crlfTextInput // on the way in both strip CRs alike
	}
	if a == crlfUndefined {
		switch autocrlf {
		case "true":
			a = crlfAutoCRLF
		case "input":
			a = crlfAutoInput
		default:
			a = crlfBinary
		}
	}
	return a
}

// toGit is crlf_to_git: data with each CRLF made LF where the action says
// so. An auto action leaves binary data alone, and a file whose HEAD blob
// already holds a CRLF (headCRLF).
func toGit(a crlfMode, data []byte, headCRLF func() (bool, error)) ([]byte, error) {
	if a == crlfBinary || len(data) == 0 {
		return data, nil
	}
	var s textStat
	s.Write(data)
	s.end()
	if s.crlf == 0 {
		return data, nil
	}
	if a == crlfAuto || a == crlfAutoInput || a == crlfAutoCRLF {
		if s.binary() {
			return data, nil
		}
		if has, err := headCRLF(); err != nil || has {
			return data, err
		}
	}
	out := make([]byte, 0, len(data)-s.crlf)
	for i, c := range data {
		if c == '\r' && i+1 < len(data) && data[i+1] == '\n' {
			continue
		}
		out = append(out, c)
	}
	return out, nil
}

// textStat is git's gather_stats, fed in pieces.
type textStat struct {
	nul, lonecr, lonelf, crlf, printable, nonprintable int
	cr                                                 bool // the last byte was a CR not yet counted
	last                                               byte
	n                                                  int
}

func (s *textStat) Write(p []byte) (int, error) {
	for _, c := range p {
		s.n++
		s.last = c
		if s.cr {
			s.cr = false
			if c == '\n' {
				s.crlf++
				continue
			}
			s.lonecr++
		}
		switch {
		case c == '\r':
			s.cr = true
		case c == '\n':
			s.lonelf++
		case c == 127:
			s.nonprintable++
		case c < 32:
			switch c {
			case '\b', '\t', '\033', '\014':
				s.printable++
			case 0:
				s.nul++
				s.nonprintable++
			default:
				s.nonprintable++
			}
		default:
			s.printable++
		}
	}
	return len(p), nil
}

// end counts a CR at the very end, and, as git does, a final ^Z as no
// nonprintable.
func (s *textStat) end() {
	if s.cr {
		s.lonecr++
		s.cr = false
	}
	if s.n > 0 && s.last == '\032' {
		s.nonprintable--
	}
}

// binary is convert_is_binary.
func (s *textStat) binary() bool {
	return s.lonecr > 0 || s.nul > 0 || s.printable>>7 < s.nonprintable
}
