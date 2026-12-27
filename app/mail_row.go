package app

import (
	"cmp"
	"strconv"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/icons"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

// quietOpacity is how strong a quiet row is until the pointer is on it.
const quietOpacity = 0.5

// rowTime is a mail list row's time: minutes within the hour, hours within
// the day, then listTime's yesterday, weekday or date.
func rowTime(now, t time.Time) string {
	y, m, d := now.Date()
	switch ago := now.Sub(t); {
	case ago < -time.Hour: // dated ahead: its date, not "now"
		return listTime(now, t)
	case ago < time.Minute:
		return i18n.T("shell.sync.just_now")
	case ago < time.Hour:
		return i18n.Tf("mail.ago.minutes", int(ago.Minutes()))
	case !t.Before(time.Date(y, m, d, 0, 0, 0, 0, now.Location())):
		return i18n.Tf("mail.ago.hours", int(ago.Hours()))
	}
	return listTime(now, t)
}

// rowTimeNow is a row's time as the minutes pass.
func (p *mailPage) rowTimeNow(t time.Time) func() string {
	return live.F(func() string {
		if p.a.minute != nil {
			p.a.minute.Get()
		}
		return rowTime(p.a.clock.Now(), t)
	})
}

// nameWidth is the sender column's width in a list as wide as this one: the
// subjects of all rows start at one line after it.
func (p *mailPage) nameWidth() float32 {
	w := cmp.Or(p.a.listW, p.a.listWidth())
	return min(max(float32(int(w*0.27)/4*4), theme.NameMinWidth), theme.NameMaxWidth)
}

// rowAccount names the account a row of All Inboxes came to, "" in any other list.
func (p *mailPage) rowAccount(it mailItem) string {
	if p.view.Unified != "inbox" || p.searched {
		return ""
	}
	id := it.AccountID
	if f, ok := p.folder(it.Msg.FolderID); ok && id == 0 {
		id = f.AccountID
	}
	if acc, ok := p.a.accountByID(id); ok {
		return accountName(acc)
	}
	return ""
}

// rowKey is what a row shows beside its mail: it is made anew as this changes.
func (p *mailPage) rowKey(it mailItem) []any {
	st := p.a.settings
	return []any{st.ListRowOrder, p.quiet(it), p.canQuiet(it), p.quietWhy(it), p.rowAccount(it), p.nameWidth()}
}

// row is one thread or message: who and, under All Inboxes, the account it
// came to in one column; the subject, the time and the start of the text in
// the next. Unread ones are in the foreground, bold, with a dot at the right edge
// (rowBox). A quiet one
// (quiet) takes one faded line in the same columns.
// toggleStar is its star's action, nil for a row that only shows (star).
func (p *mailPage) row(it mailItem, toggleStar func()) ui.Element {
	switch {
	case toggleStar != nil && p.quiet(it):
		return p.quietRow(it, toggleStar)
	case p.a.settings.ListRowOrder == core.ListRowSubject:
		return p.subjectRow(it, toggleStar)
	}
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	ink := it.ink(t)
	return p.hoverRow(th.Space(2.5), it, 1, func(hovered func() bool) {
		withAvatar(it.Who, p.itemAvatar(it), func() {
			var account func()
			if acc := p.rowAccount(it); acc != "" {
				account = func() {
					kit.Text(acc, t.Text.Xs).Style(style.TextColor(t.Muted), style.SingleLine(true), style.Shrink(1))
				}
			}
			tags := p.a.rowTags(it.Labels, account)
			p.columns(it, ink, 500, hovered, p.rowEndWidth(it, toggleStar), &tags, func() {
				ui.Row().Style(style.Gap(th.Space(1.5)), style.Align(style.Center)).Children(func() {
					ui.Text(it.subject()).Style(style.FontWeight(it.rowWeight(400)), style.TextColor(ink), style.SingleLine(true), style.Shrink(1))
					ui.Spacer()
					p.rowEnd(it, toggleStar)
				})
				p.rowLine(it)
			})
		})
	})
}

// quietRow is a quiet mail's one line, at half strength until hovered.
func (p *mailPage) quietRow(it mailItem, toggleStar func()) ui.Element {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	return p.hoverRow(th.Space(1), it, quietOpacity, func(hovered func() bool) {
		ui.Row().Style(style.Gap(th.Space(2.5)), style.Align(style.Center), style.Opacity(quietOpacity), style.GroupHover(style.Opacity(1))).Children(func() {
			ui.Row().Style(style.Width(th.Space(8)), style.NoShrink(true), style.Justify(style.Center)).Children(func() {
				kit.AvatarImageSized(it.Who, p.itemAvatar(it), theme.QuietAvatar).Label("").Role(ui.RoleNone)
			})
			p.columns(it, t.Subdued, 500, hovered, p.rowEndWidth(it, toggleStar), nil, func() {
				ui.Row().Style(style.Gap(th.Space(1.5)), style.Align(style.Center)).Children(func() {
					if why := p.quietWhy(it); why != "" {
						kit.Text(why, t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.NoShrink(true))
					}
					ui.Text(it.subject()).Style(style.TextColor(t.Subdued), style.SingleLine(true), style.Shrink(1))
					ui.Spacer()
					p.rowEnd(it, toggleStar)
				})
			})
		})
	})
}

// rowBox is a mail row's box, padded y above and below. Its right edge is kept
// for the unread dot, halfway down, so that every row's text ends at one line;
// the dot says how many are unread to assistive technology, and is as strong as
// the row until hovered. A draft waiting in the conversation is a pen over it.
func rowBox(y float32, it mailItem, strength float32, body func()) ui.Element {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	return ui.Column().Group().Style(style.PaddingY(y), style.PaddingLeft(th.Space(2)), style.PaddingRight(theme.RowDotGutter)).Children(func() {
		body()
		if it.Unread == 0 && !it.Draft {
			return
		}
		ui.Column().PassThrough(true).Style(style.Position(style.Absolute), style.Right(0), style.Top(0), style.Bottom(0), style.Width(theme.RowDotGutter),
			style.Align(style.Center), style.Justify(style.Center), style.Gap(th.Space(0.5))).Children(func() {
			if it.Draft {
				ui.Icon(icons.Get("square-pen")).Label(i18n.T("mail.row.draft")).
					Style(style.Width(theme.IconXs), style.Height(theme.IconXs), style.NoShrink(true), style.TextColor(t.Attention), style.Opacity(strength), style.GroupHover(style.Opacity(1)))
			}
			if it.Unread > 0 {
				kit.Dot(t.Unread, theme.RowDot).Style(style.Opacity(strength), style.GroupHover(style.Opacity(1))).
					Label(i18n.Tf("mail.row.unread", it.Unread))
			}
		})
	})
}

// linkRows tells each row the row right below it (mailItem.below).
func linkRows(lines []mailLine) {
	row := func(l mailLine) bool { return l.e.head == "" && l.e.group == "" }
	for i := range len(lines) - 1 {
		if row(lines[i]) && row(lines[i+1]) {
			lines[i].it.below = lines[i+1].key
		}
	}
}

// rowRule is the hairline under a list row, in the gap before the next, from
// where its text starts. A chosen row's fill is edge enough: beside one, it goes.
func rowRule(chosen func() bool) {
	c := ui.Current()
	th := ui.Untrack(c.Theme)
	kit.Separator(false).PassThrough(true).Role(ui.RoleNone).Style(style.Position(style.Absolute), style.Bottom(-theme.Stroke), style.Right(theme.RowDotGutter),
		style.Left(th.Space(2)+th.Space(8)+th.Space(2.5)), style.When(chosen, style.Opacity(0)))
}

// hoverRow is a rowBox whose body is told whether the pointer is on it.
func (p *mailPage) hoverRow(y float32, it mailItem, strength float32, body func(hovered func() bool)) ui.Element {
	on := ui.NewSignal(false)
	return rowBox(y, it, strength, func() { body(on.Get) }).OnHover(func(in bool) { on.Set(in) })
}

// columns lays a row's sender, with tags' line below it unless nil, and its
// mail side by side. A sender too long for its column is cut; on hover it shows whole,
// over the start of the subject, up to end from the right.
func (p *mailPage) columns(it mailItem, ink style.Color, weight style.Weight, hovered func() bool, end float32, tags *rowTags, body func()) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	who := func() {
		ui.Text(it.Who).Style(style.FontWeight(it.rowWeight(weight)), style.TextColor(ink), style.SingleLine(true), style.Shrink(1))
		if it.Thread && it.Count > 1 { // how many messages the conversation holds, a plain count as the sidebar's
			kit.Text(strconv.Itoa(it.Count), t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.NoShrink(true)).Label(i18n.Tf("reader.thread_count", it.Count))
		}
		securityIcon(p.a.settings, it.Security)
	}
	ui.Row().Style(style.Width(style.Fill), style.Grow(1), style.Shrink(1), style.MinWidth(0), style.Gap(th.Space(2.5)), style.Align(style.Start)).Children(func() {
		ui.Column().Style(style.Width(p.nameWidth()), style.NoShrink(true), style.MinWidth(0), style.Gap(th.Space(0.5))).Children(func() {
			ui.Row().Style(style.Gap(th.Space(1.5)), style.Align(style.Center)).Children(who)
			if tags != nil {
				tags.line()
			}
		})
		ui.Column().Style(style.Grow(1), style.Shrink(1), style.MinWidth(0), style.Gap(th.Space(0.5))).Children(body)
		live.Show(hovered, func() {
			ui.Row().PassThrough(true).Role(ui.RoleNone).Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(end)).Children(func() {
				ui.Row().Style(style.Shrink(1), style.MinWidth(p.nameWidth()), style.Gap(th.Space(1.5)), style.Align(style.Center), style.PaddingRight(th.Space(2)), style.Background(kit.HoverSolid(t))).Children(who)
			})
		})
		if tags != nil {
			tags.over()
		}
	})
}

