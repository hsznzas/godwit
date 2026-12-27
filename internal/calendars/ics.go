package calendars

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/emersion/go-ical"
	"github.com/teambition/rrule-go"
)

const (
	dateLayout  = "20060102"
	localLayout = "20060102T150405"
	propMeet    = "X-GOOGLE-CONFERENCE"
	day         = 24 * time.Hour
)

// meetingURL finds a video call's address in an event's place or notes.
var meetingURL = regexp.MustCompile(`https://(?:[\w-]+\.)*(?:meet\.google\.com/|zoom\.us/[a-z]+/|teams\.microsoft\.com/(?:l/meetup-join|meet)/|teams\.live\.com/meet/|webex\.com/)[^\s<>"')\]\\]*`)

// parsed is a VEVENT read: a series' master when rule or dates are set, or
// with replaces one occurrence of it that was changed.
type parsed struct {
	Event
	uid       string
	rule      string
	dates     []time.Time // RDATE
	skipped   []time.Time // EXDATE
	replaces  time.Time   // RECURRENCE-ID
	cancelled bool
}

// expand reads one calendar object (the VEVENTs of one UID, as CalDAV keeps
// them) and returns its occurrences in [from, to). Servers that expand series
// themselves send each occurrence as its own VEVENT, which comes out the same.
// email is the account's: what it declined is left out.
func expand(data, email string, from, to time.Time) ([]Event, error) {
	cal, err := ical.NewDecoder(strings.NewReader(data)).Decode()
	if err != nil {
		return nil, err
	}
	zones := zonesOf(cal)
	var masters, changed []parsed
	for _, c := range cal.Children {
		if c.Name != ical.CompEvent {
			continue
		}
		p, err := parseEvent(c, zones, email)
		if err != nil {
			return nil, err
		}
		if p.replaces.IsZero() {
			masters = append(masters, p)
		} else {
			changed = append(changed, p)
		}
	}
	replaced := map[string]bool{}
	for _, p := range changed {
		replaced[occurrenceKey(p.uid, p.replaces)] = true
	}
	var out []Event
	for _, m := range masters {
		starts, err := occurrences(m, from, to)
		if err != nil {
			return nil, err
		}
		for _, at := range starts {
			if m.cancelled || replaced[occurrenceKey(m.uid, at)] {
				continue
			}
			out = appendIn(out, occurrence(m, at, at), from, to)
		}
	}
	for _, p := range changed {
		if !p.cancelled {
			out = appendIn(out, occurrence(p, p.Start, p.replaces), from, to)
		}
	}
	return out, nil
}

func occurrenceKey(uid string, at time.Time) string {
	return uid + "/" + strconv.FormatInt(at.Unix(), 10)
}

// occurrence is p at start; original is when its series put it, which names it.
func occurrence(p parsed, start, original time.Time) Event {
	ev := p.Event
	ev.ID, ev.Start, ev.End = occurrenceKey(p.uid, original), start, start.Add(p.End.Sub(p.Start))
	return ev
}

func appendIn(out []Event, ev Event, from, to time.Time) []Event {
	if touches(ev.Start, ev.End, from, to) {
		return append(out, ev)
	}
	return out
}

// occurrences are when p starts, near enough to [from, to) to touch it.
// A rule comes from whoever sent the invitation, so it is bounded to one start
// a day, and one the library panics on is an error like any it cannot read.
func occurrences(p parsed, from, to time.Time) (starts []time.Time, err error) {
	defer func() {
		if r := recover(); r != nil {
			starts, err = nil, fmt.Errorf("calendar: bad repeat rule: %v", r)
		}
	}()
	if p.rule == "" && len(p.dates) == 0 {
		return []time.Time{p.Start}, nil
	}
	set := rrule.Set{}
	set.DTStart(p.Start)
	if p.rule == "" {
		set.RDate(p.Start)
	} else {
		opt, err := rrule.StrToROptionInLocation(p.rule, p.Start.Location())
		if err != nil {
			return nil, fmt.Errorf("calendar: bad repeat rule: %w", err)
		}
		// No calendar repeats by the hour; such a rule would only run for ever.
		if opt.Freq > rrule.DAILY || len(opt.Byhour) > 1 || len(opt.Byminute) > 1 || len(opt.Bysecond) > 1 {
			return nil, errors.New("calendar: repeats more often than daily")
		}
		if opt.Interval < 0 || len(opt.Byeaster) > 0 { // BYEASTER is the library's own, in no calendar
			return nil, errors.New("calendar: bad repeat rule")
		}
		opt.Dtstart = p.Start
		if opt.Until.IsZero() || opt.Until.After(to) {
			opt.Until = to // ends the search of a rule that never matches
		}
		r, err := rrule.NewRRule(*opt)
		if err != nil {
			return nil, fmt.Errorf("calendar: bad repeat rule: %w", err)
		}
		set.RRule(r)
	}
	for _, at := range p.dates {
		set.RDate(at)
	}
	for _, at := range p.skipped {
		set.ExDate(at)
	}
	return set.Between(from.Add(-p.End.Sub(p.Start)), to, true), nil
}

