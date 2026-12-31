package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/quanticstudios/pitwall/internal/session"
)

func TestParseRequest(t *testing.T) {
	r, command, err := parseRequest([]string{"secret", "API_KEY", "--title", "Key", "--file", "--", "sh", "-c", "run it", "--", "x"})
	if err != nil || r.Kind != session.AskSecret || r.Name != "API_KEY" || r.Delivery != "file" || r.Command != "sh -c 'run it' -- x" || len(command) != 5 {
		t.Fatalf("%+v %q %v", r, command, err)
	}
	for _, bad := range []string{"", "secret", "secret K --title T", "secret --title T -- true", "link", "link x --title T", "link --title T -- true", "link --title T --file", "secret A=B --title T -- true", "wish --title T"} {
		if _, _, err := parseRequest(strings.Fields(bad)); err == nil {
			t.Errorf("%q was taken", bad)
		}
	}
}

// TestMask: a secret split over writes, on its own line of a longer one,
// or twice in a row never comes out, and other text does at once.
func TestMask(t *testing.T) {
	key := "-----BEGIN KEY-----\nabcdefghijkl\nxyz\n-----END KEY-----\n"
	for _, c := range []struct{ value, in, want string }{
		{"hunter2", "a hunter2 b hunter2hunter2", "a [secret] b [secret][secret]"},
		{"hunter2", "hunter1 hunte", "hunter1 hunte"},
		{"aab", "aaab", "a[secret]"},
		{"hunter2\n", "got hunter2.", "got [secret]."},
		{key, "x" + key + "y", "x[secret]y"},
		{key, "one abcdefghijkl two", "one [secret] two"},
	} {
		for size := 1; size <= len(c.in); size++ {
			var out bytes.Buffer
			m := newMask(&out, c.value)
			for in := c.in; in != ""; {
				n := min(size, len(in))
				m.Write([]byte(in[:n]))
				in = in[n:]
			}
			m.flush()
			if out.String() != c.want {
				t.Fatalf("%q in writes of %d: %q, want %q", c.in, size, out.String(), c.want)
			}
		}
	}
	// A line masked on its own must not end the match of the whole secret.
	for _, c := range []struct{ value, in, want string }{
		{"abcdefgh\nxyz", "abcdefgh\nxyz", "[secret]"},
		{"abcdefgh\nxyz", "a abcdefgh\nxyz b abcdefgh c", "a [secret] b [secret] c"},
		{key, key, "[secret]"},
	} {
		for i := range len(c.in) + 1 {
			for j := i; j <= len(c.in); j++ {
				var out bytes.Buffer
				m := newMask(&out, c.value)
				for _, part := range []string{c.in[:i], c.in[i:j], c.in[j:]} {
					m.Write([]byte(part))
				}
				m.flush()
				if out.String() != c.want {
					t.Fatalf("%q cut at %d and %d: %q, want %q", c.in, i, j, out.String(), c.want)
				}
			}
		}
	}
	var out bytes.Buffer
	newMask(&out, "hunter2").Write([]byte("working on h"))
	if out.String() != "working on " {
		t.Fatalf("held back %q", out.String())
	}
}
