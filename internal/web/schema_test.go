package web

// The web protocol's JSON Schema (docs/web-protocol.schema.json) checked
// against aide's delta fixtures and against the examples in
// docs/web-protocol.md. Go's stdlib has no JSON Schema validator, so this
// file has a small one for the keywords the schema uses, and a test that
// fails when the schema uses any other.

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"

	chat "github.com/quanticstudios/pitwall/internal/session"
)

const (
	schemaFile   = "../../docs/web-protocol.schema.json"
	docFile      = "../../docs/web-protocol.md"
	fixtureGlob  = "../session/testdata/session-deltas/*.json"
	minFixtures  = 3
	minExamples  = 30
	defsRefStart = "#/$defs/"
)

// checked are the keywords validate enforces; annotations are the ones it
// may skip. Anything else in the schema fails TestSchemaKeywords.
var (
	checked = map[string]bool{
		"$ref": true, "type": true, "enum": true, "const": true, "required": true,
		"properties": true, "additionalProperties": true, "items": true,
		"oneOf": true, "minimum": true, "maximum": true, "maxItems": true, "minLength": true,
	}
	annotations = map[string]bool{
		"$schema": true, "$id": true, "$defs": true, "title": true, "description": true, "deprecated": true,
	}
)

type schema = map[string]any

func load(t *testing.T, path string) any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var v any
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return v
}

func loadSchema(t *testing.T) schema {
	t.Helper()
	return load(t, schemaFile).(schema)
}

func TestArkeV050WebSocket(t *testing.T) {
	// Copy of Arke's api/schemas/pitwall-v0.5.0.web-protocol.schema.json.
	legacy := load(t, "testdata/arke-v0.5.0.web-protocol.schema.json").(schema)
	f := newFakeChats(t)
	s, hs := newServer(t, fixed(goodToken))
	s.Chats = f
	c, _ := dial(t, hs, "", "")
	other, _ := dial(t, hs, "", "")
	check := func(root schema, frame map[string]any) {
		t.Helper()
		// Decode the marshaled frame so integers and slices match the validator's
		// JSON types on both sides of the connection.
		var value any
		if err := json.Unmarshal(mustJSON(frame), &value); err != nil {
			t.Fatal(err)
		}
		if errs := validate(root, root, value, "frame"); len(errs) != 0 {
			t.Fatalf("%s: %v", mustJSON(frame), errs)
		}
	}
	send := func(frame map[string]any) {
		check(legacy, frame)
		check(schemaRoot(t), frame)
		c.send(t, frame)
	}
	recv := func(kind string) map[string]any {
		frame := c.json(t)
		check(legacy, frame)
		if frame["type"] != kind {
			t.Fatalf("got %v, want %s", frame, kind)
		}
		return frame
	}
	hello := hi(goodToken, Protocol)
	hello["client"] = map[string]string{"name": "arke", "version": "0.5.0"}
	send(hello)
	recv("welcome")
	hello["extendedChatFrames"] = true
	check(schemaRoot(t), hello)
	other.send(t, hello)
	other.json(t) // welcome
	other.send(t, subscribe("extended", 0))
	other.json(t) // result
	other.json(t) // initial snapshot

	send(subscribe("old", 0))
	recv("result")
	recv("deltas")
	permission, question := "Read a directory", "Choose a color"
	attachments := []chat.Attachment{
		{ID: "g", Kind: "image", MimeType: "image/gif", Name: "example.gif", Data: "R0lGODlh", SizeBytes: 6},
		{ID: "d", Kind: "document", MimeType: "application/pdf", Name: "example.pdf", Data: "JVBERg==", SizeBytes: 4},
		{ID: "u", Kind: "uploaded", Name: "upload.pdf", UploadID: "123"},
		{ID: "t", Kind: "pasted-text", Name: "notes.txt", Text: "legacy attachment"},
	}
	queued := mustJSON(map[string]any{"queuedInputs": []chat.QueuedInput{{ID: "queued", Text: "queued", CreatedAt: "t", Attachments: attachments, Recipients: []string{}}}})
	f.push(t, []chat.Delta{
		{Type: chat.DeltaSessionPatch, Set: json.RawMessage(`{"permissionMode":"readOnly"}`)},
		{Type: chat.DeltaSessionPatch, Set: queued},
		{Type: chat.DeltaItemAdd, Item: &chat.Item{ID: "prompt", Kind: chat.KindUserPrompt, Text: "Attached", Attachments: attachments, UpdatedAt: "t"}},
		{Type: chat.DeltaApprovalAdd, Approval: &chat.Approval{ID: "permit", RequestType: chat.RequestPermission, Detail: &permission}},
		{Type: chat.DeltaApprovalAdd, Approval: &chat.Approval{ID: "form", RequestType: chat.RequestMCPElicitation, Detail: &question}},
	})
	if got := string(mustJSON(recv("deltas"))); !strings.Contains(got, `"legacy attachment"`) {
		t.Fatalf("legacy subscriber lost older attachment: %s", got)
	}
	if got := string(mustJSON(other.json(t))); !strings.Contains(got, `"requestType":"mcp-elicitation"`) || !strings.Contains(got, `"permissionMode":"readOnly"`) || !strings.Contains(got, `"image/gif"`) {
		t.Fatalf("extended subscriber lost current fields: %s", got)
	}
	for _, after := range []int{0, 1} {
		send(map[string]any{"type": "read", "id": fmt.Sprint(after), "sessionId": f.id, "after": after})
		if frame := recv("result"); frame["ok"] != true {
			t.Fatalf("read: %v", frame)
		}
	}
	send(subscribe("resubscribe", 0))
	recv("result")
	recv("deltas")
}