// rowEnd is the right end of a row's first line: the star of a starred mail,
// the attachment mark and the time, which the row's buttons cover on hover.
func (p *mailPage) rowEnd(it mailItem, toggleStar func()) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	if it.Flagged > 0 {
		p.star(it, toggleStar)
	}
	if it.Attach {
		ui.Icon(icons.Get("paperclip")).Style(style.Width(theme.IconXs), style.Height(theme.IconXs)).Style(style.NoShrink(true), style.TextColor(t.Muted)).Label(i18n.T("mail.attachment"))
	}
	ui.Row().Style(style.NoShrink(true), style.Align(style.Center)).Children(func() {
		clock := kit.Text(p.rowTimeNow(it.Date), t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.SingleLine(true)).Style(style.NoShrink(true)) // the subject gives way first
		acts := p.rowActions(it, toggleStar)
		if len(acts) == 0 {
			return
		}
		clock.Style(style.GroupHover(style.Opacity(0)))
		ui.Row().Style(style.Position(style.Absolute), style.Right(0), style.Top(0), style.Bottom(0), style.Align(style.Center), style.Gap(th.Space(0.5)),
			style.GroupHover(style.Background(kit.HoverSolid(t)))).Children(func() {
			for _, act := range acts {
				kit.IconButton(act.icon, act.label, kit.ButtonOpts{Variant: kit.Ghost, Size: kit.SizeMini}).
					Style(style.Width(theme.RowAction), style.Height(theme.RowAction), style.NoShrink(true), style.Opacity(0), style.GroupHover(style.Opacity(1)), style.FocusVisible(style.Opacity(1))).
					OnClick(live.H(act.do))
			}
		})
	})
}

