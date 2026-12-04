package config

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

// SetFleetPreset saves the preset and its lane references in one write.
// It reports which lanes lost their primary when it removed a preset.
func SetFleetPreset(path, old string, p *AgentPreset) ([]string, error) {
	if old == "" && p == nil {
		return nil, fmt.Errorf("a preset needs a name")
	}
	if old == "" || p != nil && p.Name == old {
		return nil, SetPresetKeys(path, old, p)
	}
	var off []string
	err := changeFile(path, "agents", "preset", func(src string) (string, error) {
		out, err := editPreset(src, old, p)
		if err != nil {
			return "", err
		}
		var doc map[string]any
		if _, err := toml.Decode(src, &doc); err != nil {
			return "", fmt.Errorf("reading fleet lanes: %w", err)
		}
		for _, name := range LaneNames {
			from, err := readLanePresets(doc, name)
			if err != nil {
				return "", err
			}
			to := lanePresets{preset: from.preset}
			if p == nil {
				to.fallbacks = slices.DeleteFunc(slices.Clone(from.fallbacks), func(s string) bool { return strings.TrimSpace(s) == old })
				if strings.TrimSpace(from.preset) == old {
					to.preset = ""
					if len(to.fallbacks) == 0 {
						off = append(off, name)
					} else {
						to.preset, to.fallbacks = to.fallbacks[0], to.fallbacks[1:]
					}
				}
			} else {
				if strings.TrimSpace(from.preset) == old {
					to.preset = p.Name
				}
				to.fallbacks = slices.Clone(from.fallbacks)
				for i, s := range to.fallbacks {
					if strings.TrimSpace(s) == old {
						to.fallbacks[i] = p.Name
					}
				}
			}
			out, err = editLanePresets(out, name, from, to)
			if err != nil {
				return "", err
			}
		}
		return out, nil
	})
	if err != nil {
		return nil, err
	}
	return off, nil
}

// SetFleetLanePresets saves a lane's displayed order. A lane that has
// fallbacks and no primary keeps its entries in fallbacks.
func SetFleetLanePresets(path, lane string, list []string) error {
	return changeFile(path, "fleet."+lane, "preset", func(src string) (string, error) {
		var doc map[string]any
		if _, err := toml.Decode(src, &doc); err != nil {
			return "", fmt.Errorf("reading fleet lanes: %w", err)
		}
		from, err := readLanePresets(doc, lane)
		if err != nil {
			return "", err
		}
		to := lanePresets{fallbacks: list}
		if len(list) > 0 && (strings.TrimSpace(from.preset) != "" || len(from.fallbacks) == 0) {
			to.preset, to.fallbacks = list[0], list[1:]
		}
		return editLanePresets(src, lane, from, to)
	})
}

type lanePresets struct {
	preset    string
	fallbacks []string
}

func readLanePresets(doc map[string]any, lane string) (lanePresets, error) {
	fleet, _ := doc["fleet"].(map[string]any)
	table, _ := fleet[lane].(map[string]any)
	var refs lanePresets
	if v, exists := table["preset"]; exists {
		var ok bool
		if refs.preset, ok = v.(string); !ok {
			return refs, fmt.Errorf("fleet.%s.preset must be a preset name", lane)
		}
	}
	if v, exists := table["fallbacks"]; exists {
		var ok bool
		if refs.fallbacks, ok = strs(v); !ok {
			return refs, fmt.Errorf("fleet.%s.fallbacks must be an array of preset names", lane)
		}
	}
	return refs, nil
}

func editLanePresets(src, lane string, from, to lanePresets) (string, error) {
	var err error
	if from.preset != to.preset {
		var value string
		if to.preset != "" {
			value = Quote(to.preset)
		}
		src, err = editLaneValue(src, lane, "preset", value, from.preset != "")
		if err != nil {
			return "", err
		}
	}
	if !slices.Equal(from.fallbacks, to.fallbacks) {
		var value string
		if len(to.fallbacks) > 0 {
			q := make([]string, len(to.fallbacks))
			for i, s := range to.fallbacks {
				q[i] = Quote(s)
			}
			value = "[" + strings.Join(q, ", ") + "]"
		}
		return editLaneValue(src, lane, "fallbacks", value, len(from.fallbacks) > 0)
	}
	return src, nil
}

var laneTableHeader = regexp.MustCompile(`^\s*\[\s*(` + keyPart + `(?:\s*\.\s*` + keyPart + `)*)\s*\]\s*(?:#.*)?$`)

