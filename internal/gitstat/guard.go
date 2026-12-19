package gitstat

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/quanticstudios/pitwall/internal/childproc"
	"github.com/quanticstudios/pitwall/internal/gitenv"
	"github.com/quanticstudios/pitwall/internal/nowindow"
)

// Adapted from tuios (MIT): internal/childproc/git.go

// pitwall runs git by itself in folders an agent can write to, and a
// repository's config can name programs that git runs: fsmonitor, hooks,
// filter and diff drivers, signing and ssh programs, credential helpers. An
// agent that writes .git/config would run them as the daemon, with no
// approval. Command is the one place that decides which of them run.
//
// Each git gets three kinds of setting:
//
//   - Fixed settings that turn the repository's own programs off. See
//     fixedSettings.
//   - For each config key that names a program and is set in the repository's
//     own config (local or worktree scope, includes counted, also ones whose
//     condition does not hold yet), the value the person's system, global or
//     command-line config gives it, or a value that runs nothing. A filter
//     git-lfs installed in ~/.gitconfig keeps working.
//     A filter set only in .git/config does not run, so its files are read as
//     they are on disk. See repoFilter for what must not do that.
//   - On diff and status, flags config cannot override. See guardArgs.
//
// The settings go in as GIT_CONFIG_COUNT entries, which git reads as
// command-line config. A key there needs no quoting, so a driver name that
// holds "=" cannot split it, and the git a submodule check starts inherits
// them.

// Command returns git with args, to run in dir, with the settings above. The
// caller may add to cmd.Env, but must not replace it. When the repository's
// config cannot be read, the command fails to start with that error, and git
// does not run.
func Command(ctx context.Context, dir string, args ...string) *exec.Cmd {
	return CommandEnv(ctx, dir, nil, args...)
}

// CommandEnv is Command with the supplied process environment, or the
// daemon's environment when env is nil. Repository programs remain guarded.
func CommandEnv(ctx context.Context, dir string, env []string, args ...string) *exec.Cmd {
	env, err := Env(ctx, dir, env)
	return commandWithEnv(ctx, dir, env, err, args...)
}

// commandWithEnv builds a guarded git command from a precomputed Env result so
// multi-command operations read repository config once.
func commandWithEnv(ctx context.Context, dir string, env []string, err error, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, guardArgs(args)...)...)
	nowindow.Set(cmd)
	cmd.Env = env
	if err != nil {
		cmd.Err = err
	}
	return cmd
}

// runner reuses one Env computation across all git commands of a single
// high-level operation in the same repository/worktree.
type runner struct {
	env []string
	err error
	// programs are the repository's own program-valued keys the scan saw,
	// for the tripwire of a git that reaches a remote.
	programs map[string]bool
	// pin, for PinnedGit, points the tripwire's rescan at the pinned
	// folders (pinned.Repo.GitEnv).
	pin []string
}

func newRunner(ctx context.Context, dir string) runner {
	env, config, err := envConfig(ctx, dir, nil)
	return runner{env: env, err: err, programs: repoPrograms(config)}
}

func (r runner) git(ctx context.Context, dir string, args ...string) (string, error) {
	return r.gitWith(ctx, dir, nil, "", args...)
}

func (r runner) gitWith(ctx context.Context, dir string, extraEnv []string, stdin string, args ...string) (string, error) {
	if r.env == nil && r.err == nil {
		r = newRunner(ctx, dir) // the zero runner scans now, so its tripwire has a baseline
	}
	env := r.env
	if len(extraEnv) > 0 {
		env = append(slices.Clone(r.env), extraEnv...)
	}
	cmd := commandWithEnv(ctx, dir, env, r.err, args...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	// why: a credential helper or ssh git starts can hold the output pipe past the deadline.
	childproc.Bound(cmd)
	out, err := output(ctx, cmd, args)
	if r.programs != nil && reachesRemote(args) {
		err = errors.Join(r.tripwire(ctx, dir), err)
	}
	return out, err
}

// reachesRemote reports whether git args talks to a remote, and so reads
// credential.<url>.helper and other keys no fixed name resets.
func reachesRemote(args []string) bool {
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "-c" || a == "-C":
			i++
		case strings.HasPrefix(a, "-"):
		default:
			return slices.Contains([]string{"push", "fetch", "pull", "ls-remote"}, a)
		}
	}
	return false
}

