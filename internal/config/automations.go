package config

import (
	"cmp"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/guard"
)

type AutomationConfig struct {
	Name          string `toml:"name" doc:"Unique name for manual runs and logs."`
	Enabled       *bool  `toml:"enabled" doc:"Allow this automation to run. Defaults to true."`
	Repo          string `toml:"repo" doc:"Absolute path to the repository."`
	Dir           string `toml:"dir" doc:"Alias for repo. Set only one."`
	Cron          string `toml:"cron" doc:"Five-field schedule in local time."`
	Webhook       string `toml:"webhook" doc:"Name after /api/hooks/ for POST requests."`
	SecretEnv     string `toml:"secret_env" doc:"Environment variable that holds the webhook bearer token."`
	Event         string `toml:"event" doc:"Repository event that starts the worker." enum:"pr_failed,tab_done"`
	Agent         string `toml:"agent" doc:"Agent command to run instead of a preset."`
	Preset        string `toml:"preset" doc:"Agent preset to use instead of an agent command."`
	Role          string `toml:"role" doc:"Instructions to prepend to the prompt."`
	Prompt        string `toml:"prompt" doc:"Worker prompt with optional {{repo}}, {{event}}, {{branch}} and {{payload}} substitutions, and {{check}} with check set."`
	Check         string `toml:"check" doc:"Shell command run in repo first. The worker starts only when it exits 0 with output."`
	CheckTimeout  string `toml:"check_timeout" doc:"Longest time check may run, up to 5m. Defaults to 30s."`
	BranchPrefix  string `toml:"branch_prefix" doc:"Prefix for worktree branches. Defaults to the automation name."`
	Guarded       *bool  `toml:"guarded" doc:"Require guard hooks for workers. Defaults to true."`
	Cooldown      string `toml:"cooldown" doc:"Minimum time between starts, such as 10m."`
	MaxConcurrent *int   `toml:"max_concurrent" doc:"Maximum number of simultaneous workers. Defaults to 1." min:"1"`
}

type Automation struct {
	AutomationConfig
	Enabled, Guarded bool
	Cooldown         time.Duration
	CheckTimeout     time.Duration // 0 without Check
	MaxConcurrent    int
	schedule         [5]uint64
}

// MaxCheckTimeout is the longest check_timeout: a manual trigger waits for
// the check.
const MaxCheckTimeout = 5 * time.Minute

