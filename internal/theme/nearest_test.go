package theme

import "testing"

func TestNearest(t *testing.T) {
	tok := Light()
	for hex, want := range map[string]string{"#d50000": "red", "#0b8043": "green", "#3f51b5": "indigo", "#616161": "gray", "": "blue", "auto": "blue"} {
		if got := tok.Nearest(hex); got != tok.Label(want) {
			t.Errorf("Nearest(%q) is not %s", hex, want)
		}
	}
}
