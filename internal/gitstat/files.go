package gitstat

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// ListFiles lists tracked and untracked (not ignored) files in dir when
// dir is a git work tree, or walks dir skipping dot-prefixed files and folders
// otherwise. Every returned path is slash-separated, relative to dir, and
// verified to resolve inside dir after symlinks are followed.
func ListFiles(ctx context.Context, dir string, maxFiles int) ([]string, error) {
	if maxFiles <= 0 {
		maxFiles = 50000
	}
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	root = filepath.Clean(root)
	if out, err := gitOut(ctx, dir, "rev-parse", "--is-inside-work-tree"); err != nil || strings.TrimSpace(string(out)) != "true" {
		return walkFiles(ctx, dir, root, maxFiles)
	}
	out, err := gitOut(ctx, dir, "-c", "core.quotePath=false", "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	if err != nil {
		return nil, cmp.Or(ctx.Err(), err)
	}
	return gitListedFiles(ctx, dir, root, out, maxFiles)
}

func gitListedFiles(ctx context.Context, dir, root string, out []byte, maxFiles int) ([]string, error) {
	all := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	slices.Sort(all)
	all = slices.Compact(all)
	var files []string
	for _, f := range all {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(files) == maxFiles {
			break
		}
		if f == "" {
			continue
		}
		full := filepath.Join(dir, filepath.FromSlash(f))
		if _, err := os.Lstat(full); err != nil {
			continue
		}
		if !staysInside(root, full) {
			continue
		}
		files = append(files, filepath.ToSlash(f))
	}
	return files, nil
}

func gitOut(ctx context.Context, dir string, args ...string) ([]byte, error) {
	out, err := Command(ctx, dir, args...).Output()
	if ee, ok := err.(*exec.ExitError); ok && len(ee.Stderr) > 0 {
		err = errors.New(strings.TrimSpace(string(ee.Stderr)))
	}
	return out, err
}

func walkFiles(ctx context.Context, dir, root string, limit int) ([]string, error) {
	var files []string
	seen := 0
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		if err != nil {
			if p == dir {
				return err
			}
			return nil
		}
		if p == dir {
			return nil
		}
		if seen++; seen > limit {
			return filepath.SkipAll
		}
		if strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if !staysInside(root, p) {
			return nil
		}
		if rel, err := filepath.Rel(dir, p); err == nil {
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return files, nil
}

// staysInside reports whether full resolves inside root after symlinks.
func staysInside(root, full string) bool {
	resolved, err := filepath.EvalSymlinks(full)
	if err != nil {
		return false
	}
	resolved = filepath.Clean(resolved)
	rel, err := filepath.Rel(root, resolved)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// WithFolders returns files, sorted, with each parent folder appended as a
// path ending in a slash.
func WithFolders(files []string) []string {
	out := slices.Clone(files)
	seen := map[string]bool{}
	for _, f := range files {
		for d := path.Dir(f); d != "." && d != "/" && !seen[d]; d = path.Dir(d) {
			seen[d] = true
			out = append(out, d+"/")
		}
	}
	slices.Sort(out)
	return out
}

// RankMentions ranks paths for an @ mention query, best first, up to limit.
func RankMentions(paths []string, q string, limit int) []string {
	if limit <= 0 {
		limit = 50
	}
	if q == "" || strings.HasSuffix(q, "/") {
		var rows []string
		for _, p := range paths {
			rest, ok := strings.CutPrefix(p, q)
			if ok && rest != "" && !strings.Contains(strings.TrimSuffix(rest, "/"), "/") {
				rows = append(rows, p)
			}
		}
		slices.SortStableFunc(rows, func(a, b string) int {
			return boolInt(!strings.HasSuffix(a, "/")) - boolInt(!strings.HasSuffix(b, "/"))
		})
		return rows[:min(len(rows), limit)]
	}
	rows, _ := RankPaths(paths, q, limit)
	exact := func(p string) int {
		return boolInt(!strings.EqualFold(path.Base(strings.TrimSuffix(p, "/")), q))
	}
	slices.SortStableFunc(rows, func(a, b string) int { return exact(a) - exact(b) })
	return rows
}

// RankPaths returns the files every whitespace-separated word of query
// matches, best first and at most limit, plus the total match count.
func RankPaths(files []string, query string, limit int) ([]string, int) {
	words := strings.Fields(strings.ToLower(query))
	if len(words) == 0 {
		return files[:min(len(files), limit)], len(files)
	}
	type scored struct {
		f string
		n int
	}
	var out []scored
	for _, f := range files {
		base := path.Base(strings.TrimSuffix(f, "/"))
		total := 0
		for _, w := range words {
			n := FuzzyMatch(w, f)
			if n < 0 {
				total = -1
				break
			}
			total += n + max(FuzzyMatch(w, base), 0)
		}
		if total >= 0 {
			out = append(out, scored{f, total})
		}
	}
	slices.SortStableFunc(out, func(a, b scored) int { return cmp.Or(b.n-a.n, len(a.f)-len(b.f)) })
	rows := make([]string, min(len(out), limit))
	for i := range rows {
		rows[i] = out[i].f
	}
	return rows, len(out)
}

// FuzzyMatch scores q against s, ignoring case: -1 unless q's characters appear
// in s in order. As in fzf, each matched character scores 1, 8 more at the
// start of a word and 6 more right after the previous match; a gap between
// matches costs 3, and 1 more for each character past the first.
func FuzzyMatch(q, s string) int {
	if q == "" {
		return 0
	}
	q, s = strings.ToLower(q), strings.ToLower(s)
	const none = -1 << 30
	prev := make([]int, len(s))
	cur := make([]int, len(s))
	for j := range len(q) {
		gap := none
		for i := range len(s) {
			if j > 0 && i >= 2 && prev[i-2] != none {
				gap = max(gap, prev[i-2]+i-2)
			}
			cur[i] = none
			if s[i] != q[j] {
				continue
			}
			pts := 1
			if i == 0 || !isWordChar(s[i-1]) {
				pts += 8
			}
			if j == 0 {
				cur[i] = pts
				continue
			}
			c := none
			if i > 0 && prev[i-1] != none {
				c = prev[i-1] + 6
			}
			if gap != none {
				c = max(c, gap-i-1)
			}
			if c != none {
				cur[i] = c + pts
			}
		}
		prev, cur = cur, prev
	}
	out := -1
	for _, n := range prev {
		out = max(out, n)
	}
	return out
}

func isWordChar(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= '0' && c <= '9'
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
