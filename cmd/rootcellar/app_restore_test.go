// SPDX-License-Identifier: MPL-2.0

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tn8or/rootcellar/internal/cli"
	"github.com/tn8or/rootcellar/internal/secrets"
	"github.com/tn8or/rootcellar/internal/state"
)

// newest returns the first folder with backups, and its newest one.
func newest(t *testing.T, a *cli.App) (cli.HistoryFolder, string) {
	t.Helper()
	h, err := a.Snapshots(t.Context(), "")
	wantCode(t, err, "")
	if len(h.Folders) == 0 || len(h.Folders[0].Backups) == 0 {
		t.Fatalf("no backups in %+v", h)
	}
	return h.Folders[0], h.Folders[0].Backups[0].ID
}

func entries(t *testing.T, a *cli.App, snapshot, folder string) []cli.Entry {
	t.Helper()
	all, err := a.List(t.Context(), snapshot, folder)
	wantCode(t, err, "")
	return all
}

func names(all []cli.Entry) (names []string) {
	for _, e := range all {
		names = append(names, e.Name)
	}
	return names
}

func TestAppRestore(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	odd := "a [b] $HOME 😀"
	if runtime.GOOS != "windows" {
		odd += ` <img src=x> "*`
	}
	for _, folder := range []string{"sub", "empty", odd} {
		if err := os.Mkdir(filepath.Join(w.docs, folder), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	w.write(filepath.Join(w.docs, "letter"), "first")
	w.write(filepath.Join(w.docs, "sub", "b"), "b")
	w.write(filepath.Join(w.docs, odd, "B"), "odd")
	w.setUp().want(0, words("backup"))
	w.write(filepath.Join(w.docs, "letter"), "second")
	w.want(0, words("backup"))

	a := w.app()
	_, err := a.List(t.Context(), strings.Repeat("a", 64), "/")
	wantCode(t, err, "not-listed")
	h, err := a.Snapshots(t.Context(), "")
	wantCode(t, err, "")
	if h.Partly || len(h.Folders) != 1 || h.Folders[0].Folder != w.docs || h.Folders[0].Other || len(h.Folders[0].Backups) != 2 {
		t.Fatalf("%+v", h)
	}
	folder := h.Folders[0]
	for i, b := range folder.Backups {
		if since := time.Since(time.UnixMilli(b.Began)); b.Files != 3 || b.Ended < b.Began || since < 0 || since > time.Hour {
			t.Errorf("backup %d is %+v", i, b)
		}
	}
	if folder.Backups[0].Began <= folder.Backups[1].Began {
		t.Error("the newest is not first")
	}
	if only, err := a.Snapshots(t.Context(), w.docs); err != nil || len(only.Folders) != 1 {
		t.Errorf("of one folder: %+v, %v", only, err)
	}
	_, err = a.Snapshots(t.Context(), w.dir)
	wantCode(t, err, "no-backups")

	old := folder.Backups[1].ID
	all := entries(t, a, old, folder.Path)
	if want := []string{odd, "empty", "sub", "letter"}; !slices.Equal(names(all), want) {
		t.Errorf("listed %q, want %q", names(all), want)
	}
	if e := all[3]; e.Kind != "file" || e.Size != "5 bytes" || time.Since(time.UnixMilli(e.Changed)) > time.Hour {
		t.Errorf("%+v", e)
	}
	if e := all[2]; e.Kind != "folder" || e.Size != "" {
		t.Errorf("%+v", e)
	}

	// Only what was listed can be asked for.
	for _, other := range []string{folder.Path + "/sub/b", folder.Path + "/nothing", path.Dir(folder.Path), "/", "", folder.Path + "/sub/..", all[3].Path} {
		_, err := a.List(t.Context(), old, other)
		wantCode(t, err, "not-listed")
	}
	into := filepath.Join(w.dir, "back")
	_, err = a.Restore(t.Context(), old, folder.Path+"/sub/b", into)
	wantCode(t, err, "not-listed")
	wantGone(t, into)

	got, err := a.Restore(t.Context(), old, all[3].Path, into)
	wantCode(t, err, "")
	if got.Files != 1 || got.Folder != into || got.Name != "letter" || len(got.Failed) != 0 {
		t.Errorf("%+v", got)
	}
	w.wantFile(filepath.Join(into, "letter"), "first")
	w.wantFile(filepath.Join(w.docs, "letter"), "second")
	wantGone(t, into+" (not finished)")

	// Nothing that is there is touched, also not an empty folder that somebody has made.
	_, err = a.Restore(t.Context(), old, folder.Path, into)
	wantCode(t, err, "taken", into)
	w.wantFile(filepath.Join(into, "letter"), "first")
	half := filepath.Join(w.dir, "half") // and the text names what is in the way
	if err := os.Mkdir(half+" (not finished)", 0o700); err != nil {
		t.Fatal(err)
	}
	_, err = a.Restore(t.Context(), old, folder.Path, half)
	wantCode(t, err, "taken", half+" (not finished)")

	for i, item := range []string{folder.Path, all[0].Path, all[1].Path} {
		into := filepath.Join(w.dir, fmt.Sprint("back", i))
		got, err := a.Restore(t.Context(), old, item, into)
		wantCode(t, err, "")
		if want := []int{3, 1, 0}[i]; got.Files != want {
			t.Errorf("%s: %+v, want %d files", item, got, want)
		}
	}
	w.wantFile(filepath.Join(w.dir, "back0", filepath.Base(w.docs), odd, "B"), "odd")

	inside := entries(t, a, old, all[0].Path)
	if len(inside) != 1 || inside[0].Name != "B" {
		t.Errorf("in %s: %+v", odd, inside)
	}
	a.ForgetHistory()
	_, err = a.List(t.Context(), old, folder.Path)
	wantCode(t, err, "not-listed")
}

// A computer that replaces another one gets its files back before anything is installed.
func TestAppRestoreAfterImport(t *testing.T) {
	w := newPreparer(t)
	w.setUp()
	file, password := w.export()
	w.moveTo("bo")
	w.write(filepath.Join(w.docs, "letter"), "dear me")
	a := w.app()
	_, err := a.OpenSetup(t.Context(), file, password)
	wantCode(t, err, "")
	_, err = a.Snapshots(t.Context(), "")
	wantCode(t, err, "not-set-up")
	_, err = a.UseSetup(t.Context())
	wantCode(t, err, "")
	_, err = a.Snapshots(t.Context(), "")
	wantCode(t, err, "no-backups")
	w.want(0, words("backup"))

	bo := w.docs
	w.moveTo("new bo")
	a = w.app()
	_, err = a.OpenSetup(t.Context(), file, password)
	wantCode(t, err, "")
	got, err := a.UseSetup(t.Context())
	wantCode(t, err, "")
	if got.Others == nil || got.Others.Folder != bo {
		t.Fatalf("%+v", got)
	}
	folder, id := newest(t, a)
	if folder.Folder != bo || !folder.Other {
		t.Errorf("%+v", folder)
	}
	into := filepath.Join(w.dir, "back")
	_, err = a.Restore(t.Context(), id, folder.Path, into)
	wantCode(t, err, "")
	w.wantFile(filepath.Join(into, filepath.Base(bo), "letter"), "dear me")
}

// The state says which computer this is, and must not keep anybody from the backups.
func TestAppRestoreWithoutState(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.write(filepath.Join(w.docs, "a"), "a")
	w.setUp().want(0, words("backup"))
	w.write(w.data.State(), "{damaged")
	a := w.app()
	folder, id := newest(t, a)
	if folder.Other {
		t.Error("it says that the backups are of another computer, which it cannot know")
	}
	into := filepath.Join(w.dir, "back")
	_, err := a.Restore(t.Context(), id, folder.Path, into)
	wantCode(t, err, "")
	w.wantFile(filepath.Join(into, "My docs", "a"), "a")

	w.secrets.Delete(secrets.RepoKey)
	_, err = w.app().Snapshots(t.Context(), "")
	wantCode(t, err, "no-key", "recovery code")
}

// The lock is that of the background job, and a cleanup locks the backups for hours.
func TestAppRestoreWhileOthersWork(t *testing.T) {
	w := newWorld(t)
	w.write(filepath.Join(w.docs, "a"), "a")
	w.setUp().want(0, words("backup"))
	lock, err := w.data.Lock("run")
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Unlock()
	w.restic = func(context.Context, string) (string, error) { return os.Executable() }
	t.Setenv(lockedEnv, os.Getenv("RESTIC_BIN"))
	a := w.app()
	folder, id := newest(t, a)
	if got := names(entries(t, a, id, folder.Path)); !slices.Equal(got, []string{"a"}) {
		t.Errorf("%q", got)
	}
	into := filepath.Join(w.dir, "back")
	_, err = a.Restore(t.Context(), id, folder.Path, into)
	wantCode(t, err, "")
	w.wantFile(filepath.Join(into, "My docs", "a"), "a")
	if holder, held := w.data.Holder(); !held || holder.Command != "run" {
		t.Errorf("the lock is now %+v, %v", holder, held)
	}

	// A cleanup removes what it has packed anew. That is no damage.
	packs, _ := filepath.Glob(filepath.Join(w.dir, "disk", "backup", "data", "*", "*"))
	for _, pack := range packs {
		if err := errors.Join(os.Chmod(pack, 0o600), os.Remove(pack)); err != nil {
			t.Fatal(err)
		}
	}
	got, err := a.Restore(t.Context(), id, folder.Path, filepath.Join(w.dir, "back2"))
	wantCode(t, err, "cleanup", "Try again later")
	if said := cli.Explain(err); strings.Contains(said.Text+said.Do, "damaged") || got.Details == "" {
		t.Errorf("%+v, %+v", said, got)
	}
}

// All in a folder is missing if its list of files is lost, and restic only names the folder.
func TestAppRestoreOfLostFolder(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	if err := os.Mkdir(filepath.Join(w.docs, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	w.write(filepath.Join(w.docs, "sub", "b"), "b")
	w.write(filepath.Join(w.docs, "sub", "c"), "c")
	w.write(filepath.Join(w.docs, "first"), "first")
	pack := filepath.Join(w.dir, "disk", "backup", "data", "*", "*")
	w.setUp().want(0, words("backup"))
	w.write(filepath.Join(w.docs, "later"), "later")
	old, _ := filepath.Glob(pack)
	w.want(0, words("backup"))
	// The second backup uses the list of sub from the first. The content of the files is in
	// other data files, which cannot be told apart by name, so each is tried.
	a := w.app()
	folder, id := newest(t, a)
	found := false
	for i, gone := range old {
		if err := errors.Join(os.Chmod(gone, 0o600), os.Rename(gone, gone+".gone"), os.RemoveAll(w.data.Cache())); err != nil {
			t.Fatal(err)
		}
		got, err := a.Restore(t.Context(), id, folder.Path, filepath.Join(w.dir, fmt.Sprint("back", i)))
		if slices.Contains(got.Failed, cli.FailedItem{Name: filepath.Join("My docs", "sub"), Folder: true}) {
			found = true
			wantCode(t, err, "damaged", "all that was in it may be missing")
			w.wantFile(filepath.Join(got.Folder, "My docs", "later"), "later")
		}
		if err := os.Rename(gone+".gone", gone); err != nil {
			t.Fatal(err)
		}
	}
	if !found {
		t.Error("no folder was told to be lost")
	}
}

// What is listed at the same time, and by another window, has logs of its own.
func TestAppListsAtTheSameTime(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.write(filepath.Join(w.docs, "a"), "a")
	w.setUp().want(0, words("backup"))
	a := w.app()
	folder, id := newest(t, a)
	problems := make(chan error, 4)
	for i := range cap(problems) {
		go func() {
			var err error
			if i%2 == 0 {
				_, err = a.Snapshots(t.Context(), "")
			} else {
				_, err = a.List(t.Context(), id, folder.Path)
			}
			problems <- err
		}()
	}
	for range cap(problems) {
		wantCode(t, <-problems, "")
	}
}

func TestAppRestoreIsCancelled(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	// restic tells of each data file when it has all of it. The first is small, as it is from
	// a backup of its own. At 1 MiB a second, the others take longer than the test waits, on
	// any computer.
	w.writeRandom(filepath.Join(w.docs, "a small one"), 100<<10)
	w.setUp().want(0, words("backup"))

	slow := filepath.Join(t.TempDir(), slowName+filepath.Ext(os.Args[0]))
	self, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(slow, self, 0o700); err != nil {
		t.Fatal(err)
	}
	w.restic = func(context.Context, string) (string, error) { return slow, nil }
	w.writeRandom(filepath.Join(w.docs, "large"), 100<<20)
	w.want(0, words("backup"))
	a := w.app()
	folder, id := newest(t, a)

	stopped, stop := context.WithCancel(t.Context())
	stop()
	_, err = a.Snapshots(stopped, "")
	wantCancelled(t, err)
	_, err = a.List(stopped, id, folder.Path)
	wantCancelled(t, err)
	into := filepath.Join(w.dir, "nothing")
	got, err := a.Restore(stopped, id, folder.Path, into)
	wantCancelled(t, err)
	wantGone(t, into)
	wantGone(t, into+" (not finished)")
	if got.Folder != "" {
		t.Errorf("nothing is there, but it says %+v", got)
	}

	// While it is fetched.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	into = filepath.Join(w.dir, "back")
	type result struct {
		cli.Restored
		err error
	}
	ended := make(chan result, 1)
	go func() {
		got, err := a.Restore(ctx, id, folder.Path, into)
		ended <- result{got, err}
	}()
	for begin := time.Now(); slices.Contains([]string{"", "0 bytes"}, a.Restoring().Done); time.Sleep(time.Millisecond) {
		if len(ended) > 0 || time.Since(begin) > time.Minute {
			t.Fatalf("no progress was seen: %+v", a.Restoring())
		}
	}
	// Who finds it after a crash can see that it is not whole.
	if _, err := os.Stat(into + " (not finished)"); err != nil {
		t.Error(err)
	}
	wantGone(t, into)
	_, err = a.Restore(t.Context(), id, folder.Path, filepath.Join(w.dir, "other"))
	wantCode(t, err, "busy")
	cancel()
	r := <-ended
	wantCancelled(t, r.err)
	if r.Folder != into+" (not finished)" || !strings.Contains(cli.Explain(r.err).Do, "right size but wrong content") {
		t.Errorf("%+v, %+v", r.Restored, cli.Explain(r.err))
	}
	if _, err := os.Stat(r.Folder); err != nil {
		t.Error(err)
	}
	wantGone(t, into)
	if locks, _ := os.ReadDir(filepath.Join(w.dir, "disk", "backup", "locks")); len(locks) > 0 {
		t.Errorf("restic left %d locks", len(locks))
	}
	if p := a.Restoring(); p != (cli.RestoreProgress{}) {
		t.Errorf("after the end: %+v", p)
	}
}

func wantCancelled(t *testing.T, err error) {
	t.Helper()
	if e := cli.Explain(err); e.Code != "cancelled" {
		t.Errorf("%+v, want cancelled", e)
	}
}

func TestAppRestoreOfDamaged(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.writeRandom(filepath.Join(w.docs, "one"), 20<<20)
	w.write(filepath.Join(w.docs, "small"), "small")
	w.setUp().want(0, words("backup"))
	largest, content := "", []byte(nil)
	packs, _ := filepath.Glob(filepath.Join(w.dir, "disk", "backup", "data", "*", "*"))
	for _, pack := range packs {
		if b, err := os.ReadFile(pack); err == nil && len(b) > len(content) {
			largest, content = pack, b
		}
	}
	content[len(content)/2] ^= 1
	if err := os.Chmod(largest, 0o600); err != nil {
		t.Fatal(err)
	}
	w.write(largest, string(content))

	a := w.app()
	folder, id := newest(t, a)
	into := filepath.Join(w.dir, "back")
	got, err := a.Restore(t.Context(), id, folder.Path, into)
	wantCode(t, err, "damaged", "another time", "All other files are there")
	if got.Folder != into+" (not finished)" || len(got.Failed) == 0 || got.Details == "" {
		t.Errorf("%+v", got)
	}
	for _, name := range []string{"one", "small"} {
		want, err := os.ReadFile(filepath.Join(w.docs, name))
		if err != nil {
			t.Fatal(err)
		}
		there, _ := os.ReadFile(filepath.Join(got.Folder, "My docs", name))
		if told := slices.Contains(got.Failed, cli.FailedItem{Name: filepath.Join("My docs", name)}); told == bytes.Equal(there, want) {
			t.Errorf("%s: %v that it failed, in %+v", name, told, got.Failed)
		}
	}
}

func TestAppRestoreNotReachable(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.write(filepath.Join(w.docs, "a"), "a")
	w.setUp().want(0, words("backup"))
	a := w.app()
	folder, id := newest(t, a)
	disk := filepath.Join(w.dir, "disk")
	if err := os.Rename(disk, disk+"2"); err != nil {
		t.Fatal(err)
	}
	_, err := a.Snapshots(t.Context(), "")
	wantCode(t, err, "not-reachable", "connected")
	_, err = a.List(t.Context(), id, folder.Path)
	wantCode(t, err, "not-reachable")
	into := filepath.Join(w.dir, "back")
	_, err = a.Restore(t.Context(), id, folder.Path, into)
	wantCode(t, err, "not-reachable")
	wantGone(t, into)
	// The place is looked at too.
	if err := os.Rename(disk+"2", disk); err != nil {
		t.Fatal(err)
	}
	_, err = a.Restore(t.Context(), id, folder.Path, filepath.Join(w.dir, "nothing", "back"))
	wantCode(t, err, "place", "another place")
}

// Backups of other computers and folders are kept apart.
func TestAppHistoryOfSeveral(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.write(filepath.Join(w.docs, "a"), "a")
	w.setUp().want(0, words("backup"))
	st := w.state()
	st.MachineID = "0123456789"
	st.Folders = map[string]state.FolderState{}
	if err := errors.Join(st.Save(w.data.State())); err != nil {
		t.Fatal(err)
	}
	h, err := w.app().Snapshots(t.Context(), "")
	wantCode(t, err, "")
	if len(h.Folders) != 1 || !h.Folders[0].Other || h.Folders[0].Computer != "" {
		t.Errorf("only another computer: %+v", h)
	}
	w.want(0, words("backup"))
	st = w.state()
	st.MachineID = "third"
	if err := st.Save(w.data.State()); err != nil {
		t.Fatal(err)
	}
	h, err = w.app().Snapshots(t.Context(), "")
	wantCode(t, err, "")
	if len(h.Folders) != 2 || h.Folders[0].Computer != "01234567" || !h.Folders[1].Other || h.Folders[1].Computer == "" {
		t.Errorf("two others: %+v", h)
	}
	w.want(0, words("backup"))
	h, err = w.app().Snapshots(t.Context(), "")
	wantCode(t, err, "")
	if len(h.Folders) != 3 || h.Folders[0].Other || !h.Folders[1].Other || !h.Folders[2].Other {
		t.Errorf("the own ones are not first: %+v", h)
	}
}
