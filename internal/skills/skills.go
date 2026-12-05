// Package skills discovers installed agent skills across coding-agent CLIs,
// resolves role skill names to their SKILL.md files, checks requirements before
// worker start, and builds each CLI's start and resume skill injections.
package skills

import (
	"cmp"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/skillshare"
)

// Source names where a discovered skill lives.
type Source string

const (
	SourceSkillshare Source = "skillshare"
	SourceAgents     Source = "agents"
	SourceClaude     Source = "claude"
	SourceCodex      Source = "codex"
	SourceAgy        Source = "agy"
	SourcePlugin     Source = "plugin"
	SourceProject    Source = "project"
)

// Method is how a CLI loads skills at start.
type Method string

const (
	// MethodSlash prepends one /skill command per skill to the initial prompt.
	MethodSlash Method = "slash"
	// MethodSlashFirst slashes only the first skill and pastes the SKILL.md of the rest.
	MethodSlashFirst Method = "slash-first"
	// MethodPaste pastes each SKILL.md body under a clear heading before the task.
	MethodPaste Method = "paste"
)

// Skill is one installed skill discovered on the machine or in a workspace.
type Skill struct {
	Name        string
	Source      Source
	Description string
	Path        string                    // canonical SKILL.md path
	CLIs        []model.Provider          // CLIs that can see this skill natively
	Paths       map[model.Provider]string // per-CLI SKILL.md path
	roots       map[model.Provider]allowedRoot
}

// VisibleTo reports whether cli can see s natively.
func (s Skill) VisibleTo(cli model.Provider) bool {
	return slices.Contains(s.CLIs, cli)
}

// Catalog holds all skills discovered for one environment.
type Catalog struct {
	Skills []Skill
}

// Resolved is one skill resolved for a specific CLI.
type Resolved struct {
	Name        string         // requested or canonical skill name
	InvokeName  string         // native name used by cli (for example plugin:skill on Claude)
	Source      Source         // where the skill came from
	Description string         // description from SKILL.md frontmatter
	Path        string         // path to SKILL.md for cli
	CLI         model.Provider // target CLI
	root        allowedRoot    // confining root captured during Discover
}

// Spec is one requested skill before launch. Built-in defaults warn and skip
// when missing; user-picked skills block the start.
type Spec struct {
	Name    string
	Default bool
}

// MissingError reports a required user-picked skill missing for a CLI.
type MissingError struct {
	Skill        string
	CLI          model.Provider
	InstalledFor []model.Provider
}

func (e MissingError) Error() string {
	msg := fmt.Sprintf("skill %q is not installed for %s", e.Skill, CLIName(e.CLI))
	if len(e.InstalledFor) > 0 {
		names := make([]string, len(e.InstalledFor))
		for i, p := range e.InstalledFor {
			names[i] = CLIName(p)
		}
		msg += " (installed for " + strings.Join(names, ", ") + ")"
	}
	return msg
}

// CheckResult is the outcome of validating a skill list for a CLI before start.
type CheckResult struct {
	Resolved []Resolved
	Warnings []string
	Missing  []MissingError
}

// CLIName returns the user-facing CLI name for p.
func CLIName(p model.Provider) string {
	switch p {
	case model.ProviderAntigravity:
		return "agy"
	default:
		return string(p)
	}
}

// MethodFor returns how cli loads role skills at start.
// Claude expands only the first leading /skill natively and gets the rest pasted;
// agy expands every leading /skill natively; Codex and other CLIs receive pasted
// SKILL.md sections so loading does not depend on tool calls.
func MethodFor(cli model.Provider) Method {
	switch cli {
	case model.ProviderClaude:
		return MethodSlashFirst
	case model.ProviderAntigravity:
		return MethodSlash
	default:
		return MethodPaste
	}
}

// KeepsOnResume reports whether cli keeps loaded skills across a session resume.
func KeepsOnResume(cli model.Provider) bool {
	switch cli {
	case model.ProviderClaude, model.ProviderAntigravity:
		return true
	default:
		return false
	}
}

