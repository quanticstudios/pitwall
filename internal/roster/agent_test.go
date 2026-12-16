package roster

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestBuiltinAgents(t *testing.T) {
	agents := Builtin()
	wantOrder := []string{"orchestrator", "designer", "frontend", "engineer", "mechanic", "reviewer", "qa", "docs", "investigator"}
	if len(agents) != len(wantOrder) {
		t.Fatalf("len(Builtin()) = %d, want %d", len(agents), len(wantOrder))
	}
	byName := make(map[string]Agent, len(agents))
	for i, a := range agents {
		if a.Name != wantOrder[i] {
			t.Errorf("Builtin()[%d].Name = %q, want %q", i, a.Name, wantOrder[i])
		}
		if a.Source != "builtin" {
			t.Errorf("%s: Source = %q, want builtin", a.Name, a.Source)
		}
		if a.Brief == "" {
			t.Errorf("%s: empty Brief", a.Name)
		}
		if strings.Contains(a.Brief, "\u2014") {
			t.Errorf("%s: Brief contains em dash", a.Name)
		}
		if a.Glyph == "" || a.Color == "" || a.Title == "" || a.Effort == "" || a.CastFor == "" {
			t.Errorf("%s: missing required metadata: %+v", a.Name, a)
		}
		byName[a.Name] = a
	}

	// Verify key role metadata and plan.md shipped skills.
	wantSkills := map[string][]string{
		"orchestrator": {"fleet"},
		"designer":     {"ux-ui", "agent-desktop"},
		"frontend":     {"modern-web-guidance", "agent-desktop"},
		"engineer":     {"tdd"},
		"mechanic":     {"surgical-patch"},
		"reviewer":     {"code-review"},
		"qa":           {"agent-desktop", "verify-and-stop"},
		"docs":         {"unslop"},
		"investigator": {"investigate-first", "diagnosing-bugs"},
	}
	for name, sk := range wantSkills {
		if !reflect.DeepEqual(byName[name].Skills, sk) {
			t.Errorf("%s.Skills = %v, want %v", name, byName[name].Skills, sk)
		}
	}

	if orch := byName["orchestrator"]; orch.Model != "fable" || !orch.Thinks || orch.OtherFamily {
		t.Errorf("orchestrator = %+v; want model=fable, thinks=true, other_family=false", orch)
	}
	if rev := byName["reviewer"]; !rev.OtherFamily || rev.Thinks || rev.Model != "" {
		t.Errorf("reviewer = %+v; want other_family=true, thinks=false, no pin", rev)
	}
	if eng := byName["engineer"]; eng.Title != "Engineer" || eng.Lane != "by size" || eng.RanksBy[AxisIntel] != 2 || eng.RanksBy[AxisCost] != 3 {
		t.Errorf("engineer = %+v", eng)
	}

	// Mutating the returned slice must not affect subsequent Builtin() calls.
	agents[0].Skills[0] = "mutated"
	agents[0].RanksBy[AxisIntel] = 99
	fresh := Builtin()
	if fresh[0].Skills[0] != "fleet" || fresh[0].RanksBy[AxisIntel] != 3 {
		t.Fatalf("Builtin() returned aliased data: %+v", fresh[0])
	}
}

