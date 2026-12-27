package app

import (
	"context"
	"math"
	"strconv"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

// latestFirst leaves launch its first moments; latestEvery spaces the
// checks after it.
const latestFirst, latestEvery = time.Minute, 6 * time.Hour

// updateNote is the id of the notification of a newer version: a click on
// it shows the window, whose sidebar has the card.
const updateNote = "update"

// updateStep is how far a newer version is.
type updateStep int

const (
	updateOffered    updateStep = iota // it can be installed
	updateInstalling                   // it downloads, then takes the app's place
	updateReady                        // it runs once Godwit relaunches
)

// updateState is the newer version the feed offers and how far it is: the
// sidebar's card and About's button. UI thread only.
type updateState struct {
	version string // "" when none
	step    updateStep
	percent int    // of the download, while it installs
	noted   string // the version a notification was shown for
	staged  bool   // the updater's window installed one meanwhile
}

// watchLatest reads the newer version now and every latestEvery after.
func (a *App) watchLatest() {
	a.readLatest()
	a.after(latestEvery, a.watchLatest)
}

// readLatest asks the update feed for a newer version; not while automatic
// update checks are off (Settings.UpdateChecks), when only Check for Updates
// asks, nor once one installs. Whoever chose automatic updates gets it
// installed, and is asked for a relaunch.
func (a *App) readLatest() {
	if !a.settings.UpdateChecks || a.update.step != updateOffered {
		return
	}
	var v string
	var auto bool
	a.do(func(ctx context.Context) (err error) {
		v, err = a.plat.LatestVersion(ctx)
		auto = a.plat.UpdatesInstallThemselves()
		return err
	}, func(err error) {
		if err != nil || !a.settings.UpdateChecks || a.update.step != updateOffered {
			return // a dev build, offline: Check for Updates says why
		}
		a.update.version = v
		switch {
		case v == "":
		case auto:
			a.installUpdate(false)
		default:
			a.noteUpdate()
		}
	})
}

// noteUpdate tells of the newer version in a system notification, once, when
// the window, whose card tells it, is not in front.
func (a *App) noteUpdate() {
	v := a.update.version
	if a.foreground || a.update.noted == v {
		return
	}
	a.update.noted = v
	n := Notification{ID: updateNote, Title: i18n.T("shell.update.available"), Body: i18n.Tf("shell.update.notify", v)}
	plat, logf := a.plat, a.logf
	a.do(func(context.Context) error {
		if plat.NotificationsSupported() {
			if err := plat.Notify(n); err != nil {
				logf("notify: update: %v", err)
			}
		}
		return nil
	}, nil)
}

// Update is the one click of the card and About's button: it installs the
// newer version and relaunches into it, or relaunches into the one
// installed. The Store's package opens the Store, which installs it.
func (a *App) Update() {
	switch {
	case a.update.step == updateInstalling:
	case a.update.step == updateReady:
		a.plat.Relaunch()
	case !a.plat.InstallsUpdates():
		a.plat.CheckForUpdates()
	default:
		a.installUpdate(true)
	}
}

// UpdateInstalled is told that the updater's own window (Check for Updates)
// installed a newer version. UI thread.
func (a *App) UpdateInstalled(version string) {
	defer live.Bump() // called from the platform, outside the view's handlers
	a.update.staged = true
	if a.update.step == updateOffered && version != "" {
		a.update.version, a.update.step = version, updateReady
	}
}

// installUpdate downloads the newer version and puts it in the app's place;
// clicked relaunches into it and tells of a failure, which a version that
// installs by itself keeps quiet: the card offers it again.
func (a *App) installUpdate(clicked bool) {
	a.update.step, a.update.percent = updateInstalling, 0
	a.do(func(ctx context.Context) error {
		shown := 0 // of this goroutine alone: the UI hears each percent once
		return a.plat.InstallUpdate(ctx, func(done, total int64) {
			p := percentOf(done, total)
			if p == shown {
				return
			}
			shown = p
			a.onUI(func() { a.update.percent = p })
		})
	}, func(err error) {
		if err != nil {
			a.logf("installing the update: %v", err)
			if a.update.staged {
				a.update.step = updateReady
				return
			}
			a.update.step = updateOffered
			if clicked {
				a.toastAs(kit.ToastError, i18n.T("shell.update.failed"))
			}
			return
		}
		a.update.step = updateReady
		if clicked {
			a.plat.Relaunch() // composes close first; the card stays when one keeps Godwit open
		}
	})
}

// percentOf is done of total in whole percents, 0 while total is unknown.
func percentOf(done, total int64) int {
	if total <= 0 {
		return 0
	}
	return int(math.Floor(float64(min(max(done, 0), total)) / float64(total) * 100))
}

// updateCard offers the newer version in the sidebar: a click installs it
// and relaunches.
func (a *App) updateCard() {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	live.On(func() updateState { return a.update }, func(u updateState) {
		if u.version == "" {
			return
		}
		title, action := i18n.T("shell.update.available"), i18n.T("shell.update.install")
		if u.step == updateReady {
			title, action = i18n.T("shell.update.relaunch"), i18n.T("shell.update.restart")
		}
		ver := "v" + u.version
		// In the dark, Background is darker than the window material: a step
		// lighter and a stronger edge, as a shadow would not show.
		b := ui.Column().Label(title+" "+ver).
			Style(s.Padding(th.Space(2.5), th.Space(3)), s.Gap(th.Space(2.5)), s.Margin(0, 0, th.Space(1.5), 0), s.Radius(t.Radius.Xl), s.BorderWidth(theme.Hairline),
				s.BorderColor(s.LightDark(theme.Light().Border, theme.Dark().Input)), s.Background(s.LightDark(theme.Light().Background, theme.Dark().HoverTint)))
		kit.Elevate(b, theme.ShadowSm)
		b.Children(func() {
			ui.Row().Style(s.Gap(th.Space(2)), s.Align(s.Center)).Children(func() {
				ui.Icon(logo).Style(s.Width(theme.IconXl), s.Height(theme.IconXl), s.TextColor(t.Foreground)).Role(ui.RoleNone)
				ui.Column().Style(s.Grow(1), s.Shrink(1), s.MinWidth(0)).Children(func() {
					ui.Text(title).Style(s.FontWeight(500), s.SingleLine(true))
					kit.Text(ver, t.Text.Xs).Style(s.TextColor(t.Muted))
				})
			})
			if u.step == updateInstalling {
				label := updatingLabel(u)
				kit.Progress(float32(u.percent), 100, label)
				kit.Text(label, t.Text.Xs).Style(s.TextColor(t.Muted)).Role(ui.RoleNone) // the bar's Label says it
				return
			}
			kit.Button(action, kit.ButtonOpts{Variant: kit.Default, Size: kit.SizeSm}).Style(s.Width(s.Fill)).OnClick(live.H(a.Update))
		})
	})
}

// updatingLabel says how far an update that installs is.
func updatingLabel(u updateState) string {
	return i18n.Tf("shell.update.installing", strconv.Itoa(u.percent))
}

// updateButton is About's: it checks for updates in the updater's window (the
// Store's page), or, once a newer version is known, does what the card does.
func (a *App) updateButton() ui.Element {
	u := a.update
	label, o, click := i18n.T("settings.about.updates.check"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm}, a.plat.CheckForUpdates
	if u.version != "" {
		label, o.Variant, click = i18n.Tf("settings.about.upgrade", u.version), kit.Default, a.Update
	}
	switch u.step {
	case updateInstalling:
		label, o.Disabled = updatingLabel(u), true
	case updateReady:
		label = i18n.T("shell.update.relaunch")
	}
	return kit.Button(label, o).OnClick(live.H(click))
}
