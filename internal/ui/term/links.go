package term

import (
	"bytes"
	"image"
	"regexp"
	"strings"

	"github.com/quanticstudios/pitwall/internal/ui/syntax"
	"github.com/quanticstudios/pitwall/internal/vt"
)

// link is a clickable run of cells [x0,x1) on one row. A link a soft wrap
// splits is one link on each of its rows, with the same at and last.
type link struct {
	x0, x1 int
	url    string      // what opens: the OSC 8 target, or the text with https:// before a bare www.
	osc    bool        // set by the program with OSC 8, not found in the text
	at     image.Point // the link's first cell in the grid
	last   int         // the row of its last cell
	path   bool        // a file's path other than markdown, found only under the pointer
}

// urlStart finds where a text URL may begin. Matches only start the scan;
// urlEnd decides where each URL stops.
var urlStart = regexp.MustCompile(`(?i)\b(?:https?://|file://|www\.)`)

const fileLocation = `(?:#L\d+(?:C\d+)?(?:-L?\d+(?:C\d+)?)?|(?::\d+){1,2})?`

// mdPath is a path to a markdown file as programs print one: relative,
// absolute, from ~ or from a Windows drive (C:\ or C:/), with / or \
// between folders, with an optional line or range.
var mdPath = regexp.MustCompile(`(?i)(?:[a-z]:|~|\.{1,2})?[/\\]?[\w.@%+~-]+(?:[/\\][\w.@%+~-]+)*\.(?:md|markdown)` + fileLocation)

// filePath is a path to any other file as programs print one, with a
// :line, a :line:col or a #L42-L60 after it or not. isFilePath says which
// matches name a file.
var filePath = regexp.MustCompile(`(?:[A-Za-z]:|~|\.{1,2})?[/\\]?[\w.@%+~()\[\]-]+(?:[/\\][\w.@%+~()\[\]-]+)*` + fileLocation)

// fileExt is a name's extension as source and text files have.
var fileExt = regexp.MustCompile(`\.[A-Za-z][A-Za-z0-9]{0,9}$`)

