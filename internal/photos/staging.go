// SPDX-License-Identifier: MPL-2.0

package photos

import (
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// The folders and files in Library.Dir.
const (
	libraryName = "library" // what is backed up
	workName    = "work"    // files that are being made; emptied at the start
	journalName = "journal.json"
	reportName  = "status.json"
	indexName   = "photos.json" // in the library
)

// Folder returns the folder that is backed up, given Library.Dir.
func Folder(dir string) string { return filepath.Join(dir, libraryName) }

func (l *Library) folder() string { return Folder(l.Dir) }
func (l *Library) local(name string) string {
	return filepath.Join(l.folder(), filepath.FromSlash(name))
}
func (l *Library) work(name string) string { return filepath.Join(l.Dir, workName, name) }
func (l *Library) journalPath() string     { return filepath.Join(l.Dir, journalName) }
func (r *run) save() error                 { return r.j.save(r.journalPath()) }
func timeOf(created time.Time) time.Time {
	if created.IsZero() || created.Year() < 1970 || created.Year() > 2200 { // which not every file system can hold
		created = time.Unix(0, 0)
	}
	// restic compares size and time only, so a new version of a file must have another
	// time, also if the old one was forgotten. Nobody sees the nanoseconds.
	return created.UTC().Truncate(time.Second).Add(time.Duration(1 + rand.IntN(int(time.Second)-1)))
}

// tidy makes the folders agree with the journal after a crash, or if somebody has changed
// them. What does not is fetched again.
func (r *run) tidy() error {
	if err := os.RemoveAll(filepath.Join(r.Dir, workName)); err != nil {
		return err
	}
	for _, dir := range []string{r.folder(), filepath.Join(r.Dir, workName)} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	var open []string // what may be read but is saved
	for name, f := range r.j.Files {
		info, err := os.Lstat(r.local(name))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err != nil || !info.Mode().IsRegular() || info.Size() != f.Size || !info.ModTime().Equal(f.Time) {
			r.j.forget(name)
			continue
		}
		switch readable, err := canRead(r.local(name)); {
		case err != nil:
			return err
		case f.Saved && readable:
			open = append(open, name)
		case !f.Saved && !readable:
			r.j.forget(name)
		}
	}
	// Files that the journal does not know were fetched just before a crash.
	err := filepath.WalkDir(r.folder(), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(r.folder(), path)
		if err != nil {
			return err
		}
		if name := filepath.ToSlash(rel); name != indexName && r.j.Files[name] == nil {
			return os.Remove(path)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return r.empty(open)
}

func canRead(path string) (bool, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrPermission) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	return true, f.Close()
}

// empty replaces files with placeholders. Each is finished before it takes the place of the
// file, so there is never a file with other content that can be read.
func (r *run) empty(names []string) error {
	const atATime = 200 // as the system limits the length of a command
	slices.Sort(names)
	for some := range slices.Chunk(names, atATime) {
		var made []string
		for i, name := range some {
			path := r.work(fmt.Sprintf("placeholder-%d", i))
			if err := makePlaceholder(path, r.j.Files[name]); err != nil {
				return err
			}
			made = append(made, path)
		}
		if err := seal(made); err != nil {
			return err
		}
		for i, name := range some {
			// restic would save zeros as if they were the photo.
			if readable, err := canRead(made[i]); err != nil {
				return err
			} else if readable {
				return fmt.Errorf("the placeholder for %s can still be read, so it is not used", name)
			}
			if err := os.Rename(made[i], r.local(name)); err != nil {
				return err
			}
		}
	}
	return nil
}

func makePlaceholder(path string, f *file) error {
	// A file from an attempt that failed may not be possible to open.
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	p, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if err := errors.Join(p.Truncate(f.Size), p.Close()); err != nil {
		return err
	}
	return os.Chtimes(path, f.Time, f.Time)
}

// remove removes a file and the folders that it leaves empty.
func (r *run) remove(name string) error {
	path := r.local(name)
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for dir := filepath.Dir(path); dir != r.folder(); dir = filepath.Dir(dir) {
		if os.Remove(dir) != nil { // not empty
			break
		}
	}
	delete(r.j.Files, name)
	return nil
}
