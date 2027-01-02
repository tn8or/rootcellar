// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tn8or/rootcellar/internal/alert"
	"github.com/tn8or/rootcellar/internal/datadir"
	"github.com/tn8or/rootcellar/internal/engine"
	"github.com/tn8or/rootcellar/internal/paths"
	"github.com/tn8or/rootcellar/internal/progress"
	"github.com/tn8or/rootcellar/internal/restic"
)

// History is what there are backups of.
type History struct {
	Folders []HistoryFolder `json:"folders"` // those of this computer first, and then the newest
	Partly  bool            `json:"partly"`  // some backups could not be read, and are not in it
}

// HistoryFolder is a folder that one computer has backed up.
type HistoryFolder struct {
	Folder   string        `json:"folder"`   // or "photos" for the Photos library of any Mac
	Path     string        `json:"path"`     // the same for List and Restore
	Other    bool          `json:"other"`    // another computer has made them, or this one before it got a new setup
	Computer string        `json:"computer"` // a name for that one, if there are several others
	Backups  []HistoryTime `json:"backups"`  // the newest first
}

// HistoryTime is one backup. The times are in milliseconds, as a page has them.
type HistoryTime struct {
	ID    string `json:"id"`
	Began int64  `json:"began"` // what was changed after this may be missing
	Ended int64  `json:"ended"` // 0 if it is not known
	Files int    `json:"files"` // -1 if it is not known
}

// Entry is a file or a folder in a backup.
type Entry struct {
	Name    string `json:"name"`
	Path    string `json:"path"`    // for List and Restore
	Kind    string `json:"kind"`    // "folder", "file", "link", or "other" for what is none of them
	Size    string `json:"size"`    // in words; only of a file
	Changed int64  `json:"changed"` // in milliseconds; 0 if it is not known
}

// Restored is what Restore has put on the disk.
type Restored struct {
	// Folder is the new folder, or "" if nothing is there. Unless all went well, its name says
	// that it is not finished.
	Folder  string       `json:"folder"`
	Name    string       `json:"name"`    // of what was restored, which is in it
	Files   int          `json:"files"`   // that are there now, also those that are not whole
	Failed  []FailedItem `json:"failed"`  // what could not be restored
	More    int          `json:"more"`    // how many others there are
	Details string       `json:"details"` // the technical message, if something went wrong
	OldName bool         `json:"oldName"` // all is there, but Folder could not get its final name
}

// FailedItem is something that could not be restored. Of a folder, all may be missing.
type FailedItem struct {
	Name   string `json:"name"`   // below Restored.Folder
	Folder bool   `json:"folder"` // if it is known to be one
}

// RestoreProgress is how far Restore is. It is empty if nothing is being restored.
type RestoreProgress struct {
	// Phase is "looking" until the size is known, "fetching", or "checking" when all is there
	// and is read once more.
	Phase       string `json:"phase"`
	Done        string `json:"done"`    // in words, such as "1.2 GB"
	Total       string `json:"total"`   // the same
	Percent     int    `json:"percent"` // -1 if it is not known
	Left        string `json:"left"`    // the time, in words; "" if it is not known
	RoomUnknown bool   `json:"roomUnknown"`
}

// history is what App remembers from what it has listed. A page can only ask for that.
type history struct {
	mu        sync.Mutex
	snapshots map[string]restic.Snapshot
	listed    string             // the snapshot that these are from; only one, as they can be many
	folders   map[string][]Entry // what List has returned, by path
	paths     map[string]bool    // all that is in folders, and whether it is a folder itself

	deletable map[string][]restic.Snapshot // what OldBackups has returned, by the ID of the folder

	restoring sync.Mutex // held by Restore
	progress  RestoreProgress
}

const (
	// notFinished is added to the name of the folder until restic has checked all in it. A
	// restore that is cut off can leave files of the right size with wrong content, and after a
	// crash only the name can tell so.
	notFinished = " (not finished)"

	restoredNothing = "Nothing was restored."
	notWhole        = "Do not trust the files that are there now: some may be missing, and others have the right size but wrong content. Delete that folder"
	// whatFailed is about a list that may have folders in it.
	whatFailed = "The files in the list may be missing, or have the right size but wrong content. If a folder is in the list, all that was in it may be missing."
	// cleaning is for when there was no lock, so that a cleanup can have removed data.
	cleaning    = "Perhaps old backups are being removed from the storage just now, which gets in the way. Your backup may be fine."
	laterAgain  = "Try again later."
	anotherTime = "Another backup may have a good copy, so go back and choose another time."
	failedSent  = 1000 // files that the page gets
)

