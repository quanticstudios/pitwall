package fleet

import (
	"cmp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/roster"
)

// Stage is how far a lane's work has verifiably got, Claimed to Merged.
// Attention (a question, a failure) is kept apart from it.
type Stage int

const (
	StageQueued Stage = iota // planned, no tab yet
	StageClaimed
	StageWorking
	StagePushed // the remote branch holds the local head
	StagePR
	StageCI // its pull request has checks
	StageMerged
)

// Attention is what a lane wants from the user, apart from its stage.
type Attention int

const (
	AttentionNone Attention = iota
	AttentionNeedsYou
	AttentionFailed
)

// IdleKind is why a worker that is not working stopped.
type IdleKind string

const (
	IdleReported IdleKind = "reported" // its turn ended with a report
	IdleSilent   IdleKind = "silent"   // its turn ended with no report
	IdleUnpushed IdleKind = "unpushed" // it said done, but its branch is not pushed
	IdleShell    IdleKind = "shell"    // its turn ended with a background shell running
)

// SilentAfter is how long an idle worker with no report waits before its
// lane needs you.
const SilentAfter = 2 * time.Minute

// UnknownBase labels a repo's rail when neither origin/HEAD nor a local
// default branch is known.
const UnknownBase = "unknown"

// OwnGroup names the group of lanes that belong to no stack.
const OwnGroup = "On their own"

// StallAfter is how long an idle worker before PR may sit before it reads
// as stalled.
const StallAfter = 10 * time.Minute

// Input is what Graph reads.
type Input struct {
	State    model.State // one session's view
	Settings config.Settings
	Now      time.Time
	// Orchestrator limits the graph to one orchestrator tab; "" takes all.
	Orchestrator string
	// Subagents is, per worker tab id, its in-process subagents, which the
	// state does not hold.
	Subagents map[string][]Crew
}

// Driver is the agent running a lane and the one it replaced.
type Driver struct {
	Provider              model.Provider
	Preset, Model, Effort string
	PrevPreset, PrevModel string // set after a respawn: "old -> new"
	PrevEffort            string // the replaced model's effort, when known
	Reason                string
}

// Crew is one of a worker's own helpers: a child tab or a subagent.
type Crew struct {
	ID       string
	Name     string
	Provider model.Provider
	Agent    string           `json:",omitempty"`
	Face     *model.AgentFace `json:",omitempty"`
	State    model.LaneState
	Subagent bool // in-process, not a tab
}

// StageInfo is one stage in a lane's cast, for the fleet map, inspector, and phone.
type StageInfo struct {
	Agent      string           `json:",omitempty"`
	Face       *model.AgentFace `json:",omitempty"`
	Model      string           `json:",omitempty"`
	Driver     string           `json:",omitempty"`
	Provider   model.Provider   `json:",omitempty"`
	StartedAt  time.Time        `json:",omitzero"`
	FinishedAt time.Time        `json:",omitzero"`
	SignedOff  time.Time        `json:",omitzero"`
	Spec       string           `json:",omitempty"`
	// At is the station the lane had reached when this stage began: the
	// map draws its hand-off there.
	At Stage `json:",omitempty"`
}

// Wait is a queued lane's dependency, with the ticket it names.
type Wait struct {
	Task, Ticket string
	Until        model.WaitUntil // "" means merged
}

// Land says where a lane's work goes.
type Land int

const (
	LandRail  Land = iota // straight to the repo's base rail, no PR yet
	LandGroup             // into its group's pull request ring
	LandOwn               // its own pull request ring
)

