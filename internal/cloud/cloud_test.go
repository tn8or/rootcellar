// SPDX-License-Identifier: MPL-2.0

package cloud

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tn8or/rootcellar/internal/restic"
)

// The files of the tests are real, and not sparse on Windows, so a gigabyte is small here.
const gb = 1000

func init() { portion = 10 * gb }

// world is a disk with a folder that a cloud service keeps in step, and a repository. Only
// the test knows which of the files are in the cloud.
type world struct {
	t      *testing.T
	folder string
	now    time.Time

	mu       sync.Mutex
	away     map[string]bool // only in the cloud
	disk     int64           // free, without what is on it
	lowest   int64
	broken   map[string]error // by path, or "" for all
	locked   string           // what restic cannot read for another reason
	pinned   bool             // no space is freed
	fetched  []string
	perFetch time.Duration
	passed   time.Duration // by what was fetched, and by pauses
	slept    []time.Duration
	answer   func(path string) error // what Download fails with, or nil
	asked    []string

	snapshots []map[string]time.Time // the files in each
	fail      error
	before    func() // each backup
	evicted   int
	evicting  func() // each Evict, which may run at the same time as others
}

func newWorld(t *testing.T, free int64) *world {
	return &world{t: t, folder: t.TempDir(), now: time.Now(), away: map[string]bool{}, disk: free, lowest: free, broken: map[string]error{}}
}

func (w *world) add(name string, size int64, away bool) string {
	w.t.Helper()
	path := filepath.Join(w.folder, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		w.t.Fatal(err)
	}
	if err := os.Truncate(path, size); err != nil {
		w.t.Fatal(err)
	}
	w.away[path] = away
	return path
}

func (w *world) Free(context.Context) (int64, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.disk, nil
}

func sizeOf(path string) int64 {
	info, err := os.Lstat(path)
	if err != nil {
		return 0
	}
	return info.Size()
}

func (w *world) Download(ctx context.Context, path string, size, floor int64) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.asked = append(w.asked, path)
	if err := errors.Join(w.broken[path], w.broken[""]); err != nil {
		return err
	}
	if w.answer != nil {
		if err := w.answer(path); err != nil {
			return err
		}
	}
	if w.away[path] {
		// As macOS does.
		info, _ := os.Lstat(path)
		os.Chtimes(path, time.Time{}, info.ModTime().Add(60))
		w.away[path] = false
		w.disk -= sizeOf(path)
		w.lowest = min(w.lowest, w.disk)
	}
	w.fetched = append(w.fetched, filepath.Base(path))
	w.passed += w.perFetch
	return nil
}

func (w *world) Evict(_ context.Context, path string) error {
	if w.evicting != nil {
		w.evicting()
	}
	if w.pinned {
		return errors.New("not evictable")
	}
	if _, ok := w.snapshots[len(w.snapshots)-1][path]; !ok {
		w.t.Errorf("the space of %s is freed, and it is not in the newest backup", path)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.away[path] = true
	w.disk += sizeOf(path)
	w.evicted++
	return nil
}

func (w *world) Close() error { return nil }

// BackupWith is restic with InPortions.
func (w *world) BackupWith(_ context.Context, folder string, _ []string, _ ...string) (res restic.BackupResult, err error) {
	if w.before != nil {
		w.before()
	}
	if w.fail != nil {
		return res, w.fail
	}
	last := map[string]time.Time{}
	if n := len(w.snapshots); n > 0 {
		last = w.snapshots[n-1]
	}
	saved := map[string]time.Time{}
	files := 0
	err = filepath.WalkDir(folder, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		files++
		info, err := d.Info()
		if err != nil {
			return err
		}
		had, ok := last[path]
		if w.away[path] && (!ok || !had.Equal(info.ModTime())) {
			res.Unreadable = append(res.Unreadable, restic.FileError{Path: path, Message: restic.PlainReason("open " + path + ": resource deadlock avoided")})
			return nil
		}
		if path == w.locked && !w.away[path] {
			res.Unreadable = append(res.Unreadable, restic.FileError{Path: path, Message: "permission denied"})
			return nil
		}
		if !ok {
			res.FilesNew++
		}
		saved[path] = info.ModTime()
		return nil
	})
	if err != nil {
		return res, err
	}
	if len(saved) == 0 && files > 0 {
		return restic.BackupResult{Unreadable: res.Unreadable}, &restic.Error{Kind: restic.SourceUnreadable, ExitCode: -1, Message: "nothing was saved"}
	}
	w.snapshots = append(w.snapshots, saved)
	res.SnapshotID = fmt.Sprint(len(w.snapshots))
	return res, nil
}

