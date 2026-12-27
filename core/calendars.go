package core

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/godwit-email/godwit/core/auth"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/core/store"
)

// A mail account's calendars (ADR 0073): Google's and Microsoft's, read with
// a sign-in of their own and kept in the database for the days around now.
// Godwit only reads them.

// The OAuth providers of calendars, by the mail account's provider. They are
// not in auth.ListProviders, which lists mail providers.
const (
	ProviderGoogleCalendar       = "google_calendar"
	ProviderOutlookCalendar      = "outlook_calendar"
	ProviderMicrosoft365Calendar = "microsoft365_calendar"
)

var (
	// ErrCalendarOff: the account's calendar is not turned on.
	ErrCalendarOff = errors.New("the account's calendar is not turned on")
	// ErrCalendarDenied: the sign-in worked and may not read calendars.
	ErrCalendarDenied = errors.New("the account may not read its calendars")
)

// CalendarProvider is the OAuth provider acc's calendars sign in with, "" when
// Godwit reads none of its provider's.
func CalendarProvider(acc Account) string {
	switch acc.Provider {
	case "gmail":
		return ProviderGoogleCalendar
	case "outlook":
		return ProviderOutlookCalendar
	case "microsoft365":
		return ProviderMicrosoft365Calendar
	}
	return ""
}

// calendarOAuth is a calendar provider's OAuth configuration.
func calendarOAuth(provider string) (auth.OAuthConfig, bool) {
	switch provider {
	case ProviderGoogleCalendar:
		return auth.GoogleCalendarOAuth(), true
	case ProviderOutlookCalendar:
		return auth.MicrosoftCalendarOAuth("outlook"), true
	case ProviderMicrosoft365Calendar:
		return auth.MicrosoftCalendarOAuth("microsoft365"), true
	}
	return auth.OAuthConfig{}, false
}

// CalendarPublicClient is the client acc's calendars sign in with in a build
// with none of its own; nil if there is none.
func CalendarPublicClient(acc Account) *auth.PublicClient {
	cfg, _ := calendarOAuth(CalendarProvider(acc))
	return cfg.Public
}

// CalendarAccount is an account whose calendar is turned on. Status is "" until
// the first read ends, then "ok", "error" (it tries again) or
// "reauth_required"; StatusDetail says why.
type CalendarAccount struct {
	Account      int64
	Status       string
	StatusDetail string
	LastSyncedAt time.Time
	Calendars    []Calendar
}

// Calendar is one of an account's calendars; its events show when Shown.
type Calendar struct {
	ID    int64
	Name  string
	Color string // "#rrggbb" or ""
	Shown bool
}

// CalendarEvent is one occurrence of an event. An all-day one starts and ends
// at midnight UTC of its days whatever the zone, its end being the day after
// its last.
type CalendarEvent struct {
	ID       string // unique in its calendar
	Account  int64
	Calendar int64
	Title    string
	Location string
	JoinURL  string // the video call's, https; "" none
	WebURL   string // where the provider shows it, https; "" none
	Start    time.Time
	End      time.Time
	AllDay   bool
}

// CalendarWindow is the span kept around now: three months back, a year ahead.
func CalendarWindow(now time.Time) (from, to time.Time) {
	y, m, _ := now.Date()
	return time.Date(y, m-3, 1, 0, 0, 0, 0, now.Location()), time.Date(y, m+13, 1, 0, 0, 0, 0, now.Location())
}

// ListCalendars returns the accounts whose calendar is on, in the accounts'
// order, with their calendars by name.
func (s *Service) ListCalendars(ctx context.Context) ([]CalendarAccount, error) {
	links, err := s.db.Query(ctx, `SELECT l.account_id, l.status, l.status_detail, l.last_synced_at
		FROM calendar_links l JOIN accounts a ON a.id = l.account_id ORDER BY a.position, a.id`)
	if err != nil {
		return nil, err
	}
	cals, err := s.db.Query(ctx, "SELECT account_id, id, name, color, shown FROM calendars ORDER BY name COLLATE NOCASE, id")
	if err != nil {
		return nil, err
	}
	of := map[int64][]Calendar{}
	for _, r := range cals.Values {
		of[store.Int(r[0])] = append(of[store.Int(r[0])], Calendar{ID: store.Int(r[1]), Name: store.Str(r[2]), Color: store.Str(r[3]), Shown: store.Int(r[4]) != 0})
	}
	out := make([]CalendarAccount, 0, len(links.Values))
	for _, r := range links.Values {
		ca := CalendarAccount{Account: store.Int(r[0]), Status: store.Str(r[1]), StatusDetail: store.Str(r[2]), Calendars: of[store.Int(r[0])]}
		if at := store.Int(r[3]); at != 0 {
			ca.LastSyncedAt = time.Unix(at, 0)
		}
		out = append(out, ca)
	}
	return out, nil
}

// maxCalendarEvents bounds one CalendarEvents: a month of every account's.
const maxCalendarEvents = 10000

