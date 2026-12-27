// SPDX-License-Identifier: MPL-2.0

package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/restic"
	"github.com/tn8or/rootcellar/internal/state"
)

var _ Repo = (*restic.Repo)(nil)

var start = time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)

func failure(kind restic.Kind) error {
	return &restic.Error{Kind: kind, ExitCode: 1, Message: "it failed"}
}

// fakeRepo records the calls. An error in errs, by the name of the call, is
// returned until it is removed.
type fakeRepo struct {
	calls      []string
	errs       map[string]error
	unreadable []restic.FileError
	during     func(call string) // called while the call runs
	excludes   []string

	snapshots []restic.Snapshot
	nodes     map[string][]restic.Node // by snapshot ID
	restore   func(item, target string) error
}

func (f *fakeRepo) call(name string) error {
	f.calls = append(f.calls, name)
	if f.during != nil {
		f.during(name)
	}
	return f.errs[name]
}

func (f *fakeRepo) Backup(_ context.Context, folder string, excludes []string) (restic.BackupResult, error) {
	f.excludes = excludes
	if err := f.call("backup " + folder); err != nil {
		return restic.BackupResult{}, err
	}
	return restic.BackupResult{SnapshotID: "1", Unreadable: f.unreadable}, nil
}

func (f *fakeRepo) Forget(_ context.Context, keepAllDays, keepMonthly int) error {
	if keepAllDays != 90 || keepMonthly != 12 {
		return fmt.Errorf("forget with %d and %d", keepAllDays, keepMonthly)
	}
	return f.call("forget")
}

func (f *fakeRepo) Prune(context.Context) error { return f.call("prune") }

func (f *fakeRepo) Check(_ context.Context, readPercent int) error {
	return f.call(fmt.Sprintf("check %d", readPercent))
}

func (f *fakeRepo) Snapshots(_ context.Context, folder string) ([]restic.Snapshot, error) {
	return f.snapshots, f.call("snapshots" + folder)
}

func (f *fakeRepo) List(_ context.Context, id string) ([]restic.Node, error) {
	return slices.Clone(f.nodes[id]), f.call("list " + id)
}

func (f *fakeRepo) Restore(_ context.Context, id, item, target string) error {
	if err := f.call("restore " + id + " " + item); err != nil || f.restore == nil {
		return err
	}
	return f.restore(item, target)
}

type bench struct {
	*Engine
	t      *testing.T
	repo   *fakeRepo
	now    time.Time
	events []Event
}

// newBench returns an engine that is ready for backups of the folders.
func newBench(t *testing.T, folders ...config.Folder) *bench {
	b := &bench{t: t, now: start, repo: &fakeRepo{errs: map[string]error{}}}
	b.Engine = &Engine{
		Cfg:       &config.Config{Folders: folders, Retention: config.Retention{KeepAllDays: 90, KeepMonthly: 12}},
		State:     &state.State{MachineID: "m", RecoveryConfirmed: true},
		StatePath: filepath.Join(t.TempDir(), "state.json"),
		Repo:      b.repo,
		Now:       func() time.Time { return b.now },
		Report:    func(e Event) { b.events = append(b.events, e) },
	}
	return b
}

func every4h(path string) config.Folder { return config.Folder{Path: path, Every: 4 * time.Hour} }

// tick runs a pass at the given time after start, and returns its calls and events.
func (b *bench) tick(after time.Duration) ([]string, []Event) {
	b.t.Helper()
	b.now, b.repo.calls, b.events = start.Add(after), nil, nil
	if err := b.Tick(b.t.Context()); err != nil {
		b.t.Error(err)
	}
	return b.repo.calls, b.events
}

func (b *bench) wantCalls(after time.Duration, want ...string) {
	b.t.Helper()
	if got, _ := b.tick(after); !slices.Equal(got, want) {
		b.t.Errorf("after %v: calls %q, want %q", after, got, want)
	}
}

// wantEvents compares everything but the text.
func (b *bench) wantEvents(after time.Duration, want ...Event) {
	b.t.Helper()
	_, got := b.tick(after)
	got = slices.Clone(got)
	for i := range got {
		if got[i].Text == "" != got[i].Solved {
			b.t.Errorf("after %v: text %q in %+v", after, got[i].Text, got[i])
		}
		got[i].Text = ""
	}
	if !slices.Equal(got, want) {
		b.t.Errorf("after %v: events %+v, want %+v", after, got, want)
	}
}

