package settings

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"gioui.org/io/key"
	gl "gioui.org/layout"
	"gioui.org/op"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/config"
	"github.com/quanticstudios/pitwall/internal/ui/kit"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

const ghosttyDD = "ghostty-import"

type pickResult struct {
	path string
	err  error
}

// themeImport is the inline Ghostty/iTerm2 theme importer on Settings, Appearance.
type themeImport struct {
	open    bool
	focus   bool
	src     widget.Editor
	ghostty []string // installed Ghostty themes found on this machine
	picking bool
	picked  chan pickResult
	err     string
	note    string
}

// pickThemeFileFn opens a native file chooser; replaced in tests.
var pickThemeFileFn = pickThemeFile

func pickThemeFile() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	switch runtime.GOOS {
	case "darwin":
		out, err := exec.CommandContext(ctx, "osascript", "-e", `POSIX path of (choose file with prompt "Import Ghostty or iTerm2 theme")`).Output()
		if err != nil {
			return "", nil // user cancelled
		}
		return strings.TrimSpace(string(out)), nil
	case "windows":
		script := `Add-Type -AssemblyName System.Windows.Forms; $d = New-Object System.Windows.Forms.OpenFileDialog; $d.Title = 'Import theme'; $d.Filter = 'All files (*.*)|*.*|iTerm2 themes (*.itermcolors)|*.itermcolors'; if ($d.ShowDialog() -eq 'OK') { Write-Output $d.FileName }`
		out, err := exec.CommandContext(ctx, "powershell", "-NoProfile", "-NonInteractive", "-Command", script).Output()
		if err != nil {
			return "", nil
		}
		return strings.TrimSpace(string(out)), nil
	default:
		if bin, err := exec.LookPath("zenity"); err == nil {
			out, err := exec.CommandContext(ctx, bin, "--file-selection", "--title=Import theme").Output()
			if err != nil {
				return "", nil // user cancelled
			}
			return strings.TrimSpace(string(out)), nil
		}
		if bin, err := exec.LookPath("kdialog"); err == nil {
			out, err := exec.CommandContext(ctx, bin, "--getopenfilename", ".", "All files (*)").Output()
			if err != nil {
				return "", nil
			}
			return strings.TrimSpace(string(out)), nil
		}
		return "", errors.New("no file dialog (zenity or kdialog) found; paste a file path or Ghostty theme name")
	}
}

func (p *Page) startPickThemeFile(gtx gl.Context) {
	if p.im.picking {
		return
	}
	p.im.picking = true
	p.im.err = ""
	ch := make(chan pickResult, 1)
	p.im.picked = ch
	go func() {
		path, err := pickThemeFileFn()
		ch <- pickResult{path: path, err: err}
	}()
	gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(150 * time.Millisecond)})
}

func (p *Page) pollThemePick(gtx gl.Context) {
	if !p.im.picking || p.im.picked == nil {
		return
	}
	select {
	case res := <-p.im.picked:
		p.im.picking = false
		p.im.picked = nil
		if res.err != nil {
			p.im.err = res.err.Error()
		} else if res.path != "" {
			p.im.src.SetText(res.path)
			p.runThemeImport(res.path)
		}
		gtx.Execute(op.InvalidateCmd{})
	default:
		gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(150 * time.Millisecond)})
	}
}

// runThemeImport imports source into the config dir's themes folder, refreshes
// the page's theme list, and applies a single imported theme when not
// following the system appearance.
func (p *Page) runThemeImport(source string) {
	themesDir := filepath.Join(filepath.Dir(p.path()), "themes")
	res, err := config.ImportTheme(source, "", themesDir)
	if err != nil {
		p.im.err = err.Error()
		p.im.note = ""
		return
	}
	p.ReloadThemes()
	p.im.err = ""
	p.im.open = false
	p.im.src.SetText("")
	if len(res) == 1 {
		if p.s.FollowSystem {
			p.im.note = fmt.Sprintf("Imported %s. Pick it for light or dark mode below.", res[0].Name)
		} else {
			p.im.note = fmt.Sprintf("Imported and applied %s.", res[0].Name)
			p.saveValue("theme", "name", config.Quote(res[0].Name))
		}
	} else {
		p.im.note = fmt.Sprintf("Imported %d themes.", len(res))
	}
}

func (p *Page) importThemeControl(gtx gl.Context) gl.Dimensions {
	c := p.btn("theme-import-open")
	for c.Clicked(gtx) {
		p.im.open = !p.im.open
		p.im.err = ""
		if p.im.open {
			p.im.focus = true
			p.im.note = ""
			p.dd = ""
		}
		gtx.Execute(op.InvalidateCmd{})
	}
	label := "Import theme"
	if p.im.open {
		label = "Close"
	}
	return p.button(gtx, c, secondary, label)
}

