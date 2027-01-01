// SPDX-License-Identifier: MPL-2.0

package progress

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/tn8or/rootcellar/internal/restic"
)

var start = time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)

type bench struct {
	*testing.T
	Writer
	now time.Time
}

func newBench(t *testing.T) *bench {
	b := &bench{T: t, now: start}
	b.Writer = Writer{Path: filepath.Join(t.TempDir(), "progress.json"), Now: func() time.Time { return b.now }}
	return b
}

// after moves the clock and reports.
func (b *bench) after(d time.Duration, p restic.Progress) {
	b.now = b.now.Add(d)
	b.Update("/a", p)
}

// steady reports speed bytes a second for so long, ten times a second as restic does.
func (b *bench) steady(d time.Duration, speed, left int64) {
	for range d / (100 * time.Millisecond) {
		p := b.last.Progress
		p.BytesDone += speed / 10
		p.FilesDone++
		p.TotalBytes, p.SecondsLeft = 1e9, left
		b.after(100*time.Millisecond, p)
	}
}

func (b *bench) read() Report {
	b.Helper()
	r, ok := Read(b.Path, "/a", start, b.now)
	if !ok {
		b.Fatal("no report")
	}
	return r
}

func TestSpeed(t *testing.T) {
	b := newBench(t)
	b.steady(3*time.Second, 1000, 0)
	if r := b.read(); r.SpeedKnown || r.Counted {
		t.Errorf("after 3 seconds: %+v", r)
	}
	b.steady(2*time.Minute, 1000, 0)
	if r := b.read(); !r.SpeedKnown || r.Speed < 990 || r.Speed > 1010 || r.FileSpeed < 9.9 || r.FileSpeed > 10.1 {
		t.Errorf("steady: %+v", r)
	} else if _, ok := r.Left(); ok {
		t.Error("the time left is known before everything is counted")
	}
	// Only the last minute counts.
	b.steady(70*time.Second, 5000, 60)
	r := b.read()
	if r.Speed < 4950 || r.Speed > 5050 || !r.Counted {
		t.Errorf("faster: %+v", r)
	}
	// restic stops telling the time left when it hardly moves.
	b.steady(70*time.Second, 0, 0)
	if r := b.read(); r.Speed != 0 || !r.SpeedKnown || !r.Counted {
		t.Errorf("stalled: %+v", r)
	}
}

func TestLeft(t *testing.T) {
	b := newBench(t)
	// Small files first: 9% in 9 minutes.
	b.steady(9*time.Minute, 160_000, 60)
	if left, ok := b.read().Left(); ok {
		t.Errorf("%v left, before a tenth is done", left)
	}
	// Then 41% in a minute, which were unchanged, and 1% in the next one.
	b.steady(time.Minute, 6_900_000, 60)
	b.steady(time.Minute+time.Second, 170_000, 60)
	r := b.read()
	if left, ok := r.Left(); !ok || left < 45*time.Minute || left > 52*time.Minute {
		t.Errorf("%v left, %v, want about 48 minutes at %d bytes a second", left, ok, r.Speed)
	}
	b.steady(70*time.Second, 0, 0)
	if left, ok := b.read().Left(); ok {
		t.Errorf("%v left, without progress", left)
	}
	r = Report{Counted: true, SpeedKnown: true, Speed: 1, Progress: restic.Progress{BytesDone: 1e12, TotalBytes: 2e12}}
	if left, ok := r.Left(); ok {
		t.Errorf("%v left, at a byte a second", left)
	}
	// Without the speed, as for a restore, the average has to do.
	r = Report{Counted: true, Worked: 10 * time.Minute, Progress: restic.Progress{BytesDone: 50, TotalBytes: 100}}
	if left, ok := r.Left(); !ok || left.Round(time.Second) != 10*time.Minute {
		t.Errorf("%v left, %v, want 10 minutes", left, ok)
	}
}

func TestSleepAndRestart(t *testing.T) {
	b := newBench(t)
	b.steady(30*time.Second, 1000, 60)
	b.after(time.Hour, b.last.Progress) // asleep
	b.steady(10*time.Second, 1000, 60)
	if r := b.read(); r.Speed < 900 || !r.Counted {
		t.Errorf("after sleep: %+v", r)
	}
	// A new attempt begins from nothing, and is told at once.
	b.after(time.Second, restic.Progress{BytesDone: 5})
	if r := b.read(); r.BytesDone != 5 || r.SpeedKnown || r.Counted {
		t.Errorf("new attempt: %+v", r)
	}
}

func TestRead(t *testing.T) {
	b := newBench(t)
	if _, ok := Read(b.Path, "/a", start, start); ok {
		t.Error("a report without a file")
	}
	b.after(time.Minute, restic.Progress{BytesDone: 5})
	for name, tc := range map[string]struct {
		folder       string
		started, now time.Time
		want         bool
	}{
		"this backup":    {"/a", start, b.now.Add(time.Minute), true},
		"another folder": {"/b", start, b.now, false},
		"earlier backup": {"/a", b.now.Add(time.Second), b.now.Add(time.Second), false},
		"old":            {"/a", start, b.now.Add(tooOld), false},
		"clock set back": {"/a", start, b.now.Add(-time.Second), false},
	} {
		if _, ok := Read(b.Path, tc.folder, tc.started, tc.now); ok != tc.want {
			t.Errorf("%s: %v", name, ok)
		}
	}
}
