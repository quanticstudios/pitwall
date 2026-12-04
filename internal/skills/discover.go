package skills

import (
	"cmp"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/skillshare"
)

// Env holds the root directories Discover inspects.
// Tests point Home, ConfigHome and WorkDir at fake trees under testdata.
type Env struct {
	Home            string
	ConfigHome      string // defaults to <Home>/.config
	WorkDir         string // optional workspace/repository root
	ClaudeConfigDir string // optional override for <Home>/.claude
	CodexHome       string // optional override for <Home>/.codex
}

// DefaultEnv returns the discovery roots for the current user and workspace.
func DefaultEnv(workDir string) Env {
	home, _ := os.UserHomeDir()
	cfg := os.Getenv("XDG_CONFIG_HOME")
	if cfg == "" && home != "" {
		cfg = filepath.Join(home, ".config")
	}
	return Env{
		Home:            home,
		ConfigHome:      cfg,
		WorkDir:         workDir,
		ClaudeConfigDir: os.Getenv("CLAUDE_CONFIG_DIR"),
		CodexHome:       os.Getenv("CODEX_HOME"),
	}
}

func (e Env) configHome() string {
	if e.ConfigHome != "" {
		return e.ConfigHome
	}
	if e.Home != "" {
		return filepath.Join(e.Home, ".config")
	}
	return ""
}

func (e Env) claudeDir() string {
	if e.ClaudeConfigDir != "" {
		return e.ClaudeConfigDir
	}
	if e.Home != "" {
		return filepath.Join(e.Home, ".claude")
	}
	return ""
}

func (e Env) codexDir() string {
	if e.CodexHome != "" {
		return e.CodexHome
	}
	if e.Home != "" {
		return filepath.Join(e.Home, ".codex")
	}
	return ""
}

func (e Env) expandPath(p, base string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if p == "~" && e.Home != "" {
		return e.Home
	}
	if rest, ok := strings.CutPrefix(p, "~/"); ok && e.Home != "" {
		return filepath.Join(e.Home, rest)
	}
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	if base != "" {
		return filepath.Join(base, p)
	}
	return filepath.Clean(p)
}

// Discover scans skillshare's source and targets, standard per-CLI skill
// folders, agy skills.json manifests, plugin caches, and workspace skill
// folders, returning all found skills merged by name.
func Discover(env Env) Catalog {
	d := &discoverer{
		env:    env,
		byName: map[string]*Skill{},
	}
	d.registerBaseRoots()
	d.scanSkillshare()
	d.scanClaudePlugins()
	d.scanCodexPlugins()
	d.scanAgyPlugins()
	d.scanStandardDirs()
	d.scanAgyManifests()
	d.scanWorkspace()
	return d.catalog()
}

type allowedRootKey struct {
	dir            string
	confineSymlink bool
}

type allowedRoot struct {
	dir            string
	realDir        string
	confineSymlink bool
}

var (
	allowedRootsMu  sync.RWMutex
	registeredRoots = map[allowedRootKey]allowedRoot{}
)

func makeAllowedRoot(dir string, confineSymlink bool) (allowedRoot, bool) {
	if strings.TrimSpace(dir) == "" {
		return allowedRoot{}, false
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return allowedRoot{}, false
	}
	clean := filepath.Clean(abs)
	var realDir string
	if r, err := filepath.EvalSymlinks(clean); err == nil {
		realDir = filepath.Clean(r)
	}
	return allowedRoot{dir: clean, realDir: realDir, confineSymlink: confineSymlink}, true
}

func registerAllowedRoot(dir string, confineSymlink bool) {
	r, ok := makeAllowedRoot(dir, confineSymlink)
	if !ok {
		return
	}
	key := allowedRootKey{dir: r.dir, confineSymlink: r.confineSymlink}
	allowedRootsMu.Lock()
	registeredRoots[key] = r
	allowedRootsMu.Unlock()
}

