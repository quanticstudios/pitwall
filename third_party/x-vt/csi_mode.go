package vt

import (
	"io"

	"github.com/charmbracelet/x/ansi"
)

func (e *Emulator) handleMode(params ansi.Params, set, isAnsi bool) {
	for _, p := range params {
		param := p.Param(-1)
		if param == -1 {
			// Missing parameter, ignore
			continue
		}

		mode := decMode(param) // pitwall: was ansi.DECMode(param), boxed on every call
		if isAnsi {
			mode = ansi.ANSIMode(param)
		}

		setting := e.modes[mode]
		if setting == ansi.ModePermanentlyReset || setting == ansi.ModePermanentlySet {
			// Permanently set modes are ignored.
			continue
		}

		setting = ansi.ModeReset
		if set {
			setting = ansi.ModeSet
		}

		e.setMode(mode, setting)
	}
}

// pitwall: decMode returns DEC mode n as an ansi.Mode. Converting a number of
// 256 or more to the interface allocates, and programs set modes such as
// synchronized output (2026) on every frame. The modes this emulator knows
// convert from constants instead, which the compiler stores statically.
func decMode(n int) ansi.Mode {
	switch n {
	case 1000:
		return ansi.ModeMouseNormal
	case 1001:
		return ansi.ModeMouseHighlight
	case 1002:
		return ansi.ModeMouseButtonEvent
	case 1003:
		return ansi.ModeMouseAnyEvent
	case 1004:
		return ansi.ModeFocusEvent
	case 1005:
		return ansi.ModeMouseExtUtf8
	case 1006:
		return ansi.ModeMouseExtSgr
	case 1007:
		return ansi.DECMode(1007) // alternate scroll
	case 1015:
		return ansi.ModeMouseExtUrxvt
	case 1016:
		return ansi.ModeMouseExtSgrPixel
	case 1047:
		return ansi.ModeAltScreen
	case 1048:
		return ansi.ModeSaveCursor
	case 1049:
		return ansi.ModeAltScreenSaveCursor
	case 2004:
		return ansi.ModeBracketedPaste
	case 2026:
		return ansi.ModeSynchronizedOutput
	case 2027:
		return ansi.ModeUnicodeCore
	case 2031:
		return ansi.ModeLightDark
	case 2048:
		return ansi.ModeInBandResize
	case 9001:
		return ansi.ModeWin32Input
	}
	return ansi.DECMode(n)
}

// setAltScreenMode sets the alternate screen mode.
func (e *Emulator) setAltScreenMode(on bool) {
	if (on && e.scr == &e.scrs[1]) || (!on && e.scr == &e.scrs[0]) {
		// Already in alternate screen mode, or normal screen, do nothing.
		return
	}
	if on {
		e.scr = &e.scrs[1]
		e.scrs[1].cur = e.scrs[0].cur
		e.scr.Clear()
		e.scr.ClearTouched()
		e.setCursor(0, 0)
	} else {
		e.scr = &e.scrs[0]
	}
	if e.cb.AltScreen != nil {
		e.cb.AltScreen(on)
	}
	if e.cb.CursorVisibility != nil {
		e.cb.CursorVisibility(!e.scr.cur.Hidden)
	}
}

// saveCursor saves the cursor position.
func (e *Emulator) saveCursor() {
	e.scr.SaveCursor()
}

// restoreCursor restores the cursor position.
func (e *Emulator) restoreCursor() {
	e.scr.RestoreCursor()
}

// setMode sets the mode to the given value.
func (e *Emulator) setMode(mode ansi.Mode, setting ansi.ModeSetting) {
	if e.logger != nil { // pitwall: boxing the arguments allocated on every mode change
		e.logf("setting mode %T(%v) to %v", mode, mode, setting)
	}
	e.modes[mode] = setting
	switch mode {
	case ansi.ModeAutoWrap: // pitwall
		e.autoWrap = setting.IsSet()
	case ansi.ModeTextCursorEnable:
		e.scr.setCursorHidden(!setting.IsSet())
	case ansi.ModeAltScreen:
		e.setAltScreenMode(setting.IsSet())
	case ansi.ModeSaveCursor:
		if setting.IsSet() {
			e.saveCursor()
		} else {
			e.restoreCursor()
		}
	case ansi.ModeAltScreenSaveCursor: // Alternate Screen Save Cursor (1047 & 1048)
		// Save primary screen cursor position
		// Switch to alternate screen
		// Doesn't support scrollback
		if setting.IsSet() {
			e.saveCursor()
		}
		e.setAltScreenMode(setting.IsSet())
	case ansi.ModeInBandResize:
		if setting.IsSet() {
			_, _ = io.WriteString(e.pw, ansi.InBandResize(e.Height(), e.Width(), 0, 0))
		}
	}
	if setting.IsSet() {
		if e.cb.EnableMode != nil {
			e.cb.EnableMode(mode)
		}
	} else if setting.IsReset() {
		if e.cb.DisableMode != nil {
			e.cb.DisableMode(mode)
		}
	}
}

// isModeSet returns true if the mode is set.
func (e *Emulator) isModeSet(mode ansi.Mode) bool {
	m, ok := e.modes[mode]
	return ok && m.IsSet()
}
