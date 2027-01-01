// SPDX-License-Identifier: MPL-2.0

// Package status is what the tray icon and the notifications say about the backups. It
// does not find it out itself.
package status

import (
	"strings"
	"unicode/utf16"

	"github.com/tn8or/rootcellar/assets/icon"
)

// Level is how the backups are.
type Level string

const (
	Unknown   Level = "unknown"
	OK        Level = "ok"
	Working   Level = "working"
	Attention Level = "attention" // the person must do something
	Stopped   Level = "stopped"   // there are no backups now
)

// badness orders the levels that say something.
var badness = map[Level]int{OK: 0, Working: 0, Attention: 1, Stopped: 2}

// Status is a level with one line about it. The zero value is not known.
type Status struct {
	Level    Level
	Headline string
}

func (s Status) known() bool {
	_, ok := badness[s.Level]
	return ok && s.Headline != ""
}

// Line is the first line of the menu of the tray icon.
func (s Status) Line() string {
	if !s.known() {
		return "Status unknown"
	}
	return strings.Join(strings.Fields(s.Headline), " ")
}

// Tooltip is shown when the mouse is on the tray icon. Windows has room for 127 UTF-16
// units.
func (s Status) Tooltip() string {
	const limit = 127
	text := "Rootcellar: " + s.Line()
	if len(utf16.Encode([]rune(text))) <= limit {
		return text
	}
	units := 1 // for the dots
	for i, r := range text {
		if units += utf16.RuneLen(r); units > limit {
			return text[:i] + "…"
		}
	}
	return text
}

// Icon is the tray icon as PNG.
type Icon struct {
	Light, Dark []byte // for a light and a dark taskbar
	Template    bool   // Light is for the system to colour
}

// IconFor returns the tray icon for a system, by its name in Go.
func IconFor(system string) Icon {
	return Icon{Light: icon.TrayBlack, Dark: icon.TrayWhite, Template: system == "darwin"}
}

// Watch finds out when the person must be told.
type Watch struct{ last Level }

// Worse tells if now is worse than what was last known. The first that is known is not, as
// it may have been so for long.
func (w *Watch) Worse(now Status) bool {
	if !now.known() {
		return false
	}
	before := w.last
	w.last = now.Level
	return before != "" && badness[now.Level] > badness[before]
}
