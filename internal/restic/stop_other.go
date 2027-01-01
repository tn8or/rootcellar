// SPDX-License-Identifier: MPL-2.0

//go:build !windows

package restic

import (
	"os"
	"os/exec"
)

// stopGently makes the end of the context of cmd an interrupt, as restic must then remove
// its lock.
func stopGently(cmd *exec.Cmd) {
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
}
