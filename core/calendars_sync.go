package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/backend/conn"
	"github.com/godwit-email/godwit/core/auth"
	"github.com/godwit-email/godwit/core/store"
	"github.com/godwit-email/godwit/internal/calendars"
	"github.com/zalando/go-keyring"
)

const (
	// calendarSyncEvery is how often calendars are read in the background.
	calendarSyncEvery = 15 * time.Minute
	// calendarFullEvery is how long a calendar whose version did not change is
	// taken as read: the days kept move on with time.
	calendarFullEvery = 24 * time.Hour
)

// calendarURLs are the calendar servers by provider; tests point them at fakes.
var calendarURLs = map[string]string{
	ProviderGoogleCalendar:       calendars.GoogleURL,
	ProviderOutlookCalendar:      calendars.GraphURL,
	ProviderMicrosoft365Calendar: calendars.GraphURL,
}

// SetCalendarURLForTest points provider's calendars at url until t ends.
func SetCalendarURLForTest(t interface{ Cleanup(func()) }, provider, url string) {
	old := calendarURLs[provider]
	calendarURLs[provider] = url
	t.Cleanup(func() { calendarURLs[provider] = old })
}

// calendarSync lets one read of an account's calendar run at a time.
type calendarSync struct {
	mu     sync.Mutex         // held by a read, and while its sign-in changes
	cancel context.CancelFunc // the read's; guarded by Service.calMu
}

func (s *Service) calendarUser(account int64) string {
	return s.installID + "/calendar:" + strconv.FormatInt(account, 10)
}

func (s *Service) calendarClientUser(account int64) string {
	return s.calendarUser(account) + "/oauth-client"
}

