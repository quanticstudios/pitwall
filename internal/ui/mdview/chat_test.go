package mdview

import "testing"

// A reply's lines stay lines in a chat; the reader joins them as markdown does.
func TestParseChatKeepsLines(t *testing.T) {
	src := []byte("1\n2\n3")
	text := func(bs []Block) string {
		var s string
		for _, sp := range bs[0].Spans {
			s += sp.Text
		}
		return s
	}
	if got := text(ParseChat(src)); got != "1\n2\n3" {
		t.Errorf("ParseChat: %q", got)
	}
	if got := text(Parse(src)); got != "1 2 3" {
		t.Errorf("Parse: %q", got)
	}
}

// A tag typed into a chat shows as typed; the reader still hides it.
func TestParseChatKeepsHTML(t *testing.T) {
	tag := `<script defer src="https://example.com/script.js" data-website-id="x"></script>`
	src := []byte(tag + "\n\nadd this script to the landing page, and `<b>` too: <b>bold</b>")
	var got []string
	for _, b := range ParseChat(src) {
		var s string
		for _, sp := range b.Spans {
			s += sp.Text
		}
		got = append(got, s)
	}
	if len(got) != 2 || got[0] != tag || got[1] != "add this script to the landing page, and <b> too: <b>bold</b>" {
		t.Errorf("ParseChat: %q", got)
	}
	for _, b := range Parse(src) {
		for _, sp := range b.Spans {
			if sp.Text == tag {
				t.Errorf("Parse kept the tag: %q", sp.Text)
			}
		}
	}
}
