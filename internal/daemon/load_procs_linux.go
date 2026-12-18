//go:build linux

package daemon

import (
	"cmp"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/ports"
)

// Adapted from sector: procs/procs_linux.go

// clkTck is USER_HZ, the unit of /proc/<pid>/stat CPU times: 100 on every
// Linux architecture Go supports.
const clkTck = 100

// topLoadUsers caps how many CPU users MachineLoadDetail sends for the hover card.
const topLoadUsers = 5

// loadApps names common desktop apps by their root process's comm, lower-cased.
var loadApps = map[string]string{
	"chromium":    "Chromium",
	"chrome":      "Chrome",
	"brave":       "Brave",
	"firefox":     "Firefox",
	"spotify":     "Spotify",
	"slack":       "Slack",
	"code":        "VS Code",
	"code-oss":    "VS Code",
	"discord":     "Discord",
	"signal":      "Signal",
	"obsidian":    "Obsidian",
	"zoom":        "Zoom",
	"onepassword": "1Password",
	"1password":   "1Password",
}

// loadLaunchers are compositors that start apps without being one themselves.
var loadLaunchers = map[string]bool{
	"Hyprland": true, "sway": true, "niri": true, "river": true, "labwc": true,
	"wayfire": true, "kwin_wayland": true, "gnome-shell": true,
}

// loadWrappers supervise or sandbox an app and never name its group.
var loadWrappers = map[string]bool{
	"bwrap": true, "xdg-dbus-proxy": true, "flatpak": true, "flatpak-session": true,
	"uwsm": true, "start-hyprland": true, "systemd-run": true,
	"gtk-launch": true, "gio": true, "xdg-open": true, "setsid": true, "nohup": true,
}

// loadShells at a non-pitwall app root only launch the app.
var loadShells = map[string]bool{"sh": true, "bash": true, "dash": true, "zsh": true, "fish": true}

type loadProcKey struct {
	pid   int
	start uint64
}

type loadProcSeen struct {
	ticks uint64
	comm  string
	agent string
	uid   int
	unit  string
	shell bool
}

type loadProc struct {
	pid, ppid, sid int
	comm           string
	start          uint64
	cores          float64
	rss            uint64
	agent          string
	uid            int
	unit           string
	shell          bool
}

// loadProcScanner scans /proc to find the top CPU users, grouping pitwall pane
// process trees by tab and falling back to sector-style agent, app and system
// groups. It never keeps, returns or logs command lines or environments.
type loadProcScanner struct {
	seen   map[loadProcKey]loadProcSeen
	uptime float64
	repos  map[string]string // cwd -> repo folder name
}

func newLoadProcScanner() *loadProcScanner { return &loadProcScanner{} }

func (s *loadProcScanner) scan(owners map[int]paneLoadOwner, threads int) []model.LoadUser {
	up, err := readProcUptime()
	if err != nil {
		return nil
	}
	ents, err := os.ReadDir(procRoot)
	if err != nil {
		return nil
	}
	first, elapsed := s.seen == nil, up-s.uptime
	next := make(map[loadProcKey]loadProcSeen, len(s.seen))
	ps := make([]*loadProc, 0, len(ents))
	page := uint64(os.Getpagesize())
	buf := make([]byte, 1024)
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		p, ticks, ok := readLoadProcStat(pid, buf)
		if !ok {
			continue
		}
		p.rss *= page
		k := loadProcKey{pid, p.start}
		old, had := s.seen[k]
		if !had || old.comm != p.comm {
			old.comm = p.comm
			if old.uid, ok = readLoadProcUID(pid); !ok {
				continue
			}
			exe := readExe(pid)
			old.agent = string(identifyProc(pid, p.comm))
			old.shell = loadShells[p.comm] || loadShells[filepath.Base(exe)]
			old.unit = readLoadProcUnit(pid)
		}
		p.agent, p.uid, p.unit, p.shell = old.agent, old.uid, old.unit, old.shell
		if !first && elapsed > 0 {
			if had {
				if ticks >= old.ticks {
					p.cores = float64(ticks-old.ticks) / clkTck / elapsed
				}
			} else {
				life := max(elapsed, up-float64(p.start)/clkTck)
				p.cores = float64(ticks) / clkTck / life
			}
		}
		old.ticks = ticks
		next[k] = old
		ps = append(ps, p)
	}
	s.seen, s.uptime = next, up
	if first {
		return nil
	}
	return s.group(ps, owners, threads)
}