func (s *Service) deleteCalendarCredentials(account int64) error {
	var errs []error
	for _, u := range []string{s.calendarUser(account), s.calendarClientUser(account)} {
		if err := keychainDelete(u); err != nil && !errors.Is(err, keyring.ErrNotFound) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (s *Service) calendarReader(acc Account) (calendars.Reader, error) {
	provider := CalendarProvider(acc)
	switch provider {
	case ProviderGoogleCalendar:
		return calendars.NewGoogle(conn.HTTPTransport(), calendarURLs[provider], acc.Email)
	case ProviderOutlookCalendar, ProviderMicrosoft365Calendar:
		return calendars.NewGraph(conn.HTTPTransport(), calendarURLs[provider])
	}
	return nil, ErrProviderMismatch
}

// calendarErr is a reader's error as the interface knows it.
func calendarErr(err error) error {
	switch {
	case errors.Is(err, calendars.ErrAuth):
		return backend.ErrAuthFailed
	case errors.Is(err, calendars.ErrDenied):
		return ErrCalendarDenied
	}
	return err
}

func (s *Service) calendarSyncOf(account int64) *calendarSync {
	s.calMu.Lock()
	defer s.calMu.Unlock()
	if s.calSyncs == nil {
		s.calSyncs = map[int64]*calendarSync{}
	}
	if s.calSyncs[account] == nil {
		s.calSyncs[account] = &calendarSync{}
	}
	return s.calSyncs[account]
}

// stopCalendarSync ends the read in flight, if any, and keeps another from
// starting until the returned func is called.
func (s *Service) stopCalendarSync(account int64) (unlock func()) {
	st := s.calendarSyncOf(account)
	s.calMu.Lock()
	if st.cancel != nil {
		st.cancel()
	}
	s.calMu.Unlock()
	st.mu.Lock()
	return st.mu.Unlock
}

func (s *Service) cacheCalendarToken(account int64, g auth.Grant) {
	keychainValues.Add(g.AccessToken)
	s.secrets.Add(g.AccessToken)
	if ttl := time.Until(g.Expiry); ttl > 0 { // as the Service's clock has it
		g.Expiry = s.clk().Now().Add(ttl)
	}
	s.calMu.Lock()
	defer s.calMu.Unlock()
	if s.calTokens == nil {
		s.calTokens = map[int64]auth.Grant{}
	}
	s.calTokens[account] = g
}

// calendarFailure is a failed read as the calendar's row keeps it.
type calendarFailure struct {
	status, detail string
	err            error
}

func (f *calendarFailure) Error() string { return f.err.Error() }
func (f *calendarFailure) Unwrap() error { return f.err }

func calendarNeedsSignIn(detail string, err error) error {
	return &calendarFailure{"reauth_required", detail, fmt.Errorf("%w: %w", backend.ErrAuthFailed, err)}
}

func calendarRetries(detail string, err error) error {
	return &calendarFailure{"error", detail, err}
}

// calendarToken is an access token for account's calendar: the cached one,
// unless fresh asks for another or it ran out. The calendar's sync is locked.
func (s *Service) calendarToken(ctx context.Context, acc Account, clientID string, fresh bool) (string, error) {
	s.calMu.Lock()
	g := s.calTokens[acc.ID]
	s.calMu.Unlock()
	if !fresh && g.AccessToken != "" && s.clk().Now().Add(time.Minute).Before(g.Expiry) {
		return g.AccessToken, nil
	}
	secret := func(user string) (string, error) {
		v, err := keychainGet(user)
		switch {
		case errors.Is(err, keyring.ErrNotFound):
			return "", calendarNeedsSignIn("credentials_missing", err)
		case err != nil:
			return "", calendarRetries("keychain_unavailable", err)
		}
		s.secrets.Add(v)
		return v, nil
	}
	refresh, err := secret(s.calendarUser(acc.ID))
	if err != nil {
		return "", err
	}
	cfg, err := oauthConfig(CalendarProvider(acc))
	if err != nil {
		return "", err
	}
	if clientID != "" {
		if cfg.ClientSecret, err = secret(s.calendarClientUser(acc.ID)); err != nil {
			return "", err
		}
		cfg.ClientID = clientID
	}
	// A refresh that reached the provider may have replaced the token: its
	// answer is kept even when the read is stopped.
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), refreshTimeout)
	defer cancel()
	g, err = auth.Refresh(rctx, cfg, oauthHTTP(), refresh)
	switch {
	case errors.Is(err, auth.ErrInvalidGrant):
		return "", calendarNeedsSignIn("token_revoked", err)
	case errors.Is(err, auth.ErrInvalidClient):
		return "", calendarNeedsSignIn("client_rejected", err)
	case err != nil:
		return "", calendarRetries("network_error", err)
	}
	if g.RefreshToken != "" {
		s.secrets.Add(g.RefreshToken)
		if err := keychainSet(s.calendarUser(acc.ID), g.RefreshToken); err != nil {
			return "", calendarRetries("keychain_unavailable", err)
		}
	}
	s.cacheCalendarToken(acc.ID, g)
	return g.AccessToken, nil
}

// SyncCalendars reads account's calendars now, or with 0 every one that is on
// and signed in.
func (s *Service) SyncCalendars(ctx context.Context, account int64) error {
	ids := []int64{account}
	if account == 0 {
		rows, err := s.db.Query(ctx, "SELECT account_id FROM calendar_links WHERE status != 'reauth_required' ORDER BY account_id")
		if err != nil {
			return err
		}
		ids = ids[:0]
		for _, r := range rows.Values {
			ids = append(ids, store.Int(r[0]))
		}
	}
	errs := make([]error, len(ids))
	var wg sync.WaitGroup
	for i, id := range ids { // different servers' or accounts': none waits for a slow one
		wg.Go(func() { errs[i] = s.syncCalendar(ctx, id) })
	}
	wg.Wait()
	return errors.Join(errs...)
}

// syncCalendarLater reads a calendar just turned on, off the caller's call.
func (s *Service) syncCalendarLater(account int64) {
	if err := s.syncCalendar(context.Background(), account); err != nil {
		slog.Warn("calendar sync failed", "account", account, "err", s.Redact(err.Error()))
	}
}

