// SPDX-License-Identifier: MPL-2.0

package restic

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// cutOff makes the repository look as if its only backup had been cut off before restic
// saved an index.
func cutOff(t *testing.T, r *Repo) {
	t.Helper()
	for _, dir := range []string{"index", "snapshots"} {
		files, err := filepath.Glob(filepath.Join(r.R.Repo, dir, "*"))
		if err != nil || len(files) == 0 {
			t.Fatalf("no files in %s: %v", dir, err)
		}
		for _, f := range files {
			if err := os.Remove(f); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestReindexKeepsWhatACutOffBackupSent(t *testing.T) {
	t.Parallel()
	const size = 2 << 20
	for name, tc := range map[string]struct {
		reindex bool
		sent    func(int64) bool
	}{
		"without": {false, func(n int64) bool { return n >= size }},
		"with":    {true, func(n int64) bool { return n < size/10 }},
	} {
		r := newRepo(t)
		src := t.TempDir()
		writeNoise(t, filepath.Join(src, "noise"), size)
		backup(t, r, src)
		cutOff(t, r)
		if tc.reindex {
			if err := r.Reindex(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		if n := backup(t, r, src).BytesAdded; !tc.sent(n) {
			t.Errorf("%s: the next backup sent %d bytes", name, n)
		}
		if err := r.Check(t.Context(), 100); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// restic takes files that are gone or cut off out of the index and exits with 0, so
// nothing else would tell about them.
func TestReindexReportsDamage(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		damage func(pack string) error
		wrong  bool
	}{
		"gone":    {os.Remove, false},
		"cut off": {func(pack string) error { return os.Truncate(pack, 1000) }, true},
	} {
		r := newRepo(t)
		src := t.TempDir()
		writeNoise(t, filepath.Join(src, "noise"), 200<<10)
		backup(t, r, src)
		pack := largestPack(t, r.R.Repo)
		if err := os.Chmod(pack, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := tc.damage(pack); err != nil {
			t.Fatal(err)
		}
		e := wantError(t, r.Reindex(t.Context()), Damaged)
		if e.WrongData != tc.wrong || !strings.Contains(e.Message, filepath.Base(pack)) {
			t.Errorf("%s: %+v", name, e)
		}
		// The next backup then sends the content again, if it is still there.
		if err := r.Reindex(t.Context()); err != nil {
			t.Errorf("%s: the second time: %v", name, err)
		}
		if _, err := r.Backup(t.Context(), src, nil); err != nil {
			t.Fatal(err)
		}
		if err := r.Check(t.Context(), 100); err != nil {
			t.Errorf("%s: after the next backup: %v", name, err)
		}
	}
}

// Many new files must not push what was damaged out of the output.
func TestReindexFindsDamageInLongOutput(t *testing.T) {
	r := &Repo{R: fakeRunner(t, "reindex-long"), Machine: "m"}
	wantError(t, r.Reindex(t.Context()), Damaged)
}
