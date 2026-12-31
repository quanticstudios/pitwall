package daemon

import (
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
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
	// why: the answer came over a socket, which orders nothing for the race detector. Reading the new stage under d.mu
	// puts the hand-off's start before the Wait in waitWorkspaceStage.
	waitUntil(t, "the next stage starts", func() bool { w, _ := workspaceByName(snapshot(d), "card"); return w.Lane.StageIndex == 1 })
	waitWorkspaceStage(t, d, "card", 1)
	cmd := f.panes[len(f.panes)-1].cfg.Cmd
	if prompt := cmd[len(cmd)-1]; !strings.Contains(prompt, "Draft 2.") || !strings.Contains(prompt, "Keep it on one line.") {
		t.Fatalf("the next stage's prompt lacks the report or the comment:\n%s", prompt)
	}
	if so := signOffOnWire(t, act); so != nil {
		t.Fatalf("the design still waits: %v", so)
	}
}

// TestSignOffTakesOneAnswer: once a client's answer took the design's form,
// every other answer is refused, also before that one is through. An answer
// that fails leaves the design open to the next one.
func TestSignOffTakesOneAnswer(t *testing.T) {
	senv := setupStageSkills(t)
	s := stageSettings()
	d, _, repo := newStageDaemon(t, &s, map[string]bool{"claude": true, "codex": true, "agy": true}, senv)
	if err := d.newWorkspace(t.Context(), proto.NewWorkspace{Root: repo, ParentPane: "po", Name: "card", Agent: "designer", LaneBrief: "Design the card."}); err != nil {
		t.Fatal(err)
	}
	w, _ := workspaceByName(snapshot(d), "card")
	des, id := d.agentPane(w), stageSignOffFormID(w.ID)
	design := func(reply string) web.FleetSignOff {
		t.Helper()
		sendStopHook(t, d, des, model.ProviderClaude, reply+"\nDONE")
		w, _ := workspaceByName(snapshot(d), "card")
		if w.Lane.SignOff == nil {
			t.Fatalf("%s: no design waits", reply)
		}
		return web.FleetSignOff{Tab: w.ID, OpenedAt: w.Lane.SignOff.OpenedAt, Note: "from the web"}
	}
	// take is the window's answer up to where it lets go of the state.
	take := func(answers string) (finish func() error) {
		t.Helper()
		a := proto.FormAnswer{ID: id, Answers: answers}
		d.mu.Lock()
		cb, err := d.takeFormLocked(a)
		d.mu.Unlock()
		if err != nil || cb == nil {
			t.Fatalf("take the form: %v", err)
		}
		return func() error { return cb(t.Context(), a) }
	}

	m := design("Draft 1.")
	finish := take(`{"button":"send-back","note":"from the window"}`)
	for _, m.Build = range []bool{true, false} {
		if err := d.answerSignOff(t.Context(), m); err == nil {
			t.Fatalf("a second answer (build %v) was taken before the first was through", m.Build)
		}
	}
	if err := d.reopenStageSignOff(w.ID); err != nil || formOf(snapshot(d), id) != nil {
		t.Fatalf("Reply reopened a form whose answer is on its way: %v", err)
	}
	if err := finish(); err != nil {
		t.Fatal(err)
	}

	m = design("Draft 2.")
	if err := take(`{"button":"no such button"}`)(); err == nil {
		t.Fatal("an unknown button was taken")
	}
	if err := d.answerSignOff(t.Context(), m); err != nil {
		t.Fatalf("an answer after one that failed: %v", err)
	}

	m = design("Draft 3.")
	var took atomic.Int32
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Go(func() {
			var err error
			if i%2 == 0 {
				err = d.answerForm(t.Context(), proto.FormAnswer{ID: id, Answers: `{"button":"send-back"}`})
			} else {
				m := m
				m.Build = i%4 == 1
				err = d.answerSignOff(t.Context(), m)
			}
			if err == nil {
				took.Add(1)
			}
		})
	}
	wg.Wait()
	if n := took.Load(); n != 1 {
		t.Fatalf("%d of 16 answers at once were taken, want 1", n)
	}
	d.worktreeJobs.Wait()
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