func notListed() *AppError {
	return &AppError{"not-listed", "This window does not know that backup or file any more.", "Go back, and choose it from the list again."}
}

// Snapshots returns all backups, or only those of folder if that is not "". It changes
// nothing, and works while a backup runs.
func (a *App) Snapshots(ctx context.Context, folder string) (_ History, err error) {
	defer a.shown(&err)
	c, err := a.call(ctx)
	if err != nil {
		return History{}, historyError(ctx, err)
	}
	if folder, err = c.expandHome(c.fromApp(folder)); err != nil {
		return History{}, historyError(ctx, err)
	}
	s, repo, done, err := c.reader()
	defer done()
	if err != nil {
		return History{}, a.withCommand(c, historyError(ctx, err))
	}
	var all []restic.Snapshot
	err = s.readAnyway(repo, func() (err error) {
		all, err = repo.AllSnapshots(ctx)
		return err
	})
	if ctx.Err() != nil || err != nil && len(all) == 0 {
		e := historyError(ctx, cmp.Or(err, ctx.Err()))
		if e.Code == "damaged" {
			e.Text, e.Do = "The list of backups is damaged and cannot be read.", "Ask the person who made the setup for help."
		}
		return History{}, e
	}
	h := History{Folders: byFolder(all, repo.Machine, folder, a.now()), Partly: err != nil}
	for i := range h.Folders {
		h.Folders[i].Folder = c.backedUpForApp(h.Folders[i].Folder)
	}
	if len(h.Folders) == 0 {
		do := "The first backup must be done before there is something to get back."
		if folder != "" && len(all) > 0 {
			do = "There are backups of other folders."
		}
		return History{}, &AppError{"no-backups", "There are no backups yet.", do}
	}
	a.history.mu.Lock()
	defer a.history.mu.Unlock()
	a.history.snapshots = map[string]restic.Snapshot{}
	for _, s := range all {
		a.history.snapshots[s.ID] = s
	}
	return h, nil
}

// byFolder puts the snapshots, which are the oldest first, in order. own is the ID of this
// computer, or "" if that is not known. given is as in Snapshots.
func byFolder(all []restic.Snapshot, own, given string, now time.Time) []HistoryFolder {
	type key struct{ computer, path string }
	at, folders, machines := map[key]int{}, []HistoryFolder{}, map[string]bool{}
	var computers []string // of each folder
	for _, s := range slices.Backward(all) {
		for _, folder := range s.Paths {
			item := itemPath(folder)
			if given != "" {
				if found, ok := itemIn(folder, given); !ok || found != item {
					continue
				}
			}
			k := key{s.Machine, item}
			i, ok := at[k]
			if !ok {
				i = len(folders)
				at[k] = i
				folders = append(folders, HistoryFolder{Folder: folder, Path: item, Other: own != "" && s.Machine != own})
				computers = append(computers, s.Machine)
				if own == "" || s.Machine != own {
					machines[s.Machine] = true
				}
			}
			t := HistoryTime{ID: s.ID, Began: s.Time.UnixMilli(), Files: -1}
			if s.Summary != nil {
				t.Files = s.Summary.Files
				if s.Summary.End.After(s.Time) {
					t.Ended = s.Summary.End.UnixMilli()
				}
			}
			folders[i].Backups = append(folders[i].Backups, t)
		}
	}
	for i := range folders {
		if len(machines) > 1 && computers[i] != own {
			name := []rune(computers[i])
			folders[i].Computer = string(name[:min(shortIDLength, len(name))])
		}
		// One from the future was made while the clock was wrong, so it is not the newest.
		slices.SortStableFunc(folders[i].Backups, func(a, b HistoryTime) int {
			return after(time.UnixMilli(a.Began), now) - after(time.UnixMilli(b.Began), now)
		})
	}
	slices.SortStableFunc(folders, func(a, b HistoryFolder) int {
		if a.Other != b.Other {
			return map[bool]int{false: -1, true: 1}[a.Other]
		}
		return cmp.Compare(b.Backups[0].Began, a.Backups[0].Began)
	})
	return folders
}

