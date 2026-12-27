package app

import (
	"strings"
	"testing"
	"time"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// calHarness is an app with one Outlook account, its calendars and what its
// user does with a sign-in page.
type calHarness struct {
	*harness
	acc    core.Account
	cals   *coretest.Calendars
	browse func(string)
	pages  int // sign-in pages opened
}

func newCalHarness(t *testing.T) *calHarness {
	t.Helper()
	c := &calHarness{}
	c.harness = newHarnessWith(t, []coretest.Option{coretest.WithoutAutoSync()}, func(e *coretest.Env) {
		c.acc, c.cals, c.browse = e.AddOutlookCalendars(t, "alice@outlook.com")
	})
	c.until("initial load", func() bool { return c.app.loaded })
	return c
}

// page waits for the next sign-in page the app opens.
func (c *calHarness) page() (url string) {
	c.t.Helper()
	c.pages++
	c.until("sign-in page", func() bool {
		n := 0
		for _, call := range c.plat.Calls() {
			if u, ok := strings.CutPrefix(call, "OpenURL "); ok {
				if n++; n == c.pages {
					url = u
					return true
				}
			}
		}
		return false
	})
	return url
}

func (c *calHarness) event(id string, day, hour int) coretest.CalendarEvent {
	at := midnight(c.clock.Now()).AddDate(0, 0, day).Add(time.Duration(hour) * time.Hour)
	return coretest.CalendarEvent{ID: id, Title: id, Start: at, End: at.Add(time.Hour)}
}

func (c *calHarness) turnOn() {
	c.t.Helper()
	c.navigate(Route{Page: PageCalendar})
	c.click("开启 " + accountName(c.acc) + " 的日历")
	c.browse(c.page())
	c.until("calendar read", func() bool {
		l, on := c.app.calendar().link(c.acc.ID)
		return on && l.Status == "ok" && len(c.app.calendar().events) > 0
	})
}

func TestCalendarTurnOnAndBrowse(t *testing.T) {
	c := newCalHarness(t)
	ev := c.event("Standup", 0, 9)
	ev.JoinURL = "https://teams.example.com/j/1"
	c.cals.Put("Work", ev, c.event("Review", 2, 14))
	c.cals.Put("Home", c.event("Dentist", 1, 10))
	c.navigate(Route{Page: PageCalendar})
	c.see("还没有开启日历")
	c.turnOn()

	for _, s := range []string{"Standup", "Dentist", "Review", "所有账户", "09:00 – 10:00"} {
		c.see(s)
	}
	c.click("加入“Standup”")
	assert.Equal(t, ev.JoinURL, c.app.link, "a link asks first, as one in a mail")
	c.post(func() { c.app.linkOpen = false; live.Bump() })

	c.click("显示“Home”")
	c.until("Home hidden", func() bool { return len(c.app.calendar().events) == 2 && !c.tt.HasText("Dentist") })
	c.click("显示“Home”")
	c.see("Dentist")

	month := c.app.calendar().shownMonth()
	c.click("下个月")
	assert.Equal(t, month.AddDate(0, 1, 0), c.app.calendar().shownMonth())
	c.click("今天")
	assert.Equal(t, month, c.app.calendar().shownMonth())
	c.see("Standup")
}

// The month moves only over the days kept.
func TestCalendarMonthsKept(t *testing.T) {
	c := newCalHarness(t)
	c.cals.Put("Work", c.event("a", 0, 9))
	c.turnOn()
	p := c.app.calendar()
	n := 0
	c.post(func() {
		for ; p.canMove(1); n++ {
			p.move(1)
		}
	})
	c.drain()
	assert.Equal(t, 12, n)
	n = 0
	c.post(func() {
		for ; p.canMove(-1); n++ {
			p.move(-1)
		}
	})
	c.drain()
	assert.Equal(t, 15, n)
}

func TestCalendarSignInStops(t *testing.T) {
	c := newCalHarness(t)
	c.navigate(Route{Page: PageCalendar})
	c.click("开启 " + accountName(c.acc) + " 的日历")
	c.page()
	c.click("取消")
	c.until("stopped", func() bool { return len(c.app.calendar().linking) == 0 })
	c.see("还没有开启日历")
	assert.Empty(t, c.app.toasts)
}

func TestSettingsCalendar(t *testing.T) {
	c := newCalHarness(t)
	c.cals.Put("Work", c.event("a", 0, 9))
	c.openSettings(accountRoute(c.acc.ID))
	c.click("显示这个账户的日历")
	c.browse(c.page())
	c.see("日历同步")
	c.until("read", func() bool { l, _ := c.app.calendar().link(c.acc.ID); return l.Status == "ok" })
	c.cals.Fail("", 503)
	c.click("立即同步日历")
	c.see("无法读取日历，Godwit 会自动重试。")
	c.click("显示这个账户的日历")
	c.until("off", func() bool {
		l, err := c.env.Svc.ListCalendars(t.Context())
		require.NoError(t, err)
		return len(l) == 0 && !c.tt.HasText("日历同步")
	})
}
