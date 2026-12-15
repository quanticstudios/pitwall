// Package webtest validates protocol frames in tests.
package webtest

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"
)

const defsRefStart = "#/$defs/"

type schema = map[string]any

// LoadSchema reads the frame schema from a package two levels below the repo root.
func LoadSchema(t testing.TB) map[string]any {
	t.Helper()
	data, err := os.ReadFile("../../docs/web-protocol.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var root schema
	if err := json.Unmarshal(data, &root); err != nil {
		t.Fatal(err)
	}
	return root
}

// Validate returns why v does not match s, nil when it does. root holds
// the $defs that $ref points into.
func Validate(root, s schema, v any, at string) []string {
	if ref, ok := s["$ref"].(string); ok {
		def, ok := root["$defs"].(schema)[strings.TrimPrefix(ref, defsRefStart)].(schema)
		if !ok || !strings.HasPrefix(ref, defsRefStart) {
			return []string{at + ": unresolved $ref " + ref}
		}
		return Validate(root, def, v, at)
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
				errs = append(errs, Validate(root, p, obj[k], at+"."+k)...)
				continue
			}
			switch extra := s["additionalProperties"].(type) {
			case bool:
				if !extra {
					errs = append(errs, fmt.Sprintf("%s: unknown key %q", at, k))
				}
			case schema:
				errs = append(errs, Validate(root, extra, obj[k], at+"."+k)...)
			}
		}
	}
	if maxItems, ok := s["maxItems"].(float64); ok && len(asSlice(v)) > int(maxItems) {
		errs = append(errs, fmt.Sprintf("%s: more than %.0f items", at, maxItems))
	}
	if items, ok := s["items"].(schema); ok {
		for i, x := range asSlice(v) {
			errs = append(errs, Validate(root, items, x, fmt.Sprintf("%s[%d]", at, i))...)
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
		errs := Validate(root, a.(schema), v, at)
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
