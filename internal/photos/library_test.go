// SPDX-License-Identifier: MPL-2.0

package photos

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tn8or/rootcellar/internal/restic"
)

const fileSize = 300_000

// library is a Photos library that is not one.
type library struct {
	mu      sync.Mutex
	assets  map[string]*fakeAsset
	albums  []Album
	free    int64
	refused bool
	offline bool
	broken  map[string]error // what Resources says, by ID
	fetched []string         // ID and type
	onFetch func()
}

type fakeAsset struct {
	Asset
	cloud string
	files map[Resource][]byte
}

func noise(seed string, n int) []byte {
	b := make([]byte, n)
	rand.NewChaCha8(sha256.Sum256([]byte(seed))).Read(b)
	return b
}

func day(n int) time.Time { return time.Date(2024, 5, n, 12, 0, 0, 0, time.UTC) }

func (l *library) add(n int) *fakeAsset {
	id := fmt.Sprintf("local-%d", n)
	a := &fakeAsset{Asset: Asset{ID: id, Created: day(n), Modified: day(n)}, cloud: fmt.Sprintf("cloud-%d", n),
		files: map[Resource][]byte{{"photo", fmt.Sprintf("IMG_%d.HEIC", n)}: noise(id, fileSize)}}
	l.assets[id] = a
	return a
}

func (l *library) Authorize(context.Context) error {
	if l.refused {
		return ErrRefused
	}
	return nil
}

func (l *library) Assets(context.Context) (all []Asset, err error) {
	for _, a := range l.assets {
		all = append(all, a.Asset)
	}
	return all, nil
}

func (l *library) CloudIDs(_ context.Context, ids []string) (map[string]string, error) {
	of := map[string]string{}
	for _, id := range ids {
		of[id] = l.assets[id].cloud
	}
	return of, nil
}

func (l *library) Resources(_ context.Context, id string) ([]Resource, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.broken[id]; err != nil {
		return nil, err
	}
	all := slices.Collect(maps.Keys(l.assets[id].files))
	slices.SortFunc(all, func(a, b Resource) int { return strings.Compare(a.Type, b.Type) })
	return all, nil
}

func (l *library) Fetch(_ context.Context, id string, r Resource, to string, floor int64) (Fetched, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.offline {
		return Fetched{}, ErrNoCloud
	}
	b := l.assets[id].files[r]
	l.fetched = append(l.fetched, id+" "+r.Type)
	l.free -= int64(len(b)) // as Photos keeps a copy
	if l.onFetch != nil {
		l.onFetch()
	}
	sum := sha256.Sum256(b)
	return Fetched{int64(len(b)), hex.EncodeToString(sum[:])}, os.WriteFile(to, b, 0o600)
}

func (l *library) Albums(context.Context) ([]Album, error) { return l.albums, nil }
func (l *library) Space(context.Context) (Space, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return Space{l.free, l.free}, nil
}
func (l *library) Close() error { return nil }

type bench struct {
	*testing.T
	*library
	lib  *Library
	repo *restic.Repo
	now  time.Time
}

func newBench(t *testing.T) *bench {
	t.Parallel() // as restic takes a second each time
	bin := os.Getenv("RESTIC_BIN")
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no Photos library, and another way to close files")
	} else if os.Geteuid() == 0 {
		t.Skip("root can read the placeholders")
	} else if bin == "" && os.Getenv("CI") != "" {
		t.Fatal("RESTIC_BIN is not set")
	} else if bin == "" {
		t.Skip("RESTIC_BIN is not set")
	}
	dir := t.TempDir()
	b := &bench{T: t, now: time.Now(), library: &library{assets: map[string]*fakeAsset{}, broken: map[string]error{}, free: 1e12}}
	b.lib = &Library{Dir: filepath.Join(dir, "photos"), Portion: 1e9, KeepFree: 1e9, Now: func() time.Time { return b.now },
		Open: func(context.Context) (Source, error) { return b.library, nil }}
	b.newRepo("repo")
	return b
}

func (b *bench) newRepo(name string) {
	b.Helper()
	dir := filepath.Dir(b.lib.Dir)
	b.repo = &restic.Repo{Machine: "m", R: &restic.Runner{Bin: os.Getenv("RESTIC_BIN"), Repo: filepath.Join(dir, name), Password: "a password", CacheDir: filepath.Join(dir, "cache")}}
	if err := b.repo.Init(b.Context()); err != nil {
		b.Fatal(err)
	}
}