// validate returns why v does not match s, nil when it does. root holds
// the $defs that $ref points into.
func validate(root, s schema, v any, at string) []string {
	if ref, ok := s["$ref"].(string); ok {
		def, ok := root["$defs"].(schema)[strings.TrimPrefix(ref, defsRefStart)].(schema)
		if !ok || !strings.HasPrefix(ref, defsRefStart) {
			return []string{at + ": unresolved $ref " + ref}
		}
		return validate(root, def, v, at)
	}
	if ts, ok := s["type"]; ok && !hasType(ts, v) {
		return []string{fmt.Sprintf("%s: %s is not %v", at, kind(v), ts)}
	}
	if c, ok := s["const"]; ok && !reflect.DeepEqual(c, v) {
		return []string{fmt.Sprintf("%s: %v is not %v", at, v, c)}
	}
	if e, ok := s["enum"].([]any); ok && !contains(e, v) {
		return []string{fmt.Sprintf("%s: %v is not one of %v", at, v, e)}
	}
	var errs []string
	if m, ok := s["minimum"].(float64); ok {
		if n, isNum := v.(float64); isNum && n < m {
			errs = append(errs, fmt.Sprintf("%s: %v is below %v", at, n, m))
		}
	}
	if m, ok := s["minLength"].(float64); ok {
		if str, isStr := v.(string); isStr && float64(len([]rune(str))) < m {
			errs = append(errs, fmt.Sprintf("%s: %q is shorter than %v", at, str, m))
		}
	}
	if m, ok := s["maximum"].(float64); ok {
		if n, isNum := v.(float64); isNum && n > m {
			errs = append(errs, fmt.Sprintf("%s: %v is above %v", at, n, m))
		}
	}
	if obj, ok := v.(map[string]any); ok {
		for _, r := range asSlice(s["required"]) {
			if _, ok := obj[r.(string)]; !ok {
				errs = append(errs, fmt.Sprintf("%s: missing %q", at, r))
			}
		}
		props, _ := s["properties"].(schema)
		for _, k := range sortedKeys(obj) {
			if p, ok := props[k].(schema); ok {
				errs = append(errs, validate(root, p, obj[k], at+"."+k)...)
				continue
			}
			switch extra := s["additionalProperties"].(type) {
			case bool:
				if !extra {
					errs = append(errs, fmt.Sprintf("%s: unknown key %q", at, k))
				}
			case schema:
				errs = append(errs, validate(root, extra, obj[k], at+"."+k)...)
			}
		}
	}
	if maxItems, ok := s["maxItems"].(float64); ok && len(asSlice(v)) > int(maxItems) {
		errs = append(errs, fmt.Sprintf("%s: more than %.0f items", at, maxItems))
	}
	if items, ok := s["items"].(schema); ok {
		for i, x := range asSlice(v) {
			errs = append(errs, validate(root, items, x, fmt.Sprintf("%s[%d]", at, i))...)
		}
	}
	if alts, ok := s["oneOf"].([]any); ok {
		errs = append(errs, oneOf(root, alts, v, at)...)
	}
	return errs
}

