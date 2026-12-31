package daemon

import (
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/web"
)

const signOffToken = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"

// webOnFleet serves d's fleet over the web protocol and returns its address.
func webOnFleet(t *testing.T, d *Daemon) string {
	t.Helper()
	ws := &web.Server{Token: func() (string, error) { return webToken, nil }, GitWrite: func() (string, error) { return gitWriteToken, nil },
		FleetAct: func() (string, error) { return signOffToken, nil }, Fleet: ctlHub{d}}
	hs := httptest.NewServer(ws.Handler())
	t.Cleanup(func() { ws.Close(); hs.Close() })
	return strings.TrimPrefix(hs.URL, "http://")
}

// signOffOnWire is the waiting sign-off of the only worker readFleet shows.
func signOffOnWire(t *testing.T, c *wsClient) map[string]any {
	t.Helper()
	b, _ := json.Marshal(at(c.call(map[string]any{"type": "readFleet"}), "data.graph"))
	var g struct {
		Repos []struct {
			Groups []struct {
				Lanes []struct{ SignOff map[string]any }
			}
		}
	}
	if err := json.Unmarshal(b, &g); err != nil {
		t.Fatal(err)
	}
	for _, r := range g.Repos {
		for _, gr := range r.Groups {
			for _, l := range gr.Lanes {
				if l.SignOff != nil {
					return l.SignOff
				}
			}
		}
	}
	return nil
}

// TestWebFleetSignOff: a client with fleet.act sends a waiting design back
// and then gives the sign-off, each with a comment its agent gets. An answer
// to a design that changed or was answered is refused, and so is any answer
// without the scope.
func TestWebFleetSignOff(t *testing.T) {
	senv := setupStageSkills(t)
	s := stageSettings()
	d, f, repo := newStageDaemon(t, &s, map[string]bool{"claude": true, "codex": true, "agy": true}, senv)
	enableFleetHistory(t, d)
	if err := d.newWorkspace(t.Context(), proto.NewWorkspace{Root: repo, ParentPane: "po", Name: "card", Agent: "designer", LaneBrief: "Design the card."}); err != nil {
		t.Fatal(err)
	}
	w, _ := workspaceByName(snapshot(d), "card")
	des := d.agentPane(w)
	desFake := f.panes[len(f.panes)-1]

	addr := webOnFleet(t, d)
	act, welcome := dialWebToken(t, addr, signOffToken)
	if caps := welcome["capabilities"].([]any); !slices.Contains(caps, any("fleetSignOff")) || !slices.Contains(caps, any(web.FleetScope)) {
		t.Fatalf("welcome with fleet.act: %v", caps)
	}
	answer := func(c *wsClient, openedAt any, decision, note string) map[string]any {
		return c.call(map[string]any{"type": "fleetSignOff", "tab": "@" + w.ID, "openedAt": openedAt, "decision": decision, "note": note})
	}
	if r := answer(act, "2026-12-31T09:00:00Z", "build", ""); r["code"] != "conflict" {
		t.Fatalf("an answer with nothing to sign off: %v", r)
	}

	sendStopHook(t, d, des, model.ProviderClaude, "Draft 1.\nDONE")
	first := signOffOnWire(t, act)
	if first == nil || first["Next"] != "frontend" || !strings.Contains(first["Summary"].(string), "Draft 1") {
		t.Fatalf("sign-off on the wire: %v", first)
	}
	for _, token := range []string{webToken, gitWriteToken} {
		c, welcome := dialWebToken(t, addr, token)
		if caps := welcome["capabilities"].([]any); slices.Contains(caps, any("fleetSignOff")) || slices.Contains(caps, any(web.FleetScope)) {
			t.Fatalf("a token without the scope is offered it: %v", caps)
		}
		if r := answer(c, first["OpenedAt"], "build", ""); r["code"] != "refused" || !strings.Contains(r["message"].(string), "fleet.act") {
			t.Fatalf("without fleet.act: %v", r)
		}
	}
	if r := answer(act, first["OpenedAt"], "ship", ""); r["code"] != "invalid" {
		t.Fatalf("an unknown decision: %v", r)
	}
	if r := answer(act, first["OpenedAt"], "send-back", "Padding 24px."); r["ok"] != true {
		t.Fatalf("send back: %v", r)
	}
	waitUntil(t, "the designer gets the comment", func() bool { return strings.Contains(desFake.got(), "Padding 24px.") })
	if r := answer(act, first["OpenedAt"], "build", ""); r["code"] != "conflict" {
		t.Fatalf("a second answer: %v", r)
	}

	sendStopHook(t, d, des, model.ProviderClaude, "Draft 2.\nDONE")
	second := signOffOnWire(t, act)
	if r := answer(act, first["OpenedAt"], "build", ""); r["code"] != "conflict" || signOffOnWire(t, act) == nil {
		t.Fatalf("an answer to the design before this one: %v", r)
	}
	// The user closed the form in the window; the design still waits.
	if err := d.handle(t.Context(), proto.FormAnswer{ID: stageSignOffFormID(w.ID), Cancel: true}); err != nil {
		t.Fatal(err)
	}
	if r := answer(act, second["OpenedAt"], "build", "Keep it on\x1b one line."); r["ok"] != true {
		t.Fatalf("build: %v", r)
	}
	waitWorkspaceStage(t, d, "card", 1)
	cmd := f.panes[len(f.panes)-1].cfg.Cmd
	if prompt := cmd[len(cmd)-1]; !strings.Contains(prompt, "Draft 2.") || !strings.Contains(prompt, "Keep it on one line.") {
		t.Fatalf("the next stage's prompt lacks the report or the comment:\n%s", prompt)
	}
	if so := signOffOnWire(t, act); so != nil {
		t.Fatalf("the design still waits: %v", so)
	}
}