// backup makes a backup that ends with an error of this kind, or none if it is Unknown.
// Then it looks that there are only placeholders left.
func (b *bench) backup(want restic.Kind) restic.BackupResult {
	b.Helper()
	b.fetched = nil
	result, err := b.lib.Backup(b.Context(), b.repo)
	if (err == nil) != (want == restic.Unknown) || err != nil && restic.KindOf(err) != want {
		b.Fatalf("the error is %v", err)
	}
	return result
}

func (b *bench) wantFetched(want ...string) {
	b.Helper()
	slices.Sort(b.fetched)
	if !slices.Equal(b.fetched, want) {
		b.Errorf("fetched %q, want %q", b.fetched, want)
	}
}

func (b *bench) snapshots() []restic.Snapshot {
	b.Helper()
	all, err := b.repo.Snapshots(b.Context(), Folder(b.lib.Dir))
	if err != nil {
		b.Fatal(err)
	}
	return all
}

// wantSaved restores the newest snapshot and looks that it has exactly the files of these
// assets.
func (b *bench) wantSaved(assets ...*fakeAsset) index {
	b.Helper()
	all := b.snapshots()
	to := b.TempDir()
	newest := all[len(all)-1]
	nodes, err := b.repo.List(b.Context(), newest.ID)
	if err != nil {
		b.Fatal(err)
	}
	want := map[string]int{}
	for _, a := range assets {
		for _, content := range a.files {
			want[fmt.Sprintf("%x", sha256.Sum256(content))]++
		}
	}
	var x index
	for i, n := range nodes {
		if n.Type != "file" {
			continue
		}
		dir := filepath.Join(to, fmt.Sprint(i))
		restored := filepath.Join(dir, filepath.Base(n.Path))
		if runtime.GOOS == "darwin" {
			if err := b.repo.Restore(b.Context(), newest.ID, n.Path, dir); err != nil {
				b.Fatal(err)
			}
		} else { // where seal changes the mode, which restic restores before it reads the file
			b.dump(newest.ID, n.Path, restored)
		}
		sum, err := Sum(restored)
		if err != nil {
			b.Fatal(err)
		}
		if filepath.Base(n.Path) == indexName {
			content, err := os.ReadFile(restored)
			if err != nil {
				b.Fatal(err)
			}
			if err := json.Unmarshal(content, &x); err != nil {
				b.Fatal(err)
			}
			continue
		}
		if want[sum]--; want[sum] < 0 {
			b.Errorf("%s in the backup is not what it should be", n.Path)
		}
		if known := b.lib.Checksum(newest.ID, n.Path); known != sum {
			b.Errorf("the checksum of %s is %q, want %s", n.Path, known, sum)
		}
	}
	for sum, n := range want {
		if n > 0 {
			b.Errorf("%d files with the checksum %s are not in the backup", n, sum)
		}
	}
	return x
}

func (b *bench) dump(snapshot, item, to string) {
	b.Helper()
	if err := os.Mkdir(filepath.Dir(to), 0o700); err != nil {
		b.Fatal(err)
	}
	cmd := exec.Command(b.repo.R.Bin, "dump", "--repo="+b.repo.R.Repo, "--cache-dir="+b.repo.R.CacheDir, "--target="+to, snapshot, item)
	cmd.Env = append(os.Environ(), "RESTIC_PASSWORD="+b.repo.R.Password)
	if out, err := cmd.CombinedOutput(); err != nil {
		b.Fatalf("%v: %s", err, out)
	}
}

// staged returns the paths of the photos in the library folder.
func (b *bench) staged() (names []string) {
	b.Helper()
	err := filepath.WalkDir(Folder(b.lib.Dir), func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && d.Name() != indexName {
			names = append(names, path)
		}
		return err
	})
	if err != nil {
		b.Fatal(err)
	}
	return names
}

func (b *bench) wantPlaceholders(n int) {
	b.Helper()
	names := b.staged()
	if len(names) != n {
		b.Errorf("%d files, want %d", len(names), n)
	}
	for _, path := range names {
		if readable, err := canRead(path); err != nil || readable {
			b.Errorf("%s can be read (%v)", path, err)
		}
	}
}

func (b *bench) wantKeep(want bool) {
	b.Helper()
	if got, err := b.lib.KeepSnapshots(b.Context(), b.repo); err != nil || got != want {
		b.Errorf("keep all snapshots: %v, %v, want %v", got, err, want)
	}
}