// tripwire scans the repository's config again after a git that reached a
// remote: a program-valued key the first scan did not see is
// ErrConfigChanged, and a config it cannot read ErrConfigUnread, both
// logged. It detects a key added during the run; it does not stop that
// key's program, which may have run. The rescan runs under ctx, so a
// request that ended starts no git and one that ends stops it.
func (r runner) tripwire(ctx context.Context, dir string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	_, config, err := envConfigFor(ctx, dir, nil, r.pin)
	if err != nil {
		log.Printf("gitstat: %s: the repository's git config could not be read after git ran: %v", dir, err)
		return fmt.Errorf("%w: %v", ErrConfigUnread, err)
	}
	for key := range repoPrograms(config) {
		if !r.programs[key] {
			log.Printf("gitstat: %s: the repository's git config gained %s while git ran", dir, key)
			return fmt.Errorf("%w (%s)", ErrConfigChanged, key)
		}
	}
	return nil
}

// repoPrograms are the keys of entries in config, from the repository's
// own files, that name a program.
func repoPrograms(config []configEntry) map[string]bool {
	keys := map[string]bool{}
	for _, e := range config {
		if e.trusted {
			continue
		}
		// why: the fixed settings override these on the command line, but one appearing mid-run is still an agent at work.
		if _, _, ok := programKey(e.key); ok || strings.HasPrefix(e.key, "hook.") || slices.Contains([]string{"core.fsmonitor", "core.hookspath", "diff.external"}, e.key) {
			keys[e.key] = true
		}
	}
	return keys
}

// Env is env (os.Environ when nil) with the settings above for a git that
// runs in dir, for a program pitwall starts that runs git itself, such as gh.
// It drops the variables that would point git at another repository or index,
// and sets git to never prompt, page or open an editor.
//
// why: the config is read just before each git and never cached, which keeps
// this window small but cannot close it. A key added between this read and git's
// own runs: overrides name their keys, so none can cover a driver not seen yet,
// and no second read makes the two atomic. This reduces the risk; it is not a
// sandbox boundary.
func Env(ctx context.Context, dir string, env []string) ([]string, error) {
	env, _, err := envConfig(ctx, dir, env)
	return env, err
}

// envConfig is Env and the config it read.
func envConfig(ctx context.Context, dir string, env []string) ([]string, []configEntry, error) {
	return envConfigFor(ctx, dir, env, nil)
}

// envConfigFor is envConfig with the config read with pin added to the
// environment: pinned.Repo.GitEnv, so the read is of the folders PinnedGit
// checked and not of what dir's .git leads to. The env it answers has no pin.
func envConfigFor(ctx context.Context, dir string, env, pin []string) ([]string, []configEntry, error) {
	if env == nil {
		env = os.Environ()
	}
	out := gitenv.Clean(env)
	n := 0
	for _, kv := range out {
		name, value, _ := strings.Cut(kv, "=")
		switch name {
		case "GIT_CONFIG_COUNT":
			if c, err := strconv.Atoi(value); err == nil && c > 0 {
				n = c
			}
		}
	}
	out = append(out, "GIT_TERMINAL_PROMPT=0", "GIT_EDITOR=true", "GIT_SEQUENCE_EDITOR=true", "GIT_PAGER=cat")
	read := append(slices.Clone(out), pin...)
	config, err := readConfig(ctx, dir, read)
	if err != nil {
		return out, nil, err
	}
	conditional, err := conditionalConfig(ctx, dir, read, config)
	if err != nil {
		return out, nil, err
	}
	config = append(config, conditional...)
	if !slices.ContainsFunc(out, func(kv string) bool { return strings.HasPrefix(kv, "GIT_PROXY_COMMAND=") }) {
		// why: git takes the first core.gitProxy that matches, so neither a
		// later command-line value nor the person's own entry for another
		// host stops one the repository adds; this variable, which beats
		// every entry, does.
		out = append(out, "GIT_PROXY_COMMAND="+personalProxy(config))
	}
	over := append(pinnedPrograms(config), overridesFrom(config)...)
	return appendConfig(out, n, append(over, fixedSettings()...)), config, nil
}

