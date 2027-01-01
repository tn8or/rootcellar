// SPDX-License-Identifier: MPL-2.0

// Package progress keeps how far a running backup is in a file, for other copies of
// the program to show.
package progress

import (
	"encoding/json"
	"os"
	"time"

	"github.com/tn8or/rootcellar/internal/atomicfile"
	"github.com/tn8or/rootcellar/internal/restic"
)

const (
	writeEvery = 5 * time.Second
	// speedOver is the time that the speed is measured over, once so much has passed,
	// and leastSpeedOver the shortest time that says anything.
	speedOver      = time.Minute
	leastSpeedOver = 5 * time.Second
	// longestGap is the longest time between two updates while restic works. After a
	// longer one, the computer was asleep.
	longestGap = 30 * time.Second
	// tooOld is the age at which a report tells nothing about now.
	tooOld = 2 * time.Minute
	// longestLeft is the longest time left that is told. A longer one only means that
	// the backup hardly moves now.
	longestLeft = 60 * 24 * time.Hour
)

// Report is how far the backup of Folder was at the time At.
type Report struct {
	Folder string
	At     time.Time
	restic.Progress
	Counted bool // whether the totals are final

	// Speed is in bytes a second. Both speeds are 0 if nothing was done, and only known
	// if SpeedKnown is set.
	Speed      int64
	FileSpeed  float64 // files a second
	SpeedKnown bool

	// Worked is how long this attempt has run, without the time asleep.
	Worked time.Duration
}

// Left returns how long the rest takes at Speed, or false if that is not known. The average
// speed of this attempt says little, as a backup that goes on after one that was cut off
// first looks at all that is unchanged, which is far faster. It is only used where Speed
// is not known. A tenth must be done, as the start is often unlike the rest.
func (r Report) Left() (time.Duration, bool) {
	speed := float64(r.Speed)
	if !r.SpeedKnown && r.Worked > 0 {
		speed = float64(r.BytesDone) / r.Worked.Seconds()
	}
	if !r.Counted || speed <= 0 || r.BytesDone <= 0 || r.BytesDone < r.TotalBytes/10 {
		return 0, false
	}
	seconds := float64(max(r.TotalBytes-r.BytesDone, 0)) / speed
	if seconds > longestLeft.Seconds() {
		return 0, false
	}
	return time.Duration(seconds * float64(time.Second)), true
}

type sample struct {
	at    time.Time
	bytes int64
	files int
}

// Writer writes the reports to the file at Path. Both fields must be set.
type Writer struct {
	Path string
	Now  func() time.Time

	last    Report
	samples []sample // oldest first, about a second apart
	written time.Time
}

// Update takes what restic said about the backup of folder. A report that cannot be
// written is lost, as the backup is more important.
func (w *Writer) Update(folder string, p restic.Progress) {
	now := w.Now().Round(0) // the monotonic clock may stop during sleep
	gap := now.Sub(w.last.At)
	restarted := folder != w.last.Folder || p.BytesDone < w.last.BytesDone
	if restarted || gap < 0 || gap > longestGap {
		w.samples = nil
	}
	if n := len(w.samples); n == 0 || now.Sub(w.samples[n-1].at) >= time.Second {
		w.samples = append(w.samples, sample{now, p.BytesDone, p.FilesDone})
	}
	for len(w.samples) > 1 && now.Sub(w.samples[1].at) >= speedOver {
		w.samples = w.samples[1:]
	}
	// restic only tells the time left when it has counted everything, and stops telling
	// it when it hardly moves.
	counted := p.SecondsLeft > 0 || w.last.Counted && !restarted
	var worked time.Duration
	if !restarted {
		worked = w.last.Worked
		if gap > 0 && gap <= longestGap {
			worked += gap
		}
	}
	w.last = Report{Folder: folder, At: now, Progress: p, Counted: counted, Worked: worked}
	if over := now.Sub(w.samples[0].at); over >= leastSpeedOver {
		w.last.Speed = int64(float64(p.BytesDone-w.samples[0].bytes) / over.Seconds())
		w.last.FileSpeed = float64(p.FilesDone-w.samples[0].files) / over.Seconds()
		w.last.SpeedKnown = true
	}
	if since := now.Sub(w.written); !restarted && since >= 0 && since < writeEvery {
		return
	}
	w.written = now
	if b, err := json.Marshal(w.last); err == nil {
		atomicfile.Write(w.Path, b, nil)
	}
}

// Read returns the newest report in the file at path about the backup of folder that
// began at started, or false if there is none that tells about now.
func Read(path, folder string, started, now time.Time) (Report, bool) {
	var r Report
	b, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(b, &r) != nil {
		return Report{}, false
	}
	age := now.Sub(r.At)
	return r, r.Folder == folder && !r.At.Before(started) && age >= 0 && age < tooOld
}
