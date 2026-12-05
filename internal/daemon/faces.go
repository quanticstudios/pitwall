package daemon

import (
	"cmp"
	"context"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/remote"
	"github.com/quanticstudios/pitwall/internal/roster"
)

const faceRecheck = 15 * time.Second

type avatarBlob struct {
	name string
	data []byte
}

type repoFaceCache struct {
	faces map[string]model.AgentFace
	at    time.Time
}

type faceCache struct {
	mu       sync.Mutex
	global   map[string]model.AgentFace
	globalAt time.Time
	// shortcut: byRepo and avatars grow without eviction for the daemon's lifetime, add an LRU or sweep unreferenced entries when long-lived daemons load many repos or churn portraits.
	byRepo  map[string]repoFaceCache
	avatars map[string]avatarBlob
}

var (
	builtinFacesOnce sync.Once
	builtinFacesMap  map[string]model.AgentFace
)

func builtinFaces() map[string]model.AgentFace {
	builtinFacesOnce.Do(func() {
		agents := roster.Builtin()
		builtinFacesMap = make(map[string]model.AgentFace, len(agents))
		for _, a := range agents {
			builtinFacesMap[a.Name] = model.AgentFace{
				Name:  a.Name,
				Title: a.Title,
				Color: a.Color,
				Glyph: a.Glyph,
			}
		}
	})
	return builtinFacesMap
}

func buildFaces(agents []roster.Agent, icons *remote.Icons) (map[string]model.AgentFace, map[string]avatarBlob) {
	builtins := builtinFaces()
	out := make(map[string]model.AgentFace, len(agents))
	var blobs map[string]avatarBlob
	for _, a := range agents {
		f := model.AgentFace{
			Name:  a.Name,
			Title: a.Title,
			Color: a.Color,
			Glyph: a.Glyph,
		}
		if b, ok := builtins[a.Name]; ok {
			f.Title = cmp.Or(f.Title, b.Title)
			f.Color = cmp.Or(f.Color, b.Color)
			f.Glyph = cmp.Or(f.Glyph, b.Glyph)
		}
		if a.Avatar != "" {
			if name, data, err := roster.ReadAvatar(a); err == nil && len(data) > 0 {
				if hash := icons.PutAvatar(name, data); hash != "" {
					f.Avatar = hash
					if blobs == nil {
						blobs = map[string]avatarBlob{}
					}
					blobs[hash] = avatarBlob{name: name, data: data}
				}
			}
		}
		out[a.Name] = f
	}
	return out, blobs
}

// ingestRoster stores faces and validated portrait bytes from an already-loaded
// roster slice. Runs outside d.mu.
func (d *Daemon) ingestRoster(repoRoot string, agents []roster.Agent) bool {
	faces, blobs := buildFaces(agents, &d.phoneIcons)
	now := time.Now()
	d.faces.mu.Lock()
	defer d.faces.mu.Unlock()
	if d.faces.avatars == nil {
		d.faces.avatars = map[string]avatarBlob{}
	}
	for h, b := range blobs {
		d.faces.avatars[h] = b
	}
	var changed bool
	if repoRoot == "" {
		changed = !maps.Equal(d.faces.global, faces)
		d.faces.global = faces
		d.faces.globalAt = now
	} else {
		if d.faces.byRepo == nil {
			d.faces.byRepo = map[string]repoFaceCache{}
		}
		changed = !maps.Equal(d.faces.byRepo[repoRoot].faces, faces)
		d.faces.byRepo[repoRoot] = repoFaceCache{faces: faces, at: now}
	}
	return changed
}

// refreshFaces reloads the roster for repoRoot ("" for global user agents)
// outside d.mu without touching settings hooks, because faces come solely
// from agent files and adjacent portraits. Returns whether any face changed.
func (d *Daemon) refreshFaces(repoRoot string) bool {
	dirs := []string{filepath.Join(config.Dir(), "agents")}
	if root := strings.TrimSpace(repoRoot); root != "" {
		dirs = append(dirs, filepath.Join(root, ".pitwall", "agents"))
	}
	agents, _ := roster.Load(dirs...)
	return d.ingestRoster(repoRoot, agents)
}

func (d *Daemon) faceStale(repoRoot string, now time.Time) bool {
	d.faces.mu.Lock()
	defer d.faces.mu.Unlock()
	if repoRoot == "" {
		return d.faces.globalAt.IsZero() || now.Sub(d.faces.globalAt) >= faceRecheck
	}
	c, ok := d.faces.byRepo[repoRoot]
	return !ok || now.Sub(c.at) >= faceRecheck
}

