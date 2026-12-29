package proto

import (
	"strings"
	"testing"
)

// Only whole http and https URLs within the limit pass, and a refusal
// never repeats the URL, which can hold a login code.
func TestCheckPageURL(t *testing.T) {
	for _, good := range []string{
		"https://example.com/login?code=1&state=a%20b#top",
		"http://localhost:5173",
		"HTTP://127.0.0.1:3000/",
		"https://example.com/" + strings.Repeat("a", MaxPageURL-len("https://example.com/")),
		"https://example.com/\u202egpj.exe", // the dialog spells it out
	} {
		if err := CheckPageURL(good); err != nil {
			t.Errorf("%.60q: %v", good, err)
		}
	}
	const code = "hunter2"
	for _, bad := range []string{
		"", "-a" + code, "--help", code, "/etc/" + code, "file:///etc/" + code, "javascript:" + code, "mailto:" + code + "@example.com",
		"data:text/html," + code, "ssh://" + code, "https://", "https:" + code, "https:///" + code, "https://:443/" + code,
		"https://example.com/\n" + code, "https://example.com/\x1b]0;" + code, "https://example.com/ " + code, "https://example.com/%zz" + code,
		"https://example.com\\@" + code, "https://example.com/\xff" + code,
		"https://example.com/" + code + strings.Repeat("a", MaxPageURL),
	} {
		err := CheckPageURL(bad)
		if err == nil {
			t.Errorf("%.60q passes", bad)
		} else if strings.Contains(err.Error(), code) {
			t.Errorf("%.60q: the error repeats the URL: %v", bad, err)
		}
	}
}
