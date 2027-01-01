// SPDX-License-Identifier: MPL-2.0

package status

import (
	"bytes"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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
	levels := []Level{OK, Working, Attention, Stopped, Unknown}
	for _, system := range []string{"darwin", "windows"} {
		seen := map[string]Level{}
		for _, level := range levels {
			icon := IconFor(system, level)
			if icon.Template != (system == "darwin") {
				t.Error("only a Mac colours the icon itself")
			}
			if bytes.Equal(icon.Light, icon.Dark) {
				t.Error("a light taskbar needs a black icon, and a dark one a white")
			}
			for _, file := range [][]byte{icon.Light, icon.Dark} {
				if other, same := seen[string(file)]; same {
					t.Errorf("%s: %s looks like %s", system, level, other)
				}
				seen[string(file)] = level
				picture, err := png.Decode(bytes.NewReader(file))
				if err != nil || picture.Bounds().Dx() != 64 {
					t.Fatalf("%s, %s: %v", system, level, err)
				}
			}
			if folder := os.Getenv("PICTURES"); folder != "" {
				name := filepath.Join(folder, "tray-"+system+"-"+string(level))
				os.WriteFile(name+"-light.png", icon.Light, 0o600)
				os.WriteFile(name+"-dark.png", icon.Dark, 0o600)
			}
		}
	}
	// What the app does not know must not look as if all is well.
	if bytes.Equal(IconFor("windows", "new").Light, IconFor("windows", OK).Light) {
		t.Error("a level that is not known looks like ok")
	}
}

func TestWatch(t *testing.T) {
	// Each letter is what is seen after another minute, and a space is an hour. a and b are
	// two causes for attention, A is both, and p is one that goes away by itself.
	states := map[rune]Status{
		'u': {}, 'o': {Level: OK}, 'w': {Level: Working}, 'p': {Level: Attention},
		'a': {Level: Attention, Causes: causes("a")}, 'b': {Level: Attention, Causes: causes("b")},
		'A': {Level: Attention, Causes: causes("a", "b")},
		's': {Level: Stopped, Causes: causes("s")}, 'S': {Level: Stopped, Causes: causes("a", "s")},
	}
	for _, test := range []struct {
		seen string
		want string // the cause that the person is told, or ! for more than one
	}{
		{"u", "."},
		{"uo", ".."},
		{"ua", ".."}, // the window tells it, and so does a mail
		{"oa", ".a"},
		{"oaaa", ".a.."},
		{"owo", "..."},
		{"wa", ".a"},
		{"os", ".s"},
		{"oS", ".!"},
		{"oaS", ".as"},
		{"osa", ".sa"},
		{"oaoa", ".a.."}, // once for each cause
		{"oaob", ".a.b"},
		{"oaA", ".ab"}, // what lasts does not silence what is new
		{"aA", ".b"},
		{"aAbaA", ".b..."},
		{"oab", ".ab"},
		{"opa", "..a"}, // now it has lasted too long
		{"apb", "..b"},
		{"aoa", "..."},
		{"oao  a", ".a.  a"}, // but it is news again after a while
		{"oaaaa  ao a", ".a...  .. a"},
		{"ou", ".."},
		{"oua", "..a"}, // also if it was not known for a while
		{"aua", "..."},
		{"op", ".."},
	} {
		got := ""
		var w Watch
		at := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
		for _, l := range test.seen {
			if l == ' ' {
				at = at.Add(time.Hour)
				got += " "
				continue
			}
			at = at.Add(time.Minute)
			now := states[l]
			now.Headline = "x"
			switch text := w.News(now, at); text {
			case "":
				got += "."
			case now.Headline:
				got += "!"
			default:
				got += text
			}
		}
		if got != test.want {
			t.Errorf("%s: %s, want %s", test.seen, got, test.want)
		}
	}
}

func causes(names ...string) []Cause {
	var all []Cause
	for _, name := range names {
		all = append(all, Cause{Name: name, Title: name})
	}
	return all
}

func TestWithout(t *testing.T) {
	now := Status{Attention, "Two things", []Cause{{"older", "Old"}, {"files", "Files"}}}
	if got := now.Without("older"); len(got.Causes) != 1 || got.Causes[0].Name != "files" || got.Level != Attention || len(now.Causes) != 2 || now.Causes[0].Name != "older" {
		t.Errorf("%+v, %+v", got, now)
	}
}
