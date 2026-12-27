package calendars

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func at(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

// object wraps the lines in a VCALENDAR, one VEVENT per argument.
func object(head string, events ...string) string {
	var b strings.Builder
	b.WriteString("BEGIN:VCALENDAR\nVERSION:2.0\nPRODID:-//test//EN\n" + head)
	for _, e := range events {
		b.WriteString("BEGIN:VEVENT\nUID:u1\nDTSTAMP:20260101T000000Z\n" + e + "\nEND:VEVENT\n")
	}
	b.WriteString("END:VCALENDAR\n")
	return strings.ReplaceAll(b.String(), "\n", "\r\n")
}

// starts are the occurrences' starts in UTC, in order.
func starts(t *testing.T, data string, from, to string) []string {
	t.Helper()
	evs, err := expand(data, "me@example.com", at(from), at(to))
	require.NoError(t, err)
	out := []string{}
	for _, e := range evs {
		out = append(out, e.Start.UTC().Format(time.RFC3339))
	}
	slices.Sort(out)
	return out
}

func TestExpandKeepsLocalTimeAcrossClockChange(t *testing.T) {
	got := starts(t, object("", "DTSTART;TZID=Europe/Berlin:20260320T090000\nDTEND;TZID=Europe/Berlin:20260320T100000\nRRULE:FREQ=WEEKLY"),
		"2026-03-20T00:00:00Z", "2026-04-05T00:00:00Z")
	assert.Equal(t, []string{"2026-03-20T08:00:00Z", "2026-03-27T08:00:00Z", "2026-04-03T07:00:00Z"}, got)
}

func TestExpandMovedCancelledAndSkippedOccurrences(t *testing.T) {
	data := object("",
		"DTSTART:20260601T100000Z\nDTEND:20260601T110000Z\nRRULE:FREQ=DAILY;COUNT=6\nEXDATE:20260602T100000Z\nSUMMARY:Standup",
		"RECURRENCE-ID:20260603T100000Z\nDTSTART:20260603T150000Z\nDTEND:20260603T160000Z\nSUMMARY:Moved",
		"RECURRENCE-ID:20260604T100000Z\nDTSTART:20260604T100000Z\nDTEND:20260604T110000Z\nSTATUS:CANCELLED")
	assert.Equal(t, []string{"2026-06-01T10:00:00Z", "2026-06-03T15:00:00Z", "2026-06-05T10:00:00Z", "2026-06-06T10:00:00Z"},
		starts(t, data, "2026-06-01T00:00:00Z", "2026-07-01T00:00:00Z"))
}

func TestExpandTakesASeriesTheServerExpanded(t *testing.T) {
	data := object("",
		"RECURRENCE-ID:20260601T100000Z\nDTSTART:20260601T100000Z\nDTEND:20260601T110000Z",
		"RECURRENCE-ID:20260608T100000Z\nDTSTART:20260608T100000Z\nDTEND:20260608T110000Z")
	assert.Len(t, starts(t, data, "2026-06-01T00:00:00Z", "2026-07-01T00:00:00Z"), 2)
}

func TestExpandAllDay(t *testing.T) {
	evs, err := expand(object("", "DTSTART;VALUE=DATE:20260610\nDTEND;VALUE=DATE:20260612\nSUMMARY:Trip"), "", at("2026-06-11T00:00:00Z"), at("2026-06-12T00:00:00Z"))
	require.NoError(t, err)
	require.Len(t, evs, 1)
	assert.True(t, evs[0].AllDay)
	assert.Equal(t, at("2026-06-10T00:00:00Z"), evs[0].Start)
	assert.Equal(t, at("2026-06-12T00:00:00Z"), evs[0].End)
	// It ends the day before its DTEND.
	assert.Empty(t, starts(t, object("", "DTSTART;VALUE=DATE:20260610\nDTEND;VALUE=DATE:20260612"), "2026-06-12T00:00:00Z", "2026-06-13T00:00:00Z"))
	// With no end it is one day.
	evs, err = expand(object("", "DTSTART;VALUE=DATE:20260610"), "", at("2026-06-01T00:00:00Z"), at("2026-07-01T00:00:00Z"))
	require.NoError(t, err)
	assert.Equal(t, day, evs[0].End.Sub(evs[0].Start))
}

func TestExpandZones(t *testing.T) {
	zone := "BEGIN:VTIMEZONE\nTZID:Arab Standard Time\nBEGIN:STANDARD\nDTSTART:16010101T000000\nTZOFFSETFROM:+0300\nTZOFFSETTO:+0300\nEND:STANDARD\nEND:VTIMEZONE\n"
	ev := "DTSTART;TZID=Arab Standard Time:20260610T120000\nDURATION:PT30M"
	assert.Equal(t, []string{"2026-06-10T09:00:00Z"}, starts(t, object(zone, ev), "2026-06-01T00:00:00Z", "2026-07-01T00:00:00Z"))
	_, err := expand(object("", ev), "", at("2026-06-01T00:00:00Z"), at("2026-07-01T00:00:00Z"))
	assert.ErrorContains(t, err, "unknown time zone")
}

func TestExpandLeavesOutDeclined(t *testing.T) {
	ev := "DTSTART:20260610T120000Z\nDTEND:20260610T130000Z\nATTENDEE;PARTSTAT=%:mailto:Me@example.com\nATTENDEE;PARTSTAT=DECLINED:mailto:bob@example.com"
	in := func(state string) []string {
		return starts(t, object("", strings.Replace(ev, "%", state, 1)), "2026-06-01T00:00:00Z", "2026-07-01T00:00:00Z")
	}
	assert.Empty(t, in("DECLINED"))
	assert.Len(t, in("ACCEPTED"), 1)
}

func TestExpandMeetingAddress(t *testing.T) {
	for lines, want := range map[string]string{
		"X-GOOGLE-CONFERENCE:https://meet.google.com/abc-defg-hij":    "https://meet.google.com/abc-defg-hij",
		"DESCRIPTION:Join: https://us02web.zoom.us/j/123?pwd=x\\nBye": "https://us02web.zoom.us/j/123?pwd=x",
		"LOCATION:javascript:alert(1)":                                "",
		"DESCRIPTION:see https://evil.example/zoom.us/j/1":            "",
	} {
		evs, err := expand(object("", "DTSTART:20260610T120000Z\n"+lines), "", at("2026-06-01T00:00:00Z"), at("2026-07-01T00:00:00Z"))
		require.NoError(t, err, lines)
		require.Len(t, evs, 1, lines)
		assert.Equal(t, want, evs[0].JoinURL, lines)
	}
}

// A rule made to keep a program busy ends at once.
func TestExpandHostileRules(t *testing.T) {
	begun := time.Now()
	for _, rule := range []string{"FREQ=SECONDLY", "FREQ=MINUTELY;INTERVAL=1", "FREQ=NEVER"} {
		_, err := expand(object("", "DTSTART:19700101T000000Z\nRRULE:"+rule), "", at("2026-06-01T00:00:00Z"), at("2026-07-01T00:00:00Z"))
		assert.Error(t, err, rule)
	}
	assert.Empty(t, starts(t, object("", "DTSTART:19700101T000000Z\nRRULE:FREQ=DAILY;BYMONTH=2;BYMONTHDAY=30"), "2026-06-01T00:00:00Z", "2026-07-01T00:00:00Z"))
	assert.Less(t, time.Since(begun), 5*time.Second)
	for _, junk := range []string{"", "BEGIN:VCALENDAR", object("", "SUMMARY:no start"), object("", "DTSTART:junk")} {
		_, err := expand(junk, "", at("2026-06-01T00:00:00Z"), at("2026-07-01T00:00:00Z"))
		assert.Error(t, err, junk)
	}
}

// A repeat rule is whatever an invitation says: one that repeats within the
// day, or that the library cannot take, is an error and never a crash.
func TestHostileRepeatRules(t *testing.T) {
	list := func(n int) string {
		var s []string
		for i := range n {
			s = append(s, strconv.Itoa(i))
		}
		return strings.Join(s, ",")
	}
	for _, rule := range []string{
		"FREQ=YEARLY;BYEASTER=1000",
		"FREQ=DAILY;BYHOUR=" + list(24) + ";BYMINUTE=" + list(60),
		"FREQ=DAILY;BYSECOND=" + list(60),
		"FREQ=DAILY;INTERVAL=-1",
		"FREQ=SECONDLY",
	} {
		_, err := expand(object("", "DTSTART:20260101T090000Z\nDTEND:20260101T100000Z\nRRULE:"+rule), "me@example.com",
			at("2026-01-01T00:00:00Z"), at("2027-01-01T00:00:00Z"))
		assert.Error(t, err, rule)
	}
}