func writeFile(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestLoadOverrideOrder verifies that Load reads built-ins, then each directory
// in order, with a later folder overriding an earlier one by name and adding
// new agents while ignoring missing folders.
func TestLoadOverrideOrder(t *testing.T) {
	dir1 := t.TempDir()
	dir2 := t.TempDir()
	missing := filepath.Join(t.TempDir(), "does-not-exist")

	writeFile(t, dir1, "designer.md", `---
name: designer
title: User Designer
color: "#112233"
glyph: pen
ranks_by:
  intel: 2
  ui_taste: 3
  writing: 1
  cost: 0
effort: xhigh
skills:
  - ux-ui
  - custom-one # inline comment
---
User designer brief.
`)
	writeFile(t, dir1, "security.md", `---
name: security
title: Security auditor
color: #445566 # unquoted color with comment
prefer: [opus, neon]
effort: high
skills: [audit]
---
Check trust boundaries.
`)
	p2 := writeFile(t, dir2, "designer.md", `---
name: designer
title: Repo Designer
color: "#aabbcc"
ranks_by: {intel: 1, ui_taste: 3, writing: 0, cost: 2}
effort: medium
skills: [repo-design]
---
Repo designer brief.
`)

	agents, errs := Load(missing, dir1, dir2)
	if len(errs) > 0 {
		t.Fatalf("unexpected errors: %v", errs)
	}
	if len(agents) != 10 {
		t.Fatalf("len(agents) = %d, want 10 (9 builtins + security)", len(agents))
	}

	byName := make(map[string]Agent, len(agents))
	for _, a := range agents {
		byName[a.Name] = a
	}

	// designer should come from dir2, replacing dir1 and builtin in place (index 1).
	if agents[1].Name != "designer" {
		t.Fatalf("agents[1].Name = %q, want designer in original slot", agents[1].Name)
	}
	d := byName["designer"]
	if d.Title != "Repo Designer" || d.Source != p2 || d.Effort != "medium" || d.RanksBy[AxisCost] != 2 || !reflect.DeepEqual(d.Skills, []string{"repo-design"}) || d.Brief != "Repo designer brief." {
		t.Errorf("designer = %+v", d)
	}

	// security should be added from dir1.
	s := byName["security"]
	if s.Title != "Security auditor" || s.Color != "#445566" || !reflect.DeepEqual(s.Prefer, []string{"opus", "neon"}) || s.Brief != "Check trust boundaries." {
		t.Errorf("security = %+v", s)
	}

	// Unoverridden built-ins stay intact.
	if byName["engineer"].Source != "builtin" {
		t.Errorf("engineer.Source = %q, want builtin", byName["engineer"].Source)
	}
}

// TestLoadAvatarResolution checks automatic <name>.(png|jpg|svg) resolution
// next to the agent file and explicit avatar paths.
func TestLoadAvatarResolution(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "designer.md", "---\nname: designer\ntitle: Designer\n---\nDesign.\n")
	pngPath := writeFile(t, dir, "designer.png", "fake png")
	writeFile(t, dir, "designer.jpg", "fake jpg")

	writeFile(t, dir, "qa.md", "---\nname: qa\ntitle: QA\n---\nTest.\n")
	svgPath := writeFile(t, dir, "qa.svg", "<svg/>")

	writeFile(t, dir, "docs.md", "---\nname: docs\ntitle: Docs\navatar: custom-doc.jpg\n---\nWrite.\n")
	customPath := writeFile(t, dir, "custom-doc.jpg", "fake jpg")

	writeFile(t, dir, "mechanic.md", "---\nname: mechanic\ntitle: Mechanic\navatar: missing.png\n---\nFix.\n")

	agents, errs := Load(dir)
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "mechanic.md") || !strings.Contains(errs[0].Error(), "avatar") {
		t.Fatalf("errs = %v; want one error naming mechanic.md and avatar", errs)
	}

	byName := make(map[string]Agent, len(agents))
	for _, a := range agents {
		byName[a.Name] = a
	}
	if byName["designer"].Avatar != pngPath {
		t.Errorf("designer.Avatar = %q, want %q (png beats jpg)", byName["designer"].Avatar, pngPath)
	}
	if byName["qa"].Avatar != svgPath {
		t.Errorf("qa.Avatar = %q, want %q", byName["qa"].Avatar, svgPath)
	}
	if byName["docs"].Avatar != customPath {
		t.Errorf("docs.Avatar = %q, want %q", byName["docs"].Avatar, customPath)
	}
	if byName["mechanic"].Avatar != "" {
		t.Errorf("mechanic.Avatar = %q, want empty when explicit file is missing", byName["mechanic"].Avatar)
	}
}

