// SPDX-License-Identifier: MPL-2.0

package main

import (
	"log/slog"
	"os"
	"path/filepath"
	"runtime"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/tn8or/rootcellar/desktop/internal/status"
)

func (s *shell) makeTray() {
	menu := application.NewMenu()
	s.line = menu.Add("").SetEnabled(false)
	menu.AddSeparator()
	menu.Add("Open Rootcellar").OnClick(func(*application.Context) { s.open() })
	menu.Add("Back up now").SetEnabled(false) // until the app can ask for it
	menu.AddSeparator()
	menu.Add("Quit").OnClick(func(*application.Context) { s.quit() })

	s.tray = s.app.SystemTray.New()
	if icon := status.IconFor(runtime.GOOS); icon.Template {
		s.tray.SetTemplateIcon(icon.Light)
		s.tray.SetIconPosition(application.NSImageOnly)
	} else {
		s.tray.SetIcon(icon.Light)
		s.tray.SetDarkModeIcon(icon.Dark)
	}
	s.tray.SetMenu(menu)
	if runtime.GOOS == "windows" { // on a Mac, a click opens the menu
		s.tray.OnClick(func() { go s.open() })
	}
	s.setStatus(status.Status{})
}

// setStatus shows how the backups are, and tells the person if they got worse.
func (s *shell) setStatus(now status.Status) {
	s.telling.Lock()
	defer s.telling.Unlock()
	s.line.SetLabel(now.Line())
	s.tray.SetTooltip(now.Tooltip())
	if s.watch.Worse(now) {
		go s.notes.send(now.Line())
	}
}

const quitText = "This closes the window and the icon. It does not stop backups that run in the background."

// quit ends the app. The first time, it says what that means.
func (s *shell) quit() {
	if !s.quitting.TryLock() {
		return // the text is shown now
	}
	dir, err := ownFolder()
	told := filepath.Join(dir, "quit-explained")
	if err == nil {
		if _, err := os.Stat(told); err == nil {
			s.app.Quit()
			return
		}
	}
	s.tell("Quit Rootcellar", quitText, func() {
		if err == nil {
			if err = os.MkdirAll(dir, 0o700); err == nil {
				err = os.WriteFile(told, nil, 0o600)
			}
		}
		if err != nil {
			slog.Warn("the text about Quit will be shown again", "error", err)
		}
		s.app.Quit()
	})
}
