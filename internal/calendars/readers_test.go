package calendars

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const davHead = `<?xml version="1.0"?><D:multistatus xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav" xmlns:S="http://calendarserver.org/ns/" xmlns:A="http://apple.com/ns/ical/">`

func propstat(href, prop string) string {
	return "<D:response><D:href>" + href + "</D:href><D:propstat><D:status>HTTP/1.1 200 OK</D:status><D:prop>" + prop + "</D:prop></D:propstat></D:response>"
}

// serve answers from h and fails the test on a request with no token or that
// could change something.
func serve(t *testing.T, h http.HandlerFunc) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer tok", r.Header.Get("Authorization"))
		assert.Contains(t, []string{"GET", "PROPFIND", "REPORT"}, r.Method)
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestGoogleReads(t *testing.T) {
	const cal = "/caldav/v2/me%40example.com/events/"
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.WriteHeader(http.StatusMultiStatus)
		fmt.Fprint(w, davHead)
		switch {
		case strings.HasSuffix(r.URL.Path, "/user"):
			fmt.Fprint(w, propstat("/x", "<C:calendar-home-set><D:href>/caldav/v2/me%40example.com/</D:href></C:calendar-home-set>"))
		case r.Method == "PROPFIND":
			assert.Equal(t, "1", r.Header.Get("Depth"))
			fmt.Fprint(w, propstat("/caldav/v2/me%40example.com/", "<D:resourcetype><D:collection/></D:resourcetype>"),
				propstat(cal, `<D:resourcetype><D:collection/><C:calendar/></D:resourcetype><D:displayname>Work</D:displayname><A:calendar-color>#9FE1E7FF</A:calendar-color><S:getctag>7</S:getctag><C:supported-calendar-component-set><C:comp name="VEVENT"/></C:supported-calendar-component-set>`),
				propstat("/caldav/v2/tasks/events/", `<D:resourcetype><C:calendar/></D:resourcetype><C:supported-calendar-component-set><C:comp name="VTODO"/></C:supported-calendar-component-set>`))
		default:
			assert.Contains(t, string(body), `start="20260601T000000Z"`)
			fmt.Fprint(w, propstat(cal+"a.ics", "<C:calendar-data>"+object("", "DTSTART:20260610T120000Z\nSUMMARY:Lunch &amp; talk")+"</C:calendar-data>"),
				propstat(cal+"b.ics", "<C:calendar-data>"+object("", "DTSTART:junk")+"</C:calendar-data>"))
		}
		fmt.Fprint(w, "</D:multistatus>")
	})
	g, err := NewGoogle(http.DefaultTransport, srv.URL, "me@example.com")
	require.NoError(t, err)
	cals, err := g.Calendars(context.Background(), "tok")
	require.NoError(t, err)
	assert.Equal(t, []Calendar{{ID: cal, Name: "Work", Color: "#9fe1e7", Version: "7"}}, cals)
	evs, err := g.Events(context.Background(), "tok", cals[0], at("2026-06-01T00:00:00Z"), at("2026-07-01T00:00:00Z"))
	require.NoError(t, err)
	require.Len(t, evs, 1, "the unreadable event does not hide the other")
	assert.Equal(t, "Lunch & talk", evs[0].Title)
	assert.Equal(t, "https://calendar.google.com/calendar/r/day/2026/6/10?authuser=me%40example.com", evs[0].WebURL)
}

func TestGraphReads(t *testing.T) {
	var base string
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/me/calendars"):
			fmt.Fprint(w, `{"value":[{"id":"A=","name":"Calendar","hexColor":""}]}`)
		case r.URL.Query().Get("page") == "":
			assert.Equal(t, `outlook.timezone="UTC"`, r.Header.Get("Prefer"))
			assert.Equal(t, "/v1.0/me/calendars/A=/calendarView", r.URL.Path)
			fmt.Fprintf(w, `{"value":[{"id":"1","subject":"Review","webLink":"https://outlook.live.com/x","start":{"dateTime":"2026-06-10T09:00:00.0000000"},"end":{"dateTime":"2026-06-10T10:00:00.0000000"},"onlineMeeting":{"joinUrl":"https://teams.live.com/meet/1"},"location":{"displayName":"Room"}},
				{"id":"2","isCancelled":true,"start":{"dateTime":"2026-06-10T09:00:00.0000000"},"end":{"dateTime":"2026-06-10T10:00:00.0000000"}}],"@odata.nextLink":%q}`, base+"/v1.0/me/calendars/A=/calendarView?page=2")
		default:
			fmt.Fprint(w, `{"value":[{"id":"3","subject":"Holiday","isAllDay":true,"onlineMeeting":null,"start":{"dateTime":"2026-06-11T00:00:00.0000000"},"end":{"dateTime":"2026-06-12T00:00:00.0000000"}},
				{"id":"4","responseStatus":{"response":"declined"},"start":{"dateTime":"2026-06-10T09:00:00.0000000"},"end":{"dateTime":"2026-06-10T10:00:00.0000000"}}]}`)
		}
	})
	base = srv.URL
	g, err := NewGraph(http.DefaultTransport, srv.URL)
	require.NoError(t, err)
	cals, err := g.Calendars(context.Background(), "tok")
	require.NoError(t, err)
	require.Equal(t, []Calendar{{ID: "A=", Name: "Calendar"}}, cals)
	evs, err := g.Events(context.Background(), "tok", cals[0], at("2026-06-01T00:00:00Z"), at("2026-07-01T00:00:00Z"))
	require.NoError(t, err)
	require.Len(t, evs, 2)
	assert.Equal(t, Event{ID: "1", Title: "Review", Location: "Room", JoinURL: "https://teams.live.com/meet/1", WebURL: "https://outlook.live.com/x",
		Start: at("2026-06-10T09:00:00Z"), End: at("2026-06-10T10:00:00Z")}, evs[0])
	assert.True(t, evs[1].AllDay)
}

// A token never follows an address in an answer to another host.
func TestReadersStayOnTheirHost(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("the other host was asked") }))
	defer other.Close()
	next := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"value":[],"@odata.nextLink":%q}`, other.URL)
	})
	g, err := NewGraph(http.DefaultTransport, next.URL)
	require.NoError(t, err)
	_, err = g.Calendars(context.Background(), "tok")
	assert.Error(t, err)

	home := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, davHead, propstat("/", "<C:calendar-home-set><D:href>"+other.URL+"/</D:href></C:calendar-home-set>"), "</D:multistatus>")
	})
	moved := serve(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	})
	for _, u := range []string{home.URL, moved.URL} {
		c, err := NewGoogle(http.DefaultTransport, u, "me@example.com")
		require.NoError(t, err)
		_, err = c.Calendars(context.Background(), "tok")
		assert.Error(t, err)
	}
}

func TestReaderErrors(t *testing.T) {
	for _, c := range []struct {
		code int
		body string
		want error
	}{{401, "", ErrAuth}, {403, "", ErrDenied}, {403, `{"reason":"rateLimitExceeded"}`, ErrBusy}, {429, "", ErrBusy}, {503, "", ErrBusy}} {
		srv := serve(t, func(w http.ResponseWriter, _ *http.Request) { http.Error(w, c.body, c.code) })
		g, err := NewGraph(http.DefaultTransport, srv.URL)
		require.NoError(t, err)
		_, err = g.Calendars(context.Background(), "tok")
		assert.ErrorIs(t, err, c.want, c.code)
	}
}
