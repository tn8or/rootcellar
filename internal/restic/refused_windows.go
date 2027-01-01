// SPDX-License-Identifier: MPL-2.0

package restic

import "golang.org/x/sys/windows"

// systemRefusals are the errors for a full or protected disk. Windows writes them in the
// language of the system, for restic as for us.
var systemRefusals = []error{windows.ERROR_ACCESS_DENIED, windows.ERROR_WRITE_PROTECT, windows.ERROR_DISK_FULL, windows.ERROR_HANDLE_DISK_FULL}
