// SPDX-License-Identifier: MPL-2.0

//go:build !windows

package restic

import "syscall"

// systemRefusals are the errors for a full or protected disk.
var systemRefusals = []error{syscall.EACCES, syscall.EPERM, syscall.EROFS, syscall.ENOSPC, syscall.EDQUOT}
