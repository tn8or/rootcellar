// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tn8or/rootcellar/internal/datadir"
	"github.com/tn8or/rootcellar/internal/progress"
	"github.com/tn8or/rootcellar/internal/restic"
)

func TestProgressText(t *testing.T) {
	p := restic.Progress{FilesDone: 1200, TotalFiles: 5000, BytesDone: 25e9, TotalBytes: 100e9}
	for want, r := range map[string]progress.Report{
		"  Done: 25.0 GB and 1200 files. Still counting: 100.0 GB and 5000 files found so far": {Progress: p},
		"  Done: 25.0 GB of 100.0 GB, and 1200 of 5000 files (25%)":                            {Progress: p, Counted: true},
		"  Done: 25.0 GB of 100.0 GB, and 1200 of 5000 files (25%)\n" +
			"  Speed: 10.0 MB/s, which leaves about 2 hours and 5 minutes\n" +
			"  This is how fast files are read here. What the storage already has is not sent.": {Progress: p, Counted: true, Speed: 10e6, SpeedKnown: true},
		"  Done: 25.0 GB of 100.0 GB, and 1200 of 5000 files (25%)\n" +
			"  Speed: nothing was done in the last minute": {Progress: p, Counted: true, SpeedKnown: true},
		"  Done: 0.0 kB of 0.0 kB, and 0 of 1 file (100%)": {Progress: restic.Progress{TotalFiles: 1}, Counted: true},
	} {
		if got := progressText(r); got != want {
			t.Errorf("got\n%s\nwant\n%s", got, want)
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
