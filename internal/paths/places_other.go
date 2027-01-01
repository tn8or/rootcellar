// SPDX-License-Identifier: MPL-2.0

//go:build !windows

package paths

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

// Free returns how many bytes the person who runs this can still write on the disk with
// folder.
func Free(folder string) (int64, error) {
	var s syscall.Statfs_t
	if err := syscall.Statfs(folder, &s); err != nil {
		return 0, &os.PathError{Op: "look at the disk of", Path: folder, Err: err}
	}
	return int64(s.Bavail) * int64(s.Bsize), nil
}

// MoveNew gives a folder another name on the same disk. It never replaces anything: the error
// is fs.ErrExist if there is something with that name.
func MoveNew(from, to string) error {
	err := moveExclusive(from, to)
	if !errors.Is(err, errors.ErrUnsupported) {
		return err
	}
	// A rename replaces an empty folder, so it gets one of our own. To make that fails if the
	// name is taken, and to replace it fails if somebody has put a file in it since.
	if err := os.Mkdir(to, 0o700); err != nil {
		return err
	}
	if err := syscall.Rename(from, to); err != nil {
		syscall.Rmdir(to) // and never a file
		return &os.LinkError{Op: "rename", Old: from, New: to, Err: err}
	}
	return nil
}

func desktop(home string) (string, error) { return filepath.Join(home, "Desktop"), nil }
