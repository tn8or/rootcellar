// SPDX-License-Identifier: MPL-2.0

package main

import (
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/tn8or/rootcellar/desktop/internal/quit"
	"github.com/tn8or/rootcellar/desktop/internal/status"
)

func (s *shell) makeTray() {
	menu := application.NewMenu()
	s.line = menu.Add("").SetEnabled(false)
	menu.AddSeparator()
	menu.Add("Open Rootcellar").OnClick(func(*application.Context) { s.open() })
	menu.Add("Back up now").OnClick(func(*application.Context) { go s.backUpFromTray() })
	menu.AddSeparator()
	menu.Add("Quit").OnClick(func(*application.Context) { s.quit() })

	s.tray = s.app.SystemTray.New()
	s.tray.SetIconPosition(application.NSImageOnly)
	s.setTrayIcon(status.Unknown)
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
	// The page asks all the time, and an icon that is set again may blink.
	if line := now.Line(); line != s.told.line {
		s.told.line = line
		s.line.SetLabel(line)
		s.tray.SetTooltip(now.Tooltip())
	}
	if now.Level != s.told.level {
		s.told.level = now.Level
		s.setTrayIcon(now.Level)
	}
	if s.restarting.Load() || s.flow.Active() && s.window.IsVisible() { // who is told there
		return
	}
	if s.folders.Waiting() { // the person has chosen that, and it ends by itself
		now = now.Without("older")
	}
	if news := s.watch.News(now, time.Now()); news != "" {
		go s.notes.send(news)
	}
}

func (s *shell) setTrayIcon(level status.Level) {
	icon := status.IconFor(runtime.GOOS, level)
	if icon.Template {
		s.tray.SetTemplateIcon(icon.Light)
		return
	}
	s.tray.SetIcon(icon.Light)
	s.tray.SetDarkModeIcon(icon.Dark)
}

const (
	quitText = "This closes the window and the icon. It does not stop backups that run in the background."
	waitText = "Rootcellar is finishing something first, so that your backups go on. It quits by itself when that is done, or after a minute."

	// Windows ends a program that takes 5 seconds when the person logs out. What is not used to
	// wait is for a restore to end, so that restic removes its lock.
	quitTotal = 4 * time.Second
	quitSoon  = 3 * time.Second
	quitLimit = time.Minute
)

// quit ends the app. If something is lost by that, it asks first.
func (s *shell) quit() {
	if !s.quitting.TryLock() {
		return // the text is shown now
	}
	unsaved := s.folders.Unsaved()
	question := quit.Question(s.getback.Busy(), unsaved)
	if question == "" {
		s.quitNow()
		return
	}
	s.ask("Quit Rootcellar", question, func(yes bool) {
		if yes {
			s.gate.Agree()
			s.app.Quit()
			return
		}
		s.quitting.Unlock()
		if unsaved {
			s.open() // where they can be saved
		}
	})
}

// quitNow ends the app. The first time, it says what that means. The caller has quitting.
func (s *shell) quitNow() {
	s.gate.Agree() // or a change that is made now would be asked about, and nobody could quit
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
