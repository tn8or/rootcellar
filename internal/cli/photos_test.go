// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/datadir"
	"github.com/tn8or/rootcellar/internal/engine"
	"github.com/tn8or/rootcellar/internal/photos"
	"github.com/tn8or/rootcellar/internal/progress"
	"github.com/tn8or/rootcellar/internal/restic"
	"github.com/tn8or/rootcellar/internal/service"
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
	m.want(0, "status", nil, "400 of 1000 photos and videos (5.0 GB)", "Could not be fetched: 2.", "No longer in Photos: 3.", "19.0 GB, or 60.0 GB with", "more than 20.0 GB")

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
	library := filepath.Join(home, "Pictures", "Photos Library.photoslibrary")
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

const photosOn = "\n# My photos\nphotos: { enabled: true, every: 24h, portion: 5GB } # all\n"

// withPhotos turns the Photos library on.
func (m *machine) withPhotos() (folder string) {
	m.t.Helper()
	m.program.Photos = func(context.Context, string) (photos.Source, error) { return nil, errors.New("no") }
	m.configure(m.text() + photosOn)
	return photos.Folder(m.dir.Photos())
}

func (m *machine) report(r photos.Report) {
	m.t.Helper()
	b, err := json.Marshal(r)
	if err := errors.Join(err, os.MkdirAll(m.dir.Photos(), 0o700), os.WriteFile(filepath.Join(m.dir.Photos(), "status.json"), b, 0o600)); err != nil {
		m.t.Fatal(err)
	}
}

// The window calls the Photos library by its name, and never shows that it is a folder in the
// data folder.
func TestOverviewOfPhotos(t *testing.T) {
	now := time.Now()
	well := state.FolderState{LastSuccess: now.Add(-time.Hour), LastAttempt: now.Add(-time.Hour), NoSuccessSince: now.Add(-time.Hour)}
	with := func(change func(*state.FolderState)) state.FolderState {
		f := well
		change(&f)
		return f
	}
	runs := with(func(f *state.FolderState) { f.LastAttempt = now.Add(-time.Minute) })
	report := photos.Report{Started: now, At: now, Ended: true, Total: 1000, Saved: 400, Bytes: 5e9}
	for name, tc := range map[string]struct {
		state    state.FolderState
		report   func(*photos.Report)
		problem  string // of the engine, with the folder
		headline string
		facts    []string
		leftOut  string
		details  string
		percent  int
	}{
		"well":  {state: well, headline: "All folders are backed up", facts: []string{"In the backup: 400 of 1000 photos and videos (5.0 GB)"}},
		"first": {headline: "The Photos library waits for its first backup", facts: []string{"In the backup: 400 of 1000 photos and videos (5.0 GB)"}},
		"runs": {state: runs, report: func(r *photos.Report) { r.Ended, r.Doing = false, "fetching" }, headline: "Backing up the Photos library, 50%", percent: 50,
			facts: []string{"In the backup: 400 of 1000 photos and videos (5.0 GB)", "Now: fetching"}},
		"some failed": {state: with(func(f *state.FolderState) { f.FailingFiles = map[string]time.Time{"/a photo from 2024": now} }), report: func(r *photos.Report) { r.Failed, r.Gone = 2, 3 },
			headline: "Some files in the Photos library cannot be read", details: "a photo from 2024", leftOut: "Of the Photos library, 1 that could not be fetched from Photos.",
			facts: []string{"In the backup: 400 of 1000 photos and videos (5.0 GB)", "Could not be fetched: 2", "No longer in Photos: 3. New backups leave them out 30 days after they disappeared"}},
		"no room": {state: well, report: func(r *photos.Report) { r.Waits, r.KeepFree = "space", 20e9 }, problem: restic.PhotosIncomplete.String(),
			headline: "Not all photos are in the backup yet", details: "The Photos library is not done",
			facts: []string{"In the backup: 400 of 1000 photos and videos (5.0 GB)", "Waits for more than 20.0 GB to be free before it fetches more. It looks about once an hour"}},
		"too old": {state: with(func(f *state.FolderState) {
			f.LastSuccess, f.LastAttempt, f.NoSuccessSince = now.Add(-96*time.Hour), now.Add(-96*time.Hour), now.Add(-96*time.Hour)
		}), headline: "The Photos library has not been backed up for too long", facts: []string{"In the backup: 400 of 1000 photos and videos (5.0 GB)"}},
		"from the future": {state: with(func(f *state.FolderState) { f.LastSuccess = now.Add(time.Hour) }), headline: "The clock of this computer", facts: []string{"In the backup: 400 of 1000 photos and videos (5.0 GB)"}},
	} {
		t.Run(name, func(t *testing.T) {
			m := newMachine(t)
			folder := m.withPhotos()
			r := report
			if tc.report != nil {
				tc.report(&r)
			}
			m.report(r)
			f := tc.state
			if len(f.FailingFiles) > 0 {
				f.FailingFiles = map[string]time.Time{filepath.Join(folder, "a photo from 2024"): now}
			}
			m.save(func(st *state.State) {
				st.Folders[folder] = f
				if tc.problem != "" {
					st.Problems = map[string]state.Problem{engine.FolderProblem + folder: {Since: now, Kind: tc.problem, Text: folder + " is not done"}}
				}
			})
			m.job.status = service.Status{Installed: true, Running: true}
			m.job.takeLock("run"+datadir.Hosted, true)
			if tc.percent > 0 {
				w := progress.Writer{Path: m.dir.Progress(), Now: time.Now}
				w.Update(folder, restic.Progress{BytesDone: 5, TotalBytes: 10, SecondsLeft: 1})
			}
			o := m.overview(m.app())
			if !strings.HasPrefix(o.Headline, tc.headline) {
				t.Errorf("headline %q, want %q", o.Headline, tc.headline)
			}
			if len(o.Folders) != 2 || o.Folders[1].Path != "photos" || !slices.Equal(o.Folders[1].Photos, tc.facts) || len(o.Folders[0].Photos) > 0 {
				t.Errorf("%+v", o.Folders)
			}
			if tc.details != "" && (o.Problems[0].Folder != "photos" || strings.TrimSpace(o.Problems[0].Details) != tc.details) {
				t.Errorf("%+v", o.Problems)
			}
			if tc.leftOut != "" && !slices.Contains(o.LeftOut, tc.leftOut) {
				t.Errorf("left out: %q", o.LeftOut)
			}
			if b, err := json.Marshal(o); err != nil || strings.Contains(string(b), filepath.Base(m.dir.Photos())+string(filepath.Separator)) {
				t.Errorf("%v, the folder is told: %s", err, b)
			}
		})
	}
}

