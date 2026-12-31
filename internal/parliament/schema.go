package parliament

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
)

// schema is the part of JSON Schema a reply needs: every property is
// required, unknown keys are refused, and null stands for nothing.
type schema struct {
	kind     string // string, boolean, integer, array or object
	enum     []string
	items    *schema
	props    []prop
	nullable bool
	max      int // an integer runs from 0 to max
}

type prop struct {
	name string
	s    schema
}

var (
	str  = schema{kind: "string"}
	flag = schema{kind: "boolean"}
	ids  = list(str)
	// level is a 0 to 2 rating.
	level = schema{kind: "integer", max: 2}
)

func choice(xs ...string) schema { return schema{kind: "string", enum: xs} }
func list(s schema) schema       { return schema{kind: "array", items: &s} }
func orNull(s schema) schema     { s.nullable = true; return s }
func obj(ps ...prop) schema      { return schema{kind: "object", props: ps} }

// Domains are the domains a motion can have.
var Domains = []string{"general", "architecture", "implementation", "debugging", "startup", "pricing", "design", "research", "strategy", "writing"}

var (
	domain    = choice(Domains...)
	severity  = choice("minor", "material", "blocking")
	criterion = obj(prop{"label", str}, prop{"kind", choice("hard", "preference")}, prop{"sourceSpan", orNull(str)}, prop{"check", str})
	claim     = obj(prop{"text", str}, prop{"basis", choice("given", "observed", "inferred", "assumed", "proposed")}, prop{"evidenceIds", ids}, prop{"criterionIds", ids})
	objection = obj(prop{"target", str}, prop{"consequence", str}, prop{"check", str}, prop{"criterionIds", ids}, prop{"evidenceIds", ids}, prop{"severity", severity})
	issue     = obj(prop{"question", str}, prop{"proposalIds", ids}, prop{"submissionIds", ids}, prop{"objectionIds", ids}, prop{"criterionIds", ids},
		prop{"support", str}, prop{"counter", str}, prop{"evidenceIds", ids}, prop{"impact", str}, prop{"check", str}, prop{"severity", severity},
		prop{"type", choice("fact", "constraint", "tradeoff", "preference", "missing_input")})
)

// schemas are the replies' shapes, by the names in the prompts' table.
var schemas = map[string]schema{
	"Motion": obj(prop{"domain", domain}, prop{"secondary", orNull(domain)}, prop{"kind", choice("answer", "decide", "produce", "diagnose", "evaluate")},
		prop{"objective", str}, prop{"proposal", orNull(str)}, prop{"hasProposal", flag}, prop{"criteria", list(criterion)},
		prop{"complexity", level}, prop{"consequence", level}, prop{"uncertainty", level},
		prop{"evidenceNeeded", flag}, prop{"testable", flag}, prop{"missingInputs", ids}),
	"Submission": obj(prop{"summary", str}, prop{"proposal", orNull(str)}, prop{"claims", list(claim)}, prop{"objections", list(objection)},
		prop{"assumptions", ids}, prop{"checks", ids}, prop{"reversal", str}),
	"Docket": obj(prop{"issues", list(issue)},
		prop{"dispositions", list(obj(prop{"objectionId", str}, prop{"status", choice("duplicate", "minor", "out_of_scope")}, prop{"duplicateOf", orNull(str)}, prop{"reason", str}))},
		prop{"commonGround", list(claim)},
		prop{"uniqueFindings", list(obj(prop{"submissionId", str}, prop{"finding", str}, prop{"evidenceIds", ids}))},
		prop{"missingCoverage", ids}),
	"Verification": obj(prop{"issueId", str}, prop{"finding", choice("supports", "contradicts", "mixed", "unknown")}, prop{"claimChecked", str},
		prop{"observation", str}, prop{"evidenceIds", ids}, prop{"limits", ids}, prop{"nextCheck", orNull(str)}),
	"Reply": obj(prop{"issueId", str}, prop{"position", choice("maintain", "revise", "concede", "undetermined")}, prop{"strongestOtherPoint", str},
		prop{"response", str}, prop{"newClaims", list(claim)}, prop{"evidenceIds", ids}, prop{"concession", orNull(str)}, prop{"remainingGap", orNull(str)},
		prop{"revision", orNull(obj(prop{"parentProposalId", str}, prop{"proposal", str}))}),
	"Ruling": obj(prop{"verdict", choice("select", "combine", "reject_all", "needs_input", "inconclusive")}, prop{"selectedIds", ids}, prop{"answer", str}, prop{"rationale", str},
		prop{"alternatives", list(obj(prop{"proposalId", str}, prop{"reason", str}))},
		prop{"criteria", list(obj(prop{"criterionId", str}, prop{"status", choice("met", "failed", "unknown", "tradeoff")}, prop{"reason", str}, prop{"evidenceIds", ids}))},
		prop{"disputes", list(obj(prop{"issueId", str}, prop{"resolution", choice("upheld", "dismissed", "mitigated", "open")}, prop{"reason", str}, prop{"evidenceIds", ids}))},
		prop{"dissent", orNull(str)}, prop{"reversal", orNull(str)}, prop{"uncertainties", ids}, prop{"evidenceIds", ids}, prop{"nextStep", orNull(str)},
		prop{"question", orNull(str)}, prop{"closeCall", flag}),
}

