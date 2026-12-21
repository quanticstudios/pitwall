package gitstat

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/quanticstudios/pitwall/internal/gitenv"
	"github.com/quanticstudios/pitwall/internal/pinned"
)

// CloneURL checks that raw is a repository URL a web client may clone:
// https with no user or password, or ssh, as ssh://[user@]host[:port]/path
// or scp's [user@]host:path, with a host and a path and no query or
// fragment. Other transports would read local paths or run a helper the URL
// names.
func CloneURL(raw string) error {
	bad := errors.New("clone needs an https or ssh repository URL, with no password, query or fragment")
	if raw == "" || len(raw) > 2048 || strings.ContainsAny(raw, "\\\x00\r\n\t ") || strings.HasPrefix(raw, "-") {
		return bad
	}
	if !strings.Contains(raw, "://") {
		if !scpURL.MatchString(raw) || strings.Contains(raw, "::") {
			return bad
		}
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || strings.HasPrefix(u.Hostname(), "-") || u.Opaque != "" ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Trim(u.Path, "/") == "" {
		return bad
	}
	switch _, hasPassword := u.User.Password(); {
	case u.Scheme == "https" && u.User == nil:
	case u.Scheme == "ssh" && !hasPassword && !strings.HasPrefix(u.User.Username(), "-"):
	default:
		return bad
	}
	return nil
}

// scpURL is git's scp-like ssh address, [user@]host:path, the path
// relative or absolute. A host of one letter is a Windows drive, which git
// takes for a local path.
var scpURL = regexp.MustCompile(`^(?:[A-Za-z0-9_][A-Za-z0-9._-]*@)?[A-Za-z0-9][A-Za-z0-9.-]+:[A-Za-z0-9_~./][^?#]*$`)

// progressLine is one of git clone --progress's lines: "Receiving objects:
// 45% (...)", also after "remote: ".
var progressLine = regexp.MustCompile(`^(?:remote: )?([A-Z][a-z]+(?: [a-z]+)*): +(\d{1,3})%`)

// Clone runs git clone of source, which CloneURL passed, into dest, a
// name relative to the folder dir holds that does not exist yet; dir's
// name must be that folder's path, which the config read uses. git
// starts in that folder through the handle (pinned.Command), whatever its
// path leads to by then. progress gets git's phase, such as "Receiving
// objects", and its percent, when either moves; a slow progress never
// holds git up. A failure's error is git's last line that is not progress.
func Clone(ctx context.Context, dir *os.File, source, dest string, progress func(phase string, percent int)) error {
	cmd, err := cloneCommand(ctx, dir, source, dest)
	if err != nil {
		return err
	}
	r, w := io.Pipe()
	cmd.Stderr = w
	post, stop := relay(progress)
	done := make(chan string, 1)
	go func() { done <- readProgress(r, post) }()
	err = cmd.Run()
	w.Close()
	last := <-done
	stop()
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if last == "" {
		return fmt.Errorf("git clone: %w", err)
	}
	return errors.New(last)
}

// cloneCommand is Clone's git. Only the transport source names, https or
// ssh: no submodule, redirect, insteadOf or helper can switch it, since
// GIT_ALLOW_PROTOCOL beats protocol.<name>.allow in any config. Nothing may
// ask for a password or a host key: a missing credential fails the clone.
// The config it reads is the person's system and global config only: the
// folder holds no repo, and GIT_CEILING_DIRECTORIES keeps git from finding
// one above it.
func cloneCommand(ctx context.Context, dir *os.File, source, dest string) (*pinned.Cmd, error) {
	if err := CloneURL(source); err != nil {
		return nil, err
	}
	transport := "ssh"
	if scheme, rest, ok := strings.Cut(source, "://"); ok {
		// url.Parse took the scheme in any case; git matches it as given.
		transport, source = strings.ToLower(scheme), strings.ToLower(scheme)+"://"+rest
	}
	at := filepath.Clean(dir.Name()) // why: only the config read uses it; git starts in the handle
	ceiling := []string{"GIT_CEILING_DIRECTORIES=" + filepath.Dir(at)}
	env, config, err := envConfigFor(ctx, at, nil, ceiling)
	if err != nil {
		return nil, err
	}
	cmd := pinned.Command(ctx, dir, "git", "-c", "protocol.allow=never", "-c", "protocol."+transport+".allow=always",
		"-c", "credential.interactive=never", "clone", "--progress", "--no-recurse-submodules", "--", source, dest)
	if cmd.Err != nil {
		return nil, cmd.Err
	}
	noTerminal(cmd.Cmd)
	cmd.Env = append(append(env, ceiling...), "GIT_ALLOW_PROTOCOL="+transport,
		// An empty GIT_ASKPASS stops git falling back to core.askPass and
		// SSH_ASKPASS, and GIT_TERMINAL_PROMPT=0 then fails the prompt.
		"GIT_ASKPASS=", "GIT_TERMINAL_PROMPT=0", "SSH_ASKPASS=", "SSH_ASKPASS_REQUIRE=never", "GCM_INTERACTIVE=never",
		"GIT_SSH_COMMAND="+sshCommand(config, env)+" -o BatchMode=yes")
	return cmd, nil
}

// sshCommand is the person's own ssh (C12): their system or global
// core.sshCommand, else GIT_SSH_COMMAND from the daemon's environment, else
// ssh. A repo's never counts. BatchMode=yes appended after it holds only
// when their command does not set BatchMode itself, since ssh keeps the
// first value of an option; no terminal and no askpass are what hold then.
func sshCommand(config []configEntry, env []string) string {
	for i := len(config) - 1; i >= 0; i-- {
		if e := config[i]; e.trusted && e.key == "core.sshcommand" && e.value != "" {
			return e.value
		}
	}
	for i := len(env) - 1; i >= 0; i-- {
		if v, ok := strings.CutPrefix(env[i], "GIT_SSH_COMMAND="); ok && v != "" {
			return v
		}
	}
	return "ssh"
}

// relay hands progress to its own goroutine, so a slow progress never stops
// the reading of git's stderr: post keeps only the newest step while one is
// on its way. stop sends the last step and returns once progress has ended.
func relay(progress func(string, int)) (post func(string, int), stop func()) {
	type step struct {
		phase   string
		percent int
	}
	steps := make(chan step, 1)
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		for s := range steps {
			progress(s.phase, s.percent)
		}
	}()
	post = func(phase string, percent int) {
		for {
			select {
			case steps <- step{phase, percent}:
				return
			default:
				select {
				case <-steps: // superseded
				default:
				}
			}
		}
	}
	return post, func() { close(steps); <-ended }
}

