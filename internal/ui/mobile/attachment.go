package mobile

import (
	"context"
	"errors"
	"image"

	"gioui.org/io/clipboard"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/widget"
	"github.com/quanticstudios/pitwall/internal/ui/chatin"
	"github.com/quanticstudios/pitwall/internal/ui/theme"
)

type attachment struct {
	data   []byte
	thumb  paint.ImageOp
	remote string
}
type imageAPI interface {
	Upload(context.Context, string, []byte) (string, error)
	SendImage(context.Context, string, string, string) (uint64, error)
}

func newAttachment(b []byte) (*attachment, error) {
	// Keep only a thumbnail after decoding; the original bytes go to the daemon.
	thumb, err := chatin.Thumb(b, 64, 64)
	if err != nil {
		return nil, err
	}
	return &attachment{data: b, thumb: paint.NewImageOp(thumb)}, nil
}

func (c *chatView) imageClicks(gtx C, env chatEnv) {
	k := &c.cmp
	if k.removeImage.Clicked(gtx) && !k.sending {
		k.attachment = nil
	}
	for _, b := range []struct {
		button    *widget.Clickable
		clipboard bool
	}{{&k.attach, false}, {&k.pasteImage, true}} {
		if b.button.Clicked(gtx) && env.Attach && !k.sending && !k.loadingImage {
			k.loadingImage = true
			pane := c.pane
			env.PickImage(b.clipboard, func(data []byte, err error) {
				if c.pane != pane {
					return
				}
				k.loadingImage = false
				c.setPicture(data, err)
			})
		}
	}
}

// setPicture makes data the composer's picture, or says why it is not.
// Without data or an error, as when the picker closed, nothing changes.
func (c *chatView) setPicture(data []byte, err error) {
	k := &c.cmp
	if err == nil && len(data) > 0 {
		var next *attachment
		if next, err = newAttachment(data); err == nil {
			k.attachment, k.notSent = next, ""
		}
	}
	if err != nil {
		k.notSent = err.Error()
	}
}

// paste is the field's long-press Paste: the clipboard's picture becomes the
// attachment, and text goes into the field.
func (c *chatView) paste(gtx C, env chatEnv) {
	k := &c.cmp
	if !env.Attach || k.sending || k.loadingImage {
		gtx.Execute(clipboard.ReadCmd{Tag: &k.ed})
		return
	}
	k.loadingImage = true
	pane := c.pane
	env.PickImage(true, func(data []byte, err error) {
		if c.pane != pane {
			return
		}
		k.loadingImage = false
		if errors.Is(err, errClipText) || errors.Is(err, errClipLink) {
			k.pasteText = true
			return
		}
		c.setPicture(data, err)
	})
}

func (c *chatView) attachments(gtx C, th *theme.Theme, env chatEnv) D {
	k := &c.cmp
	if !env.Attach && k.attachment == nil {
		return D{}
	}
	canPick := env.Attach && env.Online && !k.sending && !k.loadingImage
	canRemove := k.attachment != nil && !k.sending
	return layout.Inset{Bottom: 6}.Layout(gtx, func(gtx C) D {
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			layout.Rigid(func(gtx C) D {
				if !env.Attach {
					return D{}
				}
				semantic.LabelOp("Choose picture").Add(gtx.Ops)
				return roundButtonWhen(gtx, th, &k.attach, "paperclip", 20, th.Muted, canPick)
			}),
			layout.Rigid(func(gtx C) D {
				if !env.Attach {
					return D{}
				}
				semantic.LabelOp("Paste picture").Add(gtx.Ops)
				return roundButtonWhen(gtx, th, &k.pasteImage, "clipboard", 20, th.Muted, canPick)
			}),
			layout.Rigid(func(gtx C) D {
				if k.attachment == nil {
					return D{}
				}
				return layout.Inset{Left: 6}.Layout(gtx, func(gtx C) D {
					s := gtx.Dp(48)
					sz := image.Pt(s, s)
					rad := gtx.Dp(theme.RadiusPopover)
					paint.FillShape(gtx.Ops, th.BorderSubtle, clip.UniformRRect(image.Rectangle{Max: sz}, rad).Op(gtx.Ops))
					inner := clip.UniformRRect(image.Rectangle{Max: sz}.Inset(1), max(0, rad-1))
					defer inner.Push(gtx.Ops).Pop()
					paint.FillShape(gtx.Ops, th.Surface, inner.Op(gtx.Ops))
					gtx.Constraints = layout.Exact(sz)
					return widget.Image{Src: k.attachment.thumb, Fit: widget.Cover}.Layout(gtx)
				})
			}),
			layout.Rigid(func(gtx C) D {
				if k.attachment == nil {
					return D{}
				}
				semantic.LabelOp("Remove picture").Add(gtx.Ops)
				return roundButtonWhen(gtx, th, &k.removeImage, "x", 18, th.Muted, canRemove)
			}),
			layout.Rigid(func(gtx C) D {
				if !k.loadingImage && k.inserts == 0 {
					return D{}
				}
				return layout.Inset{Left: 6}.Layout(gtx, func(gtx C) D {
					return spinner(gtx, 18, th.Readable(th.Primary, th.Bg))
				})
			}),
		)
	})
}
