package parliament

import (
	_ "embed"
	"encoding/json"
	"regexp"
	"strings"
)

// PromptVersion names prompts.md and the schemas; each run records it.
const PromptVersion = "v1"

//go:embed prompts.md
var promptsMD string

// prompts are prompts.md's text blocks by the heading above each.
var prompts = func() map[string]string {
	out := map[string]string{}
	md := strings.ReplaceAll(promptsMD, "\r\n", "\n")
	for _, m := range regexp.MustCompile("(?ms)^#### (\\S+)\n\n```text\n(.*?)\n```").FindAllStringSubmatch(md, -1) {
		out[m[1]] = m[2]
	}
	return out
}()

// schemaOf is the schema a role replies in; a repair takes its target's.
func schemaOf(role string) string {
	switch role {
	case "router":
		return "Motion"
	case "clerk":
		return "Docket"
	case "verifier":
		return "Verification"
	case "defend", "challenge":
		return "Reply"
	case "speaker":
		return "Ruling"
	}
	return "Submission"
}

// seatRules hold for every job: a seat is an agent CLI, so what a request to
// a model API would enforce has to be said.
const seatRules = `pitwall runs this job in a read-only session. Change nothing: no edits, no
commits, no commands that change files or git state. Do this yourself; start
no other agents. In plan mode, answer with your reply; do not leave plan mode.
Other jobs run beside yours. Do not look for them: no reading pitwall's own
files, panes or sessions.

To cite evidence, put its ID from the packet in evidenceIds. To cite lines of a
file in this folder that you read yourself, put "file:<path>:<first>-<last>"
there, at most 40 lines; pitwall reads those lines and issues the ID. pitwall
cannot issue an ID for a web page: name it in the text and mark the claim
assumed.

Your whole final reply is the JSON object.`

// speakerRules are what validate refuses a ruling for that the role's prompt
// leaves out.
const speakerRules = `pitwall refuses select or combine while a blocking dispute that names a chosen
option is upheld or open. Mark one dismissed or mitigated only when evidence or
a condition in your answer really clears it, say which, and put the evidence
IDs in that dispute's evidenceIds. If nothing clears it, choose another
verdict. In every text field, say what an option proposes instead of its ID.`

// instructions is a job's instruction file: the base, the role, the lenses,
// the output rule, the schema and what a seat may do. target is the schema's
// name. No text of the user's or of another role goes in here.
func instructions(role, target string, lenses []string) string {
	parts := []string{prompts["base"], prompts[role]}
	for _, l := range lenses {
		parts = append(parts, prompts["lens."+l])
	}
	b, _ := json.Marshal(schemas[target])
	parts = append(parts, prompts["output"], "The schema:\n\n"+string(b), seatRules)
	if role == "speaker" {
		parts = append(parts, speakerRules)
	}
	return strings.Join(parts, "\n\n") + "\n"
}
