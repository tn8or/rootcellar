// SPDX-License-Identifier: MPL-2.0

package status

import (
	"context"
	"sync/atomic"
	"time"
)

const (
	// lookEvery is how often the backups are looked at while no page asks.
	lookEvery = 30 * time.Second
	// oldAfter is when an answer says nothing any more, as after the computer has slept.
	oldAfter = 90 * time.Second
	// Tick is how often a Looker sees what time it is.
	Tick = 5 * time.Second
)

// Looker looks at the backups now and then, and tells when it is not known any more how they
// are. That does not wait for a look, which a disk or the system can hold up for long.
type Looker struct {
	Look    func() // calls Looked if it got an answer
	Unknown func() // may be called again and again

	looked  atomic.Int64 // when there was an answer, in nanoseconds
	looking atomic.Bool
}

// Looked is called with the time of each answer, also of one that the page asked for.
func (l *Looker) Looked(at time.Time) { l.looked.Store(at.UnixNano()) }

// Run looks until ctx is done, at once and then as the time of ticks says.
func (l *Looker) Run(ctx context.Context, ticks <-chan time.Time) {
	l.see(time.Now())
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticks:
			l.see(now)
		}
	}
}

func (l *Looker) see(now time.Time) {
	// As the clock tells it, which goes on while the computer sleeps.
	age := now.Round(0).Sub(time.Unix(0, l.looked.Load()))
	back := age < -Tick // the clock was set back
	if back || age >= oldAfter {
		l.Unknown()
	}
	// The ticks are not exact.
	if (back || age >= lookEvery-time.Second) && l.looking.CompareAndSwap(false, true) {
		go func() {
			defer l.looking.Store(false)
			l.Look()
		}()
	}
}