// syncCalendar reads one account's calendars and keeps how it went.
func (s *Service) syncCalendar(ctx context.Context, account int64) error {
	ctx, end, err := s.begin(ctx, account) // removing the account stops it
	if err != nil {
		return err
	}
	defer end()
	st := s.calendarSyncOf(account)
	st.mu.Lock()
	defer st.mu.Unlock()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s.setCalendarCancel(st, cancel)
	defer s.setCalendarCancel(st, nil)

	rows, err := s.db.Query(ctx, "SELECT oauth_client_id FROM calendar_links WHERE account_id = ?", account)
	if err != nil {
		return err
	}
	if len(rows.Values) == 0 {
		return ErrCalendarOff
	}
	acc, err := s.account(ctx, account)
	if err != nil {
		return err
	}
	err = s.readCalendars(ctx, acc, store.Str(rows.Values[0][0]))
	if ctx.Err() != nil {
		return ctx.Err() // stopped: says nothing about the calendar
	}
	s.keepCalendarStatus(ctx, account, err)
	s.calendarsChanged()
	return calendarErr(err)
}

func (s *Service) setCalendarCancel(st *calendarSync, cancel context.CancelFunc) {
	s.calMu.Lock()
	st.cancel = cancel
	s.calMu.Unlock()
}

func (s *Service) keepCalendarStatus(ctx context.Context, account int64, err error) {
	var f *calendarFailure
	var werr error
	switch {
	case err == nil:
		_, werr = s.db.Execute(ctx, "UPDATE calendar_links SET status = 'ok', status_detail = '', last_synced_at = ? WHERE account_id = ?", s.clk().Now().Unix(), account)
	default:
		if !errors.As(err, &f) {
			f = &calendarFailure{"error", "sync_failed", err}
		}
		_, werr = s.db.Execute(ctx, "UPDATE calendar_links SET status = ?, status_detail = ? WHERE account_id = ?", f.status, f.detail, account)
	}
	if werr != nil {
		slog.Warn("could not keep the calendar's status", "account", account, "err", werr)
	}
}

// readCalendars reads acc's calendars and their events, with a new access
// token once if the server refuses the one held.
func (s *Service) readCalendars(ctx context.Context, acc Account, clientID string) error {
	reader, err := s.calendarReader(acc)
	if err != nil {
		return err
	}
	for _, fresh := range []bool{false, true} {
		var token string
		if token, err = s.calendarToken(ctx, acc, clientID, fresh); err != nil {
			return err
		}
		if err = s.readCalendarsWith(ctx, acc, reader, token); !errors.Is(err, calendars.ErrAuth) {
			break
		}
	}
	switch {
	case errors.Is(err, calendars.ErrAuth):
		return calendarNeedsSignIn("auth_rejected", err)
	case errors.Is(err, calendars.ErrDenied):
		return &calendarFailure{"reauth_required", "denied", err}
	}
	return err
}

