// SPDX-License-Identifier: MPL-2.0

package main

import (
	"log/slog"

	"github.com/wailsapp/wails/v3/pkg/w32"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// cannotRun tells what the person must do before the app can run, or "". Without WebView2,
// Wails would only show an empty window.
func cannotRun() string {
	if hasWebView2() {
		return ""
	}
	return `Rootcellar needs Microsoft Edge WebView2 to show its window, and this computer does not have it.

Download the "Evergreen Bootstrapper" from Microsoft and run it:

https://developer.microsoft.com/microsoft-edge/webview2

Then open Rootcellar again. Your backups do not need it.`
}

// hasWebView2 looks where Microsoft says that it can be found:
// https://learn.microsoft.com/microsoft-edge/webview2/concepts/distribution
func hasWebView2() bool {
	const client = `Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}`
	for _, place := range []struct {
		root registry.Key
		path string
	}{
		{registry.LOCAL_MACHINE, `SOFTWARE\WOW6432Node\` + client},
		{registry.LOCAL_MACHINE, `SOFTWARE\` + client},
		{registry.CURRENT_USER, `Software\` + client},
	} {
		key, err := registry.OpenKey(place.root, place.path, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		version, _, err := key.GetStringValue("pv")
		key.Close()
		if err == nil && version != "" && version != "0.0.0.0" {
			return true
		}
	}
	return false
}

// tellBeforeStart shows a text when there is no window, and waits for the person.
func tellBeforeStart(text string) { messageBox("Rootcellar", text, windows.MB_ICONERROR) }

// tell shows a text, and calls then when the person has seen it.
func (s *shell) tell(title, text string, then func()) {
	messageBox(title, text, windows.MB_ICONINFORMATION)
	then()
}

func messageBox(title, text string, icon uint32) {
	t, err := windows.UTF16PtrFromString(title)
	if err != nil {
		return
	}
	m, err := windows.UTF16PtrFromString(text)
	if err != nil {
		return
	}
	if _, err := windows.MessageBox(0, m, t, windows.MB_OK|windows.MB_SETFOREGROUND|icon); err != nil {
		slog.Error("no message box", "error", err)
	}
}

// letOtherInstanceComeForward is for when one runs already: Windows lets only the program
// that the person has just started put a window in front, and that is this one.
func letOtherInstanceComeForward() { w32.AllowSetForegroundWindow(w32.ASFW_ANY) }

// stayOnOwnPage has nothing to do here: WebView2 cannot reach another server, and the
// window goes back. See Page.Left.
func stayOnOwnPage() bool { return true }

// refusedPages has nothing to count here. See shell.wentBack.
func refusedPages() int { return 0 }

// renew has nothing to do here: Windows does not let a program be replaced while it runs.
func (s *shell) renew() {}

// restartInto has nothing to do here: "rootcellar install" does not copy the app.
func (s *shell) restartInto(string) bool { return false }

// notChosen tells if that is why the dialog gave no file. Wails does not show its error for
// that to others.
func notChosen(err error) bool { return err.Error() == "cancelled by user" }

// trayShown tells if the taskbar has the icon.
func (s *shell) trayShown() bool {
	err := s.tray.PositionWindow(s.window, 0) // which asks the taskbar where it is
	if err != nil {
		slog.Warn("no tray icon yet", "error", err)
	}
	return err == nil
}
