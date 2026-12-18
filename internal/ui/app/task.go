package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	gl "gioui.org/layout"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/forge"
	"github.com/quanticstudios/pitwall/internal/gitstat"
	"github.com/quanticstudios/pitwall/internal/guard"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/session/antigravity"
	"github.com/quanticstudios/pitwall/internal/session/claude"
	"github.com/quanticstudios/pitwall/internal/ui/chatin"
)

// taskDialog is the New task dialog: agents and their prompt, each
// started in a tab of its own now or queued (proto.NewTask). The drawing
// is in taskdraw.go.
type taskDialog struct {
	profile  profileChoice
	projects []taskProject
	project  int
	where    int // whereHere, whereWorktree or whereBranch
	agents   []foundAgent
	picked   []bool // per agent: whether it gets a task
	modes    []int  // per agent: into taskModes of it
	models   []taskModel
	scroll   widget.List
	err      string
	preset   string // the prompt the next open starts with

	prompt, name, base, branch, issue widget.Editor
	at, every                         widget.Editor
	scheduled                         bool
	fresh                             bool
	freshBtn                          widget.Clickable
	schedule                          widget.Clickable
	autoName                          string             // the name the prompt last filled in; once the user changes it, the prompt stops
	refs                              proto.WorktreeInfo // the project's branches, for the base and branch fields
	issues                            taskIssues
	focus                             bool // move key focus to the prompt this frame
	slash                             chatin.SlashMenu
	slashFor                          string // what slashCmds were read for: agent, folder and config dir
	slashCmds                         []session.Command

	projectBtn, agentBtn []widget.Clickable
	modeBtn              [][]widget.Clickable // per agent
	whereBtn             [3]widget.Clickable
	matchBtn, issueBtn   [maxPicks]widget.Clickable
	cancel, queue, start widget.Clickable
}

// taskModel is an editable model with CLI suggestions for one agent.
type taskModel struct {
	key     string // agent command, or preset name
	editor  widget.Editor
	choices []string
	buttons [maxPicks]widget.Clickable
}

// taskPresetModel keeps the preset's raw model, including pi/OpenCode's
// effort suffix. Unknown agent options stay in the preset's args.
func taskPresetModel(args []string) string {
	for i, arg := range args {
		if arg == "--" {
			break
		}
		if (arg == "--model" || arg == "-m") && i+1 < len(args) {
			return args[i+1]
		}
		if v, ok := strings.CutPrefix(arg, "--model="); ok {
			return v
		}
		if v, ok := strings.CutPrefix(arg, "-m="); ok {
			return v
		}
	}
	return ""
}

// taskModels reads only Codex's discovery cache, never its configuration.
// A missing or invalid cache leaves an editable field with just default.
func taskModels(agent, home string) []string {
	out := []string{"default"}
	switch agent {
	case "claude":
		return append(out, "opus", "sonnet")
	case "codex":
		if home == "" {
			return out
		}
		data, err := os.ReadFile(filepath.Join(home, ".codex", "models_cache.json"))
		if err != nil {
			return out
		}
		var cache struct {
			Models []struct {
				Slug       string
				Visibility string
			}
		}
		if json.Unmarshal(data, &cache) != nil {
			return out
		}
		for _, m := range cache.Models {
			if m.Slug != "" && m.Visibility != "hide" && !slices.Contains(out, m.Slug) {
				out = append(out, m.Slug)
			}
		}
	}
	return out
}

// taskIssues is the open issues of the dialog's project, which a goroutine
// fetches: the repository's on GitHub and the user's assigned ones on
// Linear.
type taskIssues struct {
	mu      sync.Mutex
	gen     int // bumped by each fetch, so a stale one drops its answer
	list    []forge.Issue
	loading bool
	hint    string // why list is empty, or a refused Linear key
	cache   map[string]issueAnswer
}

// issueAnswer is a finished fetch, reused for issueTTL.
type issueAnswer struct {
	at   time.Time
	list []forge.Issue
	hint string
}

var (
	// listIssues and listLinear are forge.Issues and forge.LinearIssues;
	// tests replace them.
	listIssues = forge.Issues
	listLinear = forge.LinearIssues
	// issueTTL is how long reopening the dialog reuses a fetch.
	issueTTL = time.Minute
)

