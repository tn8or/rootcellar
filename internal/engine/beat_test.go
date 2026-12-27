// SPDX-License-Identifier: MPL-2.0

package engine

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/restic"
	"github.com/tn8or/rootcellar/internal/state"
)

func TestBeatDuringOperation(t *testing.T) {
	for _, name := range []string{"backup /a", "forget", "prune", "check 5", "snapshots"} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b := newBench(t, every4h("/a"))
				b.Now = time.Now
				b.repo.during = func(call string) {
					if call == name {
						time.Sleep(5*time.Minute + 30*time.Second)
					}
				}
				beats := 0
				b.AfterTick = func(context.Context) {
					beats++
					saved := b.saved()
					if want := time.Duration(beats) * time.Minute; saved.Running != want || b.State.Running != want {
						t.Errorf("beat %d: running for %v, saved %v", beats, b.State.Running, saved.Running)
					}
					backingUp := ""
					if name == "backup /a" {
						backingUp = "/a"
					}
					if b.State.BackingUp != backingUp {
						t.Errorf("backing up %q", b.State.BackingUp)
					}
				}
				if err := b.Tick(t.Context()); err != nil {
					t.Error(err)
				}
				if beats != 5 || b.State.BackingUp != "" {
					t.Errorf("%d beats, then backing up %q", beats, b.State.BackingUp)
				}
				if len(b.repo.calls) != 5 {
					t.Errorf("calls %q", b.repo.calls)
				}
			})
		})
	}
}

func TestCancelDuringOperation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newBench(t, every4h("/a"))
		b.Now = time.Now
		ctx, cancel := context.WithCancel(t.Context())
		b.repo.during = func(string) { // restic needs a while to stop
			<-ctx.Done()
			time.Sleep(3 * time.Minute)
		}
		b.repo.errs["backup /a"] = failure(restic.Interrupted)
		b.AfterTick = func(context.Context) {
			if ctx.Err() != nil {
				t.Error("AfterTick after the end")
			}
		}
		begin := time.Now()
		time.AfterFunc(90*time.Second, cancel)
		if err := b.Tick(ctx); err != nil || time.Since(begin) != 4*time.Minute+30*time.Second {
			t.Errorf("error %v after %v", err, time.Since(begin))
		}
		if len(b.repo.calls) != 1 || len(b.events) != 0 {
			t.Errorf("calls %q, events %+v", b.repo.calls, b.events)
		}
	})
}

func TestRunningTime(t *testing.T) {
	b := newBench(t, every4h("/a")).succeeded("/a").maintained()
	want := func(after, running time.Duration) {
		t.Helper()
		b.tick(after)
		if got := b.saved().Running; got != running {
			t.Errorf("after %v: running for %v, want %v", after, got, running)
		}
	}
	want(0, 0)
	want(time.Minute, time.Minute)
	want(3*time.Minute, 3*time.Minute)
	want(2*time.Hour, 5*time.Minute) // it slept
	want(time.Hour, 5*time.Minute)   // the clock was set back
	want(time.Hour+time.Minute, 6*time.Minute)

	e := *b.Engine
	b.Engine = &Engine{Cfg: e.Cfg, State: b.saved(), StatePath: e.StatePath, Repo: e.Repo, Now: e.Now, Report: e.Report}
	want(3*time.Hour, 6*time.Minute) // it was shut down
	want(3*time.Hour+time.Minute, 7*time.Minute)
}

func TestAttemptIsSavedAtItsStart(t *testing.T) {
	b := newBench(t, every4h("/a"))
	attempts := map[string]func(s *state.State) time.Time{
		"backup /a": func(s *state.State) time.Time { return s.Folders["/a"].LastAttempt },
		"forget":    func(s *state.State) time.Time { return s.Forget.LastAttempt },
		"prune":     func(s *state.State) time.Time { return s.Prune.LastAttempt },
		"check 5":   func(s *state.State) time.Time { return s.Check.LastAttempt },
		"snapshots": func(s *state.State) time.Time { return s.Trial.LastAttempt },
	}
	b.repo.during = func(call string) {
		if got := attempts[call](b.saved()); !got.Equal(b.now) {
			t.Errorf("%s: saved %v, want %v", call, got, b.now)
		}
		delete(attempts, call)
		b.now = b.now.Add(time.Second)
	}
	b.tick(0)
	if len(attempts) != 0 {
		t.Errorf("not called: %v", attempts)
	}
}

