package roster

import (
	"embed"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
)

//go:embed builtins/*.md
var builtinFS embed.FS

// Agent is one named role in the company.
type Agent struct {
	Name, Title, Color, Glyph, Avatar string
	Model                             string // pin, empty for none
	Prefer                            []string
	RanksBy                           map[Axis]int // 0..3
	MinIntel                          float64      // 0..10, zero disables the floor
	Effort, Lane, HandsOffTo, CastFor string
	Skills                            []string
	Thinks, OtherFamily               bool
	Brief                             string // markdown body
	Source                            string // "builtin" or the file path
}

func cloneAgent(a Agent) Agent {
	a.Prefer = slices.Clone(a.Prefer)
	a.RanksBy = maps.Clone(a.RanksBy)
	a.Skills = slices.Clone(a.Skills)
	return a
}

// Canonical playbill order for the built-in company.
var builtinOrder = []string{
	"orchestrator",
	"designer",
	"frontend",
	"engineer",
	"mechanic",
	"reviewer",
	"qa",
	"docs",
	"investigator",
}

var (
	builtinOnce   sync.Once
	shippedAgents []Agent
)

// Builtin returns a fresh copy of the embedded built-in agents in playbill order.
func Builtin() []Agent {
	builtinOnce.Do(func() {
		shippedAgents = make([]Agent, 0, len(builtinOrder))
		for _, name := range builtinOrder {
			p := "builtins/" + name + ".md"
			data, err := builtinFS.ReadFile(p)
			if err != nil {
				panic("roster: missing embedded agent " + p + ": " + err.Error())
			}
			a, errs := parseAgent(p, data)
			if len(errs) > 0 {
				panic("roster: invalid embedded agent " + p + ": " + errs[0].Error())
			}
			a.Source = "builtin"
			shippedAgents = append(shippedAgents, a)
		}
	})
	out := make([]Agent, len(shippedAgents))
	for i, a := range shippedAgents {
		out[i] = cloneAgent(a)
	}
	return out
}

// Load reads the built-in agents and then every .md file in each dir in order.
// A later valid file overrides an earlier agent with the same name. Missing
// directories are skipped without error; malformed files are reported in errs
// and do not replace earlier valid entries.
func Load(dirs ...string) ([]Agent, []error) {
	agents := Builtin()
	index := make(map[string]int, len(agents))
	for i, a := range agents {
		index[a.Name] = i
	}
	var errs []error
	for _, dir := range dirs {
		if strings.TrimSpace(dir) == "" {
			continue
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			errs = append(errs, fmt.Errorf("%s: %w", dir, err))
			continue
		}
		absDir, err := filepath.Abs(dir)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", dir, err))
			continue
		}
		realDir, err := filepath.EvalSymlinks(absDir)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", dir, err))
			continue
		}
		realDir = filepath.Clean(realDir)
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
				continue
			}
			path := filepath.Join(dir, e.Name())
			if e.Type()&os.ModeSymlink != 0 {
				realPath, err := filepath.EvalSymlinks(filepath.Join(absDir, e.Name()))
				if err != nil || !isWithinDir(filepath.Clean(realPath), realDir) {
					continue
				}
				if fi, err := os.Stat(realPath); err != nil || fi.IsDir() {
					continue
				}
			}
			data, err := os.ReadFile(path)
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", path, err))
				continue
			}
			a, perrs := parseAgent(path, data)
			if len(perrs) > 0 {
				errs = append(errs, perrs...)
				continue
			}
			a.Source = path
			if avErr := resolveAvatar(&a, dir, realDir, path); avErr != nil {
				errs = append(errs, avErr)
			}
			if pos, ok := index[a.Name]; ok {
				agents[pos] = a
			} else {
				index[a.Name] = len(agents)
				agents = append(agents, a)
			}
		}
	}
	return agents, errs
}

var avatarExts = []string{".png", ".jpg", ".svg", ".jpeg", ".webp"}

// MaxAvatarBytes caps a portrait image read from an agent folder.
const MaxAvatarBytes = 1 << 20

