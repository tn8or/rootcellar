// SPDX-License-Identifier: MPL-2.0

package engine

import (
	"slices"
	"testing"
	"time"

	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/restic"
)

// A rule of the storage that protects the backups is no failure. Nothing waits, and nobody is
// told that something is wrong.
func TestRuleKeepsOldBackups(t *testing.T) {
	b := newBench(t, config.Folder{Path: "/a", Every: 10000 * time.Hour}).succeeded("/a").maintained()
	b.State.LastForget, b.State.LastPrune = time.Time{}, start.AddDate(0, 0, -7)
	b.State.LastCheck = start.AddDate(0, 0, -1)
	b.repo.errs["forget"], b.repo.errs["prune"] = failure(restic.KeptByTarget), failure(restic.KeptByTarget)
	b.wantCalls(0, "forget", "prune", "check 5")
	if len(b.events) > 0 {
		t.Errorf("events %+v", b.events)
	}
	if want := []string{ForgetJob, PruneJob}; !slices.Equal(b.saved().TargetKeeps, want) {
		t.Errorf("the storage keeps what %q wants to delete, want %q", b.saved().TargetKeeps, want)
	}
	if s := b.State; s.Forget.Failures.Count != 0 || !s.Forget.LastSuccess.IsZero() || !s.Forget.NoSuccessSince.Equal(start) {
		t.Errorf("forget: %+v", s.Forget)
	}
	b.wantCalls(time.Hour)
	b.wantCalls(24*time.Hour, "forget")

	// The owner takes the rule away.
	clear(b.repo.errs)
	b.wantCalls(7*24*time.Hour, "forget", "prune", "check 5")
	if len(b.State.TargetKeeps) > 0 || !b.State.Forget.LastSuccess.Equal(b.now) {
		t.Errorf("after the rule: %q, %+v", b.State.TargetKeeps, b.State.Forget)
	}
}

func TestBucketFailuresStopThePass(t *testing.T) {
	for _, kind := range []restic.Kind{restic.KeyRejected, restic.NoBucket, restic.LocksKept} {
		b := newBench(t, every4h("/a"), every4h("/b"))
		b.repo.errs["backup /a"] = failure(kind)
		b.wantEvents(0, Event{Problem: TargetProblem, Kind: kind})
		if !slices.Equal(b.repo.calls, []string{"backup /a"}) {
			t.Errorf("%v: calls %q", kind, b.repo.calls)
		}
		if got := ProblemNamed(kind.String()); got != TargetProblem {
			t.Errorf("%v is the problem %q", kind, got)
		}
		clear(b.repo.errs)
		b.maintained()
		b.wantEvents(5*time.Hour, Event{Problem: TargetProblem, Solved: true})
	}
}