// load fetches p's issues in the background, GitHub's only for a repo on
// this machine, and calls invalidate once they are in.
func (is *taskIssues) load(p taskProject, invalidate func()) {
	key := p.host + "\x00" + p.dir
	is.mu.Lock()
	defer is.mu.Unlock()
	is.gen++
	gen := is.gen
	if a, ok := is.cache[key]; ok && time.Since(a.at) < issueTTL {
		is.list, is.hint, is.loading = a.list, a.hint, false
		return
	}
	is.list, is.hint, is.loading = nil, "", true
	gh, linear := listIssues, listLinear
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		var ghList, linList []forge.Issue
		ghErr, linErr := forge.ErrNoGH, error(nil)
		var wg sync.WaitGroup
		if p.git && p.host == "" { // the repo is on the host otherwise, whatever tab is open
			wg.Go(func() { ghList, ghErr = gh(ctx, p.dir) })
		}
		wg.Go(func() { linList, linErr = linear(ctx) })
		wg.Wait()
		list := append(linList, ghList...)
		a := issueAnswer{time.Now(), list, issueHint(len(list), ghErr, linErr)}
		is.mu.Lock()
		if is.cache == nil {
			is.cache = map[string]issueAnswer{}
		}
		delete(is.cache, key)
		// A source that is not set up stays so; a failure, such as the network, may not.
		if !issueFailed(ghErr, forge.ErrNoGH) && !issueFailed(linErr, forge.ErrNoLinear, forge.ErrLinearAuth) {
			is.cache[key] = a
		}
		if is.gen == gen {
			is.list, is.hint, is.loading = a.list, a.hint, false
		}
		is.mu.Unlock()
		if invalidate != nil {
			invalidate()
		}
	}()
}

// issueFailed is whether err is a failure other than the settled ones.
func issueFailed(err error, settled ...error) bool {
	return err != nil && !slices.ContainsFunc(settled, func(s error) bool { return errors.Is(err, s) })
}

// issueHint is the line under the issue field after a fetch that found n
// issues, gh and linear being each source's error.
func issueHint(n int, gh, linear error) string {
	switch {
	case errors.Is(linear, forge.ErrLinearAuth):
		return "Linear refused LINEAR_API_KEY. Check the key."
	case n > 0:
		return ""
	case errors.Is(gh, forge.ErrNoGH) && errors.Is(linear, forge.ErrNoLinear):
		return "Issues come from a GitHub repository on this machine, or set LINEAR_API_KEY."
	case gh != nil && !errors.Is(gh, forge.ErrNoGH):
		return "Could not load issues: " + gh.Error()
	case linear != nil && !errors.Is(linear, forge.ErrNoLinear):
		return "Could not load issues: " + linear.Error()
	}
	return "No open issues in this repository or assigned to you."
}

const (
	whereHere = iota
	whereWorktree
	whereBranch
)

// taskProject is a folder the dialog can start a task in: a group's root
// or a tab's repo.
type taskProject struct {
	name, dir string
	group     string // the group a tab there joins, "" for the folder's own
	host      string // the machine the folder is on, "" for this one
	git       bool
	base      string // the default branch's name, "" when unknown
}

// taskMode is a permission or plan mode an agent takes at launch.
type taskMode struct {
	name string
	args []string
}

// taskModes are the launch modes of the agents that have them, the first
// leaving the agent's own default. They are the flags a resumed agent
// keeps (store.RestoreCmd).
var taskModes = map[string][]taskMode{
	"claude": {{"Default", nil}, {"Accept edits", []string{"--permission-mode", "acceptEdits"}}, {"Plan", []string{"--permission-mode", "plan"}}},
	"agy":    {{"Default", nil}, {"Accept edits", []string{"--mode", "accept-edits"}}, {"Auto", []string{"--mode", "auto"}}, {"Plan", []string{"--mode", "plan"}}},
	"codex":  {{"Default", nil}, {"Read only", []string{"-s", "read-only"}}, {"Auto", []string{"-s", "workspace-write", "-a", "on-request"}}},
}

// taskCmd is the argv that starts agent, the program at path, with args
// in mode on prompt.
func taskCmd(path, agent string, args []string, mode int, prompt string) []string {
	cmd := append([]string{path}, args...)
	if ms := taskModes[agent]; mode > 0 && mode < len(ms) {
		cmd = append(cmd, ms[mode].args...)
	}
	return append(cmd, config.PromptArgs(agent, prompt)...)
}

