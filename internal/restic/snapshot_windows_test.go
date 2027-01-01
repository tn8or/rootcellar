// SPDX-License-Identifier: MPL-2.0

package restic

import (
	"os"
	"path/filepath"
	"testing"
)

// needSnapshots skips the test without the rights, which the machines at GitHub have.
func needSnapshots(t *testing.T) {
	t.Helper()
	if CanSnapshot() {
		return
	}
	if os.Getenv("CI") != "" {
		t.Fatal("the tests must run as an administrator")
	}
	t.Skip("only an administrator can make a shadow copy")
}

func TestSnapshotHasOpenFile(t *testing.T) {
	needSnapshots(t)
	r := newRepo(t)
	src := t.TempDir()
	write(t, src, "open", "other")
	lockOut(t, filepath.Join(src, "open"))

	res, err := r.Backup(t.Context(), src, nil)
	if err != nil || len(res.Unreadable) != 1 {
		t.Fatalf("without a shadow copy: %+v, %v, want one unreadable file", res, err)
	}
	r.Snapshot = true
	res, err = r.Backup(t.Context(), src, nil)
	if err != nil || len(res.Unreadable) != 0 || res.NoSnapshot != "" {
		t.Fatalf("result %+v, %v", res, err)
	}
	to := t.TempDir()
	if err := r.Restore(t.Context(), res.SnapshotID, ItemPath(src), to); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"open", "other"} {
		if b, err := os.ReadFile(filepath.Join(to, filepath.Base(src), name)); err != nil || string(b) != name {
			t.Errorf("%s has %q, %v", name, b, err)
		}
	}
}

// A file that has not changed must not be read again because it is now read from a shadow
// copy, as it is when somebody goes from a window to the service, or from another shadow copy.
func TestSnapshotKeepsUnchangedFilesUnread(t *testing.T) {
	needSnapshots(t)
	r, src := newRepo(t), t.TempDir()
	write(t, src, "one", "two", "three")
	for _, step := range []struct {
		shadowed bool
		name     string
	}{{false, "first"}, {false, "the same again"}, {true, "now from a shadow copy"}, {true, "from another shadow copy"}, {false, "and without again"}} {
		r.Snapshot = step.shadowed
		res := backup(t, r, src)
		if res.Shadowed != step.shadowed {
			t.Fatalf("%s: shadowed is %v: %s", step.name, res.Shadowed, res.NoSnapshot)
		}
		t.Logf("%s: %d new, %d changed", step.name, res.FilesNew, res.FilesChanged)
		if step.name != "first" && (res.FilesNew != 0 || res.FilesChanged != 0) {
			t.Errorf("%s: %d new and %d changed files, want none", step.name, res.FilesNew, res.FilesChanged)
		}
	}
}
