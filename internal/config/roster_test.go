package config

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"

	"github.com/quanticstudios/pitwall/internal/roster"
)

func TestRosterConfigDefaults(t *testing.T) {
	s, probs := LoadFile(filepath.Join(t.TempDir(), "config.toml"))
	if len(probs) > 0 {
		t.Fatalf("unexpected problems: %s", msgs(probs))
	}
	if s.AgentSkillsSet || !reflect.DeepEqual(s.AgentSkills, []string{"pitwall"}) {
		t.Errorf("AgentSkills = %v (set=%v), want [pitwall] (set=false)", s.AgentSkills, s.AgentSkillsSet)
	}
	if len(s.Models.ProvidersOff) != 0 || len(s.Models.Overrides) != 0 || len(s.AgentOverrides) != 0 {
		t.Errorf("unexpected non-empty defaults: models=%+v agents=%+v", s.Models, s.AgentOverrides)
	}
	if d := Default(); !strings.Contains(d, "[models]") || !strings.Contains(d, "# providers_off = []") || !strings.Contains(d, `# skills = ["pitwall"]`) {
		t.Errorf("Default() missing roster keys")
	}
}

func TestRosterConfigModelsAndAgents(t *testing.T) {
	const src = `
[models]
providers_off = ["gpt"]

[models.sol]
cost = 5
ui_taste = 8.5

[models.opus]
intel = 10
writing = 6.5

[agents]
skills = ["pitwall", "tdd"]

[agents.designer]
skills = ["ux-ui"]

[agents.designer.ranks_by]
intel = 2
ui_taste = 3
writing = 0
cost = 1

[agents.custom_role.ranks_by]
intel = 3
`
	s, probs := LoadFile(write(t, t.TempDir(), "config.toml", src))
	if len(probs) > 0 {
		t.Fatalf("problems: %s", msgs(probs))
	}
	if !reflect.DeepEqual(s.Models.ProvidersOff, []string{"gpt"}) {
		t.Errorf("ProvidersOff = %v", s.Models.ProvidersOff)
	}
	wantSol := map[roster.Axis]float64{roster.AxisCost: 5, roster.AxisUITaste: 8.5}
	if !reflect.DeepEqual(s.Models.Overrides["sol"], wantSol) {
		t.Errorf("sol overrides = %v, want %v", s.Models.Overrides["sol"], wantSol)
	}
	wantOpus := map[roster.Axis]float64{roster.AxisIntel: 10, roster.AxisWriting: 6.5}
	if !reflect.DeepEqual(s.Models.Overrides["opus"], wantOpus) {
		t.Errorf("opus overrides = %v, want %v", s.Models.Overrides["opus"], wantOpus)
	}
	if !s.AgentSkillsSet || !reflect.DeepEqual(s.AgentSkills, []string{"pitwall", "tdd"}) {
		t.Errorf("AgentSkills = %v (set=%v)", s.AgentSkills, s.AgentSkillsSet)
	}
	des := s.AgentOverrides["designer"]
	if !des.SkillsSet || !reflect.DeepEqual(des.Skills, []string{"ux-ui"}) {
		t.Errorf("designer skills = %+v", des)
	}
	wantWeights := map[roster.Axis]int{roster.AxisIntel: 2, roster.AxisUITaste: 3, roster.AxisWriting: 0, roster.AxisCost: 1}
	if !reflect.DeepEqual(des.RanksBy, wantWeights) {
		t.Errorf("designer ranks_by = %v, want %v", des.RanksBy, wantWeights)
	}
	custom := s.AgentOverrides["custom_role"]
	if custom.SkillsSet || !reflect.DeepEqual(custom.RanksBy, map[roster.Axis]int{roster.AxisIntel: 3}) {
		t.Errorf("custom_role = %+v", custom)
	}

	// Explicit empty [agents] skills clears the default ["pitwall"].
	sEmpty, probs := LoadFile(write(t, t.TempDir(), "config.toml", "[agents]\nskills = []\n[models.sol]\n[agents.designer]\n[agents.designer.ranks_by]\n"))
	if len(probs) > 0 {
		t.Fatalf("empty tables: %s", msgs(probs))
	}
	if !sEmpty.AgentSkillsSet || sEmpty.AgentSkills == nil || len(sEmpty.AgentSkills) != 0 {
		t.Errorf("explicit empty skills = %#v (set=%v), want empty non-nil slice (set=true)", sEmpty.AgentSkills, sEmpty.AgentSkillsSet)
	}
	if len(sEmpty.Models.Overrides) != 0 || len(sEmpty.AgentOverrides) != 0 {
		t.Errorf("empty subtables should not add overrides: models=%v agents=%v", sEmpty.Models.Overrides, sEmpty.AgentOverrides)
	}
}

