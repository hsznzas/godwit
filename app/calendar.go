package app

import (
	"context"
	"errors"
	"slices"
	"time"

	mygoi18n "github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

// calendarPage shows the events of every account whose calendar is on, or of
// one (ADR 0073): a month, beside the day chosen in it and those that follow.
// It is read only. It also keeps the state the accounts' settings show.
type calendarPage struct {
	a       *App
	links   []core.CalendarAccount // the accounts whose calendar is on
	events  []core.CalendarEvent   // of every account, from the grid's first day to the agenda's last
	account int64                  // the one shown; 0 all
	day     time.Time              // the day chosen, at midnight; zero today
	month   time.Time              // the month shown, its first day; zero day's
	start   time.Weekday           // the day weeks start on, as the page last drew them
	read    latest
	linking map[int64]context.CancelFunc // sign-ins under way in the browser, by account
	syncing map[int64]bool               // reads the user asked for, by account; 0 all
}

// agendaDays is how many days the list beside the month covers.
const agendaDays = 14

var _ pageView = (*calendarPage)(nil)

func newCalendarPage(a *App) *calendarPage {
	return &calendarPage{a: a, linking: map[int64]context.CancelFunc{}, syncing: map[int64]bool{}}
}

func (a *App) calendar() *calendarPage { return a.pages[PageCalendar].(*calendarPage) }

func (p *calendarPage) Title() (string, string) { return i18n.T("shell.nav.calendar"), "" }

// refresh reads nothing for mail's events: calendars have their own, which
// onEvent hands to load.
func (p *calendarPage) refresh(hints []events.Event) {
	if hints == nil || slices.ContainsFunc(hints, func(ev events.Event) bool { return ev.Type == events.Dropped }) {
		p.load()
	}
}

// midnight is the start of t's day.
func midnight(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, t.Location())
}

func (p *calendarPage) today() time.Time { return midnight(p.a.clock.Now()) }

func (p *calendarPage) chosen() time.Time {
	if p.day.IsZero() {
		return p.today()
	}
	return p.day
}

func (p *calendarPage) shownMonth() time.Time {
	if !p.month.IsZero() {
		return p.month
	}
	d := p.chosen()
	return d.AddDate(0, 0, 1-d.Day())
}

// load reads the calendars and the events of the days shown.
func (p *calendarPage) load() {
	a := p.a
	from, to := kit.MonthDays(p.shownMonth(), p.start)
	if d := p.chosen(); d.Before(from) {
		from = d
	}
	if end := p.chosen().AddDate(0, 0, agendaDays); end.After(to) {
		to = end
	}
	var links []core.CalendarAccount
	var evs []core.CalendarEvent
	p.read.Run(a, func(ctx context.Context) (err error) {
		if links, err = a.svc.ListCalendars(ctx); err != nil || len(links) == 0 {
			return err
		}
		evs, err = a.svc.CalendarEvents(ctx, from, to)
		return err
	}, func(err error) {
		if err != nil {
			a.toastErr(err)
			return
		}
		p.links, p.events = links, evs
		if _, on := p.link(p.account); !on {
			p.account = 0
		}
	})
}

// link is account's calendar, if it is on.
func (p *calendarPage) link(account int64) (core.CalendarAccount, bool) {
	i := slices.IndexFunc(p.links, func(l core.CalendarAccount) bool { return l.Account == account })
	if i < 0 {
		return core.CalendarAccount{}, false
	}
	return p.links[i], true
}

// choose shows day and what follows it, and its month when in another.
func (p *calendarPage) choose(day time.Time) {
	p.day = midnight(day)
	p.month = p.day.AddDate(0, 0, 1-p.day.Day())
	p.load()
}

// canMove reports whether the month n from the one shown is kept.
func (p *calendarPage) canMove(n int) bool {
	from, to := core.CalendarWindow(p.a.clock.Now())
	m := p.shownMonth().AddDate(0, n, 0)
	return !m.Before(from) && m.Before(to)
}

// move shows the month n after, its first day chosen, or today in this one.
func (p *calendarPage) move(n int) {
	if !p.canMove(n) {
		return
	}
	m, now := p.shownMonth().AddDate(0, n, 0), p.today()
	if m.Year() == now.Year() && m.Month() == now.Month() {
		m = now
	}
	p.choose(m)
}