// MarshalJSON writes s as JSON Schema.
func (s schema) MarshalJSON() ([]byte, error) {
	m := map[string]any{"type": s.kind}
	switch s.kind {
	case "string":
		if s.enum != nil {
			m["enum"] = s.enum
		}
	case "integer":
		m["minimum"], m["maximum"] = 0, s.max
	case "array":
		m["items"] = s.items
	case "object":
		ps, req := map[string]schema{}, []string{}
		for _, p := range s.props {
			ps[p.name], req = p.s, append(req, p.name)
		}
		m["properties"], m["required"], m["additionalProperties"] = ps, req, false
	}
	if s.nullable {
		m = map[string]any{"anyOf": []any{m, map[string]any{"type": "null"}}}
	}
	return json.Marshal(m)
}

// check lists what is wrong with v, a value encoding/json decoded.
func (s schema) check(v any, at string) []string {
	bad := func(want string) []string { return []string{fmt.Sprintf("%s: want %s", at, want)} }
	if v == nil {
		if s.nullable {
			return nil
		}
		return bad(s.kind + ", not null")
	}
	switch s.kind {
	case "string":
		x, ok := v.(string)
		if !ok {
			return bad("a string")
		}
		if s.enum != nil && !slices.Contains(s.enum, x) {
			return bad("one of " + strings.Join(s.enum, ", "))
		}
	case "boolean":
		if _, ok := v.(bool); !ok {
			return bad("true or false")
		}
	case "integer":
		if x, ok := v.(float64); !ok || x != math.Trunc(x) || x < 0 || x > float64(s.max) {
			return bad(fmt.Sprintf("an integer from 0 to %d", s.max))
		}
	case "array":
		xs, ok := v.([]any)
		if !ok {
			return bad("a list")
		}
		var out []string
		for i, x := range xs {
			out = append(out, s.items.check(x, fmt.Sprintf("%s[%d]", at, i))...)
		}
		return out
	case "object":
		m, ok := v.(map[string]any)
		if !ok {
			return bad("an object")
		}
		var out []string
		known := map[string]bool{}
		for _, p := range s.props {
			known[p.name] = true
			x, ok := m[p.name]
			if !ok {
				out = append(out, at+"."+p.name+": missing")
				continue
			}
			out = append(out, p.s.check(x, at+"."+p.name)...)
		}
		for k := range m {
			if !known[k] {
				out = append(out, at+"."+k+": unknown key")
			}
		}
		slices.Sort(out) // why: map order would reorder a repair's error list
		return out
	}
	return nil
}

// parse reads the JSON object in reply against the named schema. A CLI agent
// often puts a code fence or a sentence around its object, so only the
// object counts.
func parse(reply, name string) (string, []string) {
	i, j := strings.IndexByte(reply, '{'), strings.LastIndexByte(reply, '}')
	if i < 0 || j < i {
		return "", []string{"the reply has no JSON object"}
	}
	body := reply[i : j+1]
	var v any
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		return "", []string{"not valid JSON: " + err.Error()}
	}
	return body, schemas[name].check(v, name)
}

// decode reads a checked reply.
func decode[T any](reply string) T {
	var v T
	_ = json.Unmarshal([]byte(reply), &v) // checked against its schema when it came in
	return v
}

func encode(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
