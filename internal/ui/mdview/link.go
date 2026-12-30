package mdview

import (
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/quanticstudios/pitwall/internal/ui/syntax"
)

// IsMarkdown reports whether path names a markdown file.
func IsMarkdown(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".md", ".markdown":
		return true
	}
	return false
}

var driveRoot = regexp.MustCompile(`^[A-Za-z]:[\\/]`)

// RemoteRooted accepts paths the daemon can resolve without a pane directory.
func RemoteRooted(p string) bool {
	return strings.HasPrefix(p, "/") || strings.HasPrefix(p, "~/") || driveRoot.MatchString(p)
}

func driveSlashes(p string) string {
	if driveRoot.MatchString(p) {
		return strings.ReplaceAll(p, `\`, "/")
	}
	return p
}

// File URLs put a slash before a drive or the remote home marker.
func fileURLPath(p string) string {
	if strings.HasPrefix(p, "/") && (driveRoot.MatchString(p[1:]) || strings.HasPrefix(p, "/~/")) {
		return p[1:]
	}
	return p
}

var lineSuffix = regexp.MustCompile(`(:\d+)+$`)

// LinkPath is the local markdown file link names, read from dir, and its
// #fragment. link is a path as a pane prints it (relative, absolute, ~/,
// with a :line suffix or not), a markdown link's destination, or a
// file:// URL. ok is false for anything else: a web URL, another
// scheme, a file that is not markdown.
func LinkPath(link, dir string) (path, frag string, ok bool) {
	p, frag, ok := MarkdownLink(link)
	if !ok {
		return "", "", false
	}
	return Resolve(p, dir), frag, true
}

// MarkdownLink is the markdown file link names, as written, and its
// #fragment: link is as LinkPath takes it, and a file:// URL gives its
// path. ok is false for anything else.
func MarkdownLink(link string) (path, frag string, ok bool) {
	p, ok := FileLink(link)
	if !ok || !IsMarkdown(p.Path) {
		return "", "", false
	}
	return p.Path, p.Frag, true
}

// Lines are lines From to To of a file, counted from 1; From is 0 for
// none.
type Lines struct{ From, To int }

// Place is a file a link names and where in it: its lines, or the heading
// Frag.
type Place struct {
	Path  string
	Frag  string
	Lines Lines
}

// Source reports whether p opens as numbered lines: any file but
// markdown, and markdown at a line, which the rendered page has none of.
func (p Place) Source() bool { return !IsMarkdown(p.Path) || p.Lines.From > 0 }

// From is p with its path read from dir. here is whether the file is on
// this machine: on another, ~/ stays for that one to resolve.
func (p Place) From(dir string, here bool) Place {
	p.Path = resolve(p.Path, dir, here)
	return p
}

// URL is p as a file URL, which FileLink reads back.
func (p Place) URL() string {
	u := escapeLine(FileURL(p.Path))
	switch l := p.Lines; {
	case l.From == 0 && p.Frag != "":
		return u + "#" + (&url.URL{Fragment: p.Frag}).EscapedFragment()
	case l.From == 0:
		return u
	case l.To > l.From:
		return u + "#L" + strconv.Itoa(l.From) + "-L" + strconv.Itoa(l.To)
	default:
		return u + "#L" + strconv.Itoa(l.From)
	}
}

var escapedColon = regexp.MustCompile(`(?i)%3a`)

// lineAnchor is a #fragment that names lines, as code hosts write them:
// L42, L42C7, L42-L60, L42-60.
var lineAnchor = regexp.MustCompile(`^L(\d+)(?:C\d+)?(?:-L?(\d+)(?:C\d+)?)?$`)

// FileLink is the file link names, as written, and where in it. link is a
// path as a pane or a reply prints it, with a :line, a :line:column or a
// #L42-L60 after it or not, or a file URL. ok is false for a web URL and
// other schemes.
func FileLink(link string) (p Place, ok bool) {
	path, frag := link, ""
	u, err := url.Parse(link)
	isURL := err == nil && len(u.Scheme) > 1 && !schemeIsFile(link)
	if isURL {
		if !strings.EqualFold(u.Scheme, "file") {
			return Place{}, false
		}
		path, frag = u.EscapedPath(), u.Fragment
	} else {
		// why: a folder may have a # in its name, a fragment has no slash.
		if i := strings.LastIndexByte(path, '#'); i >= 0 && !strings.Contains(path[i:], "/") {
			path, frag = path[:i], path[i+1:]
		}
		path, _, _ = strings.Cut(path, "?")
	}
	// why: an escaped colon is part of the name, as in report%3A10, and no path has a NUL.
	if un, err := url.PathUnescape(escapedColon.ReplaceAllString(path, "%00")); err == nil {
		path = un
	}
	if m := lineSuffix.FindString(path); m != "" {
		path = strings.TrimSuffix(path, m)
		first, _, _ := strings.Cut(m[1:], ":")
		p.Lines.From = lineNo(first)
	}
	path = strings.ReplaceAll(path, "\x00", ":")
	if isURL {
		path = fileURLPath(path)
	}
	if m := lineAnchor.FindStringSubmatch(frag); m != nil {
		p.Lines, frag = Lines{lineNo(m[1]), lineNo(m[2])}, ""
	}
	if path == "" {
		return Place{}, false
	}
	if l := &p.Lines; l.To < l.From {
		l.To = l.From
	}
	p.Path, p.Frag = path, frag
	return p, true
}

// lineNo is s as a line, 0 when it is not one.
func lineNo(s string) int {
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0
	}
	return n
}

// schemeIsFile reports whether what url.Parse reads as link's scheme is a
// file's name with a line after it: main.go:42, Makefile:7, but not
// tel:5551234.
func schemeIsFile(link string) bool {
	name := lineSuffix.ReplaceAllString(link, "")
	return name != link && !strings.Contains(name, ":") && (strings.Contains(name, ".") || syntax.KnownFile(name))
}

// openable reports whether a link may go to the OS opener: web, file and
// mail links only, as a pane's links.
func openable(link string) bool {
	scheme, _, ok := strings.Cut(link, ":")
	if !ok {
		return false
	}
	switch strings.ToLower(scheme) {
	case "http", "https", "file", "mailto":
		return true
	}
	return false
}

// FileURL is the file URL of absolute path p.
func FileURL(p string) string {
	p = driveSlashes(p)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return (&url.URL{Scheme: "file", Path: p}).String()
}