// List returns what is in a folder of a backup, folders first. The backup must be from
// Snapshots, and the folder one that it is of, or from an earlier List.
func (a *App) List(ctx context.Context, snapshot, folder string) (_ []Entry, err error) {
	defer a.shown(&err)
	known, isFolder := a.hasListed(snapshot, folder)
	if !known || !isFolder {
		return nil, notListed()
	}
	a.history.mu.Lock()
	if a.history.listed == snapshot {
		if all, ok := a.history.folders[folder]; ok {
			a.history.mu.Unlock()
			return all, nil
		}
	}
	a.history.mu.Unlock()

	c, err := a.call(ctx)
	if err != nil {
		return nil, historyError(ctx, err)
	}
	s, repo, done, err := c.reader()
	defer done()
	if err != nil {
		return nil, a.withCommand(c, historyError(ctx, err))
	}
	var nodes []restic.Node
	err = s.readAnyway(repo, func() (err error) {
		nodes, err = repo.ListFolder(ctx, snapshot, folder)
		return err
	})
	if err != nil {
		return nil, historyError(ctx, err)
	}
	all := entriesOf(nodes)

	a.history.mu.Lock()
	defer a.history.mu.Unlock()
	if _, ok := a.history.snapshots[snapshot]; !ok {
		return nil, notListed() // the person has left meanwhile
	}
	if a.history.listed != snapshot {
		a.history.listed, a.history.folders, a.history.paths = snapshot, map[string][]Entry{}, map[string]bool{}
	}
	a.history.folders[folder] = all
	for _, e := range all {
		a.history.paths[e.Path] = e.Kind == "folder"
	}
	return all, nil
}

func entriesOf(nodes []restic.Node) []Entry {
	type keyed struct {
		Entry
		key string
	}
	kinds := map[string]string{"dir": "folder", "file": "file", "symlink": "link"}
	all := make([]keyed, len(nodes))
	for i, n := range nodes {
		e := Entry{Name: path.Base(n.Path), Path: n.Path, Kind: cmp.Or(kinds[n.Type], "other")}
		if e.Kind == "file" {
			e.Size = fileSize(n.Size)
		}
		if n.ModTime.Year() > 1 {
			e.Changed = n.ModTime.UnixMilli()
		}
		all[i] = keyed{e, strings.ToLower(e.Name)}
	}
	slices.SortFunc(all, func(a, b keyed) int {
		if af, bf := a.Kind == "folder", b.Kind == "folder"; af != bf {
			return map[bool]int{true: -1, false: 1}[af]
		}
		return cmp.Or(strings.Compare(a.key, b.key), strings.Compare(a.Name, b.Name))
	})
	entries := make([]Entry, len(all))
	for i, e := range all {
		entries[i] = e.Entry
	}
	return entries
}

// fileSize is size for one file, which can be small.
func fileSize(bytes int64) string {
	switch {
	case bytes < 1000:
		return count(int(bytes), "byte")
	case bytes < 999_500:
		return fmt.Sprintf("%.0f kB", float64(bytes)/1e3)
	}
	return size(bytes)
}

// hasListed tells whether a page can know this path in a snapshot, and if it is a folder.
func (a *App) hasListed(snapshot, item string) (known, isFolder bool) {
	a.history.mu.Lock()
	defer a.history.mu.Unlock()
	s, ok := a.history.snapshots[snapshot]
	if !ok {
		return false, false
	}
	if slices.ContainsFunc(s.Paths, func(folder string) bool { return itemPath(folder) == item }) {
		return true, true
	}
	if a.history.listed != snapshot {
		return false, false
	}
	isFolder, known = a.history.paths[item]
	return known, isFolder
}

// ForgetHistory forgets what was listed, which can take up much memory. What is being
// restored goes on.
func (a *App) ForgetHistory() {
	a.history.mu.Lock()
	defer a.history.mu.Unlock()
	a.history.snapshots, a.history.folders, a.history.paths, a.history.listed = nil, nil, nil, ""
	a.history.deletable = nil
}

// NewPlace returns the path of a folder that is not there yet, for what is restored from a
// snapshot. It is in the folder parent, or on the Desktop if that is "".
func (a *App) NewPlace(snapshot, parent string) (_ string, err error) {
	defer a.shown(&err)
	a.history.mu.Lock()
	s, ok := a.history.snapshots[snapshot]
	a.history.mu.Unlock()
	if !ok {
		return "", notListed()
	}
	if parent == "" {
		desktop, err := paths.Desktop()
		if err != nil {
			return "", placeError(err)
		}
		parent = desktop
	}
	// Two versions of a file are told apart by the day that they are from.
	name := "Files from " + s.Time.Local().Format("2 January 2006")
	for i := 1; ; i++ {
		place := numbered(filepath.Join(parent, name), i)
		free, err := isFree(place)
		if err == nil && free {
			free, err = isFree(place + notFinished)
		}
		if err != nil {
			slog.Warn("cannot look at the place for what is restored", "error", err)
			return "", placeError(err)
		} else if free {
			return place, nil
		}
	}
}

