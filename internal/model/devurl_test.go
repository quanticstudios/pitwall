package model

import (
	"strings"
	"testing"
)

func TestDevURL(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"Fix/Login", "fix-login"}, {"..Web__App--", "web-app"}, {"☃", "worktree"},
		{strings.Repeat("a", 80), strings.Repeat("a", 63)}, {"A.B C", "a-b-c"},
	} {
		if got := dnsLabel(tc.in); got != tc.want {
			t.Errorf("dnsLabel(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	w := Workspace{Branch: "fix/login", Path: "/srv/Web App/.worktrees/fix-login", WorktreeRoot: "/srv/Web App", Ports: PortBlock{3010, 3019}}
	if got := w.DevURL(7778); got != "http://fix-login.web-app.localhost:7778" {
		t.Fatal(got)
	}
	if w.DevURL(0) != "" {
		t.Fatal("disabled proxy has a URL")
	}
	w.Ports = PortBlock{}
	if w.DevURL(7778) != "" {
		t.Fatal("plain tab has a URL")
	}
}

func TestDevURLSurvivesBranchChanges(t *testing.T) {
	w := Workspace{Path: "/srv/web-app/.worktrees/worker-3", Branch: "worker-3", WorktreeRoot: "/srv/web-app", Ports: PortBlock{3010, 3019}}
	want := w.DevURL(7778)
	for _, branch := range []string{"fix/login", "", "main"} {
		w.Branch = branch
		if got := w.DevURL(7778); got != want {
			t.Fatalf("branch %q: URL %q, want %q", branch, got, want)
		}
	}
}

func TestHostPortDevURL(t *testing.T) {
	if got := HostPortDevHost("box", 5173); got != "p5173.box.host.localhost" {
		t.Fatalf("HostPortDevHost(box, 5173) = %q", got)
	}
	// Distinct host names that sanitize to the same prefix get distinct labels.
	a, b, c := HostPortDevHost("dev-box", 5173), HostPortDevHost("dev.box", 5173), HostPortDevHost("dev_box", 5173)
	if a != "p5173.dev-box.host.localhost" || a == b || a == c || b == c {
		t.Fatalf("host labels collided: dev-box=%q dev.box=%q dev_box=%q", a, b, c)
	}
	u := HostPortDevURL("me@Box.Example", 3000, 7778)
	if !strings.HasPrefix(u, "http://p3000.me-box-example-") || !strings.HasSuffix(u, ".host.localhost:7778") {
		t.Fatalf("HostPortDevURL = %q", u)
	}
	if len(HostDevLabel(strings.Repeat("A.", 40))) > 63 {
		t.Fatalf("long host label exceeded 63 bytes: %q", HostDevLabel(strings.Repeat("A.", 40)))
	}
	if HostPortDevURL("", 3000, 7778) != "" || HostPortDevURL("box", 0, 7778) != "" || HostPortDevURL("box", 65536, 7778) != "" || HostPortDevURL("box", 3000, 0) != "" {
		t.Fatal("invalid inputs produced a URL")
	}
}
