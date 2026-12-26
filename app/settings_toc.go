package app

import (
	"slices"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/theme"
)

// pageTOC is a settings page's sections, as sectionTitle draws them, for the
// list beside the page: a click scrolls to one, and the one in view stands
// out from the others, which are faint.
type pageTOC struct {
	mark     settingsMark // the page's, for a section with none of its own
	sections []tocSection
}

// tocSeen is what the list last measured: a page is made anew at each Bump,
// and its list would blink while the new one is not laid out yet.
type tocSeen struct {
	width float32 // the page's
	sec   string  // the page stops are of
	stops []float32
}

type tocSection struct {
	title string
	mark  settingsMark
	el    ui.Element
}

// settingsTOC is the list of the page being made, nil outside
// settingsPage.content; UI thread.
var settingsTOC *pageTOC

const (
	tocFaint   = 0.3 // the opacity of a section out of view
	tocBand    = 120 // how far before a section takes over the two cross-fade
	tocTop     = 24  // the room a click leaves over a section's title
	tocHeading = 200 // a first section no lower than this has only the page's heading over it
)

// pageMark is the mark of the settings page sec.
func pageMark(sec string) settingsMark {
	if pg, ok := settingsPages[settingsParent(sec)]; ok {
		return settingsMark{pg.icon, pg.color}
	}
	return accountPageMark
}

// tocStops are how far the page is scrolled as each section takes over, from
// tops, where the sections are in the content, and maxY, the farthest it
// scrolls. The first, under the page's heading alone, has it from the start.
// The sections too near the end to reach the top share what is left of the
// way, so that each has its turn and a click on it shows it.
func tocStops(tops []float32, maxY float32) []float32 {
	stops := make([]float32, len(tops))
	last, stop, top := -1, float32(0), float32(0) // the last section that reaches the top, its stop and place
	for i, at := range tops {
		y := max(at-tocTop, 0)
		if i == 0 && at <= tocHeading {
			y = 0
		}
		if y > maxY {
			break
		}
		stops[i], last, stop, top = y, i, y, at
	}
	for i := last + 1; i < len(tops); i++ {
		way := float32(1)
		if span := tops[len(tops)-1] - top; span > 0 {
			way = (tops[i] - top) / span
		}
		stops[i] = stop + (maxY-stop)*way
	}
	return stops
}

// tocOpacity is section i's opacity with the page scrolled to y: 1 in view,
// tocFaint out of it, and between the two as one section takes over from
// the other.
func tocOpacity(stops []float32, i int, y float32) float32 {
	// taken is how far section j has taken over from the one before it.
	taken := func(j int) float32 {
		if j >= len(stops) {
			if j == 0 { // not measured yet
				return 1
			}
			return 0
		}
		before := float32(0)
		if j > 0 {
			before = stops[j-1]
		}
		band := min(tocBand, stops[j]-before)
		if band <= 0 {
			if y >= stops[j] {
				return 1
			}
			return 0
		}
		return max(0, min(1, (y-stops[j]+band)/band))
	}
	return tocFaint + (1-tocFaint)*max(0, taken(i)-taken(i+1))
}

// draw draws the list in the margin left of the page's column: with titles
// where the margin has room for them, icons alone in a narrower one, and
// nothing in one with room for neither. A page of one section has no list.
func (toc *pageTOC) draw(sec string, page ui.Element, scroll *ui.ScrollState, seen *tocSeen) {
	if len(toc.sections) < 2 {
		return
	}
	t, th := theme.Of(), ui.Untrack(ui.Current().Theme)
	inset := th.Space(4)
	size := page.Size()
	margin := func() float32 {
		w := size.Get().Width
		if w == 0 {
			w = seen.width
		}
		return (w - theme.SettingsMaxWidth) / 2
	}
	if seen.sec != sec || len(seen.stops) != len(toc.sections) {
		seen.sec, seen.stops = sec, nil
	}
	moved := ui.NewSignal(0) // seen.stops changed
	measure := func() []float32 {
		top := page.LayoutBounds().Y - scroll.Y()
		tops := make([]float32, len(toc.sections))
		for i, sec := range toc.sections {
			tops[i] = sec.el.LayoutBounds().Y - top
		}
		return tocStops(tops, scroll.MaxY())
	}
	ui.Effect(func() {
		w := size.Get().Width
		now := measure()
		if w == 0 {
			return // not laid out yet
		}
		seen.width = w
		if !slices.Equal(now, seen.stops) {
			seen.stops = now
			moved.Set(moved.Peek() + 1)
		}
	})
	ui.Show(func() bool { return margin() >= theme.TOCMinMargin }, func() {
		ui.Column().Style(style.Position(style.Absolute), style.Top(0), style.Bottom(0), style.InsetStart(inset),
			style.Justify(style.Center), style.Gap(th.Space(0.5))).PassThrough(true).Children(func() {
			for i, sec := range toc.sections {
				row := kit.Pressable(kit.PressableOpts{Bare: true, OnClick: func() {
					if s := measure(); i < len(s) {
						scroll.ScrollTo(0, s[i], ui.Smooth)
					}
				}}).Label(sec.title)
				row.Style(style.Height(th.Space(7)), style.PaddingX(th.Space(2)), style.Gap(th.Space(2)), style.Align(style.Center), style.AlignSelf(style.Start),
					style.MaxWidth(func() float32 { return max(theme.TOCMinMargin-inset, margin()-inset) }),
					style.Opacity(func() float32 {
						moved.Get()
						if y := scroll.Y(); scroll.MaxY() > 0 {
							return tocOpacity(seen.stops, i, y)
						}
						return 1 // the page shows all of itself
					}),
					style.Hover(style.Opacity(1)), style.FocusVisible(style.Opacity(1)),
					ui.Animate(&ui.Transition{Opacity: true, Animation: ui.Animation{Duration: theme.MotionFast}}))
				kit.TooltipLabelled(row, sec.title) // an icon alone, or a title cut short, says no more by itself
				row.Children(func() {
					sec.mark.draw(theme.Icon, false)
					ui.Show(func() bool { return margin() >= theme.TOCTitleMargin }, func() {
						kit.Text(sec.title, t.Text.Xs).Style(style.SingleLine(true), style.Shrink(1), style.MinWidth(0))
					})
				})
			}
		})
	})
}
