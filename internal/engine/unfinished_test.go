// SPDX-License-Identifier: MPL-2.0

package engine

import (
	"context"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/restic"
	"github.com/tn8or/rootcellar/internal/state"
)

// pruned runs a pass and tells whether it pruned.
func (b *bench) pruned(after time.Duration) bool {
	b.t.Helper()
	calls, _ := b.tick(after)
	return slices.Contains(calls, "prune")
}

func rarely(path string) config.Folder { return config.Folder{Path: path, Every: 1000 * day} }

// What an unfinished backup has stored is in no snapshot, so a prune would remove it.
func TestPruneWaitsForUnfinishedBackup(t *testing.T) {
	for _, kind := range []restic.Kind{restic.Offline, restic.Unknown, restic.Interrupted, restic.SourceMissing, restic.AuthRejected} {
		b := newBench(t, rarely("/a"), rarely("/b")).succeeded("/a")
		b.repo.errs["backup /b"] = failure(kind)
		b.tick(0)
		if calls, _ := b.tick(time.Minute); b.State.LastForget.IsZero() || b.State.LastCheck.IsZero() || slices.Contains(calls, "prune") {
			t.Errorf("%v: calls %q, state %+v", kind, calls, b.State)
		}
		for n := range 29 {
			if b.pruned(time.Duration(n+1) * day) {
				t.Fatalf("%v: pruned after %d days", kind, n+1)
			}
			b.State = b.saved()
		}
		delete(b.repo.errs, "backup /b")
		if !b.pruned(29*day + 2*time.Hour) {
			t.Errorf("%v: not pruned after the backup was finished", kind)
		}
	}

	// The computer was turned off in the middle, so nothing was recorded but the start.
	b := newBench(t, rarely("/a"), config.Folder{Path: "/b", Every: 8 * day})
	b.tick(0)
	ctx, cancel := context.WithCancel(t.Context())
	b.repo.during = func(string) {
		cancel()
		b.repo.errs["backup /b"] = failure(restic.Interrupted)
	}
	b.now = start.Add(8 * day)
	if err := b.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	b.State, b.repo.during = b.saved(), nil
	b.repo.errs["backup /b"] = failure(restic.Offline)
	b.tick(8*day + time.Minute)
	if b.pruned(8*day + 2*time.Minute) {
		t.Error("pruned after a second backup was cut off")
	}
	// Nobody finishes the backup of a folder that is no longer in the configuration.
	b.Cfg.Folders = b.Cfg.Folders[:1]
	if !b.pruned(8*day + 3*time.Minute) {
		t.Error("not pruned after the folder was removed")
	}
}

// A folder that is gone for good must not fill the target.
func TestPruneWaitsAtMost30Days(t *testing.T) {
	b := newBench(t, rarely("/a"), rarely("/b"))
	b.repo.errs["backup /b"] = failure(restic.SourceMissing)
	for n := range 120 {
		// The first success is at the first tick.
		if got, want := b.pruned(time.Duration(n)*day+time.Duration(n)*time.Minute), n > 0 && n%30 == 0; got != want {
			t.Errorf("day %d: pruned %v, want %v", n, got, want)
		}
		b.State = b.saved()
	}

	// After a prune, the time counts from that. An older state has no other time.
	b = newBench(t, rarely("/a"), rarely("/b")).succeeded("/a")
	b.repo.errs["backup /b"] = failure(restic.SourceMissing)
	b.State.LastPrune = start.Add(-20 * day)
	if b.pruned(9*day) || !b.pruned(10*day+time.Hour) {
		t.Error("the time does not count from the last prune")
	}

	// A clock that was wrong must neither block it nor make it come at once.
	b = newBench(t, rarely("/a"), rarely("/b")).succeeded("/a")
	b.repo.errs["backup /b"] = failure(restic.SourceMissing)
	b.State.LastPrune, b.State.PruneWaitFrom = start.AddDate(9, 0, 0), start.AddDate(9, 0, 0)
	if b.pruned(0) || b.pruned(29*day) || !b.pruned(31*day) {
		t.Error("the clock was set back, and the wait is not 30 days")
	}
}

func TestPruneWhenTargetIsFull(t *testing.T) {
	b := newBench(t, rarely("/a"), rarely("/b")).succeeded("/a")
	b.repo.errs["backup /b"] = failure(restic.TargetFull)
	b.tick(0)
	if !b.pruned(time.Minute) {
		t.Error("the target is full, but nothing is freed")
	}
	// Not if it was only full for a folder that is no longer backed up.
	b = newBench(t, rarely("/a"), rarely("/b")).succeeded("/a")
	b.State.TargetFull = []string{FolderProblem + "/gone"}
	b.repo.errs["backup /b"] = failure(restic.SourceMissing)
	if b.pruned(0) {
		t.Error("pruned for a folder that is not backed up")
	}
}

