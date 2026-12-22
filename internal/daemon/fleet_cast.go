package daemon

import (
	"cmp"
	"fmt"
	"log"
	"maps"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/control"
	"github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/guard"
	"github.com/quanticstudios/pitwall/internal/logs"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/roster"
	"github.com/quanticstudios/pitwall/internal/skills"
	"github.com/quanticstudios/pitwall/internal/store"
)

const (
	stageMiddleLine = "A later stage follows you: commit on the branch, and don't push or open a pull request."
	stageLastLine   = "You are the last stage: push the branch and open the pull request, unless your brief says otherwise."
)

type preparedAgent struct {
	agent        roster.Agent
	roster       []roster.Agent
	settings     config.Settings
	preset       config.AgentPreset
	model        string // roster model id chosen by Cast (or matched from driver override)
	args         []string
	cli          model.Provider
	lane         string
	contract     string
	prompt       string
	reason       string
	skills       []string
	warnings     []string
	hasNextStage bool
}

func (d *Daemon) lookPath() func(string) (string, error) {
	if d.o.LookPath != nil {
		return d.o.LookPath
	}
	return exec.LookPath
}

func (d *Daemon) skillsEnv(workDir string, env []string) skills.Env {
	if d.o.SkillsEnv != nil {
		return d.o.SkillsEnv(workDir, env)
	}
	return fleet.SkillsEnvWithOverrides(workDir, env)
}

func cloneCooldowns(in map[string]map[model.Provider]time.Time) map[string]map[model.Provider]time.Time {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]map[model.Provider]time.Time, len(in))
	for k, v := range in {
		out[k] = maps.Clone(v)
	}
	return out
}

// prepareNamedAgent loads the roster, casts m.Agent, resolves the preset at the
// agent's effort, and reads the fleet contract. It runs outside d.mu except for
// a brief state snapshot.
func (d *Daemon) prepareNamedAgent(settings config.Settings, repoRoot, sessionID string, m proto.NewWorkspace) (*preparedAgent, error) {
	if m.Lane != "" && !slices.Contains(config.LaneNames, m.Lane) {
		return nil, fmt.Errorf("unknown lane %q: use small, normal or big", m.Lane)
	}
	agents, loadErrs := fleet.LoadRoster(settings, repoRoot)
	for _, err := range loadErrs {
		log.Printf("fleet: roster load: %v", err)
	}
	d.ingestRoster(repoRoot, agents)
	ag, ok := fleet.FindAgent(agents, m.Agent)
	if !ok {
		return nil, fmt.Errorf("unknown agent %q (see pitwall agents ls)", m.Agent)
	}

	d.mu.Lock()
	owner := m.ParentTab
	if owner == "" && m.ParentPane != "" {
		if t := d.paneTab(m.ParentPane); t != nil {
			owner = t.ID
		}
	}
	cycle := fleet.CycleCastFromState(d.st, owner, sessionID)
	limits := slices.Clone(d.routing.limits)
	cooldowns := cloneCooldowns(d.routing.cooldowns)
	var taskStages []string
	if m.Task != "" && owner != "" {
		plan := d.st.Fleet[owner]
		if t := plan.Task(m.Task); t != nil {
			taskStages = slices.Clone(t.Stages)
		}
	}
	var author string
	if ag.OtherFamily {
		author = fleet.AuthorModelFromState(d.st, settings, owner, m.Task, m.FleetMeta.Ticket, cmp.Or(m.From.Ref, m.Name), m.From.PR)
	}
	d.mu.Unlock()
	if len(limits) == 0 && d.o.Limits != nil {
		limits = d.o.Limits()
	}

	var preset config.AgentPreset
	var args []string
	var modelID, reason string

	if m.DriverOverride != "" || m.DriverReason != "" {
		if strings.TrimSpace(m.DriverOverride) == "" || strings.TrimSpace(m.DriverReason) == "" {
			return nil, fmt.Errorf("a driver override needs a preset and reason")
		}
		p, ok := settings.FindPreset(m.DriverOverride)
		if !ok {
			return nil, fmt.Errorf("no [[agents.preset]] named %q", m.DriverOverride)
		}
		preset, args = p, slices.Clone(p.Args)
		mdl, _, _ := config.SplitArgs(p.Agent, p.Args)
		modelID = fleet.MatchModelID(fleet.ProviderFamily(agent.Identify("", p.Agent)), mdl)
		reason = preset.Name + ": " + logs.Redact(strings.TrimSpace(m.DriverReason))
	} else {
		var err error
		preset, args, modelID, reason, err = d.castNamedAgent(settings, ag, cycle, limits, cooldowns, author, m.Env, m.LanePrograms)
		if err != nil {
			return nil, err
		}
	}

	fleetCfg := settings.Fleet
	if m.LaneContract != "" {
		if !filepath.IsAbs(m.LaneContract) {
			return nil, fmt.Errorf("the caller's fleet contract path must be absolute")
		}
		fleetCfg.Contract = m.LaneContract
	}
	contract, err := fleetCfg.ReadContract()
	if err != nil {
		return nil, err
	}

	lane := m.Lane
	if lane == "" && slices.Contains(config.LaneNames, ag.Lane) {
		lane = ag.Lane
	}

	chain, stageIdx := resolveStageChain(agents, ag.Name, taskStages)
	return &preparedAgent{
		agent:        ag,
		roster:       agents,
		settings:     settings,
		preset:       preset,
		model:        modelID,
		args:         args,
		cli:          agent.Identify("", preset.Agent),
		lane:         lane,
		contract:     contract,
		reason:       reason,
		hasNextStage: stageIdx >= 0 && stageIdx+1 < len(chain),
	}, nil
}

