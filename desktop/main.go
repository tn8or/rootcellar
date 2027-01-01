// SPDX-License-Identifier: MPL-2.0

// Command rootcellar-app is the window and the tray icon of Rootcellar. It makes no backups
// itself: the command rootcellar does, in the background.
package main

import (
	"cmp"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
)

// number is the version, as in 0.1.42. The build sets it.
var number string

func main() {
	// Wails has an updater that replaces files when this is set, before anything else. Another
	// program could so use the access to files that macOS has given to Rootcellar.
	os.Unsetenv("WAILS_UPDATER_HELPER_MODE")
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn})))
	var test *selfTest
	// Windows adds arguments of its own when a notification is clicked, so others are no error.
	if len(os.Args) == 3 && os.Args[1] == "--self-test" {
		test = newSelfTest(os.Args[2])
	}
	if problem := cannotRun(); problem != "" {
		if test != nil {
			test.end(problem)
		}
		tellBeforeStart(problem)
		os.Exit(1)
	}
	if err := newShell(test).app.Run(); err != nil {
		if test != nil {
			test.end(err.Error())
		}
		tellBeforeStart("Rootcellar cannot open its window: " + err.Error())
		os.Exit(1)
	}
}

// version returns what the window shows: the number, and the commit it was made from.
func version() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return number
	}
	for _, s := range info.Settings {
		if s.Key == "vcs.revision" && len(s.Value) >= 12 && number != "" {
			return number + " (" + s.Value[:12] + ")"
		}
	}
	return cmp.Or(number, info.Main.Version)
}

// ownFolder is for what the app itself remembers. It is not the data folder of Rootcellar,
// where a file would look like a setup.
func ownFolder() (string, error) {
	if runtime.GOOS == "windows" {
		base, err := os.UserCacheDir() // %LocalAppData%
		return filepath.Join(base, "Rootcellar"), err
	}
	base, err := os.UserConfigDir()
	return filepath.Join(base, "dk.rootcellar.app"), err
}
