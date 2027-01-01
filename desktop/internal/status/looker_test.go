// SPDX-License-Identifier: MPL-2.0

package status

import (
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestLooker(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var looks, unknown atomic.Int32
		var hangs atomic.Pointer[chan struct{}] // until it is closed
		var l *Looker
		l = &Looker{
			Look: func() {
				looks.Add(1)
				if until := hangs.Load(); until != nil {
					<-*until
				}
				l.Looked(time.Now())
			},
			Unknown: func() { unknown.Add(1) },
		}
		ticks := time.NewTicker(Tick)
		defer ticks.Stop()
		go l.Run(t.Context(), ticks.C)
		want := func(what string, wantLooks int32, wantUnknown bool) {
			t.Helper()
			synctest.Wait()
			if n, u := looks.Swap(0), unknown.Swap(0); n != wantLooks || u > 0 != wantUnknown {
				t.Errorf("%s: looked %d times, want %d; unknown %d times, want %v", what, n, wantLooks, u, wantUnknown)
			}
		}
		want("at the start", 1, true) // as nothing is known before it
		time.Sleep(5 * time.Minute)
		want("for five minutes", 10, false)
		for range 30 {
			time.Sleep(2 * time.Second)
			l.Looked(time.Now())
		}
		want("while the page asks", 0, false)

		until := make(chan struct{})
		hangs.Store(&until)
		time.Sleep(80 * time.Second)
		want("while a look takes long", 1, false)
		time.Sleep(20 * time.Second)
		want("when it has taken too long", 0, true)
		close(until)
		time.Sleep(Tick)
		want("after that", 0, false)
	})
}

// Timers stand still while the computer sleeps, and its clock does not.
func TestLookerAfterSleep(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var unknown atomic.Int32
		hangs := make(chan struct{})
		l := &Looker{Look: func() { <-hangs }, Unknown: func() { unknown.Add(1) }}
		now := time.Now()
		l.Looked(now)
		ticks := make(chan time.Time)
		go l.Run(t.Context(), ticks)
		ticks <- now.Add(Tick)
		synctest.Wait()
		if unknown.Load() != 0 {
			t.Error("unknown before the sleep")
		}
		ticks <- now.Add(8 * time.Hour)
		synctest.Wait()
		if unknown.Load() != 1 {
			t.Error("the old state is shown after the sleep")
		}
		l.Looked(now.Add(8 * time.Hour))
		ticks <- now.Add(-time.Hour) // the clock was set back
		synctest.Wait()
		if unknown.Load() != 2 {
			t.Error("a state from the future is trusted")
		}
		close(hangs)
	})
}