// TestWebFleetMessages: any token reads one worker's messages, oldest first,
// the newest ones when there are more than it asked for.
func TestWebFleetMessages(t *testing.T) {
	d, _ := autoSendDaemon(t)
	enableFleetHistory(t, d)
	secret := "ghp_" + strings.Repeat("a1B2", 9)
	d.mu.Lock()
	for _, text := range []string{"one", "two", "the token is " + secret} {
		d.fleetJournal.add(d.newFleetMessage(model.FleetActor{Kind: model.FleetPitwall}, "a", model.FleetSend, text), model.FleetDelivered)
	}
	d.fleetJournal.add(d.newFleetMessage(model.FleetActor{Kind: model.FleetPitwall}, "gone", model.FleetSend, "to another"), model.FleetDelivered)
	d.mu.Unlock()
	c, _ := dialWebToken(t, webOnFleet(t, d), webToken)
	read := func(limit int) (texts []string, more any) {
		t.Helper()
		r := c.call(map[string]any{"type": "readFleetMessages", "tab": "@w", "limit": limit})
		if r["ok"] != true {
			t.Fatal(r)
		}
		for _, m := range dataOf(r)["messages"].([]any) {
			texts = append(texts, m.(map[string]any)["excerpt"].(string))
		}
		return texts, dataOf(r)["more"]
	}
	if got, more := read(3); len(got) != 3 || got[0] != "one" || strings.Contains(got[2], secret) || more != false {
		t.Fatalf("all of them: %q, more %v", got, more)
	}
	if got, more := read(2); len(got) != 2 || got[0] != "two" || more != true {
		t.Fatalf("the newest two: %q, more %v", got, more)
	}
	if r := c.call(map[string]any{"type": "readFleetMessages", "tab": "@w", "limit": 201}); r["code"] != "invalid" {
		t.Fatalf("a limit past the cap: %v", r)
	}
	if r := c.call(map[string]any{"type": "readFleetMessages", "tab": "@nope"}); r["code"] != "not-found" {
		t.Fatalf("an unknown tab: %v", r)
	}
}
