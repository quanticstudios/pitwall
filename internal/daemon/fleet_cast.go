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
	"github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/guard"
	"github.com/quanticstudios/pitwall/internal/logs"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/roster"
	"github.com/quanticstudios/pitwall/internal/skills"
	"github.com/quanticstudios/pitwall/internal/store"
)

type preparedAgent struct {
	agent    roster.Agent
	settings config.Settings
	preset   config.AgentPreset
	args     []string
	cli      model.Provider
	lane     string
	contract string
	reason   string
	skills   []string
	warnings []string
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
func (d *Daemon) prepareNamedAgent(settings config.Settings, repoRoot string, m proto.NewWorkspace) (*preparedAgent, error) {
	if m.Lane != "" && !slices.Contains(config.LaneNames, m.Lane) {
		return nil, fmt.Errorf("unknown lane %q: use small, normal or big", m.Lane)
	}
	agents, loadErrs := fleet.LoadRoster(settings, repoRoot)
	for _, err := range loadErrs {
		log.Printf("fleet: roster load: %v", err)
	}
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
	cycle := maps.Clone(d.st.Fleet[owner].Cast)
	limits := slices.Clone(d.routing.limits)
	cooldowns := cloneCooldowns(d.routing.cooldowns)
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
	var reason string

	if m.DriverOverride != "" || m.DriverReason != "" {
		if strings.TrimSpace(m.DriverOverride) == "" || strings.TrimSpace(m.DriverReason) == "" {
			return nil, fmt.Errorf("a driver override needs a preset and reason")
		}
		p, ok := settings.FindPreset(m.DriverOverride)
		if !ok {
			return nil, fmt.Errorf("no [[agents.preset]] named %q", m.DriverOverride)
		}
		preset, args = p, slices.Clone(p.Args)
		reason = preset.Name + ": " + logs.Redact(strings.TrimSpace(m.DriverReason))
	} else {
		scores := roster.ComputeScores(roster.Boards(), nil, settings.Models.Overrides)
		state := fleet.RouteState{
			Now:              time.Now(),
			Limits:           limits,
			ProfileCooldowns: cooldowns,
			Env:              m.Env,
		}
		env := roster.Env{
			Scores:     scores,
			FamiliesOn: fleet.FamiliesOn(settings, d.lookPath(), m.LanePrograms),
			Cycle:      cycle,
			OverQuota:  fleet.OverQuotaFunc(settings, state),
			Author:     author,
		}
		pick := roster.Cast(ag, env)
		if pick.Model == "" {
			var outs []string
			for _, r := range pick.Ranked {
				if r.Out != "" {
					outs = append(outs, fmt.Sprintf("%s (%s)", r.Model, r.Out))
				}
			}
			return nil, fmt.Errorf("no eligible model for agent %q: %s", ag.Name, strings.Join(outs, ", "))
		}
		var err error
		preset, args, err = fleet.ResolvePreset(settings, pick.Model, ag.Effort)
		if err != nil {
			return nil, err
		}
		reason = pick.Reason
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

	return &preparedAgent{
		agent:    ag,
		settings: settings,
		preset:   preset,
		args:     args,
		cli:      agent.Identify("", preset.Agent),
		lane:     lane,
		contract: contract,
		reason:   reason,
	}, nil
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
	prompt, err := fleet.BuildFirstPrompt(pa.cli, checkRes.Resolved, pa.contract, pa.agent.Brief, m.LaneBrief)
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
	vars = append(vars, m.Env...)

	loaded := make([]string, len(checkRes.Resolved))
	for i, r := range checkRes.Resolved {
		loaded[i] = r.Name
	}
	pa.skills = loaded
	pa.warnings = checkRes.Warnings

	m.Cmd = cmd
	m.Env = vars
	m.Driver = pa.preset.Name
	m.Lane = pa.lane
	return nil
}

// queueResumeSkills pastes loaded skills back after a session resume for CLIs
// that do not retain them across resume (such as Codex). Callers hold d.mu.
func (d *Daemon) queueResumeSkills(p model.Pane) {
	if skills.KeepsOnResume(p.Provider) {
		return
	}
	w := d.workspace(p.WorkspaceID)
	if w == nil || len(w.Lane.Skills) == 0 {
		return
	}
	cat := skills.Discover(d.skillsEnv(cmp.Or(w.Path, p.Cwd), p.Env))
	var resolved []skills.Resolved
	for _, name := range w.Lane.Skills {
		if r, ok := cat.Resolve(name, p.Provider); ok {
			resolved = append(resolved, r)
		} else {
			log.Printf("pane %s: resume skill %q not found for %s; skipping", p.ID, name, skills.CLIName(p.Provider))
		}
	}
	prompt, err := skills.ResumePrompt(p.Provider, resolved)
	if err != nil {
		log.Printf("pane %s: resume skills: %v", p.ID, err)
		return
	}
	if prompt == "" {
		return
	}
	q := d.mail.queue[p.ID]
	if len(q) > 0 && q[0].plain && q[0].text == restartLine {
		q[0].text = prompt + "\n\n" + restartLine
		d.mail.queue[p.ID] = q
		return
	}
	d.mail.queue[p.ID] = slices.Insert(q, 0, letter{text: prompt, plain: true})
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
			if m.Thinker != ag.Thinks {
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