// ReadAvatar reads a's portrait image bytes confined to a's agent folder via
// os.OpenRoot, refusing symlinks or relative paths that escape the folder,
// non-regular files, and files larger than MaxAvatarBytes. It returns empty
// values and a nil error when a has no avatar or is a built-in agent.
func ReadAvatar(a Agent) (name string, data []byte, err error) {
	if a.Avatar == "" || a.Source == "" || a.Source == "builtin" {
		return "", nil, nil
	}
	dir, err := filepath.Abs(filepath.Dir(a.Source))
	if err != nil {
		return "", nil, err
	}
	avatarPath := a.Avatar
	if !filepath.IsAbs(avatarPath) {
		avatarPath = filepath.Join(dir, avatarPath)
	}
	absAvatar, err := filepath.Abs(avatarPath)
	if err != nil {
		return "", nil, err
	}
	rel, err := filepath.Rel(dir, absAvatar)
	if err != nil || !filepath.IsLocal(rel) {
		return "", nil, fmt.Errorf("roster: avatar %q escapes agent folder", a.Avatar)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", nil, err
	}
	defer root.Close()
	f, err := root.Open(rel)
	if err != nil {
		return "", nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return "", nil, fmt.Errorf("roster: avatar %q is not a regular file", a.Avatar)
	}
	b, err := io.ReadAll(io.LimitReader(f, MaxAvatarBytes+1))
	if err != nil {
		return "", nil, err
	}
	if len(b) > MaxAvatarBytes {
		return "", nil, fmt.Errorf("roster: avatar %q exceeds %d bytes", a.Avatar, MaxAvatarBytes)
	}
	return filepath.Base(rel), b, nil
}

func isWithinDir(path, root string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel))
}

func resolveAvatar(a *Agent, dir, realDir, file string) error {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		a.Avatar = ""
		return fmt.Errorf("%s: avatar: %w", file, err)
	}
	absDir = filepath.Clean(absDir)
	if a.Avatar != "" {
		raw := a.Avatar
		if filepath.IsAbs(raw) {
			a.Avatar = ""
			return fmt.Errorf("%s: avatar: absolute path %q is not allowed", file, raw)
		}
		p := filepath.Join(dir, raw)
		absP, err := filepath.Abs(p)
		if err != nil || !isWithinDir(filepath.Clean(absP), absDir) {
			a.Avatar = ""
			return fmt.Errorf("%s: avatar: path %q must stay inside the agent folder", file, raw)
		}
		realP, err := filepath.EvalSymlinks(absP)
		if err != nil {
			a.Avatar = ""
			return fmt.Errorf("%s: avatar: file %q not found", file, raw)
		}
		realP = filepath.Clean(realP)
		if !isWithinDir(realP, realDir) {
			a.Avatar = ""
			return fmt.Errorf("%s: avatar: path %q must stay inside the agent folder", file, raw)
		}
		fi, err := os.Stat(realP)
		if err != nil || !fi.Mode().IsRegular() {
			a.Avatar = ""
			return fmt.Errorf("%s: avatar: file %q not found", file, raw)
		}
		a.Avatar = p
		return nil
	}
	for _, ext := range avatarExts {
		p := filepath.Join(dir, a.Name+ext)
		absP, err := filepath.Abs(p)
		if err != nil || !isWithinDir(filepath.Clean(absP), absDir) {
			continue
		}
		realP, err := filepath.EvalSymlinks(absP)
		if err != nil || !isWithinDir(filepath.Clean(realP), realDir) {
			continue
		}
		if fi, err := os.Stat(realP); err == nil && fi.Mode().IsRegular() {
			a.Avatar = p
			return nil
		}
	}
	return nil
}

var (
	agentNameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]*$`)
	hexColorRe  = regexp.MustCompile(`^#[0-9A-Fa-f]{6}([0-9A-Fa-f]{2})?$`)
	hexPrefixRe = regexp.MustCompile(`^#[0-9A-Fa-f]{6}([0-9A-Fa-f]{2})?(?:$|[ \t])`)
	validEffort = []string{"none", "low", "medium", "high", "xhigh", "max"}
	validLane   = []string{"small", "normal", "big", "none", "by size"}
)

// ValidAgentName reports whether name is a valid agent identifier.
func ValidAgentName(name string) bool {
	return agentNameRe.MatchString(name)
}

