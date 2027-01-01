// SPDX-License-Identifier: MPL-2.0

// Package status is what the tray icon and the notifications say about the backups. It
// does not find it out itself.
package status

import (
	"maps"
	"strings"
	"time"
	"unicode/utf16"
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
	Causes   []string // a name for each thing that is wrong and does not go away by itself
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

// forgetAfter is how long a cause must be gone before it is a new one.
const forgetAfter = time.Hour

// Watch finds out when the person must be told.
type Watch struct {
	began bool
	last  int                  // how bad it was, by badness
	seen  map[string]time.Time // each cause that the person knows of, and when it was last there
}

// Worse tells whether the person must be told about now, at the time at: when it has got
// worse, and for a cause that was not there before. What is there at first is not news, as it
// may have been so for long. Nor is what goes away by itself, such as no network on a
// journey, which has no cause. Until it has lasted too long, that is, which has one.
func (w *Watch) Worse(now Status, at time.Time) bool {
	if !now.known() {
		return false
	}
	bad := 0
	if len(now.Causes) > 0 {
		bad = badness[now.Level]
	}
	if w.seen == nil {
		w.seen = map[string]time.Time{}
	}
	maps.DeleteFunc(w.seen, func(_ string, last time.Time) bool { return at.Sub(last) > forgetAfter })
	isNew := false
	for _, cause := range now.Causes {
		if _, known := w.seen[cause]; !known {
			isNew = true
		}
	}
	tell := w.began && bad > w.last && isNew
	for _, cause := range now.Causes {
		w.seen[cause] = at
	}
	w.began, w.last = true, bad
	return tell
}
