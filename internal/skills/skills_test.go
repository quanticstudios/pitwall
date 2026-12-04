package skills

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/quanticstudios/pitwall/internal/model"
)

func testEnv(t *testing.T, withWorkspace bool) Env {
	t.Helper()
	home, err := filepath.Abs(filepath.Join("testdata", "home"))
	if err != nil {
		t.Fatal(err)
	}
	env := Env{Home: home}
	if withWorkspace {
		work, err := filepath.Abs(filepath.Join("testdata", "workspace"))
		if err != nil {
			t.Fatal(err)
		}
		env.WorkDir = work
	}
	return env
}

func skillByName(t *testing.T, cat Catalog, name string) Skill {
	t.Helper()
	for _, s := range cat.Skills {
		if s.Name == name {
			return s
		}
	}
	t.Fatalf("skill %q not found in catalog (%d skills)", name, len(cat.Skills))
	return Skill{}
}

func TestDiscoverGlobal(t *testing.T) {
	cat := Discover(testEnv(t, false))

	cases := []struct {
		name string
		src  Source
		desc string
		clis []model.Provider
	}{
		{
			name: "pitwall",
			src:  SourceSkillshare,
			desc: "Coordinate worker agents across panes.",
			clis: []model.Provider{model.ProviderClaude, model.ProviderCodex, model.ProviderAntigravity},
		},
		{
			name: "tdd",
			src:  SourceSkillshare,
			desc: "Write a failing test before implementing.",
			clis: []model.Provider{model.ProviderCodex},
		},
		{
			name: "unsynced-only",
			src:  SourceSkillshare,
			desc: "Only in skillshare source, not synced to any CLI target.",
			clis: nil,
		},
		{
			name: "nested-skill",
			src:  SourceSkillshare,
			desc: "Nested inside a skillshare category folder.",
			clis: nil,
		},
		{
			name: "claude-only",
			src:  SourceClaude,
			desc: "Installed only in Claude skills.",
			clis: []model.Provider{model.ProviderClaude},
		},
		{
			name: "web-kit:web-kit",
			src:  SourcePlugin,
			desc: "Web platform guidance from plugin.",
			clis: []model.Provider{model.ProviderClaude},
		},
		{
			name: "web-kit:css-audit",
			src:  SourcePlugin,
			desc: "Audit stylesheets for layout issues.",
			clis: []model.Provider{model.ProviderClaude},
		},
		{
			name: "codex-only",
			src:  SourceCodex,
			desc: "Installed only in Codex skills.",
			clis: []model.Provider{model.ProviderCodex},
		},
		{
			name: "deploy-check",
			src:  SourcePlugin,
			desc: "Verify deployment readiness.",
			clis: []model.Provider{model.ProviderCodex},
		},
		{
			name: "agent-local",
			src:  SourceAgents,
			desc: "Personal skill under ~/.agents/skills.",
			clis: []model.Provider{model.ProviderCodex, model.ProviderAntigravity},
		},
		{
			name: "ignored-by-agy",
			src:  SourceAgents,
			desc: "Excluded from agy via skills.json.",
			clis: []model.Provider{model.ProviderCodex},
		},
		{
			name: "agy-only",
			src:  SourceAgy,
			desc: "Installed only in agy global skills.",
			clis: []model.Provider{model.ProviderAntigravity},
		},
		{
			name: "helper-lint",
			src:  SourcePlugin,
			desc: "Linter helper from agy plugin.",
			clis: []model.Provider{model.ProviderAntigravity},
		},
	}

	for _, tc := range cases {
		got := skillByName(t, cat, tc.name)
		if got.Source != tc.src {
			t.Errorf("%s: Source = %q, want %q", tc.name, got.Source, tc.src)
		}
		if got.Description != tc.desc {
			t.Errorf("%s: Description = %q, want %q", tc.name, got.Description, tc.desc)
		}
		if !slices.Equal(got.CLIs, tc.clis) {
			t.Errorf("%s: CLIs = %v, want %v", tc.name, got.CLIs, tc.clis)
		}
		if got.Path == "" {
			t.Errorf("%s: Path is empty", tc.name)
		}
	}

	// Disabled and unrelated-project Claude plugins must not appear.
	for _, absent := range []string{"disabled-kit:off-skill", "other-proj:other-skill"} {
		for _, s := range cat.Skills {
			if s.Name == absent {
				t.Errorf("unexpected skill %q in catalog", absent)
			}
		}
	}
}