func envBaseRoots(env Env) []allowedRoot {
	var roots []allowedRoot
	add := func(dir string) {
		if r, ok := makeAllowedRoot(dir, false); ok {
			roots = append(roots, r)
		}
	}
	if ch := env.configHome(); ch != "" {
		add(filepath.Join(ch, "skillshare"))
	}
	if cdir := env.claudeDir(); cdir != "" {
		add(filepath.Join(cdir, "skills"))
		add(filepath.Join(cdir, "plugins"))
	}
	if xdir := env.codexDir(); xdir != "" {
		add(filepath.Join(xdir, "skills"))
		add(filepath.Join(xdir, "plugins", "cache"))
	}
	if env.Home != "" {
		add(filepath.Join(env.Home, ".agents", "skills"))
		add(filepath.Join(env.Home, ".gemini", "config", "skills"))
		add(filepath.Join(env.Home, ".gemini", "config", "plugins"))
	}
	return roots
}

func (d *discoverer) registerBaseRoots() {
	for _, r := range envBaseRoots(d.env) {
		registerAllowedRoot(r.dir, false)
	}
}

func (d *discoverer) allowRoot(dir string, confineSymlink bool) {
	registerAllowedRoot(dir, confineSymlink)
}

func isSubpath(path, root string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel))
}

func resolveRoot(dir string) (string, bool) {
	if strings.TrimSpace(dir) == "" {
		return "", false
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", false
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", false
	}
	return filepath.Clean(real), true
}

func resolveWithin(path, realRoot string) (string, bool) {
	if strings.TrimSpace(path) == "" || realRoot == "" {
		return "", false
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", false
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", false
	}
	real = filepath.Clean(real)
	if !isSubpath(real, realRoot) {
		return "", false
	}
	return real, true
}

func isExternalRef(p string) bool {
	p = strings.TrimSpace(p)
	return p == "~" || strings.HasPrefix(p, "~/") || filepath.IsAbs(p)
}

func matchesAllowedRoot(clean string, r allowedRoot) bool {
	if !r.confineSymlink {
		if isSubpath(clean, r.dir) {
			return true
		}
		if r.realDir != "" && isSubpath(clean, r.realDir) {
			return true
		}
		return false
	}
	realRoot := r.realDir
	if realRoot == "" {
		realRoot, _ = resolveRoot(r.dir)
	}
	if realRoot == "" {
		return false
	}
	_, ok := resolveWithin(clean, realRoot)
	return ok
}

func isAllowedSkillPath(clean string) bool {
	for _, r := range envBaseRoots(DefaultEnv("")) {
		if matchesAllowedRoot(clean, r) {
			return true
		}
	}
	allowedRootsMu.RLock()
	defer allowedRootsMu.RUnlock()
	for _, r := range registeredRoots {
		if matchesAllowedRoot(clean, r) {
			return true
		}
	}
	return false
}

func readAllowedSkillFile(path string) ([]byte, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("empty skill path")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	clean := filepath.Clean(abs)
	if filepath.Base(clean) != "SKILL.md" {
		return nil, errors.New("not a SKILL.md file")
	}
	if !isAllowedSkillPath(clean) {
		return nil, errors.New("path is outside allowed skill roots")
	}
	// Stat before Open so a FIFO cannot block on open.
	st, err := os.Stat(clean)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	f, err := os.Open(clean)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	return io.ReadAll(f)
}

type discoverer struct {
	env               Env
	byName            map[string]*Skill
	skillshareSources []string // cleaned/resolved skillshare source roots
}

func (d *discoverer) catalog() Catalog {
	out := make([]Skill, 0, len(d.byName))
	for _, s := range d.byName {
		s.CLIs = make([]model.Provider, 0, len(s.Paths))
		for cli := range s.Paths {
			s.CLIs = append(s.CLIs, cli)
		}
		sortProviders(s.CLIs)
		out = append(out, *s)
	}
	slices.SortFunc(out, func(a, b Skill) int {
		return cmp.Compare(a.Name, b.Name)
	})
	return Catalog{Skills: out}
}

