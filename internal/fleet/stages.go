package fleet

import (
	"cmp"
	"encoding/xml"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/roster"
)

const (
	maxSignOffImages = 8
	maxDesignWalk    = 64
)

var (
	imageExts    = []string{".png", ".jpg", ".jpeg", ".webp", ".gif", ".svg"}
	mdLinkRe     = regexp.MustCompile(`!?\[[^\]]*\]\(([^)\s]+)\)`)
	backtickRe   = regexp.MustCompile("`([^`\n]+)`")
	barePathRe   = regexp.MustCompile(`(?:^|[\s(:,"'])((?:\./|/)?[A-Za-z0-9._/@+-]+(?:/[A-Za-z0-9._/@+-]+)+)`)
	designSpecRe = regexp.MustCompile(`(?i)(?:^|/)design/[A-Za-z0-9._/@+-]+\.md$`)
)

// ParseHandsOff parses an agent's hands_off_to value (such as "frontend",
// "reviewer, then qa", or "author") into ordered agent names present in known.
func ParseHandsOff(raw string, known map[string]bool) []string {
	raw = strings.ReplaceAll(raw, "→", ",")
	raw = strings.ReplaceAll(raw, "->", ",")
	var out []string
	for part := range strings.SplitSeq(raw, ",") {
		name := strings.ToLower(strings.TrimSpace(part))
		name = strings.TrimPrefix(name, "then ")
		name = strings.TrimPrefix(name, "and ")
		name = strings.TrimSpace(name)
		if name == "" || !known[name] || slices.Contains(out, name) {
			continue
		}
		out = append(out, name)
	}
	return out
}

// StageChain expands the ordered stage chain starting from start by following
// each agent's hands_off_to links through known roster agents without cycling.
func StageChain(agents []roster.Agent, start string) []string {
	byName := make(map[string]roster.Agent, len(agents))
	known := make(map[string]bool, len(agents))
	for _, a := range agents {
		byName[a.Name] = a
		known[a.Name] = true
	}
	if !known[start] {
		return nil
	}
	chain := []string{start}
	seen := map[string]bool{start: true}
	for i := 0; i < len(chain); i++ {
		ag := byName[chain[i]]
		for _, next := range ParseHandsOff(ag.HandsOffTo, known) {
			if !seen[next] {
				seen[next] = true
				chain = append(chain, next)
			}
		}
	}
	return chain
}

// NeedsSignOff reports whether handing off from fromAgent to toAgent requires
// user sign-off through a form over the tab. Only designer -> frontend does.
func NeedsSignOff(fromAgent, toAgent string) bool {
	return fromAgent == "designer" && toAgent == "frontend"
}

func isReviewOnlyStage(agentName string) bool {
	return agentName == "reviewer" || agentName == "qa"
}

// StageAuthorIndex returns the index of the last code-authoring stage at or
// before upTo in lane l, skipping review-only stages (reviewer, qa). It
// returns -1 when no such stage exists.
func StageAuthorIndex(l model.Lane, upTo int) int {
	if len(l.Stages) == 0 || upTo < 0 {
		return -1
	}
	top := min(upTo, len(l.Stages)-1)
	for i := top; i >= 0; i-- {
		if isReviewOnlyStage(l.Stages[i].Agent) {
			continue
		}
		return i
	}
	return -1
}

// StageAuthorModel returns the model ID (or family name) of the stage that
// authored the code before stageIdx in lane l, for other_family roles such as
// reviewer.
func StageAuthorModel(l model.Lane, s config.Settings, stageIdx int) string {
	if len(l.Stages) == 0 {
		return ""
	}
	modelFromPreset := func(name string) string {
		if name == "" {
			return ""
		}
		p, ok := s.FindPreset(name)
		if !ok {
			return ""
		}
		fam := ProviderFamily(agent.Identify("", p.Agent))
		mdl, _, _, _, _ := presetModelEffort(p)
		return cmp.Or(MatchModelID(fam, mdl), fam)
	}
	modelFromStep := func(st model.StageStep) string {
		if id := MatchModelID("", st.Model); id != "" {
			return id
		}
		if roster.ValidFamily(st.Model) {
			return st.Model
		}
		if id := modelFromPreset(st.Driver); id != "" {
			return id
		}
		return familyFromModelString(st.Model)
	}
	top := min(stageIdx-1, len(l.Stages)-1)
	for i := top; i >= 0; i-- {
		if isReviewOnlyStage(l.Stages[i].Agent) {
			continue
		}
		if id := modelFromStep(l.Stages[i]); id != "" {
			return id
		}
	}
	return ""
}