func (s *loadProcScanner) group(ps []*loadProc, owners map[int]paneLoadOwner, threads int) []model.LoadUser {
	byPID := make(map[int]*loadProc, len(ps))
	for _, p := range ps {
		byPID[p.pid] = p
	}
	self := os.Getuid()
	isSystem := func(p *loadProc) bool {
		return p.pid == 2 || p.ppid == 2 || p.uid != self || p.comm == "systemd" || p.comm == "(sd-pam)"
	}

	unitApp := map[string]string{}
	for _, p := range ps {
		if _, ok := unitApp[p.unit]; !ok {
			unitApp[p.unit] = loadAppOfUnit(p.unit)
		}
	}
	for _, p := range ps {
		if loadLaunchers[p.comm] {
			unitApp[p.unit] = ""
		}
	}

	// ownerOf walks up PPID to find the pitwall pane session owning p, if any.
	ownerMemo := map[int]*paneLoadOwner{}
	var ownerOf func(p *loadProc, depth int) *paneLoadOwner
	ownerOf = func(p *loadProc, depth int) *paneLoadOwner {
		if len(owners) == 0 {
			return nil
		}
		if o, ok := owners[p.sid]; ok {
			return &o
		}
		if o, ok := owners[p.pid]; ok {
			return &o
		}
		if o, seen := ownerMemo[p.pid]; seen {
			return o
		}
		var o *paneLoadOwner
		if parent := byPID[p.ppid]; parent != nil && parent != p && depth < 64 {
			o = ownerOf(parent, depth+1)
		}
		ownerMemo[p.pid] = o
		return o
	}

	agentMemo := map[int]*loadProc{}
	var agentOf func(p *loadProc, depth int) *loadProc
	agentOf = func(p *loadProc, depth int) *loadProc {
		if p.agent != "" {
			return p
		}
		if a, ok := agentMemo[p.pid]; ok {
			return a
		}
		var a *loadProc
		if parent := byPID[p.ppid]; parent != nil && parent != p && depth < 64 {
			a = agentOf(parent, depth+1)
		}
		agentMemo[p.pid] = a
		return a
	}

	type rooted struct {
		root  *loadProc
		depth int
	}
	rootMemo := map[int]rooted{}
	var rootOf func(p *loadProc, depth int) rooted
	rootOf = func(p *loadProc, depth int) rooted {
		if r, ok := rootMemo[p.pid]; ok {
			return r
		}
		r := rooted{p, 0}
		if parent := byPID[p.ppid]; parent != nil && parent != p && parent.pid != 1 &&
			!isSystem(parent) && !loadLaunchers[parent.comm] && depth < 64 {
			r = rootOf(parent, depth+1)
			r.depth++
		}
		rootMemo[p.pid] = r
		return r
	}

	type bucket struct {
		user  model.LoadUser
		cores float64
	}
	buckets := map[string]*bucket{}
	var loose []*loadProc
	repos := map[string]string{}
	add := func(key string, u model.LoadUser, p *loadProc) {
		b := buckets[key]
		if b == nil {
			b = &bucket{user: u}
			buckets[key] = b
		}
		if b.user.Agent == "" && u.Agent != "" {
			b.user.Agent = u.Agent
		}
		b.cores += p.cores
		b.user.MemBytes += p.rss
	}

	for _, p := range ps {
		switch {
		case ownerOf(p, 0) != nil:
			o := ownerOf(p, 0)
			key := "tab:" + o.workspaceID
			if o.workspaceID == "" {
				key = "pane:" + o.paneID
			}
			ag := o.agent
			if ag == "" && p.agent != "" {
				ag = p.agent
			}
			add(key, model.LoadUser{
				Kind:        model.LoadUserTab,
				Name:        o.tabName,
				Agent:       ag,
				WorkspaceID: o.workspaceID,
				PaneID:      o.paneID,
			}, p)
		case agentOf(p, 0) != nil:
			a := agentOf(p, 0)
			key := "agent:" + strconv.Itoa(a.pid) + ":" + strconv.FormatUint(a.start, 10)
			name := a.agent
			if buckets[key] == nil {
				if r := s.repoName(a.pid, repos); r != "" {
					name = r
				}
			}
			add(key, model.LoadUser{Kind: model.LoadUserAgent, Name: name, Agent: a.agent}, p)
		case isSystem(p):
			add("system", model.LoadUser{Kind: model.LoadUserSystem, Name: "System"}, p)
		case unitApp[p.unit] != "":
			name := unitApp[p.unit]
			add("app:"+name, model.LoadUser{Kind: model.LoadUserApp, Name: name}, p)
		default:
			loose = append(loose, p)
		}
	}
	s.repos = repos

	names := map[*loadProc]*loadProc{}
	for _, p := range loose {
		r := rootOf(p, 0)
		if loadWrappers[p.comm] || p.shell && r.depth == 0 {
			continue
		}
		if n := names[r.root]; n == nil || rootOf(n, 0).depth > r.depth ||
			rootOf(n, 0).depth == r.depth && n.pid > p.pid {
			names[r.root] = p
		}
	}
	for _, p := range loose {
		r := rootOf(p, 0).root
		n := names[r]
		if n == nil {
			n = r
		}
		name := loadAppName(n.comm)
		add("app:"+name, model.LoadUser{Kind: model.LoadUserApp, Name: name}, p)
	}

	div := float64(max(1, threads))
	out := make([]model.LoadUser, 0, len(buckets))
	for _, b := range buckets {
		b.user.CPUPct = min(100, b.cores*100/div)
		out = append(out, b.user)
	}
	slices.SortFunc(out, func(a, b model.LoadUser) int {
		return cmp.Or(cmp.Compare(b.CPUPct, a.CPUPct), cmp.Compare(b.MemBytes, a.MemBytes), strings.Compare(a.Name, b.Name))
	})
	if len(out) > topLoadUsers {
		out = out[:topLoadUsers]
	}
	return out
}

