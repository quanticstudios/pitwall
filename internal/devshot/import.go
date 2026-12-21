package devshot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
)

// Import seeds an unused profile with bookmarks. Never open a source browser database.
func Import(ctx context.Context, project, source string) error {
	data, err := readBookmarks(source)
	if err != nil {
		return err
	}
	var bookmarks struct{ Roots map[string]json.RawMessage }
	if json.Unmarshal(data, &bookmarks) != nil || len(bookmarks.Roots) == 0 {
		return errors.New("invalid bookmarks")
	}
	dir, lock, err := lockProfile(ctx, project)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = os.Mkdir(dir, 0700); err != nil {
		return fmt.Errorf("import needs a new profile: %w", err)
	}
	if err = os.Mkdir(filepath.Join(dir, "Default"), 0700); err == nil {
		err = os.WriteFile(filepath.Join(dir, "Default", "Bookmarks"), data, 0600)
	}
	if err != nil {
		os.RemoveAll(dir)
	}
	return err
}

func readBookmarks(source string) ([]byte, error) {
	if source == "firefox" {
		return firefoxBookmarks()
	}
	paths, ok := map[string]struct{ unix, mac, windows string }{
		"chrome":   {"google-chrome", "Google/Chrome", "Google/Chrome"},
		"chromium": {"chromium", "Chromium", "Chromium"},
		"edge":     {"microsoft-edge", "Microsoft Edge", "Microsoft/Edge"},
		"brave":    {"BraveSoftware/Brave-Browser", "BraveSoftware/Brave-Browser", "BraveSoftware/Brave-Browser"},
	}[source]
	if !ok {
		return nil, errors.New("unknown browser")
	}
	base, err := os.UserConfigDir()
	name := paths.unix
	switch runtime.GOOS {
	case "windows":
		base, err = os.UserCacheDir()
		name = paths.windows + "/User Data"
	case "darwin":
		name = paths.mac
	}
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(filepath.Join(base, name))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return root.ReadFile("Default/Bookmarks")
}

// Firefox stores live bookmarks in SQLite. Read an explicit JSON backup instead.
func firefoxBookmarks() ([]byte, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	downloads, err := os.OpenRoot(filepath.Join(home, "Downloads"))
	if err != nil {
		return nil, err
	}
	defer downloads.Close()
	file, err := downloads.Open("bookmarks.json")
	if err != nil {
		return nil, fmt.Errorf("save a Firefox JSON bookmark backup as ~/Downloads/bookmarks.json: %w", err)
	}
	defer file.Close()
	const limit = 16 << 20
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if len(data) > limit {
		return nil, errors.New("Firefox bookmark backup exceeds 16 MiB")
	}
	type node struct {
		Title, URI string
		Children   []node
	}
	var root node
	if err = json.Unmarshal(data, &root); err != nil {
		return nil, err
	}
	var links []map[string]string
	var visit func(node)
	visit = func(n node) {
		if webURL(n.URI) {
			links = append(links, map[string]string{"type": "url", "name": n.Title, "url": n.URI, "id": strconv.Itoa(len(links) + 4)})
		}
		for _, child := range n.Children {
			visit(child)
		}
	}
	visit(root)
	if len(links) == 0 {
		return nil, errors.New("no web bookmarks in Firefox backup")
	}
	roots := map[string]any{}
	for i, key := range []string{"bookmark_bar", "other", "synced"} {
		roots[key] = map[string]any{"type": "folder", "name": key, "id": strconv.Itoa(i + 1), "children": links}
		links = links[:0]
	}
	return json.Marshal(map[string]any{"version": 1, "roots": roots})
}