// oneOf passes when exactly one of alts matches. When none does, it
// reports the errors of the one alternative whose const keys match v (its
// "type" or "ok"), so a delta with a bad field names that field and not 19
// mismatched types.
func oneOf(root schema, alts []any, v any, at string) []string {
	matched, claimed := 0, 0
	var claimErrs []string
	for _, a := range alts {
		errs := validate(root, a.(schema), v, at)
		if len(errs) == 0 {
			matched++
		} else if claims(root, a.(schema), v) {
			claimed++
			claimErrs = errs
		}
	}
	switch {
	case matched == 1:
		return nil
	case matched > 1:
		return []string{fmt.Sprintf("%s: matches %d of oneOf, want 1", at, matched)}
	case claimed == 1:
		return claimErrs
	default:
		return []string{fmt.Sprintf("%s: matches none of %d alternatives", at, len(alts))}
	}
}

// claims reports whether v has every const key of s with its value, or
// whether one alternative of s's oneOf claims it.
func claims(root, s schema, v any) bool {
	if ref, ok := s["$ref"].(string); ok {
		return claims(root, root["$defs"].(schema)[strings.TrimPrefix(ref, defsRefStart)].(schema), v)
	}
	obj, _ := v.(map[string]any)
	props, _ := s["properties"].(schema)
	found := false
	for k, p := range props {
		if c, ok := p.(schema)["const"]; ok {
			if !reflect.DeepEqual(obj[k], c) {
				return false
			}
			found = true
		}
	}
	if found {
		// Successful result frames share their envelope. A result with a
		// required payload key only claims frames with that key.
		dataSchema, _ := props["data"].(schema)
		data, _ := obj["data"].(map[string]any)
		for _, key := range asSlice(dataSchema["required"]) {
			if _, ok := data[key.(string)]; !ok {
				return false
			}
		}
		return true
	}
	for _, a := range asSlice(s["oneOf"]) {
		if claims(root, a.(schema), v) {
			return true
		}
	}
	return false
}

func hasType(ts, v any) bool {
	for _, t := range asSlice(ts) {
		switch t {
		case "object":
			if _, ok := v.(map[string]any); ok {
				return true
			}
		case "array":
			if _, ok := v.([]any); ok {
				return true
			}
		case "string":
			if _, ok := v.(string); ok {
				return true
			}
		case "boolean":
			if _, ok := v.(bool); ok {
				return true
			}
		case "null":
			if v == nil {
				return true
			}
		case "number":
			if _, ok := v.(float64); ok {
				return true
			}
		case "integer":
			if n, ok := v.(float64); ok && n == math.Trunc(n) {
				return true
			}
		}
	}
	return false
}

func kind(v any) string {
	if v == nil {
		return "null"
	}
	return fmt.Sprintf("%T %v", v, v)
}

// asSlice returns v as a list, wrapping a lone value ("type": "string").
func asSlice(v any) []any {
	switch x := v.(type) {
	case nil:
		return nil
	case []any:
		return x
	default:
		return []any{x}
	}
}

