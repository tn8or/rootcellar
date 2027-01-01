// SPDX-License-Identifier: MPL-2.0

package restic

import (
	"errors"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"
)

func TestListFolder(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	src := filepath.Join(t.TempDir(), "My Folder")
	write(t, src, "sub/deep/x", "sub/y", "a[b]c/[", "last æøå", "empty/x")
	if err := os.Remove(filepath.Join(src, "empty", "x")); err != nil {
		t.Fatal(err)
	}
	res := backup(t, r, src)
	top := ItemPath(src)
	for folder, want := range map[string][]string{
		"":         {"a[b]c", "empty", "last æøå", "sub"},
		"/sub":     {"deep", "y"},
		"/sub/":    {"deep", "y"},
		"/a[b]c":   {"["},
		"/empty":   nil,
		"/missing": nil, "/sub/y": nil, "/last æøå": nil,
	} {
		nodes, err := r.ListFolder(t.Context(), res.SnapshotID, top+folder)
		if folder == "/missing" || folder == "/sub/y" || folder == "/last æøå" {
			wantError(t, err, NotInSnapshot)
			continue
		}
		var names []string
		for _, n := range nodes {
			names = append(names, path.Base(n.Path))
			if path.Dir(n.Path) != path.Clean(top+folder) {
				t.Errorf("%q has the path %q", folder, n.Path)
			}
		}
		if err != nil || !slices.Equal(names, want) {
			t.Errorf("%q: %q, %v, want %q", folder, names, err, want)
		}
	}
	if nodes, err := r.ListFolder(t.Context(), res.SnapshotID, "/"); err != nil || len(nodes) != 1 {
		t.Errorf("the top: %v, %v", nodes, err)
	}
	if _, err := r.ListFolder(t.Context(), "latest", top); err == nil {
		t.Error("it took latest")
	}
	if s := snapshots(t, r, ""); s[0].Summary == nil || s[0].Summary.End.Before(s[0].Time) || time.Since(s[0].Summary.End) > time.Hour {
		t.Errorf("the snapshot is %+v", s[0])
	}
}

func TestRestoreSize(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	src := t.TempDir()
	write(t, src, "a/one", "a/three", "b", "empty/x")
	if err := os.Remove(filepath.Join(src, "empty", "x")); err != nil {
		t.Fatal(err)
	}
	id := backup(t, r, src).SnapshotID
	target := filepath.Join(t.TempDir(), "new")
	for item, want := range map[string]int64{"": 13, "/a": 12, "/b": 1, "/empty": 0} {
		if got, err := r.RestoreSize(t.Context(), id, ItemPath(src)+item, target); err != nil || got != want {
			t.Errorf("%q: %d, %v, want %d", item, got, err, want)
		}
	}
	if _, err := os.Lstat(target); err == nil {
		t.Error("it made the folder")
	}
	_, err := r.RestoreSize(t.Context(), id, ItemPath(src)+"/c", target)
	wantError(t, err, NotInSnapshot)
	_, err = r.RestoreSize(t.Context(), id, ItemPath(src)+"/c/d", target)
	wantError(t, err, NotInSnapshot)
}

func TestRestoreTellsHowFar(t *testing.T) {
	r := &Repo{R: fakeRunner(t, "restore-progress"), Machine: "m"}
	var all []RestoreProgress
	r.OnRestore = func(p RestoreProgress) { all = append(all, p) }
	if err := r.Restore(t.Context(), fakeSnapshot, "", filepath.Join(t.TempDir(), "out")); err != nil {
		t.Fatal(err)
	}
	if want := []RestoreProgress{{0, 0}, {40, 100}, {100, 100}}; !slices.Equal(all, want) {
		t.Errorf("%v, want %v", all, want)
	}
}

// Only a restic that has come to its end has tried all the other files.
func TestRestoreTellsIfItCameToItsEnd(t *testing.T) {
	for mode, want := range map[string]bool{"restore-some": true, "restore-killed": false} {
		r := &Repo{R: fakeRunner(t, mode), Machine: "m"}
		err := r.Restore(t.Context(), fakeSnapshot, "", filepath.Join(t.TempDir(), "out"))
		var e *Error
		if !errors.As(err, &e) || e.Ended != want || !slices.Equal(e.Items, []string{"/a"}) {
			t.Errorf("%s: %+v", mode, e)
		}
	}
}

// restic writes a lock also when it only reads. To go on without one is only for a target that
// is full or that refuses it, and not for one that did not answer for a moment.
func TestCannotLockText(t *testing.T) {
	const lock = "unable to create lock in backend: "
	messages := map[string]bool{
		lock + "write /r/locks/1-tmp-2: no space left on device":                                          true,
		lock + "sftp: \"Permission denied\" (SSH_FX_PERMISSION_DENIED)":                                   true,
		lock + "sftp: \"Disk quota exceeded\" (SSH_FX_FAILURE)":                                           true,
		lock + "sftp: \"Failure\" (SSH_FX_FAILURE)":                                                       true,
		lock + "open /r/locks/1-tmp-2: read-only file system":                                             true,
		lock + "open /r/locks/1-tmp-2: permission denied\nsubprocess ssh: note: something":                true,
		"unable to open config file: open unable to create lock in backend: permission denied":            false,
		lock + "connection lost":                                                                          false,
		lock + "ssh command exited: exit status 255\nsubprocess ssh: u@h: Permission denied (publickey).": false,
		lock + "context deadline exceeded":                                                                false,
		lock + "open /r/permission denied/locks/1: no such file or directory":                             false,
		"Fatal: no space left on device":                                                                  false,
	}
	for _, refused := range systemRefusals {
		messages[lock+"open C:\\r\\locks\\1: "+refused.Error()] = true // in the language of the system
	}
	for message, want := range messages {
		if got := CannotLock(&Error{Message: message}); got != want {
			t.Errorf("%s: %v", message, got)
		}
	}
}

func TestCannotLock(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		return // the rights of a folder do not stop restic here
	}
	r := newRepo(t)
	src := t.TempDir()
	write(t, src, "a")
	id := backup(t, r, src).SnapshotID
	locks := filepath.Join(r.R.Repo, "locks")
	if err := os.Chmod(locks, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(locks, 0o700)
	if _, err := r.ListFolder(t.Context(), id, ItemPath(src)); !CannotLock(err) {
		t.Fatal(err)
	}
	r.R.NoLock = true
	if nodes, err := r.ListFolder(t.Context(), id, ItemPath(src)); err != nil || len(nodes) != 1 {
		t.Errorf("%v, %v", nodes, err)
	}
}