// taskProjects lists the folders of session's groups and tabs, in sidebar
// order, and picks group's, else the tab ws's. hostOf is the host of a
// tab or group id: a shared session's folders are on several machines.
func taskProjects(st *model.State, session, ws, group string, hostOf func(string) string) ([]taskProject, int) {
	var out []taskProject
	add := func(p taskProject) int {
		if i := slices.IndexFunc(out, func(o taskProject) bool { return o.dir == p.dir && o.host == p.host }); i >= 0 {
			out[i].git = out[i].git || p.git
			out[i].base = cmp.Or(out[i].base, p.base)
			out[i].group = cmp.Or(out[i].group, p.group)
			return i
		}
		out = append(out, p)
		return len(out) - 1
	}
	home, _ := os.UserHomeDir()
	pick := -1
	groups := map[string]model.Project{}
	for _, p := range st.Projects {
		if p.SessionID == session {
			groups[p.ID] = p
		}
	}
	for _, w := range st.Ordered(session) {
		if w.Detached {
			continue
		}
		// A worktree pitwall made counts as its main checkout, which new
		// worktrees come from.
		dir := cmp.Or(w.WorktreeRoot, w.RepoRoot, w.Path)
		g := groups[w.ProjectID].ID
		if p := groups[w.ProjectID]; p.Root != "" && p.Root != dir {
			g = "" // a tab of another folder in a folder's group
		}
		bs, git := st.Stats[w.ID]
		name := filepath.Base(dir)
		if dir == home {
			name = "~"
		}
		i := add(taskProject{name: name, dir: dir, group: g, host: hostOf(w.ID), git: git || w.Branch != "", base: gitstat.BranchName(bs.Base)})
		if w.ID == ws && group == "" || g == group && group != "" && pick < 0 {
			pick = i
		}
	}
	for _, p := range st.Projects {
		if p.SessionID == session && p.Root != "" {
			i := add(taskProject{name: p.Name, dir: p.Root, host: hostOf(p.ID), git: p.Kind == model.ProjectGit})
			out[i].group = p.ID // the folder's own group over a group of tabs
			if p.ID == group {
				pick = i
			}
		}
	}
	return out, max(pick, 0)
}

// worktreeName is the worktree name a prompt suggests: the first few words
// of its first line, as a branch name.
func worktreeName(prompt string) string {
	var words []string
	n := 0
	for _, w := range strings.FieldsFunc(strings.ToLower(model.Task{Cmd: []string{"", prompt}}.Title()), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9')
	}) {
		if len(words) == 5 || n+len(w) > 40 {
			break
		}
		words, n = append(words, w), n+len(w)+1
	}
	return strings.Join(words, "-")
}