func (s *loadProcScanner) repoName(pid int, keep map[string]string) string {
	cwd, err := os.Readlink(procRoot + "/" + strconv.Itoa(pid) + "/cwd")
	if err != nil {
		return ""
	}
	cwd = strings.TrimSuffix(cwd, " (deleted)")
	if name, ok := s.repos[cwd]; ok {
		keep[cwd] = name
		return name
	}
	name := findLoadGitRepo(cwd)
	keep[cwd] = name
	return name
}

func findLoadGitRepo(dir string) string {
	for {
		git := filepath.Join(dir, ".git")
		if fi, err := os.Stat(git); err == nil {
			if fi.IsDir() {
				return filepath.Base(dir)
			}
			b, _ := os.ReadFile(git)
			gd := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(b)), "gitdir:"))
			if !filepath.IsAbs(gd) {
				gd = filepath.Join(dir, gd)
			}
			if filepath.Base(filepath.Dir(gd)) == "worktrees" {
				main := filepath.Base(filepath.Dir(filepath.Dir(filepath.Dir(gd))))
				return strings.TrimSuffix(main, ".git")
			}
			return filepath.Base(dir)
		}
		up := filepath.Dir(dir)
		if up == dir {
			return ""
		}
		dir = up
	}
}

func readLoadProcStat(pid int, buf []byte) (*loadProc, uint64, bool) {
	b, err := ports.ReadProcFile(procRoot+"/"+strconv.Itoa(pid)+"/stat", buf)
	if err != nil {
		return nil, 0, false
	}
	s := string(b)
	open, end := strings.IndexByte(s, '('), strings.LastIndexByte(s, ')')
	if open < 0 || end < open {
		return nil, 0, false
	}
	f := strings.Fields(s[end+1:])
	if len(f) < 22 || f[0] == "" {
		return nil, 0, false
	}
	num := func(i int) uint64 { v, _ := strconv.ParseUint(f[i], 10, 64); return v }
	id := func(i int) int { v, _ := strconv.ParseInt(f[i], 10, 32); return int(v) } // pids fit in 32 bits
	p := &loadProc{
		pid:   pid,
		ppid:  id(1),
		sid:   id(3),
		comm:  s[open+1 : end],
		rss:   num(21),
		start: num(19),
	}
	return p, num(11) + num(12), true
}

