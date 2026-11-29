package daemon

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/session"
)

// imagePromptLine is a Claude Code user line with a pasted image of n
// bytes after its [Image #5] token.
func imagePromptLine(uuid string, n int) (string, string) {
	data := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("\x89PNG", n/4)))
	content, _ := json.Marshal([]map[string]any{
		{"type": "text", "text": "[Image #5] claude and codex are fine"},
		{"type": "image", "source": map[string]string{"type": "base64", "media_type": "image/png", "data": data}},
	})
	return `{"type":"user","uuid":"` + uuid + `","timestamp":"2026-11-18T10:00:01Z","message":{"role":"user","content":` + string(content) + `}}` + "\n", data
}

// TestPromptImageReachesWindow: a Claude pane's prompt with an image past
// session.ClipBytes comes cut in the subscribed window's base, and the
// window's read of the item whole brings the image's data.
func TestPromptImageReachesWindow(t *testing.T) {
	d, _, _ := remoteDaemon(t)
	path := streamPane(t, d)
	line, data := imagePromptLine("p2", 64<<10)
	appendLine(t, path, line)
	sock := serveSocket(t, d)
	isChat := func(m any) bool { r, ok := m.(proto.ChatDeltas); return ok && r.Chat == "a" && !r.Push }

	c := dialHello(t, sock, proto.Hello{Version: proto.Version, Level: proto.Level, Kind: "gui", Cwd: t.TempDir()})
	c.send(proto.ChatSubscribe{Chat: "a"})
	base := c.waitFor("the base", isChat).(proto.ChatDeltas)
	var snap session.Snapshot
	if err := json.Unmarshal(base.Snapshot, &snap); err != nil {
		t.Fatal(err)
	}
	for _, b := range base.Deltas {
		var dl session.Delta
		json.Unmarshal(b, &dl)
		if n, err := session.Apply(&snap, base.Seq, dl); err == nil {
			snap = n
		}
	}
	var cut *session.Item
	for i := range snap.Content {
		if len(snap.Content[i].Attachments) > 0 {
			cut = &snap.Content[i]
		}
	}
	if cut == nil {
		t.Fatalf("no prompt with an image in the base: %+v", snap.Content)
	}
	t.Logf("base: cut=%v data=%d", cut.Cut, len(cut.Attachments[0].Data))
	if cut.Attachments[0].Data == data {
		return // came whole
	}
	if !cut.Cut {
		t.Fatalf("the image came without its data and the item is not marked cut: %+v", cut.Attachments[0])
	}
	c.send(proto.ChatRead{Chat: "a", Item: cut.ID})
	r := c.waitFor("the item", func(m any) bool { r, ok := m.(proto.ChatDeltas); return ok && r.Item != nil }).(proto.ChatDeltas)
	var it session.Item
	if err := json.Unmarshal(r.Item, &it); err != nil {
		t.Fatal(err)
	}
	if len(it.Attachments) != 1 || it.Attachments[0].Data != data {
		t.Fatalf("the item read whole lacks the image's data: %d bytes", len(it.Attachments[0].Data))
	}
	if it.UpdatedAt != cut.UpdatedAt {
		t.Fatalf("whole copy's UpdatedAt %q, cut copy's %q: the window never swaps it in", it.UpdatedAt, cut.UpdatedAt)
	}
}

