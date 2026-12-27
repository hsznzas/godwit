package core

import (
	"testing"
	"time"

	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/core/auth"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/core/internal/testmail"
	"github.com/godwit-email/godwit/core/internal/testoauth"
	"github.com/godwit-email/godwit/core/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zalando/go-keyring"
)

// calEnv is a Service with one Outlook account and a fake of its calendars.
type calEnv struct {
	s   *Service
	oa  *testoauth.Server
	srv *testmail.Calendars
	acc Account
}

const calEmail = "me@outlook.com"

func newCalEnv(t *testing.T) *calEnv {
	t.Helper()
	oa := testoauth.Start(t)
	setFor(t, &oauthConfig, func(string) (auth.OAuthConfig, error) { return oa.Config("openid", "email"), nil })
	srv := testmail.StartCalendars(t, oa.ValidAccess)
	SetCalendarURLForTest(t, ProviderOutlookCalendar, srv.URL())
	s := newCardDAVService(t, t.TempDir(), false)
	return &calEnv{s, oa, srv, addLinkableAccount(t, s, "outlook", calEmail)}
}

func (e *calEnv) signIn(t *testing.T, provider, email string) string {
	t.Helper()
	id, authURL, err := e.s.BeginOAuth(bg, provider, email, OAuthClient{})
	require.NoError(t, err)
	ch := await(e.s, id)
	e.oa.Browse(t, authURL, email)
	require.NoError(t, recvAwait(t, ch).err)
	return id
}

// link turns the calendar on and waits for its first read.
func (e *calEnv) link(t *testing.T) {
	t.Helper()
	require.NoError(t, e.s.LinkCalendar(bg, e.acc.ID, e.signIn(t, ProviderOutlookCalendar, calEmail)))
	require.Eventually(t, func() bool { return e.one(t).Status == "ok" }, 5*time.Second, 5*time.Millisecond)
}

func (e *calEnv) one(t *testing.T) CalendarAccount {
	t.Helper()
	l, err := e.s.ListCalendars(bg)
	require.NoError(t, err)
	require.Len(t, l, 1)
	return l[0]
}

func (e *calEnv) titles(t *testing.T, from, to time.Time) []string {
	t.Helper()
	evs, err := e.s.CalendarEvents(bg, from, to)
	require.NoError(t, err)
	out := []string{}
	for _, ev := range evs {
		assert.Equal(t, e.acc.ID, ev.Account)
		out = append(out, ev.Title)
	}
	return out
}

func timed(id string, start time.Time) testmail.CalendarEvent {
	return testmail.CalendarEvent{ID: id, Title: id, Start: start, End: start.Add(time.Hour)}
}

func TestCalendarLinkReadsAndUnlinkForgets(t *testing.T) {
	e := newCalEnv(t)
	noon := time.Now().UTC().Truncate(24 * time.Hour).Add(12 * time.Hour)
	e.srv.Put("Work", timed("later", noon.Add(2*time.Hour)), timed("first", noon))
	e.srv.Put("Home", testmail.CalendarEvent{ID: "trip", Title: "trip", AllDay: true, Start: noon.Add(-12 * time.Hour), End: noon.Add(12 * time.Hour)})
	ch, unsub := e.s.Subscribe()
	defer unsub()
	e.link(t)
	assert.Equal(t, events.CalendarsChanged, (<-ch).Type)

	ca := e.one(t)
	require.Len(t, ca.Calendars, 2)
	assert.Equal(t, []string{"Home", "Work"}, []string{ca.Calendars[0].Name, ca.Calendars[1].Name})
	assert.True(t, ca.Calendars[0].Shown)
	assert.False(t, ca.LastSyncedAt.IsZero())
	day := noon.Add(-12 * time.Hour)
	assert.Equal(t, []string{"trip", "first", "later"}, e.titles(t, day, day.AddDate(0, 0, 1)))
	assert.Empty(t, e.titles(t, day.AddDate(0, 0, 1), day.AddDate(0, 0, 2)), "an all-day event ends with its day")

	require.NoError(t, e.s.SetCalendarShown(bg, ca.Calendars[0].ID, false))
	assert.Equal(t, []string{"first", "later"}, e.titles(t, day, day.AddDate(0, 0, 1)))
	require.NoError(t, e.s.SyncCalendars(bg, 0))
	assert.False(t, e.one(t).Calendars[0].Shown, "a read keeps what the user hid")
	assert.ErrorIs(t, e.s.SetCalendarShown(bg, 999, false), ErrCalendarOff)

	require.NoError(t, e.s.UnlinkCalendar(bg, e.acc.ID))
	e.gone(t)
	assert.ErrorIs(t, e.s.SyncCalendars(bg, e.acc.ID), ErrCalendarOff)
}

