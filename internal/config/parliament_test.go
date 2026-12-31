package config

import (
	"strings"
	"testing"
	"time"
)

func TestParliament(t *testing.T) {
	const presets = "[[agents.preset]]\nname = \"A\"\nagent = \"claude\"\n[[agents.preset]]\nname = \"B\"\nagent = \"codex\"\n[council]\nseats = [\"A\", \"B\"]\n"
	s, probs := LoadFile(write(t, t.TempDir(), "config.toml", presets))
	if p := s.Parliament; len(probs) > 0 || p.Enabled || p.Depth != "auto" || p.MinDepth != "quick" || p.TimeLimit != 0 || len(p.Pins) != 0 {
		t.Errorf("default %+v %s", p, msgs(probs))
	}
	s, probs = LoadFile(write(t, t.TempDir(), "config.toml", presets+"[parliament]\nenabled = true\ndepth = \"deep\"\nmin_depth = \"standard\"\ntime_limit = 30\n[parliament.pins]\nspeaker = \"B\"\n"))
	if p := s.Parliament; len(probs) > 0 || !p.Enabled || p.Depth != "deep" || p.MinDepth != "standard" || p.TimeLimit != 30*time.Minute || p.Pins["speaker"] != "B" || len(p.Pins) != 1 {
		t.Errorf("set %+v %s", p, msgs(probs))
	}
	s, probs = LoadFile(write(t, t.TempDir(), "config.toml", presets+"[parliament]\ndepth = \"max\"\ntime_limit = 5\n[parliament.pins]\nclerk = \"C\"\n"))
	if p := s.Parliament; p.Depth != "auto" || p.TimeLimit != 0 || len(p.Pins) != 0 || len(probs) != 3 || !strings.Contains(msgs(probs), "no [council] seat, so pitwall picks the Clerk") {
		t.Errorf("bad values %+v %s", p, msgs(probs))
	}
}