// TestLoadValidationErrors ensures every invalid agent file returns errors
// naming both the file and the offending key, without replacing built-ins.
func TestLoadValidationErrors(t *testing.T) {
	cases := []struct {
		file, body, wantKey string
	}{
		{"no-header.md", "just markdown\n", "frontmatter"},
		{"no-name.md", "---\ntitle: Nameless\n---\nHi\n", "name"},
		{"bad-name.md", "---\nname: ../escape\n---\nHi\n", "name"},
		{"bad-color.md", "---\nname: c1\ncolor: red\n---\nHi\n", "color"},
		{"bad-model.md", "---\nname: m1\nmodel: unknown\n---\nHi\n", "model"},
		{"doer-pins-thinker.md", "---\nname: m2\nmodel: fable\n---\nHi\n", "model"},
		{"thinker-pins-doer.md", "---\nname: m3\nthinks: true\nmodel: opus\n---\nHi\n", "model"},
		{"bad-prefer.md", "---\nname: p1\nprefer: [opus, bogus]\n---\nHi\n", "prefer"},
		{"bare-taste.md", "---\nname: r1\nranks_by: {taste: 2}\n---\nHi\n", "ranks_by"},
		{"weight-range.md", "---\nname: r2\nranks_by: {intel: 4}\n---\nHi\n", "ranks_by"},
		{"bad-min-intel.md", "---\nname: i1\nmin_intel: high\n---\nHi\n", "min_intel"},
		{"low-min-intel.md", "---\nname: i2\nmin_intel: -1\n---\nHi\n", "min_intel"},
		{"high-min-intel.md", "---\nname: i3\nmin_intel: 11\n---\nHi\n", "min_intel"},
		{"nan-min-intel.md", "---\nname: i4\nmin_intel: NaN\n---\nHi\n", "min_intel"},
		{"bad-effort.md", "---\nname: e1\neffort: turbo\n---\nHi\n", "effort"},
		{"bad-lane.md", "---\nname: l1\nlane: huge\n---\nHi\n", "lane"},
		{"bad-bool.md", "---\nname: b1\nthinks: yes\n---\nHi\n", "thinks"},
		{"unknown-key.md", "---\nname: u1\nfavorite: cats\n---\nHi\n", "favorite"},
		{"dup-key.md", "---\nname: d1\ntitle: A\ntitle: B\n---\nHi\n", "title"},
		{"bad-override.md", "---\nname: designer\neffort: invalid\n---\nBroken\n", "effort"},
	}

	dir := t.TempDir()
	for _, tc := range cases {
		writeFile(t, dir, tc.file, tc.body)
	}

	agents, errs := Load(dir)
	if len(agents) != 9 {
		t.Errorf("len(agents) = %d, want 9 built-ins untouched by invalid files", len(agents))
	}
	for _, a := range agents {
		if a.Name == "designer" && a.Source != "builtin" {
			t.Errorf("broken designer file replaced builtin: %+v", a)
		}
	}
	for _, tc := range cases {
		found := false
		for _, err := range errs {
			msg := err.Error()
			if strings.Contains(msg, tc.file) && strings.Contains(msg, tc.wantKey) {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("%s: no error naming file and key %q; got %v", tc.file, tc.wantKey, errs)
		}
	}
}

func TestLoadPathConfinement(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()

	secret := writeFile(t, outside, "secret.png", "secret")
	extAgent := writeFile(t, outside, "ext.md", "---\nname: escaped\ntitle: Escaped\n---\nOutside.\n")

	relSecret, err := filepath.Rel(dir, secret)
	if err != nil {
		t.Fatal(err)
	}

	writeFile(t, dir, "abs-avatar.md", "---\nname: absav\ntitle: Abs\navatar: "+filepath.ToSlash(secret)+"\n---\nHi\n")
	writeFile(t, dir, "rel-avatar.md", "---\nname: relav\ntitle: Rel\navatar: "+filepath.ToSlash(relSecret)+"\n---\nHi\n")
	if err := os.Symlink(secret, filepath.Join(dir, "link.png")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, "sym-avatar.md", "---\nname: symav\ntitle: Sym\navatar: link.png\n---\nHi\n")

	writeFile(t, dir, "auto-sym.md", "---\nname: autosym\ntitle: AutoSym\n---\nHi\n")
	if err := os.Symlink(secret, filepath.Join(dir, "autosym.png")); err != nil {
		t.Fatal(err)
	}

	// Symlinked .md pointing outside dir must be skipped.
	if err := os.Symlink(extAgent, filepath.Join(dir, "ext-link.md")); err != nil {
		t.Fatal(err)
	}

	// Valid avatar in a subfolder inside dir still resolves.
	subDir := filepath.Join(dir, "sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	okAvatar := writeFile(t, subDir, "ok.png", "png")
	writeFile(t, dir, "ok-avatar.md", "---\nname: okav\ntitle: Ok\navatar: sub/ok.png\n---\nHi\n")

	agents, errs := Load(dir)
	byName := make(map[string]Agent, len(agents))
	for _, a := range agents {
		byName[a.Name] = a
	}

	if _, ok := byName["escaped"]; ok {
		t.Errorf("external symlinked agent was loaded: %+v", byName["escaped"])
	}
	for _, name := range []string{"absav", "relav", "symav", "autosym"} {
		if a, ok := byName[name]; !ok {
			t.Errorf("agent %q missing", name)
		} else if a.Avatar != "" {
			t.Errorf("%s.Avatar = %q, want empty", name, a.Avatar)
		}
	}
	if byName["okav"].Avatar != okAvatar {
		t.Errorf("okav.Avatar = %q, want %q", byName["okav"].Avatar, okAvatar)
	}

	for _, file := range []string{"abs-avatar.md", "rel-avatar.md", "sym-avatar.md"} {
		found := false
		for _, e := range errs {
			if strings.Contains(e.Error(), file) && strings.Contains(e.Error(), "avatar") {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("%s: expected error naming file and avatar key; got %v", file, errs)
		}
	}
}

func TestReadAvatarConfinement(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()

	// Built-in or missing avatar returns empty without error.
	if name, data, err := ReadAvatar(Agent{Name: "designer", Source: "builtin"}); err != nil || name != "" || len(data) != 0 {
		t.Fatalf("builtin ReadAvatar = (%q, %d, %v), want empty nil", name, len(data), err)
	}

	// Valid portrait inside agent folder succeeds.
	wantBytes := []byte("portrait-bytes")
	avPath := writeFile(t, dir, "designer.png", string(wantBytes))
	srcPath := writeFile(t, dir, "designer.md", "---\nname: designer\n---\nDesign.\n")
	name, data, err := ReadAvatar(Agent{Name: "designer", Source: srcPath, Avatar: avPath})
	if err != nil {
		t.Fatalf("ReadAvatar valid: %v", err)
	}
	if name != "designer.png" || string(data) != string(wantBytes) {
		t.Fatalf("ReadAvatar valid = (%q, %q), want (designer.png, %q)", name, data, wantBytes)
	}

	// Swapping avatar to a symlink pointing outside the folder is refused.
	secret := writeFile(t, outside, "secret.png", "top-secret")
	if err := os.Remove(avPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, avPath); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ReadAvatar(Agent{Name: "designer", Source: srcPath, Avatar: avPath}); err == nil {
		t.Fatal("ReadAvatar followed symlink outside agent folder")
	}

	// Relative .. escape is refused.
	if _, _, err := ReadAvatar(Agent{Name: "designer", Source: srcPath, Avatar: filepath.Join(dir, "..", filepath.Base(outside), "secret.png")}); err == nil {
		t.Fatal("ReadAvatar followed .. path outside agent folder")
	}

	// Oversized file is refused.
	bigPath := filepath.Join(dir, "huge.png")
	if err := os.WriteFile(bigPath, make([]byte, MaxAvatarBytes+1), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ReadAvatar(Agent{Name: "designer", Source: srcPath, Avatar: bigPath}); err == nil {
		t.Fatal("ReadAvatar accepted file larger than MaxAvatarBytes")
	}
}