// gone checks nothing of the calendar is left on this computer.
func (e *calEnv) gone(t *testing.T) {
	t.Helper()
	for _, tbl := range []string{"calendar_links", "calendars", "calendar_events"} {
		r, err := e.s.db.Query(bg, "SELECT COUNT(*) FROM "+tbl)
		require.NoError(t, err)
		assert.Zero(t, store.Int(r.Values[0][0]), tbl)
	}
	_, err := keyring.Get(keyringService, e.s.calendarUser(e.acc.ID))
	assert.ErrorIs(t, err, keyring.ErrNotFound)
}

func TestRemoveAccountRemovesItsCalendar(t *testing.T) {
	e := newCalEnv(t)
	e.srv.Put("Work", timed("a", time.Now()))
	e.link(t)
	require.NoError(t, e.s.RemoveAccount(bg, e.acc.ID))
	e.gone(t)
}

func TestCalendarLinkRefusesAnotherSignIn(t *testing.T) {
	e := newCalEnv(t)
	e.srv.Put("Work")
	assert.ErrorIs(t, e.s.LinkCalendar(bg, e.acc.ID, e.signIn(t, ProviderOutlookCalendar, "bob@outlook.com")), ErrWrongAccount)
	assert.ErrorIs(t, e.s.LinkCalendar(bg, e.acc.ID, e.signIn(t, "outlook", calEmail)), ErrProviderMismatch)
	assert.ErrorIs(t, e.s.LinkCalendar(bg, e.acc.ID, "nope"), ErrUnknownFlow)
	e.srv.Fail("", 403)
	assert.ErrorIs(t, e.s.LinkCalendar(bg, e.acc.ID, e.signIn(t, ProviderOutlookCalendar, calEmail)), ErrCalendarDenied)
	e.gone(t)
	other := addLinkableAccount(t, e.s, "icloud", "a@icloud.com")
	assert.Empty(t, CalendarProvider(other))
	assert.ErrorIs(t, e.s.LinkCalendar(bg, other.ID, "nope"), ErrProviderMismatch)
}

// What a failed read did not see stays; what a good one did not list goes.
func TestCalendarFailuresKeepEvents(t *testing.T) {
	e := newCalEnv(t)
	now := time.Now().UTC().Truncate(time.Hour)
	from, to := now.AddDate(0, 0, -2), now.AddDate(0, 0, 2)
	e.srv.Put("Work", timed("w", now))
	e.srv.Put("Home", timed("h", now.Add(time.Hour)))
	e.link(t)

	e.srv.Fail("Work", 500)
	e.srv.Put("Home", timed("h2", now.Add(time.Hour)))
	require.Error(t, e.s.SyncCalendars(bg, e.acc.ID))
	assert.Equal(t, "error", e.one(t).Status)
	assert.Equal(t, []string{"w", "h2"}, e.titles(t, from, to))

	e.srv.Fail("Work", 403) // one calendar's refusal is not the account's
	require.NoError(t, e.s.SyncCalendars(bg, e.acc.ID))
	assert.Equal(t, []string{"h2"}, e.titles(t, from, to), "what may no longer be read is not kept")
	e.srv.Fail("Work", 0)
	require.NoError(t, e.s.SyncCalendars(bg, e.acc.ID))
	assert.Equal(t, []string{"w", "h2"}, e.titles(t, from, to), "allowed again, it is back")

	e.srv.Fail("", 503)
	require.Error(t, e.s.SyncCalendars(bg, e.acc.ID))
	assert.Len(t, e.titles(t, from, to), 2)

	e.srv.Fail("", 0)
	e.srv.Remove("Work")
	require.NoError(t, e.s.SyncCalendars(bg, e.acc.ID))
	assert.Equal(t, []string{"h2"}, e.titles(t, from, to))
	e.srv.Remove("Home")
	require.Error(t, e.s.SyncCalendars(bg, e.acc.ID), "an empty list removes nothing")
	assert.Equal(t, []string{"h2"}, e.titles(t, from, to))
}

