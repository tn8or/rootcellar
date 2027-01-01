// SPDX-License-Identifier: MPL-2.0

package paths

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// moveExclusive is MoveNew for the disks that can do it at once.
func moveExclusive(from, to string) error {
	switch err := unix.RenamexNp(from, to, unix.RENAME_EXCL); {
	case err == nil:
		return nil
	case errors.Is(err, unix.ENOTSUP), errors.Is(err, unix.EINVAL):
		return errors.ErrUnsupported
	default:
		return &os.LinkError{Op: "rename", Old: from, New: to, Err: err}
	}
}
