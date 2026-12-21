package daemon

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/session/eventlog"
	"github.com/quanticstudios/pitwall/internal/session/fake"
	"github.com/quanticstudios/pitwall/internal/web"
)

// deleteWeb is a daemon keeping chats in chats, served on the web
// protocol; w holds the git.write scope, r does not.
func deleteWeb(t *testing.T, chats string) (d *Daemon, w, r *wsClient, stop func()) {
	t.Helper()
	d, _, stop = runDaemon(t, &fakes{statsCalls: map[string]int{}}, func(o *Options) {
		chatProvider(fake.Options{})(o)
		o.Chats = chats
	})
	var once sync.Once
	stopDaemon := stop
	stop = func() { once.Do(stopDaemon) }
	t.Cleanup(stop)
	addr := webOnGit(t, d)
	w, _ = dialWebToken(t, addr, gitWriteToken)
	r = dialWeb(t, addr, "arke")
	return d, w, r, stop
}

const importedChat = "5d0e8a4c-7f3b-4b2a-9c1d-2e6f8a0b4c7d"

// importFrame is a legacy import of importedChat titled title.
func importFrame(title string) map[string]any {
	return map[string]any{"type": "import", "sessionId": importedChat, "dir": "/src/app", "provider": "claude", "title": title,
		"snapshot": map[string]any{"sessionId": importedChat, "provider": "claude", "content": []any{}, "turns": []any{}}}
}

// previewDelete previews deleteChat of id and returns its token.
func previewDelete(t *testing.T, c *wsClient, id string) (string, map[string]any) {
	t.Helper()
	r := c.call(map[string]any{"type": "deleteChat", "sessionId": id})
	token, _ := at(r, "data.confirm.token").(string)
	if r["ok"] != true || token == "" {
		t.Fatalf("preview of %s: %v", id, r)
	}
	return token, at(r, "data.confirm").(map[string]any)
}

func confirmDelete(c *wsClient, id, token string, force bool) map[string]any {
	return c.call(map[string]any{"type": "deleteChat", "sessionId": id, "confirm": token, "force": force})
}

func archivedIDs(d *Daemon) []string {
	var out []string
	for _, c := range (chatHub{d}).Archived() {
		out = append(out, c.ID)
	}
	return out
}

func liveChat(d *Daemon, id string) bool {
	return slices.ContainsFunc(d.state().Chats, func(ch model.Chat) bool { return ch.ID == id })
}

// unixPerms skips a test whose fixture is a folder its owner cannot
// write: Windows has no such mode, and root writes anyway.
func unixPerms(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs Unix permissions that bind the test's own user")
	}
}

