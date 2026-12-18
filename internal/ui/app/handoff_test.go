package app

import (
	"reflect"
	"slices"
	"testing"

	"gioui.org/io/event"
	"gioui.org/io/key"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/ui/chatin"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
)

// handoffState is a chat tab, "login fix", in a repository's main
// checkout, and a worktree tab pitwall made.
func handoffState() model.State {
	return model.State{
		Workspaces: []model.Workspace{
			{ID: "w1", Name: "login fix", NameSet: true, Chat: "c1", Path: "/src/app", RepoRoot: "/src/app"},
			{ID: "w2", Name: "side", NameSet: true, Chat: "c2", Path: "/src/app/.worktrees/side", RepoRoot: "/src/app/.worktrees/side", WorktreeRoot: "/src/app"},
		},
		Chats: []model.Chat{{ID: "c1", Provider: model.ProviderClaude}, {ID: "c2", Provider: model.ProviderCodex}},
		Stats: map[string]model.BranchStats{"w1": {}, "w2": {}},
	}
}

// TestMoveToWorktreeConfirm: Move to worktree asks the daemon what the
// move carries and sends the move only once that answer came and allows
// it, with the name from the field.
func TestMoveToWorktreeConfirm(t *testing.T) {
	b := NewFakeBackend()
	u := &ui{b: b}
	st := handoffState()
	u.sidebarEvent(&st, sidebar.MoveToWorktree{WorkspaceID: "w1"})
	if u.modal.kind != modalMove || u.modal.wt.name.Text() != "login-fix" {
		t.Fatalf("modal %v, name %q", u.modal.kind, u.modal.wt.name.Text())
	}
	if got := b.Sent(); len(got) != 1 || got[0] != (proto.WorktreeQuery{Move: "c1"}) {
		t.Fatalf("sent %v, want the move preview asked", got)
	}
	q := proto.WorktreeQuery{Move: "c1"}
	for _, reply := range []proto.WorktreeInfo{{}, {Query: q, Err: "a merge is in progress"}} {
		b.tree = reply
		u.confirmModal(&st)
		if u.modal.kind != modalMove || len(b.Sent()) != 1 {
			t.Fatalf("reply %+v: confirmed, sent %v", reply, b.Sent())
		}
	}
	b.tree = proto.WorktreeInfo{Query: q, Changed: []string{"a.txt"}}
	u.modal.wt.name.SetText("  ")
	u.confirmModal(&st)
	if u.modal.wt.err == "" || len(b.Sent()) != 1 {
		t.Fatalf("a blank name: err %q, sent %v", u.modal.wt.err, b.Sent())
	}
	u.modal.wt.name.SetText("iso")
	u.confirmModal(&st)
	if got := b.Sent(); len(got) != 2 || !reflect.DeepEqual(got[1], proto.MoveToWorktree{Chat: "c1", Name: "iso", Changed: []string{"a.txt"}, Previewed: true}) || u.modal.kind != modalNone {
		t.Fatalf("sent %v, modal %v", got, u.modal.kind)
	}
}

// TestMoveRefusedReopens: a refused move opens its confirmation again with
// the refusal, the name it had and a fresh preview, so a stale list is
// redrawn; an agent pane's handoff answer is a window notice.
func TestMoveRefusedReopens(t *testing.T) {
	b := NewFakeBackend()
	u := &ui{b: b}
	st := handoffState()
	st.Panes = []model.Pane{{ID: "p1", WorkspaceID: "w1"}}
	stale := "Files changed since the preview; check the list again"
	b.hand = []chatin.Result{
		{Req: proto.MoveToWorktree{Chat: "c1", Name: "iso", Previewed: true}, Message: stale},
		{Req: proto.ChatHandoff{Chat: "p1"}, Message: "the agent is working"},
	}
	u.takeHandoffs(&st)
	if u.modal.kind != modalMove || u.modal.then != "c1" || u.modal.wt.name.Text() != "iso" || u.modal.wt.err != stale {
		t.Fatalf("modal %v for %v, name %q, err %q", u.modal.kind, u.modal.then, u.modal.wt.name.Text(), u.modal.wt.err)
	}
	if got := b.Sent(); len(got) != 1 || got[0] != (proto.WorktreeQuery{Move: "c1"}) {
		t.Fatalf("sent %v, want the preview asked again", got)
	}
	if u.sends.err != "the agent is working" {
		t.Errorf("window notice %q", u.sends.err)
	}
	// With another dialog open, the refusal is a window notice.
	b.hand = []chatin.Result{{Req: proto.MoveToWorktree{Chat: "c1", Name: "iso"}, Message: stale}}
	u.takeHandoffs(&st)
	if u.sends.err != stale || len(b.Sent()) != 1 {
		t.Errorf("window notice %q, sent %v", u.sends.err, b.Sent())
	}
}

