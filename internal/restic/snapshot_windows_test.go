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