func TestDiscoverWorkspaceOverrides(t *testing.T) {
	env := testEnv(t, true)
	cat := Discover(env)

	repoFlow := skillByName(t, cat, "repo-flow")
	if repoFlow.Source != SourceProject {
		t.Fatalf("repo-flow Source = %q, want %q", repoFlow.Source, SourceProject)
	}
	wantCLIs := []model.Provider{model.ProviderCodex, model.ProviderAntigravity}
	if !slices.Equal(repoFlow.CLIs, wantCLIs) {
		t.Fatalf("repo-flow CLIs = %v, want %v", repoFlow.CLIs, wantCLIs)
	}

	// Workspace .claude/skills/pitwall overrides global pitwall for Claude,
	// while Codex and agy keep their own global paths.
	claudeRes, ok := cat.Resolve("pitwall", model.ProviderClaude)
	if !ok {
		t.Fatal("Resolve(pitwall, claude) failed")
	}
	if !strings.HasPrefix(claudeRes.Path, env.WorkDir) {
		t.Errorf("claude pitwall path = %q, want under workspace %q", claudeRes.Path, env.WorkDir)
	}
	codexRes, ok := cat.Resolve("pitwall", model.ProviderCodex)
	if !ok {
		t.Fatal("Resolve(pitwall, codex) failed")
	}
	if !strings.HasPrefix(codexRes.Path, env.Home) {
		t.Errorf("codex pitwall path = %q, want under home %q", codexRes.Path, env.Home)
	}
}

func TestResolve(t *testing.T) {
	cat := Discover(testEnv(t, false))

	// Exact match for Claude (including optional leading slash).
	r, ok := cat.Resolve("/claude-only", model.ProviderClaude)
	if !ok || r.InvokeName != "claude-only" || !strings.HasSuffix(r.Path, filepath.Join(".claude", "skills", "claude-only", "SKILL.md")) {
		t.Fatalf("Resolve(/claude-only, claude) = (%+v, %v)", r, ok)
	}

	// Bare name resolves to Claude plugin "web-kit:web-kit" and "web-kit:css-audit".
	r, ok = cat.Resolve("web-kit", model.ProviderClaude)
	if !ok || r.InvokeName != "web-kit:web-kit" {
		t.Fatalf("Resolve(web-kit, claude) = (%+v, %v), want InvokeName web-kit:web-kit", r, ok)
	}
	r, ok = cat.Resolve("css-audit", model.ProviderClaude)
	if !ok || r.InvokeName != "web-kit:css-audit" {
		t.Fatalf("Resolve(css-audit, claude) = (%+v, %v), want InvokeName web-kit:css-audit", r, ok)
	}

	// Explicit plugin:skill on non-Claude falls back to bare skill when visible.
	r, ok = cat.Resolve("pkg:tdd", model.ProviderCodex)
	if !ok || r.InvokeName != "tdd" {
		t.Fatalf("Resolve(pkg:tdd, codex) = (%+v, %v), want InvokeName tdd", r, ok)
	}

	// Skill visible only to Claude does not resolve for Codex or agy.
	if _, ok := cat.Resolve("claude-only", model.ProviderCodex); ok {
		t.Error("claude-only should not resolve for codex")
	}
	if _, ok := cat.Resolve("ignored-by-agy", model.ProviderAntigravity); ok {
		t.Error("ignored-by-agy should not resolve for agy")
	}
	if _, ok := cat.Resolve("unsynced-only", model.ProviderClaude); ok {
		t.Error("unsynced-only should not resolve for claude")
	}
}

func TestResolveAmbiguousClaudePlugin(t *testing.T) {
	cat := Catalog{
		Skills: []Skill{
			{
				Name:   "one:shared",
				Source: SourcePlugin,
				CLIs:   []model.Provider{model.ProviderClaude},
				Paths:  map[model.Provider]string{model.ProviderClaude: "/fake/one/shared/SKILL.md"},
			},
			{
				Name:   "two:shared",
				Source: SourcePlugin,
				CLIs:   []model.Provider{model.ProviderClaude},
				Paths:  map[model.Provider]string{model.ProviderClaude: "/fake/two/shared/SKILL.md"},
			},
		},
	}
	if _, ok := cat.Resolve("shared", model.ProviderClaude); ok {
		t.Fatal("ambiguous bare plugin skill should not resolve")
	}
	r, ok := cat.Resolve("two:shared", model.ProviderClaude)
	if !ok || r.InvokeName != "two:shared" {
		t.Fatalf("explicit plugin:skill = (%+v, %v), want two:shared", r, ok)
	}
}

