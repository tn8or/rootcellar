// SPDX-License-Identifier: MPL-2.0

package secrets

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestInFolder(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "new")
	s := InFolder(dir)
	for _, name := range []string{RepoKey, SMTPPassword} {
		set(t, s, name, "secret of "+name)
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		// Windows has an access list instead.
		if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
			t.Errorf("mode %v, want 0600", info.Mode())
		}
	}
	// Another folder has secrets of its own.
	if _, err := InFolder(t.TempDir()).Get(RepoKey); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get from another folder: %v, want ErrNotFound", err)
	}
	want(t, InFolder(dir), RepoKey, "secret of "+RepoKey)
}
