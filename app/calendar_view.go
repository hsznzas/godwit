package app

import (
	"cmp"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

// Content is the day chosen with those after it, and the month, each a panel.
func (p *calendarPage) Content() {
	c := ui.Current()
	a, th, r := p.a, ui.Untrack(c.Theme), panelRadius()
	if first := kit.WeekStart(i18n.Locale()); first != p.start { // the days read start with the week
		p.start = first
		c.Post(p.load)
	}
	ui.Shortcut(ui.Cmd, ui.KeyR, func() {
		if !a.palette.open {
			defer live.Bump()
			p.sync(0)
		}
	})
	live.On(func() bool { return len(p.links) > 0 }, func(on bool) {
		if !on {
			kit.Panel(r).Style(style.Grow(1)).Children(func() { live.Page(p.empty) })
			return
		}
		a.listW = a.listWidth()
		kit.Resizer(live.F(func() float32 { return a.listW }), kit.ResizerOpts{Gap: th.Space(2), Label: i18n.T("mail.resize_list"),
			OnMove: func(d float32) {
				a.listW = min(max(a.listW+d, theme.ListMinWidth), theme.ListMaxWidth)
				live.Bump()
			},
			OnEnd: a.saveWidths,
		}, func() {
			kit.Panel(r).Style(style.Grow(1)).Children(p.agenda)
		}, func() {
			kit.Panel(r).Style(style.Grow(1)).Children(func() { live.Page(p.monthView) })
		})
	})
}

// empty says how to turn a calendar on, or that no account has one.
func (p *calendarPage) empty() {
	if p.links == nil && p.read.loading {
		return
	}
	desc := i18n.T("calendar.empty.desc")
	if len(p.offered()) == 0 {
		desc = i18n.T("calendar.empty.none")
	}
	ui.Column().Style(style.Grow(1), style.Justify(style.Center)).Children(func() {
		kit.Empty(kit.EmptyOpts{Icon: "calendar", Title: i18n.T("calendar.empty.title"), Desc: desc})
	})
}

// monthView is the month shown under its name and the ways to the others.
func (p *calendarPage) monthView() {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	month := p.shownMonth()
	title := p.date(month, "yMMMM")
	ghost := kit.ButtonOpts{Variant: kit.Ghost, Size: kit.SizeSm}
	ui.Column().Style(style.Grow(1), style.MinHeight(0)).Children(func() {
		ui.Row().Style(style.NoShrink(true), style.Align(style.Center), style.Gap(th.Space(1)), style.Padding(th.Space(3), th.Space(3), th.Space(2), th.Space(3))).Children(func() {
			ui.Text(title).Style(style.FontSize(t.Text.Xl), style.FontWeight(600), style.SingleLine(true), style.Shrink(1))
			ui.Spacer()
			p.syncButton(ghost)
			kit.Button(i18n.T("calendar.today"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm}).OnClick(func() { defer live.Bump(); p.choose(p.today()) })
			prev, next := ghost, ghost
			prev.Disabled, next.Disabled = !p.canMove(-1), !p.canMove(1)
			kit.IconButton("chevron-left", i18n.T("common.previous_month"), prev).OnClick(func() { defer live.Bump(); p.move(-1) })
			kit.IconButton("chevron-right", i18n.T("common.next_month"), next).OnClick(func() { defer live.Bump(); p.move(1) })
		})
		kit.MonthGrid(kit.MonthGridOpts{Month: month, Today: p.today(), Chosen: p.chosen(), Locale: i18n.Locale(), Label: title,
			Entries: p.entries, OnChoose: func(day time.Time) { defer live.Bump(); p.choose(day) }})
	})
}

// syncButton reads every calendar now, a spinner while it does.
func (p *calendarPage) syncButton(o kit.ButtonOpts) {
	label := i18n.T("calendar.sync")
	if p.syncing[0] {
		o.Disabled = true
		b := kit.ButtonFrame(o).Style(style.Width(ui.Untrack(ui.Current().Theme).Space(7))).Label(label)
		b.Children(func() { kit.Spinner() })
		return
	}
	kit.IconButton("refresh-cw", label, o).OnClick(func() { defer live.Bump(); p.sync(0) })
}

// entries are day's events as the month's lines.
func (p *calendarPage) entries(day time.Time) []kit.MonthEntry {
	evs := p.on(day)
	out := make([]kit.MonthEntry, len(evs))
	for i, e := range evs {
		out[i] = kit.MonthEntry{Text: eventTitle(e), Color: p.color(e.Calendar)}
		if start := e.Start.In(day.Location()); !e.AllDay && start.Before(day) {
			out[i].Time = "…" // since a day before
		} else if !e.AllDay {
			out[i].Time = i18n.FormatTime(start)
		}
	}
	return out
}

func eventTitle(e core.CalendarEvent) string { return cmp.Or(e.Title, i18n.T("calendar.untitled")) }

// agenda is the day chosen, then each of the days after it with an event.
func (p *calendarPage) agenda() {
	c := ui.Current()
	th := ui.Untrack(c.Theme)
	ui.ScrollView().Style(style.Grow(1), style.MinHeight(0)).Children(func() {
		live.Page(func() {
			ui.Column().Style(style.Padding(th.Space(2)), style.Gap(th.Space(1))).Children(func() {
				for i := range agendaDays {
					day := p.chosen().AddDate(0, 0, i)
					if evs := p.on(day); i == 0 || len(evs) > 0 {
						p.agendaDay(day, evs)
					}
				}
			})
		})
	})
}

func (p *calendarPage) agendaDay(day time.Time, evs []core.CalendarEvent) {
	t, th := theme.Of(), ui.Untrack(ui.Current().Theme)
	name := p.date(day, "MMMMEEEEd")
	if day.Equal(p.today()) {
		name = i18n.T("calendar.today") + " · " + name
	}
	kit.Text(name, t.Text.Sm).Style(style.FontWeight(500), style.Padding(th.Space(2), th.Space(2), th.Space(1), th.Space(2)))
	if len(evs) == 0 {
		kit.Text(i18n.T("calendar.none"), t.Text.Sm).Style(style.TextColor(t.Muted), style.Padding(0, th.Space(2), th.Space(2), th.Space(2)))
	}
	for _, e := range evs {
		p.eventRow(day, e)
	}
}

// eventTime is when e is on day: its hours, or that it takes the whole day.
func eventTime(day time.Time, e core.CalendarEvent) string {
	next := day.AddDate(0, 0, 1)
	start, end := e.Start.In(day.Location()), e.End.In(day.Location())
	switch {
	case e.AllDay || !start.After(day) && !end.Before(next):
		return i18n.T("calendar.all_day")
	case start.Before(day):
		return "… – " + i18n.FormatTime(end)
	case end.After(next):
		return i18n.FormatTime(start) + " – …"
	case !end.After(start):
		return i18n.FormatTime(start)
	}
	return i18n.FormatTime(start) + " – " + i18n.FormatTime(end)
}

// eventRow is an event: its calendar's color, title, time, place and
// account, with the ways to its call and its page.
func (p *calendarPage) eventRow(day time.Time, e core.CalendarEvent) {
	t, th := theme.Of(), ui.Untrack(ui.Current().Theme)
	line := func(s string) {
		if s != "" {
			kit.Text(s, t.Text.Xs).Style(style.TextColor(t.Muted), style.SingleLine(true))
		}
	}
	ui.Row().Style(style.Align(style.Start), style.Gap(th.Space(2)), style.Padding(th.Space(1.5), th.Space(2))).Children(func() {
		kit.Dot(p.color(e.Calendar).Dot, theme.LegendDot).Style(style.Margin(th.Space(1.5), 0, 0, 0))
		ui.Column().Style(style.Grow(1), style.Shrink(1), style.MinWidth(0), style.Gap(th.Space(0.5))).Children(func() {
			ui.Text(eventTitle(e)).Style(style.FontWeight(500), style.MaxLines(2))
			line(eventTime(day, e))
			line(e.Location)
			if p.account == 0 {
				line(p.accountName(e.Account))
			}
		})
		if e.JoinURL != "" {
			kit.Button(i18n.T("calendar.join"), kit.ButtonOpts{Size: kit.SizeSm}).Label(i18n.Tf("calendar.join.aria", eventTitle(e))).OnClick(func() { p.a.openLink(e.JoinURL) })
		}
		if e.WebURL != "" {
			kit.IconButton("external-link", i18n.T("calendar.open"), kit.ButtonOpts{Variant: kit.Ghost, Size: kit.SizeSm}).OnClick(func() { p.a.openLink(e.WebURL) })
		}
	})
}

func (p *calendarPage) accountName(id int64) string {
	for _, acc := range p.a.accounts {
		if acc.ID == id {
			return accountName(acc)
		}
	}
	return ""
}
