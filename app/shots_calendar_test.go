package app

import (
	"fmt"
	"time"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/internal/live"
)

// shotCalendar fills the calendar page with a month of two accounts' events.
func shotCalendar(s *shotEnv) {
	p := s.app.calendar()
	p.links = []core.CalendarAccount{
		{Account: s.you.ID, Status: "ok", Calendars: []core.Calendar{{ID: 1, Name: "Personal", Color: "#0b8043", Shown: true}, {ID: 2, Name: "Holidays", Color: "#f09300"}}},
		{Account: s.work.ID, Status: "ok", Calendars: []core.Calendar{{ID: 3, Name: "Work", Color: "#3f51b5", Shown: true}}},
	}
	today := p.today()
	utc := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.UTC)
	add := func(account, calendar int64, day, hour int, title, place, join string) {
		at := today.AddDate(0, 0, day).Add(time.Duration(hour) * time.Hour)
		p.events = append(p.events, core.CalendarEvent{ID: fmt.Sprint(len(p.events)), Account: account, Calendar: calendar, Title: title, Location: place, JoinURL: join, Start: at, End: at.Add(time.Hour), WebURL: "https://calendar.example.com"})
	}
	for d := -14; d < 21; d += 7 {
		add(s.work.ID, 3, d, 9, "Weekly planning", "", "https://meet.example.com/a")
		add(s.work.ID, 3, d+2, 14, "Design review", "Room 4", "")
	}
	add(s.you.ID, 1, 0, 11, "Dentist", "12 King Street", "")
	add(s.you.ID, 1, 0, 13, "Lunch with Lena", "", "")
	add(s.you.ID, 1, 0, 18, "Football practice for the children and dinner afterwards", "", "")
	p.events = append(p.events, core.CalendarEvent{ID: "trip", Account: s.you.ID, Calendar: 1, Title: "Family trip", AllDay: true, Start: utc.AddDate(0, 0, 3), End: utc.AddDate(0, 0, 6)})
	live.Bump()
}
