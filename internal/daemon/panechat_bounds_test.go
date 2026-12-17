package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/session"
)

// paneTranscript points pane a of a remoteDaemon at a transcript holding
// s, and is its path and a ChatRead of the pane's chat.
func paneTranscript(t *testing.T, s string) (*Daemon, string, func(proto.ChatRead) proto.ChatDeltas) {
	t.Helper()
	d, _, _ := remoteDaemon(t)
	path := filepath.Join(t.TempDir(), "s.jsonl")
	if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	d.st.Panes[0].Transcript = path
	d.mu.Unlock()
	return d, path, func(m proto.ChatRead) proto.ChatDeltas {
		t.Helper()
		m.Chat = "a"
		r, _ := d.chatRequest(context.Background(), m)
		out, ok := r.(proto.ChatDeltas)
		if !ok {
			t.Fatalf("read %+v: %+v", m, r)
		}
		return out
	}
}

// bigTurn is one turn's prompt and n Bash calls with their results, each
// result out.
func bigTurn(n int, out string) string {
	return `{"type":"user","uuid":"p0","timestamp":"2026-11-18T10:00:00Z","message":{"role":"user","content":"go"}}` + "\n" + calls(0, n, out)
}

// calls are Bash calls from..from+n of a turn with their results, each
// result out.
func calls(from, n int, out string) string {
	o, _ := json.Marshal(out)
	var b strings.Builder
	for i := from; i < from+n; i++ {
		fmt.Fprintf(&b, `{"type":"assistant","uuid":"a%[1]d","timestamp":"2026-11-18T10:00:01Z","message":{"id":"m%[1]d","model":"claude-opus-5-5","content":[{"type":"tool_use","id":"t%[1]d","name":"Bash","input":{"command":"echo %[1]d"}}]}}
{"type":"user","uuid":"r%[1]d","timestamp":"2026-11-18T10:00:02Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t%[1]d","content":%[2]s}]}}
`, i, o)
	}
	return b.String()
}

// TestPaneChatSubagentDeltas: a subagent's 600 calls leave deltas that
// stay small, each carrying a bounded share of the calls, and recent
// holds no more than read can serve; the Task still names every call.
func TestPaneChatSubagentDeltas(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s.jsonl")
	head := `{"type":"user","uuid":"p1","timestamp":"2026-11-19T20:40:00Z","origin":{"kind":"human"},"message":{"role":"user","content":"count lines"}}
{"type":"assistant","uuid":"a1","timestamp":"2026-11-19T20:40:01Z","message":{"id":"m1","model":"claude-sonnet-5-5","content":[{"type":"tool_use","id":"ag","name":"Agent","input":{"description":"Count lines","subagent_type":"general-purpose"}}]}}
`
	os.WriteFile(path, []byte(head), 0o600)
	sub := filepath.Join(dir, "s", "subagents")
	os.MkdirAll(sub, 0o700)
	os.WriteFile(filepath.Join(sub, "agent-x1.meta.json"), []byte(`{"agentType":"general-purpose","toolUseId":"ag"}`), 0o600)
	var b strings.Builder
	pad := strings.Repeat("p", 400)
	for i := range 600 {
		fmt.Fprintf(&b, `{"type":"assistant","isSidechain":true,"agentId":"x1","timestamp":"2026-11-19T20:40:03Z","message":{"id":"s%[1]d","model":"claude-sonnet-5-5","content":[{"type":"tool_use","id":"b%[1]d","name":"Bash","input":{"command":"wc -l notes%[1]d.txt %[2]s"}}]}}
{"type":"user","isSidechain":true,"agentId":"x1","timestamp":"2026-11-19T20:40:04Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"b%[1]d","content":"%[1]d notes.txt %[2]s"}]}}
`, i, pad)
	}
	os.WriteFile(filepath.Join(sub, "agent-x1.jsonl"), []byte(b.String()), 0o600)

	d, _, _ := remoteDaemon(t)
	d.mu.Lock()
	d.st.Panes[0].Transcript = path
	d.mu.Unlock()
	for range 2 { // the first read finds the Agent call, the second its subagent's file
		if r, _ := d.chatRequest(context.Background(), proto.ChatRead{Chat: "a"}); r == nil {
			t.Fatal("no reply")
		}
	}
	pc, _, _ := d.paneChatOf("a")
	pc.mu.Lock()
	defer pc.mu.Unlock()
	total, biggest := 0, 0
	for _, dl := range pc.recent {
		j, _ := json.Marshal(dl)
		total, biggest = total+len(j), max(biggest, len(j))
	}
	if biggest > 64<<10 || total > 2*recentBytes+biggest {
		t.Fatalf("recent: %d deltas, %d bytes, the biggest %d bytes", len(pc.recent), total, biggest)
	}
	var task *session.ToolCall
	for _, it := range pc.snap.Content {
		if it.Tool != nil && it.Tool.ToolName == "Agent" {
			task = it.Tool
		}
	}
	if task == nil || len(task.SubagentTools) != 600 || len(task.SubagentCalls) == 0 || len(task.SubagentCalls) > session.SubagentCallsKept {
		t.Fatalf("task: %+v", task)
	}
	if last := task.SubagentCalls[len(task.SubagentCalls)-1]; last.CallID != "b599" || last.Status != "completed" {
		t.Fatalf("newest call %+v: want b599, completed", last)
	}
}