// TestWebDeleteChat: deleteChat is a capability of a git.write connection
// only, and refused without the scope. It deletes an archived chat and a
// live one for good, each after its preview: read and unarchive answer
// not-found after, and the listings drop it.
func TestWebDeleteChat(t *testing.T) {
	d, w, r, _ := deleteWeb(t, t.TempDir())
	caps, _ := w.wait(map[string]any{"type": "welcome"})["capabilities"].([]any)
	plain, _ := r.wait(map[string]any{"type": "welcome"})["capabilities"].([]any)
	if !slices.Contains(caps, any("deleteChat")) || slices.Contains(plain, any("deleteChat")) {
		t.Fatalf("capabilities: with git.write %v; without %v", caps, plain)
	}
	live := startIn(t, w, map[string]any{"dir": t.TempDir()})
	archived := startIn(t, w, map[string]any{"dir": t.TempDir()})
	okData(t, w.call(map[string]any{"type": "archive", "sessionId": archived}))
	if err := d.archived(t.Context(), archived); err != nil {
		t.Fatal(err)
	}
	for _, f := range []map[string]any{
		{"type": "deleteChat", "sessionId": archived},
		{"type": "deleteChat", "sessionId": archived, "confirm": "8d1e4b7a2c5f9e0d3a6b1c4e7f2a5d8b"},
	} {
		if res := r.call(f); res["code"] != "refused" || !strings.Contains(res["message"].(string), "git.write") {
			t.Fatalf("without git.write %v: %v", f, res)
		}
	}
	if res := w.call(map[string]any{"type": "deleteChat", "sessionId": "0b6c3e1a-0000-4c1e-9a7b-3f2e1d0c9b8a"}); res["code"] != "not-found" {
		t.Fatalf("a missing chat: %v", res)
	}
	if res := w.call(map[string]any{"type": "deleteChat", "sessionId": "../x"}); res["code"] != "invalid" {
		t.Fatalf("a bad id: %v", res)
	}

	token, p := previewDelete(t, w, archived)
	if p["archived"] != true || p["running"] != false || p["command"] != "deleteChat" || p["expiresAt"] == "" {
		t.Fatalf("archived preview %v", p)
	}
	if res := confirmDelete(w, archived, token, false); res["ok"] != true || res["warning"] != nil {
		t.Fatalf("confirm: %v", res)
	}
	token, p = previewDelete(t, w, live)
	if p["archived"] != false || p["running"] != false {
		t.Fatalf("live preview %v", p)
	}
	if res := confirmDelete(w, live, token, false); res["ok"] != true {
		t.Fatalf("confirm live: %v", res)
	}
	for _, id := range []string{live, archived} {
		if liveChat(d, id) || slices.Contains(archivedIDs(d), id) {
			t.Fatalf("%s still listed", id)
		}
		if res := w.call(map[string]any{"type": "unarchive", "sessionId": id}); res["code"] != "not-found" {
			t.Fatalf("unarchive of a deleted chat: %v", res)
		}
		if res := w.call(map[string]any{"type": "read", "sessionId": id}); res["ok"] != false {
			t.Fatalf("read of a deleted chat: %v", res)
		}
	}
}

// TestLegacyArchiveDeleteArchives: archive with delete only archives, as
// in v0.5.0; the live chat beside it stays live.
func TestLegacyArchiveDeleteArchives(t *testing.T) {
	d, c := worktreeWeb(t, "")
	live := startIn(t, c, map[string]any{"dir": t.TempDir()})
	archived := startIn(t, c, map[string]any{"dir": t.TempDir()})
	okData(t, c.call(map[string]any{"type": "archive", "sessionId": archived, "delete": true}))
	if r := c.call(map[string]any{"type": "archive", "sessionId": archived, "delete": true}); r["code"] != "not-found" {
		t.Fatalf("archive with delete of an archived chat, which v0.5.0 answers not-found: %v", r)
	}
	if !liveChat(d, live) {
		t.Fatal("the live chat is no longer live")
	}
	if err := d.archived(t.Context(), archived); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(archivedIDs(d), archived) {
		t.Fatal("the archived chat went")
	}
}

// TestWebDeleteChatRunning: a confirm while a turn runs answers busy and
// keeps the chat; with force it interrupts the turn, then deletes (D1).
func TestWebDeleteChatRunning(t *testing.T) {
	d, w, _, _ := deleteWeb(t, t.TempDir())
	id := startIn(t, w, map[string]any{"dir": t.TempDir(), "prompt": "approval"})
	h := chatHub{d}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		cs := h.List()
		if i := slices.IndexFunc(cs, func(c model.Chat) bool { return c.ID == id }); i >= 0 && cs[i].State == session.StateWaiting {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the turn never waited for its approval")
		}
	}
	token, p := previewDelete(t, w, id)
	if p["running"] != true {
		t.Fatalf("preview %v", p)
	}
	if r := confirmDelete(w, id, token, false); r["code"] != "busy" {
		t.Fatalf("confirm of a running chat: %v", r)
	}
	if !liveChat(d, id) {
		t.Fatal("busy closed the chat")
	}
	token, _ = previewDelete(t, w, id)
	if r := confirmDelete(w, id, token, true); r["ok"] != true {
		t.Fatalf("confirm with force: %v", r)
	}
	if liveChat(d, id) || slices.Contains(archivedIDs(d), id) {
		t.Fatal("the chat stays")
	}
}