// Lane is one worker or queued task.
type Lane struct {
	ID           string // the worker tab id, or owner + "/" + task id when queued
	Workspace    string // "" when queued
	Owner        string // the orchestrator tab
	Task         string // the fleet task id, "" for a worker with none
	Ticket       string
	Title        string
	Branch       string
	Onto         string
	Queued       bool
	WaitsFor     []Wait
	Stage        Stage
	Attention    Attention
	State        model.LaneState // the Crew phase, "" when queued
	Driver       Driver
	Agent        string           // named agent role, "" when unset
	Face         *model.AgentFace `json:",omitempty"`
	Skills       []string         // loaded skill names
	Stages       []StageInfo      `json:",omitempty"`
	StageIndex   int              `json:",omitempty"`
	CurrentStage string           // active stage name (or "done"), "" when unstaged
	StageChain   string           // e.g. "designer ✓ → frontend ● → reviewer → qa"
	Spec         string           // design spec path from an earlier stage, if any
	Lane         string           // small, normal or big
	Local        bool             `json:",omitempty"` // no push or pull request is coming
	Start        time.Time
	Timebox      time.Duration
	Elapsed      time.Duration // to now, or to its last phase change once done
	StateSince   time.Time     `json:",omitempty"` // when l entered its current state
	StateFor     time.Duration `json:",omitempty"` // time spent in the current state at build time
	Additions    int
	Deletions    int
	Crew         []Crew
	// Escalated is set once pitwall has started a replacement agent on the
	// lane after repeat red checks: the outcome counts a respawn. Telling
	// the parent, or a respawn that failed to start, leaves it false.
	Escalated bool

	// TitleFrom says where Title came from: "task", "ticket", "agent" (the
	// title the agent gave its terminal) or "branch".
	TitleFrom string `json:",omitempty"`
	// Idle says why a worker that is not working stopped, "" while it works.
	Idle IdleKind `json:",omitempty"`
	// ReportLine is the newest line of the worker's last report.
	ReportLine string `json:",omitempty"`
	// Silent is set once an idle worker has gone SilentAfter without a
	// report; the lane then needs you.
	Silent bool `json:",omitempty"`
	// FailedChecks names the lane's failed CI checks, newest run.
	FailedChecks []string `json:",omitempty"`

	// The rest up to Land is set in a Snapshot only.

	// CISent is how often pitwall sent the worker its failed checks, and
	// CISentAt when it last did.
	CISent   int       `json:",omitempty"`
	CISentAt time.Time `json:",omitzero"`
	// History is the worker's newest state changes, oldest first; HistoryCut
	// is set when it had more.
	History    []model.WorkerEvent `json:",omitempty"`
	HistoryCut bool                `json:",omitempty"`
	// SignOff is the design that waits for the user, nil for none.
	SignOff *SignOff `json:",omitempty"`

	Land Land
	// Ring is the lane's own pull request ring with LandOwn, or its group's
	// with LandGroup.
	Ring *Ring
}

// SignOff is a design that waits for the user, as a Snapshot shows it.
type SignOff struct {
	Next       string // the stage that builds it
	Summary    string `json:",omitempty"` // the designer's words
	SummaryCut bool   `json:",omitempty"`
	Spec       string `json:",omitempty"` // relative to the worktree, as Files are
	Files      []string
	FilesCut   bool      `json:",omitempty"`
	Error      string    `json:",omitempty"` // why the last hand-off failed
	OpenedAt   time.Time // names this sign-off in an answer
}

// Ring is a pull request station: a group PR several lanes merge into, or
// one lane's own.
type Ring struct {
	Branch string // its head branch
	Base   string // the branch it targets, "" when unknown
	PR     int    // 0 while planned
	State  model.PRState
	CI     model.CheckState
	Group  bool
	// Under is the ring this one is stacked on; nil when it targets the
	// rail. Only the bottom ring of a stack reaches the rail.
	Under *Ring
}

// Planned reports whether the ring's pull request is not open yet.
func (r *Ring) Planned() bool { return r.PR == 0 }

// Group is one stack's lanes under a header.
type Group struct {
	Name  string // the stack's name, its bottom branch, or OwnGroup
	Ring  *Ring  // the group PR or the bottom PR of a chain; nil for OwnGroup
	Lanes []*Lane
}

// Repo is the lanes landing in one repository, with one base rail.
type Repo struct {
	Root   string
	Base   string // the default branch, or UnknownBase
	Groups []Group
}

// Orchestrator is a tab with workers or a plan, for the map's nodes.
type Orchestrator struct {
	ID, Name string
	Provider model.Provider
	Agent    string           `json:",omitempty"`
	Face     *model.AgentFace `json:",omitempty"`
	Workers  int
	Queued   int
}

// Graph is the fleet as the map and the phone draw it.
type Graph struct {
	Orchestrators []Orchestrator
	Repos         []Repo
}

// Lanes returns every lane in drawing order.
func (g Graph) Lanes() []*Lane {
	var out []*Lane
	for _, r := range g.Repos {
		for _, gr := range r.Groups {
			out = append(out, gr.Lanes...)
		}
	}
	return out
}

// Build projects in.State into the fleet graph. Lanes keep their order when
// activity changes: by stack, then task order, then start time.
func Build(in Input) Graph {
	st := in.State
	byID := map[string]model.Workspace{}
	order := map[string]int{}
	for _, c := range st.Closed {
		byID[c.Tab.ID] = c.Tab
	}
	for i, w := range st.Workspaces {
		byID[w.ID] = w
		order[w.ID] = i
	}
	assigned := map[string]bool{}
	for _, plan := range st.Fleet {
		for _, t := range plan.Tasks {
			assigned[t.Workspace] = true
		}
	}
	var g Graph
	var lanes []*Lane
	for _, o := range orchestrators(st, in.Orchestrator) {
		ow := byID[o]
		plan := st.Fleet[o]
		orch := Orchestrator{
			ID: o, Name: name(ow), Provider: provider(st, o),
			Agent: ow.Lane.Agent, Face: faceFromState(st, ow.Lane.Agent, ow.Lane.Face),
		}
		for _, t := range plan.Tasks {
			if !t.Queued() {
				if _, live := order[t.Workspace]; !live {
					continue // closed
				}
				lanes = append(lanes, worker(in, byID[t.Workspace], o, &t))
				orch.Workers++
				continue
			}
			lanes = append(lanes, queued(in, plan, o, t))
			orch.Queued++
		}
		for _, w := range st.Workspaces {
			if w.Parent == o && !w.Detached && !assigned[w.ID] {
				lanes = append(lanes, worker(in, w, o, nil))
				orch.Workers++
			}
		}
		g.Orchestrators = append(g.Orchestrators, orch)
	}
	g.Repos = group(st, lanes, byID, order)
	return g
}

