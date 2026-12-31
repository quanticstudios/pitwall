package acp

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestRegistryList: the list is read once in a while, sorted and cleaned;
// a bad entry is left out alone, and a server that redirects, fails or
// sends too much answers an error.
func TestRegistryList(t *testing.T) {
	body, status, hits := `{"version":"1.0.0","agents":[
		{"id":"zed-agent","name":"Zed","version":"1.0.0","description":"Two\nlines \u202eevil\u0007","website":"http://example.com","repository":"https://example.com/z","license":"MIT","distribution":{"binary":{"linux-x86_64":{"archive":"https://example.com/a.tgz","cmd":"./a"}},"npx":{"package":"@zed/agent@1.0.0"}}},
		{"id":"amp","name":"amp","version":"2.0.0","description":"","website":"https://user:pw@example.com","distribution":{"uvx":{"package":7}}},
		{"id":"amp","name":"twice"},{"id":"../up","name":"bad id"},{"id":"typed","name":5},{"id":"nameless"}]}`, http.StatusOK, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits++; r.Header.Get("User-Agent") != "pitwall" {
			t.Errorf("User-Agent %q", r.Header.Get("User-Agent"))
		}
		w.Header().Set("Location", "/elsewhere")
		w.WriteHeader(status)
		w.Write([]byte(body))
	}))
	defer srv.Close()
	r := &Registry{URL: srv.URL}
	for range 2 {
		l, at, err := r.List(t.Context())
		if err != nil || at.IsZero() || len(l) != 2 || l[0].ID != "amp" || l[1].ID != "zed-agent" {
			t.Fatalf("%+v %v", l, err)
		}
		if z := l[1]; z.Description != "Two lines evil" || z.Website != "" || z.Repository != "https://example.com/z" ||
			len(z.Installs) != 2 || z.Installs[0] != (RegistryInstall{"npx", "@zed/agent@1.0.0"}) || z.Installs[1].Kind != "binary" {
			t.Fatalf("cleaned %+v", z)
		}
		if l[0].Website != "" || l[0].Installs[0] != (RegistryInstall{Kind: "uvx"}) {
			t.Fatalf("cleaned %+v", l[0])
		}
	}
	if hits != 1 {
		t.Fatalf("fetched %d times, want once", hits)
	}
	for name, set := range map[string]func(){
		"redirect":   func() { status = http.StatusFound },
		"error":      func() { status = http.StatusInternalServerError },
		"not a list": func() { status, body = http.StatusOK, `{"agents":"none"}` },
		"too large":  func() { status, body = http.StatusOK, strings.Repeat(" ", maxRegistryBytes)+`{"agents":[]}` },
	} {
		set()
		if l, _, err := (&Registry{URL: srv.URL}).List(t.Context()); err == nil {
			t.Errorf("%s: listed %v", name, l)
		}
	}
}