// openTask opens the New task dialog on group's folder, else the open tab's.
func (u *ui) openTask(st *model.State, group string) {
	t := &u.task
	t.profile.reset(u.cfg)
	t.projects, t.project = taskProjects(st, u.nav.session, u.nav.workspace, group, u.hostOf)
	if len(t.projects) == 0 {
		return
	}
	if curHost() == "" {
		home, _ := os.UserHomeDir()
		t.agents = findAgents(home)
	} else { // the agents on the host are not on this PATH
		t.agents = nil
		for _, a := range welcomeAgents {
			t.agents = append(t.agents, foundAgent{cmd: a.cmd, name: a.name})
		}
	}
	if u.chatClaude() {
		t.agents = withTerminal(t.agents, "claude")
	}
	if u.chatOn(model.ProviderAntigravity) {
		t.agents = withTerminal(t.agents, "agy")
	}
	for _, p := range u.cfg.Presets {
		vars := slices.Clone(p.Env)
		if p.Guard {
			vars = append(vars, guard.Env+"=1")
		}
		t.agents = append(t.agents, foundAgent{cmd: p.Agent, name: p.Name, preset: true, args: p.Args, vars: vars})
	}
	t.picked, t.modes = make([]bool, len(t.agents)), make([]int, len(t.agents))
	t.models = make([]taskModel, len(t.agents))
	home, _ := os.UserHomeDir()
	if curHost() != "" { // the local cache does not describe the host
		home = ""
	}
	for i, a := range t.agents {
		m := &t.models[i]
		m.choices = taskModels(a.cmd, home)
		m.editor.SingleLine, m.editor.Submit = true, true
		m.key = a.cmd
		if a.preset {
			m.key = "preset:" + a.name
		}
		selection, ok := u.gui.TaskModels[m.key]
		if !ok && a.preset {
			selection = taskPresetModel(a.args)
		}
		m.editor.SetText(cmp.Or(selection, "default"))
	}
	t.scroll = widget.List{}
	t.scroll.Axis = gl.Vertical
	if len(t.agents) > 0 {
		t.picked[max(0, slices.IndexFunc(t.agents, func(a foundAgent) bool { return a.cmd == u.gui.TaskAgent }))] = true
	}
	t.scheduled = false
	t.fresh = false
	t.at.SetText("")
	t.every.SetText("")
	t.at.SingleLine, t.every.SingleLine = true, true
	t.err, t.focus = "", true
	t.prompt.Submit, t.name.SingleLine, t.base.SingleLine, t.branch.SingleLine, t.issue.SingleLine = false, true, true, true, true
	t.name.Submit, t.base.Submit, t.branch.Submit, t.issue.Submit = true, true, true, true
	t.prompt.SetText(t.preset)
	t.preset = ""
	t.name.SetText("")
	t.branch.SetText("")
	t.issue.SetText("")
	t.autoName = ""
	t.pickProject(t.project, u.invalidate)
	u.modal.open(modalTask, "")
}

// pickProject selects project i: its branches, its default branch as the
// base, and its open issues, fetched in the background with invalidate
// called once they are in (see taskIssues.load). Outside a repo only "This
// folder" is left.
func (t *taskDialog) pickProject(i int, invalidate func()) {
	t.project = i
	p := t.projects[i]
	t.base.SetText(p.base)
	t.refs = proto.WorktreeInfo{}
	t.issues.load(p, invalidate)
	if !p.git {
		t.where = whereHere
		return
	}
	if p.host == "" { // the repo is on the host otherwise, whatever tab is open
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		r, _ := gitstat.ListRefs(ctx, p.dir)
		cancel()
		t.refs.Local, t.refs.Remote = r.Local, r.Remote
	}
}

// slashCommands is the / menu for the prompt: that of the first picked
// agent, Claude Code or agy, in the picked folder, with the account
// profile's and preset's config dir, read again when any of them
// changes. None for another agent, or for a host's folder, which this
// window cannot read.
// shortcut: several picked agents get the first one's menu; a mixed
// pick would need the commands all of them read.
func (t *taskDialog) slashCommands(cfg config.Settings) ([]session.Command, model.Provider) {
	i := slices.Index(t.picked, true)
	if i < 0 || t.projects[t.project].host != "" {
		return nil, ""
	}
	a, dir := t.agents[i], t.projects[t.project].dir
	env, _ := cfg.ProfileEnv(t.profile.name(), a.vars)
	var p model.Provider
	var conf string
	var list func(conf, cwd string) []session.Command
	switch a.cmd {
	case "claude":
		p, conf, list = model.ProviderClaude, claude.ConfigDir(env, dir), claude.Commands
	case "agy":
		p, list = model.ProviderAntigravity, antigravity.Commands
		conf, _ = os.UserHomeDir()
		for _, e := range env {
			if h, ok := strings.CutPrefix(e, "HOME="); ok {
				conf = h
			}
		}
	default:
		return nil, ""
	}
	if key := a.cmd + "\x00" + dir + "\x00" + conf; key != t.slashFor {
		t.slashFor, t.slashCmds = key, list(conf, dir)
	}
	return t.slashCmds, p
}

// issueList is the project's open issues, none until they are fetched.
func (t *taskDialog) issueList() []forge.Issue {
	l, _, _ := t.issueState()
	return l
}

// issueState is the project's open issues, whether they are still being
// fetched, and issueHint's line.
func (t *taskDialog) issueState() ([]forge.Issue, bool, string) {
	t.issues.mu.Lock()
	defer t.issues.mu.Unlock()
	return t.issues.list, t.issues.loading, t.issues.hint
}

// issueLabel is how the issue field lists i.
func issueLabel(i forge.Issue) string {
	return i.Ref() + " " + i.Title
}