// personalProxy is the person's core.gitProxy for every host when their
// first entry is one, which git would take first for any host: "" for
// none. An entry of theirs for some hosts only cannot be kept, since
// GIT_PROXY_COMMAND has no "for": pitwall's git:// fetches go direct then.
func personalProxy(config []configEntry) string {
	for _, e := range config {
		if e.trusted && e.key == "core.gitproxy" {
			if strings.Contains(e.value, " for ") || e.value == "none" {
				return ""
			}
			return e.value
		}
	}
	return ""
}

// fixedPrograms are the program-valued keys with fixed names, as git
// prints them. Every git gets them on the command line, from the person's
// config or with a value that runs nothing, whatever the repository's
// config held at the scan: an agent can add one between the scan and git's
// own read.
var fixedPrograms = []string{
	"core.sshcommand", "core.askpass", "core.alternaterefscommand",
	"gpg.program", "gpg.ssh.program", "gpg.x509.program", "gpg.ssh.defaultkeycommand",
}

// pinnedPrograms are fixedPrograms' settings, then credential.helper reset
// and the person's helpers added back.
func pinnedPrograms(config []configEntry) [][2]string {
	trusted := func(key string) []string {
		var vs []string
		for _, e := range config {
			if e.trusted && e.key == key {
				vs = append(vs, e.value)
			}
		}
		return vs
	}
	var over [][2]string
	for _, key := range fixedPrograms {
		neutral, _, _ := programKey(key)
		if vs := trusted(key); len(vs) > 0 {
			neutral = vs[len(vs)-1]
		}
		over = append(over, [2]string{key, neutral})
	}
	over = append(over, [2]string{"credential.helper", ""})
	for _, v := range trusted("credential.helper") {
		over = append(over, [2]string{"credential.helper", v})
	}
	return over
}

// repoFilter is the key of a filter a config file of the repository at dir sets
// and the person's config does not, "" for none. pitwall does not run it, so a command
// that writes the index or the work tree would store or write that file's raw
// bytes: a plain secret where git-crypt keeps it encrypted. Those commands
// refuse instead, through refuseRepoFilter.
func repoFilter(ctx context.Context, dir string) (string, error) {
	entries, err := readConfig(ctx, dir, gitenv.Clean(os.Environ()))
	if err != nil {
		return "", err
	}
	for _, e := range entries {
		rest, isFilter := strings.CutPrefix(e.key, "filter.")
		if e.trusted || e.value == "" || !isFilter {
			continue
		}
		_, last, named := splitKey(rest)
		if !named || last != "clean" && last != "smudge" && last != "process" {
			continue
		}
		if !slices.ContainsFunc(entries, func(t configEntry) bool { return t.trusted && t.key == e.key }) {
			return e.key, nil
		}
	}
	return "", nil
}

// notRepo is why dir has no repository root: its config cannot be read, which
// the error names, or else it is not in a repository.
func notRepo(ctx context.Context, dir string) error {
	if _, err := Env(ctx, dir, nil); err != nil {
		return err
	}
	return fmt.Errorf("%s is not in a git repository", dir)
}

// refuseRepoFilter is the error of a command that would bypass repoFilter.
func refuseRepoFilter(ctx context.Context, dir string) error {
	key, err := repoFilter(ctx, dir)
	if err != nil {
		return err
	}
	if key != "" {
		return fmt.Errorf("this repository's own config sets %s, which pitwall does not run: do this in a terminal, or set the filter in your global git config", key)
	}
	return nil
}

// fixedSettings are the settings every git gets.
func fixedSettings() [][2]string {
	return [][2]string{
		// A repository's fsmonitor names a program git runs on status and diff.
		{"core.fsmonitor", "false"},
		// Git Credential Manager and git's own helpers ask no question.
		{"credential.interactive", "never"},
		// No hook runs: .git/hooks and a hooks path the repository sets are
		// both replaced. On Windows os.DevNull is NUL, which holds no file.
		// overridesFrom turns off hooks named in config, which this misses.
		{"core.hooksPath", os.DevNull},
		{"diff.external", ""},
		// The ext:: transport runs a command named in the URL.
		{"protocol.ext.allow", "never"},
		// Status and diff look inside a submodule's work tree with a git of
		// its own, which reads that repository's config, where these
		// settings cannot see its drivers. A submodule's moved commit is
		// still reported.
		{"diff.ignoreSubmodules", "dirty"},
		// Restore and fetch would start that git too.
		{"submodule.recurse", "false"},
		// Automatic gc is the way to gc.recentObjectsHook.
		{"gc.auto", "0"},
		{"maintenance.auto", "false"},
	}
}

