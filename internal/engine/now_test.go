// SPDX-License-Identifier: MPL-2.0

package engine

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/restic"
	"github.com/tn8or/rootcellar/internal/state"
)

func TestBackUp(t *testing.T) {
	a, b2 := every4h("/a"), every4h("/b")
	for name, tc := range map[string]struct {
		errs  map[string]error
		calls []string
	}{
		"not due":      {nil, []string{"backup /a", "backup /b"}},
		"one fails":    {map[string]error{"backup /a": failure(restic.SourceMissing)}, []string{"backup /a", "backup /b"}},
		"both offline": {map[string]error{"backup /a": failure(restic.Offline)}, []string{"backup /a"}},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t, a, b2).succeeded("/a", "/b")
			if tc.errs != nil {
				b.repo.errs = tc.errs
			}
			var done []string
			b.Done = func(f config.Folder, _ restic.BackupResult, err error) {
				if !errors.Is(err, tc.errs["backup "+f.Path]) {
					t.Errorf("%s: %v", f.Path, err)
				}
				done = append(done, "backup "+f.Path)
			}
			if err := b.BackUp(t.Context(), []config.Folder{a, b2}); err != nil {
				t.Error(err)
			}
			if !slices.Equal(b.repo.calls, tc.calls) || !slices.Equal(done, tc.calls) {
				t.Errorf("calls %q, done %q, want %q", b.repo.calls, done, tc.calls)
			}
		})
	}
	b := newBench(t, a)
	b.State.RecoveryConfirmed = false
	if err := b.BackUp(t.Context(), []config.Folder{a}); !errors.Is(err, ErrNotConfirmed) || len(b.repo.calls) != 0 {
		t.Errorf("not confirmed: %v, calls %q", err, b.repo.calls)
	}
}

func TestCheckNow(t *testing.T) {
	b := newBench(t, every4h("/a")).succeeded("/a").maintained()
	if err := b.CheckNow(t.Context(), false); err != nil || !slices.Equal(b.repo.calls, []string{"check 5"}) {
		t.Errorf("error %v, calls %q", err, b.repo.calls)
	}
	b.repo.errs["check 5"] = failure(restic.Damaged)
	if err := b.CheckNow(t.Context(), false); restic.KindOf(err) != restic.Damaged {
		t.Errorf("error %v", err)
	}
	if !b.saved().CleanupPaused || len(b.events) != 1 || b.events[0].Problem != DamageProblem {
		t.Errorf("paused %v, events %+v", b.State.CleanupPaused, b.events)
	}
}

// Only a check of all data that was made after the damage was found tells anything
// about it, and even that does not start the cleanup by itself.
func TestResumeNeedsFullCheck(t *testing.T) {
	b := newBench(t, every4h("/a")).succeeded("/a").maintained()
	check := func(all bool) error { return b.CheckNow(t.Context(), all) }
	refused := func(when string) {
		t.Helper()
		b.State, b.events = b.saved(), nil
		if err := b.ResumeCleanup(false); !errors.Is(err, ErrNotChecked) || !b.State.CleanupPaused || len(b.events) != 0 {
			t.Errorf("%s: %v, paused %v, events %+v", when, err, b.State.CleanupPaused, b.events)
		}
	}
	// This one is too old.
	if err := check(true); err != nil || !slices.Equal(b.repo.calls, []string{"check 100"}) || b.saved().CheckedAll.IsZero() {
		t.Errorf("error %v, calls %q, checked %v", err, b.repo.calls, b.State.CheckedAll)
	}
	b.repo.errs["backup /a"] = failure(restic.Damaged)
	b.tick(4 * time.Hour)
	refused("after damage")
	if err := check(false); err != nil {
		t.Error(err)
	}
	refused("after a check of a part")
	b.repo.errs["check 100"] = failure(restic.Damaged)
	check(true)
	refused("after a check that found damage")
	b.repo.errs["check 100"] = failure(restic.Offline)
	check(true)
	refused("after a check that failed")

	delete(b.repo.errs, "check 100")
	if err := check(true); err != nil || !b.saved().CleanupPaused || !b.saved().CheckedAll.Equal(b.now) {
		t.Errorf("error %v, state %+v", err, b.saved())
	}
	b.State = b.saved()
	if err := b.ResumeCleanup(false); err != nil || b.saved().CleanupPaused {
		t.Errorf("after a clean check: %v", err)
	}

	b.tick(5 * time.Hour) // the backup finds damage again
	refused("after new damage")
	if err := b.ResumeCleanup(true); err != nil || b.saved().CleanupPaused {
		t.Errorf("anyway: %v", err)
	}
}