// HasFleet reports whether st has any orchestrator with workers or a fleet plan.
func HasFleet(st model.State) bool { return len(orchestrators(st, "")) > 0 }

// orchestrators are the tabs with a plan or a direct worker, in tab order.
func orchestrators(st model.State, only string) []string {
	var out []string
	has := map[string]bool{}
	for o := range st.Fleet {
		has[o] = true
	}
	for _, w := range st.Workspaces {
		if w.Parent != "" && !w.Detached {
			has[w.Parent] = true
		}
	}
	for _, w := range st.Workspaces {
		if has[w.ID] && model.Orchestrator(w) && (only == "" || w.ID == only) {
			out = append(out, w.ID)
			delete(has, w.ID)
		}
	}
	// Plans whose orchestrator tab closed, by id so the order is stable.
	var rest []string
	for o := range has {
		if _, ok := st.Fleet[o]; ok && (only == "" || o == only) && !slices.ContainsFunc(st.Workspaces, func(w model.Workspace) bool { return w.ID == o }) {
			rest = append(rest, o)
		}
	}
	slices.Sort(rest)
	return append(out, rest...)
}

func name(w model.Workspace) string {
	if w.NameSet {
		return w.Name
	}
	return cmp.Or(w.Label, w.Name, w.ID)
}

func provider(st model.State, ws string) model.Provider {
	for _, p := range st.Panes {
		if p.WorkspaceID == ws && p.Provider != "" {
			return p.Provider
		}
	}
	for _, c := range st.Chats {
		if c.WorkspaceID == ws && c.Provider != "" {
			return c.Provider
		}
	}
	for _, a := range st.Activities {
		if a.WorkspaceID == ws && a.Provider != "" {
			return a.Provider
		}
	}
	return ""
}

var (
	builtinFacesOnce sync.Once
	builtinFacesMap  map[string]model.AgentFace
)

func builtinFace(name string) (model.AgentFace, bool) {
	builtinFacesOnce.Do(func() {
		agents := roster.Builtin()
		builtinFacesMap = make(map[string]model.AgentFace, len(agents))
		for _, a := range agents {
			builtinFacesMap[a.Name] = model.AgentFace{
				Name: a.Name, Title: a.Title, Color: a.Color, Glyph: a.Glyph,
			}
		}
	})
	f, ok := builtinFacesMap[name]
	return f, ok
}

func faceFromState(st model.State, name string, explicit *model.AgentFace) *model.AgentFace {
	var f model.AgentFace
	if explicit != nil {
		f = *explicit
	}
	f.Name = cmp.Or(f.Name, name)
	if f.Name == "" {
		return nil
	}
	if st.Faces != nil {
		if sf, ok := st.Faces[f.Name]; ok {
			f.Title = cmp.Or(f.Title, sf.Title)
			f.Color = cmp.Or(f.Color, sf.Color)
			f.Glyph = cmp.Or(f.Glyph, sf.Glyph)
			f.Avatar = cmp.Or(f.Avatar, sf.Avatar)
		}
	}
	if bf, ok := builtinFace(f.Name); ok {
		f.Title = cmp.Or(f.Title, bf.Title)
		f.Color = cmp.Or(f.Color, bf.Color)
		f.Glyph = cmp.Or(f.Glyph, bf.Glyph)
	}
	return &f
}

func stageProvider(s model.StageStep, laneProv model.Provider, active bool) model.Provider {
	if s.Model != "" {
		if m, ok := roster.ModelByID(s.Model); ok {
			if p := FamilyProvider(m.Family); p != "" {
				return p
			}
		}
		if id := MatchModelID("", s.Model); id != "" {
			if m, ok := roster.ModelByID(id); ok {
				if p := FamilyProvider(m.Family); p != "" {
					return p
				}
			}
		}
	}
	if active {
		return laneProv
	}
	return ""
}

