// SPDX-License-Identifier: MPL-2.0

// Package status is what the tray icon and the notifications say about the backups. It
// does not find it out itself.
package status

import (
	"maps"
	"slices"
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

// levels are those that say something.
var levels = []Level{OK, Working, Attention, Stopped}

// Status is a level with one line about it. The zero value is not known.
type Status struct {
	Level    Level
	Headline string
	Causes   []Cause // what is wrong and does not go away by itself
}

// Cause is one thing that is wrong. Name is the same for as long as it is.
type Cause struct {
	Name, Title string
}

func (s Status) known() bool {
	return slices.Contains(levels, s.Level) && s.Headline != ""
}

// Without returns the status without a cause that is no news now.
func (s Status) Without(cause string) Status {
	s.Causes = slices.DeleteFunc(slices.Clone(s.Causes), func(c Cause) bool { return c.Name == cause })
	return s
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
	// seen has each cause that the person knows of, and when it was first seen to be gone:
	// zero while it is there, however long the computer sleeps in between.
	seen map[string]time.Time
}

// News returns what the person must be told about now, at the time at, or "": what is wrong
// that was not there before, also if something else has been wrong for long. What is there at
// first is not news, as it may have been so for long. Nor is what goes away by itself, such as
// no network on a journey, which has no cause. Until it has lasted too long, that is, which
// has one.
func (w *Watch) News(now Status, at time.Time) string {
	if !now.known() {
		return ""
	}
	if w.seen == nil {
		w.seen = map[string]time.Time{}
	}
	maps.DeleteFunc(w.seen, func(_ string, gone time.Time) bool { return !gone.IsZero() && at.Sub(gone) > forgetAfter })
	var news []string
	for _, c := range now.Causes {
		if _, known := w.seen[c.Name]; !known && w.began {
			news = append(news, c.Title)
		}
		w.seen[c.Name] = time.Time{}
	}
	for name, gone := range w.seen {
		if gone.IsZero() && !slices.ContainsFunc(now.Causes, func(c Cause) bool { return c.Name == name }) {
			w.seen[name] = at
		}
	}
	w.began = true
	switch len(news) {
	case 0:
		return ""
	case 1:
		return strings.Join(strings.Fields(news[0]), " ")
	}
	return now.Line()
}
