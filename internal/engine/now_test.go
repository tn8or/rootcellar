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
	if err := b.CheckNow(t.Context()); err != nil || !slices.Equal(b.repo.calls, []string{"check 5"}) {
		t.Errorf("error %v, calls %q", err, b.repo.calls)
	}
	b.repo.errs["check 5"] = failure(restic.Damaged)
	if err := b.CheckNow(t.Context()); restic.KindOf(err) != restic.Damaged {
		t.Errorf("error %v", err)
	}
	if !b.saved().CleanupPaused || len(b.events) != 1 || b.events[0].Problem != DamageProblem {
		t.Errorf("paused %v, events %+v", b.State.CleanupPaused, b.events)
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
			if err := b.ResumeCleanup(); err != nil {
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