func (w *world) fetcher() *Fetcher {
	return &Fetcher{Dir: filepath.Join(w.folder, "..", filepath.Base(w.folder)+"-data"), KeepFree: 10 * gb,
		Open: func(context.Context, string) (Service, error) { return w, nil }, Now: func() time.Time {
			w.mu.Lock()
			defer w.mu.Unlock()
			return w.now.Add(w.passed)
		}, Sleep: func(_ context.Context, d time.Duration) {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.passed += d
			w.slept = append(w.slept, d)
		}}
}

func (w *world) backup(f *Fetcher) restic.BackupResult {
	w.t.Helper()
	res, err := f.Backup(w.t.Context(), w, w.folder, nil)
	if err != nil {
		w.t.Fatal(err)
	}
	return res
}

func (w *world) newest() []string {
	var names []string
	for path := range w.snapshots[len(w.snapshots)-1] {
		names = append(names, filepath.Base(path))
	}
	slices.Sort(names)
	return names
}

// More than there is room for gets into the backup, and is only in the cloud afterwards.
func TestPortions(t *testing.T) {
	w := newWorld(t, 30*gb)
	w.add("local", 1, false)
	for i := range 12 {
		w.add(fmt.Sprintf("film%02d", i), 4*gb, true)
	}
	f := w.fetcher()
	res := w.backup(f)
	if len(res.Unreadable) > 0 || res.More || res.FilesNew != 13 || len(w.newest()) != 13 {
		t.Errorf("%+v, in the backup: %v", res, w.newest())
	}
	if w.lowest < f.KeepFree {
		t.Errorf("only %d was free", w.lowest)
	}
	if w.disk != 30*gb || w.away[filepath.Join(w.folder, "local")] {
		t.Errorf("%d is free in the end, and away is %v", w.disk, w.away)
	}
	if r, ok := ReadReport(f.Dir, w.folder); !ok || !r.Ended || r.Waiting != 0 || r.Fetched != 48*gb || r.Doing != "" {
		t.Errorf("%+v, %v", r, ok)
	}

	// Nothing is fetched twice.
	w.fetched = nil
	if res := w.backup(f); len(res.Unreadable) > 0 || len(w.fetched) > 0 || len(w.newest()) != 13 {
		t.Errorf("again: %+v, fetched %v", res, w.fetched)
	}
}

func TestOneThatIsTooLarge(t *testing.T) {
	w := newWorld(t, 15*gb)
	large := w.add("a-large", 20*gb, true)
	w.add("b-small", gb, true)
	f := w.fetcher()
	res := w.backup(f)
	if want := []restic.FileError{{Path: large, Message: reasonSpace}}; !slices.Equal(res.Unreadable, want) || res.More || !slices.Equal(w.newest(), []string{"b-small"}) {
		t.Errorf("%+v, %v", res, w.newest())
	}
	if r, _ := ReadReport(f.Dir, w.folder); r.Waits != "space" || r.Waiting != 1 || r.Bytes != 20*gb {
		t.Errorf("%+v", r)
	}
}