// TestChatRecentBytes: a managed chat's recent keeps what read can serve,
// by bytes as well as by count, and every delta a publish still owes.
func TestChatRecentBytes(t *testing.T) {
	c := &chat{id: "c", snap: session.Snapshot{SessionID: "c"}}
	big := strings.Repeat("x", 200<<10)
	add := func(i int) {
		c.reduce(session.Event{Type: session.EventContent, ItemID: fmt.Sprint("i", i), Kind: session.KindSystem, Text: big})
	}
	for i := range 100 {
		add(i)
		c.published = c.seq
	}
	if n := len(c.recent); n == 0 || n*len(big) > 2*recentBytes+len(big) {
		t.Fatalf("recent holds %d deltas of %d bytes", n, len(big))
	}
	for i := range 50 { // none published
		add(100 + i)
	}
	if int64(len(c.recent)) < c.seq-c.published {
		t.Fatalf("recent holds %d deltas, a publish owes %d", len(c.recent), c.seq-c.published)
	}
}

// TestPaneChatBigTurnReadsOnce: a tail whose one turn holds more than
// retailItems items, or more than retailBytes of lines that show nothing,
// is read once; the next read answers with deltas.
func TestPaneChatBigTurnReadsOnce(t *testing.T) {
	nothing := `{"type":"file-history-snapshot","messageId":"x","snapshot":{"data":"` + strings.Repeat("n", 1<<20) + `"}}` + "\n"
	for name, s := range map[string]string{
		"items": bigTurn(retailItems+100, "ok"),
		"bytes": bigTurn(1, "ok") + strings.Repeat(nothing, retailBytes>>20+1),
	} {
		t.Run(name, func(t *testing.T) {
			_, _, read := paneTranscript(t, s)
			first := read(proto.ChatRead{})
			if first.Snapshot == nil {
				t.Fatalf("first read: %+v", first)
			}
			if again := read(proto.ChatRead{After: first.Seq}); again.Snapshot != nil {
				t.Fatalf("an unchanged transcript read its tail again: older %d", again.Older)
			}
		})
	}
}

// TestChatReadOffTheLoop: a ChatRead that waits does not hold up what the
// same connection sends after it.
func TestChatReadOffTheLoop(t *testing.T) {
	d, _, read := paneTranscript(t, turnLines(0, "ok"))
	read(proto.ChatRead{})
	pc, _, _ := d.paneChatOf("a")
	pc.mu.Lock()
	locked := true
	defer func() {
		if locked {
			pc.mu.Unlock()
		}
	}()
	server, client := net.Pipe()
	defer client.Close()
	client.SetDeadline(time.Now().Add(10 * time.Second))
	go d.serveConn(context.Background(), server)
	c := proto.NewConn(client)
	for _, m := range []any{proto.Hello{Kind: "cli", Version: proto.Version, Level: proto.Level}, proto.ChatRead{Chat: "a"}, proto.Text{Pane: "a"}} {
		if err := c.Send(m); err != nil {
			t.Fatal(err)
		}
	}
	for got := false; !got; {
		m, err := c.Recv()
		if err != nil {
			t.Fatalf("no reply to Text while a ChatRead waits: %v", err)
		}
		if _, ok := m.(proto.ChatDeltas); ok {
			t.Fatal("the ChatRead answered while its chat was locked")
		}
		_, got = m.(proto.TextResult)
	}
	pc.mu.Unlock()
	locked = false
	for {
		m, err := c.Recv()
		if err != nil {
			t.Fatalf("no reply to the ChatRead: %v", err)
		}
		if _, ok := m.(proto.ChatDeltas); ok {
			return
		}
	}
}

