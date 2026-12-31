// SPDX-License-Identifier: MPL-2.0

package restic

import (
	"errors"
	"os/exec"
	"slices"
	"sync"
	"syscall"
	"unsafe"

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
	kernel           = windows.NewLazySystemDLL("kernel32.dll")
	attachConsole    = kernel.NewProc("AttachConsole")
	freeConsole      = kernel.NewProc("FreeConsole")
	consoleProcesses = kernel.NewProc("GetConsoleProcessList")

	consoleLock sync.Mutex // a process has only one
)

var errNotReady = errors.New("the program has not begun")

// interrupt sends Ctrl-Break to a group of processes with the ID of its first one. That
// takes the console that they use.
func interrupt(group uint32) error {
	consoleLock.Lock()
	defer consoleLock.Unlock()
	// A service has no console, so Windows gave the group one of its own.
	if len(onConsole()) == 0 {
		if ok, _, err := attachConsole.Call(uintptr(group)); ok == 0 {
			return err
		}
		defer freeConsole.Call()
	}
	// A program joins the console before any of its own code runs. If Ctrl-Break is sent
	// before that, it gets neither this one nor any later one.
	if !slices.Contains(onConsole(), group) {
		return errNotReady
	}
	return windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, group)
}

// onConsole returns the processes that use the console of this one, or none if it has none.
func onConsole() []uint32 {
	for ids := make([]uint32, 64); ; {
		n, _, _ := consoleProcesses.Call(uintptr(unsafe.Pointer(&ids[0])), uintptr(len(ids)))
		if int(n) <= len(ids) {
			return ids[:n]
		}
		ids = make([]uint32, n)
	}
}
