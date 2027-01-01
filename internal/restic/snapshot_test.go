// SPDX-License-Identifier: MPL-2.0

package restic

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Only restic on Windows knows the argument.
func TestSnapshotArgument(t *testing.T) {
	args := filepath.Join(t.TempDir(), "log")
	t.Setenv("ROOTCELLAR_FAKE_LOG", args)
	for _, with := range []bool{false, true} {
		r := &Repo{R: fakeRunner(t, "log-args"), Machine: "m", Snapshot: with}
		r.Backup(t.Context(), t.TempDir(), nil) // which gives no summary
		b, err := os.ReadFile(args)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(string(b), "backup --json --host=m --use-fs-snapshot "); got != with {
			t.Errorf("with %v: %s", with, b)
		}
		if err := os.Remove(args); err != nil {
			t.Fatal(err)
		}
	}
}

func TestNoSnapshot(t *testing.T) {
	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	const rights = "VSS error: The caller does not have sufficient backup privileges or is not an administrator: E_ACCESSDENIED (0x80070005)"
	for trouble, want := range map[string]struct {
		reason     string
		unreadable int
	}{
		"":                          {"", 0},
		"no copy":                   {noShadow, 0},
		"no copy, and a file":       {noShadow, 1},
		"no copy of a mounted disk": {`VSS error: GetSnapshotProperties() for mount point c:\mnt\ returned error: %!(EXTRA *fs.vssError=x)`, 0},
		"not removed":               {"", 0}, // which Windows does when restic has ended
		"no rights":                 {rights, 0},
		"no rights, and a file":     {rights, 1},
		"no library":                {"Failed to load VssApi.dll: The specified module could not be found.", 0},
	} {
		logged.Reset()
		t.Setenv("ROOTCELLAR_FAKE_LOG", trouble)
		r := &Repo{R: fakeRunner(t, "snapshot"), Machine: "m", Snapshot: true}
		res, err := r.Backup(t.Context(), t.TempDir(), nil)
		if left := strings.Contains(logged.String(), "VSS error: x"); left != (trouble == "not removed") {
			t.Errorf("%s: logged %q", trouble, &logged)
		}
		if err != nil || res.SnapshotID != fakeSnapshot || res.NoSnapshot != want.reason || res.Shadowed != (want.reason == "") || len(res.Unreadable) != want.unreadable {
			t.Errorf("%s: %+v, %v", trouble, res, err)
		}
	}
	t.Setenv("ROOTCELLAR_FAKE_LOG", "")
	if res, err := (&Repo{R: fakeRunner(t, "snapshot"), Machine: "m"}).Backup(t.Context(), t.TempDir(), nil); err != nil || res.Shadowed {
		t.Errorf("not asked for: %+v, %v", res, err)
	}
	t.Setenv("ROOTCELLAR_FAKE_LOG", "another failure")
	r := &Repo{R: fakeRunner(t, "snapshot"), Machine: "m", Snapshot: true}
	if _, err := r.Backup(t.Context(), t.TempDir(), nil); err == nil || !strings.Contains(err.Error(), "something else") {
		t.Errorf("got %v", err)
	}
}