func worker(in Input, w model.Workspace, owner string, t *model.FleetTask) *Lane {
	st := in.State
	ticket := st.Ticket(w)
	title, titleFrom := laneTitle(st, w, t, ticket)
	l := &Lane{
		ID: w.ID, Workspace: w.ID, Owner: owner, Branch: w.Branch,
		Ticket: ticket, Title: title, TitleFrom: titleFrom, Agent: w.Lane.Agent,
		Face:   faceFromState(st, w.Lane.Agent, w.Lane.Face),
		Skills: slices.Clone(w.Lane.Skills), StageIndex: w.Lane.StageIndex,
		CurrentStage: w.Lane.CurrentStage(),
		StageChain:   w.Lane.StageChain(), Spec: w.Lane.SpecPath(), Lane: w.Lane.Name,
		State: st.WorkerLaneState(w), Timebox: w.Lane.Timebox, Local: w.Lane.Local,
	}
	outcome := w.Lane.Outcome
	if t != nil {
		outcome = cmp.Or(t.Outcome, outcome)
		l.Task, l.Onto = t.ID, t.Onto
		l.Lane = cmp.Or(l.Lane, t.Lane)
	}
	l.Escalated = outcome != nil && outcome.Respawns > 0
	l.Driver = Driver{
		Provider: provider(st, w.ID), Preset: w.Lane.Driver, Model: w.Lane.Model, Effort: w.Lane.Effort,
		PrevPreset: w.Lane.PrevDriver, PrevModel: w.Lane.PrevModel, Reason: w.Lane.RouteReason,
	}
	for _, p := range st.Panes {
		if p.WorkspaceID == w.ID {
			l.Driver.Model = cmp.Or(l.Driver.Model, p.Model)
			l.Driver.Effort = cmp.Or(l.Driver.Effort, p.Effort)
		}
	}
	for _, c := range st.Chats {
		if (w.Chat != "" && c.ID == w.Chat) || c.WorkspaceID == w.ID {
			l.Driver.Provider = cmp.Or(c.Provider, l.Driver.Provider)
			if c.Model != "" {
				if c.Model != l.Driver.Model {
					l.Driver.Effort = c.Effort
				}
				l.Driver.Model = c.Model
			}
			l.Driver.Effort = cmp.Or(c.Effort, l.Driver.Effort)
		}
	}
	if len(w.Lane.Stages) > 0 {
		l.Stages = make([]StageInfo, len(w.Lane.Stages))
		for i, s := range w.Lane.Stages {
			prov := stageProvider(s, l.Driver.Provider, i == w.Lane.StageIndex)
			l.Stages[i] = StageInfo{
				Agent:      s.Agent,
				Face:       faceFromState(st, s.Agent, s.Face),
				Model:      s.Model,
				Driver:     s.Driver,
				Provider:   prov,
				StartedAt:  s.StartedAt,
				FinishedAt: s.FinishedAt,
				SignedOff:  s.SignedOff,
				Spec:       s.Spec,
				At:         stageAt(st.WorkerHistory[w.ID], i, s.StartedAt),
			}
		}
	}
	l.Start = cmp.Or(w.Lane.AttemptStart, w.Lane.Start, historyStart(st, w.ID))
	if !l.Start.IsZero() {
		end := in.Now
		if h := st.WorkerHistory[w.ID]; (l.State == model.LaneDone || l.State == model.LaneMerged) && len(h) > 0 {
			end = h[len(h)-1].At
		}
		l.Elapsed = max(0, end.Sub(l.Start))
	}
	l.StateSince = stateSince(st, w.ID, l.State, l.Start)
	if !l.StateSince.IsZero() {
		l.StateFor = max(0, in.Now.Sub(l.StateSince))
	}
	stats := st.Stats[w.ID]
	l.Additions, l.Deletions = stats.Additions, stats.Deletions
	switch l.State {
	case model.LaneNeedsYou:
		l.Attention = AttentionNeedsYou
	case model.LaneFailed:
		l.Attention = AttentionFailed
	}
	l.Stage = StageWorking
	hasAct := slices.ContainsFunc(st.Activities, func(a model.Activity) bool { return a.WorkspaceID == w.ID })
	if l.State == model.LaneIdle && !hasAct {
		l.Stage = StageClaimed
	}
	if stats.Pushed {
		l.Stage = StagePushed
	}
	if pr, ok := st.PRs[w.ID]; ok && pr.State != model.PRClosed {
		l.Stage = StagePR
		if pr.CI() != model.CheckNone {
			l.Stage = StageCI
		}
		if pr.State == model.PRMerged {
			l.Stage = StageMerged
		}
		if pr.State == model.PROpen && pr.CI() == model.CheckFail {
			l.FailedChecks = failedChecks(pr)
			if l.Attention == AttentionNone {
				l.Attention = AttentionFailed // red checks while the agent works on a fix
			}
		}
	}
	l.Idle, l.ReportLine = laneIdle(st, w, l, stats)
	applySilence(l, in.Now)
	for _, c := range st.Workspaces {
		if c.Parent == w.ID && !c.Detached {
			l.Crew = append(l.Crew, Crew{
				ID: c.ID, Name: name(c), Provider: provider(st, c.ID),
				Agent: c.Lane.Agent, Face: faceFromState(st, c.Lane.Agent, c.Lane.Face),
				State: st.WorkerLaneState(c),
			})
		}
	}
	for _, c := range in.Subagents[w.ID] {
		c.Subagent = true
		l.Crew = append(l.Crew, c)
	}
	return l
}

