package mdview

import "testing"

// TestCitations: a file link Codex writes shows the file's name and opens
// its path; in code, or without a path, it stays as written.
func TestCitations(t *testing.T) {
	for _, tc := range []struct{ src, text, link, path string }{
		{`:codex-file-citation{path="/mnt/data/a_b_c-2026.pdf" purpose="output"}`, "a_b_c-2026.pdf", "/mnt/data/a_b_c-2026.pdf", "/mnt/data/a_b_c-2026.pdf"},
		{`::codex-file-citation{purpose='path=x' path='/tmp/a*b* {1}.txt'}`, "a*b* {1}.txt", "/tmp/a*b* {1}.txt", "/tmp/a*b* {1}.txt"},
		{`:codex-file-citation{path=/tmp/50%25#1?.md}`, "50%25#1?.md", "/tmp/50%2525%231%3F.md", "/tmp/50%25#1?.md"},
		{`:codex-file-citation{path="C:\out\r.xlsx"}`, "r.xlsx", `C:\out\r.xlsx`, `C:\out\r.xlsx`},
		{`:codex-file-citation{path="https://example.com/r?a=1#b"}`, "https://example.com/r?a=1#b", "https://example.com/r?a=1#b", ""},
	} {
		b := ParseChat([]byte("Done: " + tc.src + " ok"))
		if len(b) != 1 || len(b[0].Spans) != 3 || b[0].Spans[1].Text != tc.text || b[0].Spans[1].Link != tc.link {
			t.Errorf("%s: %+v", tc.src, b)
			continue
		}
		if p, ok := FileLink(tc.link); ok != (tc.path != "") || p.Path != tc.path {
			t.Errorf("%s opens %q %v, want %q", tc.src, p.Path, ok, tc.path)
		}
	}
	for _, src := range []string{`:codex-file-citation{purpose="output"}`, "`:codex-file-citation{path=\"/a\"}`", `:codex-file-citation{path="/a"`} {
		for _, s := range ParseChat([]byte(src))[0].Spans {
			if s.Link != "" {
				t.Errorf("%s became a link", src)
			}
		}
	}
	if got := Heal(`See :codex-file-citation{path="/tmp/re`); got != "See" && got != "See " {
		t.Errorf("a link still being written shows as %q", got)
	}
}