func readLoadProcUID(pid int) (int, bool) {
	b, err := os.ReadFile(procRoot + "/" + strconv.Itoa(pid) + "/status")
	if err != nil {
		return 0, false
	}
	_, rest, ok := strings.Cut(string(b), "\nUid:")
	if !ok {
		return 0, false
	}
	f := strings.Fields(rest)
	if len(f) == 0 {
		return 0, false
	}
	uid, err := strconv.Atoi(f[0])
	return uid, err == nil
}

func readLoadProcUnit(pid int) string {
	b, err := os.ReadFile(procRoot + "/" + strconv.Itoa(pid) + "/cgroup")
	if err != nil {
		return ""
	}
	for line := range strings.Lines(string(b)) {
		line = strings.TrimSpace(line)
		if path, ok := strings.CutPrefix(line, "0::"); ok {
			return path[strings.LastIndexByte(path, '/')+1:]
		}
	}
	return ""
}

func loadAppOfUnit(unit string) string {
	var id string
	switch {
	case strings.HasPrefix(unit, "app-"):
		s := strings.TrimPrefix(unit, "app-")
		if t, ok := strings.CutSuffix(s, ".scope"); ok {
			if i := strings.LastIndexByte(t, '-'); i >= 0 {
				t = t[:i]
			}
			s = t
		} else if t, ok := strings.CutSuffix(s, ".service"); ok {
			s, _, _ = strings.Cut(t, "@")
		} else {
			return ""
		}
		if _, after, ok := strings.Cut(s, "-"); ok {
			s = after
		}
		id = s
	case strings.HasPrefix(unit, "snap.") && strings.HasSuffix(unit, ".scope"):
		id, _, _ = strings.Cut(strings.TrimPrefix(unit, "snap."), ".")
	case strings.HasSuffix(unit, ".service"):
		id, _, _ = strings.Cut(strings.TrimSuffix(unit, ".service"), "@")
		if t, ok := strings.CutPrefix(id, "dbus-:"); ok {
			_, id, _ = strings.Cut(t, "-")
		}
	}
	id = strings.TrimSuffix(strings.ReplaceAll(id, `\x2d`, "-"), ".desktop")
	if id == "" || loadShells[id] || loadWrappers[id] || loadLaunchers[id] {
		return ""
	}
	for _, ext := range []string{".sh", ".bash", ".py"} {
		if strings.HasSuffix(id, ext) {
			return ""
		}
	}
	return loadAppName(id)
}

func loadAppName(id string) string {
	parts := strings.Split(id, ".")
	for i := len(parts) - 1; i >= 0; i-- {
		if n := loadApps[strings.ToLower(parts[i])]; n != "" {
			return n
		}
	}
	if len(parts) < 3 {
		return id
	}
	last := parts[len(parts)-1]
	if l := strings.ToLower(last); l == "client" || l == "app" {
		last = parts[len(parts)-2]
	}
	return last
}

func readProcUptime() (float64, error) {
	b, err := os.ReadFile(procRoot + "/uptime")
	if err != nil {
		return 0, err
	}
	f := strings.Fields(string(b))
	if len(f) == 0 {
		return 0, os.ErrInvalid
	}
	return strconv.ParseFloat(f[0], 64)
}