// TestMoveOffered: Move to worktree is for a tab in a main checkout with
// a daemon that previews it; Hand off and the fresh thread need the
// handoff level alone, and work from a worktree too.
func TestMoveOffered(t *testing.T) {
	st := handoffState()
	for _, tc := range []struct {
		level           int
		ws              string
		move, handoffOK bool
	}{
		{proto.MovePreviewLevel, "w1", true, true},
		{proto.MovePreviewLevel, "w2", false, true},
		{proto.HandoffLevel, "w1", false, true},
		{proto.HandoffLevel - 1, "w1", false, false},
	} {
		u := &ui{b: &levelBackend{NewFakeBackend(), tc.level}}
		ws := findWorkspace(&st, tc.ws)
		if got := u.moveSource(&st, ws, "") != ""; got != tc.move {
			t.Errorf("level %d, %s: move offered %v", tc.level, tc.ws, got)
		}
		if got := u.handoffSource(&st, ws, "") == ws.Chat; got != tc.handoffOK {
			t.Errorf("level %d, %s: handoff offered %v", tc.level, tc.ws, got)
		}
		var texts []string
		for _, it := range u.headItems(&st, &chatHead{}, ws, findChat(&st, ws.Chat), false) {
			texts = append(texts, it.text)
		}
		var want []string
		if tc.move {
			want = append(want, "Move to worktree…")
		}
		if tc.handoffOK {
			want = append(want, "Continue in fresh thread", "Hand off…")
		}
		if !slices.Equal(texts, want) {
			t.Errorf("level %d, %s: chat menu %q, want %q", tc.level, tc.ws, texts, want)
		}
	}
}

// TestMoveUsers: the confirmation names each other tab in the checkout
// with the uncommitted files it edited, which the move takes too; a tab
// without a transcript says there was nothing to check, and two tabs of
// one name keep a line each.
func TestMoveUsers(t *testing.T) {
	r := proto.WorktreeInfo{Others: []proto.MoveTab{
		{ID: "w2", Name: "api", Transcript: true, Touched: []string{"go.mod", "server.go"}},
		{ID: "w3", Name: "api", Transcript: true},
		{ID: "w4", Name: "shell"},
	}}
	want := []string{"api: go.mod, server.go", "api: its transcript edited none of these files", "shell: no transcript to check"}
	if got := moveUsers(r); !slices.Equal(got, want) {
		t.Errorf("moveUsers = %q, want %q", got, want)
	}
}