var automationName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]*$`)
var secretName = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

func resolveAutomations(rows []AutomationConfig, s Settings) ([]Automation, []issue) {
	var out []Automation
	var issues []issue
	names, hooks := map[string]bool{}, map[string]bool{}
	for _, r := range rows {
		a := Automation{AutomationConfig: r, Enabled: r.Enabled == nil || *r.Enabled, Guarded: r.Guarded == nil || *r.Guarded, MaxConcurrent: 1}
		if r.MaxConcurrent != nil {
			a.MaxConcurrent = *r.MaxConcurrent
		}
		var err error
		if r.Cooldown != "" {
			a.Cooldown, err = time.ParseDuration(r.Cooldown)
		}
		var checkErr error
		if r.Check != "" {
			a.CheckTimeout, checkErr = time.ParseDuration(cmp.Or(r.CheckTimeout, "30s"))
		}
		a.Repo = cmp.Or(r.Repo, r.Dir)
		a.BranchPrefix = cmp.Or(r.BranchPrefix, r.Name)
		_, preset := s.FindPreset(r.Preset)
		msg := ""
		switch {
		case !automationName.MatchString(r.Name) || names[r.Name]:
			msg = "use a unique name with letters, digits, underscores or hyphens"
		case !filepath.IsAbs(a.Repo) || r.Dir != "" && r.Repo != "":
			msg = "set one absolute repo or dir"
		case !automationName.MatchString(a.BranchPrefix):
			msg = "invalid branch_prefix"
		case strings.TrimSpace(r.Prompt) == "":
			msg = "set a prompt"
		case (r.Agent == "") == (r.Preset == "") || r.Preset != "" && !preset || r.Agent != "" && !automationName.MatchString(r.Agent):
			msg = "set one agent or known preset"
		case err != nil || a.Cooldown < 0 || a.MaxConcurrent < 1:
			msg = "use a nonnegative cooldown and positive max_concurrent"
		case r.Check == "" && r.CheckTimeout != "":
			msg = "check_timeout requires check"
		case r.Check != "" && (strings.TrimSpace(r.Check) == "" || checkErr != nil || a.CheckTimeout <= 0 || a.CheckTimeout > MaxCheckTimeout):
			msg = "use a check command and a check_timeout above 0s and up to 5m"
		case r.Cron != "" && (r.Event != "" || r.Webhook != "") || r.Event != "" && r.Webhook != "":
			msg = "set only one trigger"
		case r.Webhook == "" && r.SecretEnv != "":
			msg = "secret_env requires webhook"
		case strings.EqualFold(r.SecretEnv, guard.Env), strings.EqualFold(r.SecretEnv, guard.SecretsEnv):
			msg = "secret_env cannot override the worker guard"
		case r.Webhook != "":
			if !automationName.MatchString(r.Webhook) || hooks[r.Webhook] || !secretName.MatchString(r.SecretEnv) {
				msg = "use a unique webhook name and a secret_env variable name"
			}
		case r.Cron != "":
			if !a.parseCron() {
				msg = "invalid five-field cron expression"
			}
		case r.Event != "pr_failed" && r.Event != "tab_done":
			msg = "set cron, webhook or event (pr_failed or tab_done)"
		}
		names[r.Name], hooks[r.Webhook] = true, true
		if msg != "" {
			issues = append(issues, issue{"automations", fmt.Sprintf("%q: %s", r.Name, msg)})
			continue
		}
		a.Repo = filepath.Clean(a.Repo)
		if real, err := filepath.EvalSymlinks(a.Repo); err == nil {
			a.Repo = real // git roots, which events match, resolve symlinks
		}
		out = append(out, a)
	}
	return out, issues
}

func (a *Automation) parseCron() bool {
	fields := strings.Fields(a.Cron)
	if len(fields) != 5 {
		return false
	}
	for i, field := range fields {
		minVal, maxVal := []int{0, 0, 1, 1, 0}[i], []int{59, 23, 31, 12, 7}[i]
		for part := range strings.SplitSeq(field, ",") {
			span, str, stepped := strings.Cut(part, "/")
			step := 1
			if stepped {
				n, e := strconv.ParseUint(str, 10, 16)
				if e != nil || n == 0 {
					return false
				}
				step = int(n)
			}
			lo, hi := minVal, maxVal
			if span != "*" {
				l, h, ranged := strings.Cut(span, "-")
				n, e := strconv.ParseUint(l, 10, 8)
				if e != nil {
					return false
				}
				lo = int(n)
				if ranged {
					n, e = strconv.ParseUint(h, 10, 8)
					if e != nil {
						return false
					}
					hi = int(n)
				} else if !stepped {
					hi = lo
				}
			}
			if lo < minVal || hi > maxVal || lo > hi {
				return false
			}
			for n := lo; n <= hi; n += step {
				a.schedule[i] |= 1 << n
			}
		}
	}
	return true
}

// Matches uses local wall time. Restricted day fields match either day.
func (a Automation) Matches(t time.Time) bool {
	f := a.schedule
	day := f[2]&(1<<t.Day()) != 0
	week := f[4]&(1<<t.Weekday()) != 0 || t.Weekday() == 0 && f[4]&128 != 0
	fields := strings.Fields(a.Cron)
	if len(fields) != 5 {
		return false
	}
	date := day || week
	if strings.HasPrefix(fields[2], "*") || strings.HasPrefix(fields[4], "*") {
		date = day && week
	}
	return date && f[0]&(1<<t.Minute()) != 0 && f[1]&(1<<t.Hour()) != 0 && f[3]&(1<<t.Month()) != 0
}
