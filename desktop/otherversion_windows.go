// SPDX-License-Identifier: MPL-2.0

package main

import (
	"fmt"
	"log/slog"
	"time"
	"unsafe"

	"github.com/wailsapp/wails/v3/pkg/w32"
	"golang.org/x/sys/windows"
)

// windowClass and hiddenWindow name the window of Wails that is there as long as the app runs.
// Versions that are out already have them, so they must stay.
const (
	windowClass  = "Rootcellar"
	hiddenWindow = "__wails_hidden_mainthread"
)

func findOtherApp() *otherApp {
	class, err := windows.UTF16PtrFromString(windowClass)
	if err != nil {
		return nil
	}
	name, err := windows.UTF16PtrFromString(hiddenWindow)
	if err != nil {
		return nil
	}
	window := w32.FindWindowW(class, name)
	if window == 0 {
		return nil
	}
	var pid uint32
	if _, err := windows.GetWindowThreadProcessId(windows.HWND(window), &pid); err != nil {
		return nil
	}
	version, err := programVersion(pid)
	if err != nil {
		slog.Warn("the version of the app that runs is not known", "error", err)
	}
	return &otherApp{version: version, quit: func(limit time.Duration) bool {
		process, err := windows.OpenProcess(windows.SYNCHRONIZE, false, pid)
		if err != nil {
			return err == windows.ERROR_INVALID_PARAMETER // it has ended
		}
		defer windows.CloseHandle(process)
		// As when Windows ends, which the app takes as Quit. WM_CLOSE would destroy the window
		// also when the app must finish something first.
		const closeApp = 1 // ENDSESSION_CLOSEAPP
		w32.PostMessage(window, w32.WM_ENDSESSION, 1, closeApp)
		event, err := windows.WaitForSingleObject(process, uint32(limit.Milliseconds()))
		return err == nil && event == windows.WAIT_OBJECT_0
	}}
}

// programVersion reads the version that Windows shows for the program of a process.
func programVersion(pid uint32) (string, error) {
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(process)
	path := make([]uint16, windows.MAX_LONG_PATH)
	size := uint32(len(path))
	if err := windows.QueryFullProcessImageName(process, 0, &path[0], &size); err != nil {
		return "", err
	}
	return fileVersion(windows.UTF16ToString(path[:size]))
}

func fileVersion(path string) (string, error) {
	var ignored windows.Handle
	size, err := windows.GetFileVersionInfoSize(path, &ignored)
	if err != nil {
		return "", err
	}
	info := make([]byte, size)
	if err := windows.GetFileVersionInfo(path, 0, size, unsafe.Pointer(&info[0])); err != nil {
		return "", err
	}
	var fixed *windows.VS_FIXEDFILEINFO
	var length uint32
	if err := windows.VerQueryValue(unsafe.Pointer(&info[0]), `\`, unsafe.Pointer(&fixed), &length); err != nil {
		return "", err
	}
	return fmt.Sprintf("%d.%d.%d", fixed.FileVersionMS>>16, fixed.FileVersionMS&0xffff, fixed.FileVersionLS>>16), nil
}

// askBeforeStart asks with Yes and No, as a message box has no other buttons. The question says
// what they mean.
func askBeforeStart(question, _, _ string) bool {
	return messageBox("Rootcellar", question, windows.MB_ICONQUESTION|windows.MB_YESNO) == idYes
}
