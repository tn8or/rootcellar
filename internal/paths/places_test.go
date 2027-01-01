// SPDX-License-Identifier: MPL-2.0

package paths

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestFree(t *testing.T) {
	if n, err := Free(t.TempDir()); err != nil || n <= 0 {
		t.Errorf("%d, %v", n, err)
	}
	if n, err := Free(filepath.Join(t.TempDir(), "nothing")); err == nil {
		t.Errorf("a folder that is not there has %d", n)
	}
}

func TestDesktop(t *testing.T) {
	got, err := Desktop()
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(got); err != nil || !info.IsDir() || !filepath.IsAbs(got) {
		t.Errorf("%s: %v", got, err)
	}
}

// What is there is never replaced, not even an empty folder, which a rename does on a Mac.
func TestMoveNew(t *testing.T) {
	for name, there := range map[string]func(to string) error{
		"nothing":         nil,
		"an empty folder": func(to string) error { return os.Mkdir(to, 0o700) },
		"a folder with a file": func(to string) error {
			return errors.Join(os.Mkdir(to, 0o700), os.WriteFile(filepath.Join(to, "b"), nil, 0o600))
		},
		"a file": func(to string) error { return os.WriteFile(to, []byte("mine"), 0o600) },
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			from, to := filepath.Join(dir, "from (æ)"), filepath.Join(dir, "to 😀")
			if err := errors.Join(os.Mkdir(from, 0o700), os.WriteFile(filepath.Join(from, "a"), []byte("a"), 0o600)); err != nil {
				t.Fatal(err)
			}
			var before fs.FileInfo
			if there != nil {
				if err := there(to); err != nil {
					t.Fatal(err)
				}
				before, _ = os.Lstat(to)
			}
			err := MoveNew(from, to)
			at, other := to, from
			if there != nil {
				at, other = from, to
				if !errors.Is(err, fs.ErrExist) {
					t.Errorf("%v, want that it exists", err)
				}
				if after, err := os.Lstat(to); err != nil || !os.SameFile(before, after) {
					t.Errorf("what was there is gone: %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if got, err := os.ReadFile(filepath.Join(at, "a")); err != nil || string(got) != "a" {
				t.Errorf("%q, %v", got, err)
			}
			if _, err := os.Lstat(filepath.Join(other, "a")); err == nil {
				t.Error("it is in both")
			}
		})
	}
	if err := MoveNew(filepath.Join(t.TempDir(), "nothing"), filepath.Join(t.TempDir(), "to")); err == nil {
		t.Error("nothing was moved")
	}
}