// Explicit paths can lack an extension. Require more evidence for bare
// names and relative paths to exclude example.com, origin/main and and/or.
func isFilePath(s string) bool {
	name, _, _ := strings.Cut(s, "#")
	name = lineSuffix.ReplaceAllString(name, "")
	if syntax.KnownFile(name) || explicitPath.MatchString(name) {
		return true
	}
	folder := strings.ContainsAny(name, `/\`)
	line := name != s
	return folder && line || (folder || line) && fileExt.MatchString(name)
}

var explicitPath = regexp.MustCompile(`^(?:[A-Za-z]:|~|\.{1,2})?[/\\]`)
var lineSuffix = regexp.MustCompile(`(:\d+)+$`)

// urlChar is what a text URL may contain: printable ASCII but quotes, angle
// brackets and backticks. Anything else, box drawing included, ends it.
func urlChar(c byte) bool {
	return c > ' ' && c < 0x7f && !strings.ContainsRune("\"<>`", rune(c))
}

// trimURL drops trailing punctuation that ends the sentence around a URL
// rather than the URL: a closing bracket stays only while it has a partner,
// as in Wikipedia's Foo_(bar), and a quote only when it pairs with another.
func trimURL(u string) string {
	for len(u) > 0 {
		switch c := u[len(u)-1]; c {
		case '.', ',', ':', ';', '!', '?':
		case ')', ']', '}':
			open := map[byte]byte{')': '(', ']': '[', '}': '{'}[c]
			if strings.Count(u, string(open)) >= strings.Count(u, string(c)) {
				return u
			}
		case '\'':
			if strings.Count(u, "'")%2 == 0 {
				return u
			}
		default:
			return u
		}
		u = u[:len(u)-1]
	}
	return u
}

// openable reports whether a link may be handed to the OS opener: web,
// file and mail links only, never javascript: or a custom scheme that
// starts an app.
func openable(u string) bool {
	scheme, _, ok := strings.Cut(u, ":")
	if !ok {
		return false
	}
	switch strings.ToLower(scheme) {
	case "http", "https", "file", "mailto":
		return true
	}
	return false
}

// rowLinks appends the links on one row to dst: OSC 8 runs first, then URLs
// found in the text between them. buf is scratch space; both are returned
// for reuse.
func rowLinks(dst []link, buf []byte, cells []vt.Cell) ([]link, []byte) {
	dst = oscLinks(dst, cells)

	buf = rowText(buf[:0], cells)
	// Most rows have no link: look before copying the row to a string.
	// why: urlStart and mdPath ignore case, so the look must too ("Www.", ".Md").
	url := bytes.Contains(buf, []byte("://"))
	md := false
	// "www." and ".md" both hold a dot: look only around the dots, which
	// IndexByte finds far faster than a byte-by-byte search.
	for i := 0; !(url && md); i++ {
		j := bytes.IndexByte(buf[i:], '.')
		if j < 0 {
			break
		}
		i += j
		url = url || i >= 3 && hasFold(buf[i-3:], "www")
		md = md || hasFold(buf[i:], ".md") || hasFold(buf[i:], ".markdown")
	}
	if !url && !md {
		return dst, buf
	}
	s := string(buf)
	if url {
		dst = textURLs(dst, s)
	}
	if md {
		dst = mdPaths(dst, s)
	}
	return dst, buf
}

// rowText appends cells as text to buf with one byte per column: wide and
// non-ASCII cells and OSC 8 cells become a byte no URL contains, so a byte
// offset is a column.
func rowText(buf []byte, cells []vt.Cell) []byte {
	for _, c := range cells {
		b := byte(0)
		if len(c.Content) == 1 && c.Link == "" {
			b = c.Content[0]
		}
		buf = append(buf, b)
	}
	return buf
}

// oscLinks appends the OSC 8 runs on one row to dst.
func oscLinks(dst []link, cells []vt.Cell) []link {
	for x := 0; x < len(cells); {
		u := cells[x].Link
		if u == "" {
			x++
			continue
		}
		k := x + 1
		for k < len(cells) && (cells[k].Link == u || cells[k].Width == 0 && cells[k].Content == "") {
			k++
		}
		if openable(u) {
			dst = append(dst, link{x0: x, x1: k, url: u, osc: true})
		}
		x = k
	}
	return dst
}

// mdPaths appends the markdown paths in s that no link in dst covers.
// The link's url is the path as printed; the window resolves it from the
// pane's folder.
func mdPaths(dst []link, s string) []link {
	n := len(dst)
next:
	for _, m := range mdPath.FindAllStringIndex(s, -1) {
		if m[0] > 0 && (urlChar(s[m[0]-1]) && !strings.ContainsRune("([{'", rune(s[m[0]-1]))) {
			continue // part of a longer word, such as a URL's path
		}
		if m[1] < len(s) && (s[m[1]] == '/' || s[m[1]] == '\\' || wordByte(s[m[1]])) {
			continue // foo.md/bar, foo.mdx
		}
		for _, l := range dst[:n] {
			if m[0] < l.x1 && m[1] > l.x0 {
				continue next
			}
		}
		dst = append(dst, link{x0: m[0], x1: m[1], url: s[m[0]:m[1]]})
	}
	return dst
}

// textURLs appends the URLs in the text s.
func textURLs(dst []link, s string) []link {
	for _, m := range urlStart.FindAllStringIndex(s, -1) {
		if n := len(dst); n > 0 && !dst[n-1].osc && m[0] < dst[n-1].x1 {
			continue // inside the previous URL
		}
		end := m[1]
		for end < len(s) && urlChar(s[end]) {
			end++
		}
		u := trimURL(s[m[0]:end])
		if len(u) <= m[1]-m[0] {
			continue // the prefix alone
		}
		target := u
		if strings.EqualFold(u[:4], "www.") {
			target = "https://" + u
		}
		dst = append(dst, link{x0: m[0], x1: m[0] + len(u), url: target})
	}
	return dst
}

// lineRows is the rows lineLinks reads for row y: up to hintsWrapRows of
// the wrapped line on each side.
func lineRows(g *vt.Grid, y int) (y0, y1 int) {
	y0, y1 = y, y
	for y0 > 0 && y-y0 < hintsWrapRows && wrapsAt(g, y0-1) {
		y0--
	}
	for y1-y < hintsWrapRows && wrapsAt(g, y1) {
		y1++
	}
	return y0, y1
}

// lineLinks appends the links on row y of g to dst, found in the line the
// row is part of: joined with the rows it soft-wraps from and into, up to
// hintsWrapRows each way, so a URL a wrap splits opens whole.
func (v *View) lineLinks(dst []link, g *vt.Grid, y int) []link {
	y0, y1 := lineRows(g, y)
	// Every row of a short wrapped line scans the same rows: drawRows
	// keeps the scan for the frame instead of redoing it per row.
	if !v.lkKeep || y0 != v.lkY0 || y1 != v.lkY1 {
		v.lineLk, v.linkBuf = rowLinks(v.lineLk[:0], v.linkBuf, g.Cells[y0*g.Cols:(y1+1)*g.Cols])
		v.lkY0, v.lkY1 = y0, y1
	}
	off := (y - y0) * g.Cols
	for _, l := range v.lineLk {
		if l.x1 <= off || l.x0 >= off+g.Cols {
			continue
		}
		l.at, l.last = image.Pt(l.x0%g.Cols, y0+l.x0/g.Cols), y0+(l.x1-1)/g.Cols
		l.x0, l.x1 = max(l.x0-off, 0), min(l.x1-off, g.Cols)
		dst = append(dst, l)
	}
	return dst
}

// linkAt is the link under cell p of g.
func (v *View) linkAt(g *vt.Grid, p image.Point) (link, bool) {
	if p.Y < 0 || p.Y >= g.Rows || p.X < 0 || p.X >= g.Cols {
		return link{}, false
	}
	v.links = v.lineLinks(v.links[:0], g, p.Y)
	for _, l := range v.links {
		if p.X >= l.x0 && p.X < l.x1 {
			return l, true
		}
	}
	return v.pathAt(g, p)
}

// pathAt is the file path under cell p of g, in the line its row is part
// of. Only the pointer asks for one, so rows draw no slower for it.
func (v *View) pathAt(g *vt.Grid, p image.Point) (link, bool) {
	y0, y1 := lineRows(g, p.Y)
	cells := g.Cells[y0*g.Cols : (y1+1)*g.Cols]
	v.linkBuf = rowText(v.linkBuf[:0], cells)
	s, at := string(v.linkBuf), (p.Y-y0)*g.Cols+p.X
	for _, m := range filePath.FindAllStringIndex(s, -1) {
		if at < m[0] || at >= m[1] {
			continue
		}
		if m[0] > 0 && urlChar(s[m[0]-1]) && !strings.ContainsRune("([{'=:,", rune(s[m[0]-1])) {
			break // part of a longer word, such as a URL
		}
		// why: app/[id]/page.tsx holds brackets, but (main.go:12) and
		// [main.go] are in them.
		t := trimURL(s[m[0]:m[1]])
		if k := strings.IndexAny(t, ")]"); t != "" && strings.IndexByte("([", t[0]) >= 0 && (k < 0 || k == len(t)-1) {
			t, m[0] = strings.TrimRight(t[1:], ")]"), m[0]+1
		}
		m[1] = m[0] + len(t)
		if at < m[0] || at >= m[1] || !isFilePath(t) {
			break
		}
		if m[1]+2 < len(s) && s[m[1]:m[1]+3] == "://" {
			break
		}
		l := link{url: t, path: true, at: image.Pt(m[0]%g.Cols, y0+m[0]/g.Cols), last: y0 + (m[1]-1)/g.Cols}
		return l.onRow(p.Y, g.Cols), true
	}
	return link{}, false
}

func (l link) spansRow(y int) bool { return y >= l.at.Y && y <= l.last }

// onRow is path l's part of row y, between its first cell and its last.
func (l link) onRow(y, cols int) link {
	n := len(l.url) // a byte is a cell
	from := l.at.Y*cols + l.at.X
	l.x0, l.x1 = max(from-y*cols, 0), min(from+n-y*cols, cols)
	return l
}

// hovered reports whether l is drawn as the link under the pointer: all
// cells of the same OSC 8 target, or the one text URL under it on every row
// it wraps over.
func (v *View) hovered(l link) bool {
	h := v.hover
	if !v.hoverOn || l.osc != h.osc {
		return false
	}
	if l.osc {
		return l.url == h.url
	}
	return l.at == h.at
}

// hasFold reports whether b starts with sub, ASCII case ignored; sub is
// lower case.
func hasFold(b []byte, sub string) bool {
	if len(b) < len(sub) {
		return false
	}
	for j := range len(sub) {
		if b[j]|0x20 != sub[j] { // sub's bytes are letters and '.', which |0x20 keeps
			return false
		}
	}
	return true
}