func (d *discoverer) addSkillshareSource(dir string) {
	if dir == "" {
		return
	}
	dir = filepath.Clean(dir)
	d.skillshareSources = append(d.skillshareSources, dir)
	if real, err := filepath.EvalSymlinks(dir); err == nil && real != dir {
		d.skillshareSources = append(d.skillshareSources, filepath.Clean(real))
	}
}

func (d *discoverer) inSkillshareSource(path string) bool {
	if len(d.skillshareSources) == 0 {
		return false
	}
	candidates := []string{filepath.Clean(path)}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		candidates = append(candidates, filepath.Clean(real))
	}
	for _, c := range candidates {
		for _, root := range d.skillshareSources {
			if c == root || strings.HasPrefix(c, root+string(filepath.Separator)) {
				return true
			}
		}
	}
	return false
}

func (d *discoverer) record(name string, src Source, desc, skillMD string, clis ...model.Provider) {
	if name == "" || skillMD == "" {
		return
	}
	if src != SourceProject && src != SourcePlugin && d.inSkillshareSource(skillMD) {
		src = SourceSkillshare
	}
	s, ok := d.byName[name]
	if !ok {
		s = &Skill{
			Name:        name,
			Source:      src,
			Description: desc,
			Path:        skillMD,
			Paths:       map[model.Provider]string{},
		}
		d.byName[name] = s
	} else {
		// Workspace skills and skillshare attribution win for canonical metadata.
		if src == SourceProject || (src == SourceSkillshare && s.Source != SourceProject) {
			s.Source = src
			s.Path = skillMD
		}
		if desc != "" && (s.Description == "" || src == SourceProject) {
			s.Description = desc
		}
	}
	for _, cli := range clis {
		if cli != "" {
			s.Paths[cli] = skillMD
		}
	}
}

// --- Skillshare ---

type skillshareConfig struct {
	Source  string `yaml:"source"`
	Sources struct {
		Skills string `yaml:"skills"`
	} `yaml:"sources"`
	Targets map[string]struct {
		Path   string `yaml:"path"`
		Skills struct {
			Path string `yaml:"path"`
		} `yaml:"skills"`
	} `yaml:"targets"`
}

func (d *discoverer) scanSkillshare() {
	type cfgSpec struct {
		path        string
		confineRoot string
	}
	var cfgPaths []cfgSpec
	if ch := d.env.configHome(); ch != "" {
		cfgPaths = append(cfgPaths, cfgSpec{path: filepath.Join(ch, "skillshare", "config.yaml")})
	}
	if workRoot, ok := resolveRoot(d.env.WorkDir); ok {
		for _, rel := range []string{".skillshare/config.yaml", "skillshare/config.yaml"} {
			p := filepath.Join(d.env.WorkDir, rel)
			if realP, ok := resolveWithin(p, workRoot); ok && isFile(realP) {
				cfgPaths = append(cfgPaths, cfgSpec{path: realP, confineRoot: workRoot})
				break
			}
		}
	}

	var targets []struct {
		dir         string
		confineRoot string
		clis        []model.Provider
	}
	foundSource := false
	for _, spec := range cfgPaths {
		if !isFile(spec.path) {
			continue
		}
		raw, err := os.ReadFile(spec.path)
		if err != nil {
			continue
		}
		var cfg skillshareConfig
		if yaml.Unmarshal(raw, &cfg) != nil {
			continue
		}
		base := filepath.Dir(spec.path)
		if srcDir := cmp.Or(cfg.Sources.Skills, cfg.Source); srcDir != "" {
			if spec.confineRoot == "" || !isExternalRef(srcDir) {
				resolved := d.env.expandPath(srcDir, base)
				ok := true
				if spec.confineRoot != "" {
					_, ok = resolveWithin(resolved, spec.confineRoot)
				} else {
					d.allowRoot(resolved, false)
				}
				if ok {
					d.addSkillshareSource(resolved)
					d.scanSkillTree(resolved, SourceSkillshare, spec.confineRoot, 4)
					if spec.confineRoot == "" {
						foundSource = true
					}
				}
			}
		}
		for name, t := range cfg.Targets {
			tpath := cmp.Or(t.Skills.Path, t.Path)
			if tpath == "" {
				continue
			}
			if spec.confineRoot != "" && isExternalRef(tpath) {
				continue
			}
			clis := skillshareTargetCLIs(name)
			if len(clis) == 0 {
				continue
			}
			resolved := d.env.expandPath(tpath, base)
			if spec.confineRoot != "" {
				if _, ok := resolveWithin(resolved, spec.confineRoot); !ok {
					continue
				}
			} else {
				d.allowRoot(resolved, false)
			}
			targets = append(targets, struct {
				dir         string
				confineRoot string
				clis        []model.Provider
			}{resolved, spec.confineRoot, clis})
		}
	}
	// Default skillshare source location when config.yaml is absent or omits it.
	if !foundSource {
		if ch := d.env.configHome(); ch != "" {
			def := filepath.Join(ch, "skillshare", "skills")
			if isDir(def) {
				d.allowRoot(def, false)
				d.addSkillshareSource(def)
				d.scanSkillTree(def, SourceSkillshare, "", 4)
			}
		}
	}
	for _, t := range targets {
		d.scanSkillDir(t.dir, d.sourceForDir(t.dir, SourceSkillshare), t.confineRoot, nil, nil, t.clis...)
	}
}

