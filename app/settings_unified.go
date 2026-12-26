package app

import (
	"maps"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
)

// unifiedSwitch says whether an account's mail shows in All Inboxes; hidden
// is the accounts it leaves out, and change is told them as it is switched.
func unifiedSwitch(acc core.Account, label, help string, hidden map[int64]bool, change func(map[int64]bool)) {
	on := !hidden[acc.ID]
	kit.FieldWith(kit.FieldOpts{Horizontal: true, Switch: live.Sig(&on)}, label, help, "", nil).OnChange(func() {
		live.Sync()
		defer live.Bump()
		next := maps.Clone(hidden)
		if next == nil {
			next = map[int64]bool{}
		}
		if on {
			delete(next, acc.ID)
		} else {
			next[acc.ID] = true
		}
		change(next)
	})
}

// unifiedSection is General's list of the accounts All Inboxes gathers, to
// choose among several in one place.
func (p *settingsPage) unifiedSection() {
	var rows []func()
	for _, acc := range p.a.accounts {
		if isArchive(acc) {
			continue
		}
		rows = append(rows, func() {
			unifiedSwitch(acc, accountName(acc), "", p.st.UnifiedInboxHidden, func(m map[int64]bool) { p.st.UnifiedInboxHidden = m })
		})
	}
	if len(rows) > 1 { // one account has nothing to choose
		settingsSection(i18n.T("mail.unified.inbox"), i18n.T("settings.unified.help"), rows...)
	}
}

// inboxTotal is the unread badge's count: the inboxes All Inboxes gathers.
func (a *App) inboxTotal(perAccount map[int64]int) int {
	n := 0
	for acc, unread := range perAccount {
		if !a.settings.UnifiedInboxHidden[acc] {
			n += unread
		}
	}
	return n
}

// quietSwitch turns quiet rows on or off.
func (p *settingsPage) quietSwitch() {
	on := !p.st.QuietRowsOff
	kit.FieldWith(kit.FieldOpts{Horizontal: true, Switch: live.Sig(&on)}, i18n.T("settings.quiet_rows"), i18n.T("settings.quiet_rows.help"), "", nil).OnChange(func() {
		live.Sync()
		defer live.Bump()
		p.st.QuietRowsOff = !on
	})
}
