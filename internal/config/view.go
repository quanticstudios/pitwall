package config

import (
	"os"
	"reflect"
	"strings"

	"github.com/quanticstudios/pitwall/internal/logs"
)

// secretKeys are the keys whose values are secrets. An env entry keeps its
// NAME and loses its value; any other loses its whole value.
var secretKeys = map[string]bool{"auth_key": true, "env": true}

// Effective is the config at path as TOML keys and values: the file's
// over the defaults, a key the file gets wrong at its default, secrets
// redacted. problems and notes are LoadFile's.
func Effective(path string) (cfg map[string]any, problems, notes []Problem) {
	data, err := os.ReadFile(path)
	s, problems := load(path, data, err)
	c := defaults()
	var renamed []issue
	parse("config.toml", data, &c, &renamed)
	return table(reflect.ValueOf(c), ""), problems, s.Notes
}

// Check is what LoadFile reports for data as the file at path. It reads
// the themes next to path, and writes nothing.
func Check(path string, data []byte) (problems, notes []Problem) {
	s, problems := load(path, data, nil)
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
