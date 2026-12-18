package forge

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
)

// testLinearKey is built at run time: a literal trips secret scanning.
var testLinearKey = "lin_api_" + strings.Repeat("k", 40)

// linearServer answers like Linear's GraphQL endpoint: body for the key
// testLinearKey, Linear's authentication error for any other.
func linearServer(t *testing.T, body string) (*httptest.Server, *atomic.Int32) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var req struct{ Query string }
		data, _ := io.ReadAll(r.Body)
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" || json.Unmarshal(data, &req) != nil ||
			!strings.Contains(req.Query, "assignedIssues") || !strings.Contains(req.Query, "branchName") {
			http.Error(w, "bad request: "+string(data), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != testLinearKey {
			// The shape Linear documents for a bad key: a 400 with this error.
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"errors":[{"message":"Authentication required, not authenticated","extensions":{"type":"authentication error","code":"AUTHENTICATION_ERROR","statusCode":401,"userPresentableMessage":"You need to authenticate to access this operation."}}]}`)
			return
		}
		io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

// TestLinearIssues reads the key holder's assigned issues from a fake
// Linear: their identifier, branch name and description, in Linear's order.
func TestLinearIssues(t *testing.T) {
	srv, _ := linearServer(t, `{"data":{"viewer":{"assignedIssues":{"nodes":[
		{"identifier":"ENG-123","title":"Fix login redirect","description":"It loops.\n\nOn Safari.","url":"https://linear.app/example/issue/ENG-123/fix-login-redirect","branchName":"eng-123-fix-login-redirect","state":{"name":"In Progress"}},
		{"identifier":"ENG-7","title":"Dark theme","description":null,"url":"https://linear.app/example/issue/ENG-7/dark-theme","branchName":"","state":{"name":"Todo"}}
	]}}}}`)
	is, err := linearIssues(context.Background(), srv.URL, testLinearKey)
	if err != nil {
		t.Fatal(err)
	}
	want := []Issue{
		{Key: "ENG-123", Title: "Fix login redirect", URL: "https://linear.app/example/issue/ENG-123/fix-login-redirect", Body: "It loops.\n\nOn Safari.", Branch: "eng-123-fix-login-redirect", State: "In Progress"},
		{Key: "ENG-7", Title: "Dark theme", URL: "https://linear.app/example/issue/ENG-7/dark-theme", State: "Todo"},
	}
	if len(is) != len(want) || is[0] != want[0] || is[1] != want[1] {
		t.Fatalf("linearIssues = %+v, want %+v", is, want)
	}
	if got, want := is[0].Prompt(), "Linear issue ENG-123: Fix login redirect\nhttps://linear.app/example/issue/ENG-123/fix-login-redirect\n\nIt loops.\n\nOn Safari."; got != want {
		t.Errorf("Prompt = %q, want %q", got, want)
	}
	if is[0].Ref() != "ENG-123" || (Issue{Number: 42}).Ref() != "#42" {
		t.Errorf("Ref = %q, %q", is[0].Ref(), Issue{Number: 42}.Ref())
	}
}

// TestLinearIssuesEmpty: no assigned issues is an empty list, not an error.
func TestLinearIssuesEmpty(t *testing.T) {
	srv, _ := linearServer(t, `{"data":{"viewer":{"assignedIssues":{"nodes":[]}}}}`)
	if is, err := linearIssues(context.Background(), srv.URL, testLinearKey); err != nil || len(is) != 0 {
		t.Fatalf("linearIssues = %+v, %v", is, err)
	}
}

// TestLinearIssuesAuth: a key Linear refuses is ErrLinearAuth, whether it
// answers with its GraphQL error or a bare 401, and the error never holds
// the key. With no key nothing is asked.
func TestLinearIssuesAuth(t *testing.T) {
	srv, calls := linearServer(t, `{}`)
	bad := "lin_api_" + strings.Repeat("w", 40)
	_, err := linearIssues(context.Background(), srv.URL, bad)
	if !errors.Is(err, ErrLinearAuth) || strings.Contains(err.Error(), bad) {
		t.Errorf("a refused key: %v", err)
	}
	unauth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}))
	defer unauth.Close()
	if _, err := linearIssues(context.Background(), unauth.URL, bad); !errors.Is(err, ErrLinearAuth) {
		t.Errorf("a 401: %v", err)
	}
	before := calls.Load()
	if _, err := linearIssues(context.Background(), srv.URL, ""); !errors.Is(err, ErrNoLinear) || calls.Load() != before {
		t.Errorf("no key: %v, %d requests", err, calls.Load()-before)
	}
	t.Setenv("LINEAR_API_KEY", "")
	if _, err := LinearIssues(context.Background()); !errors.Is(err, ErrNoLinear) {
		t.Errorf("LINEAR_API_KEY unset: %v", err)
	}
}

// TestLinearIssuesErrors: another GraphQL error, a server error or a body
// that is not JSON fails with Linear's message, never a list.
func TestLinearIssuesErrors(t *testing.T) {
	for name, h := range map[string]http.HandlerFunc{
		"graphql": func(w http.ResponseWriter, r *http.Request) {
			io.WriteString(w, `{"errors":[{"message":"Query too complex"}]}`)
		},
		"500":  func(w http.ResponseWriter, r *http.Request) { http.Error(w, "oops", http.StatusInternalServerError) },
		"html": func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "<html>") },
	} {
		srv := httptest.NewServer(h)
		is, err := linearIssues(context.Background(), srv.URL, testLinearKey)
		srv.Close()
		if err == nil || errors.Is(err, ErrLinearAuth) || is != nil {
			t.Errorf("%s: %+v, %v", name, is, err)
		}
		if name == "graphql" && !strings.Contains(err.Error(), "Query too complex") {
			t.Errorf("graphql error says %q", err)
		}
	}
}

// TestIssuesGHAuthAndEmpty: a logged-out gh is ErrNoGH, and a repository
// with no open issues an empty list.
func TestIssuesGHAuthAndEmpty(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake gh is a shell script")
	}
	for _, tc := range []struct {
		script string
		n      int
		err    error
	}{
		{"echo 'To get started with GitHub CLI, please run:  gh auth login' >&2; exit 4", 0, ErrNoGH},
		{"echo '[]'", 0, nil},
	} {
		bin := t.TempDir()
		if err := os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\n"+tc.script+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
		is, err := Issues(context.Background(), t.TempDir())
		if len(is) != tc.n || !errors.Is(err, tc.err) && err != tc.err {
			t.Errorf("gh %q: %+v, %v", tc.script, is, err)
		}
	}
}