// The wait is on purpose, so the prune then gets its full time again. One that fails
// by itself does not, also when there is a backup of a few minutes now and then.
func TestHeldPruneIsNotOverdue(t *testing.T) {
	b := newBench(t, rarely("/a"), rarely("/b")).succeeded("/a")
	b.repo.errs["backup /b"] = failure(restic.SourceMissing)
	for n := range 20 {
		b.tick(time.Duration(n) * day)
	}
	if since := b.saved().Prune.NoSuccessSince; !since.Equal(b.now) {
		t.Errorf("counts from %v, want %v", since, b.now)
	}

	b = newBench(t, every4h("/a"))
	b.repo.errs["prune"] = failure(restic.Unknown)
	b.tick(0)
	b.tick(time.Minute)
	since := b.State.Prune.NoSuccessSince
	for n := range 20 {
		b.tick(time.Duration(n+1) * day)
	}
	if got := b.State.Prune.NoSuccessSince; !got.Equal(since) {
		t.Errorf("counts from %v, want %v", got, since)
	}

	// The same while a backup runs, which takes days if it is a large first one.
	for name, first := range map[string]bool{"first backup": true, "later backup": false} {
		synctest.Test(t, func(t *testing.T) {
			b := newBench(t, rarely("/a"), every4h("/b"))
			b.Now, b.now = time.Now, time.Now()
			b.succeeded("/a", "/b")
			if first {
				b.State.Folders["/b"] = state.FolderState{}
			} else {
				b.State.Folders["/b"] = state.FolderState{LastSuccess: b.now.Add(-day), LastAttempt: b.now.Add(-day)}
			}
			begin := b.now
			b.repo.during = func(name string) {
				if name == "backup /b" {
					time.Sleep(2 * day)
				}
			}
			b.repo.errs["prune"] = failure(restic.Unknown)
			var during time.Time
			b.AfterTick = func(context.Context) { during = b.State.Prune.NoSuccessSince }
			if err := b.Tick(t.Context()); err != nil {
				t.Error(err)
			}
			if moved := during.Sub(begin) > day; moved != first {
				t.Errorf("%s: counts from %v, and it began at %v", name, during, begin)
			}
		})
	}
}

// cutRepo is a repository where the backup of one folder is cut off when it has
// stored some data.
type cutRepo struct {
	*restic.Repo
	folder string
}

func (r cutRepo) Backup(ctx context.Context, folder string, excludes []string) (restic.BackupResult, error) {
	if folder != r.folder {
		return r.Repo.Backup(ctx, folder, excludes)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		for ctx.Err() == nil {
			if _, size := packs(r.R.Repo); size > 30<<20 {
				cancel()
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	return r.Repo.Backup(ctx, folder, excludes)
}

// packs returns the names of the data files in the repository, and their size.
func packs(repo string) (names []string, size int64) {
	filepath.WalkDir(filepath.Join(repo, "data"), func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || len(d.Name()) != 64 {
			return nil
		}
		if info, err := d.Info(); err == nil {
			names, size = append(names, d.Name()), size+info.Size()
		}
		return nil
	})
	return names, size
}

func TestProgressSurvivesWithRestic(t *testing.T) {
	bin := os.Getenv("RESTIC_BIN")
	if bin == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("RESTIC_BIN is not set")
		}
		t.Skip("RESTIC_BIN is not set")
	}
	dir := t.TempDir()
	big, docs := filepath.Join(dir, "big"), filepath.Join(dir, "docs")
	noise := make([]byte, 120<<20)
	rand.NewChaCha8([32]byte{}).Read(noise)
	for name, content := range map[string]string{filepath.Join(big, "noise"): string(noise), filepath.Join(docs, "a"): "a"} {
		if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
			t.Fatal(err)
		}
		write(t, name, content)
	}
	repo := &restic.Repo{Machine: "m", R: &restic.Runner{Bin: bin, Repo: filepath.Join(dir, "repo"), Password: "a password", CacheDir: filepath.Join(dir, "cache"),
		SFTPArgs: []string{"--limit-upload=60000"}}} // or it is done too soon on a fast disk
	if err := repo.Init(t.Context()); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Round(0)
	begin := now
	e := &Engine{
		Cfg:       &config.Config{Folders: []config.Folder{rarely(big), rarely(docs)}, Retention: config.Retention{KeepAllDays: 90, KeepMonthly: 12}},
		State:     &state.State{MachineID: "m", RecoveryConfirmed: true},
		StatePath: filepath.Join(dir, "state.json"), Repo: cutRepo{repo, big},
		Now: func() time.Time { return now }, Report: func(e Event) { t.Logf("%+v", e) },
	}
	var stored []string
	e.Done = func(f config.Folder, _ restic.BackupResult, err error) {
		if f.Path == big {
			if err == nil {
				t.Fatal("the backup was not cut off")
			}
			if stored == nil {
				stored, _ = packs(repo.R.Repo)
			}
		}
	}
	tick := func(after time.Duration) (left int) {
		t.Helper()
		now = begin.Add(after)
		if err := e.Tick(t.Context()); err != nil {
			t.Error(err)
		}
		names, _ := packs(repo.R.Repo)
		for _, name := range stored {
			if slices.Contains(names, name) {
				left++
			}
		}
		return left
	}
	// The other folder is backed up, and old backups are removed, in the same pass.
	for _, after := range []time.Duration{0, 8 * day} {
		if left := tick(after); len(stored) < 2 || left != len(stored) || e.State.LastForget.IsZero() {
			t.Errorf("after %v: %d of %d data files are left, forget at %v", after, left, len(stored), e.State.LastForget)
		}
	}
	if left := tick(31 * day); left != 0 {
		t.Errorf("after 31 days: %d of %d data files are left", left, len(stored))
	}
}