// Turned off, the window tells it among what is not backed up.
func TestOverviewWithoutPhotos(t *testing.T) {
	m := newMachine(t)
	home := t.TempDir()
	if err := errors.Join(os.Remove(m.dir.HomeFile()), m.dir.SetHome(home), os.MkdirAll(filepath.Join(home, "Pictures", "Photos Library.photoslibrary"), 0o700)); err != nil {
		t.Fatal(err)
	}
	m.save(nil)
	tells := func() bool {
		return slices.ContainsFunc(m.overview(m.app()).LeftOut, func(text string) bool {
			return strings.HasPrefix(text, "The Photos library is not backed up as such. If this Mac") && !strings.Contains(text, "\n")
		})
	}
	if tells() {
		t.Error("told where there is no Photos")
	}
	m.program.Photos = func(context.Context, string) (photos.Source, error) { return nil, errors.New("no") }
	if !tells() {
		t.Errorf("it is not told: %q", m.overview(m.app()).LeftOut)
	}
}

func TestBackUpPhotosNow(t *testing.T) {
	m := newMachine(t)
	folder := m.withPhotos()
	m.save(nil)
	m.job.takeLock("run"+datadir.Hosted, true)
	if err := m.app().BackUpNow(t.Context(), "photos"); err != nil {
		t.Fatal(err)
	}
	if !m.dir.BackupRequested(folder) || m.dir.BackupRequested(m.folder) {
		t.Error("another backup was asked for")
	}
	// The window may still show it just after it was turned off.
	m.configure(strings.Replace(m.text(), "enabled: true", "enabled: false", 1))
	m.job.release()
	m.job.takeLock("run"+datadir.Hosted, true)
	wantError(t, m.app().BackUpNow(t.Context(), "photos"), "no-folder", "The Photos library is not among")
}

// The page about the folders does not change the setting, so it stays as it was written.
func TestSaveFoldersKeepsPhotos(t *testing.T) {
	m := newMachine(t)
	if got := m.folders(m.app()).Photos; got != "" {
		t.Errorf("without a library: %q", got)
	}
	other := m.withFolders()
	m.withPhotos()
	a := m.app()
	f := m.folders(a)
	if f.Photos != "on" || len(f.Folders) != 2 || f.PhotosSaved != "Nothing of it is in the backup yet." {
		t.Errorf("%+v", f)
	}
	for _, tc := range []struct {
		report photos.Report
		want   string
	}{
		{photos.Report{Doing: "Looking for new photos"}, "It is not known yet how much of it is in the backup."},
		{photos.Report{Total: 1000, Saved: 400, Bytes: 5e9}, "In the backup: 400 of 1000 photos and videos (5.0 GB)."},
		{photos.Report{Total: 1000}, "In the backup: 0 of 1000 photos and videos (0.0 kB)."},
	} {
		m.report(tc.report)
		if got := m.folders(a).PhotosSaved; got != tc.want {
			t.Errorf("%q, want %q", got, tc.want)
		}
	}
	change := config.Change{Remove: []string{other}, Every: map[string]string{m.folder: "4h"}, Exclude: config.Rules{Add: []string{"*.tmp"}}, CloudFiles: new(bool)}
	if err := a.SaveFolders(t.Context(), change, f.Version); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(m.text(), photosOn) || !strings.Contains(m.text(), "*.tmp") {
		t.Errorf("the settings are now\n%s", m.text())
	}
	m.configure(strings.Replace(m.text(), "enabled: true", "enabled: false", 1))
	if got := m.folders(a); got.Photos != "off" || got.PhotosSaved != "" {
		t.Errorf("turned off: %+v", got)
	}
}

// A Mac that replaces another one has other folders.
func TestPhotosOfAnotherMac(t *testing.T) {
	c := &call{dir: datadir.Dir(filepath.Join(t.TempDir(), "data"))}
	for folder, want := range map[string]string{
		c.photosFolder(): "photos", "/Users/bo" + photosElsewhere: "photos", "/Users/bo/photos/library": "/Users/bo/photos/library",
		filepath.Dir(c.photosFolder()): filepath.Dir(c.photosFolder()),
	} {
		if got := c.backedUpForApp(folder); got != want {
			t.Errorf("%s is %s", folder, got)
		}
	}
}
