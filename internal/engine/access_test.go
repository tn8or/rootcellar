// SPDX-License-Identifier: MPL-2.0

package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/restic"
)

var (
	noAccess    = Event{Problem: AccessProblem, Kind: restic.NoFullAccess}
	accessGiven = Event{Problem: AccessProblem, Solved: true}
)

func TestAccessIsAskedForBeforeEachBackup(t *testing.T) {
	b := newBench(t, every4h("/a"), every4h("/b")).maintained()
	b.State.WithoutAccess = true
	refused, asked := true, 0
	b.Access = func() (string, bool) {
		asked++
		return "/Users/me/Library/Mail", refused
	}
	// One event in a pass, before the first backup, which still runs.
	b.repo.during = func(string) {
		if len(b.events) != 1 || !b.saved().NoFullAccess {
			t.Errorf("events %+v during a backup", b.events)
		}
	}
	b.wantEvents(0, noAccess)
	b.repo.during = nil
	if len(b.repo.calls) != 2 || asked != 2 {
		t.Errorf("calls %q, asked %d times", b.repo.calls, asked)
	}
	for _, folder := range []string{"/a", "/b"} {
		if f := b.saved().Folders[folder]; !f.LastSuccess.Equal(start) || f.Failures.Count > 0 {
			t.Errorf("%s: %+v", folder, f)
		}
	}
	b.wantEvents(time.Hour) // no backup is due, and the problem is not solved
	b.wantEvents(4*time.Hour, noAccess)
	b.State = b.saved()
	refused = false
	b.wantEvents(5 * time.Hour)
	b.wantEvents(8*time.Hour, accessGiven)
	b.wantEvents(12 * time.Hour)
	if b.saved().NoFullAccess {
		t.Error("it is still in the state")
	}
}

// Until the first backup has begun, macOS would ask about one folder after the other.
func TestFirstBackupWaitsForAccess(t *testing.T) {
	waits := Event{Problem: AccessProblem, Kind: restic.WaitsForAccess}
	for name, tc := range map[string]struct {
		then func(b *bench, refused *bool)
		want []Event
	}{
		"given":            {func(_ *bench, refused *bool) { *refused = false }, []Event{accessGiven}},
		"without":          {func(b *bench, _ *bool) { b.GoOnWithoutAccess() }, []Event{noAccess}},
		"asked for backup": {func(b *bench, _ *bool) { b.BackUpSoon("/b") }, []Event{noAccess}},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t, every4h("/a"), every4h("/b"))
			refused := true
			b.Access = func() (string, bool) { return "/Users/me/Library/Mail", refused }
			b.wantEvents(0, waits)
			b.wantEvents(24*time.Hour, waits)
			if len(b.repo.calls) > 0 {
				t.Fatalf("calls %q", b.repo.calls)
			}
			b.State = b.saved() // as after a restart
			tc.then(b, &refused)
			b.wantEvents(25*time.Hour, tc.want...)
			backups := 0
			for _, call := range b.repo.calls {
				if strings.HasPrefix(call, "backup") {
					backups++
				}
			}
			if backups != 2 {
				t.Errorf("calls %q", b.repo.calls)
			}
		})
	}
}

// Whoever has turned the access on starts the job again, and must not wait for the next
// backup to see that it worked.
func TestAccessIsAskedForWhenRunStarts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newBench(t, every4h("/a")).maintained().succeeded("/a")
		b.Now = time.Now
		b.now = time.Now()
		b.maintained().succeeded("/a")
		for _, tc := range []struct {
			refused bool
			want    []Event
		}{{true, []Event{noAccess}}, {false, []Event{accessGiven}}, {false, nil}} {
			asked := 0
			b.events = nil
			b.Access = func() (string, bool) { asked++; return "/Users/me/Library/Mail", tc.refused }
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
			if err := b.Run(ctx); err != nil {
				t.Error(err)
			}
			cancel()
			if len(b.repo.calls) > 0 || asked != 1 {
				t.Errorf("calls %q, asked %d times", b.repo.calls, asked)
			}
			if len(b.events) != len(tc.want) {
				t.Fatalf("events %+v, want %+v", b.events, tc.want)
			}
			for i, want := range tc.want {
				b.events[i].Text = ""
				if b.events[i] != want {
					t.Errorf("event %+v, want %+v", b.events[i], want)
				}
			}
		}
	})
}

// A folder that is there but closed is not a disk that is gone, and does not come back.
func TestTargetRefused(t *testing.T) {
	target := filepath.Join(t.TempDir(), "backup")
	if err := os.Mkdir(target, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(target, 0o700) })
	if _, err := os.ReadDir(target); err == nil {
		t.Skip("root, and everybody on Windows, can read it")
	}
	err := BlameTarget(config.Target{Path: target}, failure(restic.Unknown))
	if restic.KindOf(err) != restic.TargetRefused || !strings.Contains(err.Error(), target) || !strings.Contains(err.Error(), "refuses") {
		t.Errorf("kind %s: %v", restic.KindOf(err), err)
	}
}

func TestTargetRefusedEvents(t *testing.T) {
	// CannotStart is when the target is not safe for the service on Windows.
	for _, kind := range []restic.Kind{restic.TargetRefused, restic.CannotStart} {
		b := newBench(t, every4h("/a"), every4h("/b")).maintained()
		b.repo.errs["backup /a"] = failure(kind)
		b.wantEvents(0, Event{Problem: TargetProblem, Kind: kind})
		if len(b.repo.calls) != 1 {
			t.Errorf("%s: the same would happen to the others: %q", kind, b.repo.calls)
		}
		clear(b.repo.errs)
		b.wantEvents(time.Hour, Event{Problem: TargetProblem, Solved: true})
	}
}