// maxLine is the most of one stderr line readProgress keeps; it reads and
// drops the rest.
const maxLine = 4 << 10

// readProgress reports the progress lines of git's stderr and returns its
// last other line, shortened. It reads r to its end whatever the lines.
// Percents move in steps of 5 or more, so a clone sends a few dozen.
func readProgress(r io.Reader, progress func(string, int)) string {
	var last, phase string
	percent := -1
	line := make([]byte, 0, maxLine)
	end := func() {
		// git rewrites a progress line with \r and ends it with \n.
		s := strings.TrimSpace(string(line))
		line = line[:0]
		if m := progressLine.FindStringSubmatch(s); m != nil {
			n, _ := strconv.Atoi(m[2])
			if n = min(n, 100); m[1] != phase || n >= percent+5 || n == 100 && percent != 100 {
				phase, percent = m[1], n
				progress(phase, n)
			}
		} else if s != "" {
			last = s
		}
	}
	buf := make([]byte, 32<<10)
	for {
		n, err := r.Read(buf)
		for _, c := range buf[:n] {
			switch {
			case c == '\r' || c == '\n':
				end()
			case len(line) < maxLine:
				line = append(line, c)
			}
		}
		if err != nil {
			end()
			break
		}
	}
	if len(last) > 300 {
		last = last[:300]
	}
	return strings.ToValidUTF8(last, "")
}

// SetConfig sets each key to its value in the config of the repo whose
// top the folder repo holds: git config --file .git/config, started in the
// handle, so no discovery and no repo program is involved.
func SetConfig(ctx context.Context, repo *os.File, kvs [][2]string) error {
	for _, kv := range kvs {
		cmd := pinned.Command(ctx, repo, "git", "config", "--file", filepath.Join(".git", "config"), kv[0], kv[1])
		cmd.Env = append(gitenv.Clean(os.Environ()), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("git config %s: %v: %s", kv[0], err, strings.TrimSpace(string(out)))
		}
	}
	return nil
}