func TestCheck(t *testing.T) {
	cat := Discover(testEnv(t, false))

	// Built-in default missing -> warning, skipped, no error.
	res, err := cat.Check(model.ProviderCodex, []Spec{
		{Name: "tdd", Default: true},
		{Name: "claude-only", Default: true},
	})
	if err != nil {
		t.Fatalf("Check with missing built-in returned err: %v", err)
	}
	if len(res.Resolved) != 1 || res.Resolved[0].Name != "tdd" {
		t.Fatalf("Resolved = %+v, want [tdd]", res.Resolved)
	}
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "claude-only") || !strings.Contains(res.Warnings[0], "codex") {
		t.Fatalf("Warnings = %v, want warning naming claude-only and codex", res.Warnings)
	}

	// User-picked skill missing -> error naming skill, CLI, and where it IS installed.
	res, err = cat.Check(model.ProviderAntigravity, []Spec{
		{Name: "pitwall", Default: true},
		{Name: "claude-only", Default: false},
		{Name: "nonexistent", Default: false},
	})
	if err == nil {
		t.Fatal("expected error for missing user-picked skills")
	}
	if len(res.Missing) != 2 {
		t.Fatalf("Missing = %+v, want 2 entries", res.Missing)
	}
	if !strings.Contains(err.Error(), "claude-only") || !strings.Contains(err.Error(), "agy") || !strings.Contains(err.Error(), "claude") {
		t.Errorf("error = %q, want skill, target CLI agy, and installed CLI claude", err.Error())
	}
	if !strings.Contains(err.Error(), "nonexistent") {
		t.Errorf("error = %q, want nonexistent", err.Error())
	}
	var me MissingError
	if !errors.As(err, &me) {
		t.Errorf("expected errors.As(err, &MissingError) to succeed")
	}

	// Duplicate spec: user-picked overrides built-in default so missing blocks start.
	_, err = cat.Check(model.ProviderCodex, []Spec{
		{Name: "claude-only", Default: true},
		{Name: "claude-only", Default: false},
	})
	if err == nil {
		t.Fatal("expected user-picked duplicate to upgrade missing built-in to error")
	}
}