// numbered is the name for the folder with number i of the same name.
func numbered(place string, i int) string {
	if i == 1 {
		return place
	}
	return fmt.Sprintf("%s (%d)", place, i)
}

func isFree(place string) (bool, error) {
	_, err := os.Lstat(place)
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}
	return false, err
}

// finished gives the folder for into its final name, as all in it is there and right. If into
// was taken meanwhile, it gets a number. It returns where the folder is, also with an error.
func finished(into string) (string, error) {
	for i := 1; ; i++ {
		place := numbered(into, i)
		if err := paths.MoveNew(into+notFinished, place); err == nil {
			return place, nil
		} else if !errors.Is(err, fs.ErrExist) || i == 100 {
			return into + notFinished, err
		}
	}
}

func placeError(err error) *AppError {
	text := "Nothing can be put there."
	if errors.Is(err, fs.ErrPermission) {
		text = "Rootcellar may not write there."
	}
	return &AppError{"place", text, "Choose another place. If the system or a program against viruses has asked about Rootcellar, allow it to use the folder."}
}

// Restore puts a file or a folder from a backup in the new folder into, which must not be
// there. Until all is there and was checked, the name of the folder ends with notFinished.
// Snapshot and item are as in List. It can take hours, and ends soon after ctx. If not all was
// restored, there is an error, and Restored tells what is on the disk.
func (a *App) Restore(ctx context.Context, snapshot, item, into string) (_ Restored, err error) {
	defer a.shown(&err)
	if known, _ := a.hasListed(snapshot, item); !known {
		return Restored{}, notListed()
	}
	if !a.history.restoring.TryLock() {
		return Restored{}, &AppError{"busy", "Rootcellar is already getting files back.", tryAgainLater}
	}
	defer a.history.restoring.Unlock()
	a.setRestoring(RestoreProgress{Phase: "looking", Percent: -1})
	defer a.setRestoring(RestoreProgress{})

	c, err := a.call(ctx)
	if err != nil {
		return Restored{}, historyError(ctx, err)
	}
	s, repo, done, err := c.reader()
	defer done()
	if err != nil {
		return Restored{}, a.withCommand(c, historyError(ctx, err))
	}
	defer s.stayAwake()()
	// Something can have come there since it was chosen.
	work, taken := into+notFinished, into
	free, err := isFree(into)
	if err == nil && free {
		err, taken = os.Mkdir(work, 0o700), work
	}
	if errors.Is(err, fs.ErrExist) || err == nil && !free {
		return Restored{}, &AppError{"taken", "There is already something at " + taken + ". " + restoredNothing, "Choose the place once more."}
	} else if err != nil {
		return Restored{Failed: []FailedItem{}, Details: err.Error()}, placeError(err)
	}

	p := RestoreProgress{Phase: "fetching"}
	var bytes int64
	err = s.readAnyway(repo, func() (err error) {
		bytes, err = repo.RestoreSize(ctx, snapshot, item, work)
		return err
	})
	switch kind := restic.KindOf(err); {
	case err == nil:
		known, err := hasRoom(bytes, work)
		if err != nil {
			os.Remove(work)
			return Restored{}, err
		}
		p.RoomUnknown = !known
	case ctx.Err() == nil && (kind == restic.Damaged || kind == restic.Unknown):
		p.RoomUnknown = true // what is whole can still be restored
	default:
		return restoreFailed(ctx, err, work)
	}

	began := time.Now()
	p.Percent = -1
	a.setRestoring(p)
	repo.OnRestore = func(now restic.RestoreProgress) { a.setRestoring(restoreProgress(p, now, time.Since(began))) }
	err = s.readAnyway(repo, func() error { return repo.Restore(ctx, snapshot, item, work) })
	if err != nil {
		return restoreFailed(ctx, err, work)
	}
	place, renameErr := finished(into)
	if renameErr != nil {
		slog.Warn("the folder with what was restored keeps its name", "error", renameErr)
	}
	files, err := countFiles(place)
	if err != nil {
		files = -1 // all is there, but cannot be counted
	}
	name := path.Base(item)
	if name == "/" {
		name = ""
	}
	return Restored{Folder: place, Name: name, Files: files, Failed: []FailedItem{}, OldName: renameErr != nil}, nil
}