// A person asks because they do not want to wait, also not after a failure.
func TestBackUpSoon(t *testing.T) {
	b := newBench(t, every4h("/a"), every4h("/b")).succeeded("/a", "/b").maintained()
	b.BackUpSoon("/b")
	b.repo.errs["backup /b"] = failure(restic.SourceMissing)
	b.wantCalls(time.Second, "backup /b")
	b.wantCalls(2 * time.Second) // asked once, done once
	b.BackUpSoon("/b")
	b.wantCalls(3*time.Second, "backup /b")
}

// A backup that lets others in goes on at the next Tick, until it is done.
func TestMore(t *testing.T) {
	b := newBench(t, every4h("/a")).succeeded("/a").maintained()
	b.BackUpSoon("/a")
	b.repo.more = true
	b.wantCalls(time.Minute, "backup /a")
	b.wantCalls(2*time.Minute, "backup /a")
	b.repo.more = false
	b.wantCalls(3*time.Minute, "backup /a")
	b.wantCalls(4 * time.Minute)
}

// When all backups of a folder were deleted, nothing of the old ones may count.
func TestForgetFolder(t *testing.T) {
	b := newBench(t, every4h("/a"), every4h("/b")).succeeded("/a", "/b").maintained()
	b.State.Folders["/gone"] = b.State.Folders["/a"]
	b.ForgetFolder("/gone")
	if _, left := b.saved().Folders["/gone"]; left {
		t.Error("a folder that is not in the configuration is still in the state")
	}
	b.wantCalls(time.Second) // nothing to do for it, or for the others

	b.ForgetFolder("/b")
	s := b.saved().Folders["/b"]
	if !s.LastSuccess.IsZero() || !s.NoSuccessSince.Equal(b.Engine.now()) || !b.hurry {
		t.Errorf("state %+v, hurry %v, at %v", s, b.hurry, b.Engine.now())
	}
	b.wantCalls(2*time.Second, "backup /b") // not first after 4 hours
}

// The backup that runs is not one of those that were deleted, and it must not look ended.
func TestForgetFolderDuringBackup(t *testing.T) {
	b := newBench(t, every4h("/a")).maintained()
	since := b.Engine.now().Add(-time.Hour)
	b.State.Folders = map[string]state.FolderState{"/a": {NoSuccessSince: since}}
	b.repo.during = func(string) {
		b.ForgetFolder("/a")
		if s := b.State; s.BackingUp != "/a" || !s.Folders["/a"].NoSuccessSince.Equal(since) {
			t.Errorf("backing up %q, state %+v", s.BackingUp, s.Folders["/a"])
		}
	}
	b.wantCalls(time.Second, "backup /a")
	if b.saved().Folders["/a"].LastSuccess.IsZero() {
		t.Error("the backup that ran does not count")
	}
}

// The last good backup may be newer than the interval, but the person wanted a new
// one, so the usual waits after a failure count, and not the interval.
func TestFailedBackUpSoonIsTriedAgain(t *testing.T) {
	for kind, wait := range map[restic.Kind]time.Duration{
		restic.Offline:       offlineRetryAfter,
		restic.SourceMissing: retryAfter[len(retryAfter)-1],
	} {
		b := newBench(t, every4h("/a")).succeeded("/a").maintained()
		b.repo.errs["backup /a"] = failure(kind)
		b.BackUpSoon("/a")
		b.wantCalls(time.Second, "backup /a")
		at := time.Second
		b.wantCalls(at + retryAfter[0] - time.Second)
		at += retryAfter[0]
		b.wantCalls(at, "backup /a")
		at += retryAfter[1]
		b.wantCalls(at, "backup /a")
		b.wantCalls(at + wait - time.Second)
		at += wait
		delete(b.repo.errs, "backup /a")
		b.wantCalls(at, "backup /a")
		b.wantCalls(at + 4*time.Hour - time.Second) // the interval counts again
	}
}

