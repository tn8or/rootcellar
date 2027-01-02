// SPDX-License-Identifier: MPL-2.0

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/tn8or/rootcellar/internal/cli"
	"github.com/tn8or/rootcellar/internal/datadir"
)

// withOldFolder is a computer with two backups of docs and two of the folder old, which is no
// longer backed up.
func withOldFolder(t *testing.T) (w *world, old string) {
	t.Helper()
	w = newWorld(t)
	old = filepath.Join(w.dir, "old folder")
	if err := os.Mkdir(old, 0o700); err != nil {
		t.Fatal(err)
	}
	w.write(filepath.Join(w.docs, "a"), "a")
	w.write(filepath.Join(old, "b"), "b")
	only := w.targetConfig() + "folders: [{path: '" + w.docs + "'}]\n"
	w.configure(w.targetConfig() + "folders: [{path: '" + w.docs + "'}, {path: '" + old + "'}]\n")
	w.setUp().want(0, words("backup"))
	w.want(0, words("backup"))
	w.write(w.data.Config(), only)
	return w, old
}

func (w *world) targetConfig() string {
	return "target: '" + filepath.Join(w.dir, "disk", "backup") + "'\n"
}

// byName returns what there is of the folder.
func byName(t *testing.T, all cli.OldBackups, folder string) cli.OldFolder {
	t.Helper()
	for _, f := range all.Folders {
		if f.Folder == folder {
			return f
		}
	}
	t.Fatalf("%s is not in %+v", folder, all)
	return cli.OldFolder{}
}

func (w *world) oldBackups(a *cli.App) cli.OldBackups {
	w.t.Helper()
	all, err := a.OldBackups(w.t.Context())
	wantCode(w.t, err, "")
	return all
}

func TestAppDeleteBackups(t *testing.T) {
	t.Parallel()
	w, old := withOldFolder(t)
	a := w.app()
	all := w.oldBackups(a)
	docs, gone := byName(t, all, w.docs), byName(t, all, old)
	if all.Partly || len(all.Folders) != 2 || !docs.InUse || gone.InUse || gone.Other || gone.Count != 2 || gone.Oldest >= gone.Newest || time.Since(time.UnixMilli(gone.Newest)) > time.Hour {
		t.Fatalf("%+v", all)
	}

	daily, err := w.secrets.Get("repo-key")
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct{ id, typed, code string }{
		"no code":                 {gone.ID, " ", "wrong-code"},
		"another code":            {gone.ID, "AAAA-BBBB-CCCC-DDDD-EEEE-FFFF-GGGG", "wrong-code"},
		"the key of the computer": {gone.ID, daily, "wrong-code"},
		"still backed up":         {docs.ID, w.code, "in-use"},
		"never listed":            {"m:/", w.code, "not-listed"},
	} {
		if _, err := a.DeleteBackups(t.Context(), tc.id, tc.typed); err == nil || cli.Explain(err).Code != tc.code {
			t.Errorf("%s: %v", name, err)
		} else {
			wantCode(t, err, tc.code, "Nothing was deleted")
		}
	}
	// It was added again after the list was made.
	only, err := os.ReadFile(w.data.Config())
	if err != nil {
		t.Fatal(err)
	}
	w.write(w.data.Config(), w.targetConfig()+"folders: [{path: '"+w.docs+"'}, {path: '"+old+"'}]\n")
	_, err = a.DeleteBackups(t.Context(), gone.ID, w.code)
	wantCode(t, err, "in-use")
	w.write(w.data.Config(), string(only))
	if again := byName(t, w.oldBackups(a), old); again.Count != 2 {
		t.Fatalf("something was deleted: %+v", again)
	}

	deleted, err := a.DeleteBackups(t.Context(), gone.ID, w.code)
	wantCode(t, err, "")
	if deleted != (cli.Deleted{Count: 2}) {
		t.Errorf("%+v", deleted)
	}
	_, err = a.DeleteBackups(t.Context(), gone.ID, w.code)
	wantCode(t, err, "not-listed")
	left := w.oldBackups(a)
	if len(left.Folders) != 1 || byName(t, left, w.docs).Count != 2 {
		t.Errorf("%+v", left)
	}

	// If it is backed up again, it is due at once, and not a day after the backup that is gone.
	if w.state().Folders[old].LastSuccess.IsZero() {
		t.Fatal("the state knew nothing of it")
	}
	w.write(w.data.Config(), w.targetConfig()+"folders: [{path: '"+w.docs+"'}, {path: '"+old+"'}]\n")
	cmd, _ := w.inBackground("run")
	for begin := time.Now(); ; time.Sleep(200 * time.Millisecond) {
		if f := w.oldBackups(w.app()).Folders; len(f) == 2 && byName(t, cli.OldBackups{Folders: f}, old).Count == 1 {
			break
		}
		if time.Since(begin) > 2*time.Minute {
			t.Fatalf("it was not backed up again: %+v", w.state().Folders[old])
		}
	}
	cmd.Process.Kill()
}

// Another computer with the same folder is not this one.
func TestAppDeleteBackupsOfAnother(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.write(filepath.Join(w.docs, "a"), "a")
	w.setUp().want(0, words("backup"))
	config, err := os.ReadFile(w.data.Config())
	if err != nil {
		t.Fatal(err)
	}
	w.data, w.secrets = datadir.Dir(filepath.Join(w.dir, "data2")), files(t.TempDir())
	w.configure(string(config))
	w.want(0, words("setup --join"))
	w.want(0, words("backup"))

	a := w.app()
	all := w.oldBackups(a)
	if len(all.Folders) != 2 || all.Folders[0].Other || !all.Folders[0].InUse || !all.Folders[1].Other || all.Folders[1].InUse {
		t.Fatalf("%+v", all)
	}
	_, err = a.DeleteBackups(t.Context(), all.Folders[1].ID, w.code)
	wantCode(t, err, "")
	if left := w.oldBackups(a); len(left.Folders) != 1 || left.Folders[0].Other || left.Folders[0].Count != 1 {
		t.Errorf("%+v", left)
	}
	if requests, _ := filepath.Glob(filepath.Join(string(w.data), "request-*")); len(requests) != 0 || w.state().Folders[w.docs].LastSuccess.IsZero() {
		t.Errorf("what is known about the own backups is to be forgotten: %q", requests)
	}
}

// A backup that runs has the repository, and nothing may be deleted under it.
func TestAppDeleteBackupsWhileLocked(t *testing.T) {
	t.Parallel()
	w, old := withOldFolder(t)
	a := w.app()
	gone := byName(t, w.oldBackups(a), old)
	key, err := w.secrets.Get("repo-key")
	if err != nil {
		t.Fatal(err)
	}
	// It reads from stdin until that is closed, and has its lock meanwhile.
	cmd := exec.Command(os.Getenv("RESTIC_BIN"), "backup", "--stdin", "--no-cache", "--host=x", "-r", filepath.Join(w.dir, "disk", "backup"))
	cmd.Env = append(os.Environ(), "RESTIC_PASSWORD="+key)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { in.Close(); cmd.Wait() })
	for begin := time.Now(); ; time.Sleep(50 * time.Millisecond) {
		if locks, _ := os.ReadDir(filepath.Join(w.dir, "disk", "backup", "locks")); len(locks) > 0 {
			break
		} else if time.Since(begin) > time.Minute {
			t.Fatal("no lock")
		}
	}
	_, err = a.DeleteBackups(t.Context(), gone.ID, w.code)
	wantCode(t, err, "locked", "Nothing was deleted")
	if again := byName(t, w.oldBackups(a), old); again.Count != 2 {
		t.Errorf("%+v", again)
	}
}