// on returns the events of day, those of the whole day first.
func (p *calendarPage) on(day time.Time) []core.CalendarEvent {
	next := day.AddDate(0, 0, 1)
	y, m, d := day.Date()
	utc := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	var out []core.CalendarEvent
	for _, e := range p.events {
		if p.account != 0 && e.Account != p.account {
			continue
		}
		if e.AllDay && !e.Start.After(utc) && e.End.After(utc) ||
			!e.AllDay && e.Start.Before(next) && (e.End.After(day) || !e.Start.Before(day)) {
			out = append(out, e)
		}
	}
	return out
}

// color is the calendar's own, as the nearest of the labels' colors, which
// read well in either appearance.
func (p *calendarPage) color(calendar int64) theme.LabelColor {
	for _, l := range p.links {
		for _, c := range l.Calendars {
			if c.ID == calendar {
				return theme.Of().Nearest(c.Color)
			}
		}
	}
	return theme.Of().Nearest("")
}

// signIn turns acc's calendar on, or signs it in again, in the browser. A
// second call while one is under way ends that one.
func (p *calendarPage) signIn(acc core.Account) {
	a, id := p.a, acc.ID
	if stop, on := p.linking[id]; on {
		stop()
		return
	}
	ctx, stop := context.WithCancel(a.ctx)
	p.linking[id] = stop
	a.do(func(context.Context) error {
		// The account's own OAuth client first: a Workspace admin may allow only it.
		s, err := signInBrowser(ctx, a.oauth, a.plat.OpenURL, signInRequest{Provider: core.CalendarProvider(acc), Hint: acc.Email,
			Client: core.OAuthClient{Account: id}, Public: core.CalendarPublicClient(acc)}, nil)
		if err != nil {
			return err
		}
		return a.svc.LinkCalendar(ctx, id, s.Flow)
	}, func(err error) {
		stop()
		delete(p.linking, id)
		if !errors.Is(err, context.Canceled) {
			a.plat.ShowWindow()
			if err != nil {
				a.toastErr(err)
			}
		}
		p.load()
	})
}

// turnOff forgets account's calendar on this computer.
func (p *calendarPage) turnOff(account int64) {
	a := p.a
	p.links = slices.DeleteFunc(slices.Clone(p.links), func(l core.CalendarAccount) bool { return l.Account == account })
	a.writes.Chain("calendars", func(ctx context.Context) error { return a.svc.UnlinkCalendar(ctx, account) }, func(err error) {
		if err != nil {
			a.toastErr(err)
		}
		p.load()
	})
}

// show shows or hides a calendar's events.
func (p *calendarPage) show(calendar int64, shown bool) {
	a := p.a
	links := slices.Clone(p.links) // the row answers at once
	for i, l := range links {
		if j := slices.IndexFunc(l.Calendars, func(c core.Calendar) bool { return c.ID == calendar }); j >= 0 {
			links[i].Calendars = slices.Clone(l.Calendars)
			links[i].Calendars[j].Shown = shown
		}
	}
	p.links = links
	a.writes.Chain("calendars", func(ctx context.Context) error { return a.svc.SetCalendarShown(ctx, calendar, shown) }, func(err error) {
		if err != nil {
			a.toastErr(err)
		}
		p.load()
	})
}

// sync reads account's calendars now; 0 every one's.
func (p *calendarPage) sync(account int64) {
	if p.syncing[account] || len(p.links) == 0 {
		return
	}
	a := p.a
	p.syncing[account] = true
	a.do(func(ctx context.Context) error { return a.svc.SyncCalendars(ctx, account) }, func(err error) {
		delete(p.syncing, account)
		if err != nil {
			a.toastErr(err)
		}
		p.load()
	})
}

// offered are the accounts whose calendar could be on and is not.
func (p *calendarPage) offered() []core.Account {
	return slices.DeleteFunc(slices.Clone(p.a.accounts), func(acc core.Account) bool {
		_, on := p.link(acc.ID)
		return on || core.CalendarProvider(acc) == "" || isArchive(acc)
	})
}

// Sidebar: the page switch, every account's calendars together or one's, each
// calendar shown or hidden, then the accounts whose calendar is not on.
func (p *calendarPage) Sidebar() {
	p.a.sidebarHead()
	live.Page(func() { p.a.sidebarScroll(p.sidebar) })
}

