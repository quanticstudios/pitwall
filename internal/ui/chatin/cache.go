package chatin

import (
	"image"
	"strconv"
	"time"

	"gioui.org/layout"
	"gioui.org/op"

	"github.com/quanticstudios/pitwall/internal/flow"
	"github.com/quanticstudios/pitwall/internal/proto"
	"github.com/quanticstudios/pitwall/internal/session"
	"github.com/quanticstudios/pitwall/internal/ui/sidebar"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

// RecapAt is the context, in tokens, from which an expired chat offers
// to restart from a recap: below it the re-read costs little.
const RecapAt = 50_000

// CacheLeft is the countdown beside the context meter: "cache 3m" while
// the prompt cache that runs out at exp lives, in whole minutes rounded
// up, then "cache expired"; "" when exp is unknown.
func CacheLeft(exp, now time.Time) string {
	if exp.IsZero() {
		return ""
	}
	left := exp.Sub(now)
	if left <= 0 {
		return "cache expired"
	}
	return "cache " + strconv.Itoa(int((left+time.Minute-1)/time.Minute)) + "m"
}

// CacheLine is the line an expired chat shows above its composer: the
// context its next message re-reads uncached and what that costs at the
// list price of a cache write, one-hour when hour; "" below RecapAt.
func CacheLine(s *session.Snapshot, hour bool) string {
	if s == nil || s.Usage == nil || s.Usage.ContextTokens == nil || *s.Usage.ContextTokens < RecapAt {
		return ""
	}
	n := *s.Usage.ContextTokens
	line := "Cache expired: the next message re-reads " + Tokens(n) + " tokens"
	if id := usageModel(s); id != "" {
		t := flow.Tokens{CacheWrite: n}
		if hour {
			t.CacheWrite1h = n
		}
		if c, ok := (flow.Usage{Models: map[string]flow.Tokens{id: t}}).Cost(); ok {
			line += ", about " + sidebar.Dollars(c)
		}
	}
	return line
}

// usageModel is the model id of s's latest usage report, "" for none.
func usageModel(s *session.Snapshot) string {
	for i := len(s.UsageReports) - 1; i >= 0; i-- {
		for _, m := range s.UsageReports[i].Models {
			if m.Model != nil && *m.Model != "" {
				return *m.Model
			}
		}
	}
	return ""
}

// cacheCold reports whether env's chat sits idle with its prompt cache
// run out at now.
func cacheCold(env Env, now time.Time) bool {
	return !env.CacheExpires.IsZero() && !now.Before(env.CacheExpires) && env.Snap != nil && !env.Snap.Busy() && !Pending(env.Snap)
}

// cacheLeft is CacheLeft beside the context meter while the chat is idle,
// redrawn as its minutes count down.
func (c *Composer) cacheLeft(gtx layout.Context, th *theme.Theme, env Env) layout.Dimensions {
	if env.CacheExpires.IsZero() || env.Snap == nil || env.Snap.Busy() {
		return layout.Dimensions{}
	}
	if left := env.CacheExpires.Sub(gtx.Now); left > 0 {
		step := left % time.Minute
		if step == 0 {
			step = time.Minute
		}
		gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(step)})
	}
	return layout.Inset{Left: theme.SpaceXS, Right: theme.SpaceXS}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return text(gtx, th, th.UIFont, th.Sp(theme.Small), th.Muted, CacheLeft(env.CacheExpires, gtx.Now))
	})
}

// cacheRow is the head's line of an idle chat whose cache ran out with a
// large context: what the next message re-reads, and Restart from recap.
func (c *Composer) cacheRow(gtx layout.Context, th *theme.Theme, env Env) layout.Dimensions {
	if !env.Recap || !cacheCold(env, gtx.Now) {
		return layout.Dimensions{}
	}
	line := CacheLine(env.Snap, env.CacheHour)
	if line == "" {
		return layout.Dimensions{}
	}
	if c.recapBtn.Clicked(gtx) {
		c.out = append(c.out, proto.CacheRecap{Pane: env.Chat})
	}
	w, h := gtx.Constraints.Max.X, gtx.Dp(36)
	lg := gtx
	lg.Constraints = layout.Constraints{Min: image.Pt(max(0, w-2*gtx.Dp(theme.SpaceM)), h), Max: image.Pt(max(0, w-2*gtx.Dp(theme.SpaceM)), h)}
	o := op.Offset(image.Pt(gtx.Dp(theme.SpaceM), 0)).Push(gtx.Ops)
	layout.Flex{Alignment: layout.Middle}.Layout(lg,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return sidebar.Icon(gtx, "clock", gtx.Dp(12), th.Muted) }),
		layout.Rigid(layout.Spacer{Width: theme.SpaceS}.Layout),
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			return text(gtx, th, th.UIFont, th.Sp(theme.Small), th.Muted, line)
		}),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return textButton(gtx, th, &c.recapBtn, "Restart from recap")
		}),
	)
	o.Pop()
	return layout.Dimensions{Size: image.Pt(w, h)}
}
