// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tn8or/rootcellar/internal/engine"
	"github.com/tn8or/rootcellar/internal/photos"
	"github.com/tn8or/rootcellar/internal/progress"
	"github.com/tn8or/rootcellar/internal/restic"
	"github.com/tn8or/rootcellar/internal/state"
)

func TestPhotos(t *testing.T) {
	m := newMachine(t)
	config, err := os.ReadFile(m.dir.Config())
	if err != nil {
		t.Fatal(err)
	}
	m.configure(string(config) + "photos: {enabled: true}\n")
	m.want(1, "status", nil, "only a Mac has a Photos library")

	m.program.Photos = func(context.Context, string) (photos.Source, error) { return nil, errors.New("no") }
	m.want(0, "status", nil, "\nThe Photos library\n  Last backup: never")
	c := &call{Program: m.program, dir: m.dir}
	s, err := c.loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	folder := photos.Folder(m.dir.Photos())
	if f, ok := findFolder(s.cfg.Folders, folder); !ok || f.Every != 24*time.Hour {
		t.Errorf("folders %+v", s.cfg.Folders)
	}
	if _, ok := s.withPhotos(s.repo("key")).(repoWithPhotos); !ok {
		t.Error("the repository does not know the photos")
	}
	for given, want := range map[string]string{"photos": folder, "photos/2024/05/a.jpg": filepath.Join(folder, "2024", "05", "a.jpg"), "photos/../../x": filepath.Join(folder, "x"), "./photos": "./photos"} {
		if got, err := c.expandItem(given); err != nil || got != want {
			t.Errorf("%s is %s, %v, want %s", given, got, err, want)
		}
	}

	now := time.Now()
	report := photos.Report{Started: now, At: now, Ended: true, Total: 1000, Saved: 400, Bytes: 5e9, Failed: 2, Gone: 3, Space: photos.Space{Free: 19e9, Usable: 60e9}, KeepFree: 20e9, Waits: "space"}
	b, err := json.Marshal(report)
	if err := errors.Join(err, os.MkdirAll(m.dir.Photos(), 0o700), os.WriteFile(filepath.Join(m.dir.Photos(), "status.json"), b, 0o600)); err != nil {
		t.Fatal(err)
	}
	// That it waits for space is no problem, but to have no connection is one.
	problem := state.Problem{Since: now, Kind: restic.PhotosIncomplete.String(), Text: "400 of 1000"}
	st := &state.State{MachineID: "m", RecoveryConfirmed: true, Problems: map[string]state.Problem{engine.FolderProblem + folder: problem}}
	if err := st.Save(m.dir.State()); err != nil {
		t.Fatal(err)
	}
	m.want(0, "status", nil, "400 of 1000 photos and videos (5.0 GB)", "Could not be fetched: 2.", "No longer in Photos: 3.", "19.0 GB, or 60.0 GB with", "over 20.0 GB is free")
	if strings.Contains(m.out.String(), "PROBLEM") {
		t.Errorf("waiting is a problem:\n%s", &m.out)
	}
	report.Waits = "iCloud"
	b, err = json.Marshal(report)
	if err := errors.Join(err, os.WriteFile(filepath.Join(m.dir.Photos(), "status.json"), b, 0o600)); err != nil {
		t.Fatal(err)
	}
	m.want(0, "status", nil, "PROBLEM", "not all photos are in the backup yet")

	// Turned off, what protects the snapshots stays.
	m.configure(string(config))
	if s, err = c.loadConfig(); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.withPhotos(s.repo("key")).(repoWithPhotos); !ok || len(s.cfg.Folders) != 1 {
		t.Errorf("turned off: %v, folders %+v", ok, s.cfg.Folders)
	}
}

func TestPhotosNote(t *testing.T) {
	m := newMachine(t)
	home := t.TempDir()
	if err := errors.Join(os.Remove(filepath.Join(string(m.dir), "home")), m.dir.SetHome(home)); err != nil {
		t.Fatal(err)
	}
	const text = "The Photos library is not backed up as such."
	library := filepath.Join(home, "Pictures", "Fotos.photoslibrary")
	if err := os.MkdirAll(library, 0o700); err != nil {
		t.Fatal(err)
	}
	m.want(0, "status", nil)
	if strings.Contains(m.out.String(), text) {
		t.Error("told where there is no Photos")
	}
	m.program.Photos = func(context.Context, string) (photos.Source, error) { return nil, errors.New("no") }
	m.want(0, "status", nil, text)
}

