package app

import (
	"testing"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/live"
)

// Turning account sync on shows the recovery code; a second start finds the
// synced accounts and asks first; the code brings them back.
func TestSettingsAccountSync(t *testing.T) {
	h, acc := withAccount(t)
	h.navigate(Route{Page: PageSettings, Settings: accountRoute(acc.ID)})
	live.Bump()
	p := h.app.pages[PageSettings].(*settingsPage)
	h.see(i18n.T("settings.devicesync.on.row"))

	open := func(kind string) {
		p.openDialog(kind, acc)
		live.Bump()
		h.tt.Frame()
	}
	confirm := func() {
		d, ok := p.dialogParts()
		if !ok {
			t.Fatal("no dialog")
		}
		d.confirm()
	}
	open(dialogSyncOn)
	h.see(i18n.T("settings.devicesync.on.title"))
	h.click(i18n.T("settings.devicesync.on.confirm"))
	h.until("the code shows", func() bool { return p.dialog == dialogSyncCode && p.syncCode != "" })
	code := p.syncCode
	live.Bump()
	h.see(code)
	p.closeDialog()
	h.until("it is on", func() bool { return p.accountSync.On })
	live.Bump()
	h.see(i18n.T("settings.devicesync.code.row"))

	open(dialogSyncOff)
	confirm()
	h.until("it is off", func() bool { return !p.accountSync.On && p.dialog == "" })
	open(dialogSyncOn)
	confirm()
	h.until("it asks before starting over", func() bool { return p.dialog == dialogSyncReplace })

	open(dialogSyncJoin)
	p.secret = "wrong"
	confirm()
	h.until("a wrong code is refused", func() bool { return p.dlgErr != nil })
	p.secret = code
	confirm()
	h.until("it joined", func() bool {
		return p.accountSync == core.AccountSyncStatus{On: true, AccountID: acc.ID, Email: acc.Email, Accounts: 1, SyncedAt: p.accountSync.SyncedAt}
	})
}