// rowEndWidth is the room a hovered row's buttons and star take at its right
// end: a long name shown whole stops before them.
func (p *mailPage) rowEndWidth(it mailItem, toggleStar func()) float32 {
	n := len(p.rowActions(it, toggleStar))
	if it.Flagged > 0 {
		n++
	}
	return float32(n) * (theme.RowAction + 4)
}

type rowAction struct {
	icon, label string
	do          func()
}

// rowActions are the buttons a row shows on hover: a star, unless it shows
// one already (rowEnd), and in an inbox archive, delete and quiet or its
// undoing. A payment cannot be made quiet, and is archived rather than
// deleted: its menu still deletes it. A row that only shows has none.
func (p *mailPage) rowActions(it mailItem, toggleStar func()) []rowAction {
	if toggleStar == nil {
		return nil
	}
	var out []rowAction
	if it.Flagged == 0 {
		out = append(out, rowAction{"star", i18n.T("mail.action.star"), toggleStar})
	}
	if p.searched || p.currentFolderRole() != "inbox" {
		return out
	}
	if on := []mailItem{it}; p.cannot(on, "archive") == "" {
		out = append(out, rowAction{mailActionIcons["archive"], i18n.T("mail.action.archive"), func() { p.doAct("archive", on) }})
	}
	if on := []mailItem{it}; !p.payment(it) && p.cannot(on, "delete") == "" {
		out = append(out, rowAction{mailActionIcons["delete"], i18n.T("mail.action.delete"), func() { p.doAct("delete", on) }})
	}
	if p.canQuiet(it) {
		if p.quiet(it) {
			out = append(out, rowAction{"eye", i18n.T("mail.action.unquiet"), func() { p.setQuiet(it, false) }})
		} else {
			out = append(out, rowAction{"eye-off", i18n.T("mail.action.quiet"), func() { p.setQuiet(it, true) }})
		}
	}
	return out
}