func (d *Daemon) castNamedAgent(
	settings config.Settings,
	ag roster.Agent,
	cycle map[string]string,
	limits []flow.Limit,
	cooldowns map[string]map[model.Provider]time.Time,
	author string,
	envVars []string,
	extraPrograms map[string]string,
) (preset config.AgentPreset, args []string, modelID, reason string, err error) {
	scores := roster.ComputeScores(roster.Boards(), nil, settings.Models.Overrides)
	state := fleet.RouteState{
		Now:              time.Now(),
		Limits:           limits,
		ProfileCooldowns: cooldowns,
		Env:              envVars,
	}
	env := roster.Env{
		Scores:     scores,
		FamiliesOn: fleet.FamiliesOn(settings, d.lookPath(), extraPrograms),
		Cycle:      cycle,
		OverQuota:  fleet.OverQuotaFunc(settings, state),
		NoPreset:   fleet.NoPresetFunc(settings),
		Author:     author,
	}
	pick := roster.Cast(ag, env)
	if pick.Model == "" {
		for _, r := range pick.Ranked {
			if r.Out == "no preset" {
				m, _ := roster.ModelByID(r.Model)
				_, _, err := fleet.ResolvePreset(settings, r.Model, m.EffortFor(ag))
				return config.AgentPreset{}, nil, "", "", err
			}
		}
		var outs []string
		for _, r := range pick.Ranked {
			if r.Out != "" {
				outs = append(outs, fmt.Sprintf("%s (%s)", r.Model, r.Out))
			}
		}
		return config.AgentPreset{}, nil, "", "", fmt.Errorf("no eligible model for agent %q: %s", ag.Name, strings.Join(outs, ", "))
	}
	m, _ := roster.ModelByID(pick.Model)
	preset, args, err = fleet.ResolvePreset(settings, pick.Model, m.EffortFor(ag))
	if err != nil {
		return config.AgentPreset{}, nil, "", "", err
	}
	reason = pick.Reason
	if ag.OtherFamily && author == "" && reason == "auto" {
		reason = "author-unknown"
	}
	return preset, args, pick.Model, reason, nil
}