func (s *Service) readCalendarsWith(ctx context.Context, acc Account, reader calendars.Reader, token string) error {
	list, err := reader.Calendars(ctx, token)
	if err != nil {
		return err
	}
	if len(list) == 0 { // every account has one: an odd answer removes nothing
		return errors.New("the server listed no calendars")
	}
	known, err := s.keepCalendars(ctx, acc.ID, list)
	if err != nil {
		return err
	}
	now := s.clk().Now()
	from, to := CalendarWindow(now)
	var errs []error
	for _, c := range list {
		k := known[c.ID]
		if c.Version != "" && c.Version == k.version && now.Sub(k.readAt) < calendarFullEvery {
			continue
		}
		evs, err := reader.Events(ctx, token, c, from, to)
		switch {
		case errors.Is(err, calendars.ErrAuth):
			return err
		case errors.Is(err, calendars.ErrDenied): // a shared one whose details are not the user's to see
			slog.Info("calendar not readable", "account", acc.ID, "calendar", k.id)
			c.Version, evs = "", nil // what it had is no longer the user's to see either
		case err != nil: // its events stay as last read
			errs = append(errs, err)
			continue
		}
		if err := s.keepCalendarEvents(ctx, k.id, c.Version, now, evs); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// knownCalendar is a calendar's row as its events were last read.
type knownCalendar struct {
	id      int64
	version string
	readAt  time.Time
}

// keepCalendars makes account's calendars those listed, and returns their rows
// by the server's id.
func (s *Service) keepCalendars(ctx context.Context, account int64, list []calendars.Calendar) (map[string]knownCalendar, error) {
	listed := map[string]bool{}
	stmts := make([]sqlite.Statement, 0, len(list))
	for _, c := range list {
		listed[c.ID] = true
		stmts = append(stmts, sqlite.Statement{SQL: `INSERT INTO calendars (account_id, remote_id, name, color) VALUES (?, ?, ?, ?)
			ON CONFLICT(account_id, remote_id) DO UPDATE SET name = excluded.name, color = excluded.color`, Args: []any{account, c.ID, c.Name, c.Color}})
	}
	if _, err := s.db.Transaction(ctx, stmts); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(ctx, "SELECT id, remote_id, version, read_at FROM calendars WHERE account_id = ?", account)
	if err != nil {
		return nil, err
	}
	known := map[string]knownCalendar{}
	for _, r := range rows.Values {
		if remote := store.Str(r[1]); listed[remote] {
			known[remote] = knownCalendar{store.Int(r[0]), store.Str(r[2]), time.Unix(store.Int(r[3]), 0)}
		} else if _, err := s.db.Execute(ctx, "DELETE FROM calendars WHERE id = ?", store.Int(r[0])); err != nil {
			return nil, err
		}
	}
	return known, nil
}

// keepCalendarEvents replaces a calendar's events with those just read.
func (s *Service) keepCalendarEvents(ctx context.Context, id int64, version string, now time.Time, evs []calendars.Event) error {
	stmts := make([]sqlite.Statement, 0, len(evs)+2)
	stmts = append(stmts, sqlite.Statement{SQL: "DELETE FROM calendar_events WHERE calendar_id = ?", Args: []any{id}})
	for _, e := range evs {
		stmts = append(stmts, sqlite.Statement{SQL: `INSERT OR REPLACE INTO calendar_events
			(calendar_id, event_id, start_at, end_at, all_day, title, location, join_url, web_url) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			Args: []any{id, e.ID, e.Start.Unix(), e.End.Unix(), e.AllDay, e.Title, e.Location, e.JoinURL, e.WebURL}})
	}
	stmts = append(stmts, sqlite.Statement{SQL: "UPDATE calendars SET version = ?, read_at = ? WHERE id = ?", Args: []any{version, now.Unix(), id}})
	_, err := s.db.Transaction(ctx, stmts)
	return err
}

// startCalendarSync reads the calendars now and then every calendarSyncEvery.
func (s *Service) startCalendarSync() {
	// Redact knows the kept sign-ins before anything uses them.
	if rows, err := s.db.Query(context.Background(), "SELECT account_id FROM calendar_links"); err == nil {
		for _, r := range rows.Values {
			_, _ = keychainGet(s.calendarUser(store.Int(r[0])))
			_, _ = keychainGet(s.calendarClientUser(store.Int(r[0])))
		}
	}
	if !s.opts.AutoSync {
		return
	}
	ctx, end, err := s.begin(context.Background(), 0)
	if err != nil {
		return
	}
	go func() {
		defer end()
		tick := time.NewTicker(calendarSyncEvery)
		defer tick.Stop()
		for {
			if err := s.SyncCalendars(ctx, 0); err != nil && ctx.Err() == nil {
				slog.Warn("calendar sync failed", "err", s.Redact(err.Error()))
			}
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()
}