// TestHandoffActions: the palette's hand_off opens the picker, which
// offers the agents but the chat's own; fresh_thread hands the chat off
// on its own agent at once.
func TestHandoffActions(t *testing.T) {
	b := NewFakeBackend()
	u := &ui{b: b, cfg: config.Settings{}}
	st := handoffState()
	u.nav.workspace = "w1"
	if op := u.nav.globalOp(&st, "hand_off"); op != nil || u.nav.handoff != "hand_off" {
		t.Fatalf("hand_off: op %v, flag %q", op, u.nav.handoff)
	}
	u.runHandoff(&st)
	if u.modal.kind != modalHandoff || u.modal.then != "c1" || u.nav.handoff != "" {
		t.Fatalf("picker %v for %v, flag %q", u.modal.kind, u.modal.then, u.nav.handoff)
	}
	if got := handoffChoices(&st, "c1"); !slices.Equal(got, []model.Provider{model.ProviderCodex, model.ProviderAntigravity}) {
		t.Errorf("choices %v", got)
	}
	u.handoffTo(&st, model.ProviderClaude) // the chat's own: not offered
	u.handoffTo(&st, model.ProviderCodex)
	if got := b.Sent(); !reflect.DeepEqual(got, []any{proto.ChatHandoff{Chat: "c1", Provider: model.ProviderCodex}}) || u.modal.kind != modalNone {
		t.Fatalf("sent %v, modal %v", got, u.modal.kind)
	}
	u.nav.globalOp(&st, "fresh_thread")
	u.runHandoff(&st)
	if got := b.Sent(); len(got) != 2 || got[1] != (proto.ChatHandoff{Chat: "c1"}) {
		t.Fatalf("fresh thread sent %v", got)
	}
}

// TestHandoffPickerKeys: the Hand off picker opens on its first agent,
// Tab and Shift+Tab go round the agents and Cancel, and Enter hands the
// chat off to the focused agent.
func TestHandoffPickerKeys(t *testing.T) {
	h := newRouterUI(t)
	m := &h.u.modal
	m.open(modalHandoff, h.u.nav.workspace)
	m.then = "c-keys"
	h.frame()
	h.frame()
	focus := func(want event.Tag, what string) {
		t.Helper()
		if !h.r.Source().Focused(want) {
			t.Fatalf("%s: focus elsewhere", what)
		}
	}
	focus(&m.provs[0], "on open")
	h.keys(press(key.NameTab, 0))
	focus(&m.provs[1], "Tab")
	h.keys(press(key.NameTab, 0), press(key.NameTab, 0))
	focus(&m.cancel, "Tab to the end")
	h.keys(press(key.NameTab, 0))
	focus(&m.provs[0], "Tab wraps")
	h.keys(press(key.NameTab, key.ModShift), press(key.NameTab, key.ModShift))
	focus(&m.provs[2], "Shift+Tab")
	h.keys(press(key.NameReturn, 0), up(key.NameReturn, 0))
	h.frame()
	if got := sentOf[proto.ChatHandoff](h.b); len(got) != 1 || got[0] != (proto.ChatHandoff{Chat: "c-keys", Provider: handoffProviders[2]}) || m.kind != modalNone {
		t.Fatalf("sent %v, dialog %v", got, m.kind)
	}
}

// TestMoveDialogKeys: in Move to worktree, Tab from the name field goes to
// the buttons and round back to it, Shift+Tab the other way, and Move is
// disabled, out of the Tab order, until a preview with no error came.
func TestMoveDialogKeys(t *testing.T) {
	h := newRouterUI(t)
	m := &h.u.modal
	m.open(modalMove, h.u.nav.workspace)
	m.then = "c-keys"
	m.wt.name.SingleLine = true
	h.frame()
	h.frame()
	focus := func(want event.Tag, what string) {
		t.Helper()
		if !h.r.Source().Focused(want) {
			t.Fatalf("%s: focus elsewhere", what)
		}
	}
	focus(&m.wt.name, "on open")
	h.keys(press(key.NameTab, 0))
	focus(&m.cancel, "Tab from the name")
	h.keys(press(key.NameTab, 0))
	focus(&m.wt.name, "Tab past a disabled Move")
	if h.u.moveReady() {
		t.Fatal("Move ready with no preview")
	}
	h.b.tree = proto.WorktreeInfo{Query: proto.WorktreeQuery{Move: "c-keys"}, Err: "a merge is in progress"}
	if h.u.moveReady() {
		t.Fatal("Move ready with a refused preview")
	}
	h.b.tree.Err = ""
	if !h.u.moveReady() {
		t.Fatal("Move not ready with a clean preview")
	}
	h.frame()
	h.keys(press(key.NameTab, key.ModShift))
	focus(&m.ok, "Shift+Tab from the name")
	h.keys(press(key.NameTab, 0))
	focus(&m.wt.name, "Tab round to the name")
}