// maintained marks cleanup and trial as just done, so that only backups are due.
func (b *bench) maintained() *bench {
	b.State.LastForget, b.State.LastPrune, b.State.LastCheck, b.State.LastTrial = b.now, b.now, b.now, b.now
	return b
}

// succeeded marks the folders as just backed up.
func (b *bench) succeeded(paths ...string) *bench {
	if b.State.Folders == nil {
		b.State.Folders = map[string]state.FolderState{}
	}
	for _, p := range paths {
		b.State.Folders[p] = state.FolderState{LastSuccess: b.now, LastAttempt: b.now}
	}
	return b
}

func (b *bench) saved() *state.State {
	b.t.Helper()
	s, err := state.Load(b.StatePath)
	if err != nil {
		b.t.Fatal(err)
	}
	return s
}

func TestNoBackupBeforeConfirmation(t *testing.T) {
	b := newBench(t, every4h("/a"))
	b.State.RecoveryConfirmed = false
	if err := b.Tick(t.Context()); !errors.Is(err, ErrNotConfirmed) {
		t.Errorf("Tick: %v", err)
	}
	if err := b.Run(t.Context()); !errors.Is(err, ErrNotConfirmed) {
		t.Errorf("Run: %v", err)
	}
	if len(b.repo.calls)+len(b.events) != 0 {
		t.Errorf("calls %q, events %+v", b.repo.calls, b.events)
	}
}

