// SPDX-License-Identifier: MPL-2.0

package restic

import (
	"os/exec"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

// youngest is how old restic must be to get an interrupt. In the first milliseconds, it can
// be lost, also if it is sent again later, and restic would go on. It has nothing to remove
// so early, as it needs longer than this to open the repository.
const youngest = 500 * time.Millisecond

// stopGently makes the end of the context of cmd an interrupt, as restic must then remove
// its shadow copy and its lock. Windows keeps the shadow copy of a program that is killed.
func stopGently(cmd *exec.Cmd) {
	_ = endWithUs() // without it, restic only goes on after a crash
	// Ctrl-Break goes to a whole group, and this program is not to be in it. Our SSH client
	// is in another one too, which restic makes, so restic can still reach the server.
	flags := uint32(windows.CREATE_NEW_PROCESS_GROUP)
	if codePage, _ := windows.GetConsoleCP(); codePage == 0 {
		// The app and the service have no console, so Windows makes one for restic. A person
		// must not see its window. It can still be interrupted there.
		flags |= windows.CREATE_NO_WINDOW
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: flags}
	cmd.Cancel = func() error {
		id := uint32(cmd.Process.Pid)
		if age(id) >= youngest && interrupt(id) == nil {
			return nil
		}
		return cmd.Process.Kill() // or it has ended
	}
}

// age returns how long ago a process was made, or 0 if that is not known.
func age(process uint32) time.Duration {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, process)
	if err != nil {
		return 0
	}
	defer windows.CloseHandle(h)
	var made, ended, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &made, &ended, &kernel, &user); err != nil {
		return 0
	}
	return time.Since(time.Unix(0, made.Nanoseconds()))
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