func TestBackup(t *testing.T) {
	b := newBench(t)
	one, two := b.add(1), b.add(2)
	two.files[Resource{"pairedVideo", "IMG_2.MOV"}] = noise("video", fileSize)
	two.Favorite = true
	b.albums = []Album{{"Summer / sea", []string{two.ID}}}
	b.backup(restic.Unknown)
	b.wantFetched("local-1 photo", "local-2 pairedVideo", "local-2 photo")
	b.wantPlaceholders(3)
	x := b.wantSaved(one, two)
	if len(x.Files) != 3 || len(x.Albums) != 1 || x.Albums[0].Title != "Summer / sea" || len(x.Albums[0].Files) != 2 || !x.Files[x.Albums[0].Files[0]].Favorite {
		t.Errorf("index %+v", x)
	}
	b.wantKeep(false)

	// Nothing new, and then one more. The others are neither fetched nor read.
	b.backup(restic.Unknown)
	b.wantFetched()
	b.wantSaved(one, two)
	three := b.add(3)
	if r := b.backup(restic.Unknown); r.FilesNew != 1 || r.BytesAdded > fileSize*3/2 {
		t.Errorf("%+v", r)
	}
	b.wantFetched("local-3 photo")
	b.wantPlaceholders(4)
	b.wantSaved(one, two, three)

	// An edit adds a file beside the original.
	one.Modified = day(20)
	edit := Resource{"fullSizePhoto", "FullSizeRender.jpg"}
	one.files[edit] = noise("edit", fileSize)
	b.backup(restic.Unknown)
	b.wantFetched("local-1 fullSizePhoto")
	b.wantSaved(one, two, three)
	// Another one of the same size replaces it, and undoing it removes it.
	one.Modified = day(21)
	one.files[edit] = noise("another edit", fileSize)
	b.backup(restic.Unknown)
	b.wantSaved(one, two, three)
	one.Modified = day(22)
	delete(one.files, edit)
	b.backup(restic.Unknown)
	b.wantFetched()
	b.wantPlaceholders(4)
	b.wantSaved(one, two, three)

	if err := b.repo.Forget(t.Context(), 0, 1); err != nil {
		t.Fatal(err)
	}
	if err := b.repo.Prune(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := b.repo.Check(t.Context(), 100); err != nil {
		t.Fatal(err)
	}
	b.wantSaved(one, two, three)
}

func TestPortions(t *testing.T) {
	b := newBench(t)
	var all []*fakeAsset
	for n := range 12 {
		all = append(all, b.add(n+1))
	}
	b.lib.Portion = 3 * fileSize
	most := 0
	b.onFetch = func() {
		full := 0
		for _, path := range b.staged() {
			if readable, _ := canRead(path); readable {
				full++
			}
		}
		most = max(most, full)
	}
	b.backup(restic.Unknown)
	b.wantSaved(all...)
	if n := len(b.snapshots()); n < 2 || most > 3+fetchers {
		t.Errorf("%d snapshots, and up to %d files at a time", n, most)
	}
}

func TestTurn(t *testing.T) {
	b := newBench(t)
	var all []*fakeAsset
	for n := range 12 {
		all = append(all, b.add(n+1))
	}
	b.lib.Turn = time.Hour
	b.onFetch = func() { b.now = b.now.Add(20 * time.Minute) }
	turns := 1
	for ; b.backup(restic.Unknown).More; turns++ {
		b.wantKeep(false)
	}
	if turns < 2 || turns > 5 {
		t.Errorf("%d turns", turns)
	}
	b.wantSaved(all...)
}

func TestSpace(t *testing.T) {
	b := newBench(t)
	var all []*fakeAsset
	for n := range 12 {
		all = append(all, b.add(n+1))
	}
	b.free = b.lib.KeepFree + 5*fileSize
	b.backup(restic.PhotosIncomplete)
	r, ok := ReadReport(b.lib.Dir)
	if !ok || r.Waits != "space" || r.Total != 12 || r.Saved < 5 || r.Saved > 5+fetchers || !r.Ended {
		t.Errorf("report %+v", r)
	}
	b.wantPlaceholders(r.Saved)
	if all := b.snapshots(); len(all) == 0 {
		t.Error("what was fetched is not backed up")
	}
	b.backup(restic.PhotosIncomplete)
	b.wantFetched()
	b.free = 1e12
	b.backup(restic.Unknown)
	if len(b.fetched) != 12-r.Saved {
		t.Errorf("fetched %q after %d", b.fetched, r.Saved)
	}
	b.wantSaved(all...)
}

// freeing is a repository whose backups give room, as the fetched files are emptied after them.
type freeing struct {
	*restic.Repo
	b    *bench
	room int64
	made int
}

func (f *freeing) BackupWith(ctx context.Context, folder string, excludes []string, options ...string) (restic.BackupResult, error) {
	r, err := f.Repo.BackupWith(ctx, folder, excludes, options...)
	f.made++
	f.b.mu.Lock()
	defer f.b.mu.Unlock()
	f.b.free += f.room
	return r, err
}

// When the fetched files were what took the space, it goes on at once.
func TestSpaceComesBack(t *testing.T) {
	b := newBench(t)
	for n := range 12 {
		b.add(n + 1)
	}
	b.lib.Portion = 100 * fileSize
	b.free = b.lib.KeepFree + 3*fileSize
	repo := &freeing{Repo: b.repo, b: b, room: 200 * fileSize}
	if _, err := b.lib.Backup(t.Context(), repo); err != nil || repo.made != 2 {
		t.Errorf("%d backups, %v", repo.made, err)
	}
	if r, _ := ReadReport(b.lib.Dir); r.Saved != 12 || r.Waits != "" {
		t.Errorf("report %+v", r)
	}
}

func TestTrouble(t *testing.T) {
	b := newBench(t)
	b.refused = true
	b.backup(restic.PhotosRefused)
	b.refused = false
	one, two := b.add(1), b.add(2)
	b.offline = true
	b.backup(restic.PhotosIncomplete)
	if r, _ := ReadReport(b.lib.Dir); r.Waits != "iCloud" {
		t.Errorf("report %+v", r)
	}
	b.offline = false
	b.broken[two.ID] = errors.New("no idea")
	if r := b.backup(restic.Unknown); len(r.Unreadable) != 1 || r.Unreadable[0].Message != "no idea" {
		t.Errorf("%+v", r)
	}
	if r, _ := ReadReport(b.lib.Dir); r.Failed != 1 || len(r.WhyFailed) != 1 || !strings.HasPrefix(r.WhyFailed[0], "from 2024-05-02 ") || !strings.HasSuffix(r.WhyFailed[0], ": no idea") {
		t.Errorf("report %+v", r)
	}
	b.wantSaved(one)
	delete(b.broken, two.ID)
	b.backup(restic.Unknown)
	b.wantSaved(one, two)

	// An empty library is not taken for one where all was deleted.
	full := b.assets
	b.assets = nil
	b.backup(restic.PhotosIncomplete)
	b.assets = full
	b.backup(restic.Unknown)
	b.wantFetched()
	b.wantSaved(one, two)
}

func TestGone(t *testing.T) {
	b := newBench(t)
	one, two := b.add(1), b.add(2)
	b.backup(restic.Unknown)
	delete(b.assets, one.ID)
	b.backup(restic.Unknown)
	b.wantSaved(one, two)
	b.now = b.now.Add(29 * 24 * time.Hour)
	b.backup(restic.Unknown)
	b.wantSaved(one, two)
	b.now = b.now.Add(2 * 24 * time.Hour)
	b.backup(restic.Unknown)
	b.wantSaved(two)
	b.wantPlaceholders(1)

	// The library is made again, as on a new Mac. iCloud knows the photo.
	delete(b.assets, two.ID)
	two.ID = "another"
	b.assets[two.ID] = two
	b.backup(restic.Unknown)
	b.wantFetched()
	b.wantSaved(two)
}

// What is lost on this computer comes back, and nothing is cleaned up until it has.
func TestLost(t *testing.T) {
	for name, lose := range map[string]func(*bench) error{
		"journal": func(b *bench) error { return os.Remove(b.lib.journalPath()) },
		"damaged journal": func(b *bench) error {
			return os.WriteFile(b.lib.journalPath(), []byte(`{"Version`), 0o600)
		},
		"all":              func(b *bench) error { return os.RemoveAll(b.lib.Dir) },
		"one placeholder":  func(b *bench) error { return os.Remove(b.staged()[0]) },
		"all placeholders": func(b *bench) error { return os.RemoveAll(Folder(b.lib.Dir)) },
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			one, two := b.add(1), b.add(2)
			b.backup(restic.Unknown)
			if err := lose(b); err != nil {
				t.Fatal(err)
			}
			b.offline = true
			b.backup(restic.PhotosIncomplete)
			b.wantKeep(true)
			b.offline = false
			b.backup(restic.Unknown)
			b.wantKeep(false)
			b.wantPlaceholders(2)
			b.wantSaved(one, two)
		})
	}
}