// ParseReviewVerdict reads a strict verdict line ("SHIP" or "FIX", matching
// reviewer.md) from report, ignoring fenced code blocks, list items, and
// mentions in prose. It returns "SHIP", "FIX", or "".
func ParseReviewVerdict(report string) string {
	verdict := ""
	inFence := false
	for line := range strings.SplitSeq(report, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		if v := matchVerdictLine(trimmed); v != "" {
			verdict = v
		}
	}
	return verdict
}

func matchVerdictLine(line string) string {
	if line == "" || isListLine(line) {
		return ""
	}
	s := strings.TrimSpace(strings.TrimLeft(line, "#> \t"))
	s = stripOuterEmphasis(s)
	hasLabel := false
	if label, rest, ok := strings.Cut(s, ":"); ok {
		rawLabel := strings.TrimSpace(label)
		if strings.EqualFold(strings.Trim(rawLabel, "*_`"), "verdict") {
			// If emphasis opened before "Verdict" and closed right after ":",
			// strip that closing marker without touching emphasis around the value.
			if lead := rawLabel[:len(rawLabel)-len(strings.TrimLeft(rawLabel, "*_`"))]; lead != "" && !strings.HasSuffix(rawLabel, lead) {
				rest = strings.TrimPrefix(rest, lead)
			}
			s = stripOuterEmphasis(strings.TrimSpace(rest))
			hasLabel = true
		}
	}
	if s == "" {
		return ""
	}
	var token, tail string
	if before, after, ok := strings.Cut(s, ":"); ok {
		w := stripOuterEmphasis(strings.TrimSpace(before))
		if w == "FIX" || w == "SHIP" {
			return w
		}
		_ = after
	}
	if i := strings.IndexAny(s, " \t"); i >= 0 {
		token, tail = s[:i], strings.TrimSpace(s[i:])
	} else {
		token = s
	}
	token = stripOuterEmphasis(token)
	if strings.HasSuffix(token, ":") {
		w := strings.TrimSuffix(token, ":")
		if w == "FIX" || w == "SHIP" {
			return w
		}
	}
	bare := strings.TrimRight(token, ".!")
	if bare != "FIX" && bare != "SHIP" {
		return ""
	}
	if tail == "" {
		return bare
	}
	if hasLabel && (strings.HasPrefix(tail, "-") || strings.HasPrefix(tail, "(") || strings.HasPrefix(tail, ":")) {
		return bare
	}
	return ""
}

func isListLine(line string) bool {
	if strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "* ") || strings.HasPrefix(line, "+ ") {
		return true
	}
	i := 0
	for i < len(line) && line[i] >= '0' && line[i] <= '9' {
		i++
	}
	return i > 0 && i+1 < len(line) && (line[i] == '.' || line[i] == ')') && line[i+1] == ' '
}

func stripOuterEmphasis(s string) string {
	for {
		prev := s
		for _, tok := range []string{"**", "__", "`", "*", "_"} {
			if len(s) > 2*len(tok) && strings.HasPrefix(s, tok) && strings.HasSuffix(s, tok) {
				s = strings.TrimSpace(s[len(tok) : len(s)-len(tok)])
			}
		}
		if s == prev {
			return s
		}
	}
}

// ExtractDesignSpec finds the designer's spec path (such as design/ENG-3600.md)
// from report first, then under <workDir>/design/.
func ExtractDesignSpec(report, workDir, ticket string) string {
	for _, cand := range reportPaths(report) {
		p := cleanReportPath(cand, workDir)
		if p == "" {
			continue
		}
		slash := filepath.ToSlash(p)
		if designSpecRe.MatchString(slash) {
			return slash
		}
	}
	if workDir == "" {
		return ""
	}
	if ticket != "" {
		rel := filepath.Join("design", ticket+".md")
		if isRegularFile(filepath.Join(workDir, rel)) {
			return filepath.ToSlash(rel)
		}
	}
	entries, err := os.ReadDir(filepath.Join(workDir, "design"))
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if e.IsDir() || !strings.EqualFold(filepath.Ext(e.Name()), ".md") {
			continue
		}
		rel := filepath.Join("design", e.Name())
		if isRegularFile(filepath.Join(workDir, rel)) {
			return filepath.ToSlash(rel)
		}
	}
	return ""
}

