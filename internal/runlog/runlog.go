// SPDX-License-Identifier: MPL-2.0

// Package runlog remembers how each backup went, for as many as the person wants.
package runlog

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/tn8or/rootcellar/internal/atomicfile"
	"github.com/tn8or/rootcellar/internal/restic"
)

// maxFiles is how many files that could not be read are kept for one backup.
const maxFiles = 1000

// Run is one backup of a folder, or the same failure several times in a row.
type Run struct {
	ID           int // above 0, and higher for a later one
	Folder       string
	Began, Ended time.Time // of the first try and of the last one
	Tries        int

	Snapshot     string `json:",omitempty"`
	New, Changed int    // files
	Added        int64  // bytes, to the backup storage
	More         bool   `json:",omitempty"` // it is good, but ended early to let others in

	Kind  string `json:",omitempty"` // of the failure; "" if it went well
	Error string `json:",omitempty"` // the newest message

	NoSnapshot string  `json:",omitempty"` // why it was made without a shadow copy, if it should have had one
	Unreadable int     `json:",omitempty"` // how many files could not be read; Files may have fewer
	Files      []Files `json:",omitempty"`
}

// Files are those that could not be read for the same reason.
type Files struct {
	Why   string
	Paths []string
}

// NewRun describes a backup that has ended.
func NewRun(folder string, began, ended time.Time, result restic.BackupResult, err error) Run {
	r := Run{Folder: folder, Began: began.Round(0), Ended: ended.Round(0), Tries: 1,
		Snapshot: result.SnapshotID, New: result.FilesNew, Changed: result.FilesChanged, Added: result.BytesAdded, More: result.More,
		NoSnapshot: result.NoSnapshot, Unreadable: len(result.Unreadable)}
	if err != nil {
		r.Kind, r.Error = restic.KindOf(err).String(), err.Error()
	}
	for _, f := range result.Unreadable[:min(len(result.Unreadable), maxFiles)] {
		why := reason(f)
		i := slices.IndexFunc(r.Files, func(g Files) bool { return g.Why == why })
		if i < 0 {
			i = len(r.Files)
			r.Files = append(r.Files, Files{Why: why})
		}
		r.Files[i].Paths = append(r.Files[i].Paths, f.Path)
	}
	for _, g := range r.Files {
		slices.Sort(g.Paths)
	}
	return r
}

// reason is the message without the path, so that files with the same one stand together.
// It is like "open /home/me/a: permission denied".
func reason(f restic.FileError) string {
	if i := strings.LastIndex(f.Message, f.Path+": "); f.Path != "" && i >= 0 {
		return f.Message[i+len(f.Path)+2:]
	}
	return f.Message
}

// ErrNewer means that a newer version of the program has saved the history.
var ErrNewer = errors.New("from a newer version of Rootcellar")

// version must change when an older program would lose or misread something.
const version = 1

type file struct {
	Version int
	Last    int   // the highest ID that was given, also to one that is gone
	Runs    []Run // the oldest first
}

// Load returns what is saved at path, the oldest first. Without a file, that is nothing.
func Load(path string) ([]Run, error) {
	f, err := load(path)
	return f.Runs, err
}

func load(path string) (file, error) {
	b, err := atomicfile.Read(path)
	if errors.Is(err, fs.ErrNotExist) {
		return file{}, nil
	} else if err != nil {
		return file{}, err
	}
	// The version comes first, as a newer one may have changed anything else.
	var about struct{ Version int }
	if err := json.Unmarshal(b, &about); err == nil && about.Version > version {
		return file{}, fmt.Errorf("the history in %s is %w", path, ErrNewer)
	}
	var f file
	if err := json.Unmarshal(b, &f); err != nil {
		return file{}, damagedError{path, err}
	}
	return f, nil
}

type damagedError struct {
	path string
	err  error
}

func (e damagedError) Error() string {
	return fmt.Sprintf("the history in %s is damaged: %v", e.path, e.err)
}

// Add saves r, and keeps the newest runs of each folder, as many as keep says. With 0,
// nothing is kept. A failure of the same kind as the run before it, of the same folder, is
// added to that one: a day without network must not push out everything else.
//
// A damaged history is begun anew, as no backup depends on it. Only one may call it at a time.
func Add(path string, r Run, keep int) error {
	if keep <= 0 {
		if err := os.Remove(path); !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	f, err := load(path)
	if damaged := (damagedError{}); err != nil && !errors.As(err, &damaged) {
		return err
	}
	if before := newestOf(f.Runs, r.Folder); before != nil && r.Kind != "" && before.Kind == r.Kind {
		r.ID, r.Began, r.Tries = before.ID, before.Began, before.Tries+1
		// Some failures come after something was backed up, as when not all photos are.
		r.New, r.Changed, r.Added = r.New+before.New, r.Changed+before.Changed, r.Added+before.Added
		*before = r
	} else {
		f.Last++
		r.ID = f.Last
		f.Runs = append(f.Runs, r)
	}
	f.Version, f.Runs = version, newest(f.Runs, keep)
	b, err := json.Marshal(f)
	if err != nil {
		return err
	}
	return atomicfile.Write(path, b, nil)
}

func newestOf(runs []Run, folder string) *Run {
	for i := len(runs) - 1; i >= 0; i-- {
		if runs[i].Folder == folder {
			return &runs[i]
		}
	}
	return nil
}

// newest returns the last runs of each folder, in the same order.
func newest(runs []Run, keep int) []Run {
	left := map[string]int{}
	for _, r := range runs {
		left[r.Folder]++
	}
	var kept []Run
	for _, r := range runs {
		if left[r.Folder] <= keep {
			kept = append(kept, r)
		}
		left[r.Folder]--
	}
	return kept
}
