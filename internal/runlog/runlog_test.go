// SPDX-License-Identifier: MPL-2.0

package runlog

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/tn8or/rootcellar/internal/restic"
)

var start = time.Date(2027, 1, 2, 8, 0, 0, 0, time.UTC)

func failed(kind restic.Kind, text string) error {
	return &restic.Error{Kind: kind, ExitCode: 1, Message: text}
}

func add(t *testing.T, path string, keep int, folder string, hour int, result restic.BackupResult, err error) {
	t.Helper()
	began := start.Add(time.Duration(hour) * time.Hour)
	if err := Add(path, NewRun(folder, began, began.Add(time.Minute), result, err), keep); err != nil {
		t.Fatal(err)
	}
}

func loaded(t *testing.T, path string) []Run {
	t.Helper()
	runs, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return runs
}

func TestKeepsTheNewestOfEachFolder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.json")
	if runs := loaded(t, path); len(runs) != 0 {
		t.Errorf("without a file: %v", runs)
	}
	add(t, path, 3, "/rare", 0, restic.BackupResult{}, nil)
	for i := range 6 {
		add(t, path, 3, "/often", i+1, restic.BackupResult{FilesNew: i}, nil)
	}
	got := ""
	for _, r := range loaded(t, path) {
		got += fmt.Sprintf("%d %s %d, ", r.ID, r.Folder, r.New)
	}
	if want := "1 /rare 0, 5 /often 3, 6 /often 4, 7 /often 5, "; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	// A lower number counts for all folders at once, and an ID is never used again.
	add(t, path, 1, "/rare", 9, restic.BackupResult{}, nil)
	if runs := loaded(t, path); len(runs) != 2 || runs[0].ID != 7 || runs[1].ID != 8 {
		t.Errorf("with 1: %+v", runs)
	}
	for range 2 { // also when there is none
		add(t, path, 0, "/rare", 10, restic.BackupResult{}, nil)
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("with 0, there is still a file: %v", err)
		}
	}
}

func TestTheSameFailureIsOneRun(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.json")
	offline, full := failed(restic.Offline, "no route"), failed(restic.TargetFull, "no room")
	add(t, path, 9, "/a", 0, restic.BackupResult{}, nil)
	add(t, path, 9, "/a", 1, restic.BackupResult{}, offline)
	add(t, path, 9, "/b", 2, restic.BackupResult{}, offline) // another folder is not in the way
	add(t, path, 9, "/a", 3, restic.BackupResult{FilesNew: 2, BytesAdded: 5}, failed(restic.Offline, "no name"))
	add(t, path, 9, "/a", 4, restic.BackupResult{FilesNew: 1, BytesAdded: 2}, offline)
	add(t, path, 9, "/a", 5, restic.BackupResult{}, full)
	add(t, path, 9, "/a", 6, restic.BackupResult{}, nil)
	add(t, path, 9, "/a", 7, restic.BackupResult{}, nil) // what went well is never one
	add(t, path, 9, "/a", 8, restic.BackupResult{}, offline)
	runs := loaded(t, path)
	got := ""
	for _, r := range runs {
		got += fmt.Sprintf("%s %q %d, ", r.Folder, r.Kind, r.Tries)
	}
	if want := `/a "" 1, /a "offline" 3, /b "offline" 1, /a "target-full" 1, /a "" 1, /a "" 1, /a "offline" 1, `; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	if r := runs[1]; !r.Began.Equal(start.Add(time.Hour)) || !r.Ended.Equal(start.Add(4*time.Hour+time.Minute)) || r.New != 3 || r.Added != 7 {
		t.Errorf("the three: %+v", r)
	}
}

func TestFilesAreGroupedByReason(t *testing.T) {
	r := NewRun("/a", start, start, restic.BackupResult{Unreadable: []restic.FileError{
		{Path: "/a/z", Message: "open /a/z: permission denied"},
		{Path: "/a/x", Message: "read /a/x: input/output error"},
		{Path: "/a/b", Message: "open /a/b: permission denied"},
		{Path: "", Message: "something: else"},
	}}, nil)
	want := []Files{{"permission denied", []string{"/a/b", "/a/z"}}, {"input/output error", []string{"/a/x"}}, {"something: else", []string{""}}}
	if r.Unreadable != 4 || !reflect.DeepEqual(r.Files, want) {
		t.Errorf("%+v", r)
	}
	many := make([]restic.FileError, maxFiles+5)
	if r := NewRun("/a", start, start, restic.BackupResult{Unreadable: many}, nil); r.Unreadable != maxFiles+5 || len(r.Files[0].Paths) != maxFiles {
		t.Errorf("%d files, %d in the list", r.Unreadable, len(r.Files[0].Paths))
	}
}

func TestDamagedAndNewer(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.json")
	write := func(text string) {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("{nonsense")
	if _, err := Load(path); err == nil {
		t.Error("damage was not told")
	}
	add(t, path, 9, "/a", 0, restic.BackupResult{}, nil)
	if runs := loaded(t, path); len(runs) != 1 {
		t.Errorf("after damage: %+v", runs)
	}
	newer := `{"Version":2,"Runs":"other"}`
	write(newer)
	if _, err := Load(path); !errors.Is(err, ErrNewer) {
		t.Errorf("newer: %v", err)
	}
	if err := Add(path, Run{Folder: "/a"}, 9); !errors.Is(err, ErrNewer) {
		t.Errorf("newer: %v", err)
	}
	if b, _ := os.ReadFile(path); string(b) != newer {
		t.Errorf("the newer one was replaced: %s", b)
	}
}