func parseAgent(file string, data []byte) (Agent, []error) {
	text := strings.TrimPrefix(string(data), "\xef\xbb\xbf")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")

	header, body, ok := splitFrontmatter(text)
	if !ok {
		return Agent{}, []error{fmt.Errorf("%s: frontmatter: missing YAML header delimited by ---", file)}
	}

	var a Agent
	a.Brief = strings.TrimSpace(body)
	var errs []error
	addErr := func(key, msg string) {
		errs = append(errs, fmt.Errorf("%s: %s: %s", file, key, msg))
	}

	seen := map[string]bool{}
	var curKey string
	var blockList []string
	var blockMap map[string]string
	var blockMapOrder []string

	flush := func() {
		switch curKey {
		case "skills", "prefer":
			if blockList != nil {
				applyList(&a, curKey, blockList, addErr)
			}
		case "ranks_by":
			if blockMap != nil {
				applyRanksBy(&a, blockMapOrder, blockMap, addErr)
			}
		}
		curKey = ""
		blockList = nil
		blockMap = nil
		blockMapOrder = nil
	}

	for _, rawLine := range header {
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indented := len(rawLine) > 0 && (rawLine[0] == ' ' || rawLine[0] == '\t')
		if indented {
			if curKey == "" {
				addErr("frontmatter", fmt.Sprintf("unexpected indented line %q", trimmed))
				continue
			}
			switch curKey {
			case "skills", "prefer":
				if blockList == nil {
					addErr(curKey, fmt.Sprintf("unexpected indented line %q", trimmed))
					continue
				}
				item, ok := strings.CutPrefix(trimmed, "-")
				if !ok || (item != "" && item[0] != ' ' && item[0] != '\t') {
					addErr(curKey, fmt.Sprintf("expected list item starting with \"- \", got %q", trimmed))
					continue
				}
				val, err := parseScalar(stripInlineComment(strings.TrimSpace(item)))
				if err != nil {
					addErr(curKey, err.Error())
					continue
				}
				blockList = append(blockList, val)
			case "ranks_by":
				if blockMap == nil {
					addErr(curKey, fmt.Sprintf("unexpected indented line %q", trimmed))
					continue
				}
				k, v, ok := strings.Cut(trimmed, ":")
				if !ok {
					addErr("ranks_by", fmt.Sprintf("expected \"axis: weight\", got %q", trimmed))
					continue
				}
				k = strings.TrimSpace(k)
				v = stripInlineComment(strings.TrimSpace(v))
				if _, dup := blockMap[k]; dup {
					addErr("ranks_by", fmt.Sprintf("duplicate axis %q", k))
					continue
				}
				blockMap[k] = v
				blockMapOrder = append(blockMapOrder, k)
			default:
				addErr(curKey, fmt.Sprintf("unexpected indented line %q", trimmed))
			}
			continue
		}

		flush()

		key, rawVal, hasColon := strings.Cut(rawLine, ":")
		if !hasColon {
			addErr("frontmatter", fmt.Sprintf("expected \"key: value\", got %q", trimmed))
			continue
		}
		key = strings.TrimSpace(key)
		if key == "" {
			addErr("frontmatter", fmt.Sprintf("empty key on line %q", trimmed))
			continue
		}
		if seen[key] {
			addErr(key, "duplicate key")
			continue
		}
		seen[key] = true

		val := stripInlineComment(strings.TrimSpace(rawVal))

		switch key {
		case "name", "title", "color", "glyph", "avatar", "model", "effort", "lane", "hands_off_to", "cast_for", "min_intel":
			s, err := parseScalar(val)
			if err != nil {
				addErr(key, err.Error())
				continue
			}
			if err := setScalar(&a, key, s); err != nil {
				addErr(key, err.Error())
			}
		case "thinks", "other_family":
			s, err := parseScalar(val)
			if err != nil {
				addErr(key, err.Error())
				continue
			}
			switch s {
			case "true":
				if key == "thinks" {
					a.Thinks = true
				} else {
					a.OtherFamily = true
				}
			case "false":
			default:
				addErr(key, fmt.Sprintf("want true or false, got %q", s))
			}
		case "skills", "prefer":
			if val == "" {
				curKey = key
				blockList = []string{}
			} else {
				items, err := parseFlowList(val)
				if err != nil {
					addErr(key, err.Error())
					continue
				}
				applyList(&a, key, items, addErr)
			}
		case "ranks_by":
			if val == "" {
				curKey = key
				blockMap = map[string]string{}
			} else {
				order, entries, err := parseFlowMap(val)
				if err != nil {
					addErr(key, err.Error())
					continue
				}
				applyRanksBy(&a, order, entries, addErr)
			}
		default:
			addErr(key, "unknown key")
		}
	}
	flush()

	validateAgent(&a, addErr)
	if len(errs) > 0 {
		return Agent{}, errs
	}
	return a, nil
}

