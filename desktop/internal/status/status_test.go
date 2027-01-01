// SPDX-License-Identifier: MPL-2.0

package status

import (
	"bytes"
	"strings"
	"testing"
	"unicode/utf16"
)

func TestLineClaimsNothingThatIsNotKnown(t *testing.T) {
	for _, test := range []struct {
		state Status
		want  string
	}{
		{Status{}, "Status unknown"},
		{Status{Level: Unknown, Headline: "Last backup 12 minutes ago"}, "Status unknown"},
		{Status{Level: "new", Headline: "All is well"}, "Status unknown"},
		{Status{Level: OK}, "Status unknown"},
		{Status{Level: OK, Headline: "Last backup 12 minutes ago"}, "Last backup 12 minutes ago"},
		{Status{Level: Attention, Headline: "No backup\nsince Monday"}, "No backup since Monday"},
	} {
		if got := test.state.Line(); got != test.want {
			t.Errorf("%+v: %q, want %q", test.state, got, test.want)
		}
	}
}

func TestTooltip(t *testing.T) {
	if got := (Status{}).Tooltip(); got != "Rootcellar: Status unknown" {
		t.Error(got)
	}
	got := Status{Level: Attention, Headline: strings.Repeat("🥕", 200)}.Tooltip()
	if n := len(utf16.Encode([]rune(got))); n > 127 || n < 120 || !strings.HasSuffix(got, "🥕…") {
		t.Errorf("%d: %s", n, got)
	}
}

func TestIcon(t *testing.T) {
	mac, windows := IconFor("darwin"), IconFor("windows")
	if !mac.Template || windows.Template {
		t.Error("only a Mac colours the icon itself")
	}
	if bytes.Equal(windows.Light, windows.Dark) || !bytes.Equal(mac.Light, windows.Light) {
		t.Error("a light taskbar needs the black icon, and a dark one the white")
	}
	for _, png := range [][]byte{mac.Light, windows.Light, windows.Dark} {
		if !bytes.HasPrefix(png, []byte("\x89PNG")) {
			t.Error("not a PNG")
		}
	}
}

func TestWatch(t *testing.T) {
	for _, test := range []struct {
		levels string // the first letter of each
		want   string // ! where the person is told
	}{
		{"u", "."},
		{"uo", ".."},
		{"ua", ".."}, // the window tells it, and so does a mail
		{"oa", ".!"},
		{"oaa", ".!."},
		{"owo", "..."},
		{"wa", ".!"},
		{"os", ".!"},
		{"oas", ".!!"},
		{"osa", ".!."},
		{"oaoa", ".!.!"},
		{"ou", ".."},
		{"oua", "..!"}, // also if it was not known for a while
		{"aua", "..."},
	} {
		levels := map[rune]Level{'u': Unknown, 'o': OK, 'w': Working, 'a': Attention, 's': Stopped}
		got := ""
		var w Watch
		for _, l := range test.levels {
			if w.Worse(Status{Level: levels[l], Headline: "x"}) {
				got += "!"
			} else {
				got += "."
			}
		}
		if got != test.want {
			t.Errorf("%s: %s, want %s", test.levels, got, test.want)
		}
	}
}
