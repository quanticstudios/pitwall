package daemon

import (
	"context"
	"fmt"
	"path/filepath"
	"regexp"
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
)

type fleetRouting struct {
	limits    []flow.Limit
	cooldowns map[string]map[model.Provider]time.Time
	agy       flow.AntigravityLimits
}

// fleetLimitsLoop reads limits off the launch path. Limit.Seen is the time
// the agent reported its usage, so rereading an old report does not refresh it.
func (d *Daemon) fleetLimitsLoop(ctx context.Context) {
	if d.o.Limits == nil || d.o.Fleet == nil {
		return
	}
	t := time.NewTicker(15 * time.Second)
	defer t.Stop()
	for {
		if s, on := d.fleetOn(); on && s.Fleet.Routing == config.RoutingAuto {
			d.refreshFleetLimits(ctx, s)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (d *Daemon) refreshFleetLimits(ctx context.Context, s config.Settings) {
	limits := d.o.Limits()
	if slices.ContainsFunc(s.Presets, func(p config.AgentPreset) bool {
		return agent.Identify("", p.Agent) == model.ProviderAntigravity
	}) {
		limits = slices.Concat(limits, d.routing.agy.Read(ctx, false))
	}
	d.mu.Lock()
	d.routing.limits = limits
	d.mu.Unlock()
}

// workspaceBrief reads the contract, and the notes of the repository at
// root, outside the daemon lock. An empty result means that the client
// supplied a command or requested a shell.
func (d *Daemon) workspaceBrief(s config.Settings, m proto.NewWorkspace, root string) (string, error) {
	if m.LaneBrief == "" && m.DriverOverride == "" && m.DriverReason == "" && m.Routing == "" && !m.Guard {
		return "", nil
	}
	_, valid := s.Fleet.Lane(m.Lane)
	// Remote static workers can bring a preset from the source machine.
	if m.Driver != "" && len(m.Cmd) > 0 && m.DriverOverride == "" && m.DriverReason == "" && m.Routing == "" &&
		(!s.Fleet.On || !valid || s.Fleet.Routing != config.RoutingAuto) {
		return "", nil
	}
	if !valid || strings.TrimSpace(m.LaneBrief) == "" {
		return "", fmt.Errorf("fleet routing needs an enabled lane and a brief")
	}
	if m.LaneContract != "" {
		if !filepath.IsAbs(m.LaneContract) {
			return "", fmt.Errorf("the caller's fleet contract path must be absolute")
		}
		s.Fleet.Contract = m.LaneContract
	}
	brief := control.LocalBrief(m.LaneBrief, m.Local)
	if fleet.HasNotes(brief) {
		return s.Fleet.Brief(brief)
	}
	return d.promptWithNotes(root, func(notes string) (string, error) {
		text, err := fleet.WithNotes(s.Fleet, notes, brief)
		if err != nil {
			return "", err
		}
		return s.Fleet.Brief(text)
	})
}

// routeWorkspace selects and builds the command immediately before launch.
// Callers hold d.mu, so concurrent starts see panes already started.
func (d *Daemon) routeWorkspace(s config.Settings, m *proto.NewWorkspace, brief string, now time.Time) (string, *model.FleetRoute, error) {
	if brief == "" {
		return "", nil, nil
	}
	lane, _ := s.Fleet.Lane(m.Lane)
	state := fleet.RouteState{Now: now, Limits: d.routing.limits, ProfileCooldowns: d.routing.cooldowns, Env: m.Env}
	if m.Driver != "" && len(m.Cmd) > 0 {
		state.Env = nil // the source command's preset can belong to another provider
	}
	if m.DriverOverride != "" || m.DriverReason != "" {
		if strings.TrimSpace(m.DriverOverride) == "" || strings.TrimSpace(m.DriverReason) == "" {
			return "", nil, fmt.Errorf("a driver override needs a preset and reason")
		}
		state.Override = &fleet.Override{Preset: m.DriverOverride, Reason: logs.Redact(m.DriverReason)}
	} else if s.Fleet.Routing == config.RoutingAuto {
		state.Running = d.runningFleetWorkers()
	}
	decision, err := fleet.Select(s, lane, state)
	if err != nil {
		return "", nil, err
	}
	if len(decision.Rejected) == 1+len(lane.Fallbacks) {
		var reasons []string
		for _, r := range decision.Rejected {
			reasons = append(reasons, r.Reason)
		}
		if !decision.NextReset.IsZero() {
			reasons = append(reasons, "usage resets at "+decision.NextReset.UTC().Format(time.RFC3339))
		}
		return "", nil, fmt.Errorf("no eligible preset on the %s lane: %s", m.Lane, strings.Join(reasons, "; "))
	}
	guarded := m.Guard || s.GuardWorkers && (m.ParentPane != "" || m.ParentTab != "")
	cmd, vars, err := control.Launch(s, decision.Preset.Name, guarded, []string{brief})
	if err != nil {
		return "", nil, err
	}
	// why: m.Env has it when another machine's CLI asked, whatever this one's config says.
	if s.GuardSecrets && (m.ParentPane != "" || m.ParentTab != "") || slices.ContainsFunc(m.Env, guard.SecretsOn) {
		vars = guard.WithSecrets(vars)
	}
	if program := m.LanePrograms[cmd[0]]; program != "" {
		if !filepath.IsAbs(program) {
			return "", nil, fmt.Errorf("the caller's fleet executable path must be absolute")
		}
		cmd[0] = program
	}
	m.Cmd, m.Env, m.Driver = cmd, slices.Concat(vars, state.Env), decision.Preset.Name
	route := &model.FleetRoute{UsageUnknown: decision.UsageUnknown}
	for _, r := range decision.Rejected {
		route.Rejected = append(route.Rejected, model.FleetRejection{Preset: r.Preset, Reason: r.Reason, UsageUnknown: r.UsageUnknown})
	}
	return decision.Reason, route, nil
}

func (d *Daemon) runningFleetWorkers() map[model.Provider]int {
	workers := make(map[string]bool)
	for _, w := range d.st.Workspaces {
		if w.Lane.Name != "" || w.Lane.Agent != "" {
			workers[w.ID] = true
		}
	}
	running := make(map[model.Provider]int)
	for _, p := range d.st.Panes {
		if p.Exited || d.panes[p.ID] == nil || !workers[p.WorkspaceID] {
			continue
		}
		provider := p.Provider
		if provider == "" && len(p.Cmd) > 0 {
			provider = agent.Identify("", p.Cmd[0])
		}
		if provider != "" {
			running[provider]++
			delete(workers, p.WorkspaceID)
		}
	}
	return running
}

// fleetCooldown records a freshly reported limit. Callers hold d.mu.
func (d *Daemon) fleetCooldown(p model.Pane, provider model.Provider, now, reset time.Time) {
	w := d.workspace(p.WorkspaceID)
	if provider == "" || w == nil || w.Lane.Name == "" && w.Lane.Agent == "" {
		return
	}
	profile := w.Profile
	if value, ok := config.EnvProfile(p.Env); ok {
		profile = value
	}
	if reset.IsZero() {
		reset = now.Add(15 * time.Minute)
	}
	if reset.After(d.routing.cooldowns[profile][provider]) && reset.After(now) {
		if d.routing.cooldowns == nil {
			d.routing.cooldowns = make(map[string]map[model.Provider]time.Time)
		}
		if d.routing.cooldowns[profile] == nil {
			d.routing.cooldowns[profile] = make(map[model.Provider]time.Time)
		}
		d.routing.cooldowns[profile][provider] = reset
	}
}

var fleetLimitError = regexp.MustCompile(`(?i)^(?:api error:\s*(?:429|rate limit)|rate_limit_error|resource_exhausted)\b`)

// fleetLimit also accepts rate-limit errors reported by an agent hook or
// shown on an API error line.
func fleetLimit(text string, now time.Time) (string, time.Time, bool) {
	if msg, reset, ok := agent.UsageLimit(text, now); ok {
		return msg, reset, true
	}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimLeft(line, " \t⎿⏺●■│")
		if fleetLimitError.MatchString(line) {
			return line, time.Time{}, true
		}
	}
	return "", time.Time{}, false
}
