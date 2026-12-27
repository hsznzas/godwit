package app

import (
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
)

// calendarSection is a mail account page's 日历: a switch that signs its
// calendar in or forgets it, then the sign-in it needs again and its sync.
func (p *settingsPage) calendarSection(acc core.Account) {
	if core.CalendarProvider(acc) == "" || isArchive(acc) {
		return
	}
	cal := p.a.calendar()
	l, linked := cal.link(acc.ID)
	_, waiting := cal.linking[acc.ID]
	foot := ""
	if core.CalendarProvider(acc) == core.ProviderGoogleCalendar {
		foot = i18n.T("settings.calendar.google")
	}
	desc := i18n.T("settings.calendar.link.help")
	if waiting {
		desc = i18n.T("settings.account.reauth.waiting")
	}
	rows := []func(){func() {
		on := linked || waiting
		kit.FieldWith(kit.FieldOpts{Horizontal: true, Switch: live.Sig(&on)}, i18n.T("settings.calendar.link"), desc, "", nil).OnChange(func() {
			live.Sync()
			defer live.Bump()
			if linked && !on && !waiting {
				cal.turnOff(acc.ID)
			} else {
				cal.signIn(acc) // off while the browser is asked: stops that
			}
		})
	}}
	if linked && l.Status == "reauth_required" {
		rows = append(rows, func() {
			settingRow(i18n.T("settings.addressbooks.status.reauth"), i18n.T("settings.calendar.reauth"), func() ui.Element {
				return rowButton(i18n.T("onboarding.relogin"), kit.Default, waiting).OnClick(func() { defer live.Bump(); cal.signIn(acc) })
			})
		})
	}
	if linked {
		rows = append(rows, func() {
			settingRow(i18n.T("settings.calendar.sync"), cal.syncText(l), func() ui.Element {
				return rowButton(i18n.T("settings.account.sync_now"), kit.Outline, cal.syncing[acc.ID]).
					Label(i18n.T("calendar.sync")).OnClick(func() { defer live.Bump(); cal.sync(acc.ID) })
			})
		})
	}
	settingsSection(i18n.T("shell.nav.calendar"), foot, rows...)
}

// syncText is when l was last read, or that it could not be.
func (p *calendarPage) syncText(l core.CalendarAccount) string {
	switch {
	case p.syncing[l.Account]:
		return i18n.T("shell.sync.syncing")
	case l.Status == "error":
		return i18n.T("settings.calendar.error")
	case !l.LastSyncedAt.IsZero():
		return i18n.Tf("settings.calendar.last", p.a.ago(l.LastSyncedAt))
	}
	return i18n.T("settings.calendar.every")
}
