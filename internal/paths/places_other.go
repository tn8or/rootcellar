// SPDX-License-Identifier: MPL-2.0

//go:build !windows

package paths

import (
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

func desktop(home string) (string, error) { return filepath.Join(home, "Desktop"), nil }
