// SPDX-License-Identifier: MPL-2.0

// Package quit keeps the app from ending in the middle of something that must be done, such
// as to start the backups again after they were stopped.
package quit

import (
	"sync"
	"time"
)

// Gate is asked each time that the app is about to end, whoever wants that.
type Gate struct {
	Work  *sync.Mutex   // held while something is being done
	Soon  time.Duration // how long May waits for it, while the window stands still
	Limit time.Duration // how long it is waited for in all
	Tell  func()        // tells the person that the app waits; it may wait for the person
	Quit  func()        // ends the app, which asks May again
	// Hold tells whether the person must be asked first, and then asks them without waiting for
	// the answer. To end the app after that is Agree and Quit. It may be nil.
	Hold func() bool

	mu      sync.Mutex
	agreed  bool
	open    bool // the app may end, and Work is kept so that nothing begins
	waiting bool
}

// May tells whether the app may end now. If not, it calls Quit when it may. It is called
// by what shows the windows, so it does not wait for long.
func (g *Gate) May() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.open {
		return true
	}
	if g.waiting {
		return false
	}
	if g.lock(g.Soon) {
		g.open = true
		return true
	}
	g.waiting = true
	go g.Tell()
	go func() {
		g.lock(g.Limit - g.Soon)
		g.Open()
		g.Quit()
	}()
	return false
}

// End is May, and then stops what the end of the app cuts off. That is not stopped if the app
// goes on. Both take no longer than total, if Soon is less.
func (g *Gate) End(total time.Duration, stop func(limit time.Duration)) bool {
	began := time.Now()
	if !g.May() {
		return false
	}
	stop(total - time.Since(began))
	return true
}

// Held tells whether the person is asked first. It is for before something is stopped for the
// end, which May is after.
func (g *Gate) Held() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return !g.open && !g.agreed && g.Hold != nil && g.Hold()
}

// Agree is for when the person has said that the app may end, whatever is lost.
func (g *Gate) Agree() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.agreed = true
}

// Question is what the person is asked before the app ends, or "" if nothing is lost: files that
// are being restored, and changes that are not saved.
func Question(restoring, unsaved bool) string {
	text := ""
	if restoring {
		text += "Your files are still being restored. If you quit now, that stops, and the files that are there then cannot be trusted. "
	}
	if unsaved {
		text += "Your changes to what is backed up are not saved. If you quit now, they are lost. "
	}
	if text == "" {
		return ""
	}
	return text + "Quit anyway?"
}

// Open lets the app end without waiting. The caller has Work, and keeps it.
func (g *Gate) Open() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.open = true
}

// lock waits for Work no longer than limit, and tells if it has it.
func (g *Gate) lock(limit time.Duration) bool {
	for begin := time.Now(); !g.Work.TryLock(); time.Sleep(50 * time.Millisecond) {
		if time.Since(begin) >= limit {
			return false
		}
	}
	return true
}
