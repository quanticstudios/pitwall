package devshot

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
)

// ProfilePath maps aliases of one project folder to one browser profile.
func ProfilePath(project string) (string, error) {
	dir, err := filepath.Abs(project)
	if err != nil {
		return "", err
	}
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	fi, err := os.Stat(dir)
	if err != nil {
		return "", err
	}
	if !fi.IsDir() {
		return "", fmt.Errorf("%s is not a directory", dir)
	}
	root := config.StateDir()
	if !filepath.IsAbs(root) {
		return "", fmt.Errorf("browser state directory must be absolute")
	}
	return filepath.Join(root, "browser", fmt.Sprintf("%x", sha256.Sum256([]byte(dir)))), nil
}

// The lock lives beside the profile so reset cannot unlink a held lock.
func lockProfile(ctx context.Context, project string) (string, *os.File, error) {
	dir, err := ProfilePath(project)
	if err != nil {
		return "", nil, err
	}
	root := filepath.Dir(dir)
	if err = os.MkdirAll(root, 0700); err != nil {
		return "", nil, err
	}
	for _, path := range []string{root, dir, dir + ".lock"} {
		fi, e := os.Lstat(path)
		if os.IsNotExist(e) {
			continue
		}
		if e != nil {
			return "", nil, e
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return "", nil, fmt.Errorf("refusing symlink %s", path)
		}
	}
	f, err := os.OpenFile(dir+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return "", nil, err
	}
	for {
		err = tryLock(f)
		if err == nil {
			return dir, f, nil
		}
		if !errors.Is(err, lockBusy) {
			f.Close()
			return "", nil, err
		}
		select {
		case <-ctx.Done():
			f.Close()
			return "", nil, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func prepare(dir string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	return os.Chmod(dir, 0700)
}

// endpoint trusts only the port and browser path, never a host from disk.
func endpoint(ctx context.Context, dir string) string {
	b, err := os.ReadFile(filepath.Join(dir, "DevToolsActivePort"))
	if err != nil {
		return ""
	}
	lines := strings.Fields(string(b))
	if len(lines) != 2 || !strings.HasPrefix(lines[1], "/devtools/browser/") {
		return ""
	}
	port, err := strconv.ParseUint(lines[0], 10, 16)
	if err != nil || port == 0 {
		return ""
	}
	ws := fmt.Sprintf("ws://127.0.0.1:%d%s", port, lines[1])
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	nc, _, err := dialWS(ctx, ws)
	if err != nil {
		return ""
	}
	nc.Close()
	return ws
}

// Status reports the profile's path, size in bytes and live CDP endpoint.
func Status(ctx context.Context, project string) (string, int64, string, error) {
	dir, lock, err := lockProfile(ctx, project)
	if err != nil {
		return "", 0, "", err
	}
	defer lock.Close()
	var size int64
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if d.Type().IsRegular() {
			fi, e := d.Info()
			if os.IsNotExist(e) {
				return nil
			}
			if e != nil {
				return e
			}
			size += fi.Size()
		}
		return nil
	})
	return dir, size, endpoint(ctx, dir), err
}

// Reset removes only the selected project's idle profile.
func Reset(ctx context.Context, project string) error {
	dir, lock, err := lockProfile(ctx, project)
	if err != nil {
		return err
	}
	defer lock.Close()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if endpoint(ctx, dir) != "" {
		return errors.New("close the project browser before resetting")
	}
	if _, err := os.Lstat(filepath.Join(dir, "SingletonLock")); !os.IsNotExist(err) {
		return errors.New("Chromium still holds the profile lock. Reopen and close the project browser before resetting")
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return os.RemoveAll(dir)
}

var openFlags = []string{"--no-first-run", "--no-default-browser-check", "--disable-sync", "--disable-background-mode"}

func browserArgs(args []string, dir, page string) []string {
	return append(args, "--user-data-dir="+dir, "--remote-debugging-address=127.0.0.1", "--remote-debugging-port=0", page)
}

// Open opens a foreground tab in a project browser that outlives this command.
func Open(ctx context.Context, project, page string) (string, error) {
	u, err := url.Parse(page)
	if page != "about:blank" && (err != nil || u.Hostname() == "" || u.Scheme != "http" && u.Scheme != "https") {
		return "", errors.New("expected an HTTP or HTTPS URL")
	}
	dir, lock, err := lockProfile(ctx, project)
	if err != nil {
		return "", err
	}
	defer lock.Close()
	if ws := endpoint(ctx, dir); ws != "" {
		_, err := withBrowser(ctx, ws, func(c *cdp) (Shot, error) {
			return Shot{}, c.call(ctx, "Target.createTarget", map[string]string{"url": page}, nil)
		})
		return ws, err
	}
	bin := findBrowser()
	if bin == "" {
		return "", ErrNoBrowser
	}
	if err = prepare(dir); err != nil {
		return "", err
	}
	cmd := exec.Command(bin, browserArgs(slices.Clone(openFlags), dir, page)...)
	if err = cmd.Start(); err != nil {
		return "", err
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	for {
		select {
		case <-ctx.Done():
			cmd.Process.Kill()
			<-exited
			return "", ctx.Err()
		case err := <-exited:
			return "", fmt.Errorf("browser exited before DevTools started (%v)", err)
		case <-time.After(50 * time.Millisecond):
			if ws := endpoint(ctx, dir); ws != "" {
				return ws, nil
			}
		}
	}
}
