package race

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/quanticstudios/pitwall/internal/store"
)

// Race is what pitwall race start records. Scoring reads the check from
// here, so a worker cannot change it on its branch.
type Race struct {
	Name     string    `json:"name"` // a gitstat.Slug
	Root     string    `json:"root"` // the repository's main worktree
	Check    string    `json:"check"`
	Lower    bool      `json:"lower_is_better"`
	Runs     int       `json:"runs"`
	Base     string    `json:"base"` // the commit every branch started from
	Branches []Branch  `json:"branches"`
	Started  time.Time `json:"started"`
}

// Branch is one worker's branch and what it was told to try.
type Branch struct {
	Name      string `json:"branch"`
	Direction string `json:"direction"`
}

// Better is the word for the direction that wins.
func (r Race) Better() string {
	if r.Lower {
		return "lower"
	}
	return "higher"
}

// file is the race's file under state, pitwall's state directory: races of
// one name in two repositories are two races.
func file(state, root, name string) string {
	return filepath.Join(state, "races", fmt.Sprintf("%.6x-%s.json", sha256.Sum256([]byte(root)), name))
}

// Save writes r under state.
func (r Race) Save(state string) error {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return store.WriteAtomic(file(state, r.Root, r.Name), data)
}

// Load reads the race called name in the repository at root.
func Load(state, root, name string) (Race, error) { return read(file(state, root, name)) }

func read(path string) (Race, error) {
	var r Race
	data, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(data, &r)
	}
	return r, err
}

// List reads the races of the repository at root, by name.
func List(state, root string) ([]Race, error) {
	paths, err := filepath.Glob(file(state, root, "*"))
	if err != nil {
		return nil, err
	}
	races := []Race{}
	for _, p := range paths {
		r, err := read(p)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		races = append(races, r)
	}
	return races, nil
}

// Together reports whether branches a and b race each other in the
// repository at root. Records it can't read make it false.
func Together(state, root, a, b string) bool {
	races, _ := List(state, root)
	in := func(r Race, name string) bool {
		return slices.ContainsFunc(r.Branches, func(b Branch) bool { return b.Name == name })
	}
	return slices.ContainsFunc(races, func(r Race) bool { return in(r, a) && in(r, b) })
}
