// SPDX-License-Identifier: MPL-2.0

package atomicfile

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReplaceKeepsTheRights(t *testing.T) {
	for name, set := range map[string]func(*testing.T, string){"own": setRights, "of the folder": func(*testing.T, string) {}} {
		path := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
		set(t, path)
		before := rights(t, path)
		if err := Replace(path, []byte("new")); err != nil {
			t.Fatal(err)
		}
		if b, err := os.ReadFile(path); err != nil || string(b) != "new" {
			t.Errorf("%s: %q, %v", name, b, err)
		}
		if after := rights(t, path); after != before {
			t.Errorf("%s: the rights were %s and are %s", name, before, after)
		}
		if left, err := os.ReadDir(filepath.Dir(path)); err != nil || len(left) != 1 {
			t.Errorf("%s: %v, %v", name, left, err)
		}
	}
}

func TestReplaceKeepsALink(t *testing.T) {
	dir := t.TempDir()
	path, link := filepath.Join(dir, "real"), filepath.Join(dir, "link")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path, link); err != nil {
		t.Skip(err)
	}
	if err := Replace(link, []byte("new")); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(link)
	if b, readErr := os.ReadFile(path); err != nil || readErr != nil || info.Mode()&os.ModeSymlink == 0 || string(b) != "new" {
		t.Errorf("%v, %q, %v, %v", info, b, err, readErr)
	}
}

func TestReplaceNeedsAFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gone")
	if err := Replace(path, nil); !os.IsNotExist(err) {
		t.Errorf("%v", err)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Errorf("it was made: %v", err)
	}
}
