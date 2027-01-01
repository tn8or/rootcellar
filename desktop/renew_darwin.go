// SPDX-License-Identifier: MPL-2.0

package main

import (
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"
)

// renewEvery is how often the app looks if "rootcellar install" has replaced it.
const renewEvery = 10 * time.Second

// renew starts the new app when this one was replaced, as an open app goes on as the old
// one. It waits until nobody sees the window, and nothing is being done for the person.
func (s *shell) renew() {
	program, err := os.Executable()
	if err != nil {
		slog.Warn("the app will not notice when it is replaced", "error", err)
		return
	}
	started, err := os.Stat(program)
	if err != nil {
		slog.Warn("the app will not notice when it is replaced", "error", err)
		return
	}
	bundle := filepath.Dir(filepath.Dir(filepath.Dir(program)))
	if filepath.Ext(bundle) != ".app" {
		return
	}
	for {
		time.Sleep(renewEvery)
		// Without an app, it was removed, and this one goes on.
		if now, err := os.Stat(program); err == nil && !os.SameFile(started, now) && s.restartHidden(bundle) {
			return
		}
	}
}

// restartHidden ends the app, and starts the one in bundle without showing its window. It
// tells if it did.
func (s *shell) restartHidden(bundle string) bool {
	if !s.acting.TryLock() {
		return false
	}
	defer s.acting.Unlock()
	s.moving.Lock() // so that the window is not opened now
	defer s.moving.Unlock()
	if s.window.IsVisible() || s.window.IsMinimised() || !s.quitting.TryLock() {
		return false
	}
	// Only one can run, so the new one must wait until this one has ended, but not for ever.
	const script = `n=0; while kill -0 "$1" 2>/dev/null && [ $n -lt 100 ]; do sleep 0.1; n=$((n+1)); done; exec /usr/bin/open -g "$2" --args --hidden`
	if err := exec.Command("/bin/sh", "-c", script, "sh", strconv.Itoa(os.Getpid()), bundle).Start(); err != nil {
		slog.Warn("the new app was not started", "error", err)
		s.quitting.Unlock()
		return false
	}
	s.gate.Open() // as acting is held here
	s.app.Quit()
	return true
}