func skillshareTargetCLIs(target string) []model.Provider {
	switch strings.ToLower(strings.TrimSpace(target)) {
	case "claude", "claude-code":
		return []model.Provider{model.ProviderClaude}
	case "codex":
		return []model.Provider{model.ProviderCodex}
	case "universal", "agents":
		return []model.Provider{model.ProviderCodex}
	case "agy", "antigravity":
		return []model.Provider{model.ProviderAntigravity}
	case "gemini", "gemini-cli":
		return []model.Provider{model.ProviderGemini}
	case "pi":
		return []model.Provider{model.ProviderPi}
	case "opencode":
		return []model.Provider{model.ProviderOpenCode}
	case "cursor":
		return []model.Provider{model.ProviderCursor}
	default:
		return nil
	}
}

// --- Standard CLI folders ---

func (d *discoverer) scanStandardDirs() {
	if cdir := d.env.claudeDir(); cdir != "" {
		d.scanSkillDir(filepath.Join(cdir, "skills"), SourceClaude, "", nil, nil, model.ProviderClaude)
	}
	if xdir := d.env.codexDir(); xdir != "" {
		d.scanSkillDir(filepath.Join(xdir, "skills"), SourceCodex, "", nil, nil, model.ProviderCodex)
	}
	if d.env.Home != "" {
		d.scanSkillDir(filepath.Join(d.env.Home, ".agents", "skills"), SourceAgents, "", nil, nil, model.ProviderCodex)
		d.scanSkillDir(filepath.Join(d.env.Home, ".gemini", "config", "skills"), SourceAgy, "", nil, nil, model.ProviderAntigravity)
	}
}

// --- Antigravity skills.json manifests ---

type agySkillsManifest struct {
	Inherits []agyManifestEntry `json:"inherits"`
	Entries  []agyManifestEntry `json:"entries"`
}

type agyManifestEntry struct {
	Path        string   `json:"path"`
	IncludeOnly []string `json:"include_only"`
	Exclude     []string `json:"exclude"`
}

func (d *discoverer) scanAgyManifests() {
	if d.env.Home == "" {
		return
	}
	manifest := filepath.Join(d.env.Home, ".gemini", "config", "skills.json")
	d.scanAgyManifestFile(manifest, filepath.Dir(manifest), SourceAgy, "", map[string]bool{}, nil, nil)
}