// If the service keeps the files, the disk does not fill up more than to the limit.
func TestSpaceThatIsNotFreed(t *testing.T) {
	w := newWorld(t, 20*gb)
	w.pinned = true
	for i := range 9 {
		w.add(fmt.Sprint(i), 4*gb, true)
	}
	f := w.fetcher()
	if res := w.backup(f); len(res.Unreadable) != 7 || w.lowest != 12*gb {
		t.Errorf("%d are missing, and %d was free", len(res.Unreadable), w.lowest)
	}
	w.pinned = false // as when its app runs again
	if res := w.backup(f); len(res.Unreadable) > 0 || w.disk != 20*gb {
		t.Errorf("then: %+v, and %d is free", res, w.disk)
	}
}

// What a person has changed or removed since is not touched.
func TestChangedSinceItWasFetched(t *testing.T) {
	w := newWorld(t, 30*gb)
	w.pinned = true
	changed, gone := w.add("changed", gb, true), w.add("gone", gb, true)
	f := w.fetcher()
	w.backup(f)
	w.pinned = false
	w.add("changed", gb+1, false)
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	w.backup(f)
	if w.evicted > 0 || w.away[changed] {
		t.Error("the changed file was sent away")
	}
	if j, err := loadJournal(f.journalPath()); err != nil || len(j) > 0 {
		t.Errorf("%v, %v", slices.Collect(maps.Keys(j)), err)
	}
}

// A file that was fetched, and then cannot be read, keeps its space until a backup has it.
func TestFetchedAndNotRead(t *testing.T) {
	w := newWorld(t, 30*gb)
	w.add("fine", gb, true)
	w.locked = w.add("locked", gb, true)
	f := w.fetcher()
	if res := w.backup(f); len(res.Unreadable) != 1 || res.Unreadable[0].Message != "permission denied" || w.away[w.locked] || w.evicted != 1 {
		t.Errorf("%+v, %d files were sent away", res, w.evicted)
	}
	locked := w.locked
	w.locked = ""
	if res := w.backup(f); len(res.Unreadable) > 0 || !w.away[locked] {
		t.Errorf("then: %+v, away %v", res, w.away)
	}
}

func TestTurn(t *testing.T) {
	w := newWorld(t, 100*gb)
	for i := range 20 {
		w.add(fmt.Sprintf("%02d", i), 5*gb, true)
	}
	w.perFetch = 15 * time.Minute
	f := w.fetcher()
	f.Turn = time.Hour
	res := w.backup(f)
	if !res.More || len(res.Unreadable) > 0 || len(w.newest()) < 4 || len(w.newest()) > 4+fetchers {
		t.Errorf("more %v, %v, %v", res.More, res.Unreadable, w.newest())
	}
	for i := 0; res.More; i++ {
		if i > 9 {
			t.Fatal("it does not end")
		}
		res = w.backup(f)
	}
	if len(w.newest()) != 20 || len(w.fetched) != 20 {
		t.Errorf("%v, fetched %v", w.newest(), w.fetched)
	}
}

func TestNoConnection(t *testing.T) {
	w := newWorld(t, 100*gb)
	w.add("local", 1, false)
	for i := range 50 {
		w.add(fmt.Sprintf("%02d", i), 1, true)
	}
	w.broken[""] = fmt.Errorf("%w: operation timed out", ErrBusy)
	f := w.fetcher()
	res := w.backup(f)
	if !slices.Equal(w.slept, pauses) || len(w.asked) > 20 {
		t.Errorf("it waited %v, and asked %d times", w.slept, len(w.asked))
	}
	if len(res.Unreadable) != 50 || res.More || !strings.HasPrefix(res.Unreadable[49].Message, reasonGone) || !strings.HasSuffix(res.Unreadable[49].Message, "operation timed out") || len(w.snapshots) != 1 {
		t.Errorf("%d missing, %v, %d backups", len(res.Unreadable), res.Unreadable[49], len(w.snapshots))
	}
	if r, _ := ReadReport(f.Dir, w.folder); r.Waits != "cloud" {
		t.Errorf("%+v", r)
	}
	if _, err := os.Stat(f.Dir); err != nil {
		t.Error(err)
	}

	// One that fails for a reason of its own holds nothing up.
	w.broken = map[string]error{filepath.Join(w.folder, "00"): errors.New("odd")}
	if res := w.backup(f); len(res.Unreadable) != 1 || !strings.HasSuffix(res.Unreadable[0].Message, "odd") || len(w.newest()) != 50 {
		t.Errorf("%+v, %v", res.Unreadable, w.newest())
	}
}

