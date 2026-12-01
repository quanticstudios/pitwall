package crew

import (
	"strings"

	"github.com/quanticstudios/pitwall/internal/agent"
	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/vt"
)

// ChatPeekLines returns up to n peek lines from a chat snapshot: the latest
// assistant reply text plus any running tool call, falling back to thought or
// live status text before assistant text lands.
func ChatPeekLines(snap session.Snapshot, n int) []ScreenLine {
	textLines, toolLine, thoughtLine, statusLine := ExtractChatPeek(snap)
	if len(textLines) == 0 && thoughtLine != "" {
		for _, ln := range SplitNonBlankLines(thoughtLine) {
			textLines = append(textLines, ScreenLine{Text: ln, Tone: ToneMuted})
		}
	}
	if toolLine == "" {
		toolLine = statusLine
	}
	return FinishPeek(textLines, toolLine, n)
}

// ExtractChatPeek pulls the latest assistant reply lines, any running tool
// call, reasoning text, and live status line from snap's latest turn.
func ExtractChatPeek(snap session.Snapshot) (textLines []ScreenLine, toolLine, thoughtLine, statusLine string) {
	turnRunning := len(snap.Turns) == 0 || snap.Turns[len(snap.Turns)-1].State == session.TurnRunning
	var lastTurnID string
	if len(snap.Turns) > 0 {
		lastTurnID = snap.Turns[len(snap.Turns)-1].ID
	}
	for _, items := range [][]session.Item{snap.Content, snap.Live} {
		for i := range items {
			if items[i].Kind == session.KindUserPrompt && items[i].TurnID != nil && *items[i].TurnID != "" {
				lastTurnID = *items[i].TurnID
			}
		}
	}
	inLastTurn := func(it *session.Item) bool {
		if lastTurnID == "" {
			return true
		}
		return it.TurnID != nil && *it.TurnID == lastTurnID
	}
	var lastText string
	var runningTool *session.ToolCall
	visit := func(items []session.Item) {
		for i := range items {
			it := &items[i]
			switch it.Kind {
			case session.KindUserPrompt:
				lastText = ""
				runningTool = nil
				thoughtLine = ""
			case session.KindAssistantText:
				if inLastTurn(it) && strings.TrimSpace(it.Text) != "" {
					lastText = it.Text
				}
			case session.KindReasoningText, session.KindReasoningSummaryText:
				if inLastTurn(it) && strings.TrimSpace(it.Text) != "" {
					thoughtLine = it.Text
				}
			case session.KindToolCall:
				if turnRunning && inLastTurn(it) && it.Tool != nil && it.Tool.Status == "running" {
					runningTool = it.Tool
				}
			case session.KindSystem:
				if it.ID == session.LiveStatus && strings.TrimSpace(it.Text) != "" {
					statusLine = strings.TrimSpace(it.Text)
				}
			}
		}
	}
	visit(snap.Content)
	visit(snap.Live)
	for _, ln := range SplitNonBlankLines(lastText) {
		textLines = append(textLines, ScreenLine{Text: ln, Tone: TonePlain})
	}
	if runningTool != nil {
		toolLine = RunningToolLine(runningTool)
	}
	return textLines, toolLine, thoughtLine, statusLine
}

// LiveScreenPeek falls back to agent.LiveScreen (reply rows, thought, running
// command, or status, never the input box or footer chrome) when the pane chat
// has no assistant text yet.
func LiveScreenPeek(prov model.Provider, g vt.Grid, toolLine, thoughtLine, statusLine string, n int) []ScreenLine {
	var textLines []ScreenLine
	lv := agent.LiveScreen(prov, g)
	for _, r := range lv.Rows {
		r = strings.TrimRight(r, " \t\u00a0")
		if strings.TrimSpace(r) != "" {
			textLines = append(textLines, ScreenLine{Text: r, Tone: TonePlain})
		}
	}
	if len(textLines) == 0 && lv.Thinking != "" {
		thoughtLine = lv.Thinking
	}
	if toolLine == "" {
		if lv.Command != "" {
			toolLine = "Running " + lv.Command
		} else if verb, detail := agent.SplitStatus(lv.Status); verb != "" {
			statusLine = strings.TrimSpace(verb + " " + detail)
		}
	}
	if len(textLines) == 0 && thoughtLine != "" {
		for _, ln := range SplitNonBlankLines(thoughtLine) {
			textLines = append(textLines, ScreenLine{Text: ln, Tone: ToneMuted})
		}
	}
	if toolLine == "" {
		toolLine = statusLine
	}
	return FinishPeek(textLines, toolLine, n)
}