// appendConfig adds kvs to env as GIT_CONFIG_COUNT entries after the n env
// already has.
func appendConfig(env []string, n int, kvs [][2]string) []string {
	env = slices.DeleteFunc(env, func(kv string) bool { return strings.HasPrefix(kv, "GIT_CONFIG_COUNT=") })
	for i, kv := range kvs {
		idx := strconv.Itoa(n + i)
		env = append(env, "GIT_CONFIG_KEY_"+idx+"="+kv[0], "GIT_CONFIG_VALUE_"+idx+"="+kv[1])
	}
	return append(env, "GIT_CONFIG_COUNT="+strconv.Itoa(n+len(kvs)))
}

// configEntry is one line of git config --list.
type configEntry struct {
	key, value string
	origin     string // the file it is from, "" for no file
	trusted    bool   // from the person's config, see trustedScope
}

// readConfig reads every config git would use in dir.
func readConfig(ctx context.Context, dir string, env []string) ([]configEntry, error) {
	out, err := gitOutput(ctx, dir, env, "config", "--show-origin", "--show-scope", "-z", "--list")
	if err != nil {
		return nil, err
	}
	return parseConfig(out)
}

// parseConfig reads git config --show-origin --show-scope -z --list. Each entry
// is the scope, NUL, the origin, NUL, the key, a newline and the value, NUL; a
// key with no value has no newline.
func parseConfig(out []byte) ([]configEntry, error) {
	fields := strings.Split(string(out), "\x00")
	if len(fields)%3 != 1 || fields[len(fields)-1] != "" {
		return nil, errors.New("git config: output is not in the expected form")
	}
	var entries []configEntry
	for i := 0; i+2 < len(fields); i += 3 {
		key, value, _ := strings.Cut(fields[i+2], "\n")
		origin := ""
		if f, ok := strings.CutPrefix(fields[i+1], "file:"); ok {
			origin = f
		}
		entries = append(entries, configEntry{key: key, value: value, origin: origin, trusted: trustedScope(fields[i])})
	}
	return entries, nil
}

// gitOutput is the stdout of git args in dir, with its stderr in the error.
// env must be clean of inherited repository variables (gitenv.Clean): the
// only ones it may hold are a PinnedGit's pin.
//
// why: the error wraps only a git that did not start. A caller of Command reads
// exit status 1 as an answer, such as no such ref, which a failed read is not.
func gitOutput(ctx context.Context, dir string, env []string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	childproc.Bound(cmd)
	nowindow.Set(cmd)
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	// why: childproc.Start, not Run, so on Windows the job object ends what git starts too (B8).
	release, err := childproc.Start(cmd)
	if err == nil {
		err = cmd.Wait()
		release()
	}
	if err != nil {
		var exit *exec.ExitError
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return nil, fmt.Errorf("git %s: %s", args[0], msg)
		} else if errors.As(err, &exit) {
			return nil, fmt.Errorf("git %s: %s", args[0], err)
		}
		return nil, fmt.Errorf("git %s: %w", args[0], err)
	}
	return stdout.Bytes(), nil
}