type laneValue struct {
	start, end     int // the value
	remove, resume int // the whole assignment, with its comma or newline
}

// editLaneValue finds the assignment by its decoded key path. Existing
// bytes outside the affected field stay in place, even in an inline table.
func editLaneValue(src, lane, key, value string, exists bool) (string, error) {
	want := []string{"fleet", lane, key}
	var found *laneValue
	var insertAt, insertDepth int
	var insertInline bool
	var scanInline func(int, []string)
	match := func(start int, table []string, m []int, end, remove, resume int) {
		path := append(slices.Clone(table), decodeTOMLKey(src[start+m[2]:start+m[3]])...)
		if len(table) == 0 && len(path) > 1 && path[0] == "fleet" && insertDepth == 0 {
			insertAt = resume
		}
		if len(path) > len(want) || !slices.Equal(want[:len(path)], path) || len(path) <= len(table) {
			return
		}
		val := start + m[1]
		for val < end && (src[val] == ' ' || src[val] == '\t') {
			val++
		}
		if len(path) == len(want) {
			found = &laneValue{val, end, remove, resume}
		} else if val < end && src[val] == '{' {
			if len(path) > insertDepth {
				insertAt, insertDepth, insertInline = val+1, len(path), true
			}
			scanInline(val+1, path)
		}
	}
	scanInline = func(pos int, table []string) {
		prevComma := -1
		for pos = skipTOMLTrivia(src, pos); pos < len(src) && src[pos] != '}'; {
			m := keyRe.FindStringSubmatchIndex(src[pos:])
			if m == nil {
				return
			}
			end := scanValue(src, pos+m[1], true)
			next := skipTOMLTrivia(src, end)
			remove, resume := pos, end
			if next < len(src) && src[next] == ',' {
				resume = next + 1
			} else if prevComma >= 0 {
				remove = prevComma
			}
			match(pos, table, m, end, remove, resume)
			if found != nil || next >= len(src) || src[next] != ',' {
				return
			}
			prevComma, pos = next, skipTOMLTrivia(src, next+1)
		}
	}
	var table []string
	pos := 0
	if strings.HasPrefix(src, "\ufeff") {
		pos = len("\ufeff")
	}
	for pos < len(src) && found == nil {
		lineEnd := tomlLineEnd(src, pos)
		line := strings.TrimRight(src[pos:lineEnd], "\r\n")
		if m := laneTableHeader.FindStringSubmatch(line); m != nil {
			table = decodeTOMLKey(m[1])
			if len(table) < len(want) && slices.Equal(want[:len(table)], table) && len(table) > insertDepth {
				insertAt, insertDepth, insertInline = lineEnd, len(table), false
			}
		} else if strings.HasPrefix(strings.TrimSpace(line), "[") {
			table = []string{""} // an array of tables cannot contain the fleet lanes
		} else if m := keyRe.FindStringSubmatchIndex(line); m != nil {
			end := valueEnd(src, pos+m[1])
			lineEnd = tomlLineEnd(src, end)
			match(pos, table, m, end, pos, lineEnd)
		}
		pos = lineEnd
	}
	if found != nil {
		if value == "" {
			return src[:found.remove] + src[found.resume:], nil
		}
		return src[:found.start] + value + src[found.end:], nil
	}
	if exists || value == "" {
		return "", fmt.Errorf("cannot update %s in config.toml", strings.Join(want, "."))
	}
	if insertAt == 0 {
		return editTOML(src, "fleet."+lane, key, &value), nil
	}
	entry := strings.Join(want[insertDepth:], ".") + " = " + value
	if insertInline {
		if at := skipTOMLTrivia(src, insertAt); at < len(src) && src[at] != '}' {
			entry += ", "
		}
	} else {
		entry += "\n"
		if src[insertAt-1] != '\n' {
			entry = "\n" + entry
		}
	}
	return src[:insertAt] + entry + src[insertAt:], nil
}

func decodeTOMLKey(raw string) []string {
	md, err := toml.Decode(raw+" = true", &struct{}{})
	if err != nil {
		return nil
	}
	return md.Keys()[0]
}

func tomlLineEnd(src string, start int) int {
	if n := strings.IndexByte(src[start:], '\n'); n >= 0 {
		return start + n + 1
	}
	return len(src)
}

func skipTOMLTrivia(src string, pos int) int {
	for pos < len(src) {
		switch src[pos] {
		case ' ', '\t', '\r', '\n':
			pos++
		case '#':
			pos = tomlLineEnd(src, pos)
		default:
			return pos
		}
	}
	return pos
}