func restoreProgress(p RestoreProgress, now restic.RestoreProgress, worked time.Duration) RestoreProgress {
	if now.TotalBytes <= 0 {
		return p
	}
	p.Done, p.Total = fileSize(now.BytesDone), fileSize(now.TotalBytes)
	p.Percent = int(100 * now.BytesDone / now.TotalBytes)
	if now.BytesDone >= now.TotalBytes {
		p.Phase = "checking"
		return p
	}
	r := progress.Report{Counted: true, Worked: worked, Progress: restic.Progress{BytesDone: now.BytesDone, TotalBytes: now.TotalBytes}}
	if left, ok := r.Left(); ok {
		p.Left = "about " + duration(left)
	}
	return p
}

func (a *App) setRestoring(p RestoreProgress) {
	a.history.mu.Lock()
	defer a.history.mu.Unlock()
	a.history.progress = p
}

// Restoring tells how far Restore is.
func (a *App) Restoring() RestoreProgress {
	a.history.mu.Lock()
	defer a.history.mu.Unlock()
	return a.history.progress
}

var freeSpace = paths.Free // tests change it

// hasRoom returns an error if so many bytes do not fit on the disk with folder. Without an
// answer from the system, it is not known.
func hasRoom(bytes int64, folder string) (known bool, err error) {
	free, err := freeSpace(folder)
	if err != nil {
		return false, nil
	}
	if bytes > free {
		return true, &AppError{"no-room", fmt.Sprintf("This needs %s, and only %s is free on that disk. %s", fileSize(bytes), fileSize(free), restoredNothing),
			"Choose a place on another disk, or get fewer files back at a time."}
	}
	return true, nil
}

// restoreFailed tells what is in the new folder after a restore that did not go well. If no
// files are, the folder is removed.
//
// Files of which only the rights or the time could not be set are in the list too. restic does
// not check the content after any error, so nobody knows that they are right.
func restoreFailed(ctx context.Context, err error, into string) (Restored, error) {
	r := Restored{Failed: []FailedItem{}, Details: err.Error()}
	var failed *restic.Error
	kind, cleanup := restic.KindOf(err), errors.As(err, new(withoutLock))
	if errors.As(err, &failed) {
		for _, item := range failed.Items {
			if len(r.Failed) == failedSent {
				r.More = len(failed.Items) - failedSent
				break
			}
			name := strings.TrimPrefix(filepath.FromSlash(item), string(filepath.Separator))
			info, err := os.Lstat(filepath.Join(into, name)) // restic makes a folder before it reads what is in it
			r.Failed = append(r.Failed, FailedItem{Name: cmp.Or(name, "/"), Folder: err == nil && info.IsDir()})
		}
	}
	if files, countErr := countFiles(into); countErr == nil && files == 0 {
		removeEmpty(into)
	} else {
		r.Folder, r.Files = into, max(files, 0)
	}
	left := r.Folder != ""
	again := func(first string) string {
		if !left {
			return strings.TrimSpace(first + " " + thenTry)
		}
		return strings.TrimSpace(first + " " + notWhole + ", and try again.")
	}
	what := func(ended string) string {
		if left {
			return ended + " before all was there."
		}
		return ended + ". " + restoredNothing
	}
	switch {
	case ctx.Err() != nil && left:
		return r, &AppError{"cancelled", "This was stopped before all was there.", notWhole + ", and get the files back again when you want them."}
	case ctx.Err() != nil:
		return r, &AppError{"cancelled", "This was stopped. " + restoredNothing, ""}
	case failed != nil && failed.Ended && len(r.Failed) > 0 && (kind == restic.Damaged || kind == restic.Unknown): // it went on with the rest
		do := whatFailed
		if left {
			do += " All other files are there."
		}
		switch {
		case cleanup:
			return r, &AppError{"cleanup", "Some of it could not be restored now.", cleaning + " " + laterAgain + " " + do}
		case kind == restic.Damaged:
			return r, &AppError{"damaged", "Some of it could not be restored, as the backup is damaged there.", do + " " + anotherTime}
		}
		return r, &AppError{"partly", "Some of it could not be restored.", do + " You can try again, also with another place."}
	case cleanup:
		do := cleaning + " " + laterAgain
		if left {
			do += " " + notWhole + "."
		}
		return r, &AppError{"cleanup", what("This ended"), do}
	case kind == restic.LocalDiskFull:
		return r, &AppError{"disk-full", what("The disk got full"), again("Make room on it, or choose a place on another disk.")}
	case kind == restic.Offline:
		return r, &AppError{"not-reachable", what("The connection to the backups was lost"), again(alert.Advice(err))}
	case kind == restic.Damaged:
		return r, &AppError{"damaged", what("The backup is damaged, and this ended"), strings.TrimSpace(again("") + " " + anotherTime)}
	case kind == restic.NotInSnapshot:
		return r, &AppError{"not-there", "This was not found in the backup. " + restoredNothing, "Its name may have letters that cannot be shown here. Get the folder that it is in back instead."}
	}
	return r, &AppError{"other", what("This ended"), again(alert.Advice(err))}
}

