package mdview

import (
	"strings"
	"testing"
)

// TestCitations: a file link Codex writes in a reply shows the file's name
// and opens its path, read literally.
func TestCitations(t *testing.T) {
	for _, tc := range []struct{ src, text, path string }{
		{`:codex-file-citation{path="/mnt/data/a_b_c-2026.pdf" purpose="output"}`, "a_b_c-2026.pdf", "/mnt/data/a_b_c-2026.pdf"},
		{`::codex-file-citation{purpose='path=x' path='/tmp/a*b* {1}.txt'}`, "a*b* {1}.txt", "/tmp/a*b* {1}.txt"},
		{`:codex-file-citation{path=/tmp/50%25#1?.md}`, "50%25#1?.md", "/tmp/50%25#1?.md"},
		{`:codex-file-citation{path="/tmp/report:10"}`, "report:10", "/tmp/report:10"},
		{`:codex-file-citation{path="file:///tmp/a b:10"}`, "a b:10", "/tmp/a b:10"},
		{`:codex-file-citation{path="file:///tmp/a%20b?c#d"}`, "a b?c#d", "/tmp/a b?c#d"},
		{`:codex-file-citation{path="C:\out\r.xlsx"}`, "r.xlsx", `C:\out\r.xlsx`},
		{`:codex-file-citation{path="C:\out\" purpose="output"}`, "out", `C:\out\`},
		{`:codex-file-citation{path="/tmp/a\"b"}`, `a"b`, `/tmp/a"b`},
		{`:codex-file-citation{path="HTTPS://example.com/r?a=1#b"}`, "HTTPS://example.com/r?a=1#b", ""},
	} {
		b := ParseChat([]byte("Done: " + tc.src + " ok"))
		if len(b) != 1 || len(b[0].Spans) != 3 || b[0].Spans[1].Text != tc.text {
			t.Errorf("%s: %+v", tc.src, b)
			continue
		}
		link := b[0].Spans[1].Link
		p, ok := FileLink(link)
		if ok != (tc.path != "") || p.Path != tc.path || p.Lines.From != 0 {
			t.Errorf("%s: link %q opens %+v %v, want %q", tc.src, link, p, ok, tc.path)
		}
		if ok && strings.HasPrefix(p.Path, "/") {
			if again, _ := FileLink(p.URL()); again != p {
				t.Errorf("%s: its URL %q opens %+v", tc.src, p.URL(), again)
			}
		}
	}
	for _, link := range []string{"file:///a/main.go:42", "/a/main.go:42", "/a/main.go:%34%32", "file:///a/main.go:%34%32"} {
		if p, _ := FileLink(link); p.Path != "/a/main.go" || p.Lines.From != 42 {
			t.Errorf("%s: %+v", link, p)
		}
	}
}

// TestCitationsLiteral: in code, inside another directive, malformed, or in
// a document, a citation stays as written; a link around one keeps its own
// destination.
func TestCitationsLiteral(t *testing.T) {
	const cite = `:codex-file-citation{path="/a"}`
	for _, src := range []string{`:codex-file-citation{purpose="output"}`, "`" + cite + "`", `:codex-file-citation{path="/a"`, "::::codex-file-citation{path=/a}", ":artifact{path=:codex-file-citation{path=/a}}"} {
		for _, s := range ParseChat([]byte(src))[0].Spans {
			if s.Link != "" {
				t.Errorf("%s became a link to %s", src, s.Link)
			}
		}
	}
	if s := Parse([]byte(cite))[0].Spans; len(s) != 1 || s[0].Text != cite || s[0].Link != "" {
		t.Errorf("in a document: %+v", s)
	}
	if s := ParseChat([]byte("[" + cite + "](https://example.com)"))[0].Spans; len(s) != 1 || s[0].Text != cite || s[0].Link != "https://example.com" {
		t.Errorf("in a link: %+v", s)
	}
}

// TestHealCitation: a citation still being written is hidden, one in code
// is not.
func TestHealCitation(t *testing.T) {
	for src, want := range map[string]string{
		`See :codex-file-citation{path="/tmp/re`:         "See",
		"See `foo` :codex-file-citation{path=":           "See `foo`",
		"    :codex-file-citation{path=":                 "    :codex-file-citation{path=",
		"See **this** :codex-file-citation":              "See **this**",
		"Use `:codex-file-citation{path` here":           "Use `:codex-file-citation{path` here",
		"> ```\n> :codex-file-citation{path":             "> ```\n> :codex-file-citation{path",
		"```\n:codex-file-citation{path":                 "```\n:codex-file-citation{path",
		`Done :codex-file-citation{path="/a"} and more.`: `Done :codex-file-citation{path="/a"} and more.`,
	} {
		if got := Heal(src); got != want && !(strings.HasPrefix(src, "> ") && strings.HasPrefix(got, src)) {
			t.Errorf("Heal(%q) = %q, want %q", src, got, want)
		}
	}
}