// finalizeNamedAgent checks skills in workDir, builds the ordered first prompt,
// and fills m.Cmd, m.Env, m.Driver and m.Lane.
func (d *Daemon) finalizeNamedAgent(pa *preparedAgent, workDir string, m *proto.NewWorkspace) error {
	envVars := slices.Concat(pa.preset.Env, m.Env)
	cat := skills.Discover(d.skillsEnv(workDir, envVars))
	specs := fleet.AgentSkillSpecs(pa.settings, pa.agent)
	checkRes, err := cat.Check(pa.cli, specs)
	if err != nil {
		return fmt.Errorf("agent %q: %w", pa.agent.Name, err)
	}
	for _, w := range checkRes.Warnings {
		log.Printf("fleet: agent %s: %s", pa.agent.Name, w)
	}
	stageLine := stageLastLine
	switch {
	case m.Local && pa.hasNextStage:
		stageLine = "A later stage follows you. " + control.LocalLine
	case m.Local:
		stageLine = control.LocalLine
	case pa.hasNextStage:
		stageLine = stageMiddleLine
	}
	roleBrief := strings.TrimSpace(pa.agent.Brief)
	if roleBrief != "" {
		roleBrief += "\n\n" + stageLine
	} else {
		roleBrief = stageLine
	}
	prompt, err := d.promptWithNotes(workDir, func(notes string) (string, error) {
		return fleet.BuildFirstPrompt(pa.cli, checkRes.Resolved, pa.contract, notes+roleBrief, m.LaneBrief)
	})
	if err != nil {
		return fmt.Errorf("agent %q prompt: %w", pa.agent.Name, err)
	}

	cmd := append([]string{pa.preset.Agent}, pa.args...)
	if prompt != "" {
		if pa.cli == model.ProviderAntigravity && strings.HasPrefix(prompt, "-") {
			cmd = append(cmd, "-i", prompt)
		} else {
			cmd = append(cmd, prompt)
		}
	}
	cmd = store.AgyInteractive(cmd)
	if program := m.LanePrograms[cmd[0]]; program != "" {
		if !filepath.IsAbs(program) {
			return fmt.Errorf("the caller's fleet executable path must be absolute")
		}
		cmd[0] = program
	}

	vars := slices.Clone(pa.preset.Env)
	guarded := m.Guard || pa.preset.Guard || pa.settings.GuardWorkers && (m.ParentPane != "" || m.ParentTab != "")
	if guarded {
		vars = append(vars, guard.Env+"=1")
	}
	if pa.settings.GuardSecrets && (m.ParentPane != "" || m.ParentTab != "") {
		vars = guard.WithSecrets(vars)
	}
	vars = append(vars, m.Env...)

	loaded := make([]string, len(checkRes.Resolved))
	for i, r := range checkRes.Resolved {
		loaded[i] = r.Name
	}
	pa.prompt = prompt
	pa.skills = loaded
	pa.warnings = checkRes.Warnings

	m.Cmd = cmd
	m.Env = vars
	m.Driver = pa.preset.Name
	m.Lane = pa.lane
	return nil
}

type resumeSkillSpec struct {
	paneID   string
	provider model.Provider
	workDir  string
	env      []string
	skills   []string
}

// markResumeSkills remembers that pane p resumed on a CLI that does not retain
// loaded skills across resume (such as Codex), so the skills are pasted once
// with the restart nudge or the next message sent to p. Callers hold d.mu.
func (d *Daemon) markResumeSkills(p model.Pane) {
	if skills.KeepsOnResume(p.Provider) {
		return
	}
	w := d.workspace(p.WorkspaceID)
	if w == nil || len(w.Lane.Skills) == 0 {
		return
	}
	if d.mail.resumeSkills == nil {
		d.mail.resumeSkills = map[string]bool{}
	}
	d.mail.resumeSkills[p.ID] = true
}

// restoreResumeSkillsLocked re-marks pane after a failed send so the next
// retry or message still carries its skills. Callers hold d.mu.
func (d *Daemon) restoreResumeSkillsLocked(pane string) {
	if d.panes[pane] == nil {
		return
	}
	if d.mail.resumeSkills == nil {
		d.mail.resumeSkills = map[string]bool{}
	}
	d.mail.resumeSkills[pane] = true
}