func (p *Page) importThemeBelowWidget() gl.Widget {
	if !p.im.open && p.im.note == "" && !p.im.picking {
		return nil
	}
	return p.importThemeBelow
}

func (p *Page) importThemeBelow(gtx gl.Context) gl.Dimensions {
	th := p.th
	p.pollThemePick(gtx)
	if !p.im.open {
		if p.im.note == "" {
			return gl.Dimensions{}
		}
		return p.para(gtx, th.UIFont, th.Sp(theme.Small), th.Muted, p.im.note)
	}
	p.im.src.SingleLine, p.im.src.Submit = true, true
	for {
		ev, ok := p.im.src.Update(gtx)
		if !ok {
			break
		}
		if _, ok := ev.(widget.SubmitEvent); ok {
			p.runThemeImport(p.im.src.Text())
			gtx.Execute(op.InvalidateCmd{})
		}
	}
	if p.im.focus {
		p.im.focus = false
		gtx.Execute(key.FocusCmd{Tag: &p.im.src})
	}
	browse := p.btn("theme-import-browse")
	for browse.Clicked(gtx) {
		p.startPickThemeFile(gtx)
	}
	doImport := p.btn("theme-import-submit")
	for doImport.Clicked(gtx) {
		p.runThemeImport(p.im.src.Text())
		gtx.Execute(op.InvalidateCmd{})
	}
	browseKind := secondary
	if p.im.picking {
		browseKind = secondary.Disabled()
	}
	importKind := primary.When(strings.TrimSpace(p.im.src.Text()) != "")

	var kids []gl.FlexChild
	kids = append(kids, gl.Rigid(func(gtx gl.Context) gl.Dimensions {
		return gl.Flex{Alignment: gl.Middle}.Layout(gtx,
			gl.Flexed(1, func(gtx gl.Context) gl.Dimensions {
				return p.field(gtx, &p.im.src, "Path to Ghostty or .itermcolors file, folder, or Ghostty theme name", false)
			}),
			gl.Rigid(gl.Spacer{Width: theme.SpaceS}.Layout),
			gl.Rigid(func(gtx gl.Context) gl.Dimensions {
				label := "Browse…"
				if p.im.picking {
					label = "Choosing…"
				}
				return p.button(gtx, browse, browseKind, label)
			}),
			gl.Rigid(gl.Spacer{Width: theme.SpaceS}.Layout),
			gl.Rigid(func(gtx gl.Context) gl.Dimensions {
				return p.button(gtx, doImport, importKind, "Import")
			}),
		)
	}))
	if len(p.im.ghostty) > 0 {
		kids = append(kids,
			gl.Rigid(gl.Spacer{Height: theme.SpaceS}.Layout),
			gl.Rigid(func(gtx gl.Context) gl.Dimensions {
				return hstack(gtx, theme.SpaceS,
					func(gtx gl.Context) gl.Dimensions {
						return p.text(gtx, th.UIFont, th.Sp(theme.Small), th.Muted, "Or pick from installed Ghostty themes:")
					},
					p.ghosttyPicker,
				)
			}),
		)
	}
	if p.im.err != "" {
		kids = append(kids,
			gl.Rigid(gl.Spacer{Height: theme.SpaceXS}.Layout),
			gl.Rigid(func(gtx gl.Context) gl.Dimensions {
				return p.para(gtx, th.UIFont, th.Sp(theme.Small), th.Red, p.im.err)
			}),
		)
	}
	return gl.Flex{Axis: gl.Vertical}.Layout(gtx, kids...)
}

func (p *Page) ghosttyPicker(gtx gl.Context) gl.Dimensions {
	return p.richDropdown(ghosttyDD, dropdownSpec{
		triggerW: 220, popW: 260, maxHeight: 260, search: true,
		placeholder: "Filter Ghostty themes", empty: "No Ghostty theme matches",
		trigger: func(gtx gl.Context, maxW int) gl.Dimensions {
			gtx.Constraints.Max.X = maxW
			return p.text(gtx, p.th.UIFont, p.th.Sp(theme.Body), p.th.Muted, fmt.Sprintf("Browse %d themes…", len(p.im.ghostty)))
		},
		open: func(q string) ([]kit.DropdownItem, int, func(int)) {
			q = strings.ToLower(q)
			var shown []string
			var items []kit.DropdownItem
			for _, name := range p.im.ghostty {
				if strings.Contains(strings.ToLower(name), q) {
					shown = append(shown, name)
					items = append(items, kit.DropdownItem{Btn: p.btn("ghostty:" + name), Label: name})
				}
			}
			return items, -1, func(i int) {
				p.runThemeImport(shown[i])
				gtx.Execute(op.InvalidateCmd{})
			}
		},
	})(gtx)
}
