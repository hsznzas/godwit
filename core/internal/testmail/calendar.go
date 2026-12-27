package testmail

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// CalendarEvent is an event of a fake Outlook calendar.
type CalendarEvent struct {
	ID, Title, JoinURL string
	Start, End         time.Time
	AllDay             bool
}

// Calendars is a fake of Microsoft Graph's calendars, read only.
type Calendars struct {
	mu     sync.Mutex
	srv    *httptest.Server
	valid  func(token string) bool
	names  []string // calendars, whose names are their ids
	events map[string][]CalendarEvent
	fail   map[string]int // by calendar ("" the list): the status its requests get
	gate   chan struct{}
	asked  int
}

// StartCalendars serves no calendar, to every token valid accepts.
func StartCalendars(t testing.TB, valid func(token string) bool) *Calendars {
	c := &Calendars{valid: valid, events: map[string][]CalendarEvent{}, fail: map[string]int{}}
	c.srv = httptest.NewServer(http.HandlerFunc(c.serve))
	t.Cleanup(c.srv.Close)
	return c
}

func (c *Calendars) URL() string { return c.srv.URL }

// Put adds a calendar or replaces its events.
func (c *Calendars) Put(name string, evs ...CalendarEvent) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.events[name]; !ok {
		c.names = append(c.names, name)
	}
	c.events[name] = evs
}

// Remove takes a calendar away.
func (c *Calendars) Remove(name string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.events, name)
	names := []string{}
	for _, n := range c.names {
		if n != name {
			names = append(names, n)
		}
	}
	c.names = names
}

// Fail answers name's requests ("" the list's) with status; 0 ends that.
func (c *Calendars) Fail(name string, status int) { c.mu.Lock(); c.fail[name] = status; c.mu.Unlock() }

// Hold keeps every request waiting until the returned func is called.
func (c *Calendars) Hold() (release func()) {
	gate := make(chan struct{})
	c.mu.Lock()
	c.gate = gate
	c.mu.Unlock()
	return func() { c.mu.Lock(); c.gate = nil; c.mu.Unlock(); close(gate) }
}

// Asked is how many requests came.
func (c *Calendars) Asked() int { c.mu.Lock(); defer c.mu.Unlock(); return c.asked }

func (c *Calendars) serve(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	c.asked++
	gate := c.gate
	c.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-r.Context().Done():
			return
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.valid(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")) {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	name, _ := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/v1.0/me/calendars"), "/calendarView")
	name = strings.TrimPrefix(name, "/")
	if st := c.fail[name]; st != 0 {
		w.WriteHeader(st)
		return
	}
	value := []map[string]any{}
	if name == "" {
		for _, n := range c.names {
			value = append(value, map[string]any{"id": n, "name": n, "hexColor": "#0078d4"})
		}
	}
	for _, e := range c.events[name] {
		stamp := func(t time.Time) map[string]string {
			return map[string]string{"dateTime": t.UTC().Format("2006-01-02T15:04:05.0000000")}
		}
		value = append(value, map[string]any{"id": e.ID, "subject": e.Title, "isAllDay": e.AllDay, "start": stamp(e.Start), "end": stamp(e.End),
			"onlineMeeting": map[string]string{"joinUrl": e.JoinURL}})
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"value": value})
}