func parseEvent(c *ical.Component, zones map[string]*time.Location, email string) (parsed, error) {
	text := func(name string) string {
		if p := c.Props.Get(name); p != nil {
			if s, err := p.Text(); err == nil {
				return s
			}
			return p.Value
		}
		return ""
	}
	p := parsed{uid: text(ical.PropUID), cancelled: strings.EqualFold(text(ical.PropStatus), "CANCELLED") || declined(c, email)}
	start := c.Props.Get(ical.PropDateTimeStart)
	if start == nil {
		return p, errors.New("calendar: event with no start")
	}
	var err error
	if p.Start, p.AllDay, err = readTime(start.Value, start.Params, zones); err != nil {
		return p, err
	}
	if p.End, err = endOf(c, p.Start, p.AllDay, zones); err != nil {
		return p, err
	}
	if r := c.Props.Get(ical.PropRecurrenceRule); r != nil {
		p.rule = r.Value
	}
	if r := c.Props.Get(ical.PropRecurrenceID); r != nil {
		if p.replaces, _, err = readTime(r.Value, r.Params, zones); err != nil {
			return p, err
		}
	}
	if p.dates, err = readTimes(c.Props[ical.PropRecurrenceDates], zones); err != nil {
		return p, err
	}
	if p.skipped, err = readTimes(c.Props[ical.PropExceptionDates], zones); err != nil {
		return p, err
	}
	place := text(ical.PropLocation)
	p.Title, p.Location = clip(text(ical.PropSummary)), clip(place)
	p.JoinURL = webURL(text(propMeet))
	for _, s := range []string{place, text(ical.PropDescription)} {
		if p.JoinURL == "" {
			p.JoinURL = webURL(meetingURL.FindString(s))
		}
	}
	return p, nil
}

// declined reports whether email said no to the event.
func declined(c *ical.Component, email string) bool {
	for _, a := range c.Props[ical.PropAttendee] {
		if addr := strings.TrimSpace(a.Value); len(addr) > 7 && strings.EqualFold(addr[:7], "mailto:") &&
			strings.EqualFold(addr[7:], email) {
			return strings.EqualFold(a.Params.Get(ical.ParamParticipationStatus), "DECLINED")
		}
	}
	return false
}

// endOf is DTEND, or the start and DURATION; with neither, a day for an
// all-day event and the start for another (RFC 5545, 3.6.1).
func endOf(c *ical.Component, start time.Time, allDay bool, zones map[string]*time.Location) (time.Time, error) {
	end := start
	if allDay {
		end = start.Add(day)
	}
	if e := c.Props.Get(ical.PropDateTimeEnd); e != nil {
		at, _, err := readTime(e.Value, e.Params, zones)
		if err != nil {
			return end, err
		}
		end = at
	} else if d := c.Props.Get(ical.PropDuration); d != nil {
		n, err := d.Duration()
		if err != nil {
			return end, err
		}
		end = start.Add(n)
	}
	if end.Before(start) {
		return start, nil
	}
	return end, nil
}

func readTimes(props []ical.Prop, zones map[string]*time.Location) ([]time.Time, error) {
	var out []time.Time
	for _, p := range props {
		for v := range strings.SplitSeq(p.Value, ",") {
			start, _, _ := strings.Cut(v, "/") // a PERIOD: only its start counts
			at, _, err := readTime(start, p.Params, zones)
			if err != nil {
				return nil, err
			}
			out = append(out, at)
		}
	}
	return out, nil
}

// readTime reads a DATE or a DATE-TIME. A date is midnight UTC (see Event);
// a time with no zone is this computer's, as RFC 5545 has it follow the reader.
func readTime(v string, params ical.Params, zones map[string]*time.Location) (at time.Time, date bool, err error) {
	v = strings.TrimSpace(v)
	if len(v) == len(dateLayout) {
		at, err = time.Parse(dateLayout, v)
		return at, true, err
	}
	if utc, ok := strings.CutSuffix(v, "Z"); ok {
		at, err = time.Parse(localLayout, utc)
		return at, false, err
	}
	loc := time.Local
	if id := params.Get(ical.ParamTimezoneID); id != "" {
		if loc = zones[id]; loc == nil {
			if loc, err = loadZone(id); err != nil {
				return at, false, fmt.Errorf("calendar: unknown time zone %q", id)
			}
		}
	}
	at, err = time.ParseInLocation(localLayout, v, loc)
	return at, false, err
}

// loadZone is time.LoadLocation without its "" and "Local".
func loadZone(id string) (*time.Location, error) {
	if id == "" || id == "Local" {
		return nil, errors.New("no zone")
	}
	return time.LoadLocation(strings.TrimPrefix(id, "/"))
}

// zonesOf maps the object's own zone names that are no IANA name (Outlook's
// "Arab Standard Time") to a zone: the IANA one they name, else their standard
// offset, which is right but for summer time.
func zonesOf(cal *ical.Calendar) map[string]*time.Location {
	out := map[string]*time.Location{}
	for _, c := range cal.Children {
		id := c.Props.Get(ical.PropTimezoneID)
		if c.Name != ical.CompTimezone || id == nil {
			continue
		}
		if _, err := loadZone(id.Value); err == nil {
			continue
		}
		if p := c.Props.Get("X-LIC-LOCATION"); p != nil {
			if loc, err := loadZone(p.Value); err == nil {
				out[id.Value] = loc
				continue
			}
		}
		for _, sub := range c.Children {
			if off := sub.Props.Get(ical.PropTimezoneOffsetTo); off != nil && sub.Name == ical.CompTimezoneStandard {
				if t, err := time.Parse("-0700", off.Value); err == nil {
					_, sec := t.Zone()
					out[id.Value] = time.FixedZone(id.Value, sec)
				}
			}
		}
	}
	return out
}
