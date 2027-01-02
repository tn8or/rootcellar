// SPDX-License-Identifier: MPL-2.0

package photos

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/tn8or/rootcellar/internal/atomicfile"
)

// Report is how far the backup of the photos is, for status.
type Report struct {
	Started, At time.Time
	Ended       bool
	Doing       string // what it does now; empty when it has ended

	Total  int   // photos and videos in the library
	Saved  int   // of them in the newest snapshot, with all their files
	Bytes  int64 // of the files in it
	Failed int   // that could not be fetched, for a reason of their own
	// WhyFailed is about the first few of those, such as "from 2024-05-01 12.00.00: a reason".
	WhyFailed []string
	Gone      int // in the backup, but no longer in the library

	Fetched  int64 // bytes, in this run
	Space    Space // when it was last looked at; zero if it was not
	KeepFree int64
	Waits    string // for "space" or "iCloud", when it ended before all was fetched
}

// Uploading is Report.Doing while restic works. Only then is its own progress about now.
const Uploading = "Backing up this portion of what was fetched"

// reasonsTold is how many reasons are in Report.WhyFailed.
const reasonsTold = 10

const tellEvery = 2 * time.Second

// tell writes the report. Only status reads it, so a failure does no harm.
func (r *run) tell(doing string) {
	now := r.Now()
	if doing == r.report.Doing && now.Sub(r.report.At) < tellEvery && !now.Before(r.report.At) {
		return
	}
	r.report.Doing, r.report.At = doing, now
	b, err := json.Marshal(r.report)
	if err == nil {
		err = atomicfile.Write(filepath.Join(r.Dir, reportName), b, nil)
	}
	if err != nil {
		log.Printf("photos: status does not show how far it is: %v", err)
	}
}

// ReadReport returns the newest report, given Library.Dir.
func ReadReport(dir string) (r Report, ok bool) {
	b, err := os.ReadFile(filepath.Join(dir, reportName))
	if err != nil {
		return Report{}, false
	}
	return r, json.Unmarshal(b, &r) == nil
}