func contains(list []any, v any) bool {
	for _, x := range list {
		if reflect.DeepEqual(x, v) {
			return true
		}
	}
	return false
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// TestSchemaKeywords fails when the schema uses a keyword validate does not
// check, so a keyword added to the schema cannot pass these tests unchecked.
func TestSchemaKeywords(t *testing.T) {
	root := loadSchema(t)
	var walk func(s schema, at string)
	walk = func(s schema, at string) {
		for k, v := range s {
			if !checked[k] && !annotations[k] {
				t.Errorf("%s: keyword %q is not checked by this test's validator", at, k)
			}
			switch k {
			case "properties", "$defs":
				for name, sub := range v.(schema) {
					walk(sub.(schema), at+"/"+k+"/"+name)
				}
			case "items":
				walk(v.(schema), at+"/items")
			case "additionalProperties":
				if sub, ok := v.(schema); ok {
					walk(sub, at+"/additionalProperties")
				}
			case "oneOf":
				for i, sub := range v.([]any) {
					walk(sub.(schema), fmt.Sprintf("%s/oneOf/%d", at, i))
				}
			case "$ref":
				name := strings.TrimPrefix(v.(string), defsRefStart)
				if _, ok := root["$defs"].(schema)[name]; !ok {
					t.Errorf("%s: $ref %s names no $defs entry", at, v)
				}
			}
		}
	}
	walk(root, "#")
}

// TestFixtures validates every delta and the final snapshot of each of
// aide's fixtures, and the delta stream as the server sends it.
func TestFixtures(t *testing.T) {
	root := loadSchema(t)
	defs := root["$defs"].(schema)
	paths, err := filepath.Glob(fixtureGlob)
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) < minFixtures {
		t.Fatalf("found %d fixtures under %s, want at least %d", len(paths), fixtureGlob, minFixtures)
	}
	for _, path := range paths {
		t.Run(filepath.Base(path), func(t *testing.T) {
			f := load(t, path).(map[string]any)
			deltas := f["deltas"].([]any)
			for i, d := range deltas {
				for _, e := range validate(root, defs["delta"].(schema), d, fmt.Sprintf("deltas[%d]", i)) {
					t.Error(e)
				}
			}
			for _, e := range validate(root, defs["snapshot"].(schema), f["snapshot"], "snapshot") {
				t.Error(e)
			}
			frame := map[string]any{
				"type":      "deltas",
				"sessionId": f["snapshot"].(map[string]any)["sessionId"],
				"deltas":    deltas,
			}
			for _, e := range validate(root, root, frame, "frame") {
				t.Error(e)
			}
		})
	}
}

// \r? because a Windows checkout can have CRLF line endings.
var jsonBlock = regexp.MustCompile("(?s)```json\r?\n(.*?)```")

// TestDocExamples validates every json block in docs/web-protocol.md as a
// frame, so the examples and the schema cannot drift apart.
func TestDocExamples(t *testing.T) {
	root := loadSchema(t)
	doc, err := os.ReadFile(docFile)
	if err != nil {
		t.Fatal(err)
	}
	blocks := jsonBlock.FindAllStringSubmatch(string(doc), -1)
	if len(blocks) < minExamples {
		t.Fatalf("found %d json examples in %s, want at least %d", len(blocks), docFile, minExamples)
	}
	var examples []any
	for i, b := range blocks {
		var v any
		if err := json.Unmarshal([]byte(b[1]), &v); err != nil {
			t.Errorf("example %d: %v\n%s", i, err, b[1])
			continue
		}
		examples = append(examples, v)
		for _, e := range validate(root, root, v, fmt.Sprintf("example %d", i)) {
			t.Error(e)
		}
	}
	// Every frame type in the schema has an example.
	for _, side := range []string{"client", "server"} {
		for _, alt := range root["$defs"].(schema)[side].(schema)["oneOf"].([]any) {
			name := strings.TrimPrefix(alt.(schema)["$ref"].(string), defsRefStart)
			if !slices.ContainsFunc(examples, func(v any) bool { return len(validate(root, alt.(schema), v, "")) == 0 }) {
				t.Errorf("no example of %q in %s", name, docFile)
			}
		}
	}
}

