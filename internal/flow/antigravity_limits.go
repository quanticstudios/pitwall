package flow

import (
	"cmp"
	"context"
	"encoding/json"
	"math"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
)

const (
	// agyLimitsEvery is the minimum interval between background agy usage calls.
	agyLimitsEvery = 5 * time.Minute
	// agyLimitsTimeout bounds one `agy usage --json` subprocess call.
	agyLimitsTimeout = 10 * time.Second
)

// AntigravityUsage parses the JSON output of `agy usage --json`, seen at now,
// returning one Limit per quota group. A bucket reset_time at or before the
// Unix epoch (such as 1970-01-01T00:00:00Z for an unstarted window) leaves
// Window.Resets zero.
func AntigravityUsage(data []byte, now time.Time) ([]Limit, bool) {
	var in struct {
		Status  string `json:"status"`
		Command struct {
			Name string `json:"name"`
			Data struct {
				Groups []struct {
					Name        string `json:"name"`
					Description string `json:"description"`
					Buckets     []struct {
						ID                string   `json:"id"`
						Window            string   `json:"window"`
						RemainingFraction *float64 `json:"remaining_fraction"`
						ResetTime         string   `json:"reset_time"`
					} `json:"buckets"`
				} `json:"groups"`
			} `json:"data"`
		} `json:"command"`
	}
	if json.Unmarshal(data, &in) != nil {
		return nil, false
	}
	if in.Status != "" && in.Status != "SUCCESS" {
		return nil, false
	}
	var out []Limit
	for _, g := range in.Command.Data.Groups {
		l := Limit{
			Provider:    model.ProviderAntigravity,
			Name:        strings.TrimSpace(g.Name),
			Description: strings.TrimSpace(g.Description),
			Seen:        now,
		}
		for _, b := range g.Buckets {
			mins := agyWindowMinutes(b.Window)
			if mins <= 0 || b.RemainingFraction == nil {
				continue
			}
			rem := max(0.0, min(1.0, *b.RemainingFraction))
			w := Window{Minutes: mins, Used: math.Round((1-rem)*1e4) / 100}
			if b.ResetTime != "" {
				if ts, err := time.Parse(time.RFC3339Nano, b.ResetTime); err == nil && ts.Unix() > 0 {
					w.Resets = ts
				}
			}
			l.Windows = append(l.Windows, w)
		}
		if len(l.Windows) == 0 {
			continue
		}
		slices.SortFunc(l.Windows, func(a, b Window) int {
			return cmp.Compare(a.Minutes, b.Minutes)
		})
		out = append(out, l)
	}
	return out, len(out) > 0
}

func agyWindowMinutes(w string) int64 {
	s := strings.ToLower(strings.TrimSpace(w))
	switch s {
	case "weekly":
		return 7 * 24 * 60
	case "daily":
		return 24 * 60
	}
	if len(s) < 2 {
		return 0
	}
	n, err := strconv.ParseInt(s[:len(s)-1], 10, 64)
	if err != nil || n <= 0 {
		return 0
	}
	switch s[len(s)-1] {
	case 'm':
		return n
	case 'h':
		return n * 60
	case 'd':
		return n * 24 * 60
	}
	return 0
}

// AntigravityLimits runs `agy usage --json` when agy is on PATH, at most once
// per agyLimitsEvery unless force is true, with a timeout and never under a
// lock. A failed or timed-out call keeps the last good result.
type AntigravityLimits struct {
	// Test seams; zero values use exec.LookPath, `agy usage --json`, time.Now,
	// agyLimitsEvery, and agyLimitsTimeout.
	lookPath func(string) (string, error)
	run      func(ctx context.Context, bin string) ([]byte, error)
	now      func() time.Time
	every    time.Duration
	timeout  time.Duration

	mu       sync.Mutex
	inFlight bool
	lastTry  time.Time
	limits   []Limit
}

// Cached returns a copy of the last good limits without running agy.
func (a *AntigravityLimits) Cached() []Limit {
	a.mu.Lock()
	defer a.mu.Unlock()
	return cloneLimits(a.limits)
}

// Due reports whether Read(ctx, force) at now would invoke agy.
func (a *AntigravityLimits) Due(now time.Time, force bool) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.inFlight {
		return false
	}
	return force || a.lastTry.IsZero() || now.Sub(a.lastTry) >= a.interval()
}

// Read returns Antigravity's plan limits, running `agy usage --json` outside
// any lock when agy is on PATH and either force is true or agyLimitsEvery has
// elapsed since the last attempt. On failure it keeps the last good result.
func (a *AntigravityLimits) Read(ctx context.Context, force bool) []Limit {
	a.mu.Lock()
	now := a.clock()
	if a.inFlight || (!force && !a.lastTry.IsZero() && now.Sub(a.lastTry) < a.interval()) {
		out := cloneLimits(a.limits)
		a.mu.Unlock()
		return out
	}
	a.inFlight = true
	a.lastTry = now
	a.mu.Unlock()

	var parsed []Limit
	var ok bool
	defer func() {
		a.mu.Lock()
		a.inFlight = false
		a.lastTry = a.clock()
		if ok {
			a.limits = parsed
		}
		a.mu.Unlock()
	}()

	bin, err := a.lookup("agy")
	if err != nil {
		return a.Cached()
	}
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, cancel := context.WithTimeout(ctx, a.runTimeout())
	defer cancel()
	data, err := a.exec(runCtx, bin)
	if err == nil {
		parsed, ok = AntigravityUsage(data, a.clock())
	}
	if ok {
		return cloneLimits(parsed)
	}
	return a.Cached()
}

func (a *AntigravityLimits) clock() time.Time {
	if a.now != nil {
		return a.now()
	}
	return time.Now()
}

func (a *AntigravityLimits) interval() time.Duration {
	if a.every > 0 {
		return a.every
	}
	return agyLimitsEvery
}

func (a *AntigravityLimits) runTimeout() time.Duration {
	if a.timeout > 0 {
		return a.timeout
	}
	return agyLimitsTimeout
}

func (a *AntigravityLimits) lookup(file string) (string, error) {
	if a.lookPath != nil {
		return a.lookPath(file)
	}
	return exec.LookPath(file)
}

func (a *AntigravityLimits) exec(ctx context.Context, bin string) ([]byte, error) {
	if a.run != nil {
		return a.run(ctx, bin)
	}
	return exec.CommandContext(ctx, bin, "usage", "--json").Output()
}

func cloneLimits(in []Limit) []Limit {
	if len(in) == 0 {
		return nil
	}
	out := make([]Limit, len(in))
	for i, l := range in {
		l.Windows = slices.Clone(l.Windows)
		out[i] = l
	}
	return out
}
