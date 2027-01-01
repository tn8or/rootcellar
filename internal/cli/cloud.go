// SPDX-License-Identifier: MPL-2.0

package cli

import "runtime"

// cloudWarning is what would surprise a person who turns cloud_files on.
var cloudWarning = func() string {
	if runtime.GOOS == "windows" {
		// Windows denies it to services, and it does not work from a shadow copy.
		return `The service cannot do that, and
lists them as files that cannot be read. Without the service they stay on the disk, and
there must be room for all of them, as Rootcellar does not free the space again yet.`
	}
	return `They stay on the disk, and there
must be room for all of them, as Rootcellar does not free the space again yet.`
}()