// TestPromptImageAfterRetail: a prompt with an image the window paged in,
// or held in the tail before, still reads whole after the transcript grew
// enough for the pane chat to read its tail again.
func TestPromptImageAfterRetail(t *testing.T) {
	d, _, _ := remoteDaemon(t)
	path := streamPane(t, d)
	line, data := imagePromptLine("pimg", 64<<10)
	appendLine(t, path, line)
	read := func(r proto.ChatRead) proto.ChatDeltas {
		t.Helper()
		out, _ := d.chatRequest(context.Background(), r)
		m, ok := out.(proto.ChatDeltas)
		if !ok {
			t.Fatalf("%+v: %+v", r, out)
		}
		return m
	}
	whole := func(when string) {
		t.Helper()
		out, _ := d.chatRequest(context.Background(), proto.ChatRead{Chat: "a", Item: "pimg"})
		m, ok := out.(proto.ChatDeltas)
		if !ok {
			t.Fatalf("%s: item read: %+v", when, out)
		}
		var it session.Item
		json.Unmarshal(m.Item, &it)
		if len(it.Attachments) != 1 || it.Attachments[0].Data != data {
			t.Fatalf("%s: the item lacks its image", when)
		}
	}
	read(proto.ChatRead{Chat: "a"}) // the image prompt is in the tail
	whole("in the tail")

	var b strings.Builder
	for i := range 300 {
		b.WriteString(turnLines(i, "ok"))
	}
	appendLine(t, path, b.String())
	m := read(proto.ChatRead{Chat: "a"})
	for before := m.Older; before > 0; {
		p := read(proto.ChatRead{Chat: "a", Before: before})
		before = p.Older
	}
	whole("paged in")

	appendLine(t, path, strings.Repeat(turnLines(999, strings.Repeat("x", 1<<20)), 5)) // more than tailBytes unread: a retail
	read(proto.ChatRead{Chat: "a"})
	whole("after the tail was read again")
}

