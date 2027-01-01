// SPDX-License-Identifier: MPL-2.0

package datadir

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/tn8or/rootcellar/internal/paths"
)

// link makes path a link to the folder to, in the way that needs no rights.
func link(t *testing.T, to, path string) {
	t.Helper()
	if runtime.GOOS != "windows" {
		if err := os.Symlink(to, path); err != nil {
			t.Fatal(err)
		}
		return
	}
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", path, to).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}

func approve(t *testing.T, d Dir) Approval {
	t.Helper()
	person, err := d.Person()
	if err != nil {
		t.Fatal(err)
	}
	a, err := d.Approve(person.ID)
	if err != nil || a.Person != person.ID || !paths.Same(a.Folder, paths.Resolve(string(d))) {
		t.Fatalf("got %+v, %v, for %s", a, err, d)
	}
	return a
}

func TestApprovedFolder(t *testing.T) {
	a := approve(t, newDir(t))
	for range 2 {
		root, err := a.Open()
		if err != nil {
			t.Fatal(err)
		}
		lock, err := a.Lock(root, "run")
		root.Close()
		if err != nil {
			t.Fatal(err)
		}
		if dir, err := lock.Dir(); err != nil || !paths.Same(string(dir), a.Folder) {
			t.Errorf("the lock is in %s, %v", dir, err)
		}
		if holder, held := Dir(a.Folder).Holder(); !held || holder.Command != "run" {
			t.Errorf("held %v by %+v", held, holder)
		}
		lock.Unlock()
	}
	for _, none := range []Approval{{}, {Folder: "data"}} {
		if _, err := none.Open(); !errors.Is(err, errNotApproved) {
			t.Errorf("%+v: got %v", none, err)
		}
	}
}

// The person can put a link in place of the folder when the service is stopped. Nothing may
// be made or changed where it leads.
func TestApprovedFolderIsNowALink(t *testing.T) {
	d := newDir(t)
	a := approve(t, d)
	root, err := a.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if runtime.GOOS == "windows" { // which may not let an open folder be moved
		root.Close()
	}
	other := newDir(t)
	moved := string(d) + " moved"
	if err := os.Rename(string(d), moved); err != nil {
		t.Fatal(err)
	}
	link(t, string(other), string(d))
	if _, err := a.Open(); !errors.Is(err, errNotApproved) || !strings.Contains(err.Error(), a.Folder) {
		t.Errorf("got %v", err)
	}
	if _, err := d.Approve(a.Person); err == nil || !strings.Contains(err.Error(), "is a link") {
		t.Errorf("approved a link: %v", err)
	}
	if runtime.GOOS != "windows" { // the link came after the folder was opened
		if err := os.WriteFile(filepath.Join(string(other), lockName), []byte("theirs"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := a.Lock(root, "run"); !errors.Is(err, errNotApproved) {
			t.Errorf("locked: %v", err)
		}
		if b, err := os.ReadFile(filepath.Join(string(other), lockName)); err != nil || string(b) != "theirs" {
			t.Errorf("the other lock has %q, %v", b, err)
		}
		return
	}
	if entries, err := os.ReadDir(string(other)); err != nil || len(entries) > 0 {
		t.Errorf("made %v, %v", entries, err)
	}
}

func TestLockHasOneName(t *testing.T) {
	d := newDir(t)
	other := filepath.Join(filepath.Dir(string(d)), "other")
	if err := os.WriteFile(other, []byte("theirs"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(other, filepath.Join(string(d), lockName)); err != nil {
		t.Fatal(err)
	}
	if lock, err := d.Lock("run"); err == nil || !strings.Contains(err.Error(), "hard link") {
		if err == nil {
			lock.Unlock()
		}
		t.Errorf("got %v", err)
	}
	if b, err := os.ReadFile(other); err != nil || string(b) != "theirs" {
		t.Errorf("the other file has %q, %v", b, err)
	}
}
