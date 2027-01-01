// SPDX-License-Identifier: MPL-2.0

package quit

import (
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestGate(t *testing.T) {
	const soon, limit = 3 * time.Second, time.Minute
	for name, test := range map[string]struct {
		work  time.Duration // how long it takes
		times int           // that the person quits
		told  int
		ends  time.Duration // after how long
	}{
		"nothing is done":      {times: 1},
		"done at once":         {work: time.Second, times: 1, ends: time.Second},
		"done later":           {work: 20 * time.Second, times: 1, told: 1, ends: 20 * time.Second},
		"it never gets done":   {work: time.Hour, times: 1, told: 1, ends: limit},
		"who quits many times": {work: 30 * time.Second, times: 5, told: 1, ends: 30 * time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var work sync.Mutex
				if test.work > 0 {
					work.Lock()
					time.AfterFunc(test.work, work.Unlock)
				}
				begin := time.Now()
				var mu sync.Mutex // as the main thread of a window does one thing at a time
				ended, told := time.Duration(-1), 0
				closed := make(chan struct{})
				g := &Gate{Work: &work, Soon: soon, Limit: limit}
				g.Tell = func() {
					mu.Lock()
					told++
					mu.Unlock()
					<-closed // nobody clicks on OK
				}
				g.Quit = func() {
					mu.Lock()
					defer mu.Unlock()
					if ended < 0 && g.May() {
						ended = time.Since(begin)
					}
				}
				for range test.times {
					g.Quit()
				}
				time.Sleep(2 * limit)
				mu.Lock()
				defer mu.Unlock()
				if late := ended - test.ends; late < 0 || late > 100*time.Millisecond || told != test.told {
					t.Errorf("ended after %v, want %v; told %d times, want %d", ended, test.ends, told, test.told)
				}
				if test.work < limit && work.TryLock() {
					t.Error("something can begin while the app ends")
				}
				close(closed)
				time.Sleep(2 * time.Hour)
			})
		})
	}
}

// What is stopped for the end is not stopped when the app goes on, and there is a limit for
// both, as Windows gives a program little time.
func TestGateEnd(t *testing.T) {
	const soon, total = 3 * time.Second, 4 * time.Second
	for name, test := range map[string]struct {
		work time.Duration
		want time.Duration // for the stop; -1 if it is not called
	}{"free": {0, total}, "busy for a moment": {time.Second, 3 * time.Second}, "busy": {time.Hour, -1}} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var work sync.Mutex
				if test.work > 0 {
					work.Lock()
					time.AfterFunc(test.work, work.Unlock)
				}
				g := &Gate{Work: &work, Soon: soon, Limit: time.Minute, Tell: func() {}, Quit: func() {}}
				got := time.Duration(-1)
				ends := g.End(total, func(limit time.Duration) { got = limit })
				if late := test.want - got; ends != (test.want >= 0) || late < 0 || late > 100*time.Millisecond {
					t.Errorf("%v, and %v to stop, want %v", ends, got, test.want)
				}
				time.Sleep(2 * time.Hour)
			})
		})
	}
}

func TestGateOpen(t *testing.T) {
	var work sync.Mutex
	g := &Gate{Work: &work, Soon: time.Hour, Limit: time.Hour}
	work.Lock()
	g.Open()
	if !g.May() {
		t.Error("it is not open")
	}
}

// What is not saved keeps the app until the person has said that it may end.
func TestGateHold(t *testing.T) {
	var work sync.Mutex
	hold := false
	g := &Gate{Work: &work, Hold: func() bool { return hold }}
	if g.Held() {
		t.Error("nothing holds it")
	}
	hold = true
	if !g.Held() {
		t.Error("nobody was asked")
	}
	g.Agree()
	if g.Held() {
		t.Error("the person has agreed")
	}
	g = &Gate{Work: &work, Hold: func() bool { return hold }}
	g.Open() // as the app renews itself
	if g.Held() || (&Gate{Work: &work}).Held() {
		t.Error("held")
	}
}

func TestQuestion(t *testing.T) {
	if !strings.Contains(Question(true, false), "cannot be trusted") {
		t.Error("it does not warn about the files that are left")
	}
	both := Question(true, true)
	if Question(false, false) != "" {
		t.Error("nothing to ask")
	}
	for _, text := range []string{Question(true, false), Question(false, true)} {
		if !strings.HasSuffix(text, " Quit anyway?") || !strings.Contains(both, strings.TrimSuffix(text, " Quit anyway?")) {
			t.Errorf("%q is not in %q", text, both)
		}
	}
}