// takeResumeSkillsLocked consumes any pending resume-skill paste for pane and
// returns the snapshot needed to discover and read SKILL.md files outside d.mu.
// Callers hold d.mu.
func (d *Daemon) takeResumeSkillsLocked(pane string) (resumeSkillSpec, bool) {
	if !d.mail.resumeSkills[pane] {
		return resumeSkillSpec{}, false
	}
	delete(d.mail.resumeSkills, pane)
	i := slices.IndexFunc(d.st.Panes, func(p model.Pane) bool { return p.ID == pane })
	if i < 0 {
		return resumeSkillSpec{}, false
	}
	p := d.st.Panes[i]
	if skills.KeepsOnResume(p.Provider) {
		return resumeSkillSpec{}, false
	}
	w := d.workspace(p.WorkspaceID)
	if w == nil || len(w.Lane.Skills) == 0 {
		return resumeSkillSpec{}, false
	}
	return resumeSkillSpec{
		paneID:   p.ID,
		provider: p.Provider,
		workDir:  cmp.Or(w.Path, p.Cwd),
		env:      slices.Clone(p.Env),
		skills:   slices.Clone(w.Lane.Skills),
	}, true
}

// buildResumeSkillsPrompt discovers and pastes the skills in spec.
// Callers must not hold d.mu.
func (d *Daemon) buildResumeSkillsPrompt(spec resumeSkillSpec) string {
	cat := skills.Discover(d.skillsEnv(spec.workDir, spec.env))
	var resolved []skills.Resolved
	for _, name := range spec.skills {
		if r, ok := cat.Resolve(name, spec.provider); ok {
			resolved = append(resolved, r)
		} else {
			log.Printf("pane %s: resume skill %q not found for %s; skipping", spec.paneID, name, skills.CLIName(spec.provider))
		}
	}
	prompt, err := skills.ResumePrompt(spec.provider, resolved)
	if err != nil {
		log.Printf("pane %s: resume skills: %v", spec.paneID, err)
		return ""
	}
	return prompt
}

func prependResumeSkills(skillsPrompt, text string) string {
	if skillsPrompt == "" {
		return text
	}
	if text == "" {
		return skillsPrompt
	}
	return skillsPrompt + "\n\n" + text
}

// castFleetPlan updates or clears this cycle's model cast on owner's fleet plan.
func (d *Daemon) castFleetPlan(owner string, cast map[string]string, clear bool) error {
	d.mu.Lock()
	var repoRoot string
	w := d.workspace(owner)
	_, hasPlan := d.st.Fleet[owner]
	closedOK := slices.ContainsFunc(d.st.Closed, func(c model.ClosedTab) bool {
		if c.Tab.ID == owner && !c.Tab.Monitor {
			repoRoot = cmp.Or(c.Tab.WorktreeRoot, c.Tab.RepoRoot)
			return true
		}
		return false
	})
	if w != nil {
		repoRoot = cmp.Or(w.WorktreeRoot, w.RepoRoot)
	}
	d.mu.Unlock()

	if !hasPlan && w == nil && !closedOK {
		return fmt.Errorf("no tab %s", owner)
	}
	if w != nil && w.Monitor {
		return fmt.Errorf("a Monitor tab cannot own a fleet plan")
	}

	if !clear {
		var settings config.Settings
		if d.o.Fleet != nil {
			settings = d.o.Fleet()
		}
		agents, _ := fleet.LoadRoster(settings, repoRoot)
		for _, agentName := range slices.Sorted(maps.Keys(cast)) {
			modelID := cast[agentName]
			ag, ok := fleet.FindAgent(agents, agentName)
			if !ok {
				return fmt.Errorf("unknown agent %q", agentName)
			}
			m, ok := roster.ModelByID(modelID)
			if !ok {
				return fmt.Errorf("unknown model %q", modelID)
			}
			if !m.Plays(ag) {
				if m.Thinker {
					return fmt.Errorf("model %q is a thinker and cannot be cast for %q", modelID, agentName)
				}
				return fmt.Errorf("model %q is not a thinker and cannot be cast for %q", modelID, agentName)
			}
		}
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	old, exists := d.st.Fleet[owner]
	if clear {
		if !exists || len(old.Cast) == 0 {
			return nil
		}
		p := old.Clone()
		p.Cast = nil
		return d.putFleetPlan(owner, p)
	}
	p := old.Clone()
	if p.Cast == nil {
		p.Cast = make(map[string]string, len(cast))
	}
	for k, v := range cast {
		p.Cast[k] = v
	}
	return d.putFleetPlan(owner, p)
}
