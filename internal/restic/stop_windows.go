// SPDX-License-Identifier: MPL-2.0

package restic

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// stopGently makes the end of the context of cmd an interrupt, as restic must then remove
// its shadow copy and its lock. Windows keeps the shadow copy of a program that is killed.
func stopGently(cmd *exec.Cmd) {
	// Ctrl-Break goes to a whole group, and this program is not to be in it. Our SSH client
	// is in another one too, which restic makes, so restic can still reach the server.
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP}
	cmd.Cancel = func() error {
		if windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, uint32(cmd.Process.Pid)) == nil {
			return nil
		}
		return cmd.Process.Kill() // it has ended, or there is no console
	}
}