// removeEmpty removes a folder if there is nothing but folders in it. It never removes a file.
func removeEmpty(folder string) {
	entries, err := os.ReadDir(folder)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() {
			removeEmpty(filepath.Join(folder, e.Name()))
		}
	}
	os.Remove(folder) // which fails if something is left in it
}

// readAnyway is reading, which also goes on if the target takes no lock, such as one that is
// full or that only administrators can change. A person must get their files back then too.
func (s *session) readAnyway(repo *restic.Repo, read func() error) error {
	c := *s.call
	c.Err = io.Discard // what reading tells is for a person who uses the commands
	err := c.reading(repo, read)
	if restic.CannotLock(err) && !repo.R.NoLock {
		repo.R.NoLock = true
		err = read()
	}
	return maybeCleanup(engine.BlameTarget(s.cfg.Target, err), repo.R.NoLock)
}

// withoutLock is an error that a cleanup can be the cause of, as there was no lock to keep it
// from removing what was being read.
type withoutLock struct{ error }

func (e withoutLock) Unwrap() error { return e.error }

// maybeCleanup marks err if it is about missing data that was read without a lock. Data that
// is there and wrong is damaged, whatever else goes on.
func maybeCleanup(err error, noLock bool) error {
	var e *restic.Error
	if noLock && errors.As(err, &e) && e.Kind == restic.Damaged && !e.WrongData {
		return withoutLock{err}
	}
	return err
}

// historyError is err from reading the backups, for the person.
func historyError(ctx context.Context, err error) *AppError {
	known, held := (*AppError)(nil), (*datadir.HeldError)(nil)
	switch kind := restic.KindOf(err); {
	case errors.As(err, &known):
		return known
	case ctx.Err() != nil:
		return &AppError{"cancelled", "This was stopped.", ""}
	case errors.Is(err, errNotSetUp):
		return &AppError{"not-set-up", "Rootcellar is not set up on this computer.", "Open the setup file that you were given first."}
	case errors.Is(err, errNoKey):
		return &AppError{"no-key", "This computer has no key to the backups.", "Ask the person who made the setup for the recovery code. It gives the computer a new key."}
	case errors.As(err, &held):
		return busyWith(held.Command)
	case kind == restic.Offline:
		return &AppError{"not-reachable", "The backups cannot be reached now.", strings.TrimSpace(alert.Advice(err)) + " " + thenTry}
	case errors.As(err, new(withoutLock)):
		return &AppError{"cleanup", "This cannot be read now.", cleaning + " " + laterAgain}
	case kind == restic.Damaged:
		return &AppError{"damaged", "This part of the backup is damaged and cannot be shown.", anotherTime}
	case kind == restic.NotInSnapshot:
		return &AppError{"not-there", "This folder was not found in the backup.", "Its name may have letters that cannot be shown here. Get the folder that it is in back instead."}
	}
	e := *Explain(err)
	e.Do = cmp.Or(unwrapped(e.Do), thenTry)
	return &e
}

// withCommand adds the command to an error that needs one.
func (a *App) withCommand(c *call, e *AppError) *AppError {
	if e.Code == "no-key" {
		e.Do += " To use it: " + a.inTerminal(c, "setup --join")
	}
	return e
}

// stayAwake keeps the computer from going to sleep, as for a backup, until the function that
// it returns is called.
func (s *session) stayAwake() (stop func()) {
	if !s.cfg.KeepAwake || s.KeepAwake == nil {
		return func() {}
	}
	set := s.KeepAwake(func(error) {}) // it may sleep then, and the restore may have to be done again
	ended, stopped := make(chan struct{}), make(chan struct{})
	set(true)
	go func() { // after this, only here
		defer close(stopped)
		minute := time.NewTicker(time.Minute)
		defer minute.Stop()
		for {
			select {
			case <-minute.C:
				set(true)
			case <-ended:
				set(false)
				return
			}
		}
	}()
	return func() {
		close(ended)
		<-stopped
	}
}