// TestWebDeleteChatReplaced: a legacy import replaces the archive between
// preview and confirm; conflict, and the replacement stays (D2, D4).
func TestWebDeleteChatReplaced(t *testing.T) {
	d, w, _, _ := deleteWeb(t, t.TempDir())
	okData(t, w.call(importFrame("first")))
	token, _ := previewDelete(t, w, importedChat)
	okData(t, w.call(importFrame("replacement")))
	if r := confirmDelete(w, importedChat, token, false); r["code"] != "conflict" {
		t.Fatalf("confirm over a replacement: %v", r)
	}
	if cfg, err := eventlog.ReadArchivedConfig(d.o.Chats, importedChat); err != nil || cfg.Title != "replacement" {
		t.Fatalf("the replacement: %+v %v", cfg, err)
	}
}

// TestWebDeleteChatIDReuse: two imports after the preview, the second
// free to get the first's folder identity back; the generation moved, so
// conflict. No identity takes part (Opus dc-1, X3).
func TestWebDeleteChatIDReuse(t *testing.T) {
	d, w, _, _ := deleteWeb(t, t.TempDir())
	okData(t, w.call(importFrame("first")))
	token, _ := previewDelete(t, w, importedChat)
	okData(t, w.call(importFrame("second")))
	okData(t, w.call(importFrame("third")))
	if r := confirmDelete(w, importedChat, token, false); r["code"] != "conflict" {
		t.Fatalf("confirm after two imports: %v", r)
	}
	if !slices.Contains(archivedIDs(d), importedChat) {
		t.Fatal("the chat went")
	}
}

