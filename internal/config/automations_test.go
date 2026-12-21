package config

import (
	"os"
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
		"event='other'",
		"webhook='report'",
		"webhook='report'\nsecret_env='not a variable'",
		"event='tab_done'\nmax_concurrent=0",
		"event='tab_done'\ncooldown='-1s'",
		"event='tab_done'\ncron='* * * * *'",
		"event='tab_done'\nenabled='false'",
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