func (p *calendarPage) sidebar() {
	if len(p.links) > 0 {
		all := kit.SidebarItem(kit.SidebarItemOpts{Selected: p.account == 0, OnClick: func() { defer live.Bump(); p.account = 0 }})
		all.Children(func() {
			kit.SidebarIcon(all, "calendar", p.account == 0)
			ui.Text(i18n.T("calendar.all")).Style(style.SingleLine(true), style.Grow(1), style.Shrink(1))
		})
	}
	for _, l := range p.links {
		if i := slices.IndexFunc(p.a.accounts, func(acc core.Account) bool { return acc.ID == l.Account }); i >= 0 {
			p.accountRows(p.a.accounts[i], l)
		}
	}
	if off := p.offered(); len(off) > 0 {
		p.offeredRows(off)
	}
}

// accountRows are an account's row and one for each of its calendars.
func (p *calendarPage) accountRows(acc core.Account, l core.CalendarAccount) {
	on := p.account == acc.ID
	kit.SidebarItem(kit.SidebarItemOpts{Selected: on, OnClick: func() { defer live.Bump(); p.account = acc.ID }}).Children(func() {
		badgedMark(func() { p.a.accountIcon(acc, theme.MarkSm) }, l.Status == "reauth_required", l.Status == "error")
		ui.Text(accountName(acc)).Style(style.SingleLine(true), style.Grow(1), style.Shrink(1))
	})
	t, th := theme.Of(), ui.Untrack(ui.Current().Theme)
	for _, c := range l.Calendars {
		row := kit.SidebarItem(kit.SidebarItemOpts{Small: true, Indent: 5, OnClick: func() { defer live.Bump(); p.show(c.ID, !c.Shown) }}).
			Label(i18n.Tf("calendar.show", c.Name)).Checked(c.Shown)
		row.Children(func() {
			dot, fg, icon := t.Nearest(c.Color).Dot, t.Foreground, "eye"
			if !c.Shown {
				dot, fg, icon = t.Idle, t.Muted, "eye-off"
			}
			kit.Dot(dot, theme.LegendDot)
			ui.Text(c.Name).Style(style.SingleLine(true), style.Grow(1), style.Shrink(1), style.TextColor(fg), style.PaddingLeft(th.Space(1)))
			kit.SidebarIcon(row, icon, false)
		})
	}
	if l.Status == "reauth_required" {
		p.signInRow(acc, i18n.T("onboarding.relogin"))
	}
}

// offeredRows list the accounts whose calendar can be turned on, a click away.
func (p *calendarPage) offeredRows(accs []core.Account) {
	t, th := theme.Of(), ui.Untrack(ui.Current().Theme)
	kit.Text(i18n.T("calendar.off"), t.Text.Xs).Style(style.TextColor(t.Muted), style.FontWeight(500), style.Padding(th.Space(3), th.Space(2), th.Space(1), th.Space(2)))
	for _, acc := range accs {
		p.signInRow(acc, accountName(acc))
	}
}

// signInRow is a sidebar row that signs acc's calendar in, and while the
// browser is asked, stops that.
func (p *calendarPage) signInRow(acc core.Account, text string) {
	t := theme.Of()
	_, waiting := p.linking[acc.ID]
	action, aria := i18n.T("calendar.connect"), i18n.Tf("calendar.connect.aria", accountName(acc))
	if waiting {
		action, aria = i18n.T("common.cancel"), i18n.T("common.cancel")
	}
	kit.SidebarItem(kit.SidebarItemOpts{OnClick: func() { defer live.Bump(); p.signIn(acc) }}).Label(aria).Children(func() {
		if waiting {
			kit.Spinner()
			text = i18n.T("settings.account.reauth.waiting")
		} else {
			p.a.accountIcon(acc, theme.MarkSm)
		}
		ui.Text(text).Style(style.SingleLine(true), style.Grow(1), style.Shrink(1), style.TextColor(t.Muted))
		kit.Text(action, t.Text.Xs).Style(style.NoShrink(true), style.TextColor(t.Foreground))
	})
}

// date writes d with the skeleton's fields, in the interface's language.
func (p *calendarPage) date(d time.Time, skeleton string) string {
	return mygoi18n.FormatDate(i18n.Locale(), d, mygoi18n.DateOptions{Skeleton: skeleton})
}