// What is overdue is counted from the end of the last success or, before there is
// one, from when it first could have run.
func TestNoSuccessSince(t *testing.T) {
	b := newBench(t, every4h("/a"), every4h("/b"))
	want := func(got, since time.Time) {
		t.Helper()
		if !got.Equal(since) {
			t.Errorf("counts from %v, want %v", got, since)
		}
	}
	b.repo.errs["backup /a"] = failure(restic.Offline)
	b.repo.during = func(string) { // also if the machine stops before it ends
		want(b.saved().Folders["/a"].NoSuccessSince, start)
		want(b.saved().Folders["/b"].NoSuccessSince, start)
	}
	b.tick(0)
	b.repo.during = nil
	want(b.saved().Check.NoSuccessSince, time.Time{}) // there is nothing to check

	b.repo.errs["check 5"] = failure(restic.Damaged)
	b.tick(time.Hour)
	b.tick(time.Hour + time.Minute)
	b.tick(time.Hour + 2*time.Minute)
	s := b.saved()
	want(s.Folders["/a"].NoSuccessSince, start)
	want(s.Folders["/b"].NoSuccessSince, start.Add(time.Hour+time.Minute))
	want(s.Forget.NoSuccessSince, start.Add(time.Hour+time.Minute))
	want(s.Check.NoSuccessSince, start.Add(time.Hour+2*time.Minute))
	if s.Forget.LastSuccess.IsZero() || !s.Check.LastSuccess.IsZero() || s.LastCheck.IsZero() {
		t.Errorf("forget %+v, check %+v at %v", s.Forget, s.Check, s.LastCheck)
	}

	delete(b.repo.errs, "backup /a")
	b.repo.during = func(string) { b.now = b.now.Add(96 * time.Hour) }
	b.tick(20 * time.Hour)
	b.repo.during = nil
	want(b.State.Folders["/a"].NoSuccessSince, b.State.Folders["/a"].LastAttempt)

	// The clock is set back.
	b.tick(30 * time.Minute)
	want(b.saved().Check.NoSuccessSince, start.Add(30*time.Minute))
}

// An attempt that was stopped is newer than the last failure.
func TestTimeOfFailure(t *testing.T) {
	b := newBench(t, every4h("/a")).succeeded("/a").maintained()
	b.State.LastPrune = time.Time{}
	b.repo.errs["prune"] = failure(restic.Offline)
	b.repo.during = func(string) { b.now = b.now.Add(time.Minute) }
	b.tick(0)
	if s := b.saved().Prune; !s.Failures.At.Equal(start.Add(time.Minute)) || !s.LastAttempt.Equal(s.Failures.At) {
		t.Errorf("failed: %+v", s)
	}
	ctx, cancel := context.WithCancel(t.Context())
	b.repo.during = func(string) { cancel() }
	b.now = start.Add(time.Hour)
	b.Tick(ctx)
	if s := b.saved().Prune; !s.Failures.At.Equal(start.Add(time.Minute)) || !s.LastAttempt.Equal(b.now) {
		t.Errorf("stopped: %+v", s)
	}
}

func TestNewestFailure(t *testing.T) {
	b := newBench(t, every4h("/a")).succeeded("/a")
	b.State.Folders["/a"] = state.FolderState{LastSuccess: start.Add(-5 * time.Hour)}
	want := func(f state.Failures, newest, kind string) {
		t.Helper()
		if f.Newest != newest || f.Kind != kind || (f.Text != "") != (kind != "") {
			t.Errorf("got %+v, want newest %q of kind %s", f, newest, kind)
		}
	}
	b.repo.errs["backup /a"] = failure(restic.TargetFull)
	b.tick(0)
	want(b.saved().Folders["/a"].Failures, "target", "target-full")
	b.repo.errs["backup /a"] = failure(restic.SourceMissing)
	b.repo.errs["forget"] = failure(restic.Locked)
	b.tick(time.Hour)
	want(b.saved().Folders["/a"].Failures, "folder:/a", "source-missing")
	want(b.saved().Forget.Failures, "", "locked") // it is no problem by itself
	clear(b.repo.errs)
	b.tick(4 * time.Hour)
	want(b.saved().Folders["/a"].Failures, "", "")
	want(b.saved().Forget.Failures, "", "")
}

// What the first folder solves must not wait for the second, which can take weeks.
func TestSolvedBeforeNextOperation(t *testing.T) {
	b := newBench(t, every4h("/a"), every4h("/b"))
	b.repo.errs["backup /a"] = failure(restic.AuthRejected)
	b.tick(0)
	clear(b.repo.errs)
	during := map[string]int{}
	b.repo.during = func(call string) { during[call] = len(b.events) }
	b.wantEvents(time.Hour, Event{Problem: "target", Solved: true})
	if during["backup /a"] != 0 || during["backup /b"] != 1 {
		t.Errorf("events before each call: %v", during)
	}
}

func TestTargetFullForSome(t *testing.T) {
	b := newBench(t, every4h("/a"), every4h("/b"), every4h("/c")).maintained()
	full := Event{Problem: "target", Kind: restic.TargetFull}
	solved := Event{Problem: "target", Solved: true}
	b.repo.errs["backup /a"] = failure(restic.TargetFull)
	b.repo.errs["backup /b"] = failure(restic.TargetFull)
	b.wantEvents(0, full)
	b.wantEvents(time.Minute, full)
	b.wantEvents(2 * time.Minute) // the third one works
	delete(b.repo.errs, "backup /a")
	b.wantEvents(10*time.Minute, full)
	b.Cfg.Folders = []config.Folder{every4h("/a"), every4h("/c")}
	b.wantEvents(11*time.Minute, solved)

	// The upkeep can find it full too.
	b = newBench(t, every4h("/a")).succeeded("/a").maintained()
	b.State.LastPrune = time.Time{}
	b.repo.errs["prune"] = failure(restic.TargetFull)
	b.wantEvents(0, full)
	b.wantEvents(5*time.Minute, full)
	delete(b.repo.errs, "prune")
	b.wantEvents(time.Hour, solved)
}
