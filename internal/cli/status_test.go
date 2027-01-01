// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tn8or/rootcellar/internal/alert"
	"github.com/tn8or/rootcellar/internal/datadir"
	"github.com/tn8or/rootcellar/internal/progress"
	"github.com/tn8or/rootcellar/internal/restic"
)

func TestProgressText(t *testing.T) {
	p := restic.Progress{FilesDone: 1200, TotalFiles: 5000, BytesDone: 25e9, TotalBytes: 100e9}
	early := restic.Progress{FilesDone: 1200, TotalFiles: 5000, BytesDone: 1e9, TotalBytes: 100e9}
	const (
		done = "  Done: 25.0 GB of 100.0 GB, and 1200 of 5000 files (25%)\n"
	)
	for want, r := range map[string]progress.Report{
		"  Done: 25.0 GB and 1200 files. Still counting: 100.0 GB and 5000 files found so far":                              {Progress: p, Worked: time.Hour},
		done + "  Speed: 10.0 MB/s, 43 files/s, with the unchanged files that it only looks at\n  Time left: about 3 hours": {Progress: p, Counted: true, Speed: 10e6, FileSpeed: 42.7, SpeedKnown: true, Worked: time.Hour},
		done + "  Time left: not known yet":                                                   {Progress: p, Counted: true}, // from an older version
		done + "  Speed: no progress in the last minute\n  Time left: about 3 hours":          {Progress: p, Counted: true, SpeedKnown: true, Worked: time.Hour},
		"  Done: 0.0 kB of 0.0 kB, and 0 of 1 file (100%)":                                    {Progress: restic.Progress{TotalFiles: 1}, Counted: true},
		"  Done: 1.0 GB of 100.0 GB, and 1200 of 5000 files (1%)\n  Time left: not known yet": {Progress: early, Counted: true, Worked: time.Hour},
	} {
		if got := progressText(r); got != want {
			t.Errorf("got\n%s\nwant\n%s", got, want)
		}
	}
}

func TestRunningText(t *testing.T) {
	started := time.Date(2026, 12, 30, 17, 49, 3, 0, time.Local)
	want := "  A backup is running since 30 December 2026 at 17:49:03\n  Time now: 30 December 2026 at 19:05:38\n  Running for: 1h16m35s"
	if got := runningText(started, started.Add(76*time.Minute+35*time.Second)); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	if got := runningText(started, started.Add(-time.Minute)); strings.Contains(got, "Running for") {
		t.Errorf("with the clock set back:\n%s", got)
	}
}

func TestTrafficText(t *testing.T) {
	for want, traffic := range map[string]progress.Traffic{
		"  Network connections: 1":                                 {Connections: 1},
		"  Network throughput: 4.9 MB/s\n  Network connections: 4": {Connections: 4, Speed: 4.9e6, SpeedKnown: true},
		"  Network throughput: 0.0 kB/s\n  Network connections: 4": {Connections: 4, SpeedKnown: true},
	} {
		if got := trafficText(traffic); got != want {
			t.Errorf("got\n%s\nwant\n%s", got, want)
		}
	}
}

func TestSayIssues(t *testing.T) {
	cutOff := alert.Issue{Folder: "a", Title: "it is cut off", Todo: "Wait.", Message: "  why", Retried: true}
	other := alert.Issue{Folder: "a", Title: "it is old", Todo: "Look."}
	for name, test := range map[string]struct {
		runs bool
		has  []string
		not  []string
	}{
		"running": {true, []string{"  Status from previous backup attempt:\n  it is cut off\n  why\n", "PROBLEM since", "it is old"}, []string{"Wait.", "Details"}},
		"idle":    {false, []string{": it is cut off\n  What to do: Wait.\n  Status from previous backup attempt:\n  why\n", "PROBLEM since"}, nil},
	} {
		var out bytes.Buffer
		(&call{Program: Program{Out: &out}}).sayIssues([]alert.Issue{cutOff, other}, "a", test.runs)
		for _, text := range test.has {
			if !strings.Contains(out.String(), text) {
				t.Errorf("%s: no %q in\n%s", name, text, &out)
			}
		}
		for _, text := range test.not {
			if strings.Contains(out.String(), text) {
				t.Errorf("%s: %q in\n%s", name, text, &out)
			}
		}
	}
}

func TestDuration(t *testing.T) {
	for d, want := range map[time.Duration]string{
		time.Second:                   "1 minute",
		59 * time.Minute:              "59 minutes",
		time.Hour:                     "1 hour",
		61 * time.Minute:              "1 hour and 1 minute",
		11*time.Hour + 40*time.Minute: "12 hours",
		71 * time.Hour:                "3 days",
	} {
		if got := duration(d); got != want {
			t.Errorf("%v: got %q, want %q", d, got, want)
		}
	}
}

func TestSayOwnFiles(t *testing.T) {
	home := t.TempDir()
	var out bytes.Buffer
	c := &call{Program: Program{Out: &out}, dir: datadir.Dir(filepath.Join(home, "data"))}
	c.sayOwnFiles(filepath.Join(home, "other"))
	if out.Len() > 0 {
		t.Errorf("said about another folder: %s", &out)
	}
	c.sayOwnFiles(home)
	if !strings.Contains(out.String(), string(c.dir)) {
		t.Errorf("said %q, without %s", &out, c.dir)
	}
}