func splitFrontmatter(text string) (header []string, body string, ok bool) {
	lines := strings.Split(text, "\n")
	if len(lines) < 2 || strings.TrimRight(lines[0], " \t") != "---" {
		return nil, "", false
	}
	for i := 1; i < len(lines); i++ {
		if strings.TrimRight(lines[i], " \t") == "---" {
			return lines[1:i], strings.Join(lines[i+1:], "\n"), true
		}
	}
	return nil, "", false
}

// stripInlineComment removes a trailing # comment outside quotes.
// An unquoted leading #rrggbb color is kept intact.
func stripInlineComment(s string) string {
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if quote == '"' && c == '\\' && i+1 < len(s) {
				i++
				continue
			}
			if c == quote {
				if quote == '\'' && i+1 < len(s) && s[i+1] == '\'' {
					i++
					continue
				}
				quote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
			continue
		}
		if c == '#' {
			if i == 0 {
				if loc := hexPrefixRe.FindStringIndex(s); loc != nil {
					i = loc[1] - 1
					continue
				}
				return ""
			}
			if s[i-1] == ' ' || s[i-1] == '\t' {
				return strings.TrimRight(s[:i], " \t")
			}
		}
	}
	return strings.TrimRight(s, " \t")
}

func parseScalar(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	if s[0] == '"' {
		if len(s) < 2 || s[len(s)-1] != '"' {
			return "", errors.New("unclosed double quote")
		}
		var b strings.Builder
		for i := 1; i < len(s)-1; i++ {
			if s[i] == '\\' && i+1 < len(s)-1 {
				i++
				switch s[i] {
				case 'n':
					b.WriteByte('\n')
				case 't':
					b.WriteByte('\t')
				case '"', '\\':
					b.WriteByte(s[i])
				default:
					b.WriteByte('\\')
					b.WriteByte(s[i])
				}
				continue
			}
			if s[i] == '"' {
				return "", errors.New("unexpected text after closing quote")
			}
			b.WriteByte(s[i])
		}
		return b.String(), nil
	}
	if s[0] == '\'' {
		if len(s) < 2 || s[len(s)-1] != '\'' {
			return "", errors.New("unclosed single quote")
		}
		inner := s[1 : len(s)-1]
		var b strings.Builder
		for i := 0; i < len(inner); i++ {
			if inner[i] == '\'' {
				if i+1 < len(inner) && inner[i+1] == '\'' {
					b.WriteByte('\'')
					i++
					continue
				}
				return "", errors.New("unexpected text after closing quote")
			}
			b.WriteByte(inner[i])
		}
		return b.String(), nil
	}
	return s, nil
}

func parseFlowList(s string) ([]string, error) {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "[") || !strings.HasSuffix(s, "]") {
		return nil, fmt.Errorf("expected a list such as [a, b], got %q", s)
	}
	inner := strings.TrimSpace(s[1 : len(s)-1])
	if inner == "" {
		return []string{}, nil
	}
	parts, err := splitFlow(inner)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		v, err := parseScalar(p)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

func parseFlowMap(s string) ([]string, map[string]string, error) {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "{") || !strings.HasSuffix(s, "}") {
		return nil, nil, fmt.Errorf("expected a map such as {intel: 1, cost: 2}, got %q", s)
	}
	inner := strings.TrimSpace(s[1 : len(s)-1])
	if inner == "" {
		return nil, map[string]string{}, nil
	}
	parts, err := splitFlow(inner)
	if err != nil {
		return nil, nil, err
	}
	out := make(map[string]string, len(parts))
	order := make([]string, 0, len(parts))
	for _, p := range parts {
		k, v, ok := strings.Cut(p, ":")
		if !ok {
			return nil, nil, fmt.Errorf("expected \"key: value\", got %q", strings.TrimSpace(p))
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if k == "" {
			return nil, nil, fmt.Errorf("empty key in %q", p)
		}
		if _, dup := out[k]; dup {
			return nil, nil, fmt.Errorf("duplicate axis %q", k)
		}
		out[k] = v
		order = append(order, k)
	}
	return order, out, nil
}

