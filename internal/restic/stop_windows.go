// SPDX-License-Identifier: MPL-2.0

package restic

import (
	"os/exec"
	"sync"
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
		if interrupt(uint32(cmd.Process.Pid)) == nil {
			return nil
		}
		return cmd.Process.Kill() // or it has ended
	}
}

var (
	kernel        = windows.NewLazySystemDLL("kernel32.dll")
	attachConsole = kernel.NewProc("AttachConsole")
	freeConsole   = kernel.NewProc("FreeConsole")

	consoleLock sync.Mutex // a process has only one
)

// interrupt sends Ctrl-Break to a group of processes with the ID of its first one. That
// takes the console that they use.
func interrupt(group uint32) error {
	consoleLock.Lock()
	defer consoleLock.Unlock()
	if windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, group) == nil {
		return nil
	}
	// A service has no console, so Windows gave the group one of its own.
	if ok, _, err := attachConsole.Call(uintptr(group)); ok == 0 {
		return err
	}
	defer freeConsole.Call()
	return windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, group)
}
