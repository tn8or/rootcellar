// SPDX-License-Identifier: MPL-2.0

package cloud

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/tn8or/rootcellar/internal/atomicfile"
)

// Report is how far the files of a folder that are only in the cloud are, for status.
type Report struct {
	Started, At time.Time
	Ended       bool
	Doing       string // what it does now; empty when it has ended

	Waiting  int   // files that are not in the newest backup
	Bytes    int64 // of those
	Fetched  int64 // bytes, in this run
	Free     int64 // when it was last looked at; zero if it was not
	KeepFree int64
	Waits    string // for "space" or "cloud", when it ended before all was fetched
}

// What Report.Doing can be. Only while it is Uploading is restic's own progress about now.
const (
	Uploading = "Backing up"
	Fetching  = "Fetching files that are only in the cloud"
	Freeing   = "Freeing the space of files that are now in the backup"
	Pausing   = "Waiting a few minutes, as the files cannot be fetched from the cloud right now"
)

const tellEvery = 2 * time.Second

// tell writes the report. Only status reads it, so a failure does no harm.
func (r *run) tell(path string) {
	now := r.Now()
	told := &r.report
	if told.Doing == Fetching && now.Sub(told.At) < tellEvery && !now.Before(told.At) && told.Fetched > 0 {
		return
	}
	told.At = now
	b, err := json.Marshal(told)
	if err == nil {
		err = atomicfile.Write(path, b, nil)
	}
	if err != nil {
		log.Printf("status does not show how far the files from the cloud are: %v", err)
	}
}

func reportPath(dir, folder string) string {
	sum := sha256.Sum256([]byte(folder))
	return filepath.Join(dir, fmt.Sprintf("status-%x.json", sum[:8]))
}

// ReadReport returns the newest report about folder, given Fetcher.Dir.
func ReadReport(dir, folder string) (r Report, ok bool) {
	b, err := os.ReadFile(reportPath(dir, folder))
	if err != nil {
		return Report{}, false
	}
	return r, json.Unmarshal(b, &r) == nil
}