// A placeholder is never taken for the photo, whatever the repository has.
func TestOtherRepository(t *testing.T) {
	b := newBench(t)
	one, two := b.add(1), b.add(2)
	b.backup(restic.Unknown)
	b.newRepo("other")
	b.backup(restic.Unknown)
	if len(b.fetched) != 2 {
		t.Errorf("fetched %q", b.fetched)
	}
	b.wantSaved(one, two)
}

func TestSnapshotsRemoved(t *testing.T) {
	b := newBench(t)
	one := b.add(1)
	b.backup(restic.Unknown)
	first := b.snapshots()[0].ID
	two := b.add(2)
	b.backup(restic.Unknown)
	// Only one that lacks a photo is left, and restic has no parent that knows it.
	if err := b.repo.RemoveSnapshot(t.Context(), b.snapshots()[1].ID); err != nil {
		t.Fatal(err)
	}
	b.wantKeep(true)
	b.backup(restic.Unknown)
	b.wantSaved(one, two)
	b.wantKeep(false)
	if !slices.ContainsFunc(b.snapshots(), func(s restic.Snapshot) bool { return s.ID == first }) {
		t.Error("the older snapshot is gone")
	}
}

// A stop at any time loses nothing.
func TestStopped(t *testing.T) {
	b := newBench(t)
	var all []*fakeAsset
	for n := range 12 {
		all = append(all, b.add(n+1))
	}
	b.lib.Portion = 2 * fileSize
	for stopAt := 1; stopAt < 6; stopAt++ {
		ctx, cancel := context.WithCancel(t.Context())
		n := 0
		b.onFetch = func() {
			if n++; n == stopAt {
				cancel()
			}
		}
		b.lib.Backup(ctx, b.repo)
		cancel()
	}
	b.onFetch = nil
	b.backup(restic.Unknown)
	b.wantSaved(all...)
	b.wantPlaceholders(12)
}

