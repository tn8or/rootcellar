// SPDX-License-Identifier: MPL-2.0

//go:build !windows

package restic

import (
	"os"
	"testing"
)

// lockOut makes path unreadable, or skips the test.
func lockOut(t *testing.T, path string) {
	t.Helper()
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(path, 0o700) })
	if f, err := os.Open(path); err == nil {
		f.Close()
		t.Skip("root can read everything")
	}
}
