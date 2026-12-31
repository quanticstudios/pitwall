package workfs

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"strings"

	"github.com/quanticstudios/pitwall/internal/gitstat"
	"github.com/quanticstudios/pitwall/internal/pinned"
)

// NewPath splits p, a path for a file a web client adds to a repo, under
// the rules Write has.
func NewPath(p string) ([]string, error) { return split(p, false, true) }

// IgnoredFile is a file git ignores.
type IgnoredFile struct {
	Path string `json:"path"` // slash-separated, from the repo top
	Size int64  `json:"size"`
}

// IgnoredFiles is Ignored's answer.
type IgnoredFiles struct {
	Files     []IgnoredFile
	Skipped   int // listed names left out: a link, not a file, or a name NewPath refuses
	Truncated bool
}

// Ignored lists the files git ignores, at most limit (200 when 0, at most
// 1000), for the person to pick from. A folder that holds nothing else,
// such as node_modules, is left out whole.
func (r *Root) Ignored(ctx context.Context, limit int) (IgnoredFiles, error) {
	limit = limitOrDefault(limit, 200, 1000)
	out := IgnoredFiles{Files: []IgnoredFile{}}
	if !untracked {
		return out, errorf("unsupported", "pitwall lists ignored files on Linux only")
	}
	lctx, cancel := context.WithTimeout(ctx, searchTimeout)
	defer cancel()
	cmd := gitstat.PinnedGit(lctx, r.root, r.repo, "ls-files", "-z", "--others", "--ignored", "--exclude-standard", "--directory", "--no-empty-directory")
	if cmd.Err != nil {
		cmd.Close()
		return out, osErr(cmd.Err, "git")
	}
	pinned.LimitMemory(cmd, listingMemory)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cmd.Close()
		return out, osErr(err, "the listing")
	}
	cmd.Stderr = &limitedBuffer{new(bytes.Buffer), 0}
	if err := cmd.Start(); err != nil {
		return out, osErr(err, "git")
	}
	names := bufio.NewReaderSize(stdout, 8192)
	for seen := 0; ; seen++ {
		name, err := nextName(names)
		if err != nil {
			break
		}
		folder := strings.HasSuffix(name, "/")
		if seen == maxSearchFiles || !folder && len(out.Files) == limit {
			out.Truncated = true
			cancel()
			break
		}
		if folder {
			continue
		}
		size, err := r.ignoredSize(name)
		if Code(err) == "busy" {
			cancel()
			cmd.Wait()
			return out, err
		}
		if err != nil {
			out.Skipped++ // never in a reply or an error: it may be another tree's
			continue
		}
		out.Files = append(out.Files, IgnoredFile{name, size})
	}
	werr := cmd.Wait()
	var pe *pinned.Error
	switch {
	case ctx.Err() != nil:
		return out, ctx.Err()
	case errors.As(werr, &pe):
		return out, werr // the git folder moved while git listed
	case out.Truncated:
		return out, nil
	case lctx.Err() != nil:
		return out, errorf("timeout", "git took too long to list the ignored files")
	case werr != nil:
		return out, errorf("provider", "git could not list the ignored files (%v)", unwrap(werr))
	}
	return out, nil
}

func (r *Root) ignoredSize(name string) (int64, error) {
	parts, err := NewPath(name)
	if err != nil {
		return 0, err
	}
	f, err := r.openFile(parts)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return 0, osErr(err, name)
	}
	return fi.Size(), nil
}