func TestForgetExcept(t *testing.T) {
	b := newBench(t)
	b.add(1)
	for range 3 {
		b.backup(restic.Unknown)
	}
	other := t.TempDir()
	if err := os.WriteFile(filepath.Join(other, "a"), []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if _, err := b.repo.Backup(t.Context(), other, nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.repo.ForgetExcept(t.Context(), Folder(b.lib.Dir), 0, 0); err != nil {
		t.Fatal(err)
	}
	rest, err := b.repo.Snapshots(t.Context(), other)
	if err != nil {
		t.Fatal(err)
	}
	// restic keeps the first and the last one of the month.
	if n := len(b.snapshots()); n != 3 || len(rest) != 2 {
		t.Errorf("%d snapshots of the photos, and %d of the other folder", n, len(rest))
	}
}

func TestFileNames(t *testing.T) {
	resources := []Resource{{"photo", "IMG_1.HEIC"}, {"pairedVideo", "IMG_1.MOV"}, {"fullSizePhoto", "FullSizeRender.heic"}, {"adjustmentData", "Adjustments.plist"}}
	got := fileNames("key", day(3), resources)
	for i, want := range []string{"IMG_1_2c70e12b.HEIC", "IMG_1_2c70e12b.MOV", "IMG_1_2c70e12b_edited.heic", "IMG_1_2c70e12b_edits.plist"} {
		if got[i] != "2024/05/"+want {
			t.Errorf("%s, want %s", got[i], want)
		}
	}
	for _, name := range []string{"../../x.jpg", "/etc/passwd", "a\x00b.jpg", "..", "", strings.Repeat("æ", 300) + ".jpg", ".hidden"} {
		got := fileNames("key", time.Time{}, []Resource{{"photo", name}, {"photo", name}})
		if !filepath.IsLocal(got[0]) || strings.Count(got[0], "/") != 1 || len(got[0]) > 200 || got[0] == got[1] || strings.Contains(got[0], "/.") {
			t.Errorf("%q gives %q", name, got)
		}
	}
}

func TestWriteIndexOnlyIfChanged(t *testing.T) {
	b := newBench(t)
	b.add(1)
	b.backup(restic.Unknown)
	path := filepath.Join(Folder(b.lib.Dir), indexName)
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	old, _ := os.ReadFile(path)
	b.backup(restic.Unknown)
	after, err := os.Stat(path)
	if err != nil || !after.ModTime().Equal(before.ModTime()) {
		t.Errorf("written again (%v)", err)
	}
	if now, _ := os.ReadFile(path); !bytes.Equal(old, now) {
		t.Error("changed")
	}
}
