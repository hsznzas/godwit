package app

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

// rowTagIcons is how many labels a list row shows as icons before "+N".
const rowTagIcons = 3

// rowTags are a list row's labels, as icons on a line the row has anyway, so
// that they take no height of their own. While the pointer is on that line
// they open sideways over the row, every one with its name.
type rowTags struct {
	a      *App
	lead   func() // what the line starts with, nil for nothing
	labels []core.Label
	auto   []bool
	open   *ui.Signal[bool]
}

func (a *App) rowTags(ls []core.AppliedLabel, lead func()) rowTags {
	r := rowTags{a: a, lead: lead, open: ui.NewSignal(false)}
	for _, al := range ls {
		if l, ok := a.label(al.LabelID); ok {
			r.labels, r.auto = append(r.labels, l), append(r.auto, al.Auto)
		}
	}
	return r
}

// line draws the line with the labels as icons, nothing when it is empty.
func (r rowTags) line() {
	if r.lead == nil && len(r.labels) == 0 {
		return
	}
	t, th := theme.Of(), ui.Untrack(ui.Current().Theme)
	row := ui.Row().Style(style.Gap(th.Space(1)), style.Align(style.Center), style.MinWidth(0)).Children(func() {
		if r.lead != nil {
			r.lead()
		}
		for _, l := range r.labels[:min(len(r.labels), rowTagIcons)] {
			kit.LabelGlyph(l.Icon, l.Name, t.Label(l.Color))
		}
		if n := len(r.labels) - rowTagIcons; n > 0 {
			kit.Text(i18n.Tf("label.more", n), t.Text.Xs).Style(style.TextColor(t.Muted), style.NoShrink(true))
		}
	})
	if len(r.labels) > 0 {
		row.OnHover(func(in bool) { r.open.Set(in) })
	}
}

// over draws the open line at the bottom of the element it is called in, over
// what is there. The pointer passes through it to the line below, which keeps
// it open.
func (r rowTags) over() {
	if len(r.labels) == 0 {
		return
	}
	t, th := theme.Of(), ui.Untrack(ui.Current().Theme)
	live.Show(r.open.Get, func() {
		ui.Row().PassThrough(true).Role(ui.RoleNone).Style(style.Position(style.Absolute), style.Left(0), style.Right(0), style.Bottom(theme.RowTagsDrop)).Children(func() {
			ui.Row().Style(style.Shrink(1), style.MinWidth(0), style.Gap(th.Space(1)), style.Align(style.Center), style.PaddingRight(th.Space(2)), style.Background(kit.HoverSolid(t))).Children(func() {
				if r.lead != nil {
					r.lead()
				}
				for i, l := range r.labels {
					kit.LabelChip(kit.LabelChipOpts{Text: l.Name, Icon: l.Icon, Display: core.LabelDisplayBoth, Color: t.Label(l.Color), Auto: r.auto[i]}).Style(style.NoShrink(true))
				}
			})
		})
	})
}
