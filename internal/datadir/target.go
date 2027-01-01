// SPDX-License-Identifier: MPL-2.0

package datadir

import (
	"errors"
	"fmt"
	"io/fs"
)

// ErrUnsafeTarget is in the errors of CheckTarget that no waiting solves.
var ErrUnsafeTarget = errors.New("it is not safe")

// unsafeTarget is why the background job cannot keep the backups at path.
type unsafeTarget struct{ path, why string }

func (e unsafeTarget) Error() string {
	return fmt.Sprintf(`the background job cannot keep the backups in %s, as %s. It has the rights to change every file on this computer, so somebody could put a link there that makes it delete or move other files. Use a server with SFTP for the backups instead. Or use "rootcellar run" in an ordinary window in place of the background job, as that has only your own rights`, e.path, e.why)
}

func (e unsafeTarget) Is(target error) bool { return target == ErrUnsafeTarget }

// missingTarget says that there is nothing at the target now, so that it cannot be checked.
type missingTarget struct {
	path string
	err  error
}

func (e missingTarget) Error() string {
	return fmt.Sprintf("the target %s cannot be opened: %v", e.path, e.err)
}

func (e missingTarget) Is(target error) bool { return target == fs.ErrNotExist }
