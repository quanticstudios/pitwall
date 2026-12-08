package council

import (
	"cmp"
	"fmt"
	"strings"

	"github.com/quanticstudios/pitwall/internal/model"
)

// BriefInput is what Brief writes about.
type BriefInput struct {
	Question   string
	Context    model.CouncilContext
	Transcript string // the asking agent's transcript file, "" when unknown
	Base       string // the branch's base ref, "" for origin/HEAD
	Seats      []string
}

// rules end every file a seat reads.
const rules = `Change nothing: no edits, no commits, no commands that change files or
git state. Do this yourself; start no other agents. In plan mode, answer
with your reply; do not leave plan mode.`

// positionRule ends each seat's reply with words the window can compare
// across seats, to count who agrees.
const positionRule = `End with one line "Position: <a few words naming your answer>". If
you agree with another seat, reuse its Position words exactly.
`

// Brief is council/<pane>.md: the question, the picked context and the
// rules every seat gets in round 1.
func Brief(in BriefInput) string {
	var b strings.Builder
	fmt.Fprintf(&b, `# Council

An agent working in this folder asked a council a question. You are one
seat on it, with %s. Answer it yourself. pitwall shows your answer to the
other seats, then the chair writes one verdict for that agent.

%s

## The question

%s
`, list(in.Seats), rules, strings.TrimSpace(in.Question))
	c := in.Context
	if !c.ChatSince.IsZero() || c.Diff || len(c.Files) > 0 {
		b.WriteString("\n## Context\n")
	}
	if !c.ChatSince.IsZero() {
		when := c.ChatSince.Format("2006-01-02 15:04 -0700")
		if in.Transcript == "" {
			fmt.Fprintf(&b, "\nThe asking agent's conversation since %s was picked, but pitwall has no transcript of it; go by the question.\n", when)
		} else {
			fmt.Fprintf(&b, "\nThe asking agent's conversation since %s. Its transcript is\n%s; read it from that time on.\n", when, in.Transcript)
		}
	}
	if c.Diff {
		fmt.Fprintf(&b, `
The branch's changes against its base, uncommitted ones included:

    git log --oneline %[1]s..HEAD
    git diff --merge-base %[1]s
    git status --short
`, cmp.Or(in.Base, "origin/HEAD"))
	}
	if len(c.Files) > 0 {
		b.WriteString("\nFiles to read:\n\n")
		for _, f := range c.Files {
			fmt.Fprintf(&b, "- %s\n", f)
		}
	}
	b.WriteString(`
## Your answer

Answer the question directly: what you would do, the reasons that decide
it, and what you checked. ` + positionRule)
	return b.String()
}

// answers writes each seat's turn of round as a section.
func answers(b *strings.Builder, c model.Council, round int, heading string) {
	for _, s := range c.Seats {
		for _, t := range s.Turns {
			if t.Round == round && t.Text != "" {
				fmt.Fprintf(b, "%s %s\n\n%s\n\n", heading, s.Name, t.Text)
			}
		}
	}
}

// RebuttalBrief is council/<pane>.round2.md: every round 1 answer and
// how to rebut.
func RebuttalBrief(c model.Council) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Council, round 2\n\nThe question:\n\n%s\n\nEvery seat's answer from round 1, yours included:\n\n", strings.TrimSpace(c.Question))
	answers(&b, c, 1, "##")
	fmt.Fprintf(&b, `## Your rebuttal

Read the other seats' answers and reply to them once: where they are
right, where they are wrong and why, and whether that moves your answer.

%s

Start your reply with one line naming the seats you answer:

    Replying to: <seats>

`+positionRule, rules)
	return b.String()
}

// ChairBrief is council/<pane>.verdict.md: both rounds and the verdict's
// form, for the chair.
func ChairBrief(c model.Council) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Council verdict\n\nYou chair this council. Write one verdict from its rounds for the agent that\nasked. Seats: %s.\n\nThe question:\n\n%s\n\n", list(names(c.Seats, true)), strings.TrimSpace(c.Question))
	b.WriteString("## Round 1, answers\n\n")
	answers(&b, c, 1, "###")
	if c.Rounds >= 2 {
		b.WriteString("## Round 2, rebuttals\n\n")
		answers(&b, c, 2, "###")
	}
	fmt.Fprintf(&b, `## Your verdict

%s

Write the verdict in exactly this form; pitwall and the asking agent read
it. List the points every seat ends up agreeing on, then each point the
seats still split on with every seat's vote and reason, then the next
step. Leave out Split when there is none.

    Agreed:
    - <point>
    Split: <point>
    - <seat>: for. <reason>
    - <seat>: against. <reason>
    Next: <the next step, in one line>
`, rules)
	return b.String()
}
