package mdview

import (
	"net/url"
	"path"
	"regexp"
	"strings"

	"github.com/yuin/goldmark/ast"
	gparser "github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
)

// A cited path is literal, so a quoted value first reads without escapes, as
// in path="C:\out\", and only then with them, as Codex reads one.
var (
	citeRes = []*regexp.Regexp{
		regexp.MustCompile(`^:{1,3}codex-file-citation\{\s*(?:` + citePlain + `\s*)+\}`),
		regexp.MustCompile(`^:{1,3}codex-file-citation\{\s*(?:` + citeEscaped + `\s*)+\}`),
	}
	citeAttrRes = []*regexp.Regexp{regexp.MustCompile(citePlain), regexp.MustCompile(citeEscaped)}
	// citeOpen is a citation still being written, at the end of the text.
	citeOpen = regexp.MustCompile(`:{1,3}codex-file-citation(?:\{[^}\n]*)?$`)
	webLink  = regexp.MustCompile(`(?i)^https?://`)

	citeUnescape = strings.NewReplacer(`\\`, `\`, `\"`, `"`, `\'`, `'`)
	// why: a link's destination is decoded.
	citeEscape = strings.NewReplacer("%", "%25", "#", "%23", "?", "%3F")
)

const (
	citePlain   = `([\w-]+)=(?:"([^"\n]*)"|'([^'\n]*)'|([^\s"'{}]+))`
	citeEscaped = `([\w-]+)=(?:"((?:[^"\\\n]|\\[^\n])*)"|'((?:[^'\\\n]|\\[^\n])*)'|([^\s"'{}]+))`
)

// citation is a file link Codex wrote in a reply,
// :codex-file-citation{path="/tmp/report.pdf" purpose="output"}. It is not an
// ast.Link, which would break a link around it.
type citation struct {
	ast.BaseInline
	raw, name, dest string
}

var kindCitation = ast.NewNodeKind("CodexCitation")

func (*citation) Kind() ast.NodeKind              { return kindCitation }
func (c *citation) Dump(source []byte, level int) { ast.DumpHelper(c, source, level, nil, nil) }

// citations reads them in a chat's markdown.
type citations struct{}

func (citations) Trigger() []byte { return []byte{':'} }

func (citations) Parse(_ ast.Node, block text.Reader, _ gparser.Context) ast.Node {
	if before := block.PrecendingCharacter(); before == ':' || before == '=' {
		return nil // four colons, or inside another directive
	}
	line, _ := block.PeekLine()
	for i, re := range citeRes {
		raw := re.Find(line)
		for _, m := range citeAttrRes[i].FindAllSubmatch(raw, -1) {
			dest := string(m[2]) + string(m[3]) + string(m[4])
			if string(m[1]) != "path" || dest == "" {
				continue
			}
			if i == 1 {
				dest = citeUnescape.Replace(dest)
			}
			block.Advance(len(raw))
			c := &citation{raw: string(raw), name: dest, dest: dest}
			if !webLink.MatchString(dest) {
				if u, err := url.Parse(strings.NewReplacer("#", "%23", "?", "%3F").Replace(dest)); err == nil && strings.EqualFold(u.Scheme, "file") {
					dest = fileURLPath(u.Path)
				}
				c.name = path.Base(strings.ReplaceAll(dest, `\`, "/"))
				c.dest = escapeLine(citeEscape.Replace(dest))
			}
			return c
		}
	}
	return nil
}

// escapeLine is escaped path p with the :10 of a file named report:10
// escaped too, which would read as a line.
func escapeLine(p string) string {
	m := lineSuffix.FindString(p)
	return strings.TrimSuffix(p, m) + strings.ReplaceAll(m, ":", "%3A")
}

// healCitation drops a citation still being written at the end of tail,
// unless it is or may be in code. open is what tail's markers leave open before it.
func healCitation(tail string, open func(string) []string) string {
	at := citeOpen.FindStringIndex(tail)
	if at == nil || strings.Contains(tail[:at[0]], "```") || strings.Contains(tail[:at[0]], "~~~") {
		return tail
	}
	line := tail[strings.LastIndexByte(tail[:at[0]], '\n')+1 : at[0]]
	if strings.HasPrefix(line, "    ") || strings.HasPrefix(line, "\t") {
		return tail // may be indented code
	}
	for _, tok := range open(tail[:at[0]]) {
		if tok[0] == '`' {
			return tail
		}
	}
	return tail[:at[0]]
}