func (d *discoverer) scanAgyManifestFile(path, relBase string, defaultSrc Source, confineRoot string, visited map[string]bool, includeLayers [][]*regexp.Regexp, exclude []*regexp.Regexp) {
	clean := filepath.Clean(path)
	if confineRoot != "" {
		real, ok := resolveWithin(clean, confineRoot)
		if !ok {
			return
		}
		clean = real
	}
	if visited[clean] {
		return
	}
	visited[clean] = true
	if !isFile(clean) {
		return
	}
	raw, err := os.ReadFile(clean)
	if err != nil {
		return
	}
	var m agySkillsManifest
	if json.Unmarshal(raw, &m) != nil {
		return
	}
	for _, inh := range m.Inherits {
		if confineRoot != "" && isExternalRef(inh.Path) {
			continue
		}
		next := d.env.expandPath(inh.Path, relBase)
		if next == "" {
			continue
		}
		if confineRoot != "" {
			if _, ok := resolveWithin(next, confineRoot); !ok {
				continue
			}
		}
		inc := pushIncludeLayer(includeLayers, inh.IncludeOnly)
		exc := appendPatterns(exclude, inh.Exclude)
		d.scanAgyManifestFile(next, filepath.Dir(next), defaultSrc, confineRoot, visited, inc, exc)
	}
	for _, ent := range m.Entries {
		if confineRoot != "" && isExternalRef(ent.Path) {
			continue
		}
		dir := d.env.expandPath(ent.Path, relBase)
		if dir == "" {
			continue
		}
		if confineRoot != "" {
			if _, ok := resolveWithin(dir, confineRoot); !ok {
				continue
			}
		} else {
			d.allowRoot(dir, false)
		}
		src := d.sourceForDir(dir, defaultSrc)
		inc := pushIncludeLayer(includeLayers, ent.IncludeOnly)
		exc := appendPatterns(exclude, ent.Exclude)
		d.scanSkillDir(dir, src, confineRoot, inc, exc, model.ProviderAntigravity)
	}
}

func (d *discoverer) sourceForDir(dir string, fallback Source) Source {
	c := filepath.Clean(dir)
	if d.env.Home != "" && c == filepath.Clean(filepath.Join(d.env.Home, ".agents", "skills")) {
		return SourceAgents
	}
	if xdir := d.env.codexDir(); xdir != "" && c == filepath.Clean(filepath.Join(xdir, "skills")) {
		return SourceCodex
	}
	if cdir := d.env.claudeDir(); cdir != "" && c == filepath.Clean(filepath.Join(cdir, "skills")) {
		return SourceClaude
	}
	return fallback
}

// --- Plugin caches ---

type claudeInstalledPlugins struct {
	Plugins map[string][]struct {
		Scope       string `json:"scope"`
		ProjectPath string `json:"projectPath"`
		InstallPath string `json:"installPath"`
	} `json:"plugins"`
}

func (d *discoverer) claudeDisabledPlugins() map[string]bool {
	disabled := map[string]bool{}
	cdir := d.env.claudeDir()
	if cdir == "" {
		return disabled
	}
	raw, err := os.ReadFile(filepath.Join(cdir, "settings.json"))
	if err != nil {
		return disabled
	}
	var cfg struct {
		EnabledPlugins map[string]bool `json:"enabledPlugins"`
	}
	if json.Unmarshal(raw, &cfg) != nil {
		return disabled
	}
	for k, on := range cfg.EnabledPlugins {
		if !on {
			disabled[k] = true
		}
	}
	return disabled
}

