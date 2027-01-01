// SPDX-License-Identifier: MPL-2.0

package access

import (
	"context"
	"os/exec"
)

var probes = []string{"Library/Safari", "Library/Mail", "Library/Messages"}

// OpenSettings opens System Settings for a person to turn on the access. From macOS 27.3,
// Apple no longer supports the link, and it shows Privacy & Security, one click away.
func OpenSettings(ctx context.Context) error {
	return exec.CommandContext(ctx, "/usr/bin/open", "x-apple.systempreferences:com.apple.preference.security?Privacy_AllFiles").Run()
}