// TestRejects checks that the validator, and the schema, refuse bad frames.
func TestRejects(t *testing.T) {
	root := loadSchema(t)
	// delta wraps one delta's fields after its envelope in a deltas frame.
	delta := func(fields string) string {
		return `{"type": "deltas", "sessionId": "s", "deltas": [{"version": 1, "sessionId": "s", "revision": 2, "updatedAt": "t", ` + fields + `}]}`
	}
	for _, c := range []struct{ name, frame, want string }{
		{"no type", `{"id": "1"}`, `matches none of`},
		{"unknown type", `{"type": "launch", "id": "1"}`, `matches none of`},
		{"command without id", `{"type": "interrupt", "sessionId": "s"}`, `missing "id"`},
		{"unknown key", `{"type": "interrupt", "id": "1", "sessionId": "s", "force": true}`, `unknown key "force"`},
		{"bad decision", `{"type": "resolveApproval", "id": "1", "sessionId": "s", "requestId": "r", "decision": "accept"}`, `not one of`},
		{"missing snooze seconds", `{"type": "limitResume", "id": "1", "sessionId": "s", "action": "snooze"}`, `missing "snoozeSeconds"`},
		{"out of range snooze seconds", `{"type": "limitResume", "id": "1", "sessionId": "s", "action": "snooze", "snoozeSeconds": 604801}`, `above 604800`},
		{"answers not lists", `{"type": "resolveInput", "id": "1", "sessionId": "s", "requestId": "r", "answers": {"q": "main"}}`, `is not array`},
		{"failed result without code", `{"type": "result", "id": "1", "ok": false}`, `missing "code"`},
		{"seq 0", delta(`"seq": 0, "type": "input.resolve", "requestId": "r"`), `below 1`},
		{"fractional seq", delta(`"seq": 1.5, "type": "input.resolve", "requestId": "r"`), `is not integer`},
		{"unknown delta type", delta(`"seq": 2, "type": "item.remove", "itemId": "i"`), `not one of`},
		{"tool.start without tool", delta(`"seq": 2, "type": "tool.start", "item": {"id": "i", "kind": "tool-call", "provider": "claude", "text": "", "turnId": null, "updatedAt": "t"}`), `missing "tool"`},
		{"status without running", delta(`"seq": 2, "type": "status", "status": "done", "sessionState": "ready", "detail": null, "lastCompletedAt": null`), `missing "running"`},
		{"bad sessionState", delta(`"seq": 2, "type": "status", "status": "done", "sessionState": "idle", "running": false, "detail": null, "lastCompletedAt": null`), `not one of`},
		{"image without data", `{"type": "send", "id": "1", "sessionId": "s", "text": "x", "attachments": [{"kind": "image", "id": "a", "name": "a.png", "mimeType": "image/png", "sizeBytes": 3}]}`, `missing "data"`},
		{"bad provider signed_in", `{"type": "result", "id": "1", "ok": true, "data": {"providers": [{"id": "claude", "name": "claude", "signed_in": "maybe"}]}}`, `matches none of 2 alternatives`},
	} {
		t.Run(c.name, func(t *testing.T) {
			var v any
			if err := json.Unmarshal([]byte(c.frame), &v); err != nil {
				t.Fatalf("bad test frame: %v", err)
			}
			errs := validate(root, root, v, "frame")
			if len(errs) == 0 {
				t.Fatal("frame validated, want an error")
			}
			if all := strings.Join(errs, "\n"); !strings.Contains(all, c.want) {
				t.Errorf("errors do not mention %q:\n%s", c.want, all)
			}
		})
	}
}

func TestProvidersAndStartSchema(t *testing.T) {
	root := loadSchema(t)
	valid := []string{
		`{"type": "hello", "protocol": 1, "token": "t", "client": {"name": "aide", "version": "0.42.0"}, "capabilities": ["allProviders"]}`,
		`{"type": "hostCheck", "id": "h1", "provider": "claude"}`,
		`{"type": "listProviders", "id": "p1"}`,
		`{"type": "result", "id": "p1", "ok": true, "data": {"providers": [
			{"id": "claude", "name": "claude", "path": "/usr/bin/claude", "version": "2.1.339", "signed_in": "yes"},
			{"id": "codex", "name": "codex", "path": "/usr/bin/codex", "version": "0.174.0", "signed_in": "no", "fix": "Run ` + "`codex login`" + `"},
			{"id": "antigravity", "name": "antigravity", "path": "/usr/bin/agy", "version": "1.5.26", "signed_in": "yes"},
			{"id": "gemini", "name": "gemini", "path": "/usr/bin/gemini", "version": "0.72.1", "signed_in": "unknown"},
			{"id": "opencode", "name": "opencode", "signed_in": "unknown", "fix": "Install OpenCode and add ` + "`opencode`" + ` to PATH"},
			{"id": "acp:custom", "name": "custom"}
		]}}`,
		`{"type": "start", "id": "s1", "dir": "/home/me/src/pitwall", "provider": "antigravity"}`,
		`{"type": "start", "id": "s2", "dir": "/home/me/src/pitwall", "provider": "gemini"}`,
		`{"type": "start", "id": "s3", "dir": "/home/me/src/pitwall", "provider": "opencode"}`,
		`{"type": "start", "id": "s4", "dir": "/home/me/src/pitwall", "provider": "acp:custom"}`,
	}
	for i, raw := range valid {
		var v any
		if err := json.Unmarshal([]byte(raw), &v); err != nil {
			t.Fatalf("case %d: %v", i, err)
		}
		if errs := validate(root, root, v, fmt.Sprintf("case[%d]", i)); len(errs) > 0 {
			t.Errorf("case %d failed validation:\n%s", i, strings.Join(errs, "\n"))
		}
	}
}