func TestCalendarSignInRefreshesAndEnds(t *testing.T) {
	e := newCalEnv(t)
	e.srv.Put("Work", timed("a", time.Now()))
	e.link(t)
	n := e.oa.TokenRequests()
	require.NoError(t, e.s.SyncCalendars(bg, e.acc.ID))
	assert.Equal(t, n, e.oa.TokenRequests(), "the access token is kept")
	e.oa.RotateRefresh(true)
	e.oa.RevokeAccess()
	require.NoError(t, e.s.SyncCalendars(bg, e.acc.ID))
	e.oa.RevokeAccess()
	require.NoError(t, e.s.SyncCalendars(bg, e.acc.ID), "the replaced refresh token was kept")

	e.oa.RevokeAll()
	require.ErrorIs(t, e.s.SyncCalendars(bg, e.acc.ID), backend.ErrAuthFailed)
	assert.Equal(t, []string{"reauth_required", "token_revoked"}, []string{e.one(t).Status, e.one(t).StatusDetail})
	asked := e.srv.Asked()
	require.NoError(t, e.s.SyncCalendars(bg, 0), "the background leaves it until the user signs in")
	assert.Equal(t, asked, e.srv.Asked())
	e.link(t)
}

// Turning a calendar off does not wait for its server, and what the stopped
// read had does not come back.
func TestCalendarUnlinkStopsARead(t *testing.T) {
	e := newCalEnv(t)
	e.srv.Put("Work", timed("a", time.Now()))
	e.link(t)
	release := e.srv.Hold()
	defer release()
	done := make(chan error, 1)
	asked := e.srv.Asked()
	go func() { done <- e.s.SyncCalendars(bg, e.acc.ID) }()
	require.Eventually(t, func() bool { return e.srv.Asked() > asked }, 5*time.Second, time.Millisecond)
	require.NoError(t, e.s.UnlinkCalendar(bg, e.acc.ID))
	require.Error(t, <-done)
	e.gone(t)
}

func TestCalendarEventsAllDayFollowsTheReadersZone(t *testing.T) {
	e := newCalEnv(t)
	today := time.Now().UTC().Truncate(24 * time.Hour)
	e.srv.Put("Work", testmail.CalendarEvent{ID: "d", Title: "d", AllDay: true, Start: today, End: today.AddDate(0, 0, 1)})
	e.link(t)
	for _, hours := range []int{-11, 0, 3, 13} {
		zone := time.FixedZone("", hours*3600)
		day := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, zone)
		assert.Len(t, e.titles(t, day, day.AddDate(0, 0, 1)), 1, hours)
		assert.Empty(t, e.titles(t, day.AddDate(0, 0, 1), day.AddDate(0, 0, 2)), hours)
		assert.Empty(t, e.titles(t, day.AddDate(0, 0, -1), day), hours)
	}
	_, err := e.s.CalendarEvents(bg, today, today)
	assert.Error(t, err)
}

func TestCalendarOAuthAsksForCalendarsAlone(t *testing.T) {
	for provider, scope := range map[string]string{ProviderGoogleCalendar: "https://www.googleapis.com/auth/calendar", ProviderOutlookCalendar: auth.GraphCalendarsRead, ProviderMicrosoft365Calendar: auth.GraphCalendarsRead} {
		cfg, ok := calendarOAuth(provider)
		require.True(t, ok, provider)
		assert.Equal(t, scope, cfg.Scopes[len(cfg.Scopes)-1])
		assert.NotContains(t, cfg.Scopes, "https://mail.google.com/")
		assert.NotEmpty(t, cfg.TokenURL)
	}
	_, ok := calendarOAuth("gmail")
	assert.False(t, ok)
}