func queued(in Input, plan model.FleetPlan, owner string, t model.FleetTask) *Lane {
	st, now := in.State, in.Now
	title, titleFrom := strings.TrimSpace(t.Title), ""
	if title != "" {
		titleFrom = "task"
	} else if t.Branch != "" {
		if bw := branchWords(t.Branch, t.Ticket); bw != "" {
			title, titleFrom = bw, "branch"
		}
	}
	l := &Lane{
		ID: owner + "/" + t.ID, Owner: owner, Task: t.ID, Ticket: t.Ticket, Title: title, TitleFrom: titleFrom,
		Onto: t.Onto, Queued: true, Lane: t.Lane, Local: t.Local,
		StateSince: t.QueuedAt,
	}
	if !l.StateSince.IsZero() && !now.IsZero() {
		l.StateFor = max(0, now.Sub(l.StateSince))
	}
	if len(t.Stages) > 0 {
		l.Agent = t.Stages[0]
		l.Face = faceFromState(st, t.Stages[0], nil)
		l.CurrentStage = t.Stages[0]
		l.StageChain = strings.Join(t.Stages, " → ")
		l.Stages = make([]StageInfo, len(t.Stages))
		for i, name := range t.Stages {
			cast := strings.TrimSpace(plan.Cast[name])
			l.Stages[i] = StageInfo{Agent: name, Face: faceFromState(st, name, nil), Model: cast, Provider: modelProvider(cast)}
		}
	}
	l.Driver = queuedDriver(in.Settings, t, plan.Cast[l.Agent])
	for _, w := range t.WaitsFor {
		dep := Wait{Task: w.Task, Until: w.Until}
		if d := plan.Task(w.Task); d != nil {
			if !d.Landed.IsZero() || merged(st, d.Workspace) {
				continue
			}
			dep.Ticket = d.Ticket
			if w := st.Workspace(d.Workspace); w != nil && d.Ticket == "" {
				dep.Ticket = st.Ticket(*w)
			}
		}
		l.WaitsFor = append(l.WaitsFor, dep)
	}
	return l
}

// merged reports whether the pull request of tab id, open or closed, merged.
func merged(st model.State, id string) bool {
	return id != "" && (st.PRs[id].State == model.PRMerged || slices.ContainsFunc(st.Closed, func(c model.ClosedTab) bool {
		return c.Tab.ID == id && c.End.State == model.LaneMerged
	}))
}

func modelProvider(raw string) model.Provider {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if m, ok := roster.ModelByID(strings.ToLower(raw)); ok {
		return FamilyProvider(m.Family)
	}
	if id := MatchModelID("", raw); id != "" {
		if m, ok := roster.ModelByID(id); ok {
			return FamilyProvider(m.Family)
		}
	}
	return ""
}

func queuedDriver(s config.Settings, t model.FleetTask, castModel string) Driver {
	presetName := strings.TrimSpace(t.Driver)
	cast := strings.TrimSpace(castModel)
	if presetName == "" && cast == "" && t.Lane != "" {
		if ls, ok := s.Fleet.Lane(t.Lane); ok {
			presetName = strings.TrimSpace(ls.Preset)
		}
	}
	drv := Driver{Preset: presetName}
	if presetName != "" {
		if p, ok := s.FindPreset(presetName); ok {
			drv.Provider = agent.Identify("", p.Agent)
			_, base, effort, _, _ := presetModelEffort(p)
			drv.Model = base
			drv.Effort = effort
			return drv
		}
	}
	if cast != "" {
		drv.Model = cast
		drv.Provider = modelProvider(cast)
	}
	return drv
}

