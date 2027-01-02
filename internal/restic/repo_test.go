// SPDX-License-Identifier: MPL-2.0

package restic

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func newRepo(t *testing.T) *Repo {
	t.Helper()
	r := &Repo{R: realRunner(t), Machine: "machine-1"}
	if err := r.Init(t.Context()); err != nil {
		t.Fatal(err)
	}
	return r
}

// write creates files under dir. Names use slashes; the content is the name.
func write(t *testing.T, dir string, names ...string) {
	t.Helper()
	for _, name := range names {
		file := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func backup(t *testing.T, r *Repo, folder string, excludes ...string) BackupResult {
	t.Helper()
	res, err := r.Backup(t.Context(), folder, excludes)
	if err != nil {
		t.Fatal(err)
	}
	if res.SnapshotID == "" || len(res.Unreadable) != 0 {
		t.Fatalf("result %+v", res)
	}
	return res
}

// backupAt makes a snapshot with the given time.
func backupAt(t *testing.T, r *Repo, folder string, at time.Time) {
	t.Helper()
	err := r.R.Run(t.Context(), nil, "backup", "--json", "--host="+r.Machine, "--time="+at.Local().Format(time.DateTime), folder)
	if err != nil {
		t.Error(err)
	}
}

// backupAtAll makes a snapshot for each time. restic spends most of a second on
// the password, so it runs several at once. The first one runs alone, as restic
// can fail to read a new cache that another restic is still making.
func backupAtAll(t *testing.T, r *Repo, folder string, times []time.Time) {
	t.Helper()
	backupAt(t, r, folder, times[0])
	var wg sync.WaitGroup
	slots := make(chan struct{}, runtime.NumCPU())
	for _, at := range times[1:] {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			backupAt(t, r, folder, at)
		})
	}
	wg.Wait()
}

