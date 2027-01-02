// SPDX-License-Identifier: MPL-2.0

package cloud

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"time"
)

// source is one service that files come from, in one run. Each fails on its own: one that
// slows down, or whose app is closed, must not keep the files of the others away.
type source struct {
	limit   int // how many files are fetched from it at the same time
	running int
	busy    int // how often in a row it did not answer
	odd     int // how many files in a row failed for a reason of their own
	good    int // how many in a row were fetched
	pauses  int // since something was fetched
	until   time.Time
	gone    error // why it is not tried again in this run
}

// How long a service is left alone when it does not answer. After that it is tried with one
// file, and given up when it has failed after the last one.
var pauses = []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute}

const (
	mostBusy = 3  // in a row, before there is a pause
	mostOdd  = 50 // in a row, before that is a failure of the service too
	goodAt   = 20 // in a row, before one more is fetched at the same time
)

func (s *source) worked() {
	s.busy, s.odd, s.pauses = 0, 0, 0
	if s.good++; s.good >= goodAt && s.limit < fetchers {
		s.good = 0
		s.limit++
	}
}

func (s *source) failed(err error, now time.Time) {
	s.good = 0
	if !errors.Is(err, ErrBusy) {
		if s.odd++; s.odd < mostOdd {
			return
		}
	}
	s.limit = 1
	if s.until.After(now) || s.gone != nil { // it was begun before the pause
		return
	}
	if s.busy++; s.busy < mostBusy && s.pauses == 0 && s.odd < mostOdd {
		return
	}
	if s.pauses == len(pauses) {
		s.gone = err
		return
	}
	s.until = now.Add(pauses[s.pauses])
	s.pauses++
}

// source returns the service that path is in. macOS has a folder for each account in
// ~/Library/CloudStorage. What is elsewhere is in iCloud.
func (r *run) source(path string) *source {
	_, rest, _ := strings.Cut(filepath.ToSlash(path), "/Library/CloudStorage/")
	name, _, _ := strings.Cut(rest, "/")
	of := r.sources[name]
	if of == nil {
		of = &source{limit: fetchers}
		r.sources[name] = of
	}
	return of
}

// gone is how many services are not tried again.
func (r *run) gone() (n int) {
	for _, of := range r.sources {
		if of.gone != nil {
			n++
		}
	}
	return n
}

func (r *run) sleep(ctx context.Context, d time.Duration) {
	if r.Turn > 0 {
		d = min(d, max(r.Turn-r.Now().Sub(r.started), 0))
	}
	if r.Sleep != nil {
		r.Sleep(ctx, d)
		return
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}
