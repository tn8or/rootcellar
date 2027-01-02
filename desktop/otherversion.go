// SPDX-License-Identifier: MPL-2.0

package main

import (
	"log/slog"
	"runtime"
	"time"
)

// otherApp is a Rootcellar app that runs already.
type otherApp struct {
	version string // as in 0.1.42, or "" if that is not known
	// quit asks it to quit, as the system does when the person logs out, and tells if it has
	// ended within the limit.
	quit func(limit time.Duration) bool
}

// otherLimit is longer than the other app waits before it quits, and leaves time for a person
// who is asked by it.
const otherLimit = quitLimit + time.Minute

// makeWay is for when another version of the app runs, as when a new one was downloaded. Only
// one can run, and the other one would come forward in place of this one. So it offers to quit
// the other one. If it goes on running, it comes forward after this.
func makeWay(own string, other *otherApp, ask func(question, quit, keep string) bool) {
	if other == nil || own == "" || other.version == own {
		return
	}
	question, button := otherQuestion(own, other.version, runtime.GOOS)
	if !ask(question, button, "Keep it open") {
		return
	}
	if !other.quit(otherLimit) {
		slog.Warn("the other version of the app did not quit", "version", other.version)
	}
}

// otherQuestion returns the question, and the text of the button that quits the other one.
func otherQuestion(own, other, system string) (question, button string) {
	name := "version " + other
	if other == "" {
		name = "the other version"
		question = "Another version of Rootcellar is open already, and this is version " + own + ". "
	} else {
		question = "Rootcellar is open already, as version " + other + ", and this is version " + own + ". "
	}
	question += "Only one can be open.\n\nDo you want to quit " + name + ", and open this one? It does not stop backups that run in the background."
	if system == "windows" { // where the other one does not ask
		question += " If files are being restored there, that stops, and changes that are not saved there are lost."
	}
	return question, "Quit " + name
}