// ExtractDesignImages collects screenshot image paths mentioned in report plus
// any image files under <workDir>/design/, deduplicated and capped. Every path
// must resolve inside workDir after filepath.EvalSymlinks.
func ExtractDesignImages(report, workDir string) []string {
	if workDir == "" {
		return nil
	}
	realRoot, err := filepath.EvalSymlinks(workDir)
	if err != nil {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	add := func(p string) {
		if p == "" || seen[p] || len(out) >= maxSignOffImages {
			return
		}
		seen[p] = true
		out = append(out, p)
	}
	for _, cand := range reportPaths(report) {
		if !hasImageExt(cand) {
			continue
		}
		if rel := resolveWorktreeImage(cand, workDir, realRoot); rel != "" {
			add(rel)
		}
	}
	if len(out) < maxSignOffImages {
		designDir := filepath.Join(workDir, "design")
		visited := 0
		_ = filepath.WalkDir(designDir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || len(out) >= maxSignOffImages || visited >= maxDesignWalk {
				return filepath.SkipDir
			}
			visited++
			if d.IsDir() {
				return nil
			}
			if !hasImageExt(d.Name()) {
				return nil
			}
			realPath, err := filepath.EvalSymlinks(path)
			if err != nil || !isWithinRoot(realPath, realRoot) || !isRegularFile(realPath) {
				return nil
			}
			if rel, err := filepath.Rel(realRoot, realPath); err == nil {
				add(filepath.ToSlash(rel))
			}
			return nil
		})
	}
	return out
}

func resolveWorktreeImage(cand, workDir, realRoot string) string {
	p := cleanReportPath(cand, workDir)
	if p == "" {
		return ""
	}
	abs := p
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(workDir, p)
	}
	realPath, err := filepath.EvalSymlinks(abs)
	if err != nil || !isWithinRoot(realPath, realRoot) || !isRegularFile(realPath) {
		return ""
	}
	rel, err := filepath.Rel(realRoot, realPath)
	if err != nil {
		return ""
	}
	return filepath.ToSlash(rel)
}

func reportPaths(report string) []string {
	var cands []string
	seen := map[string]bool{}
	add := func(s string) {
		s = strings.TrimSpace(s)
		s = strings.Trim(s, `"'`+"`")
		s = strings.TrimRight(s, ".,;:!?)")
		if s == "" || seen[s] {
			return
		}
		if strings.Contains(s, "://") || strings.HasPrefix(strings.ToLower(s), "data:") {
			return
		}
		seen[s] = true
		cands = append(cands, s)
	}
	for _, m := range mdLinkRe.FindAllStringSubmatch(report, -1) {
		add(m[1])
	}
	for _, m := range backtickRe.FindAllStringSubmatch(report, -1) {
		for tok := range strings.FieldsSeq(m[1]) {
			add(tok)
		}
	}
	for _, m := range barePathRe.FindAllStringSubmatch(report, -1) {
		add(m[1])
	}
	return cands
}

func cleanReportPath(cand, workDir string) string {
	p := filepath.Clean(filepath.FromSlash(cand))
	if p == "." || p == ".." {
		return ""
	}
	if !filepath.IsAbs(p) {
		if p == ".." || strings.HasPrefix(p, ".."+string(filepath.Separator)) {
			return ""
		}
		return p
	}
	if workDir == "" {
		return ""
	}
	if rel, err := filepath.Rel(filepath.Clean(workDir), p); err == nil && isWithinRel(rel) {
		return rel
	}
	if realRoot, err := filepath.EvalSymlinks(workDir); err == nil {
		if realPath, err := filepath.EvalSymlinks(p); err == nil && isWithinRoot(realPath, realRoot) {
			if rel, err := filepath.Rel(realRoot, realPath); err == nil && isWithinRel(rel) {
				return rel
			}
		}
	}
	return ""
}

func hasImageExt(p string) bool {
	ext := strings.ToLower(filepath.Ext(p))
	return slices.Contains(imageExts, ext)
}

func isRegularFile(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Mode().IsRegular()
}

func isWithinRoot(path, root string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && isWithinRel(rel)
}

