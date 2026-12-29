package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAutomationCron(t *testing.T) {
	path := t.TempDir() + "/config.toml"
	for _, tc := range []struct {
		spec         string
		valid, match bool
	}{
		{"*/15 8-10 * 1,12 1-5", true, true},
		{"0 9 * * *", true, false},
		{"15 9 1 * 1", true, true},
		{"15 9 * * 7", true, false},
		{"60 * * * *", false, false},
		{"*/0 * * * *", false, false},
		{"0 * * *", false, false},
		{"0 0 31-1 * *", false, false},
		{"0 0 * 13 *", false, false},
		{"10-20/5 9 21 * *", true, true},
		{"15/30 9 * * *", true, true},
		{"15 9 * * 0,7", true, false},
		{"15 9 * * 1-5/0", false, false},
		{"15 9 -1 * *", false, false},
		{"15 9 1,,2 * *", false, false},
		{"15 9 * * MON", false, false},
	} {
		if err := os.WriteFile(path, []byte("[automations]\nname='check'\nrepo='"+t.TempDir()+"'\nagent='codex'\nprompt='check'\ncron='"+tc.spec+"'"), 0600); err != nil {
			t.Fatal(err)
		}
		s, p := LoadFile(path)
		if (len(p) == 0) != tc.valid || len(s.Automations) == 1 != tc.valid {
			t.Errorf("%s: %v", tc.spec, p)
			continue
		}
		if tc.valid {
			a := s.Automations[0]
			if !a.Guarded || a.MaxConcurrent != 1 || a.Matches(time.Date(2026, 12, 21, 9, 15, 0, 0, time.UTC)) != tc.match {
				t.Error(tc.spec)
			}
		}
	}
}

func TestAutomationChecks(t *testing.T) {
	path := t.TempDir() + "/config.toml"
	for _, bad := range []string{
		"webhook='report'\nsecret_env='PITWALL_GUARD'",
		"webhook='report'\nsecret_env='PITWALL_GUARD_SECRETS'",
		"event='other'",
		"webhook='report'",
		"webhook='report'\nsecret_env='not a variable'",
		"event='tab_done'\nmax_concurrent=0",
		"event='tab_done'\ncooldown='-1s'",
		"event='tab_done'\ncron='* * * * *'",
		"event='tab_done'\nenabled='false'",
		"event='tab_done'\ncheck=' '",
		"event='tab_done'\ncheck_timeout='30s'",
		"event='tab_done'\ncheck='make'\ncheck_timeout='soon'",
		"event='tab_done'\ncheck='make'\ncheck_timeout='0s'",
		"event='tab_done'\ncheck='make'\ncheck_timeout='6m'",
	} {
		data := "[[automations]]\nname='check'\nrepo='" + t.TempDir() + "'\nagent='codex'\nprompt='review'\n" + bad
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if s, p := LoadFile(path); len(p) == 0 || len(s.Automations) != 0 {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestAutomationCheckTimeout(t *testing.T) {
	path := t.TempDir() + "/config.toml"
	for row, want := range map[string]time.Duration{
		"":                                 0,
		"check='make'":                     30 * time.Second,
		"check='make'\ncheck_timeout='5m'": 5 * time.Minute,
	} {
		data := "[[automations]]\nname='check'\nrepo='" + t.TempDir() + "'\nagent='codex'\nprompt='{{check}}'\nevent='tab_done'\n" + row
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if s, p := LoadFile(path); len(p) != 0 || s.Automations[0].CheckTimeout != want {
			t.Errorf("%q: %v %v", row, p, s.Automations)
		}
	}
}

func TestAutomationSchema(t *testing.T) {
	var root map[string]any
	if err := json.Unmarshal(Schema(), &root); err != nil {
		t.Fatal(err)
	}
	forms := root["properties"].(map[string]any)["automations"].(map[string]any)["oneOf"].([]any)
	seen := map[string]bool{}
	for _, form := range forms {
		row := form.(map[string]any)
		kind := row["type"].(string)
		seen[kind] = true
		if kind == "array" {
			row = row["items"].(map[string]any)
		}
		fields := row["properties"].(map[string]any)
		for key, field := range fields {
			if doc, _ := field.(map[string]any)["description"].(string); doc == "" {
				t.Errorf("%s lacks documentation", key)
			}
		}
		if fmt.Sprint(fields["event"].(map[string]any)["enum"]) != "[pr_failed tab_done]" || fields["max_concurrent"].(map[string]any)["minimum"] != float64(1) {
			t.Error("missing event or concurrency constraints")
		}
	}
	if !seen["array"] || !seen["object"] {
		t.Fatal(seen)
	}
}

func TestEffectiveAutomations(t *testing.T) {
	path := t.TempDir() + "/config.toml"
	data := "[[automations]]\nname='build'\nrepo='" + t.TempDir() + "'\nagent='codex'\nprompt='review'\nwebhook='build'\nsecret_env='BUILD_KEY'\n[[automations]]\nname='invalid'"
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, problems, _ := Effective(path)
	rows := cfg["automations"].([]any)
	if len(problems) != 1 || len(rows) != 1 {
		t.Fatal(problems, rows)
	}
	row := rows[0].(map[string]any)
	if row["name"] != "build" || row["secret_env"] != "[redacted]" {
		t.Fatal(row)
	}
}

// The settings window edits config.toml in place; automation tables survive it.
func TestSetKeyKeepsAutomations(t *testing.T) {
	repo := filepath.ToSlash(t.TempDir())
	row := "name='check'\nrepo='" + repo + "'\nagent='codex'\nprompt='review'\nevent='tab_done'\n"
	for _, head := range []string{"[automations]\n", "[[automations]]\n"} {
		path := filepath.Join(t.TempDir(), "config.toml")
		data := "[font]\nui_size = 12\n\n" + head + row + "# keep me\n"
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if err := SetKey(path, "font", "ui_size", "14"); err != nil {
			t.Fatal(err)
		}
		if err := SetKey(path, "keys", "preset", Quote("aide")); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(got), head+row+"# keep me\n") {
			t.Errorf("%s: automation rows changed:\n%s", head, got)
		}
		if s, p := LoadFile(path); len(p) != 0 || len(s.Automations) != 1 || s.Automations[0].Name != "check" {
			t.Errorf("%s: %v %v\n%s", head, p, s.Automations, got)
		}
	}
}