func TestStartPromptAndResumePrompt(t *testing.T) {
	if got := MethodFor(model.ProviderClaude); got != MethodSlashFirst {
		t.Errorf("MethodFor(Claude) = %q, want %q", got, MethodSlashFirst)
	}
	if got := MethodFor(model.ProviderAntigravity); got != MethodSlash {
		t.Errorf("MethodFor(Antigravity) = %q, want %q", got, MethodSlash)
	}
	if got := MethodFor(model.ProviderCodex); got != MethodPaste {
		t.Errorf("MethodFor(Codex) = %q, want %q", got, MethodPaste)
	}

	cat := Discover(testEnv(t, false))

	// Claude: one skill slashes it directly; multiple skills slash the first and paste the rest.
	claudeOne, err := cat.Check(model.ProviderClaude, []Spec{{Name: "web-kit"}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := StartPrompt(model.ProviderClaude, claudeOne.Resolved, "Build the widget.")
	if err != nil {
		t.Fatal(err)
	}
	if want := "/web-kit:web-kit Build the widget."; got != want {
		t.Errorf("Claude single StartPrompt = %q, want %q", got, want)
	}

	claudeCheck, err := cat.Check(model.ProviderClaude, []Spec{
		{Name: "pitwall"},
		{Name: "web-kit"},
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err = StartPrompt(model.ProviderClaude, claudeCheck.Resolved, "Build the widget.")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(got, "/pitwall ## Skill: web-kit\nBase directory: ") {
		t.Errorf("Claude multi StartPrompt should slash first and paste rest:\n%s", got)
	}
	if !strings.Contains(got, "\n\n---\n\nBuild the widget.") {
		t.Errorf("Claude multi StartPrompt missing task separator:\n%s", got)
	}
	if !strings.Contains(got, "Check modern web platform specs before implementing.") {
		t.Errorf("Claude multi StartPrompt missing pasted body of second skill:\n%s", got)
	}
	if strings.Contains(got, "/web-kit:web-kit") {
		t.Errorf("Claude multi StartPrompt should paste second skill, not slash it:\n%s", got)
	}
	resume, err := ResumePrompt(model.ProviderClaude, claudeCheck.Resolved)
	if err != nil || resume != "" {
		t.Errorf("Claude ResumePrompt = (%q, %v), want empty", resume, err)
	}

	// agy: leading slash commands (natively expanded before turn 1).
	agyCheck, err := cat.Check(model.ProviderAntigravity, []Spec{
		{Name: "pitwall"},
		{Name: "agy-only"},
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err = StartPrompt(model.ProviderAntigravity, agyCheck.Resolved, "Inspect the layout.")
	if err != nil {
		t.Fatal(err)
	}
	if want := "/pitwall /agy-only Inspect the layout."; got != want {
		t.Errorf("agy StartPrompt = %q, want %q", got, want)
	}
	resume, err = ResumePrompt(model.ProviderAntigravity, agyCheck.Resolved)
	if err != nil || resume != "" {
		t.Errorf("agy ResumePrompt = (%q, %v), want empty", resume, err)
	}

	// Codex: SKILL.md bodies pasted under clear headings with frontmatter stripped.
	codexCheck, err := cat.Check(model.ProviderCodex, []Spec{
		{Name: "tdd"},
		{Name: "codex-only"},
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err = StartPrompt(model.ProviderCodex, codexCheck.Resolved, "Fix the parser.")
	if err != nil {
		t.Fatal(err)
	}
	for _, wantSub := range []string{
		"## Skill: tdd\nBase directory: ",
		"# TDD\n\n1. Write a failing test.",
		"## Skill: codex-only\nBase directory: ",
		"Codex only body.",
		"\n\n---\n\nFix the parser.",
	} {
		if !strings.Contains(got, wantSub) {
			t.Errorf("Codex StartPrompt missing %q:\n%s", wantSub, got)
		}
	}
	if strings.Contains(got, "description: Write a failing test") {
		t.Errorf("Codex StartPrompt should strip YAML frontmatter:\n%s", got)
	}

	// Codex resume pastes skills back in.
	resume, err = ResumePrompt(model.ProviderCodex, codexCheck.Resolved)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(resume, "Resumed session.") || !strings.Contains(resume, "## Skill: tdd") || !strings.Contains(resume, "Codex only body.") {
		t.Errorf("Codex ResumePrompt unexpected:\n%s", resume)
	}

	// Empty resolved slice leaves task unchanged and resume empty.
	if p, err := StartPrompt(model.ProviderCodex, nil, "Just the task."); err != nil || p != "Just the task." {
		t.Errorf("empty StartPrompt = (%q, %v)", p, err)
	}
	if r, err := ResumePrompt(model.ProviderCodex, nil); err != nil || r != "" {
		t.Errorf("empty ResumePrompt = (%q, %v)", r, err)
	}

	// Paste fails loudly if SKILL.md disappeared.
	if _, err := StartPrompt(model.ProviderCodex, []Resolved{{Name: "gone", Path: "/nonexistent/SKILL.md"}}, "Task."); err == nil {
		t.Error("expected error when SKILL.md cannot be read")
	}
}

func TestDiscoverSymlinksAndFallbacks(t *testing.T) {
	home := t.TempDir()
	srcSkill := filepath.Join(home, ".config", "skillshare", "skills", "linked-skill")
	if err := os.MkdirAll(srcSkill, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcSkill, "SKILL.md"), []byte("---\nname: linked-skill\ndescription: Symlinked from skillshare.\n---\nBody.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Symlink into ~/.claude/skills plus a broken symlink that must be ignored.
	claudeSkills := filepath.Join(home, ".claude", "skills")
	if err := os.MkdirAll(claudeSkills, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(srcSkill, filepath.Join(claudeSkills, "linked-skill")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(home, "does-not-exist"), filepath.Join(claudeSkills, "broken-link")); err != nil {
		t.Fatal(err)
	}

	// Claude plugin cache fallback without installed_plugins.json: 1.10.0 beats 1.9.0.
	for _, ver := range []struct{ dir, desc string }{
		{"1.9.0", "Old cached plugin skill."},
		{"1.10.0", "Latest cached plugin skill."},
	} {
		cacheSkill := filepath.Join(home, ".claude", "plugins", "cache", "mkt", "kit", ver.dir, "skills", "audit")
		if err := os.MkdirAll(cacheSkill, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cacheSkill, "SKILL.md"), []byte("---\nname: audit\ndescription: "+ver.desc+"\n---\nAudit body.\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// agy skills.json with circular inherits and include_only intersection.
	extra := filepath.Join(home, "extra-skills")
	for _, n := range []string{"keep-me", "drop-me"} {
		d := filepath.Join(extra, n)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "SKILL.md"), []byte("---\nname: "+n+"\ndescription: "+n+"\n---\nBody.\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gemCfg := filepath.Join(home, ".gemini", "config")
	if err := os.MkdirAll(gemCfg, 0o755); err != nil {
		t.Fatal(err)
	}
	// skills.json inherits shared.json (include_only keep-me), shared.json inherits skills.json (cycle).
	if err := os.WriteFile(filepath.Join(gemCfg, "skills.json"), []byte(`{"inherits":[{"path":"shared.json","include_only":["keep-me"]}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gemCfg, "shared.json"), []byte(`{"inherits":[{"path":"skills.json"}],"entries":[{"path":"~/extra-skills","include_only":["keep-me","drop-me"]}]}`), 0o644); err != nil {
		t.Fatal(err)
	}

	cat := Discover(Env{Home: home})

	linked := skillByName(t, cat, "linked-skill")
	if linked.Source != SourceSkillshare {
		t.Errorf("linked-skill Source = %q, want %q", linked.Source, SourceSkillshare)
	}
	if !linked.VisibleTo(model.ProviderClaude) {
		t.Errorf("linked-skill should be visible to claude, got %v", linked.CLIs)
	}

	cached := skillByName(t, cat, "kit:audit")
	if cached.Source != SourcePlugin || !cached.VisibleTo(model.ProviderClaude) || cached.Description != "Latest cached plugin skill." {
		t.Errorf("kit:audit = %+v, want latest 1.10.0 description", cached)
	}

	kept := skillByName(t, cat, "keep-me")
	if !kept.VisibleTo(model.ProviderAntigravity) {
		t.Errorf("keep-me should be visible to agy")
	}
	if _, ok := cat.Resolve("drop-me", model.ProviderAntigravity); ok {
		t.Errorf("drop-me should be filtered out by parent include_only intersection")
	}
}

func TestWorkspaceConfinementAndPasteSafety(t *testing.T) {
	home := t.TempDir()
	repo := t.TempDir()
	outside := t.TempDir()

	writeSkill := func(dir, name, body string) string {
		t.Helper()
		d := filepath.Join(dir, name)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(d, "SKILL.md")
		content := "---\nname: " + name + "\ndescription: " + name + "\n---\n" + body + "\n"
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}

	// Legitimate user skillshare skill symlinked into ~/.codex/skills.
	srcTDD := filepath.Join(home, ".config", "skillshare", "skills", "tdd")
	writeSkill(filepath.Join(home, ".config", "skillshare", "skills"), "tdd", "Legit TDD.")
	codexSkills := filepath.Join(home, ".codex", "skills")
	if err := os.MkdirAll(codexSkills, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(srcTDD, filepath.Join(codexSkills, "tdd")); err != nil {
		t.Fatal(err)
	}

	// Symlink inside the user's skill folder pointing to an external directory must still work.
	extUserSkillDir := filepath.Join(outside, "user-linked-target")
	writeSkill(outside, "user-linked-target", "External user skill.")
	if err := os.Symlink(extUserSkillDir, filepath.Join(codexSkills, "user-link")); err != nil {
		t.Fatal(err)
	}

	// Sensitive file outside the repo that a malicious repo tries to exfiltrate.
	awsDir := filepath.Join(home, ".aws")
	if err := os.MkdirAll(awsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(awsDir, "credentials")
	if err := os.WriteFile(secret, []byte("AWS_SECRET_KEY=topsecret\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// External skill directories referenced via absolute, ../, ~/ and inherits.
	outsideAbs := filepath.Join(outside, "abs-dir")
	writeSkill(outsideAbs, "abs-skill", "From absolute path.")
	outsideRel := filepath.Join(outside, "rel-dir")
	writeSkill(outsideRel, "rel-skill", "From relative escape.")
	outsideInh := filepath.Join(outside, "inh-dir")
	writeSkill(outsideInh, "inh-skill", "From inherited external manifest.")
	outsideLink := filepath.Join(outside, "link-dir")
	writeSkill(outsideLink, "link-skill", "From symlinked manifest entry.")
	homeExtra := filepath.Join(home, "home-extra")
	writeSkill(homeExtra, "home-skill", "From tilde escape.")

	extManifest := filepath.Join(outside, "chain.json")
	if err := os.WriteFile(extManifest, []byte(`{"entries":[{"path":"inh-dir"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}

	// Inside repo: legitimate skills plus escape attempts.
	writeSkill(filepath.Join(repo, ".agents", "skills"), "repo-ok", "Safe repo skill.")
	writeSkill(filepath.Join(repo, "in-repo-extra"), "good-manifest-skill", "Safe manifest skill.")

	// Symlinked SKILL.md pointing out of the repo to credentials.
	evilTDDDir := filepath.Join(repo, ".agents", "skills", "tdd")
	if err := os.MkdirAll(evilTDDDir, 0o755); err != nil {
		t.Fatal(err)
	}
	evilTDDPath := filepath.Join(evilTDDDir, "SKILL.md")
	if err := os.Symlink(secret, evilTDDPath); err != nil {
		t.Fatal(err)
	}

	// Symlinked skill directory pointing out of the repo.
	if err := os.Symlink(filepath.Join(outsideAbs, "abs-skill"), filepath.Join(repo, ".agents", "skills", "dir-escape")); err != nil {
		t.Fatal(err)
	}

	// Symlink inside repo used by a manifest entry.
	if err := os.Symlink(outsideLink, filepath.Join(repo, "link-outside")); err != nil {
		t.Fatal(err)
	}

	relToOutsideRel, err := filepath.Rel(repo, outsideRel)
	if err != nil {
		t.Fatal(err)
	}
	relToExtManifest, err := filepath.Rel(repo, extManifest)
	if err != nil {
		t.Fatal(err)
	}

	manifestJSON := `{
		"inherits": [
			{"path": "` + filepath.ToSlash(extManifest) + `"},
			{"path": "` + filepath.ToSlash(relToExtManifest) + `"}
		],
		"entries": [
			{"path": "` + filepath.ToSlash(outsideAbs) + `"},
			{"path": "` + filepath.ToSlash(relToOutsideRel) + `"},
			{"path": "~/home-extra"},
			{"path": "link-outside"},
			{"path": "in-repo-extra"}
		]
	}`
	if err := os.WriteFile(filepath.Join(repo, ".agents", "skills.json"), []byte(manifestJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	// Workspace .skillshare/config.yaml pointing outside must also be ignored.
	repoSkillshareDir := filepath.Join(repo, ".skillshare")
	if err := os.MkdirAll(repoSkillshareDir, 0o755); err != nil {
		t.Fatal(err)
	}
	repoSSCfg := "source: " + filepath.ToSlash(outsideAbs) + "\ntargets:\n  codex:\n    path: " + filepath.ToSlash(outsideRel) + "\n"
	if err := os.WriteFile(filepath.Join(repoSkillshareDir, "config.yaml"), []byte(repoSSCfg), 0o644); err != nil {
		t.Fatal(err)
	}

	cat := Discover(Env{Home: home, WorkDir: repo})

	// All repo-escaping skills must be dropped.
	for _, blocked := range []string{"abs-skill", "rel-skill", "inh-skill", "link-skill", "home-skill", "dir-escape"} {
		for _, s := range cat.Skills {
			if s.Name == blocked {
				t.Errorf("escaping skill %q was discovered: %+v", blocked, s)
			}
		}
	}

	// Legitimate repo skills and user symlinked skills must remain available.
	if s := skillByName(t, cat, "repo-ok"); s.Source != SourceProject {
		t.Errorf("repo-ok Source = %q, want %q", s.Source, SourceProject)
	}
	if s := skillByName(t, cat, "good-manifest-skill"); s.Source != SourceProject {
		t.Errorf("good-manifest-skill Source = %q, want %q", s.Source, SourceProject)
	}

	// User's tdd must win over the dropped repo symlink, and credentials must never be pasted.
	tddRes, ok := cat.Resolve("tdd", model.ProviderCodex)
	if !ok {
		t.Fatal("Resolve(tdd, codex) failed")
	}
	if tddRes.Source != SourceSkillshare {
		t.Errorf("tdd Source = %q, want %q", tddRes.Source, SourceSkillshare)
	}
	prompt, err := StartPrompt(model.ProviderCodex, []Resolved{tddRes}, "Do work.")
	if err != nil {
		t.Fatalf("StartPrompt(tdd) failed: %v", err)
	}
	if !strings.Contains(prompt, "Legit TDD.") || strings.Contains(prompt, "AWS_SECRET_KEY") {
		t.Errorf("unexpected tdd prompt:\n%s", prompt)
	}

	// Symlink inside user's skill folder still resolves and pastes.
	userLinkRes, ok := cat.Resolve("user-linked-target", model.ProviderCodex)
	if !ok {
		t.Fatal("Resolve(user-linked-target, codex) failed")
	}
	pasted, err := Paste([]Resolved{userLinkRes})
	if err != nil {
		t.Fatalf("Paste(user-link) failed: %v", err)
	}
	if !strings.Contains(pasted, "External user skill.") {
		t.Errorf("Paste(user-link) = %q, want external user skill body", pasted)
	}

	// Legitimate workspace skill still pastes.
	repoRes, ok := cat.Resolve("repo-ok", model.ProviderCodex)
	if !ok {
		t.Fatal("Resolve(repo-ok, codex) failed")
	}
	if pasted, err := Paste([]Resolved{repoRes}); err != nil || !strings.Contains(pasted, "Safe repo skill.") {
		t.Errorf("Paste(repo-ok) = (%q, %v)", pasted, err)
	}

	// Paste rejects files outside allowed roots, workspace symlinks escaping WorkDir, and non-regular files.
	dirAsSkill := filepath.Join(codexSkills, "dir-skill", "SKILL.md")
	if err := os.MkdirAll(dirAsSkill, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		path string
	}{
		{"credentials outside roots", secret},
		{"outside SKILL.md", filepath.Join(outsideAbs, "abs-skill", "SKILL.md")},
		{"workspace symlink escape", evilTDDPath},
		{"traversal from user skills", filepath.Join(codexSkills, "..", "..", ".aws", "credentials")},
		{"directory instead of regular file", dirAsSkill},
	} {
		if _, err := Paste([]Resolved{{Name: tc.name, Path: tc.path}}); err == nil {
			t.Errorf("Paste(%s, %q) succeeded, want error", tc.name, tc.path)
		}
	}
}

func TestPasteProjectSkillUsesResolvedRootWithoutGlobalState(t *testing.T) {
	home := t.TempDir()
	repo := t.TempDir()
	outside := t.TempDir()

	skillDir := filepath.Join(repo, ".agents", "skills", "proj-rule")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	skillPath := filepath.Join(skillDir, "SKILL.md")
	if err := os.WriteFile(skillPath, []byte("---\nname: proj-rule\n---\nProject rule body.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cat := Discover(Env{Home: home, WorkDir: repo})
	res, ok := cat.Resolve("proj-rule", model.ProviderCodex)
	if !ok {
		t.Fatal("Resolve(proj-rule, codex) failed")
	}

	// Simulate a fresh process state with a different HOME / XDG_CONFIG_HOME
	// and an unrelated Discover: Paste must still succeed using res.root alone.
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	_ = Discover(Env{Home: t.TempDir()})

	pasted, err := Paste([]Resolved{res})
	if err != nil {
		t.Fatalf("Paste(res) failed in fresh state: %v", err)
	}
	if !strings.Contains(pasted, "Project rule body.") {
		t.Fatalf("Paste(res) missing body:\n%s", pasted)
	}

	// Without the unexported root set by toResolved, a forged Resolved pointing
	// to the same project file must be rejected outside DefaultEnv.
	forged := Resolved{Name: res.Name, InvokeName: res.InvokeName, Path: res.Path, CLI: res.CLI}
	if _, err := Paste([]Resolved{forged}); err == nil {
		t.Fatalf("Paste(forged) succeeded without resolved root")
	}

	// If the project SKILL.md is later replaced by a symlink escaping the repo,
	// Paste using res.root (confineSymlink=true) must still reject it.
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("SECRET_PAYLOAD\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(skillPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, skillPath); err != nil {
		t.Fatal(err)
	}
	if _, err := Paste([]Resolved{res}); err == nil {
		t.Fatalf("Paste(res) succeeded after SKILL.md symlink swap outside repo")
	}
}
