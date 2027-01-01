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

	mu      sync.Mutex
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