// CalendarEvents returns the shown calendars' events touching [from, to), all
// accounts' together, by start and all-day ones first. All-day events match by
// the days from and to name in their own zone.
func (s *Service) CalendarEvents(ctx context.Context, from, to time.Time) ([]CalendarEvent, error) {
	if !from.Before(to) {
		return nil, errors.New("the span ends before it starts")
	}
	firstDay, endDay := utcDay(from), utcDay(to)
	if y, m, d := to.Date(); to.After(time.Date(y, m, d, 0, 0, 0, 0, to.Location())) {
		endDay = endDay.AddDate(0, 0, 1) // to's day has begun
	}
	rows, err := s.db.Query(ctx, `SELECT e.event_id, c.account_id, c.id, e.title, e.location, e.join_url, e.web_url, e.start_at, e.end_at, e.all_day
		FROM calendar_events e JOIN calendars c ON c.id = e.calendar_id
		WHERE c.shown = 1 AND (
			e.all_day = 0 AND e.start_at < ? AND (e.end_at > ? OR e.start_at >= ?) OR
			e.all_day = 1 AND e.start_at < ? AND e.end_at > ?)
		ORDER BY e.all_day DESC, e.start_at, e.end_at DESC, e.title, e.event_id LIMIT ?`,
		to.Unix(), from.Unix(), from.Unix(), endDay.Unix(), firstDay.Unix(), maxCalendarEvents)
	if err != nil {
		return nil, err
	}
	out := make([]CalendarEvent, 0, len(rows.Values))
	for _, r := range rows.Values {
		out = append(out, CalendarEvent{
			ID: store.Str(r[0]), Account: store.Int(r[1]), Calendar: store.Int(r[2]), Title: store.Str(r[3]), Location: store.Str(r[4]),
			JoinURL: store.Str(r[5]), WebURL: store.Str(r[6]), Start: time.Unix(store.Int(r[7]), 0).UTC(), End: time.Unix(store.Int(r[8]), 0).UTC(), AllDay: store.Int(r[9]) != 0,
		})
	}
	return out, nil
}

// utcDay is midnight UTC of t's day in t's own zone.
func utcDay(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// SetCalendarShown shows or hides one calendar's events.
func (s *Service) SetCalendarShown(ctx context.Context, id int64, shown bool) error {
	res, err := s.db.Execute(ctx, "UPDATE calendars SET shown = ? WHERE id = ?", shown, id)
	if err != nil {
		return err
	}
	if res.Changes == 0 {
		return ErrCalendarOff
	}
	s.calendarsChanged()
	return nil
}

func (s *Service) calendarsChanged() {
	s.bus.Publish(events.Event{Type: events.CalendarsChanged})
}

// calendarGrant returns the grant of a finished flow for acc's calendars
// without using it up.
func (s *Service) calendarGrant(flowID string, acc Account) (oauthGrant, error) {
	provider := CalendarProvider(acc)
	if provider == "" {
		return oauthGrant{}, ErrProviderMismatch
	}
	g, err := s.flowGrant(AccountInput{OAuthFlowID: flowID, Email: acc.Email, Provider: provider})
	if err != nil {
		return oauthGrant{}, err
	}
	if g.RefreshToken == "" {
		return oauthGrant{}, errors.New("the provider granted no refresh token")
	}
	return g, nil
}

// LinkCalendar turns account's calendar on with the sign-in of a finished
// flow, or gives one that is on a new sign-in. It checks that the calendars can
// be read, then reads their events in the background (calendars.changed).
func (s *Service) LinkCalendar(ctx context.Context, account int64, flowID string) error {
	ctx, end, err := s.begin(ctx, account)
	if err != nil {
		return err
	}
	defer end()
	acc, err := s.account(ctx, account)
	if err != nil {
		return err
	}
	g, err := s.calendarGrant(flowID, acc)
	if err != nil {
		return err
	}
	for _, v := range []string{g.AccessToken, g.RefreshToken, g.client.Secret} {
		if v != "" {
			keychainValues.Add(v)
			s.secrets.Add(v)
		}
	}
	reader, err := s.calendarReader(acc)
	if err != nil {
		return err
	}
	if _, err := reader.Calendars(ctx, g.AccessToken); err != nil {
		return calendarErr(err)
	}
	unlock := s.stopCalendarSync(account)
	defer unlock()
	if _, ok := s.takeGrant(flowID); !ok {
		return ErrUnknownFlow
	}
	if err := s.saveCalendarSignIn(ctx, account, g); err != nil {
		return err
	}
	s.calendarsChanged()
	go s.syncCalendarLater(account)
	return nil
}

// saveCalendarSignIn keeps g for account's calendar; its state is locked. The
// row comes last: with it, the keychain holds what it needs.
func (s *Service) saveCalendarSignIn(ctx context.Context, account int64, g oauthGrant) error {
	if err := keychainSet(s.calendarUser(account), g.RefreshToken); err != nil {
		return fmt.Errorf("save credentials to keychain: %w", err)
	}
	if g.client.ID != "" {
		if err := keychainSet(s.calendarClientUser(account), g.client.Secret); err != nil {
			return errors.Join(fmt.Errorf("save OAuth client secret to keychain: %w", err), s.deleteCalendarCredentials(account))
		}
	}
	if _, err := s.db.Execute(ctx, `INSERT INTO calendar_links (account_id, oauth_client_id, status, status_detail, last_synced_at)
		VALUES (?, ?, '', '', 0) ON CONFLICT(account_id) DO UPDATE SET oauth_client_id = excluded.oauth_client_id, status = '', status_detail = ''`,
		account, g.client.ID); err != nil {
		return errors.Join(err, s.deleteCalendarCredentials(account))
	}
	s.cacheCalendarToken(account, g.Grant)
	return nil
}

// UnlinkCalendar turns account's calendar off: its events and its sign-in go
// from this computer. The provider's calendars are not touched.
func (s *Service) UnlinkCalendar(ctx context.Context, account int64) error {
	if _, err := s.db.Execute(ctx, "DELETE FROM calendar_links WHERE account_id = ?", account); err != nil { // cascades
		return err
	}
	err := s.forgetCalendar(account)
	s.calendarsChanged()
	return err
}

// forgetCalendar drops the sign-in of a calendar whose row is gone.
func (s *Service) forgetCalendar(account int64) error {
	unlock := s.stopCalendarSync(account)
	defer unlock()
	s.calMu.Lock()
	delete(s.calTokens, account)
	s.calMu.Unlock()
	return s.deleteCalendarCredentials(account)
}
