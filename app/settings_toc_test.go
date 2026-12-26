package app

import (
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/icons"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

// Every mark names an icon there is and a label color, and every section's
// title is in the catalog.
func TestSettingsMarks(t *testing.T) {
	known := map[string]bool{}
	for _, name := range theme.LabelNames {
		known[name] = true
	}
	check := func(key, title string, m settingsMark) {
		icons.Get(m.icon) // panics on an unknown one
		if !known[m.color] {
			t.Errorf("%s has no label color: %q", key, m.color)
		}
		if i18n.T(title) == title {
			t.Errorf("%s has no text", title)
		}
	}
	for sec, pg := range settingsPages {
		check(sec, pg.title, pageMark(sec))
	}
	for key, m := range sectionMarks {
		check(key, key, m)
	}
	if got := pageMark("signature:4"); got != pageMark("signatures") {
		t.Errorf("a signature's page has the mark %v", got)
	}
}

// A first section under more than the page's heading, as one after a card
// with no title, has its own place too.
func TestTOCFirstSectionFarDown(t *testing.T) {
	stops := tocStops([]float32{600, 900}, 800)
	if stops[0] != 600-tocTop || stops[1] != 800 {
		t.Fatalf("stops %v", stops)
	}
	if a, b := tocOpacity(stops, 0, 0), tocOpacity(stops, 1, 0); a != tocFaint || b != tocFaint {
		t.Errorf("with neither in view the opacities are %v and %v", a, b)
	}
	if stops := tocStops([]float32{600, 900}, 300); stops[0] != 200 || stops[1] != 300 {
		t.Errorf("neither reaches the top: stops %v", stops)
	}
}

func TestTOCStops(t *testing.T) {
	stops := tocStops([]float32{100, 400, 900, 1300, 1500}, 1000)
	if stops[0] != 0 || stops[1] != 400-tocTop || stops[2] != 900-tocTop || stops[4] != 1000 {
		t.Fatalf("stops %v", stops)
	}
	if stops[3] <= stops[2] || stops[3] >= stops[4] {
		t.Fatalf("the section before the last has no turn of its own: %v", stops)
	}
	for i, y := range stops { // a click on a section shows it alone
		for j := range stops {
			want := float32(tocFaint)
			if i == j {
				want = 1
			}
			if got := tocOpacity(stops, j, y); got < want-0.001 || got > want+0.001 {
				t.Errorf("at section %d, %d has the opacity %v, want %v", i, j, got, want)
			}
		}
	}
	half := stops[1] - tocBand/2
	if a, b := tocOpacity(stops, 0, half), tocOpacity(stops, 1, half); a != b || a <= tocFaint || a >= 1 {
		t.Errorf("half way over, the two have the opacities %v and %v", a, b)
	}
}

// A click in the list beside an account's page scrolls to the section; a
// narrower window has icons alone, then no list.
func TestSettingsTOC(t *testing.T) {
	h, acc := withAccount(t)
	p := h.openSettings(accountRoute(acc.ID))
	title := i18n.T("settings.account.login")
	resize := func(w float32) (entry ui.AccessInfo, ok bool) {
		h.tt.Resize(w, 700)
		for range 4 {
			h.tt.Frame()
		}
		return h.tt.AccessByRole(ui.RoleButton, title)
	}
	if e, ok := resize(960); ok {
		t.Fatalf("a narrow window has a list: %+v", e)
	}
	icon, ok := resize(1200)
	if !ok || icon.Bounds.W > 40 {
		t.Fatalf("in a middling window the entry is %v (%v), want an icon alone", icon.Bounds, ok)
	}
	if e, ok := resize(1600); !ok || e.Bounds.W < icon.Bounds.W+40 {
		t.Fatalf("in a wide window the entry is %v (%v), want its title too", e.Bounds, ok)
	}
	live.Bump() // makes the page anew: its list stays, in the very next frame
	h.tt.Frame()
	if e, ok := h.tt.AccessByRole(ui.RoleButton, title); !ok || e.Bounds.W < icon.Bounds.W+40 {
		t.Fatalf("a Bump blinks the list: %v (%v)", e.Bounds, ok)
	}
	scroll := p.scroll.State()
	if scroll.Y() != 0 || scroll.MaxY() == 0 {
		t.Fatalf("the page opens scrolled to %v of %v", scroll.Y(), scroll.MaxY())
	}
	e, _ := h.tt.AccessByRole(ui.RoleButton, title)
	h.tt.ClickAt(ui.Point{X: e.Bounds.X + e.Bounds.W/2, Y: e.Bounds.Y + e.Bounds.H/2})
	for range 200 {
		h.tt.Frame()
	}
	if scroll.Y() == 0 {
		t.Fatal("a click in the list scrolled nothing")
	}
}

func TestAccountIconColor(t *testing.T) {
	h, acc := withAccount(t)
	p := h.openSettings(accountRoute(acc.ID))
	p.openDialog("icon", acc)
	p.pickIcon("label:run")
	live.Bump()
	h.click(i18n.T("label.color.red"))
	if p.iconSelected != "label:run:red" {
		t.Fatalf("picked %q", p.iconSelected)
	}
	h.click("terminal-box") // another icon keeps the color
	if p.iconSelected != "label:terminal-box:red" {
		t.Fatalf("picked %q", p.iconSelected)
	}
	h.click("保存")
	h.until("saved", func() bool { return h.account(acc.ID).Icon == "label:terminal-box:red" && !p.open })
}

// accountIcon draws a label icon in its color, in either appearance.
func TestAccountIconDrawnInColor(t *testing.T) {
	for _, mode := range []string{"light", "dark"} {
		var want style.Color
		tt := newTester(t, func() {
			theme.Apply(theme.FromSettings(core.Settings{Theme: mode, Density: "standard", FontSize: 14, BodyFontSize: 14}, false))
			want = theme.Of().Label("red").Text
			ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(theme.Of().Background)).Children(func() {
				(&App{}).accountIcon(core.Account{Icon: "label:briefcase-4:red"}, theme.MarkLg)
			})
		}, 40, 40)
		img, w, found := tt.Image(), want.SRGB(), false
		near := func(a, b uint8) bool { d := int(a) - int(b); return d > -3 && d < 3 }
		for y := range 40 {
			for x := range 40 {
				px := img.RGBAAt(x, y)
				found = found || near(px.R, w.R) && near(px.G, w.G) && near(px.B, w.B)
			}
		}
		if !found {
			t.Errorf("%s: no pixel in the icon's color %v", mode, w)
		}
	}
}