func (d *discoverer) scanClaudePlugins() {
	cdir := d.env.claudeDir()
	if cdir == "" {
		return
	}
	pluginsDir := filepath.Join(cdir, "plugins")
	installedPath := filepath.Join(pluginsDir, "installed_plugins.json")
	disabled := d.claudeDisabledPlugins()

	if raw, err := os.ReadFile(installedPath); err == nil {
		var ip claudeInstalledPlugins
		if json.Unmarshal(raw, &ip) == nil && len(ip.Plugins) > 0 {
			workClean := ""
			if d.env.WorkDir != "" {
				workClean = filepath.Clean(d.env.WorkDir)
			}
			for key, entries := range ip.Plugins {
				if disabled[key] {
					continue
				}
				var chosen string
				for _, e := range entries {
					if e.InstallPath == "" {
						continue
					}
					cand := d.env.expandPath(e.InstallPath, pluginsDir)
					if !isDir(cand) {
						continue
					}
					if e.Scope == "project" && workClean != "" && filepath.Clean(e.ProjectPath) == workClean {
						chosen = cand
						break
					}
					if e.Scope == "user" || e.Scope == "" {
						chosen = cand
					}
				}
				if chosen == "" {
					continue
				}
				d.allowRoot(chosen, false)
				pluginName := claudePluginName(chosen, key)
				d.scanPluginSkills(filepath.Join(chosen, "skills"), pluginName+":", model.ProviderClaude)
			}
			return
		}
	}

	// Fallback when installed_plugins.json is absent: walk plugins/cache/<marketplace>/<plugin>/<version>.
	cacheDir := filepath.Join(pluginsDir, "cache")
	for _, verDir := range latestCacheVersionDirs(cacheDir) {
		pluginDir := filepath.Dir(verDir)
		pluginName := claudePluginName(verDir, filepath.Base(pluginDir))
		d.scanPluginSkills(filepath.Join(verDir, "skills"), pluginName+":", model.ProviderClaude)
	}
}

func claudePluginName(installDir, fallbackKey string) string {
	for _, rel := range []string{".claude-plugin/plugin.json", "plugin.json"} {
		if raw, err := os.ReadFile(filepath.Join(installDir, rel)); err == nil {
			var p struct {
				Name string `json:"name"`
			}
			if json.Unmarshal(raw, &p) == nil && strings.TrimSpace(p.Name) != "" {
				return strings.TrimSpace(p.Name)
			}
		}
	}
	name, _, _ := strings.Cut(fallbackKey, "@")
	return strings.TrimSpace(name)
}

func (d *discoverer) scanCodexPlugins() {
	xdir := d.env.codexDir()
	if xdir == "" {
		return
	}
	cacheDir := filepath.Join(xdir, "plugins", "cache")
	for _, verDir := range latestCacheVersionDirs(cacheDir) {
		if skillsDir := filepath.Join(verDir, "skills"); isDir(skillsDir) {
			d.scanPluginSkills(skillsDir, "", model.ProviderCodex)
		} else {
			d.scanPluginSkills(verDir, "", model.ProviderCodex)
		}
	}
}

func (d *discoverer) scanAgyPlugins() {
	if d.env.Home == "" {
		return
	}
	pluginsDir := filepath.Join(d.env.Home, ".gemini", "config", "plugins")
	entries, err := os.ReadDir(pluginsDir)
	if err != nil {
		return
	}
	for _, ent := range entries {
		if strings.HasPrefix(ent.Name(), ".") {
			continue
		}
		skillsDir := filepath.Join(pluginsDir, ent.Name(), "skills")
		if isDir(skillsDir) {
			d.scanPluginSkills(skillsDir, "", model.ProviderAntigravity)
		}
	}
}