func TestDue(t *testing.T) {
	b := newBench(t, every4h("/a"))
	for _, tc := range []struct {
		name string
		last time.Time
		want bool
	}{
		{"never", time.Time{}, true},
		{"3h59m ago", start.Add(-4*time.Hour + time.Minute), false},
		{"4h ago", start.Add(-4 * time.Hour), true},
		{"now", start, false},
		{"in the future", start.Add(time.Minute), true},
		{"far in the future", start.AddDate(10, 0, 0), true},
	} {
		b.State.Folders = map[string]state.FolderState{"/a": {LastSuccess: tc.last, LastAttempt: tc.last}}
		if got := len(b.Due(start)) == 1; got != tc.want {
			t.Errorf("%s: due %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestDueOrder(t *testing.T) {
	b := newBench(t, every4h("/recent"), every4h("/5h"), config.Folder{Path: "/26h", Every: 24 * time.Hour},
		every4h("/never 1"), every4h("/never 2"), every4h("/9h"))
	b.State.Folders = map[string]state.FolderState{
		"/recent": {LastSuccess: start.Add(-time.Hour)},
		"/5h":     {LastSuccess: start.Add(-5 * time.Hour)},
		"/26h":    {LastSuccess: start.Add(-26 * time.Hour)},
		"/9h":     {LastSuccess: start.Add(-9 * time.Hour)},
	}
	var got []string
	for _, f := range b.Due(start) {
		got = append(got, f.Path)
	}
	// By the time since they became due, not since the last success.
	if want := []string{"/never 1", "/never 2", "/9h", "/26h", "/5h"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestBackupIsSaved(t *testing.T) {
	folder := every4h("/a")
	folder.Exclude = []string{"y"}
	b := newBench(t, folder).maintained()
	b.Cfg.Exclude = []string{"x"}
	b.repo.during = func(string) { b.now = b.now.Add(3 * time.Hour) }
	b.wantCalls(0, "backup /a")
	if !slices.Equal(b.repo.excludes, []string{"x", "y"}) {
		t.Errorf("excludes %q", b.repo.excludes)
	}
	// What changed after the start may be missing, so the next one counts from there.
	f := b.saved().Folders["/a"]
	if !f.LastSuccess.Equal(start) || !f.LastAttempt.Equal(start.Add(3*time.Hour)) {
		t.Errorf("saved %+v", f)
	}
	b.wantCalls(4*time.Hour - time.Minute)
	b.wantCalls(4*time.Hour, "backup /a")
}

func TestBackoff(t *testing.T) {
	for name, tc := range map[string]struct {
		kind     restic.Kind
		attempts []time.Duration // minutes
	}{
		"unreadable": {restic.SourceUnreadable, []time.Duration{0, 5, 20, 80, 140, 200}},
		"offline":    {restic.Offline, []time.Duration{0, 5, 20, 35, 50, 65, 80, 95}},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t, every4h("/a"))
			b.repo.errs["backup /a"] = failure(tc.kind)
			var got []time.Duration
			end := tc.attempts[len(tc.attempts)-1]
			for minute := range end + 1 {
				if calls, _ := b.tick(minute * time.Minute); len(calls) > 0 {
					got = append(got, minute)
				}
			}
			if !slices.Equal(got, tc.attempts) {
				t.Errorf("attempts at minutes %d, want %d", got, tc.attempts)
			}
			f := b.State.Folders["/a"]
			if !f.LastSuccess.IsZero() || !f.LastAttempt.Equal(b.now) {
				t.Errorf("state %+v", f)
			}

			// A success starts over.
			delete(b.repo.errs, "backup /a")
			b.maintained().succeeded()
			b.wantCalls(10*time.Hour, "backup /a")
			b.repo.errs["backup /a"] = failure(tc.kind)
			b.wantCalls(14*time.Hour, "backup /a")
			b.wantCalls(14*time.Hour + 4*time.Minute)
			b.wantCalls(14*time.Hour+5*time.Minute, "backup /a")
		})
	}
}

// A restart must not start the waits over.
func TestBackoffSurvivesRestart(t *testing.T) {
	b := newBench(t, every4h("/a"))
	b.repo.errs["backup /a"] = failure(restic.Unknown)
	b.wantCalls(0, "backup /a")
	b.wantCalls(5*time.Minute, "backup /a")
	b.State = b.saved()
	b.wantCalls(19 * time.Minute)
	b.wantCalls(20*time.Minute, "backup /a")
}

func TestClockSetBack(t *testing.T) {
	b := newBench(t, every4h("/a"))
	for _, name := range []string{"backup /a", "forget", "prune", "check 5", "snapshots"} {
		b.repo.errs[name] = failure(restic.Unknown)
	}
	b.wantCalls(0, "backup /a")
	b.wantCalls(-time.Hour, "backup /a")

	clear(b.repo.errs)
	b = newBench(t, every4h("/a"))
	b.now = start.AddDate(1, 0, 0)
	b.maintained().succeeded("/a")
	all := []string{"backup /a", "forget", "prune", "check 5", "snapshots"}
	b.wantCalls(0, all...)
	b.wantCalls(time.Minute)

	// The check must not follow a cleanup from the future every minute.
	b.State.LastPrune, b.State.CleanupPaused = start.AddDate(1, 0, 0), true
	b.wantCalls(2 * time.Minute)

	// A failed cleanup in the future does not block either.
	b = newBench(t, every4h("/a")).maintained().succeeded("/a")
	b.State.LastForget = time.Time{}
	b.repo.errs["forget"] = failure(restic.Unknown)
	b.wantCalls(time.Hour, "forget")
	b.wantCalls(30*time.Minute, "forget")
}

func TestOfflineStopsPass(t *testing.T) {
	for _, kind := range []restic.Kind{restic.Offline, restic.AuthRejected, restic.HostKeyChanged,
		restic.TargetFull, restic.WrongPassword, restic.NoRepository} {
		b := newBench(t, every4h("/a"), every4h("/b"), every4h("/c")).succeeded("/c")
		b.repo.errs["backup /a"] = failure(kind)
		b.wantCalls(0, "backup /a")
	}
	for _, kind := range []restic.Kind{restic.Unknown, restic.Locked, restic.SourceMissing, restic.SourceUnreadable,
		restic.SourceExcluded, restic.Damaged} {
		b := newBench(t, every4h("/a"), every4h("/b")).maintained()
		b.repo.errs["backup /a"] = failure(kind)
		b.wantCalls(0, "backup /a", "backup /b")
	}
}

func TestCleanupOrder(t *testing.T) {
	const day = 24 * time.Hour
	b := newBench(t, config.Folder{Path: "/a", Every: 1000 * day})
	b.repo.errs["backup /a"] = failure(restic.SourceMissing)
	b.wantCalls(0, "backup /a") // nothing to clean, check or try yet
	delete(b.repo.errs, "backup /a")
	b.wantCalls(time.Hour, "backup /a", "forget", "prune", "check 5", "snapshots")
	b.wantCalls(day + 59*time.Minute)
	for n := range 30 {
		want := []string{"forget"}
		if (n+1)%7 == 0 {
			want = append(want, "prune", "check 5")
		}
		if n+1 == 30 {
			want = append(want, "snapshots")
		}
		b.wantCalls(time.Duration(n+1)*day+time.Hour, want...)
	}
}

func TestDamagePausesCleanup(t *testing.T) {
	const day = 24 * time.Hour
	for _, damaged := range []string{"backup /a", "forget", "prune", "check 5", "snapshots"} {
		t.Run(damaged, func(t *testing.T) {
			b := newBench(t, every4h("/a"), every4h("/b"))
			b.repo.errs[damaged] = failure(restic.Damaged)
			b.tick(0)
			if !b.State.CleanupPaused || !b.saved().CleanupPaused {
				t.Fatal("cleanup is not paused")
			}
			clear(b.repo.errs)
			count := map[string]int{}
			for n := range 40 {
				calls, _ := b.tick(time.Duration(n+1) * day)
				for _, c := range calls {
					count[c]++
				}
			}
			if count["backup /a"] != 40 || count["forget"] != 0 || count["prune"] != 0 || count["check 5"] == 0 || count["snapshots"] == 0 {
				t.Errorf("calls %v", count)
			}
			if !b.State.CleanupPaused {
				t.Error("cleanup was resumed")
			}
			b.State.CleanupPaused = false
			b.wantCalls(40*day+time.Hour, "forget", "prune", "check 5")
		})
	}
}

func TestOtherFailuresDoNotPauseCleanup(t *testing.T) {
	for kind := restic.Unknown; kind <= restic.NotInSnapshot; kind++ {
		if kind == restic.Damaged {
			continue
		}
		for _, name := range []string{"backup /a", "forget", "prune", "check 5", "snapshots"} {
			b := newBench(t, every4h("/a"), every4h("/b"))
			b.repo.errs[name] = failure(kind)
			for minute := range 10 {
				b.tick(time.Duration(minute) * time.Minute)
			}
			if b.State.CleanupPaused {
				t.Errorf("%s with kind %d paused cleanup", name, kind)
			}
		}
	}
}

func TestMaintenanceBackoff(t *testing.T) {
	for _, name := range []string{"forget", "prune", "check 5", "snapshots"} {
		for kind, want := range map[restic.Kind][]int{
			restic.Unknown: {0, 5, 20, 80},
			restic.Offline: {0, 5, 20, 35, 50, 65, 80},
		} {
			b := newBench(t, every4h("/a")).succeeded("/a")
			b.repo.errs[name] = failure(kind)
			var got []int
			for minute := range 81 {
				calls, _ := b.tick(time.Duration(minute) * time.Minute)
				if slices.Contains(calls, name) {
					got = append(got, minute)
				}
			}
			// The ones before it run in the same pass.
			if !slices.Equal(got, want) {
				t.Errorf("%s with kind %d at minutes %v, want %v", name, kind, got, want)
			}
		}
	}
}

// Damage is an answer, so the check does not read 5 percent again every hour,
// and the trial does not go on until it finds a file that is fine.
func TestDamageIsNotLookedForAgain(t *testing.T) {
	for name, days := range map[string]int{"check 5": 7, "snapshots": 30} {
		b := newBench(t, config.Folder{Path: "/a", Every: 10000 * time.Hour}).succeeded("/a").maintained()
		b.State.LastCheck, b.State.LastTrial = start, start
		if name == "check 5" {
			b.State.LastCheck = time.Time{}
		} else {
			b.State.LastTrial = time.Time{}
		}
		b.repo.errs[name] = failure(restic.Damaged)
		b.wantCalls(0, name)
		for hour := 1; hour < days*24; hour++ {
			if calls, _ := b.tick(time.Duration(hour) * time.Hour); slices.Contains(calls, name) {
				t.Fatalf("%s again after %d hours", name, hour)
			}
		}
		if calls, _ := b.tick(time.Duration(days) * 24 * time.Hour); !slices.Contains(calls, name) {
			t.Errorf("no %s after %d days", name, days)
		}
	}
}

// If the check could not run after the space was freed, it still has to.
func TestCheckFollowsPrune(t *testing.T) {
	b := newBench(t, config.Folder{Path: "/a", Every: 10000 * time.Hour}).succeeded("/a").maintained()
	b.State.LastPrune = start.AddDate(0, 0, -7)
	b.State.LastCheck = start.AddDate(0, 0, -1)
	b.repo.errs["check 5"] = failure(restic.Offline)
	b.wantCalls(0, "prune", "check 5")
	delete(b.repo.errs, "check 5")
	b.wantCalls(5*time.Minute, "check 5")
	b.wantCalls(6 * time.Minute)
}

func TestEvents(t *testing.T) {
	b := newBench(t, every4h("/a"), every4h("/b")).maintained()
	b.State.LastForget = start.AddDate(1, 0, 0) // due, as it is in the future
	folderA := Event{Problem: "folder:/a", Kind: restic.SourceMissing, Folder: "/a"}
	b.repo.errs["backup /a"] = failure(restic.SourceMissing)
	b.repo.errs["forget"] = failure(restic.TargetFull)
	forget := Event{Problem: "repository", Kind: restic.TargetFull}
	b.wantEvents(0, folderA, forget)
	if text := b.events[0].Text; !strings.Contains(text, "it failed") {
		t.Errorf("text %q", text)
	}
	b.wantEvents(time.Minute)
	b.wantEvents(5*time.Minute, folderA, forget)

	// The folder now has another problem. Neither is solved until it is backed up.
	b.repo.errs["backup /a"] = failure(restic.NoRepository)
	b.wantEvents(20*time.Minute, Event{Problem: "repository", Kind: restic.NoRepository})
	delete(b.repo.errs, "forget")
	b.wantEvents(21 * time.Minute)
	if !b.State.LastForget.Equal(b.now) {
		t.Error("forget did not run")
	}
	delete(b.repo.errs, "backup /a")
	b.wantEvents(80*time.Minute,
		Event{Problem: "folder:/a", Folder: "/a", Solved: true},
		Event{Problem: "repository", Solved: true})
	b.wantEvents(81 * time.Minute)
	b.wantEvents(10 * time.Hour)
}

func TestTrialEvents(t *testing.T) {
	for kind, want := range map[restic.Kind]string{
		restic.Damaged: "trial", restic.Offline: "trial", restic.Unknown: "trial",
		restic.WrongPassword: "repository", restic.NoRepository: "repository",
	} {
		b := newBench(t, every4h("/a")).succeeded("/a").maintained()
		b.State.LastTrial = time.Time{}
		b.repo.errs["snapshots"] = failure(kind)
		b.wantEvents(0, Event{Problem: want, Kind: kind})
		delete(b.repo.errs, "snapshots")
		if kind == restic.Damaged {
			b.wantEvents(time.Hour)
		}
		b.succeeded("/a")
		b.wantEvents(31*24*time.Hour, Event{Problem: want, Solved: true})
	}
}

// Two folders that find the same damage are one problem, and it is solved when
// both have worked again.
func TestOneEventPerProblemAndPass(t *testing.T) {
	b := newBench(t, every4h("/a"), every4h("/b")).maintained()
	b.repo.errs["backup /a"] = failure(restic.Damaged)
	b.repo.errs["backup /b"] = failure(restic.Damaged)
	b.wantEvents(0, Event{Problem: "repository", Kind: restic.Damaged})
	delete(b.repo.errs, "backup /a")
	b.wantEvents(5*time.Minute, Event{Problem: "repository", Kind: restic.Damaged})
	delete(b.repo.errs, "backup /b")
	b.wantEvents(20*time.Minute, Event{Problem: "repository", Solved: true})

	// One part of the cleanup works again, and the next one fails.
	b = newBench(t, every4h("/a")).succeeded("/a").maintained()
	b.State.LastForget, b.State.LastPrune = time.Time{}, time.Time{}
	b.repo.errs["forget"] = failure(restic.Unknown)
	b.State.Prune.Failures = state.Failures{Count: 1}
	b.State.Prune.LastAttempt = start
	b.wantEvents(0, Event{Problem: "repository", Kind: restic.Unknown})
	delete(b.repo.errs, "forget")
	b.repo.errs["prune"] = failure(restic.Locked)
	b.wantEvents(5*time.Minute, Event{Problem: "repository", Kind: restic.Locked})
	delete(b.repo.errs, "prune")
	b.wantEvents(20*time.Minute, Event{Problem: "repository", Solved: true})
}

// A success that was saved just before the machine stopped is still reported.
func TestSolvedAfterRestart(t *testing.T) {
	b := newBench(t, every4h("/a")).succeeded("/a").maintained()
	b.repo.errs["backup /a"] = failure(restic.SourceMissing)
	b.tick(4 * time.Hour)
	delete(b.repo.errs, "backup /a")
	var midway *state.State
	report := b.Report
	b.Report = func(e Event) {
		midway = b.saved()
		report(e)
	}
	solved := Event{Problem: "folder:/a", Folder: "/a", Solved: true}
	b.wantEvents(5*time.Hour, solved)
	b.State = midway
	b.wantEvents(5*time.Hour+time.Minute, solved)
	b.State = b.saved()
	b.wantEvents(5*time.Hour + 2*time.Minute)
}

// Nobody would solve the problem of a folder that is no longer backed up.
func TestRemovedFolder(t *testing.T) {
	b := newBench(t, every4h("/a"), every4h("/b")).maintained()
	b.repo.errs["backup /a"] = failure(restic.SourceMissing)
	b.tick(0)
	b.Cfg.Folders = b.Cfg.Folders[1:]
	b.wantEvents(time.Minute, Event{Problem: "folder:/a", Folder: "/a", Solved: true})
	b.wantEvents(2 * time.Minute)
}

func TestCancelled(t *testing.T) {
	for _, name := range []string{"backup /a", "forget", "prune", "check 5", "snapshots"} {
		b := newBench(t, every4h("/a"), every4h("/b"))
		ctx, cancel := context.WithCancel(t.Context())
		b.repo.during = func(call string) {
			if call == name {
				cancel()
				b.repo.errs[name] = failure(restic.Interrupted)
			}
		}
		if err := b.Tick(ctx); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if last := b.repo.calls[len(b.repo.calls)-1]; last != name {
			t.Errorf("%s was called after %s was stopped", last, name)
		}
		if len(b.events) != 0 {
			t.Errorf("%s: events %+v", name, b.events)
		}
		clear(b.repo.errs)
		b.repo.during = nil
		if calls, _ := b.tick(0); len(calls) == 0 || calls[0] != name {
			t.Errorf("%s: then calls %q", name, calls)
		}
		b.repo.calls = nil
		if err := b.Tick(ctx); err != nil || len(b.repo.calls) != 0 {
			t.Errorf("%s: calls %q after the end, error %v", name, b.repo.calls, err)
		}
	}

	// A backup that was finished anyway counts.
	b := newBench(t, every4h("/a"))
	ctx, cancel := context.WithCancel(t.Context())
	b.repo.during = func(string) { cancel() }
	b.Tick(ctx)
	if b.saved().Folders["/a"].LastSuccess.IsZero() {
		t.Error("the finished backup was not saved")
	}

	// Something else that stops restic is a failure.
	b = newBench(t, every4h("/a"))
	b.repo.errs["backup /a"] = failure(restic.Interrupted)
	b.wantEvents(0, Event{Problem: "folder:/a", Kind: restic.Interrupted, Folder: "/a"})
	b.wantCalls(time.Minute)
}

func TestFailingFiles(t *testing.T) {
	b := newBench(t, every4h("/a")).maintained()
	want := func(files map[string]time.Time) {
		t.Helper()
		for where, s := range map[string]*state.State{"memory": b.State, "the file": b.saved()} {
			if got := s.Folders["/a"].FailingFiles; !maps.EqualFunc(got, files, time.Time.Equal) {
				t.Errorf("in %s: %v, want %v", where, got, files)
			}
		}
	}
	b.repo.unreadable = []restic.FileError{{Path: "/a/1"}, {Path: "/a/2"}}
	b.wantEvents(0)
	want(map[string]time.Time{"/a/1": start, "/a/2": start})
	if !b.State.Folders["/a"].LastSuccess.Equal(start) {
		t.Error("a backup without some files is not a success")
	}

	b.repo.unreadable = []restic.FileError{{Path: "/a/3"}, {Path: "/a/1"}}
	b.tick(4 * time.Hour)
	later := map[string]time.Time{"/a/1": start, "/a/3": start.Add(4 * time.Hour)}
	want(later)

	// A backup that failed says nothing about them.
	b.repo.errs["backup /a"] = failure(restic.SourceMissing)
	b.tick(8 * time.Hour)
	want(later)
	if !b.State.Folders["/a"].LastSuccess.Equal(start.Add(4 * time.Hour)) {
		t.Error("a failed backup is a success")
	}
	delete(b.repo.errs, "backup /a")

	// A time in the future would never be 3 days ago.
	b.tick(3 * time.Hour)
	want(map[string]time.Time{"/a/1": start, "/a/3": start.Add(3 * time.Hour)})

	b.repo.unreadable = nil
	b.tick(12 * time.Hour)
	want(nil)
}

func TestFailingFilesLimit(t *testing.T) {
	b := newBench(t, every4h("/a")).maintained()
	b.repo.unreadable = []restic.FileError{{Path: "/a/old"}}
	b.tick(0)
	b.repo.unreadable = nil
	for i := range 5000 {
		b.repo.unreadable = append(b.repo.unreadable, restic.FileError{Path: fmt.Sprintf("/a/%d", i)})
	}
	b.repo.unreadable = append(b.repo.unreadable, restic.FileError{Path: "/a/old"})
	b.tick(4 * time.Hour)
	files := b.State.Folders["/a"].FailingFiles
	if len(files) != 1000 || !files["/a/old"].Equal(start) {
		t.Errorf("%d files, the old one since %v", len(files), files["/a/old"])
	}
}

func TestStateNotSaved(t *testing.T) {
	b := newBench(t, every4h("/a"), every4h("/b"))
	good := b.StatePath
	if err := os.WriteFile(good, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	b.StatePath = filepath.Join(good, "state.json") // the folder is a file
	b.repo.errs["check 5"] = failure(restic.Damaged)
	if err := b.Tick(t.Context()); err == nil {
		t.Error("no error")
	}
	if want := []string{"backup /a", "backup /b", "forget", "prune", "check 5"}; !slices.Equal(b.repo.calls, want) {
		t.Errorf("calls %q, want %q", b.repo.calls, want)
	}
	// The pause must reach the disk, also if nothing else is due.
	b.StatePath = good
	b.maintained()
	b.wantCalls(0)
	if !b.saved().CleanupPaused {
		t.Error("the state was not saved once that was possible")
	}
}

func TestReportSeesAndChangesState(t *testing.T) {
	b := newBench(t, every4h("/a"))
	b.repo.errs["backup /a"] = failure(restic.SourceMissing)
	b.Report = func(e Event) {
		b.State.Problems = map[string]state.Problem{e.Problem: {Since: b.now, Text: e.Text}}
	}
	b.tick(0)
	if p := b.saved().Problems["folder:/a"]; !p.Since.Equal(start) {
		t.Errorf("what Report changed was not saved: %+v", p)
	}
}

func TestIdlePassSavesNothing(t *testing.T) {
	b := newBench(t, every4h("/a")).succeeded("/a").maintained()
	b.tick(time.Minute)
	if _, err := os.Stat(b.StatePath); !os.IsNotExist(err) {
		t.Errorf("the state was saved: %v", err)
	}
}

func TestRun(t *testing.T) {
	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	synctest.Test(t, func(t *testing.T) {
		b := newBench(t, config.Folder{Path: "/a", Every: time.Nanosecond})
		b.StatePath = filepath.Join(b.StatePath, "x", "state.json")
		if err := os.WriteFile(filepath.Dir(filepath.Dir(b.StatePath)), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		b.now = time.Now()
		b.maintained()
		// The wall clock jumps while the machine sleeps; the timers do not see it.
		var slept atomic.Int64
		b.Now = func() time.Time { return time.Now().Add(time.Duration(slept.Load())) }

		begin := time.Now()
		var at []time.Duration
		b.repo.during = func(string) { at = append(at, time.Since(begin)) }
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error)
		go func() { done <- b.Run(ctx) }()
		time.Sleep(3*time.Minute + time.Second)
		synctest.Wait()
		if want := []time.Duration{0, time.Minute, 2 * time.Minute, 3 * time.Minute}; !slices.Equal(at, want) {
			t.Errorf("backups at %v, want %v", at, want)
		}
		slept.Store(int64(8 * time.Hour))
		time.Sleep(pollEvery)
		synctest.Wait()
		if len(at) != 5 {
			t.Errorf("%d backups just after a sleep, want 5", len(at))
		}
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Run: %v", err)
		}
	})
	if !strings.Contains(logged.String(), "state") {
		t.Errorf("the failed save was not logged: %q", logged.String())
	}
}

func TestStateRoundTrip(t *testing.T) {
	b := newBench(t, every4h("/a"), every4h("/b"))
	b.repo.errs["backup /a"] = failure(restic.Offline)
	b.tick(0)
	b.repo.errs["forget"] = failure(restic.Offline)
	b.tick(time.Minute)
	saved := b.saved()
	saved.Problems = nil // Load makes the map
	if !reflect.DeepEqual(saved, b.State) {
		t.Errorf("saved %+v, want %+v", saved, b.State)
	}
}
