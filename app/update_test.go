package app

import (
	"errors"
	"testing"
	"time"

	"github.com/godwit-email/godwit/internal/i18n"
)

// offer has the feed answer version, which the card then shows.
func (h *harness) offer(version string) {
	h.t.Helper()
	h.plat.mu.Lock()
	h.plat.latest = version
	h.plat.mu.Unlock()
	h.advance(latestFirst)
	h.see("v" + version)
}

func (h *harness) recorded(call string) int {
	h.plat.mu.Lock()
	defer h.plat.mu.Unlock()
	n := 0
	for _, c := range h.plat.calls {
		if c == call {
			n++
		}
	}
	return n
}

// A newer version shows in the sidebar a minute after launch; one click
// installs it, its progress in the card, and relaunches. The updater's own
// window has no part in it.
func TestUpdateCardInstallsInOneClick(t *testing.T) {
	h, _ := withAccount(t)
	h.plat.updateGate = make(chan error)
	h.plat.latest = "9.0.0"
	if h.advance(latestFirst - time.Second); h.tt.HasText("有新版本") {
		t.Fatal("the card shows in the first moments")
	}
	h.advance(time.Second)
	h.see("v9.0.0")
	h.click(i18n.T("shell.update.install"))
	h.see(i18n.Tf("shell.update.installing", "50"))
	if h.tt.HasText(i18n.T("shell.update.install")) {
		t.Error("a second click could install it again")
	}
	if h.recorded("Relaunch") != 0 {
		t.Fatal("relaunched before the update was installed")
	}
	h.plat.updateGate <- nil
	h.called("Relaunch")
	h.see(i18n.T("shell.update.relaunch")) // a compose window kept Godwit open
	h.click(i18n.T("shell.update.restart"))
	h.until("a second relaunch", func() bool { return h.recorded("Relaunch") == 2 })
	if n := h.recorded("InstallUpdate"); n != 1 {
		t.Errorf("installed %d times", n)
	}
	if h.recorded("CheckForUpdates") != 0 {
		t.Error("the updater's window opened")
	}
}

// An update that fails says so and is offered again; Godwit does not relaunch.
func TestUpdateFails(t *testing.T) {
	h, _ := withAccount(t)
	h.plat.updateGate = make(chan error, 1)
	h.plat.updateGate <- errors.New("bad signature")
	h.offer("9.0.0")
	h.click(i18n.T("shell.update.install"))
	h.see(i18n.T("shell.update.failed"))
	h.see(i18n.T("shell.update.install"))
	if h.recorded("Relaunch") != 0 {
		t.Error("relaunched without an update")
	}
}

// Whoever chose automatic updates has it installed without a click, and is
// asked for the relaunch, which never comes by itself.
func TestUpdateInstallsItself(t *testing.T) {
	h, _ := withAccount(t)
	h.plat.autoUpdates = true
	h.offer("9.0.0")
	h.see(i18n.T("shell.update.relaunch"))
	if h.recorded("Relaunch") != 0 {
		t.Fatal("relaunched without being asked")
	}
	h.click(i18n.T("shell.update.restart"))
	h.called("Relaunch")
}

// The Store installs its package: the click opens its page.
func TestUpdateOfTheStore(t *testing.T) {
	h, _ := withAccount(t)
	h.plat.store = true
	h.offer("9.0.0")
	h.click(i18n.T("shell.update.install"))
	h.called("CheckForUpdates")
	if h.recorded("InstallUpdate") != 0 {
		t.Error("installed what the Store installs")
	}
}

// Behind other windows, a newer version is told in one notification, whose
// click shows the window; a version the feed takes back leaves no card.
func TestUpdateNotification(t *testing.T) {
	h, _ := withAccount(t)
	h.plat.mu.Lock()
	h.plat.supported = true
	h.plat.mu.Unlock()
	h.post(func() { h.app.SetForeground(false) })
	h.offer("9.0.0")
	h.called("Notify update")
	h.advance(latestEvery)
	if n := h.recorded("Notify update"); n != 1 {
		t.Errorf("notified %d times of one version", n)
	}
	h.post(func() { h.app.NotificationClicked(updateNote) })
	h.called("ShowWindow")
	h.plat.mu.Lock()
	h.plat.latest = ""
	h.plat.mu.Unlock()
	h.advance(latestEvery)
	h.until("the card gone", func() bool { h.tt.Frame(); return !h.tt.HasText("有新版本") })
}

// What the updater's window installed waits for a relaunch in the card too.
func TestUpdateInstalledByTheWindow(t *testing.T) {
	h, _ := withAccount(t)
	h.post(func() { h.app.UpdateInstalled("9.0.0") })
	h.see(i18n.T("shell.update.relaunch"))
	h.advance(latestFirst) // the feed is not asked over it
	h.see(i18n.T("shell.update.relaunch"))
}

func TestPercentOf(t *testing.T) {
	for _, c := range []struct {
		done, total int64
		want        int
	}{{0, 0, 0}, {5, 0, 0}, {-1, 10, 0}, {1, 3, 33}, {999, 1000, 99}, {10, 10, 100}, {11, 10, 100}} {
		if got := percentOf(c.done, c.total); got != c.want {
			t.Errorf("percentOf(%d, %d) = %d, want %d", c.done, c.total, got, c.want)
		}
	}
}

// The updater's window installed it while the card's own try failed: it waits
// for the relaunch, and is not offered again.
func TestUpdateWindowWinsOverAFailure(t *testing.T) {
	h, _ := withAccount(t)
	h.plat.updateGate = make(chan error)
	h.offer("9.0.0")
	h.click(i18n.T("shell.update.install"))
	h.called("InstallUpdate")
	h.post(func() { h.app.UpdateInstalled("9.0.0") })
	h.plat.updateGate <- errors.New("busy")
	h.see(i18n.T("shell.update.relaunch"))
}
