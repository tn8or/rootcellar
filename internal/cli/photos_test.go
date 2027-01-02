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
	report := photos.Report{Started: now, At: now, Ended: true, Total: 1000, Saved: 400, Bytes: 5e9, Failed: 2, WhyFailed: []string{"from 2024: no idea"}, Gone: 3, Space: photos.Space{Free: 19e9, Usable: 60e9}, KeepFree: 20e9, Waits: "space"}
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
	m.want(0, "status", nil, "400 of 1000 photos and videos (5.0 GB)", "Could not be fetched: 2\n  - from 2024: no idea\n  - and 1 more\n", "No longer in Photos: 3.", "19.0 GB, or 60.0 GB with", "over 20.0 GB is free")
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
		runs     bool
		percent  int
	}{
		"well":  {state: well, headline: "All folders are backed up", facts: []string{"In the backup: 400 of 1000 photos and videos (5.0 GB)"}},
		"first": {headline: "The Photos library waits for its first backup", facts: []string{"In the backup: 400 of 1000 photos and videos (5.0 GB)"}},
		"runs": {state: runs, report: func(r *photos.Report) { r.Ended, r.Doing = false, photos.Uploading }, headline: "Backing up the Photos library, 50%", runs: true, percent: 50,
			facts: []string{"In the backup: 400 of 1000 photos and videos (5.0 GB)", "Now: " + photos.Uploading}},
		// What restic said is then about the portion before.
		"fetches": {state: runs, report: func(r *photos.Report) { r.Ended, r.Doing = false, "fetching" }, headline: "Backing up the Photos library", runs: true, percent: -1,
			facts: []string{"In the backup: 400 of 1000 photos and videos (5.0 GB)", "Now: fetching"}},
		"many failed": {state: with(func(f *state.FolderState) {
			f.FailingFiles, f.Unreadable = map[string]time.Time{"/a photo from 2024": now}, 1200
		}), headline: "Some files in the Photos library cannot be read", leftOut: "Of the Photos library, 1200 that could not be fetched from Photos.",
			facts: []string{"In the backup: 400 of 1000 photos and videos (5.0 GB)"}},
		"some failed": {state: with(func(f *state.FolderState) { f.FailingFiles = map[string]time.Time{"/a photo from 2024": now} }), report: func(r *photos.Report) { r.Failed, r.Gone = 2, 3 },
			headline: "Some files in the Photos library cannot be read", details: "a photo from 2024", leftOut: "Of the Photos library, 1 that could not be fetched from Photos.",
			facts: []string{"In the backup: 400 of 1000 photos and videos (5.0 GB)", "Could not be fetched: 2", "No longer in Photos: 3. New backups leave them out 30 days after they disappeared"}},
		"no room": {state: well, report: func(r *photos.Report) { r.Waits, r.KeepFree = "space", 20e9 }, problem: restic.PhotosIncomplete.String(),
			headline: "The Photos library waits for space on this Mac",
			facts:    []string{"In the backup: 400 of 1000 photos and videos (5.0 GB)", "Waiting for space: it fetches more when over 20.0 GB is free, and looks about once an hour. What is fetched is safe in the backup. macOS may free some space by itself. To go on sooner, free some on this Mac, or set a lower limit on the page \"Backup settings…\""}},
		// The report is from before, as this one did not get as far as to the photos.
		"failed since": {state: well, report: func(r *photos.Report) { r.Waits, r.KeepFree = "space", 20e9 }, problem: restic.WrongPassword.String(),
			headline: "This computer can no longer open the backups", facts: []string{"In the backup: 400 of 1000 photos and videos (5.0 GB)", "Waiting for space: it fetches more when over 20.0 GB is free, and looks about once an hour. What is fetched is safe in the backup. macOS may free some space by itself. To go on sooner, free some on this Mac, or set a lower limit on the page \"Backup settings…\""}},
		"no connection": {state: well, report: func(r *photos.Report) { r.Waits = "iCloud" }, problem: restic.PhotosIncomplete.String(),
			headline: "Not all photos are in the backup yet", details: "The Photos library is not done",
			facts: []string{"In the backup: 400 of 1000 photos and videos (5.0 GB)"}},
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
			if tc.runs {
				w := progress.Writer{Path: m.dir.Progress(), Now: time.Now}
				w.Update(folder, restic.Progress{BytesDone: 5, TotalBytes: 10, SecondsLeft: 1})
			}
			o := m.overview(m.app())
			if !strings.HasPrefix(o.Headline, tc.headline) || tc.percent < 0 && o.Headline != tc.headline {
				t.Errorf("headline %q, want %q", o.Headline, tc.headline)
			}
			if p := o.Folders[1].Progress; (p != nil) != tc.runs || tc.runs && (p.Percent != tc.percent || (p.Done != "") != (tc.percent > 0) || p.Running == "") {
				t.Errorf("progress: %+v", p)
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
			return strings.HasPrefix(text, "The Photos library is not backed up as such. If this Mac") && strings.HasSuffix(text, `turn on "Back up the Photos library" on the page "Backup settings…".`) && !strings.Contains(text, "\n")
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
	m.configure(m.text() + "connections: 20\n") // which only the server limits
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
	if !strings.Contains(m.text(), photosOn) || !strings.Contains(m.text(), "*.tmp") || !strings.Contains(m.text(), "\nconnections: 20\n") {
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
	a := m.app()
	if f := m.overview(a).Folders; len(f) != 2 || f[0].Progress == nil || f[0].WaitsFor != "" || f[1].Progress != nil || f[1].WaitsFor != other || !f[1].CutOff || f[1].Next != "" {
		t.Errorf("the window: %+v", f)
	}
	if got, err := a.RunningBackup(t.Context()); err != nil || !strings.HasSuffix(got, " "+other) {
		t.Errorf("%q runs, %v", got, err)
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
		if f := m.overview(a).Folders[1]; (f.WaitsFor == other) != waits || f.CutOff || (f.Next == "") != waits {
			t.Errorf("done at %v, the window: %+v", done, f)
		}
	}
}

// A backup from before the copy that runs was cut off, and is none that runs.
func TestStatusAfterAPowerCut(t *testing.T) {
	m := newMachine(t)
	m.setFolder(state.FolderState{LastAttempt: time.Now().Add(-time.Hour)})
	m.job.age = time.Minute // so the power went in between
	m.job.takeLock("run", true)
	m.want(0, "status", nil)
	if strings.Contains(m.out.String(), "A backup is running") {
		t.Errorf("it says\n%s", &m.out)
	}
	if f := m.overview(m.app()).Folders[0]; f.Progress != nil {
		t.Errorf("the window: %+v", f)
	}
}
