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
	bundle, err := ownBundle()
	if err != nil || bundle == "" {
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
	if s.getback.Busy() || s.folders.Unsaved() || s.folders.Waiting() || !s.acting.TryLock() {
		return false
	}
	defer s.acting.Unlock()
	s.moving.Lock() // so that the window is not opened now
	defer s.moving.Unlock()
	if s.window.IsVisible() || s.window.IsMinimised() || !s.quitting.TryLock() {
		return false
	}
	if !startAfterThis(bundle, "-g", "--args", "--hidden") {
		s.quitting.Unlock()
		return false
	}
	s.gate.Open() // as acting is held here
	s.app.Quit()
	return true
}

// restartInto ends the app, and opens the one at the path app with its window, unless this is
// that one. It tells if it does. The page still gets its answer before the end. The caller
// has acting.
func (s *shell) restartInto(app string) bool {
	own, err := ownBundle()
	if err != nil || own == "" {
		return false // as in a test
	}
	here, err := os.Stat(own)
	if err != nil {
		slog.Warn("the app does not know where it is", "error", err)
		return false
	}
	if there, err := os.Stat(app); err != nil || os.SameFile(here, there) {
		return false
	}
	if !s.quitting.TryLock() {
		return false // the person is about to quit
	}
	if !startAfterThis(app) {
		s.quitting.Unlock()
		return false
	}
	time.AfterFunc(answerTime, func() {
		s.acting.Lock() // for good
		s.gate.Open()
		s.app.Quit()
	})
	return true
}

// answerTime is enough for the page to get an answer and to show it.
const answerTime = time.Second

// startAfterThis starts the app in bundle when this program has ended, with these arguments
// for the command open.
func startAfterThis(bundle string, args ...string) bool {
	// Only one can run, so the new one must wait until this one has ended, but not for ever.
	const script = `n=0; while kill -0 "$1" 2>/dev/null && [ $n -lt 100 ]; do sleep 0.1; n=$((n+1)); done; shift; exec /usr/bin/open "$@"`
	all := []string{"-c", script, "sh", strconv.Itoa(os.Getpid())}
	if len(args) > 0 {
		all = append(all, args[0])
		args = args[1:]
	}
	cmd := exec.Command("/bin/sh", append(append(all, bundle), args...)...)
	if err := cmd.Start(); err != nil {
		slog.Warn("the other app was not started", "error", err)
		return false
	}
	return true
}

// ownBundle returns the app that this program is in, or "".
func ownBundle() (string, error) {
	program, err := os.Executable()
	if err != nil {
		return "", err
	}
	bundle := filepath.Dir(filepath.Dir(filepath.Dir(program)))
	if filepath.Ext(bundle) != ".app" {
		return "", nil
	}
	return bundle, nil
}
