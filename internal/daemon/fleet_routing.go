package daemon

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/control"
	"github.com/quanticstudios/pitwall/internal/fleet"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/logs"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
)

type fleetRouting struct {
	limits    []flow.Limit
	cooldowns map[model.Provider]time.Time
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
			d.refreshFleetLimits()
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (d *Daemon) refreshFleetLimits() {
	limits := d.o.Limits()
	d.mu.Lock()
	d.routing.limits = limits
	d.mu.Unlock()
}

// routeWorkspace selects and builds the command immediately before launch.
// Callers hold d.mu, so concurrent starts see panes already started.
func (d *Daemon) routeWorkspace(s config.Settings, m *proto.NewWorkspace, now time.Time) (string, *model.FleetRoute, error) {
	if m.LaneBrief == "" && m.DriverOverride == "" && m.DriverReason == "" && !m.Guard {
		return "", nil, nil // a client already provided the command
	}
	brief := strings.TrimSpace(m.LaneBrief)
	lane, valid := s.Fleet.Lane(m.Lane)
	// Remote static workers can bring a preset from the source machine.
	if m.Driver != "" && len(m.Cmd) > 0 && m.DriverOverride == "" && m.DriverReason == "" &&
		(!s.Fleet.On || !valid || s.Fleet.Routing != config.RoutingAuto) {
		return "", nil, nil
	}
	if !s.Fleet.On || !valid || brief == "" {
		return "", nil, fmt.Errorf("fleet routing needs an enabled lane and a brief")
	}
	state := fleet.RouteState{Now: now, Limits: d.routing.limits, Cooldowns: d.routing.cooldowns}
	for _, entry := range m.Env {
		if value, ok := strings.CutPrefix(entry, "PITWALL_PROFILE="); ok {
			state.Profile = value
		}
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
		return "", nil, fmt.Errorf("no eligible preset on the %s lane: %s", m.Lane, strings.Join(reasons, "; "))
	}
	brief, err = s.Fleet.Brief(m.LaneBrief)
	if err != nil {
		return "", nil, err
	}
	guarded := m.Guard || s.GuardWorkers && (m.ParentPane != "" || m.ParentTab != "")
	cmd, vars, err := control.Launch(s, decision.Preset.Name, guarded, []string{brief})
	if err != nil {
		return "", nil, err
	}
	if m.Driver != "" && len(m.Cmd) > 0 {
		m.Env = nil // the source command's preset can belong to another provider
	}
	m.Cmd, m.Env, m.Driver = cmd, slices.Concat(vars, m.Env), decision.Preset.Name
	route := &model.FleetRoute{UsageUnknown: decision.UsageUnknown}
	for _, r := range decision.Rejected {
		route.Rejected = append(route.Rejected, model.FleetRejection{Preset: r.Preset, Reason: r.Reason, UsageUnknown: r.UsageUnknown})
	}
	return decision.Reason, route, nil
}

func (d *Daemon) runningFleetWorkers() map[model.Provider]int {
	workers := make(map[string]bool)
	for _, w := range d.st.Workspaces {
		if w.Lane.Name != "" {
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
func (d *Daemon) fleetCooldown(provider model.Provider, now, reset time.Time) {
	if provider == "" {
		return
	}
	if reset.IsZero() {
		reset = now.Add(15 * time.Minute)
	}
	if reset.After(d.routing.cooldowns[provider]) && reset.After(now) {
		if d.routing.cooldowns == nil {
			d.routing.cooldowns = make(map[model.Provider]time.Time)
		}
		d.routing.cooldowns[provider] = reset
	}
}

// fleetLimit also accepts rate-limit errors reported by an agent hook or
// shown on an API error line.
func fleetLimit(text string, now time.Time) (string, time.Time, bool) {
	if msg, reset, ok := agent.UsageLimit(text, now); ok {
		return msg, reset, true
	}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimLeft(line, " \t⎿⏺●■│")
		lower := strings.ToLower(line)
		for _, prefix := range []string{"rate limit", "429 ", "api error: rate limit", "api error: 429", "resource_exhausted"} {
			if strings.HasPrefix(lower, prefix) {
				return line, time.Time{}, true
			}
		}
	}
	return "", time.Time{}, false
}
