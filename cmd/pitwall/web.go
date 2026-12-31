package main

import (
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/web"
)

const webUsage = `usage:
  pitwall web open             open the web client ([web] bundle) in your default browser
  pitwall web token --rotate   give web clients a new token; connected ones stay, new ones need it
  pitwall web token --grant git.write
                               add a second token to web.json that may also commit, push and open
                               pull requests; --revoke git.write takes it away
  pitwall web token --grant fleet.act
                               add another token to web.json that may also answer workers, start,
                               move and remove queued tasks, and respawn a worker as another
                               preset; --revoke fleet.act takes it away
  pitwall web token --grant ignored.files
                               add a token that, with git.write's, may add files to a repo it clones;
                               --revoke takes it away
  pitwall web token --grant accounts.write
                               add a token that may add and remove named accounts;
                               --revoke takes it away
  pitwall web token --grant agent.requests
                               add a token that may answer what a chat's agent asks for with
                               pitwall request, secrets included; --revoke takes it away
Turn the web listener on with [web] enabled = true in config.toml; see
docs/web-protocol.md.
`

// runWeb is `pitwall web <cmd>`; it returns the exit status.
func runWeb(args []string, stdout, stderr io.Writer) int {
	switch {
	case len(args) == 1 && args[0] == "open":
		return webOpen(stdout, stderr)
	case len(args) == 2 && args[0] == "token" && args[1] == "--rotate":
	case len(args) == 3 && args[0] == "token" && (args[1] == "--grant" || args[1] == "--revoke") && slices.Contains(web.Scopes, args[2]):
		if args[2] != web.GitScope {
			return grantScope(args[2], args[1] == "--grant", stdout, stderr)
		}
		if _, err := web.Grant(web.Path(), args[1] == "--grant"); err != nil {
			fmt.Fprintln(stderr, "pitwall:", err)
			return 1
		}
		if args[1] == "--grant" {
			fmt.Fprintf(stdout, "New git.write token in %s as gitWriteToken. A web client that connects with it may commit, push and open pull requests.\n", web.Path())
		} else {
			fmt.Fprintf(stdout, "No git.write token in %s now. Connections already open keep it until they close.\n", web.Path())
		}
		return 0
	case len(args) == 3 && args[0] == "token" && (args[1] == "--grant" || args[1] == "--revoke") && args[2] == web.FleetScope:
		if _, err := web.GrantFleet(web.Path(), args[1] == "--grant"); err != nil {
			fmt.Fprintln(stderr, "pitwall:", err)
			return 1
		}
		if args[1] == "--grant" {
			fmt.Fprintf(stdout, "New fleet.act token in %s as fleetActToken. A web client that connects with it may answer workers, change the queue and respawn workers.\n", web.Path())
		} else {
			fmt.Fprintf(stdout, "No fleet.act token in %s now. Connections already open keep it until they close.\n", web.Path())
		}
		return 0
	default:
		fmt.Fprint(stderr, webUsage)
		return 2
	}
	if _, err := web.Rotate(web.Path()); err != nil {
		fmt.Fprintln(stderr, "pitwall:", err)
		return 1
	}
	fmt.Fprintf(stdout, "New token in %s. Web clients read it there when they connect.\n", web.Path())
	return 0
}

func grantScope(scope string, on bool, stdout, stderr io.Writer) int {
	if _, err := web.GrantScope(web.Path(), scope, on); err != nil {
		fmt.Fprintln(stderr, "pitwall:", err)
		return 1
	}
	if on {
		fmt.Fprintf(stdout, "New %s token in %s under scopeTokens. A web client that sends it in hello gets the scope.\n", scope, web.Path())
	} else {
		fmt.Fprintf(stdout, "No %s token in %s now. Connections already open keep it until they close.\n", scope, web.Path())
	}
	return 0
}

// webOpen opens the local web client. The URL it opens holds a one-time
// code, good for web.OpenTTL, that the listener trades for a session
// cookie; never the token.
func webOpen(stdout, stderr io.Writer) int {
	fail := func(msg string) int { fmt.Fprintln(stderr, "pitwall:", msg); return 1 }
	s := config.LoadWeb(config.Path())
	if !s.Enabled || s.Bundle == "" {
		return fail("the web client is off: set enabled = true and bundle to the folder of a built aide web client under [web] in config.toml")
	}
	f, err := web.Read(web.Path())
	if err != nil || !strings.HasPrefix(f.URL, "ws://") || !strings.HasSuffix(f.URL, "/ws") {
		return fail("pitwall's background service has not started the web listener; open a pitwall window, or run pitwall daemon")
	}
	base := "http://" + strings.TrimSuffix(strings.TrimPrefix(f.URL, "ws://"), "/ws")
	// A listener with a bundle refuses the bootstrap without a session.
	resp, err := (&http.Client{Timeout: 3 * time.Second}).Get(base + "/_pitwall/bootstrap")
	if err != nil {
		return fail(fmt.Sprintf("nothing answers at %s (%v); pitwall's background service may not be running", base, err))
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		return fail(fmt.Sprintf("%s does not serve the web client yet (%s); the service reads [web] again within 2 seconds", base, resp.Status))
	}
	code, err := web.NewCode(web.OpenPath(web.Path()), time.Now())
	if err != nil {
		return fail(err.Error())
	}
	link := base + "/_pitwall/open?code=" + code
	if err := openURL(link); err != nil {
		fmt.Fprintf(stdout, "Could not open a browser (%v). Open this link; it works once, within a minute:\n  %s\n", err, link)
		return 0
	}
	fmt.Fprintf(stdout, "Opened %s/ in your browser.\n", base)
	return 0
}
