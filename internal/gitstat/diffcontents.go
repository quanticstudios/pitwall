package gitstat

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"slices"
	"strings"
	"syscall"
	"unicode/utf8"
)

// FileContents contains either text or bytes (base64 on the wire).
type FileContents struct {
	Text      *string `json:"text,omitempty"`
	Data      []byte  `json:"data,omitempty"`
	MimeType  string  `json:"mimeType,omitempty"`
	StartLine int     `json:"startLine,omitempty"`
	Truncated bool    `json:"truncated"`
}

// ErrNotText reports that a line range was requested from a binary file.
var ErrNotText = errors.New("line ranges are only available for text files")

// ReadGitFile reads a regular file at a commit or in the worktree. The
// bytes inspected and returned are bounded. startLine is 1-based when
// lineCount is nonzero.
func ReadGitFile(ctx context.Context, dir, path, ref string, startLine, lineCount int) (FileContents, error) {
	if !ValidDiffPath(path) {
		return FileContents{}, fmt.Errorf("invalid git path %q", path)
	}
	root, ok := RepoRoot(ctx, dir)
	if !ok {
		return FileContents{}, notRepo(ctx, dir)
	}
	r := newRunner(ctx, root)
	var data []byte
	var truncated bool
	if ref == "" {
		names, err := boundedGit(ctx, r, root, maxDiffOutput, "--literal-pathspecs", "ls-files", "--cached", "--others", "--exclude-standard", "-z", "--", path)
		if err != nil {
			return FileContents{}, err
		}
		if !slices.Contains(strings.Split(names, "\x00"), path) {
			return FileContents{}, fs.ErrNotExist
		}
		tree, err := os.OpenRoot(root)
		if err != nil {
			return FileContents{}, err
		}
		defer tree.Close()
		data, truncated, err = readDiffFile(tree, path, maxCount)
		if err != nil {
			return FileContents{}, err
		}
	} else {
		rev, err := Commit(ctx, root, ref)
		if err != nil {
			return FileContents{}, err
		}
		entry, err := boundedGit(ctx, r, root, maxDiffOutput, "--literal-pathspecs", "ls-tree", "-z", rev, "--", path)
		if err != nil {
			return FileContents{}, err
		}
		meta, name, _ := strings.Cut(strings.TrimSuffix(entry, "\x00"), "\t")
		fields := strings.Fields(meta)
		if name != path || len(fields) != 3 || (fields[0] != "100644" && fields[0] != "100755") {
			return FileContents{}, fs.ErrNotExist
		}
		out, err := boundedGit(ctx, r, root, maxCount, "cat-file", "blob", fields[2])
		if err != nil && !errors.Is(err, ErrReadTooLarge) {
			return FileContents{}, err
		}
		data, truncated = []byte(out), err != nil
	}
	return fileContents(data, truncated, startLine, lineCount)
}

func readDiffFile(root *os.Root, path string, limit int) ([]byte, bool, error) {
	parts := strings.Split(path, "/")
	parent := root
	defer func() {
		if parent != root {
			parent.Close()
		}
	}()
	for _, part := range parts[:len(parts)-1] {
		fi, err := parent.Lstat(part)
		if err != nil {
			return nil, false, err
		}
		if !fi.IsDir() {
			return nil, false, fs.ErrNotExist
		}
		// Pin each directory by handle. Checking its identity closes the
		// gap between refusing a symlink and opening the next component.
		next, err := parent.OpenRoot(part)
		if err != nil {
			return nil, false, err
		}
		if parent != root {
			parent.Close()
		}
		parent = next
		got, err := parent.Stat(".")
		if err != nil {
			return nil, false, err
		}
		if !os.SameFile(fi, got) {
			return nil, false, fs.ErrNotExist
		}
	}
	rel := parts[len(parts)-1]
	fi, err := parent.Lstat(rel)
	if err != nil {
		return nil, false, err
	}
	if !fi.Mode().IsRegular() {
		return nil, false, fs.ErrNotExist
	}
	f, err := parent.OpenFile(rel, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	got, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	if !os.SameFile(fi, got) {
		return nil, false, fs.ErrNotExist
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if len(data) > limit {
		return data[:limit], true, err
	}
	return data, false, err
}

func fileContents(data []byte, truncated bool, startLine, lineCount int) (FileContents, error) {
	mimeType := http.DetectContentType(data)
	textData := data
	if truncated && len(data) > 0 {
		// The byte limit can split the last rune of otherwise valid text.
		start := len(data) - 1
		for start > 0 && !utf8.RuneStart(data[start]) {
			start--
		}
		if !utf8.FullRune(data[start:]) {
			textData = data[:start]
		}
	}
	text := !bytes.ContainsRune(textData, 0) && utf8.Valid(textData) && !strings.HasPrefix(mimeType, "image/")
	if !text {
		if lineCount > 0 {
			return FileContents{}, ErrNotText
		}
		return FileContents{Data: data, MimeType: mimeType, Truncated: truncated}, nil
	}
	data = textData
	if lineCount > 0 {
		for line := 1; line < startLine && len(data) > 0; line++ {
			_, data, _ = bytes.Cut(data, []byte("\n"))
		}
		end := 0
		for range lineCount {
			line := bytes.IndexByte(data[end:], '\n')
			if line < 0 {
				end = len(data)
				break
			}
			end += line + 1
		}
		truncated = truncated || end < len(data)
		data = data[:end]
	}
	content := string(data)
	return FileContents{Text: &content, StartLine: startLine, Truncated: truncated}, nil
}

func readUntrackedContents(ctx context.Context, root string, paths []string) ([]UntrackedContent, error) {
	tree, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer tree.Close()
	left := maxCount
	out := make([]UntrackedContent, 0, len(paths))
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		entry := UntrackedContent{Path: path}
		if left > 0 && ValidDiffPath(path) {
			data, truncated, err := readDiffFile(tree, path, left)
			if err == nil {
				left -= len(data)
				content, _ := fileContents(data, truncated, 0, 0)
				entry.FileContents = &content
			}
		}
		out = append(out, entry)
	}
	return out, nil
}
