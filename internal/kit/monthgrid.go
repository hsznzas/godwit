package kit

import (
	"strconv"
	"time"

	"github.com/egoist/mygo/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/internal/theme"
)

// MonthEntry is a line in a day of a MonthGrid: Time is "" for one of the
// whole day, which is filled.
type MonthEntry struct {
	Text, Time string
	Color      theme.LabelColor
}

// MonthGridOpts are a MonthGrid's: Month is any time in it, whose zone the
// days are in; Label names the grid.
type MonthGridOpts struct {
	Month, Today, Chosen time.Time
	Locale, Label        string
	Entries              func(day time.Time) []MonthEntry
	OnChoose             func(day time.Time)
}

const (
	monthWeeks   = 6
	monthEntries = 3 // the lines a day shows, the last of more being their number
)

// WeekStart is the day weeks start on: the region's, or the language's when
// the region is unknown.
func WeekStart(locale string) time.Weekday {
	region := ui.Current().Region().Peek()
	if region.HourCycle != 12 && region.HourCycle != 24 {
		region = i18n.RegionFor(locale)
	}
	return region.FirstWeekday
}

// MonthDays are the first day a MonthGrid of month shows and the day after
// its last.
func MonthDays(month time.Time, first time.Weekday) (from, to time.Time) {
	y, m, _ := month.Date()
	start := time.Date(y, m, 1, 0, 0, 0, 0, month.Location())
	from = start.AddDate(0, 0, -((int(start.Weekday()) - int(first) + 7) % 7))
	return from, from.AddDate(0, 0, 7*monthWeeks)
}

// MonthGrid is a month as large as the room it is given: the weekdays over
// six weeks of days, each with its number and first entries.
func MonthGrid(o MonthGridOpts) ui.Element {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	first := WeekStart(o.Locale)
	from, _ := MonthDays(o.Month, first)
	names := i18n.Weekdays(o.Locale, i18n.Short, true)
	return ui.Column().Style(s.Grow(1), s.MinHeight(0)).Role(ui.RoleTable).Label(o.Label).Children(func() {
		ui.Row().Style(s.NoShrink(true), s.Padding(0, 0, th.Space(1), 0)).Children(func() {
			for i := range 7 {
				Text(names[(int(first)+i)%7], t.Text.Xs).Style(s.Grow(1), s.Basis(0), s.PaddingX(th.Space(2)), s.TextColor(t.Muted)).Role(ui.RoleColumnHeader)
			}
		})
		for w := range monthWeeks {
			ui.Row().Style(s.Grow(1), s.Basis(0), s.MinHeight(0), s.Align(s.Stretch), s.BorderColor(t.Border), s.BorderWidth(theme.Hairline, 0, 0, 0)).Role(ui.RoleRow).Children(func() {
				for d := range 7 {
					monthDay(o, from.AddDate(0, 0, w*7+d), d > 0)
				}
			})
		}
	})
}

// monthDay is a day of the grid, a button; rule draws the line before it.
func monthDay(o MonthGridOpts, day time.Time, rule bool) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	chosen, entries := day.Equal(day0(o.Chosen)), o.Entries(day)
	name := i18n.FormatDate(o.Locale, day, i18n.DateOptions{Skeleton: "yMMMMd"})
	b := ui.ButtonBase().Label(name).Checked(chosen).
		Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Align(s.Stretch), s.Justify(s.Start), s.Overflow(s.Clip), s.Hover(s.Background(tint(t, 1))), colors(theme.MotionFast)).
		OnClick(func() { o.OnChoose(day) })
	if rule {
		b.Style(s.BorderColor(t.Border), s.BorderWidth(0, 0, 0, theme.Hairline))
	}
	if chosen {
		b.Style(s.Background(tint(t, 1.75)))
	}
	b.Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(theme.SelectedBorder), s.Padding(th.Space(1))).Children(func() {
			monthNumber(o, day)
			shown := entries
			if len(shown) > monthEntries {
				shown = shown[:monthEntries-1]
			}
			for _, e := range shown {
				monthLine(e)
			}
			if n := len(entries) - len(shown); n > 0 {
				Text("+"+strconv.Itoa(n), t.Text.Xs).Style(s.TextColor(t.Muted), s.PaddingX(th.Space(1)))
			}
		})
	})
}

// monthNumber is a day's number: today's on the primary, those of the months
// around muted.
func monthNumber(o MonthGridOpts, day time.Time) {
	t, th := theme.Of(), ui.Untrack(ui.Current().Theme)
	fg := t.Foreground
	if day.Month() != o.Month.Month() {
		fg = t.Muted
	}
	pill := ui.Row().Style(s.Align(s.Center), s.Justify(s.Center), s.AlignSelf(s.Start), s.NoShrink(true), s.Height(th.Space(5)), s.MinWidth(th.Space(5)), s.PaddingX(th.Space(1)), s.Radius(t.Radius.Full))
	if day.Equal(day0(o.Today)) {
		pill.Style(s.Background(t.Primary))
		fg = t.PrimaryText
	}
	pill.Children(func() {
		Text(i18n.FormatNumber(o.Locale, day.Day(), i18n.NumberOptions{}), t.Text.Xs).Style(s.TextColor(fg), s.FontWeight(500), s.FontFeatures("tnum")).Role(ui.RoleNone)
	})
}

// monthLine is an entry: filled for the whole day, else a dot and its time.
func monthLine(e MonthEntry) {
	t, th := theme.Of(), ui.Untrack(ui.Current().Theme)
	row := ui.Row().Style(s.Align(s.Center), s.Gap(th.Space(1)), s.MinWidth(0), s.NoShrink(true), s.PaddingX(th.Space(1)), s.Radius(t.Radius.Sm))
	fg := t.Foreground
	if e.Time == "" {
		row.Style(s.Background(e.Color.Fill))
		fg = e.Color.Text
	}
	row.Children(func() {
		if e.Time != "" {
			Dot(e.Color.Dot, theme.StatusDot)
		}
		Text(e.Text, t.Text.Xs).Style(s.TextColor(fg), s.SingleLine(true), s.Grow(1), s.Shrink(1), s.MinWidth(0))
		if e.Time != "" {
			Text(e.Time, t.Text.Xs).Style(s.TextColor(t.Muted), s.SingleLine(true), s.NoShrink(true), s.FontFeatures("tnum"))
		}
	})
}
