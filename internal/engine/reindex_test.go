// SPDX-License-Identifier: MPL-2.0

package engine

import (
	"context"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tn8or/rootcellar/internal/restic"
)

// attempt runs a pass and returns how often it reindexed, and whether it backed up /a.
func (b *bench) attempt(after time.Duration) (reindexed int, backedUp bool) {
	b.t.Helper()
	b.repo.reindexed = 0
	calls, _ := b.tick(after)
	b.State = b.saved() // as after a restart
	return b.repo.reindexed, slices.Contains(calls, "backup /a")
}

func (b *bench) wantAttempt(after time.Duration, reindexed int, backedUp bool) {
	b.t.Helper()
	if n, ok := b.attempt(after); n != reindexed || ok != backedUp {
		b.t.Errorf("after %v: reindexed %d times and backed up %v, want %d and %v", after, n, ok, reindexed, backedUp)
	}
}

// restic does not find what a backup that was cut off has sent until it is indexed.
func TestReindexAfterCutOffBackup(t *testing.T) {
	for _, kind := range []restic.Kind{restic.Offline, restic.Interrupted, restic.Unknown, restic.TargetFull} {
		b := newBench(t, every4h("/a"))
		b.repo.errs["backup /a"] = failure(kind)
		b.wantAttempt(0, 0, true) // nothing was sent before
		b.wantAttempt(5*time.Minute, 1, true)
		delete(b.repo.errs, "backup /a")
		b.wantAttempt(20*time.Minute, 1, true)
		b.wantAttempt(5*time.Hour, 0, true)
	}

	// These end before anything is sent.
	for _, kind := range []restic.Kind{restic.SourceMissing, restic.SourceUnreadable, restic.SourceExcluded, restic.PhotosRefused, restic.PhotosIncomplete} {
		b := newBench(t, every4h("/a"))
		b.repo.errs["backup /a"] = failure(kind)
		b.wantAttempt(0, 0, true)
		b.wantAttempt(5*time.Minute, 0, true)
	}

	// The computer was turned off in the middle, or Rootcellar was stopped.
	b := newBench(t, every4h("/a"))
	ctx, cancel := context.WithCancel(t.Context())
	b.repo.during = func(string) { cancel() }
	b.repo.errs["backup /a"] = failure(restic.Interrupted)
	if err := b.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	b.State, b.repo.during = b.saved(), nil
	delete(b.repo.errs, "backup /a")
	b.wantAttempt(time.Minute, 1, true)
}

func TestReindexFails(t *testing.T) {
	// The backup is what matters, and may work anyway. The next one tries again.
	for _, kind := range []restic.Kind{restic.Locked, restic.Unknown, restic.TargetFull} {
		b := newBench(t, every4h("/a"))
		b.repo.errs["backup /a"] = failure(restic.Interrupted)
		b.attempt(0)
		delete(b.repo.errs, "backup /a")
		b.repo.errs["reindex"] = failure(kind)
		b.wantAttempt(5*time.Minute, 1, true)
		if len(b.events) > 1 || b.State.Folders["/a"].LastSuccess.IsZero() {
			t.Errorf("%v: events %+v, state %+v", kind, b.events, b.State)
		}
		b.wantAttempt(5*time.Hour, 1, true)
	}

	// Without a connection there is no reason to try the backup.
	b := newBench(t, every4h("/a"))
	b.repo.errs["backup /a"] = failure(restic.Interrupted)
	b.attempt(0)
	b.repo.errs["reindex"] = failure(restic.Offline)
	b.wantAttempt(5*time.Minute, 1, false)
	b.wantAttempt(20*time.Minute, 1, false)

	// Damage is reported once, as it is out of the index afterwards.
	b = newBench(t, every4h("/a"))
	b.repo.errs["backup /a"] = failure(restic.Interrupted)
	b.attempt(0)
	delete(b.repo.errs, "backup /a")
	b.repo.errs["reindex"] = failure(restic.Damaged)
	b.wantAttempt(5*time.Minute, 1, false)
	if !b.State.CleanupPaused || !slices.ContainsFunc(b.events, func(e Event) bool { return e.Problem == DamageProblem }) {
		t.Errorf("damage was not reported: %+v", b.events)
	}
	b.wantAttempt(20*time.Minute, 0, true)
}

// An attempt that got somewhere shows that the target works, so what failed before it must
// not make the next one wait for longer.
func TestLongAttemptStartsWaitsOver(t *testing.T) {
	const minute = time.Minute
	for name, tc := range map[string]struct {
		kind       restic.Kind
		runs, naps time.Duration
		want       time.Duration
	}{
		"offline":     {restic.Offline, 10 * minute, 0, 5 * minute},
		"interrupted": {restic.Interrupted, 10 * minute, 0, 5 * minute},
		"slept":       {restic.Interrupted, 5 * minute, 44 * minute, 15 * minute}, // sleep is not work
		"unknown":     {restic.Unknown, 10 * minute, 0, time.Hour},                // it may fail like this each time
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b := newBench(t, every4h("/a"))
				slept := time.Duration(0)
				b.Now = func() time.Time { return time.Now().Add(slept) }
				b.repo.errs["backup /a"] = failure(tc.kind)
				attempts := func() int {
					b.repo.calls = nil
					if err := b.Tick(t.Context()); err != nil {
						t.Fatal(err)
					}
					return len(b.repo.calls)
				}
				for _, wait := range []time.Duration{5 * minute, 15 * minute} {
					attempts()
					time.Sleep(wait)
				}
				b.repo.during = func(string) {
					time.Sleep(tc.runs)
					slept = tc.naps
				}
				if attempts() != 1 {
					t.Fatal("the third attempt is missing")
				}
				b.repo.during = nil
				time.Sleep(tc.want - time.Second)
				if attempts() != 0 {
					t.Error("tried again too early")
				}
				time.Sleep(time.Second)
				if attempts() != 1 {
					t.Error("not tried again in time")
				}
			})
		})
	}
}