func splitFlow(s string) ([]string, error) {
	var parts []string
	var quote byte
	start := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if quote == '"' && c == '\\' && i+1 < len(s) {
				i++
				continue
			}
			if c == quote {
				if quote == '\'' && i+1 < len(s) && s[i+1] == '\'' {
					i++
					continue
				}
				quote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
			continue
		}
		if c == ',' {
			parts = append(parts, strings.TrimSpace(s[start:i]))
			start = i + 1
		}
	}
	if quote != 0 {
		return nil, errors.New("unclosed quote")
	}
	parts = append(parts, strings.TrimSpace(s[start:]))
	return parts, nil
}

func setScalar(a *Agent, key, val string) error {
	switch key {
	case "name":
		a.Name = val
	case "title":
		a.Title = val
	case "color":
		a.Color = val
	case "glyph":
		a.Glyph = val
	case "avatar":
		a.Avatar = val
	case "model":
		a.Model = val
	case "effort":
		a.Effort = val
	case "lane":
		a.Lane = val
	case "hands_off_to":
		a.HandsOffTo = val
	case "cast_for":
		a.CastFor = val
	case "min_intel":
		n, err := strconv.ParseFloat(val, 64)
		if err != nil || !(0 <= n && n <= 10) {
			return fmt.Errorf("want a number from 0 to 10, got %q", val)
		}
		a.MinIntel = n
	}
	return nil
}

func applyList(a *Agent, key string, items []string, addErr func(string, string)) {
	var out []string
	for _, it := range items {
		it = strings.TrimSpace(it)
		if it == "" {
			addErr(key, "list entries cannot be empty")
			continue
		}
		if slices.Contains(out, it) {
			addErr(key, fmt.Sprintf("duplicate entry %q", it))
			continue
		}
		out = append(out, it)
	}
	if key == "skills" {
		a.Skills = out
	} else {
		a.Prefer = out
	}
}

func applyRanksBy(a *Agent, order []string, raw map[string]string, addErr func(string, string)) {
	if len(raw) == 0 {
		return
	}
	out := make(map[Axis]int, len(raw))
	for _, k := range order {
		ax := Axis(k)
		if !ValidAxis(ax) {
			addErr("ranks_by", fmt.Sprintf("unknown axis %q (use intel, ui_taste, writing or cost)", k))
			continue
		}
		n, err := strconv.Atoi(raw[k])
		if err != nil || n < 0 || n > 3 {
			addErr("ranks_by", fmt.Sprintf("%s: want whole number from 0 to 3, got %q", k, raw[k]))
			continue
		}
		out[ax] = n
	}
	a.RanksBy = out
}

func validateAgent(a *Agent, addErr func(string, string)) {
	if a.Name == "" {
		addErr("name", "required")
	} else if !ValidAgentName(a.Name) {
		addErr("name", fmt.Sprintf("invalid name %q: use letters, digits, underscores and hyphens, starting with a letter or digit", a.Name))
	}
	if a.Color != "" && !hexColorRe.MatchString(a.Color) {
		addErr("color", fmt.Sprintf("want #rrggbb or #rrggbbaa, got %q", a.Color))
	}
	if a.Model != "" {
		m, ok := ModelByID(a.Model)
		if !ok {
			addErr("model", fmt.Sprintf("unknown model %q", a.Model))
		} else if !m.Plays(*a) {
			if m.Thinker {
				addErr("model", fmt.Sprintf("model %s is a thinker; only an agent with thinks: true can pin it", a.Model))
			} else {
				addErr("model", fmt.Sprintf("model %s is not a thinker; an agent with thinks: true cannot pin it", a.Model))
			}
		}
	}
	for _, m := range a.Prefer {
		if _, ok := ModelByID(m); !ok {
			addErr("prefer", fmt.Sprintf("unknown model %q", m))
		}
	}
	if a.Effort != "" && !slices.Contains(validEffort, a.Effort) {
		addErr("effort", fmt.Sprintf("unknown effort %q (want one of %s)", a.Effort, strings.Join(validEffort, ", ")))
	}
	if a.Lane != "" && !slices.Contains(validLane, a.Lane) {
		addErr("lane", fmt.Sprintf("unknown lane %q (want one of %s)", a.Lane, strings.Join(validLane, ", ")))
	}
	for _, pair := range []struct {
		key, val string
	}{
		{"title", a.Title},
		{"glyph", a.Glyph},
		{"avatar", a.Avatar},
		{"hands_off_to", a.HandsOffTo},
		{"cast_for", a.CastFor},
	} {
		if strings.ContainsAny(pair.val, "\x00\r\n") {
			addErr(pair.key, "cannot contain control characters or newlines")
		}
	}
}
