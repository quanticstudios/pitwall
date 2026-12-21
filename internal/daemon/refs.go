package daemon

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// refsEvery is how often refsLoop reads each watched repo's refs.
const refsEvery = 2 * time.Second

// refsLoop watches the refs of every repo a live chat is in: one watch per
// git common dir, so a worktree shares its main checkout's. When a branch
// is made, deleted or moved, or a checkout switches, it reads the branches
// of the repo's tabs again and bumps chatRefs for each chat on the repo,
// which the web's refsChanged push follows. A repo's watch ends at the
// first read after its last chat closes.
func (d *Daemon) refsLoop(ctx context.Context, every time.Duration) {
	prints := map[string]string{} // by common dir
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		d.mu.Lock()
		paths := map[string]string{} // chat: its tab's live path
		tabs := map[string]string{}  // chat: its tab
		for _, ch := range d.st.Chats {
			if w := d.workspace(ch.WorkspaceID); w != nil && !w.Monitor {
				paths[ch.ID], tabs[ch.ID] = d.st.LivePath(*w), w.ID
			}
		}
		d.mu.Unlock()

		repos := map[string][]string{} // common dir: its chats
		commons := map[string]string{} // path: common dir
		for id, path := range paths {
			common, ok := commons[path]
			if !ok {
				common = refsDir(path)
				commons[path] = common
			}
			if common != "" {
				repos[common] = append(repos[common], id)
			}
		}
		var moved []string // chats
		for common, chats := range repos {
			// A repo's first read pushes too: a client may have read its
			// branches since the chat came, before this read.
			sum := refsPrint(common)
			if last, ok := prints[common]; !ok || last != sum {
				moved = append(moved, chats...)
			}
			prints[common] = sum
		}
		maps.DeleteFunc(prints, func(common, _ string) bool { return repos[common] == nil })
		// The branches first, so the session list has the checkout when the push comes.
		read := map[string]bool{}
		for _, id := range moved {
			if !read[tabs[id]] {
				read[tabs[id]] = true
				d.refreshStats(ctx, tabs[id])
			}
		}

		d.mu.Lock()
		d.refRepos = slices.Sorted(maps.Keys(prints))
		maps.DeleteFunc(d.chatRefs, func(id string, _ uint64) bool { _, ok := paths[id]; return !ok })
		if len(moved) > 0 {
			if d.chatRefs == nil {
				d.chatRefs = map[string]uint64{}
			}
			for _, id := range moved {
				d.chatRefs[id]++
			}
			d.changed()
		}
		d.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// refsDir is the git common dir of the repo holding path, which a worktree,
// whose .git is a gitfile, shares with its main checkout; "" outside a repo.
func refsDir(path string) string {
	for dir := path; ; {
		dot := filepath.Join(dir, ".git")
		if fi, err := os.Stat(dot); err == nil {
			if fi.IsDir() {
				return realPath(dot)
			}
			b, err := os.ReadFile(dot)
			gitdir, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir: ")
			if err != nil || !ok {
				return ""
			}
			if !filepath.IsAbs(gitdir) {
				gitdir = filepath.Join(dir, gitdir)
			}
			if c, err := os.ReadFile(filepath.Join(gitdir, "commondir")); err == nil {
				common := strings.TrimSpace(string(c))
				if !filepath.IsAbs(common) {
					common = filepath.Join(gitdir, common)
				}
				return realPath(common)
			}
			return realPath(gitdir) // a submodule's
		}
		up := filepath.Dir(dir)
		if up == dir {
			return ""
		}
		dir = up
	}
}

// realPath is p with its links resolved, so two spellings of a repo share
// one watch.
func realPath(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return filepath.Clean(p)
}

// refsPrint sums what common's branches and checkouts are now: each
// checkout's HEAD, packed-refs, the reftable list and every loose local
// and remote branch.
func refsPrint(common string) string {
	h := sha256.New()
	add := func(name string) {
		if b, err := os.ReadFile(name); err == nil {
			fmt.Fprintf(h, "%s\x00%d\x00", name, len(b))
			h.Write(b)
		}
	}
	add(filepath.Join(common, "HEAD"))
	add(filepath.Join(common, "packed-refs"))
	add(filepath.Join(common, "reftable", "tables.list"))
	wts, _ := os.ReadDir(filepath.Join(common, "worktrees")) // not Glob: common may hold [ or *
	for _, wt := range wts {
		add(filepath.Join(common, "worktrees", wt.Name(), "HEAD"))
	}
	for _, kind := range []string{"heads", "remotes"} { // what listRefs lists
		filepath.WalkDir(filepath.Join(common, "refs", kind), func(p string, e fs.DirEntry, err error) error {
			if err == nil && !e.IsDir() && !strings.HasSuffix(p, ".lock") { // a ref mid-update
				add(p)
			}
			return nil
		})
	}
	return string(h.Sum(nil))
}