// group sorts lanes into repos, stacks and rings. A plan stack with a
// branch is a group PR its lanes fan into; one without is a chain of the
// lanes' own pull requests. A queued lane, or one with Onto, gets a planned
// ring until its pull request opens.
func group(st model.State, lanes []*Lane, byID map[string]model.Workspace, order map[string]int) []Repo {
	checkoutOf := func(l *Lane) model.Workspace {
		if !l.Queued {
			return byID[l.Workspace]
		}
		return byID[l.Owner]
	}
	commonDirs := map[string]string{}
	for _, w := range st.Workspaces {
		if w.RepoCommonDir != "" {
			commonDirs[w.RepoRoot] = w.RepoCommonDir
		}
	}
	repoID := func(w model.Workspace) string {
		root := cmp.Or(w.WorktreeRoot, w.RepoRoot)
		return cmp.Or(w.RepoCommonDir, commonDirs[w.RepoRoot], commonDirs[root], root)
	}
	repoOf := func(l *Lane) string {
		return repoID(checkoutOf(l))
	}
	stackOf := map[*Lane]model.FleetStack{}
	taskOrder := map[*Lane]int{}
	for _, l := range lanes {
		plan := st.Fleet[l.Owner]
		taskOrder[l] = len(plan.Tasks)
		if l.Task == "" {
			continue
		}
		if i := slices.IndexFunc(plan.Tasks, func(t model.FleetTask) bool { return t.ID == l.Task }); i >= 0 {
			taskOrder[l] = i
			if j := slices.IndexFunc(plan.Stacks, func(s model.FleetStack) bool { return s.Name == plan.Tasks[i].Stack }); j >= 0 {
				stackOf[l] = plan.Stacks[j]
			}
		}
	}

	// Rings by head branch, per repo.
	rings := map[string]map[string]*Ring{}
	type repoRing struct {
		repo string
		ring *Ring
	}
	var allRings []repoRing
	register := func(repo string, r *Ring) {
		allRings = append(allRings, repoRing{repo, r})
		if rings[repo] == nil {
			rings[repo] = map[string]*Ring{}
		}
		if r.Branch != "" {
			rings[repo][r.Branch] = r
		}
	}
	type stackKey struct{ repo, owner, name string }
	groupRing := map[stackKey]*Ring{}
	for _, l := range lanes {
		s, ok := stackOf[l]
		k := stackKey{repoOf(l), l.Owner, s.Name}
		if !ok || s.Branch == "" && s.PR == 0 && s.Pull == nil || groupRing[k] != nil {
			continue
		}
		r := &Ring{Branch: s.Branch, Base: s.Base, PR: s.PR, Group: true}
		if s.Pull != nil {
			r.PR = cmp.Or(s.Pull.Number, r.PR)
			r.State, r.CI, r.Base = s.Pull.State, s.Pull.CI(), cmp.Or(s.Pull.Base, r.Base)
		}
		groupRing[k] = r
		register(k.repo, r)
	}
	// A lane another stacks onto needs a ring for it to sit under.
	onto := map[string]bool{}
	for _, l := range lanes {
		onto[l.Onto] = true
	}
	for _, l := range lanes {
		s, inStack := stackOf[l]
		g := groupRing[stackKey{repoOf(l), l.Owner, s.Name}]
		pr, hasPR := st.PRs[l.Workspace]
		hasPR = hasPR && pr.State != model.PRClosed
		switch {
		case hasPR:
			l.Ring = &Ring{Branch: l.Branch, Base: cmp.Or(pr.Base, l.Onto), PR: pr.Number, State: pr.State, CI: pr.CI()}
		case g != nil && !(l.Queued && l.Onto != ""):
			l.Ring, l.Land = g, LandGroup
			continue
		case inStack || l.Queued || l.Onto != "" || l.Branch != "" && onto[l.Branch]:
			l.Ring = &Ring{Branch: l.Branch, Base: l.Onto}
		default:
			continue // LandRail
		}
		l.Land = LandOwn
		register(repoOf(l), l.Ring)
	}
	for _, rr := range allRings {
		if u := rings[rr.repo][rr.ring.Base]; u != rr.ring {
			rr.ring.Under = u
		}
	}

	// A lane's group is its chain's bottom ring when it is a group PR or
	// holds more than one lane; else OwnGroup.
	held := map[*Ring]int{}
	for _, l := range lanes {
		if l.Land == LandOwn {
			held[bottom(l.Ring)]++
		}
	}
	var repos []Repo
	repoIdx := map[string]int{}
	groups := map[repoRing]*Group{}
	var keys []repoRing
	for _, l := range lanes {
		root := repoOf(l)
		if _, ok := repoIdx[root]; !ok {
			repoIdx[root] = len(repos)
			w := checkoutOf(l)
			if owner := byID[l.Owner]; repoID(owner) == root {
				w = owner
			}
			repos = append(repos, Repo{Root: cmp.Or(w.WorktreeRoot, w.RepoRoot), Base: UnknownBase})
		}
		k := repoRing{repo: root}
		if b := bottom(l.Ring); b != nil && (b.Group || held[b] > 1) {
			k.ring = b
		}
		gr := groups[k]
		if gr == nil {
			gr = &Group{Name: OwnGroup, Ring: k.ring}
			if k.ring != nil {
				gr.Name = cmp.Or(k.ring.Branch, "stack")
			}
			groups[k] = gr
			keys = append(keys, k)
		}
		if s, ok := stackOf[l]; ok && k.ring != nil && gr.Name == cmp.Or(k.ring.Branch, "stack") {
			gr.Name = s.Name
		}
		gr.Lanes = append(gr.Lanes, l)
		stacked := l.Onto != "" || l.Ring != nil && l.Ring.Under != nil
		if b := repoBase(st.Stats[l.Workspace], stacked); b != "" && repos[repoIdx[root]].Base == UnknownBase {
			repos[repoIdx[root]].Base = b
		}
	}
	// Orchestrator order keeps each orchestrator's rows contiguous in All view.
	orchOrder := map[string]int{}
	for _, l := range lanes {
		if _, ok := orchOrder[l.Owner]; !ok {
			orchOrder[l.Owner] = len(orchOrder)
		}
	}
	for _, gr := range groups {
		// Fan-in members first, then up the stack; by orchestrator in OwnGroup,
		// then task order, then start.
		rank := func(l *Lane) int {
			if l.Land == LandGroup || gr.Ring == nil {
				return 0
			}
			return 1 + depth(l.Ring)
		}
		start := func(l *Lane) time.Time {
			lane := byID[l.Workspace].Lane
			return cmp.Or(lane.OrigStart, lane.Start, historyStart(st, l.Workspace))
		}
		slices.SortStableFunc(gr.Lanes, func(a, b *Lane) int {
			ownerCmp := 0
			if gr.Ring == nil {
				ownerCmp = cmp.Compare(orchOrder[a.Owner], orchOrder[b.Owner])
			}
			return cmp.Or(ownerCmp, cmp.Compare(rank(a), rank(b)), cmp.Compare(taskOrder[a], taskOrder[b]),
				start(a).Compare(start(b)), cmp.Compare(order[a.Workspace], order[b.Workspace]))
		})
	}
	// Stacks in the order their first lane came, OwnGroup last.
	for _, own := range []bool{false, true} {
		for _, k := range keys {
			if (k.ring == nil) == own {
				r := &repos[repoIdx[k.repo]]
				r.Groups = append(r.Groups, *groups[k])
			}
		}
	}
	for i := range repos {
		for _, o := range repos[i].Groups {
			for _, l := range o.Lanes {
				if b := repoBase(st.Stats[l.Owner], false); b != "" && repos[i].Base == UnknownBase && repoOf(l) == repoID(byID[l.Owner]) {
					repos[i].Base = b
				}
			}
		}
	}
	return repos
}