// Resolve finds the SKILL.md for name on cli.
//
// Resolution checks an exact name visible to cli first. On Claude, a bare name
// without ":" also resolves to a Claude plugin skill ("name:name", or a single
// unambiguous "<plugin>:name"). On other CLIs, a "plugin:skill" request falls
// back to a visible bare "skill" if present.
func (c Catalog) Resolve(name string, cli model.Provider) (Resolved, bool) {
	name = strings.TrimPrefix(strings.TrimSpace(name), "/")
	if name == "" {
		return Resolved{}, false
	}
	if s, ok := c.findExact(name, cli); ok {
		return toResolved(name, s, cli), true
	}
	if cli == model.ProviderClaude && !strings.Contains(name, ":") {
		if s, ok := c.findClaudePlugin(name); ok {
			return toResolved(name, s, cli), true
		}
	}
	if cli != model.ProviderClaude {
		if _, bare, ok := strings.Cut(name, ":"); ok && bare != "" {
			if s, ok := c.findExact(bare, cli); ok {
				return toResolved(name, s, cli), true
			}
		}
	}
	return Resolved{}, false
}

func (c Catalog) findExact(name string, cli model.Provider) (Skill, bool) {
	for _, s := range c.Skills {
		if s.Name == name && s.Paths[cli] != "" {
			return s, true
		}
	}
	return Skill{}, false
}

func (c Catalog) findClaudePlugin(bare string) (Skill, bool) {
	same := bare + ":" + bare
	var matches []Skill
	for _, s := range c.Skills {
		if s.Paths[model.ProviderClaude] == "" {
			continue
		}
		if s.Name == same {
			return s, true
		}
		if _, suffix, ok := strings.Cut(s.Name, ":"); ok && suffix == bare {
			matches = append(matches, s)
		}
	}
	if len(matches) == 1 {
		return matches[0], true
	}
	return Skill{}, false
}

func toResolved(req string, s Skill, cli model.Provider) Resolved {
	return Resolved{
		Name:        req,
		InvokeName:  s.Name,
		Source:      s.Source,
		Description: s.Description,
		Path:        s.Paths[cli],
		CLI:         cli,
		root:        s.roots[cli],
	}
}

// installedFor lists CLIs that can see name (using the same fallback matching).
func (c Catalog) installedFor(name string) []model.Provider {
	seen := map[model.Provider]bool{}
	for _, s := range c.Skills {
		matched := s.Name == name
		if !matched && !strings.Contains(name, ":") {
			if _, suffix, ok := strings.Cut(s.Name, ":"); ok && suffix == name {
				matched = true
			}
		}
		if !matched {
			if _, bare, ok := strings.Cut(name, ":"); ok && s.Name == bare {
				matched = true
			}
		}
		if matched {
			for _, cli := range s.CLIs {
				seen[cli] = true
			}
		}
	}
	out := make([]model.Provider, 0, len(seen))
	for cli := range seen {
		out = append(out, cli)
	}
	sortProviders(out)
	return out
}

// Check validates specs for cli before launch. Duplicate names keep their first
// position; if any occurrence is user-picked (Default == false), the skill is
// required and blocks start when missing.
func (c Catalog) Check(cli model.Provider, specs []Spec) (CheckResult, error) {
	dedup := make([]Spec, 0, len(specs))
	idxByName := map[string]int{}
	for _, sp := range specs {
		name := strings.TrimPrefix(strings.TrimSpace(sp.Name), "/")
		if name == "" {
			continue
		}
		if idx, ok := idxByName[name]; ok {
			if !sp.Default {
				dedup[idx].Default = false
			}
			continue
		}
		idxByName[name] = len(dedup)
		dedup = append(dedup, Spec{Name: name, Default: sp.Default})
	}

	var res CheckResult
	var errs []error
	for _, sp := range dedup {
		if r, ok := c.Resolve(sp.Name, cli); ok {
			res.Resolved = append(res.Resolved, r)
			continue
		}
		if sp.Default {
			res.Warnings = append(res.Warnings, fmt.Sprintf("built-in skill %q is not installed for %s; skipping", sp.Name, CLIName(cli)))
			continue
		}
		me := MissingError{
			Skill:        sp.Name,
			CLI:          cli,
			InstalledFor: c.installedFor(sp.Name),
		}
		res.Missing = append(res.Missing, me)
		errs = append(errs, me)
	}
	if len(errs) > 0 {
		return res, errors.Join(errs...)
	}
	return res, nil
}

