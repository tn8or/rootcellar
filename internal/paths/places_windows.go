// SPDX-License-Identifier: MPL-2.0

package paths

import (
	"os"

	"golang.org/x/sys/windows"
)

// Free returns how many bytes the person who runs this can still write on the disk with
// folder.
func Free(folder string) (int64, error) {
	name, err := windows.UTF16PtrFromString(folder)
	if err != nil {
		return 0, err
	}
	var free uint64
	if err := windows.GetDiskFreeSpaceEx(name, &free, nil, nil); err != nil {
		return 0, &os.PathError{Op: "look at the disk of", Path: folder, Err: err}
	}
	return int64(min(free, 1<<62)), nil
}

// desktop asks Windows, as OneDrive can have moved it.
func desktop(string) (string, error) {
	return windows.KnownFolderPath(windows.FOLDERID_Desktop, windows.KF_FLAG_DEFAULT)
}
