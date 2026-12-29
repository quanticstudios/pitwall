package daemon

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/session/codex"
)

// codexReply is a pane chat of a Codex turn that runs, its screen, and
// show, which puts the last 20 rows of body on it, as Codex does under the
// prompt it pins, and reads it.
func codexReply(t *testing.T) (pc *paneChat, show func(body []string), land func(text string)) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	start := `{"timestamp":"2026-12-29T10:00:00Z","type":"event_msg","payload":{"type":"task_started","turn_id":"t1"}}` + "\n"
	if err := os.WriteFile(path, []byte(start), 0o600); err != nil {
		t.Fatal(err)
	}
	pane := &gridPane{}
	l := paneLive{p: pane, act: model.Activity{State: model.StateWorking}}
	pc = &paneChat{id: "a", path: path, prov: model.ProviderCodex, tr: codex.NewRollout(), snap: session.Snapshot{SessionID: "a"}}
	show = func(body []string) {
		t.Helper()
		rows := []string{"› analyze this for me…"}
		if len(body) <= 20 {
			rows = []string{"› analyze this for me", ""}
		}
		for i, r := range body[max(0, len(body)-20):] {
			if len(body) <= 20 && i == 0 {
				rows = append(rows, "• "+r)
				continue
			}
			rows = append(rows, strings.TrimRight("  "+r, " "))
		}
		pane.rows = append(rows, "", "› Ask Codex to do anything", "", "  GPT-6.3 Astra medium · ~")
		pc.catchUp(l)
	}
	land = func(text string) {
		t.Helper()
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		fmt.Fprintf(f, `{"timestamp":"2026-12-29T10:01:00Z","type":"event_msg","payload":{"type":"item_completed","turn_id":"t1","item":{"type":"AgentMessage","id":%q,"content":[{"type":"Text","text":%q}]}}}`+"\n", text[:8], text)
	}
	return pc, show, land
}

// prose is n paragraphs of a row each, numbered from from.
func prose(from, n int) []string {
	var out []string
	for i := range n {
		out = append(out, fmt.Sprintf("Paragraph number %d says something of its own.", from+i), "")
	}
	return out[:len(out)-1]
}

func liveText(pc *paneChat) string {
	for _, it := range pc.snap.Live {
		if it.ID == liveReply {
			return it.Text
		}
	}
	return ""
}

// The user was at the terminal while Codex wrote more than a screen: the
// chat keeps what it had, marks the gap, and follows the reply again.
func TestPaneChatLiveGap(t *testing.T) {
	pc, show, land := codexReply(t)
	body := prose(1, 30)
	show(body[:9])
	if got := liveText(pc); !strings.HasSuffix(got, "Paragraph number 5 says something of its own.") {
		t.Fatalf("before the gap: %q", got)
	}
	show(body[:41])
	if got := liveText(pc); strings.Contains(got, "…") {
		t.Errorf("a gap at the first screen that does not fit: %q", got)
	}
	pc.lv.lost = pc.lv.lost.Add(-gapAfter)
	show(body[:41])
	show(body[:43]) // and on from there, a row at a time
	got := liveText(pc)
	if !strings.HasPrefix(got, "Paragraph number 1 ") || !strings.Contains(got, "number 5 says something of its own.\n\n…\n\nParagraph number 1") ||
		!strings.HasSuffix(got, "Paragraph number 22 says something of its own.") || strings.Count(got, "number 20 ") != 1 {
		t.Errorf("after the gap: %q", got)
	}
	// A second gap takes the first one's place.
	show(body)
	pc.lv.lost = pc.lv.lost.Add(-gapAfter)
	show(body)
	if got := liveText(pc); strings.Count(got, "…") != 1 || !strings.HasSuffix(got, "number 30 says something of its own.") || strings.Contains(got, "number 22 ") && !strings.Contains(got, "number 21 ") {
		t.Errorf("after two gaps: %q", got)
	}
	land(strings.Join(body, "\n"))
	show(body)
	if got := liveText(pc); got != "" {
		t.Errorf("the reply landed, live still has %q", got)
	}
}

// A chat first opened mid-reply shows the screen's part of it, and drops
// it once the whole reply lands.
func TestPaneChatLiveOpenedLate(t *testing.T) {
	pc, show, land := codexReply(t)
	body := prose(1, 30)
	show(body[:41])
	pc.lv.lost = pc.lv.lost.Add(-gapAfter)
	show(body[:43])
	if got := liveText(pc); !strings.HasPrefix(got, "…\n\nParagraph number 1") || !strings.HasSuffix(got, "number 22 says something of its own.") {
		t.Errorf("opened late: %q", got)
	}
	land(strings.Join(body, "\n"))
	show(body[:43])
	if got := liveText(pc); got != "" {
		t.Errorf("the reply landed, live still has %q", got)
	}
}

// The rows read last are of a message that landed since: the reply on
// screen is a new one, which the chat shows without them.
func TestPaneChatLiveGapNewMessage(t *testing.T) {
	pc, show, land := codexReply(t)
	first := []string{"I'll read the linked message first."}
	show(first)
	land(first[0])
	show(first)
	body := prose(1, 30)
	show(body[:41])
	pc.lv.lost = pc.lv.lost.Add(-gapAfter)
	show(body[:41])
	if got := liveText(pc); !strings.HasPrefix(got, "…\n\nParagraph number 1") || !strings.HasSuffix(got, "number 21 says something of its own.") {
		t.Errorf("a new message after a gap: %q", got)
	}
}

// Codex draws a table over at new widths as its rows come in: the chat
// goes on from the rows above the table, with no gap and no old copy.
func TestPaneChatLiveTable(t *testing.T) {
	pc, show, _ := codexReply(t)
	body := prose(1, 9)
	show(body)
	narrow := append(slices.Clone(body), "", " Part    State", "━━━━━━  ━━━━━━━", " One     Done")
	show(narrow)
	wide := append(slices.Clone(body), "", " Part                 State", "━━━━━━━━━━━━━━━━━━━  ━━━━━━━", " One                  Done", "───────────────────  ───────", " A longer part name   Open")
	show(wide)
	got := liveText(pc)
	if !strings.HasPrefix(got, "Paragraph number 1 ") || !strings.Contains(got, "A longer part name") || strings.Count(got, "Part") != 1 || strings.Contains(got, "…") {
		t.Errorf("a table drawn over: %q", got)
	}
}

// An agent that waits on a prompt fills its screen with that, not a reply.
func TestPaneChatLiveNoGapWaiting(t *testing.T) {
	pc, show, _ := codexReply(t)
	show(prose(1, 5))
	was := liveText(pc)
	pc.lv.lost = time.Now().Add(-time.Hour)
	l := paneLive{p: &gridPane{rows: []string{"  Would you like to run this command?", "", "› 1. Yes", "  2. No"}}, act: model.Activity{State: model.StatePendingApproval}}
	pc.live(l, l.p.Snapshot())
	if got := liveText(pc); got != was {
		t.Errorf("while the agent waits: %q", got)
	}
}