// latestCacheVersionDirs finds <cache>/<marketplace>/<plugin>/<latest-version>.
func latestCacheVersionDirs(cacheDir string) []string {
	mkts, err := os.ReadDir(cacheDir)
	if err != nil {
		return nil
	}
	var out []string
	for _, mkt := range mkts {
		if strings.HasPrefix(mkt.Name(), ".") {
			continue
		}
		mktPath := filepath.Join(cacheDir, mkt.Name())
		plugins, err := os.ReadDir(mktPath)
		if err != nil {
			continue
		}
		for _, pl := range plugins {
			if strings.HasPrefix(pl.Name(), ".") {
				continue
			}
			plPath := filepath.Join(mktPath, pl.Name())
			vers, err := os.ReadDir(plPath)
			if err != nil {
				continue
			}
			var verNames []string
			for _, v := range vers {
				if strings.HasPrefix(v.Name(), ".") {
					continue
				}
				if isDir(filepath.Join(plPath, v.Name())) {
					verNames = append(verNames, v.Name())
				}
			}
			if len(verNames) == 0 {
				continue
			}
			slices.SortFunc(verNames, compareVersions)
			out = append(out, filepath.Join(plPath, verNames[len(verNames)-1]))
		}
	}
	return out
}

// compareVersions orders dotted version directory names numerically per segment
// (so 1.10.0 sorts after 1.9.0), falling back to lexical order on non-numeric parts.
func compareVersions(a, b string) int {
	pa := strings.Split(strings.TrimPrefix(a, "v"), ".")
	pb := strings.Split(strings.TrimPrefix(b, "v"), ".")
	for i := 0; i < len(pa) && i < len(pb); i++ {
		sa, _, _ := strings.Cut(pa[i], "+")
		sb, _, _ := strings.Cut(pb[i], "+")
		na, erra := strconv.Atoi(sa)
		nb, errb := strconv.Atoi(sb)
		if erra == nil && errb == nil {
			if c := cmp.Compare(na, nb); c != 0 {
				return c
			}
		} else if c := cmp.Compare(sa, sb); c != 0 {
			return c
		}
	}
	if c := cmp.Compare(len(pa), len(pb)); c != 0 {
		return c
	}
	return cmp.Compare(a, b)
}

func (d *discoverer) scanPluginSkills(dir, namePrefix string, cli model.Provider) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, ent := range entries {
		if strings.HasPrefix(ent.Name(), ".") {
			continue
		}
		skillMD := filepath.Join(dir, ent.Name(), "SKILL.md")
		if !isFile(skillMD) {
			continue
		}
		name, desc := readSkillMeta(skillMD, ent.Name())
		if namePrefix != "" && !strings.Contains(name, ":") {
			name = namePrefix + name
		}
		d.record(name, SourcePlugin, desc, skillMD, cli)
	}
}

// --- Workspace ---

func (d *discoverer) scanWorkspace() {
	if d.env.WorkDir == "" {
		return
	}
	workRoot, ok := resolveRoot(d.env.WorkDir)
	if !ok {
		return
	}
	d.allowRoot(d.env.WorkDir, true)
	d.scanSkillDir(filepath.Join(d.env.WorkDir, ".claude", "skills"), SourceProject, workRoot, nil, nil, model.ProviderClaude)
	d.scanSkillDir(filepath.Join(d.env.WorkDir, ".agents", "skills"), SourceProject, workRoot, nil, nil, model.ProviderCodex, model.ProviderAntigravity)
	for _, dot := range []string{".agent", "_agents", "_agent"} {
		d.scanSkillDir(filepath.Join(d.env.WorkDir, dot, "skills"), SourceProject, workRoot, nil, nil, model.ProviderAntigravity)
	}
	for _, dot := range []string{".agents", ".agent", "_agents", "_agent"} {
		manifest := filepath.Join(d.env.WorkDir, dot, "skills.json")
		if isFile(manifest) {
			d.scanAgyManifestFile(manifest, d.env.WorkDir, SourceProject, workRoot, map[string]bool{}, nil, nil)
		}
	}
}

// --- Generic directory scanners ---