// The person is not told that it did not happen, so it must not be forgotten.
func TestBackUpSoonSurvivesStop(t *testing.T) {
	newRun := func(b *bench) *bench { // after a restart, with what was saved
		next := newBench(t, b.Cfg.Folders...)
		next.State, next.StatePath, next.now = b.saved(), b.StatePath, b.now
		return next
	}
	b := newBench(t, every4h("/a"), every4h("/b")).succeeded("/a", "/b").maintained()
	b.BackUpSoon("/b")

	b = newRun(b) // stopped before it began
	ctx, stop := context.WithCancel(t.Context())
	b.repo.during = func(string) { stop() }
	b.repo.errs["backup /b"] = failure(restic.Interrupted)
	if err := b.Tick(ctx); err != nil || !slices.Equal(b.repo.calls, []string{"backup /b"}) {
		t.Fatalf("error %v, calls %q", err, b.repo.calls)
	}

	b = newRun(b) // stopped halfway
	b.wantCalls(time.Second, "backup /b")
	b = newRun(b) // it is done
	b.wantCalls(2 * time.Second)
}

// What changed after the backup began may be missing from it.
func TestBackUpSoonDuringBackup(t *testing.T) {
	b := newBench(t, every4h("/a")).succeeded("/a").maintained()
	b.BackUpSoon("/a")
	b.repo.during = func(string) {
		if len(b.repo.calls) == 1 {
			b.BackUpSoon("/a")
		}
	}
	b.wantCalls(time.Second, "backup /a")
	b.repo.during = nil
	b.State = b.saved()
	b.wantCalls(2*time.Second, "backup /a")
	b.wantCalls(3 * time.Second)
}

func TestRunDoesNotWaitWhenAsked(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newBench(t, every4h("/a")).maintained()
		b.Now = time.Now
		ctx, cancel := context.WithCancel(t.Context())
		begin := time.Now()
		b.repo.during = func(string) {
			if len(b.repo.calls) == 2 {
				if waited := time.Since(begin); waited > 2*pollEvery {
					t.Errorf("waited %v", waited)
				}
				cancel()
			}
		}
		b.State.LastForget, b.State.LastPrune, b.State.LastCheck, b.State.LastTrial = begin, begin, begin, begin
		asked := false
		b.AfterTick = func(context.Context) {
			if !asked {
				asked = true
				b.BackUpSoon("/a")
			}
		}
		if err := b.Run(ctx); err != nil {
			t.Error(err)
		}
		if !slices.Equal(b.repo.calls, []string{"backup /a", "backup /a"}) {
			t.Errorf("calls %q", b.repo.calls)
		}
	})
}

// If the damage is found again in the same pass, that is a new problem.
func TestResumeCleanupDuringPass(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newBench(t, every4h("/a"), every4h("/b"))
		b.Now = time.Now
		b.repo.errs["backup /a"], b.repo.errs["backup /b"] = failure(restic.Damaged), failure(restic.Damaged)
		b.repo.during = func(call string) {
			if call == "backup /b" {
				time.Sleep(90 * time.Second)
			}
		}
		b.AfterTick = func(context.Context) {
			if err := b.ResumeCleanup(true); err != nil {
				t.Error(err)
			}
		}
		if err := b.Tick(t.Context()); err != nil {
			t.Error(err)
		}
		var got []bool
		for _, e := range b.events {
			if e.Problem == DamageProblem {
				got = append(got, e.Solved)
			}
		}
		if !slices.Equal(got, []bool{false, true, false}) || !b.State.CleanupPaused {
			t.Errorf("solved %v, paused %v", got, b.State.CleanupPaused)
		}
	})
}