// conditionalConfig is the config in the files the repository's own config
// includes under a condition, whether or not it holds in dir, and in the files
// those include in turn. Each file is read by itself, so that what it holds does
// not depend on a condition in it that holds here and not for the git guarded.
//
// why: the condition can hold for the very git being guarded and not for the
// read before it: onbranch and gitdir for the new worktree of git worktree add,
// hasconfig once a remote is added.
//
// An error here stops the command: a file not read is a program not turned off.
// Only a missing file is skipped, since git skips one too.
func conditionalConfig(ctx context.Context, dir string, env []string, entries []configEntry) ([]configEntry, error) {
	var found []configEntry
	seen := map[string]bool{}
	var walk func(list []configEntry, inFile bool) error
	walk = func(list []configEntry, inFile bool) error {
		for _, e := range list {
			if e.trusted || !includeKey(e.key, inFile) {
				continue
			}
			path, err := includedFile(ctx, dir, env, e)
			if err != nil {
				return err
			}
			if path == "" || seen[path] {
				continue
			}
			seen[path] = true
			if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
				continue
			}
			out, err := gitOutput(ctx, dir, env, "config", "--file", path, "--show-origin", "--show-scope", "-z", "--list")
			if err != nil {
				return fmt.Errorf("cannot read %s, which this repository's git config includes: %w", path, err)
			}
			included, err := parseConfig(out)
			if err != nil {
				return fmt.Errorf("cannot read %s, which this repository's git config includes: %w", path, err)
			}
			// git calls a --file command scope; this file is the repository's.
			for i := range included {
				included[i].trusted = false
			}
			found = append(found, included...)
			if err := walk(included, true); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(entries, false); err != nil {
		return nil, err
	}
	return found, nil
}

// includeKey reports whether key names a file to read: one under a condition,
// or with inFile a plain include.path, which git has already followed in its own
// list but not in a file read by itself.
func includeKey(key string, inFile bool) bool {
	if inFile && key == "include.path" {
		return true
	}
	rest, ok := strings.CutPrefix(key, "includeif.")
	if !ok {
		return false
	}
	_, last, named := splitKey(rest)
	return named && last == "path"
}

// includedFile is the absolute path of the file include entry e names, as git
// finds it: ~ and %(prefix) expanded, a relative one from the file e is in. It is
// "" for an entry with no value, which names no file.
func includedFile(ctx context.Context, dir string, env []string, e configEntry) (string, error) {
	p := e.value
	if strings.HasPrefix(p, "~") || strings.HasPrefix(p, "%(") {
		out, err := gitOutput(ctx, dir, env, "-c", "pitwall.include="+p, "config", "--type=path", "pitwall.include")
		if err != nil {
			return "", fmt.Errorf("cannot find %s, which this repository's git config includes: %w", p, err)
		}
		p = strings.TrimSuffix(string(out), "\n")
	}
	p = filepath.FromSlash(p)
	if p == "" || filepath.IsAbs(p) {
		return p, nil
	}
	if e.origin == "" {
		return "", fmt.Errorf("cannot find %s, which this repository's git config includes: it is relative to no file", p)
	}
	base := filepath.FromSlash(e.origin)
	if !filepath.IsAbs(base) {
		base = filepath.Join(dir, base)
	}
	return filepath.Join(filepath.Dir(base), p), nil
}

// overridesFrom is, for each key that names a program and has a value from the
// repository's own config, the value that replaces it: the person's own, or
// one that runs nothing.
func overridesFrom(entries []configEntry) [][2]string {
	var over [][2]string
	done := map[string]bool{"credential.helper": true} // pinnedPrograms has these
	for _, key := range fixedPrograms {
		done[key] = true
	}
	for _, e := range entries {
		// why: core.hooksPath does not reach a hook config names. No hook
		// runs here, the person's included, as with a hooks folder's.
		if rest, isHook := strings.CutPrefix(e.key, "hook."); isHook {
			// An empty name is a name to git: hook..command runs.
			if name, last, named := splitKey(rest); named && (last == "command" || last == "event") {
				if key := "hook." + name + ".enabled"; !done[key] {
					done[key] = true
					over = append(over, [2]string{key, "false"})
				}
				continue
			}
		}
		if e.trusted || done[e.key] {
			continue
		}
		neutral, multi, ok := programKey(e.key)
		if !ok {
			continue
		}
		done[e.key] = true
		var trusted []string
		for _, t := range entries {
			if t.trusted && t.key == e.key {
				trusted = append(trusted, t.value)
			}
		}
		switch {
		case multi:
			// An empty value clears the list. The person's own come back after it.
			over = append(over, [2]string{e.key, ""})
			for _, v := range trusted {
				over = append(over, [2]string{e.key, v})
			}
		case len(trusted) > 0:
			over = append(over, [2]string{e.key, trusted[len(trusted)-1]})
		default:
			over = append(over, [2]string{e.key, neutral})
		}
	}
	return over
}

// splitKey splits what follows a key's section at its last dot: "x.clean" is
// "x", "clean" and true, ".clean" is the empty subsection git accepts, "clean"
// has none. git prints a key's last part in lower case, and a subsection as
// written.
func splitKey(rest string) (sub, last string, hasSub bool) {
	i := strings.LastIndexByte(rest, '.')
	if i < 0 {
		return "", rest, false
	}
	return rest[:i], rest[i+1:], true
}

// trustedScope reports whether config of this scope is the person's: the
// system and global files and the command line. The repository's own config,
// its worktree config and anything they include are not.
func trustedScope(scope string) bool {
	switch scope {
	case "system", "global", "command":
		return true
	}
	return false
}

// programKey reports whether key names a program git may run, with the value
// that runs nothing and whether the key holds a list. git prints the section
// and the last part of a key in lower case, and the subsection as written.
func programKey(key string) (neutral string, multi, ok bool) {
	section, rest, found := strings.Cut(key, ".")
	if !found {
		return "", false, false
	}
	sub, name, hasSub := splitKey(rest)
	switch section {
	case "filter":
		switch name {
		case "clean", "smudge", "process":
			return "", false, hasSub
		case "required":
			return "false", false, hasSub
		}
	case "diff":
		if !hasSub {
			return "", false, name == "external"
		}
		return "", false, name == "textconv" || name == "command"
	case "merge":
		return "", false, hasSub && name == "driver"
	case "gpg":
		switch {
		case name == "program":
			switch sub {
			case "x509":
				return "gpgsm", false, true
			case "ssh":
				return "ssh-keygen", false, true
			}
			return "gpg", false, true
		case sub == "ssh" && name == "defaultkeycommand":
			return "", false, true
		}
	case "core":
		if hasSub {
			return "", false, false
		}
		switch name {
		case "sshcommand":
			return "ssh", false, true
		case "askpass", "alternaterefscommand":
			return "", false, true
		case "gitproxy":
			return "none", false, true
		}
	case "remote":
		switch name {
		case "uploadpack":
			return "git-upload-pack", false, hasSub
		case "receivepack":
			return "git-receive-pack", false, hasSub
		}
	case "credential":
		return "", true, name == "helper"
	case "lfs":
		// git-lfs runs from the person's own filter and reads the
		// repository's config for programs of its own.
		switch {
		case strings.HasPrefix(sub, "customtransfer.") && name == "path":
			return "", false, true
		case strings.HasPrefix(sub, "extension.") && (name == "clean" || name == "smudge"):
			return "", false, true
		}
	}
	return "", false, false
}

// guardArgs adds the flags config cannot override, after the subcommand:
// --no-ext-diff and --no-textconv so no diff driver runs, and on diff and
// status --ignore-submodules=dirty, since a .gitmodules with ignore = none
// beats the diff.ignoreSubmodules of fixedSettings.
func guardArgs(args []string) []string {
	const (
		noDrivers = "--no-ext-diff --no-textconv"
		noLook    = "--ignore-submodules=dirty"
	)
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-c" || a == "-C":
			i++
			continue
		case strings.HasPrefix(a, "-"):
			continue
		}
		var flags string
		switch a {
		case "diff":
			flags = noDrivers + " " + noLook
		case "log", "show", "diff-tree":
			flags = noDrivers
		case "status":
			flags = noLook
		default:
			return args
		}
		return slices.Concat(args[:i+1], strings.Fields(flags), args[i+1:])
	}
	return args
}

// ErrConfigChanged is the answer of a git that reached a remote while the
// repository's config gained a key that names a program.
var ErrConfigChanged = errors.New("the repository's git config gained a program while git ran: pitwall stopped, check .git/config")

// ErrConfigUnread is the answer of a git that reached a remote when the
// repository's config could not be read again after it: the tripwire
// cannot say nothing was added, so a caller answers it as ErrConfigChanged.
var ErrConfigUnread = errors.New("pitwall could not read the repository's git config again after git reached a remote: check .git/config")