const dropbox, oneDrive = "Library/CloudStorage/Dropbox", "Library/CloudStorage/OneDrive-Personal"

func (w *world) addMany(dir string, n int) {
	for i := range n {
		w.add(fmt.Sprintf("%s/%02d", dir, i), 1, true)
	}
}

// One service that does not work keeps no others away, also if all its files come first.
func TestOneServiceFails(t *testing.T) {
	portionWas := portion
	portion = 30 // bytes
	t.Cleanup(func() { portion = portionWas })
	for name, failure := range map[string]error{"busy": fmt.Errorf("%w: timed out", ErrBusy), "odd": errors.New("odd")} {
		w := newWorld(t, 100*gb)
		w.addMany(dropbox, 80)
		w.addMany(oneDrive, 40)
		w.addMany("Desktop", 40)
		w.answer = func(path string) error {
			if strings.Contains(filepath.ToSlash(path), dropbox) {
				return failure
			}
			return nil
		}
		f := w.fetcher()
		res := w.backup(f)
		if len(res.Unreadable) != 80 || len(w.newest()) != 80 || len(w.fetched) != 80 {
			t.Errorf("%s: %d are missing, %d in the backup, %d fetched", name, len(res.Unreadable), len(w.newest()), len(w.fetched))
		}
		for _, u := range res.Unreadable {
			if !strings.Contains(filepath.ToSlash(u.Path), dropbox) || !strings.HasSuffix(u.Message, failure.Error()) {
				t.Errorf("%s: %+v", name, u)
			}
		}
	}
}

// A service that slows down is left alone for a while, and then gives the rest.
func TestServiceThatSlowsDown(t *testing.T) {
	w := newWorld(t, 100*gb)
	w.addMany(oneDrive, 60)
	var until time.Duration
	w.answer = func(string) error {
		if len(w.fetched) == 20 && until == 0 {
			until = w.passed + 5*time.Minute
		}
		if w.passed < until {
			return fmt.Errorf("%w: timed out", ErrBusy)
		}
		return nil
	}
	if res := w.backup(w.fetcher()); len(res.Unreadable) > 0 || len(w.newest()) != 60 || len(w.slept) == 0 {
		t.Errorf("%+v, %d in the backup, waited %v", res.Unreadable, len(w.newest()), w.slept)
	}
}

// Some files that cannot be fetched, one after the other, are no reason for a pause.
func TestFilesThatFail(t *testing.T) {
	w := newWorld(t, 100*gb)
	w.addMany(dropbox, 60)
	w.answer = func(path string) error {
		if filepath.Base(path) < "15" {
			return errors.New("odd")
		}
		return nil
	}
	if res := w.backup(w.fetcher()); len(res.Unreadable) != 15 || len(w.newest()) != 45 || len(w.slept) > 0 || len(w.asked) != 45+15*mostFails {
		t.Errorf("%d are missing, %d in the backup, waited %v, asked %d times", len(res.Unreadable), len(w.newest()), w.slept, len(w.asked))
	}
}

// A pause does not last longer than the turn.
func TestPauseAndTurn(t *testing.T) {
	w := newWorld(t, 100*gb)
	w.addMany(oneDrive, 5)
	w.broken[""] = ErrBusy
	f := w.fetcher()
	f.Turn = 90 * time.Second
	w.add("local", 1, false)
	if res := w.backup(f); !res.More || !slices.Equal(w.slept, []time.Duration{time.Minute, 30 * time.Second}) {
		t.Errorf("%+v, waited %v", res, w.slept)
	}
}

