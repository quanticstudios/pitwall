package config

import (
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/quanticstudios/pitwall/internal/logs"
)

// secretKeys are the keys whose values are secrets. An env entry keeps its
// NAME and loses its value; any other loses its whole value.
var secretKeys = map[string]bool{"auth_key": true, "env": true, "secret_env": true}

// Effective is the config at path as TOML keys and values: what the daemon
// runs with, so the file's values over the defaults, and in place of a
// value Load rejects, its default or nothing, as Load does. Secrets are
// redacted. problems and notes are LoadFile's.
func Effective(path string) (cfg map[string]any, problems, notes []Problem) {
	data, err := os.ReadFile(path)
	s, problems, bad := load(path, data, err)
	c := defaults()
	var renamed []issue
	parse("config.toml", data, &c, &renamed)
	// Lists Load keeps without their bad entries: what it kept.
	type list struct {
		key  string
		take func()
	}
	kept := []list{
		{"automations", func() {
			c.Automations = nil
			for _, a := range s.Automations {
				c.Automations = append(c.Automations, a.AutomationConfig)
			}
		}},
		{"agents.preset", func() { c.Agents.Preset = s.Presets }},
		{"agents.acp", func() { c.Agents.ACP = s.ACPAgents }},
		{"agents.skills", func() { c.Agents.Skills = s.AgentSkills }},
		{"popups", func() { c.Popups = s.Popups }},
		{"hosts", func() { c.Hosts = s.Hosts }},
		{"host_clipboard", func() { c.HostClipboard = s.HostClipboard }},
		{"host_pages", func() { c.HostPages = s.HostPages }},
		{"profiles", func() { c.Profiles = s.Profiles }},
		{"stats.exclude", func() { c.Stats.Exclude = s.Stats.Exclude }},
		{"council.seats", func() { c.Council.Seats = s.Council.Seats }},
		{"models.providers_off", func() { c.Models.ProvidersOff = s.Models.ProvidersOff }},
		{"worktrees.copy", func() { c.Worktrees.Copy = s.Worktrees.Copy }},
		{"worktrees.link", func() { c.Worktrees.Link = s.Worktrees.Link }},
		{"worktrees.sparse_checkout", func() { c.Worktrees.SparseCheckout = s.Worktrees.SparseCheckout }},
	}
	for i, l := range []*Lane{&c.Fleet.Small, &c.Fleet.Normal, &c.Fleet.Big} {
		kept = append(kept, list{"fleet." + LaneNames[i] + ".fallbacks", func() { l.Fallbacks = s.Fleet.Lanes[i].Fallbacks }})
	}
	for name, o := range s.AgentOverrides {
		kept = append(kept, list{"agents." + name + ".skills", func() { a := c.Agents.Overrides[name]; a.Skills = o.Skills; c.Agents.Overrides[name] = a }})
	}
	var rest []string
	for _, p := range bad {
		i := slices.IndexFunc(kept, func(k list) bool {
			return p == k.key || strings.HasPrefix(p, k.key+".") || strings.HasPrefix(p, k.key+"[")
		})
		if i < 0 {
			rest = append(rest, p)
		} else {
			kept[i].take()
		}
	}
	tree, def := table(reflect.ValueOf(c), ""), table(reflect.ValueOf(defaults()), "")
	for _, p := range rest {
		reset(tree, def, p)
	}
	return compact(tree).(map[string]any), problems, s.Notes
}

// dropped marks a list entry reset took out, until compact.
var dropped = struct{ dropped bool }{true}

// reset puts the key at path in tree back to its value in def, or takes
// it out when def has none. A path through a list entry, as hosts[1].name,
// drops the entry, as Load does.
func reset(tree, def map[string]any, path string) {
	for tree != nil {
		k, rest := keyAt(tree, path)
		switch {
		case k == "":
			return
		case rest == "":
			if v, ok := def[k]; ok {
				tree[k] = v
			} else {
				delete(tree, k)
			}
			return
		case rest[0] == '[':
			end := strings.IndexByte(rest, ']')
			i, err := strconv.Atoi(rest[1:max(end, 1)])
			if list, ok := tree[k].([]any); ok && err == nil && i >= 0 && i < len(list) {
				list[i] = dropped
			}
			return
		}
		tree, _ = tree[k].(map[string]any)
		def, _ = def[k].(map[string]any)
		path = rest[1:]
	}
}

// keyAt is the longest key of tree that path starts with, ending at a dot,
// a [ or path's end, and what follows it: a host or model key may hold dots.
func keyAt(tree map[string]any, path string) (k, rest string) {
	for name := range tree {
		if len(name) > len(k) && strings.HasPrefix(path, name) && (len(path) == len(name) || path[len(name)] == '.' || path[len(name)] == '[') {
			k = name
		}
	}
	return k, path[len(k):]
}

// compact is v without the entries reset dropped.
func compact(v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			x[k] = compact(e)
		}
	case []any:
		out := x[:0]
		for _, e := range x {
			if e != dropped {
				out = append(out, compact(e))
			}
		}
		return out
	}
	return v
}

// Check is what LoadFile reports for data as the file at path. It reads
// the themes next to path, and writes nothing.
func Check(path string, data []byte) (problems, notes []Problem) {
	s, problems, _ := load(path, data, nil)
	return problems, s.Notes
}

// table is struct v keyed by TOML name, without its nil pointers.
func table(v reflect.Value, path string) map[string]any {
	out := map[string]any{}
	for _, f := range fields(v.Type()) {
		if x, ok := value(v.Field(f.index), path+f.name); ok {
			out[f.name] = x
		}
	}
	if rf, ok := remainField(v.Type()); ok {
		m := v.Field(rf.index)
		for _, k := range m.MapKeys() {
			if x, ok := value(m.MapIndex(k), path+k.String()); ok {
				out[k.String()] = x
			}
		}
	}
	return out
}

func value(v reflect.Value, path string) (any, bool) {
	switch v.Kind() {
	case reflect.Pointer:
		if v.IsNil() {
			return nil, false
		}
		return value(v.Elem(), path)
	case reflect.Struct:
		return table(v, path+"."), true
	case reflect.Map:
		out := map[string]any{}
		for _, k := range v.MapKeys() {
			if x, ok := value(v.MapIndex(k), path+"."+k.String()); ok {
				out[k.String()] = x
			}
		}
		return out, true
	case reflect.Slice:
		out := []any{}
		for i := range v.Len() {
			x, _ := value(v.Index(i), path) // an entry has its list's key
			out = append(out, x)
		}
		return out, true
	case reflect.String:
		return redactValue(path, v.String()), true
	}
	return v.Interface(), true
}

// redactValue is s, the value at path, without its secrets: a secret key's
// value goes, and any other loses what looks like a token.
func redactValue(path, s string) string {
	key := path[strings.LastIndexByte(path, '.')+1:]
	switch {
	case s == "" || !secretKeys[key]:
		return logs.Redact(s)
	case key == "env":
		if name, _, ok := strings.Cut(s, "="); ok {
			return name + "=" + logs.Redacted
		}
	}
	return logs.Redacted
}
