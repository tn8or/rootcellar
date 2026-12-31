// SPDX-License-Identifier: MPL-2.0

package access

import (
	"context"
	"os/exec"
)

var probes = []string{"Library/Safari", "Library/Mail", "Library/Messages"}

// OpenSettings shows the page in System Settings where a person can turn on the access.
func OpenSettings(ctx context.Context) error {
	return exec.CommandContext(ctx, "/usr/bin/open", "x-apple.systempreferences:com.apple.preference.security?Privacy_AllFiles").Run()
}
