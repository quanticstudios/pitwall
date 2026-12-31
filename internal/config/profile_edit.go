package config

import (
	"regexp"
	"strings"

	"github.com/BurntSushi/toml"
)

// profileName is a name AddProfileDir takes: a bare TOML key that is also
// a safe folder name on every system.
var profileName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

// ProfileName reports whether AddProfileDir takes name.
func ProfileName(name string) bool { return profileName.MatchString(name) }

// AddProfileDir sets key, claude_config_dir or codex_home, of
// [profiles.<name>] in the config.toml at path, and label and color when
// not empty.
func AddProfileDir(path, name, key, dir, label, color string) error {
	table := "profiles." + name
	var edits []KeyEdit
	for _, e := range [][2]string{{"label", label}, {"color", color}, {key, dir}} {
		if e[1] != "" {
			v := Quote(e[1])
			edits = append(edits, KeyEdit{table, e[0], &v})
		}
	}
	return SetKeys(path, edits...)
}

// RemoveProfileDir takes key out of [profiles.<name>], and the whole
// profile when it names no other folder. Unknown keys and comments stay.
func RemoveProfileDir(path, name, key string) error {
	table := "profiles." + name
	return changeFile(path, table, key, func(src string) (string, error) {
		src = editTOML(src, table, key, nil)
		var c struct{ Profiles map[string]map[string]any }
		if _, err := toml.Decode(src, &c); err != nil {
			return "", err
		}
		p := c.Profiles[name]
		if p["claude_config_dir"] != nil || p["codex_home"] != nil {
			return src, nil
		}
		src = applyKeys(src, []KeyEdit{{table, "label", nil}, {table, "color", nil}})
		return dropEmptyTable(src, table), nil
	})
}

// dropEmptyTable removes table's header line when only blank lines follow
// it before the next table.
func dropEmptyTable(src, table string) string {
	lines := strings.SplitAfter(src, "\n")
	for i, l := range lines {
		if m := headerRe.FindStringSubmatch(strings.TrimRight(l, "\r\n")); m == nil || clean(m[1]) != table {
			continue
		}
		end := i + 1
		for end < len(lines) && strings.TrimSpace(lines[end]) == "" {
			end++
		}
		if end < len(lines) && !strings.HasPrefix(strings.TrimSpace(lines[end]), "[") {
			return src
		}
		return strings.Join(lines[:i], "") + strings.Join(lines[end:], "")
	}
	return src
}