// FinishPeek trims textLines to fit n lines alongside an optional toolLine.
func FinishPeek(textLines []ScreenLine, toolLine string, n int) []ScreenLine {
	if n <= 0 {
		return nil
	}
	limit := n
	if toolLine != "" {
		limit = max(0, n-1)
	}
	if len(textLines) > limit {
		textLines = textLines[len(textLines)-limit:]
	}
	if toolLine != "" {
		textLines = append(textLines, ScreenLine{Text: toolLine, Tone: ToneBlue})
	}
	if len(textLines) == 0 {
		return nil
	}
	return textLines
}

// SplitNonBlankLines splits s into non-empty lines with trailing spaces trimmed.
func SplitNonBlankLines(s string) []string {
	if s == "" {
		return nil
	}
	raw := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	var out []string
	for _, ln := range raw {
		ln = strings.TrimRight(ln, " \t\u00a0")
		if strings.TrimSpace(ln) != "" {
			out = append(out, ln)
		}
	}
	return out
}

// RunningToolLine formats one human summary line for an active tool call.
func RunningToolLine(c *session.ToolCall) string {
	arg := flow.ToolArg(*c)
	switch c.ToolName {
	case "Bash", "bash", "exec_command", "shell_command", "shell", "run_shell_command", "run_command", "BashOutput":
		if arg != "" {
			return "Running " + arg
		}
		return "Running command"
	case "Read", "read", "read_file", "NotebookRead":
		if arg != "" {
			return "Reading " + arg
		}
		return "Reading file"
	case "Edit", "MultiEdit", "Write", "NotebookEdit", "edit", "write", "write_file", "replace", "apply_patch", "edit_file":
		if arg != "" {
			return "Editing " + arg
		}
		return "Editing file"
	case "Grep", "Glob", "grep", "find", "glob", "search_file_content", "grep_search":
		if arg != "" {
			return "Searching " + arg
		}
		return "Searching"
	default:
		if arg != "" {
			return "Running " + c.ToolName + " " + arg
		}
		if c.ToolName != "" {
			return "Running " + c.ToolName
		}
		return ""
	}
}

// LastScreenLines extracts the last n non-blank lines from a plain shell pane's
// grid g along with a coarse color tone derived from each line's first colored
// cell.
func LastScreenLines(g vt.Grid, n int) []ScreenLine {
	if g.Rows <= 0 || g.Cols <= 0 || len(g.Cells) < g.Rows*g.Cols || n <= 0 {
		return nil
	}
	all := make([]ScreenLine, 0, g.Rows)
	for y := range g.Rows {
		var b strings.Builder
		tone := TonePlain
		for x := range g.Cols {
			c := g.At(x, y)
			if c.Width == 0 {
				continue
			}
			ch := c.Content
			if ch == "" {
				ch = " "
			}
			b.WriteString(ch)
			if tone == TonePlain && strings.TrimSpace(ch) != "" {
				tone = cellTone(c)
			}
		}
		text := strings.TrimRight(b.String(), " \u00a0")
		if strings.TrimSpace(text) == "" {
			continue
		}
		all = append(all, ScreenLine{Text: text, Tone: tone})
	}
	if len(all) > n {
		all = all[len(all)-n:]
	}
	return all
}

func cellTone(c vt.Cell) ScreenTone {
	if c.Attrs&vt.Faint != 0 {
		return ToneMuted
	}
	if c.FG&vt.PaletteFlag != 0 {
		switch c.FG & 0xff {
		case 1, 9:
			return ToneRed
		case 2, 10:
			return ToneGreen
		case 3, 11:
			return ToneYellow
		case 4, 6, 12, 14:
			return ToneBlue
		case 8:
			return ToneMuted
		}
	}
	return TonePlain
}
