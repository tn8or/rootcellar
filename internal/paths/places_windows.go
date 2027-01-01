// SPDX-License-Identifier: MPL-2.0

package paths

import (
	"errors"
	"os"
	"time"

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

// MoveNew gives a folder another name on the same disk. It never replaces anything: the error
// is fs.ErrExist if there is something with that name.
func MoveNew(from, to string) error {
	a, err := windows.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	b, err := windows.UTF16PtrFromString(to)
	if err != nil {
		return err
	}
	// A program against viruses can have one of the new files open for a moment.
	for began := time.Now(); ; time.Sleep(100 * time.Millisecond) {
		err := windows.MoveFileEx(a, b, 0)
		if err == nil {
			return nil
		}
		busy := errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_SHARING_VIOLATION)
		if !busy || time.Since(began) > 5*time.Second {
			return &os.LinkError{Op: "rename", Old: from, New: to, Err: err}
		}
	}
}

// desktop asks Windows, as OneDrive can have moved it.
func desktop(string) (string, error) {
	return windows.KnownFolderPath(windows.FOLDERID_Desktop, windows.KF_FLAG_DEFAULT)
}