// TestQueuedImageDeliveredShowsInChat: queueing a message with an image while
// Claude Code is working keeps the image through delivery (waiting for
// [Image #1] in Claude's input box before typing text and Enter), and after
// delivery both the desktop chat row and the phone chat entries show the
// image, whether delivered after the turn or steered mid-turn.
func TestQueuedImageDeliveredShowsInChat(t *testing.T) {
	oldQuiet, oldSettle, oldReply, oldImg := sendQuiet.set(time.Millisecond), sendSettle.set(time.Millisecond), replyDelay.set(time.Millisecond), imageWait.set(2*time.Second)
	defer func() {
		sendQuiet.set(oldQuiet)
		sendSettle.set(oldSettle)
		replyDelay.set(oldReply)
		imageWait.set(oldImg)
	}()

	att := pngAttachment("image-1")
	rule := strings.Repeat("─", 40)

	for _, mode := range []string{"after_turn", "mid_turn_steer"} {
		t.Run(mode, func(t *testing.T) {
			d, f, _ := remoteDaemon(t)
			path := streamPane(t, d)
			p := f.pane(0)
			p.mu.Lock()
			p.screen = []string{rule, "❯ ", rule}
			p.mu.Unlock()

			// Agent is mid-turn.
			d.mu.Lock()
			d.st.Activities[0].State = model.StateWorking
			d.st.Activities[0].UpdatedAt = time.Now()
			d.mu.Unlock()

			// Queue a message with an image attached.
			res, ok := d.paneChatRequest(context.Background(), proto.ChatSend{
				Chat:        "a",
				Text:        "[Image #1] also, why is this cut?",
				Attachments: []session.Attachment{att},
				How:         "queue",
			})
			if !ok {
				t.Fatal("pane chat did not handle ChatSend")
			}
			if cr := res.(proto.ChatResult); cr.Code != "" || cr.Message != "queued" {
				t.Fatalf("queue send = %+v, want queued", cr)
			}
			// Nothing typed while working; queue holds the image attachment.
			if got := p.got(); got != "" {
				t.Fatalf("typed while working: %q", got)
			}
			d.mu.Lock()
			qrows, _, _ := d.chatQueued("a")
			d.mu.Unlock()
			if len(qrows) != 1 || len(qrows[0].Attachments) != 1 {
				t.Fatalf("queued rows = %+v, want 1 row with 1 attachment", qrows)
			}

			// Simulate Claude Code reading the pasted image file asynchronously
			// and showing [Image #1] in its input box before text arrives.
			earlyText := make(chan bool, 1)
			go func() {
				for !strings.Contains(p.got(), ".png") {
					time.Sleep(time.Millisecond)
				}
				time.Sleep(40 * time.Millisecond)
				p.mu.Lock()
				earlyText <- strings.Contains(string(p.input), "also, why is this cut?")
				p.screen = []string{rule, "❯ [Image #1] ", rule}
				p.mu.Unlock()
			}()

			// Trigger delivery.
			if mode == "after_turn" {
				d.mu.Lock()
				d.st.Activities[0].State = model.StateCompleted
				d.st.Activities[0].UpdatedAt = time.Now()
				d.live.hookAt["a"] = time.Now()
				d.wake("a", 0)
				d.mu.Unlock()
			} else {
				if err := d.paneQueue("a", proto.ChatQueue{Action: "now", ID: qrows[0].ID}); err != nil {
					t.Fatalf("paneQueue now: %v", err)
				}
			}

			waitUntil(t, "queued message typed with image and text", func() bool {
				got := p.got()
				return strings.Contains(got, ".png") && strings.Contains(got, "also, why is this cut?")
			})
			if <-earlyText {
				t.Fatal("text was typed before Claude Code finished attaching [Image #1]")
			}
			if got := p.got(); strings.Index(got, ".png") > strings.Index(got, "also, why is this cut?") {
				t.Fatalf("typed %q: want image path before text", got)
			}

			// Simulate Claude Code writing the delivered message to its transcript.
			blocks, _ := json.Marshal([]map[string]any{
				{"type": "text", "text": "[Image #1] also, why is this cut?"},
				{"type": "image", "source": map[string]string{"type": "base64", "media_type": "image/png", "data": att.Data}},
			})
			if mode == "after_turn" {
				appendLine(t, path, `{"type":"user","uuid":"q-delivered","timestamp":"2026-11-29T19:12:00Z","origin":{"kind":"human"},"message":{"role":"user","content":`+string(blocks)+`}}`+"\n")
			} else {
				appendLine(t, path, `{"type":"attachment","uuid":"q-delivered","timestamp":"2026-11-29T19:12:00Z","attachment":{"type":"queued_command","prompt":`+string(blocks)+`,"commandMode":"prompt","origin":{"kind":"human"},"humanTurn":true}}`+"\n")
			}

			// Desktop chat: find the delivered user row and its image attachment.
			out, _ := d.paneChatRequest(context.Background(), proto.ChatRead{Chat: "a"})
			var snap session.Snapshot
			if err := json.Unmarshal(out.(proto.ChatDeltas).Snapshot, &snap); err != nil {
				t.Fatal(err)
			}
			var found *session.Item
			for i := range snap.Content {
				if snap.Content[i].ID == "q-delivered" {
					found = &snap.Content[i]
					break
				}
			}
			if found == nil {
				t.Fatalf("delivered row missing from chat snapshot: %+v", snap.Content)
			}
			if found.Kind != session.KindUserPrompt || !strings.Contains(found.Text, "also, why is this cut?") {
				t.Fatalf("delivered row = %+v", found)
			}
			if len(found.Attachments) != 1 || found.Attachments[0].Kind != "image" || found.Attachments[0].Data != att.Data {
				t.Fatalf("delivered row attachments = %+v, want png image data", found.Attachments)
			}
			// Whole-item fetch also returns the image (used when images exceed ClipBytes).
			wholeRes, _ := d.paneChatRequest(context.Background(), proto.ChatRead{Chat: "a", Item: "q-delivered"})
			var wholeItem session.Item
			if err := json.Unmarshal(wholeRes.(proto.ChatDeltas).Item, &wholeItem); err != nil {
				t.Fatal(err)
			}
			if len(wholeItem.Attachments) != 1 || wholeItem.Attachments[0].Data != att.Data {
				t.Fatalf("whole item attachments = %+v, want png image data", wholeItem.Attachments)
			}

			// Phone app: paneChatEntries has the delivered user row with [Image #1].
			entries, _, ok := d.paneChatEntries("a")
			if !ok {
				t.Fatal("paneChatEntries returned false")
			}
			phoneOK := false
			for _, e := range entries {
				if e.Kind == flow.EntryUser && strings.Contains(e.Text, "[Image #1]") && strings.Contains(e.Text, "also, why is this cut?") {
					phoneOK = true
					break
				}
			}
			if !phoneOK {
				t.Fatalf("phone entries missing delivered image message: %+v", entries)
			}
		})
	}

	// Phone app: an image-only user prompt still renders an [Image #1] marker.
	es, _ := phoneEntries([]session.Item{{
		ID:          "img-only",
		Kind:        session.KindUserPrompt,
		Attachments: []session.Attachment{att},
	}}, "")
	if len(es) != 1 || es[0].Kind != flow.EntryUser || es[0].Text != "[Image #1]" {
		t.Fatalf("phone image-only entry = %+v, want [Image #1]", es)
	}
}