// TestPaneChatShrunk: a transcript rewritten shorter reads as a new chat
// instead of panicking.
func TestPaneChatShrunk(t *testing.T) {
	_, path, read := paneTranscript(t, turnLines(0, "ok")+turnLines(1, strings.Repeat("o", 10000)))
	first := read(proto.ChatRead{})
	if err := os.WriteFile(path, []byte(turnLines(7, "ok")), 0o600); err != nil {
		t.Fatal(err)
	}
	got := read(proto.ChatRead{After: first.Seq})
	var s session.Snapshot
	if json.Unmarshal(got.Snapshot, &s); len(s.Content) == 0 || s.Content[0].ID != "p7" {
		t.Fatalf("after the rewrite: %+v", s.Content)
	}
}

// TestWindowBigItem: an item still over snapBytes once cut is a snapshot
// of its own, not an empty one with a cursor that never moves.
func TestWindowBigItem(t *testing.T) {
	big := session.Item{ID: "big", Kind: session.KindToolCall, Tool: &session.ToolCall{ToolName: "Bash",
		Input: json.RawMessage(`{"edits":["` + strings.Repeat("e", snapBytes+1000) + `"]}`)}}
	items := []session.Item{{ID: "a", Kind: session.KindSystem}, big}
	if from := window(items, 2); from != 1 {
		t.Fatalf("window from %d, want 1", from)
	}
	if from := window(items, 1); from != 0 {
		t.Fatalf("page window from %d, want 0", from)
	}
}

// TestPaneChatWindow: a pane chat's tail grown past snapBytes once cut
// comes as its newest items up to snapBytes, and pages reach every item
// once; the turn cut in two has one summary, the newer part's.
func TestPaneChatWindow(t *testing.T) {
	out := strings.Repeat("o\n", 20000) // 40 KB, cut to 16
	_, path, read := paneTranscript(t, bigTurn(50, out))
	read(proto.ChatRead{})
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	const n = 300
	for i := 50; i < n; i += 50 { // under tailBytes unread a read: it reads on
		f.WriteString(calls(i, 50, out))
		read(proto.ChatRead{})
	}
	f.Close()
	first := read(proto.ChatRead{})
	var s session.Snapshot
	json.Unmarshal(first.Snapshot, &s)
	if len(first.Snapshot) > snapBytes+(64<<10) || first.Older == 0 || len(s.Content) == n+1 {
		t.Fatalf("snapshot %d bytes, %d items, older %d", len(first.Snapshot), len(s.Content), first.Older)
	}
	all, turns := s.Content, s.Turns
	for before := first.Older; before > 0; {
		p := read(proto.ChatRead{Before: before})
		var ps session.Snapshot
		json.Unmarshal(p.Snapshot, &ps)
		if p.Page != before || p.Older >= before || len(ps.Content) == 0 || len(p.Snapshot) > snapBytes+(64<<10) {
			t.Fatalf("page before %d: older %d, %d items, %d bytes", before, p.Older, len(ps.Content), len(p.Snapshot))
		}
		all, turns, before = append(ps.Content, all...), append(ps.Turns, turns...), p.Older
	}
	seen := map[string]bool{}
	for _, it := range all {
		if seen[it.ID] {
			t.Fatalf("%s came twice", it.ID)
		}
		seen[it.ID] = true
	}
	if len(all) != n+1 || all[0].ID != "p0" || all[len(all)-1].ID != fmt.Sprint("t", n-1) {
		t.Fatalf("paged %d items, %s to %s", len(all), all[0].ID, all[len(all)-1].ID)
	}
	if len(turns) != 1 || turns[0].ID != "p0" {
		t.Fatalf("turns %+v: want p0 once", turns)
	}
}

// TestChatItemBytes: an item asked for whole stays within itemBytes in
// all, however many of its fields are long.
func TestChatItemBytes(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("l", itemBytes)
	in, _ := json.Marshal(map[string]string{"command": long, "description": long})
	c := &chat{id: "c", snap: session.Snapshot{SessionID: "c", Content: []session.Item{{ID: "i", Kind: session.KindToolCall,
		Tool: &session.ToolCall{ToolName: "Bash", Input: in, Output: long, Diff: long}}}}}
	out, err := c.read(proto.ChatRead{Item: "i"})
	if err != nil || len(out.Item) > itemBytes+(64<<10) {
		t.Fatalf("item: %d bytes, %v", len(out.Item), err)
	}
}