// issueBranch is the branch a task on issue i gets: Linear's branch name,
// else its key or issue-<n>, and the first words of its title.
func issueBranch(i forge.Issue) string {
	if i.Branch != "" {
		return i.Branch
	}
	ref := fmt.Sprintf("issue-%d", i.Number)
	if i.Key != "" {
		ref = strings.ToLower(i.Key)
	}
	return strings.TrimSuffix(ref+"-"+worktreeName(i.Title), "-")
}

// take puts the match s in field e. For the issue field, s's issue fills
// in the prompt and names the worktree; both stay editable.
func (t *taskDialog) take(e *widget.Editor, s string) {
	setText(e, s)
	if e != &t.issue {
		return
	}
	for _, i := range t.issueList() {
		if issueLabel(i) == s {
			setText(&t.prompt, i.Prompt())
			// The caret stays at the start, where issue-<n> shows, and the
			// prompt no longer names the worktree.
			t.name.SetText(issueBranch(i))
			t.autoName = ""
		}
	}
}

// pickAgent picks agent i alone, or with add adds it to the picked ones or
// drops it from them. Several agents each need a new worktree, so picking
// a second one in a repo switches Where to it.
func (t *taskDialog) pickAgent(i int, add bool) {
	n := t.pickedCount()
	switch {
	case !add:
		clear(t.picked)
	case t.picked[i] && n > 1:
		t.picked[i] = false
		return
	}
	t.picked[i] = true
	if t.pickedCount() > 1 && t.projects[t.project].git {
		t.where = whereWorktree
	}
}

func (t *taskDialog) pickedCount() int {
	n := 0
	for _, p := range t.picked {
		if p {
			n++
		}
	}
	return n
}

// target says where the task runs, for the line under Where.
func (t *taskDialog) target() string {
	dir := model.ShortPath(t.projects[t.project].dir)
	switch t.where {
	case whereWorktree:
		if t.pickedCount() > 1 {
			return "A new worktree per agent in " + dir + "/.worktrees, each on a new branch off " + cmp.Or(strings.TrimSpace(t.base.Text()), "the default branch") + "."
		}
		return "A new worktree in " + dir + "/.worktrees, on a new branch off " + cmp.Or(strings.TrimSpace(t.base.Text()), "the default branch") + "."
	case whereBranch:
		return "A new worktree in " + dir + "/.worktrees, on the branch as it is."
	}
	return "Runs in " + dir + "."
}

// tasks is the dialog's tasks, one per picked agent, or why they cannot
// start. With several agents each gets its own worktree, on a branch named
// after the agent too.
func (t *taskDialog) tasks() ([]model.Task, error) {
	p := t.projects[t.project]
	prompt := strings.TrimSpace(t.prompt.Text())
	if prompt == "" {
		return nil, errors.New("Write a prompt for the agent.")
	}
	if len(t.agents) == 0 {
		return nil, errors.New("No agent CLI is on PATH.")
	}
	several := t.pickedCount() > 1
	if several && t.where != whereWorktree {
		return nil, errors.New("Several agents need a new worktree each: pick New worktree under Where.")
	}
	task := model.Task{GroupID: p.group, Dir: p.dir}
	switch t.where {
	case whereWorktree:
		if task.Worktree = strings.TrimSpace(t.name.Text()); worktreeName(task.Worktree) == "" {
			return nil, errors.New("Name the worktree with a letter or digit.")
		}
		task.Base = strings.TrimSpace(t.base.Text())
		task.FreshWorktree = t.fresh
	case whereBranch:
		if task.Branch = strings.TrimSpace(t.branch.Text()); task.Branch == "" {
			return nil, errors.New("Pick the branch to check out.")
		}
	}
	var out []model.Task
	for i, a := range t.agents {
		if !t.picked[i] {
			continue
		}
		path := a.cmd
		if p.host == "" {
			// why: the daemon runs it with its own PATH, as pitwall new
			// does; a host's PATH is not this one's.
			if found, err := exec.LookPath(a.cmd); err == nil {
				path, _ = filepath.Abs(found)
			}
		}
		at := task
		at.Profile = t.profile.name()
		args := a.args
		if i < len(t.models) {
			args = config.WithModel(a.cmd, args, cmp.Or(strings.TrimSpace(t.models[i].editor.Text()), "default"))
		}
		at.Cmd, at.Env = taskCmd(path, a.cmd, args, t.modes[i], prompt), a.vars
		if several && a.preset {
			at.Worktree += "-" + worktreeName(a.name)
		} else if several {
			at.Worktree += "-" + a.cmd
		}
		out = append(out, at)
	}
	return out, nil
}

