package calendars

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// GoogleURL is Google's CalDAV server.
const GoogleURL = "https://apidata.googleusercontent.com"

// google reads Google Calendar over CalDAV (RFC 4791).
type google struct {
	hc    *http.Client
	base  *url.URL
	email string
}

// NewGoogle reads email's Google calendars from base (GoogleURL).
func NewGoogle(rt http.RoundTripper, base, email string) (Reader, error) {
	u, err := url.Parse(base)
	if err != nil {
		return nil, err
	}
	return &google{hc: newHTTP(rt), base: u, email: email}, nil
}

const (
	homeQuery = `<?xml version="1.0" encoding="utf-8"?>
<d:propfind xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav"><d:prop><c:calendar-home-set/></d:prop></d:propfind>`
	listQuery = `<?xml version="1.0" encoding="utf-8"?>
<d:propfind xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav" xmlns:cs="http://calendarserver.org/ns/" xmlns:a="http://apple.com/ns/ical/"><d:prop><d:resourcetype/><d:displayname/><c:supported-calendar-component-set/><cs:getctag/><a:calendar-color/></d:prop></d:propfind>`
	eventsQuery = `<?xml version="1.0" encoding="utf-8"?>
<c:calendar-query xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav"><d:prop><c:calendar-data/></d:prop><c:filter><c:comp-filter name="VCALENDAR"><c:comp-filter name="VEVENT"><c:time-range start="%s" end="%s"/></c:comp-filter></c:comp-filter></c:filter></c:calendar-query>`
	utcLayout = "20060102T150405Z"
)

type davResponse struct {
	Href      string `xml:"DAV: href"`
	PropStats []struct {
		Status string `xml:"DAV: status"`
		Prop   struct {
			Name  string `xml:"DAV: displayname"`
			Color string `xml:"http://apple.com/ns/ical/ calendar-color"`
			CTag  string `xml:"http://calendarserver.org/ns/ getctag"`
			Data  string `xml:"urn:ietf:params:xml:ns:caldav calendar-data"`
			Home  struct {
				Href string `xml:"DAV: href"`
			} `xml:"urn:ietf:params:xml:ns:caldav calendar-home-set"`
			Type struct {
				Calendar *struct{} `xml:"urn:ietf:params:xml:ns:caldav calendar"`
			} `xml:"DAV: resourcetype"`
			Holds []struct {
				Name string `xml:"name,attr"`
			} `xml:"urn:ietf:params:xml:ns:caldav supported-calendar-component-set>comp"`
		} `xml:"DAV: prop"`
	} `xml:"DAV: propstat"`
}

func (g *google) dav(ctx context.Context, method string, u *url.URL, depth, token, body string) ([]davResponse, error) {
	data, err := send(ctx, g.hc, method, u, token, body, map[string]string{"Content-Type": "application/xml; charset=utf-8", "Depth": depth})
	if err != nil {
		return nil, err
	}
	var ms struct {
		XMLName   xml.Name      `xml:"DAV: multistatus"`
		Responses []davResponse `xml:"DAV: response"`
	}
	if err := xml.Unmarshal(data, &ms); err != nil {
		return nil, fmt.Errorf("calendar: unreadable response: %w", err)
	}
	return ms.Responses, nil
}

// found reports whether a propstat's status line is a 200.
func found(status string) bool {
	f := strings.Fields(status)
	return len(f) > 1 && f[1] == "200"
}

func (g *google) Calendars(ctx context.Context, token string) ([]Calendar, error) {
	home, err := g.home(ctx, token)
	if err != nil {
		return nil, err
	}
	rs, err := g.dav(ctx, "PROPFIND", home, "1", token, listQuery)
	if err != nil {
		return nil, err
	}
	var out []Calendar
	for _, r := range rs {
		for _, ps := range r.PropStats {
			p := ps.Prop
			if !found(ps.Status) || p.Type.Calendar == nil {
				continue
			}
			events := len(p.Holds) == 0
			for _, h := range p.Holds {
				events = events || strings.EqualFold(h.Name, "VEVENT")
			}
			u, err := sameHost(home, r.Href)
			if err != nil {
				return nil, err
			}
			if events {
				out = append(out, Calendar{ID: u.EscapedPath(), Name: clip(p.Name), Color: color(p.Color), Version: strings.TrimSpace(p.CTag)})
			}
		}
	}
	return out, nil
}

// home is the address the account's calendars are listed at.
func (g *google) home(ctx context.Context, token string) (*url.URL, error) {
	principal := g.base.JoinPath("caldav", "v2", url.PathEscape(g.email), "user")
	rs, err := g.dav(ctx, "PROPFIND", principal, "0", token, homeQuery)
	if err != nil {
		return nil, err
	}
	for _, r := range rs {
		for _, ps := range r.PropStats {
			if found(ps.Status) && strings.TrimSpace(ps.Prop.Home.Href) != "" {
				return sameHost(g.base, ps.Prop.Home.Href)
			}
		}
	}
	return nil, errors.New("calendar: the server names no calendars")
}

func (g *google) Events(ctx context.Context, token string, cal Calendar, from, to time.Time) ([]Event, error) {
	u, err := sameHost(g.base, cal.ID)
	if err != nil {
		return nil, err
	}
	rs, err := g.dav(ctx, "REPORT", u, "1", token, fmt.Sprintf(eventsQuery, from.UTC().Format(utcLayout), to.UTC().Format(utcLayout)))
	if err != nil {
		return nil, err
	}
	var out []Event
	bad := 0
	for _, r := range rs {
		for _, ps := range r.PropStats {
			if !found(ps.Status) || strings.TrimSpace(ps.Prop.Data) == "" {
				continue
			}
			evs, err := expand(ps.Prop.Data, g.email, from, to)
			if err != nil { // one event no program can read does not hide the others
				bad++
				continue
			}
			for _, ev := range evs {
				ev.WebURL = g.dayURL(ev)
				out = append(out, ev)
			}
		}
		if len(out) > maxEvents {
			return nil, errors.New("calendar: too many events")
		}
	}
	if bad > 0 {
		slog.Warn("calendar events could not be read", "count", bad)
	}
	return out, nil
}

// dayURL opens the event's day in Google Calendar as this account: CalDAV
// gives no address of the event itself.
func (g *google) dayURL(ev Event) string {
	at := ev.Start
	if !ev.AllDay {
		at = at.Local()
	}
	return at.Format("https://calendar.google.com/calendar/r/day/2006/1/2") + "?" + url.Values{"authuser": {g.email}}.Encode()
}