// What restic said about one portion is not shown while the next one is fetched.
func TestPhotosProgress(t *testing.T) {
	m := newMachine(t)
	config, err := os.ReadFile(m.dir.Config())
	if err != nil {
		t.Fatal(err)
	}
	m.configure(string(config) + "photos: {enabled: true}\n")
	m.program.Photos = func(context.Context, string) (photos.Source, error) { return nil, errors.New("no") }
	now := time.Now()
	folder := photos.Folder(m.dir.Photos())
	st := &state.State{MachineID: "m", RecoveryConfirmed: true, Folders: map[string]state.FolderState{folder: {LastAttempt: now.Add(-time.Minute)}}}
	if err := errors.Join(st.Save(m.dir.State()), os.MkdirAll(m.dir.Photos(), 0o700)); err != nil {
		t.Fatal(err)
	}
	w := progress.Writer{Path: m.dir.Progress(), Now: time.Now}
	w.Update(folder, restic.Progress{FilesDone: 9, TotalFiles: 10, BytesDone: 90, TotalBytes: 100})
	m.job.takeLock("run", true)
	defer m.job.release()
	for doing, shown := range map[string]bool{photos.Uploading: true, "Fetching photos from iCloud": false} {
		b, err := json.Marshal(photos.Report{Started: now, At: now, Doing: doing})
		if err := errors.Join(err, os.WriteFile(filepath.Join(m.dir.Photos(), "status.json"), b, 0o600)); err != nil {
			t.Fatal(err)
		}
		m.want(0, "status", nil, "Now: "+doing)
		if got := strings.Contains(m.out.String(), "  Done: "); got != shown {
			t.Errorf("%s: progress shown %v\n%s", doing, got, &m.out)
		}
	}
}

// Someone who asks for a backup of a folder while it is backed up gets another one.
func TestBackupWhileItRuns(t *testing.T) {
	m := newMachine(t)
	now := time.Now()
	began := now.Add(-10 * time.Minute)
	const again = "backed up once more when it has ended"
	for name, tc := range map[string]struct {
		folder state.FolderState
		again  bool
	}{
		"runs":      {state.FolderState{LastAttempt: began}, true},
		"has ended": {state.FolderState{LastAttempt: now, LastSuccess: began, NoSuccessSince: now}, false},
		"never ran": {state.FolderState{}, false},
	} {
		st := &state.State{MachineID: "m", RecoveryConfirmed: true, Folders: map[string]state.FolderState{m.folder: tc.folder}}
		if err := st.Save(m.dir.State()); err != nil {
			t.Fatal(err)
		}
		m.job.takeLock("run", true)
		m.want(0, "backup", nil, "has been asked to do it")
		m.job.release()
		if got := strings.Contains(m.out.String(), again); got != tc.again {
			t.Errorf("%s: says %v that there is one more:\n%s", name, got, &m.out)
		}
		if tc.again && !strings.Contains(m.out.String(), "A backup of "+m.folder+" is running now. It began "+began.Format(timeFormat)) {
			t.Errorf("%s:\n%s", name, &m.out)
		}
	}
}

// After a restart, a backup that was stopped is not one that runs.
func TestOnlyOneRuns(t *testing.T) {
	m := newMachine(t)
	other := t.TempDir()
	config, err := os.ReadFile(m.dir.Config())
	if err != nil {
		t.Fatal(err)
	}
	_, folders, _ := strings.Cut(string(config), "\n")
	m.configure("target: sftp://u@host.example/backup\n" + strings.Replace(folders, "folders: [", "folders: [{path: '"+other+"'}, ", 1))
	now := time.Now()
	st := &state.State{MachineID: "m", RecoveryConfirmed: true, Folders: map[string]state.FolderState{
		m.folder: {LastAttempt: now.Add(-10 * time.Minute)}, other: {LastAttempt: now.Add(-time.Minute)}}}
	if err := st.Save(m.dir.State()); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(progress.Traffic{At: now, Connections: 4, Speed: 5e6, SpeedKnown: true})
	if err := errors.Join(err, os.WriteFile(m.dir.Traffic(), b, 0o600)); err != nil {
		t.Fatal(err)
	}
	m.job.takeLock("run", true)
	defer m.job.release()
	m.want(0, "status", nil, "\n\nNetwork\n  Throughput: 5.0 MB/s\n  Connections: 4\n", other+"\n  Last backup: never\n  A backup is running", m.folder+"\n  Last backup: never\n  Waiting for its turn. Running now: "+other+"\n  It was stopped before")
	if n := strings.Count(m.out.String(), "A backup is running"); n != 1 {
		t.Errorf("%d run", n)
	}

	// One that is done does not wait, and one that has not begun does.
	for done, waits := range map[time.Time]bool{now.Add(-2 * time.Minute): false, now.Add(-48 * time.Hour): true} {
		st.Folders[m.folder] = state.FolderState{LastAttempt: done, LastSuccess: done, NoSuccessSince: done}
		if err := st.Save(m.dir.State()); err != nil {
			t.Fatal(err)
		}
		m.want(0, "status", nil)
		if got := strings.Contains(m.out.String(), "Waiting for its turn. "); got != waits || strings.Contains(m.out.String(), "It was stopped") {
			t.Errorf("done at %v: waits %v\n%s", done, got, &m.out)
		}
	}
}
