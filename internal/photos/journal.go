// SPDX-License-Identifier: MPL-2.0

package photos

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"

	"github.com/tn8or/rootcellar/internal/atomicfile"
)

// journal is what is known about the staging folder. If it is lost, everything is fetched
// again, and restic finds that it has the data already.
type journal struct {
	Version int
	// Good is the newest snapshot that has every file that is Saved.
	Good string
	// Bad are snapshots that lack files and could not be removed yet.
	Bad []string
	// Incomplete means that files were lost here and are being fetched again. Until all are
	// back, an older snapshot may have the only copy of one, so none may be removed.
	Incomplete bool
	Assets     map[string]*assetState // by Asset.ID
	Files      map[string]*file       // by path in the library folder, with slashes
}

// assetState is about one asset.
type assetState struct {
	Cloud    string    // the ID that is the same on every computer; empty if not known
	Modified time.Time // when everything was fetched, as Asset.Modified; zero if not all was
	// Gone is since when the library does not have it.
	Gone time.Time
	// Problem is why the newest attempt to fetch it failed.
	Problem string
}

// file is one file in the library folder.
type file struct {
	Asset   string
	Type    string // as in Resource
	Name    string // the original name
	Size    int64
	SHA256  string
	Time    time.Time // of the file, never the same for two versions of it
	Created time.Time // of the asset
	Saved   bool      // in the snapshot Good, so the file is a placeholder or may become one
}

const journalVersion = 1

func newJournal() *journal {
	return &journal{Version: journalVersion, Assets: map[string]*assetState{}, Files: map[string]*file{}}
}

// loadJournal returns a new journal if there is none. fresh tells whether it is new.
func loadJournal(path string) (j *journal, fresh bool, err error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return newJournal(), true, nil
	} else if err != nil {
		return nil, false, err
	}
	j = newJournal()
	if err := json.Unmarshal(b, j); err != nil {
		return nil, false, fmt.Errorf("the list of photos in %s is damaged: %w", path, err)
	}
	if j.Version != journalVersion {
		return nil, false, fmt.Errorf("the list of photos in %s is from another version of Rootcellar", path)
	}
	for name, f := range j.Files {
		if f == nil || j.Assets[f.Asset] == nil {
			return nil, false, fmt.Errorf("the list of photos in %s is damaged: %s belongs to no photo", path, name)
		}
	}
	return j, false, nil
}

func (j *journal) save(path string) error {
	b, err := json.Marshal(j)
	if err != nil {
		return err
	}
	return atomicfile.Write(path, b, nil)
}

// forget makes the file fetched again, if the library still has its asset.
func (j *journal) forget(name string) {
	f := j.Files[name]
	if f == nil {
		return
	}
	delete(j.Files, name)
	if a := j.Assets[f.Asset]; a != nil {
		a.Modified = time.Time{}
	}
}

// filesOf returns the files of each asset.
func (j *journal) filesOf() map[string][]string {
	of := map[string][]string{}
	for name, f := range j.Files {
		of[f.Asset] = append(of[f.Asset], name)
	}
	return of
}