// sshForward is an ssh -L in a doc or an example; its spec is group 1.
var sshForward = regexp.MustCompile("ssh\\b[^\\n`]*?\\s-L\\s*[\"']?([^\\s`'\"]+)")

// socketToTCP returns the ssh -L specs in text that put a unix socket on a
// local TCP port ([bind:]port:socket), which would hand the daemon's socket
// to anything that can reach the port. A socket forwarded to a socket, and
// a port to a port, are fine.
func socketToTCP(text string) (all, bad []string) {
	isPort := func(s string) bool { _, err := strconv.Atoi(s); return err == nil }
	for _, m := range sshForward.FindAllStringSubmatch(text, -1) {
		f := strings.Split(m[1], ":")
		all = append(all, m[1])
		if !isPort(f[len(f)-1]) && slices.ContainsFunc(f[:len(f)-1], isPort) {
			bad = append(bad, m[1])
		}
	}
	return all, bad
}

// TestDocsForwardUnixSockets: no doc or example teaches forwarding the
// daemon's socket to a TCP port; the fixtures pin that the phone's tunnel
// passes and a socket-to-TCP forward does not.
func TestDocsForwardUnixSockets(t *testing.T) {
	err := filepath.WalkDir("../../docs", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if _, bad := socketToTCP(string(data)); len(bad) > 0 {
			t.Errorf("%s forwards a socket to a TCP port: %q; forward it to a socket in a private folder", path, bad)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for file, want := range map[string]int{"forward-allowed.md": 0, "forward-refused.md": 1} {
		data, err := os.ReadFile(filepath.Join("testdata", file))
		if err != nil {
			t.Fatal(err)
		}
		all, bad := socketToTCP(string(data))
		if len(all) < 2 || len(bad) != want {
			t.Errorf("%s: %d forwards, %d refused (%q), want %d refused", file, len(all), len(bad), bad, want)
		}
	}
}

// TestFleetEventMatchesSchema validates an emitted fleet snapshot frame whose
// queued task carries QueuedAt against docs/web-protocol.schema.json.
func TestFleetEventMatchesSchema(t *testing.T) {
	root := loadSchema(t)
	st := model.State{
		Sessions: []model.Session{{ID: "s1", Name: "work"}},
		Workspaces: []model.Workspace{
			{ID: "w1", SessionID: "s1", Name: "lead"},
		},
		Fleet: map[string]model.FleetPlan{
			"w1": {
				Tasks: []model.FleetTask{
					{
						ID:       "DEMO-1",
						Ticket:   "DEMO-1",
						Title:    "Fix login",
						Lane:     "normal",
						QueuedAt: time.Date(2026, 12, 11, 16, 0, 0, 0, time.UTC),
					},
				},
			},
		},
	}
	data := fleetData(st, config.Settings{}, "s1")
	data["type"] = "fleet"
	var frame any
	if err := json.Unmarshal(mustJSON(data), &frame); err != nil {
		t.Fatal(err)
	}
	if errs := validate(root, root, frame, "fleet"); len(errs) > 0 {
		t.Fatalf("emitted fleet event failed schema validation:\n%s", strings.Join(errs, "\n"))
	}
}

// TestSchemaLiveFields checks that the schema declares and validates the
// additive fields and actions the daemon already emits and accepts (PG-14).
func TestSchemaLiveFields(t *testing.T) {
	root := loadSchema(t)
	defs := root["$defs"].(schema)

	for _, frame := range []string{
		`{"type": "send", "id": "1", "sessionId": "s", "text": "go", "how": "now"}`,
		`{"type": "updateQueue", "id": "2", "sessionId": "s", "action": "now", "messageId": "m1"}`,
		`{"type": "updateQueue", "id": "3", "sessionId": "s", "action": "separate", "messageId": "m1"}`,
		`{"type": "updateQueue", "id": "4", "sessionId": "s", "action": "together", "messageId": "m1"}`,
	} {
		var v any
		if err := json.Unmarshal([]byte(frame), &v); err != nil {
			t.Fatal(err)
		}
		if errs := validate(root, root, v, "frame"); len(errs) > 0 {
			t.Errorf("valid frame rejected:\n%s\n%s", frame, strings.Join(errs, "\n"))
		}
	}

	step := 0
	snap := chat.Snapshot{
		SessionID: "c1", PaneID: "c1", WorkspaceID: "w1", Provider: "claude",
		SessionState: chat.StateRunning, Running: true,
		PermissionMode: "default", InteractionMode: "build",
		RuntimeGeneration: 1, Revision: 3, UpdatedAt: "2026-12-04T00:00:00.000Z",
		Managed:     true,
		QueueReason: "Waiting for your answer",
		QueueTurn:   &chat.QueueTurn{StartedAt: "2026-12-04T00:00:00.000Z", Subagents: 1, Commands: []string{"go test ./..."}},
		Commands:    []chat.Command{{Name: "review", Description: "Review changes", Hint: "<pr>", Source: "user", Terminal: false, Aliases: []string{"rev"}}},
		QueuedInputs: []chat.QueuedInput{{
			ID: "m1", Text: "next", CreatedAt: "2026-12-04T00:00:01.000Z",
			Attachments: []chat.Attachment{}, Recipients: []string{},
			Error: "provider busy", Alone: true,
		}},
		PendingUserInputs: []chat.InputRequest{{
			ID: "in1", Questions: []chat.Question{{
				ID: "q1", Prompt: "Pick", Multi: true,
				Options: []chat.PromptOption{{ID: "o1", Label: "A", Preview: "```go\n```"}},
			}},
			Step: &step, Review: true, Done: []bool{false}, Answered: map[string][]string{"q1": {"A"}},
		}},
		Content: []chat.Item{{
			ID: "it1", Kind: chat.KindSystem, Phase: chat.PhaseSetting, Text: "Default mode",
			UpdatedAt: "2026-12-04T00:00:00.000Z", Cut: true,
		}, {
			ID: "it2", Kind: chat.KindToolCall, Text: "", UpdatedAt: "2026-12-04T00:00:00.000Z",
			Tool: &chat.ToolCall{
				CallID: "t1", ToolName: "Bash", Input: json.RawMessage(`{"command":"sleep 1"}`),
				Status: "running", Background: "running", StartedAt: "2026-12-04T00:00:00.000Z",
				SubagentTools: []string{"Read"},
				Tasks:         []chat.Task{{Status: "in_progress", Subject: "Run", ActiveForm: "Running", ID: "1"}},
			},
		}},
	}
	b, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatal(err)
	}
	if errs := validate(root, defs["snapshot"].(schema), raw, "snapshot"); len(errs) > 0 {
		t.Errorf("live snapshot failed validation:\n%s", strings.Join(errs, "\n"))
	}

	// Each newly declared property must actually be checked by the schema
	// (rejecting wrong types, not silently ignored as additionalProperties).
	badCases := []struct {
		name  string
		patch func(map[string]any)
		want  string
	}{
		{"bad commands", func(m map[string]any) { m["commands"] = "nope" }, "is not array"},
		{"bad queueReason", func(m map[string]any) { m["queueReason"] = 42 }, "is not string"},
		{"bad queueTurn", func(m map[string]any) { m["queueTurn"] = map[string]any{"startedAt": "t", "subagents": float64(-1)} }, "below 0"},
		{"bad managed", func(m map[string]any) { m["managed"] = "yes" }, "is not boolean"},
		{"bad queuedInput error", func(m map[string]any) {
			m["queuedInputs"].([]any)[0].(map[string]any)["error"] = 99
		}, "is not string"},
		{"bad queuedInput alone", func(m map[string]any) {
			m["queuedInputs"].([]any)[0].(map[string]any)["alone"] = "yes"
		}, "is not boolean"},
		{"bad question multiSelect", func(m map[string]any) {
			m["pendingUserInputs"].([]any)[0].(map[string]any)["questions"].([]any)[0].(map[string]any)["multiSelect"] = "yes"
		}, "is not boolean"},
		{"bad option preview", func(m map[string]any) {
			m["pendingUserInputs"].([]any)[0].(map[string]any)["questions"].([]any)[0].(map[string]any)["options"].([]any)[0].(map[string]any)["preview"] = 7
		}, "is not string"},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			var copyMap map[string]any
			json.Unmarshal(b, &copyMap)
			tc.patch(copyMap)
			errs := validate(root, defs["snapshot"].(schema), copyMap, "snapshot")
			if len(errs) == 0 {
				t.Fatalf("expected validation error containing %q, got none", tc.want)
			}
			if all := strings.Join(errs, "\n"); !strings.Contains(all, tc.want) {
				t.Errorf("errors do not mention %q:\n%s", tc.want, all)
			}
		})
	}
}