// facesLoop periodically refreshes cached agent faces and portraits in Serve's
// WaitGroup so snapshot() never spawns background work or reads settings hooks.
func (d *Daemon) facesLoop(ctx context.Context) {
	t := time.NewTicker(faceRecheck)
	defer t.Stop()
	for {
		d.refreshDueFaces(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (d *Daemon) refreshDueFaces(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	d.mu.Lock()
	if d.closing {
		d.mu.Unlock()
		return
	}
	seen := map[string]bool{}
	var roots []string
	collect := func(w model.Workspace) {
		if w.Lane.Agent == "" && len(w.Lane.Stages) == 0 {
			return
		}
		root := cmp.Or(w.RepoRoot, w.Path)
		if root == "" || seen[root] {
			return
		}
		seen[root] = true
		roots = append(roots, root)
	}
	for _, w := range d.st.Workspaces {
		collect(w)
	}
	for _, c := range d.st.Closed {
		collect(c.Tab)
	}
	d.mu.Unlock()

	now := time.Now()
	changed := false
	if d.faceStale("", now) && ctx.Err() == nil {
		if d.refreshFaces("") {
			changed = true
		}
	}
	for _, root := range roots {
		if ctx.Err() != nil {
			return
		}
		if d.faceStale(root, now) && d.refreshFaces(root) {
			changed = true
		}
	}
	if !changed || ctx.Err() != nil {
		return
	}
	d.mu.Lock()
	if d.closing {
		d.mu.Unlock()
		return
	}
	if d.phoneTick != nil {
		close(d.phoneTick)
		d.phoneTick = nil
	}
	for c := range d.clients {
		c.push(func() { c.state = true })
	}
	for c := range d.watchers {
		c.push(func() { c.state = true })
	}
	for w := range d.ctlWatch {
		w.changed()
	}
	d.mu.Unlock()
}

// fillFaces attaches cached AgentFace metadata to s.Faces, workspace lanes,
// stages, and closed tabs without doing disk I/O or starting background work.
func (d *Daemon) fillFaces(s *model.State) {
	d.faces.mu.Lock()
	global := d.faces.global
	if global == nil {
		global = builtinFaces()
	}
	merged := maps.Clone(global)
	repoMaps := map[string]map[string]model.AgentFace{}
	collectRoot := func(root string) {
		if root == "" {
			return
		}
		if _, seen := repoMaps[root]; seen {
			return
		}
		if c, ok := d.faces.byRepo[root]; ok {
			repoMaps[root] = c.faces
		} else {
			repoMaps[root] = nil
		}
	}
	for _, w := range s.Workspaces {
		if w.Lane.Agent != "" || len(w.Lane.Stages) > 0 {
			collectRoot(cmp.Or(w.RepoRoot, w.Path))
		}
	}
	for _, c := range s.Closed {
		if c.Tab.Lane.Agent != "" || len(c.Tab.Lane.Stages) > 0 {
			collectRoot(cmp.Or(c.Tab.RepoRoot, c.Tab.Path))
		}
	}
	d.faces.mu.Unlock()

	resolve := func(root, name string) *model.AgentFace {
		if name == "" {
			return nil
		}
		if rm := repoMaps[root]; rm != nil {
			if f, ok := rm[name]; ok {
				merged[name] = f
				cp := f
				return &cp
			}
		}
		if f, ok := merged[name]; ok {
			cp := f
			return &cp
		}
		f := model.AgentFace{Name: name}
		merged[name] = f
		return &f
	}

	for i := range s.Workspaces {
		w := &s.Workspaces[i]
		root := cmp.Or(w.RepoRoot, w.Path)
		if w.Lane.Agent != "" {
			w.Lane.Face = resolve(root, w.Lane.Agent)
		}
		if len(w.Lane.Stages) > 0 {
			stages := slices.Clone(w.Lane.Stages)
			for j := range stages {
				stages[j].Face = resolve(root, stages[j].Agent)
			}
			w.Lane.Stages = stages
		}
	}
	for i := range s.Closed {
		w := &s.Closed[i].Tab
		root := cmp.Or(w.RepoRoot, w.Path)
		if w.Lane.Agent != "" {
			w.Lane.Face = resolve(root, w.Lane.Agent)
		}
		if len(w.Lane.Stages) > 0 {
			stages := slices.Clone(w.Lane.Stages)
			for j := range stages {
				stages[j].Face = resolve(root, stages[j].Agent)
			}
			w.Lane.Stages = stages
		}
	}
	s.Faces = merged
}

// agentAvatar answers proto.AgentAvatar from the validated portrait cache.
func (d *Daemon) agentAvatar(m proto.AgentAvatar) proto.AgentAvatarResult {
	d.faces.mu.Lock()
	b := d.faces.avatars[m.Hash]
	d.faces.mu.Unlock()
	return proto.AgentAvatarResult{Hash: m.Hash, Name: b.name, Data: b.data}
}
