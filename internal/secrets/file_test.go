// SPDX-License-Identifier: MPL-2.0

//go:build !darwin

package secrets

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func testStore(t *testing.T) Store { return Default(t.TempDir()) }

func TestFileMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has an access list instead")
	}
	dir := t.TempDir()
	set(t, Default(dir), RepoKey, "secret")
	info, err := os.Stat(filepath.Join(dir, RepoKey))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, want 0600", info.Mode())
	}
}
