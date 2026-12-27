package calendars

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// GraphURL is Microsoft Graph.
const GraphURL = "https://graph.microsoft.com"

const (
	graphPage     = "500"
	maxGraphPages = 100
	graphTime     = "2006-01-02T15:04:05.9999999"
)

// graph reads Outlook's calendars over Microsoft Graph, which expands series.
type graph struct {
	hc   *http.Client
	base *url.URL
}

// NewGraph reads the signed-in account's Outlook calendars from base (GraphURL).
func NewGraph(rt http.RoundTripper, base string) (Reader, error) {
	u, err := url.Parse(base)
	if err != nil {
		return nil, err
	}
	return &graph{hc: newHTTP(rt), base: u}, nil
}

// pages reads a list and every page after it.
func pages[T any](ctx context.Context, g *graph, u *url.URL, token string, each func(T)) error {
	for range maxGraphPages {
		data, err := send(ctx, g.hc, http.MethodGet, u, token, "", map[string]string{"Accept": "application/json", "Prefer": `outlook.timezone="UTC"`})
		if err != nil {
			return err
		}
		var page struct {
			Value []T    `json:"value"`
			Next  string `json:"@odata.nextLink"`
		}
		if err := json.Unmarshal(data, &page); err != nil {
			return fmt.Errorf("calendar: unreadable response: %w", err)
		}
		for _, v := range page.Value {
			each(v)
		}
		if page.Next == "" {
			return nil
		}
		if u, err = sameHost(g.base, page.Next); err != nil {
			return err
		}
	}
	return errors.New("calendar: too many pages")
}

func (g *graph) Calendars(ctx context.Context, token string) ([]Calendar, error) {
	u := g.base.JoinPath("v1.0", "me", "calendars")
	u.RawQuery = url.Values{"$top": {"100"}, "$select": {"id,name,hexColor"}}.Encode()
	var out []Calendar
	err := pages(ctx, g, u, token, func(c struct{ ID, Name, HexColor string }) {
		out = append(out, Calendar{ID: c.ID, Name: clip(c.Name), Color: color(c.HexColor)})
	})
	return out, err
}

type graphEvent struct {
	ID, Subject, WebLink  string
	Start, End            struct{ DateTime string }
	Location              struct{ DisplayName string }
	OnlineMeeting         struct{ JoinURL string }
	ResponseStatus        struct{ Response string }
	IsAllDay, IsCancelled bool
}

func (g *graph) Events(ctx context.Context, token string, cal Calendar, from, to time.Time) ([]Event, error) {
	u := g.base.JoinPath("v1.0", "me", "calendars", url.PathEscape(cal.ID), "calendarView")
	u.RawQuery = url.Values{
		"startDateTime": {from.UTC().Format(time.RFC3339)}, "endDateTime": {to.UTC().Format(time.RFC3339)}, "$top": {graphPage},
		"$select": {"id,subject,webLink,start,end,location,onlineMeeting,responseStatus,isAllDay,isCancelled"},
	}.Encode()
	var out []Event
	var bad error
	err := pages(ctx, g, u, token, func(e graphEvent) {
		ev, err := e.event()
		switch {
		case err != nil:
			bad = err
		case !e.IsCancelled && !strings.EqualFold(e.ResponseStatus.Response, "declined") && touches(ev.Start, ev.End, from, to):
			out = append(out, ev)
		}
	})
	switch {
	case err != nil:
		return nil, err
	case bad != nil:
		return nil, bad
	case len(out) > maxEvents:
		return nil, errors.New("calendar: too many events")
	}
	return out, nil
}

// event reads e's times, asked for in UTC; an all-day event's are its days at
// midnight whatever the zone asked for.
func (e graphEvent) event() (Event, error) {
	start, err := time.Parse(graphTime, e.Start.DateTime)
	if err != nil {
		return Event{}, fmt.Errorf("calendar: bad start: %w", err)
	}
	end, err := time.Parse(graphTime, e.End.DateTime)
	if err != nil {
		return Event{}, fmt.Errorf("calendar: bad end: %w", err)
	}
	return Event{
		ID: e.ID, Title: clip(e.Subject), Location: clip(e.Location.DisplayName), JoinURL: webURL(e.OnlineMeeting.JoinURL), WebURL: webURL(e.WebLink),
		Start: start, End: end, AllDay: e.IsAllDay,
	}, nil
}
