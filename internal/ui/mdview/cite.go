package mdview

import (
	"path"
	"regexp"
	"strings"

	"github.com/yuin/goldmark/ast"
	gparser "github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
)

const citeAttr = `([\w-]+)=(?:"([^"\n]*)"|'([^'\n]*)'|([^\s"'{}]+))`

var (
	citeRe     = regexp.MustCompile(`^:{1,3}codex-file-citation\{\s*(?:` + citeAttr + `\s*)+\}`)
	citeAttrRe = regexp.MustCompile(citeAttr)
	// citeOpen is a citation still being written, at the end of the text.
	citeOpen = regexp.MustCompile(`:{1,3}codex-file-citation(?:\{[^}\n]*)?$`)
	// why: a cited path is literal, a link's destination is decoded.
	citeEscape = strings.NewReplacer("%", "%25", "#", "%23", "?", "%3F")
)

// citations reads the file links Codex writes in a reply,
// :codex-file-citation{path="/tmp/report.pdf" purpose="output"}, as links
// that show the file's name.
type citations struct{}

func (citations) Trigger() []byte { return []byte{':'} }

func (citations) Parse(_ ast.Node, block text.Reader, _ gparser.Context) ast.Node {
	line, _ := block.PeekLine()
	raw := citeRe.Find(line)
	for _, m := range citeAttrRe.FindAllSubmatch(raw, -1) {
		dest := string(m[2]) + string(m[3]) + string(m[4])
		if string(m[1]) != "path" || dest == "" {
			continue
		}
		block.Advance(len(raw))
		name := path.Base(strings.ReplaceAll(dest, `\`, "/"))
		if web := strings.HasPrefix(dest, "https://") || strings.HasPrefix(dest, "http://"); web {
			name = dest
		} else {
			dest = citeEscape.Replace(dest)
		}
		link := ast.NewLink()
		link.Destination = []byte(dest)
		link.AppendChild(link, ast.NewString([]byte(name)))
		return link
	}
	return nil
}