// submitTask sends the dialog's tasks, queued or started, and closes it.
// Started together, their tabs open next to each other in this order.
func (u *ui) submitTask(st *model.State, queue bool) {
	t := &u.task
	tasks, err := t.tasks()
	if err != nil {
		t.err = err.Error()
		return
	}
	var next time.Time
	var repeat time.Duration
	if queue && t.scheduled {
		next, repeat, err = model.ParseTaskSchedule(strings.TrimSpace(t.at.Text()), strings.TrimSpace(t.every.Text()), time.Now())
		if err != nil {
			t.err = err.Error()
			return
		}
		if repeat > 0 && (t.where == whereBranch || t.where == whereWorktree && !t.fresh) {
			t.err = "Repeating tasks need This folder or Fresh worktree each run under Where."
			return
		}
		if next.IsZero() {
			t.err = "Enter a start time or repeat interval."
			return
		}
		if linkLevel(u.b) < proto.ScheduleLevel {
			t.err = "Task schedules work once the older pitwall daemon restarts."
			return
		}
	}
	if !queue {
		u.nav.expectSession(st) // the new tab shows once it opens
	}
	for _, task := range tasks {
		if task.FreshWorktree && linkLevel(u.b) < proto.TaskWorktreeLevel {
			t.err = "Fresh task worktrees work once the older pitwall daemon restarts."
			return
		}
		if task.Profile != "" && linkLevel(u.b) < proto.ProfileLevel {
			t.err = "Account profiles work once the older pitwall daemon restarts."
			return
		}
		if len(task.Env) > 0 && linkLevel(u.b) < proto.EnvLevel {
			t.err = "The pitwall daemon running is older than this window and would drop the preset's variables and the guard. They work once it restarts."
			return
		}
		if slices.ContainsFunc(task.Env, guard.EnvOn) && linkLevel(u.b) < proto.GuardGateLevel {
			t.err = "The pitwall daemon running is older than this window and would start a guarded agent without checking for pitwall's hooks. The guard works once it restarts."
			return
		}
	}
	var agents []foundAgent // tasks' agents, in the same order
	for i, a := range t.agents {
		if t.picked[i] {
			agents = append(agents, a)
		}
	}
	for i, task := range tasks {
		task.NextStart, task.Repeat = next, repeat
		task.SessionID = u.nav.session
		// shortcut: a queued or scheduled Claude task still runs the TUI; the daemon's task runner starts panes only.
		if c, ok := chatTask(task); ok && !queue && !agents[i].terminal && u.chatOn(c.Provider) && t.projects[t.project].host == "" {
			u.send(c)
			continue
		}
		nt := proto.NewTask{Task: task, Queue: queue, FromPane: u.nav.focused()}
		if _, ok := u.b.(Hoster); ok && t.projects[t.project].host != "" {
			// The folder is on that host, whatever the focused tab's is.
			if err := u.b.Send(NewTaskOn{Host: t.projects[t.project].host, Task: nt}); err != nil {
				t.err = err.Error()
				return
			}
			continue
		}
		if !u.send(nt) {
			u.nav.sessions = nil
			t.err = "The pitwall daemon running is older than this window and cannot start tasks. They work once it restarts."
			return
		}
	}
	// The first picked agent and each model survive reopening.
	u.gui.TaskAgent = t.agents[slices.Index(t.picked, true)].cmd
	if u.gui.TaskModels == nil {
		u.gui.TaskModels = make(map[string]string)
	}
	for i := range t.agents {
		if t.picked[i] {
			u.gui.TaskModels[t.models[i].key] = cmp.Or(strings.TrimSpace(t.models[i].editor.Text()), "default")
		}
	}
	u.updateGUI(func(g *guiState) bool {
		g.TaskAgent, g.TaskModels = u.gui.TaskAgent, u.gui.TaskModels
		return true
	})
	u.modal.close()
}
