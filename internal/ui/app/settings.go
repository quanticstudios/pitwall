package app

import (
	"cmp"

	"gioui.org/io/key"
	gl "gioui.org/layout"
	"gioui.org/op"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/model"
	"github.com/quanticstudios/pitwall/internal/skills"
	"github.com/quanticstudios/pitwall/internal/ui/settings"
)

// wireSettings routes settings page config writes through the shared ordered
// background writer once, so reopening Settings never rewrites callback fields
// while a save completion reads them.
func (u *ui) wireSettings() {
	if u.settings.Enqueue != nil {
		return
	}
	u.settings.Invalidate = u.invalidate
	u.settings.Enqueue = func(fn func() error, done func(error)) {
		u.cfgWrite.enqueue(fn, done, u.reloadNow)
	}
}

// openSettings shows the settings page in place of the active tab's panes.
func (u *ui) openSettings() {
	u.settingsWS = u.nav.workspace
	u.wireSettings()
	u.settings.Version = Version
	u.settings.Show(cmp.Or(u.cfg.Path, config.Path()))
	u.loadSettingsModels(u.settings.Repo)
}

func (u *ui) loadSettingsModels(repo string) {
	u.wireSettings()
	path := cmp.Or(u.cfg.Path, config.Path())
	mv := settings.LoadModelsView(u.cfg, repo, skills.DefaultEnv(repo))
	mv.OnEdit = func(edits []settings.ModelsEdit) {
		cp := make([]settings.ModelsEdit, len(edits))
		for i, e := range edits {
			if e.Value != nil {
				v := *e.Value
				e.Value = &v
			}
			cp[i] = e
		}
		u.settings.Enqueue(func() error {
			return settings.ApplyModelsEdits(path, cp)
		}, func(err error) {
			u.settings.Post(func() {
				u.settings.SetError(err)
				if err == nil && u.reloadNow == nil {
					u.reloadConfig()
				}
			})
		})
	}
	u.settings.Models = mv
	u.settingsModelsRepo = repo
}

// settingsKeys lets the page take its keys before the window's shortcuts:
// a chord being recorded, and Escape. An open switcher or dialog keeps
// Escape.
func (u *ui) settingsKeys(gtx gl.Context) {
	if !u.nav.switcherVisible() && u.modal.kind == modalNone {
		u.wireSettings()
		u.settingsResult(u.settings.Keys(gtx))
	}
}

// settingsShortcut handles open_settings, which opens and closes the page.
func (u *ui) settingsShortcut(e key.Event) bool {
	if u.nav.tabMode || u.nav.paneMode || u.nav.bind().Action(e) != "open_settings" {
		return false
	}
	if e.State == key.Press {
		u.toggleSettings()
	}
	return true
}

// toggleSettings opens the settings page, or closes it when it is shown.
func (u *ui) toggleSettings() {
	if u.settings.Shown() {
		u.settings.Hide()
	} else {
		u.openSettings()
	}
}

// layoutSettings draws the page, or the panes again once another tab is
// selected (from the keyboard, say).
func (u *ui) layoutSettings(gtx gl.Context, st *model.State) {
	if u.nav.workspace != u.settingsWS {
		u.settings.Hide()
		u.layoutUnderlying(gtx, st)
		return
	}
	u.settings.Limits = u.limits.get()
	u.settings.RefreshLimits = u.limits.refresh
	u.settings.Skillshare = ssShown
	u.settings.Repo = ""
	if w := findWorkspace(st, u.settingsWS); w != nil {
		u.settings.Repo = cmp.Or(w.WorktreeRoot, w.RepoRoot, w.Path) // as the daemon keys fleet outcomes
	}
	u.wireSettings()
	if u.settings.Models == nil || u.settingsModelsRepo != u.settings.Repo {
		u.loadSettingsModels(u.settings.Repo)
	}
	u.settingsResult(u.settings.Layout(gtx, u.th, u.cfg, u.probs))
	if !u.settings.Shown() {
		gtx.Execute(op.InvalidateCmd{})
	}
}

func (u *ui) settingsResult(r settings.Result) {
	switch r {
	case settings.Closed:
		u.settings.Hide()
	case settings.Saved:
		if u.reloadNow == nil {
			u.reloadConfig()
		}
	case settings.InstallHooks:
		u.openHooks()
	case settings.InstallStatusline:
		u.openHooksWith(true)
	case settings.AskAgent:
		u.task.preset, u.nav.task = u.settings.TaskPrompt(), true
	}
}

// reloadConfig applies config.toml now, after the page wrote it, rather
// than when the watcher next polls.
func (u *ui) reloadConfig() {
	l := loadConfig()
	u.cfgMu.Lock()
	u.watchTheme = l.s.ThemeName
	u.cfgMu.Unlock()
	u.apply(l)
	if u.report != nil {
		u.report(l.probs)
	}
}