// TestWebDeleteChatUnarchivedAndBack: after the preview the chat is
// unarchived, gets a turn and is archived again; conflict, the new turn
// kept (D9, Opus dc-2).
func TestWebDeleteChatUnarchivedAndBack(t *testing.T) {
	d, w, _, _ := deleteWeb(t, t.TempDir())
	id := startIn(t, w, map[string]any{"dir": t.TempDir()})
	okData(t, w.call(map[string]any{"type": "archive", "sessionId": id}))
	if err := d.archived(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	token, _ := previewDelete(t, w, id)
	okData(t, w.call(map[string]any{"type": "unarchive", "sessionId": id}))
	okData(t, w.call(map[string]any{"type": "send", "sessionId": id, "text": "hello"}))
	waitTurns(t, chatHub{d}, id, 1)
	okData(t, w.call(map[string]any{"type": "archive", "sessionId": id}))
	if err := d.archived(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if r := confirmDelete(w, id, token, false); r["code"] != "conflict" {
		t.Fatalf("confirm after a round trip: %v", r)
	}
	if _, s, _, err := eventlog.ReadArchived(d.o.Chats, id); err != nil || len(s.Turns) != 1 {
		t.Fatalf("the archived chat: %d turns, %v", len(s.Turns), err)
	}
}

// TestWebDeleteChatUnreadableReplacement: the replacement an import wrote
// after the preview cannot be read; conflict all the same (D5).
func TestWebDeleteChatUnreadableReplacement(t *testing.T) {
	unixPerms(t)
	d, w, _, _ := deleteWeb(t, t.TempDir())
	okData(t, w.call(importFrame("first")))
	token, _ := previewDelete(t, w, importedChat)
	okData(t, w.call(importFrame("replacement")))
	dir := filepath.Join(d.o.Chats, "archive", importedChat)
	files, _ := os.ReadDir(dir)
	for _, f := range files {
		os.Chmod(filepath.Join(dir, f.Name()), 0)
	}
	t.Cleanup(func() {
		for _, f := range files {
			os.Chmod(filepath.Join(dir, f.Name()), 0o600)
		}
	})
	if r := confirmDelete(w, importedChat, token, false); r["code"] != "conflict" {
		t.Fatalf("confirm over an unreadable replacement: %v", r)
	}
	if _, err := os.Lstat(filepath.Join(dir, "config.json")); err != nil {
		t.Fatalf("the replacement: %v", err)
	}
}

// TestWebDeleteChatFailedImportBumps: an import that fails part way after
// the preview still moves the generation; conflict (Sol wt-s9).
func TestWebDeleteChatFailedImportBumps(t *testing.T) {
	unixPerms(t)
	d, w, _, _ := deleteWeb(t, t.TempDir())
	okData(t, w.call(importFrame("first")))
	token, _ := previewDelete(t, w, importedChat)
	archive := filepath.Join(d.o.Chats, "archive")
	if err := os.Chmod(archive, 0o500); err != nil {
		t.Fatal(err)
	}
	r := w.call(importFrame("replacement"))
	os.Chmod(archive, 0o700)
	if r["ok"] != false {
		t.Fatalf("an import into a read-only archive: %v", r)
	}
	if r := confirmDelete(w, importedChat, token, false); r["code"] != "conflict" {
		t.Fatalf("confirm after a failed import: %v", r)
	}
	if !slices.Contains(archivedIDs(d), importedChat) {
		t.Fatal("the chat went")
	}
}

// TestWebDeleteChatTokenReuse: a token is used by its first confirm, even
// one for another chat that fails, and dead at its expiry; both answer
// conflict and delete nothing (Sol wt-s9).
func TestWebDeleteChatTokenReuse(t *testing.T) {
	d, w, _, _ := deleteWeb(t, t.TempDir())
	okData(t, w.call(importFrame("first")))
	other := startIn(t, w, map[string]any{"dir": t.TempDir()})
	token, _ := previewDelete(t, w, importedChat)
	if r := confirmDelete(w, other, token, false); r["code"] != "conflict" || !liveChat(d, other) {
		t.Fatalf("a token for another chat: %v", r)
	}
	if r := confirmDelete(w, importedChat, token, false); r["code"] != "conflict" {
		t.Fatalf("a used token: %v", r)
	}
	token, _ = previewDelete(t, w, importedChat)
	d.wt.confirms.mu.Lock()
	d.wt.confirms.now = func() time.Time { return time.Now().Add(confirmFor) }
	d.wt.confirms.mu.Unlock()
	if r := confirmDelete(w, importedChat, token, false); r["code"] != "conflict" {
		t.Fatalf("an expired token: %v", r)
	}
	if !slices.Contains(archivedIDs(d), importedChat) {
		t.Fatal("the chat went")
	}
}

// TestWebDeleteChatRemoveFails: the files cannot be removed after the
// rename. ok with a warning, the chat in no listing, and gone after the
// next start (Sol wt-s10).
func TestWebDeleteChatRemoveFails(t *testing.T) {
	unixPerms(t)
	chats := t.TempDir()
	d, w, _, stop := deleteWeb(t, chats)
	okData(t, w.call(importFrame("first")))
	stuck := filepath.Join(chats, "archive", importedChat, "stuck")
	os.Mkdir(stuck, 0o700)
	os.WriteFile(filepath.Join(stuck, "f"), []byte("x"), 0o600)
	os.Chmod(stuck, 0o500)
	token, _ := previewDelete(t, w, importedChat)
	r := confirmDelete(w, importedChat, token, false)
	if r["ok"] != true || !strings.Contains(r["warning"].(string), "next start") {
		t.Fatalf("confirm: %v", r)
	}
	if slices.Contains(archivedIDs(d), importedChat) || slices.ContainsFunc((chatHub{d}).List(), func(c model.Chat) bool { return c.ID == importedChat }) {
		t.Fatal("the chat is still listed")
	}
	stop()
	left, _ := filepath.Glob(filepath.Join(chats, "archive", ".trash-*"))
	if len(left) != 1 {
		t.Fatalf("left %v", left)
	}
	os.Chmod(filepath.Join(left[0], "stuck"), 0o700)
	deleteWeb(t, chats)
	if left, _ := filepath.Glob(filepath.Join(chats, "archive", ".trash-*")); len(left) != 0 {
		t.Fatalf("after the next start: %v", left)
	}
}

// TestWebDeleteChatRestartAt: a daemon killed after the rename, or during
// the removal, leaves a .trash- entry; the next start leaves no trace and
// no listing (Sol wt-s4, D10).
func TestWebDeleteChatRestartAt(t *testing.T) {
	chats := t.TempDir()
	d, w, _, stop := deleteWeb(t, chats)
	okData(t, w.call(importFrame("first")))
	ar := filepath.Join(chats, "archive")
	if err := os.Rename(filepath.Join(ar, importedChat), filepath.Join(ar, ".trash-"+importedChat+"-0123abcd")); err != nil { // killed after the rename
		t.Fatal(err)
	}
	half := filepath.Join(ar, ".trash-"+importedChat+"-4567cdef") // killed during RemoveAll
	os.MkdirAll(filepath.Join(half, "sub"), 0o700)
	os.WriteFile(filepath.Join(half, "sub", "events.jsonl"), []byte("{}\n"), 0o600)
	if slices.Contains(archivedIDs(d), importedChat) {
		t.Fatal("listed after the rename")
	}
	stop()
	d, _, _, _ = deleteWeb(t, chats)
	if left, _ := filepath.Glob(filepath.Join(ar, ".trash-*")); len(left) != 0 {
		t.Fatalf("after the start: %v", left)
	}
	if ids := archivedIDs(d); len(ids) != 0 {
		t.Fatalf("archived %v", ids)
	}
}

// TestWebDeleteChatConcurrent: two confirms for one chat, on two
// connections, delete it once and answer one conflict; confirms for two
// chats delete both (Sol wt-s5).
func TestWebDeleteChatConcurrent(t *testing.T) {
	d, w, _, _ := deleteWeb(t, t.TempDir())
	addr := webOnGit(t, d)
	w2, _ := dialWebToken(t, addr, gitWriteToken)
	okData(t, w.call(importFrame("first")))
	t1, _ := previewDelete(t, w, importedChat)
	t2, _ := previewDelete(t, w2, importedChat)
	var r1, r2 map[string]any
	var wg sync.WaitGroup
	wg.Go(func() { r1 = confirmDelete(w, importedChat, t1, false) })
	wg.Go(func() { r2 = confirmDelete(w2, importedChat, t2, false) })
	wg.Wait()
	if (r1["ok"] == true) == (r2["ok"] == true) || r1["code"] != "conflict" && r2["code"] != "conflict" {
		t.Fatalf("two confirms of one chat: %v, %v", r1, r2)
	}

	a := startIn(t, w, map[string]any{"dir": t.TempDir()})
	b := startIn(t, w, map[string]any{"dir": t.TempDir()})
	ta, _ := previewDelete(t, w, a)
	tb, _ := previewDelete(t, w2, b)
	wg.Go(func() { r1 = confirmDelete(w, a, ta, false) })
	wg.Go(func() { r2 = confirmDelete(w2, b, tb, false) })
	wg.Wait()
	if r1["ok"] != true || r2["ok"] != true {
		t.Fatalf("two chats: %v, %v", r1, r2)
	}
	if liveChat(d, a) || liveChat(d, b) || len(archivedIDs(d)) != 0 {
		t.Fatalf("left: archived %v", archivedIDs(d))
	}
}

// webOnGit serves d on the web protocol with the git.write token too.
func webOnGit(t *testing.T, d *Daemon) string {
	t.Helper()
	ws := &web.Server{Token: func() (string, error) { return webToken, nil }, GitWrite: func() (string, error) { return gitWriteToken, nil }, Chats: chatHub{d}}
	hs := httptest.NewServer(ws.Handler())
	t.Cleanup(func() { ws.Close(); hs.Close() })
	return strings.TrimPrefix(hs.URL, "http://")
}

// TestWebDeleteChatBlocksNewTurn: a message another client sends between
// the confirm's check and the tab's close starts no turn: it answers
// conflict, and the delete goes ahead with what the preview showed.
func TestWebDeleteChatBlocksNewTurn(t *testing.T) {
	d, w, r, _ := deleteWeb(t, t.TempDir())
	id := startIn(t, w, map[string]any{"dir": t.TempDir()})
	token, _ := previewDelete(t, w, id)
	var sent map[string]any
	afterDeleteCheck = func() { sent = r.call(map[string]any{"type": "send", "sessionId": id, "text": "late"}) }
	t.Cleanup(func() { afterDeleteCheck = nil })
	if res := confirmDelete(w, id, token, false); res["ok"] != true {
		t.Fatalf("confirm: %v", res)
	}
	if sent["code"] != "conflict" {
		t.Fatalf("a send during the delete: %v", sent)
	}
	if liveChat(d, id) || slices.Contains(archivedIDs(d), id) {
		t.Fatal("the chat stays")
	}
}

// TestWebDeleteChatLiveIDReuse: a second live token for a chat that was
// deleted, imported again under its id and unarchived does not delete
// the new chat, though it is back at the same seq.
func TestWebDeleteChatLiveIDReuse(t *testing.T) {
	d, w, _, _ := deleteWeb(t, t.TempDir())
	dir := t.TempDir()
	first, second := importFrame("first"), importFrame("second")
	first["dir"], second["dir"] = dir, dir
	okData(t, w.call(first))
	okData(t, w.call(map[string]any{"type": "unarchive", "sessionId": importedChat}))
	t1, _ := previewDelete(t, w, importedChat)
	t2, _ := previewDelete(t, w, importedChat)
	if res := confirmDelete(w, importedChat, t1, false); res["ok"] != true {
		t.Fatalf("confirm: %v", res)
	}
	okData(t, w.call(second))
	okData(t, w.call(map[string]any{"type": "unarchive", "sessionId": importedChat}))
	if res := confirmDelete(w, importedChat, t2, false); res["code"] != "conflict" {
		t.Fatalf("the first chat's token on the second: %v", res)
	}
	if !liveChat(d, importedChat) {
		t.Fatal("the second chat went")
	}
}

// TestWebDeleteChatCancelKeepsChat: a cancel after the confirm's check
// and before the tab closes, or after the archive and before the trash
// rename, answers an error and leaves the chat live and listed (README
// B9, spec 1).
func TestWebDeleteChatCancelKeepsChat(t *testing.T) {
	for _, at := range []string{"before close", "before trash"} {
		t.Run(at, func(t *testing.T) {
			d, w, _, _ := deleteWeb(t, t.TempDir())
			id := startIn(t, w, map[string]any{"dir": t.TempDir()})
			token, _ := previewDelete(t, w, id)
			ctx, cancel := context.WithCancel(t.Context())
			if at == "before close" {
				afterDeleteCheck = cancel
			} else {
				beforeTrashChat = cancel
			}
			t.Cleanup(func() { afterDeleteCheck, beforeTrashChat = nil, nil })
			if _, err := d.webDeleteChat(ctx, web.WorktreeRequest{SessionID: id, Confirm: token}); err == nil {
				t.Fatal("a cancelled confirm answered ok")
			}
			if !liveChat(d, id) || slices.Contains(archivedIDs(d), id) {
				t.Fatalf("live %t, archived %v", liveChat(d, id), archivedIDs(d))
			}
			okData(t, w.call(map[string]any{"type": "send", "sessionId": id, "text": "still here"}))
		})
	}
}

// TestWebDeleteChatTokenUsedOnEarlyFailure: a confirm that fails before
// it reaches the chat still uses its token: a bad id, and a cancel while
// it waits for an archive to finish (README B6, spec 2).
func TestWebDeleteChatTokenUsedOnEarlyFailure(t *testing.T) {
	d, w, _, _ := deleteWeb(t, t.TempDir())
	okData(t, w.call(importFrame("first")))
	token, _ := previewDelete(t, w, importedChat)
	if r := confirmDelete(w, "../x", token, false); r["code"] != "invalid" {
		t.Fatalf("a bad id: %v", r)
	}
	if r := confirmDelete(w, importedChat, token, false); r["code"] != "conflict" {
		t.Fatalf("the token after a bad id: %v", r)
	}

	token, _ = previewDelete(t, w, importedChat)
	d.mu.Lock()
	if d.archiving == nil {
		d.archiving = map[string]chan struct{}{}
	}
	d.archiving[importedChat] = make(chan struct{})
	d.mu.Unlock()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := d.webDeleteChat(ctx, web.WorktreeRequest{SessionID: importedChat, Confirm: token}); err == nil {
		t.Fatal("a cancelled wait answered ok")
	}
	d.mu.Lock()
	delete(d.archiving, importedChat)
	d.mu.Unlock()
	if r := confirmDelete(w, importedChat, token, false); r["code"] != "conflict" {
		t.Fatalf("the token after a cancelled wait: %v", r)
	}
	if !slices.Contains(archivedIDs(d), importedChat) {
		t.Fatal("the chat went")
	}
}

// TestWebDeleteChatPreviewThenRoundTrip: the chat is archived and
// unarchived right after the preview read it; the token binds the chat
// the preview showed, so confirm answers conflict (spec 6).
func TestWebDeleteChatPreviewThenRoundTrip(t *testing.T) {
	d, w, r, _ := deleteWeb(t, t.TempDir())
	id := startIn(t, w, map[string]any{"dir": t.TempDir()})
	afterPreviewRead = func() {
		afterPreviewRead = nil
		okData(t, r.call(map[string]any{"type": "archive", "sessionId": id}))
		if err := d.archived(t.Context(), id); err != nil {
			t.Fatal(err)
		}
		okData(t, r.call(map[string]any{"type": "unarchive", "sessionId": id}))
	}
	t.Cleanup(func() { afterPreviewRead = nil })
	// Either answer keeps the new chat: the preview sees its chat closed,
	// or its token binds the chat it read.
	p := w.call(map[string]any{"type": "deleteChat", "sessionId": id})
	if token, _ := at(p, "data.confirm.token").(string); token != "" {
		if res := confirmDelete(w, id, token, false); res["code"] != "conflict" {
			t.Fatalf("confirm on the unarchived chat: %v", res)
		}
	} else if p["code"] != "not-found" {
		t.Fatalf("preview: %v", p)
	}
	if !liveChat(d, id) {
		t.Fatal("the unarchived chat went")
	}
}

// TestWebDeleteChatCompetingConfirm: a second confirm while the first
// closes the chat answers conflict and leaves the first's guard alone, so
// a send meanwhile answers conflict too, and the first deletes (spec 7).
func TestWebDeleteChatCompetingConfirm(t *testing.T) {
	d, w, r, _ := deleteWeb(t, t.TempDir())
	w2, _ := dialWebToken(t, webOnGit(t, d), gitWriteToken)
	id := startIn(t, w, map[string]any{"dir": t.TempDir()})
	t1, _ := previewDelete(t, w, id)
	t2, _ := previewDelete(t, w2, id)
	var second, sent map[string]any
	afterDeleteCheck = func() {
		afterDeleteCheck = nil
		second = confirmDelete(w2, id, t2, false)
		sent = r.call(map[string]any{"type": "send", "sessionId": id, "text": "late"})
	}
	t.Cleanup(func() { afterDeleteCheck = nil })
	if res := confirmDelete(w, id, t1, false); res["ok"] != true {
		t.Fatalf("the first confirm: %v", res)
	}
	if second["code"] != "conflict" || sent["code"] != "conflict" {
		t.Fatalf("second confirm %v; send %v", second, sent)
	}
	if liveChat(d, id) || slices.Contains(archivedIDs(d), id) {
		t.Fatal("the chat stays")
	}
}
