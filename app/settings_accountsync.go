package app

import (
	"context"
	"errors"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/auth"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

// The account page's account sync: every account's sign-in, encrypted, in one
// account's mailbox, for the user's other devices (core/accountsync.go).

// The account dialogs of account sync (settingsPage.dialog).
const (
	dialogSyncOn      = "devicesync_on"
	dialogSyncReplace = "devicesync_replace"
	dialogSyncJoin    = "devicesync_join"
	dialogSyncCode    = "devicesync_code"
	dialogSyncOff     = "devicesync_off"
)

func (p *settingsPage) readAccountSync() {
	a := p.a
	var st core.AccountSyncStatus
	a.query(func(ctx context.Context) (err error) {
		st, err = a.svc.AccountSyncStatus(ctx)
		return err
	}, func(err error) {
		if err != nil {
			a.toastErr(err)
			return
		}
		p.accountSync = st
	})
}

func (p *settingsPage) accountSyncSection(acc core.Account) {
	st := p.accountSync
	if !st.On && acc.Receiving.Protocol != auth.IMAP {
		return // its server cannot keep them
	}
	button := func(label, dialog string) {
		rowButton(label, kit.Outline, false).OnClick(func() { defer live.Bump(); p.openDialog(dialog, acc) })
	}
	switch {
	case !st.On:
		settingsSection(i18n.T("settings.devicesync"), i18n.T("settings.devicesync.foot"),
			func() {
				settingRow(i18n.T("settings.devicesync.on.row"), i18n.T("settings.devicesync.on.help"), func() ui.Element {
					button(i18n.T("settings.devicesync.on.button"), dialogSyncOn)
					return ui.Element{}
				})
			},
			func() {
				settingRow(i18n.T("settings.devicesync.join.row"), i18n.T("settings.devicesync.join.help"), func() ui.Element {
					button(i18n.T("settings.devicesync.join.button"), dialogSyncJoin)
					return ui.Element{}
				})
			})
	case st.AccountID != acc.ID:
		settingsSection(i18n.T("settings.devicesync"), "", func() {
			settingRow(i18n.T("settings.devicesync.status"), i18n.Tf("settings.devicesync.through", st.Email), func() ui.Element { return ui.Element{} })
		})
	default:
		settingsSection(i18n.T("settings.devicesync"), i18n.T("settings.devicesync.foot"),
			func() {
				settingRow(i18n.T("settings.devicesync.status"), p.accountSyncText(st), func() ui.Element {
					rowButton(i18n.T("settings.account.sync_now"), kit.Outline, p.accountSyncing).OnClick(live.H(p.syncAccounts))
					return ui.Element{}
				})
			},
			func() {
				settingRow(i18n.T("settings.devicesync.code.row"), i18n.T("settings.devicesync.code.help"), func() ui.Element {
					rowButton(i18n.T("settings.devicesync.code.button"), kit.Outline, false).OnClick(live.H(func() { p.showSyncCode(acc) }))
					return ui.Element{}
				})
			},
			func() {
				settingRow(i18n.T("settings.devicesync.off.row"), i18n.T("settings.devicesync.off.help"), func() ui.Element {
					button(i18n.T("settings.devicesync.off.button"), dialogSyncOff)
					return ui.Element{}
				})
			})
	}
}

func (p *settingsPage) accountSyncText(st core.AccountSyncStatus) string {
	switch st.Problem {
	case "code":
		return i18n.T("settings.devicesync.problem.code")
	case "none":
		return i18n.T("settings.devicesync.problem.none")
	case "unsupported":
		return i18n.T("error.account_sync_unsupported")
	case "failed":
		return i18n.T("settings.devicesync.problem.failed")
	}
	return i18n.Tf("settings.devicesync.synced", st.Accounts, p.a.ago(time.Unix(st.SyncedAt, 0)))
}

func (p *settingsPage) syncAccounts() {
	if p.accountSyncing {
		return
	}
	a := p.a
	p.accountSyncing = true
	a.do(func(ctx context.Context) error {
		_, err := a.svc.SyncAccounts(ctx)
		return err
	}, func(err error) {
		p.accountSyncing = false
		if err != nil {
			a.toastErr(err)
		}
		p.readAccountSync()
		a.load()
	})
}

// showSyncCode reads the recovery code, then shows it.
func (p *settingsPage) showSyncCode(acc core.Account) {
	a := p.a
	var code string
	a.do(func(ctx context.Context) (err error) {
		code, err = a.svc.AccountSyncCode(ctx)
		return err
	}, func(err error) {
		if err != nil {
			a.toastErr(err)
			return
		}
		p.openSyncCode(acc, code)
	})
}

func (p *settingsPage) openSyncCode(acc core.Account, code string) {
	p.openDialog(dialogSyncCode, acc)
	p.syncCode = code
}

// accountSyncDialog is dialogParts for account sync's dialogs.
func (p *settingsPage) accountSyncDialog(acc core.Account) (d accountDialog) {
	a, id := p.a, acc.ID
	d.size = kit.DialogSm
	enable := func(replace bool) func() {
		return func() {
			var code string
			exists := false
			p.act(id, func(ctx context.Context) (err error) {
				code, err = a.svc.EnableAccountSync(ctx, id, replace)
				if errors.Is(err, core.ErrAccountSyncExists) {
					exists, err = true, nil // a question, not a failure
				}
				return err
			}, func(current bool) {
				p.readAccountSync()
				switch {
				case exists && current:
					p.openDialog(dialogSyncReplace, acc)
				case !exists && current:
					p.openSyncCode(acc, code)
				}
			})
		}
	}
	switch p.dialog {
	case dialogSyncOn:
		d.title, d.label = i18n.T("settings.devicesync.on.title"), i18n.T("settings.devicesync.on.confirm")
		d.desc = i18n.Tf("settings.devicesync.on.desc", acc.Email, acc.Receiving.Host)
		d.confirm = enable(false)
	case dialogSyncReplace:
		d.title, d.label = i18n.T("settings.devicesync.replace.title"), i18n.T("settings.devicesync.replace.confirm")
		d.desc, d.opts = i18n.T("settings.devicesync.replace.desc"), kit.ButtonOpts{Variant: kit.Ghost, Tone: kit.ToneDanger}
		d.confirm = enable(true)
	case dialogSyncJoin:
		d.title, d.label = i18n.T("settings.devicesync.join.title"), i18n.T("settings.devicesync.join.confirm")
		d.desc, d.incomplete = i18n.Tf("settings.devicesync.join.desc", acc.Email, acc.Receiving.Host), p.secret == ""
		d.body = func() {
			formRow(i18n.T("settings.devicesync.code.row"), func() ui.Element { return secretInput(&p.secret, &p.showSecret).Element }, nil)
		}
		code := p.secret
		d.confirm = func() {
			var added []core.Account
			p.act(id, func(ctx context.Context) (err error) {
				added, err = a.svc.JoinAccountSync(ctx, id, code)
				return err
			}, func(bool) {
				p.readAccountSync()
				a.toastAs(kit.ToastSuccess, i18n.Tf("settings.devicesync.join.done", len(added)))
			})
		}
	case dialogSyncCode:
		d.title, d.label = i18n.T("settings.devicesync.code.title"), i18n.T("common.done")
		d.desc, d.size = i18n.T("settings.devicesync.code.desc"), kit.DialogMd
		d.body = func() {
			c := ui.Current() // a frame's: dialogParts also runs on a click
			kit.Block(ui.Column(), kit.ToneOutline).Style(style.Padding(ui.Untrack(c.Theme).Space(3))).Children(func() {
				kit.Text(p.syncCode, theme.Of().Text.Sm).Style(style.Font(theme.Mono))
			})
			kit.Button(i18n.T("settings.devicesync.code.copy"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm}).OnClick(func() {
				defer live.Bump()
				c.WriteClipboard(p.syncCode)
				a.toastAs(kit.ToastSuccess, i18n.T("settings.devicesync.code.copied"))
			})
		}
		d.confirm = p.closeDialog
	case dialogSyncOff:
		d.title, d.label = i18n.T("settings.devicesync.off.title"), i18n.T("settings.devicesync.off.button")
		d.desc = i18n.T("settings.devicesync.off.desc")
		d.body = func() {
			kit.FieldWith(kit.FieldOpts{Horizontal: true, Switch: live.Sig(&p.syncErase)}, i18n.T("settings.devicesync.off.erase"), i18n.T("settings.devicesync.off.erase.help"), "", nil)
		}
		erase := p.syncErase
		d.confirm = func() {
			p.act(id, func(ctx context.Context) error { return a.svc.DisableAccountSync(ctx, erase) }, func(bool) { p.readAccountSync() })
		}
	}
	return d
}