// bottom is the ring at the foot of r's stack, the one that reaches the rail.
func bottom(r *Ring) *Ring {
	for i := 0; r != nil && r.Under != nil && i < 64; i++ { // 64 stops a cycle of bases
		r = r.Under
	}
	return r
}

func depth(r *Ring) int {
	n := 0
	for ; r != nil && r.Under != nil && n < 64; r = r.Under {
		n++
	}
	return n
}

// StateDuration is how long l has been in its current state at now, falling
// back to total elapsed time when no per-state timestamp was recorded.
func (l *Lane) StateDuration(now time.Time) time.Duration {
	if l.Queued || l.Stage == StageMerged {
		return 0
	}
	if !l.StateSince.IsZero() && !now.IsZero() {
		if (l.State == model.LaneDone && l.Idle != IdleSilent) || l.State == model.LaneMerged {
			return l.StateFor
		}
		return max(0, now.Sub(l.StateSince))
	}
	if l.StateFor > 0 {
		return l.StateFor
	}
	return l.Elapsed
}

// Stalled reports whether l is idle before PR past StallAfter at now.
func (l *Lane) Stalled(now time.Time) bool {
	return !l.Queued && (l.State == model.LaneIdle || l.Idle == IdleSilent) && l.Stage < StagePR &&
		(l.Attention == AttentionNone || l.Silent) && l.StateDuration(now) >= StallAfter
}

func applySilence(l *Lane, now time.Time) {
	if l.Idle == IdleSilent && l.Stage < StagePR && !now.IsZero() && l.StateDuration(now) >= SilentAfter {
		l.Silent = true
		if l.Attention == AttentionNone {
			l.Attention = AttentionNeedsYou
		}
	}
}

func laneTitle(st model.State, w model.Workspace, t *model.FleetTask, ticket string) (title, from string) {
	if t != nil {
		if s := strings.TrimSpace(t.Title); s != "" {
			return s, "task"
		}
	}
	if s := strings.TrimSpace(w.FleetMeta.Title); s != "" {
		return s, "ticket"
	}
	if s := agentTitle(st, w); s != "" {
		return s, "agent"
	}
	if w.Branch != "" {
		if s := branchWords(w.Branch, ticket); s != "" {
			return s, "branch"
		}
	}
	return name(w), ""
}

func agentTitle(st model.State, w model.Workspace) string {
	aps := st.AgentPanes(w)
	for _, exited := range []bool{false, true} {
		for _, ap := range aps {
			if ap.Pane.Exited != exited {
				continue
			}
			if s := strings.TrimSpace(ap.Pane.Title); !model.GenericTitle(w, s) {
				return s
			}
		}
	}
	if w.Chat != "" {
		for _, c := range st.Chats {
			if c.ID == w.Chat {
				if s := strings.TrimSpace(c.Title); !model.GenericTitle(w, s) {
					return s
				}
			}
		}
	}
	return ""
}