func isWithinRel(rel string) bool {
	return rel != "" && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// SignOffFormTitle returns the title for a designer sign-off form.
func SignOffFormTitle(ticket string) string {
	title := "Design sign-off"
	if ticket != "" {
		title += ": " + ticket
	}
	return title
}

// BuildSignOffFormSpec builds the internal/form XML spec for the designer
// sign-off form: summary, optional spec status line, screenshot images, a
// note input for sending back, and "Build it" / "Send back" buttons.
func BuildSignOffFormSpec(ticket, summary, specPath string, images []string) string {
	return BuildSignOffFormSpecWithError(ticket, summary, specPath, images, "")
}

// BuildSignOffFormSpecWithError is BuildSignOffFormSpec with an optional error
// banner shown at the top of the form when a previous build hand-off failed.
func BuildSignOffFormSpecWithError(ticket, summary, specPath string, images []string, errMsg string) string {
	title := SignOffFormTitle(ticket)
	var b strings.Builder
	b.WriteString(`<form title="`)
	escapeXMLAttr(&b, title)
	b.WriteString("\">\n")
	if errMsg = strings.TrimSpace(errMsg); errMsg != "" {
		b.WriteString(`  <status label="Build failed" state="fail"/>` + "\n")
		b.WriteString("  <text>")
		escapeXMLText(&b, errMsg)
		b.WriteString("</text>\n")
	}
	if specPath != "" {
		b.WriteString(`  <status label="Spec" state="ok">`)
		escapeXMLText(&b, specPath)
		b.WriteString("</status>\n")
	}
	summary = strings.TrimSpace(summary)
	if summary == "" {
		summary = "Designer reported DONE and is ready for sign-off."
	}
	b.WriteString("  <text>")
	escapeXMLText(&b, summary)
	b.WriteString("</text>\n")
	for _, img := range images {
		if len(img) == 0 {
			continue
		}
		b.WriteString(`  <image src="`)
		escapeXMLAttr(&b, img)
		b.WriteString(`" label="`)
		escapeXMLAttr(&b, img)
		b.WriteString("\"/>\n")
	}
	b.WriteString(`  <input id="note" label="Note for designer" placeholder="What to change if sending back" lines="3"/>` + "\n")
	b.WriteString(`  <button id="build">Build it</button>` + "\n")
	b.WriteString(`  <button id="send-back">Send back</button>` + "\n")
	b.WriteString("</form>")
	return b.String()
}

func escapeXMLAttr(b *strings.Builder, s string) {
	_ = xml.EscapeText(b, []byte(s))
}

func escapeXMLText(b *strings.Builder, s string) {
	_ = xml.EscapeText(b, []byte(s))
}

// StageHandoffBrief builds the task brief for the next stage in a chain,
// carrying the design spec path (when known), current branch diff stat, and
// the previous stage's final report.
func StageHandoffBrief(fromAgent, toAgent, specPath, lastReport, diffStat string, signedOff bool) string {
	var b strings.Builder
	if signedOff {
		fmt.Fprintf(&b, "Hand-off from %s (signed off by the user) to %s. Continue in this worktree and branch.\n", fromAgent, toAgent)
	} else {
		fmt.Fprintf(&b, "Hand-off from %s to %s. Continue in this worktree and branch.\n", fromAgent, toAgent)
	}
	if specPath != "" {
		fmt.Fprintf(&b, "\nDesign spec: %s\n", specPath)
	}
	if stat := strings.TrimSpace(diffStat); stat != "" {
		fmt.Fprintf(&b, "\nThe branch's changes against the default branch:\n%s\n", stat)
	}
	if rep := strings.TrimSpace(lastReport); rep != "" {
		fmt.Fprintf(&b, "\nPrevious stage (%s) final report:\n%s\n", fromAgent, rep)
	}
	return strings.TrimRight(b.String(), "\n")
}

// StageFixBrief builds the task brief when a reviewer returns a FIX verdict
// and hands back to the authoring stage with its findings.
func StageFixBrief(fromAgent, toAgent, specPath, findings, diffStat string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Review findings from %s (FIX verdict) handed back to %s. Address the findings below in this worktree and branch, verify with tests, and end with DONE.\n", fromAgent, toAgent)
	if specPath != "" {
		fmt.Fprintf(&b, "\nDesign spec: %s\n", specPath)
	}
	if stat := strings.TrimSpace(diffStat); stat != "" {
		fmt.Fprintf(&b, "\nThe branch's changes against the default branch:\n%s\n", stat)
	}
	if rep := strings.TrimSpace(findings); rep != "" {
		fmt.Fprintf(&b, "\nReviewer (%s) findings:\n%s\n", fromAgent, rep)
	}
	return strings.TrimRight(b.String(), "\n")
}