func TestRosterConfigValidation(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want string
	}{
		{"unknown provider", "[models]\nproviders_off = [\"grok\"]\n", "models.providers_off"},
		{"duplicate provider", "[models]\nproviders_off = [\"gpt\", \"gpt\"]\n", "listed twice"},
		{"typo in [models]", "[models]\nprovidrs_off = [\"gpt\"]\n", `did you mean "providers_off"`},
		{"unknown model", "[models.opsu]\nintel = 9\n", `did you mean "opus"`},
		{"score too low", "[models.sol]\ncost = 0.5\n", "models.sol.cost"},
		{"score too high", "[models.sol]\nintel = 11\n", "models.sol.intel"},
		{"score not half-step", "[models.sol]\nintel = 8.3\n", "models.sol.intel"},
		{"score quarter-step", "[models.opus]\nui_taste = 7.25\n", "models.opus.ui_taste"},
		{"bare taste axis", "[models.sol]\ntaste = 8\n", `unknown key "taste"`},
		{"empty global skill", "[agents]\nskills = [\"\"]\n", "agents.skills"},
		{"duplicate global skill", "[agents]\nskills = [\"pitwall\", \"pitwall\"]\n", "listed twice"},
		{"bad agent weight range", "[agents.designer.ranks_by]\nintel = 4\n", "agents.designer.ranks_by.intel"},
		{"non-integer weight", "[agents.designer.ranks_by]\ncost = 1.5\n", "agents.designer.ranks_by.cost"},
		{"bare taste weight", "[agents.designer.ranks_by]\ntaste = 2\n", `unknown key "taste"`},
		{"typo in [agents]", "[agents]\nskilz = [\"pitwall\"]\n", `did you mean "skills"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, probs := LoadFile(write(t, t.TempDir(), "config.toml", tc.src))
			if got := msgs(probs); !strings.Contains(got, tc.want) {
				t.Errorf("problems = %q, want substring %q", got, tc.want)
			}
		})
	}
}

func TestRosterConfigSchemaAndEdit(t *testing.T) {
	var root map[string]any
	if err := json.Unmarshal(Schema(), &root); err != nil {
		t.Fatal(err)
	}
	check := func(name, doc string, valid bool) {
		t.Helper()
		var m map[string]any
		if _, err := toml.Decode(doc, &m); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		errs := validate(root, root, m, "")
		if valid != (len(errs) == 0) {
			t.Errorf("%s: valid=%v, errors=%v", name, valid, errs)
		}
	}

	check("valid models and agents", `
[models]
providers_off = ["gpt"]
[models.sol]
cost = 5
[agents]
skills = ["pitwall"]
[agents.designer]
skills = ["ux-ui"]
[agents.designer.ranks_by]
intel = 1
ui_taste = 3
writing = 0
cost = 1
`, true)
	check("bad model score", "[models.sol]\ncost = 12\n", false)
	check("bare taste in model", "[models.sol]\ntaste = 5\n", false)
	check("bad weight", "[agents.designer.ranks_by]\nintel = 4\n", false)
	check("typo key in models", "[models]\nprovidrs_off = [\"gpt\"]\n", false)
	check("typo key in agents", "[agents]\nkeep_awak = true\n", false)

	// SetKey / RemoveKey round-trip.
	p := filepath.Join(t.TempDir(), "config.toml")
	if err := SetKeys(p,
		KeyEdit{Table: "models", Key: "providers_off", Value: ptr(`["gpt"]`)},
		KeyEdit{Table: "models.sol", Key: "cost", Value: ptr("5")},
		KeyEdit{Table: "agents", Key: "skills", Value: ptr(`["pitwall", "tdd"]`)},
		KeyEdit{Table: "agents.designer.ranks_by", Key: "intel", Value: ptr("2")},
	); err != nil {
		t.Fatal(err)
	}
	s, probs := LoadFile(p)
	if len(probs) > 0 {
		t.Fatalf("after SetKeys: %s", msgs(probs))
	}
	if !reflect.DeepEqual(s.Models.ProvidersOff, []string{"gpt"}) || s.Models.Overrides["sol"][roster.AxisCost] != 5 || s.AgentOverrides["designer"].RanksBy[roster.AxisIntel] != 2 {
		t.Fatalf("unexpected settings after SetKeys: models=%+v agents=%+v", s.Models, s.AgentOverrides)
	}
	if err := RemoveKey(p, "models.sol", "cost"); err != nil {
		t.Fatal(err)
	}
	s, probs = LoadFile(p)
	if len(probs) > 0 || len(s.Models.Overrides) != 0 {
		t.Fatalf("after RemoveKey: probs=%s overrides=%v", msgs(probs), s.Models.Overrides)
	}
}

func ptr(s string) *string { return &s }