func laneIdle(st model.State, w model.Workspace, l *Lane, stats model.BranchStats) (IdleKind, string) {
	if l.State != model.LaneIdle && l.State != model.LaneDone {
		return "", ""
	}
	var acts []model.Activity
	for _, a := range st.Activities {
		if a.WorkspaceID == w.ID {
			acts = append(acts, a)
		}
	}
	act := model.Aggregate(acts)
	if act == nil {
		return "", ""
	}
	if act.State == model.StateWorking && act.Background {
		return IdleShell, ""
	}
	rep, hasRep := latestReport(st, w.ID)
	if hasRep && !rep.At.IsZero() && !act.UpdatedAt.IsZero() && rep.At.Before(act.UpdatedAt) && act.ReportStatus == "" {
		hasRep = false
	}
	line := ""
	if hasRep {
		line = strings.TrimSpace(rep.Line)
	}
	if st.LocalDone(w, *act) {
		return "", line
	}
	if act.ReportStatus == model.ReportDone {
		if !stats.Pushed && stats.Ahead > 0 && l.Stage < StagePushed {
			return IdleUnpushed, line
		}
		if line != "" {
			return IdleReported, line
		}
		return "", ""
	}
	if line != "" {
		return IdleReported, line
	}
	return IdleSilent, ""
}

func latestReport(st model.State, wsID string) (model.Report, bool) {
	var best model.Report
	found := false
	for _, list := range st.Reports {
		for _, r := range list {
			if r.Tab != wsID {
				continue
			}
			if !found || r.At.After(best.At) || (r.At.Equal(best.At) && r.Turn >= best.Turn) {
				best, found = r, true
			}
		}
	}
	return best, found
}

func failedChecks(pr model.PR) []string {
	var out []string
	for _, name := range pr.Failed() {
		if name != "" && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}

func stateSince(st model.State, id string, state model.LaneState, fallback time.Time) time.Time {
	if state == model.LaneMerged {
		if pr, ok := st.PRs[id]; ok && !pr.MergedAt.IsZero() {
			return pr.MergedAt
		}
	}
	if h := st.WorkerHistory[id]; len(h) > 0 && h[len(h)-1].State == state {
		i := len(h) - 1
		for i > 0 && h[i-1].State == state {
			i--
		}
		if !h[i].At.IsZero() {
			return h[i].At
		}
	}
	if state == model.LaneMerged {
		return time.Time{}
	}
	var latest, waiting time.Time
	for _, a := range st.Activities {
		if a.WorkspaceID != id || a.UpdatedAt.IsZero() {
			continue
		}
		if a.UpdatedAt.After(latest) {
			latest = a.UpdatedAt
		}
		switch a.State {
		case model.StateAwaitingInput, model.StatePendingApproval, model.StatePlanReady:
			if a.UpdatedAt.After(waiting) {
				waiting = a.UpdatedAt
			}
		case model.StateCompleted, model.StatePROpen, model.StateParked:
			if a.ReportStatus == model.ReportBlocked && a.UpdatedAt.After(waiting) {
				waiting = a.UpdatedAt
			}
		case model.StateWorking:
			if a.Background && a.ReportStatus == model.ReportBlocked && a.UpdatedAt.After(waiting) {
				waiting = a.UpdatedAt
			}
		}
	}
	if state == model.LaneNeedsYou && !waiting.IsZero() {
		return waiting
	}
	if !latest.IsZero() {
		return latest
	}
	if state == model.LaneDone {
		return time.Time{}
	}
	return fallback
}

// stageAt is where stage i began: Claimed for the first, else Working, or
// PR or CI when the history shows the lane had got there by started.
// Pushed leaves no history, so a hand-off after a push still reads Working.
func stageAt(h []model.WorkerEvent, i int, started time.Time) Stage {
	if i == 0 {
		return StageClaimed
	}
	at := StageWorking
	for _, e := range h {
		if started.IsZero() || e.At.After(started) {
			break
		}
		switch e.State {
		case model.LanePROpen:
			at = max(at, StagePR)
		case model.LaneCI:
			at = max(at, StageCI)
		}
	}
	return at
}

func historyStart(st model.State, id string) time.Time {
	if h := st.WorkerHistory[id]; len(h) > 0 {
		return h[0].At
	}
	return time.Time{}
}

func repoBase(s model.BranchStats, stacked bool) string {
	if s.DefaultBranch != "" {
		return s.DefaultBranch
	}
	if stacked || s.Base == "" {
		return ""
	}
	if b := strings.TrimPrefix(strings.TrimPrefix(s.Base, "refs/remotes/origin/"), "refs/heads/"); b == "main" || b == "master" {
		return b
	}
	return ""
}
