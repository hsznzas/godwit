// Package calendars reads a person's calendars and their events from Google
// (CalDAV) and Microsoft (Graph). It only ever reads: no request here creates,
// changes or deletes anything.
package calendars

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var (
	// ErrAuth: the access token was refused; a new one may be taken.
	ErrAuth = errors.New("calendar: sign-in refused")
	// ErrDenied: the sign-in is good and may not read calendars.
	ErrDenied = errors.New("calendar: access to calendars refused")
	// ErrBusy: the server asks to be left alone for a while.
	ErrBusy = errors.New("calendar: server busy")
)

const (
	requestTimeout = 45 * time.Second
	maxResponse    = 32 << 20
	maxEvents      = 20000 // of one calendar in one read
	maxText        = 500   // characters kept of a title or a place
)

// Calendar is one of an account's calendars.
type Calendar struct {
	ID      string // the server's: an href or a Graph id
	Name    string
	Color   string // "#rrggbb", "" when the server gives none
	Version string // changes with the calendar's events; "" when the server gives none
}

// Event is one occurrence. An all-day one starts and ends at midnight UTC of
// its days whatever the zone, the end being the day after its last.
type Event struct {
	ID       string // unique in its calendar and the same at the next read
	Title    string
	Location string
	JoinURL  string // https; the video call's
	WebURL   string // https; where the provider shows it
	Start    time.Time
	End      time.Time
	AllDay   bool
}

// Reader reads one account's calendars with an access token.
type Reader interface {
	Calendars(ctx context.Context, token string) ([]Calendar, error)
	// Events are the occurrences touching [from, to), in no order.
	Events(ctx context.Context, token string, cal Calendar, from, to time.Time) ([]Event, error)
}

// newHTTP never follows a redirect: a token goes to the host it is for alone.
func newHTTP(rt http.RoundTripper) *http.Client {
	return &http.Client{Transport: rt, Timeout: requestTimeout, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
}

// send makes one request and returns its body when the answer is a 2xx.
func send(ctx context.Context, hc *http.Client, method string, u *url.URL, token, body string, header map[string]string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, u.String(), strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxResponse {
		return nil, errors.New("calendar: response too large")
	}
	if resp.StatusCode/100 == 2 {
		return data, nil
	}
	return nil, statusError(resp.StatusCode, data)
}

// statusError says what a refusal means. Google answers a rate limit with 403
// as well as 429, which is no reason to ask the user to sign in again.
func statusError(code int, body []byte) error {
	low := bytes.ToLower(body)
	switch {
	case code == http.StatusUnauthorized:
		return ErrAuth
	case code == http.StatusTooManyRequests, code == http.StatusServiceUnavailable,
		code == http.StatusForbidden && (bytes.Contains(low, []byte("ratelimit")) || bytes.Contains(low, []byte("quota"))):
		return fmt.Errorf("%w: HTTP %d", ErrBusy, code)
	case code == http.StatusForbidden:
		return ErrDenied
	}
	return fmt.Errorf("calendar: HTTP %d", code)
}

// sameHost resolves ref against base and refuses any other origin, as both
// servers name the next address to ask in their answers.
func sameHost(base *url.URL, ref string) (*url.URL, error) {
	r, err := url.Parse(strings.TrimSpace(ref))
	if err != nil || r.User != nil {
		return nil, errors.New("calendar: bad address in the response")
	}
	u := base.ResolveReference(r)
	if u.Scheme != base.Scheme || !strings.EqualFold(u.Host, base.Host) {
		return nil, errors.New("calendar: response points to another host")
	}
	return u, nil
}

// clip is s on one line, at most maxText characters.
func clip(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > maxText {
		return string(r[:maxText])
	}
	return s
}

// webURL is s when it is an https address, else "".
func webURL(s string) string {
	u, err := url.Parse(strings.TrimSpace(s))
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return ""
	}
	return u.String()
}

// color is a "#rrggbb" from "#rrggbb" or CalDAV's "#rrggbbaa", else "".
func color(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if len(s) != 7 && len(s) != 9 || s[0] != '#' || strings.Trim(s[1:], "0123456789abcdef") != "" {
		return ""
	}
	return s[:7]
}

// touches reports whether an event is in [from, to); one with no length counts
// where it starts.
func touches(start, end, from, to time.Time) bool {
	return start.Before(to) && (end.After(from) || !start.Before(from))
}