// StartPrompt builds the initial prompt for cli with resolved skills injected
// in front of task:
//   - Claude: slash the first skill and paste the SKILL.md of the rest.
//   - agy: slash every skill at the start so agy expands them natively.
//   - Codex and other CLIs: paste every SKILL.md.
func StartPrompt(cli model.Provider, resolved []Resolved, task string) (string, error) {
	if len(resolved) == 0 {
		return task, nil
	}
	switch MethodFor(cli) {
	case MethodSlashFirst:
		first := "/" + cmp.Or(resolved[0].InvokeName, resolved[0].Name)
		if len(resolved) == 1 {
			if task == "" {
				return first, nil
			}
			return first + " " + task, nil
		}
		pasted, err := Paste(resolved[1:])
		if err != nil {
			return "", err
		}
		if task == "" {
			return first + " " + pasted, nil
		}
		return first + " " + pasted + "\n\n---\n\n" + task, nil
	case MethodSlash:
		cmds := make([]string, len(resolved))
		for i, r := range resolved {
			cmds[i] = "/" + cmp.Or(r.InvokeName, r.Name)
		}
		prefix := strings.Join(cmds, " ")
		if task == "" {
			return prefix, nil
		}
		return prefix + " " + task, nil
	default:
		pasted, err := Paste(resolved)
		if err != nil {
			return "", err
		}
		if task == "" {
			return pasted, nil
		}
		return pasted + "\n\n---\n\n" + task, nil
	}
}

// ResumePrompt builds the text to paste back after a session resume for CLIs
// that do not retain loaded skills across resume. It returns "" for CLIs that
// keep skills or when resolved is empty.
func ResumePrompt(cli model.Provider, resolved []Resolved) (string, error) {
	if len(resolved) == 0 || KeepsOnResume(cli) {
		return "", nil
	}
	pasted, err := Paste(resolved)
	if err != nil {
		return "", err
	}
	return "Resumed session. Continue following these skills:\n\n" + pasted, nil
}

// Paste reads each resolved SKILL.md and formats its body under a clear heading.
func Paste(resolved []Resolved) (string, error) {
	if len(resolved) == 0 {
		return "", nil
	}
	sections := make([]string, 0, len(resolved))
	for _, r := range resolved {
		raw, err := readAllowedSkillFile(r)
		if err != nil {
			return "", fmt.Errorf("read skill %q (%s): %w", r.Name, r.Path, err)
		}
		_, body := skillshare.SplitFrontmatter(string(raw))
		body = strings.TrimSpace(body)
		if body == "" {
			body = strings.TrimSpace(string(raw))
		}
		var b strings.Builder
		b.WriteString("## Skill: ")
		b.WriteString(cmp.Or(r.Name, r.InvokeName))
		if dir := filepath.Dir(r.Path); dir != "" && dir != "." {
			b.WriteString("\nBase directory: ")
			b.WriteString(dir)
		}
		if body != "" {
			b.WriteString("\n\n")
			b.WriteString(body)
		}
		sections = append(sections, b.String())
	}
	return strings.Join(sections, "\n\n"), nil
}

var providerOrder = []model.Provider{
	model.ProviderClaude,
	model.ProviderCodex,
	model.ProviderAntigravity,
	model.ProviderGemini,
	model.ProviderPi,
	model.ProviderOpenCode,
	model.ProviderCursor,
}

func sortProviders(ps []model.Provider) {
	slices.SortFunc(ps, func(a, b model.Provider) int {
		ia, ib := slices.Index(providerOrder, a), slices.Index(providerOrder, b)
		if ia < 0 {
			ia = len(providerOrder)
		}
		if ib < 0 {
			ib = len(providerOrder)
		}
		if ia != ib {
			return cmp.Compare(ia, ib)
		}
		return cmp.Compare(a, b)
	})
}