func TestStopped(t *testing.T) {
	w := newWorld(t, 100*gb)
	w.add("a", 1, true)
	w.add("b", 1, false)
	w.broken[""] = fmt.Errorf("%w: x", ErrStopped)
	if _, err := w.fetcher().Backup(t.Context(), w, w.folder, nil); !errors.Is(err, ErrStopped) {
		t.Errorf("%v", err)
	}
}

// The system can free the space before restic has read the file.
func TestGoneBeforeTheBackup(t *testing.T) {
	w := newWorld(t, 100*gb)
	w.add("local", 1, false)
	a := w.add("a", 1, true)
	w.before = func() { w.away[a] = true }
	if res := w.backup(w.fetcher()); len(res.Unreadable) != 1 || res.Unreadable[0].Message != reasonLost || len(w.fetched) != mostTries {
		t.Errorf("%+v, fetched %v", res, w.fetched)
	}
}

func TestOnlyFilesInTheCloud(t *testing.T) {
	w := newWorld(t, 5*gb)
	w.add("a", 1, true)
	res, err := w.fetcher().Backup(t.Context(), w, w.folder, nil)
	if restic.KindOf(err) != restic.SourceUnreadable || !strings.Contains(err.Error(), reasonSpace) || len(res.Unreadable) != 1 {
		t.Errorf("no room: %+v, %v", res, err)
	}
	w.disk = 50 * gb
	if res := w.backup(w.fetcher()); len(res.Unreadable) > 0 || len(w.newest()) != 1 {
		t.Errorf("%+v", res)
	}
}

func TestFailures(t *testing.T) {
	w := newWorld(t, 50*gb)
	w.add("a", 1, true)
	w.fail = &restic.Error{Kind: restic.Offline, ExitCode: 1, Message: "no route"}
	if _, err := w.fetcher().Backup(t.Context(), w, w.folder, nil); restic.KindOf(err) != restic.Offline || len(w.fetched) > 0 {
		t.Errorf("%v, fetched %v", err, w.fetched)
	}
	w.fail = nil
	ctx, cancel := context.WithCancel(t.Context())
	w.before = cancel
	if res, err := w.fetcher().Backup(ctx, w, w.folder, nil); !errors.Is(err, context.Canceled) || res.SnapshotID != "" {
		t.Errorf("stopped: %+v, %v", res, err)
	}
}

// iCloud takes long to free the space of a file, so many are done at a time.
func TestFreesManyAtATime(t *testing.T) {
	w := newWorld(t, 50*gb)
	w.addMany("Desktop", 2*freers)
	f := w.fetcher()
	var mu sync.Mutex
	running, doing := 0, ""
	full := make(chan struct{})
	w.evicting = func() {
		mu.Lock()
		if running++; running == freers {
			r, _ := ReadReport(f.Dir, w.folder)
			doing = r.Doing
			close(full)
		}
		mu.Unlock()
		select {
		case <-full:
		case <-time.After(10 * time.Second):
			t.Error("they are not freed at the same time")
		}
	}
	if w.backup(f); w.evicted != 2*freers || w.disk != 50*gb || doing != Freeing {
		t.Errorf("%d freed, %d is free, it said %q", w.evicted, w.disk, doing)
	}
	if j, err := loadJournal(f.journalPath()); err != nil || len(j) != 0 {
		t.Errorf("%v, %v", j, err)
	}
}

// After a crash, what was fetched is still known.
func TestCrash(t *testing.T) {
	w := newWorld(t, 50*gb)
	w.add("local", 1, false)
	w.add("a", gb, true)
	f := w.fetcher()
	w.before = func() {
		if len(w.fetched) > 0 {
			w.fail = errors.New("the power went")
		}
	}
	if _, err := f.Backup(t.Context(), w, w.folder, nil); err == nil || w.disk == 50*gb {
		t.Fatalf("%v, %d is free", err, w.disk)
	}
	w.before, w.fail = nil, nil
	if w.backup(f); w.disk != 50*gb || w.evicted != 1 {
		t.Errorf("%d is free, %d sent away", w.disk, w.evicted)
	}
}
