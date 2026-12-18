package settings

import (
	"regexp"
	"strings"

	gl "gioui.org/layout"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/quanticstudios/pitwall/internal/config"
)

// listField is a single-line editor for a string-array key: its items
// as a shell line, so an item with a space is quoted, or with words set,
// split at spaces with no quoting, which keeps a regular expression's
// backslashes. Enter or leaving it saves; an empty line removes the key.
// check, when set, refuses an item with its error, and nothing saves.
func (p *Page) listField(table, k string, cur []string, words bool, check func(string) error, placeholder string, width unit.Dp) gl.Widget {
	id := table + "." + k
	if p.lists == nil {
		p.lists = map[string]*textField{}
	}
	f := p.lists[id]
	if f == nil {
		f = &textField{}
		p.lists[id] = f
	}
	shown := config.JoinShell(cur)
	if words {
		shown = strings.Join(cur, " ")
	}
	return func(gtx gl.Context) gl.Dimensions {
		e := &f.e
		e.SingleLine, e.Submit = true, true
		submit := false
		for {
			ev, ok := e.Update(gtx)
			if !ok {
				break
			}
			if _, ok := ev.(widget.SubmitEvent); ok {
				submit = true
			}
		}
		focused := gtx.Focused(e)
		switch v := strings.TrimSpace(e.Text()); {
		case (submit || f.focused && !focused) && v != shown:
			if v, err := parseList(v, words, check); err != nil {
				p.err = err.Error()
			} else if len(v) == 0 {
				p.save(table, k, nil)
			} else {
				p.saveValue(table, k, tomlArray(v))
			}
		case !focused && e.Text() != shown:
			e.SetText(shown)
		}
		f.focused = focused
		gtx.Constraints.Max.X = min(gtx.Constraints.Max.X, gtx.Dp(width))
		return p.field(gtx, e, placeholder, false)
	}
}

func parseList(line string, words bool, check func(string) error) ([]string, error) {
	items := strings.Fields(line)
	if !words {
		var err error
		if items, err = config.SplitShell(line); err != nil {
			return nil, err
		}
	}
	if check != nil {
		for _, it := range items {
			if err := check(it); err != nil {
				return nil, err
			}
		}
	}
	return items, nil
}

// tomlArray is items as a TOML array of strings.
func tomlArray(items []string) string {
	q := make([]string, len(items))
	for i, it := range items {
		q[i] = config.Quote(it)
	}
	return "[" + strings.Join(q, ", ") + "]"
}

// patternSources are compiled patterns' own text.
func patternSources(res []*regexp.Regexp) []string {
	out := make([]string, len(res))
	for i, re := range res {
		out[i] = re.String()
	}
	return out
}

// checkPattern refuses an item that is no Go regular expression.
func checkPattern(s string) error {
	_, err := regexp.Compile(s)
	return err
}
