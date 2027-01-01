// SPDX-License-Identifier: MPL-2.0

package elevate

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

// shellExecuteInfo is SHELLEXECUTEINFOW.
type shellExecuteInfo struct {
	size       uint32
	mask       uint32
	window     windows.HWND
	verb       *uint16
	file       *uint16
	parameters *uint16
	directory  *uint16
	show       int32
	instance   windows.Handle
	idList     uintptr
	class      *uint16
	classKey   windows.Handle
	hotKey     uint32
	icon       windows.Handle
	process    windows.Handle
}

const (
	maskNoCloseProcess = 0x00000040 // so that process is set
	maskNoAsync        = 0x00000100 // as this thread has no messages
	maskNoUI           = 0x00000400 // no message boxes about errors; the question is asked
)

var (
	shell32         = windows.NewLazySystemDLL("shell32.dll")
	shellExecuteExW = shell32.NewProc("ShellExecuteExW")
)

// Run starts program, a full path, as an administrator and without a window, and waits for
// it. It returns ErrRefused if the person says no. When ctx ends, it does not wait any
// longer, and the program goes on.
func Run(ctx context.Context, program string, args []string) (code int, err error) {
	return run(ctx, "runas", program, args)
}

func run(ctx context.Context, verb, program string, args []string) (code int, err error) {
	if !filepath.IsAbs(program) { // Windows would look for it in other folders
		return 0, fmt.Errorf("%s is not a full path", program)
	}
	var texts [4]*uint16
	for i, text := range []string{verb, program, windows.ComposeCommandLine(args), filepath.Dir(program)} {
		if texts[i], err = windows.UTF16PtrFromString(text); err != nil {
			return 0, err
		}
	}
	// The program reads itself again by its path, to install it. So nobody can put another one
	// there after the person has said yes.
	held, err := hold(program)
	if err != nil {
		return 0, fmt.Errorf("%s was not started: %w", program, err)
	}
	release := func() { windows.CloseHandle(held) }
	info := shellExecuteInfo{mask: maskNoCloseProcess | maskNoAsync | maskNoUI, window: ownWindow(),
		verb: texts[0], file: texts[1], parameters: texts[2], directory: texts[3], show: windows.SW_HIDE}
	info.size = uint32(unsafe.Sizeof(info))
	if err := execute(&info); errors.Is(err, windows.ERROR_CANCELLED) {
		release()
		return 0, ErrRefused
	} else if err != nil {
		release()
		return 0, fmt.Errorf("%s was not started: %w", program, err)
	}
	if info.process == 0 {
		release()
		return 0, fmt.Errorf("%s was not started", program)
	}
	end := func() {
		release()
		windows.CloseHandle(info.process)
	}
	for {
		event, err := windows.WaitForSingleObject(info.process, 200)
		if err != nil {
			end()
			return 0, err
		}
		if event == windows.WAIT_OBJECT_0 {
			break
		}
		if err := ctx.Err(); err != nil {
			go func() { // the program goes on
				windows.WaitForSingleObject(info.process, windows.INFINITE)
				end()
			}()
			return 0, err
		}
	}
	defer end()
	var exit uint32
	if err := windows.GetExitCodeProcess(info.process, &exit); err != nil {
		return 0, err
	}
	return int(exit), nil
}

// hold opens the file so that others can read and run it, and not write, move or remove it,
// until the handle is closed. The folders that it is in cannot be moved either.
func hold(path string) (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	return windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
}

// execute calls ShellExecuteEx on a thread with COM, as Microsoft asks for.
func execute(info *shellExecuteInfo) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	// S_FALSE, that it was done before, is an error here too, and must be undone as well.
	const sFalse = windows.Errno(1)
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED|windows.COINIT_DISABLE_OLE1DDE); err == nil || errors.Is(err, sFalse) {
		defer windows.CoUninitialize()
	}
	if ok, _, err := shellExecuteExW.Call(uintptr(unsafe.Pointer(info))); ok == 0 {
		return err
	}
	return nil
}

// ownWindow returns the window in front if it is of this program, or 0. Without one, the
// question is only a button that blinks on the taskbar.
func ownWindow() windows.HWND {
	window := windows.GetForegroundWindow()
	if window == 0 {
		return 0
	}
	var process uint32
	if _, err := windows.GetWindowThreadProcessId(window, &process); err != nil || process != windows.GetCurrentProcessId() {
		return 0
	}
	return window
}