// scanSkillDir scans one level deep (<dir>/<skill>/SKILL.md), following
// symlinks to skill directories and skipping broken symlinks or hidden entries.
// When confineRoot is non-empty, every resolved directory and SKILL.md must
// remain inside confineRoot after symlink evaluation.
func (d *discoverer) scanSkillDir(dir string, src Source, confineRoot string, includeLayers [][]*regexp.Regexp, exclude []*regexp.Regexp, clis ...model.Provider) {
	if confineRoot != "" {
		if _, ok := resolveWithin(dir, confineRoot); !ok {
			return
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, ent := range entries {
		entryName := ent.Name()
		if strings.HasPrefix(entryName, ".") {
			continue
		}
		if !matchesFilters(entryName, includeLayers, exclude) {
			continue
		}
		skillMD := filepath.Join(dir, entryName, "SKILL.md")
		if confineRoot != "" {
			if _, ok := resolveWithin(skillMD, confineRoot); !ok {
				continue
			}
		}
		if !isFile(skillMD) {
			continue
		}
		name, desc := readSkillMeta(skillMD, entryName)
		d.record(name, src, desc, skillMD, clis...)
	}
}

// scanSkillTree walks up to maxDepth levels (for nested skillshare source trees),
// stopping descent into any directory that contains a SKILL.md.
func (d *discoverer) scanSkillTree(root string, src Source, confineRoot string, maxDepth int, clis ...model.Provider) {
	visited := map[string]bool{}
	var walk func(dir string, depth int)
	walk = func(dir string, depth int) {
		if depth > maxDepth {
			return
		}
		if confineRoot != "" {
			if _, ok := resolveWithin(dir, confineRoot); !ok {
				return
			}
		}
		real := dir
		if r, err := filepath.EvalSymlinks(dir); err == nil {
			real = r
		}
		if visited[real] {
			return
		}
		visited[real] = true

		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, ent := range entries {
			if strings.HasPrefix(ent.Name(), ".") {
				continue
			}
			child := filepath.Join(dir, ent.Name())
			if confineRoot != "" {
				if _, ok := resolveWithin(child, confineRoot); !ok {
					continue
				}
			}
			if !isDir(child) {
				continue
			}
			skillMD := filepath.Join(child, "SKILL.md")
			if confineRoot != "" {
				if _, ok := resolveWithin(skillMD, confineRoot); !ok {
					walk(child, depth+1)
					continue
				}
			}
			if isFile(skillMD) {
				name, desc := readSkillMeta(skillMD, ent.Name())
				d.record(name, src, desc, skillMD, clis...)
				continue
			}
			walk(child, depth+1)
		}
	}
	walk(root, 0)
}

func readSkillMeta(skillMD, fallbackName string) (name, desc string) {
	raw, err := os.ReadFile(skillMD)
	if err != nil {
		return fallbackName, ""
	}
	meta, _ := skillshare.SplitFrontmatter(string(raw))
	for _, kv := range meta {
		switch kv.Key {
		case "name":
			if name == "" {
				name = strings.TrimSpace(kv.Value)
			}
		case "description":
			if desc == "" {
				desc = collapseSpace(kv.Value)
			}
		}
	}
	return cmp.Or(name, fallbackName), desc
}

func collapseSpace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func isFile(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular()
}

func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func appendPatterns(base []*regexp.Regexp, raw []string) []*regexp.Regexp {
	out := slices.Clone(base)
	for _, p := range raw {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if re, err := regexp.Compile("^(?:" + p + ")$"); err == nil {
			out = append(out, re)
		}
	}
	return out
}

func pushIncludeLayer(layers [][]*regexp.Regexp, raw []string) [][]*regexp.Regexp {
	if len(raw) == 0 {
		return layers
	}
	layer := appendPatterns(nil, raw)
	if len(layer) == 0 {
		return layers
	}
	out := make([][]*regexp.Regexp, len(layers)+1)
	copy(out, layers)
	out[len(layers)] = layer
	return out
}

func matchesFilters(name string, includeLayers [][]*regexp.Regexp, exclude []*regexp.Regexp) bool {
	for _, layer := range includeLayers {
		ok := false
		for _, re := range layer {
			if re.MatchString(name) {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	for _, re := range exclude {
		if re.MatchString(name) {
			return false
		}
	}
	return true
}