// rowLine is the line under the subject: a view's status and reply date, or
// the start of the text.
func (p *mailPage) rowLine(it mailItem) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	icon, line, due, overdue := rowStatus(p.a.clock.Now(), it)
	if line == "" && due == "" {
		if it.Snippet != "" {
			kit.Text(it.Snippet, t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.SingleLine(true))
		}
		return
	}
	ui.Row().Style(style.Gap(th.Space(1)), style.Align(style.Center), style.TextColor(t.Muted)).Children(func() {
		if icon != "" {
			ui.Icon(icons.Get(icon)).Style(style.Width(theme.IconXs), style.Height(theme.IconXs)).Style(style.NoShrink(true))
		}
		if line != "" {
			kit.Text(line, t.Text.Xs).Style(style.SingleLine(true)).Style(style.Shrink(1))
		}
		if due == "" {
			return
		}
		if line != "" {
			kit.Text("·", t.Text.Xs).Style(style.NoShrink(true))
		}
		date := kit.Text(due, t.Text.Xs).Style(style.SingleLine(true)).Style(style.NoShrink(true))
		if overdue {
			date.Style(style.TextColor(t.DangerText))
		}
	})
}

func (it mailItem) subject() string {
	return cmp.Or(it.Subject, i18n.T("mail.no_subject"))
}

func (it mailItem) ink(t theme.Tokens) style.Color {
	if it.Unread > 0 {
		return t.Foreground
	}
	return t.Subdued
}

// subjectRow is a row led by its subject (ListRowSubject), who it is with below.
func (p *mailPage) subjectRow(it mailItem, toggleStar func()) ui.Element {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	ink := it.ink(t)
	return rowBox(th.Space(2.5), it, 1, func() {
		withAvatar(it.Who, p.itemAvatar(it), func() {
			ui.Row().Style(style.Gap(th.Space(1.5)), style.Align(style.Center)).Children(func() {
				ui.Text(it.subject()).Style(style.FontWeight(it.rowWeight(500)), style.TextColor(ink), style.SingleLine(true), style.Shrink(1))
				ui.Spacer()
				p.rowEnd(it, toggleStar)
			})
			tags := p.a.rowTags(it.Labels, func() {
				ui.Text(it.Who).Style(style.FontWeight(it.rowWeight(400)), style.TextColor(ink), style.SingleLine(true), style.Shrink(1))
				if it.Thread && it.Count > 1 {
					kit.Text(strconv.Itoa(it.Count), t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.NoShrink(true)).Label(i18n.Tf("reader.thread_count", it.Count))
				}
				securityIcon(p.a.settings, it.Security)
				if acc := p.rowAccount(it); acc != "" {
					kit.Text(acc, t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.SingleLine(true)).Style(style.Shrink(1))
				}
			})
			ui.Column().Children(func() {
				tags.line()
				tags.over()
			})
			p.rowLine(it)
		})
	})
}