func snapshots(t *testing.T, r *Repo, folder string) []Snapshot {
	t.Helper()
	s, err := r.Snapshots(t.Context(), folder)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func list(t *testing.T, r *Repo, id string) []Node {
	t.Helper()
	nodes, err := r.List(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return nodes
}

// find returns the node whose path ends in suffix.
func find(t *testing.T, nodes []Node, suffix string) Node {
	t.Helper()
	i := slices.IndexFunc(nodes, func(n Node) bool { return strings.HasSuffix(n.Path, suffix) })
	if i < 0 {
		t.Fatalf("no %q in %v", suffix, nodes)
	}
	return nodes[i]
}

// tree returns the files and folders under dir, with slashes.
func tree(t *testing.T, dir string) []string {
	t.Helper()
	var names []string
	err := filepath.WalkDir(dir, func(p string, _ os.DirEntry, err error) error {
		if rel, _ := filepath.Rel(dir, p); rel != "." {
			names = append(names, filepath.ToSlash(rel))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return names
}

func TestBackupAndRestore(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	src := filepath.Join(t.TempDir(), "My Folder")
	write(t, src, "sub/file with æøå.txt", "other.txt", "empty/x")
	if err := os.Remove(filepath.Join(src, "empty", "x")); err != nil {
		t.Fatal(err)
	}
	res := backup(t, r, src)
	if res.FilesNew != 2 || res.FilesChanged != 0 || res.BytesAdded <= 0 {
		t.Errorf("result %+v", res)
	}
	nodes := list(t, r, res.SnapshotID)
	file := find(t, nodes, "/My Folder/sub/file with æøå.txt")
	if file.Type != "file" || file.Size != int64(len("sub/file with æøå.txt")) || time.Since(file.ModTime) > time.Hour || time.Since(file.ChangeTime) > time.Hour {
		t.Errorf("node %+v", file)
	}

	for _, tc := range []struct {
		suffix string
		want   []string
	}{
		{"/file with æøå.txt", []string{"file with æøå.txt"}},
		{"/My Folder/sub", []string{"sub", "sub/file with æøå.txt"}},
		{"/My Folder/empty", []string{"empty"}},
	} {
		target := filepath.Join(t.TempDir(), "-new", "target")
		if err := r.Restore(t.Context(), res.SnapshotID, find(t, nodes, tc.suffix).Path, target); err != nil {
			t.Fatal(err)
		}
		if got := tree(t, target); !slices.Equal(got, tc.want) {
			t.Errorf("%s: restored %q, want %q", tc.suffix, got, tc.want)
		}
	}

	for _, whole := range []string{"", "/"} {
		target := t.TempDir() // exists and is empty
		if err := r.Restore(t.Context(), res.SnapshotID, whole, target); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(target, filepath.FromSlash(file.Path)))
		if err != nil || string(got) != "sub/file with æøå.txt" {
			t.Errorf("path %q: restored %q, error %v", whole, got, err)
		}
	}

	write(t, src, "third.txt")
	if err := os.WriteFile(filepath.Join(src, "other.txt"), []byte("changed now"), 0o600); err != nil {
		t.Fatal(err)
	}
	if res := backup(t, r, src); res.FilesNew != 1 || res.FilesChanged != 1 {
		t.Errorf("second result %+v", res)
	}
}

func TestRestoreTakesPathLiterally(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	src := t.TempDir()
	names := []string{"a[b]c", "!x", "$HOME", "-dash", "a,b"}
	if runtime.GOOS != "windows" {
		names = append(names, "a*c", "a?c", "**", `back\slash`, "[", " space ", "a:b")
	}
	for _, name := range names {
		write(t, src, name+"/f", name+"/abc")
	}
	write(t, src, "abc/f", "x/f", "backslash/f")
	id := backup(t, r, src).SnapshotID
	nodes := list(t, r, id)
	for _, name := range names {
		target := filepath.Join(t.TempDir(), "out")
		if err := r.Restore(t.Context(), id, find(t, nodes, "/"+name).Path, target); err != nil {
			t.Errorf("%q: %v", name, err)
			continue
		}
		if got, want := tree(t, target), []string{name, name + "/abc", name + "/f"}; !slices.Equal(got, want) {
			t.Errorf("%q: restored %q", name, got)
		}
		// The same characters in the parent.
		target = filepath.Join(t.TempDir(), "out")
		if err := r.Restore(t.Context(), id, find(t, nodes, "/"+name+"/f").Path, target); err != nil {
			t.Errorf("%q: %v", name, err)
			continue
		}
		if got := tree(t, target); !slices.Equal(got, []string{"f"}) {
			t.Errorf("%q: restored %q, want f", name, got)
		}
	}
}

func TestRestoreMissingPath(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	src := t.TempDir()
	write(t, src, "a")
	id := backup(t, r, src).SnapshotID
	file := find(t, list(t, r, id), "/a").Path
	for _, missing := range []string{file + "b", path.Dir(file) + "x/a"} {
		wantError(t, r.Restore(t.Context(), id, missing, filepath.Join(t.TempDir(), "out")), NotInSnapshot)
	}
}

func TestRestoreRefusesNonEmptyTarget(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	src := t.TempDir()
	write(t, src, "a")
	id := backup(t, r, src).SnapshotID
	target := t.TempDir()
	write(t, target, "mine")
	if err := r.Restore(t.Context(), id, "", target); err == nil {
		t.Error("restored into a folder with files")
	}
	if got := tree(t, target); !slices.Equal(got, []string{"mine"}) {
		t.Errorf("target holds %q", got)
	}
	if err := r.Restore(t.Context(), id, "", filepath.Join(target, "mine")); err == nil {
		t.Error("restored into a file")
	}
}

func TestRestoreFailureKinds(t *testing.T) {
	for mode, want := range map[string]Kind{"restore-damaged": Damaged, "restore-full": LocalDiskFull, "restore-path": Unknown} {
		t.Run(mode, func(t *testing.T) {
			r := &Repo{R: fakeRunner(t, mode), Machine: "m"}
			e := wantError(t, r.Restore(t.Context(), fakeSnapshot, "", filepath.Join(t.TempDir(), "out")), want)
			if items := map[string][]string{"restore-damaged": {"/f1", "/f2"}, "restore-full": {"/f1"},
				"restore-path": {"/ciphertext verification failed/no space left on device"}}[mode]; !slices.Equal(e.Items, items) {
				t.Errorf("items %q, want %q", e.Items, items)
			}
		})
	}
}

func TestExcludes(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	src := t.TempDir()
	write(t, src, "keep.txt", "sub/keep.txt", "node_modules/m.js", "sub/node_modules/m.js", "a.tmp", "sub/b.tmp",
		"-dash", "a,b", "$HOME", "#hash", " space", "!bang", "Upper.LOG")
	id := backup(t, r, src, "node_modules", "*.tmp", "-dash", "a,b", "$HOME", "#hash", " space", "[!]bang", "*.log").SnapshotID
	var got []string
	base := "/" + filepath.Base(src) + "/"
	for _, n := range list(t, r, id) {
		if _, rel, ok := strings.Cut(n.Path, base); ok {
			got = append(got, rel)
		}
	}
	want := []string{"keep.txt", "sub", "sub/keep.txt"}
	if !ignoreCase {
		want = append([]string{"Upper.LOG"}, want...)
	}
	if !slices.Equal(got, want) {
		t.Errorf("saved %q, want %q", got, want)
	}
}

// CheckPattern must refuse the patterns that restic does, and no others.
func TestCheckPattern(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	src := t.TempDir()
	write(t, src, "a")
	patterns := []string{"*.tmp", "[", "a[", "[]a]", "[z-a]", `a\`, `\[`, "[^]", "**/[", "a/[/b", "[a]/ok", "[-]", "[a-]", "[!]x",
		"[[]", "**", "a//[b", "[/]", "../[", "[/../a", "Ø[æ-å]", "name [1", "name [1]"}
	args := []string{"backup", "--dry-run"}
	for _, pattern := range patterns {
		args = append(args, "--exclude="+pattern)
	}
	err := r.R.Run(t.Context(), nil, append(args, src)...)
	if err == nil {
		t.Fatal("restic refuses nothing")
	}
	refused := strings.Split(err.Error(), "\n") // one on each line after the first
	refused[len(refused)-1] = strings.TrimSuffix(refused[len(refused)-1], " (exit code 1)")
	for _, pattern := range patterns {
		if got := CheckPattern(pattern); (got != nil) != slices.Contains(refused, pattern) {
			t.Errorf("%q: %v, but restic refuses %q", pattern, got, refused)
		}
	}
}

func TestSamePath(t *testing.T) {
	a, b := filepath.Join("x", "Docs"), filepath.Join("x", "docs")
	if !samePath(a, a+string(filepath.Separator)) || samePath(a, filepath.Join(a, "y")) {
		t.Error("paths are not compared cleaned")
	}
	if samePath(a, b) != ignoreCase {
		t.Errorf("letter case: got %v, want %v", !ignoreCase, ignoreCase)
	}
}

func TestBackupSourceMissing(t *testing.T) {
	// The binary does not exist, so starting restic would give another kind.
	r := &Repo{R: &Runner{Bin: filepath.Join(t.TempDir(), "nope")}, Machine: "m"}
	_, err := r.Backup(t.Context(), filepath.Join(t.TempDir(), "gone"), nil)
	wantError(t, err, SourceMissing)
}

func TestBackupWithoutSummary(t *testing.T) {
	r := &Repo{R: fakeRunner(t, "backup-no-summary"), Machine: "m"}
	_, err := r.Backup(t.Context(), t.TempDir(), nil)
	wantError(t, err, Unknown)
}

// Without a machine ID, restic would use the host name or touch every machine.
func TestNoMachine(t *testing.T) {
	r := &Repo{R: fakeRunner(t, "args")}
	if _, err := r.Backup(t.Context(), t.TempDir(), nil); err == nil {
		t.Error("Backup: no error")
	}
	if err := r.Forget(t.Context(), 90, 12); err == nil {
		t.Error("Forget: no error")
	}
	if _, err := r.Snapshots(t.Context(), ""); err == nil {
		t.Error("Snapshots: no error")
	}
}

func TestBackupSymlinkedFolder(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	dir := t.TempDir()
	real, link := filepath.Join(dir, "real"), filepath.Join(dir, "link")
	write(t, real, "a.txt")
	if err := os.Symlink(real, link); err != nil {
		t.Skip("cannot make a symbolic link here:", err)
	}
	find(t, list(t, r, backup(t, r, link).SnapshotID), "/a.txt")
	backup(t, r, link+string(filepath.Separator))
	got := snapshots(t, r, link)
	if len(got) != 2 || !slices.Equal(got[0].Paths, got[1].Paths) {
		t.Errorf("snapshots %+v, want two with the same path", got)
	}

	if err := os.RemoveAll(real); err != nil {
		t.Fatal(err)
	}
	_, err := r.Backup(t.Context(), link, nil)
	wantError(t, err, SourceMissing)
}

func TestUnreadableFile(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	src := t.TempDir()
	write(t, src, "open.txt", "secret.txt")
	secret := filepath.Join(src, "secret.txt")
	lockOut(t, secret)
	res, err := r.Backup(t.Context(), src, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Unreadable) != 1 || !samePath(res.Unreadable[0].Path, secret) || res.Unreadable[0].Message == "" {
		t.Errorf("result %+v, want one unreadable file", res)
	}
	find(t, list(t, r, res.SnapshotID), "/open.txt")
}

func TestUnreadableRoot(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	dir := t.TempDir()
	src, link := filepath.Join(dir, "src"), filepath.Join(dir, "link")
	write(t, src, "a.txt")
	folders := []string{src, src + string(filepath.Separator)}
	if err := os.Symlink(src, link); err != nil {
		t.Log("not tested through a symbolic link:", err)
	} else {
		folders = append(folders, link)
	}
	lockOut(t, src)
	for _, folder := range folders {
		_, err := r.Backup(t.Context(), folder, nil)
		wantError(t, err, SourceUnreadable)
	}
	lockOut(t, dir)
	_, err := r.Backup(t.Context(), src, nil)
	wantError(t, err, SourceUnreadable)
}

// Nothing but unreadable files is not the work of an exclude rule.
func TestOnlyUnreadableFiles(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	src := t.TempDir()
	write(t, src, "secret.txt")
	lockOut(t, filepath.Join(src, "secret.txt"))
	_, err := r.Backup(t.Context(), src, nil)
	wantError(t, err, SourceUnreadable)
	if got := snapshots(t, r, ""); len(got) != 0 {
		t.Errorf("snapshots left: %+v", got)
	}
}

// What restic calls the folder must match what Backup and Snapshots compare with.
func TestFolderPathMatchesRestic(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	src := filepath.Join(t.TempDir(), "My Folder")
	write(t, src, "a.txt")
	backup(t, r, src)
	stored, err := Resolve(src)
	if err != nil {
		t.Fatal(err)
	}
	spellings := []string{src, src + string(filepath.Separator)}
	if ignoreCase {
		spellings = append(spellings, strings.ToUpper(src))
	}
	for _, folder := range spellings {
		got := snapshots(t, r, folder)
		if len(got) != 1 || !slices.Equal(got[0].Paths, []string{stored}) {
			t.Errorf("%s: got %+v, want one snapshot of %s", folder, got, stored)
		}
	}

	lockOut(t, src)
	var items []string
	err = r.run(t.Context(), func(m message) {
		if m.Type == "error" && m.During == "archival" {
			items = append(items, m.Item)
		}
	}, "backup", "--json", "--host="+r.Machine, "--", stored)
	if err == nil {
		t.Error("restic read the locked folder")
	}
	if len(items) != 1 || !samePath(items[0], stored) {
		t.Errorf("restic reports %q, want %q", items, stored)
	}
}

func TestBackupRootError(t *testing.T) {
	for _, tc := range []struct {
		mode    string
		kind    Kind // Unknown means success
		message string
	}{
		{"root-files", Unknown, ""},
		{"root-folders", Unknown, ""},
		{"root-empty", SourceUnreadable, "incomplete metadata"},
		{"root-empty-kept", SourceUnreadable, "could not be removed"},
		{"root-empty-stuck", SourceUnreadable, "could not be removed"},
		{"root-empty-unlisted", SourceUnreadable, fakeSnapshot + " was kept"},
		{"root-empty-other", SourceUnreadable, fakeSnapshot + " was kept"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			src := t.TempDir()
			write(t, src, "a")
			stored, err := Resolve(src)
			if err != nil {
				t.Fatal(err)
			}
			node := "/" + strings.Join(snapshotPath(stored)[:2], "/")
			if tc.mode == "root-empty-other" {
				node += "x"
			}
			t.Setenv("ROOTCELLAR_FAKE_NODE", node)
			r := &Repo{R: fakeRunner(t, tc.mode), Machine: "m"}
			res, err := r.Backup(t.Context(), src, nil)
			if len(res.Unreadable) != 1 || !samePath(res.Unreadable[0].Path, src) {
				t.Errorf("unreadable %+v, want the folder", res.Unreadable)
			}
			if tc.kind == Unknown {
				if err != nil || res.SnapshotID != fakeSnapshot {
					t.Errorf("result %+v, error %v", res, err)
				}
				return
			}
			e := wantError(t, err, tc.kind)
			if !strings.Contains(e.Message, "incomplete metadata") || !strings.Contains(e.Message, tc.message) {
				t.Errorf("message %q", e.Message)
			}
			if tc.mode == "root-empty" && strings.Contains(e.Message, "removed") {
				t.Errorf("message %q", e.Message)
			}
			if res.SnapshotID != "" {
				t.Error("returned a snapshot that is not usable")
			}
		})
	}
}

// Before the first backup, nothing else runs that would remove the lock.
func TestBackupRemovesStaleLock(t *testing.T) {
	t.Setenv("ROOTCELLAR_FAKE_LOG", filepath.Join(t.TempDir(), "unlocked"))
	res, err := (&Repo{R: fakeRunner(t, "stale-lock"), Machine: "m"}).Backup(t.Context(), t.TempDir(), nil)
	if err != nil || res.SnapshotID != fakeSnapshot {
		t.Errorf("result %+v, error %v", res, err)
	}
}

// On Windows, a restic that starts fails if another one is removing files from the cache.
func TestCacheChangedByAnother(t *testing.T) {
	for mode, want := range map[string]struct {
		runs int
		ok   bool
	}{
		"cache-race":           {3, true},
		"cache-race-always":    {3, false},
		"cache-race-elsewhere": {1, false},
	} {
		runs := filepath.Join(t.TempDir(), "runs")
		t.Setenv("ROOTCELLAR_FAKE_LOG", runs)
		res, err := (&Repo{R: fakeRunner(t, mode), Machine: "m"}).Backup(t.Context(), t.TempDir(), nil)
		if (err == nil) != want.ok || want.ok && res.SnapshotID != fakeSnapshot {
			t.Errorf("%s: result %+v, error %v", mode, res, err)
		}
		if b, err := os.ReadFile(runs); err != nil || len(b) != want.runs {
			t.Errorf("%s: %d runs, want %d (%v)", mode, len(b), want.runs, err)
		}
	}
}

// The user must be able to find a snapshot that may be empty.
func TestBackupNamesSnapshotThatCannotBeListed(t *testing.T) {
	src := t.TempDir()
	write(t, src, "a")
	res, err := (&Repo{R: fakeRunner(t, "root-list-fails"), Machine: "m"}).Backup(t.Context(), src, nil)
	wantError(t, err, Unknown)
	if !strings.Contains(err.Error(), fakeSnapshot) || res.SnapshotID != "" {
		t.Errorf("result %+v, error %v", res, err)
	}
}

func TestSnapshotPath(t *testing.T) {
	tests := map[string][]string{"/": nil, "/a": {"a"}, "/a b/c": {"a b", "c"}}
	if runtime.GOOS == "windows" {
		tests = map[string][]string{`C:\`: {"C"}, `C:\a b\c`: {"C", "a b", "c"}, `\\server\share\a`: {`\\server\share`, "a"}}
	}
	for folder, want := range tests {
		if got := snapshotPath(folder); !slices.Equal(got, want) {
			t.Errorf("snapshotPath(%q) = %q, want %q", folder, got, want)
		}
	}
}

func TestBackupEverythingExcluded(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	outer := filepath.Join(t.TempDir(), "outer")
	src := filepath.Join(outer, "src")
	write(t, src, "a.txt", "sub/b.txt")
	good := backup(t, r, src).SnapshotID
	for _, excludes := range [][]string{{"outer"}, {"src"}, {"*"}, {"a.txt", "sub"}} {
		_, err := r.Backup(t.Context(), src, excludes)
		e := wantError(t, err, SourceExcluded)
		if !strings.Contains(e.Message, "exclude") || strings.Contains(e.Message, "removed") {
			t.Errorf("message %q", e.Message)
		}
		if got := snapshots(t, r, ""); len(got) != 1 || got[0].ID != good {
			t.Errorf("%q: snapshots %+v, want only the good one", excludes, got)
		}
	}
	// A folder that is left is content, and an empty folder is fine.
	backup(t, r, src, "*.txt")
	backup(t, r, t.TempDir(), "*")
}

func TestSnapshotIDs(t *testing.T) {
	r := &Repo{R: fakeRunner(t, "args"), Machine: "m"}
	for _, id := range []string{"", "latest", "0123abc", "0123abcg", "0123abcd:/x", "-0123abcd", "0123abcd\n", fakeSnapshot + "0"} {
		if _, err := r.List(t.Context(), id); err == nil || !strings.Contains(err.Error(), "snapshot ID") {
			t.Errorf("List(%q): error %v", id, err)
		}
		err := r.Restore(t.Context(), id, "", filepath.Join(t.TempDir(), "out"))
		if err == nil || !strings.Contains(err.Error(), "snapshot ID") {
			t.Errorf("Restore(%q): error %v", id, err)
		}
	}

	r = newRepo(t)
	src := t.TempDir()
	write(t, src, "a")
	short := backup(t, r, src).SnapshotID[:8]
	find(t, list(t, r, short), "/a")
	if err := r.Restore(t.Context(), short, "", filepath.Join(t.TempDir(), "out")); err != nil {
		t.Error(err)
	}
}

func TestSnapshotsFilter(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	other := &Repo{R: r.R, Machine: "machine-2"}
	a, b := t.TempDir(), t.TempDir()
	day := func(n int) time.Time { return time.Date(2024, 6, n, 12, 0, 0, 0, time.Local) }
	backupAt(t, r, a, day(20))
	backupAt(t, r, a, day(1))
	backupAt(t, r, a, day(7))
	backupAt(t, r, b, day(10))
	backupAt(t, other, a, day(1))
	backupAt(t, other, a, day(5))
	backupAt(t, other, a, day(20))

	times := func(s []Snapshot) (days []int) {
		for _, s := range s {
			if s.ID == "" || len(s.Paths) != 1 {
				t.Errorf("snapshot %+v", s)
			}
			days = append(days, s.Time.Local().Day())
		}
		return days
	}
	if got := times(snapshots(t, r, a)); !slices.Equal(got, []int{1, 7, 20}) {
		t.Errorf("folder: got days %v", got)
	}
	if got := times(snapshots(t, r, "")); !slices.Equal(got, []int{1, 7, 10, 20}) {
		t.Errorf("all: got days %v", got)
	}
	if got := snapshots(t, r, filepath.Join(a, "none")); len(got) != 0 {
		t.Errorf("unknown folder: got %v", got)
	}

	// Forget leaves the other machine alone. restic also keeps the oldest
	// snapshot while there are fewer months than it may keep.
	if err := r.Forget(t.Context(), 3, 0); err != nil {
		t.Fatal(err)
	}
	if got := times(snapshots(t, r, "")); !slices.Equal(got, []int{1, 10, 20}) {
		t.Errorf("after forget: got days %v", got)
	}
	if got := times(snapshots(t, other, "")); !slices.Equal(got, []int{1, 5, 20}) {
		t.Errorf("other machine after forget: got days %v", got)
	}
}

func TestForgetKeeps90DaysThen12Months(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	src := t.TempDir()
	write(t, src, "a")
	newest := time.Date(2026, 12, 20, 12, 0, 0, 0, time.Local)
	var all []time.Time
	for days := 0; days <= 600; days += 5 {
		all = append(all, newest.AddDate(0, 0, -days))
	}
	backupAtAll(t, r, src, all)
	if got := len(snapshots(t, r, src)); got != len(all) {
		t.Fatalf("made %d snapshots, want %d", got, len(all))
	}
	if err := r.Forget(t.Context(), 90, 12); err != nil {
		t.Fatal(err)
	}

	cutoff := newest.AddDate(0, 0, -90)
	recent := 0
	months := make(map[string]int)
	for _, s := range snapshots(t, r, src) {
		at := s.Time.Local()
		switch {
		case at.After(cutoff):
			recent++
		case at.Before(newest.AddDate(0, -17, 0)):
			t.Errorf("kept %s, more than 17 months old", at.Format(time.DateOnly))
		default:
			months[at.Format("2006-01")]++
		}
	}
	if recent != 18 {
		t.Errorf("kept %d snapshots from the last 90 days, want 18", recent)
	}
	for m := 1; m <= 12; m++ {
		month := time.Date(cutoff.Year(), cutoff.Month()-time.Month(m), 1, 0, 0, 0, 0, time.Local).Format("2006-01")
		if months[month] == 0 {
			t.Errorf("kept nothing from %s", month)
		}
	}
	for month, n := range months {
		if n > 1 {
			t.Errorf("kept %d snapshots from %s, want 1", n, month)
		}
	}
}

// The 90 days before 1 May start on 31 January, so they touch 5 months.
func TestForgetWhen90DaysTouch5Months(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	src := t.TempDir()
	noon := func(year int, month time.Month, day int) time.Time {
		return time.Date(year, month, day, 12, 0, 0, 0, time.Local)
	}
	all := []time.Time{noon(2026, time.May, 1), noon(2026, time.January, 31).Add(2 * time.Hour)}
	for _, month := range []time.Month{time.February, time.March, time.April} {
		all = append(all, noon(2026, month, 10))
	}
	for month := range 13 {
		all = append(all, noon(2024, time.December+time.Month(month), 10))
	}
	backupAtAll(t, r, src, all)
	if err := r.Forget(t.Context(), 90, 12); err != nil {
		t.Fatal(err)
	}
	left := snapshots(t, r, src)
	if len(left) != 17 || !left[0].Time.Equal(noon(2025, time.January, 10)) {
		t.Errorf("%d snapshots left, want 5 and one from each month of 2025: %+v", len(left), left)
	}
}

func TestForgetAfterYearsAway(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	src := t.TempDir()
	for _, month := range []time.Month{time.March, time.April, time.May} {
		backupAt(t, r, src, time.Date(2023, month, 10, 12, 0, 0, 0, time.Local))
	}
	backupAt(t, r, src, time.Date(2026, time.May, 10, 12, 0, 0, 0, time.Local))
	if err := r.Forget(t.Context(), 90, 12); err != nil {
		t.Fatal(err)
	}
	if got := snapshots(t, r, src); len(got) != 4 {
		t.Errorf("%d snapshots left, want 4", len(got))
	}
}

func TestForgetAfterLongPause(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	src := t.TempDir()
	for _, month := range []time.Month{time.March, time.April, time.May} {
		backupAt(t, r, src, time.Date(2024, month, 10, 12, 0, 0, 0, time.Local))
	}
	if err := r.Forget(t.Context(), 90, 12); err != nil {
		t.Fatal(err)
	}
	if got := snapshots(t, r, src); len(got) != 3 {
		t.Errorf("%d snapshots left, want 3", len(got))
	}
}

// The host name must not matter, so every command names the machine itself.
func TestMachineIsAlwaysTheHost(t *testing.T) {
	log := filepath.Join(t.TempDir(), "args")
	t.Setenv("ROOTCELLAR_FAKE_LOG", log)
	r := &Repo{R: fakeRunner(t, "log-args"), Machine: "machine-1"}
	// The fake prints nothing, so only the arguments count.
	r.Backup(t.Context(), t.TempDir(), nil)
	r.Snapshots(t.Context(), "")
	r.Forget(t.Context(), 90, 12)
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 4 { // Forget looks at the snapshots first
		t.Fatalf("commands %q, want 4", lines)
	}
	for _, line := range lines {
		if !strings.Contains(line, " --host=machine-1 ") && !strings.HasSuffix(line, " --host=machine-1") {
			t.Errorf("%q does not name the machine", line)
		}
	}
	if !strings.Contains(lines[3], " --group-by=host,paths ") {
		t.Errorf("%q does not group by host and path", lines[3])
	}
}

// Not parallel: a script cannot be run while another test's process, started
// while it was written, still has it open.
func TestRenamedMachineStaysInOneGroup(t *testing.T) {
	if err := exec.Command("unshare", "--uts", "hostname", "renamed").Run(); err != nil {
		t.Skip("cannot change the host name here:", err)
	}
	r := newRepo(t)
	src := t.TempDir()
	bin := r.R.Bin
	for i, at := range []string{"2024-06-01 12:00:00", "2024-06-10 12:00:00", "2024-06-20 12:00:00"} {
		// The first two backups run under one host name, the last under another.
		script := filepath.Join(t.TempDir(), "restic")
		text := fmt.Sprintf(`#!/bin/sh
if [ "$1" = backup ]; then
	shift
	exec unshare --uts sh -c 'hostname host-%d; exec "$0" backup "--time=%s" "$@"' '%s' "$@"
fi
exec '%[3]s' "$@"
`, i/2, at, bin)
		if err := os.WriteFile(script, []byte(text), 0o700); err != nil {
			t.Fatal(err)
		}
		r.R.Bin = script
		backup(t, r, src)
	}
	r.R.Bin = bin
	if err := r.Forget(t.Context(), 3, 0); err != nil {
		t.Fatal(err)
	}
	// In one group the 10th goes. Alone with the 1st it would be the newest of
	// its group and stay.
	var days []int
	for _, s := range snapshots(t, r, src) {
		days = append(days, s.Time.Local().Day())
	}
	if !slices.Equal(days, []int{1, 20}) {
		t.Errorf("kept days %v, want 1 and 20", days)
	}
}

// exists asks the system about a process as restic does before it removes a lock.
func exists(pid int) bool {
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	defer p.Release()
	return runtime.GOOS == "windows" || p.Signal(syscall.Signal(0)) == nil
}

// skipIfKept skips the test if restic may keep the lock of the killed process:
// the system still knows its ID, because another program holds on to the process
// or a new one has got the ID. restic then keeps the lock for 30 minutes.
func skipIfKept(t *testing.T, err error, pid int) {
	t.Helper()
	if KindOf(err) == Locked && exists(pid) {
		t.Skipf("the system still has a process %d, so restic keeps its lock: %v", pid, err)
	}
}

// untilUnlocked runs restic again, as the engine does later, while the lock of a killed
// process is in the way. Its ID can be in use for a moment only: the system may even
// give it to the restic that is to remove the lock, which then finds itself.
func untilUnlocked(run func() error) error {
	err := run()
	for range 4 {
		if KindOf(err) != Locked {
			break
		}
		time.Sleep(time.Second)
		err = run()
	}
	return err
}

func TestPruneAfterKilledBackup(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	src := t.TempDir()
	write(t, src, "a")
	backup(t, r, src)
	writeNoise(t, filepath.Join(src, "big"), 8<<20)

	cmd := exec.Command(r.R.Bin, "backup", "--json", "--limit-upload=50", src)
	cmd.Env = r.R.env()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	kill := sync.OnceFunc(func() {
		cmd.Process.Kill()
		cmd.Wait()
	})
	defer kill()
	locks := func() int {
		n := 0
		entries, err := os.ReadDir(filepath.Join(r.R.Repo, "locks"))
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if len(e.Name()) == 64 { // not a temporary file
				n++
			}
		}
		return n
	}
	for deadline := time.Now().Add(time.Minute); locks() == 0; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the backup made no lock")
		}
	}
	// The lock of a running backup is respected.
	wantError(t, r.Prune(t.Context()), Locked)
	wantError(t, r.Forget(t.Context(), 90, 12), Locked)

	kill()
	if locks() == 0 {
		t.Fatal("the killed backup left no lock")
	}
	stale := filepath.Join(t.TempDir(), "locks")
	if err := os.CopyFS(stale, os.DirFS(filepath.Join(r.R.Repo, "locks"))); err != nil {
		t.Fatal(err)
	}
	if err := untilUnlocked(func() error { return r.Prune(t.Context()) }); err != nil {
		skipIfKept(t, err, cmd.Process.Pid)
		t.Errorf("Prune: %v", err)
	}

	if err := r.AddKey(t.Context(), "second", "second-password"); err != nil {
		t.Fatal(err)
	}
	keys, err := r.Keys(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	id := keys[slices.IndexFunc(keys, func(k Key) bool { return !k.Current })].ID
	for name, run := range map[string]func() error{
		"Forget":    func() error { return r.Forget(t.Context(), 90, 12) },
		"Check":     func() error { return r.Check(t.Context(), 0) },
		"RemoveKey": func() error { return r.RemoveKey(t.Context(), id) },
	} {
		if err := os.CopyFS(filepath.Join(r.R.Repo, "locks"), os.DirFS(stale)); err != nil {
			t.Fatal(err)
		}
		if err := untilUnlocked(run); err != nil {
			skipIfKept(t, err, cmd.Process.Pid)
			t.Errorf("%s: %v", name, err)
		}
		if locks() != 0 {
			t.Errorf("%s left the stale lock", name)
		}
	}
}

// largestPack returns the largest pack file, which holds the file contents.
func largestPack(t *testing.T, repo string) string {
	t.Helper()
	var pack string
	var size int64
	err := filepath.WalkDir(filepath.Join(repo, "data"), func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err == nil && info.Size() > size {
			pack, size = p, info.Size()
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return pack
}

// writeNoise creates a file that cannot be compressed.
func writeNoise(t *testing.T, file string, size int) {
	t.Helper()
	noise := make([]byte, size)
	rand.NewChaCha8([32]byte{}).Read(noise)
	if err := os.WriteFile(file, noise, 0o600); err != nil {
		t.Fatal(err)
	}
}

// damagePack overwrites 4 bytes in the largest pack.
func damagePack(t *testing.T, repo string) {
	t.Helper()
	pack := largestPack(t, repo)
	if err := os.Chmod(pack, 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(pack)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 4 {
		b[len(b)/2+i] ^= 0xff
	}
	if err := os.WriteFile(pack, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCheckFindsDamage(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	src := t.TempDir()
	writeNoise(t, filepath.Join(src, "noise"), 200<<10)
	write(t, src, "a")
	id := backup(t, r, src).SnapshotID
	if err := r.Check(t.Context(), 100); err != nil {
		t.Fatal(err)
	}

	damaged := filepath.Base(largestPack(t, r.R.Repo))
	damagePack(t, r.R.Repo)
	if err := r.Check(t.Context(), 0); err != nil {
		t.Errorf("a check that reads no data: %v", err)
	}
	for name, err := range map[string]error{
		"Check":   r.Check(t.Context(), 100),
		"Restore": r.Restore(t.Context(), id, "", filepath.Join(t.TempDir(), "out")),
	} {
		if e := wantError(t, err, Damaged); !e.WrongData {
			t.Errorf("%s does not say that the data is wrong", name)
		} else if name == "Check" && !strings.Contains(e.Message, "\npack "+damaged+" contains ") {
			t.Errorf("the message does not name the damaged file: %q", e.Message)
		}
	}
}

// A pack file that is gone or cut off is damage, but not if the whole target is
// gone, such as a disk that was unplugged.
func TestLostPacks(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	src := t.TempDir()
	writeNoise(t, filepath.Join(src, "noise"), 200<<10)
	id := backup(t, r, src).SnapshotID
	noise := find(t, list(t, r, id), "/noise").Path
	restore := func() error {
		return r.Restore(t.Context(), id, noise, filepath.Join(t.TempDir(), "out"))
	}
	pack := largestPack(t, r.R.Repo)
	if err := os.Remove(pack); err != nil {
		t.Fatal(err)
	}
	wantError(t, restore(), Damaged)

	config := filepath.Join(r.R.Repo, "config")
	if err := os.Rename(config, config+".away"); err != nil {
		t.Fatal(err)
	}
	// Without the config, restic stops before it looks for the pack.
	wantError(t, restore(), NoRepository)
	lost := &Error{Kind: Unknown, Message: "ReadFull(<data/f973bc86d2>): open x: no such file or directory"}
	wantError(t, r.checkLost(t.Context(), lost), NoRepository)
	if err := os.Rename(config+".away", config); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(pack, make([]byte, 1000), 0o600); err != nil {
		t.Fatal(err)
	}
	wantError(t, restore(), Damaged)

	// The folders are in a pack of their own, now without a copy in the cache.
	if err := os.Remove(pack); err != nil {
		t.Fatal(err)
	}
	trees := largestPack(t, r.R.Repo)
	if err := os.Remove(trees); err != nil {
		t.Fatal(err)
	}
	r.R.CacheDir = t.TempDir()
	_, err := r.List(t.Context(), id)
	wantError(t, err, Damaged)
	wantError(t, restore(), Damaged)
	if err := r.R.Run(t.Context(), nil, "repair", "index"); err != nil {
		t.Fatal(err)
	}
	_, err = r.List(t.Context(), id)
	wantError(t, err, Damaged)
	wantError(t, restore(), Damaged)
}

// A full disk on this machine says nothing about the repository.
func TestLocalDiskFull(t *testing.T) {
	cache := filepath.Join(t.TempDir(), "my cache")
	calls := map[string]func(r *Repo) error{
		"check":     func(r *Repo) error { return r.Check(t.Context(), 5) },
		"snapshots": func(r *Repo) error { _, err := r.Snapshots(t.Context(), ""); return err },
		"ls":        func(r *Repo) error { _, err := r.List(t.Context(), fakeSnapshot); return err },
		"backup":    func(r *Repo) error { _, err := r.Backup(t.Context(), t.TempDir(), nil); return err },
	}
	for name, tc := range map[string]struct {
		path        string
		check, rest Kind
	}{
		"cache":  {filepath.Join(cache, "91ad", "index", "2d", "tmp-1211053008"), LocalDiskFull, LocalDiskFull},
		"temp":   {filepath.Join(os.TempDir(), "restic-temp-pack-3564049784"), LocalDiskFull, LocalDiskFull},
		"damage": {filepath.Join(cache, "damage", "tmp-1"), Damaged, LocalDiskFull},
		"target": {filepath.Join(t.TempDir(), "repo", "index", "2d", "2da4-tmp-1"), Damaged, TargetFull},
	} {
		t.Setenv("ROOTCELLAR_FAKE_LOG", tc.path)
		for command, call := range calls {
			want := tc.rest
			if command == "check" {
				want = tc.check
			}
			r := &Repo{R: fakeRunner(t, "local-full"), Machine: "m"}
			r.R.CacheDir = cache
			if err := call(r); KindOf(err) != want || err == nil {
				t.Errorf("%s, %s: error %v, want kind %d", name, command, err, want)
			}
		}
	}
}

func TestDefaultCacheIsLocal(t *testing.T) {
	dir, err := os.UserCacheDir()
	if err != nil {
		t.Skip(err)
	}
	r := &Runner{Repo: "repo"}
	for _, message := range []string{
		"write " + filepath.Join(dir, "restic", "1", "tmp-1") + ": no space left on device",
		"write " + filepath.Join(dir, "restic", "1", "tmp-1") + ": There is not enough space on the disk.",
	} {
		if err := r.classify(1, "", exitError(1, message)); err.Kind != LocalDiskFull {
			t.Errorf("%q: kind %d", message, err.Kind)
		}
	}
	message := "write " + filepath.Join(dir, "resticrepo", "x") + ": no space left on device"
	if err := r.classify(1, "", exitError(1, message)); err.Kind != TargetFull {
		t.Errorf("%q: kind %d", message, err.Kind)
	}
}

// restic only warns about a snapshot that it cannot load. Retention must not be
// worked out without it, and a list without it would be wrong.
func TestDamagedSnapshotFile(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	src := t.TempDir()
	write(t, src, "a")
	noon := time.Date(2024, time.June, 1, 12, 0, 0, 0, time.Local)
	backupAtAll(t, r, src, []time.Time{noon, noon.AddDate(0, 0, 10), noon.AddDate(0, 0, 20)})
	all := snapshots(t, r, "")
	name := filepath.Join(r.R.Repo, "snapshots", all[2].ID)
	if err := os.Chmod(name, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte("damaged"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.R.CacheDir = t.TempDir()
	before := tree(t, filepath.Join(r.R.Repo, "snapshots"))
	_, err := r.Snapshots(t.Context(), "")
	if e := wantError(t, err, Damaged); !strings.Contains(e.Message, all[2].ID) {
		t.Errorf("message %q does not name the snapshot", e.Message)
	}
	wantError(t, r.Forget(t.Context(), 1, 0), Damaged)
	if after := tree(t, filepath.Join(r.R.Repo, "snapshots")); !slices.Equal(before, after) {
		t.Errorf("snapshots %q, before %q", after, before)
	}
}

func TestLostData(t *testing.T) {
	for message, want := range map[string]bool{
		"ReadFull(<data/f973bc86d2>): open /r/data/f9/f973: no such file or directory":                  true,
		"ReadFull(<data/f973bc86d2>): Open /r/data/f9/f973: file does not exist":                        true,
		`ReadFull(<data/f973bc86d2>): open R:\data\f9\f973: The system cannot find the file specified.`: true,
		// From CI on Windows.
		`open C:\Temp\repo\data\5a\5a631b: The system cannot find the file specified.` + "\nReadFull(<data/5a631b6ee3>)\ngithub.com/restic/restic/internal/backend.ReadAt": true,
		`open C:\Temp\repo\data\5a\5a631b: The system cannot find the path specified.` + "\nReadFull(<data/5a631b6ee3>)\ngithub.com/restic/restic/internal/backend.ReadAt": true,
		"path tmp: ReadFull(<data/f973bc86d2>): open /r/data/f9/f973: no such file or directory":                                                                           true,
		"open /r/data/f9/f973: no such file or directory\nReadFull(<data/f973bc86d2>)\ngithub.com/restic/restic":                                                           true,
		"file does not exist\nOpen /r/data/ee/" + fakeSnapshot + "\ngithub.com/restic/restic/internal":                                                                     true,
		"ReadFull(<data/f973bc86d2>): circuit breaker open for file <data/f973bc86d2>":                                                                                     false,
		"ReadFull(<data/f973bc86d2>): connection lost":                                                                                                                     false,
		"lchown /x/noise: no such file or directory":                                                                                                                       false,
		"ReadFull(<data/65c835f593>): The specified key does not exist.":                                                                                                   true,
		"Load(<data/65c835f593>, 2069105, 604265) failed: The specified key does not exist.":                                                                               true,
		"open /x/Load(<data/65c835f593>, 2069105, 604265) failed: The specified key does not exist.":                                                                       false,
		"lchown /x/ReadFull(<data/f973bc86d2>): no such file or directory":                                                                                                 false,
		"open /x/ReadFull(<data/f973bc86d2>): /y: no such file or directory":                                                                                               false,
	} {
		if got := lostData.MatchString(message); got != want {
			t.Errorf("%q: %v, want %v", message, got, want)
		}
	}
}

func TestCheckIgnoresFileNames(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	src := t.TempDir()
	writeNoise(t, filepath.Join(src, "ssh command exited"), 200<<10)
	backup(t, r, src)
	if err := os.Remove(largestPack(t, r.R.Repo)); err != nil {
		t.Fatal(err)
	}
	if err := r.R.Run(t.Context(), nil, "repair", "index"); err != nil {
		t.Fatal(err)
	}
	wantError(t, r.Check(t.Context(), 0), Damaged)
}

func TestCheckWhenConnectionDrops(t *testing.T) {
	for mode, want := range map[string]Kind{"check-dropped": Offline, "check-dropped-name": Offline, "check-dropped-damaged": Damaged} {
		t.Run(mode, func(t *testing.T) {
			wantError(t, (&Repo{R: fakeRunner(t, mode)}).Check(t.Context(), 100), want)
		})
	}
}

// The lines are from restic, with a disk that was full for a while, or an SFTP
// server that died while restic listed the packs or read one.
func TestCheckTellsDamageFromTrouble(t *testing.T) {
	const pack = "pack " + fakeSnapshot
	cache := filepath.Join(t.TempDir(), "cache")
	full := "Load(<index/2da4b5ccde>, 0, 0) returned error, retrying after 1.1s: Copy: write " +
		filepath.Join(cache, "tmp-1") + ": no space left on device\n"
	const (
		dropped = "Load(<data/3ab1888e0b>, 0, 0) failed: ssh command exited: exit status 255\n"
		// A dead storage, where the last text is from the library that restic uses.
		bucketDropped = "Load(<data/3ab1888e0b>, 0, 0) failed: Get \"https://s3.example.com/b/pc/data/3a/3ab1\": Connection closed by foreign host https://s3.example.com/b/pc/data/3a/3ab1. Retry again.\n"
		listFailed    = "List(data) failed: ssh command exited: exit status 255\nssh command exited: exit status 255\n"
		missing       = pack + ": does not exist\n"
		cutOff        = pack + ": unexpected file size: got 5000000, expected 12864889\n"
		wrong         = pack + " contains 2 errors: [blob 1: hash mismatch unexpected pack id 2]\n"
		partial       = pack + " contains 1 errors: [partial download error: connection lost]\n"
	)
	for name, tc := range map[string]struct {
		lines     string
		want      Kind
		wrongData bool
	}{
		"full":                     {full, LocalDiskFull, false},
		"full, missing pack":       {full + missing, Damaged, false},
		"full, cut off pack":       {full + cutOff, Damaged, false},
		"full, wrong data":         {full + wrong, Damaged, true},
		"dropped":                  {dropped, Offline, false},
		"bucket dropped":           {bucketDropped, Offline, false},
		"bucket, missing pack":     {missing + bucketDropped, Damaged, false},
		"bucket, key rejected":     {"Load(<data/3ab1888e0b>, 0, 0) failed: Access Denied\n", KeyRejected, false},
		"bucket, lost file":        {"Load(<data/3ab1888e0b>, 0, 0) failed: The specified key does not exist.\n", Damaged, false},
		"dropped, missing pack":    {missing + dropped, Damaged, false},
		"dropped, cut off pack":    {cutOff + dropped, Damaged, false},
		"dropped, wrong data":      {wrong + dropped, Damaged, true},
		"dropped in the list":      {listFailed + missing + dropped, Offline, false},
		"the same, cut off pack":   {listFailed + missing + cutOff + dropped, Damaged, false},
		"no list":                  {listFailed + missing, Offline, false},
		"no list, cut off pack":    {listFailed + missing + cutOff, Damaged, false},
		"no list, wrong data":      {listFailed + wrong, Damaged, true},
		"dropped in a pack":        {partial + dropped, Offline, false},
		"wrong second attempt":     {"check successful on second attempt, original error " + wrong + dropped, Offline, false},
		"file name like a message": {"  file \"" + strings.TrimSpace(missing) + "\"\n" + dropped, Offline, false},
		"missing pack":             {missing, Damaged, false},
		"wrong data":               {wrong, Damaged, true},
		"ciphertext":               {"error: decrypting blob failed: ciphertext verification failed\n", Damaged, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("ROOTCELLAR_FAKE_LOG", tc.lines)
			r := &Repo{R: fakeRunner(t, "check-lines")}
			r.R.CacheDir = cache
			if e := wantError(t, r.Check(t.Context(), 5), tc.want); e.WrongData != tc.wrongData {
				t.Errorf("wrong data: %v, want %v", e.WrongData, tc.wrongData)
			}
		})
	}
}

// Someone who helps needs to know what is damaged, but the message goes into mails.
func TestCheckTellsWhatIsDamaged(t *testing.T) {
	pack := func(i int) string { return fmt.Sprintf("pack %064x", i) }
	const (
		trouble = "Load(<data/3ab1888e0b>, 0, 0) returned error, retrying after 1.1s: secret-password\ndownload error: open x: no such file\n"
		advice  = "The repository contains damaged pack files.\nrestic repair packs 1\nDamaged pack files can be caused by bugs\n"
		tree    = "  tree " + fakeSnapshot + ": file \"a\" blob " + fakeSnapshot + " not found in index"
	)
	missing := ""
	for i := range 8 {
		missing += pack(i) + ": does not exist\n"
	}
	wrong := pack(9) + " contains 1 errors: [blob 1: secret-password " + strings.Repeat("hash mismatch ", 1000) + "]"
	for name, tc := range map[string]struct {
		lines      string
		want, none []string
	}{
		"missing":      {trouble + missing + advice, []string{pack(0), pack(4), "and 3 more"}, []string{pack(5), "Load(", "download", "repair", "caused"}},
		"wrong":        {trouble + wrong + "\n" + advice, []string{pack(9) + " contains 1 errors: ", "***"}, []string{"more", "Load("}},
		"tree":         {"error for tree d5d97b09:\n" + tree + "\n", []string{strings.TrimSpace(tree)}, []string{"error for tree"}},
		"no list":      {"List(data) failed: gone\n" + missing + wrong + "\n", []string{pack(9)}, []string{pack(0)}},
		"unknown text": {trouble + "something new is wrong\n" + advice, []string{"something new is wrong"}, []string{"Load(", "repair"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("ROOTCELLAR_FAKE_LOG", tc.lines)
			r := &Repo{R: fakeRunner(t, "check-lines")}
			r.R.Password = "secret-password"
			message := wantError(t, r.Check(t.Context(), 100), Damaged).Message
			for _, text := range tc.want {
				if !strings.Contains(message, text) {
					t.Errorf("no %q", text)
				}
			}
			for _, text := range append(tc.none, "secret-password") {
				if strings.Contains(message, text) {
					t.Errorf("%q is there", text)
				}
			}
			if !strings.HasPrefix(message, "Fatal: repository contains errors\n") || len(message) > 2000 {
				t.Errorf("the message has %d characters", len(message))
			}
			if t.Failed() {
				t.Logf("message: %s", message)
			}
		})
	}
}

// 100 percent must be everything, not a random selection.
func TestCheckReadsAll(t *testing.T) {
	log := filepath.Join(t.TempDir(), "log")
	t.Setenv("ROOTCELLAR_FAKE_LOG", log)
	for percent, want := range map[int]string{0: "check --json", 5: "check --json --read-data-subset=5%", 100: "check --json --read-data"} {
		if err := (&Repo{R: fakeRunner(t, "log-args")}).Check(t.Context(), percent); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(log)
		if err != nil || string(b) != want+"\n" {
			t.Errorf("%d percent: %q, %v, want %q", percent, b, err, want)
		}
		os.Remove(log)
	}
}

func TestKeys(t *testing.T) {
	r := newRepo(t)
	temp := t.TempDir()
	for _, name := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(name, temp)
	}
	const code = "a second-password $HOME # æ"
	if err := r.AddKey(t.Context(), "recovery", code); err != nil {
		t.Fatal(err)
	}
	if left := tree(t, temp); len(left) != 0 {
		t.Errorf("temporary files left: %q", left)
	}
	keys, err := r.Keys(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(keys, func(k Key) bool { return k.User == "recovery" })
	if len(keys) != 2 || i < 0 || keys[i].Current || !keys[1-i].Current || keys[i].ID == "" {
		t.Fatalf("keys %+v", keys)
	}

	second := *r.R
	second.Password = code
	if err := (&Repo{R: &second}).Open(t.Context()); err != nil {
		t.Errorf("the new key does not open the repository: %v", err)
	}
	if err := r.RemoveKey(t.Context(), keys[1-i].ID); err == nil {
		t.Error("removed the key in use")
	}
	if err := r.RemoveKey(t.Context(), keys[i].ID); err != nil {
		t.Fatal(err)
	}
	wantError(t, (&Repo{R: &second}).Open(t.Context()), WrongPassword)
}

// The key would get another password: restic reads one line and may trim it.
func TestAddKeyRefusesChangedPassword(t *testing.T) {
	r := &Repo{R: fakeRunner(t, "args")}
	for _, password := range []string{"", " x", "x\n", "x\ny", "x\ry"} {
		if err := r.AddKey(t.Context(), "u", password); err == nil {
			t.Errorf("%q: no error", password)
		}
	}
}

func TestAddKeyPasswordNotInArgs(t *testing.T) {
	r := &Repo{R: fakeRunner(t, "add-key")}
	if err := r.AddKey(t.Context(), "u", "second-password"); err != nil {
		t.Error(err)
	}
}

// Without the key that could not be read, the list would be wrong.
func TestKeysUnloadable(t *testing.T) {
	for reason, want := range map[string]Kind{
		"invalid data returned": Damaged,
		"connection lost":       Offline,
		"something else":        Unknown,
	} {
		t.Setenv("ROOTCELLAR_FAKE_REASON", reason)
		keys, err := (&Repo{R: fakeRunner(t, "keys-unloadable")}).Keys(t.Context())
		e := wantError(t, err, want)
		if !strings.Contains(e.Message, "key/402c37f3da") {
			t.Errorf("message %q does not name the key", e.Message)
		}
		if len(keys) != 1 || !keys[0].Current {
			t.Errorf("keys %+v, want the one that could be read", keys)
		}
	}
}

func TestKeysDamagedFile(t *testing.T) {
	r := newRepo(t)
	if err := os.WriteFile(filepath.Join(r.R.Repo, "keys", strings.Repeat("f", 64)), []byte("damaged"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Whether restic can open the repository depends on which key it reads first.
	_, err := r.Keys(t.Context())
	wantError(t, err, Damaged)
}

func TestInitHalfFinished(t *testing.T) {
	want := func(err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), "earlier setup was interrupted") || !strings.Contains(err.Error(), "never held backups") {
			t.Errorf("error %v", err)
		}
	}
	want((&Repo{R: fakeRunner(t, "init-half")}).Init(t.Context()))

	r := newRepo(t)
	if err := os.Remove(filepath.Join(r.R.Repo, "config")); err != nil {
		t.Fatal(err)
	}
	before := tree(t, r.R.Repo)
	want(r.Init(t.Context()))
	if after := tree(t, r.R.Repo); !slices.Equal(before, after) {
		t.Errorf("the files changed from %q to %q", before, after)
	}
}

func TestID(t *testing.T) {
	t.Parallel()
	r, other := newRepo(t), newRepo(t)
	id, err := r.ID(t.Context())
	if err != nil || len(id) != 64 {
		t.Fatalf("%q, %v", id, err)
	}
	if again, err := r.ID(t.Context()); err != nil || again != id {
		t.Errorf("then %q, %v", again, err)
	}
	if got, err := other.ID(t.Context()); err != nil || got == id {
		t.Errorf("another one has %q, %v", got, err)
	}
	r.R.Repo = filepath.Join(t.TempDir(), "gone")
	_, err = r.ID(t.Context())
	wantError(t, err, NoRepository)
}

func TestOpenNoRepository(t *testing.T) {
	r := &Repo{R: realRunner(t)}
	wantError(t, r.Open(context.Background()), NoRepository)
}

func TestSnapshotsWithoutOutput(t *testing.T) {
	r := &Repo{R: fakeRunner(t, "backup-no-summary"), Machine: "m"}
	if _, err := r.Snapshots(t.Context(), ""); err == nil {
		t.Error("no error")
	}
}

func TestLocalPath(t *testing.T) {
	tests := [][3]string{
		{"/a b", "/a b/c/d", "/a b/c/d"},
		{"/", "/c", "/c"},
		{"/a", "/a", ""},
		{"/a", "/ab/c", ""},
		{"/a/b", "/a", ""},
	}
	if runtime.GOOS == "windows" {
		tests = [][3]string{{`C:\a b`, "/C/a b/c/d", `C:\a b\c\d`}, {`C:\`, "/C/c", `C:\c`}, {`C:\a`, "/D/a/b", ""}}
	}
	for _, tc := range tests {
		if got := LocalPath(tc[0], tc[1]); got != tc[2] {
			t.Errorf("LocalPath(%q, %q) = %q, want %q", tc[0], tc[1], got, tc[2])
		}
	}
}

func TestAllSnapshots(t *testing.T) {
	t.Parallel()
	old := newRepo(t)
	replacement := &Repo{R: old.R, Machine: "machine-2"}
	folder := t.TempDir()
	write(t, folder, "one", "two")
	for _, r := range []*Repo{old, replacement} {
		if _, err := r.Backup(t.Context(), folder, nil); err != nil {
			t.Fatal(err)
		}
	}
	all, err := replacement.AllSnapshots(t.Context())
	if err != nil || len(all) != 2 || all[0].Time.After(all[1].Time) {
		t.Fatalf("got %+v, %v", all, err)
	}
	for _, s := range all {
		if s.Summary == nil || s.Summary.Files != 2 {
			t.Errorf("summary %+v, want 2 files", s.Summary)
		}
	}
	// The path of an item is what restic calls it.
	if err := replacement.Restore(t.Context(), all[0].ID, ItemPath(filepath.Join(folder, "one")), t.TempDir()); err != nil {
		t.Error(err)
	}

	// The ones that can still be read must not be out of reach.
	name := filepath.Join(old.R.Repo, "snapshots", all[0].ID)
	if err := os.Chmod(name, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte("damaged"), 0o600); err != nil {
		t.Fatal(err)
	}
	old.R.CacheDir = t.TempDir()
	left, err := replacement.AllSnapshots(t.Context())
	if err == nil || len(left) != 1 || left[0].ID != all[1].ID {
		t.Errorf("with a damaged snapshot: %+v, %v", left, err)
	}
}

func TestBackupProgress(t *testing.T) {
	folder := t.TempDir()
	var got []Progress
	r := &Repo{R: fakeRunner(t, "progress"), Machine: "m", OnProgress: func(f string, p Progress) {
		if f != folder { // also where Resolve gives another path
			t.Errorf("folder %q, want %q", f, folder)
		}
		got = append(got, p)
	}}
	if _, err := r.Backup(t.Context(), folder, nil); err != nil {
		t.Fatal(err)
	}
	if want := []Progress{{0, 3, 0, 100, 0}, {2, 5, 80, 200, 7}}; !slices.Equal(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

// What LeavesOutAll says is what restic does.
func TestLeavesOutAll(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	folder := filepath.Join(t.TempDir(), "a folder", "docs")
	write(t, folder, "x/file.txt")
	up := filepath.Dir(folder)
	for rule, want := range map[string]bool{
		"docs": true, "d*s": true, "a folder": true, "*": true, "**": true, folder: true, up: true, up + "/*": true, up + "/**/docs": true,
		"**/docs": true, "a folder/docs": true, up + "/": true,
		folder + "/*": true, folder + "/**": true, "docs/*": true,
		"doc": false, "x": false, "*.txt": false, ".*": false, up + "/other": false, "docs/x": false, "other/docs": false, "/docs": false, "": false,
		folder + "/x/**": false,
	} {
		if got := LeavesOutAll(rule, folder); got != want {
			t.Errorf("%q: %v", rule, got)
		}
		if !slices.Contains([]string{"a folder/docs", up + "/**/docs", "/docs"}, rule) {
			continue // as each takes restic a while
		}
		_, err := r.Backup(t.Context(), folder, []string{rule})
		// It also fails if rules leave out each file by itself, which depends on what there is.
		if refused := KindOf(err) == SourceExcluded; want && !refused || err != nil && !refused {
			t.Errorf("%q: restic says %v", rule, err)
		}
	}
}

// A folder that is no longer backed up has no newer backups, and the rules count from the
// newest. So its backups never get too old, as the window says.
func TestForgetKeepsAFolderThatWasRemoved(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	gone, still := t.TempDir(), t.TempDir()
	at := func(year, month int) time.Time {
		return time.Date(year, time.Month(month), 10, 12, 0, 0, 0, time.Local)
	}
	for month := 1; month <= 3; month++ {
		backupAt(t, r, gone, at(2020, month))
	}
	for month := 8; month <= 12; month++ {
		backupAt(t, r, still, at(2026, month))
	}
	for range 2 {
		if err := r.Forget(t.Context(), 30, 0); err != nil {
			t.Fatal(err)
		}
		if got := snapshots(t, r, gone); len(got) != 3 {
			t.Errorf("%d backups of the removed folder are left", len(got))
		}
		if got := snapshots(t, r, still); len(got) != 3 {
			t.Errorf("%d backups of the other folder are left", len(got))
		}
	}
}

func TestFileThatWasNotFetched(t *testing.T) {
	r := &Repo{R: fakeRunner(t, "cloud-file"), Machine: "m"}
	res, err := r.Backup(t.Context(), t.TempDir(), nil)
	if want := []FileError{{"/x/a", "open /x/a: only in the cloud, and not fetched to this computer"}}; err != nil || !slices.Equal(res.Unreadable, want) {
		t.Errorf("%+v, %v", res, err)
	}
}

// What is fetched in portions is not to be fetched by restic, nor left out.
func TestInPortions(t *testing.T) {
	log := filepath.Join(t.TempDir(), "log")
	t.Setenv("ROOTCELLAR_FAKE_LOG", log)
	r := &Repo{R: fakeRunner(t, "log-args"), Machine: "m", CloudFiles: true, InPortions: true}
	r.Backup(t.Context(), t.TempDir(), nil)
	args, err := os.ReadFile(log)
	if err != nil || !strings.Contains(string(args), " --ignore-ctime ") || strings.Contains(string(args), "cloud") {
		t.Errorf("%s, %v", args, err)
	}
}
